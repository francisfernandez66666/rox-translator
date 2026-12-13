// ============ adaptive_rate.go · 工单150 §七 E3：自适应调速接线 ============
//
// 把 internal/adaptive 的 AIMD 控制器接到引擎真实并发点：
//   - reviewDial 复核调用前 Wait、429/5xx 后 Observe；
//   - 批量 callBatch 的重拨前 Wait、失败后 Observe。
//
// `llm.Client.CallChatFallback`（固定睡 2s 换 HunyuanFallbackModel）**不在射程内**：
// 它在生产零调用方，且方向与 §7.2 相反，已在 llm/client.go 就地登记为死码、不接线。
//
// 一条域（端点+模型+Key 指纹）一把控制器，互不拖累；开关 ADAPTIVE_RATE_LIMIT 关时全空转。
//
// 失败档区分见 §七 E4（同文件末）：404 模型准入失败 / 401 密钥失效属配置故障，fail-fast
// 走阶段内备用候选，绝不回落初翻模型掩盖。
// ============================================
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"translator/internal/adaptive"
	"translator/internal/config"
	"translator/internal/llm"
	"translator/internal/observability"
)

// adaptiveController 进程级控制器（网关配额是本进程的并发口径；跨实例由上游负责）。
// 用函数内 sync.Once 之外的最小实现：包级 var + init 构造，读时只读指针。
var adaptiveCtl = adaptive.New(adaptive.Config{
	MinInterval: 0,
	MaxInterval: adaptiveMaxInterval(),
	AddStep:     10 * time.Millisecond,
	MulFactor:   2,
})

// adaptiveMaxInterval 读 env ADAPTIVE_MAX_INTERVAL_MS（最大退避间隔），非法/缺省回 5s。
// 为什么走 env 而不是 system_config：这是"退避上限"的运维旋钮，改它要重启进程才生效可接受；
// 而开关（会不会调速）必须能热读库，那一条在 adaptiveRateLimitEnabled 里。
func adaptiveMaxInterval() time.Duration {
	if v := strings.TrimSpace(os.Getenv("ADAPTIVE_MAX_INTERVAL_MS")); v != "" {
		if ms, err := strconv.Atoi(v); err == nil && ms > 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return 5 * time.Second
}

// adaptiveDomainFromStatus 算本请求的调速域（端点+模型+密钥短指纹）。
//
// ★ 复核缺口（2026-12-13 二次核验）：旧 Wait 只按 (endpoint, model) 查域、Observe 却按
// StatusError 的 KeyFP 记域——429 退避写进带指纹的那把域，下一次 Wait 查的是空指纹域，
// 于是乘性减**永远打不到后续请求**，AIMD 结构在现网是空转。这里统一为同一函数同一口径：
// 拨号前用明文 key 算指纹，失败后用 StatusError 的指纹（同源）覆盖；两者必须逐字相等。
func adaptiveDomainFromStatus(endpoint, model, key string, err error) adaptive.Domain {
	d := adaptive.Domain{Endpoint: endpoint, Model: model, KeyFP: llm.KeyFingerprint(key)}
	var se *llm.StatusError
	if errors.As(err, &se) {
		d.Endpoint = se.Endpoint
		d.Model = se.Model
		if se.KeyFingerprint != "" {
			d.KeyFP = se.KeyFingerprint
		}
	}
	return d
}

// adaptiveReviewDefaultRPM E2：复核档未声明配额时的保守默认（50 RPM ⇒ 1.2s 初始间隔）。
// 只给复核腿用；初翻/批量链传 0（未声明就不节流，保持历史行为）。
const adaptiveReviewDefaultRPM = 50

// adaptiveWaitBefore 调用前按域等待；尊重 ctx deadline（总时限钳位）。
// key 是本次请求实际用的明文凭证，只用于算短指纹，绝不写日志/报告。
//
// 2026-12-13 第三轮收口：改为 Engine 方法，使开关能读 `system_config`
// （方案 §7.4「env > system_config」）。域初始间隔由声明配额（RPM）派生，
// defRPM 是"该域未声明配额"时的保守默认（复核档按 50 RPM 起，见 E2）。
func (e *Engine) adaptiveWaitBefore(ctx context.Context, endpoint, model, key string, defRPM int) error {
	if !adaptiveRateLimitEnabled(e) {
		return nil
	}
	d := adaptiveDomainFromStatus(endpoint, model, key, nil)
	if rpm := e.adaptiveRPMFor(endpoint, model); rpm > 0 {
		adaptiveCtl.Seed(d, rpm)
	} else if defRPM > 0 {
		adaptiveCtl.Seed(d, defRPM)
	}
	start := time.Now()
	err := adaptiveCtl.Wait(ctx, d)
	// 真等待才打读数：没退避时每调用打一行会把日志淹掉。
	// ★ E1 验收判据要的就是这行带域标签的 `adaptive_wait_ms`。
	if waited := time.Since(start); waited >= time.Millisecond {
		observability.Info(ctx, "自适应调速：按域等待", "endpoint", d.Endpoint, "model", d.Model,
			"key", d.KeyFP, "adaptive_wait_ms", waited.Milliseconds(),
			"interval_ms", adaptiveCtl.IntervalOf(d).Milliseconds())
	}
	return err
}

// adaptiveObserve 调用后按结果更新控制器。429 用 Retry-After，5xx 走乘性减。
func (e *Engine) adaptiveObserve(ctx context.Context, endpoint, model, key string, err error) {
	if !adaptiveRateLimitEnabled(e) {
		return
	}
	d := adaptiveDomainFromStatus(endpoint, model, key, err)
	switch {
	case err == nil:
		adaptiveCtl.ObserveSuccess(d)
	case isRateLimited(err):
		var se *llm.StatusError
		ra := time.Duration(0)
		if errors.As(err, &se) {
			ra = se.RetryAfter
		}
		iv := adaptiveCtl.ObserveRateLimit(d, ra)
		observability.Info(ctx, "自适应调速：429 乘性减", "endpoint", d.Endpoint, "model", d.Model,
			"key", d.KeyFP, "interval_ms", iv.Milliseconds(), "retry_after_ms", ra.Milliseconds())
	case isServerError(err):
		iv := adaptiveCtl.ObserveServerError(d)
		observability.Info(ctx, "自适应调速：5xx 乘性减", "endpoint", d.Endpoint, "model", d.Model,
			"key", d.KeyFP, "interval_ms", iv.Milliseconds())
	}
}

// adaptiveRateLimitEnabled 调速总开关：env ADAPTIVE_RATE_LIMIT > system_config
// `adaptive_rate_limit` > 默认开（方案 §7.4）。
//
// 口径与 term_contract / number_contract 那两族完全同形：env 写错（非法值）不算表态，
// 继续往下读库——更不许因为一个拼错的 env 把安全阀关掉。
func adaptiveRateLimitEnabled(e *Engine) bool {
	if v := os.Getenv("ADAPTIVE_RATE_LIMIT"); v != "" {
		if on, ok := parseSwitchBool(v); ok {
			return on
		}
	}
	if e != nil && e.St != nil {
		if v, err := e.St.GetConfig("adaptive_rate_limit"); err == nil && v != "" {
			if on, ok := parseSwitchBool(v); ok {
				return on
			}
		}
	}
	return true
}

// AdaptiveStats 进程级自适应调速观测（供 /metrics 导出：E1 的 rate_limited_total /
// adaptive_wait_ms）。只暴露累计量，不暴露端点/密钥等域内细节。
func AdaptiveStats() adaptive.Stats { return adaptiveCtl.Stats() }

// adaptiveRPMFor 查「这个端点+模型」声明的每分钟配额（未声明返回 0）。
//
// 优先级：阶段模型候选（含主档）＞ 全局路由。同一端点+模型配多把 Key 时各候选 RPM
// 相同（按账户声明），取第一个非零即可；不同账户 RPM 不同是运营配置错误，不在这里纠偏。
func (e *Engine) adaptiveRPMFor(endpoint, model string) int {
	if e == nil || model == "" || (e.St == nil && e.Cfg == nil) {
		return 0
	}
	if e.St != nil {
		if raw, err := e.St.GetConfig("stage_models"); err == nil && raw != "" {
			var m config.StageModels
			if json.Unmarshal([]byte(raw), &m) == nil {
				// StageModel 主档没有 RPM 字段（config.go 只有 StageCandidate 那两个），
				// 声明配额一律写在候选里，因此只扫 Candidates。
				for _, sm := range m {
					for _, c := range sm.Candidates {
						if sameRouteEndpoint(c.APIBase, endpoint) && c.Model == model && c.RPM > 0 {
							return c.RPM
						}
					}
				}
			}
		}
	}
	for _, r := range e.liveLLM(context.Background()).Routes {
		if sameRouteEndpoint(r.APIBase, endpoint) && r.Model == model && r.RPM > 0 {
			return r.RPM
		}
	}
	return 0
}

// sameRouteEndpoint 端点等值比较：忽略末尾斜杠（配置面两种写法都合法，
// 但域键必须按同一份口径算，否则"声明了配额却匹配不到"是静默的）。
func sameRouteEndpoint(a, b string) bool {
	return strings.TrimRight(strings.TrimSpace(a), "/") == strings.TrimRight(strings.TrimSpace(b), "/")
}

// isUpstreamConfigFailure E4：401/403（凭证）/404（模型准入）属配置故障，重试无意义。
// 判定只读类型化 StatusError 的 Code，不看文案子串（供应商改措辞即失灵）。
func isUpstreamConfigFailure(err error) (code int, ok bool) {
	var se *llm.StatusError
	if !errors.As(err, &se) {
		return 0, false
	}
	switch se.Code {
	case 401, 403, 404:
		return se.Code, true
	}
	return 0, false
}

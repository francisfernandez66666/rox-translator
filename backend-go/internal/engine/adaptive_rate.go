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
//
// ★ 方案 D：429 惩罚起点、jitter、域级并发上限都走 env（运维调参类，改它要重启进程可接受，
// 与 ADAPTIVE_MAX_INTERVAL_MS 同档；§四 口径 2）。
var adaptiveCtl = adaptive.New(adaptive.Config{
	MinInterval:  0,
	MaxInterval:  adaptiveMaxInterval(),
	AddStep:      10 * time.Millisecond,
	MulFactor:    2,
	PenaltyStart: adaptive429Start(),
	JitterPct:    adaptive429JitterPct(),
	MaxInflight:  adaptiveDomainMaxInflight(),
})

// envIntClamped 读整数型 env：非法/缺省返回 def，合法则钳到 [lo, hi]。
// ★ 收 0 的档位（jitter/并发）必须走这条——禁止用"n>0 才有效"的写法把 0 档在 env 上按不下去。
func envIntClamped(key string, def, lo, hi int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	if n < lo {
		n = lo
	}
	if n > hi {
		n = hi
	}
	return n
}

// adaptive429Start 首次 429 的惩罚起点（毫秒），默认 500，钳 10–5000（方案 D1）。
func adaptive429Start() time.Duration {
	ms := envIntClamped("ADAPTIVE_429_START_MS", 500, 10, 5000)
	return time.Duration(ms) * time.Millisecond
}

// adaptive429JitterPct 退避抖动百分比，默认 20，钳 0–50；0 是真实档位（不抖）。
func adaptive429JitterPct() int {
	return envIntClamped("ADAPTIVE_429_JITTER_PCT", 20, 0, 50)
}

// adaptiveDomainMaxInflight 域级并发上限，默认 2，钳 0–16；0 是真实档位（不限）。
func adaptiveDomainMaxInflight() int {
	return envIntClamped("ADAPTIVE_DOMAIN_MAX_INFLIGHT", 2, 0, 16)
}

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

// adaptiveEndpointSuffixes 是「同一个上游」的不同写法后缀。
// 只收 chat 端点：embedding 走另一条腿，且 Domain 还带 Model，不会被并域。
var adaptiveEndpointSuffixes = []string{"/chat/completions"}

// normalizeAdaptiveEndpoint 把同一上游的多种写法归一到**同一个域键**。
//
// ★ 方案 A（2026-12-13）：Wait 用的是配置里的 api_base（常见 `…/v1`），而 Observe 用的是
// StatusError 里的完整端点（`…/v1/chat/completions`）——两者落在两把不同的域键上，429 的
// 乘性减永远打不到后续请求，AIMD 结构在现网是空转。归一必须收在域键的**唯一构造点**
// （adaptiveDomainFromStatus）上，与 AGENTS §一·3「尺子只有一个出口」同形：
//
//	TrimSpace → 去尾斜杠 → 剥 chat 后缀 → 再去尾斜杠。
func normalizeAdaptiveEndpoint(s string) string {
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	for _, suf := range adaptiveEndpointSuffixes {
		if strings.HasSuffix(s, suf) {
			s = strings.TrimRight(strings.TrimSuffix(s, suf), "/")
			break
		}
	}
	return s
}

// adaptiveDomainFromStatus 算本请求的调速域（端点+模型+密钥短指纹）。
//
// ★ 复核缺口（2026-12-13 二次核验）：旧 Wait 只按 (endpoint, model) 查域、Observe 却按
// StatusError 的 KeyFP 记域——429 退避写进带指纹的那把域，下一次 Wait 查的是空指纹域，
// 于是乘性减**永远打不到后续请求**，AIMD 结构在现网是空转。这里统一为同一函数同一口径：
// 拨号前用明文 key 算指纹，失败后用 StatusError 的指纹（同源）覆盖；两者必须逐字相等。
//
// ★ 方案 A：入参与 se.Endpoint **两侧**都过 normalizeAdaptiveEndpoint，否则 base 与完整端点
// 仍是两把键（只归一其中一侧就是"改了一半"，变异体 M0499 专门覆盖这一形态）。
func adaptiveDomainFromStatus(endpoint, model, key string, err error) adaptive.Domain {
	d := adaptive.Domain{Endpoint: normalizeAdaptiveEndpoint(endpoint), Model: model, KeyFP: llm.KeyFingerprint(key)}
	var se *llm.StatusError
	if errors.As(err, &se) {
		d.Endpoint = normalizeAdaptiveEndpoint(se.Endpoint)
		d.Model = se.Model
		if se.KeyFingerprint != "" {
			d.KeyFP = se.KeyFingerprint
		}
	}
	return d
}

// adaptiveReviewDefaultRPM E2：复核档未声明配额时的保守默认（50 RPM ⇒ 1.2s 初始间隔）。
//
// ★ 方案 B5（2026-12-13）：常量改成方法，档位三级 **env ADAPTIVE_REVIEW_RPM ＞
// system_config `adaptive_review_rpm` ＞ 默认 50**，钳 0–6000。
//
// 为什么 0 是**真实档位**（0＝不做保守默认，回到"429 之前不限速"的回滚档）：
// 它和 `ticket_repair_max=0` 同族，是应急开关那一类。所以：
//   - env 侧**不许**走 envPositiveInt（那把 0 当非法回默认，这一档就永远按不下去），
//     改为 `strconv.Atoi` 且 `err == nil && n >= 0` 即有效，再 clampInt(n, 0, 6000)；
//   - 库侧**必须**走 ConfigIntAllowZero（ConfigInt 把 ≤0 读成"库里没表态"）；
//   - 负数是脏值＝"没表态"，往下一级落，**不许**夹成 0（那会把一次笔误静默变成回滚档）。
func (e *Engine) adaptiveReviewDefaultRPM() int {
	if v := strings.TrimSpace(os.Getenv("ADAPTIVE_REVIEW_RPM")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return clampInt(n, 0, 6000)
		}
	}
	if e != nil && e.St != nil {
		if n := e.St.ConfigIntAllowZero("adaptive_review_rpm", -1); n >= 0 {
			return clampInt(n, 0, 6000)
		}
	}
	return 50
}

// adaptiveTPMEnforceEnabled TPM 预算闸的开关（方案 C）：env ADAPTIVE_TPM_ENFORCE ＞
// system_config `adaptive_tpm_enforce` ＞ 默认开。关＝"只算不闸"（回滚档），
// 窗口与用量照旧入账，运维因此仍能读到"假如闸着会拦多少"（tpm_blocked 不涨）。
func adaptiveTPMEnforceEnabled(e *Engine) bool {
	if v := os.Getenv("ADAPTIVE_TPM_ENFORCE"); v != "" {
		if on, ok := parseSwitchBool(v); ok {
			return on
		}
	}
	if e != nil && e.St != nil {
		if v, err := e.St.GetConfig("adaptive_tpm_enforce"); err == nil && v != "" {
			if on, ok := parseSwitchBool(v); ok {
				return on
			}
		}
	}
	return true
}

// adaptiveWaitBefore 调用前按域等待；尊重 ctx deadline（总时限钳位）。
// key 是本次请求实际用的明文凭证，只用于算短指纹，绝不写日志/报告。
//
// 2026-12-13 第三轮收口：改为 Engine 方法，使开关能读 `system_config`
// （方案 §7.4「env > system_config」）。域初始间隔由声明配额（RPM）派生，
// defRPM 是"该域未声明配额"时的保守默认（复核档见 adaptiveReviewDefaultRPM()，
// 初翻/批量链传 0＝未声明就不节流，保持历史行为）。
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
//
// ★ 方案 L2/L3（2026-12-13）：401/403 是**凭证失效**，不调速、不乘性减——凭据坏了不会
// 因为退避而恢复，把间隔越推越长只会让后续请求更慢地撞同一面墙。这一档必须在
// `isServerError` **之前**（`isServerError` 刻意保留 401：它是多供应商降级链的判据，
// 见 engine.go 的 degradeErr；两个问题不同，不能用摘降级判据的办法治调速）。
// 5xx 日志按真实 Code 分档打印，避免"401/403 与 5xx"混成一行把运维支去抬超时。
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
	case isAuthErr(err):
		// ★ 凭证失效：只累加计数，间隔与下一次放行时间一字不动。
		code := 0
		var se *llm.StatusError
		if errors.As(err, &se) {
			code = se.Code
		}
		adaptiveCtl.ObserveAuthFailure(d)
		observability.Info(ctx, "自适应调速：凭证失效（不调速）", "code", code,
			"key", d.KeyFP, "endpoint", d.Endpoint, "model", d.Model)
	case isServerError(err):
		code := 0
		var se *llm.StatusError
		if errors.As(err, &se) {
			code = se.Code
		}
		iv := adaptiveCtl.ObserveServerError(d)
		observability.Info(ctx, "自适应调速：5xx 乘性减", "code", code, "endpoint", d.Endpoint,
			"model", d.Model, "key", d.KeyFP, "interval_ms", iv.Milliseconds())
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

// adaptiveRPMFor 查「这个端点+模型」声明的每分钟请求配额（未声明返回 0）。
//
// 优先级（★ 方案 B3，2026-12-13 改为**主档优先、候选次之**）：阶段卡**主档** ＞
// 阶段卡候选 ＞ 全局路由。运营在卡面主档填的那个数就是本档口径（旧形态主档没有
// RPM 字段，声明只能写在候选里，主档主模型因此无处声明配额）。
// 同一端点+模型配多把 Key 时各候选 RPM 相同（按账户声明），取第一个非零即可；
// 不同账户 RPM 不同是运营配置错误，不在这里纠偏。
func (e *Engine) adaptiveRPMFor(endpoint, model string) int {
	rpm, _ := e.adaptiveQuotaFor(endpoint, model)
	return rpm
}

// adaptiveTPMFor 查「这个端点+模型」声明的每分钟 token 配额（未声明返回 0）。
// 查找顺序与 adaptiveRPMFor 同一把尺子（主档 ＞ 候选 ＞ 路由），**禁止**两处各写一遍。
func (e *Engine) adaptiveTPMFor(endpoint, model string) int {
	_, tpm := e.adaptiveQuotaFor(endpoint, model)
	return tpm
}

// adaptiveQuotaFor 一次遍历同时取 rpm/tpm（两个读点共用同一套匹配规则）。
func (e *Engine) adaptiveQuotaFor(endpoint, model string) (rpm, tpm int) {
	if e == nil || model == "" || (e.St == nil && e.Cfg == nil) {
		return 0, 0
	}
	if e.St != nil {
		if raw, err := e.St.GetConfig("stage_models"); err == nil && raw != "" {
			var m config.StageModels
			if json.Unmarshal([]byte(raw), &m) == nil {
				for _, sm := range m {
					if sameRouteEndpoint(sm.APIBase, endpoint) && sm.Model == model && (sm.RPM > 0 || sm.TPM > 0) {
						return sm.RPM, sm.TPM
					}
					for _, c := range sm.Candidates {
						if sameRouteEndpoint(c.APIBase, endpoint) && c.Model == model && (c.RPM > 0 || c.TPM > 0) {
							return c.RPM, c.TPM
						}
					}
				}
			}
		}
	}
	for _, r := range e.liveLLM(context.Background()).Routes {
		if sameRouteEndpoint(r.APIBase, endpoint) && r.Model == model && (r.RPM > 0 || r.TPM > 0) {
			return r.RPM, r.TPM
		}
	}
	return 0, 0
}

// adaptiveTokenBudget 方案 C：TPM 预算闸。返回 false＝本次**不发请求**（调用方按一次
// 429 同档处理：跳过/回落），且不计乘性减——配额是"别打超"，不是"上游在拒"。
//
// 语义三档：
//   - tpm<=0 ⇒ 不闸（未声明，向后兼容；缺这一条会把全站限死）；
//   - 开关关（ADAPTIVE_TPM_ENFORCE=0）⇒ 不闸（只算不闸的回滚档）；
//   - est=0 ⇒ 只判当前窗是否已超（估算不出来时不做预算判定，宁放行不误拒）。
func (e *Engine) adaptiveTokenBudget(ctx context.Context, endpoint, model, key string, est int) bool {
	if !adaptiveRateLimitEnabled(e) || !adaptiveTPMEnforceEnabled(e) {
		return true
	}
	tpm := e.adaptiveTPMFor(endpoint, model)
	if tpm <= 0 {
		return true
	}
	d := adaptiveDomainFromStatus(endpoint, model, key, nil)
	if adaptiveCtl.AllowTokens(d, est, tpm) {
		return true
	}
	observability.Info(ctx, "自适应调速：TPM 预算已满，本轮跳过", "endpoint", d.Endpoint,
		"model", d.Model, "key", d.KeyFP, "tpm", tpm)
	return false
}

// adaptiveNoteTokens 方案 C：真用量入账（必须在 CallChat 返回之后调，职责与
// ObserveSuccess 分开——"调用成功"与"用了多少 token"是两件事，合成一处就要求
// 每条调用链都必须拿到 usage）。
func (e *Engine) adaptiveNoteTokens(endpoint, model, key string, n int) {
	if !adaptiveRateLimitEnabled(e) || n <= 0 {
		return
	}
	adaptiveCtl.ObserveTokens(adaptiveDomainFromStatus(endpoint, model, key, nil), n)
}

// errAdaptiveTPMBudget TPM 预算不足的哨兵错误（方案 C）。
//
// ★ 形态刻意做成 `*llm.StatusError`（Code=429），而不是自造一个错误类型：
// 本仓对"上游限流"已有五处既有分档（`reviewErrorReason` → `reviewRateLimited`、
// 批量链 `isRateLimited`、救援梯"限流不拆半"、`reviewDial` 的退避重拨、
// `isServerError` 的降级链），它们读的都是同一个类型化 429。
// 自造类型就要在这五处各加一条判据，那正是 AGENTS §一·11「多把尺子」的典型形态。
// 本闸**不发请求**，所以 `adaptiveObserve` 不会被调（`tpm_blocked` 已在 `AllowTokens` 里 +1）。
func errAdaptiveTPMBudget() error {
	return &llm.StatusError{Code: 429, Body: "adaptive tpm budget exhausted (local gate)"}
}

// adaptiveAcquire 拿域级并发槽（方案 D3）。返回的 release 必须 `defer` 调用；
// nil 表示不限/开关关（`Release` 对这两档本身也是 no-op，这里返回 nil 只为让调用点更短）。
//
// 阻塞等槽时被 ctx 取消即返回错误（不许把退避变成卡死，与 `Wait` 同一取向）。
func (e *Engine) adaptiveAcquire(ctx context.Context, endpoint, model, key string) (func(), error) {
	if !adaptiveRateLimitEnabled(e) {
		return nil, nil
	}
	d := adaptiveDomainFromStatus(endpoint, model, key, nil)
	if err := adaptiveCtl.Acquire(ctx, d); err != nil {
		return nil, err
	}
	return func() { adaptiveCtl.Release(d) }, nil
}

// adaptiveCallContext 方案 C：为**这一次** CallChat 装用量观察口，并把真用量记进
// 域的 60s token 窗口。返回的 finish/err 原样透传，调用方零改动。
//
// 为什么必须走 `llm.WithUsageProbe` 而不是估算：`in` 可以估（同一把 `ScriptTokens`），
// `out` 只有上游回执里才有；拿估算当账单就是 AGENTS §一·11 那族「两把尺子」。
func (e *Engine) adaptiveCallWithUsage(ctx context.Context, base, key, model string,
	messages []map[string]string, maxTokens int, hunyuan bool, temp float64) (string, string, error) {
	var out int64
	cctx := llm.WithUsageProbe(ctx, func(_, o int64) { out = o })
	content, finish, err := e.LLM.CallChat(cctx, base, key, model, messages, maxTokens, hunyuan, temp)
	e.adaptiveNoteTokens(base, model, key, int(out))
	return content, finish, err
}

// sameRouteEndpoint 端点等值比较：走 normalizeAdaptiveEndpoint（与域键同一把尺子）。
// 配置面常见两种写法（`…/v1` 与 `…/v1/chat/completions` 或尾斜杠），
// 域键必须按同一份口径算，否则"声明了配额却匹配不到"是静默的。
func sameRouteEndpoint(a, b string) bool {
	return normalizeAdaptiveEndpoint(a) == normalizeAdaptiveEndpoint(b)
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

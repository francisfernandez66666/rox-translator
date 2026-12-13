// ============ adaptive_rate.go · 工单150 §七 E3：自适应调速接线 ============
//
// 把 internal/adaptive 的 AIMD 控制器接到引擎真实并发点：
//   - reviewDial 复核调用前 Wait、429/5xx 后 Observe；
//   - 批量 callBatch 的重拨前 Wait、失败后 Observe；
//   - CallChatFallback 的 429 回调 Observe。
//
// 一条域（端点+模型+Key 指纹）一把控制器，互不拖累；开关 ADAPTIVE_RATE_LIMIT 关时全空转。
//
// 失败档区分见 §七 E4（同文件末）：404 模型准入失败 / 401 密钥失效属配置故障，fail-fast
// 走阶段内备用候选，绝不回落初翻模型掩盖。
// ============================================
package engine

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"translator/internal/adaptive"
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

func adaptiveMaxInterval() time.Duration {
	if v := strings.TrimSpace(os.Getenv("ADAPTIVE_MAX_INTERVAL_MS")); v != "" {
		if ms, err := strconv.Atoi(v); err == nil && ms > 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return 5 * time.Second
}

// adaptiveDomainFromStatus 从类型化 StatusError 取域；非类型化错误用空指纹（仍按端点/模型分组）。
func adaptiveDomainFromStatus(endpoint, model string, err error) adaptive.Domain {
	d := adaptive.Domain{Endpoint: endpoint, Model: model}
	var se *llm.StatusError
	if errors.As(err, &se) {
		d.Endpoint = se.Endpoint
		d.Model = se.Model
		d.KeyFP = se.KeyFingerprint
	}
	return d
}

// adaptiveWaitBefore 调用前按域等待；尊重 ctx deadline（总时限钳位）。
func adaptiveWaitBefore(ctx context.Context, endpoint, model string) error {
	if !adaptive.Enabled() {
		return nil
	}
	return adaptiveCtl.Wait(ctx, adaptive.Domain{Endpoint: endpoint, Model: model})
}

// adaptiveObserve 调用后按结果更新控制器。429 用 Retry-After，5xx 走乘性减。
func adaptiveObserve(ctx context.Context, endpoint, model string, err error) {
	if !adaptive.Enabled() {
		return
	}
	d := adaptiveDomainFromStatus(endpoint, model, err)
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

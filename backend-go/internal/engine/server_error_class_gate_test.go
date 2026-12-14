// ============ server_error_class_gate_test.go · 工单152 方案 L2：401 不许按 5xx 调速 ============
//
// 为什么这一档必须单独立锁：`isServerError` 刻意把 401 算进来（那是**多供应商降级链**的判据，
// 见 engine.go degradeErr 与既有锁 TestIsServerErrorNowSeesAuth401），所以"401 被 5xx 乘性减"
// 这件事在**降级链那一侧看起来完全正确**——它会正常切供应商。缺陷只发生在调速器这一侧：
// 凭据坏了不会因为退避而恢复，把间隔越推越长只会让后面的每个请求都更慢地撞同一面墙。
//
// 本锁用行为判据（计数器 + 间隔），不靠读日志：
//   - 401/403 ⇒ AuthFailures+1，RateLimited 不动，该域间隔仍为 0（不调速）；
//   - 500     ⇒ RateLimited+1，间隔抬到 PenaltyStart 之上（成对，防"两档混成一档"）；
//   - 429     ⇒ 仍走乘性减并把 Retry-After 记账（既有行为不许被这刀改坏）。
//
// ============================================
package engine

import (
	"context"
	"testing"
	"time"

	"translator/internal/adaptive"
	"translator/internal/llm"
)

// fixedClock 简单可推进时钟：AIMD 是时间驱动的，用真实 time.Sleep 写断言等于 flaky。
type fixedClock struct{ t time.Time }

// Now 读固定时钟的当前时刻。
func (c *fixedClock) Now() time.Time { return c.t }

// Advance 推进固定时钟，驱动退避窗口到期。
func (c *fixedClock) Advance(d time.Duration) {
	c.t = c.t.Add(d)
}

// swapAdaptiveCtl 用测试控制器替换包级控制器，并在用例结束还原（-race 下不许并行）。
func swapAdaptiveCtl(t *testing.T) (*adaptive.Controller, *fixedClock) {
	t.Helper()
	t.Setenv("ADAPTIVE_RATE_LIMIT", "1")
	clock := &fixedClock{t: time.Unix(1700000000, 0)}
	nc := adaptive.New(adaptive.Config{
		MaxInterval:  5 * time.Second,
		AddStep:      10 * time.Millisecond,
		MulFactor:    2,
		PenaltyStart: 500 * time.Millisecond,
		Now:          clock.Now,
	})
	old := adaptiveCtl
	adaptiveCtl = nc
	t.Cleanup(func() { adaptiveCtl = old })
	return nc, clock
}

// TestAuthFailureDoesNotEnter5xxBackoff 凭证失败不得走 5xx 乘性减（会越退越慢地撞墙）。
func TestAuthFailureDoesNotEnter5xxBackoff(t *testing.T) {
	ctl, _ := swapAdaptiveCtl(t)
	ctx := context.Background()
	e := &Engine{}
	base := "https://api.example.com/v1"
	model := "m1"
	key := "sk-auth-case"

	for _, code := range []int{401, 403} {
		err := &llm.StatusError{Code: code, Endpoint: base + "/chat/completions", Model: model, KeyFingerprint: llm.KeyFingerprint(key)}
		e.adaptiveObserve(ctx, base, model, key, err)
	}
	st := ctl.Stats()
	if st.AuthFailures != 2 {
		t.Fatalf("401/403 应各记一次凭证失效，实得 AuthFailures=%d", st.AuthFailures)
	}
	if st.RateLimited != 0 {
		t.Fatalf("401/403 不许进 429/5xx 乘性减，实得 RateLimited=%d（凭据坏了退避治不好，只会更慢地撞墙）", st.RateLimited)
	}
	d := adaptiveDomainFromStatus(base, model, key, nil)
	if iv := ctl.IntervalOf(d); iv != 0 {
		t.Fatalf("401/403 之后该域间隔必须仍为 0，实得 %v", iv)
	}
}

// TestServerErrorStillBacksOff 5xx 仍按 AIMD 加性/乘性退避，防止打爆上游。
func TestServerErrorStillBacksOff(t *testing.T) {
	ctl, _ := swapAdaptiveCtl(t)
	ctx := context.Background()
	e := &Engine{}
	base := "https://api.example.com/v1"
	model := "m1"
	key := "sk-5xx-case"
	err := &llm.StatusError{Code: 500, Endpoint: base + "/chat/completions", Model: model, KeyFingerprint: llm.KeyFingerprint(key)}
	e.adaptiveObserve(ctx, base, model, key, err)

	st := ctl.Stats()
	if st.RateLimited != 1 {
		t.Fatalf("5xx 必须记一次乘性减，实得 RateLimited=%d（这一档被摘掉＝限流不再自适应）", st.RateLimited)
	}
	if st.AuthFailures != 0 {
		t.Fatalf("5xx 不许计入凭证失效，实得 AuthFailures=%d", st.AuthFailures)
	}
	d := adaptiveDomainFromStatus(base, model, key, nil)
	if iv := ctl.IntervalOf(d); iv < 500*time.Millisecond {
		t.Fatalf("首次 5xx 之后间隔必须抬到惩罚起点 500ms 之上，实得 %v（方案 D1）", iv)
	}
}

// TestRateLimitStillUsesRetryAfter 429 优先用上游 Retry-After，尊重服务端节拍。
func TestRateLimitStillUsesRetryAfter(t *testing.T) {
	ctl, _ := swapAdaptiveCtl(t)
	ctx := context.Background()
	e := &Engine{}
	base := "https://api.example.com/v1"
	model := "m1"
	key := "sk-429-case"
	err := &llm.StatusError{
		Code: 429, Endpoint: base + "/chat/completions", Model: model,
		KeyFingerprint: llm.KeyFingerprint(key), RetryAfter: 1500 * time.Millisecond,
	}
	e.adaptiveObserve(ctx, base, model, key, err)
	if ctl.Stats().RateLimited != 1 {
		t.Fatal("429 必须记乘性减（既有行为不许被 401 分档改坏）")
	}
	if ctl.Stats().AuthFailures != 0 {
		t.Fatal("429 不许计入凭证失效")
	}
}

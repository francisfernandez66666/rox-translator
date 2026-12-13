package adaptive

import (
	"context"
	"testing"
	"time"
)

// TestAIMDMultiplicativeDecreaseAndAdditiveRecovery 验证 AIMD 的核心调速语义：
// 每次 429 令放行间隔乘性减半（收紧），每次成功令间隔加性回升（放松），
// 且收紧幅度始终大于单次放松幅度，避免限流域被成功样本过快"洗白"。
func TestAIMDMultiplicativeDecreaseAndAdditiveRecovery(t *testing.T) {
	t.Setenv("ADAPTIVE_RATE_LIMIT", "1")
	c := New(Config{MinInterval: 0, MaxInterval: 5 * time.Second, AddStep: 10 * time.Millisecond, MulFactor: 2})
	d := Domain{Endpoint: "https://gw/v1", Model: "m", KeyFP: "abc"}

	if got := c.IntervalOf(d); got != 0 {
		t.Fatalf("初始间隔应为 0，实得 %v", got)
	}
	// 429 ⇒ 乘性减（从 0 起时先取 AddStep 再 ×2 = 20ms）
	iv := c.ObserveRateLimit(d, 0)
	if iv != 20*time.Millisecond {
		t.Fatalf("首次 429 间隔应为 20ms，实得 %v", iv)
	}
	iv2 := c.ObserveRateLimit(d, 0)
	if iv2 != 40*time.Millisecond {
		t.Fatalf("第二次 429 应乘性减到 40ms，实得 %v", iv2)
	}
	// 成功 ⇒ 加性恢复 10ms
	c.ObserveSuccess(d)
	if got := c.IntervalOf(d); got != 30*time.Millisecond {
		t.Fatalf("成功后应加性恢复到 30ms，实得 %v", got)
	}
}

// TestAIMDRetryAfterWinsAndClamps 验证 Retry-After 响应头的优先级与总时限钳位：
// 上游明确告知的等待时长优先于本地 AIMD 区间，但当它超过配置的最大间隔时
// 必须被抬升而非截断（尊重上游），未超上限时不改写 AIMD 区间、只推后放行时间。
func TestAIMDRetryAfterWinsAndClamps(t *testing.T) {
	t.Setenv("ADAPTIVE_RATE_LIMIT", "1")
	c := New(Config{MaxInterval: 5 * time.Second, AddStep: 10 * time.Millisecond, MulFactor: 2})
	d := Domain{Endpoint: "e", Model: "m"}
	// Retry-After 超过 MaxInterval：区间被抬到 Retry-After（最高优先级）
	iv := c.ObserveRateLimit(d, 6500*time.Millisecond)
	if iv != 6500*time.Millisecond {
		t.Fatalf("超过 MaxInterval 的 Retry-After 应抬升区间，实得 %v", iv)
	}
	// Retry-After 未超 MaxInterval：不影响 AIMD 区间，但仍把放行时间推后。
	c.Reset(d)
	c.ObserveRateLimit(d, 0) // 20ms
	iv = c.ObserveRateLimit(d, 1500*time.Millisecond)
	if iv != 40*time.Millisecond {
		t.Fatalf("未超 MaxInterval 的 Retry-After 不应改变 AIMD 区间，实得 %v", iv)
	}
}

// TestAIMDDisabledIsNoop 验证 ADAPTIVE_RATE_LIMIT 关档时控制器完全空转：
// Observe 不改变任何域的间隔、Wait 立即返回，保证关档逐字节回到旧的固定退避行为。
func TestAIMDDisabledIsNoop(t *testing.T) {
	t.Setenv("ADAPTIVE_RATE_LIMIT", "0")
	c := New(Config{})
	d := Domain{Endpoint: "e", Model: "m"}
	c.ObserveRateLimit(d, 2*time.Second)
	if got := c.IntervalOf(d); got != 0 {
		t.Fatalf("关档时 Observe 必须空转，实得 %v", got)
	}
	if err := c.Wait(context.Background(), d); err != nil {
		t.Fatalf("关档时 Wait 必须立即返回，实得 %v", err)
	}
}

// TestAIMDWaitRespectsContextDeadline 验证自适应等待不会把工单拖死：
// 当调用方 context 的 deadline 早于退避窗口结束时，Wait 必须立即返回
// DeadlineExceeded，而不是卡满整个退避时长（总时限钳位）。
func TestAIMDWaitRespectsContextDeadline(t *testing.T) {
	t.Setenv("ADAPTIVE_RATE_LIMIT", "1")
	c := New(Config{MaxInterval: 5 * time.Second, AddStep: 10 * time.Millisecond})
	d := Domain{Endpoint: "e", Model: "m"}
	c.ObserveRateLimit(d, 2*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := c.Wait(ctx, d)
	if err != context.DeadlineExceeded {
		t.Fatalf("总时限钳位应返回 DeadlineExceeded，实得 %v", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatal("Wait 必须尊重 deadline，不能卡到退避窗口结束")
	}
}

// TestAIMDDomainsIndependent 验证调速域隔离：以 (api_base, model, key 指纹) 为键，
// 一个域撞 429 收紧后不得影响另一个域的间隔，避免不同账户/模型互相拖累。
func TestAIMDDomainsIndependent(t *testing.T) {
	t.Setenv("ADAPTIVE_RATE_LIMIT", "1")
	c := New(Config{MaxInterval: 5 * time.Second, AddStep: 10 * time.Millisecond})
	d1 := Domain{Endpoint: "e1", Model: "m"}
	d2 := Domain{Endpoint: "e2", Model: "m"}
	c.ObserveRateLimit(d1, 0)
	if c.IntervalOf(d1) == 0 || c.IntervalOf(d2) != 0 {
		t.Fatalf("各域必须独立：d1=%v d2=%v", c.IntervalOf(d1), c.IntervalOf(d2))
	}
}

// TestAIMDSeedFromDeclaredRPM 验证「声明配额 ⇒ 初始间隔」与「加性恢复不跌破声明档」。
//
// 旧控制器下限恒 0：既让「已知 50 RPM」的域在首次 429 前完全不限速（E2 要求按声明配额起），
// 又会让几十次成功后把限流域洗回不限速。两半都必须在同一条测试里判，只判前一半会漏掉后一半。
func TestAIMDSeedFromDeclaredRPM(t *testing.T) {
	t.Setenv("ADAPTIVE_RATE_LIMIT", "1")
	c := New(Config{MaxInterval: 5 * time.Second, AddStep: 10 * time.Millisecond, MulFactor: 2})
	d := Domain{Endpoint: "https://gw/v1", Model: "review", KeyFP: "abc"}

	c.Seed(d, 50) // 60s / 50 = 1.2s
	if got, want := c.IntervalOf(d), 1200*time.Millisecond; got != want {
		t.Fatalf("50 RPM 的初始间隔应为 %v，实得 %v", want, got)
	}
	// 加性恢复不许跌破声明档：连成功 200 次仍应停在 base。
	for i := 0; i < 200; i++ {
		c.ObserveSuccess(d)
	}
	if got, want := c.IntervalOf(d), 1200*time.Millisecond; got != want {
		t.Fatalf("加性恢复跌破声明配额（应 %v，实得 %v）⇒ 限流域会被成功样本洗白", want, got)
	}
	// 429 之后继续按乘性减，且 Seed 不许把它洗回初始值。
	c.ObserveRateLimit(d, 0)
	if iv := c.IntervalOf(d); iv <= 1200*time.Millisecond {
		t.Fatalf("429 后间隔应大于声明档，实得 %v", iv)
	}
	c.Seed(d, 10000) // 已有状态，Seed 必须 no-op
	if iv := c.IntervalOf(d); iv <= 1200*time.Millisecond {
		t.Fatalf("已有调速状态时 Seed 必须 no-op，实得 %v", iv)
	}
}

// TestAIMDSeedZeroRPMKeepsUnlimited 验证未声明配额（rpm<=0）时保持历史「不限速」行为。
// 向后兼容是这条腿的全部意义：没有配额声明的部署不许因为本批而突然被限速。
func TestAIMDSeedZeroRPMKeepsUnlimited(t *testing.T) {
	t.Setenv("ADAPTIVE_RATE_LIMIT", "1")
	c := New(Config{MaxInterval: 5 * time.Second, AddStep: 10 * time.Millisecond})
	d := Domain{Endpoint: "e", Model: "m"}
	c.Seed(d, 0)
	if got := c.IntervalOf(d); got != 0 {
		t.Fatalf("未声明配额时不应产生初始间隔，实得 %v", got)
	}
	if err := c.Wait(context.Background(), d); err != nil {
		t.Fatalf("未声明配额时 Wait 必须立即返回，实得 %v", err)
	}
}

// TestAIMDWaitReservesNextSlot 验证等待后预约下一格（令牌桶等价形态）。
// 只「等到点」不预约的话，并发请求会一起等到同一时刻再齐发，429 被摊成"每秒一波"。
func TestAIMDWaitReservesNextSlot(t *testing.T) {
	t.Setenv("ADAPTIVE_RATE_LIMIT", "1")
	c := New(Config{MaxInterval: 5 * time.Second, AddStep: 10 * time.Millisecond})
	d := Domain{Endpoint: "e", Model: "m"}
	c.Seed(d, 100) // 600ms
	if err := c.Wait(context.Background(), d); err != nil {
		t.Fatalf("首格应立即可用，实得 %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := c.Wait(ctx, d); err == nil {
		t.Fatal("第二格应被预约（同域并发不得齐发）")
	}
	if st := c.Stats(); st.RateLimited != 0 {
		t.Fatalf("等待不是 429，不应计入 rate_limited，实得 %d", st.RateLimited)
	}
}

// TestParseEnvDuration 验证毫秒环境变量的解析口径：合法数字按毫秒读取，
// 非法/缺省值回落到给定的默认时长，杜绝脏配置把退避窗口设成 0 或负数。
func TestParseEnvDuration(t *testing.T) {
	t.Setenv("ADAPTIVE_TEST_MS", "1500")
	if got := parseEnvDuration("ADAPTIVE_TEST_MS", time.Second); got != 1500*time.Millisecond {
		t.Fatalf("ms 解析错，实得 %v", got)
	}
	t.Setenv("ADAPTIVE_TEST_MS", "bad")
	if got := parseEnvDuration("ADAPTIVE_TEST_MS", time.Second); got != time.Second {
		t.Fatalf("非法值应回落默认，实得 %v", got)
	}
}

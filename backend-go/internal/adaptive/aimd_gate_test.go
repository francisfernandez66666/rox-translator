// ============ aimd_gate_test.go · 工单152 方案 C/D：限流本体 ============
//
// 这一份锁盯四件"看起来在工作、其实没生效"的形态（都是现网踩过的同族）：
//  1. 首次 429 只退 20ms（AddStep×2）⇒ 要撞 ~9 次才接近上限（方案 D1 惩罚起点）；
//  2. Retry-After/乘性减后的放行时刻没有抖动 ⇒ 多实例在同一毫秒齐发（方案 D2）；
//  3. 域级并发没有上限 ⇒ 一个域的 429 把整批请求同时打回（方案 D3）；
//  4. TPM 只"记账"不"判定" ⇒ 声明了配额也照样超额（方案 C）。
//
// 另加一条：**凭证失效不许动间隔**（方案 L2 的控制器半边）。
//
// 时钟一律走 Config.Now 注入（方案 D 明确要求），全部用例不 sleep 真实时间。
// ============================================
package adaptive

import (
	"context"
	"errors"
	"testing"
	"time"
)

// newTestCtl 造一个可注入时钟/配置的控制器，便于确定性复现退避。
func newTestCtl(t *testing.T, mut func(*Config)) (*Controller, *fakeClock) {
	t.Helper()
	t.Setenv("ADAPTIVE_RATE_LIMIT", "1")
	clk := &fakeClock{t: time.Unix(1700000000, 0)}
	cfg := Config{
		MaxInterval:  time.Second,
		AddStep:      10 * time.Millisecond,
		MulFactor:    2,
		PenaltyStart: 500 * time.Millisecond,
		Now:          clk.Now,
	}
	if mut != nil {
		mut(&cfg)
	}
	return New(cfg), clk
}

// fakeClock 可控假时钟：不用真实 sleep，测试才能稳定又快。
type fakeClock struct{ t time.Time }

// Now 读假时钟当前时刻。
func (c *fakeClock) Now() time.Time { return c.t }

// Advance 把假时钟推进 d，触发过期/退避判据。
func (c *fakeClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

// dom 造一个测试域（固定端点与指纹，仅模型名不同）。
func dom(s string) Domain { return Domain{Endpoint: "https://x/v1", Model: s, KeyFP: "fp"} }

// TestFirst429JumpsToPenaltyStart 方案 D1：首次 429 必须直接跨到惩罚起点（不再要 9 次才收敛）。
func TestFirst429JumpsToPenaltyStart(t *testing.T) {
	c, clk := newTestCtl(t, nil)
	d := dom("m")
	iv := c.ObserveRateLimit(d, 0)
	if iv != 500*time.Millisecond {
		t.Fatalf("首次 429 后间隔 = %v，want 500ms（惩罚起点没生效 ⇒ 要撞 ~9 次 429 才接近上限）", iv)
	}
	if got := c.next[d.Key()].Sub(clk.Now()); got < 400*time.Millisecond {
		t.Fatalf("下次放行时刻只推后了 %v（应≈500ms）——惩罚起点没落到 next 上", got)
	}
	// 第二次必须乘性减到 1s（上限 1s 时封顶）。
	if iv2 := c.ObserveRateLimit(d, 0); iv2 != time.Second {
		t.Fatalf("第二次 429 后间隔 = %v，want 1s（乘性减/封顶不对）", iv2)
	}
}

// TestPenaltyStartZeroKeepsLegacyBehavior 0 档＝回滚到旧口径（AddStep×MulFactor=20ms），env 上要能真按到 0。
func TestPenaltyStartZeroKeepsLegacyBehavior(t *testing.T) {
	c, _ := newTestCtl(t, func(cfg *Config) { cfg.PenaltyStart = 0 })
	if iv := c.ObserveRateLimit(dom("m"), 0); iv != 20*time.Millisecond {
		t.Fatalf("PenaltyStart=0 时应退回旧口径 AddStep×MulFactor(20ms)，实得 %v（回滚档被写死就回不去）", iv)
	}
}

// TestJitterStaysWithinBounds 方案 D2：抖动只许 ±JitterPct%，且 0 时必须不抖。
func TestJitterStaysWithinBounds(t *testing.T) {
	c, clk := newTestCtl(t, func(cfg *Config) { cfg.MaxInterval = 10 * time.Second; cfg.JitterPct = 20 })
	d := dom("jitter")
	for i := 0; i < 200; i++ {
		before := clk.Now()
		iv := c.ObserveRateLimit(d, 0)
		delay := c.next[d.Key()].Sub(before)
		lo := time.Duration(float64(iv) * 0.79)
		hi := time.Duration(float64(iv) * 1.21)
		if delay < lo || delay > hi {
			t.Fatalf("第 %d 轮抖动越界：iv=%v delay=%v（应在 [%v,%v]）", i, iv, delay, lo, hi)
		}
		// 推进到这一格放行时刻之后，让下一轮重新落在未来。
		clk.Advance(delay + time.Millisecond)
	}
	// 0 档：逐字等于间隔（回滚档）。
	c0, clk0 := newTestCtl(t, func(cfg *Config) { cfg.JitterPct = 0 })
	if iv := c0.ObserveRateLimit(dom("noj"), 0); c0.next[dom("noj").Key()].Sub(clk0.Now()) != iv {
		t.Fatal("JitterPct=0 时放行时刻必须逐字等于 now+iv（不该有抖动）")
	}
}

// TestSeedUsesInjectedClockAndFloorSeed 初始化间隔走注入时钟，且加性恢复不许掉回 0。
func TestSeedUsesInjectedClockAndFloorSeed(t *testing.T) {
	c, clk := newTestCtl(t, nil)
	d := dom("seed")
	c.Seed(d, 60) // 1s
	if c.IntervalOf(d) != time.Second {
		t.Fatalf("Seed(60rpm) 初始间隔 = %v，want 1s", c.IntervalOf(d))
	}
	if !c.next[d.Key()].Equal(clk.Now()) {
		t.Fatalf("Seed 的首次放行时刻必须用注入时钟（got %v want %v）", c.next[d.Key()], clk.Now())
	}
	for i := 0; i < 100; i++ {
		c.ObserveSuccess(d)
	}
	if c.IntervalOf(d) != time.Second {
		t.Fatalf("100 次成功后间隔掉到 %v（应停在声明配额派生的 1s 地板）——「50 RPM」会被成功洗成不限速", c.IntervalOf(d))
	}
}

// TestObserveAuthFailureLeavesBackoffUntouched 方案 L2：凭证失效只累加计数。
func TestObserveAuthFailureLeavesBackoffUntouched(t *testing.T) {
	c, _ := newTestCtl(t, nil)
	d := dom("auth")
	c.Seed(d, 30) // 2s
	ivBefore := c.IntervalOf(d)
	nextBefore := c.next[d.Key()]
	for i := 0; i < 5; i++ {
		c.ObserveAuthFailure(d)
	}
	if c.IntervalOf(d) != ivBefore || !c.next[d.Key()].Equal(nextBefore) {
		t.Fatal("ObserveAuthFailure 不许改间隔/放行时刻（凭据坏了退避治不好）")
	}
	if st := c.Stats(); st.AuthFailures != 5 || st.RateLimited != 0 {
		t.Fatalf("AuthFailures=%d RateLimited=%d，want 5/0", st.AuthFailures, st.RateLimited)
	}
}

// TestDomainInflightGate 方案 D3：并发闸上限生效、可取消、0＝不限。
func TestDomainInflightGate(t *testing.T) {
	c, _ := newTestCtl(t, func(cfg *Config) { cfg.MaxInflight = 2 })
	d := dom("inflight")
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := c.Acquire(ctx, d); err != nil {
			t.Fatalf("第 %d 个槽位应可获取：%v", i+1, err)
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 60*time.Millisecond)
	defer cancel()
	if err := c.Acquire(cctx, d); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("满槽时应被 ctx 超时打断，实得 %v（不许把限流变成卡死）", err)
	}
	c.Release(d)
	if err := c.Acquire(ctx, d); err != nil {
		t.Fatalf("释放一个槽后应可再获取：%v", err)
	}
	// 0 档＝不限（回滚档）。
	c0, _ := newTestCtl(t, func(cfg *Config) { cfg.MaxInflight = 0 })
	for i := 0; i < 20; i++ {
		if err := c0.Acquire(ctx, d); err != nil {
			t.Fatalf("MaxInflight=0 时必须不限并发：%v", err)
		}
	}
}

// TestTPMBudgetBlocksAndResets 方案 C：预算判定/入账/窗过期/拦截计数。
func TestTPMBudgetBlocksAndResets(t *testing.T) {
	c, clk := newTestCtl(t, nil)
	d := dom("tpm")
	if !c.AllowTokens(d, 100, 1000) {
		t.Fatal("窗口内首次预算判定必须放行")
	}
	c.ObserveTokens(d, 900)
	if c.TpmUsed(d) != 900 {
		t.Fatalf("ObserveTokens 入账后 used=%d want 900", c.TpmUsed(d))
	}
	if c.AllowTokens(d, 200, 1000) {
		t.Fatal("900+200 > 1000 时必须拦截（只记账不判定＝声明了 TPM 也照样超额）")
	}
	if c.Stats().TpmBlocked != 1 {
		t.Fatalf("拦截必须计数，实得 TpmBlocked=%d", c.Stats().TpmBlocked)
	}
	// 窗口（60s）过期后重置。
	clk.Advance(61 * time.Second)
	if !c.AllowTokens(d, 200, 1000) {
		t.Fatal("窗口过期后必须重新放行（窗不过期＝一次超额永久卡死）")
	}
	if c.TpmUsed(d) != 0 {
		t.Fatalf("窗口过期应重置 used，实得 %d", c.TpmUsed(d))
	}
	// tpm<=0 ⇒ 未声明，不闸（向后兼容）。
	if !c.AllowTokens(d, 1<<30, 0) {
		t.Fatal("tpm<=0（未声明）时必须不闸——向后兼容档")
	}
}

// TestStatsDomainsCountsLiveState 方案 A5：Domains 是当前有状态的域数。
func TestStatsDomainsCountsLiveState(t *testing.T) {
	c, _ := newTestCtl(t, nil)
	if c.Stats().Domains != 0 {
		t.Fatal("新控制器应无域")
	}
	c.Seed(dom("a"), 60)
	c.ObserveRateLimit(dom("b"), 0)
	if got := c.Stats().Domains; got != 2 {
		t.Fatalf("Domains=%d want 2（日志/看板据此判域键是否真建起来）", got)
	}
	c.Reset(dom("a"))
	if got := c.Stats().Domains; got != 1 {
		t.Fatalf("Reset 后 Domains=%d want 1", got)
	}
}

// TestDisabledControllerIsInert 开关关掉时逐字回到旧行为（Wait 立即返回、不记任何量）。
func TestDisabledControllerIsInert(t *testing.T) {
	t.Setenv("ADAPTIVE_RATE_LIMIT", "0")
	clk := &fakeClock{t: time.Unix(1700000000, 0)}
	c := New(Config{MaxInterval: time.Second, AddStep: 10 * time.Millisecond, MulFactor: 2, PenaltyStart: 500 * time.Millisecond, Now: clk.Now})
	d := Domain{Endpoint: "https://x/v1", Model: "off", KeyFP: "fp"}
	if iv := c.ObserveRateLimit(d, 2*time.Second); iv != 0 {
		t.Fatalf("关闭档不许产生间隔，实得 %v", iv)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := c.Wait(ctx, d); err != nil {
		t.Fatalf("关闭档 Wait 必须立即返回 nil，实得 %v", err)
	}
	if st := c.Stats(); st.RateLimited != 0 || st.AuthFailures != 0 || st.Domains != 0 {
		t.Fatalf("关闭档不许累计任何观测：%+v", st)
	}
}

// ============ adaptive/aimd.go · 工单150 §七 E2：429 自适应调速控制器 ============
//
// 背景（现网实测 2026-12-12）：复核模型网关一轮 25s 内 41 条 429，旧对策是固定 300ms
// 起步错峰 + 固定 3s 重拨——既不会按上游压力降速，也不会在压力缓解后恢复，且日志无域标签
// 无法定位是哪把 Key/哪个模型被限。用户裁决：**429 应按接口状态自适应调整请求速率，
// 不是换初翻模型**（换模型不释放原上游配额）。
//
// 设计（AIMD，加性增/乘性减，TCP 同源）：
//   - 每个域（api_base + model + key 指纹）一把独立控制器，互不拖累；
//   - 429/5xx ⇒ 乘性减（interval ×β，默认 β=2）；成功 ⇒ 加性增（interval −α，默认 α=10ms）；
//   - Retry-After 响应头优先：直接把该域的下一次放行时间推到 Retry-After 之后；
//   - 总时限钳位：等待时长超过调用方剩余 deadline 时立即放弃，不把"退避"变成"卡死"；
//   - 开关 ADAPTIVE_RATE_LIMIT=0 关闭：Wait 立即返回、Observe 空转（回滚逐字等价）。
//
// 纯内存、请求级共享（进程单例由调用方持有），不引入跨实例状态——调速是本机并发控制，
// 跨实例由上游配额与既有日计数负责。锁内只做常数时间算术，不持锁等待。
//
// ★ 2026-12-13 工单152 批（方案 C/D/L）：新增 TPM 滚动窗口、域级并发闸、429 惩罚起点与
// jitter、凭证失效观测档；并引入 Config.Now 时钟注入缝——AIMD 是时间驱动的，用真实
// time.Sleep 写断言等于把用例变成 flaky（方案 D 批「时钟注入缝缺口」）。
// ============================================
package adaptive

import (
	"context"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Domain 一把控制器的作用域（端点+模型+密钥指纹）。
type Domain struct {
	Endpoint string
	Model    string
	KeyFP    string // 密钥指纹，不是明文
}

// Key 稳定字符串键（供 map 与日志）。
// ★ 方案 A：域键保持原样（Endpoint|Model|KeyFP），只要求进来的 Endpoint 已被归一
// （由 engine.adaptiveDomainFromStatus 统一处理）。
func (d Domain) Key() string { return d.Endpoint + "|" + d.Model + "|" + d.KeyFP }

// Config 控制器参数；零值字段走默认值。
type Config struct {
	MinInterval time.Duration // 最小请求间隔（默认 0，即不限速）
	MaxInterval time.Duration // 最大退避间隔（默认 5s）
	AddStep     time.Duration // 成功加性恢复步长（默认 10ms）
	MulFactor   float64       // 失败乘性减因子（默认 2.0）

	// ★ 方案 D：时间驱动控制器必须可注入时钟，否则断言只能用真实 Sleep（flaky）。
	// nil ⇒ 生产用 time.Now，行为逐字等价。
	Now func() time.Time

	// ★ 方案 D1：首次 429（无 Retry-After）的惩罚起点。
	// 旧形态 iv<=0 时取 AddStep(10ms) 再 ×2 ⇒ 首个 429 只退 20ms，要 ~9 次 429 才接近上限。
	// 0 ⇒ 退回 AddStep（回滚到旧口径）。
	PenaltyStart time.Duration

	// ★ 方案 D2：next 上的 ±百分比随机抖动，防多实例/多协程在同一毫秒对齐。
	// 0 ⇒ 不抖（回滚档）。
	JitterPct int

	// ★ 方案 D3：域级并发上限。0 ⇒ 不限（回滚档）。
	MaxInflight int
}

// Controller 进程级 AIMD 控制器集合（并发安全）。
type Controller struct {
	mu   sync.Mutex
	cfg  Config
	now  func() time.Time
	next map[string]time.Time     // 域 → 下一次放行时间
	iv   map[string]time.Duration // 域 → 当前间隔
	// base 域 → 由声明配额派生出的初始间隔（RPM 下限）。
	// 加性恢复只能回到这一档，不能一路回到 0——否则「声明 50 RPM」会被几十次成功
	// 悄悄洗成不限速，下一次高峰又整片 429（E2「上限不超过声明配额」的反向）。
	base map[string]time.Duration

	// ★ 方案 D3：域级在途计数（Acquire/Release 维护）。
	inflight map[string]int

	// ★ 方案 C：按域滚动 60s 的 token 窗口。只做预算判定与入账，不做阻塞等待
	// （TPM 窗口最长 60s，睡在里面会把整单拖穿——AGENTS §一·12「等待要能止损」）。
	tokUsed map[string]int
	tokWin  map[string]time.Time

	// 进程级观测计数（/metrics 与排障日志共用，不参与调速决策）。
	// 为什么不落日志单靠日志：429 是突发型，单条日志会被采样丢掉，只有累计量
	// 能在「限流开始变多」那天被看板看见（口径同 llm 的 prompt_over_threshold）。
	rateLimited  int64 // 429 观测次数（每次乘性减记 1）
	waitMs       int64 // 真等待毫秒合计
	waitCount    int64 // 真等待次数
	authFailures int64 // ★ 方案 L2：401/403 凭证失效次数（不调速，只观测）
	tpmBlocked   int64 // ★ 方案 C：TPM 预算拦截次数
}

// Stats 自适应调速累计观测（进程级，单调递增；Domains 是瞬时值）。
type Stats struct {
	RateLimited  int64
	WaitMs       int64
	WaitCount    int64
	Domains      int   // ★ 方案 A5：当前有状态的域数（len(next)）
	AuthFailures int64 // ★ 方案 L2
	TpmBlocked   int64 // ★ 方案 C
}

// Seed 按声明配额给域一个初始间隔（60s / rpm），只在该域还没有状态时生效。
//
// 为什么初始值必须来自声明配额：旧控制器下限恒 0，首次 429 之前完全不限速，
// 于是「复核账户 50 RPM」这种已知配额也要先撞一轮限流才收敛（E2）。
// rpm<=0 表示未声明，不做任何事（保持历史「不限速」行为，向后兼容）。
func (c *Controller) Seed(d Domain, rpm int) {
	if c == nil || !Enabled() || rpm <= 0 {
		return
	}
	iv := time.Duration(float64(time.Minute) / float64(rpm))
	if iv <= 0 {
		return
	}
	if iv > c.cfg.MaxInterval {
		iv = c.cfg.MaxInterval
	}
	k := d.Key()
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.base[k]; ok {
		return // 已有状态（可能是 429 之后），不许用初始值把它洗回去
	}
	c.base[k] = iv
	c.iv[k] = iv
	// 首个请求立即放行；节拍由后续 ObserveSuccess 与 Wait 的预约推进。
	if _, ok := c.next[k]; !ok {
		c.next[k] = c.now()
	}
}

// New 建控制器；cfg 零值字段填默认。
func New(cfg Config) *Controller {
	if cfg.MaxInterval <= 0 {
		cfg.MaxInterval = 5 * time.Second
	}
	if cfg.AddStep <= 0 {
		cfg.AddStep = 10 * time.Millisecond
	}
	if cfg.MulFactor <= 1 {
		cfg.MulFactor = 2
	}
	if cfg.MinInterval < 0 {
		cfg.MinInterval = 0
	}
	if cfg.PenaltyStart < 0 {
		cfg.PenaltyStart = 0
	}
	if cfg.JitterPct < 0 {
		cfg.JitterPct = 0
	}
	if cfg.JitterPct > 50 {
		cfg.JitterPct = 50
	}
	if cfg.MaxInflight < 0 {
		cfg.MaxInflight = 0
	}
	if cfg.MaxInflight > 16 {
		cfg.MaxInflight = 16
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Controller{
		cfg:      cfg,
		now:      now,
		next:     map[string]time.Time{},
		iv:       map[string]time.Duration{},
		base:     map[string]time.Duration{},
		inflight: map[string]int{},
		tokUsed:  map[string]int{},
		tokWin:   map[string]time.Time{},
	}
}

// Enabled 总开关（env ADAPTIVE_RATE_LIMIT，默认开；0/off/false 关闭）。
func Enabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("ADAPTIVE_RATE_LIMIT")))
	switch v {
	case "0", "off", "false":
		return false
	}
	return true
}

// Wait 在该域的下一次放行时间之前等待；尊重 ctx 取消/deadline。
// 关闭开关或域未退避时立即返回 nil。
//
// ★ 2026-12-13 补腿（E2 令牌桶的等价形态）：等待后**预约下一格**（next += 当前间隔），
// 否则并发请求会一起等到同一个时刻再齐发，429 只被摊到"每秒一波"而不是被真正限速。
// 未声明配额且从未 429 的域 iv=0 ⇒ 仍是立即放行，与改造前逐字等价。
func (c *Controller) Wait(ctx context.Context, d Domain) error {
	if c == nil || !Enabled() {
		return nil
	}
	k := d.Key()
	c.mu.Lock()
	when := c.next[k]
	iv := c.iv[k]
	if !when.IsZero() {
		now := c.now()
		slot := when
		if slot.Before(now) {
			slot = now
		}
		// 预约下一格：即使本次因 ctx 取消没有放行，也不把"这段时间"重复让给下一个请求
		//（宁可偶发多退一次，也不要把同一窗口放给一批并发请求——那正是 429 的来源）。
		if iv > 0 {
			c.next[k] = slot.Add(iv)
		}
	}
	c.mu.Unlock()
	if when.IsZero() {
		return nil
	}
	delay := when.Sub(c.now())
	if delay <= 0 {
		return nil
	}
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-t.C:
		c.noteWait(delay)
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// noteWait 记一笔真等待（/metrics 用）。
func (c *Controller) noteWait(d time.Duration) {
	c.mu.Lock()
	c.waitMs += d.Milliseconds()
	c.waitCount++
	c.mu.Unlock()
}

// Stats 读累计观测快照。
func (c *Controller) Stats() Stats {
	if c == nil {
		return Stats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return Stats{
		RateLimited:  c.rateLimited,
		WaitMs:       c.waitMs,
		WaitCount:    c.waitCount,
		Domains:      len(c.next),
		AuthFailures: c.authFailures,
		TpmBlocked:   c.tpmBlocked,
	}
}

// ObserveSuccess 成功一次：间隔加性恢复（interval − AddStep，下限 MinInterval），同时把
// 下一次放行时间设为 now + 恢复后的间隔（保持节拍）。
func (c *Controller) ObserveSuccess(d Domain) {
	if c == nil || !Enabled() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	k := d.Key()
	iv := c.iv[k] - c.cfg.AddStep
	// 加性恢复的下限＝声明配额派生的初始间隔（base）与 MinInterval 的较大者。
	// 没有这一档，「50 RPM」会在几十次成功后被洗成不限速。
	floor := c.cfg.MinInterval
	if b := c.base[k]; b > floor {
		floor = b
	}
	if iv < floor || iv < 0 {
		iv = floor
	}
	c.iv[k] = iv
	if iv > 0 {
		c.next[k] = c.now().Add(iv)
	} else {
		delete(c.next, k)
	}
}

// ObserveAuthFailure 凭证失效（401/403）：**只累加计数，间隔与下一次放行时间一字不动**。
//
// ★ 方案 L2：401 不该被当成"5xx 乘性减"——凭据坏了不会因为退避而恢复，把间隔越推越长
// 只会让后续请求更慢地撞同一面墙（方向反了）。`isServerError` 仍保留 401（那是多供应商
// 降级链的判据，见 engine.go degradeErr），调速器这一侧另开一档排在它之前。
func (c *Controller) ObserveAuthFailure(d Domain) {
	if c == nil || !Enabled() {
		return
	}
	c.mu.Lock()
	c.authFailures++
	c.mu.Unlock()
}

// ObserveRateLimit 429：乘性减；RetryAfter>0 时直接把放行时间推到 now+RetryAfter。
// 返回本域新的退避间隔（供日志/断言）。
func (c *Controller) ObserveRateLimit(d Domain, retryAfter time.Duration) time.Duration {
	if c == nil || !Enabled() {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	k := d.Key()
	c.rateLimited++
	iv := c.iv[k]
	if iv <= 0 {
		// ★ 方案 D1：惩罚起点抬档。首次 429 直接跨到 PenaltyStart（默认 500ms），
		// 而不是 AddStep(10ms)×2=20ms——旧形态要 ~9 次 429 才接近上限。
		if c.cfg.PenaltyStart > 0 {
			iv = c.cfg.PenaltyStart
			if iv > c.cfg.MaxInterval {
				iv = c.cfg.MaxInterval
			}
		} else {
			// 回滚档（PenaltyStart 未配）逐字保留旧语义：先取 AddStep 再乘性减一次。
			iv = time.Duration(float64(c.cfg.AddStep) * c.cfg.MulFactor)
		}
	} else {
		next := time.Duration(float64(iv) * c.cfg.MulFactor)
		if next > c.cfg.MaxInterval {
			next = c.cfg.MaxInterval
		}
		if next < c.cfg.MinInterval {
			next = c.cfg.MinInterval
		}
		iv = next
	}
	if iv < c.cfg.MinInterval {
		iv = c.cfg.MinInterval
	}
	c.iv[k] = iv
	// 默认放行时间＝now + 抖动后的间隔。
	when := c.now().Add(c.jittered(iv))
	if retryAfter > 0 {
		when = c.now().Add(retryAfter)
		if retryAfter > c.cfg.MaxInterval {
			c.iv[k] = retryAfter // Retry-After 优先级最高，允许超过 MaxInterval
		}
	}
	c.next[k] = when
	return c.iv[k]
}

// jittered 给间隔加 ±JitterPct% 的随机抖动（方案 D2）。
// 多实例/多协程不共享状态，jitter 是唯一廉价的去同步手段。
func (c *Controller) jittered(d time.Duration) time.Duration {
	if d <= 0 || c.cfg.JitterPct <= 0 {
		return d
	}
	pct := float64(c.cfg.JitterPct) / 100.0
	// rand.Float64()∈[0,1) ⇒ 系数 ∈[1-pct, 1+pct)
	offset := (rand.Float64()*2 - 1) * pct
	return time.Duration(float64(d) * (1 + offset))
}

// ObserveServerError 5xx 与 429 同档乘性减（无 Retry-After）。
func (c *Controller) ObserveServerError(d Domain) time.Duration {
	return c.ObserveRateLimit(d, 0)
}

// AllowTokens ★ 方案 C：按域滚动 60s 的 token 预算判定。
//
// 语义：tpm<=0 ⇒ 不闸（未声明，向后兼容）；窗口过期则重置；used+est>tpm 返回 false。
// 返回 false 时调用方**不发请求**（等价于一次 429，走同一条"跳过/回落"分支）。
// 不做阻塞等待：TPM 窗口最长 60s，睡在里面会把整单拖穿。
func (c *Controller) AllowTokens(d Domain, est, tpm int) bool {
	if c == nil || !Enabled() || tpm <= 0 {
		return true
	}
	if est < 0 {
		est = 0
	}
	k := d.Key()
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if win, ok := c.tokWin[k]; !ok || now.Sub(win) >= time.Minute {
		c.tokWin[k] = now
		c.tokUsed[k] = 0
	}
	if c.tokUsed[k]+est > tpm {
		c.tpmBlocked++
		return false
	}
	return true
}

// ObserveTokens ★ 方案 C：真用量入账（窗口过期则重置后累加）。
func (c *Controller) ObserveTokens(d Domain, n int) {
	if c == nil || !Enabled() || n <= 0 {
		return
	}
	k := d.Key()
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if win, ok := c.tokWin[k]; !ok || now.Sub(win) >= time.Minute {
		c.tokWin[k] = now
		c.tokUsed[k] = 0
	}
	c.tokUsed[k] += n
}

// TpmUsed 读某域当前窗口已用 token（观测/测试用）。
func (c *Controller) TpmUsed(d Domain) int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tokUsed[d.Key()]
}

// Acquire ★ 方案 D3：域级并发闸。上限 MaxInflight，0=不限。
// 阻塞等槽时被 ctx 取消即返回错误（不许把退避变成卡死，与 Wait 同一取向）。
func (c *Controller) Acquire(ctx context.Context, d Domain) error {
	if c == nil || !Enabled() || c.cfg.MaxInflight <= 0 {
		return nil
	}
	k := d.Key()
	for {
		c.mu.Lock()
		if c.inflight[k] < c.cfg.MaxInflight {
			c.inflight[k]++
			c.mu.Unlock()
			return nil
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Release ★ 方案 D3：释放一个域级并发槽（与 Acquire 必须成对）。
func (c *Controller) Release(d Domain) {
	if c == nil || !Enabled() || c.cfg.MaxInflight <= 0 {
		return
	}
	k := d.Key()
	c.mu.Lock()
	if c.inflight[k] > 0 {
		c.inflight[k]--
	}
	c.mu.Unlock()
}

// Reset 清空某域状态（配置热切换/测试用）。
func (c *Controller) Reset(d Domain) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	k := d.Key()
	delete(c.next, k)
	delete(c.iv, k)
	delete(c.base, k)
	delete(c.inflight, k)
	delete(c.tokUsed, k)
	delete(c.tokWin, k)
}

// IntervalOf 读某域当前间隔（观测/测试用，不持锁等待）。
func (c *Controller) IntervalOf(d Domain) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.iv[d.Key()]
}

// parseEnvDuration 读取时长型 env（供调用方解析 ADAPTIVE_MAX_INTERVAL 等），非法回落 def。
func parseEnvDuration(key string, def time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	if ms, err := strconv.Atoi(v); err == nil && ms >= 0 {
		return time.Duration(ms) * time.Millisecond
	}
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return d
	}
	return def
}

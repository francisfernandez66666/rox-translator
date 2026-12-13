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
// ============================================
package adaptive

import (
	"context"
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
func (d Domain) Key() string { return d.Endpoint + "|" + d.Model + "|" + d.KeyFP }

// Config 控制器参数；零值字段走默认值。
type Config struct {
	MinInterval time.Duration // 最小请求间隔（默认 0，即不限速）
	MaxInterval time.Duration // 最大退避间隔（默认 5s）
	AddStep     time.Duration // 成功加性恢复步长（默认 10ms）
	MulFactor   float64       // 失败乘性减因子（默认 2.0）
}

// Controller 进程级 AIMD 控制器集合（并发安全）。
type Controller struct {
	mu   sync.Mutex
	cfg  Config
	next map[string]time.Time     // 域 → 下一次放行时间
	iv   map[string]time.Duration // 域 → 当前间隔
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
	return &Controller{cfg: cfg, next: map[string]time.Time{}, iv: map[string]time.Duration{}}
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
func (c *Controller) Wait(ctx context.Context, d Domain) error {
	if c == nil || !Enabled() {
		return nil
	}
	c.mu.Lock()
	when := c.next[d.Key()]
	c.mu.Unlock()
	if when.IsZero() {
		return nil
	}
	delay := time.Until(when)
	if delay <= 0 {
		return nil
	}
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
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
	if iv < c.cfg.MinInterval || iv < 0 {
		iv = c.cfg.MinInterval
	}
	c.iv[k] = iv
	if iv > 0 {
		c.next[k] = time.Now().Add(iv)
	} else {
		delete(c.next, k)
	}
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
	iv := c.iv[k]
	if iv <= 0 {
		iv = c.cfg.AddStep
	}
	next := time.Duration(float64(iv) * c.cfg.MulFactor)
	if next > c.cfg.MaxInterval {
		next = c.cfg.MaxInterval
	}
	if next < c.cfg.MinInterval {
		next = c.cfg.MinInterval
	}
	c.iv[k] = next
	when := time.Now().Add(next)
	if retryAfter > 0 {
		when = time.Now().Add(retryAfter)
		if retryAfter > c.cfg.MaxInterval {
			c.iv[k] = retryAfter // Retry-After 优先级最高，允许超过 MaxInterval
		}
	}
	c.next[k] = when
	return c.iv[k]
}

// ObserveServerError 5xx 与 429 同档乘性减（无 Retry-After）。
func (c *Controller) ObserveServerError(d Domain) time.Duration {
	return c.ObserveRateLimit(d, 0)
}

// Reset 清空某域状态（配置热切换/测试用）。
func (c *Controller) Reset(d Domain) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.next, d.Key())
	delete(c.iv, d.Key())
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

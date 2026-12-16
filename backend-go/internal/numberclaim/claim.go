// ============ claim.go · 数字语义认领层的窄接口与证据回执类型（2026-12-16）============
//
// 背景（方案《数字语义认领门禁与写法补丁治理_20261216.md》）：数字"写法等价"属于
// 语义判断，不该由静态表/正则枚举（numWordsByLang / numberEquivalentPairs / 6月特化
// 正则全是"再补一条写法实例"的邪路）。本包提供判据的**接口与数据类型**：
//   - 规则层（gate/translationqa）只做确定性换算，判出的缺失交给认领层问一次模型；
//   - 认领层带**证据回执**（Evidence 必须逐字出现在目标段、Reason 必须写出映射关系），
//     可审计、可缓存、可降级；
//   - 本包不依赖 store / gate / translationqa / qualityjudge，避免循环依赖：
//     gate 与 translationqa 只 import 本包的类型，生产实现放 qualityjudge，组合根在 cmd/server。
//
// 两个方法刻意分开：SRC-01 认领的是「副本」这个术语含义，不是数字字面量；
// 若硬塞进 ClaimNumbers([]Claim) 会让调用方伪造数字入参，是新的两把尺子。
// =============================================
package numberclaim

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Claim 一条数字认领回执：源文数字字面量 → 译文里承载它的逐字证据。
type Claim struct {
	Literal   string  // 源文数字字面量，如 "7"、"2"、"11"
	Value     float64 // 归一值（含量级换算）
	Evidence  string  // 译文中承载该数字的逐字片段，如 "July"、"from scratch"
	Reason    string  // 一句话映射说明，如 "July 是 7 月的英文月份名"
	Confident bool    // 模型自评是否确定（仅审计留痕，不作为放行唯一条件）
}

// Resolver 数字/概念语义认领的唯一窄接口。
// err 表示判据不可用（未配置/超时/限流），调用方按"降级为 P1 警告、不新增 P0"处理。
type Resolver interface {
	// ClaimNumbers 对一批"规则层判缺失"的数字做一次语义认领。
	ClaimNumbers(ctx context.Context, sourceSeg, targetSeg, lang string, missing []Claim) (claims []Claim, err error)
	// ClaimMeaning 认领"源文某个概念/术语在译文里由哪个写法承载"（SRC-01 的「副本」用）。
	ClaimMeaning(ctx context.Context, sourceSeg, targetSeg, lang, concept string) (evidence, reason string, err error)
}

// Cache 请求级认领缓存：同一段在一次任务里被 FID-01/救援复核/TM 写库反复判时只调一次模型。
// 键含源段+目标段+语种+缺失字面量串（或概念串），语种入键保证 he 写法不串到 en。
type Cache struct {
	mu       sync.Mutex
	numbers  map[string][]Claim
	meaning  map[string]meaningValue
	calls    map[string]int     // lang → 本任务已调用次数（每单每语言上限）
	bySource map[string][]Claim // lang+"\x00"+源段 → 已获认领的回执（按语种隔离，供重译提示词回灌，§3.2 NumberContract）
}

// meaningValue 概念认领回执的缓存值：证据片段 + 映射说明。
type meaningValue struct {
	evidence string
	reason   string
}

// NewCache 建一份空缓存；一次文件翻译任务共享一份，任务结束即丢弃。
func NewCache() *Cache {
	return &Cache{
		numbers:  make(map[string][]Claim),
		meaning:  make(map[string]meaningValue),
		calls:    make(map[string]int),
		bySource: make(map[string][]Claim),
	}
}

// cacheKey 是挂在本任务 ctx 上的认领缓存键（WithCache/CacheFrom 共用）。
type cacheKey struct{}

// WithCache 把本任务的认领缓存挂进 ctx；未挂载时认领层退化为"每次都问"（仍带证据校验）。
func WithCache(ctx context.Context, c *Cache) context.Context {
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, cacheKey{}, c)
}

// CacheFrom 从 ctx 取本任务的认领缓存；未挂载返回 nil。
func CacheFrom(ctx context.Context) *Cache {
	v, _ := ctx.Value(cacheKey{}).(*Cache)
	return v
}

// CacheKeyFor 计算数字认领缓存键：源段\x00目标段\x00语种\x00排序后的缺失字面量串。
// 导出供生产实现调用；键含语种避免 he 专用写法串到 en（与 §2.5 / 工单152 J1 同源）。
func CacheKeyFor(sourceSeg, targetSeg, lang string, missing []Claim) string {
	lits := make([]string, 0, len(missing))
	for _, m := range missing {
		lits = append(lits, m.Literal+"="+strconv.FormatFloat(m.Value, 'g', -1, 64))
	}
	sort.Strings(lits)
	return hashParts(sourceSeg, targetSeg, lang, strings.Join(lits, ","))
}

// CacheKeyForMeaning 计算概念认领缓存键：源段\x00目标段\x00语种\x00概念。
func CacheKeyForMeaning(sourceSeg, targetSeg, lang, concept string) string {
	return hashParts(sourceSeg, targetSeg, lang, concept)
}

// hashParts 用 NUL 分隔各段后取 sha256，作为缓存键（NUL 避免段间拼接歧义）。
func hashParts(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// GetNumbers 先看缓存；命中直接返回，未命中返回 false 由调用方去问模型并回写。
func (c *Cache) GetNumbers(key string) (claims []Claim, ok bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.numbers[key]
	return v, ok
}

// PutNumbers 回写数字认领结果。
func (c *Cache) PutNumbers(key string, claims []Claim) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.numbers[key] = claims
}

// claimedKey 按源段回执的键：必须含语种，否则多语种并发共享同一请求级缓存时
// he 的认领证据（如 יולי）会被回灌进 en 的重译提示词（§2.5 键含语种）。
func claimedKey(lang, sourceSeg string) string {
	return lang + "\x00" + sourceSeg
}

// RecordAccepted 记录某语种某源段已获认领的回执，供重译提示词回灌"该写法已被接受"（§3.2 NumberContract）。
func (c *Cache) RecordAccepted(lang, sourceSeg string, claims []Claim) {
	if c == nil || len(claims) == 0 {
		return
	}
	key := claimedKey(lang, sourceSeg)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bySource[key] = append(c.bySource[key], claims...)
}

// AcceptedForSource 取某语种某源段已获认领的回执（去重证据）；无则空。
func (c *Cache) AcceptedForSource(lang, sourceSeg string) []Claim {
	if c == nil {
		return nil
	}
	key := claimedKey(lang, sourceSeg)
	c.mu.Lock()
	defer c.mu.Unlock()
	seen := map[string]bool{}
	items := c.bySource[key]
	out := make([]Claim, 0, len(items))
	for _, cl := range items {
		if cl.Evidence != "" && !seen[cl.Evidence] {
			seen[cl.Evidence] = true
			out = append(out, cl)
		}
	}
	return out
}

// GetMeaning 先看概念认领缓存。
func (c *Cache) GetMeaning(key string) (evidence, reason string, ok bool) {
	if c == nil {
		return "", "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.meaning[key]
	return v.evidence, v.reason, ok
}

// PutMeaning 回写概念认领结果。
func (c *Cache) PutMeaning(key, evidence, reason string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.meaning[key] = meaningValue{evidence: evidence, reason: reason}
}

// TakeCall 在该语种上占一个调用名额：limit<=0 表示不限制，返回 true 表示允许调用。
// 上限按"每单每语言"计，超限部分调用方按 §2.4 降级（不新增 P0）。
func (c *Cache) TakeCall(lang string, limit int) bool {
	if c == nil {
		return true // 无缓存时不做上限约束
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if limit > 0 && c.calls[lang] >= limit {
		return false
	}
	c.calls[lang]++
	return true
}

// Calls 返回某语种本任务已调用次数（供审计/测试）。
func (c *Cache) Calls(lang string) int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[lang]
}

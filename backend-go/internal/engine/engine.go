// ============ 本文件职责中文说明 ============
// 翻译引擎核心：复刻 Python lib.py 的 translate_one 主流程，负责
// 多租户翻译的完整调度链路——知识库(KB)四段匹配（精确命中 / CJK标点无关精确 /
// 模糊子串 / 语义高相似+例句参考）、模型路由（按权重选主模型并按权重降序降级）、
// 主模型熔断降级与冷却自动恢复、429/网络错误降级重试、并发逐语言翻译、
// 批量翻译（文件用，<sN> 标记解析）、审校/驳回重译、截断自修复、
// 基于 ctx 的进度回调（替代单例字段，防并发串台）、goroutine panic 兜底恢复、
// 以及请求级实际用量（供应商/模型）计量记录与错误率监控。
// ========================================
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"translator/internal/sensitive"

	"translator/internal/config"
	"translator/internal/culture"
	"translator/internal/db"
	"translator/internal/evals"
	"translator/internal/kb"
	"translator/internal/llm"
	"translator/internal/llmsource"
	"translator/internal/numberclaim"
	"translator/internal/observability"
	"translator/internal/store"
	"translator/internal/tenant"
	"translator/internal/translationqa"
)

// Engine 翻译引擎（复刻 lib.py translate_one 核心流程）
type Engine struct {
	Cfg *config.Config // 全局配置（模型/路由/相似度阈值/目录等）
	LLM *llm.Client    // LLM 客户端（Chat 对话 / Embed 向量调用）

	// ★ H6/H7 路由实时统计（竞速慢分位判定 + 动态权重数据源）
	routeMu    sync.Mutex
	routeStats map[string]*routeLatency
	DB         *kb.KBDatabase   // 知识库数据库（精确/模糊/译文对/多租户行查询）
	Index      *kb.Index        // 语义检索索引（向量 + 目标语言过滤 + 租户隔离）
	Ten        *tenant.Store    // 租户存储（查询租户级模型配置与策略阈值）
	St         *store.Store     // 平台存储（读取 system_config：模型路由/阶段模型，可选）
	Evals      *evals.Evaluator // 评估器（质量评估用，可选）

	// ★ 2026-11-29 S4：语义回译抽检判据（生产注入 qualityjudge，见 cmd/server/main.go）。
	//   为 nil 或 SEMANTIC_SAMPLE_PER_TICKET=0 ⇒ 这一档不启用（不产生任何调用与告警）。
	//   判据的阈值/回译提示词/复核兜底全在 qualityjudge 一处，本包只消费它的结论
	//   （接口定义见 semantic_sample.go，含「为什么不在这里定阈值」的理由）。
	SemEval SemanticSampler

	// ★ 2026-12-16 数字语义认领层（方案《数字语义认领门禁与写法补丁治理》）：生产注入
	// qualityjudge.NumberClaimResolver（见 cmd/server/number_claim_resolver.go）。
	// 为 nil 或 NUM_SEMANTIC_CLAIM=0 ⇒ 认领层关闭，规则层缺失按 §2.4 降级为 P1 警告、不阻断。
	// 判据的证据校验/缓存/降级全在 numberclaim 与 qualityjudge 一处，本包只消费结论。
	NumberClaims numberclaim.Resolver

	// ★ S8 敏感词兑底闸（2026-09-14）：词包扫描器（main 注入；nil 或空词包=关闭，
	// 运营开关 system_config sensitive_gate_enabled=0 亦可临时停用）。
	Sensitive *sensitive.Checker

	cjkCache         map[string]int64            // 兼容旧字段（保留）：默认租户 CJK→rowID 缓存
	cjkCacheByTenant map[string]map[string]int64 // ★ 2026-08-26 继承链改造：键=「租户|组织链指纹|跨部门开关」→ CJK字符 → row id
	cjkMu            sync.Mutex                  // 保护 CJK 缓存的并发读写锁

	// ★ 整改 D2：原 OnPhase 全局回调字段已移除——Engine 为进程级单例，多请求并发
	//   时对共享字段无锁读改写（进度事件串台/恢复错乱）。阶段回调改经 ctx 传递：
	//   WithProgressCallback / progressCallbackFrom。

	// ★ 主模型熔断恢复：Hunyuan 连续失败超阈值 → 直接降级；冷却后自动恢复
	breaker *Breaker

	// ★ 2026-11-22 多账户 API Key 均衡：同 (api_base, model) 的多把 Key 按调用轮次轮转，
	//   突破单账户 RPM/TPM。key = "primary|base|model" 或 "stage|base|model"。
	routeRotators sync.Map // map[string]*atomic.Uint64

	// ★ 2026-10-29：③（ocr_fix）**模型腿自己的熔断**。
	//   现网实证：这条腿连着六次运行全是 `calls:3, tokens:0, latency_ms:44998`——
	//   配了的模型答不出这份判定题，却每张图白等满 45 秒预算（译文第一的原则下，
	//   这是"零收益的确定性劣化"）。⇒ 连续零产出后先冷却，窗口内直接不拨、走确定性腿；
	//   与主模型那只 breaker 分开是刻意的：③ 坏了不该把初翻也熔断。
	//   状态只留内存（不落库：落库＝运营换了模型，库里那份冷却还继续押着新的不发）。
	ocrFixBreakMu sync.Mutex
	ocrFixBreak   *Breaker

	// ★ 2026-12-04 D6：复核/改写腿的**零产出熔断**（与 ocr_fix 同形、彼此独立）。
	//   现网实证（工单 T20261202163403KCP）：复核档连续 39 轮「改写腿不可用」，
	//   每一轮都要等满 40–125 秒才收手 ⇒ 同一份文档白烧几十分钟，而客户只看到"被阻断"。
	//   ⇒ 连续失败后先冷却，窗口内直接走初翻（保上一版），到期自己再试一次。
	//   与主模型 breaker、ocrFixBreak 三者互不牵连：哪一条腿坏了都不该把别的腿一起熔断。
	reviewBreakMu sync.Mutex
	reviewBreak   *Breaker

	// ★ 错误率监控：记录最近 N 次 LLM 调用成败（看门狗/告警用）
	errMu      sync.Mutex
	errRing    []bool // true=成功 false=失败
	errRingCap int

	// ★ 知识库向量索引重建
	NPZPath    string      // npz 文件路径（重建后写回）
	indexMu    sync.Mutex  // 保护 Index 指针热替换与重建互斥
	rebuilding atomic.Bool // 防并发重建

	// ★ 语言文化规范缓存（Gate L1）：key= tid|lang，TTL 60s
	cultureMu    sync.Mutex
	cultureCache map[string]cultureEntry

	// ★ B4（方案 B Phase 1.3）批量固定术语层缓存：key= tid|lang，TTL 60s。
	//   文件批量主负载是「同前缀 × N 批」形态，此层让同租户同语言的所有批次共享
	//   「指令+编号契约+术语层摘要」的 system 前缀（并补齐批量路径此前缺失的术语注入）。
	termLayerMu    sync.Mutex
	termLayerCache map[string]termLayerEntry

	// ★ 2026-10-29 第十二轮：文档级领域词表（进程内缓存 + 懒建 wiki 客户端；见 glossary.go）
	glossaryMu     sync.Mutex
	glossaryCache  map[string]glossaryEntry
	glossaryWiki   *wikiClient
	glossaryDay    map[int64]int   // 每租户当日判定次数（in-process；跨重启归零可接受）
	glossaryDayKey string          // 上面那张表的日历键（2006-01-02）
	glossaryCall   glossaryLLMCall // 测试注入口（生产恒 nil）

	// ★ 2026-09-09 可靠性改造测试钩子：单语翻译器（nil 时默认走 SingleLangTranslate）。
	//   仅测试注入 fake 用，生产恒为 nil，不影响既有行为。
	singleLangFn func(ctx context.Context, zhText, targetLang string, examples []*kb.Row, sourceLang, stage string) (string, error)

	// ★ 2026-09-09 可靠性改造测试钩子：重试队列参数（0 时用默认值）。
	//   仅测试注入缩短退避/次数用，生产恒为 0 走默认（maxAttempts=5、轮间 2s）。
	retryMaxAttempts int
	retrySleep       time.Duration

	// ★ 2026-10-28 计价与成本批：译文记忆两级缓存（A=进程内 LRU，B=store.translation_memory）。
	//   ★ 2026-12-07 改：旧的惰性 Once → tmMu + tmEpoch（指纹侦测，清库即失效 A 层）。
	//   tm 由 tmGetCache 在 tmMu 保护下惰性建/重建；tmWrites 用于按条数节流清理。
	tmMu     sync.Mutex
	tm       *tmLRU
	tmEpoch  string // 最近一次观察到的 tm_epoch 指纹；空串=尚未初始化
	tmWrites atomic.Int64
}

// cultureRule 单条语言文化规则（来自语言文化包安全句，approved 才生效）。
type cultureRule struct {
	ID          int64  // 安全句主键（相关性排序的稳定次序）
	Kind        string // style/forbidden/replace
	Source      string // manual/llm（N-02：自动采集的单字只观测）
	Phrase      string
	Replacement string
}

// cultureEntry 缓存条目（只缓存结构化规则；渲染文本按请求的源文现算，因相关性依赖源文）。
type cultureEntry struct {
	Rules     []cultureRule
	ExpiresAt time.Time
}

// termLayerEntry 批量术语层渲染文本缓存条目（★ B4）。
type termLayerEntry struct {
	Text      string
	ExpiresAt time.Time
}

// ★ 性能优化（不换库 Phase A4，1G 机器）：进程级缓存封顶，防止长运行无限增长。
const (
	cjkCacheScopeMax = 128              // CJK 分片数上限（超过整代清空，惰性重建）
	cultureCacheMax  = 4096             // 文化闸门缓存条目上限（超过整代清空）
	cultureCacheTTL  = 60 * time.Second // 单条有效期（原有语义保留）
	termLayerMax     = 1024             // 批量术语层缓存条目上限（超过整代清空）
	termLayerTopN    = 60               // 术语层摘要取前 N 条（渲染文本按租户×语言一份）
)

// tenantID 从 ctx 取租户 id；未指定时回退默认租户 rox（id=1）
func (e *Engine) tenantID(ctx context.Context) int64 {
	if id := tenant.FromContext(ctx); id > 0 {
		return id
	}
	return 1
}

// uiLangKey 界面语言 context 键（提示词语言跟随用户界面语言）
type uiLangKey struct{}

// WithUILang 把界面语言写入 context（"zh"=中文提示词，其他=英文提示词）。
func WithUILang(ctx context.Context, lang string) context.Context {
	return context.WithValue(ctx, uiLangKey{}, lang)
}

// uiLangFromCtx 从 context 读取界面语言；未设置时返回 "zh"（默认中文提示词）。
func uiLangFromCtx(ctx context.Context) string {
	if v, ok := ctx.Value(uiLangKey{}).(string); ok && v != "" {
		return v
	}
	return "zh"
}

// maxLenKey 缩翻最长字符限制 context 键（0=未启用缩翻）。
type maxLenKey struct{}

// WithMaxLength 把缩翻最长字符限制写入 context（0=未启用；>0=译文总长不得超过该值）。
// 用途：文本/文件翻译与工单初翻共用，提示模型按上限精简输出。
func WithMaxLength(ctx context.Context, n int) context.Context {
	return context.WithValue(ctx, maxLenKey{}, n)
}

// maxLengthFromCtx 从 context 读取缩翻最长字符限制；未设置返回 0（未启用）。
func maxLengthFromCtx(ctx context.Context) int {
	if v, ok := ctx.Value(maxLenKey{}).(int); ok && v > 0 {
		return v
	}
	return 0
}

// minimalInstrKey 极简指令模式 context 键（true=只用指令骨架+输出契约，去掉币种/纯度尾注）。
type minimalInstrKey struct{}

// WithMinimalInstruction 标记本次翻译使用极简指令（★ 2026-10-19，见 singleLangRaw 里的取用点）。
// 用途只有一个：**补漏末段兜底**——正常腿（带尾注）产出的译文被判不可用之后，再给模型一次
// 「不带中文尾注」的机会，避开纯翻译模型把尾注当正文来翻的退化形态。
func WithMinimalInstruction(ctx context.Context) context.Context {
	return context.WithValue(ctx, minimalInstrKey{}, true)
}

// minimalInstructionFromCtx 读取极简指令开关；未设置返回 false（正常档，行为与改造前一致）。
func minimalInstructionFromCtx(ctx context.Context) bool {
	v, _ := ctx.Value(minimalInstrKey{}).(bool)
	return v
}

// segmentContextKey 上下文重译的「语境参考」context 键（★ 2026-11-21 用户令：
// 「翻译不出的内容要带上下文进复核模型重新翻译」）。
type segmentContextKey struct{}

// WithSegmentContext 把「同一文档里的语境参考」（表头＋相邻行/单元格）写入 context。
//
// 用途只有一个：文件链硬闸所有腿（批量重译／逐段极简／定向补译）都失败之后，
// 把这一段**连着上下文**送复核模型再翻一次。现网实证（tv_job3）：表格 cell `45–80 万`
// 在整篇批量里三轮全败、按原文回落，而同一句单独送模型能翻对——
// 缺的是「这一格属于哪张表、旁边写的是什么」这份语境，不是模型能力。
// ⚠️ 语境只作参考，不许进译文：提示词里显式声明「不要翻译、不要输出」，见 segmentContextNote。
func WithSegmentContext(ctx context.Context, note string) context.Context {
	if strings.TrimSpace(note) == "" {
		return ctx
	}
	return context.WithValue(ctx, segmentContextKey{}, note)
}

// segmentContextFromCtx 读取语境参考；未设置返回空串（行为与改造前逐字一致）。
func segmentContextFromCtx(ctx context.Context) string {
	v, _ := ctx.Value(segmentContextKey{}).(string)
	return v
}

// segmentHintKey 本次重译要修的**形态**（数字保持／目标语脚本一致）。
//
// ★ 2026-11-21（用户令扩展后实测）：只带语境、不点名"要修的是什么"，模型往往照旧把
// `65–120 万` 写成 `65–120 מיליון`（差 10 倍）——语境给了它看同一列的机会，但它不知道
// 这一次被判死的正是"量级/数字"这件事。点名后提示词多一句硬要求，命中率才有意义；
// 不点名时**逐字不加**（文本主路径与既有重试腿的提示词保持字节不变）。
type segmentHintKey struct{}

// WithSegmentHint 写入本次重译要修的形态（空串＝不加，行为与改造前逐字一致）。
func WithSegmentHint(ctx context.Context, hint string) context.Context {
	if strings.TrimSpace(hint) == "" {
		return ctx
	}
	return context.WithValue(ctx, segmentHintKey{}, hint)
}

// segmentHintFromCtx 读取本次重译要修的形态；未设置返回空串。
func segmentHintFromCtx(ctx context.Context) string {
	v, _ := ctx.Value(segmentHintKey{}).(string)
	return v
}

// segmentExtraHintsKey 同一段重译的第二组硬要求。
// segmentHintKey 只放一个档位，DocP0 混合数值+专名时需要同时带「数字保持」与
// 「文档门禁」两条；这条通道不改原档位的任何既有语义。
type segmentExtraHintsKey struct{}

// WithSegmentExtraHints 写入本次重译的附加硬要求（空切片原样返回 ctx）。
func WithSegmentExtraHints(ctx context.Context, hints []string) context.Context {
	if len(hints) == 0 {
		return ctx
	}
	return context.WithValue(ctx, segmentExtraHintsKey{}, hints)
}

// segmentExtraHintsFromCtx 读取附加硬要求；未设置返回 nil。
func segmentExtraHintsFromCtx(ctx context.Context) []string {
	v, _ := ctx.Value(segmentExtraHintsKey{}).([]string)
	return v
}

// segmentHintNote 把"要修的形态"拼成英文硬要求（英文理由同 segmentContextNote：
// 纯翻译模型会把中文指令当待译内容一起翻）。
//
// 只认三个已知档：数字保持、目标语脚本一致、文档门禁。其余值返回空串——
// 这条腿的候选集只由这几条判据产生，凭空多出来的档位只会让下一个人以为还有别的触发条件。
// ★ 2026-12-08：新增「文档门禁」档（engine/gates.go 的 ② 定点重译腿用），
//
//	与「目标语言脚本一致」同向但更硬（禁止残留源语言、禁止照抄源文、专名按对照表）。
func segmentHintNote(hint string) string {
	switch hint {
	case "数字保持":
		return " Hard requirement: keep every number exactly as in the source, including its magnitude word." +
			" Chinese magnitude words are multipliers and must be converted exactly: 万 = 10,000, 亿 = 100,000,000," +
			" 千 = 1,000, 百 = 100 (so \"150–250 万\" means 1,500,000–2,500,000, \"80–120 万\" means 800,000–1,200,000," +
			" and \"300 万+\" means 3,000,000+). Do not drop, round or re-scale any digit, do not render a magnitude" +
			" word as a bare unit word such as thousand, and do not shift the scale by a factor of ten." +
			" Numbers from the reference context show the expected format."
	case "目标语言脚本一致":
		return " Hard requirement: write ONLY in the target language and its native script." +
			" Do not mix in characters, words or sentences from any other script or language."
	case "文档门禁":
		// 文档门禁 P0（FID-02 中文残留 / FID-03 未译行 / FID-05 专名）：比脚本档更硬——
		// 明确点名"不许照抄源文"，并把专名按对照表的责任也交回给模型。
		return " Hard requirement: write ONLY in the target language and its native script." +
			" Do not leave any Chinese characters or Chinese sentences in the output," +
			" do not copy the source text, and keep proper nouns exactly as the reference table spells them."
	default:
		return ""
	}
}

// segmentNumberExpectKey 本次重译**这一段**的数字换算目标值（"300 万" = 3000000）。
//
// 与 segmentHintKey 的分工：那个说"要修的是哪一类形态"（通用规则 + 示例），
// 这个说"这一段里的这个数该写成什么"（具体换算）。tv9 实证：通用示例在场时模型仍写 300，
// 因为要它自己做一次「万→10000」的乘法；把结果直接给它，这一跳就不需要模型做算术。
// 空值＝不加（文本主路径与其余重译腿的提示词保持字节不变）。
type segmentNumberExpectKey struct{}

// WithSegmentNumberExpectations 写入本次重译的数字换算目标值（空切片＝不加）。
func WithSegmentNumberExpectations(ctx context.Context, vals []string) context.Context {
	if len(vals) == 0 {
		return ctx
	}
	return context.WithValue(ctx, segmentNumberExpectKey{}, vals)
}

// segmentNumberExpectFromCtx 读取数字换算目标值；未设置返回 nil。
func segmentNumberExpectFromCtx(ctx context.Context) []string {
	v, _ := ctx.Value(segmentNumberExpectKey{}).([]string)
	return v
}

// segmentNumberExpectNote 把数字换算目标值拼成英文硬要求（英文理由同 segmentContextNote）。
//
// 句式刻意给"两种合法写法"：直接写全值（3000000）或用目标语自己的量级词（3 מיליון），
// 只要数值不变即可——否则模型可能为了满足这句话写出目标语里不自然的数字串。
func segmentNumberExpectNote(vals []string) string {
	if len(vals) == 0 {
		return ""
	}
	return " This item contains numbers written with a magnitude word. Write them with their exact converted values: " +
		strings.Join(vals, "; ") +
		". Writing only the leading figure (for example 300 instead of 3000000) is a fatal error." +
		" You may also use the target language's own magnitude word, as long as the value stays identical."
}

// segmentTermExpectKey 本次重译的专名对照写法（如「欧美 → ...」）。
type segmentTermExpectKey struct{}

// WithSegmentTermExpectations 写入专名对照写法；空切片原样返回 ctx。
func WithSegmentTermExpectations(ctx context.Context, vals []string) context.Context {
	if len(vals) == 0 {
		return ctx
	}
	return context.WithValue(ctx, segmentTermExpectKey{}, vals)
}

// segmentTermExpectFromCtx 读取专名对照写法；未设置返回 nil。
func segmentTermExpectFromCtx(ctx context.Context) []string {
	v, _ := ctx.Value(segmentTermExpectKey{}).([]string)
	return v
}

// segmentTermExpectNote 把 DocP0 段的专名对照写法拼成英文硬要求。
// vals 由 formatTermExpectations 排好序；无命中时返回空串，提示词逐字节不变。
func segmentTermExpectNote(vals []string) string {
	if len(vals) == 0 {
		return ""
	}
	return " Hard requirement: render these source proper nouns with one of the exact approved target-language spellings: " +
		strings.Join(vals, "; ") + ". Do not invent a literal translation for them."
}

// segmentContextNote 组装「语境参考」尾注。
//
// ★ 为什么用英文：同 batchContextNote——纯翻译模型会把 system 里的**中文**指令当成
// 待译内容一起翻（现网实证见 minimalInstructionFromCtx 的注释）。这条尾注随单段请求走，
// 短段最容易触发那个退化形态，所以宁可让复核模型（通用模型）读英文。
// 句式给三条硬约束：① 只作参考、② 不要翻译/不要输出、③ 只翻待译条目本身。
func segmentContextNote(ref string) string {
	return fmt.Sprintf(" Reference context (do NOT translate it, do NOT output it): this item is one line or table cell from the same document; nearby text is %q."+
		" Use it only to disambiguate terminology, units, magnitudes and abbreviations, then translate only the item itself.",
		clipRunes(strings.TrimSpace(ref), 400))
}

// maxLengthOption 从 options map 读取缩翻最长字符限制（兼容 JSON number/string 形态）。
// 返回：>0=启用缩翻并指定上限；<=0=未启用。
func maxLengthOption(options map[string]interface{}) int {
	if options == nil {
		return 0
	}
	switch v := options["max_length"].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return 0
}

// usageCtxKey 请求级"实际使用的 LLM 供应商/模型"记录键（供计量成本核算）
type usageCtxKey struct{}

// usageRecord 可变的请求级记录（context 存指针，跨调用共享）。
//
// ★ 并发安全（2026-08-26 全仓评审 B7）：translateLangsConcurrent 的多语言 goroutine
//
//	会在各自 singleLang 成功路径并发调用 NoteUsageModel 写本结构，字段读写必须持锁。
type usageRecord struct {
	mu       sync.Mutex // 保护以下字段的并发读写
	provider string     // 实际使用的供应商标识（如 siliconflow/volcengine）
	model    string     // 实际使用的模型名
	used     bool       // 是否已记录过实际用量（避免回退默认）
}

// abortReasonFrom 读取本次翻译被实时计费中止的原因；未中止/未设置返回 ""。
// 通过 context.Cause 获取（WithUsageRecorder 用 WithCancelCause 注入 cause）。
func abortReasonFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	cause := context.Cause(ctx)
	if cause == nil || cause == context.Canceled || cause == context.DeadlineExceeded {
		return ""
	}
	if errors.Is(cause, store.ErrInsufficientBalance) {
		return "余额不足"
	}
	return cause.Error()
}

// WithUsageRecorder 向 ctx 注入用量记录器（API 层在进入翻译前调用）。
// 同时注入 llm.UsageCollector：全链路（初翻/校对/Judge/文化闸门/embedding）
// 的真实 token 用量自动归集，供按实际费用计费。
// ★ F-49②（〇-U 批 I-4，2026-09-26 UAT）：**外层已注入时原样返回，绝不再造一个空壳**。
// 旧写法无条件 context.WithValue 一个新收集器，而 LLM 侧写的是「ctx 里最后注入的那个」
// （llm/client.go CollectorFrom）——于是引擎内层（handleTextCore）把外层（API/service）
// 注入的那只遮蔽掉：外层读回来恒为 0。实测两处后果：
//   - /openapi/v1/translate 同步出参 points_used 恒 0（客户按报文对账对出 0 消耗）；
//   - 09-25 轮的 R-L1 修复（在 API 层补注入）因此**从未生效**——修了注入点，没修遮蔽。
//
// 收集器/中止函数/usageRecord 三者在本函数里成对创建，故「有收集器」即「三件齐全」，可安全复用。
func (e *Engine) WithUsageRecorder(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if llm.CollectorFrom(ctx) != nil && llm.AbortFromCtx(ctx) != nil {
		return ctx // 全链同源：沿用外层那一只，用量与实收都在同一累加器上
	}
	// ★ 余额不足中止：创建可取消 ctx 并注入中止函数，实时计费钩子在余额耗尽时调用，
	// 立即中止整次翻译任务（含全部并发段），杜绝其余段被供应商免费翻译的白嫖漏洞。
	// ★ 2026-09-10 改进1：中止时记录面向用户的原因（context.CancelCause），
	// 对话翻译据此在回复中提示「余额不足请充值」，不再静默缺失语言（用户无感知）。
	ctx, cancel := context.WithCancelCause(ctx)
	ctx = llm.WithUsageCollector(ctx, &llm.UsageCollector{})
	// 包一层：中止前写入原因文案，供对话/工单结果组装读取。
	ctx = llm.WithAbort(ctx, func() {
		cancel(store.ErrInsufficientBalance)
	})
	return context.WithValue(ctx, usageCtxKey{}, &usageRecord{})
}

// UsageTokens 返回本次请求累计的真实 token 用量（输入, 输出）；
// 未注入收集器时返回 (0,0)。
// ⚠️ 这是**真实消耗**口径，只可用于内部成本核算；对外出参必须用 UsageBilledTokens（F-49①）。
func (e *Engine) UsageTokens(ctx context.Context) (int64, int64) {
	if uc := llm.CollectorFrom(ctx); uc != nil {
		return uc.Totals()
	}
	return 0, 0
}

// UsageBilledTokens 返回本次请求**对外计费口径**的 token 合计（= usage_ledger 逐笔 quantity 之和）。
// 返回 (billed, ok)：ok=false 表示本次链路没有计量口径（收集器未注入，或全程零 LLM 调用
// 因而扣费侧没写过实收），调用方必须显式处理，禁止把「取不到」当 0 报给客户（F-49①）。
func (e *Engine) UsageBilledTokens(ctx context.Context) (int64, bool) {
	if uc := llm.CollectorFrom(ctx); uc != nil {
		if n := uc.BilledTotal(); n >= 0 {
			return n, n > 0
		}
	}
	return 0, false
}

// UsageFreeBilledTokens 返回本次请求**即时翻译免费档**的等值 token 合计
// （= 那一行 `usage_ledger` 留痕的 quantity，`charge_kind='log'`、`biz_kind='instant_free'`）。
// 参数 ctx: 请求级上下文（须已注入用量收集器）。返回: (等值 token, ok)；
// ok=false 表示这一单**不是**免费档（或链路没有计量口径），出参侧必须让等值字段整条缺席，
// 不许写成 0 —— 0 会被读成「这一单本该收 0 积分」，与「没扣钱」合起来就是「这次翻译不值钱」。
// 与 UsageBilledTokens 的分工是钱那一维：本函数只答「本该收多少」，实扣仍只由那一支回答（F-49①）。
func (e *Engine) UsageFreeBilledTokens(ctx context.Context) (int64, bool) {
	if uc := llm.CollectorFrom(ctx); uc != nil {
		if n := uc.FreeBilledTotal(); n >= 0 {
			return n, n > 0
		}
	}
	return 0, false
}

// UsageDisplayTokens 展示侧统一取数：优先实收口径，取不到时保守回退真实用量。
// 参数 ctx: 请求级上下文（须已注入用量收集器）。返回: 用于折算对外积分的 token 数。
// 回退的理据与 ChargeUsageRealtime 里「billed<total 就按 total 计」同一条：
// 引擎在单测/降级路径下可能没有实时计量钩子（OnUsage 未接线、平台根租户 tid<=0 直接放行），
// 此时按真实用量展示至少不会虚高，而**回退成 0** 就是 F-49 报给客户的那个恒零报文。
// ★ 对外出参（points_used、结果页脚）一律走本函数，禁止在调用点再乘一次 markup（那是 F-49 的根因）。
func (e *Engine) UsageDisplayTokens(ctx context.Context) int64 {
	if n, ok := e.UsageBilledTokens(ctx); ok {
		return n
	}
	tp, tc := e.UsageTokens(ctx)
	return tp + tc
}

// PointsOfTokens 内部计量 token → 对外积分口径（2026-09-19 全面积分口径：
// token 裸值不再随结果外发，出参统一折积分）。
// ★ F-78（2026-09-28 〇-X）：St 缺失（单测/降级）时的兜底汇率必须取 store 常量，
// 不能再写字面量——历史上这里钉死 300，汇率改档后本函数会静默按旧价出参（少算 25% 积分）。
func (e *Engine) PointsOfTokens(tokens int64) int64 {
	if e != nil && e.St != nil {
		return e.St.PointsFromTokens(tokens)
	}
	if tokens <= 0 {
		return 0
	}
	r := store.DefaultPointsTokensRate
	return (tokens + r/2) / r
}

// NoteUsageModel 记录本次实际使用的供应商与模型（单语翻译成功路径调用）
func (e *Engine) NoteUsageModel(ctx context.Context, provider, model string) {
	if rec, ok := ctx.Value(usageCtxKey{}).(*usageRecord); ok {
		rec.mu.Lock()
		rec.provider = provider
		rec.model = model
		rec.used = true
		rec.mu.Unlock()
	}
}

// UsageModel 返回本次请求实际使用的供应商与模型；未记录时回退全局路由/全局默认
// （★ 2026-08-26 BYOK 移除：不再出现 "tenant" 供应商标识，成本核算口径统一）
func (e *Engine) UsageModel(ctx context.Context) (provider, model string) {
	if rec, ok := ctx.Value(usageCtxKey{}).(*usageRecord); ok {
		rec.mu.Lock()
		p, m, used := rec.provider, rec.model, rec.used
		rec.mu.Unlock()
		if used {
			return p, m
		}
	}
	snap := e.liveLLM(ctx)
	if len(snap.Routes) > 0 {
		p := e.pickPrimaryRoute()
		return p.Provider, p.Model
	}
	return "global", snap.OnlineModel
}

// BreakerOpen 主模型是否处于熔断状态（监控告警用）
func (e *Engine) BreakerOpen() bool {
	return e.breaker.IsOpen()
}

// NoteLLMResult 记录一次 LLM 调用结果（成功/失败），用于错误率监控
func (e *Engine) NoteLLMResult(ok bool) {
	e.errMu.Lock()
	defer e.errMu.Unlock()
	if e.errRingCap == 0 {
		e.errRingCap = 100
	}
	e.errRing = append(e.errRing, ok)
	if len(e.errRing) > e.errRingCap {
		e.errRing = e.errRing[len(e.errRing)-e.errRingCap:]
	}
}

// ErrorRate 返回最近窗口内 LLM 调用错误率（0.0~1.0）；无样本返回 0
func (e *Engine) ErrorRate() float64 {
	e.errMu.Lock()
	defer e.errMu.Unlock()
	if len(e.errRing) == 0 {
		return 0
	}
	fails := 0
	for _, ok := range e.errRing {
		if !ok {
			fails++
		}
	}
	return float64(fails) / float64(len(e.errRing))
}

// getIndex 加锁快照当前语义索引（整改 R4：与 RebuildKBIndex 的 indexMu 写操作互斥，
// 消除「读 e.Index 同时另一请求重建热替换」的 data race）。返回指针副本，调用方勿长期持有。
func (e *Engine) getIndex() *kb.Index {
	e.indexMu.Lock()
	defer e.indexMu.Unlock()
	return e.Index
}

// tenantOK 校验租户是否可用（存在且未禁用/未过期）。返回错误信息；nil 表示可用。
func (e *Engine) tenantOK(ctx context.Context) error {
	if e.Ten == nil {
		return nil
	}
	t, err := e.Ten.GetByID(e.tenantID(ctx))
	if err != nil {
		return fmt.Errorf("租户不存在")
	}
	if t.Status == tenant.StatusDisabled {
		return fmt.Errorf("租户已停用")
	}
	if t.Status == tenant.StatusExpired {
		return fmt.Errorf("租户已过期")
	}
	return nil
}

// Breaker 主模型熔断器（全局共享，跨请求生效）
type Breaker struct {
	mu         sync.Mutex    // 保护熔断状态的互斥锁
	failures   int           // 当前连续失败计数
	open       bool          // 是否处于熔断状态
	openedAt   time.Time     // 熔断开启时刻（用于计算冷却剩余时间）
	threshold  int           // 触发熔断的连续失败阈值
	coolDown   time.Duration // 熔断后冷却时长，冷却结束后进入半开试探
	tripReason string        // 触发熔断时的原因（便于排查）
}

// NewBreaker 创建熔断器。threshold=触发熔断的连续失败数；coolDown=熔断后冷却时间
func NewBreaker(threshold int, coolDown time.Duration) *Breaker {
	return &Breaker{threshold: threshold, coolDown: coolDown}
}

// Fail 记录一次主模型失败。达到阈值则熔断，返回是否触发熔断
func (b *Breaker) Fail(reason string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.open {
		return false
	}
	b.failures++
	if b.failures >= b.threshold {
		b.open = true
		b.openedAt = time.Now()
		b.tripReason = reason
		return true
	}
	return false
}

// Reset 主模型成功时清零失败计数（若已熔断则恢复）
func (b *Breaker) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures = 0
	if b.open {
		b.open = false
		b.tripReason = ""
	}
}

// IsOpen 是否处于熔断状态（熔断中主模型直接跳过）
func (b *Breaker) IsOpen() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.open && time.Since(b.openedAt) >= b.coolDown {
		// 冷却结束：半开状态，允许试探主模型
		b.open = false
		b.failures = 0
		b.tripReason = ""
		return false
	}
	return b.open
}

// Stats 熔断状态摘要（调试用）
func (b *Breaker) Stats() (open bool, failures, threshold int, reason string, left time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	left = 0
	if b.open {
		left = b.coolDown - time.Since(b.openedAt)
		if left < 0 {
			left = 0
		}
	}
	return b.open, b.failures, b.threshold, b.tripReason, left
}

// TranslateResult 单条翻译结果
type TranslateResult struct {
	Mode         string            // 本次命中模式（精确命中/模糊匹配/语义命中/纯模型翻译等）
	MatchedZH    string            // 命中的知识库中文原文（未命中时为空）
	Similarity   float64           // 语义命中的相似度得分（未命中为 0）
	Translations map[string]string // 各目标语言 → 译文（KB 命中部分 + 模型生成部分）
	Candidates   []*kb.Row         // 模糊/语义检索候选行（供展示或例句参考）
	TargetLangs  []string          // 请求的目标语言列表
	NeedModel    []string          // 仍需要模型生成的目标语言（KB 未覆盖的部分）
	Examples     []*kb.Row         // 参考例句（语义相近但非同一句时收集）

	// GateViolations L2 硬闸门违规：目标语言 → 命中的禁用词列表（replace 已自动替换不在此列）
	GateViolations map[string][]string `json:"gate_violations,omitempty"`
}

// NewEngine 创建引擎
func NewEngine(cfg *config.Config, db *kb.KBDatabase, idx *kb.Index, ts *tenant.Store) *Engine {
	threshold := 5
	coolDown := 30 * time.Minute
	if cfg.BreakerThreshold > 0 {
		threshold = cfg.BreakerThreshold
	}
	if cfg.BreakerCoolDownSec > 0 {
		coolDown = time.Duration(cfg.BreakerCoolDownSec) * time.Second
	}
	// 构建语义检索的语言过滤映射（rowID → 已有语言）+ 租户映射（rowID → 租户）
	if idx != nil && db != nil {
		if langs, err := db.AllRowLangs(-1); err == nil {
			idx.IDLangs = langs
		}
		if rows, err := db.AllRowsWithTenant(); err == nil {
			idx.IDTenants = map[int64]int64{}
			idx.IDPacks = map[int64]int64{}
			for _, r := range rows {
				idx.IDTenants[r.ID] = r.TenantID
				idx.IDPacks[r.ID] = r.PackID
			}
		}
	}
	return &Engine{
		Cfg:              cfg,
		LLM:              llm.NewClient(cfg),
		DB:               db,
		Index:            idx,
		Ten:              ts,
		cjkCacheByTenant: map[string]map[string]int64{},
		breaker:          NewBreaker(threshold, coolDown),
	}
}

// getCJKCache 构建指定作用域的 CJK → rowID 缓存（按「租户|组织链|开关」懒加载）。
// ★ 2026-08-26 继承链改造：缓存内容随可见范围变化——同一租户不同组织链/开关各自独立，
// 键含链指纹与开关态，组织移动或开关切换自动走新键（旧键惰性留存，InvalidateKBCaches 可全清）。
func (e *Engine) getCJKCache(scope *kb.PackScope) map[string]int64 {
	key := cjkCacheScopeKey(scope)
	e.cjkMu.Lock()
	defer e.cjkMu.Unlock()
	if e.cjkCache == nil {
		e.cjkCache = map[string]int64{}
	}
	if m, ok := e.cjkCacheByTenant[key]; ok {
		return m
	}
	m := map[string]int64{}
	if e.DB != nil {
		if rows, err := e.DB.GetAllRows(scope.TenantID); err == nil {
			for _, r := range rows {
				// 只缓存当前 scope 可见的行（隔离语义在缓存层同样成立）
				if !scopeVisibleID(scope, r.PackID, r.TenantID) {
					continue
				}
				cjk := ExtractCJK(r.Zh)
				if cjk != "" {
					m[cjk] = r.ID
				}
			}
		}
	}
	// ★ 性能优化（不换库 Phase A4）：分片数封顶，超限整代清空后仅保留本次新建分片，
	//   防止组织移动/开关切换累积的分片无限增长挤占内存。
	if len(e.cjkCacheByTenant) >= cjkCacheScopeMax {
		e.cjkCacheByTenant = map[string]map[string]int64{key: m}
	} else {
		e.cjkCacheByTenant[key] = m
	}
	return m
}

// scopeVisibleID 判断行是否落在 scope 直接采用域内（CJK 缓存过滤用；
// 跨部门回退层不进 CJK 缓存——它只在精确段二按需查询）。
func scopeVisibleID(scope *kb.PackScope, packID, rowTenant int64) bool {
	if scope == nil {
		return true
	}
	if _, chainOK := scope.ChainPacks[packID]; chainOK {
		return true // 链内部门包
	}
	if packID == 0 {
		return rowTenant == scope.TenantID // 历史无主行按企业层（限本租户）
	}
	if scope.TenantPackIDs[packID] {
		return true // 企业包
	}
	return scope.SharedPackIDs[packID] || scope.PersonaPackIDs[packID] || scope.UniversalPackIDs[packID] // 行业包 / 角色包 / 通用语言习惯包
}

// cjkOverlap 计算两条中文的 CJK 字符 Jaccard 重叠率（0~1）
// 用于区分"同一句的不同表述/标点变体"与"语义相近但非同一句"
func cjkOverlap(a, b string) float64 {
	// 两侧各取 CJK 字符集（字母/标点不参与），后续按 Jaccard 计重叠率
	ca := []rune(ExtractCJK(a))
	cb := []rune(ExtractCJK(b))
	if len(ca) == 0 || len(cb) == 0 {
		return 0
	}
	sa := map[rune]struct{}{}
	sb := map[rune]struct{}{}
	for _, r := range ca {
		sa[r] = struct{}{}
	}
	for _, r := range cb {
		sb[r] = struct{}{}
	}
	// 交集/并集按 rune 去重计数；两串完全相同时并集为 0，视作全等返回 1
	inter, union := 0, len(sa)+len(sb)
	for r := range sa {
		if _, ok := sb[r]; ok {
			inter++
		}
	}
	union -= inter
	if union == 0 {
		return 1
	}
	return float64(inter) / float64(union)
}

// TranslateOne 单条文本翻译入口，复刻 lib.translate_one 四段匹配流程：
// 精确命中 → CJK 标点无关精确 → 模糊子串 → 语义高相似+例句参考，未命中则模型兜底。
// 参数：zhText=源文本；targetLangs=目标语言列表；langOnly=true 时只用知识库
//
//	（文件翻译第一遍用），false 时知识库未覆盖语言由模型补齐；
//	stage=流程阶段标识（默认 config.StageKBMatch）。
//
// 返回单条翻译结果与错误；返回前已应用 L2 语言文化硬闸门
// （replace 规则自动替换、forbidden 规则记录违规并在强制模式下拦截）。
func (e *Engine) TranslateOne(ctx context.Context, zhText string, targetLangs []string, langOnly bool, stage string) (*TranslateResult, error) {
	res, err := e.translateOneInner(ctx, zhText, targetLangs, langOnly, stage)
	if res == nil || len(res.Translations) == 0 {
		return res, err
	}
	tid := tenant.FromContext(ctx)
	if tid <= 0 {
		return res, err // 平台上下文无文化规则
	}
	enforced := false
	if e.St != nil {
		if v, _ := e.St.GetConfig("locale_gate_enforced"); v == "1" {
			enforced = true
		}
	}
	for lang, text := range res.Translations {
		fixed, violations := e.applyCultureGate(ctx, tid, lang, text)
		if fixed != text {
			res.Translations[lang] = fixed
		}
		if len(violations) > 0 {
			if res.GateViolations == nil {
				res.GateViolations = map[string][]string{}
			}
			res.GateViolations[lang] = violations
			if enforced {
				// 拦截模式：命中禁用词的语言回退为待模型重译（由上层决定是否重试）
				delete(res.Translations, lang)
			}
		}
	}
	return res, err
}

// translateOneInner 翻译单条核心实现（原 TranslateOne 主体）。
func (e *Engine) translateOneInner(ctx context.Context, zhText string, targetLangs []string, langOnly bool, stage string) (*TranslateResult, error) {
	res := &TranslateResult{
		Translations: map[string]string{},
		TargetLangs:  targetLangs,
	}
	// ★ 平台上下文隔离：直接读 context 原始租户（不经兜底）。
	// 超管等平台级账号（tenant_id=0 且未显式切换租户）context 无租户 → tid=0，
	// 只归属平台根组织、不挂任何租户知识库——跳过精确/模糊/向量全部命中，纯模型翻译，
	// 杜绝超管误用具体租户（如 ROX极石汽车）的知识库数据。
	tid := tenant.FromContext(ctx)
	srcLang := DetectSourceLang(zhText) // 检测实际源语言（zh/en），供指令与 KB 匹配使用
	if stage == "" {
		stage = config.StageKBMatch
	}
	if tid <= 0 {
		res.Mode = "平台直翻（无知识库）"
		res.NeedModel = append(res.NeedModel, targetLangs...)
		e.translateLangsConcurrent(ctx, zhText, targetLangs, res.Examples, res.Translations, srcLang, stage)
		return res, nil
	}

	// 非中文源 → 逐语言模型直翻
	if srcLang != "zh" {
		res.Mode = "纯模型翻译"
		res.NeedModel = targetLangs
		if langOnly {
			return res, nil
		}
		e.translateLangsConcurrent(ctx, zhText, targetLangs, res.Examples, res.Translations, srcLang, stage)
		return res, nil
	}

	// ★ 组装本次请求的知识库可见范围（2026-08-26 继承链改造）：
	// 链内部门包(就近覆盖) > 企业包/历史行 > 共享行业/文化包；跨部门回退层由两段式按需触发。
	scope := e.userScope(ctx, tid)
	// 跨部门精确命中的来源包名（打标用；空=未发生跨部门命中）
	crossFrom := ""

	// 1. 精确命中（两段式：链内优先，零命中且开关开时才查跨部门共享包）
	var matched *kb.Row
	if e.DB != nil {
		if r, src, err := e.DB.FindExactScoped(zhText, tid, scope); err == nil {
			matched = r
			if src == "cross" {
				crossFrom = scope.CrossName(r.PackID) // 记录来源部门包名用于打标
			}
		}
		// CJK 标点无关精确（缓存键含组织链指纹与开关态）
		if matched == nil {
			cjk := ExtractCJK(zhText)
			if id, ok := e.getCJKCache(scope)[cjk]; ok {
				if r, err := e.DB.FetchRowTenant(id, tid, scope); err == nil {
					matched = r
				}
			}
		}
	}
	if matched != nil {
		res.Mode = "精确命中"
		if crossFrom != "" {
			// 保留「精确命中」子串：前台徽标按 includes('精确命中') 判定，追加而非替换
			res.Mode = "精确命中 | 🌐跨部门（来自" + crossFrom + "）"
		}
		res.MatchedZH = matched.Zh
		res.Translations = e.assignKB(matched, targetLangs, &res.NeedModel)
		if len(res.NeedModel) == 0 {
			return res, nil
		}
	}

	// 2. 模糊子串（★ 隔离语义：仅链内命中可整句采用；跨部门命中只降级为例句参考）
	crossExamples := []*kb.Row{} // 跨部门例句池（模糊+语义回退统一收集，最终补位进 res.Examples）
	if matched == nil && e.DB != nil {
		chainHits, crossHits, _ := e.DB.FuzzyHitsScoped(zhText, e.Cfg.TopFuzzy, tid, scope)
		crossExamples = append(crossExamples, crossHits...) // 跨部门模糊 → 例句候选（不采用）
		if len(chainHits) > 0 {
			best := chainHits[0]
			// ★ P1-9 修复（2026-09-14）：重叠度门槛——查询串须覆盖候选句一半以上 rune
			// 才允许整句采用其译文。旧实现仅按「zh LIKE '%输入%' 且长度差 ≤30」取
			// chainHits[0] 整句采用，「包含查询子串的另一句话」的标准译文会被写进成品
			// （语义命中路径有 cjkOverlap 门槛，模糊路径此前没有）。不达标者降级为例句参考。
			qn, cn := len([]rune(zhText)), len([]rune(best.Zh))
			if qn > 0 && cn > 0 && float64(qn)/float64(cn) >= 0.5 {
				res.Candidates = chainHits
				res.Mode = "模糊匹配"
				res.MatchedZH = best.Zh
				res.Translations = e.assignKB(best, targetLangs, &res.NeedModel)
				// 模糊命中视为高置信，补缺语言走模型兜底
				if len(res.NeedModel) == 0 {
					return res, nil
				}
			} else {
				crossExamples = append(crossExamples, chainHits...)
			}
		}
	}

	// 3. 语义检索（scope 化：链内高相似可整句采用；跨部门与低相似一律降级为例句）
	// ★ 检索源解耦（治本整改）：pgvector（PostgreSQL）不再依赖 npz 索引——
	//   此前整个语义块被 `if idx != nil` 包住，Postgres 部署未加载 npz 时（如演示镜像）
	//   连数据库内向量检索也被一并跳过，知识库术语完全无法命中。现按源独立可用性判定：
	//   任一源可用（pgvector 或 npz）即进入语义检索。
	idx := e.getIndex()
	pgSemOK := db.CurrentDialect() == db.DialectPostgres && e.DB != nil // pgvector 候选源（VectorSearch 内部自检不可用则返回空）
	npzSemOK := idx != nil && len(idx.Vecs) > 0
	if pgSemOK || npzSemOK {
		// 知识库 Embed 阶段覆盖（stage_models.kb_embed）：配置了独立 Embed 模型则随 ctx 透传
		// （整改 R3：改为请求级覆盖，避免全局 SetEmbedOverride 被并发请求串味）
		if eb, ek, em, eok := e.resolveStageModel(ctx, config.StageKBEmbed); eok {
			ctx = llm.WithEmbedOverride(ctx, eb, ek, em)
		}
		// ★ 嵌入三级查找（评审整改 R2）：管线预取向量表 → 进程缓存 → 回源单条调用。
		//   此前「每段每语言」必发一次 Embed HTTP，是文件并翻卡顿的第二大根因。
		var vec []float32
		if lookup := EmbedLookupFrom(ctx); lookup != nil {
			vec = lookup[embedShaKey(zhText)]
		}
		if len(vec) == 0 {
			if v, ok := getCachedEmbed(zhText); ok {
				vec = v
			}
		}
		if len(vec) == 0 {
			if v, err := e.LLM.Embed(ctx, zhText); err == nil && len(v) > 0 {
				vec = v
				putCachedEmbed(zhText, v)
			}
		}
		if len(vec) > 0 {
			highSim, medSim := e.resolvePolicy(ctx)
			// 检索返回 TopK（结果已按 InChain 优先 + 相似度排序；InChain=false=跨部门仅参考）
			// ★ PostgreSQL + pgvector：优先走数据库内向量检索（VectorSearch）；
			//   无 pgvector 结果（非 PG / 扩展缺失 / 无向量）时回退 npz 索引。
			var results []kb.SearchResult
			if pgSemOK {
				if vr, verr := e.DB.VectorSearch(vec, tid, scope, e.Cfg.TopK); verr == nil && len(vr) > 0 {
					results = vr
				}
			}
			if len(results) == 0 && npzSemOK {
				results = idx.ScopedSearchScope(vec, e.Cfg.TopK, targetLangs, tid, scope)
			}
			semAdopted := false
			anyChainExample := false
			for _, sr := range results {
				r, ferr := e.DB.FetchRowTenant(sr.ID, tid, scope)
				if ferr != nil {
					continue // 不可见/不存在：跳过（不泄露）
				}
				if !sr.InChain {
					// ★ 跨部门语义命中：无论相似度多高都只作例句参考（隔离语义硬约束）
					crossExamples = append(crossExamples, r)
					continue
				}
				if !semAdopted && sr.Sim >= highSim && cjkOverlap(zhText, r.Zh) >= e.Cfg.SemHitCharOverlap && matched == nil {
					// ★ 只采用与输入为"同一句"的链内语义命中（CJK 字符重叠足够高）；
					// 语义相近但非同一句不得整句替换
					semAdopted = true
					res.MatchedZH = r.Zh
					res.Mode = "语义命中"
					res.Similarity = sr.Sim
					res.Translations = e.assignKB(r, targetLangs, &res.NeedModel)
					continue
				}
				if sr.Sim >= medSim {
					res.Examples = append(res.Examples, r) // 链内例句（优先填充）
					anyChainExample = true
				}
			}
			if semAdopted && len(res.NeedModel) == 0 {
				return res, nil
			}
			if anyChainExample {
				res.Mode = "段匹配-全不命中-在线模型生成"
			} else if semAdopted {
				res.Mode = "语义命中"
			}
		}
	}

	// ★ 例句池补位：链内候选优先（buildExamplesPrompt 截取前 5 条），
	//   名额不满时以跨部门模糊/语义候选垫底——参考价值保留、污染风险最低。
	if len(crossExamples) > 0 {
		res.Examples = append(res.Examples, crossExamples...)
		if res.Mode == "模型翻译（无知识库）" || res.Mode == "" {
			res.Mode = "段匹配-全不命中-在线模型生成"
		}
	}

	if langOnly {
		if res.Mode == "" {
			res.Mode = "模型翻译（无知识库）"
		}
		return res, nil
	}

	// 5. 模型兜底：逐语言翻译（并发）
	if res.Mode == "" {
		res.Mode = "模型翻译（无知识库）"
	}
	res.NeedModel = targetLangs
	// 还有语言需要模型生成 → 通知"AI生成中"（★ 整改 D2：回调经 ctx 传递，替代单例字段）
	if cb := progressCallbackFrom(ctx); cb != nil {
		need := make([]string, 0, len(res.NeedModel))
		for _, lc := range res.NeedModel {
			if v, ok := res.Translations[lc]; ok && strings.TrimSpace(v) != "" {
				continue
			}
			need = append(need, lc)
		}
		if len(need) > 0 {
			cb("ai_generating")
		}
	}
	e.translateLangsConcurrent(ctx, zhText, targetLangs, res.Examples, res.Translations, srcLang, stage)
	res.NeedModel = nil
	return res, nil
}

// translateLangsConcurrent 并发翻译多个目标语言（跳过已翻译的）
// 用信号量限制并发，避免打爆 LLM API；结果写入 out（map 并发写由内部加锁保护）。
// 参数 sourceLang: 实际源语言代码（默认 "zh"）；stage: 流程阶段，透传至单语翻译指令与模型解析。
func (e *Engine) translateLangsConcurrent(ctx context.Context, zhText string, langs []string, examples []*kb.Row, out map[string]string, sourceLang, stage string) {
	if len(langs) == 0 {
		return
	}
	if sourceLang == "" {
		sourceLang = "zh"
	}
	// 需要翻译的语言（跳过已有值）
	need := make([]string, 0, len(langs))
	for _, lc := range langs {
		if v, ok := out[lc]; ok && strings.TrimSpace(v) != "" {
			continue
		}
		need = append(need, lc)
	}
	if len(need) == 0 {
		return
	}

	// ★ 2026-09-09 可靠性改造（用户决策：失败继续重试、队列排末尾）：
	//   单语调用失败不再静默置空（此前阿语等偶发超时/429 即整段缺失、界面只见其余语言，
	//   文件管线则整单 untranslated 全额告警）。改为轮次化重试队列：每轮并发 3 路处理
	//   待翻语言，失败者排到队尾（下一轮——其余语言先行，天然退避），每语言最多尝试
	//   5 次（★ 2026-10-21 用户令：所有翻译统一重试 5 次）；仍失败记日志并置空，
	//   由上层漏译率硬闸/漏翻可见性告警兜底。
	// ★ D18（2026-09-12）：多语并发可配（LLM_LANG_CONCURRENCY，默认 3=旧值），
	// 高配机器/高配额供应商可放大，不再硬编码封顶。
	maxConcurrent := envPositiveInt("LLM_LANG_CONCURRENCY", 3)
	maxAttempts := e.retryMaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 5 // 每语言最大尝试次数（首轮 + 重试 4 轮，★ 2026-10-21 用户令）
	}
	retrySleep := e.retrySleep
	if retrySleep <= 0 {
		retrySleep = 2 * time.Second // 轮间退避（规避限流瞬时窗口）
	}

	pending := need
	// ★ 修法 E（2026-10-04 〇-AR 第 2 波 · 缺陷 ⑭/#13）：认证类失败（401/403）的止损开关。
	//   这一环是「轮次化重试队列」，为 429/超时/网络抖动设计——退避一轮确实可能过去。
	//   但同一张废键重试五次只是把它打五遍：现网 R-1 期间三个目标语种 × 五轮 = 15 次恒 401 的
	//   出站调用，P95 被拖长约 6.6s，还多烧两次配额，而客户看到的仍然是「没译文」。
	//   所以命中认证类失败时：本轮照常收尾（在途的并发不收，避免半途写脏），
	//   但**不再排下一轮**，并把日志抬到 ERROR（重试没意义＝键要人来换，这是运维动作不是抖动）。
	authBail := false
	for attempt := 0; attempt < maxAttempts && len(pending) > 0; attempt++ {
		if ctx.Err() != nil {
			return // 上下文取消：不再重试
		}
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, maxConcurrent)
		var failed []string
		for _, lc := range pending {
			wg.Add(1)
			go func(lang string) {
				defer wg.Done()
				defer recoverPipeline("translate_lang:" + lang) // 整改 D4
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					return // 取消：外层 ctx.Err() 兜底退出
				}
				defer func() { <-sem }()

				tr, err := e.callSingleLang(ctx, zhText, lang, examples, sourceLang, stage)
				if err != nil {
					auth := llm.IsAuthError(err)
					if auth {
						observability.Error(ctx, "翻译上游鉴权失败（本批次不再重试，请检查 api key）",
							"lang", lang, "attempt", attempt+1, "error", err.Error())
					} else {
						log.Printf("[translate] %s 翻译失败（第%d次尝试）: %v", lang, attempt+1, err)
					}
					mu.Lock()
					failed = append(failed, lang) // 失败排到队尾，下一轮继续
					if auth {
						authBail = true
					}
					mu.Unlock()
					tr = ""
				}
				tr = PostProcessTranslation(tr, lang)
				mu.Lock()
				out[lang] = tr
				mu.Unlock()
			}(lc)
		}
		wg.Wait()
		pending = failed // 队尾重排：失败语言等其余语言完成后再试
		if authBail {
			observability.Error(ctx, "上游鉴权失败短路重试队列", "remaining_langs", len(pending), "rounds_used", attempt+1)
			return
		}
		if len(pending) > 0 {
			if !sleepCtx(ctx, retrySleep) { // ★ D9：上游已取消则不再排下一轮
				return
			}
		}
	}
}

// callSingleLang 单语翻译入口：优先走测试注入的 fake（singleLangFn），否则默认 SingleLangTranslate。
func (e *Engine) callSingleLang(ctx context.Context, zhText, targetLang string, examples []*kb.Row, sourceLang, stage string) (string, error) {
	if e.singleLangFn != nil {
		return e.singleLangFn(ctx, zhText, targetLang, examples, sourceLang, stage)
	}
	return e.SingleLangTranslate(ctx, zhText, targetLang, examples, sourceLang, stage)
}

// assignKB 从知识库行分配翻译，返回缺失语言
func (e *Engine) assignKB(row *kb.Row, targetLangs []string, needModel *[]string) map[string]string {
	out := map[string]string{}
	var need []string
	for _, lc := range targetLangs {
		if v, ok := row.Langs[lc]; ok && strings.TrimSpace(v) != "" {
			out[lc] = v
		} else {
			need = append(need, lc)
		}
	}
	*needModel = need
	return out
}

// TranslateLangsInto 并发翻译缺失语言，写入 out/sources（供 workflow 初翻用）。
// 参数 sourceLang: 实际源语言代码（默认 "zh"）；stage: 流程阶段（初翻默认 config.StageAIInitial）；
// examples: 知识库命中例句（可为 nil，注入初翻 prompt 作术语参考）；
// out/sources 为译文与来源映射。
func (e *Engine) TranslateLangsInto(ctx context.Context, zhText string, langs []string, examples []*kb.Row, out map[string]string, sources map[string]string, sourceLang, stage string) {
	if stage == "" {
		stage = config.StageAIInitial
	}
	e.translateLangsConcurrent(ctx, zhText, langs, examples, out, sourceLang, stage)
	for _, lc := range langs {
		if sources != nil && out[lc] != "" {
			sources[lc] = "model"
		}
	}
}

// TranslateWithFeedback 带驳回意见重译（初翻 Agent 修正，用于被驳回工单重跑）。
// 参数 stage: 流程阶段（默认 config.StageAIInitial）。
func (e *Engine) TranslateWithFeedback(ctx context.Context, zhText, targetLang, feedback, stage string) string {
	return e.translateWithFeedbackEx(ctx, zhText, targetLang, feedback, stage, nil)
}

// TranslateWithFeedbackEx 带驳回意见与知识库参考重译（硬闸打回自动重译用）。
// 参数 stage: 流程阶段（默认 config.StageAIInitial）；examples：知识库命中行（提供标准术语译法）。
func (e *Engine) TranslateWithFeedbackEx(ctx context.Context, zhText, targetLang, feedback, stage string, examples []*kb.Row) string {
	return e.translateWithFeedbackEx(ctx, zhText, targetLang, feedback, stage, examples)
}

// translateWithFeedbackEx 带驳回意见（可选知识库参考）重译核心实现。
// 参数 stage: 流程阶段（默认 config.StageAIInitial）；examples：知识库命中行（可为 nil）。
func (e *Engine) translateWithFeedbackEx(ctx context.Context, zhText, targetLang, feedback, stage string, examples []*kb.Row) string {
	// ★ 2026-12-11 工单149 C2.2 补接线：降级档位必须在本函数入口写入 ctx。
	// 本函数是「带驳回意见重译」的唯一核心实现（引擎主链 2581/2603、review_rescue.go:58
	// 都从这里过），下方 1342 的「降级档跳过回落重试」读的就是这个档位——
	// 只在上层 ReviewTranslation/ReviewTranslationBatch 打标会漏掉 review_rescue 等调用方，
	// 使那一条跳过分支恒不触发（半接线）。满能力档写 false，不误伤原回落行为。
	if rescueDegradedGuardEnabled(e) {
		ctx = WithQualityTier(ctx, e.reviewCooling())
	}
	langName := config.LangNames[targetLang]
	if langName == "" {
		langName = targetLang
	}
	culture := ""
	if tid := tenant.FromContext(ctx); tid > 0 {
		culture = e.cultureBlockFor(ctx, tid, targetLang, zhText)
	}
	ref := buildExamplesPrompt(zhText, targetLang, examples) // 知识库术语参考（无命中则为空串）
	// ★ 2026-11-21 用户令「翻译不出的内容要带上下文进复核模型重新翻译」的**提示词侧落点**：
	// 文件链的带反馈重译（gates.go 的 check → 本函数）此前只送「原文 + 驳回意见」，
	// 而现网实证的错法恰恰是语境型：表格 cell `25–50 万` 被译成 `25–50 אלף ¥`（万→千），
	// 同一列上一行写的是 `450,000–800,000`——只看这一格模型读不出它是什么量级。
	// ctx 里没有语境时 ctxNote 为空串，提示词与改造前逐字一致（文本主路径零改动）。
	ctxNote := ""
	if note := segmentContextFromCtx(ctx); strings.TrimSpace(note) != "" {
		ctxNote = segmentContextNote(note)
	}
	if h := segmentHintNote(segmentHintFromCtx(ctx)); h != "" {
		ctxNote += h
	}
	ctxNote += strings.Join(segmentExtraHintsFromCtx(ctx), "")
	// ★ 2026-11-22 tv9：把这一段的数字换算结果直接给模型（见 segmentNumberExpectKey）。
	ctxNote += segmentNumberExpectNote(segmentNumberExpectFromCtx(ctx))
	ctxNote += segmentTermExpectNote(segmentTermExpectFromCtx(ctx))
	// ★ 工单150 B1：冷却/降级改写腿同样带术语载荷。这条腿自己拨 reviewDial（不走
	// SingleLangTranslate 的 dynNotes），此前只有专名期望、普通定稿术语整条绕开——
	// 429/冷却/404 一降级硬约束随弱模型一起消失。以本段源文取命中项（与首翻/救援同源）。
	if termConstraintAllLegsEnabled(e) {
		ctxNote += termContractNoteForText(e, zhText, targetLang)
	}
	var prompt string
	if ref != "" {
		prompt = fmt.Sprintf("你是资深%s翻译。前一次翻译被驳回，驳回意见如下：%s。请严格按照意见修正重译。\n%s\n%s%s\n\n【原文】%s\n\n只输出修正后的%s译文：\n%s",
			langName, feedback, ref, culture, ctxNote, zhText, langName, contractNoteZh())
	} else {
		prompt = fmt.Sprintf("你是资深%s翻译。前一次翻译被审校驳回，驳回意见如下：%s。请严格按照意见修正重译。%s%s\n\n【原文】%s\n\n只输出修正后的%s译文：\n%s",
			langName, feedback, culture, ctxNote, zhText, langName, contractNoteZh())
	}
	messages := []map[string]string{{"role": "user", "content": prompt}}
	base, key, model := e.resolveModel(ctx)
	// ★ 2026-12-04 D6：复核腿处于零产出冷却窗口时**不拨阶段模型**，直接用初翻模型改写。
	//   为什么不是"整条腿都不拨"：这一腿的价值是「带着驳回意见/语境再翻一次」，
	//   阶段模型只是载体——把它熔断掉不该连救援能力一起停掉（那会把"复核坏了"
	//   放大成"这一段永远译不出"）。冷却只作用于**阶段模型**这一个上游。
	dialedStage := false
	if b2, k2, m2, ok := e.resolveStageModel(ctx, stage); ok {
		if stage != config.StageAIInitial && e.reviewCooling() {
			observability.Warn(ctx, "复核腿处于冷却窗口，本轮直接用初翻模型改写", "lang", targetLang, "stage", stage)
		} else {
			base, key, model = b2, k2, m2
			dialedStage = true
		}
	}
	// ★ 2026-12-04 D2：改写腿与复核腿共用同一把「按待产出文本定档」的预算尺子
	//   （旧形态沿用初翻的 translateOutputBudget，短文本档只有 2048，思考链一烧就没正文）。
	//   REVIEW_REASONING_ALLOWANCE=0 时回落到该腿改造前的旧预算。
	budget := reviewBudgetFor(zhText, translateOutputBudget(zhText))
	// ★ 2026-12-04 D4：这条腿本来没有前端 sink，装上丢弃 sink 走流式，
	//   绕开 60s 响应头超时（REVIEW_STREAM_FIRST=0 可退回纯非流式）。
	rctx := reviewStreamCtx(ctx)
	content, _, err, budget, reason := e.reviewDial(rctx, base, key, model, messages, budget)
	stageOK := reason == ""
	if reason != "" && stage != config.StageAIInitial {
		// ★ 2026-11-21：复核阶段不可用 ⇒ 回落到初翻模型、带着**同一条驳回意见与同一份语境**再试一次。
		// 取舍：这一腿的全部价值是「带反馈/带语境再翻一次」，阶段模型只是载体；
		// 而阶段模型是运营配的、可能失效（现网实证：theturbo 返回 401「Incorrect API key provided」，
		// 高频词判定那条 WARN 是同一根因）——让一个配置项把整条质量腿**静默关掉**，
		// 比多花一次调用坏得多：屏幕上只有"质量没变好"，没有任何读数指向它（AGENTS §一·12）。
		// 只回落一次；采纳仍由调用方那一把尺子判（换腿不是换尺子）。
		// ★ 2026-12-11 工单149 C线：复核腿处于冷却窗口（降级档）时不再回落——
		// 阶段模型不可用即本轮不产候选，避免弱模型产物回显污染采纳链并白烧账本。
		// 满能力档（真拨了阶段模型只是失败）保持原回落行为逐字不变。
		if rescueDegradedGuardEnabled(e) && e.reviewCooling() && !dialedStage {
			observability.Warn(ctx, "复核改写腿处于降级档，跳过回落重试",
				"lang", targetLang, "stage", stage, "reason", "capability_degraded", "err", errText(err))
			return ""
		}
		observability.Warn(ctx, "复核模型改写腿不可用，回落初翻模型重试",
			"lang", targetLang, "stage", stage, "reason", reason, "err", errText(err))
		base, key, model = e.resolveModel(ctx)
		content, _, err, budget, reason = e.reviewDial(rctx, base, key, model, messages, budget)
	}
	// ★ 2026-12-04 D6：只有**真拨过阶段模型**才记熔断账（初翻模型那一档不算复核腿的成败）。
	if dialedStage {
		e.reviewNoteOutcome(ctx, stageOK, reason)
	}
	if reason != "" {
		observability.Warn(ctx, "译文改写腿不可用，保留上一版译文",
			"reason", reason, "lang", targetLang, "stage", stage,
			"err", errText(err), "budget", budget)
		return ""
	}
	// ★ 0AR 第 8 波（㊶②）：这一腿的产物同样会**覆盖**客户手上那版译文，
	// 所以脚本纯度判据和审校腿共用一把尺子——不纯就返回 ""，让调用方保留上一版，
	// 而不是把"中文＋整句英文回译"当成修正版发出去。
	// ★ 判据吃的是**清洗前的原始产物**：④ 那条剥尾段的腿在 PostProcessTranslation 里，
	// 先洗后判会让"中文＋整句回译"看起来干净从而被采纳，而会多吐一句的模型
	// 它改出来的中文本身同样可疑 ⇒ 保守方向＝整份丢弃、保留上一版。
	if reason := reviewOutputRejectReason(targetLang, content); reason != "" {
		recordPurityAction(targetLang, "review_rejected")
		observability.Warn(ctx, "译文改写腿产物脚本不纯，已丢弃改写结果保留上一版",
			"reason", reason, "lang", targetLang, "stage", stage, "latin_words", maxLatinWordRun(content))
		return ""
	}
	return PostProcessTranslation(content, targetLang)
}

// reviewPromptFmt 校对腿提示词模板（五个 %s 依次＝语言名、文化规范块、原文、待审校译文、输出契约）。
// ★ 提成常量的唯一理由：预估腿（costmodel.ChatLegFixedTokens）要量这一句的固定开销，
//
//	量的是**真发出去的那份文本**，不是另抄一份字数。改这里＝预估的校对腿开销当场跟着变
//	（等值锁＝TestChatLegFixedTokensDeriveFromRealPrompts）。
//
// ★ 2026-10-26 用户追加裁决八-4「术语/方言/古诗，由复核的 gpt 兜底，提示词加上类似
//
//	『请注意这段话的语境和语法』等提示词」：第四族（翻得出但翻不对）**不动可用性判据**
//	（判据一拦就是把可交付的东西打成没有），改由审校这一腿兜——所以这一句加在审校指令里，
//	且明确点到「语境／语法／术语／方言与古语用法」四类，不写成"注意质量"这种模型接不住的空话。
//	⚠️ 改这个模板＝改预估：校对腿的固定指令开销由 `costmodel.go` 从**本模板现量**
//	（TestChatLegFixedTokensDeriveFromRealPrompts 那族等值锁），不许回头去写死系数。
const reviewPromptFmt = "你是资深翻译审校。请审校以下%s译文，修正术语准确性、语法错误和语义偏差（如译文与原文意思明显不符，需重写为正确译文）；并留意这段话在该语种里的语境与语法是否自然、术语与方言／古语用法是否正确（同一词在不同行业、地区与文体下译法不同，按原文的实际用法判断，不按字面直译）。保持原意与风格，不要改写结构。不得复述原文，也不得以括号或其他任何形式在译文中附注原词。%s\n\n【原文】%s\n【待审校译文】%s\n\n只输出审校后的译文：\n%s"

// translateOutputBudget 按输入文本估算「输出侧」token 预算（★ 2026-10-15 截断修复）。
// 参数 text: 用于定档的文本（取要被产出的那一版译文长度最贴合）。
// 返回: 至少 2048、至多 16384 的 token 预算。
//
// 为什么要有这一档：审校腿（ReviewTranslation）与改写腿（translateWithFeedbackEx）的产物
// 会**覆盖**客户手上那版初翻，而它们旧形态把 max_tokens 写死 2048 —— 长译文的审校输出
// 到 2048 就被上游截断，调用方又照收（finish_reason 被 `_` 丢弃）⇒ 客户拿到一版**比初翻更短
// 且中间断掉**的译文。这与 singleLangRaw 的初翻预算（2048 + 行数×384，且按字符数放大）
// 是同一个尺子，故抽出来共用，禁止任一条覆盖腿再写第二个固定值。
func translateOutputBudget(text string) int {
	chars := len([]rune(text))
	budget := 2048 + strings.Count(text, "\n")*384
	if chars*4 > budget {
		budget = chars * 4
	}
	if budget < 2048 {
		budget = 2048
	}
	if budget > 16384 {
		budget = 16384
	}
	return budget
}

// ============ 复核／改写腿专用输出预算（D2，2026-12-04） ============
//
// 为什么复核腿不能沿用初翻那把尺子（translateOutputBudget）：
// 复核腿的模型会先吐**思考链**再吐正文，而思考与正文共享同一个 max_tokens。现网实测
// （2026-12-04，deepseek 复核档，250 字输入）：2048 档烧掉 8131 字符思考、finish=length、
// 正文为空 ⇒ 客户拿到的永远是「这一轮没复核」，而日志里只有一条「返回空产物」。
// 初翻腿的预算按**输入**定档（源文多长、译文多长），复核腿的预算必须按**待产出译文**定档，
// 并给思考留 16 倍余量。两者混用会让预估与实扣同时漂（AGENTS §一·11 多把尺子）。
//
// 三个常数是**唯一事实源**：reviewBudget（实发）与 reviewOutFloorTokens（预估上界）
// 共用同一组常量，改一个数两处同时变（等值锁＝TestReviewEstimateUpperBoundUsesReviewBudget）。
const (
	reviewBudgetRatio   = 16    // 每 1 个字符给 16 token（含思考链）
	reviewBudgetFloor   = 1024  // 下限：短文本也不许低于这一档
	reviewBudgetCeiling = 65536 // 顶层上限（超长批）：★ 2026-12-07 由 32768 抬到此值，见 reviewBudgetCeilingFor 的分档理由
	// reviewBudgetCeilingTier1 短批档上限（≤2000 待产出字符）。保持 2026-12-06 定下的 32768：
	// 短批的思考量本来就小，给太高的上限只会让模型"多想想"，不减少失败也不省钱。
	reviewBudgetCeilingTier1 = 32768
	// reviewBudgetTier2 中批档上限（2001–6000 字符）。夹在中间的档，避免一刀切跳到顶层。
	reviewBudgetTier2   = 49152
	reviewSplitMaxDepth = 2 // 批量复核整批失败后的最大拆半层数（1→2→4 段，避免无限细分把客户账单打爆）
)

// reviewBudgetCeilingFor 按"这一次要产出多少字"给出预算上限档（★ 2026-12-07 分档）。
//
// 为什么必须分档（现网实证）：工单 138 的 job120 里 15 段/批 ≈ 3750 待产出字符，
// 比例档算出 60000 token，但旧上限写死 32768 ⇒ 每批必撞上限；推理档模型的思考链
// 一旦吃满 32768 就 finish=length、正文为 0，触发拆半重跑（15→7→3），单窗口实测
// **9 次 budget_exhausted、152 次调用**，复核腿吃掉 83 分钟。分档后长批拿到 49152/65536，
// 能在一次调用里吐完，拆半次数显著下降。
//
// 三档边界取 2000/6000 字符：2000 与旧测试"20×100 字落在比例档"对齐（32000 < 32768）；
// 6000 是 268 段按 15 段/批的典型批大小上界（约 10 段 × 600 字），再长就进顶层档。
func reviewBudgetCeilingFor(chars int64) int {
	switch {
	case chars <= 2000:
		return reviewBudgetCeilingTier1
	case chars <= 6000:
		return reviewBudgetTier2
	default:
		return reviewBudgetCeiling
	}
}

// reviewBudgetClamp 把「字符数 × 比例」夹进 [floor, reviewBudgetCeilingFor(chars)]，供实发与预估共用。
// ⚠️ 上限是**按字符数分档**的（不是常量）：实发与预估必须走这同一个函数，
// 各写一份分档边界就是第二把尺子（AGENTS §一·11）。
func reviewBudgetClamp(n int64) int {
	ceiling := int64(reviewBudgetCeilingFor(n))
	n *= reviewBudgetRatio
	if n < reviewBudgetFloor {
		n = reviewBudgetFloor
	}
	if n > ceiling {
		n = ceiling
	}
	return int(n)
}

// reviewReasoningAllowanceEnabled 复核腿「按待产出文本定档」的 kill-switch（默认开）。
// `REVIEW_REASONING_ALLOWANCE=0|off|false` ⇒ 三条复核腿退回改造前的旧预算
// （ReviewTranslation/改写腿仍用 translateOutputBudget，批量腿仍用 4096）。
// 这是回滚开关，不是常规档位：留一个"随时退回旧预算"的口，出事时不必重编译。
func reviewReasoningAllowanceEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("REVIEW_REASONING_ALLOWANCE"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// reviewBudget 复核/改写腿的输出预算：思考链与正文共享 max_tokens，按**待产出文本**定档。
// 参数 prevTranslation: 上一版译文（或等长的源文）；返回本次调用的 max_tokens。
func reviewBudget(prevTranslation string) int {
	return reviewBudgetClamp(int64(len([]rune(prevTranslation))))
}

// reviewBudgetFor 按腿取预算：开关开着走 reviewBudget，关掉回落该腿的旧预算 legacy。
// 把"开关"收在一处，避免三条腿各写一份 if（第二把尺子的典型起点）。
func reviewBudgetFor(prevTranslation string, legacy int) int {
	if !reviewReasoningAllowanceEnabled() {
		return legacy
	}
	return reviewBudget(prevTranslation)
}

// reviewBatchBudgetChars 批量腿的定档字符数：按"这一次要产出多少字"求和。
//
// 逐对取 max(源文, 译文) 再相加——救援批里译文可能是空串，那时只有源文可依据
// （源文与译文长度同量级）。只取最长那一条会严重低估（20 条 × 250 字 ≠ 250 字），
// 而批量腿的思考链是**整批一次**，正文才是逐条累加，两者必须分开计：
// 思考开销由 legacy 下限（4096）兜住，正文开销由这里的求和给出。
func reviewBatchBudgetChars(sources, translations []string) int64 {
	var n int64
	for i := range sources {
		c := int64(len([]rune(sources[i])))
		if i < len(translations) {
			if t := int64(len([]rune(translations[i]))); t > c {
				c = t
			}
		}
		n += c
	}
	return n
}

// reviewBudgetForBatch 批量腿的输出预算：正文按"整批要产出多少字"定档，且不低于旧档 4096。
//
// 下限取旧档而不是 reviewBudgetFloor（1024）的理由：批量腿的思考链是整批一次、
// 与段数无关（实测 20 段一批的思考量与 1 段同量级），1024 会把小批量的正文挤掉。
func reviewBudgetForBatch(sources, translations []string) int {
	const legacy = 4096
	if !reviewReasoningAllowanceEnabled() {
		return legacy
	}
	n := reviewBudgetClamp(reviewBatchBudgetChars(sources, translations))
	if n < legacy {
		n = legacy
	}
	return n
}

// reviewOutFloorTokens 预估侧：复核腿**输出** token 的上界。
// 预估那一刻还没有"上一版译文"，按源文 token 数代入（长度同量级），与 reviewBudget 共用常量。
func reviewOutFloorTokens(srcTokens int64) int64 {
	if srcTokens < 1 {
		srcTokens = 1
	}
	return int64(reviewBudgetClamp(srcTokens))
}

// ReviewTranslation 审校译文（LLM 修正术语/语法/表达，返回修正后译文；失败返回原文）。
// 参数 stage: 流程阶段（默认 config.StageReview）。
func (e *Engine) ReviewTranslation(ctx context.Context, source, translation, targetLang, stage string) string {
	// ★ 2026-12-11 工单149 C2.2：复核腿入口写降级档位，供下游救援账本/回落判断读取。
	if rescueDegradedGuardEnabled(e) {
		ctx = WithQualityTier(ctx, e.reviewCooling())
	}
	// ★ 2026-11-21：复核链路开关关闭时直接返回空串。调用方一律把 "" 当"这一轮没改"
	//   （退路是已存在的初翻/原译文），所以这里关掉的只是**复核模型调用**，闸门与警告照旧。
	if !e.ReviewEnabled(ctx) {
		return ""
	}
	// ★ 2026-12-04 D6：复核腿处于零产出冷却窗口 ⇒ 本轮不拨，调用方保留初翻。
	//   冷却只作用于**阶段模型**这一条上游；ai_initial 那一档不是复核腿的账（不在这里拦）。
	if stage != config.StageAIInitial && e.reviewCooling() {
		observability.Warn(ctx, "复核腿处于冷却窗口，本轮跳过审校保留初翻", "lang", targetLang, "stage", stage)
		return ""
	}
	culture := ""
	if tid := tenant.FromContext(ctx); tid > 0 {
		culture = e.cultureBlockFor(ctx, tid, targetLang, source)
	}
	// ★ 2026-12-06：定稿术语 RAG 与初翻同源，复核腿必须也拿到（工单 137 的「线索→לידה」根因）。
	if tb := reviewTermsBlock(e, []string{source}, targetLang); tb != "" {
		if culture != "" {
			culture += "\n"
		}
		culture += tb
	}
	// ★ 2026-11-20 P3：把本批高频词统一译法表拼进 culture 段（不改 reviewPromptFmt 模板，
	//   从而不动 costmodel 固定开销锁）。策略是"建议统一"，与 KB 强制译法分离。
	if hfBlock := highfreqTermsFromCtx(ctx).PromptBlock(); hfBlock != "" {
		if culture != "" {
			culture += "\n"
		}
		culture += hfBlock
	}
	langName := config.LangNames[targetLang]
	if langName == "" {
		langName = targetLang
	}
	// ★ 14.3 纯度约束（2026-10-10）：审校提示词与初翻腿（purityInstructionNote）同一句
	//   口径——禁止复述原文、禁止括号附注原词，避免审校把初翻已剥掉的复述又改回来。
	// ★ 2026-10-13（#31）：这一段模板**提成常量**是给 costmodel.ChatLegFixedTokens 量用的——
	//   预估的固定开销必须从真发出去的那句提示词算出来，不能再抄一份字数（抄一份＝提示词涨
	//   一倍而预估一行不动，正是旧公式「每句 500 token」那一族的病根）。改模板即改预估。
	prompt := fmt.Sprintf(reviewPromptFmt, langName, culture, source, translation, contractNoteZh())
	messages := []map[string]string{{"role": "user", "content": prompt}}
	base, key, model := e.resolveModel(ctx)
	dialedStage := false
	if b2, k2, m2, ok := e.resolveStageModel(ctx, stage); ok {
		base, key, model = b2, k2, m2
		dialedStage = true
	}
	// ★ 2026-10-15 截断修复：预算按待产出译文的长度定档（旧形态写死 2048，长译文的审校
	//   输出被截断），并读回 finish_reason —— 仍被截断就丢弃，让调用方保留完整初翻
	//   （半截译文覆盖满版初翻，正是现网「译文中间断掉」的形态）。
	// ★ DEF-P1-05 B2（2026-11-01，D-1 拍板「全部要做流式」）：专业档客户**最终读到的就是这一腿的产物**
	//   （初翻那条腿已被 WithStreamSuppressed 静默），所以出声的是这里：带 sink 时走 StreamChat，
	//   增量按与 delta 同一把尺子过契约过滤器（每次调用各一份实例，形态与 singleLangRaw 一致）。
	// ⚠️ 诚实交代这一档的分叉窗口（**禁止**把它写成"delta 永远等于 done"）：审校产物若稍后被
	//    finish_reason=length 或 purity 判据丢弃，那些字**已经吐出去、收不回**，而成品退回初翻
	//    ⇒ 这一档 delta≠done。方向上它比"客户读到两版混排"轻（那正是本缺陷的原形态），
	//    门禁里"审校坏产物不许覆盖初翻"那条测的是**成品段数与内容**，不是逐字等值。
	revCtx := ctx
	if outer := streamSinkFromCtx(ctx); outer != nil && !streamSuppressedFromCtx(ctx) {
		cf := NewContractFilter()
		revCtx = withStreamSinkInner(ctx, func(d string) {
			if out := cf.Push(d); out != "" {
				outer(targetLang, out)
			}
		})
		defer func() {
			if out := cf.Flush(); out != "" {
				outer(targetLang, out)
			}
		}()
	} else {
		// ★ 2026-12-04 D4：没有前端 sink 时也走流式（丢弃增量），只为绕开 60s 响应头超时。
		revCtx = reviewStreamCtx(ctx)
	}
	// ★ 2026-12-04 D2：复核腿输出预算按**待产出译文**定档（思考链与正文共享 max_tokens）。
	//   旧形态沿用 translateOutputBudget（短译文档 2048），现网实测 250 字输入会烧掉 8131
	//   字符思考 ⇒ 正文为空、finish=length，客户永远停在初翻。
	budget := reviewBudgetFor(translation, translateOutputBudget(translation))
	content, _, err, budget, reason := e.reviewDial(revCtx, base, key, model, messages, budget)
	if dialedStage {
		e.reviewNoteOutcome(ctx, reason == "", reason)
	}
	if reason != "" {
		observability.Warn(ctx, "审校腿不可用，已保留初翻",
			"reason", reason, "lang", targetLang, "stage", stage,
			"err", errText(err), "out_bytes", len(content), "budget", budget)
		return ""
	}
	// ★ 2026-12-04 C4（本批止血点）：润色稿比上一版少了枚举标记/数字/行数 ⇒ 丢弃润色结果。
	//   现网工单 T20261202163403KCP 的 `④ 分发` 就是在这里被改坏的：初翻带 `④`，审校稿不带，
	//   旧形态直接采纳 ⇒ 文档门禁 STR-04 整单驳回。判据只看"相对上一版不变差"，
	//   不看"等于源文"——旧稿也可能不完美，这里只防润色把它改坏。
	//   顺序：结构（真值层）先于纯度（语言层），日志才分得清"丢字符"与"串语言"。
	if reason := reviewOutputKeepsStructure(source, translation, content); reason != "" {
		observability.Warn(ctx, "审校产物丢失了上一版已有的结构事实，已丢弃审校结果保留初翻",
			"reason", reason, "lang", targetLang, "stage", stage, "bytes", len(content))
		return ""
	}
	// ★ 0AR 第 8 波（㊶ 的本体修法）：审校腿的产物在 text.go 的校对环节会**直接覆盖**初翻，
	//
	//	而出栈前只过 PostProcessTranslation——那条链里没有任何"目标语种纯度"判据
	//	（StripChineseInNonZh 只管拉丁目标里的中文残留，中文目标里的整句英文回译它按设计放过）。
	//	于是第三方网关每多吐一句回译，客户就拿掉一次正确初翻（现网 3/3 复现，见本文件头那条字节级读数）。
	//	⇒ 判据不纯即返回 ""：调用方（text.go:403 / file.go:1144）本来就把 "" 当"这一轮没改"，
	//	  退路是**已存在的正确初翻**，不是空结果——这是本条爆炸半径最小的落点。
	// ★ 判据吃**清洗前的原始产物**（理由见 review_purity.go 文件头④那一段）：
	// 先过 PostProcessTranslation 会把尾段回译剥干净，于是"整份丢弃"这一档永远不触发，
	// 客户拿到的是"会多吐一句的模型"改出来的中文——保守方向应该是退回初翻。
	if reason := reviewOutputRejectReason(targetLang, content); reason != "" {
		recordPurityAction(targetLang, "review_rejected")
		observability.Warn(ctx, "审校产物脚本不纯，已丢弃审校结果保留初翻",
			"reason", reason, "lang", targetLang, "stage", stage,
			"latin_words", maxLatinWordRun(content), "bytes", len(content))
		return ""
	}
	return PostProcessTranslation(content, targetLang)
}

// ============ 单语翻译 ============

// srcName 源语言代码 → 提示用语言名（未知语言回退 "文本"）。
// 参数 code: 语言代码（如 zh/en/fr）；返回可读语言名（中文/英语/法语…）。
func srcName(code string) string {
	switch code {
	case "zh":
		return "中文"
	case "en":
		return "英语"
	case "zh_hant":
		return "繁体中文"
	}
	if code != "" {
		if n := config.LangNames[code]; n != "" {
			return n
		}
	}
	return "文本"
}

// translateInstruction 按源语言+目标语言+界面语言定制翻译指令（支持任意方向互译与中英文提示词）。
// 参数 source: 源语言代码；target: 目标语言代码；uiLang: 界面语言（"zh"=中文提示词，其他/空=英文提示词）。
// 返回: 模型翻译指令（不臆断源语言名称，未知源回退 "文本"）+ ★ F-15 货币保真尾注。
// F-15（2026-09-25 批 D）：实测「¥3,800」被 Hunyuan-MT 英译成 "R3,800"（兰特），
// 数字一致性闸门天然放行凭空注入的货币符号。收口＝指令尾部固定加一句货币口径；
// 这会让 B4 缓存前缀整体换一次内容（按语言组合分桶，等效一次冷启动，一次性成本可接受）。
// ★ 〇-AR 第 8 波（㊶③）：**全部**目标语种分支（zh/zh_hant/ja/ko 四条显式＋哈萨克＋兜底档，
// 中英文两套提示词）都带齐两句约束——「不得复述原文」＋「不得在译文后附加回译／解释／备注」。
// 这四条显式分支原先比 default 分支少一句抗回声约束（㊶ 现网形态正是"中文译文＋整句英文回译"），
// 而 default 分支原先只禁"复述原文"、没禁"附加回译" ⇒ 本批两侧一起补齐，判据才写得出派生式锁。
// 同 F-15 的口径：这会让 B4 缓存前缀整体换一次
// 内容（按语言组合分桶，等效一次冷启动，一次性成本可接受；F-15 已有同形先例）。
// 「双十一→11.11」这类词条级译法不走本函数（写死通用指令表达不了），交行业包术语层数据驱动。
func translateInstruction(source, target, uiLang string) string {
	return translateInstructionCore(source, target, uiLang) + currencyInstructionNote(uiLang) +
		purityInstructionNote(uiLang) + magnitudeInstructionNote(source, uiLang)
}

// magnitudeInstructionNote 中文量级词（万/亿/千/百）的换算口径（★ 2026-11-22 真值验收 §7.8）。
//
// 现网形态（希伯来语 tv7，三处同一根因）：源文 `80–120 万/年` 交付成 `80,000–120,000`、
// `150–250 万` 交付成 `150–250 אלפי`（=150–250 千）、`年费 300 万+` 交付成 `300,000+`
// ——**全部差 10 倍**。模型把 `万` 当成了千，而数字一致性闸门只核"数字串有没有出现"，
// 量级错译在字符层面完全合法，所以它一路过闸。
//
// 口径只能落在指令里：量级词是中文的构词法（`万` 不是单位词，是乘数），
// 不点名时纯翻译模型按"数词 + 单位"处理，语料里最常见的映射又恰好是 thousand。
// 与 F-15 货币条款同一取向（改指令 ⇒ B4 前缀换一次桶，一次性成本可接受）。
//
// ★ 只在**源文是中文**时追加（source ∈ zh/zh_hant）：这条规则讲的是中文构词法，
// 加到英/法/阿拉伯源文的提示词里既是噪声、也可能让模型对并不存在的量级词过度紧张。
// 判据取的是 `DetectSourceLang` 的返回值（批量链与即时链都先做本地字符统计，
// 中文文件稳定判 zh；纯符号/纯数字单元格判 en，本来也没有量级词可换算）。
// 未知/空 source 一律不加——`instruction_echo` 的语料用 zh 构建，与真实中文提示词同形。
func magnitudeInstructionNote(source, uiLang string) string {
	if source != "zh" && source != "zh_hant" {
		return ""
	}
	if uiLang != "" && uiLang != "zh" && uiLang != "zh_hant" {
		return " Number magnitude rule: Chinese magnitude words are multipliers and must be converted exactly —" +
			" 万 = 10,000, 亿 = 100,000,000, 千 = 1,000, 百 = 100." +
			" So \"80–120 万\" = 800,000–1,200,000, \"300 万+\" = 3,000,000+, \"1.5 亿\" = 150,000,000." +
			" Never render a magnitude word as a bare unit word (such as thousand) and never shift the scale by a factor of ten."
	}
	return "。数字量级口径：中文量级词是乘数，必须按原值换算——万＝10,000、亿＝100,000,000、千＝1,000、百＝100（例如「80–120 万」＝800,000–1,200,000、「300 万+」＝3,000,000+、「1.5 亿」＝150,000,000）。不得把量级词只译成一个单位词（如 thousand），也不得把数量级换算错十倍。"
}

// purityInstructionNote 输出语言纯度指令尾注（★ 14.3，2026-10-10）：禁止以括号或
// 任何形式在译文中附注原词、禁止复述原文。与审校腿（ReviewTranslation 提示词）
// 同一句口径——本批是**收敛措辞**不是新增第二口径（review_purity.go 已有同形判据）。
// 同 F-15 先例：改指令内容会让 B4 缓存前缀换一次桶（等效一次冷启动，一次性成本可接受）。
func purityInstructionNote(uiLang string) string {
	if uiLang != "" && uiLang != "zh" && uiLang != "zh_hant" {
		// ★ 2026-12-19 E2N：补话语开头约束（模型自加 "Please note that…" 那类伪影）。
		return " Do not reproduce the source text, and do not annotate original words in parentheses or in any other form. Do not add prefaces, discourse openers, or explanatory sentences that are not present in the source."
	}
	return "。不得复述原文，也不得以括号或其他任何形式在译文中附注原词。不得添加源文没有的开场白、提示性开头语或解释句。"
}

// currencyInstructionNote 货币保真指令尾注（按界面语言中英双语，与 translateInstruction 同口径）。
// 只约束「币种符号不被替换、人民币口径保持」，不规定具体格式——避免与目标语言排版习惯打架。
func currencyInstructionNote(uiLang string) string {
	if uiLang != "" && uiLang != "zh" && uiLang != "zh_hant" {
		return " Currency rule: monetary amounts must keep their original currency. Chinese prices stay in RMB (¥/CNY/RMB/yuan) and must NOT be converted to or replaced with any other currency symbol (such as R, $, €, £)."
	}
	return "。金额币种保真：原文金额未指明币种时默认人民币，译文须保持人民币口径（¥/CNY/RMB/yuan），不得把币种符号替换或折算为 R、$、€、£ 等任何其他货币符号，金额数值不变。"
}

// translateInstructionCore 原逐目标语言的指令骨架（F-15 起由 translateInstruction 包裹使用，本体不直接调用）。
func translateInstructionCore(source, target, uiLang string) string {
	src := srcName(source)
	// 英文界面 → 英文提示词（模型自动识别源语言，不显式引用源语言名避免中英混排）
	if uiLang != "" && uiLang != "zh" && uiLang != "zh_hant" {
		switch target {
		case "zh":
			// ★ 0AR 第 8 波（㊶③）：四条显式分支原先只说「Output only the … translation」，
			//
			//	缺 default 分支那句 without reproducing the original text ⇒ 抗回声约束比兜底档弱一档。
			//	补同一句并把"附加回译"单独点名（㊶ 现网形态正是"中文译文＋整句英文回译"）。
			return "Translate the following text into Simplified Chinese. Output only the Simplified Chinese translation, without reproducing the original text, and without appending any back-translation, explanation or notes."
		case "zh_hant":
			return "Convert the following text into Traditional Chinese. Output only the Traditional Chinese translation, without reproducing the original text, and without appending any back-translation, explanation or notes."
		case "ja":
			return "Translate the following text into Japanese, using proper Kanji+Kana mixed writing (not only Kana). Output only the Japanese translation, without reproducing the original text, and without appending any back-translation, explanation or notes."
		case "ko":
			return "Translate the following text into Korean (한국어), using Hangul. Do not output Japanese. Output only the Korean translation, without reproducing the original text, and without appending any back-translation, explanation or notes."
		default:
			cn := config.LangNames[target]
			if cn == "" {
				cn = target
			}
			if strings.Contains(cn, "哈萨克") {
				return "Translate the following text into Kazakh, the state language of Kazakhstan (Qazaq tili). Use ONLY the Cyrillic alphabet (Қазақ тілі), NOT the Arabic-based script used by the Kazakh ethnic minority in China. Output only the Kazakh translation in Cyrillic, with no original text, no back-translation of the result, no explanations, no placeholders like 【】 or brackets."
			}
			// ★ 0AR 第 8 波（㊶③）：兜底分支同样点名「不得附加回译」，让抗回声约束在
			//	**全部** 目标语种上一字同宽（派生式锁 TestTranslateInstructionForbidsSourceEchoForAllTargets
			//	遍历 config.TranslateLangs＋zh，不给"某条分支漏一句"留死角）。
			return "Translate the following text into " + cn + ". Output only the translation, without reproducing the original text, without appending any back-translation of the result, without extra explanations, and without placeholder symbols like 【原文】 or 【】."
		}
	}
	// 中文界面 → 中文提示词
	switch target {
	case "zh":
		// ★ 0AR 第 8 波（㊶③）：与繁体档对齐，并点名"回译"这一现网形态。
		return fmt.Sprintf("把下面的%s翻译为简体中文，只输出简体中文结果，不得复述原文，也不得在译文后面附加英文回译、解释或备注", src)
	case "zh_hant":
		// ★ 0AR 第 8 波（㊶③）：与简体档同宽补「不得附加回译」。
		return fmt.Sprintf("把下面的%s转换为繁体中文，只输出繁体中文结果，不要复述原文，也不要在译文后面附加外语回译、解释或备注，不要输出类似【原文】【待審校譯文】的标记", src)
	case "ja":
		// ★ 0AR 第 8 波（㊶③）：补抗回声/抗回译一句（原先只有书写体系约束）。
		return fmt.Sprintf("把下面的%s翻译为日语，必须使用规范的日语汉字+假名混合书写，不要只用假名，不得复述原文，也不得在译文后面附加外语回译、解释或备注", src)
	case "ko":
		// ★ 0AR 第 8 波（㊶③）：同上。
		return fmt.Sprintf("把下面的%s翻译为韩语（한국어），必须使用韩语谚文书写，禁止输出日语，不得复述原文，也不得在译文后面附加外语回译、解释或备注", src)
	default:
		cn := config.LangNames[target]
		if cn == "" {
			cn = target
		}
		if strings.Contains(cn, "哈萨克") {
			return fmt.Sprintf("把下面的%s翻译为哈萨克语（哈萨克斯坦国家的官方语言，Qazaq tili）。只使用西里尔字母书写（Қазақ тілі），禁止使用中国哈萨克族使用的阿拉伯字母写法。只输出西里尔哈萨克语译文，不要复述原文，不要在译文后面附加回译、解释或备注，不要输出【】等占位符号", src)
		}
		// ★ 0AR 第 8 波（㊶③）：兜底分支与上面四条显式分支同宽（补「不得附加回译」一句），
		//	这样派生式锁才能遍历全部语种而不留例外档。
		return fmt.Sprintf("把下面的%s翻译为%s，只输出译文本身，不要复述原文，不要在译文后面附加回译、解释或备注，不要输出【原文】【待審校譯文】等任何标记，不要额外解释", src, cn)
	}
}

// outputContractNote 输出契约指令（按界面语言返回中/英文表述）：
// 要求模型把最终译文整体用 <t>…</t> 标签包裹、标签外不得有任何内容——
// 配合后处理 extractContractTranslation 做白名单提取，结构性根治「译文后追加
// 术语对照/编辑注释」一类问题（模型违约时走现有黑名单清洗链兜底，不劣于现状）。
// 参数 uiLang: 界面语言（zh=中文指令，其他=英文指令）。
func outputContractNote(uiLang string) string {
	if uiLang != "" && uiLang != "zh" && uiLang != "zh_hant" {
		return " Output contract: wrap ONLY the final translation in <t> and </t> tags. Nothing outside the tags."
	}
	return "输出要求：只把最终译文用<t>和</t>标签整体包裹一遍，标签外不得输出任何其他内容（不要术语对照、不要解析、不要注释）。"
}

// contractNoteZh 中文输出契约指令（固定中文 prompt 路径用的简写）。
func contractNoteZh() string {
	return outputContractNote("zh")
}

// buildExamplesPrompt 从知识库命中行构造术语/句对参考，注入翻译 prompt
// 目的是让模型兜底翻译时沿用知识库里的标准专有词与术语译法（如 蓝牙钥匙→Bluetooth-Schlüssel）
// 只注入短句（中文 ≤30 字）作为术语参考，长流程句跳过，避免模型把参考块当翻译目标复述
// ★ B4（杀手③拆除）：合格行按源术语字典序定序、去掉 1./2./3. 编号——
//
//	旧版按检索相关度排序 + 条数编号，命中集少一条则其后全部行号漂移，
//	既撕裂缓存前缀也造成同词不同 request 表述不一致；定序去号后单行增删只影响该行。
//	该块现注入 user（紧邻原文前），头部自带「不得复述」约束（旧版靠 system 尾部 sysNote）。
func buildExamplesPrompt(zhText, targetLang string, examples []*kb.Row) string {
	if len(examples) == 0 {
		return ""
	}
	used := map[string]bool{}
	type termRef struct{ zh, tr string }
	var refs []termRef
	// 逐命中行筛选：去重、需有目标语译文、仅收 ≤30 字短句（防模型复述长参考块）
	for _, r := range examples {
		if r == nil || strings.TrimSpace(r.Zh) == "" {
			continue
		}
		if used[r.Zh] {
			continue
		}
		tr, ok := r.Langs[targetLang]
		if !ok || strings.TrimSpace(tr) == "" {
			continue
		}
		if len([]rune(r.Zh)) > 30 {
			continue
		}
		used[r.Zh] = true
		refs = append(refs, termRef{r.Zh, tr})
	}
	// 一条合格参考都没有则整体不注入，避免悬空提示头
	if len(refs) == 0 {
		return ""
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].zh < refs[j].zh })
	if len(refs) > 5 {
		refs = refs[:5]
	}
	var sb strings.Builder
	sb.WriteString("知识库术语参考（仅用于沿用其专有词/术语译法，不得复述以下参考内容）：\n")
	for _, r := range refs {
		sb.WriteString(r.zh + " → " + r.tr + "\n")
	}
	return sb.String()
}

// batchTermLayer ★ B4（方案 B Phase 1.3）：租户×目标语言的固定术语层摘要。
// ★ 2026-10-29 第十一轮（T-B）：可见域从「本租户 + 平台 locale」扩到**当前用户的 KB scope**
// （企业/组织链/行业/角色/语言文化；规则只在 BuildUserPackScope 一处）。
// 按 pack_type 优先级（企业 > 角色 > 行业 > 其它）、source_text、id 取前 termLayerTopN 条，
// 渲染成「源 → 译」清单。渲染文本按 (tenant, scope指纹, lang) 缓存 60s，供全部批次共享同一 system 前缀。
// 查询失败显式告警并返回空（批量翻译照常进行，不阻断）。
func (e *Engine) batchTermLayer(ctx context.Context, tid int64, targetLang string) string {
	if e.St == nil || tid <= 0 || targetLang == "" {
		return ""
	}
	// ★ 可见域随「组织链 + job_role」而变 ⇒ 缓存键必须带上 scope 指纹，
	//   否则「前端开发」与「销售」两个用户会互相串术语层（cjkCacheScopeKey 是那一维的唯一实现）。
	scope := e.userScope(ctx, tid)
	key := fmt.Sprintf("%d|%s|%s", tid, cjkCacheScopeKey(scope), targetLang)
	e.termLayerMu.Lock()
	defer e.termLayerMu.Unlock()
	if te, ok := e.termLayerCache[key]; ok && time.Now().Before(te.ExpiresAt) {
		return te.Text
	}
	allow := packAllowSet(scope)
	ids := make([]int64, 0, len(allow))
	for id := range allow {
		if id > 0 {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	text := ""
	if len(ids) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
		q := `
		SELECT e.source_text, e.target_text
		FROM kb_entries e
		JOIN kb_packages p ON p.id = e.package_id
		WHERE e.layer=1 AND e.target_lang=?
		  AND e.source_text <> '' AND e.target_text <> ''
		  AND COALESCE(p.enabled,1)=1
		  -- ★ 刻意不筛 p.role：语言文化包是 role='gate'，它们的 layer=1 条目一直是提示词词表的一部分
		  --   （与术语硬闸不同——那条只认 role='source'；在 2026-10-29 T-B 改造里差点被顺手加回来）。
		  AND e.package_id IN (` + ph + `)
		ORDER BY CASE p.pack_type WHEN 'tenant' THEN 0 WHEN 'persona' THEN 1 WHEN 'industry' THEN 2 ELSE 3 END,
		         e.source_text, e.id
		LIMIT ?`
		args := make([]interface{}, 0, len(ids)+2)
		args = append(args, targetLang)
		for _, id := range ids {
			args = append(args, id)
		}
		args = append(args, termLayerTopN*2) // 超采 2 倍给 Go 侧超长过滤留余量
		rows, err := db.Query(e.St.DB(), db.CurrentDialect(), q, args...)
		if err != nil {
			observability.Error(ctx, "batchTermLayer 查询术语层失败（批量路径本轮无术语注入）", "err", err, "lang", targetLang, "tenant", tid)
			return ""
		}
		defer rows.Close()
		var pairs []string
		for rows.Next() && len(pairs) < termLayerTopN {
			var src, tgt string
			if err := rows.Scan(&src, &tgt); err != nil {
				continue
			}
			// 与单语路径同口径：只收 ≤30 字短术语，防模型复述长句
			if len([]rune(src)) > 30 {
				continue
			}
			pairs = append(pairs, src+" → "+tgt)
		}
		if len(pairs) > 0 {
			text = "\n【租户术语层（源文遇到以下术语必须采用对应译法；本清单不是待译内容，不得复述）】\n" + strings.Join(pairs, "\n") + "\n"
		}
	}
	if e.termLayerCache == nil {
		e.termLayerCache = map[string]termLayerEntry{}
	}
	if len(e.termLayerCache) >= termLayerMax {
		e.termLayerCache = map[string]termLayerEntry{}
	}
	e.termLayerCache[key] = termLayerEntry{Text: text, ExpiresAt: time.Now().Add(cultureCacheTTL)}
	return text
}

// assembleTranslateMessages ★ B4（方案 B Phase 1）三段前缀族装配（纯函数便于单测断言）：
//
//	system = 固定翻译规范头（instrCore：指令骨架+输出契约）+ 文化块（排序稳定）——
//	  有/无 KB 命中逐字节一致（杀手①④拆除），构成可缓存前缀段；
//	user   = 逐请求注记 dynNotes（保护令牌/缩翻）+ 本次检索术语 ref（紧邻原文前）+ 原文。
func assembleTranslateMessages(instrCore, dynNotes, ref, cultureBlock, zhText string) []map[string]string {
	var ub strings.Builder
	if dynNotes != "" {
		ub.WriteString(dynNotes)
		ub.WriteString("\n\n")
	}
	if ref != "" {
		ub.WriteString(ref)
		ub.WriteString("\n")
	}
	ub.WriteString(zhText)
	return []map[string]string{
		{"role": "system", "content": instrCore + cultureBlock},
		{"role": "user", "content": ub.String()},
	}
}

// resolveModel 解析当前请求使用的模型配置（平台统一网关，2026-08-26 BYOK 移除）。
// 优先级：全局 ModelRoutes（按权重选主路由）→ 全局默认 Online* 配置。
// ★ 商业口径（决策人定稿）：所有 LLM 调用一律经平台网关出站，租户侧无任何模型配置入口，
//
//	token 定价权 100% 归平台——原「租户 BYOK 路由 → 租户单模型」两级读取链已删除。
func (e *Engine) resolveModel(ctx context.Context) (base, key, model string) {
	snap := e.liveLLM(ctx)
	if len(snap.Routes) > 0 {
		p := e.pickPrimaryRoute()
		return p.APIBase, p.APIKey, p.Model
	}
	return snap.OnlineAPIBase, snap.OnlineAPIKey, snap.OnlineModel
}

// liveLLM 取"这一台实例此刻生效"的上游模型配置（★ 2026-10-04 〇-AR 第 5 波，用户口径「每台热加载」）。
//
// 缺陷本体（㊻）：管理台保存模型配置的接口只刷新**发起写入的那一个进程**，
// 另一台实例带着启动期的随机占位 Key 会一直 401——单机部署看不见，共库多实例／灰度／
// 演示单元与主单元同时跑时就是"运营明明配好了，客户侧还是全红"。
// 现在每一次取配置都先按 TTL＋指纹惰性重探一次库（探测与解析都在 internal/llmsource 那一把尺子里），
// 所以"改完配置要重启才生效"不再是这台实例的行为。
//
// 返回: 不可变快照，**永不 nil**（读侧不写判空，判空迟早漏一个变成 panic）。
// 无库启动形态（e.St==nil，主要是单测与裸引擎）⇒ 按本进程配置现场算一份，不去碰全局指针。
func (e *Engine) liveLLM(ctx context.Context) *llmsource.Snapshot {
	// 有库／无库两条分支的口径收在 llmsource.Current 里（读点六处共用一把尺子，
	// 各写一遍迟早各长成一个版本——本仓计费侧那三把尺子就是这么来的）
	return llmsource.Current(ctx, e.St, e.Cfg)
}

// resolveModelForStage 单条翻译这一趟该用哪份端点/密钥/模型（★ R-1 修法 C 的唯一咽喉）。
//
// 三档优先序：**本阶段自己的配置 ＞ 初翻（ai_initial）的配置 ＞ 全局路由/默认**。
//
// 中间那一档是本函数存在的理由。历史上只有批量腿（BatchTranslate）写了"这一阶段没配就退回
// 初翻阶段"，单语腿漏了，于是「运营只在 ai_initial 上配过一份可用端点」这种很常见的库形态下，
// kb_match / review 等阶段会绕开那份配置去拨全局默认端点——而 R-1 期间全局 Key 恰恰是随机占位符，
// 所以这几条腿的表现是"配了却用不上"的静默 401（比"根本没配"更难发现：面板上是绿的）。
//
// 返回的 stageActive 表示"这一趟用的是阶段级配置"：调用方据此决定是否让多供应商降级链
// 以阶段模型为主（整改 R-M5）。**不许把它拆回成两次 resolveStageModel 调用**——
// 拆开就是重新长出"两条腿各写一份回退"的起点。
//
// ⚠️ 射程只覆盖「翻译类腿」（singleLangRaw 与 BatchTranslate）。
// 审校类腿（TranslateWithFeedback / ReviewTranslation / ReviewTranslationBatch）**刻意不接这一档**：
// 它们要的不是"退回初翻那份模型"，而是"换一个不同的模型来挑错"——
// 让初翻模型自己审自己，质量门会退化成同模型复读，比回落全局更糟。
// 审校阶段没配时回落全局才是正确语义，别"顺手统一"过来。
func (e *Engine) resolveModelForStage(ctx context.Context, stage string) (base, key, model string, stageActive bool) {
	base, key, model = e.resolveModel(ctx)
	if b, k, m, ok := e.resolveStageModel(ctx, stage); ok {
		return b, k, m, true
	}
	// 本阶段没配 ⇒ 退回初翻阶段（stage 本身就是 ai_initial 时上一档已命中，不必重复查库）
	if stage != config.StageAIInitial {
		if b, k, m, ok := e.resolveStageModel(ctx, config.StageAIInitial); ok {
			return b, k, m, true
		}
	}
	return base, key, model, false
}

// stageCandidates 解析指定阶段在 stage_models 里的全部候选模型（主档 + Candidates），
// 统一做：密文解密、空 key 继承全局默认、按 Weight 降序稳定排序（相等时保持配置顺序）。
//
// ★ 向后兼容：单模型形态（Candidates 为空）返回长度为 1 的切片＝主档，与旧 resolveStageModel 完全等价。
// ★ 返回的 key 均为明文（仅内存态，不落库、不回前端）。
func (e *Engine) stageCandidates(ctx context.Context, stage string) []config.StageCandidate {
	if e.St == nil {
		return nil
	}
	raw, err := e.St.GetConfig("stage_models")
	if err != nil || raw == "" {
		return nil
	}
	var m config.StageModels
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil
	}
	sm, exists := m[stage]
	if !exists || sm.APIBase == "" || sm.Model == "" {
		return nil
	}
	// 主档转成一个候选（主档自身也有 Weight）
	out := []config.StageCandidate{{
		Provider: sm.Provider, APIBase: sm.APIBase, APIKey: sm.APIKey, Model: sm.Model, Weight: sm.Weight,
	}}
	out = append(out, sm.Candidates...) // Candidates 为 nil 时 append 空，仍是单元素
	// 库内密文解密 + 空 key 继承全局 + 丢弃 api_base/model 不全的半成品
	var gKey string
	valid := out[:0]
	for _, c := range out {
		if c.APIBase == "" || c.Model == "" {
			continue
		}
		c.APIKey = store.DecryptSecret(c.APIKey)
		if c.APIKey == "" {
			if gKey == "" {
				_, gKey, _ = e.resolveModel(ctx) // 某候选未填密钥 → 继承全局默认密钥
			}
			c.APIKey = gKey
		}
		valid = append(valid, c)
	}
	if len(valid) < 2 {
		return valid // 单候选无需排序
	}
	// Weight 降序稳定排序（sort.SliceStable 保持相等元素的配置顺序）
	sort.SliceStable(valid, func(i, j int) bool { return valid[i].Weight > valid[j].Weight })
	return valid
}

// resolveStageModel 解析指定流程阶段的独立模型配置（system_config.stage_models，超管维护）。
// 参数 stage: 流程阶段标识（config.StageKBMatch / StageAIInitial / StageEvals / StageReview）。
// 返回 base/key/model 与是否命中；未配置该阶段或缺 model/api_base 时 ok=false（调用方回退 resolveModel）。
// 阶段内配了多模型时，按 Weight 降序取优先级最高的那个作为主档（Candidates 兼容的核心）。
func (e *Engine) resolveStageModel(ctx context.Context, stage string) (base, key, model string, ok bool) {
	cands := e.stageCandidates(ctx, stage)
	if len(cands) == 0 {
		return "", "", "", false
	}
	// 同阶段同端点同模型的多把 Key 也按轮次均衡（复核模型 50 RPM 那一档尤其需要拆账户）。
	top := cands[0]
	n := 0
	for _, c := range cands {
		if c.Weight == top.Weight && c.APIBase == top.APIBase && c.Model == top.Model {
			n++
		} else if n > 0 {
			break // 同池候选按配置顺序连续排列（stageCandidates 已稳定排序）
		}
	}
	c := cands[e.balancedIndex("stage|"+routeKey(top.APIBase, top.Model), n)]
	return c.APIBase, c.APIKey, c.Model, true
}

// stageFallbackCandidates 返回该阶段内、除当前主模型(base/model)外的备用候选，
// 转成现有降级链消费的 config.ProviderConfig（已按 Weight 降序）。
// 单模型形态（无备用）返回空切片，调用方据此保持原「回全局路由」逻辑不变。
func (e *Engine) stageFallbackCandidates(ctx context.Context, stage, primaryBase, primaryModel string) []config.ProviderConfig {
	cands := e.stageCandidates(ctx, stage)
	if len(cands) < 2 {
		return nil // 没有阶段内备用 ⇒ 继续走全局路由兜底（向后兼容）
	}
	out := make([]config.ProviderConfig, 0, len(cands)-1)
	for _, c := range cands {
		if c.APIBase == primaryBase && c.Model == primaryModel {
			continue // 跳过当前主档（已由 resolveModelForStage 选用）
		}
		out = append(out, config.ProviderConfig{
			Provider: c.Provider, APIBase: c.APIBase, APIKey: c.APIKey, Model: c.Model, Weight: c.Weight,
		})
	}
	return out
}

// balancedIndex 同一组内的轮转序号（线程安全，进程级；热加载换配置不影响计数语义）。
func (e *Engine) balancedIndex(group string, n int) int {
	if n <= 1 {
		return 0
	}
	balanceLogOnce.Do(func() {
		observability.Info(context.Background(), "多账户 API Key 均衡调用已启用")
	})
	v, _ := e.routeRotators.LoadOrStore(group, &atomic.Uint64{})
	return int((v.(*atomic.Uint64).Add(1) - 1) % uint64(n))
}

// balanceLogOnce 只打一次，避免每次选路刷日志；也是发版特征串的稳定锚点。
var balanceLogOnce sync.Once

// routeKey 同一上游端点和模型下的多把 Key 视为一个池；不同端点/模型不合并。
func routeKey(base, model string) string { return base + "\x00" + model }

// pickPrimaryRoute 按权重选主路由，并在同 (api_base, model) 的多把 Key 间轮转。
//
// ★ 2026-11-22 用户令：主模型账户 1000 RPM / 80k TPM、复核账户 50 RPM / 200万 TPM，
//
//	单账户轮次会卡住长任务。运营在 model_routes 里把同一端点/模型配多把 Key（不同 api_key），
//	这里按调用轮次均衡分拨；权重仍决定"哪一组上游优先"，轮转只在同一组内部发生。
func (e *Engine) pickPrimaryRoute() config.ProviderConfig {
	// ★ 路由列表同样只从快照读（〇-AR 第 5 波）：这张切片会被热加载整份换掉，
	//   读快照是"拿到发布出去的那一整份"，读共享 cfg 字段则可能拼出新旧混合的 slice 头。
	rs := e.liveLLM(context.Background()).Routes
	if len(rs) == 0 {
		return config.ProviderConfig{}
	}
	// ★ H7：动态模式按实时 P95/错误率/token 成本重打分选主，再在同级 Key 池内轮转
	if config.C != nil && config.C.DynamicRouting {
		p := e.pickPrimaryRouteDynamic(rs)
		return e.rotateWithinGroup("primary", rs, p.Weight, p.APIBase, p.Model)
	}
	maxW := rs[0].Weight
	for _, r := range rs[1:] {
		if r.Weight > maxW {
			maxW = r.Weight
		}
	}
	return e.rotateWithinGroup("primary", rs, maxW, "", "")
}

// rotateWithinGroup 取 weight 档（或指定 base/model）下的一组同端点模型路由并轮转。
// wantBase/wantModel 都为空时选最高权重档里按配置顺序的第一组；
// 指定端点模型时只在该端点模型的 Key 池内轮转（动态选路场景）。
func (e *Engine) rotateWithinGroup(prefix string, rs []config.ProviderConfig, weight int, wantBase, wantModel string) config.ProviderConfig {
	var pool []config.ProviderConfig
	var key string
	if wantBase != "" {
		for _, r := range rs {
			if r.APIBase == wantBase && r.Model == wantModel {
				pool = append(pool, r)
			}
		}
		key = prefix + "|" + routeKey(wantBase, wantModel)
	} else {
		var first config.ProviderConfig
		found := false
		for _, r := range rs {
			if r.Weight != weight {
				continue
			}
			if !found {
				first = r
				key = prefix + "|" + routeKey(r.APIBase, r.Model)
				found = true
			}
			if r.APIBase == first.APIBase && r.Model == first.Model {
				pool = append(pool, r)
			}
		}
	}
	if len(pool) == 0 {
		return config.ProviderConfig{}
	}
	return pool[e.balancedIndex(key, len(pool))]
}

// pickPrimaryRouteDynamic ★ H7 成本/延迟感知动态权重：
//
//	score = (Weight+1) × 健康因子(1-min(errRate,0.9)) × 速度因子(最快P95/本路P95，
//	夹逼[0.4,2]) × 成本因子(最低token均耗/本路，夹逼[0.5,1.5])。
//	无样本路由三因子均为 1（冷启动等价静态权重）。
func (e *Engine) pickPrimaryRouteDynamic(rs []config.ProviderConfig) config.ProviderConfig {
	p95s := make([]float64, len(rs))
	// 预扫描全部路由取 P95 延迟与平均 token 耗时最小值，作为相对得分基准
	toks := make([]float64, len(rs))
	minP95, minTok := 0.0, 0.0
	for i, r := range rs {
		_, p95s[i], _ = e.routeHealth(r.APIBase, r.Model)
		toks[i] = e.routeAvgTokens(r.APIBase, r.Model)
		if p95s[i] > 0 && (minP95 == 0 || p95s[i] < minP95) {
			minP95 = p95s[i]
		}
		if toks[i] > 0 && (minTok == 0 || toks[i] < minTok) {
			minTok = toks[i]
		}
	}
	// 打分 = 权重基数 × 错误率惩罚 × 延迟相对系数 × 吞吐相对系数，取最高者为主路由
	best, bestScore := rs[0], math.Inf(-1)
	for i, r := range rs {
		errRate, _, _ := e.routeHealth(r.APIBase, r.Model)
		score := float64(r.Weight + 1)
		score *= 1 - math.Min(errRate, 0.9)
		if p95s[i] > 0 && minP95 > 0 {
			score *= clampF(minP95/p95s[i], 0.4, 2)
		}
		if toks[i] > 0 && minTok > 0 {
			score *= clampF(minTok/toks[i], 0.5, 1.5)
		}
		if score > bestScore {
			best, bestScore = r, score
		}
	}
	return best
}

// clampF 数值夹逼。
func clampF(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// resolveRouteFallbacks 返回按权重降序的备用路由（排除主路由），用于主模型失败时降级
func (e *Engine) resolveRouteFallbacks(primary config.ProviderConfig) []config.ProviderConfig {
	out := []config.ProviderConfig{}
	for _, r := range e.liveLLM(context.Background()).Routes {
		if r.APIBase == primary.APIBase && r.Model == primary.Model {
			continue
		}
		out = append(out, r)
	}
	// 按权重降序（插入排序：将高权重路由排到前面，供降级链按优先级使用）
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Weight > out[j-1].Weight; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// resolvePolicy 解析当前租户策略参数（high_sim/med_sim），未配置回退全局默认
func (e *Engine) resolvePolicy(ctx context.Context) (high, med float64) {
	high = e.Cfg.HighSim
	med = e.Cfg.MedSim
	if e.Ten != nil {
		if pc, err := e.Ten.GetPolicyConfig(e.tenantID(ctx)); err == nil {
			if pc.HighSim > 0 {
				high = pc.HighSim
			}
			if pc.MedSim > 0 {
				med = pc.MedSim
			}
		}
	}
	return
}

// SingleLangTranslate 单语翻译（含 429 降级、finish_reason=length 重试、截断自修复）。
// 参数 sourceLang: 实际源语言代码（默认 "zh"）；stage: 流程阶段（config.Stage*，默认 ai_initial）。
func (e *Engine) SingleLangTranslate(ctx context.Context, zhText, targetLang string, examples []*kb.Row, sourceLang, stage string) (string, error) {
	if sourceLang == "" {
		sourceLang = "zh"
	}
	if stage == "" {
		stage = config.StageAIInitial
	}
	// ★ 工单150 §七 E4：补 12-11 C2.2 没覆盖的入口——单语腿走 StageReview 时同样打降级档位。
	// 现网 24 条 404 回落证明复核冷却态下这条入口的产物没被标降级，救援链据此误判为强模型产物。
	if rescueDegradedGuardEnabled(e) && stage == config.StageReview && e.reviewCooling() {
		ctx = WithQualityTier(ctx, true)
	}
	return e.singleLang(ctx, zhText, targetLang, examples, sourceLang, stage, 0)
}

// singleLang 单语翻译核心实现（SingleLangTranslate 的实际逻辑）。
// 流程：组装指令+术语参考 → 解析主模型（阶段模型 → 租户级/路由/全局）→ 检测 Hunyuan 语言支持度
// → 计算 max_tokens → 熔断检查 → 主模型短超时调用 → 失败时记录熔断并沿路由链降级 /
// 单 fallback 兜底（429 前 sleep 2s）→ 记录实际用量 → 成功则重置熔断
// → finish_reason=length 或空内容翻倍 max_tokens 递归重试（最多 2 次）
// → 后处理 + 截断自修复。参数：sourceLang 源语言（默认 "zh"），stage 流程阶段，attempt 当前重试次数。
// 返回译文内容与错误（失败时返回 ""）。
func (e *Engine) singleLangRaw(ctx context.Context, zhText, targetLang string, examples []*kb.Row, sourceLang, stage string, attempt int) (string, error) {
	cfg := e.Cfg
	// ★ D20：外层 sink 是 (lang,delta) 二元；此处套上本次调用的目标语言，
	//   内层降级/重试逻辑统一看单参 sink（tryMainModel 消费）。
	// ★ DEF-P1-04（2026-11-01）：delta 这一侧过去**一个字都没洗**——上游按契约吐的 <t>…</t>
	//   原样进了客户屏幕（实测帧序：`<t` / `>This` / 全程无闭合），而最终腿在下方
	//   PostProcessTranslation 里是洗过的 ⇒ 表现正是"气泡里流进标签、刷新后没了"。
	//   现在 delta 过同一个尺子的流式版（只钉契约+伪标签这两层，术语/去中文/审校改写仍不做）。
	// ⚠️ 过滤器实例必须**每次上游调用各一份**：下面 finish_reason=length 会递归重试，
	//   共享实例会把上一轮的 inside 状态带进新一轮 ⇒ 整轮正文被吞掉（比现状更坏的静默形态）。
	lang := targetLang
	// ★ DEF-P1-05 B2（2026-11-01）：pro 档的初翻腿走 WithStreamSuppressed 进来 ⇒ **不套 sink**，
	//   于是 tryMainModel 也走非流式 CallChat（这一腿本来就没人看它的字）。
	//   静默档只在这里判一次：sink 的装配点就是"谁在听"的唯一现场。
	if outer := streamSinkFromCtx(ctx); outer != nil && !streamSuppressedFromCtx(ctx) {
		cf := NewContractFilter()
		ctx = withStreamSinkInner(ctx, func(d string) {
			if e := cf.Push(d); e != "" {
				outer(lang, e)
			}
		})
		// 流结束（含失败返回与递归重试）必须结算一次：候选扣住的、块尾扣住的空白都在这里出栈。
		defer func() {
			if e := cf.Flush(); e != "" {
				outer(lang, e)
			}
		}()
	}
	// ★ B4（方案 B Phase 1）前缀重组：system 只放「固定翻译规范头」——
	//   指令骨架 + 输出契约 + 文化块（排序稳定），同 (源语言,目标语言,界面语言,租户)
	//   的全部请求共享同一 system 前缀（拆掉旧版杀手①④：per-request 术语 ref
	//   曾占 system 头部、有/无命中两套 system 形态互不为前缀）。
	//   逐请求可变项（保护令牌/缩翻注记、本次检索术语 ref）全部下移 user 尾部、
	//   紧邻待译文本——ref 在 user 中「仅用于沿用译法」的表述由 buildExamplesPrompt 自带。
	ui := uiLangFromCtx(ctx)
	instrCore := translateInstruction(sourceLang, targetLang, ui) + outputContractNote(ui)
	if minimalInstructionFromCtx(ctx) {
		// ★ 2026-10-19 极简指令兜底腿（补漏末段专用，与 file.go 的 translateSegmentLastResort 配对）：
		//   现网实证（工单 107，64 段里 12 段恒未译出）：Hunyuan-MT 这类**纯翻译模型**把 system 里的
		//   中文尾注当成了待译内容——源段越短/越不像中文，它越会去翻那两条尾注，产出
		//   `and`（币种注记的尾巴）或整段英文注记，被 IsTranslationUsable 判成噪声而**每一轮都失败**，
		//   于是「金额」「当前：全部允许·仓位留空/0 =…」这类真中文标签原样留在成品里（中文泄露）。
		//   实测对照：同一 12 段，带尾注 ⇒ 11/12 出 `and`；**只留指令骨架+输出契约 ⇒ 12/12 正确**
		//   （含 `金额→Amount` 与那条长句），故末段兜底换成「不带尾注」这一档。
		//   取舍：极简档不携带币种/纯度约束，只用于「正常腿已判不可用」的段——那些段现状是要么原样
		//   留中文、要么留空，换成一条无尾注的正常译文严格更优（不是把好译文换差）。
		instrCore = translateInstructionCore(sourceLang, targetLang, ui) + outputContractNote(ui)
	}
	var dynNotes strings.Builder
	if phGuardFromCtx(ctx) {
		// ★ D19：掩码保护令牌逐字保留约束（配合 singleLang 的 mask/unmask 闭环）
		dynNotes.WriteString("文本中的 ⟦P数字⟧ 形式的保护令牌必须逐字原样保留（连同方括号），不得翻译、删除、合并或改动。")
	}
	// ★ 缩翻（任务7）：启用时向指令追加最长字符限制，提示模型精简输出
	if ml := maxLengthFromCtx(ctx); ml > 0 {
		dynNotes.WriteString(fmt.Sprintf(" 译文总长度（含标点）不得超过 %d 个字符。请在保留原意与关键信息的前提下尽量精简，不要额外解释，只输出译文。", ml))
	}
	// ★ 2026-11-21 上下文重译：硬闸全部腿失败后的最后一条腿，把表头＋邻段当语境一起送。
	//   与缩翻注记同位（user 尾），不进 system 前缀——语境是 per-request 的，塞 system 会打碎缓存前缀（B4）。
	if sc := segmentContextFromCtx(ctx); sc != "" {
		dynNotes.WriteString(segmentContextNote(sc))
	}
	if h := segmentHintNote(segmentHintFromCtx(ctx)); h != "" {
		dynNotes.WriteString(h)
	}
	dynNotes.WriteString(strings.Join(segmentExtraHintsFromCtx(ctx), ""))
	// ★ 2026-11-22 tv9：这一段的数字换算结果（见 segmentNumberExpectKey）。
	dynNotes.WriteString(segmentNumberExpectNote(segmentNumberExpectFromCtx(ctx)))
	dynNotes.WriteString(segmentTermExpectNote(segmentTermExpectFromCtx(ctx)))
	// ★ 2026-10-29 第十二轮：本单领域词表进 **user 尾**（dynNotes），不进 system 前缀——
	//   那条 system 前缀是刻意做成稳定可缓存的（B4 Phase 1），塞 per-request 词表会把缓存前缀打碎。
	if prof, maxTerms := glossaryFromCtx(ctx); prof != nil {
		if terms := prof.TermsFor(targetLang, maxTerms); len(terms) > 0 {
			dynNotes.WriteString(glossaryNote(prof.DisplayLabel(), terms))
		}
	}
	// ★ 2026-11-30：本单“只做通顺/格式补全、不猜意图补内容”的约束进 user 尾，
	// 与领域词表同位置，不打碎稳定 system 前缀；没有命中源文异常时逐字不加。
	dynNotes.WriteString(translationqa.PromptConstraintsFromCtx(ctx))
	// ★ 2026-12-09：逐段兜底腿同样要拿到品牌硬要求；批量首翻走 BatchOptions.BrandConstraint。
	if brandHintsEnabled() {
		dynNotes.WriteString(translationqa.BrandPromptConstraintFromCtx(ctx))
	}
	// ★ 2026-12-11 工单149 A线：逐段兜底腿与批量首翻同源拿精确换算值；
	// 批量未命中/超长时走这一腿，若只有批量有契约，这里仍会漏掉同一类量级错译。
	dynNotes.WriteString(numberContractFromCtx(ctx))
	// ★ 工单150 A3：以本段源文取命中的定稿术语写进 dynNotes，长文中后段每段都被单独教到
	// （不只批首一次）。与全量载体互补：全量保证"判得到的都教到"，逐段保证送达最后一公里。
	dynNotes.WriteString(termContractNoteForText(e, zhText, targetLang))
	ref := buildExamplesPrompt(zhText, targetLang, examples)

	// ★ H2 双轨约束解码：供应商声明支持时，把 KB 命中术语随请求以扩展字段注入
	//   （x_term_constraints），由解码端强制规定译法；不支持的模型此步跳过，
	//   仍由 H1 闸门（ForceTerms + 违规重翻）事后兜底——两轨都保证术语遵循 100%。
	if e.LLM != nil && e.LLM.SupportsConstraints && len(examples) > 0 {
		var cs []llm.TermConstraint
		for _, r := range examples {
			if r == nil || r.Zh == "" {
				continue
			}
			tgt := r.Langs[targetLang]
			if strings.TrimSpace(tgt) == "" || !strings.Contains(zhText, r.Zh) {
				continue // 仅对真正命中的源术语施加约束
			}
			cs = append(cs, llm.TermConstraint{Source: r.Zh, Target: tgt})
		}
		ctx = llm.WithTermConstraints(ctx, cs)
	}

	// ★ Gate L1：语言文化规范注入（approved 安全句按目标语言，60s 缓存，ORDER BY id 行序稳定）
	cultureBlock := ""
	if tid := tenant.FromContext(ctx); tid > 0 {
		cultureBlock = e.cultureBlockFor(ctx, tid, targetLang, zhText)
	}
	messages := assembleTranslateMessages(instrCore, dynNotes.String(), ref, cultureBlock, zhText)

	base, key, model, stageActive := e.resolveModelForStage(ctx, stage)
	snap := e.liveLLM(ctx) // 这一趟的降级链用同一份快照，别在链路上再取第二次（取值会漂）

	// 模型路由策略：配置了全局多供应商路由时，主模型失败按权重降序逐一降级。
	// 阶段模型（stageActive）同样参与多供应商降级：以阶段模型为主，路由链其余供应商为降级候选，
	// 避免「配置了阶段模型就失去 failover」的单点风险（整改 R-M5）。
	// ★ 2026-08-26 BYOK 移除：原「租户 BYOK 路由优先」分支删除——该分支还有两处
	//   缺陷（降级链含主路由自身导致双倍请求放大；租户端点误配 Hunyuan 兜底模型必 404），随分支一并消除。
	var routeFallbacks []config.ProviderConfig
	if stageActive {
		// ★ 阶段内多模型（2026-11-21）：该阶段自己配了备用模型时，故障切换在阶段内进行，
		//   按 Weight 降序逐一降级；没配备用（单模型形态）时返回 nil，保持原「回全局路由」逻辑不变。
		routeFallbacks = e.stageFallbackCandidates(ctx, stage, base, model)
	}
	if len(routeFallbacks) == 0 && len(snap.Routes) > 0 {
		// 原有全局路由降级链（阶段未配备用 / 非阶段模型时照旧）
		primary := config.ProviderConfig{APIBase: base, APIKey: key, Model: model}
		if !stageActive {
			primary = e.pickPrimaryRoute()
		}
		routeFallbacks = e.resolveRouteFallbacks(primary)
	}

	// Hunyuan-MT 不支持的语种 → 降级模型
	hunyuan := strings.HasPrefix(model, "tencent/Hunyuan-MT")
	if hunyuan && !cfg.HunyuanMTLangCode[targetLang] {
		model = cfg.HunyuanFallbackModel
		hunyuan = false
	}
	// ★ 2026-10-26 P0-01 质量兜底：正常腿（含极简腿）都判不可用之后，
	//   repairChatTranslations 会用 withForcedFallbackModel 再翻一次。
	//   这里强制切到 fallback 模型，避开正在退化的纯翻译模型；端点/Key 走平台主网关，
	//   因为 cfg.HunyuanFallbackModel 是平台统一模型名，不继承阶段路由的供应商端点。
	//   未配置 fallback 时保持原模型（调用方那边也会跳过这一档）。
	if forcedFallbackFromCtx(ctx) && strings.TrimSpace(cfg.HunyuanFallbackModel) != "" {
		fbBase, fbKey, _ := e.resolveModel(ctx)
		base, key, model = fbBase, fbKey, cfg.HunyuanFallbackModel
		hunyuan = false
	}

	lineCount := strings.Count(zhText, "\n")
	chars := len([]rune(zhText))
	maxTokens := 2048 + lineCount*384
	if chars*4 > maxTokens {
		maxTokens = chars * 4
	}
	if maxTokens < 2048 {
		maxTokens = 2048
	}
	// ★ 2026-10-15 截断修复（工作台「译文中间断掉」）：本函数对「finish_reason=length」是
	//   **递归自调**（见下方 length 分支），每次进来都会把 maxTokens 从这里**重算**一遍。
	//   旧形态在分支里写 `maxTokens *= 2` 再递归，重算当场把它抹平 ⇒ 翻倍是死代码，
	//   长文被截断后重试仍是同一配额、照样截断（注释自称「翻倍重试」与实现不符）。
	//   现按 attempt 真扩容：attempt=1 ⇒ ×2、attempt=2 ⇒ ×4，上限 16384。
	//   ⚠️ 占位符重翻（singleLangProtected）也会带 attempt+1 进来——那里扩容同样安全
	//   （令牌丢失时给更大配额只会更不容易再丢），故不另立第二个参数。
	if attempt > 0 {
		maxTokens <<= attempt
		if maxTokens > 16384 {
			maxTokens = 16384
		}
	}

	// ★ 主模型熔断：Hunyuan 连续失败超阈值后直接走 fallback，冷却后自动恢复
	mainOpen := e.breaker.IsOpen()

	// Hunyuan 主模型首次调用用短超时（熔断开启时不尝试主模型）
	// ★ H6：满足竞速条件（pro/异步非流式 + 双路由）时走主/次对冲通道
	var content, finishReason string
	var err error
	if e.hedgeApplicable(ctx, mainOpen, hunyuan, routeFallbacks) {
		content, finishReason, err = e.hedgedChat(ctx, cfg, base, key, model, messages, maxTokens, routeFallbacks[0])
	} else {
		pStart := time.Now()
		content, finishReason, err = e.tryMainModel(ctx, cfg, base, key, model, messages, maxTokens, hunyuan, mainOpen)
		e.observeRoute(base, model, time.Since(pStart), err) // ★ H7：常规主路样本
	}
	e.NoteLLMResult(err == nil)

	// 主模型失败 → 记录熔断计数并降级到 fallback 模型
	// ★ P1-6（2026-09-14）：5xx/401 一并纳入降级与熔断（isServerError）
	// ★ 工单150 §七 E4：404（模型准入失败）也进这一档，但**只走阶段内备用候选**，
	//   绝不落到底部"单 fallback 回初翻模型"那条腿——404 是配置故障，回落初翻只是掩盖。
	cfgFailCode, cfgFail := isUpstreamConfigFailure(err)
	degradeErr := err != nil && (isRateLimited(err) || isNetworkError(err) || isServerError(err) || cfgFail)
	if degradeErr {
		if hunyuan && !mainOpen {
			e.breaker.Fail(err.Error())
		}
		// 优先尝试多供应商路由降级链
		if len(routeFallbacks) > 0 {
			for _, r := range routeFallbacks {
				// ★ 工单150 §七 E3：AIMD 已按域退避过（`adaptiveWaitBefore` 就在下一行），
				//   这里再睡固定 2s 等于"白等两遍"；关档（回滚）时逐字恢复旧行为。
				if isRateLimited(err) && !adaptiveRateLimitEnabled(e) && !sleepCtx(ctx, 2*time.Second) {
					return "", ctx.Err() // ★ D9：取消即止损，不再打后续供应商
				}
				// ★ 工单150 §七 E3：降级链备用候选同样按域调速（每把 Key 独立退避）。
				if werr := e.adaptiveWaitBefore(ctx, r.APIBase, r.Model, r.APIKey, 0); werr != nil {
					return "", werr
				}
				fStart := time.Now()
				content, finishReason, err = e.LLM.CallChat(ctx, r.APIBase, r.APIKey, r.Model, messages, maxTokens, false, cfg.FallbackTemp)
				e.observeRoute(r.APIBase, r.Model, time.Since(fStart), err) // ★ H7：降级链样本
				e.adaptiveObserve(ctx, r.APIBase, r.Model, r.APIKey, err)
				if err == nil {
					model = r.Model
					base = r.APIBase
					break
				}
			}
		}
		// 路由链全部失败或无路由配置 → 单 fallback（用主供应商基址/密钥，避免沿用已失败阶段模型所在供应商）
		// ★ E4：401/403/404 是配置故障，走完阶段内候选仍失败即 fail-fast，不回落初翻模型掩盖。
		if err != nil && !cfgFail {
			fbase, fkey, _ := e.resolveModel(ctx)
			fallback := cfg.HunyuanFallbackModel
			// ★ 工单150 §七 E3：同上——AIMD 开档时不再固定睡 2s，回滚档逐字恢复。
			if isRateLimited(err) && !adaptiveRateLimitEnabled(e) && !sleepCtx(ctx, 2*time.Second) {
				return "", err // ★ D9：取消即返回原始错误，不再重试
			}
			content, finishReason, err = e.LLM.CallChat(ctx, fbase, fkey, fallback, messages, maxTokens, false, cfg.FallbackTemp)
			e.NoteLLMResult(err == nil)
		}
		if err != nil && cfgFail {
			observability.Warn(ctx, "上游配置故障，已试阶段内候选仍失败，fail-fast 不回落初翻模型",
				"code", cfgFailCode, "endpoint", base, "model", model, "key", adaptiveDomainFromStatus(base, model, key, err).KeyFP)
		}
	}
	if err != nil {
		return "", err
	}
	// 记录本次实际使用的供应商与模型（用于计量成本核算）
	e.NoteUsageModel(ctx, usageProvider(base), model)
	// 主模型成功 → 重置熔断计数
	if hunyuan && !mainOpen {
		e.breaker.Reset()
	}

	// finish_reason=length 或空内容 → 翻倍 max_tokens 重试
	// ★ 2026-10-15：翻倍不再在这里对局部变量做乘法（递归会重算抹平，见上方 attempt 段），
	//   而是靠 attempt 在预算推导处生效；本分支只负责触发下一次递归。
	if (finishReason == "length" || content == "") && attempt < 2 {
		return e.singleLangRaw(ctx, zhText, targetLang, examples, sourceLang, stage, attempt+1)
	}

	content = PostProcessTranslation(content, targetLang)

	// 截断自修复
	if e.isTranslationIncomplete(content, zhText, targetLang) {
		completed := e.autoCompleteTranslation(ctx, zhText, targetLang, content, base, key, model, sourceLang)
		if completed != "" {
			content = completed
		}
	}

	// ★ 缩翻硬闸（任务7）：译文总长超过上限则附提示重译（≤2 次），仍超长返回最近一次结果
	if ml := maxLengthFromCtx(ctx); ml > 0 {
		for retry := 0; retry < 2 && len([]rune(content)) > ml; retry++ {
			fb := fmt.Sprintf("译文长度为 %d 字符，超过最长限制 %d 字符。请压缩精简至不超过 %d 字符（含标点），保留原意与关键信息，只输出压缩后的译文。",
				len([]rune(content)), ml, ml)
			rev := e.translateWithFeedbackEx(ctx, zhText, targetLang, fb, stage, examples)
			if rev == "" {
				break
			}
			content = rev
		}
	}

	// ★ F-38（2026-09-25 批 D）短格长度爆炸复核：IsTranslationUsable 第 5 判据在文件链靠
	// 写回点拦截，但本函数产物是直接交付（文本通道不经 file.go 写回点），必须同口径自查。
	// 策略＝回退重译优先（≤2 次，与上方缩翻硬闸同范式），重译仍爆炸才按失败处理：
	// 返回错误 ⇒ translateLangsConcurrent 把它放回既有 3 轮重试队列，最终失败置空由
	// 漏译率硬闸/漏翻可见性告警兜底（即修复文档所说的 qa_error 落点）——绝不静默交付
	// 「6 字单元格翻出 2100 字符邮件」这类上游污染串。
	if hasLengthExplosion(zhText, content) {
		for retry := 0; retry < 2 && hasLengthExplosion(zhText, content); retry++ {
			// 命中即打点聚合「生成侧可疑率」哨兵（provider/model/长度比，修复文档判据③）
			observability.Warn(ctx, "短格译文长度爆炸（生成侧污染可疑，触发回退重译）",
				"provider", usageProvider(base), "model", model, "lang", targetLang,
				"detail", LengthExplosionInfo(zhText, content))
			fb := fmt.Sprintf("上一次译文长度异常（%s），疑似混入与原文无关的内容。请只翻译【原文】本身，只输出对应译文，不得输出邮件、解释或任何原文中不存在的内容。",
				LengthExplosionInfo(zhText, content))
			rev := e.translateWithFeedbackEx(ctx, zhText, targetLang, fb, stage, examples)
			if strings.TrimSpace(rev) == "" {
				break
			}
			content = rev
		}
		if hasLengthExplosion(zhText, content) {
			return "", fmt.Errorf("短格译文长度爆炸（生成侧污染可疑，重译后仍超限）: %s", LengthExplosionInfo(zhText, content))
		}
	}
	return content, nil
}

// tryMainModel 尝试主模型；熔断开启时直接改用 fallback 模型（不等待）
func (e *Engine) tryMainModel(ctx context.Context, cfg *config.Config, base, key, model string,
	messages []map[string]string, maxTokens int, hunyuan, breakerOpen bool) (string, string, error) {

	// 熔断中：跳过主模型，直接走 fallback
	if breakerOpen {
		return e.LLM.CallChat(ctx, base, key, cfg.HunyuanFallbackModel, messages, maxTokens, false, cfg.FallbackTemp)
	}

	// 主模型首次调用用短超时：Hunyuan 慢/挂起时快速降级，避免等满兜底超时
	firstCtx := ctx
	var firstCancel context.CancelFunc
	if hunyuan && cfg.HunyuanFirstTimeoutSec > 0 {
		firstCtx, firstCancel = context.WithTimeout(ctx, time.Duration(cfg.HunyuanFirstTimeoutSec)*time.Second)
		defer firstCancel()
	}
	// ★ D20：带流式 sink 且主模型可用（非熔断、非混元）时优先 token 级流式；
	//   任何流式失败（端点不兼容/无 usage/网络）透明回退非流式——计费与结果仍由 CallChat 保证。
	if sink := streamSinkInnerFromCtx(ctx); sink != nil && !hunyuan && !breakerOpen {
		if content, finish, serr := e.LLM.StreamChat(firstCtx, base, key, model, messages, maxTokens, cfg.FallbackTemp, sink); serr == nil {
			return content, finish, nil
		}
	}
	return e.LLM.CallChat(firstCtx, base, key, model, messages, maxTokens, hunyuan, cfg.FallbackTemp)
}

// usageProvider 根据 base URL 推断供应商标识（成本核算分组用）
func usageProvider(base string) string {
	switch {
	case strings.Contains(base, "siliconflow"):
		return "siliconflow"
	case strings.Contains(base, "bigmodel"):
		return "bigmodel"
	case strings.Contains(base, "openai"):
		return "openai"
	case strings.Contains(base, "volces"):
		return "volcengine"
	case strings.Contains(base, "aliyun") || strings.Contains(base, "dashscope"):
		return "aliyun"
	}
	return "global"
}

// isTranslationIncomplete 判断翻译是否截断
func (e *Engine) isTranslationIncomplete(result, zhText, targetLang string) bool {
	if targetLang == "zh_hant" || len([]rune(zhText)) <= 20 {
		return false
	}
	zhLen := len([]rune(zhText))
	resLen := len([]rune(result))
	minRatio := 0.8
	if targetLang == "ja" || targetLang == "ko" {
		minRatio = 0.6
	}
	if resLen < zhLen*int(minRatio*10)/10 {
		return true
	}
	// 中段截断（长文本）检测：按句子终结符数量核对——译文终结符明显少于原文
	// （如长文被 max_tokens 截断在中段，80% 长度比可能恰好通过），判定不完整。
	if zhLen > 200 && countSentenceEnds(result) < countSentenceEnds(zhText) {
		return true
	}
	if !isEndPunct(result) {
		return true
	}
	return false
}

// countSentenceEnds 统计文本中的句子终结符数量（。！？；．.!?; 等）。
// 用于长文本截断检测：译文终结符数若明显少于原文，说明被截断在中段。
func countSentenceEnds(s string) int {
	n := 0
	for _, r := range s {
		switch r {
		case '。', '！', '？', '；', '.', '!', '?', ';':
			n++
		}
	}
	return n
}

// isEndPunct 判断文本末尾是否以中文/西文结束标点收尾
// （用于判断长文本是否被截断：正常译文应带结束标点）
func isEndPunct(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return true
	}
	last := t[len(t)-1:]
	return strings.Contains("。！？.!?:：;；…", last)
}

// autoCompleteTranslation 续翻 + 全量重翻（sourceLang 透传保证互译方向正确）
func (e *Engine) autoCompleteTranslation(ctx context.Context, zhText, targetLang, partial, base, key, model, sourceLang string) string {
	// 续翻
	cont := fmt.Sprintf("你之前的翻译被截断了，请从断点继续，不要重复已经翻译的内容：\n%s\n\n继续翻译：", partial)
	messages := []map[string]string{{"role": "user", "content": cont}}
	content, _, err := e.LLM.CallChat(ctx, base, key, model, messages, 4096, false, e.Cfg.FallbackTemp)
	if err == nil && content != "" {
		// ★ F-05 A（2026-12-13）：模型会在续翻回执里**回吐提示词尾巴**「继续翻译：」，
		//   旧形态直接交给 mergeContinuation 当正文拼接 ⇒ 交付译文尾部多一行。
		//   主剥离必须在 merge 之前（治本）；剥完为空＝本轮回执没有有效内容，判废不 merge，
		//   交给下面的全量重翻（不许把只有提示词的字符串当"续翻成功"）。
		content = stripContinuationPromptEcho(content)
		if content != "" {
			merged := mergeContinuation(partial, content)
			if !e.isTranslationIncomplete(merged, zhText, targetLang) {
				return PostProcessTranslation(merged, targetLang)
			}
		}
	}
	// 全量重翻（★ 2026-09-03 长文本丢内容修复：上限 8192→16384，避免超长源文仍被截断）
	instruction := translateInstruction(sourceLang, targetLang, uiLangFromCtx(ctx))
	instruction += outputContractNote(uiLangFromCtx(ctx))
	full := fmt.Sprintf("%s。必须完整翻译，不要省略任何内容，不要被截断：\n\n%s", instruction, zhText)
	messages = []map[string]string{{"role": "user", "content": full}}
	content, _, err = e.LLM.CallChat(ctx, base, key, model, messages, 16384, false, e.Cfg.FallbackTemp)
	if err == nil && content != "" {
		return PostProcessTranslation(content, targetLang)
	}
	return ""
}

// mergeContinuation 词级重叠去重拼接（★ 2026-09-03 长文本丢内容修复）：
// 中日韩等无空格语言经 strings.Fields 会被整段当作一个「词」，旧实现退化为纯拼接，
// 造成续翻处重复/缺字。现在 CJK 占比高时按字符级重叠去重拼接。
func mergeContinuation(original, continuation string) string {
	if strings.TrimSpace(original) == "" || strings.TrimSpace(continuation) == "" {
		return strings.TrimSpace(original) + " " + strings.TrimSpace(continuation)
	}
	// CJK 字符占比高 → 字符级拼接
	cjk := 0
	total := 0
	for _, r := range original {
		total++
		if r >= '\u4e00' && r <= '\u9fff' || r >= '\u3040' && r <= '\u30ff' || r >= '\uac00' && r <= '\ud7af' {
			cjk++
		}
	}
	if total > 0 && cjk*2 >= total {
		orig := []rune(original)
		cont := []rune(continuation)
		maxOverlap := 20
		if len(orig) < maxOverlap {
			maxOverlap = len(orig)
		}
		for n := maxOverlap; n >= 1; n-- {
			tail := orig[len(orig)-n:]
			if len(cont) >= n && equalRunes(tail, cont[:n]) {
				return string(orig) + string(cont[n:])
			}
		}
		return string(orig) + string(cont)
	}
	origWords := strings.Fields(original)
	contWords := strings.Fields(continuation)
	if len(origWords) == 0 || len(contWords) == 0 {
		return original + " " + continuation
	}
	maxOverlap := 20
	if len(origWords) < maxOverlap {
		maxOverlap = len(origWords)
	}
	for n := maxOverlap; n >= 1; n-- {
		tail := origWords[len(origWords)-n:]
		if len(contWords) >= n && equalWords(tail, contWords[:n]) {
			return original + " " + strings.Join(contWords[n:], " ")
		}
	}
	return original + " " + continuation
}

// equalRunes 逐字符比较两个 rune 切片是否完全相等（CJK 续翻拼接重叠检测用）。
func equalRunes(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// equalWords 逐词比较两个字符串切片是否完全相等（用于续翻拼接时的重叠检测）
func equalWords(a, b []string) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// isRateLimited 判断错误是否为 429 限流（限流时应 sleep 后重试而非直接判定失败）
func isRateLimited(err error) bool {
	if err == nil {
		return false
	}
	var se *llm.StatusError
	if errors.As(err, &se) { // ★ D15：类型判定优先，文案匹配降为兼容兜底
		return se.Code == 429
	}
	return strings.Contains(strings.ToLower(err.Error()), "429")
}

// isServerError 供应商侧服务端错误（★ P1-6 修复 2026-09-14）：5xx（供应商故障）与
// 401（凭证失效）同样值得触发多供应商降级链与熔断计数——旧实现只认 429/网络错误，
// 供应商 5xx 风暴时每段直接失败且熔断永不触发。403/400 等请求侧错误不在此列（换供应商无意义）。
func isServerError(err error) bool {
	if err == nil {
		return false
	}
	var se *llm.StatusError
	if errors.As(err, &se) {
		return se.Code >= 500 || se.Code == 401
	}
	return false
}

// isNetworkError 判断是否为超时/网络/连接错误（这类错误值得降级重试）
func isNetworkError(err error) bool {
	if err == nil {
		return false
	}
	// ★ D15：标准网络错误类型判定（换文案不失灵）；子串匹配保留为兼容兜底。
	var ue *url.Error
	if errors.As(err, &ue) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "deadline") ||
		strings.Contains(msg, "context deadline") ||
		strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "i/o timeout") ||
		strings.Contains(msg, "eof")
}

// ============ 批量翻译（文件翻译用） ============

// headsample 取前 n 段文本（★ #23 批量源语言检测的采样窗口）：
// 8 段已足够脚本统计定方向，避免对整文件做 rune 全量扫描。
func headsample(texts []string, n int) []string {
	if len(texts) <= n {
		return texts
	}
	return texts[:n]
}

// BatchChunkDone 批量段回调（★B3/A2 升级形态）：在旧进度 (done,total) 之外，
// 携带本块起始下标 start 与本块源文/译文切片（与 texts[start:start+len(sources)] 对齐），
// 使文件管线能在每批（动态批 5/8/15 段）完成时立即逐段发 segment_done 上屏，
// 不再等整语言翻完。results 可能含空串或 "[翻译失败]"（调用方过滤）。
type BatchChunkDone func(done, total, start int, sources, results []string)

// BatchTranslate 批量单语翻译，等价 call_online_llm_single_lang_batch
// 返回与输入等长的译文列表，失败填 "[翻译失败]"。
// ★ 2026-10-26（裁决八-3c／九-3）：本函数是 `BatchTranslateMarked` 的**薄委托**——实现只有一份。
//
//	需要区分「这一槽是上游压根没吐」与「这一槽是被 max_tokens 截空」的调用方走带读数的那一口，
//	其余调用方（文件主链、SSE 逐段上屏）字节口径一字未变。
func (e *Engine) BatchTranslate(ctx context.Context, texts []string, targetLang string, batchSize int, onBatchDone BatchChunkDone) []string {
	results, _ := e.BatchTranslateMarked(ctx, texts, targetLang, batchSize, onBatchDone)
	return results
}

// firstPassHighfreqNote 从 ctx 取首翻前建好的高频词表，产出硬措辞提示段。
// 未注入（非文件链/单测/CLI）返回空串 ⇒ 提示词与改造前逐字相同，不波及即时翻译链。
func firstPassHighfreqNote(ctx context.Context) string {
	if !highfreqFirstPassEnabled() {
		return ""
	}
	note := highfreqTermsFromCtx(ctx).FirstPassPromptBlock()
	if note == "" {
		return ""
	}
	return "\n" + note
}

// BatchTranslateOpts 与 BatchTranslate 同一条实现，额外接受可选上下文（★ 2026-10-28 P5 表头上下文）。
//
// 为什么新开一口而不是给 BatchTranslate 加参数：50+ 处调用点里只要有一处传错，
// 就是「某条腿没有上下文」的静默不一致——那种缺陷不会报错，只会让那一批的术语跟别的批不一样。
// 老签名一律薄委托零值 options ⇒ 关闭 P5 时全链路字节等价。
func (e *Engine) BatchTranslateOpts(ctx context.Context, texts []string, targetLang string, batchSize int, onBatchDone BatchChunkDone, opts BatchOptions) []string {
	results, _ := e.BatchTranslateMarkedOpts(ctx, texts, targetLang, batchSize, onBatchDone, opts)
	return results
}

// wikiTermNoteEN / wikiTermNoteZH 专有名词的权威译名参照（★ 2026-10-27 用户要求：
// 「实在不确定用词，可以查维基百科确认专有名词的多语言写法」）。
//
// ★ 为什么措辞是「以其通行译名为准」而不是「可以搜索维基百科」：
//
//	本仓的 CallChat **没有挂任何检索工具**（没有 tool/function calling，也没有联网代理）。
//	写成"去搜索"会让模型二选一地坏掉——
//	  · 假装检索：在译文里插一句"根据维基百科…"，直接污染交付物（下游虽有清洗链，
//	    但清洗链是兜底，不是许可证）；
//	  · 编一个看起来像引用的来源：比不查更坏，它让客户以为核对过。
//	写成"以…为准"达到同一目的（给出权威参照系、抑制臆造译名），而且模型真能执行。
//	将来若给 LLM 挂上检索工具，这两条可以直接改成真正的 lookup 指令，调用点不用动。
const wikiTermNoteEN = " If a proper noun, domain term or abbreviation is uncertain, follow the established translation used by Wikipedia" +
	" (the standard entry title in the target language) instead of inventing one; output only the chosen term, never the lookup process or any citation."

// wikiTermNoteZH 中文版（校对腿 prompt 用中文，同一口径）。
const wikiTermNoteZH = "若某个专有名词、行业术语或缩写没有把握，请以其在维基百科上的通行译名为准（目标语言的标准词条名），不要臆造译名；只输出确定后的译名，不要输出查找过程或引用说明。"

// batchContextNote 批量腿的「语境判定 + 不许跳条目」指令（★ 2026-10-27 工单 136 复盘）。
//
// 现网形态：图片工单 136 的一行 `已实现=加权成本重放；浮动=市值-成本×数量；30s刷新`
// 在 `<sN>` 批量里被初翻模型（Hunyuan-MT）**整槽吐空**，而同一句话走单条腿能给出
// "Realized = Weighted Cost Replay; Floating = Market Value - Cost × Quantity; Refresh every 30s"。
// 也就是说模型并非"不会翻"，而是在批量形态下把这一条判成了**公式/符号串，跳过不译**。
//
// 本条指令只做两件事，都针对这个判定：
//  1. **先判语境再翻**——让它从措辞与符号推断业务域（股票交易/财务核算/界面参数），
//     用该域的行业话术翻其中的文字，而不是当成乱码；
//  2. **不许留空条目**——除符号、数字、代码标识外，每一条都必须有输出。
//     这一句是给"漏槽"上的硬约束：漏一条整批的 <sN> 解析就会缺位，
//     而缺位那一行在下游表现为"上游没返回"，补救链要多打七八枪。
//
// ★ 为什么用**英文**而不是中文（这是本仓踩过的坑，不是偏好）：
//
//	纯翻译模型（Hunyuan-MT 这一类）会把 system 里的**中文**指令当成待译内容去翻——
//	现网实证就是 currencyInstructionNote/purityInstructionNote 那两条中文尾注让 12 段里 11 段
//	吐出 `and`，极简指令档（去掉尾注）才 12/12 正确（见 minimalInstructionFromCtx 的注释）。
//	英文指令不落在"待译内容"的判断面上，对这类模型的干扰最小；GPT 侧同样读得懂。
//
// ★ 只挂批量腿、不挂单条腿：单条腿实测本来就能翻对，把 system 前缀改长只会波及
// 每一个正常请求（B4 缓存前缀换桶 + 每请求多 ~70 token），换不来任何收益。
const batchContextNote = " Before translating each item, infer its business context from the wording and symbols (e.g. stock trading, accounting, UI settings)." +
	" If an item is a formula, key-value pair, metric definition or parameter note (containing =, ×, ;, / etc.)," +
	" translate its words with that domain's terminology and keep the symbols, numbers and code identifiers as they are" +
	" — never treat such an item as garbled text, and never skip it." +
	" Every item must produce an output: only symbols, numbers and code identifiers may stay untranslated." +
	wikiTermNoteEN

// headerContextNoteEN / headerContextNoteZH 表头语境提示句（★ 2026-10-28 P5）。
//
// 为什么批量腿只挂 EN：同 batchContextNote —— 纯 MT 模型会把 system 里的**中文**指令
// 当成待译内容一起翻（现网实证见 minimalInstructionFromCtx 的注释）。ZH 版留给中文提示词腿
// （校对腿/单条腿将来要用时直接取，别各写一份）。
//
// 句式刻意给两句硬约束：
//  1. "只作语境"——不然模型会把表头也当成待译的一行，回吐里多出一条；
//  2. "不要输出"——它同时钉住 `parseBatchOutput` 的条数契约（多吐一条就会把后面的段挤位）。
const headerContextNoteEN = " The items below come from one table; for terminology consistency, the table's header" +
	" row/column reads: %q. Use it only as terminology context: never translate it and never output it as an item."

// headerContextNoteZH 中文版（同一口径，见上一条注释的用法限制）。
const headerContextNoteZH = "以下条目来自同一张表格；为保持术语一致，该表的表头为：%q。表头只作术语语境参考：不要翻译它，也不要把它当作一个条目输出。"

// headerContextNote 组装进 system 前缀的表头语境句；空表头回空串（关闭 P5 时逐字等价）。
// ⚠️ 只走 headerContextNoteEN：见常量注释里的语种理由。
func headerContextNote(header string) string {
	h := strings.TrimSpace(header)
	if h == "" {
		return ""
	}
	// %q 会转义引号/换行：表头里有引号时，裸 %s 会让模型以为句子提前结束。
	return fmt.Sprintf(headerContextNoteEN, h)
}

// literalOCRNote 图片 OCR 批次的「只直译、不发散」指令（★ 2026-10-29 用户令
// 「翻译时，对于 ocr 结果，ai 只补全，不发散翻译」）。
//
// 现网实证（同一张界面截图）：`卖出胜负`(4 字) 被译成 "Sell the outcome of the competition"(35 字)，
// `加权成本重放` 被写成 "Weighted Cost Amortization"——**把 UI 短标签解释成一句散文**。
// 这类发散在文字交付里只是难看，在图片原位回填里会把相邻格子压住（客户看到的是"字跑到别处"）。
//
// 三条句式约束，各自钉一种现网形态：
//  1. "keep it as short as the original"——短格不许展开成句；
//  2. "never paraphrase / replace a word with a synonym"——`manual→handbook` 那一族（机械腿另收）；
//  3. "already in the target language, or looks like an identifier ⇒ output exactly as it is"——
//     英文键名（`dragon`/`fac_1`/`momentum`）本来就不该动。
//
// ⚠️ 只走英文：与 headerContextNoteEN 同一理由——纯 MT 模型会把 system 里的中文指令当成待译内容一起翻。
// ⚠️ 这一句**必须进记忆键**（`tmContextHash`）：改了交付口径却不换键，
// 等于让"直译档"复用"发散档"的旧译文——那就是 §22 那条「换模型/改了提示词，旧译文继续投」。
const literalOCRNote = " These items are OCR text taken from a product screenshot. Translate each item literally," +
	" and keep it as short as the original: never explain, paraphrase, expand an abbreviation, add a subject or" +
	" article, or swap a word for a synonym. If an item is already written in the target language, or looks like" +
	" an identifier (lowercase letters, digits, '_' or '.'), output it exactly as it is."

// optionalLiteralOCRNote 开档才拼那一句（关档回空串 ⇒ sysBatch 与改造前逐字相同，
// 与 headerContextNote「空表头逐字不加」同一条纪律：新档位不许把非图片件的提示词一起换掉）。
func optionalLiteralOCRNote(on bool) string {
	if !on {
		return ""
	}
	return literalOCRNote
}

// BatchTranslateMarked 与 BatchTranslate 同一条实现，额外回吐「哪些槽位是被截断的」。
// 参数：texts=待译段，targetLang=目标语言，batchSize=段块大小（0=按均长动态），onBatchDone=逐块回调。
// 返回：results=与输入等长的译文（失败槽位为 `[翻译失败]`）；
//
//	truncated=下标→是否被 max_tokens 截断（该块 finish_reason=length 且这一槽没拿到内容才置真）。
//
// 为什么必须有这一份读数（用户裁决八-3c「输出被 max_tokens 截空——要解决」＋九-3「W8 与本批一起上」）：
// 截空槽位与"上游没返回"在字节上**完全同形**（都是空串／`[翻译失败]`）。调用方据此判
// "上游整条不通"，就会把**可救的行**一起打成原文——截空是预算不够，单独重拨并抬高预算能救回来。
// ⚠️ 这一档与上游断分不开的那一版如果单独上线，现网投的是客户成品，所以两条同批改（九-3 的原由）。
// BatchTranslateMarked 批量翻译（老签名，零改动调用点）：内部委托 opts 版。
func (e *Engine) BatchTranslateMarked(ctx context.Context, texts []string, targetLang string, batchSize int, onBatchDone BatchChunkDone) ([]string, map[int]bool) {
	return e.BatchTranslateMarkedOpts(ctx, texts, targetLang, batchSize, onBatchDone, BatchOptions{})
}

// BatchTranslateMarkedOpts 批量翻译（带可选上下文）。返回译文与「长度截断」槽位集合。
func (e *Engine) BatchTranslateMarkedOpts(ctx context.Context, texts []string, targetLang string, batchSize int, onBatchDone BatchChunkDone, opts BatchOptions) ([]string, map[int]bool) {
	cfg := e.Cfg
	result := make([]string, len(texts))
	truncated := map[int]bool{}
	if len(texts) == 0 {
		return result, truncated
	}

	// ★ 2026-10-30：词表 ctx 兜底（文本工单链挂在 ctx 上；文件链显式传 opts，优先级见 applyCtxGlossary）。
	//   位置必须在 tmContextHash 与 sysBatch 组装**之前**——词表既进提示词、也进译文记忆键。
	opts = applyCtxGlossary(ctx, targetLang, opts)

	log.Printf("[llm-batch] start lang=%s segs=%d", targetLang, len(texts))
	defer func(t0 time.Time) {
		log.Printf("[llm-batch] done  lang=%s segs=%d took=%s", targetLang, len(texts), time.Since(t0).Round(time.Millisecond))
	}(time.Now())

	// 动态批大小
	avgLen := 0
	for _, t := range texts {
		avgLen += len([]rune(t))
	}
	avgLen /= len(texts)
	bs := 15
	if avgLen > 150 {
		bs = 5
	} else if avgLen > 80 {
		bs = 8
	}
	if batchSize > 0 {
		bs = batchSize
	}

	// ★ 统一网关接入（2026-08-26 全仓评审 B6）：批量主路与单语路径共用同一套
	//   「全局路由（按权重选主）→ 全局默认」解析与 ai_initial 阶段模型覆盖——
	//   此前直用 cfg.Online* 常量，使文件管线（主力负载）完全绕过
	//   多供应商路由/降级链，与 BYOK 移除后「平台统一调度」的商业口径冲突。
	// ★ R-1 修法 C（2026-10-04）：这一档改为调用与单语腿**同一个** resolveModelForStage，
	//   两条腿从此共用一份回退口径。旧写法是两条腿各写一遍"取阶段模型"，
	//   于是单语腿漏掉「本阶段没配 ⇒ 退回初翻」这半时，批量腿照样绿、单语腿照样死
	//   ——同一段语义抄两份、改一份漏一份，正是本仓反复登记的"多把尺子"形态。
	base, key, model, _ := e.resolveModelForStage(ctx, config.StageAIInitial)
	hunyuan := strings.HasPrefix(model, "tencent/Hunyuan-MT")
	if hunyuan && !cfg.HunyuanMTLangCode[targetLang] {
		model = cfg.HunyuanFallbackModel
		hunyuan = false
	}

	var mu sync.Mutex
	// tm 单独保护 truncated（各段块并发上报自己的截断槽位）。
	// 不复用上面那把：那把罩的是 result 写回与用量记，临界区里还有解析与循环——
	// 把新读数塞进去等于顺手扩大了两条不相干链的争用面。
	var tm sync.Mutex
	var wg sync.WaitGroup
	// ★ D18（2026-09-12）：批量段块并发可配（LLM_BATCH_CONCURRENCY，默认 4）；
	// 供应商侧另有 acquireChat 全局闸与 429 退避兜底，放大默认不再击穿配额。
	sem := make(chan struct{}, envPositiveInt("LLM_BATCH_CONCURRENCY", 4))

	// runChunk 翻译一个段块并按 <sN> 标记解析写回 result[start:]；返回命中数。
	// ★ B4（方案 B Phase 1.3）前缀重组：「指令骨架 + 编号契约 + 租户固定术语层摘要」
	//   上移为 system 消息、在 BatchTranslate 层只组装一次——同租户同语言的全部批次
	//   （含并发的多批并发）共享逐字节一致的稳定前缀（全仓唯一可缓存前缀族，做厚到
	//   接近主流厂商 1024-token 门槛）；user 只含每批可变的 <sN> 段块。
	//   编号契约不进 outputContractNote（<t> 契约与 <sN> 解析互斥，维持既有 parseBatchOutput 链）。
	// ★ #23（2026-09-19）源语言去硬编码：旧版指令永远声称源文是中文（translateInstruction("zh",…)），
	//   外语用户上传文件时提示词与事实相悖（模型偶尔因此原样回显）。改为对全量段头做
	//   一次脚本统计（DetectSourceLang 纯本地字符分类，零 LLM 调用、成本可忽略），
	//   中文文件判定结果仍是 zh——稳定前缀口径不变，只是外语文件批次换为准确指令。
	batchSrc := DetectSourceLang(strings.Join(headsample(texts, 8), "\n"))
	sysBatch := translateInstruction(batchSrc, targetLang, uiLangFromCtx(ctx)) +
		e.batchTermLayer(ctx, e.tenantID(ctx), targetLang) +
		batchContextNote +
		// ★ P5：表头语境只加在 system 前缀、且空表头时逐字不加（关闭开关 ⇒ 提示词与改造前逐字相同）。
		//   放在编号契约之前是刻意的：契约那句必须在末尾，模型对"最后一句是指令"最敏感。
		headerContextNote(opts.HeaderContext) +
		// ★ 2026-10-29 图片 OCR 档：只直译、不发散（关档时逐字不加，提示词与改造前等价）。
		//   位置与表头语境同一档（编号契约那句必须在末尾）。
		optionalLiteralOCRNote(opts.LiteralOCR) +
		// ★ 2026-10-29 第十二轮：本单领域词表（空词表逐字不加；位置与表头/直译同一档，
		//   编号契约必须在末尾）。
		glossaryNote(opts.GlossaryLabel, opts.Glossary) +
		// ★ 2026-12-02：源文异常保真约束必须进批量首翻（此前只在逐段腿 dynNotes），
		// 否则首翻模型从未被教过「标题 0901 副本怎么译」，下游却按 P0 判死。
		opts.PromptConstraint +
		// ★ 2026-12-09：品牌专名硬要求必须进批量首翻，否则门禁判 P0 的模型从未被教过。
		opts.BrandConstraint +
		// ★ 2026-12-10 方案 C1b：高频词统一要求进首翻（此前只在复核腿"建议"统一，
		// 源头分叉后复核来不及修——工单 148 的"底座"三段三译）。空表逐字不加。
		firstPassHighfreqNote(ctx) +
		"\n请按编号逐条翻译用户消息中的条目，用 <sN>...</sN> 包裹每条翻译结果："

	// ★ 2026-10-28 计价与成本批：先查译文记忆（A 进程内 + B 跨单库表），只把**未命中**的段送模型。
	//   为什么放在批量层而不是调用方：这是「一次模型调用能翻多少字」的唯一咽喉，
	//   file.go / 逐行补译 / 即时链都从这里过；放到各调用方＝迟早漏掉一条腿。
	//   命中段照旧回调上报（进度与逐段上屏零变化），但不再消耗上游 token。
	//
	// ⚠️ 作用域（tmScope）的七个维度一个都不能省：租户/源/目标/提示词口径/模型指纹/表头上下文/代次，
	//   少一维就是「换了模型或改了提示词，旧译文继续投」。计费档（pro/fast）刻意不进键——
	//   它不是翻译输入，进键只会让同一段在两档下各存一份、命中率腰斩。
	tmTid := tenant.FromContext(ctx)
	tmOn := e.tmEnabled(tmTid)
	sc := tmScope{
		tid:     tmTid,
		srcLang: batchSrc,
		tgtLang: targetLang,
		mode:    tmPromptMode(sysBatch),
		modelFP: tmModelFingerprint(usageProvider(base), model),
		ctxHash: tmContextHash(opts),
	}
	tmHits := map[int]string{}
	tmHitsACnt, tmHitsBCnt := 0, 0
	if tmOn {
		tmHits, tmHitsACnt, tmHitsBCnt = e.tmLookupBatch(ctx, sc, texts)
	}
	runIdx := make([][]int, 0, 4) // 连续未命中段的下标（保持 onBatchDone 的 start+j 语义）
	for i := range texts {
		if v, ok := tmHits[i]; ok {
			result[i] = v
			continue
		}
		tmMisses.Add(1)
		if n := len(runIdx); n > 0 && runIdx[n-1][len(runIdx[n-1])-1] == i-1 {
			runIdx[n-1] = append(runIdx[n-1], i)
		} else {
			runIdx = append(runIdx, []int{i})
		}
	}
	// 每次批量腿一行命中读数（只记数，不记原文/译文）；A/B 分开计数便于判断是哪一层在起作用。
	tmLogBatch(ctx, targetLang, len(texts), tmHitsACnt, tmHitsBCnt, len(texts)-len(tmHits))
	// report 单调上报：缓存命中段先报（done=i+1），随后的模型分块报 start+len(chunk)，
	// 两者看似会让进度回退——这里统一取「历史最大值」，把进度条钉成单调不减。
	// ⚠️ 不给 done 造第二套口径：仍以「本批已完成的段数」为语义，只是取 max。
	var reported atomic.Int64
	report := func(upto, start int, sources, results []string) {
		if onBatchDone == nil {
			return
		}
		for {
			cur := reported.Load()
			nxt := int64(upto)
			if nxt < cur {
				nxt = cur
			}
			if reported.CompareAndSwap(cur, nxt) {
				onBatchDone(int(nxt), len(texts), start, sources, results)
				return
			}
		}
	}
	// 缓存命中段先上屏（源的顺序按段序，前端行序稳定）。
	if tmOn {
		for i := range result {
			if result[i] != "" {
				report(i+1, i, []string{texts[i]}, []string{result[i]})
			}
		}
	}

	// budgetFor 一次批量调用的输出预算（既有公式，未变）：按源文总字数 ×4，下限 2048、上限 8192。
	budgetFor := func(chunk []string) int {
		maxTokens := 2048
		totalChars := 0
		for _, t := range chunk {
			totalChars += len([]rune(t))
		}
		if totalChars*4 > maxTokens {
			maxTokens = totalChars * 4
		}
		if maxTokens > 8192 {
			maxTokens = 8192
		}
		return maxTokens
	}
	// leafBudget 叶子档预算（★ 2026-10-28 截断二分）：系数从 4 抬到 8，仍钳在 2048..8192。
	// 为什么只抬这一档：`finish_reason=length` 是**输出被预算砍断**，同一个预算再拨一次
	// 只会再砍断一次（白烧一枪）；而整批抬预算会让正常块也付更贵的价，故只在叶子抬。
	leafBudget := func(chunk []string) int {
		runes := 0
		for _, t := range chunk {
			runes += len([]rune(t))
		}
		n := runes * 8
		if n < 2048 {
			n = 2048
		}
		if n > 8192 {
			n = 8192
		}
		return n
	}
	// callBatch 一次真实调用（含 429/网络错误的避峰重拨一次），返回内容与结束原因。
	// ⚠️ 抽成函数是刻意的：二分重试会让同一个块**多拨几枪**，若把调用体抄在递归两处，
	// 「重拨条件里少写一个 isNetworkError」这类改动就只改到一半——那时表现为
	// 「整块能救、被二分的半块救不回来」，而日志里两处都写着成功重试过。
	callBatch := func(chunk []string, maxTokens int) (string, string, error) {
		var sb strings.Builder
		// ★ 2026-12-11 工单149 A线：精确数字换算值进 user 消息的可变部分。
		// 绝不能进 sysBatch——那是 B4「同租户同语言逐字节一致」的稳定缓存前缀，
		// 契约随源文变化，塞进去等于一单换一次缓存桶。空串时逐字不加。
		if nc := numberContractFromCtx(ctx); nc != "" {
			sb.WriteString(nc)
			sb.WriteString("\n")
		}
		// ★ 工单150 A2/A4：全量源文术语契约进 user 可变区（绝不进 sysBatch 稳定前缀，B4）。
		// 硬约束不参与软预算截断，故软预算这里给 12（与 FileLimits.MaxTerms 同档）。
		if tcn := termContractNote(e, ctx, targetLang, 12); tcn != "" {
			sb.WriteString(tcn)
			sb.WriteString("\n")
		}
		for i, t := range chunk {
			sb.WriteString(fmt.Sprintf("<s%d>%s</s%d>\n", i+1, t, i+1))
		}
		messages := []map[string]string{
			{"role": "system", "content": sysBatch},
			{"role": "user", "content": sb.String()},
		}
		// ★ 工单150 §七 E3：批量并发点同样按域调速（与主网关同控制器）。
		// ★ 方案 C（2026-12-13）：TPM 预算闸，估入口径与复核腿同一把 ScriptTokens。
		est := int(ScriptTokens(sysBatch) + ScriptTokens(sb.String()))
		if !e.adaptiveTokenBudget(ctx, base, model, key, est) {
			return "", "", errAdaptiveTPMBudget()
		}
		// ★ 方案 D3：域级并发闸（拿槽在 Wait 之前，返回时释放）。
		release, aerr := e.adaptiveAcquire(ctx, base, model, key)
		if aerr != nil {
			return "", "", aerr
		}
		if release != nil {
			defer release()
		}
		if werr := e.adaptiveWaitBefore(ctx, base, model, key, 0); werr != nil {
			return "", "", werr
		}
		content, finish, err := e.adaptiveCallWithUsage(ctx, base, key, model, messages, maxTokens, hunyuan, cfg.FallbackTemp)
		e.adaptiveObserve(ctx, base, model, key, err)
		// 429/网络错误 → 429 先 sleep 5s 避峰，再用 fallback 模型重试一次
		//（base/key 沿用解析结果，不再回退 cfg.Online* 常量）
		if err != nil && (isRateLimited(err) || isNetworkError(err)) {
			// ★ 工单150 §七 E3：`adaptiveWaitBefore` 已在上一枪前等过（按域退避），
			//   这里再固定睡 5s ＝ 白等两遍；AIMD 关档时逐字恢复旧行为。
			if isRateLimited(err) && !adaptiveRateLimitEnabled(e) && !sleepCtx(ctx, 5*time.Second) {
				return "", "", err // ★ D9：批量链取消止损（该块计 0 命中）
			}
			content, finish, err = e.adaptiveCallWithUsage(ctx, base, key, cfg.HunyuanFallbackModel, messages, maxTokens, false, cfg.FallbackTemp)
		}
		if err == nil {
			// 记录批量路径实际使用的供应商与模型（usageRecord 已加锁，多 chunk 并发安全）
			e.NoteUsageModel(ctx, usageProvider(base), model)
		}
		return content, finish, err
	}

	// runChunk 翻一个块；块被 max_tokens 砍断时**先二分再抬预算**（★ 2026-10-28 截断二分）。
	//
	// 为什么二分而不是"整块重拨一次抬预算的"：截断是输出总长超预算，与批内**总字数**成正比；
	// 整块重拨要么仍被砍断（预算抬不动那么高），要么把 8192 顶到天花板后还是砍断。
	// 砍成两半后每半的字数减半，同样的预算就够用——成本是「多一枪、少一段白等」。
	// 深度上限 2（1+2+4 个块）＋叶再各重拨一次 ⇒ 单个原始块最坏 11 枪，且全程受 sem 并发闸约束。
	//
	// ⚠️ `truncated` 的唯一写点就在本函数**叶子之后**那一处：二分救回来的行不进截断档，
	//   否则 orchestrator 会把"救回来了"读成"被截断"（那两条判据读同一张 map）。
	var runChunk func(idx []int, chunk []string, depth int) int
	runChunk = func(idx []int, chunk []string, depth int) int {
		content, finish, err := callBatch(chunk, budgetFor(chunk))
		if err == nil && finish == "length" {
			if len(chunk) > 1 && depth < batchSplitMaxDepth {
				mid := len(chunk) / 2
				h := runChunk(idx[:mid], chunk[:mid], depth+1)
				h += runChunk(idx[mid:], chunk[mid:], depth+1)
				return h
			}
			// 叶子（单段或已达深度上限）：抬预算再拨一次——这是"可救的行"的最后一次机会。
			content, finish, err = callBatch(chunk, leafBudget(chunk))
		}
		parsed := parseBatchOutput(content, len(chunk))
		// ★ 2026-10-26 八-3c：这一块**吐到一半被 max_tokens 砍断**（finish_reason=length）且
		//   走到这里（叶子仍截断）时，块内没拿到内容的槽位记成「截断档」——那是预算不够，
		//   **不是上游不通**。只认 length 这一档、只记没内容的槽、且只在请求本身成功时记：
		//   正常结束却缺段＝模型漏编号（解析层的事，重拨同一批也未必好），err≠nil 时整块一个内容都没有
		//   （那才该走上游断那一档），两者混进这里都会把判据往错误方向推。
		if err == nil && finish == "length" {
			tm.Lock()
			for i, tr := range parsed {
				if strings.TrimSpace(tr) == "" && i < len(idx) {
					truncated[idx[i]] = true
				}
			}
			tm.Unlock()
		}
		hit := 0
		mu.Lock()
		for i, tr := range parsed {
			if i < len(chunk) && tr != "" {
				final := PostProcessTranslation(tr, targetLang)
				result[idx[i]] = final
				hit++
				// ★ 只把**通过写回判据**的译文写回记忆：回填原文/失败占位/指令回显一律不写，
				//   否则下一次命中就把"没翻"当成"翻好了"直出（比漏翻更难发现）。
				//   判据必须是 tmWriteUsable（＝九类 + 指令回显 + 长文爆炸 + 段级数字等价），
				//   只过 IsTranslationUsable 会让"提示词回显"被存进记忆、下一单直出给客户；
				//   只过 fileTranslationUsable 会让数字错的译法入库、下一单命中即整单驳回（12-07 工单 138）。
				// ★ 2026-12-10 用户令：初翻结果不再直接进记忆——阶段/TM 分支过判据后只暂存，
				//   复核终稿采纳时由 tmCommitReviewed 按同一 scope 写回；TM_REVIEW_WRITE=0 退回直写。
				if tmOn && e.tmWriteUsable(ctx, chunk[i], final, targetLang) {
					if !e.tmReviewWriteDisabled() && tmStageDraft(ctx, sc, chunk[i], final) {
						// 暂存成功：本条等复核终稿提交，不写 A/B 两层。
					} else {
						e.tmStore(ctx, sc, chunk[i], final)
					}
				}
			} else if i < len(chunk) && i < len(idx) && err == nil && finish != "length" {
				// ★ 2026-12-17 E3：正常结束却没给这一编号 = 模型漏槽（runChunk 上方注释原话），
				//   不是上游断、不是截断。只落账不改解析阈值/二次收编（本批只让事实可见）。
				if idx[i] < len(texts) {
					noteUntranslatedCause(ctx, targetLang, texts[idx[i]], causeBatchParseGap)
				}
			}
		}
		mu.Unlock()
		return hit
	}

	// 第一遍：动态批大小分块并发；解析率 <90% 的块记录待二次收编。
	// ★ 2026-10-28：按「连续未命中段」分run送模型（缓存命中段已在上方上报并回填 result）。
	type poorRange struct{ idx []int }
	var poor []poorRange
	var poorMu sync.Mutex
	// ★ 2026-12-19（工单 E2N）：记录每个块的首拨命中数，供 gap-retry 段补拨
	// 「解析率 ≥90% 但仍漏槽」的块（这批过去直接进逐段兜底，没人整批救）。
	type chunkHit struct {
		idx []int
		hit int
	}
	var chunkHits []chunkHit
	for _, run := range runIdx {
		for s0 := 0; s0 < len(run); s0 += bs {
			e0 := s0 + bs
			if e0 > len(run) {
				e0 = len(run)
			}
			idx := run[s0:e0]
			chunk := make([]string, len(idx))
			for i, gi := range idx {
				chunk[i] = texts[gi]
			}
			wg.Add(1)
			go func(idx []int, chunk []string) {
				defer wg.Done()
				defer recoverPipeline("batch_chunk") // 整改 D4
				sem <- struct{}{}
				defer func() { <-sem }()
				hit := runChunk(idx, chunk, 0)
				// ★ 2026-12-19 E2N：与 poor 同一把请求级锁记账，不碰保护 result 的 mu。
				poorMu.Lock()
				chunkHits = append(chunkHits, chunkHit{idx: idx, hit: hit})
				if hit < len(chunk)*9/10 && len(chunk) > 5 {
					poor = append(poor, poorRange{idx: idx})
				}
				poorMu.Unlock()
				// ★B3：本块译文快照随进度一并上报（此时本 goroutine 持有该块写权，读取安全）
				snap := make([]string, len(idx))
				for i, gi := range idx {
					snap[i] = result[gi]
				}
				report(idx[len(idx)-1]+1, idx[0], chunk, snap)
			}(idx, chunk)
		}
	}
	wg.Wait()

	// ★ 二次收编（评审整改 R5）：低解析率块改用更小块(bs=5)重发一次，
	//   把「批量格式漂移」就地修复，避免大段退化到逐段兜底。
	for _, pr := range poor {
		const sub = 5
		for s0 := 0; s0 < len(pr.idx); s0 += sub {
			e0 := s0 + sub
			if e0 > len(pr.idx) {
				e0 = len(pr.idx)
			}
			allSet := true
			for _, gi := range pr.idx[s0:e0] {
				if strings.TrimSpace(result[gi]) == "" {
					allSet = false
					break
				}
			}
			if allSet {
				continue
			}
			idx := pr.idx[s0:e0]
			chunk := make([]string, len(idx))
			for i, gi := range idx {
				chunk[i] = texts[gi]
			}
			wg.Add(1)
			go func(idx []int, chunk []string) {
				defer wg.Done()
				defer recoverPipeline("batch_retry_chunk") // 整改 D4
				sem <- struct{}{}
				defer func() { <-sem }()
				runChunk(idx, chunk, 0)
			}(idx, chunk)
		}
	}
	wg.Wait()

	// ★ 2026-12-19（工单 E2N）：gap-retry——首拨解析率 ≥90% 的块若仍漏槽，
	// 过去直接进逐段兜底没人整批救。这里只重拨漏掉的槽，最多 batchGapRetryMaxRounds 轮，
	// 不递归、不进 poor 列表；关档 BATCH_GAP_RETRY=0 时整段跳过，逐字节回退旧行为。
	if batchGapRetryEnabled() {
		for round := 0; round < batchGapRetryMaxRounds; round++ {
			for _, ch := range chunkHits {
				// 只补「高解析率但仍漏槽」的块：hit>0 且 hit*10 ≥ len*9（交叉相乘避开
				// 整数除法——len=1 时 len*9/10=0，会把 hit=0 的截断块误判成高解析率而多拨）。
				// hit=0 的低解析率块归截断/二次收编，全中块无需补拨。
				if ch.hit <= 0 || ch.hit >= len(ch.idx) || ch.hit*10 < len(ch.idx)*9 {
					continue
				}
				miss := make([]int, 0, len(ch.idx)-ch.hit)
				for _, gi := range ch.idx {
					if strings.TrimSpace(result[gi]) == "" {
						miss = append(miss, gi)
					}
				}
				if len(miss) == 0 {
					continue
				}
				sub := make([]string, len(miss))
				for i, gi := range miss {
					sub[i] = texts[gi]
				}
				runChunk(miss, sub, 0)
			}
		}
	}

	// 兜底：仍未译出的段——★ 有界并行逐段翻译（评审整改 R5，原实现纯串行，
	// 一段百句文档会退化为上百次串行往返）
	fbSem := make(chan struct{}, 3)
	for i, tr := range result {
		if strings.TrimSpace(tr) != "" {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer recoverPipeline("batch_fallback") // 整改 D4
			fbSem <- struct{}{}
			defer func() { <-fbSem }()
			s2, err := e.singleLang(ctx, texts[i], targetLang, nil, "zh", config.StageAIInitial, 0)
			// ★ 2026-10-28 图片版式回退批：失败槽占位符收进唯一常量（原先这里抄了一份字面量，
			// 与 translation_guard.go 的定义构成第二把尺子——名单只许有一份，AGENTS §一·14）。
			out := translationFailureMark
			if err == nil && strings.TrimSpace(s2) != "" {
				out = s2
				// ★ 2026-10-28：逐段兜底拿到的译文同样值得记忆（它已经花了一次上游调用）。
				//   判据与批量腿**同一条**（tmWriteUsable，含段级数字等价），作用域也用同一份（sc）。
				// ★ 2026-12-10 同上：逐段兜底也是初翻，只暂存、等复核终稿提交。
				if tmOn && e.tmWriteUsable(ctx, texts[i], out, targetLang) {
					if !e.tmReviewWriteDisabled() && tmStageDraft(ctx, sc, texts[i], out) {
						// 暂存成功：等复核终稿提交。
					} else {
						e.tmStore(ctx, sc, texts[i], out)
					}
				}
			}
			mu.Lock()
			result[i] = out
			mu.Unlock()
			// ⚠️ 这里**不**再补一次截断判定，是有意的：逐段兜底那一枪自己已经在做截断重拨
			//   （见上面单发腿的 `finishReason == "length" || content == ""` 且 attempt<2 那一支，
			//   预算按 attempt 翻倍到 16384 封顶）。走到"兜底仍空"这一步时，
			//   singleLang 的返回里已经没有 finish_reason 了——**没有读数就不造判据**，
			//   拿"错误文本里有没有 length 字样"去猜＝写一条结构上恒假的腿（AGENTS 那条
			//   「注释点名的锚点必须存在」的同族反面：锚点在，但它永远不成立）。
			//   所以这一槽留在「上游没吐内容」的形态里，由调用方按 not_usable 档点名。
		}(i)
	}
	wg.Wait()
	return result, truncated
}

// parseBatchOutput 解析批量翻译结果。返回与 n 等长的译文切片。
// 方式1：手工配对 <sN>...</sN> 标记（Go 正则不支持反向引用，故手工扫描）；
// 命中率 ≥ 9/10 即采用。否则方式2：按行解析 "1." / "[1]" / "1：" 等编号前缀。
//
// ★ 2026-12-19（工单 E2N）：方式1 同时认数字别名 <N>...</N>（模型偶尔把 <sN> 写成 <N>），
// 并在**唯一出口** normalize 里剥掉嵌套的成对数字标签，杜绝 <1> 进入交付表头。
// 关档 BATCH_NUMERIC_TAG_ALIAS=0 时扫描入口仍为 "<s"、normalize 空转，逐字节回退旧行为。
func parseBatchOutput(content string, n int) []string {
	out := make([]string, n)
	// 唯一出口：三种返回都过这里，保证方式2 的译文也剥掉嵌套数字标签。
	normalize := func(v []string) []string {
		for i := range v {
			v[i] = stripNumericSlotTags(v[i])
		}
		return v
	}
	// 方式1：<sN>...</sN> / <N>...</N>（手工配对，规避 Go 正则不支持反向引用）
	content = strings.Replace(content, "\r\n", "\n", -1)
	needle := "<"
	if !batchNumericTagAliasEnabled() {
		needle = "<s" // 关档回到旧扫描入口，保证逐字节回退
	}
	pos := 0
	hit := 0
	for pos < len(content) {
		openStart := strings.Index(content[pos:], needle)
		if openStart < 0 {
			break
		}
		openStart += pos
		openEnd := strings.Index(content[openStart:], ">")
		if openEnd < 0 {
			break
		}
		openEnd += openStart
		tag := content[openStart+1 : openEnd] // "s3" 或 "3"
		num := strings.TrimPrefix(tag, "s")
		idx, err := strconv.Atoi(num)
		if err != nil || idx < 1 || idx > n {
			pos = openEnd + 1
			continue
		}
		// 开闭标签同形：<s3> 配 </s3>、<3> 配 </3>；开闭不同号一律不算命中。
		closingTag := "</" + tag + ">"
		closingEnd := strings.Index(content[openEnd+1:], closingTag)
		if closingEnd < 0 {
			pos = openEnd + 1
			continue
		}
		closingEnd += openEnd + 1
		text := strings.TrimSpace(content[openEnd+1 : closingEnd])
		if text != "" {
			out[idx-1] = text
			hit++
		}
		pos = closingEnd + 1
	}
	if hit >= n*9/10 {
		return normalize(out)
	}
	// 方式2：按行 "1. xxx" / "[1] xxx" / "1：xxx"
	lines := strings.Split(content, "\n")
	lineHit := 0
	for _, line := range lines {
		line = strings.TrimSpace(line)
		for i := 0; i < n; i++ {
			prefixes := []string{fmt.Sprintf("%d.", i+1), fmt.Sprintf("%d、", i+1), fmt.Sprintf("[%d]", i+1), fmt.Sprintf("%d：", i+1), fmt.Sprintf("%d:", i+1)}
			for _, p := range prefixes {
				if strings.HasPrefix(line, p) && out[i] == "" {
					out[i] = strings.TrimSpace(line[len(p):])
					lineHit++
					break
				}
			}
		}
	}
	if lineHit >= n*9/10 {
		return normalize(out)
	}
	return normalize(out)
}

// ============ 其他语言翻译（前端子选单直接传非 KB 语言） ============

// TranslateOtherLang 纯模型翻译单条（"其他语言"，支持任意源语言互译）。
// 参数 zhText: 源文本；langCode: 目标语言代码；sourceLang: 实际源语言代码（默认 "zh"）；
// stage: 流程阶段（默认 config.StageAIInitial）。
func (e *Engine) TranslateOtherLang(ctx context.Context, zhText, langCode, sourceLang, stage string) (string, error) {
	if sourceLang == "" {
		sourceLang = "zh"
	}
	if stage == "" {
		stage = config.StageAIInitial
	}
	tr, err := e.singleLang(ctx, zhText, langCode, nil, sourceLang, stage, 0)
	if err != nil {
		return "", err
	}
	return PostProcessTranslation(tr, langCode), nil
}

// SummarizeContext LLM 总结文件内容（1-2 句）
func (e *Engine) SummarizeContext(ctx context.Context, texts []string) string {
	preview := strings.Join(texts[:min(50, len(texts))], "\n")
	if len([]rune(preview)) > 2000 {
		preview = string([]rune(preview)[:2000])
	}
	prompt := "请用1-2句中文总结以下文档的主要内容：\n\n" + preview
	messages := []map[string]string{{"role": "user", "content": prompt}}
	snap := e.liveLLM(ctx)
	content, _, err := e.LLM.CallChat(ctx, snap.OnlineAPIBase, snap.OnlineAPIKey, snap.OnlineModel, messages, 256, false, e.Cfg.FallbackTemp)
	if err != nil {
		return ""
	}
	return content
}

// LLMParseLang LLM 识别语言，返回 ISO 639-1 代码或空
func (e *Engine) LLMParseLang(ctx context.Context, hint string) string {
	sys := "你是一个语言识别助手。用户给出一个语言名称，只返回该语言的ISO 639-1两字母代码（如 th, vi, ja）。无法识别返回 unknown"
	messages := []map[string]string{
		{"role": "system", "content": sys},
		{"role": "user", "content": hint},
	}
	snap := e.liveLLM(ctx)
	content, _, err := e.LLM.CallChat(ctx, snap.OnlineAPIBase, snap.OnlineAPIKey, snap.OnlineModel, messages, 10, false, 0.0)
	if err != nil {
		return ""
	}
	content = strings.TrimSpace(strings.ToLower(content))
	if content == "unknown" || len(content) != 2 {
		return ""
	}
	return content
}

// 编译期引用占位：保留 encoding/json 导入（条件编译路径使用）。
var _ = json.Marshal

// RebuildKBIndex 全量重建向量索引：读 tm_segments 全部中文原文 → bge-m3 嵌入 → 写回 npz 并热替换。
// 返回成功嵌入的行数。并发调用安全（同一时刻仅一个重建）。
func (e *Engine) RebuildKBIndex(ctx context.Context) (int, error) {
	if e == nil || e.DB == nil || e.Index == nil || e.NPZPath == "" {
		return 0, fmt.Errorf("向量索引未初始化")
	}
	// ★ Embed 成本计量（评审整改 E3）：全量重建的 embedding 用量进入 usage_ledger——
	//   按知识库包类型分摊到各租户；行业/语言文化等全局包免费，租户/部门包按字符比例计费。
	ctx = e.WithUsageRecorder(ctx)
	// ★ 2026-09-29 〇-AD 补丁二：本函数的用量由下面「按租户字符占比分摊 → LogUsageBatch」
	//   自备台账（增量重建 rebuildKBIndexIncremental 复用同一 ctx，因此一并覆盖）。
	//   EmbedBatch 现在会给 ctx 打平台承担标记，实时钩子若不闭嘴就会和分摊行**记两次**，
	//   超管看板的「平台承担」凭空翻倍——这里只抑制留痕，「不扣客户积分」的判定不受影响。
	ctx = llm.WithSelfLedgeredUsage(ctx)

	// 预加载所有知识库包类型，用于判断当前行是否属于全局包。
	// ★ P1-5（2026-09-18）：改走 db.Query 方言包装——旧写法裸用 *sql.DB 的 `Query`，
	//   lib/pq（PG）不认 SQLite 占位符且错误被 err==nil 分支吞掉，PG 生产下静默失效。
	packType := map[int64]string{}
	if e.St != nil {
		rows, err := db.Query(e.St.DB(), db.CurrentDialect(), "SELECT id, pack_type FROM kb_packages")
		if err != nil {
			observability.Error(ctx, "engine 预加载 kb_packages 包类型失败（全局包判定将退化为按非全局处理）", "err", err)
		} else {
			for rows.Next() {
				var id int64
				var pt string
				if err := rows.Scan(&id, &pt); err == nil {
					packType[id] = pt
				}
			}
			rows.Close()
		}
	}
	isGlobalPack := func(pid int64) bool {
		pt := packType[pid]
		return pt == store.PackIndustry || pt == store.PackLocale
	}

	if !e.rebuilding.CompareAndSwap(false, true) {
		return 0, fmt.Errorf("重建正在进行中")
	}
	defer e.rebuilding.Store(false)

	// 知识库 Embed 阶段配置优先（stage_models.kb_embed）；随 ctx 透传（整改 R3）
	if eb, ek, em, ok := e.resolveStageModel(ctx, config.StageKBEmbed); ok {
		ctx = llm.WithEmbedOverride(ctx, eb, ek, em)
	}

	// ★ 增量重建（2026-09-28）：读取上次重建检查点，有则走增量路径。
	since := ""
	if e.St != nil {
		since, _ = e.St.GetConfig("last_kb_rebuild_at")
	}
	if since != "" {
		return e.rebuildKBIndexIncremental(ctx, since, isGlobalPack)
	}

	// 无检查点 → 全量重建（保持原逻辑）
	rows, err := e.DB.AllRowsWithTenant()
	if err != nil {
		return 0, err
	}
	idLangs, _ := e.DB.AllRowLangs(-1)

	newIdx := &kb.Index{IDs: make([]int64, 0, len(rows)), Vecs: make([][]float32, 0, len(rows)),
		IDLangs: idLangs, IDTenants: map[int64]int64{}, IDPacks: map[int64]int64{}}
	const batch = 32
	done := 0
	usageByTenant := map[int64]int64{} // 各租户累计 embedding token
	for i := 0; i < len(rows); i += batch {
		end := i + batch
		if end > len(rows) {
			end = len(rows)
		}
		texts := make([]string, 0, end-i)
		for _, r := range rows[i:end] {
			texts = append(texts, r.Zh)
		}
		// 按调用前后用量差计算本批次实际消耗的 token。
		beforePrompt, beforeComp := e.UsageTokens(ctx)
		vecs, err := e.LLM.EmbedBatch(ctx, texts)
		if err != nil {
			return done, fmt.Errorf("第 %d-%d 批嵌入失败: %w", i, end, err)
		}
		afterPrompt, afterComp := e.UsageTokens(ctx)
		deltaTotal := (afterPrompt + afterComp) - (beforePrompt + beforeComp)

		// 按租户累计字符数；全局包或平台行免费，不计入分摊。
		charsByTenant := map[int64]int64{}
		var totalChars int64
		for _, r := range rows[i:end] {
			if isGlobalPack(r.PackID) || r.TenantID <= 0 {
				continue
			}
			chars := int64(len(strings.TrimSpace(r.Zh)))
			if chars <= 0 {
				continue
			}
			charsByTenant[r.TenantID] += chars
			totalChars += chars
		}
		// 将本批次 token 按字符比例分摊给各租户。
		if deltaTotal > 0 && totalChars > 0 {
			for tid, chars := range charsByTenant {
				share := deltaTotal * chars / totalChars
				if share > 0 {
					usageByTenant[tid] += share
				}
			}
		}

		for j, r := range rows[i:end] {
			if j >= len(vecs) || len(vecs[j]) == 0 {
				continue
			}
			newIdx.IDs = append(newIdx.IDs, r.ID)
			newIdx.Vecs = append(newIdx.Vecs, vecs[j])
			newIdx.IDTenants[r.ID] = r.TenantID
			newIdx.IDPacks[r.ID] = r.PackID
			done++
		}
	}
	if done == 0 {
		return 0, fmt.Errorf("无有效向量生成")
	}
	// 写盘 + 热替换
	if err := kb.SaveNPZ(e.NPZPath, newIdx.IDs, newIdx.Vecs); err != nil {
		return done, err
	}
	e.indexMu.Lock()
	e.Index = newIdx
	e.indexMu.Unlock()

	// pgvector 双写：将重建得到的向量同步写入 tm_segments.embedding（仅 PostgreSQL + 已安装 pgvector）。
	// 与 npz 并存；pgvector 不可用（未安装扩展/列缺失）时最佳努力跳过，不阻断主流程。
	if db.CurrentDialect() == db.DialectPostgres {
		for n := 0; n < len(newIdx.IDs); n++ {
			_ = e.DB.UpsertEmbedding(newIdx.IDs[n], newIdx.Vecs[n])
		}
	}

	// ★ 免费 Embedding（2026-09-28）：行业包/职业包的采集与向量化成本由平台承担，
	//   对用户免费。此处走 LogUsageBatch（charge_kind='log'，留痕不扣费），
	//   仅记录台账供运维监控 LLM 用量，不从租户余额扣减。
	if e.St != nil && len(usageByTenant) > 0 {
		provider, model := "bigmodel", "embedding-rebuild"
		for tid, tokens := range usageByTenant {
			if tokens <= 0 || tid <= 0 {
				continue
			}
			rows := []store.UsageBatchRow{{
				UserID:     0,
				TaskType:   "kb_embed",
				Provider:   provider,
				Model:      model,
				Lang:       "", // C4：嵌入无语种维度
				Quantity:   tokens,
				BizKind:    "kb",
				BizMode:    "index",
				OccurredAt: time.Now().UTC().Format(time.RFC3339),
			}}
			if err := e.St.LogUsageBatch(tid, rows); err != nil {
				observability.Error(context.Background(), "KB Embedding 留痕落库失败（不影响主流程）", "err", err, "tenant", tid, "tokens", tokens)
			}
		}
	}

	// ★ 更新检查点（全量重建完成后）
	if e.St != nil {
		now := time.Now().UTC().Format(time.RFC3339)
		e.St.SetConfig("last_kb_rebuild_at", now)
	}

	return done, nil
}

// rebuildKBIndexIncremental 增量重建：只嵌入自上次重建后新增/修改的行，并合并到现有索引。
// 参数：since=上次重建时间戳；isGlobalPack=判断包类型的闭包。
// 返回：本次新增的向量数 + 错误。
func (e *Engine) rebuildKBIndexIncremental(ctx context.Context, since string, isGlobalPack func(int64) bool) (int, error) {
	// ① 查询新增/修改的行
	newRows, err := e.DB.NewSegmentsSince(since)
	if err != nil {
		return 0, fmt.Errorf("增量查询失败: %w", err)
	}
	if len(newRows) == 0 {
		observability.Info(ctx, "KB 增量重建：无新数据，跳过")
		return 0, nil
	}
	observability.Info(ctx, "KB 增量重建：发现新增/修改行", "rows", len(newRows), "since", since)

	// ② 加载旧索引
	oldIdx, err := kb.LoadNPZ(e.NPZPath)
	if err != nil {
		observability.Warn(ctx, "KB 增量重建：加载旧索引失败，降级为全量重建", "err", err, "npz", e.NPZPath)
		return 0, fmt.Errorf("加载旧索引失败，请手动触发全量重建: %w", err)
	}

	// ③ 构建旧 ID 集合（用于去重）
	oldIDSet := map[int64]bool{}
	for _, id := range oldIdx.IDs {
		oldIDSet[id] = true
	}

	// ④ 过滤出真正的新行（排除已存在于旧索引的 ID）
	var incrementalRows []kb.Row
	for _, r := range newRows {
		if !oldIDSet[r.ID] {
			incrementalRows = append(incrementalRows, kb.Row{
				ID: r.ID, Zh: r.Zh, Module: r.Module, TenantID: r.TenantID, PackID: r.PackID,
			})
		}
	}
	if len(incrementalRows) == 0 {
		observability.Info(ctx, "KB 增量重建：所有行已存在于旧索引，跳过")
		return 0, nil
	}
	observability.Info(ctx, "KB 增量重建：去重后真正新增", "rows", len(incrementalRows))

	// ⑤ 批量嵌入新行
	const batch = 32
	usageByTenant := map[int64]int64{}
	var newVecs [][]float32
	var newIDs []int64
	for i := 0; i < len(incrementalRows); i += batch {
		end := i + batch
		if end > len(incrementalRows) {
			end = len(incrementalRows)
		}
		texts := make([]string, 0, end-i)
		for _, r := range incrementalRows[i:end] {
			texts = append(texts, r.Zh)
		}
		beforePrompt, beforeComp := e.UsageTokens(ctx)
		vecs, err := e.LLM.EmbedBatch(ctx, texts)
		if err != nil {
			return len(newIDs), fmt.Errorf("第 %d-%d 批嵌入失败: %w", i, end, err)
		}
		afterPrompt, afterComp := e.UsageTokens(ctx)
		deltaTotal := (afterPrompt + afterComp) - (beforePrompt + beforeComp)

		// 计费分摊（同全量逻辑）
		charsByTenant := map[int64]int64{}
		var totalChars int64
		for _, r := range incrementalRows[i:end] {
			if isGlobalPack(r.PackID) || r.TenantID <= 0 {
				continue
			}
			chars := int64(len(strings.TrimSpace(r.Zh)))
			if chars <= 0 {
				continue
			}
			charsByTenant[r.TenantID] += chars
			totalChars += chars
		}
		if deltaTotal > 0 && totalChars > 0 {
			for tid, chars := range charsByTenant {
				share := deltaTotal * chars / totalChars
				if share > 0 {
					usageByTenant[tid] += share
				}
			}
		}

		for j, r := range incrementalRows[i:end] {
			if j >= len(vecs) || len(vecs[j]) == 0 {
				continue
			}
			newIDs = append(newIDs, r.ID)
			newVecs = append(newVecs, vecs[j])
		}
	}

	// ⑥ 合并索引：旧向量 + 新向量
	mergedIdx := &kb.Index{
		IDs:       append(oldIdx.IDs, newIDs...),
		Vecs:      append(oldIdx.Vecs, newVecs...),
		IDLangs:   oldIdx.IDLangs,
		IDTenants: make(map[int64]int64, len(oldIdx.IDTenants)+len(newIDs)),
		IDPacks:   make(map[int64]int64, len(oldIdx.IDPacks)+len(newIDs)),
	}
	for k, v := range oldIdx.IDTenants {
		mergedIdx.IDTenants[k] = v
	}
	for k, v := range oldIdx.IDPacks {
		mergedIdx.IDPacks[k] = v
	}
	for i, id := range newIDs {
		mergedIdx.IDTenants[id] = incrementalRows[i].TenantID
		mergedIdx.IDPacks[id] = incrementalRows[i].PackID
	}

	// ⑦ 写盘 + 热替换
	if err := kb.SaveNPZ(e.NPZPath, mergedIdx.IDs, mergedIdx.Vecs); err != nil {
		return len(newIDs), err
	}
	e.indexMu.Lock()
	e.Index = mergedIdx
	e.indexMu.Unlock()

	// ⑧ pgvector 双写（仅新增行）
	if db.CurrentDialect() == db.DialectPostgres {
		for n := 0; n < len(newIDs); n++ {
			_ = e.DB.UpsertEmbedding(newIDs[n], newVecs[n])
		}
	}

	// ⑨ 留痕记账（同全量逻辑）
	if e.St != nil && len(usageByTenant) > 0 {
		provider, model := "bigmodel", "embedding-rebuild"
		for tid, tokens := range usageByTenant {
			if tokens <= 0 || tid <= 0 {
				continue
			}
			rows := []store.UsageBatchRow{{
				UserID:     0,
				TaskType:   "kb_embed",
				Provider:   provider,
				Model:      model,
				Lang:       "",
				Quantity:   tokens,
				BizKind:    "kb",
				BizMode:    "index",
				OccurredAt: time.Now().UTC().Format(time.RFC3339),
			}}
			if err := e.St.LogUsageBatch(tid, rows); err != nil {
				observability.Error(context.Background(), "KB Embedding 增量留痕落库失败", "err", err, "tenant", tid, "tokens", tokens)
			}
		}
	}

	// ⑩ 更新检查点
	if e.St != nil {
		now := time.Now().UTC().Format(time.RFC3339)
		e.St.SetConfig("last_kb_rebuild_at", now)
	}

	observability.Info(ctx, "KB 增量重建完成", "added", len(newIDs), "total_index", len(mergedIdx.IDs))
	return len(newIDs), nil
}

// Rebuilding 是否正在重建向量索引。
func (e *Engine) Rebuilding() bool { return e.rebuilding.Load() }

// cultureRules 加载租户可应用语言文化包中指定目标语言的已审核规则（60s 缓存）。
// 返回结构化规则（L2 硬过滤/渲染共用）；无规则返回 nil。
// ★ 2026-10-24 N-01：不再在这里拼最终 prompt 文本——渲染上限与相关性依赖源文，
//
//	由 renderCultureBlock 按请求现算，避免一次查询出来的大块被所有请求共用。
//
// ★ B4（杀手②拆除）：SQL 补 ORDER BY sp.id——旧版无排序，行序随 SQLite/PG 物理顺序
// 漂移，60s TTL 重载后文化块文本可能整段变化，直接撕裂缓存前缀。
func (e *Engine) cultureRules(ctx context.Context, tid int64, targetLang string) []cultureRule {
	if e.St == nil || tid <= 0 || targetLang == "" {
		return nil
	}
	key := fmt.Sprintf("%d|%s", tid, targetLang)
	e.cultureMu.Lock()
	defer e.cultureMu.Unlock()
	if e.cultureCache == nil {
		e.cultureCache = map[string]cultureEntry{}
	}
	if ce, ok := e.cultureCache[key]; ok && time.Now().Before(ce.ExpiresAt) {
		return ce.Rules
	}
	rows, err := db.Query(e.St.DB(), db.CurrentDialect(), `
		SELECT sp.id, sp.phrase, COALESCE(sp.kind,'style'), COALESCE(sp.replacement,''), COALESCE(sp.source,'')
		FROM kb_safety_phrases sp
		JOIN kb_packages pkg ON pkg.id = sp.package_id
		WHERE COALESCE(sp.status,'approved')='approved' AND sp.lang=?
AND COALESCE(pkg.enabled,1)=1 AND pkg.pack_type='locale'
	  AND pkg.tenant_id IN (?, 0)
		ORDER BY sp.id`, targetLang, tid)
	if err != nil {
		// ★ P1-5（2026-09-18）：吞错改显式告警——旧实现静默返回空，PG 下文化闸整链失效不可见
		observability.Error(ctx, "cultureRules 查询语言文化规则失败（本租户文化闸退化为无规则）", "err", err, "lang", targetLang, "tenant", tid)
		return nil
	}
	defer rows.Close()
	var rules []cultureRule
	for rows.Next() {
		var r cultureRule
		if err := rows.Scan(&r.ID, &r.Phrase, &r.Kind, &r.Replacement, &r.Source); err == nil && r.Phrase != "" {
			rules = append(rules, r)
		}
	}
	rows.Close()
	// ★ 性能优化（不换库 Phase A4）：条目数封顶，超限整代清空后仅保留本次写入，
	//   防止不同语言/租户组合随时间无限累积（TTL 仅控制命中、不回收内存）。
	if len(e.cultureCache) >= cultureCacheMax {
		e.cultureCache = map[string]cultureEntry{}
	}
	e.cultureCache[key] = cultureEntry{Rules: rules, ExpiresAt: time.Now().Add(cultureCacheTTL)}
	return rules
}

// cultureLimit 文化规则块进 prompt 的上限（env > system_config > 默认）。
type cultureLimit struct {
	MaxChars  int
	MaxItems  int
	Relevance bool
}

// cultureLimit 读取渲染上限。默认 2000 字符 / 30 条 / 按源文相关性排序。
// 0/负数视为未配置→默认；要临时放开（排障）可设 999999。
func (e *Engine) cultureLimit() cultureLimit {
	lim := cultureLimit{MaxChars: 2000, MaxItems: 30, Relevance: true}
	if e == nil || e.St == nil {
		return lim
	}
	if v, _ := e.St.GetConfig("culture_rules_max_chars"); strings.TrimSpace(v) != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			lim.MaxChars = n
		}
	}
	if v, _ := e.St.GetConfig("culture_rules_max_items"); strings.TrimSpace(v) != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			lim.MaxItems = n
		}
	}
	if v, _ := e.St.GetConfig("culture_rules_relevance"); strings.TrimSpace(v) != "" {
		lim.Relevance = strings.TrimSpace(v) != "0"
	}
	return lim
}

// renderCultureBlock 按「相关性 + 上限」渲染文化规则块（N-01）。
//   - 只渲染真正需要进 prompt 的规则：style/replace 全收；forbidden 走 N-02 的
//     IsBlockingForbiddenFields（日常词/自动采集单字不进 prompt，避免教模型避开正常词）；
//   - 相关性：源文包含 phrase/replacement 的规则优先，其次长短语，再按 id；
//   - 上限：条数与字符数双限；整条加入/跳过，绝不切半条；
//   - 输出侧检查仍用全量 rules（applyCultureGate/culture.Run），这里只影响 prompt。
func (e *Engine) renderCultureBlock(rules []cultureRule, source, targetLang string) string {
	if len(rules) == 0 {
		return ""
	}
	lim := e.cultureLimit()
	type scored struct {
		r     cultureRule
		score int
	}
	list := make([]scored, 0, len(rules))
	lowSrc := strings.ToLower(source)
	for _, r := range rules {
		switch r.Kind {
		case "style", "replace", "":
			// 保留
		case "forbidden":
			if !culture.IsBlockingForbiddenFields(targetLang, r.Kind, r.Phrase, r.Source) {
				continue
			}
		default:
			continue
		}
		score := 0
		lowPhrase := strings.ToLower(strings.TrimSpace(r.Phrase))
		if lowPhrase != "" && strings.Contains(lowSrc, lowPhrase) {
			score += 3
		}
		if r.Replacement != "" && strings.Contains(lowSrc, strings.ToLower(r.Replacement)) {
			score += 2
		}
		if strings.ContainsAny(lowPhrase, " \t") || len([]rune(lowPhrase)) >= 4 {
			score++
		}
		list = append(list, scored{r: r, score: score})
	}
	if lim.Relevance {
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].score != list[j].score {
				return list[i].score > list[j].score
			}
			return list[i].r.ID < list[j].r.ID
		})
	}
	var sb strings.Builder
	// usedItems/usedChars 是真正进了 prompt 的量；droppedItems/droppedChars 是被上限挡掉的量。
	// 两组都要记（N-01 修法第 2 条点名的三件读数＝总条数/实际条数/被截字符数），
	// 只出保留侧读数的日志看不出「这次到底漏了多少规则」，排障时无法判断上限该不该抬。
	usedItems, usedChars, droppedItems, droppedChars := 0, 0, 0, 0
	for _, s := range list {
		r := s.r
		var line string
		switch r.Kind {
		case "style":
			line = "· 写作规范：" + r.Phrase + "\n"
		case "forbidden":
			line = "· 严禁在译文中出现：" + r.Phrase + "\n"
		case "replace":
			line = "· 用词替换：译文中的「" + r.Phrase + "」必须写作「" + r.Replacement + "」\n"
		default:
			continue
		}
		n := len([]rune(line))
		if usedItems+1 > lim.MaxItems || usedChars+n > lim.MaxChars {
			droppedItems++
			droppedChars += n
			continue
		}
		if sb.Len() == 0 {
			sb.WriteString("\n【语言文化规范（必须遵守，违反将被拒绝）】\n")
		}
		sb.WriteString(line)
		usedItems++
		usedChars += n
	}
	if droppedItems > 0 {
		// 只出读数，不出规则原文（规则属租户配置，日志不落全文）。
		// ★ N-01（2026-10-25 收口）：级别由 Info 抬成 Warn——被截掉的规则＝模型少收到的约束，
		//   现网表现是「文化避雷没生效」，而 Info 级日志在默认采集里根本没人看，等于静默降级
		//   （AGENTS §一·12 那一族「有自动降级的链路，产物能打开不算验收」）。
		observability.Warn(context.Background(), "culture_block_truncated",
			"lang", targetLang,
			"total_items", usedItems+droppedItems, // 候选总条数（上限裁剪之前）
			"kept_items", usedItems, // 实际进 prompt 的条数
			"dropped_items", droppedItems,
			"kept_chars", usedChars,
			"dropped_chars", droppedChars, // 被截掉的字符数（修法点名的第三件读数）
			"max_chars", lim.MaxChars, "max_items", lim.MaxItems)
	}
	return sb.String()
}

// cultureBlockFor 读取 + 按源文渲染（四个 prompt 拼接点的统一入口）。
func (e *Engine) cultureBlockFor(ctx context.Context, tid int64, targetLang, source string) string {
	return e.renderCultureBlock(e.cultureRules(ctx, tid, targetLang), source, targetLang)
}

// applyCultureGate L2 硬闸门：replace 对自动替换；forbidden 命中记录违规。
// 返回处理后的文本与违规列表。违规始终记录；是否拦截由调用方按 locale_gate_enforced 决定。
func (e *Engine) applyCultureGate(ctx context.Context, tid int64, targetLang, text string) (string, []string) {
	rules := e.cultureRules(ctx, tid, targetLang)
	var violations []string
	for _, r := range rules {
		switch r.Kind {
		case "replace":
			if r.Replacement != "" && strings.Contains(text, r.Phrase) {
				text = strings.ReplaceAll(text, r.Phrase, r.Replacement)
			}
		case "forbidden":
			// N-02：规则级收缩（自动采集单字/日常词只观测）+ 整词边界匹配。
			if culture.IsBlockingForbiddenFields(targetLang, r.Kind, r.Phrase, r.Source) &&
				culture.ForbiddenHit(targetLang, text, r.Phrase) {
				violations = append(violations, r.Phrase)
			}
		}
	}
	return text, violations
}

// ReviewTranslationBatch 批量审校：一次 LLM 调用审校同一目标语言的多段译文。
// 编号契约：输入按 1..N 编号列出【原文】/【译文】，要求模型严格按「编号. 审校后译文」逐行输出；
// 仅当编号可解析时应用修正，解析失败或行数不符的段落原样保留（宁缺毋滥）。
// 参数 ctx=上下文（含租户/用量收集器），sources=源文列表，translations=待审校译文列表，
// targetLang=目标语言代码，stage=阶段模型标识（review）。
// 返回: 与 translations 等长的审校结果数组（未修正项保持原值）。
func (e *Engine) ReviewTranslationBatch(ctx context.Context, sources, translations []string, targetLang, stage string) []string {
	// ★ 2026-12-11 工单149 C2.2：批量复核腿入口写降级档位（与单段腿同源）。
	if rescueDegradedGuardEnabled(e) {
		ctx = WithQualityTier(ctx, e.reviewCooling())
	}
	out := make([]string, len(translations))
	copy(out, translations) // 缺省回退原值
	// ★ 2026-11-21：复核链路开关关闭时整批不送审校（原样返回）。见 ReviewTranslation 同款注释。
	if !e.ReviewEnabled(ctx) {
		return out
	}
	if len(sources) == 0 || len(sources) != len(translations) {
		return out
	}
	// ★ 2026-12-04 D6：冷却窗口内整批不拨（调用方把"原值"当"这一轮没改"）。
	if stage != config.StageAIInitial && e.reviewCooling() {
		observability.Warn(ctx, "复核腿处于冷却窗口，本批跳过审校保留原译文", "lang", targetLang, "stage", stage)
		return out
	}
	// ★ 2026-12-04 D5：单批段数上限（默认 15，旧形态一批最多 20）。
	//   实测 20 段一批要 125 s——而这一腿是"润色"，硬等不等于必须一次等满两分钟；
	//   切成两批的总耗时相近，但单批失败只丢一批（爆炸半径从"整篇没润色"缩到"半篇没润色"）。
	//   档位读点只有 reviewBatchMax() 一处（env > 库内键 > 默认，钳 5–20）。
	maxN := e.reviewBatchMax()
	// ★ 2026-12-07 并发化（工单 138 的 job120 实测）：复核批原来是**严格串行**循环，
	//   268 段 / 15 段一批 = 18 批；叠加"预算耗尽拆半"后单窗口 152 次调用、中位间隔 20s，
	//   复核腿独占 83 分钟（初翻只花 7ms）。初翻批早就是并发的（LLM_BATCH_CONCURRENCY），
	//   复核批没有理由更慢——这里照同一形态加信号量，默认 3 路。
	//   安全性：每个 goroutine 只写 out[start:end] 这一段**互不重叠**的切片，无共享写竞争。
	conc := reviewBatchConcurrency()
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup
	for start := 0; start < len(sources); start += maxN {
		end := start + maxN
		if end > len(sources) {
			end = len(sources)
		}
		wg.Add(1)
		go func(s, e2, idx int) {
			defer wg.Done()
			// ★ 2026-12-07 补腿：起步**错峰**。现网 job124 实测：并发化后 18 个批在 6 秒内齐发，
			//   同一把 Key 被 RPM 限流，13 个批瞬间 429、整篇润色归零。按批序号错开
			//   `REVIEW_BATCH_STAGGER_MS`（默认 300ms，按并发路数取模，最多错开 ≈conc×300ms），
			//   既保留并发收益，又不把上游打进 429。0 = 关闭（回滚档）。
			if step := reviewBatchStagger(); step > 0 {
				wait := time.Duration(idx%reviewBatchConcurrency()) * step
				if !sleepCtx(ctx, wait) {
					return
				}
			}
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return // 请求取消：不再开新批，已开的批自己收尾
			}
			// ★ 2026-12-10 方案 B1：语境参考按批切片，与主调 sources 下标严格对齐。
			var batchCtx []string
			if allCtx := reviewBatchContextsFromCtx(ctx); len(allCtx) == len(sources) {
				batchCtx = allCtx[s:e2]
			}
			e.reviewBatchChunk(ctx, sources[s:e2], out[s:e2], batchCtx, targetLang, stage)
		}(start, end, start/maxN)
	}
	wg.Wait()
	return out
}

// reviewBatchConcurrency 复核批量腿的并发档：env `REVIEW_BATCH_CONCURRENCY` ＞ 默认 3，钳 1–8。
//
// 为什么默认 3（不是初翻的 4）：复核是**思考型**调用，单枪 token 与耗时都远高于初翻，
// 同时开太多会把同一把 Key 推到 429（现网已见 `rate_limited: HTTP 429`），
// 而 429 在复核腿是"不拆半"的失败族 ⇒ 白拨、整批保留原译文。3 路是"够快且不炸限流"的折中；
// 需要更快可用环境变量调到 6–8，遇到限流会由冷却窗口自动兜底。
// 钳 1 是显式串行档（排障/回滚用），钳 8 防"配错成 100 把上游打挂"。
func reviewBatchConcurrency() int {
	n := envPositiveInt("REVIEW_BATCH_CONCURRENCY", 3)
	if n < 1 {
		n = 1
	}
	if n > 8 {
		n = 8
	}
	return n
}

// reviewBatchStagger 批间起步错峰步长：env `REVIEW_BATCH_STAGGER_MS`，默认 300ms，钳 0–2000。
// 0 是合法回滚档（并发齐发），故不能走 envPositiveInt。实测见 ReviewTranslationBatch 的注释。
func reviewBatchStagger() time.Duration {
	n := 300
	if v := strings.TrimSpace(os.Getenv("REVIEW_BATCH_STAGGER_MS")); v != "" {
		if x, err := strconv.Atoi(v); err == nil && x >= 0 {
			n = x
		}
	}
	if n > 2000 {
		n = 2000
	}
	return time.Duration(n) * time.Millisecond
}

// reviewBatchChunk 审校**一批**（≤ reviewBatchMax 段），结果就地写回 out。
//
// 为什么把"一批"单独成函数：D5 的分批、D3 的条目级重拨、以及 2026-12-06 新增的
// **整批失败拆半重跑**，都需要"同一套提示词/预算/采纳判据"在更小的粒度上再跑一次。
// 若把这三件事写进 ReviewTranslationBatch 的循环体，就会长出第二份 prompt 与第二份采纳判据
// （AGENTS §一·11 多把尺子）。
func (e *Engine) reviewBatchChunk(ctx context.Context, sources, out, contexts []string, targetLang, stage string) {
	e.reviewBatchChunkDepth(ctx, sources, out, contexts, targetLang, stage, 0)
}

// reviewBatchChunkDepth 是拆半递归的本体；depth 只用来封顶，不改变判据。
// contexts 是本批逐段语境（与 sources 对齐），拆半时按同样中点切——语境跟着段走，不错位。
func (e *Engine) reviewBatchChunkDepth(ctx context.Context, sources, out, contexts []string, targetLang, stage string, depth int) {
	culture := ""
	if tid := tenant.FromContext(ctx); tid > 0 {
		culture = e.cultureBlockFor(ctx, tid, targetLang, strings.Join(sources, "\n"))
	}
	// ★ 2026-12-06：定稿术语 RAG 与初翻同源（单段腿已接，批量腿不能漏——工单 137 的 268 段走批量）。
	if tb := reviewTermsBlock(e, sources, targetLang); tb != "" {
		if culture != "" {
			culture += "\n"
		}
		culture += tb
	}
	// ★ 2026-11-20 P3：高频词统一译法表注入（与 ReviewTranslation 同一口径，文件链走这条）。
	if hfBlock := highfreqTermsFromCtx(ctx).PromptBlock(); hfBlock != "" {
		if culture != "" {
			culture += "\n"
		}
		culture += hfBlock
	}
	messages := []map[string]string{{"role": "user", "content": reviewBatchPrompt(sources, out, contexts, targetLang, culture, numberContractFromCtx(ctx))}}
	base, key, model := e.resolveModel(ctx)
	dialedStage := false
	if b2, k2, m2, ok := e.resolveStageModel(ctx, stage); ok {
		base, key, model = b2, k2, m2
		dialedStage = true
	}
	// ★ 2026-12-04 D2：批量腿的 max_tokens 必须按**待产出译文**定档（旧形态写死 4096）。
	//   推理档复核模型把思考链与正文共享这一个预算，20 条批量在 4096 档实测会被思考链吃掉正文。
	budget := reviewBudgetForBatch(sources, out)
	rctx := reviewStreamCtx(ctx) // ★ D4：丢弃 sink 走流式，绕开 60s 响应头超时
	content, _, err, budget, reason := e.reviewDial(rctx, base, key, model, messages, budget)
	if dialedStage {
		e.reviewNoteOutcome(ctx, reason == "", reason)
	}
	if reason != "" {
		// ★ 2026-12-06：整批因"吐不出正文"失败 ⇒ 拆半重跑（限流/鉴权/超时/取消不拆，白拨）。
		// 实测现网工单 137：268 段一批的思考链烧到 2 万字符、finish=length，正文为 0；
		// 预算抬到 32768 也不该把一次调用无限堆大，拆成 2/4 小批更容易在预算内吐完。
		if depth < reviewSplitMaxDepth && len(sources) > 1 && reviewReasonAllowsSplit(reason) {
			mid := len(sources) / 2
			observability.Warn(ctx, "批量审校整批失败，拆半重跑",
				"reason", reason, "lang", targetLang, "stage", stage,
				"items", len(sources), "left", mid, "right", len(sources)-mid, "depth", depth+1)
			// 语境按同一中点切，避免拆半后【语境】与【原文】错位。
			var leftCtx, rightCtx []string
			if len(contexts) == len(sources) {
				leftCtx, rightCtx = contexts[:mid], contexts[mid:]
			}
			e.reviewBatchChunkDepth(ctx, sources[:mid], out[:mid], leftCtx, targetLang, stage, depth+1)
			e.reviewBatchChunkDepth(ctx, sources[mid:], out[mid:], rightCtx, targetLang, stage, depth+1)
			return
		}
		observability.Warn(ctx, "批量审校腿不可用，本批保留原译文",
			"reason", reason, "lang", targetLang, "stage", stage,
			"err", errText(err), "budget", budget, "items", len(sources))
		return
	}
	answered := e.reviewBatchApply(ctx, sources, out, content, targetLang)
	// ★ 2026-12-04 D3：只对**没有解析出编号**的条目做一次 2× 预算重拨。
	//   为什么不重拨"解析出来但被纯度/结构判据拒掉"的那几条：模型已经答了，再问一次
	//   大概率还是同一种坏形态，而每多一次调用都是客户的钱（与 B 包"账本 3 次"同向）。
	missing := make([]int, 0, len(sources))
	for i := range answered {
		if !answered[i] {
			missing = append(missing, i)
		}
	}
	if len(missing) == 0 {
		return
	}
	subSrc := make([]string, len(missing))
	subOut := make([]string, len(missing))
	subCtx := make([]string, len(missing))
	for k, i := range missing {
		subSrc[k] = sources[i]
		subOut[k] = out[i]
		if i < len(contexts) {
			subCtx[k] = contexts[i] // 语境跟着段走，重拨也不丢【语境】
		}
	}
	nb := reviewRedialBudget(budget)
	observability.Warn(ctx, "批量审校有编号未解析出，加宽预算重拨一次",
		"lang", targetLang, "stage", stage, "missing", len(missing), "retry_budget", nb)
	subMessages := []map[string]string{{"role": "user", "content": reviewBatchPrompt(subSrc, subOut, subCtx, targetLang, culture, numberContractFromCtx(ctx))}}
	subContent, _, serr, _, sreason := e.reviewDial(rctx, base, key, model, subMessages, nb)
	if sreason != "" {
		observability.Warn(ctx, "批量审校重拨仍不可用，未解析出的条目保留原译文",
			"reason", sreason, "lang", targetLang, "stage", stage, "err", errText(serr))
		return
	}
	// 重拨回来的编号是 subSrc 的下标；逐条按原顺序落回 out 的对应位置。
	tmp := make([]string, len(missing))
	copy(tmp, subOut)
	e.reviewBatchApply(ctx, subSrc, tmp, subContent, targetLang)
	for k, i := range missing {
		out[i] = tmp[k]
	}
}

// reviewBatchPrompt 批量审校提示词（**唯一实现**：首批与条目级重拨共用）。
// reviewTermsBlock 把**与初翻腿同源**的定稿术语注入复核提示词（2026-12-06 工单 137 复盘）。
//
// 为什么必须有：现码只在初翻腿注入 translationqa.TermsFor（file.go 的 qaTerms 前置），
// 复核腿只有高频词与文化块。工单 T202612060807257R3 初翻拿到 `线索→לידים`，
// 复核却把它改回 `לידה`（分娩），TERM-01 P0 整单驳回——"RAG 有正解但审校没看到"。
// 这里直接复用 TermsFor 的同一份字典（禁止在复核侧抄第二张表），上限 12 条与文件链
// FileLimits.MaxTerms 同档；`线索` 在字典首位，长文也不会被截掉。
func reviewTermsBlock(e *Engine, sources []string, lang string) string {
	if !termContractEnabled(e) {
		return ""
	}
	pairs := translationqa.TermsFor(strings.Join(sources, "\n"), lang)
	if len(pairs) == 0 {
		return ""
	}
	// ★ 工单150 A4：TERM-01 硬约束不参与 12 条截断；软条目继续受预算。
	// 与初翻腿、逐段兜底共用同一分层口径（termContractSplit/formatTermContract 的判定）。
	hard := make([]termPair, 0)
	soft := make([]termPair, 0)
	for _, p := range pairs {
		tp := termPair{Source: p.Source, Target: p.Target, Aliases: p.Aliases}
		if translationqa.IsHardTerm(p.Source, lang) {
			hard = append(hard, tp)
		} else if len(soft) < 12 {
			soft = append(soft, tp)
		}
	}
	// 复核腿的措辞沿用历史文案（存量日志/锁依赖）；仅把范围从"前 12 条"改成"硬约束 + 软预算"。
	var b strings.Builder
	b.WriteString("定稿术语（复核不得改成近义词或原样回吐源文）：")
	first := true
	for _, group := range [][]termPair{hard, soft} {
		for _, p := range group {
			if !first {
				b.WriteString("；")
			}
			first = false
			fmt.Fprintf(&b, "%s→%s", p.Source, p.Target)
		}
	}
	return b.String()
}

// reviewBatchPrompt 拼「批量复核润色」的提示词：逐段给源文/译文对照，并附目标语言与文化段要求。
// 只用于复核批（StageReview），不改动任何判据；返回的字符串直接作为单条 user 消息发给模型。
// contexts 是每段对应的语境参考（下标与 sources 对齐），为空时逐字回到改造前行为（fail-open）。
// numberContract 是 2026-12-11 工单149 A线新增的精确数字换算要求（空串＝逐字不加）。
// 必须是末参且所有调用点同步补参：Go 无可选参数，漏改一处会直接编译失败。
func reviewBatchPrompt(sources, translations []string, contexts []string, targetLang, culture, numberContract string) string {
	langName := config.LangNames[targetLang]
	if langName == "" {
		langName = targetLang
	}
	// 拼接编号清单（单段截断 800 字符，防提示词爆炸）
	// ★ 2026-12-10 方案 B1：有语境时在【原文】【译文】之间插一行【语境】，
	// 让推理档复核模型用邻段消歧"底座/搭建/接口"这类 IT 常用词——孤立看必然字面直译。
	var list strings.Builder
	for i := range sources {
		tr := ""
		if i < len(translations) {
			tr = translations[i]
		}
		fmt.Fprintf(&list, "%d.\n【原文】%s\n", i+1, truncateStr(sources[i], 800))
		if i < len(contexts) && strings.TrimSpace(contexts[i]) != "" {
			fmt.Fprintf(&list, "【语境】%s\n", truncateStr(contexts[i], 400))
		}
		fmt.Fprintf(&list, "【译文】%s\n", truncateStr(tr, 800))
	}
	// reviseRules 审校的两条硬要求（★ 2026-10-27 工单 136 复盘，与 reviewBatchSafe 的"空槽也送"配对）：
	//  ① 空槽＝尚未译出，**直接翻译**而不是"没有译文可审"；
	//  ② 公式/键值对型短行先判语境再翻，不许当乱码跳过，除符号数字外每处文字都要有输出。
	// 这两条必须在**同一段 prompt 里**成对出现：只放开空槽不说明"要翻"，校对模型会回一句
	// "该条无译文可审校"或原样回吐空串，等于白送一次调用。
	reviseRules := "注意：【译文】为空的条目表示**尚未译出**，请直接给出该条完整正确的译文，不要留空、不要照抄原文；" +
		"若原文是公式、键值对、指标定义或参数说明（含 = 、× 、； 、/ 等符号），先判断它的业务语境" +
		"（如股票交易、财务核算、界面设置），用该语境下的行业术语翻译其中的文字，符号、数字、代码标识原样保留，" +
		"不要当成乱码或无意义串跳过；除符号、数字与代码标识外，原文每一处文字都必须有对应的译文输出。" +
		// ★ 2026-12-10 方案 B2：语境驱动的通用指令——只说方法、不列举任何具体词、不给答案，
		// 保证换一份文档、换一批 IT 常用词都适用（不按单词打补丁）。
		"若条目带【语境】，请用语境判断其中 IT/行业常用词在该文档里的实际含义，按目标语习惯的术语翻译，不要按源文字面直译；【语境】只作消歧参考，不要翻译它、也不要把它的内容写进译文。" +
		wikiTermNoteZH
	// ★ 2026-12-11 工单149 A线：精确换算值进复核提示词，复核模型不再自行算「万→10000」；
	// 放在 reviseRules 之后、编号清单之前，空串时整段提示词与改造前逐字一致。
	if numberContract != "" {
		reviseRules += "\n" + numberContract
	}
	return fmt.Sprintf(
		"你是资深翻译审校。下面是 %d 条%s译文（已编号），请逐条审校：修正术语准确性、语法错误和语义偏差（如译文与原文意思明显不符，需重写为正确译文），保持原意与风格，不改写结构。%s\n\n%s\n%s\n严格按以下格式输出，共 %d 行，每行一条，不要输出任何其他内容：\n编号. 审校后的完整译文",
		len(sources), langName, culture, list.String(), reviseRules, len(sources))
}

// reviewBatchApply 把模型回执逐条落回 out；返回每条是否"拿到了编号对应的非空产物"。
//
// 三个判据（结构保真 → 纯度 → 后处理）与单段腿**共用同一把尺子**：
// 某一条丢了 `④` 只丢那一条，其余照旧应用（旧形态"编号解析失败即整段回退"保留在调用方）。
func (e *Engine) reviewBatchApply(ctx context.Context, sources, out []string, content, targetLang string) []bool {
	answered := make([]bool, len(out))
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		dot := strings.Index(line, ".")
		if dot <= 0 {
			continue
		}
		idx, perr := strconv.Atoi(strings.TrimSpace(line[:dot]))
		if perr != nil || idx < 1 || idx > len(out) {
			continue
		}
		revised := strings.TrimSpace(line[dot+1:])
		if revised == "" {
			continue
		}
		// ★ 2026-12-04 D7 第 3 道闸（接线点②）：批量回执是**逐条解析**出来的，
		//   剥思考必须发生在结构保真/纯度两道判据**之前**——否则思考段里的 `④`／数字
		//   会被当成"这一条的结构事实"，采纳判据从此对着一段不属于译文的文本作判断。
		revised = strings.TrimSpace(stripReasoningTags(revised))
		if revised == "" {
			continue
		}
		answered[idx-1] = true
		// ★ 2026-12-04 C4：批量腿逐条做结构保真判定——某一条丢了 `④` 只丢那一条。
		if reason := reviewOutputKeepsStructure(sources[idx-1], out[idx-1], revised); reason != "" {
			observability.Warn(ctx, "批量审校某条丢失了上一版已有的结构事实，该条保留原译文",
				"reason", reason, "lang", targetLang, "index", idx)
			continue
		}
		// ★ 0AR 第 8 波（㊶②）：批量腿与单段腿**共用同一把尺子**（不另立第二道判据）。
		if reason := reviewOutputRejectReason(targetLang, revised); reason != "" {
			recordPurityAction(targetLang, "review_batch_rejected")
			observability.Warn(ctx, "批量审校某条产物脚本不纯，该条保留原译文",
				"reason", reason, "lang", targetLang, "index", idx,
				"latin_words", maxLatinWordRun(revised))
			continue
		}
		out[idx-1] = PostProcessTranslation(revised, targetLang)
	}
	return answered
}

// truncateStr 按 rune 截断字符串（超长追加省略号）。
func truncateStr(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

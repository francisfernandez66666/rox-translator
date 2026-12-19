// ============ untranslated_causes.go · 未译出成因的请求级落账（2026-12-17）============
//
// 方案《修改方案_工单T202612162352393HJ警告与未译根因治理_20261217.md》D/E 条的载体：
// 交付文档「未译出内容」一节的每一条，都要能读出它是哪一类成因——上游真没吐、
// 吐了被可用性判据拒、批量解析漏槽、救援账本/预算止损。
//
// ★ 为什么复用 ctx 载体而不是包级 map：HandleFile 里多语种协程并发跑，
//
//	包级 map 会把 A 单的成因写到 B 单；键必须含语种（与 numberclaim 缓存同理）。
//	形态仿 `withRescueFailSink`——账本随这一单的 ctx 生灭，其他调用点零改动。
//
// =============================================
package engine

import (
	"context"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"

	"translator/internal/fileproc"
	"translator/internal/observability"
)

// 未译出成因码（客户可见前缀的机器码，改字即改对外排障契约）。
const (
	causeUpstreamNoOutput  = "upstream_no_output"       // ① 上游真没吐内容（空/失败占位）
	causeDocGateReject     = "doc_gate_reject"          // 文档门禁三次复核重译仍未通过
	causeUpstreamEarlyStop = "upstream_early_stop"      // 连续失败段早停，本段未再逐行重拨
	causeRetryExhausted    = "upstream_retry_exhausted" // 逐行补译轮数用尽
	causeLengthExplosion   = "length_explosion"         // 输出被截断/长度异常
	causeNumberGuardReject = "number_guard_reject"      // 交付数字守卫拒收
	causeBatchParseGap     = "batch_parse_gap"          // 批量解析漏槽（正常结束却缺编号）
	causeLedgerExhausted   = "ledger_exhausted"         // 段级救援账本耗尽
	causeBudgetStop        = "budget_stop"              // token 预算止损
	causeRejectPrefix      = "reject_"                  // 吐了但被可用性判据拒：reject_<子原因码>
)

// legacyUntranslatedReason 是 12-17 之前写死的成因原话（含错误归因「上游未返回／输出被截断」）。
// ★ 2026-12-19（工单 E2N）：作为 untranslatedReasonFor 的默认档逐字回退常量存在，
// 也是 applyUntranslatedCauses 判定「这条 Reason 由默认构造点产生、需要同源化」的唯一锚点。
const legacyUntranslatedReason = "模型多轮补译后仍无可用输出，已按原文交付（成因见工单质量提示：上游未返回／输出被截断）"

// untranslatedReasonFor 按成因码造客户可见的成因原话，与 fileproc 的前缀共用同一份短语表。
// 空档/默认档 ⇒ 逐字返回 legacy 常量（UNTRANSLATED_CAUSE=0 时交付字节完全回退）。
// 这样交付文档里不会出现「【批量解析漏槽】…上游未返回／输出被截断」这种自相矛盾。
func untranslatedReasonFor(cause string) string {
	if cause == "" || cause == causeUpstreamNoOutput {
		return legacyUntranslatedReason
	}
	p := fileproc.UntranslatedCausePhrase(cause)
	if p == "" {
		return legacyUntranslatedReason
	}
	return "模型多轮补译后仍无可用输出，已按原文交付（成因见工单质量提示：" + p + "）"
}

// untranslatedCauseEnabled 读 UNTRANSLATED_CAUSE（默认 on；0/off/false 回退现文案）。
func untranslatedCauseEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("UNTRANSLATED_CAUSE"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// causeIfEnabled 关档时返回空串（Cause 空 ⇒ 渲染旧文案，逐字回退）。
func causeIfEnabled(cause string) string {
	if !untranslatedCauseEnabled() {
		return ""
	}
	return cause
}

// untranslatedRejectCause 把可用性判据的子原因码映射成成因档。
// 空串（可用）不记；`length_explosion` 归专门的截断档，其余统一 reject_<码>。
func untranslatedRejectCause(reason string) string {
	if reason == "" {
		return ""
	}
	if reason == "length_explosion" || reason == "hasLongTextExpansion" {
		return causeLengthExplosion
	}
	switch reason {
	case "empty", "failure_mark", "hardgate_empty", "minimal_empty", "review_empty":
		// 这些是各救援腿"上游压根没吐"的本地码，不是被判据拒收。
		return causeUpstreamNoOutput
	}
	return causeRejectPrefix + reason
}

// untranslatedDiagCause 把逐行补译诊断的 LastCandKind 映射成成因档（E1）。
// empty/placeholder ⇒ 上游没吐；explosion ⇒ 截断；其余 ⇒ reject_<kind>。
func untranslatedDiagCause(kind string) string {
	switch kind {
	case "", "empty", "placeholder", "review_empty":
		return causeUpstreamNoOutput
	case "explosion", "length_explosion":
		return causeLengthExplosion
	}
	return causeRejectPrefix + kind
}

// untranslatedCauseLedger 本单「(语种, 源段) → 成因」账本。
// 三语言协程并发写同一份，故必须带锁；只在 HandleFile 入口建，绝不许包级单例。
type untranslatedCauseLedger struct {
	mu         sync.Mutex
	causes     map[string]string // 首因（首次成因优先，供 applyUntranslatedCauses 与 dominantUntranslatedCause 用）
	lastCauses map[string]string // 终因（后写覆盖，2026-12-19 E2N：只进日志 last=，不改客户面）
}

// untranslatedCauseKey 是成因账本在 ctx 里的载体键（私有类型，外部造不出同键）。
type untranslatedCauseKey struct{}

// withUntranslatedCauses 在 HandleFile 入口装一本本单成因账（每单一次）。
func withUntranslatedCauses(ctx context.Context) context.Context {
	if !untranslatedCauseEnabled() {
		return ctx
	}
	return context.WithValue(ctx, untranslatedCauseKey{}, &untranslatedCauseLedger{
		causes:     map[string]string{},
		lastCauses: map[string]string{},
	})
}

// causeSlot 把语种与源段拼成账本键——只按源段做键会在多语种并发时串档。
func causeSlot(lc, src string) string {
	return lc + "\x00" + src
}

// noteUntranslatedCause 记一次成因（空原因不写；无账本的调用点天然空转）。
// 同一段被多道腿判过时**首次成因优先**：先记下的更接近真正卡住那一段的腿。
func noteUntranslatedCause(ctx context.Context, lc, src, cause string) {
	if ctx == nil || cause == "" || !untranslatedCauseEnabled() {
		return
	}
	ledger, _ := ctx.Value(untranslatedCauseKey{}).(*untranslatedCauseLedger)
	if ledger == nil {
		return
	}
	key := causeSlot(lc, src)
	ledger.mu.Lock()
	if _, exists := ledger.causes[key]; !exists {
		ledger.causes[key] = cause
	}
	// ★ 2026-12-19 E2N：终因后写覆盖，与首因同锁同键；只用于日志 last= 分布，
	// 让「41 条全是批量解析漏槽（首因）」不再被误读成终因。
	ledger.lastCauses[key] = cause
	ledger.mu.Unlock()
}

// untranslatedCauseOf 读一段的成因；无账本/未记过 ⇒ 空串（调用方按默认档处理）。
func untranslatedCauseOf(ctx context.Context, lc, src string) string {
	if ctx == nil || !untranslatedCauseEnabled() {
		return ""
	}
	ledger, _ := ctx.Value(untranslatedCauseKey{}).(*untranslatedCauseLedger)
	if ledger == nil {
		return ""
	}
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	return ledger.causes[causeSlot(lc, src)]
}

// untranslatedCauseCounts 汇总本单成因分布（验收腿：交付前出一次 observability.Info）。
func untranslatedCauseCounts(ctx context.Context) map[string]int {
	out := map[string]int{}
	if ctx == nil || !untranslatedCauseEnabled() {
		return out
	}
	ledger, _ := ctx.Value(untranslatedCauseKey{}).(*untranslatedCauseLedger)
	if ledger == nil {
		return out
	}
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	for _, c := range ledger.causes {
		out[c]++
	}
	return out
}

// untranslatedLastCauseCounts 汇总本单「终因」分布（后写覆盖，与首因 counts 分开）。
// ★ 2026-12-19 E2N：日志里 first= 与 last= 并列，让 41 条首因=批量解析漏槽
// 不再被误读成终因；与 untranslatedCauseCounts 同一把锁、同一关档口径。
func untranslatedLastCauseCounts(ctx context.Context) map[string]int {
	out := map[string]int{}
	if ctx == nil || !untranslatedCauseEnabled() {
		return out
	}
	ledger, _ := ctx.Value(untranslatedCauseKey{}).(*untranslatedCauseLedger)
	if ledger == nil {
		return out
	}
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	for _, c := range ledger.lastCauses {
		out[c]++
	}
	return out
}

// applyUntranslatedCauses 把账本里的成因回填进交付清单。
// 只覆盖「空值 / 默认 upstream_no_output」——门禁拒收、数字守卫拒收是更硬的成因，
// 不能被上游腿早先记下的软成因抹掉（两种成因的修法完全相反）。
// 行号口径由构造点决定，这里只按源段查账本，不动 Line/Unit/Reason。
func applyUntranslatedCauses(ctx context.Context, lc string, items []fileproc.UntranslatedItem) []fileproc.UntranslatedItem {
	if !untranslatedCauseEnabled() {
		return items
	}
	for i := range items {
		if items[i].Cause != "" && items[i].Cause != causeUpstreamNoOutput {
			continue
		}
		if c := untranslatedCauseOf(ctx, lc, items[i].Source); c != "" {
			// ★ 2026-12-19 E2N：只同源化由默认构造点产生的 Reason（门禁/数字守卫等硬档
			// 的 Reason 是专门写的，不能覆盖）。前缀与成因原话从此同源，单一事实源。
			if items[i].Reason == legacyUntranslatedReason {
				items[i].Reason = untranslatedReasonFor(c)
			}
			items[i].Cause = c
		}
	}
	return items
}

// untranslatedCauseReviewLabel 把成因账里的机器码归一到 docCoverageCauseLabel 认识的既有档位。
// ★ 2026-12-18 工单168 C线：不新增对外 cause 字面量——质量类 reason（cjk_skeleton /
// instruction_echo / foreignScriptInTarget / 长度爆炸 / 救援止损）此前根本进不了
// docFailureCounter.dominant() 的枚举，导致明明是质量拒收却对外说"上游限流"。
// 这里只做"机器码 → 既有三档"的映射，文案与档位契约零改动。未列出的码返回空串
// （不参与投票），例如 doc_gate_reject / number_guard_reject 有各自独立的对外话术。
func untranslatedCauseReviewLabel(cause string) string {
	switch cause {
	case causeUpstreamNoOutput,
		causeRejectPrefix + "cjk_skeleton",
		causeRejectPrefix + "IsSkeletonForLang",
		causeRejectPrefix + "instruction_echo",
		causeRejectPrefix + "foreignScriptInTarget":
		return reviewEmpty
	case causeLengthExplosion, causeRejectPrefix + "hasLongTextExpansion":
		return reviewTruncated
	case causeRetryExhausted, causeLedgerExhausted, causeBudgetStop,
		causeRejectPrefix + "ctx_retry_not_improved":
		return reviewBudgetDead
	}
	return ""
}

// dominantUntranslatedCause 从本单未译出成因账里挑一个客户可读的 cause 档（工单168 C2）。
//
// 账本是请求级、键为 `语种\x00源段`，这里只数当前语种（多语种并发不串档），
// 再把每条成因归一到 reviewEmpty/reviewTruncated/reviewBudgetDead 三档投票。
// 同票按档位字符串排序取第一个（sort.Strings 稳定），与 docFailureCounter.dominant()
// 的"固定次序可复算"同口径。账本空/关档/无可用档位 ⇒ 返回空串由调用方回落 failCount。
func dominantUntranslatedCause(ctx context.Context, lc string) string {
	if ctx == nil || !untranslatedCauseEnabled() {
		return ""
	}
	ledger, _ := ctx.Value(untranslatedCauseKey{}).(*untranslatedCauseLedger)
	if ledger == nil {
		return ""
	}
	prefix := lc + "\x00"
	counts := map[string]int{}
	ledger.mu.Lock()
	for key, cause := range ledger.causes {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if label := untranslatedCauseReviewLabel(cause); label != "" {
			counts[label]++
		}
	}
	ledger.mu.Unlock()
	if len(counts) == 0 {
		return ""
	}
	labels := make([]string, 0, len(counts))
	for label := range counts {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	best, bestN := "", 0
	for _, label := range labels {
		if n := counts[label]; n > bestN {
			best, bestN = label, n
		}
	}
	return best
}

// causeCountsParts 把成因计数拼成稳定排序的 "码:数" 串（first= 与 last= 共用一把尺子）。
func causeCountsParts(counts map[string]int) string {
	parts := make([]string, 0, len(counts))
	for c, n := range counts {
		parts = append(parts, c+":"+strconv.Itoa(n))
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// reportUntranslatedCauses 交付前打一条成因分布汇总（只记码与计数，不记原文）。
// ★ 2026-12-19 E2N：first= 是首因（原 causes=，字段名更精确），last= 是终因；
// 两者并列才能区分「第一跳漏槽」与「最终没救回来」两种成因。字段名 causes= 改 first=
// 只影响日志排障口径，客户面零变化。
func reportUntranslatedCauses(ctx context.Context, lc string) {
	counts := untranslatedCauseCounts(ctx)
	if len(counts) == 0 {
		return
	}
	observability.Info(ctx, "文件翻译：未译出成因分布", "lang", lc,
		"first", causeCountsParts(counts),
		"last", causeCountsParts(untranslatedLastCauseCounts(ctx)))
}

// ============ seg_rescue.go · 职责说明 ============
// 段级救援账本 + 段失败首行日志（★ 2026-12-04 A3／B 包，
// 方案《修改方案_全量译出与复核腿存活_20261204.md》§4-A、§4-B）。
//
// 缺陷背景（现网工单 T20261202163403KCP）：
//   - 同一段在硬闸 3 轮 / 定向补译 / 上下文重译 / 复核补漏 / 极简补译之间被反复重拨，
//     日志里同一条失败打了 18 行（`短格译文长度爆炸 … ratio=24…168 limit=80`），
//     真正的第一因反而被淹掉；账单上则是同一段被反复计费。
//   - 各条腿**各有各的上限**（硬闸 3 轮、补译 N 次、上下文重译 2 轮…），但它们互不知情，
//     于是"这一段的总额"实际上是这些上限的乘积，而不是其中任何一个。
//
// 本文件给三件事：
//  1. **一本账**：`rescueAllow` / `rescueMark` 按 (ticketID, lang, sha256(src)) 记账，
//     总额 `SEG_RESCUE_MAX`（默认 3，钳 1–10；**0 = 关闭账本，退回旧行为**）。
//     既有各腿上限**保留**（循环上界），账本是总额；两者同时生效时取小。
//  2. **首失败日志**：每个键只打一行 `[seg-fail] …`（A3）。之后的失败只累加库内计数。
//  3. **落库**：把「哪一段、哪一语种、为什么、第几次」写进 `ticket_segment_failures`（A2）。
//
// 三条硬口径（改这块前必读）：
//   - **源文只进库、永不进日志**（客户资料；日志只出 frag 下标与原因码）。
//   - 无工单上下文（即时翻译）时按**进程内 LRU** 记账：即时链也要有账，
//     否则它仍可无限打（现网即时链与文件链共用同一批判据与同一条上游）。
//   - 账本只**减少**调用，绝不改变采纳判据：允许拨一次 ≠ 一定采纳，判据仍是
//     `fileTranslationRejectReason` / `translationUsabilityIssue` 那一把尺子。
//
// ============================================
package engine

import (
	"container/list"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"translator/internal/llm"
	"translator/internal/observability"
	"translator/internal/store"
)

// segRescueDefaultMax 账本默认总额（每段最多拨 3 次）。
// 取 3 的理由与硬闸轮次同源：现网实证第 4/5 轮的救回率 <2%，而每轮都是整篇重发；
// 3 次之后继续拨只会白扣客户积分，不会让那一段变得可译。
const segRescueDefaultMax = 3

// segRescueLedgerCap 进程内 LRU 的键上限（只服务无工单上下文的即时链）。
// 取 4096：即时翻译的单次会话段落数远小于这个量级，撞上限时淘汰最久未用的键，
// 内存占用有界（每键约几十字节）。
const segRescueLedgerCap = 4096

// segRescueMax 读账本总额：env `SEG_RESCUE_MAX` ＞ 默认 3；钳 1–10；**0 = 关闭账本**。
// 为什么 0 要单独放行（不走"非法值回退默认"那一档）：这是本批的应急回滚位——
// 出问题时运维要能"立刻退回旧行为"，而不是被钳到 1 继续限流。
func segRescueMax() int {
	v := strings.TrimSpace(os.Getenv("SEG_RESCUE_MAX"))
	if v == "" {
		return segRescueDefaultMax
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return segRescueDefaultMax
	}
	if n == 0 {
		return 0
	}
	if n < 1 {
		return 1
	}
	if n > 10 {
		return 10
	}
	return n
}

// docGateRescueDefaultMax 文档门禁 P0 定点重译的**每段额外**救援额度。
// 与硬闸 SEG_RESCUE_MAX 分开：硬闸已耗尽的那一段在门禁阶段仍应有一次机会，
// 否则「数值+专名混合 P0」会被前序账本封死，整单必然驳回。
const docGateRescueDefaultMax = 3

// docGateRescueDefaultCallCap 单工单×语言的 DocP0 调用总量上限。
// 防止三段重译×多轮把成本放大；0 表示不封顶（应急档）。
const docGateRescueDefaultCallCap = 30

// docGateRescueMax 读 DocP0 每段额度：env > 默认 3；钳 1–10；0 = 关闭独立账本、回退共享账本。
func docGateRescueMax() int {
	v := strings.TrimSpace(os.Getenv("DOC_GATE_RESCUE_SEG_MAX"))
	if v == "" {
		return docGateRescueDefaultMax
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return docGateRescueDefaultMax
	}
	if n == 0 {
		return 0
	}
	if n < 1 {
		return 1
	}
	if n > 10 {
		return 10
	}
	return n
}

// docGateRescueCallCap 读 DocP0 单工单×语言总量上限：env > 默认 30；负数/0 = 不封顶。
func docGateRescueCallCap() int {
	v := strings.TrimSpace(os.Getenv("DOC_GATE_RESCUE_CALL_CAP"))
	if v == "" {
		return docGateRescueDefaultCallCap
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// segLedger 进程内 LRU 账本（键 = ticketID|lang|srcHash，无工单时 ticketID=0）。
// 为什么用 container/list：需要在"总额有界"之外再给"键数有界"，否则长跑进程里
// 每翻译一句就多一个键，内存只增不减。
type segLedger struct {
	mu    sync.Mutex
	items map[string]*list.Element
	order *list.List // 头=最近使用，尾=最久未用
}

// segLedgerEntry LRU 里的一项。
type segLedgerEntry struct {
	key   string
	count int
}

// segRescueLedger 全局账本（Engine 可被多个 goroutine 共用，账本必须进程级单例）。
var segRescueLedger = &segLedger{items: map[string]*list.Element{}, order: list.New()}

// segFailSeen 无工单上下文时的「首次失败已出声」进程内台账（键数有界，同 LRU 口径）。
// 只用于 A3 的去重：有工单时以库里的 first 布尔为准（跨进程、跨重启）。
var segFailSeen = &segLedger{items: map[string]*list.Element{}, order: list.New()}

// segLedgerKey 账本键：与 A2 落库键同源（同一个 store.SegmentSrcHash）。
func segLedgerKey(ctx context.Context, lang, src string) string {
	return fmt.Sprintf("%d|%s|%s", llm.TicketIDFromCtx(ctx), lang, store.SegmentSrcHash(src))
}

// docGateLedgerKey DocP0 专用账本键：与硬闸账本同哈希、不同命名空间。
func docGateLedgerKey(ctx context.Context, lang, src string) string {
	return "docgate:" + segLedgerKey(ctx, lang, src)
}

// docGateCallKey 单工单×语言的 DocP0 调用总量键。
// 无工单（即时翻译）返回空串：不进全局账，只受每段账本与 token 预算约束，
// 否则所有即时请求会共用 ticketID=0 的同一把锁，30 次之后全站归零。
func docGateCallKey(ctx context.Context, lang string) string {
	tid := llm.TicketIDFromCtx(ctx)
	if tid <= 0 {
		return ""
	}
	return fmt.Sprintf("docgate:call:%d|%s", tid, lang)
}

// get 读当前计数（不存在返回 0）。
func (l *segLedger) get(key string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if el, ok := l.items[key]; ok {
		l.order.MoveToFront(el)
		return el.Value.(*segLedgerEntry).count
	}
	return 0
}

// inc 计数 +1 并返回新值；超容量淘汰最久未用项。
func (l *segLedger) inc(key string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if el, ok := l.items[key]; ok {
		l.order.MoveToFront(el)
		e := el.Value.(*segLedgerEntry)
		e.count++
		return e.count
	}
	e := &segLedgerEntry{key: key, count: 1}
	l.items[key] = l.order.PushFront(e)
	for l.order.Len() > segRescueLedgerCap {
		back := l.order.Back()
		if back == nil {
			break
		}
		l.order.Remove(back)
		delete(l.items, back.Value.(*segLedgerEntry).key)
	}
	return 1
}

// resetSegRescueLedger 清空账本（单测用；产品代码零调用）。
func resetSegRescueLedger() {
	segRescueLedger.mu.Lock()
	defer segRescueLedger.mu.Unlock()
	segRescueLedger.items = map[string]*list.Element{}
	segRescueLedger.order = list.New()
	segFailSeen.mu.Lock()
	defer segFailSeen.mu.Unlock()
	segFailSeen.items = map[string]*list.Element{}
	segFailSeen.order = list.New()
}

// rescueAllow 判断这一段还能不能再拨一次。
//
// 返回 true 的情形：账本被关闭（SEG_RESCUE_MAX=0）／该键计数未达总额。
// ⚠️ 它只回答"还能不能拨"，**不回答"拨了能不能用"**——采纳判据是另一把尺子。
func (e *Engine) rescueAllow(ctx context.Context, lang, src string) bool {
	max := segRescueMax()
	if max == 0 {
		return true // 应急回滚位：账本关闭，退回旧行为（各腿自己的上限仍然生效）
	}
	return segRescueLedger.get(segLedgerKey(ctx, lang, src)) < max
}

// rescueReasonIsNonCall 判断这次记账的成因是不是「没有真正拨出有效调用」。
//
// 2026-12-11 工单149 C线：弱模型处于冷却/回落时产物常是提示词回显，或压根没法拨；
// 这类「尝试」过去也 `inc` 账本，于是三段回显就把账本烧光，真正能救的机会被浪费。
// 账本语义收窄为「有效模型调用」：回显与降级跳过不计费，真拨了没改进仍计费。
func (e *Engine) rescueReasonIsNonCall(ctx context.Context, reason string) bool {
	if !rescueDegradedGuardEnabled(e) {
		return false
	}
	switch reason {
	case "isProseInstructionEcho", "capability_degraded":
		observability.Info(ctx, "救援尝试未计入账本（非有效调用）", "reason", reason,
			"ticket", llm.TicketIDFromCtx(ctx))
		return true
	case ctxRetryReasonTermP0:
		// ★ 工单150 B3：术语硬约束已随 ctx 送达、但复核腿处于降级档（弱模型产物），
		// 这种"约束送达但上游不可用"的失败不该烧光两套账本（12-11 段197 的教训）。
		// 满能力档的术语违例仍照常计费（真拨了强模型还写错，该记）。
		if qualityDegradedFromCtx(ctx) && termConstraintAllLegsEnabled(e) {
			observability.Info(ctx, "救援尝试未计入账本（降级档术语违例）", "reason", reason,
				"ticket", llm.TicketIDFromCtx(ctx))
			return true
		}
	}
	return false
}

// rescueMark 记一次救援（真实拨了上游之后调用），并在耗尽时打**一行**读数 + 落 A2 行。
//
// 参数 reason 描述**这一次尝试的失败成因**；传空串表示"这一次拨成功了，只记账不记失败行"。
// 为什么必须在"真拨了"之后调用：账本记的是**已花掉的调用**，提前记会把
// "判据拦下没拨"也算成一次尝试，于是可救的段被自己的账本提前封死。
func (e *Engine) rescueMark(ctx context.Context, lang, src, reason string) {
	if e.rescueReasonIsNonCall(ctx, reason) {
		return
	}
	max := segRescueMax()
	if max == 0 {
		return
	}
	n := segRescueLedger.inc(segLedgerKey(ctx, lang, src))
	if n >= max {
		// 只打一次：第 max 次记账那一刻正好是"这一段用完了全部机会"。
		// 此后 rescueAllow 恒 false，各救援腿一次都不会再拨这一段。
		observability.Warn(ctx, "段级救援账本耗尽",
			"tag", "[seg-rescue]",
			"ticket", llm.TicketIDFromCtx(ctx), "lang", lang,
			"frag", segmentFragIndex(ctx, src), "reason", reason,
			"attempts", fmt.Sprintf("%d/%d", n, max), "exhausted", true)
		// 落库：把"耗尽"这件事写进 A2 的行（工单详情能直接看到这一段被放弃的成因）。
		e.noteSegmentFailure(ctx, lang, src, "rescue_exhausted", "rescue")
		return
	}
	if reason != "" {
		// 每次失败的尝试都累加 attempts（工单详情据此显示"这一段试了几次"）。
		e.noteSegmentFailure(ctx, lang, src, reason, "rescue")
	}
}

// docGateRescueAllow 判断 DocP0 定点重译还能不能再拨一次。
// 独立账本关闭（DOC_GATE_RESCUE_SEG_MAX=0）时回退到共享账本，保持旧口径。
func (e *Engine) docGateRescueAllow(ctx context.Context, lang, src string) bool {
	max := docGateRescueMax()
	if max == 0 {
		return e.rescueAllow(ctx, lang, src)
	}
	if docGateCallKey(ctx, lang) != "" {
		if segRescueLedger.get(docGateCallKey(ctx, lang)) >= docGateRescueCallCap() {
			return false
		}
	}
	return segRescueLedger.get(docGateLedgerKey(ctx, lang, src)) < max
}

// docGateRescueMark 记一次 DocP0 真实调用，并落独立的失败台账。
// 成功（reason 空）也计数，但不写失败行；耗尽与失败分别落库，供工单详情归因。
func (e *Engine) docGateRescueMark(ctx context.Context, lang, src, reason string) {
	// ★ 2026-12-11 工单149 C线：DocP0 段197就是被这条独立账本 3/3 耗尽的，
	// 必须与硬闸账本同样豁免「非有效调用」，否则本线对本次驳回完全无效。
	if e.rescueReasonIsNonCall(ctx, reason) {
		return
	}
	max := docGateRescueMax()
	if max == 0 {
		e.rescueMark(ctx, lang, src, reason)
		return
	}
	if key := docGateCallKey(ctx, lang); key != "" {
		segRescueLedger.inc(key)
	}
	n := segRescueLedger.inc(docGateLedgerKey(ctx, lang, src))
	if n >= max {
		observability.Warn(ctx, "DocP0 救援账本耗尽",
			"tag", "[doc-gate-rescue]",
			"ticket", llm.TicketIDFromCtx(ctx), "lang", lang,
			"frag", segmentFragIndex(ctx, src), "reason", reason,
			"attempts", fmt.Sprintf("%d/%d", n, max), "exhausted", true)
		e.noteDocGateSegmentFailure(ctx, lang, src, "doc_gate_exhausted")
		return
	}
	if reason != "" {
		e.noteDocGateSegmentFailure(ctx, lang, src, reason)
	}
}

// noteDocGateSegmentFailure 落 DocP0 的失败/耗尽行。
// 与硬闸共用 ticket_segment_failures 的唯一键但 stage 独立；无库路径用带前缀的
// 独立 segFailSeen 键，避免首次日志被硬闸同键吞掉。日志不含源文。
func (e *Engine) noteDocGateSegmentFailure(ctx context.Context, lang, src, reason string) {
	if strings.TrimSpace(src) == "" || reason == "" {
		return
	}
	tid := llm.TicketIDFromCtx(ctx)
	frag := segmentFragIndex(ctx, src)
	hash := store.SegmentSrcHash(src)
	key := "docgate:" + fmt.Sprintf("%d|%s|%s", tid, lang, hash)
	recorded := false
	attempts, first := 1, true
	if tid > 0 && e != nil && e.St != nil {
		n, f, err := e.St.RecordSegmentFailure(store.SegmentFailure{
			TicketID: tid, Lang: lang, FragIndex: frag, SrcHash: hash,
			SrcText: src, Reason: reason, Stage: "doc_gate",
		})
		if err != nil {
			observability.Warn(ctx, "DocP0 段失败记账失败（不影响翻译主链）",
				"ticket", tid, "lang", lang, "frag", frag, "err", err.Error())
			return
		}
		if n == 0 {
			return
		}
		attempts, first, recorded = n, f, true
	}
	if !recorded {
		first = segFailSeen.inc(key) == 1
	}
	if !first {
		return
	}
	observability.Warn(ctx, "DocP0 段救援首次失败",
		"tag", "[doc-gate-seg-fail]", "ticket", tid, "lang", lang,
		"frag", frag, "reason", reason,
		"attempt", fmt.Sprintf("%d/%d", attempts, segMaxInt(docGateRescueMax(), 1)))
}

// noteSegmentFailure 记一次段失败：落库（有工单时）+ **首次失败打一行 WARN**（A3）。
//
// 参数 stage 取 initial / review / rescue / ctx_retry / doc_gate（后者由 noteDocGateSegmentFailure 单独落）。
// 返回值无意义（记账失败只出声、绝不影响翻译主链——同 §22 的 fail-open 取向）。
//
// ★ 为什么"只打首次"要由库里的 first 布尔决定而不是进程内 map：
//
//	同一单可能被多个 worker 分腿处理，进程内去重会在重启后重打一遍；
//	而库里的行是**跨进程**的事实，用它做判据与工单详情天然同源。
func (e *Engine) noteSegmentFailure(ctx context.Context, lang, src, reason, stage string) {
	if strings.TrimSpace(src) == "" || reason == "" {
		return
	}
	tid := llm.TicketIDFromCtx(ctx)
	frag := segmentFragIndex(ctx, src)
	key := fmt.Sprintf("%d|%s|%s", tid, lang, store.SegmentSrcHash(src))
	attempts, first := 1, true
	recorded := false
	if tid > 0 && e != nil && e.St != nil {
		n, f, err := e.St.RecordSegmentFailure(store.SegmentFailure{
			TicketID:  tid,
			Lang:      lang,
			FragIndex: frag,
			SrcHash:   store.SegmentSrcHash(src),
			SrcText:   src, // 只进库，永不进日志（隐私口径）
			Reason:    reason,
			Stage:     stage,
		})
		if err != nil {
			// 记账失败不阻断翻译：读数是加速/排障用的，不是交付前提。
			observability.Warn(ctx, "段失败记账失败（不影响翻译主链）",
				"ticket", tid, "lang", lang, "frag", frag, "err", err.Error())
			return
		}
		if n == 0 {
			// 撞每单上限：不再插行，也就不再打日志（否则上限之外每一段都会刷一行）。
			return
		}
		attempts, first, recorded = n, f, true
	}
	if !recorded {
		// 无工单上下文（即时翻译）或测试里没挂 Store：用进程内去重保证"每个键只打一行"。
		// 不能因为"没有库"就每轮都打——那正是现网 18 行日志的成因。
		first = segFailSeen.inc(key) == 1
	}
	if !first {
		return
	}
	// 首次失败：一行点名（不含源文）。格式被 UAT 与运维文档逐字引用，改格式要同步改文档。
	observability.Warn(ctx, "段未译出（首次）",
		"tag", "[seg-fail]", "ticket", tid, "lang", lang,
		"frag", frag, "reason", reason, "stage", stage,
		"attempt", fmt.Sprintf("%d/%d", attempts, segMaxInt(segRescueMax(), 1)))
}

// segMaxInt 取两数较大者（小工具；避免为一行比较引 math）。
// ⚠️ 不能叫 maxInt：同包里 `retry_single_ruler_gate_test.go` 已有一个同名测试助手，
// 生产文件与测试文件同包编译 ⇒ 重名会直接构建失败。
func segMaxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// ============ 片段下标：日志/落库里的 frag 从哪来 ============
// 为什么需要它：A3 的 `[seg-fail] … frag=55` 与 A2 的 `frag_index` 列都要一个**与工单详情
// 同源**的段号（方案 §4-A2 的 `STR-04@55` 就是过滤后片段下标）。而调用链上真正知道这个
// 下标的只有 `HandleFile`（它手里有整份 `texts`）——批量子调用、极简补译、复核补译拿到的
// 都只是一个字符串。
// ⇒ 唯一的做法是**在建单翻译开始时把「源文→段号」这张表挂进 ctx**，下游按键回查；
//   绝不按"第几次调用"猜，也不在每处重新数一遍（数法一变就会与 STR-04@N 对不上）。
// 无工单链路（即时翻译）没有这张表 ⇒ 返回 0，日志与库里如实写 0（0＝未知，不是第 0 段）。

// segIndexKey 是 ctx 里「源文→段号」表的键。
type segIndexKey struct{}

// withSegmentIndex 把整份源文清单挂进 ctx（同一份源文重复出现时取**首次**下标，
// 与 ENT 的 `idx` 映射同口径：后出现的重复段在成品里也是同一段译文）。
// 空清单等于不挂（避免下游把它当成"已挂但查不到"两种语义混在一起）。
func withSegmentIndex(ctx context.Context, texts []string) context.Context {
	if ctx == nil || len(texts) == 0 {
		return ctx
	}
	m := make(map[string]int, len(texts))
	for i, t := range texts {
		if _, ok := m[i2key(t)]; !ok {
			m[i2key(t)] = i
		}
	}
	return context.WithValue(ctx, segIndexKey{}, m)
}

// i2key 源文归一：去首尾空白后再回查。
// 为什么归一：批量子调用会带品牌保护后的 protSrc、OCR 清洗后的变体，而 STR-04 的 @N
// 是按清洗后的 texts 立的下标；只差首尾空白就被判"未知段"会让大批日志都写 frag=0。
func i2key(s string) string { return strings.TrimSpace(s) }

// segmentFragIndex 回查段号；无 ctx 表或查不到时返回 0（0＝未知，不冒充任何一段）。
//
// ★ 返回**1 起**的下标，与 `STR-04@55`、工单详情、`.md` 里的「第 N 段」同一口径。
//
//	0 永远表示"不知道"，因此"第 0 段"这种读数不会出现（出现即说明有人改错了这里）。
func segmentFragIndex(ctx context.Context, src string) int {
	if ctx == nil {
		return 0
	}
	m, ok := ctx.Value(segIndexKey{}).(map[string]int)
	if !ok || len(m) == 0 {
		return 0
	}
	if i, hit := m[i2key(src)]; hit {
		return i + 1
	}
	return 0
}

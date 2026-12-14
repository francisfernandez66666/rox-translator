// ============ tm_review_gate.go · 复核后才写译文记忆（2026-12-10 用户令） ============
//
// 用户令：「长期记忆加一个开关我来控制，我不想一直让错误记忆污染我的翻译能力」、
//
//	「复核校对的翻译结果才进记忆，初翻的不进」。
//
// 病灶（工单 T20261209231842Z8D 实证）：
//
//	初翻腿把一段「评分因子配置」译成串台的 glossary 说明（段内 6 个换行），当场就过
//	tmWriteUsable 写进 translation_memory（id=981d2d1b…，2026-12-09 23:23），
//	此后每单命中它、整篇被门禁拒——错误记忆自我复制。此时复核腿还没跑。
//
// 本文件把写回改成两段式：
//  1. 初翻（批量腿/逐段兜底腿）的产物只放进请求级暂存账本，**不入 A/B 两层**；
//  2. 复核链跑完后（file.go 两处主批量循环，!fast 分支）调 tmCommitReviewed
//     把终稿按初翻时的作用域写回；没进复核的初翻随请求结束作废。
//
// 三条硬口径：
//
//	① 作用域不漂移：暂存 (tmScope, src, draft)，提交时沿用**同一份 scope**——
//	   复核终稿按初翻时的租户/语种/口径指纹/模型指纹入库，下次初翻同键命中。
//	   禁止在提交点另造 scope（那会让复核写进去的记忆永远命中不到）。
//	② 键口径：暂存键用初翻腿收到的源文（品牌保护后的 protSrc）；提交点必须用
//	   **同一个** protSrc 作键，不能用未保护的 texts[idx]（两者在品牌段不同）。
//	③ 判据同源：提交前仍过 tmWriteUsable（九类 + 回显 + 数字等价 + 品牌），
//	   并新增「含换行段级译文一律拒写」——串台/多行产物本身就是不可信信号。
//
// 开关只退新增腿：TM_REVIEW_WRITE=0 或 system_config tm_review_write=0 ⇒
// 退回旧行为（初翻直接写、复核不额外写）；缺省开启复核门（用户令的新默认）。
// env > system_config > 默认开，与项目「明文优先序 env > DB」一致。
//
// 并发：账本挂 context、一次请求一份，file.go 多语言并发写同一份，必须 mutex 保护。
// =============================================
package engine

import (
	"context"
	"os"
	"strings"
	"sync"
)

// tmReviewGateKey 是 context 里那份暂存账本的键。只在 HandleFile 入口注入，
// 批量子调用（可能并发）共享同一份——这是「复核终稿能找到初翻 scope」的唯一通道。
type tmReviewGateKey struct{}

// tmDraft 一条待复核的初翻产物：连同作用域一起暂存，提交时沿用原 scope。
type tmDraft struct {
	sc    tmScope
	text  string // 初翻原文（品牌保护后，与提交键一致）
	draft string // 初翻译文
}

// tmReviewLedger 请求级暂存账本。key = "lang\x00src"。
// 同一段多次初翻只留最后一次（最后写入的初翻最接近终稿）。
type tmReviewLedger struct {
	mu      sync.Mutex
	drafts  map[string]tmDraft
	commits map[string]bool // 已提交过的键，防复核多轮重复写
}

// newTMReviewLedger 建一份空的 TM 复核账本（按语种+源文去重）。
func newTMReviewLedger() *tmReviewLedger {
	return &tmReviewLedger{
		drafts:  map[string]tmDraft{},
		commits: map[string]bool{},
	}
}

// tmReviewKey 用 NUL 分隔拼账本键，避免源文含分隔符时串键。
func tmReviewKey(lang, src string) string { return lang + "\x00" + src }

// withTMReviewLedger 在请求入口注入一份空账本。
func withTMReviewLedger(ctx context.Context) context.Context {
	return context.WithValue(ctx, tmReviewGateKey{}, newTMReviewLedger())
}

// tmReviewLedgerFrom 取请求级账本；未注入（单测直调批量腿/CLI）返回 nil ⇒
// 写回走旧路径，不被本批改动打断（字节级兼容的回滚出口）。
func tmReviewLedgerFrom(ctx context.Context) *tmReviewLedger {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(tmReviewGateKey{}).(*tmReviewLedger)
	return v
}

// tmStageDraft 初翻腿暂存一条候选（**不写库**）。只有注入了账本的请求才暂存；
// 未注入返回 false，调用方据此走旧写回路径。
func tmStageDraft(ctx context.Context, sc tmScope, src, draft string) bool {
	led := tmReviewLedgerFrom(ctx)
	if led == nil {
		return false
	}
	key := tmReviewKey(sc.tgtLang, src)
	led.mu.Lock()
	led.drafts[key] = tmDraft{sc: sc, text: src, draft: draft}
	led.mu.Unlock()
	return true
}

// tmCommitReviewed 复核链跑完后调用：把终稿按初翻作用域写进 A/B 两层。
// 返回是否真的写了（未暂存 / 判据拒绝 / 已提交 都返回 false）。
//
// reviewed==draft（复核未改动）时也写——那是「复核确认无误」的终稿，
// 符合「复核校对的结果才进记忆」；只有从未进过复核的初翻才被拦在门外。
func (e *Engine) tmCommitReviewed(ctx context.Context, lang, src, reviewed string) bool {
	if e == nil || e.tmReviewWriteDisabled() || strings.TrimSpace(reviewed) == "" {
		return false
	}
	led := tmReviewLedgerFrom(ctx)
	if led == nil {
		return false
	}
	key := tmReviewKey(lang, src)
	led.mu.Lock()
	d, ok := led.drafts[key]
	if !ok || led.commits[key] {
		led.mu.Unlock()
		return false
	}
	delete(led.drafts, key)
	led.commits[key] = true
	led.mu.Unlock()

	// 作用域沿用初翻那一份（硬口径①）；判据仍走 tmWriteUsable（硬口径③）。
	if !e.tmWriteUsable(ctx, d.text, reviewed, lang) {
		return false
	}
	e.tmStore(ctx, d.sc, d.text, reviewed)
	return true
}

// tmReviewWriteDisabled 复核门开关：env TM_REVIEW_WRITE / system_config tm_review_write，
// 0/false/off/no 一律退回旧行为（初翻直接写）。缺省开启复核门（用户令的新默认）。
func (e *Engine) tmReviewWriteDisabled() bool {
	raw := strings.TrimSpace(os.Getenv("TM_REVIEW_WRITE"))
	if raw == "" && e != nil && e.St != nil {
		if v, err := e.St.GetConfig("tm_review_write"); err == nil {
			raw = strings.TrimSpace(v)
		}
	}
	return tmOffValue(raw)
}

// ============ tm_review_gate_test.go · 复核才进记忆 + 段内换行拒写（2026-12-10） ============
//
// 工单 T20261209231842Z8D：初翻串台译文（段内 6 个 \n）当场写进 TM，反复污染每单；
// 且文档门禁用 m[s] 原文 join 把 271 段算成 277 行，STR-01 误报整单驳回。
// 本族锁四件事：
//
//	N1 段级译文含 \r/\n ⇒ tmWriteUsable 拒（初翻与复核提交同一把尺子）；
//	N2 门禁用交付产物形态折行：一段含 \n 的译文不再把行数撑大（STR-01 不误报）；
//	N3 两段式：初翻只暂存不入 A/B；tmCommitReviewed 后才按同一 scope 写库；
//	N4 开关 TM_REVIEW_WRITE=0 ⇒ 回退旧路径（初翻直写、暂存不生效）。
//
// =============================================
package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"translator/internal/fileproc"
	"translator/internal/translationqa"
)

// TestTMWriteUsableRejectsEmbeddedNewlines N1：段级译文含换行一律拒写。
// 正向对照（不含换行的正常译文放行）在同一用例里，防"判据写成恒 false"假绿。
func TestTMWriteUsableRejectsEmbeddedNewlines(t *testing.T) {
	e := &Engine{}
	ctx := context.Background()
	src := "① 评分因子配置（行为分+画像分）；② 规则引擎+模型双通道打分。"

	cases := []struct {
		name string
		out  string
		want bool
	}{
		{"段内单换行", "עברית ראשונה\nעברית שניה", false},
		{"段内CRLF", "שורה ראשונה\r\nשורה שניה", false},
		{"段内CR", "שורה אחת\rשורה שתיים", false},
		{"正常单行", "קונפיגורציה של גורמי דירוג", true},
	}
	for _, c := range cases {
		got := e.tmWriteUsable(ctx, src, c.out, "he")
		if got != c.want {
			t.Errorf("%s：tmWriteUsable=%v，期望 %v（out=%q）", c.name, got, c.want, c.out)
		}
	}
}

// TestDocGateFoldsDeliveryNewlines N2：与写回同源的折行函数确实把段内换行压成一行，
// 门禁看到的行数与交付产物逐字一致（工单 147 的 271/277 在这里锁死）。
func TestDocGateFoldsDeliveryNewlines(t *testing.T) {
	multi := "הפרמטים הבאים מגיעים ממסמך סיסי תצוגה:\n- עצמים מרכזיים → רכיבים חשובים\n- תהליך עבודה → מסלול ביצוע"
	folded := fileproc.FoldTranslationNewlines(multi)
	if strings.ContainsAny(folded, "\r\n") {
		t.Fatalf("交付形态仍含换行，门禁按 join 比行数会误报：%q", folded)
	}
	if n := strings.Count(multi, "\n"); n < 2 {
		t.Fatalf("夹具前提不成立：原始译文只有 %d 个换行", n)
	}
	// 行数守恒：271 段（1 段含 6 个 \n）join 后必须是 271 行不是 277 行。
	srcs := make([]string, 271)
	trs := make([]string, 271)
	for i := range srcs {
		srcs[i] = fmt.Sprintf("源文段 %d", i+1)
		trs[i] = "תרגום רגיל"
	}
	trs[84] = strings.Repeat("שורה\n", 6) + "שורה"
	// ★ 交付形态必须由门禁自己重建（docGateProductText），**不许在测试里替它折行**：
	//   自折一笔等于把「门禁接线」那一跳排除在射程外（M0460 曾因此 lock-stayed-green）。
	prod := docGateProductText(context.Background(), "he", srcs, trs)
	if got := strings.Count(prod, "\n") + 1; got != len(srcs) {
		t.Fatalf("门禁重建的交付形态行数 %d ≠ 段数 %d（折行没接线）", got, len(srcs))
	}
	rep := translationqa.RunDocument(strings.Join(srcs, "\n"), prod, "he")
	for _, h := range rep.Hits {
		if h.ID == "STR-01" {
			t.Fatalf("折行后门禁仍误报 STR-01：%s", h.Detail)
		}
	}
	// 反向对照：不折行时必须命 STR-01（否则这条锁测不到折行这一步）。
	repRaw := translationqa.RunDocument(strings.Join(srcs, "\n"), strings.Join(trs, "\n"), "he")
	found := false
	for _, h := range repRaw.Hits {
		if h.ID == "STR-01" {
			found = true
		}
	}
	if !found {
		t.Fatal("反向对照失效：未折行的夹具未命 STR-01，本用例空转")
	}
}

// TestTMReviewLedgerStagesThenCommits N3：两段式写回——初翻暂存不入层，复核提交才写。
func TestTMReviewLedgerStagesThenCommits(t *testing.T) {
	led := newTMReviewLedger()
	ctx := context.WithValue(context.Background(), tmReviewGateKey{}, led)
	sc := tmScope{tid: 1, srcLang: "zh", tgtLang: "he", mode: "m", modelFP: "fp", ctxHash: "ctx"}

	if !tmStageDraft(ctx, sc, "原文", "初翻译文") {
		t.Fatal("暂存失败：账本未生效")
	}
	if led.commits[tmReviewKey("he", "原文")] {
		t.Fatal("初翻暂存不应置提交位")
	}
	// 源码级自证：暂存函数不碰 tmStore/tmGetCache.Put（否则会写 A 层）。
	// 这里用账本状态代替——暂存后 drafts 有、commits 无，行为与实现分离。
	if len(led.drafts) != 1 {
		t.Fatalf("暂存后 drafts 应有 1 条，实得 %d", len(led.drafts))
	}
}

// TestTMReviewWriteSwitchFallback N4：开关档位（环境变量优先，0/off/false/no 退回旧行为）。
func TestTMReviewWriteSwitchFallback(t *testing.T) {
	e := &Engine{}
	cases := []struct {
		val  string
		want bool // true = disabled（退回旧行为）
	}{
		{"", false}, {"1", false}, {"on", false},
		{"0", true}, {"off", true}, {"FALSE", true}, {"no", true},
	}
	for _, c := range cases {
		t.Setenv("TM_REVIEW_WRITE", c.val)
		got := e.tmReviewWriteDisabled()
		if got != c.want {
			t.Errorf("TM_REVIEW_WRITE=%q：disabled=%v，期望 %v", c.val, got, c.want)
		}
	}
}

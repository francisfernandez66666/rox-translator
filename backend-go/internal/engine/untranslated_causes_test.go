// ============ untranslated_causes_test.go · 未译出成因落账的机械锁（2026-12-17）============
// 钉住 E 条：请求级 ctx 载体（键含语种、并发安全）、开关回退、拒因映射、
// 以及"门禁拒收不能被上游软成因覆盖"的合并规则。
// ============================================
package engine

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"

	"translator/internal/fileproc"
)

// TestUntranslatedCauseLedger 账本按 (语种, 源段) 分键；首次成因优先；无账本空转。
func TestUntranslatedCauseLedger(t *testing.T) {
	ctx := withUntranslatedCauses(context.Background())
	noteUntranslatedCause(ctx, "en", "同一段", causeBatchParseGap)
	noteUntranslatedCause(ctx, "he", "同一段", causeLedgerExhausted)
	if got := untranslatedCauseOf(ctx, "en", "同一段"); got != causeBatchParseGap {
		t.Errorf("en 档串了：%q", got)
	}
	if got := untranslatedCauseOf(ctx, "he", "同一段"); got != causeLedgerExhausted {
		t.Errorf("he 档串了：%q", got)
	}
	// 后到的软成因不许覆盖先记下的真因。
	noteUntranslatedCause(ctx, "en", "同一段", causeUpstreamNoOutput)
	if got := untranslatedCauseOf(ctx, "en", "同一段"); got != causeBatchParseGap {
		t.Errorf("首次成因应优先：%q", got)
	}
	// 没有账本的调用链（即时翻译/单测夹具）天然空转。
	if got := untranslatedCauseOf(context.Background(), "en", "同一段"); got != "" {
		t.Errorf("无账本应读空，实得 %q", got)
	}
	counts := untranslatedCauseCounts(ctx)
	if counts[causeBatchParseGap] != 1 || counts[causeLedgerExhausted] != 1 {
		t.Errorf("成因分布不对：%v", counts)
	}
}

// TestUntranslatedCauseLedgerConcurrent 多语种协程并发写同一份账本（真实 HandleFile 形态）。
func TestUntranslatedCauseLedgerConcurrent(t *testing.T) {
	ctx := withUntranslatedCauses(context.Background())
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			lc := "en"
			if i%2 == 1 {
				lc = "he"
			}
			noteUntranslatedCause(ctx, lc, "段", causeBudgetStop)
		}(i)
	}
	wg.Wait()
	if got := untranslatedCauseOf(ctx, "en", "段"); got != causeBudgetStop {
		t.Errorf("并发写丢档：%q", got)
	}
	if got := untranslatedCauseOf(ctx, "he", "段"); got != causeBudgetStop {
		t.Errorf("并发写丢档：%q", got)
	}
}

// TestUntranslatedCauseDisabledRollback UNTRANSLATED_CAUSE=0 ⇒ 构造点不填 Cause、渲染旧文案。
func TestUntranslatedCauseDisabledRollback(t *testing.T) {
	t.Setenv("UNTRANSLATED_CAUSE", "0")
	ctx := withUntranslatedCauses(context.Background())
	noteUntranslatedCause(ctx, "en", "段", causeBatchParseGap)
	if got := untranslatedCauseOf(ctx, "en", "段"); got != "" {
		t.Errorf("关档不得记账：%q", got)
	}
	if got := causeIfEnabled(causeBatchParseGap); got != "" {
		t.Errorf("关档构造点 Cause 必须空，实得 %q", got)
	}
}

// TestApplyUntranslatedCausesKeepsHardCause 回填只碰软档；门禁/数字守卫的硬档不许被抹。
func TestApplyUntranslatedCausesKeepsHardCause(t *testing.T) {
	ctx := withUntranslatedCauses(context.Background())
	noteUntranslatedCause(ctx, "en", "软档段", causeBatchParseGap)
	noteUntranslatedCause(ctx, "en", "硬档段", causeUpstreamNoOutput)
	items := []fileproc.UntranslatedItem{
		{Source: "软档段", Cause: causeUpstreamNoOutput},
		{Source: "硬档段", Cause: causeDocGateReject},
		{Source: "无账本段", Cause: causeUpstreamNoOutput},
	}
	out := applyUntranslatedCauses(ctx, "en", items)
	if out[0].Cause != causeBatchParseGap {
		t.Errorf("软档应被本单账本覆盖：%q", out[0].Cause)
	}
	if out[1].Cause != causeDocGateReject {
		t.Errorf("门禁硬档不得被覆盖：%q", out[1].Cause)
	}
	if out[2].Cause != causeUpstreamNoOutput {
		t.Errorf("无账本段保持默认档：%q", out[2].Cause)
	}
}

// TestUntranslatedCauseWiringAnchors 源码锚点：E2 硬闸拒因与 E3 批量漏槽必须真的接在
// 那份判据旁边（只改函数、不改调用点＝昨天批次反复踩的"改函数没接线"）。
func TestUntranslatedCauseWiringAnchors(t *testing.T) {
	// 硬闸那处落账必须与 noteRefusal/rejectReason 相邻；只按调用行做锚会被
	// 定向补译那一处同名同参的调用蒙混过去（两处都要有，但锁先钉硬闸这个写入点）。
	hardGateAnchor := "noteRefusal(lc, m, batch[i]) // ★ M1：硬闸这一轮仍是回绝 ⇒ 记账\n" +
		"\t\t\t\t\t\t\treject = e.fileTranslationRejectReason(ctx, m, batch[i], lc)\n" +
		"\t\t\t\t\t\t\t// ★ 2026-12-17 E2：吐了但被可用性判据拒 ⇒ 落子原因码（判据本体只有一份）。\n" +
		"\t\t\t\t\t\t\tnoteUntranslatedCause(ctx, lc, m, untranslatedRejectCause(reject))"
	cases := []struct {
		file, anchor, msg string
	}{
		{"file.go", hardGateAnchor,
			"硬闸拒因落账锚点丢失：吐了却被判据拒的段又会被写成上游未返回"},
		{"engine.go", "noteUntranslatedCause(ctx, targetLang, texts[idx[i]], causeBatchParseGap)",
			"批量解析漏槽标记锚点丢失：漏编号的段无法与上游断区分"},
	}
	for _, c := range cases {
		b, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatalf("读 %s 失败：%v", c.file, err)
		}
		if !strings.Contains(string(b), c.anchor) {
			t.Fatal(c.msg)
		}
	}
}

// TestUntranslatedCauseMappings E1/E2 的映射表：诊断读数与可用性子原因码都落到可见档。
func TestUntranslatedCauseMappings(t *testing.T) {
	cases := []struct {
		kind string
		want string
	}{
		{"empty", causeUpstreamNoOutput},
		{"placeholder", causeUpstreamNoOutput},
		{"review_empty", causeUpstreamNoOutput},
		{"explosion", causeLengthExplosion},
		{"length_explosion", causeLengthExplosion},
		{"skeleton", "reject_skeleton"},
		{"echo", "reject_echo"},
		{"unusable", "reject_unusable"},
	}
	for _, c := range cases {
		if got := untranslatedDiagCause(c.kind); got != c.want {
			t.Errorf("诊断档 %q ⇒ %q，期望 %q", c.kind, got, c.want)
		}
	}
	rejects := []struct {
		reason string
		want   string
	}{
		{"", ""},
		{"empty", causeUpstreamNoOutput},
		{"failure_mark", causeUpstreamNoOutput},
		{"hardgate_empty", causeUpstreamNoOutput},
		{"minimal_empty", causeUpstreamNoOutput},
		{"review_empty", causeUpstreamNoOutput},
		{"length_explosion", causeLengthExplosion},
		{"hasLongTextExpansion", causeLengthExplosion},
		{"IsSkeletonForLang", "reject_IsSkeletonForLang"},
		{usabilityForeignScriptInTarget, "reject_" + usabilityForeignScriptInTarget},
	}
	for _, c := range rejects {
		if got := untranslatedRejectCause(c.reason); got != c.want {
			t.Errorf("拒收码 %q ⇒ %q，期望 %q", c.reason, got, c.want)
		}
	}
}

package engine

import (
	"context"
	"strings"
	"testing"

	"translator/internal/llm"
	"translator/internal/translationqa"
)

// TestDocGateRescueUsesOwnLedger 钉死 DocP0 独立账本：共享账本耗尽不得封死门禁救援。
func TestDocGateRescueUsesOwnLedger(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "1")
	t.Setenv("DOC_GATE_RESCUE_SEG_MAX", "2")
	ctx := llm.WithTicketID(context.Background(), 901)
	const src = "共享账本已耗尽的一段"

	e := &Engine{}
	e.rescueMark(ctx, "he", src, "init")
	if e.rescueAllow(ctx, "he", src) {
		t.Fatal("前置条件失效：共享账本应已耗尽")
	}
	if !e.docGateRescueAllow(ctx, "he", src) {
		t.Fatal("DocP0 救援不得复用硬闸账本")
	}
	e.docGateRescueMark(ctx, "he", src, "doc_gate_not_improved")
	if !e.docGateRescueAllow(ctx, "he", src) {
		t.Fatal("DocP0 救援不得复用硬闸账本")
	}
	e.docGateRescueMark(ctx, "he", src, "")
	if e.docGateRescueAllow(ctx, "he", src) {
		t.Fatal("独立账本用尽后必须拒绝继续拨")
	}
}

// TestDocGateRescueBudgetBounded 额度上限与失败台账：2 次上限，第 3 次不拨。
func TestDocGateRescueBudgetBounded(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "10")
	t.Setenv("DOC_GATE_RESCUE_SEG_MAX", "2")
	const src = "额度受限段"
	const old = "תרגום ישן"
	fake := &ctxRetryFake{replies: map[string]string{src: old}}
	eng := newCtxRetryEngine(t, fake)
	eng.St = newTestStore(t)
	ctx := llm.WithTicketID(context.Background(), 902)
	targets := []ctxRetryTarget{{text: src, old: old, reason: ctxRetryReasonDocP0, docGate: true}}
	for i := 0; i < 3; i++ {
		_ = eng.retranslateWithContextTargets(ctx, "he", []string{src}, "", 3, targets)
	}
	if n := len(fake.snapshotUsers()); n != 2 {
		t.Fatalf("DocP0 每段只准拨 2 次，实拨 %d 次", n)
	}
	rows, err := eng.St.ListSegmentFailures(902)
	if err != nil {
		t.Fatalf("读失败台账失败: %v", err)
	}
	found := false
	for _, row := range rows {
		if row.Stage == "doc_gate" && strings.Contains(row.Reason, "doc_gate") {
			found = true
			if row.Attempts < 1 {
				t.Fatalf("失败次数应累加，实得 %d", row.Attempts)
			}
		}
	}
	if !found {
		t.Fatal("DocP0 失败必须落 stage=doc_gate 的台账行")
	}
}

// TestDocGateRescueCallCapGlobal 单工单×语言总量上限：5 段 capped 到 2 次真实调用。
func TestDocGateRescueCallCapGlobal(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "10")
	t.Setenv("DOC_GATE_RESCUE_SEG_MAX", "3")
	t.Setenv("DOC_GATE_RESCUE_CALL_CAP", "2")
	fake := &ctxRetryFake{}
	eng := newCtxRetryEngine(t, fake)
	ctx := llm.WithTicketID(context.Background(), 903)
	var texts []string
	var targets []ctxRetryTarget
	for i := 0; i < 5; i++ {
		src := "段" + string(rune('A'+i))
		texts = append(texts, src)
		targets = append(targets, ctxRetryTarget{text: src, old: "ישן " + src, reason: ctxRetryReasonDocP0, docGate: true})
	}
	_ = eng.retranslateWithContextTargets(ctx, "he", texts, "", 5, targets)
	if n := len(fake.snapshotUsers()); n != 2 {
		t.Fatalf("DocP0 调用总量超闸，实拨 %d 次（应 2）", n)
	}
}

// TestDocGateCallCapSkipsInstant 无工单上下文（即时翻译）不受全局总量闸约束。
func TestDocGateCallCapSkipsInstant(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "10")
	t.Setenv("DOC_GATE_RESCUE_SEG_MAX", "3")
	t.Setenv("DOC_GATE_RESCUE_CALL_CAP", "1")
	fake := &ctxRetryFake{}
	eng := newCtxRetryEngine(t, fake)
	var texts []string
	var targets []ctxRetryTarget
	for i := 0; i < 3; i++ {
		src := "即时段" + string(rune('A'+i))
		texts = append(texts, src)
		targets = append(targets, ctxRetryTarget{text: src, old: "ישן " + src, reason: ctxRetryReasonDocP0, docGate: true})
	}
	_ = eng.retranslateWithContextTargets(context.Background(), "he", texts, "", 3, targets)
	if n := len(fake.snapshotUsers()); n != 3 {
		t.Fatalf("即时翻译不得被全局 cap 串味，实拨 %d 次（应 3）", n)
	}
}

// TestDocGateRescueBudgetKillSwitch 独立账本 0 值回退共享账本；phase 开关决定归属。
func TestDocGateRescueBudgetKillSwitch(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "1")
	t.Setenv("DOC_GATE_RESCUE_SEG_MAX", "2")
	const src = "phase 判别段"
	const old = "תרגום ישן"
	const good = "תרגום חדש"
	fake := &ctxRetryFake{replies: map[string]string{src: good}}
	eng := newCtxRetryEngine(t, fake)
	ctx := llm.WithTicketID(context.Background(), 904)
	e := &Engine{}
	e.rescueMark(ctx, "he", src, "init") // 共享账本已耗尽
	targets := []ctxRetryTarget{{text: src, old: old, reason: ctxRetryReasonDocP0, docGate: true}}
	got := eng.retranslateWithContextTargets(ctx, "he", []string{src}, "", 1, targets)
	if _, ok := got[src]; !ok {
		t.Fatal("DocP0 目标未切独立账本")
	}

	resetSegRescueLedger()
	t.Setenv("DOC_GATE_RESCUE_SEG_MAX", "0")
	fake2 := &ctxRetryFake{replies: map[string]string{src: old}}
	eng2 := newCtxRetryEngine(t, fake2)
	e2 := &Engine{}
	e2.rescueMark(ctx, "he", src, "init")
	got2 := eng2.retranslateWithContextTargets(ctx, "he", []string{src}, "", 1, targets)
	if len(got2) != 0 {
		t.Fatal("SEG_MAX=0 时应回退共享账本，耗尽后不得再拨")
	}
}

// TestDocGateRescueBudgetClamp 环境变量钳位四档。
func TestDocGateRescueBudgetClamp(t *testing.T) {
	for _, tc := range []struct {
		env  string
		want int
	}{{"", 3}, {"bad", 3}, {"-1", 1}, {"99", 10}, {"0", 0}} {
		t.Setenv("DOC_GATE_RESCUE_SEG_MAX", tc.env)
		if got := docGateRescueMax(); got != tc.want {
			t.Fatalf("SEG_MAX=%q 应为 %d，实得 %d", tc.env, tc.want, got)
		}
	}
	for _, tc := range []struct {
		env  string
		want int
	}{{"", 30}, {"bad", 0}, {"-1", 0}, {"0", 0}, {"7", 7}} {
		t.Setenv("DOC_GATE_RESCUE_CALL_CAP", tc.env)
		if got := docGateRescueCallCap(); got != tc.want {
			t.Fatalf("CALL_CAP=%q 应为 %d，实得 %d", tc.env, tc.want, got)
		}
	}
}

// TestDocGateMixedP0NeverFallsBack 数值+专名混合 P0 不得降级按原文保留。
func TestDocGateMixedP0NeverFallsBack(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "10")
	t.Setenv("DOC_GATE_RESCUE_SEG_MAX", "1")
	src := []string{"面向欧美单市场企业，年费 300 万+，成本约 1/2。"}
	tr := []string{"年费 400000，成本约 1/2。"}
	rep := translationqa.RunDocument(strings.Join(src, "\n"), strings.Join(tr, "\n"), "he")
	targets := docGateRescueTargets(rep, src, tr, nil, "he", translationqa.BaselinePolicy())
	if len(targets) != 1 {
		t.Fatalf("混合 P0 行应进候选，实得 %d 条", len(targets))
	}
	if targets[0].allowFallback {
		t.Fatal("数字类 P0 必须一票否决按原文兜底")
	}
	if !targets[0].docGate || !hasAnyP0(targets[0].p0IDs, "FID-01", "SRC-02a") {
		t.Fatalf("混合行必须带 docGate 标记与数值 P0 ID，实得 %+v", targets[0])
	}
}

// TestNumericP0StillVetoesFallback 纯数值 P0 的否决语义与混合行一致。
func TestNumericP0StillVetoesFallback(t *testing.T) {
	src := []string{"年费 300 万+"}
	tr := []string{"年费 300"}
	rep := translationqa.RunDocument(strings.Join(src, "\n"), strings.Join(tr, "\n"), "he")
	targets := docGateRescueTargets(rep, src, tr, nil, "he", translationqa.BaselinePolicy())
	if len(targets) != 1 || targets[0].allowFallback {
		t.Fatalf("数值类 P0 必须只重译不兜底，实得 %+v", targets)
	}
}

// TestDocGateSegmentLogUsesOwnDenominator DocP0 失败行用独立 stage 与独立额度。
func TestDocGateSegmentLogUsesOwnDenominator(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("DOC_GATE_RESCUE_SEG_MAX", "2")
	ctx := llm.WithTicketID(context.Background(), 905)
	eng := &Engine{St: newTestStore(t)}
	const src = "独立分母段"
	eng.docGateRescueMark(ctx, "he", src, "doc_gate_not_improved")
	eng.docGateRescueMark(ctx, "he", src, "doc_gate_exhausted")
	rows, err := eng.St.ListSegmentFailures(905)
	if err != nil {
		t.Fatalf("读失败台账失败: %v", err)
	}
	for _, row := range rows {
		if row.Stage == "doc_gate" && row.Attempts == 2 {
			return
		}
	}
	t.Fatal("DocP0 失败台账应独立落 stage=doc_gate，attempts=2")
}

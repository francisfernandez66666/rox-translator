package engine

import (
	"context"
	"strings"
	"testing"

	"translator/internal/config"
	"translator/internal/llm"
)

// TestDocGateRescueNumberHintsInjected DocP0 数值段必须带本段换算值；无数段提示词不变。
func TestDocGateRescueNumberHintsInjected(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "10")
	t.Setenv("DOC_GATE_RESCUE_SEG_MAX", "3")
	const src = "年费 300 万+"
	const old = "דמי מנוי 300 ומעלה"
	const good = "דמי מנוי 3,000,000+"
	fake := &ctxRetryFake{replies: map[string]string{src: good}}
	eng := newCtxRetryEngine(t, fake)
	ctx := llm.WithTicketID(context.Background(), 911)
	targets := []ctxRetryTarget{{text: src, old: old, reason: ctxRetryReasonDocP0, docGate: true, p0IDs: []string{"FID-01"}}}
	got := eng.retranslateWithContextTargets(ctx, "he", []string{src}, "", 1, targets)
	if v := got[src]; !strings.Contains(v, "3,000,000") {
		t.Fatalf("带换算的候选应被采纳，实得 %v", got)
	}
	users := fake.snapshotUsers()
	if len(users) == 0 || !strings.Contains(strings.Join(users, "\n"), `"300 万" = 3000000`) {
		t.Fatal("DocP0 数值段未注入换算值")
	}

	// 反向：无数字的 DocP0 段不得带换算句。
	const plain = "普通段落"
	fake2 := &ctxRetryFake{replies: map[string]string{plain: "פסקה רגילה"}}
	eng2 := newCtxRetryEngine(t, fake2)
	_ = eng2.retranslateWithContextTargets(ctx, "he", []string{plain}, "", 1,
		[]ctxRetryTarget{{text: plain, old: "ישן", reason: ctxRetryReasonDocP0, docGate: true, p0IDs: []string{"FID-05"}}})
	if u := strings.Join(fake2.snapshotUsers(), "\n"); strings.Contains(u, "exact converted values") {
		t.Fatalf("无数字段不该带换算句：%q", u)
	}
}

// TestDocGateRescueTermHintsInjected DocP0 专名段必须带对照表里的合法写法。
func TestDocGateRescueTermHintsInjected(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "10")
	t.Setenv("DOC_GATE_RESCUE_SEG_MAX", "3")
	const src = "面向欧美单市场企业"
	const old = "שוק יחיד"
	const good = "חברות באירופה וארה״ב"
	fake := &ctxRetryFake{replies: map[string]string{src: good}}
	eng := newCtxRetryEngine(t, fake)
	ctx := llm.WithTicketID(context.Background(), 912)
	targets := []ctxRetryTarget{{text: src, old: old, reason: ctxRetryReasonDocP0, docGate: true, p0IDs: []string{"FID-05"}}}
	_ = eng.retranslateWithContextTargets(ctx, "he", []string{src}, "", 1, targets)
	if u := strings.Join(fake.snapshotUsers(), "\n"); !strings.Contains(u, "欧美 →") || !strings.Contains(u, "אירופה וארה״ב") {
		t.Fatal("DocP0 专名对照未注入提示词")
	}
}

// TestDocGateRescueMixedP0HintHasBoth 混合数值+专名段两条硬要求同场。
// ★ 2026-12-16：静态写法补丁（1/2 → חצי）已撤除，提示词不再硬塞写法等价对，
// 改写等价由认领层回执（NumberContract）按证据生成；本锁改为断言补丁不回流。
func TestDocGateRescueMixedP0HintHasBoth(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "10")
	t.Setenv("DOC_GATE_RESCUE_SEG_MAX", "3")
	const src = "面向欧美单市场企业，年费 300 万+，成本约 1/2。"
	const old = "עלות 400000"
	const good = "חברות באירופה וארה״ב, דמי מנוי 3,000,000+, עלות חצי"
	fake := &ctxRetryFake{replies: map[string]string{src: good}}
	eng := newCtxRetryEngine(t, fake)
	ctx := llm.WithTicketID(context.Background(), 913)
	targets := []ctxRetryTarget{{text: src, old: old, reason: ctxRetryReasonDocP0, docGate: true, p0IDs: []string{"FID-01", "FID-05", "SRC-02a"}}}
	_ = eng.retranslateWithContextTargets(ctx, "he", []string{src}, "", 1, targets)
	u := strings.Join(fake.snapshotUsers(), "\n")
	if !strings.Contains(u, "keep every number exactly as in the source") {
		t.Fatal("文档门禁数值硬要求未注入")
	}
	if !strings.Contains(u, `"300 万" = 3000000`) || !strings.Contains(u, "אירופה וארה״ב") {
		t.Fatal("混合 P0 必须同时带换算值与专名对照")
	}
	if strings.Contains(u, "1/2 → חצי") || strings.Contains(u, "Approved alternative renderings") {
		t.Fatal("静态写法等价补丁已撤除，不得再硬塞进提示词（改写由认领层回执生成）")
	}
}

// TestDocGateNonNumericHintUnchanged 非 DocP0 档不引入任何新提示词片段。
func TestDocGateNonNumericHintUnchanged(t *testing.T) {
	if got := segmentTermExpectNote(nil); got != "" {
		t.Fatalf("无专名时 term note 必须为空，实得 %q", got)
	}
	ctx := context.Background()
	if got := strings.Join(segmentExtraHintsFromCtx(ctx), ""); got != "" {
		t.Fatalf("无 extra 时拼接必须为空，实得 %q", got)
	}
	if WithSegmentExtraHints(ctx, nil) != ctx || WithSegmentTermExpectations(ctx, nil) != ctx {
		t.Fatal("空切片写入必须原样返回 ctx")
	}
}

// TestFeedbackAndContextPromptSitesCarryTermNote 两个提示词拼装点都必须带专名 note。
func TestFeedbackAndContextPromptSitesCarryTermNote(t *testing.T) {
	fake := &ctxRetryFake{}
	eng := newCtxRetryEngine(t, fake)
	ctx := WithSegmentTermExpectations(context.Background(), []string{"欧美 → אירופה וארה״ב"})
	eng.translateWithFeedbackEx(ctx, "原文", "he", "驳回意见", config.StageReview, nil)
	users := fake.snapshotUsers()
	if len(users) == 0 || !strings.Contains(users[0], "approved target-language spellings") {
		t.Fatal("反馈重译提示词缺专名对照")
	}
	base := len(users)
	_, _ = eng.SingleLangTranslate(ctx, "原文", "he", nil, "zh", config.StageAIInitial)
	users = fake.snapshotUsers()
	if len(users) <= base || !strings.Contains(users[base], "approved target-language spellings") {
		t.Fatal("语境重译提示词缺专名对照")
	}
}

// TestDocGateCandidateDecisionNamesReason 候选三态原因名必须是排序后的稳定串。
func TestDocGateCandidateDecisionNamesReason(t *testing.T) {
	if got := docGateCandidateDecision(true, nil); got != "unchanged" {
		t.Fatalf("未采纳态错误，实得 %q", got)
	}
	if got := docGateCandidateDecision(false, []string{"SRC-02a", "FID-01"}); got != "still_p0:SRC-02a,FID-01" {
		t.Fatalf("P0 列表必须保留传入顺序，实得 %q", got)
	}
	if got := docGateCandidateDecision(false, nil); got != "adopted" {
		t.Fatalf("采纳态错误，实得 %q", got)
	}
}

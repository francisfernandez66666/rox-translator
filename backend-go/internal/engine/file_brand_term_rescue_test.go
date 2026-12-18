// ============ file_brand_term_rescue_test.go · 工单168 B线：品牌候选按命中 ID 定向校验 ============
//
// 现网工单 T202612180841352IA：救援候选已写出正确的「מאמן AI」，却因同一段另一个
// 术语「评分模型 → מודל ניקוד」被 TermP0Violation 整条丢弃，两个 P0 一个都没修掉。
// 本锁钉：DocP0 目标若只因整篇品牌专名(TERM-03)入选，跳过整段术语硬约束；
// 同段另有 TERM-01 命中则照旧求全；品牌写法仍由采纳前 BrandUsable 同源复核。
// 全部内存夹具 + 假上游，不落库。
// ============================================================
package engine

import (
	"context"
	"os"
	"strings"
	"testing"

	"translator/internal/llm"
	"translator/internal/translationqa"
)

// brandRescuePolicy 本文件专用品牌夹具：训练师 → מאמן（工单168 现网同形）。
func brandRescuePolicy() translationqa.BrandPolicy {
	return translationqa.ResolveBrands([]translationqa.TenantBrandEntry{
		{Source: "训练师", Canonical: "מאמן", Lang: "he"},
	})
}

// TestDocGateOnlyBrandP0Predicate 谓词只在 docGate=true 且 p0IDs 全为 TERM-03 时为真。
func TestDocGateOnlyBrandP0Predicate(t *testing.T) {
	cases := []struct {
		name string
		tg   ctxRetryTarget
		want bool
	}{
		{"历史硬闸目标无标记", ctxRetryTarget{text: "x", p0IDs: []string{"TERM-03"}}, false},
		{"空p0IDs", ctxRetryTarget{docGate: true}, false},
		{"含TERM01", ctxRetryTarget{docGate: true, p0IDs: []string{"TERM-01", "TERM-03"}}, false},
		{"含FID01", ctxRetryTarget{docGate: true, p0IDs: []string{"FID-01"}}, false},
		{"仅品牌", ctxRetryTarget{docGate: true, p0IDs: []string{"TERM-03"}}, true},
	}
	for _, c := range cases {
		if got := docGateOnlyBrandP0(c.tg); got != c.want {
			t.Fatalf("%s: docGateOnlyBrandP0 期望 %v，实得 %v", c.name, c.want, got)
		}
	}
}

// TestTerm03OnlyTargetNotKilledByOtherTerm 同段含品牌词与「评分模型」，候选写对品牌、
// 但评分模型写成非 canonical；p0IDs 只有 TERM-03 ⇒ 候选必须被采纳。
func TestTerm03OnlyTargetNotKilledByOtherTerm(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "10")
	t.Setenv("DOC_GATE_RESCUE_SEG_MAX", "3")
	const src = "AI 训练师 1、评分模型优化"
	const old = "תרגום ישן"
	const cand = "מאמן AI 1, מודלי הערכה"
	// 前置条件：候选确实违反「评分模型」硬约束（否则这条锁空转）。
	if term := translationqa.TermP0Violation(src, cand, "he"); term == "" {
		t.Fatalf("夹具失效：候选应违反评分模型硬约束，实得空")
	}
	fake := &ctxRetryFake{replies: map[string]string{src: cand}}
	eng := newCtxRetryEngine(t, fake)
	ctx := translationqa.WithBrandPolicy(llm.WithTicketID(context.Background(), 921), brandRescuePolicy())
	targets := []ctxRetryTarget{{
		text: src, old: old, reason: ctxRetryReasonDocP0,
		docGate: true, p0IDs: []string{"TERM-03"},
	}}
	got := eng.retranslateWithContextTargets(ctx, "he", []string{src}, "", 1, targets)
	if got[src] != cand {
		t.Fatalf("品牌候选不应被无关术语整条丢弃，实得 %q（全部：%v）", got[src], got)
	}
}

// TestMixedTermTargetStillRejected 反向对照：p0IDs 含 TERM-01 ⇒
// 整段术语硬约束照跑，同一候选仍被丢弃（不放宽真译错）。
func TestMixedTermTargetStillRejected(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "10")
	t.Setenv("DOC_GATE_RESCUE_SEG_MAX", "3")
	const src = "AI 训练师 1、评分模型优化"
	const old = "תרגום ישן"
	const cand = "מאמן AI 1, מודלי הערכה"
	fake := &ctxRetryFake{replies: map[string]string{src: cand}}
	eng := newCtxRetryEngine(t, fake)
	ctx := translationqa.WithBrandPolicy(llm.WithTicketID(context.Background(), 922), brandRescuePolicy())
	targets := []ctxRetryTarget{{
		text: src, old: old, reason: ctxRetryReasonDocP0,
		docGate: true, p0IDs: []string{"TERM-01", "TERM-03"},
	}}
	got := eng.retranslateWithContextTargets(ctx, "he", []string{src}, "", 1, targets)
	if got[src] != "" {
		t.Fatalf("同段另有 TERM-01 命中时候选必须仍被丢弃，实得 %q", got[src])
	}
}

// TestBrandUsableStillGuardsAdoption B 线跳过的是"整段术语硬约束"，不是品牌判据：
// 候选缺品牌 canonical 时，采纳前的 BrandUsable 仍必须拒绝（与 TERM-03 同源）。
func TestBrandUsableStillGuardsAdoption(t *testing.T) {
	p := brandRescuePolicy()
	const src = "AI 训练师 1、评分模型优化"
	if translationqa.BrandUsable(src, "מודלי הערכה", "he", p) {
		t.Fatal("缺品牌 canonical 的候选不得被采纳判据放行")
	}
	if !translationqa.BrandUsable(src, "מאמן AI 1, מודלי הערכה", "he", p) {
		t.Fatal("含品牌 canonical 的候选应被采纳判据放行")
	}
	srcBytes, err := os.ReadFile("gates.go")
	if err != nil {
		t.Fatalf("读 gates.go 失败：%v", err)
	}
	if !strings.Contains(string(srcBytes), "!translationqa.BrandUsable(t.text, cand, lc") {
		t.Fatal("采纳前仍须用同一 policy 复核整篇 TERM-03，禁止随 B 线一起摘掉")
	}
}

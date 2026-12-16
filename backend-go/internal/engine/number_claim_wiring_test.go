// ============ number_claim_wiring_test.go · 数字语义认领层引擎侧接线锁（2026-12-16）============
// 钉住方案 §3.2 的引擎侧几条接线：
//   - 纯数量表达豁免（translation_guard.go 的 isCorrectNumericDelivery）接认领回执；
//   - 交付数字守卫的 repairMissingNumberTokens 接认领回执（语义等价不再被补数字字面量）；
//   - 文档门禁在首判/修复后/救援重跑/终跑四处调用点统一走 WithClaims 入口。
package engine

import (
	"context"
	"os"
	"strings"
	"testing"

	"translator/internal/gate"
	"translator/internal/numberclaim"
)

// engineFakeClaimResolver 只按字面量回执的假认领器（仅测试用）。
type engineFakeClaimResolver struct {
	accept map[string]string
	err    error
}

// ClaimNumbers 假实现：按 literal 命中返回证据。
func (f *engineFakeClaimResolver) ClaimNumbers(ctx context.Context, src, tgt, lang string, missing []numberclaim.Claim) ([]numberclaim.Claim, error) {
	if f.err != nil {
		return nil, f.err
	}
	out := make([]numberclaim.Claim, 0)
	for _, m := range missing {
		if ev, ok := f.accept[m.Literal]; ok {
			out = append(out, numberclaim.Claim{Literal: m.Literal, Value: m.Value, Evidence: ev, Reason: "映射"})
		}
	}
	return out, nil
}

// ClaimMeaning 假实现：概念认领直接返回错误（本组用例不涉及）。
func (f *engineFakeClaimResolver) ClaimMeaning(ctx context.Context, src, tgt, lang, concept string) (string, string, error) {
	return "", "", f.err
}

// TestNumericDeliveryClaimsExempts 纯数量表达豁免：无回执维持规则层严格，回执命中才放行。
func TestNumericDeliveryClaimsExempts(t *testing.T) {
	ctx := numberclaim.WithCache(context.Background(), numberclaim.NewCache())
	src, out, lang := "7月", "July", "en"
	if isCorrectNumericDeliveryWithClaims(ctx, src, out, lang, nil) {
		t.Fatal("无认领回执时 July 不应算规则层数字守恒（须仍走原逻辑）")
	}
	res := &engineFakeClaimResolver{accept: map[string]string{"7": "July"}}
	if !isCorrectNumericDeliveryWithClaims(ctx, src, out, lang, res) {
		t.Fatal("认领回执放行的写法应计入纯数量表达豁免")
	}
	// 反向对照：真错（量级错）即使接认领层也不得被纯数量豁免放行。
	bad := &engineFakeClaimResolver{}
	if isCorrectNumericDeliveryWithClaims(ctx, "65–120 万", "65–120 אלף", "he", bad) {
		t.Fatal("量级错不得被纯数量豁免放行")
	}
}

// TestRepairMissingNumberTokensClaims 交付守卫补数字字面量前须问认领回执，命中则不重复拼数字。
func TestRepairMissingNumberTokensClaims(t *testing.T) {
	ctx := numberclaim.WithCache(context.Background(), numberclaim.NewCache())
	res := &engineFakeClaimResolver{accept: map[string]string{"7": "July"}}
	if got := repairMissingNumberTokens(ctx, "7月", "July", "en", res); got != "July" {
		t.Fatalf("认领命中后不应再补数字字面量，实得 %q", got)
	}
	if got := repairMissingNumberTokens(ctx, "7月", "July", "en", nil); got == "July" {
		t.Fatal("无认领回执时规则层缺数字应补回字面量（反向对照）")
	}
}

// TestDocGateCallSitesAllUseClaims 文档门禁四处调用点必须全部走带认领入口（防单选漏改）。
func TestDocGateCallSitesAllUseClaims(t *testing.T) {
	b, err := os.ReadFile("gates.go")
	if err != nil {
		t.Fatalf("读取 gates.go 失败：%v", err)
	}
	src := string(b)
	if strings.Contains(src, "translationqa.RunDocumentAckWithProduct(") {
		t.Fatal("gates.go 仍有未接认领层的 RunDocumentAckWithProduct 调用（终跑/复判漏接会让认领层失效）")
	}
	if n := strings.Count(src, "translationqa.RunDocumentAckWithClaims("); n < 4 {
		t.Fatalf("gates.go 文档门禁四处调用点应全部改走 RunDocumentAckWithClaims，实得 %d 处", n)
	}
}

// TestCtxRetryClaimsWiring 上下文重译候选与替换采纳必须接认领回执（方案 §3.2）：
// 合法等价写法（7月→July）不得被当作"数字不保持"送去重译，替换候选也不得因规则层不认写法被拒。
func TestCtxRetryClaimsWiring(t *testing.T) {
	ctx := numberclaim.WithCache(context.Background(), numberclaim.NewCache())
	res := &engineFakeClaimResolver{accept: map[string]string{"7": "July"}}
	src, out := "7月上线", "July launch"
	if got := ctxRetryTargetsWithClaims(ctx, "en", []string{src}, map[string]string{src: out}, res); len(got) != 0 {
		t.Fatalf("认领回执放行的写法不应进入重译候选：%+v", got)
	}
	if got := ctxRetryTargets("en", []string{src}, map[string]string{src: out}); len(got) != 1 || got[0].reason != gate.CheckNumberKeep {
		t.Fatalf("无认领时规则层应仍判数字不保持（反向对照）：%+v", got)
	}
	if reason := ctxRetryProblemWithClaims(ctx, "en", src, out, res); reason != "" {
		t.Fatalf("认领回执放行后替换候选判据应返回空：%q", reason)
	}
	if reason := ctxRetryProblem("en", src, out); reason != gate.CheckNumberKeep {
		t.Fatalf("旧无认领判据应仍判数字不保持（反向对照）：%q", reason)
	}
}

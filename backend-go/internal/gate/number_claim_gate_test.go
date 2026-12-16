// ============ number_claim_gate_test.go · 段级数字认领复核变体的单测（2026-12-16）============
// 钉住方案 §3.2：NumberAuditLangWithClaims 只做认领减免（规则层 miss+extra 双向不变），
// 无 resolver/无缓存/出错时逐字节退回规则层；RunWithClaims 同 Run。
package gate

import (
	"context"
	"testing"

	"translator/internal/numberclaim"
)

// gateFakeClaimResolver 按字面量返回可控证据的测试认领器。
type gateFakeClaimResolver struct {
	accept map[string]string
	err    error
}

// ClaimNumbers 假实现：按 literal 命中返回证据，否则不认领。
func (f *gateFakeClaimResolver) ClaimNumbers(ctx context.Context, sourceSeg, targetSeg, lang string,
	missing []numberclaim.Claim) ([]numberclaim.Claim, error) {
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

// ClaimMeaning 假实现：本组用例不涉及概念认领。
func (f *gateFakeClaimResolver) ClaimMeaning(ctx context.Context, sourceSeg, targetSeg, lang, concept string) (string, string, error) {
	return "", "", f.err
}

// gateClaimCtx 造一份带请求级认领缓存的 ctx。
func gateClaimCtx() context.Context {
	return numberclaim.WithCache(context.Background(), numberclaim.NewCache())
}

// TestNumberAuditLangWithClaims 认领命中从 missing/extra 剔除，不可用时维持规则层。
func TestNumberAuditLangWithClaims(t *testing.T) {
	ctx := gateClaimCtx()
	res := &gateFakeClaimResolver{accept: map[string]string{"7": "July", "5": "五级"}}

	miss, extra := NumberAuditLangWithClaims(ctx, "7月上线", "July launch", "en", res)
	if len(miss) != 0 || len(extra) != 0 {
		t.Fatalf("认领命中后应无缺失/多出：miss=%v extra=%v", miss, extra)
	}
	// extra 侧反向认领：译文多出的 5 由源文"五级"承载（源译互换后证据在源段）。
	miss, extra = NumberAuditLangWithClaims(ctx, "五级漏斗", "5 steps", "en", res)
	if len(miss) != 0 || len(extra) != 0 {
		t.Fatalf("extra 反向认领后应无多出：miss=%v extra=%v", miss, extra)
	}
	// 无 resolver：与规则层逐字节一致（7 仍判缺失）。
	miss, _ = NumberAuditLangWithClaims(ctx, "7月上线", "July launch", "en", nil)
	if len(miss) != 1 || miss[0] != "7" {
		t.Fatalf("无 resolver 应退回规则层缺失 7：%v", miss)
	}
	// 无缓存：认领层不启用（防无上限调用），同样退回规则层。
	miss, _ = NumberAuditLangWithClaims(context.Background(), "7月上线", "July launch", "en", res)
	if len(miss) != 1 || miss[0] != "7" {
		t.Fatalf("无缓存应退回规则层缺失 7：%v", miss)
	}
	// 认领出错：维持严格规则层。
	bad := &gateFakeClaimResolver{err: context.DeadlineExceeded}
	miss, _ = NumberAuditLangWithClaims(ctx, "7月上线", "July launch", "en", bad)
	if len(miss) != 1 || miss[0] != "7" {
		t.Fatalf("认领出错应退回规则层缺失 7：%v", miss)
	}
}

// TestRunWithClaims 段级闸门入口：检查4 数字保持经认领复核放行，无 resolver 维持失败。
func TestRunWithClaims(t *testing.T) {
	ctx := gateClaimCtx()
	res := &gateFakeClaimResolver{accept: map[string]string{"7": "July"}}
	if g := RunWithClaims("7月上线", "en", "July launch", ctx, res); !g.Pass {
		t.Fatalf("认领命中后数字保持应通过：%+v", g.Checks)
	}
	if g := RunWithClaims("7月上线", "en", "July launch", ctx, nil); g.Pass {
		t.Fatal("无 resolver 时数字保持应维持失败（规则层严格口径）")
	}
}

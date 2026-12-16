// ============ claims_test.go · 文档门禁认领编排的单测（2026-12-16）============
// 钉住：规则层缺失经认领回执放行、判据不可用降级 P1 不新增 P0、写库判据同源、SRC-01 近义回执。
package translationqa

import (
	"context"
	"testing"

	"translator/internal/numberclaim"
)

// fakeResolver 可控认领实现：按 missing 的 literal 返回证据，或返回 err 模拟不可用。
type fakeResolver struct {
	accept map[string]string // literal → evidence
	err    error
	mean   string
}

// ClaimNumbers 假实现：按 literal 返回可控证据或模拟不可用错误。
func (f *fakeResolver) ClaimNumbers(ctx context.Context, src, tgt, lang string, missing []numberclaim.Claim) ([]numberclaim.Claim, error) {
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

// ClaimMeaning 假实现：返回可控的概念证据片段。
func (f *fakeResolver) ClaimMeaning(ctx context.Context, src, tgt, lang, concept string) (string, string, error) {
	if f.err != nil {
		return "", "", f.err
	}
	return f.mean, "概念映射", nil
}

// claimCtx 造一份带空认领缓存的 ctx，供测试复用。
func claimCtx() context.Context {
	return numberclaim.WithCache(context.Background(), numberclaim.NewCache())
}

// TestReconcileMissingAccepted 认领命中的字面量从缺失里剔除，未命中保留。
func TestReconcileMissingAccepted(t *testing.T) {
	d := &claimDeps{ctx: claimCtx(), resolver: &fakeResolver{accept: map[string]string{"7": "July"}}}
	remain, degraded := d.reconcileMissing("7月", "July", "en", []string{"7", "8"})
	if degraded || len(remain) != 1 || remain[0] != "8" {
		t.Fatalf("被认领的 7 应剔除，8 保留：remain=%v degraded=%v", remain, degraded)
	}
}

// TestReconcileMissingUnavailableDegrades 判据不可用整批降级且维持全部缺失。
func TestReconcileMissingUnavailableDegrades(t *testing.T) {
	d := &claimDeps{ctx: claimCtx(), resolver: &fakeResolver{err: context.DeadlineExceeded}}
	remain, degraded := d.reconcileMissing("7月", "July", "en", []string{"7"})
	if !degraded || len(remain) != 1 {
		t.Fatalf("判据不可用应降级且维持全部缺失：remain=%v degraded=%v", remain, degraded)
	}
	// 旧入口（deps=nil）不降级、原样返回。
	var nilDeps *claimDeps
	remain2, degraded2 := nilDeps.reconcileMissing("s", "t", "en", []string{"7"})
	if degraded2 || len(remain2) != 1 {
		t.Fatalf("旧入口应无认领语义：remain=%v degraded=%v", remain2, degraded2)
	}
}

// TestReconcileUnavailableResolverDegrades 钉住 unavailable() 分支（M0555）：
// resolver=nil 时整批降级（degraded=true，维持全部缺失），不静默当"无缺失"放行。
func TestReconcileUnavailableResolverDegrades(t *testing.T) {
	d := &claimDeps{ctx: claimCtx(), resolver: nil}
	remain, degraded := d.reconcileMissing("7月", "July", "en", []string{"7"})
	if !degraded || len(remain) != 1 || remain[0] != "7" {
		t.Fatalf("resolver=nil 应降级且维持全部缺失：remain=%v degraded=%v", remain, degraded)
	}
}

// TestNumberPairUsableWithClaims 写库判据接认领：回执放行、无 resolver 退回严格、量级错仍拒。
func TestNumberPairUsableWithClaims(t *testing.T) {
	ctx := claimCtx()
	// 写法等价 "1/2"→"חצי"：规则层拆成 1、2 判缺失，认领回执逐个放行。
	res := &fakeResolver{accept: map[string]string{"1": "חצי", "2": "חצי", "1/2": "חצי"}}
	if !NumberPairUsableWithClaims(ctx, "成本 1/2", "成本 חצי", "he", res) {
		t.Fatal("认领回执放行的写法应可写库")
	}
	// resolver=nil 退回严格规则层口径（写法等价被判缺失）。
	if NumberPairUsableWithClaims(ctx, "成本 1/2", "成本 חצי", "he", nil) {
		t.Fatal("无 resolver 应退回严格规则层口径")
	}
	// 真不等价（量级错）即使有 resolver 也拒（认领只放行字面量对得上的）。
	if NumberPairUsableWithClaims(ctx, "65–120 万", "65–120 אלף", "he", res) {
		t.Fatal("量级错不得被认领放行")
	}
}

// TestRunDocumentAckWithClaimsDowngradesP1 判据不可用时 FID-01 降 P1 且不触发 BLOCK。
func TestRunDocumentAckWithClaimsDowngradesP1(t *testing.T) {
	src := "7月上线"
	tr := "July launch"
	ctx := claimCtx()
	// 判据不可用（resolver=nil）⇒ FID-01 从 P0 降为 P1，报告不 BLOCK。
	rep := RunDocumentAckWithClaims(ctx, src, tr, "", "en", nil, BaselinePolicy(), nil)
	for _, h := range rep.Hits {
		if h.ID == idFID01 {
			if h.Severity != "P1" {
				t.Fatalf("判据不可用应降 P1，实得 %s：%s", h.Severity, h.Detail)
			}
			if rep.State == "BLOCK" {
				t.Fatal("P1 不得触发 BLOCK")
			}
			return
		}
	}
	t.Fatal("应产生一条 FID-01 命中")
}

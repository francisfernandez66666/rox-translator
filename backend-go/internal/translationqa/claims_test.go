// ============ claims_test.go · 文档门禁认领编排的单测（2026-12-16）============
// 钉住：规则层缺失经认领回执放行、判据不可用降级 P1 不新增 P0、写库判据同源、SRC-01 近义回执。
package translationqa

import (
	"context"
	"strings"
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

// TestRunDocumentAckWithClaimsHitClearsFID01 认领命中时 FID-01 被剔除、不产生 P0。
func TestRunDocumentAckWithClaimsHitClearsFID01(t *testing.T) {
	ctx := claimCtx()
	res := &fakeResolver{accept: map[string]string{"7": "July"}}
	rep := RunDocumentAckWithClaims(ctx, "7月上线", "July launch", "", "en", nil, BaselinePolicy(), res)
	for _, h := range rep.Hits {
		if h.ID == idFID01 {
			t.Fatalf("认领回执放行后不应再有 FID-01：%+v", h)
		}
	}
}

// TestClaimUnavailableStrictKeepsP0 NUM_CLAIM_UNAVAILABLE=strict 时判据不可用维持 P0 阻断。
func TestClaimUnavailableStrictKeepsP0(t *testing.T) {
	ctx := claimCtx()
	src, tr := "7月上线", "July launch"
	t.Setenv("NUM_CLAIM_UNAVAILABLE", "strict")
	rep := RunDocumentAckWithClaims(ctx, src, tr, "", "en", nil, BaselinePolicy(), nil)
	found := false
	for _, h := range rep.Hits {
		if h.ID == idFID01 {
			found = true
			if h.Severity != "P0" {
				t.Fatalf("strict 档应维持 P0，实得 %s", h.Severity)
			}
		}
	}
	if !found || rep.State != "BLOCK" {
		t.Fatalf("strict 档不可用时应出 FID-01 P0 并 BLOCK，实得 state=%s hits=%+v", rep.State, rep.Hits)
	}
	// 默认 warn 档维持 P1 不阻断（反向对照）。
	t.Setenv("NUM_CLAIM_UNAVAILABLE", "warn")
	rep2 := RunDocumentAckWithClaims(ctx, src, tr, "", "en", nil, BaselinePolicy(), nil)
	for _, h := range rep2.Hits {
		if h.ID == idFID01 && h.Severity != "P1" {
			t.Fatalf("warn 档不可用应降 P1，实得 %s", h.Severity)
		}
	}
	if rep2.State == "BLOCK" {
		t.Fatalf("warn 档不得 BLOCK：%+v", rep2.Hits)
	}
}

// strictProductResolver 模拟生产证据校验：只有在本次 target 里逐字出现 evidence 才放行。
type strictProductResolver struct {
	accept map[string]string // literal → evidence
	err    error
	seen   []string // 收到过的 target 段
}

func (s *strictProductResolver) ClaimNumbers(ctx context.Context, src, tgt, lang string, missing []numberclaim.Claim) ([]numberclaim.Claim, error) {
	s.seen = append(s.seen, tgt)
	if s.err != nil {
		return nil, s.err
	}
	out := make([]numberclaim.Claim, 0)
	for _, m := range missing {
		if ev, ok := s.accept[m.Literal]; ok && strings.Contains(tgt, ev) {
			out = append(out, numberclaim.Claim{Literal: m.Literal, Value: m.Value, Evidence: ev, Reason: "映射"})
		}
	}
	return out, nil
}

func (s *strictProductResolver) ClaimMeaning(ctx context.Context, src, tgt, lang, concept string) (string, string, error) {
	return "", "", nil
}

// TestFID07ClaimsThreeLegs FID-07 认领三层：命中清 P0 / 证据不在产物仍 P0 / 不可用降 P1。
func TestFID07ClaimsThreeLegs(t *testing.T) {
	ctx := claimCtx()
	// 译文保留数字字面量 7（FID-01 不触发），只让产物缺 7 —— 独立测 FID-07。
	src, tr := "7月上线", "7 July launch"

	// ① 产物含 July：回执命中 ⇒ 无 FID-07。
	hit := &strictProductResolver{accept: map[string]string{"7": "July"}}
	rep := RunDocumentAckWithClaims(ctx, src, tr, "July launch", "en", nil, BaselinePolicy(), hit)
	for _, h := range rep.Hits {
		if h.ID == idFID07 {
			t.Fatalf("产物证据命中后不应再有 FID-07：%+v", h)
		}
	}
	// ② 产物不含证据（译文含 July，但产物是「上线」）：必须仍判 FID-07 P0，
	//    并证明传给认领层的是产物文本而不是译文（否则 July 会在译文侧命中而误放行）。
	miss := &strictProductResolver{accept: map[string]string{"7": "July"}}
	rep2 := RunDocumentAckWithClaims(ctx, src, tr, "上线", "en", nil, BaselinePolicy(), miss)
	foundP0 := false
	for _, h := range rep2.Hits {
		if h.ID == idFID07 && h.Severity == "P0" {
			foundP0 = true
		}
	}
	if !foundP0 {
		t.Fatalf("产物不含证据时 FID-07 必须仍判 P0：%+v", rep2.Hits)
	}
	seenProduct := false
	for _, tgt := range miss.seen {
		if strings.Contains(tgt, "July") {
			t.Fatalf("FID-07 认领入参误用了译文而非产物：%v", miss.seen)
		}
		if tgt == "上线" {
			seenProduct = true
		}
	}
	if !seenProduct {
		t.Fatalf("FID-07 认领应把产物文本交给 resolver，实得入参 %v", miss.seen)
	}
	// ③ 判据不可用：FID-07 降 P1（默认 warn）。
	deg := RunDocumentAckWithClaims(ctx, src, tr, "July launch", "en", nil, BaselinePolicy(), &strictProductResolver{err: context.DeadlineExceeded})
	foundP1 := false
	for _, h := range deg.Hits {
		if h.ID == idFID07 {
			if h.Severity != "P1" {
				t.Fatalf("不可用应降 P1，实得 %s", h.Severity)
			}
			foundP1 = true
		}
	}
	if !foundP1 {
		t.Fatalf("不可用时 FID-07 应出 P1 警告：%+v", deg.Hits)
	}
}

// TestTitleFidelityClaimReceiptDecidesNear 近义写法放行只认认领回执（静态近义表不再单独放行）。
func TestTitleFidelityClaimReceiptDecidesNear(t *testing.T) {
	ctx := claimCtx()
	src := "# Project 0901 副本\n正文占位行"
	tr := "# Project 0901 גרסה\nbody placeholder line"
	// 无回执（resolver 给空证据）：即使命中静态近义词 גרסה 也必须判 P0。
	noEv := &fakeResolver{}
	rep := RunDocumentAckWithClaims(ctx, src, tr, "", "he", nil, BaselinePolicy(), noEv)
	if !hasSRC01(t, rep, "P0") {
		t.Fatalf("无回执时近义写法应判 P0：%+v", rep.Hits)
	}
	// 有回执（evidence=גרסה 逐字在译文）：判 P1 近义放行，不判 P0。
	withEv := &fakeResolver{mean: "גרסה"}
	rep2 := RunDocumentAckWithClaims(ctx, src, tr, "", "he", nil, BaselinePolicy(), withEv)
	if !hasSRC01(t, rep2, "P1") {
		t.Fatalf("有回执时近义写法应判 P1：%+v", rep2.Hits)
	}
	for _, h := range rep2.Hits {
		if h.ID == idSRC01 && h.Severity == "P0" {
			t.Fatalf("有回执时不应判 P0：%+v", h)
		}
	}
}

// TestTitleFidelityNoWordlistUsesClaims 无词表语种在认领层接入后按回执结论判（不再一律 U2 归档）。
func TestTitleFidelityNoWordlistUsesClaims(t *testing.T) {
	ctx := claimCtx()
	src := "# Project 0901 副本\n正文占位行"
	tr := "# Project 0901 עותק\nbody placeholder line"
	// 有回执 ⇒ 近义 P1（拿不到定稿词表，不视为 P0）。
	rep := RunDocumentAckWithClaims(ctx, src, tr, "", "xx", nil, BaselinePolicy(), &fakeResolver{mean: "עותק"})
	if !hasSRC01(t, rep, "P1") {
		t.Fatalf("无词表语种有回执应判 P1：%+v hits=%+v sourceIssues=%+v", rep.Hits, rep.Hits, rep.SourceIssues)
	}
	// 无回执 ⇒ P0。
	rep2 := RunDocumentAckWithClaims(ctx, src, tr, "", "xx", nil, BaselinePolicy(), &fakeResolver{})
	if !hasSRC01(t, rep2, "P0") {
		t.Fatalf("无词表语种无回执应判 P0：%+v", rep2.Hits)
	}
}

// hasSRC01 报告里是否有指定严重度的 SRC-01 命中。
func hasSRC01(t *testing.T, rep *Report, sev string) bool {
	t.Helper()
	for _, h := range rep.Hits {
		if h.ID == idSRC01 && h.Severity == sev {
			return true
		}
	}
	return false
}

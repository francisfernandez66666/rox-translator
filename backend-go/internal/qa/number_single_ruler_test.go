// ============ 本文件职责中文说明 ============
// S2「数字单尺」锁（★ 2026-11-29 批）：qa 的数字判据必须薄委托 gate.NumberAudit，
// 按**归一值**比对（量级词/千分位/Markdown 转义/区间共用词），不再做字符串精确比对。
// 三条正向腿 + 一条反向对照（证明本锁有判别力：旧形态必须判红、新形态必须放行）。
package qa

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"testing"

	"translator/internal/numberclaim"
)

// TestQANumberRangeNormalized 区间+量级词换写法必须放行。
// 现网形态：源 `65–120 万`，译文 `650,000–1,200,000`——数字一个没丢，只是换了写法。
// 旧形态（numRe 排序精确比对）会判 error → quality_flagged + ScreenPair −40。
func TestQANumberRangeNormalized(t *testing.T) {
	r := Check("年费 65–120 万", map[string]string{"he": "המחיר 650,000–1,200,000"})
	if !r.Pass {
		t.Fatalf("量级换算后的同一批数字应通过，实得: %+v", r.Issues)
	}
	for _, iss := range r.Issues {
		if iss.Rule == "number" {
			t.Fatalf("不得产生 number 问题: %+v", iss)
		}
	}
}

// TestQANumberMissingStillError 真丢数字仍必须 error（不能把判据放宽成恒真）。
func TestQANumberMissingStillError(t *testing.T) {
	r := Check("2026 年销量增长 15.5%", map[string]string{"en": "Sales grew in 2026."})
	if r.Pass {
		t.Fatal("丢数字 15.5 必须不通过")
	}
	found := false
	for _, iss := range r.Issues {
		if iss.Rule == "number" && iss.Level == "error" {
			found = true
		}
	}
	if !found {
		t.Fatalf("应报 number error: %+v", r.Issues)
	}
}

// TestQANumberContiguousExtraIsWarning 译文多出从 1 开始的连续枚举序号仍降级 warning。
func TestQANumberContiguousExtraIsWarning(t *testing.T) {
	r := Check("请先进行验证码校验", map[string]string{"en": "Please wait.\n1. one\n2. two\n3. three"})
	if !r.Pass {
		t.Fatalf("连续枚举序号残留应降级为 warning: %+v", r.Issues)
	}
	for _, iss := range r.Issues {
		if iss.Rule == "number" && iss.Level != "warning" {
			t.Fatalf("枚举序号残留级别应为 warning: %+v", iss)
		}
	}
}

// legacyNumberMismatch 复刻改造前的「排序后字符串精确比对」判据（仅供反向对照）。
// 它必须在本文件第一条用例的输入上判红，否则说明本锁的靶子没有判别力
// （AGENTS §三：正向判据不许落在两种形态都会满足的字面上）。
func legacyNumberMismatch(src, tgt string) bool {
	re := regexp.MustCompile(`[0-9]+(?:[.,][0-9]+)*`)
	sn, tn := re.FindAllString(src, -1), re.FindAllString(tgt, -1)
	sort.Strings(sn)
	sort.Strings(tn)
	if len(sn) != len(tn) {
		return true
	}
	for i := range sn {
		if sn[i] != tn[i] {
			return true
		}
	}
	return false
}

// TestQANumberSingleRulerHasTeeth 反向对照：旧判据在「区间换写法」上必须判红，
// 新判据必须放行。两者结论相反才证明这条锁测的是「单尺」而不是别的东西。
func TestQANumberSingleRulerHasTeeth(t *testing.T) {
	src, tgt := "年费 65–120 万", "המחיר 650,000–1,200,000"
	if !legacyNumberMismatch(src, tgt) {
		t.Fatal("反向对照失效：旧判据本应对该输入判红，否则本锁无判别力")
	}
	if r := Check(src, map[string]string{"he": tgt}); !r.Pass {
		t.Fatalf("新判据应放行该输入，实得: %+v", r.Issues)
	}
}

// qaFakeResolver 只按字面量回执的假认领器（qa 包测试用）。
type qaFakeResolver struct {
	accept map[string]string
	err    error
}

// ClaimNumbers 假实现：按 literal 命中返回证据。
func (q *qaFakeResolver) ClaimNumbers(ctx context.Context, src, tgt, lang string, missing []numberclaim.Claim) ([]numberclaim.Claim, error) {
	if q.err != nil {
		return nil, q.err
	}
	out := make([]numberclaim.Claim, 0)
	for _, m := range missing {
		if ev, ok := q.accept[m.Literal]; ok {
			out = append(out, numberclaim.Claim{Literal: m.Literal, Value: m.Value, Evidence: ev, Reason: "映射"})
		}
	}
	return out, nil
}

// ClaimMeaning 假实现：概念认领直接返回错误（本组用例不涉及）。
func (q *qaFakeResolver) ClaimMeaning(ctx context.Context, src, tgt, lang, concept string) (string, string, error) {
	return "", "", q.err
}

// TestQANumberClaimCutsError 认领层是减免层：回执命中放行 number error，无命中/不可用维持严格。
func TestQANumberClaimCutsError(t *testing.T) {
	ctx := numberclaim.WithCache(context.Background(), numberclaim.NewCache())
	src, tgt := "7月上线", "July launch"
	// 回执命中 ⇒ number 问题消失。
	r := CheckWithClaims(ctx, src, map[string]string{"en": tgt}, &qaFakeResolver{accept: map[string]string{"7": "July"}})
	for _, iss := range r.Issues {
		if iss.Rule == "number" {
			t.Fatalf("回执命中后不应报 number 问题：%+v", iss)
		}
	}
	if !r.Pass {
		t.Fatalf("回执命中后应通过：%+v", r.Issues)
	}
	// resolver=nil（关档）⇒ 与 Check 逐字节同口径（仍报 error）。
	r2 := CheckWithClaims(ctx, src, map[string]string{"en": tgt}, nil)
	if r2.Pass {
		t.Fatal("无认领回执时数字缺失仍应判 error")
	}
	// 不可用（err）⇒ 维持严格，不放行。
	r3 := CheckWithClaims(ctx, src, map[string]string{"en": tgt}, &qaFakeResolver{err: context.DeadlineExceeded})
	if r3.Pass {
		t.Fatal("判据不可用时不得放行缺失数字")
	}
	// 反向对照：缺失被认领放行，但 extra 有真问题（多出 6）仍须保留 error。
	r4 := CheckWithClaims(ctx, "7月上线 5", map[string]string{"en": "July launch 5 6"},
		&qaFakeResolver{accept: map[string]string{"7": "July"}})
	foundExtra := false
	for _, iss := range r4.Issues {
		if iss.Rule == "number" && iss.Level == "error" && strings.Contains(iss.Detail, "多出=[6]") {
			foundExtra = true
		}
	}
	if !foundExtra || r4.Pass {
		t.Fatalf("认领只能减免缺失侧，不得吞掉 extra 真问题：%+v", r4.Issues)
	}
}

// TestQAScreenPairClaimsTM 写库预筛同源：认领回执放行的写法不得在 TM 反馈预筛被扣 40 分。
func TestQAScreenPairClaimsTM(t *testing.T) {
	ctx := numberclaim.WithCache(context.Background(), numberclaim.NewCache())
	src, tgt := "7月上线", "July launch"
	res := &qaFakeResolver{accept: map[string]string{"7": "July"}}
	base := ScreenPair(src, tgt)
	if base.Score != 60 {
		t.Fatalf("无认领旧口径应因数字缺失扣 40 分（60），实得 %d", base.Score)
	}
	got := ScreenPairWithClaims(ctx, src, tgt, "en", res)
	if got.Score != 100 {
		t.Fatalf("认领回执命中后 TM 预筛应为满分，实得 %d（%v）", got.Score, got.Reasons)
	}
	// resolver=nil（关档）逐字节退回旧口径。
	if none := ScreenPairWithClaims(ctx, src, tgt, "en", nil); none.Score != base.Score {
		t.Fatalf("无 resolver 应与旧口径一致：%d vs %d", none.Score, base.Score)
	}
}

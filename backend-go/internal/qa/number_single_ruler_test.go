// ============ 本文件职责中文说明 ============
// S2「数字单尺」锁（★ 2026-11-29 批）：qa 的数字判据必须薄委托 gate.NumberAudit，
// 按**归一值**比对（量级词/千分位/Markdown 转义/区间共用词），不再做字符串精确比对。
// 三条正向腿 + 一条反向对照（证明本锁有判别力：旧形态必须判红、新形态必须放行）。
package qa

import (
	"regexp"
	"sort"
	"testing"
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

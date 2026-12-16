// ============ number_claim_test.go · 认领证据六条硬校验单测（2026-12-16）============
// 钉住方案 §2.3：证据逐字出现、不含阿拉伯数字、Literal/Value 对得上、同一证据不认领两值、
// Reason 含映射且不是纯格式占位符；以及 extractJSONObject 的健壮解析。
package qualityjudge

import (
	"context"
	"os"
	"strings"
	"testing"

	"translator/internal/numberclaim"
)

// TestClaimMeaningEvidenceGuardShape 概念认领必须过与数字认领同源的证据/理由校验
// （方案 §2.1：两方法共用同一校验，不许为 SRC-01 另开弱尺子）。
func TestClaimMeaningEvidenceGuardShape(t *testing.T) {
	b, err := os.ReadFile("number_claim.go")
	if err != nil {
		t.Fatalf("读取 number_claim.go 失败：%v", err)
	}
	if !strings.Contains(string(b), "validEvidence(out.Evidence, targetSeg) || !validReason(out.Reason, concept)") {
		t.Fatal("概念认领必须校验证据逐字出现与理由映射")
	}
}

// TestValidateClaimsSixRules 逐条覆盖 §2.3 证据回执的六条硬校验。
func TestValidateClaimsSixRules(t *testing.T) {
	missing := []numberclaim.Claim{{Literal: "7", Value: 7}, {Literal: "8", Value: 8}}
	cases := []struct {
		name  string
		claim numberclaim.Claim
		want  bool // 是否被接受
	}{
		{"合法-月份名", numberclaim.Claim{Literal: "7", Value: 7, Evidence: "July", Reason: "July 是 7 月"}, true},
		{"证据不在目标段", numberclaim.Claim{Literal: "7", Value: 7, Evidence: "August", Reason: "August 是 8 月"}, false},
		{"证据含阿拉伯数字", numberclaim.Claim{Literal: "7", Value: 7, Evidence: "7月", Reason: "7月写法"}, false},
		{"自造字面量", numberclaim.Claim{Literal: "99", Value: 99, Evidence: "July", Reason: "July 是 99"}, false},
		{"值对不上", numberclaim.Claim{Literal: "7", Value: 7.5, Evidence: "July", Reason: "July 是 7"}, false},
		{"空理由", numberclaim.Claim{Literal: "7", Value: 7, Evidence: "July", Reason: ""}, false},
		{"纯格式占位符理由", numberclaim.Claim{Literal: "7", Value: 7, Evidence: "July", Reason: "yyyy-MM-dd"}, false},
		{"习语承载", numberclaim.Claim{Literal: "0", Value: 0, Evidence: "from scratch", Reason: "from scratch 表示从0开始"}, true},
	}
	// missing 补一条 0，供习语用例对得上。
	missing = append(missing, numberclaim.Claim{Literal: "0", Value: 0})
	for _, c := range cases {
		got := validateClaims(context.Background(), []numberclaim.Claim{c.claim}, missing, "July and from scratch and 7月", "en")
		accepted := len(got) == 1
		if accepted != c.want {
			t.Errorf("%s：接受=%v 期望=%v（got=%+v）", c.name, accepted, c.want, got)
		}
	}
}

// TestValidateClaimsSameEvidenceTwoValues 同一证据不得认领两个不同数值。
func TestValidateClaimsSameEvidenceTwoValues(t *testing.T) {
	missing := []numberclaim.Claim{{Literal: "6", Value: 6}, {Literal: "7", Value: 7}}
	claims := []numberclaim.Claim{
		{Literal: "6", Value: 6, Evidence: "June", Reason: "June 是 6 月"},
		{Literal: "7", Value: 7, Evidence: "June", Reason: "June 是 7 月"}, // 同一证据认领两个值
	}
	got := validateClaims(context.Background(), claims, missing, "June", "en")
	if len(got) != 1 || got[0].Literal != "6" {
		t.Fatalf("同一 Evidence 不得认领两个不同 Value，应只留第一条：%+v", got)
	}
}

// TestValidEvidence 证据必须非空且逐字出现在目标段。
func TestValidEvidence(t *testing.T) {
	if validEvidence("", "abc") || validEvidence("xyz", "abc") {
		t.Fatal("空证据与不在目标段的证据必须拒绝")
	}
	if !validEvidence("abc", "xxabcxx") {
		t.Fatal("逐字出现的证据必须接受")
	}
}

// TestValidReasonRejectsFormatPlaceholders 纯格式占位符不得充当映射说明。
func TestValidReasonRejectsFormatPlaceholders(t *testing.T) {
	// 工单165 第4段反向对照：yyyy-MM-dd 不得放行 2026年9月15日 的真丢数。
	for _, r := range []string{"yyyy-MM-dd HH:mm:ss", "TBD", "xxxx", "mm/dd"} {
		if validReason(r, "15") {
			t.Errorf("纯格式占位符 %q 不得算映射说明", r)
		}
	}
	if !validReason("July 是 7 月的英文月份名", "7") {
		t.Fatal("含数值映射的理由必须接受")
	}
}

// TestExtractJSONObject 模型输出可带前后解释，JSON 对象须被正确截取。
func TestExtractJSONObject(t *testing.T) {
	in := "好的，结果如下：{\"claims\":[{\"literal\":\"7\",\"evidence\":\"July\",\"reason\":\"July 是 7 月\"}]} 以上。"
	want := `{"claims":[{"literal":"7","evidence":"July","reason":"July 是 7 月"}]}`
	if got := extractJSONObject(in); got != want {
		t.Fatalf("JSON 截取失败：got %q want %q", got, want)
	}
	// 字符串值里带 } 不得提前截断。
	in2 := `{"evidence":"a}b","reason":"x"} tail`
	if got := extractJSONObject(in2); got != `{"evidence":"a}b","reason":"x"}` {
		t.Fatalf("字符串内 } 被误判为对象结束：%q", got)
	}
}

// TestSwitches 认领开关与超时/上限的默认与钳制口径。
func TestSwitches(t *testing.T) {
	t.Setenv("NUM_SEMANTIC_CLAIM", "0")
	if NumberClaimsEnabled() {
		t.Fatal("NUM_SEMANTIC_CLAIM=0 应关闭认领层")
	}
	t.Setenv("NUM_SEMANTIC_CLAIM", "1")
	if !NumberClaimsEnabled() {
		t.Fatal("默认开")
	}
	if got := claimTimeoutSec(); got < 5 || got > 60 {
		t.Fatalf("超时钳 5-60，实得 %d", got)
	}
}

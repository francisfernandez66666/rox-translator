// ============ translationqa/brand_gate_test.go · 职责说明 ============
// 品牌统一 resolver 的断言锁（2026-12-09 工单 T20261209095528FK5 批）。
// 四条锁分别钉住：全表可读、Verbatim 由写法相等推导（不按语言）、
// 段级写库判据能拦音译、提示词不按目标语言分叉。
// 每条都带反向对照，防止「函数恒真」造成假绿。
// =============================================
package translationqa

import (
	"strings"
	"testing"
)

// TestBrandPolicyForCoversAllTableEntries 正向：内嵌品牌表的每条都能被 resolver 读出。
// 反向：无关源段不得命中任何品牌（否则提示词会凭空多出硬要求）。
func TestBrandPolicyForCoversAllTableEntries(t *testing.T) {
	p := BaselinePolicy()
	entries := BrandSnapshot().Entries
	if len(entries) == 0 {
		t.Fatal("品牌知识库表为空，测试失去射程")
	}
	for _, want := range entries {
		got := p.For(want.Name, "he")
		found := false
		for _, e := range got {
			if e.Source == want.Name && e.Canonical == want.Canonical {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("品牌 %q 未从 BaselinePolicy 读出规定写法 %q；实得 %+v", want.Name, want.Canonical, got)
		}
	}
	if got := p.For("今天天气不错，和品牌毫无关系。", "he"); len(got) != 0 {
		t.Errorf("无关源段不应命中品牌，实得 %+v", got)
	}
}

// TestBrandVerbatimFlagFollowsCanonicalNotLanguage 正向：规定写法＝源文写法 ⇒ Verbatim。
// 反向：奇瑞→צ'רי 属本地化译法，Verbatim 必须为假；判据里没有语言参数。
func TestBrandVerbatimFlagFollowsCanonicalNotLanguage(t *testing.T) {
	p := BaselinePolicy()
	for _, name := range []string{"Coze", "Dify", "ROX"} {
		got := p.For(name, "he")
		if len(got) == 0 || !got[0].Verbatim {
			t.Errorf("%q 应判 Verbatim，实得 %+v", name, got)
		}
	}
	got := p.For("奇瑞", "he")
	if len(got) == 0 || got[0].Verbatim {
		t.Errorf("奇瑞→צ'רי 不应判 Verbatim，实得 %+v", got)
	}
}

// TestBrandVerbatimUsableRejectsTransliteration 正向：字面出现 Coze/Dify 放行。
// 反向：音译成 קוז/דיפיי 必须拒绝（工单 146 的真实错法）。
func TestBrandVerbatimUsableRejectsTransliteration(t *testing.T) {
	p := BaselinePolicy()
	src := "通用智能体平台 （Coze / Dify 等低代码 Agent）"
	if BrandVerbatimUsable(src, "פלטפורמה כללית לסוכנים חכמים (קוז / דיפיי)", "he", p) {
		t.Fatal("音译写法被写库判据放行，坏译文会二次命中")
	}
	if !BrandVerbatimUsable(src, "平台 (Coze / Dify) 等", "he", p) {
		t.Fatal("字面保留规定写法却被写库判据拒绝")
	}
}

// TestBrandPromptConstraintLanguageNeutral 正向：命中 Verbatim 品牌时输出硬要求句。
// 反向：无命中返回空串；函数签名没有 lang，不存在按语言分叉的空间。
func TestBrandPromptConstraintLanguageNeutral(t *testing.T) {
	p := BaselinePolicy()
	got := BrandPromptConstraint("通用智能体平台 （Coze / Dify 等）", p)
	for _, name := range []string{"Coze", "Dify", "Hard requirement"} {
		if !strings.Contains(got, name) {
			t.Errorf("品牌硬要求缺少 %q：%q", name, got)
		}
	}
	if got := BrandPromptConstraint("今天天气不错", p); got != "" {
		t.Errorf("无品牌命中应返回空串，实得 %q", got)
	}
}

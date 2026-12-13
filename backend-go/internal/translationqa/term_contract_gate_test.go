// ============ term_contract_gate_test.go · 工单150 A1/D6：术语唯一出口与跨面等值锁 ============
// D6：glossary.targets[lang].target 是唯一 canonical；documentBlacklist / hebrewTermRules /
// repair_dict 三面对交集词必须与之一致，任一不等即红（禁"三处各写一套、改一处漏一处"）。
// A1：TermsFor 按 lang 查表，某语种无行 ⇒ no-op；alias 只放行、不进 Banned。
// ============================================
package translationqa

import (
	"strings"
	"testing"

	segGate "translator/internal/gate"
)

// TestGlossaryMultiLangShape glossary 必须是多语种结构：19 词 × 12 语种，he 齐全。
func TestGlossaryMultiLangShape(t *testing.T) {
	_ = loadAll()
	if len(glossaryData.Entries) != 19 {
		t.Fatalf("glossary 应 19 词，实得 %d", len(glossaryData.Entries))
	}
	langs := []string{"he", "en", "zh-hant", "ja", "ko", "de", "fr", "es", "pt", "ru", "ar", "th"}
	for _, e := range glossaryData.Entries {
		if len(e.Targets) != len(langs) {
			t.Errorf("词 %q 语种数应 %d，实得 %d", e.Source, len(langs), len(e.Targets))
		}
		for _, l := range langs {
			if _, _, ok := e.TermFor(l); !ok {
				t.Errorf("词 %q 缺语种 %q 的定稿", e.Source, l)
			}
		}
	}
}

// TestTermsForIsLangDataDriven TermsFor 按 lang 查表；无数据语种 no-op（不回退 he/en）。
func TestTermsForIsLangDataDriven(t *testing.T) {
	if got := TermsFor("线索 科目", "xx-nonexistent"); len(got) != 0 {
		t.Fatalf("无数据语种必须 no-op，实得 %v", got)
	}
	he := TermsFor("线索 科目", "he")
	en := TermsFor("线索 科目", "en")
	if len(he) == 0 || len(en) == 0 {
		t.Fatal("he/en 都应命中术语")
	}
	if he[0].Target == en[0].Target {
		t.Fatalf("不同语种的 canonical 不得相同：he=%q en=%q", he[0].Target, en[0].Target)
	}
}

// TestCrossFaceCanonicalEquality D6：glossary ∩ 三面 的 canonical 逐 (source,lang) 相等。
func TestCrossFaceCanonicalEquality(t *testing.T) {
	_ = loadAll()
	canon := map[string]string{}
	for _, e := range glossaryData.Entries {
		canon[e.Source] = e.Target
	}
	// 射程自证①：documentBlacklist 中属于 glossary 词集的硬约束不许从 glossary 被删
	//（防两面同删恒绿）。ROX LEAD-AI 是品牌，走 brand_knowledge，不在 glossary 交集内。
	for _, r := range documentBlacklist {
		if r.Source == "ROX LEAD-AI" {
			continue
		}
		if _, ok := canon[r.Source]; !ok {
			t.Errorf("documentBlacklist 硬词 %q 在 glossary 已不存在", r.Source)
		}
	}
	// documentBlacklist.Required
	for _, r := range documentBlacklist {
		if want, ok := canon[r.Source]; ok && r.Required != want {
			t.Errorf("documentBlacklist 词 %q canonical=%q ≠ glossary %q", r.Source, r.Required, want)
		}
	}
	// hebrewTermRules.Required（段级）
	for _, r := range segGate.HebrewTermRules() {
		if want, ok := canon[r.Source]; ok && r.Required != want {
			t.Errorf("hebrewTermRules 词 %q canonical=%q ≠ glossary %q", r.Source, r.Required, want)
		}
	}
	// properNounOptions 与 glossary 的专名条目同判：canonical（首个允许写法）必须等于 glossary。
	for _, name := range []string{"阿联酋", "欧美"} {
		allowed, ok := properNounOptions[name]
		if !ok || len(allowed) == 0 {
			t.Errorf("properNounOptions 缺专名 %q", name)
			continue
		}
		if want, inGlossary := canon[name]; inGlossary && foldQuote(allowed[0]) != foldQuote(want) {
			t.Errorf("properNounOptions 专名 %q canonical=%q ≠ glossary %q", name, allowed[0], want)
		}
	}
	// repair_dict.right（只比唯一正确解、不含 0901 版本标记的规则）
	for _, r := range repairData.Rules {
		if want, ok := canon[r.Source]; ok && r.Mode == "auto" {
			// 副本的 right 带 0901 版本标记（SRC-01 保真项），单独豁免，不参与 canonical 等值。
			if r.Source == "副本" {
				continue
			}
			if r.Right != want {
				t.Errorf("repair_dict 词 %q right=%q ≠ glossary %q", r.Source, r.Right, want)
			}
		}
	}
}

// TestAliasFollowsSharedRuler A1.3：alias 命中即已遵循（旧写法不判死），Banned 不受 alias 影响。
func TestAliasFollowsSharedRuler(t *testing.T) {
	// 旧写法 ליד 是 לידים 的 alias ⇒ TermFollows 判已遵循。
	if !segGate.TermFollows("הליד נשען", "לידים", []string{"ליד"}) {
		t.Fatal("alias ליד 命中应视为已遵循 canonical לידים")
	}
	// gershayim 折叠：ASCII 引号写法也可放行。
	if !segGate.TermFollows("אירופה וארה\"ב", "אירופה וארה״ב", nil) {
		t.Fatal("gershayim 折叠应放行 ASCII 引号写法")
	}
	// alias 不进 Banned：错误写法仍被 containsTerm 命中。
	if !containsTerm("אנחנו אוספים סימפטומים", "סימפטומים") {
		t.Fatal("Banned 词必须仍被判命中")
	}
}

// TestTermP0ViolationIsHardOnly C1：术语拒绝只拦 TERM-01 黑名单级硬约束。
func TestTermP0ViolationIsHardOnly(t *testing.T) {
	if got := TermP0Violation("科目说明", "מדעים עסקה", "he"); !strings.Contains(got, "סעיף") {
		t.Fatalf("硬约束误译应被拒并点名 canonical，实得 %q", got)
	}
	if got := TermP0Violation("科目说明", "סעיף עסקה", "he"); got != "" {
		t.Fatalf("用了 canonical 应放行，实得 %q", got)
	}
	// 非硬约束词（如 AI）不拦。
	if got := TermP0Violation("使用 AI 能力", "使用能力", "zh-hant"); got != "" {
		t.Fatalf("非硬约束词不该被 TermP0Violation 拦，实得 %q", got)
	}
}

// foldQuote 折叠 gershayim 与 ASCII 引号（专名 canonical 的两种合法写法同判）。
func foldQuote(s string) string { return strings.ReplaceAll(s, "\u05f4", `"`) }

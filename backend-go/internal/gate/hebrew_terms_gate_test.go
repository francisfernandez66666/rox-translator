// ============ hebrew_terms_gate_test.go · 职责说明 ============
// S6「希伯来语术语纠错」锁（★ 2026-11-29 批）。
// 六条腿：语境闸（源不含概念不判）／规定译法不误杀／同段并存也判（反向腿）／
// 只对 he 生效／接线进 RunWithTerms／表出口是副本（防闸门被数据反过来改写）。
package gate

import (
	"strings"
	"testing"
)

// TestHebrewTermViolationsContextual 现网形态：源文含「线索」、译文写成 סימפטומים（症状）
// ⇒ 命中；源文不含「线索」时同一句译文**不命中**（语境闸）。
func TestHebrewTermViolationsContextual(t *testing.T) {
	bad := "אנחנו אוספים סימפטומים חדשים כל יום"
	if v := HebrewTermViolations("我们每天收集新的线索", bad); len(v) != 1 {
		t.Fatalf("源含「线索」+ 译文含 סימפטומים 必须命中 1 条，实得 %v", v)
	} else if !strings.Contains(v[0], "线索") || !strings.Contains(v[0], "ליד") {
		t.Fatalf("失败文案必须点名源概念与规定译法：%q", v[0])
	}
	if v := HebrewTermViolations("我们每天收集新的数据", bad); len(v) != 0 {
		t.Fatalf("源文不含「线索」时不得命中（正常希伯来语用词），实得 %v", v)
	}
}

// TestHebrewTermRequiredPresent 规定译法本身不是错译：源含「成交」、译文含 סגירת עסקה ⇒ 通过。
// 同一句里同时出现规定译法与错译（חסד）仍必须判（这条是反向腿：KB 检查 9 只看"有没有"）。
func TestHebrewTermRequiredPresent(t *testing.T) {
	good := "הלקוח סימן סגירת עסקה מוצלחת"
	if v := HebrewTermViolations("这单成交了", good); len(v) != 0 {
		t.Fatalf("规定译法不得被判成错译，实得 %v", v)
	}
	mixed := "הלקוח סימן סגירת עסקה, זה חסד גדול"
	if v := HebrewTermViolations("这单成交了", mixed); len(v) != 1 || !strings.Contains(v[0], "חסד") {
		t.Fatalf("同段并存时反向腿必须命中 חסד，实得 %v", v)
	}
}

// TestHebrewTermEuropeNotMiddleEast 复核新增项：源含「欧美」、译文写成 המזרח התיכון（中东）
// ⇒ 命中（方向性事实错误）。源文不含「欧美」时不判。
func TestHebrewTermEuropeNotMiddleEast(t *testing.T) {
	bad := "השווקים המזרח התיכון גדלים"
	if v := HebrewTermViolations("欧美市场需求旺盛", bad); len(v) != 1 {
		t.Fatalf("欧美→המזרח התיכון 必须命中，实得 %v", v)
	}
	if v := HebrewTermViolations("中东市场需求旺盛", bad); len(v) != 0 {
		t.Fatalf("源文本来就是「中东」时不得判错译，实得 %v", v)
	}
}

// TestHebrewTermRunsOnlyForHe 非 he 目标语一律跳过（不产生 Check 项）。
func TestHebrewTermRunsOnlyForHe(t *testing.T) {
	if c := checkHebrewTermsKeep("我们每天收集新的线索", "en", "we collect symptoms daily"); c != nil {
		t.Fatalf("非 he 目标语必须跳过，实得 %+v", c)
	}
	// 源文不含表中任何概念 ⇒ 不适用（返回 nil，不产生 Check 项）。
	if c := checkHebrewTermsKeep("今天天气不错", "he", "מזג האוויר נעים היום"); c != nil {
		t.Fatalf("源文不含概念时必须跳过，实得 %+v", c)
	}
}

// TestHebrewTermRunsInsideRunWithTerms 接线腿：检查 15 必须真的挂在 RunWithTerms 上。
// 只测纯函数等于测了一半——判据级断言代替不了守卫级（AGENTS §三）。
func TestHebrewTermRunsInsideRunWithTerms(t *testing.T) {
	src := "我们每天收集新的线索，并同步到知识库。"
	tr := "אנחנו אוספים סימפטומים חדשים ומעבירים לאגן הידע"
	res := RunWithTerms(src, "he", tr, nil)
	if res.Pass {
		t.Fatalf("命中两条错译时整体必须不通过：%+v", res.Checks)
	}
	var hit *Check
	for i := range res.Checks {
		if res.Checks[i].Name == CheckHebrewTerms {
			hit = &res.Checks[i]
		}
	}
	if hit == nil {
		t.Fatalf("RunWithTerms 必须产生检查项「%s」，实得 %+v", CheckHebrewTerms, res.Checks)
	}
	if hit.Pass {
		t.Fatalf("检查项必须判不通过：%+v", hit)
	}
	if !strings.Contains(hit.Detail, "סימפטומים") || !strings.Contains(hit.Detail, "אגן הידע") {
		t.Fatalf("Detail 必须点名两条错译：%q", hit.Detail)
	}

	// 正向对照：同一段用规定译法 ⇒ 该项通过。
	ok := RunWithTerms(src, "he", "אנחנו אוספים לידים חדשים ומעבירים למאגר ידע", nil)
	for _, c := range ok.Checks {
		if c.Name == CheckHebrewTerms && !c.Pass {
			t.Fatalf("规定译法必须通过，实得 %+v", c)
		}
	}
}

// TestHebrewTermRulesExportIsCopy 出口必须是副本：调用方改返回值不许改到闸门判据。
func TestHebrewTermRulesExportIsCopy(t *testing.T) {
	rules := HebrewTermRules()
	if len(rules) != 17 {
		t.Fatalf("现读应为 17 条（16 DOCX + 欧美），实得 %d", len(rules))
	}
	rules[0].Source = "被改坏的源词"
	rules[0].Banned[0] = "被改坏的错译"
	fresh := HebrewTermRules()
	if fresh[0].Source != "线索" || fresh[0].Banned[0] != "סימפטומים" {
		t.Fatalf("出口未做深拷贝，闸门判据被调用方改写：%+v", fresh[0])
	}
}

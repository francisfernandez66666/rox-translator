// ============ translationqa/repair_test.go · 职责说明 ============
// 译前注入与译后修复的定向测试。
// 重点锁住两条边界：只替换源文实际命中的唯一正确解；不越界补内容。
// =============================================
package translationqa

import (
	"strings"
	"testing"
)

// TestRepairOnlyAutoRules 验证自动修复只处理唯一正确解。
func TestRepairOnlyAutoRules(t *testing.T) {
	src := "不匹配线索退回孵化池，由第三方公开数据完成评分模型与分层分组引擎打标。"
	tr := "לידים שאינם מתאימים מוחזרים למאגר הדגירה; משלושה צדדים; מודל דיפלוי זיכרון; מחלקות מפורגנות."
	fixed, n := Repair(src, tr, "he")
	if n < 4 {
		t.Fatalf("应至少修复 4 处，实际 %d：%s", n, fixed)
	}
	for _, want := range []string{"בריכת אינקובציה", "ממקורות צד שלישי", "מודל ניקוד", "מנוע פילוח וקיבוץ"} {
		if !strings.Contains(fixed, want) {
			t.Errorf("修复结果缺少 %s：%s", want, fixed)
		}
	}
	// 非 he 语言不动。
	if out, n := Repair(src, tr, "en"); n != 0 || out != tr {
		t.Errorf("非 he 应保持原样，实际 n=%d out=%s", n, out)
	}
}

// TestTermsForAndPromptConstraints 验证术语按源文命中挑选，约束句按源文异常出现。
func TestTermsForAndPromptConstraints(t *testing.T) {
	src := "评分模型与孵化池；标题 **7****6****1**；（待画）"
	terms := TermsFor(src, "he")
	if len(terms) < 2 {
		t.Fatalf("应命中至少 2 条术语，实际 %d", len(terms))
	}
	hasModel, hasPool := false, false
	for _, p := range terms {
		switch p.Source {
		case "评分模型":
			hasModel = p.Target == "מודל ניקוד"
		case "孵化池":
			hasPool = p.Target == "בריכת אינקובציה"
		}
	}
	if !hasModel || !hasPool {
		t.Errorf("定稿译法不符：%+v", terms)
	}
	c := PromptConstraints(src, "he")
	if !strings.Contains(c, "761") || !strings.Contains(c, "占位说明") {
		t.Errorf("约束句缺少源文异常项：%s", c)
	}
	if PromptConstraints(src, "en") != "" {
		t.Error("非 he 不应注入约束句")
	}
}

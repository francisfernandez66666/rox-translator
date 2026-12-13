// ============ translationqa/repair_test.go · 职责说明 ============
// 译前注入与译后修复的定向测试。
// 重点锁住两条边界：只替换源文实际命中的唯一正确解；不越界补内容。
// =============================================
package translationqa

import (
	"strings"
	"testing"

	segGate "translator/internal/gate"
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

// TestRepairLeadsNotBirth 演示站工单 T202612060807257R3 的终因锁（2026-12-06）：
// 第 52/182 段把「线索」译成 `לידה`（分娩），TERM-01 P0 整单驳回；术语表有 לידים，
// 但修复字典漏了这一错译形态 ⇒ 门禁报得出、修不掉。本锁同时钉正向修复与反向不越界。
func TestRepairLeadsNotBirth(t *testing.T) {
	src := "曝光→线索→沟通→到店→成交漏斗可视化，线索/到店/订单成本精确计算。"
	tr := "חשיפה→לידה→תקשורת→ביקור→עסקה; עלות לידה/ביקור/הזמנה."
	fixed, n := Repair(src, tr, "he")
	if n < 2 || strings.Contains(fixed, "לידה") || !strings.Contains(fixed, "לידים") {
		t.Fatalf("源段含「线索」时所有 לידה 必须修成 לידים（n=%d）：%s", n, fixed)
	}
	// 反向对照：源段没有「线索」时，合法的分娩语境不许被误改（判据不是恒真）。
	src2 := "产假与分娩流程说明。"
	tr2 := "הסבר על חופשת לידה ותהליך הלידה."
	out2, n2 := Repair(src2, tr2, "he")
	if n2 != 0 || out2 != tr2 {
		t.Errorf("无「线索」的源段不许动分娩词：n=%d out=%s", n2, out2)
	}
}

// TestMarkdownHeadingNumberEquivalence 验证 Markdown 转义标题号与目标语普通写法视为同一数字。
func TestMarkdownHeadingNumberEquivalence(t *testing.T) {
	for _, tc := range []struct{ src, tr string }{
		{`**5\.1 三条路线总览**`, `**5.1 סקירה כללית**`},
		{`**5****\.1 三条路线总览**`, `**5****.1 סקירה כללית**`},
		{`**7****6****1 组织架构**`, `**761 ארגון**`},
	} {
		srcNorm, trNorm := normalizeNumberPair(tc.src, tc.tr)
		missing, extra := segGate.NumberAudit(srcNorm, trNorm)
		if len(missing) != 0 || len(extra) != 0 {
			t.Fatalf("标题号应等价，src=%q tr=%q missing=%v extra=%v", tc.src, tc.tr, missing, extra)
		}
	}
}

// TestNumericRangeEquivalence 验证「150–250 万」与「1,500,000–2,500,000」不误报。
func TestNumericRangeEquivalence(t *testing.T) {
	src := `|150–250 万<br>|2 个月 POC 上线|`
	tr := `|1,500,000–2,500,000<br>|2 חודשים POC ראשונה|`
	srcNorm, trNorm := normalizeNumberPair(src, tr)
	missing, extra := segGate.NumberAudit(srcNorm, trNorm)
	if len(missing) != 0 || len(extra) != 0 {
		t.Fatalf("数值区间应等价，srcNorm=%q trNorm=%q missing=%v extra=%v", srcNorm, trNorm, missing, extra)
	}
}

// TestTermsForAndPromptConstraints 验证术语按源文命中挑选，约束句按源文异常出现。
func TestTermsForAndPromptConstraints(t *testing.T) {
	src := "评分模型与孵化池；标题 **7****6****1**；（待画）；# ROX LEAD-AI 项目立项与实施方案 0901 副本"
	terms := TermsFor(src, "he")
	if len(terms) < 2 {
		t.Fatalf("应命中至少 2 条术语，实际 %d", len(terms))
	}
	hasModel, hasPool, hasCopy := false, false, false
	for _, p := range terms {
		switch p.Source {
		case "评分模型":
			hasModel = p.Target == "מודל ניקוד"
		case "孵化池":
			hasPool = p.Target == "בריכת אינקובציה"
		case "副本":
			hasCopy = p.Target == "עותק"
		}
	}
	if !hasModel || !hasPool || !hasCopy {
		t.Errorf("定稿译法不符：%+v", terms)
	}
	c := PromptConstraints(src, "he")
	if !strings.Contains(c, "761") || !strings.Contains(c, "占位说明") {
		t.Errorf("约束句缺少源文异常项：%s", c)
	}
	if !strings.Contains(c, "0901") || !strings.Contains(c, "עותק") {
		t.Errorf("约束句缺少标题保真项：%s", c)
	}
	// 反向对照：源文没有 0901 时不得注入标题约束，否则恒真、判据无射程。
	if plain := PromptConstraints("这是一段没有异常的正文", "he"); strings.Contains(plain, "0901") {
		t.Errorf("无关源文不应注入标题约束：%s", plain)
	}
	// ★ 工单150 A1（二次核验）：非 he 有数据语种必须拿到通用约束句，
	// 且标题保真用该语种 canonical，不借用 he 的 עותק；无数据语种仍 no-op。
	en := PromptConstraints(src, "en")
	if en == "" || !strings.Contains(en, "0901") || !strings.Contains(en, "Copy") {
		t.Errorf("en 应注入通用约束句并用本语种定稿译法，实得 %q", en)
	}
	if strings.Contains(en, "עותק") {
		t.Errorf("非 he 约束句借用了 he 的译法：%q", en)
	}
	if got := PromptConstraints(src, "xx-none"); got != "" {
		t.Errorf("无数据语种应 no-op，实得 %q", got)
	}
}

// TestRepairTitleCopyVariants 验证标题副本的译后修复字典：
// 明确错译走 auto 替换，正文合法「拍照」语境不得被误伤。
func TestRepairTitleCopyVariants(t *testing.T) {
	src := "# ROX LEAD-AI 项目立项与实施方案 0901 副本"
	fixed, n := Repair(src, "# ROX LEAD-AI פרויקט 0901 צילום", "he")
	if n == 0 || !strings.Contains(fixed, "0901 עותק") {
		t.Errorf("明确错译未被修复：fixed=%q n=%d", fixed, n)
	}
	// 射程反证：源文不含「副本」时同样译文不得被替换。
	plain := "我在店里拍了一张照片"
	out, m := Repair(plain, "צילום", "he")
	if m != 0 || out != "צילום" {
		t.Errorf("无副本源文不应触发修复：out=%q n=%d", out, m)
	}
}

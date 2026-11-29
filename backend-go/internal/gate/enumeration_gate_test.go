// ============ enumeration_gate_test.go · 职责说明 ============
// S1「枚举标记守恒」锁（★ 2026-11-29 批）。
// 五条腿：缺号+重号（现网第 66 行形态）／多出不判死／三族隔离／接线进 RunWithTerms／
// 不适用时不产生 Check 项（fail-soft 不误伤普通文本）。
package gate

import (
	"strings"
	"testing"
)

// TestEnumerationMissingAndDuplicate 现网第 66 行形态：源 ①–⑥，译 ①–⑤ 且 ⑤ 重复。
// 期望 missing={6}、duplicated={5}，且整条检查不通过。
func TestEnumerationMissingAndDuplicate(t *testing.T) {
	src := "① פתיחה\n② הכנה\n③ הפעלה\n④ התאמה\n⑤ בדיקה\n⑥ סיום"
	tr := "① פתיחה\n② הכנה\n③ הפעלה\n④ התאמה\n⑤ בדיקה\n⑤ התאמה"
	missing, duplicated, extra := EnumerationAudit(src, tr)
	if len(missing) != 1 || missing[0] != 6 {
		t.Fatalf("应缺 ⑥（键 6），实得 missing=%v", missing)
	}
	if len(duplicated) != 1 || duplicated[0] != 5 {
		t.Fatalf("应重复 ⑤（键 5），实得 duplicated=%v", duplicated)
	}
	if len(extra) != 0 {
		t.Fatalf("不应有多出标记，实得 extra=%v", extra)
	}
	c := checkEnumerationKeep(src, tr)
	if c == nil || c.Pass {
		t.Fatalf("缺号+重号必须判不通过，实得 %+v", c)
	}
	if !strings.Contains(c.Detail, "缺失") || !strings.Contains(c.Detail, "重复") {
		t.Fatalf("Detail 必须点名缺失与重复两档：%q", c.Detail)
	}
}

// TestEnumerationExtraIsNotFatal 译侧多出源侧没有的号：只记读数、不判死。
func TestEnumerationExtraIsNotFatal(t *testing.T) {
	src := "① 甲\n② 乙"
	tr := "① 甲\n② 乙\n⑦ 丙"
	missing, duplicated, extra := EnumerationAudit(src, tr)
	if len(missing) != 0 || len(duplicated) != 0 {
		t.Fatalf("不应缺号/重号：missing=%v duplicated=%v", missing, duplicated)
	}
	if len(extra) != 1 || extra[0] != 7 {
		t.Fatalf("应多出 ⑦（键 7），实得 extra=%v", extra)
	}
	c := checkEnumerationKeep(src, tr)
	if c == nil || !c.Pass {
		t.Fatalf("多出标记不许判死，实得 %+v", c)
	}
	if !strings.Contains(c.Detail, "多出") {
		t.Fatalf("通过态也应留一行读数：%q", c.Detail)
	}
}

// TestEnumerationFamilyIsolation ① 与 ⑴ 是两个族，不互相顶替。
func TestEnumerationFamilyIsolation(t *testing.T) {
	src := "① 甲\n② 乙\n⑴ 丙\n⑵ 丁"
	// 译侧把 ⑴ 写成了 ①：① 变成 2 次（重复）、⑴ 缺失。
	tr := "① 甲\n② 乙\n① 丙\n⑵ 丁"
	missing, duplicated, _ := EnumerationAudit(src, tr)
	if len(missing) != 1 || missing[0] != enumKey(enumFamParen, 1) {
		t.Fatalf("应缺 ⑴（键 %d），实得 missing=%v", enumKey(enumFamParen, 1), missing)
	}
	if len(duplicated) != 1 || duplicated[0] != enumKey(enumFamCircled, 1) {
		t.Fatalf("应重复 ①（键 %d），实得 duplicated=%v", enumKey(enumFamCircled, 1), duplicated)
	}
	if c := checkEnumerationKeep(src, tr); c == nil || c.Pass {
		t.Fatalf("跨族顶替必须判不通过，实得 %+v", c)
	}
}

// TestEnumerationRunsInsideRunWithTerms 接线腿：检查必须真的挂在 RunWithTerms 上。
func TestEnumerationRunsInsideRunWithTerms(t *testing.T) {
	src := "① 甲\n② 乙\n③ 丙"
	tr := "① A\n② B" // ③ 丢失
	g := RunWithTerms(src, "he", tr, nil)
	found := false
	for _, c := range g.Checks {
		if c.Name == CheckEnumerationKeep {
			found = true
			if c.Pass {
				t.Fatalf("缺 ③ 时检查项必须不通过：%+v", c)
			}
		}
	}
	if !found {
		t.Fatalf("RunWithTerms 必须出现 %q 检查项：%+v", CheckEnumerationKeep, g.Checks)
	}
	if g.Pass {
		t.Fatal("缺号时整体 Pass 必须为 false")
	}
}

// TestEnumerationNotApplicableSkips 不适用时**不产生 Check 项**（普通文本零影响）。
func TestEnumerationNotApplicableSkips(t *testing.T) {
	cases := []struct{ name, src string }{
		{"无标记", "普通一句话。"},
		{"单标记不成并列结构", "请见 ① 号文件。"},
		{"两族各一个也不成结构", "① 甲 ⑴ 乙"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := checkEnumerationKeep(c.src, c.src); got != nil {
				t.Fatalf("不适用时应返回 nil，实得 %+v", got)
			}
		})
	}
}

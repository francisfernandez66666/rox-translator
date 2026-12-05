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
	c := checkEnumerationKeep(src, tr, enumerationLooseApplicable)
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
	c := checkEnumerationKeep(src, tr, enumerationLooseApplicable)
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
	if c := checkEnumerationKeep(src, tr, enumerationLooseApplicable); c == nil || c.Pass {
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
			if got := checkEnumerationKeep(c.src, c.src, enumerationLooseApplicable); got != nil {
				t.Fatalf("不适用时应返回 nil，实得 %+v", got)
			}
		})
	}
}

// ============ ★ 2026-12-04 C1 追加：§2.5 选项 B 容忍腿 + 段级严格档 ============

// TestEnumerationTolerationSameOrdinalDigitPrefix 同序号纯数字行首视为"该序号仍被表达"（用户裁决 B）。
// 反例同批钉住：`④ → 3.` 是**换了一个号**，必须判缺——容忍只放同序号，不放宽成"任意数字"。
func TestEnumerationTolerationSameOrdinalDigitPrefix(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		tr       string
		wantMiss []int
		wantPass bool
	}{
		{name: "4. 同序号", src: "④ 分发", tr: "4. Distribution", wantMiss: nil, wantPass: true},
		{name: "4) 同序号", src: "④ 分发", tr: "4) Distribution", wantMiss: nil, wantPass: true},
		{name: "(4) 同序号", src: "④ 分发", tr: "(4) Distribution", wantMiss: nil, wantPass: true},
		{name: "4、同序号", src: "④ 分发", tr: "4、分发", wantMiss: nil, wantPass: true},
		{name: "3. 换号必须判缺", src: "④ 分发", tr: "3. Distribution", wantMiss: []int{4}, wantPass: false},
		{name: "阿拉伯数字行中不算", src: "④ 分发", tr: "Distribution 4.", wantMiss: []int{4}, wantPass: false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			missing, dup, _ := EnumerationAudit(c.src, c.tr)
			if len(missing) != len(c.wantMiss) {
				t.Fatalf("missing 期望 %v，实得 %v", c.wantMiss, missing)
			}
			for i := range c.wantMiss {
				if missing[i] != c.wantMiss[i] {
					t.Fatalf("missing 期望 %v，实得 %v", c.wantMiss, missing)
				}
			}
			if len(dup) != 0 {
				t.Fatalf("本组不应有重复档，实得 %v", dup)
			}
			got := checkEnumerationKeep(c.src, c.tr, enumerationStrictApplicable)
			pass := got == nil || got.Pass
			if pass != c.wantPass {
				t.Fatalf("Pass 期望 %v，实得 %+v", c.wantPass, got)
			}
		})
	}
}

// TestEnumerationTolerationRequiresLineAlignment 行数不等时**不启用**容忍（哪一行对应哪一行不可知）。
// 这一条是容忍腿的射程边界：多行片段被合并/拆开时，纯数字行首可能属于别的结构。
func TestEnumerationTolerationRequiresLineAlignment(t *testing.T) {
	src := "④ 甲\n⑤ 乙"
	tr := "4. A 5. B" // 两行并一行
	missing, _, _ := EnumerationAudit(src, tr)
	if len(missing) == 0 {
		t.Fatalf("行数不等时容忍腿必须关闭、缺号必须报出，实得 missing=%v", missing)
	}
}

// TestEnumerationStrictApplicableByLeadingMarker 段级严格档：行首标记（哪怕同族只有 1 个）也算适用。
// 理由：行首标记是排版结构 token，丢了就是丢事实；正文里零散的 ① 不构成结构（仍走宽松档）。
func TestEnumerationStrictApplicableByLeadingMarker(t *testing.T) {
	// 单个行首标记：宽松档不适用（同族 <2），严格档适用。
	lead := "④ 分发"
	if enumerationLooseApplicable(lead, EnumerationMarkers(lead)) {
		t.Fatal("单个行首标记不应触发宽松档（避免正文一个 ① 就重译）")
	}
	if !enumerationStrictApplicable(lead, EnumerationMarkers(lead)) {
		t.Fatal("行首标记必须触发严格档")
	}
	// 表格行：`|④ 分发|…|` 的标记也在行首（跳过 `|`）。
	table := "|④ 分发|说明|"
	if !enumerationStrictApplicable(table, EnumerationMarkers(table)) {
		t.Fatal("表格行首标记必须触发严格档（行首修饰符跳过口径）")
	}
	// 正文行中：不触发严格档。
	mid := "请见 ① 号文件。"
	if enumerationStrictApplicable(mid, EnumerationMarkers(mid)) {
		t.Fatal("行中标记不应触发严格档")
	}
}

// TestCheckEnumerationKeepStrictUsesSharedName 严格档与宽松档共用同一个对外检查项名（前端/词典不多一个键）。
func TestCheckEnumerationKeepStrictUsesSharedName(t *testing.T) {
	c := CheckEnumerationKeepStrict("④ 分发", "Distribution")
	if c == nil || c.Pass {
		t.Fatalf("`④ 分发` 丢标记必须判不通过，实得 %+v", c)
	}
	if c.Name != CheckEnumerationKeep {
		t.Fatalf("检查项名必须是 %q，实得 %q", CheckEnumerationKeep, c.Name)
	}
	ok := CheckEnumerationKeepStrict("④ 分发", "4. Distribution")
	if ok != nil && !ok.Pass {
		t.Fatalf("同序号纯数字行首必须放行，实得 %+v", ok)
	}
}

// TestLeadingEnumerationRun 行首连续前缀的抽取口径（C3 确定性回贴的唯一输入）。
func TestLeadingEnumerationRun(t *testing.T) {
	cases := []struct {
		name string
		line string
		want []int
	}{
		{"单标记含空格", "④ 分发", []int{4}},
		{"表格行跳过竖线", "|④ 分发|说明|", []int{4}},
		{"列表行跳过减号", "- ④ 分发", []int{4}},
		{"多标记连写", "①②③ 标题", []int{1, 2, 3}},
		{"多标记夹空白", "① ② ③ 标题", []int{1, 2, 3}},
		{"行中分散只取前缀", "① 需求 ② 线索", []int{1}},
		{"无标记", "普通一句话", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := LeadingEnumerationRun(c.line)
			if len(got) != len(c.want) {
				t.Fatalf("期望 %v，实得 %v", c.want, got)
			}
			for i := range c.want {
				if got[i] != c.want[i] {
					t.Fatalf("期望 %v，实得 %v", c.want, got)
				}
			}
		})
	}
}

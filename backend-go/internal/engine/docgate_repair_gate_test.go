// ============ docgate_repair_gate_test.go · 职责说明 ============
// ★ 2026-12-04 C3「先修、再回退、最后才拒」的行为锁。
//
// 现网工单 T20261202163403KCP：一行 `④ 分发` 的希伯来语译文丢了行首 `④`，
// 文档级 STR-04 判定后**整单驳回**，客户一份成品都没拿到。C3 的取向是：
// 这类"位置已知、可纯字符串补回"的排版损失就地修好；修不了的**按原文交付并点名**，
// 只有修完仍有非 STR-04 的 P0（行数/管道符）才维持整单阻断。
//
// 本文件分两层：
//  1. 纯函数层（repairEnumerationLines）——每条规则一档，外加"不猜位置"的反向对照；
//  2. 接线层（applySegmentGatesDetailed）——修复/回退必须真的落到 m 与 fallback 账本上。
//
// ========================================
package engine

import (
	"context"
	"strings"
	"testing"

	"translator/internal/translationqa"
)

// TestRepairEnumerationLines 规则 1/2/3/4 逐条钉住。
func TestRepairEnumerationLines(t *testing.T) {
	cases := []struct {
		name      string
		src       []string
		tr        []string
		wantOut   []string // nil ⇒ 不检查内容（只看 fixed/unfixable）
		wantFixed int
		wantBad   []int
	}{
		{
			name:      "表格行：标记补在竖线之后（不是行首）",
			src:       []string{"|④ 分发|说明|"},
			tr:        []string{"|Distribution|notes|"},
			wantOut:   []string{"|④ Distribution|notes|"},
			wantFixed: 1,
		},
		{
			name:      "普通行：标记补在行首",
			src:       []string{"④ 分发"},
			tr:        []string{"Distribution"},
			wantOut:   []string{"④ Distribution"},
			wantFixed: 1,
		},
		{
			name:      "多标记前缀：按源序补齐",
			src:       []string{"①② 标题"},
			tr:        []string{"Title"},
			wantOut:   []string{"①② Title"},
			wantFixed: 1,
		},
		{
			name:      "列表行：补在减号之后",
			src:       []string{"- ④ 分发"},
			tr:        []string{"- Distribution"},
			wantOut:   []string{"- ④ Distribution"},
			wantFixed: 1,
		},
		{
			name:      "同序号纯数字行首：不补（避免 `4. ④` 双序号）",
			src:       []string{"④ 分发"},
			tr:        []string{"4. Distribution"},
			wantFixed: 0,
		},
		{
			name:      "标记分散在行中：不猜位置 ⇒ 回退",
			src:       []string{"① 需求 ② 线索"},
			tr:        []string{"Requirements and clues"},
			wantFixed: 0,
			wantBad:   []int{0},
		},
		{
			name:      "译侧重号：不判断哪个是真的 ⇒ 回退",
			src:       []string{"④ 分发"},
			tr:        []string{"④ ④ Distribution"},
			wantFixed: 0,
			wantBad:   []int{0},
		},
		{
			name:      "译文为空：不修也不回退（归未译出救援腿）",
			src:       []string{"④ 分发"},
			tr:        []string{"  "},
			wantFixed: 0,
		},
		{
			name:      "标记齐全：原样通过",
			src:       []string{"①②③ 标题"},
			tr:        []string{"①②③ Title"},
			wantFixed: 0,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, fixed, bad := repairEnumerationLines(c.src, c.tr)
			if fixed != c.wantFixed {
				t.Fatalf("fixed 期望 %d，实得 %d（out=%v bad=%v）", c.wantFixed, fixed, out, bad)
			}
			if len(bad) != len(c.wantBad) {
				t.Fatalf("unfixable 期望 %v，实得 %v", c.wantBad, bad)
			}
			for i := range c.wantBad {
				if bad[i] != c.wantBad[i] {
					t.Fatalf("unfixable 期望 %v，实得 %v", c.wantBad, bad)
				}
			}
			if c.wantOut != nil {
				for i := range c.wantOut {
					if out[i] != c.wantOut[i] {
						t.Fatalf("第 %d 行期望 %q，实得 %q", i, c.wantOut[i], out[i])
					}
				}
			}
			// 不变式：未修复的行必须逐字保留（绝不因为"看一下"就改动正文）。
			if out != nil {
				for i := range c.tr {
					if fixedAt(out, c.tr, i) {
						continue
					}
					if out[i] != c.tr[i] {
						t.Fatalf("第 %d 行未声明修复却被改动：%q → %q", i, c.tr[i], out[i])
					}
				}
			}
		})
	}
}

// fixedAt 判断第 i 行是否真的与输入不同（用于"未修复行逐字保留"这条不变式）。
func fixedAt(out, in []string, i int) bool {
	return i < len(out) && i < len(in) && out[i] != in[i]
}

// TestRepairEnumerationLineCountMismatch 行数不等 ⇒ 整段不修（那是 STR-01 的射程，不是这里）。
func TestRepairEnumerationLineCountMismatch(t *testing.T) {
	out, fixed, bad := repairEnumerationLines([]string{"④ 甲", "⑤ 乙"}, []string{"④ A"})
	if out != nil || fixed != 0 || bad != nil {
		t.Fatalf("行数不等时必须原样返回 nil/0/nil，实得 out=%v fixed=%d bad=%v", out, fixed, bad)
	}
}

// TestRepairThenDocumentGatePasses 修完再跑一次文档门禁：STR-04 必须消失（闭环）。
// 这一条同时证明「修复产物真的能被那同一把尺子接受」，而不是"改得像是修好了"。
func TestRepairThenDocumentGatePasses(t *testing.T) {
	src := []string{"# 标题", "|④ 分发|说明|", "⑤ 收尾"}
	tr := []string{"# Title", "|Distribution|notes|", "⑤ Wrap up"}
	before := translationqa.RunDocument(strings.Join(src, "\n"), strings.Join(tr, "\n"), "he")
	if !translationqa.EnumerationBlocked(before) {
		t.Fatal("修复前必须能读到 STR-04 阻断（否则这条闭环测试空转）")
	}
	out, fixed, bad := repairEnumerationLines(src, tr)
	if fixed != 1 || len(bad) != 0 {
		t.Fatalf("应修好 1 行、无回退，实得 fixed=%d bad=%v", fixed, bad)
	}
	after := translationqa.RunDocument(strings.Join(src, "\n"), strings.Join(out, "\n"), "he")
	if translationqa.EnumerationBlocked(after) {
		t.Fatalf("修复后 STR-04 必须消失，实得 hits=%+v", after.Hits)
	}
}

// TestApplySegmentGatesRepairsAndAccounts 接线层：修复写回 m、回退计入 fallback 账本。
func TestApplySegmentGatesRepairsAndAccounts(t *testing.T) {
	e := &Engine{}
	tableSrc := "|④ 分发|说明|"
	scatterSrc := "① 需求 ② 线索"
	texts := []string{tableSrc, scatterSrc}
	m := map[string]map[string]string{"he": {
		tableSrc:   "|Distribution|notes|",
		scatterSrc: "Requirements and clues",
	}}
	ws, fb := e.applySegmentGatesDetailed(context.Background(), m, false, texts, "")
	joined := strings.Join(ws, "\n")
	// ★ 2026-12-04 E2：客户面改成「已回贴 N 处（第 X 段）」——点名发生了什么与在哪一段，
	//   不再出现「文档门禁修复/回退」这种内部工序名（那一层只留在日志与代码里）。
	if !strings.Contains(joined, "枚举序号已回贴 1 处（第 1 段）") {
		t.Fatalf("警告里必须点名回贴 1 处并指出段号，实得：\n%s", joined)
	}
	if !strings.Contains(joined, "第 2 段枚举序号缺失且无法自动回贴，已按原文保留") {
		t.Fatalf("警告里必须点名第 2 段按原文保留（按原文交付），实得：\n%s", joined)
	}
	if got := m["he"][tableSrc]; got != "|④ Distribution|notes|" {
		t.Fatalf("修复结果必须写回 m，期望 %q，实得 %q", "|④ Distribution|notes|", got)
	}
	if got := m["he"][scatterSrc]; got != scatterSrc {
		t.Fatalf("不可修行必须按原文交付，期望 %q，实得 %q", scatterSrc, got)
	}
	if fb == nil || fb.Counts["he"] != 1 || len(fb.Segments["he"]) != 1 || fb.Segments["he"][0] != scatterSrc {
		t.Fatalf("回退必须进 fallback 账本（untranslated 来源）：%+v", fb)
	}
}

// TestRepairHeadingNumbers 章节编号回贴腿五锁（工单 EE8 B2）。
// 逐条钉：普通编号回贴、转义编号回贴（致命交叉）、已带编号不重复贴、译行非标题 unfixable、
// 译行为空不修；行数不等整段不修另有一条。
func TestRepairHeadingNumbers(t *testing.T) {
	t.Setenv("DOC_HEADING_POSITION_FREE", "1")
	cases := []struct {
		name      string
		src       []string
		tr        []string
		wantOut   []string
		wantFixed int
		wantBad   []int
	}{
		{
			name:      "普通标题编号丢失：回贴裸 3.6",
			src:       []string{"**3.6 纠错机制**"},
			tr:        []string{"**מנגנון תיקון**"},
			wantOut:   []string{"**3.6 מנגנון תיקון**"},
			wantFixed: 1,
		},
		{
			name:      "★致命交叉：转义编号回贴 3\\.6（绝不能贴裸 3.6）",
			src:       []string{`**3\.6 纠错机制**`},
			tr:        []string{"**מנגנון תיקון**"},
			wantOut:   []string{`**3\.6 מנגנון תיקון**`},
			wantFixed: 1,
		},
		{
			name:      "译行已带转义编号：不重复回贴",
			src:       []string{`**3\.6 纠错机制**`},
			tr:        []string{`**3\.6 מנגנון תיקון**`},
			wantFixed: 0,
		},
		{
			name:      "译行是正文非标题：unfixable 按原文",
			src:       []string{`**3\.6 纠错机制**`},
			tr:        []string{"מנגנון תיקון רגיל"},
			wantFixed: 0,
			wantBad:   []int{0},
		},
		{
			name:      "译行为空：不修不判（归未译出救援腿）",
			src:       []string{`**3\.6 纠错机制**`},
			tr:        []string{"  "},
			wantFixed: 0,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, fixed, bad := repairHeadingNumbers(c.src, c.tr)
			if fixed != c.wantFixed {
				t.Fatalf("fixed 期望 %d，实得 %d（out=%v bad=%v）", c.wantFixed, fixed, out, bad)
			}
			if len(bad) != len(c.wantBad) {
				t.Fatalf("unfixable 期望 %v，实得 %v", c.wantBad, bad)
			}
			for i := range c.wantBad {
				if bad[i] != c.wantBad[i] {
					t.Fatalf("unfixable 期望 %v，实得 %v（次序）", c.wantBad, bad)
				}
			}
			if c.wantOut != nil {
				for i := range c.wantOut {
					if out[i] != c.wantOut[i] {
						t.Fatalf("第 %d 行期望 %q，实得 %q", i, c.wantOut[i], out[i])
					}
				}
			}
			// 不变式：未修复的行逐字保留。
			for i := range c.tr {
				if !fixedAt(out, c.tr, i) && out[i] != c.tr[i] {
					t.Fatalf("第 %d 行未声明修复却被改动：%q → %q", i, c.tr[i], out[i])
				}
			}
		})
	}
}

// TestRepairHeadingNumbersCountMismatch 行数不等 ⇒ 整段不修（STR-01 射程）。
func TestRepairHeadingNumbersCountMismatch(t *testing.T) {
	out, fixed, bad := repairHeadingNumbers(
		[]string{`**3\.6 甲**`, `**5\.4 乙**`}, []string{"**A**"})
	if out != nil || fixed != 0 || bad != nil {
		t.Fatalf("行数不等须原样返回 nil/0/nil，实得 out=%v fixed=%d bad=%v", out, fixed, bad)
	}
}

// TestRepairHeadingNumberThenGateClean 致命交叉的门禁闭环：回贴 raw 后重跑 STR-03/FID-01/SRC-02a 全零。
// 若把 raw 换成裸 3.6，本锁必红（FID-01 miss=[3,6] + SRC-02a extra=[3.6] 两条新 P0）。
func TestRepairHeadingNumberThenGateClean(t *testing.T) {
	t.Setenv("DOC_HEADING_POSITION_FREE", "1")
	src := []string{`**3\.6 纠错机制**`, "正文占位行"}
	tr := []string{"**מנגנון תיקון**", "body placeholder"}
	before := translationqa.RunDocument(strings.Join(src, "\n"), strings.Join(tr, "\n"), "he")
	if !translationqa.HeadingNumbersBlocked(before) {
		t.Fatal("修复前必须能读到 STR-03 阻断（否则这条闭环测试空转）")
	}
	out, fixed, bad := repairHeadingNumbers(src, tr)
	if fixed != 1 || len(bad) != 0 {
		t.Fatalf("应修好 1 行、无回退，实得 fixed=%d bad=%v", fixed, bad)
	}
	after := translationqa.RunDocument(strings.Join(src, "\n"), strings.Join(out, "\n"), "he")
	for _, h := range after.Hits {
		if (h.ID == "STR-03" || h.ID == "FID-01" || h.ID == "SRC-02a") && h.Severity == "P0" {
			t.Fatalf("回贴 raw 编号后不得新增数字/编号类 P0，实得：%+v", h)
		}
	}
	if translationqa.HeadingNumbersBlocked(after) {
		t.Fatalf("修复后 STR-03 必须消失，实得 hits=%+v", after.Hits)
	}
}

// TestApplySegmentGatesHeadingRepairAndAccounts 接线层：章节编号修复写回 m、回退计入 fallback。
func TestApplySegmentGatesHeadingRepairAndAccounts(t *testing.T) {
	t.Setenv("DOC_HEADING_POSITION_FREE", "1")
	e := &Engine{}
	lostSrc := `**3\.6 纠错机制**`
	bodySrc := `**5\.4 与市场上其他方案**`
	texts := []string{lostSrc, bodySrc}
	m := map[string]map[string]string{"he": {
		lostSrc: "**מנגנון תיקון**",
		bodySrc: "קיימות אפשרויות אחרות בשוק", // 正文行、非标题 ⇒ unfixable 按原文
	}}
	ws, fb := e.applySegmentGatesDetailed(context.Background(), m, false, texts, "")
	joined := strings.Join(ws, "\n")
	if !strings.Contains(joined, "章节编号已回贴 1 处（第 1 段）") {
		t.Fatalf("警告须点名回贴 1 处及段号，实得：\n%s", joined)
	}
	if !strings.Contains(joined, "第 2 段章节编号缺失且无法自动回贴，已按原文保留") {
		t.Fatalf("警告须点名第 2 段按原文保留，实得：\n%s", joined)
	}
	if got := m["he"][lostSrc]; got != `**3\.6 מנגנון תיקון**` {
		t.Fatalf("修复结果须写回 m，期望 raw 回贴，实得 %q", got)
	}
	if got := m["he"][bodySrc]; got != bodySrc {
		t.Fatalf("不可修行须按原文交付，期望 %q，实得 %q", bodySrc, got)
	}
	if fb == nil || fb.Counts["he"] != 1 || len(fb.Segments["he"]) != 1 || fb.Segments["he"][0] != bodySrc {
		t.Fatalf("回退须进 fallback 账本，实得 %+v", fb)
	}
}

// TestApplySegmentGatesHeadingRepairKillSwitch DOC_HEADING_REPAIR=0 ⇒ 编号腿不跑、维持整单阻断。
func TestApplySegmentGatesHeadingRepairKillSwitch(t *testing.T) {
	t.Setenv("DOC_HEADING_REPAIR", "0")
	t.Setenv("DOC_HEADING_POSITION_FREE", "1")
	e := &Engine{}
	src := `**3\.6 纠错机制**`
	texts := []string{src}
	m := map[string]map[string]string{"he": {src: "**מנגנון תיקון**"}}
	ws, fb := e.applySegmentGatesDetailed(context.Background(), m, false, texts, "")
	if got := m["he"][src]; got != "**מנגנון תיקון**" {
		t.Fatalf("关掉编号修复腿时不许改动译文，实得 %q", got)
	}
	if fb.Counts["he"] != 0 {
		t.Fatalf("关掉编号修复腿时不应有回退记账，实得 %+v", fb)
	}
	if msg := docGateBlockMessage(ws); msg == "" {
		t.Fatalf("关掉编号修复腿时须维持整单阻断，实得警告：%v", ws)
	}
}

// TestApplySegmentGatesDocGateBlockForced DOC_GATE_BLOCK=1 应急档：即使修好了也阻断。
func TestApplySegmentGatesDocGateBlockForced(t *testing.T) {
	t.Setenv("DOC_GATE_BLOCK", "1")
	e := &Engine{}
	src := "④ 分发"
	texts := []string{src}
	m := map[string]map[string]string{"he": {src: "Distribution"}}
	ws, _ := e.applySegmentGatesDetailed(context.Background(), m, false, texts, "")
	if msg := docGateBlockMessage(ws); msg == "" {
		t.Fatalf("DOC_GATE_BLOCK=1 时必须仍出阻断，实得警告：%v", ws)
	}
}

// TestApplySegmentGatesRepairKillSwitch DOC_GATE_REPAIR=0 退回旧行为：不修、整单阻断。
func TestApplySegmentGatesRepairKillSwitch(t *testing.T) {
	t.Setenv("DOC_GATE_REPAIR", "0")
	e := &Engine{}
	src := "④ 分发"
	texts := []string{src}
	m := map[string]map[string]string{"he": {src: "Distribution"}}
	ws, fb := e.applySegmentGatesDetailed(context.Background(), m, false, texts, "")
	if got := m["he"][src]; got != "Distribution" {
		t.Fatalf("关掉修复腿时不许改动译文，实得 %q", got)
	}
	if fb.Counts["he"] != 0 {
		t.Fatalf("关掉修复腿时不应有回退记账，实得 %+v", fb)
	}
	if msg := docGateBlockMessage(ws); msg == "" {
		t.Fatalf("关掉修复腿时必须维持整单阻断，实得警告：%v", ws)
	}
}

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

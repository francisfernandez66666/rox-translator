// ============ docgate_product_lines_test.go · 工单153 D2：交付产物行数口径 ============
//
// 前置复现（演示站工单161）：he seg_index=88 一段译文含 3 个内嵌 \n，把 271 段 join
// 放大成 274 行，STR-01 误报「源译行数 271/274」。当前 HEAD 的 orderedTr 每段过
// FoldTranslationNewlines 已折平。本锁钉死这条口径：
//  1. 开档 docGateFoldTr 折行（段内 \n 消失）——与写回产物同一把尺子；
//  2. 关档 DOC_GATE_PRODUCT_LINES=0 逐字节回退到未折行形态（271/274 复现）；
//  3. 形状锁：4 处 orderedTr 构造全走 docGateFoldTr，不许有第二处裸 append（防漏接）。
//
// =============================================
package engine

import (
	"os"
	"strings"
	"testing"
)

// TestDocGateFoldTrProductLines 开档折平段内换行，复现 271/274 口径修复。
func TestDocGateFoldTrProductLines(t *testing.T) {
	seg88 := "① 分发规则引擎；② 门店子账户；③ 分配通知\n\n③ 残留；④ 升级（SLA\n尾"
	if !docGateProductLinesEnabled() {
		t.Fatal("默认应开行数口径")
	}
	folded := docGateFoldTr(seg88)
	if strings.Contains(folded, "\n") {
		t.Fatalf("开档应折平段内换行，实得：%q", folded)
	}
	// 复现 271/274：271 段（含一段 3 个 \n）join，折前 274 行、折后 271 行。
	segs := make([]string, 271)
	for i := range segs {
		segs[i] = "普通段"
	}
	segs[88] = seg88
	raw := strings.Split(strings.Join(segs, "\n"), "\n")
	foldedSegs := make([]string, 271)
	for i := range foldedSegs {
		foldedSegs[i] = docGateFoldTr(segs[i])
	}
	foldLines := strings.Split(strings.Join(foldedSegs, "\n"), "\n")
	if len(raw) != 274 || len(foldLines) != 271 {
		t.Fatalf("复现 271/274 失准：raw=%d folded=%d", len(raw), len(foldLines))
	}
}

// TestDocGateFoldTrDisabledRollback 关档逐字节回退到未折行形态。
func TestDocGateFoldTrDisabledRollback(t *testing.T) {
	t.Setenv("DOC_GATE_PRODUCT_LINES", "0")
	seg := "甲\n乙"
	if got := docGateFoldTr(seg); got != seg {
		t.Fatalf("关档应逐字节回退（不折行），want %q got %q", seg, got)
	}
}

// TestOrderedTrAllUseDocGateFoldTr 形状锁：4 处 orderedTr 构造都走 docGateFoldTr，
// 不许残留裸 FoldTranslationNewlines append（否则关档漏接一条腿，行数口径分裂）。
func TestOrderedTrAllUseDocGateFoldTr(t *testing.T) {
	raw, err := os.ReadFile("gates.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	if n := strings.Count(src, "orderedTr = append(orderedTr, docGateFoldTr("); n != 4 {
		t.Fatalf("应有 4 处 orderedTr 走 docGateFoldTr，实得 %d 处", n)
	}
	if strings.Contains(src, "orderedTr = append(orderedTr, fileproc.FoldTranslationNewlines(") {
		t.Fatal("发现裸 FoldTranslationNewlines 写 orderedTr——关档会漏接，行数口径分裂")
	}
}

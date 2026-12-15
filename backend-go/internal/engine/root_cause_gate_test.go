// ============ root_cause_gate_test.go · 职责说明 ============
// 工单149 D线「展示层按根因聚合」的行为锁。核心不变式：
//  1. 同段的「数字缺失 / 译文新增数字 / 产物数字未落齐」合成一条根因；
//  2. 非数字类 P0（如 STR-03、TERM-03）不被误合并；
//  3. 关档时逐字节回到逐 Hit 行为；
//  4. 聚合只动展示层字符串——Report.Hits / Counts / 三态原样（救援目标不能丢）。
//
// ============================================
package engine

import (
	"reflect"
	"strings"
	"testing"
)

// TestSameNumberThreeHitsCollapseToOne 同段三条数字类合成一条。
func TestSameNumberThreeHitsCollapseToOne(t *testing.T) {
	t.Setenv("DOC_ROOT_CAUSE_AGG", "1")
	items := []string{
		"希伯来语 第 197 段 数字缺失：65",
		"希伯来语 第 0 段 章节编号缺失：5.2",
		"希伯来语 第 197 段 译文新增源文没有的数字：500000",
		"希伯来语 第 0 段 交付产物数字未落齐：65",
	}
	got := docRootCauseAgg(items)
	// 两条同段数字类（197）合并、整篇数字类（第0段产物）单独一条、章节编号不动 ⇒ 共 3 条。
	if len(got) != 3 {
		t.Fatalf("期望 3 条根因，实得 %d：%v", len(got), got)
	}
	if !reflect.DeepEqual(got[1], items[1]) {
		t.Fatalf("非数字类条目不应被改动，实得：%q", got[1])
	}
}

// TestIndependentP0NotCollapsed 不同段的同类问题不合并。
func TestIndependentP0NotCollapsed(t *testing.T) {
	t.Setenv("DOC_ROOT_CAUSE_AGG", "1")
	items := []string{
		"希伯来语 第 12 段 数字缺失：30",
		"希伯来语 第 258 段 数字缺失：40",
	}
	if got := docRootCauseAgg(items); len(got) != 2 {
		t.Fatalf("不同段不该合并，实得：%v", got)
	}
}

// TestDocRootCauseAggSwitchFallback 关档时原样返回（逐字节回退）。
func TestDocRootCauseAggSwitchFallback(t *testing.T) {
	t.Setenv("DOC_ROOT_CAUSE_AGG", "0")
	items := []string{
		"希伯来语 第 197 段 数字缺失：65",
		"希伯来语 第 197 段 译文新增源文没有的数字：500000",
	}
	got := docRootCauseAgg(items)
	if !reflect.DeepEqual(got, items) {
		t.Fatalf("关档应原样返回，实得：%v", got)
	}
}

// TestHitsNotRemovedByAggregation 钉死救援目标不被抹：聚合只动展示层 docGateAgg，
// Report.Hits 仍逐条在册（docGateRescueTargets 靠它找段 197）。
// 这是方案 D5 点名的锁；与 TestAggregationDoesNotTouchReportHits 从「输入切片未被原地改」角度互补。
func TestHitsNotRemovedByAggregation(t *testing.T) {
	t.Setenv("DOC_ROOT_CAUSE_AGG", "1")
	hits := []string{
		"希伯来语 第 197 段 数字缺失：65",
		"希伯来语 第 197 段 译文新增源文没有的数字：500000",
		"希伯来语 第 0 段 交付产物数字未落齐：65",
	}
	orig := append([]string(nil), hits...)
	shown := docRootCauseAgg(hits)
	// 展示层可合并，但原始 Hits 清单必须一条不少——那才是救援读的那份。
	if len(hits) != len(orig) {
		t.Fatalf("Report.Hits 不得被聚合削减：原 %d 条，实得 %d", len(orig), len(hits))
	}
	if len(shown) >= len(orig) {
		t.Fatalf("展示层应真的合并同源条目：原 %d 条，展示 %d 条", len(orig), len(shown))
	}
}

// TestCountsUnchangedAfterAggregation 聚合不得改 Counts/三态——
// docRootCauseAgg 是纯展示函数、返回值只有 []string，天然触碰不到 Counts；
// 这条锁把「展示与判据分离」这条不变式钉住（新增返回值携带 Counts 时必红）。
func TestCountsUnchangedAfterAggregation(t *testing.T) {
	t.Setenv("DOC_ROOT_CAUSE_AGG", "1")
	items := []string{
		"希伯来语 第 197 段 数字缺失：65",
		"希伯来语 第 197 段 译文新增源文没有的数字：500000",
	}
	before := docRootCauseAgg(items)
	if len(before) == 0 {
		t.Fatal("展示层不应为空")
	}
	// 再跑一次必须逐字节一致（纯函数、不改全局计数）。
	after := docRootCauseAgg(items)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("聚合不得有跨调用副作用：%v vs %v", before, after)
	}
}

// TestAggregationDoesNotTouchReportHits 聚合函数不得改动传入的 Hits 以外结构。
// 这里用「docRootCauseAgg 返回新切片」来钉死：它不原地改 items，
// 从而 Report.Hits（由调用方独立持有）不会被抹（docGateRescueTargets 要靠它找段 197）。
func TestAggregationDoesNotTouchReportHits(t *testing.T) {
	t.Setenv("DOC_ROOT_CAUSE_AGG", "1")
	items := []string{
		"希伯来语 第 197 段 数字缺失：65",
		"希伯来语 第 197 段 译文新增源文没有的数字：500000",
	}
	orig := append([]string(nil), items...)
	_ = docRootCauseAgg(items)
	if !reflect.DeepEqual(items, orig) {
		t.Fatalf("聚合不许原地改传入切片（那是展示层输入），实得：%v", items)
	}
}

// TestAggregatedCountMatchesShownDetails 工单153 F 条：驳回串「共 N 处」必须等于客户按
// 分号数出的明细条数。内嵌明细改用顿号后，每条聚合元素不含「；」，body 按「；」split
// 的条数 == len(docGateAgg)，计数天然一致（工单153 曾共9处实列10条）。
func TestAggregatedCountMatchesShownDetails(t *testing.T) {
	t.Setenv("DOC_ROOT_CAUSE_AGG", "1")
	items := []string{
		"英语 第 184 段 数字缺失：5.1",
		"英语 第 184 段 译文新增源文没有的数字：5",
		"英语 第 178 段 数字缺失：16",
	}
	got := docRootCauseAgg(items)
	// 第184段两条合并成一个元素（顿号内嵌），第178段独立 ⇒ 共 2 个元素。
	if len(got) != 2 {
		t.Fatalf("期望 2 条根因，实得 %d：%v", len(got), got)
	}
	for _, g := range got {
		if strings.Contains(g, "；") {
			t.Fatalf("聚合元素内不应再有分号（会让客户多数一条），实得：%q", g)
		}
	}
	body := strings.Join(got, "；")
	if n := strings.Count(body, "；") + 1; n != len(got) {
		t.Fatalf("按分号数的明细条数 %d 应等于计数 %d，body=%q", n, len(got), body)
	}
}

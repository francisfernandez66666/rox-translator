// ============ root_cause_gate_test.go · 职责说明 ============
// 工单149 D线「展示层按根因聚合」的行为锁。核心不变式：
//   1. 同段的「数字缺失 / 译文新增数字 / 产物数字未落齐」合成一条根因；
//   2. 非数字类 P0（如 STR-03、TERM-03）不被误合并；
//   3. 关档时逐字节回到逐 Hit 行为；
//   4. 聚合只动展示层字符串——Report.Hits / Counts / 三态原样（救援目标不能丢）。
// ============================================
package engine

import (
	"reflect"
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

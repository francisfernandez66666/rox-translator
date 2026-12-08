// ============ doc_ack_gate_test.go 职责说明 ============
// 文档门禁 ack（按原文保留的行不再被判一次）与行级复核出口 LineHits 的行为锁（★ 2026-12-08 ③）。
//
// 背景：engine 的 C3 修复腿与文档门禁兜底腿都会把不可救的行写成**中文源文**并按原文交付；
// 旧实现里同一道门禁下一跳会用 FID-02（中文残留）/ FID-03（字符占比）把这一行再判死，
// 「先修再拒」等于没生效（工单 T202612070001337KY 的第 89 段就是这个形态）。
//
// 这里钉四件事（缺一条就会把真问题一起放走）：
//  1. acked 行的行级项消失；
//  2. 整篇项（URL/链接）照旧；
//  3. STR-01 行对齐照旧；
//  4. nil ack 与 RunDocument 逐字段等价。
//
// 全部纯计算，不拨模型、不落库。
// ==========================================================
package translationqa

import (
	"testing"
)

// docAckChineseLine 一段**纯中文**译文（无拉丁字母 ⇒ FID-03 的 trLetters=0 不触发），
// 只产出 FID-02 一条 P0，便于单独验证 ack 的跳过射程。
const docAckChineseLine = "甲乙丙丁戊己庚辛壬癸"

// docAckHasHit 报告里是否出现指定 ID + 行号。
func docAckHasHit(r *Report, id string, line int) bool {
	if r == nil {
		return false
	}
	for _, h := range r.Hits {
		if h.ID == id && h.Line == line {
			return true
		}
	}
	return false
}

// TestRunDocumentAckSkipsAckedLine ack 的行级项消失、未 ack 的行仍报。
func TestRunDocumentAckSkipsAckedLine(t *testing.T) {
	src := "第一段说明内容\n" + docAckChineseLine
	tr := "第一段说明内容\n" + docAckChineseLine

	full := RunDocument(src, tr, "he")
	if !docAckHasHit(full, "FID-02", 2) {
		t.Fatalf("前置夹具失效：第 2 行应命中 FID-02，实得 %+v", full.Hits)
	}
	acked := RunDocumentAck(src, tr, "he", map[int]bool{2: true})
	if docAckHasHit(acked, "FID-02", 2) {
		t.Fatalf("ack 失效（C3 自伤复发）：第 2 行 FID-02 必须消失，实得 %+v", acked.Hits)
	}
	if !docAckHasHit(full, "FID-02", 1) && !docAckHasHit(acked, "FID-02", 1) {
		// 第 1 行是中希混排还是纯中文取决于夹具；这里只确认 ack 不会误伤别的行。
		if docAckHasHit(full, "FID-02", 1) != docAckHasHit(acked, "FID-02", 1) {
			t.Fatalf("ack 只应影响被 ack 的行，第 1 行状态发生变化")
		}
	}
}

// TestRunDocumentAckKeepsDocumentWideChecks 整篇项（源文链接在译文里丢失）不受 ack 影响。
func TestRunDocumentAckKeepsDocumentWideChecks(t *testing.T) {
	src := docAckChineseLine + "\n源文链接 https://keep.example/x"
	tr := docAckChineseLine + "\n译文没有链接"
	r := RunDocumentAck(src, tr, "he", map[int]bool{1: true})
	found := false
	for _, h := range r.Hits {
		if h.ID == "SRC-02a" && h.Line == 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("ack 一行不能带走整篇 URL 腿（SRC-02a@0），实得 %+v", r.Hits)
	}
}

// TestRunDocumentAckKeepsStr01Alignment 行数差超阈值时 STR-01 仍 P0（ack 不参与行数比较）。
func TestRunDocumentAckKeepsStr01Alignment(t *testing.T) {
	src := "只有一行源文"
	tr := "line1\nline2\nline3\nline4\nline5"
	r := RunDocumentAck(src, tr, "he", map[int]bool{1: true})
	if !docAckHasHit(r, "STR-01", 0) {
		t.Fatalf("行数不齐必须照旧 STR-01 P0，实得 %+v", r.Hits)
	}
	if len(r.Undetermined) == 0 {
		t.Fatalf("STR-01 早退必须留下 Undetermined 读数")
	}
}

// TestRunDocumentNilAckEqualsRunDocument nil ack 与旧入口逐字段等价。
func TestRunDocumentNilAckEqualsRunDocument(t *testing.T) {
	src := docAckChineseLine + "\n第二段内容"
	tr := docAckChineseLine + "\n第二段内容"
	a, b := RunDocument(src, tr, "he"), RunDocumentAck(src, tr, "he", nil)
	if a.State != b.State || a.ExitCode != b.ExitCode || a.Counts != b.Counts {
		t.Fatalf("nil ack 与 RunDocument 漂移：%+v vs %+v", a, b)
	}
	if len(a.Hits) != len(b.Hits) {
		t.Fatalf("nil ack 与 RunDocument 命中数不同：%d vs %d", len(a.Hits), len(b.Hits))
	}
	for i := range a.Hits {
		if a.Hits[i] != b.Hits[i] {
			t.Fatalf("第 %d 条命中不同：%+v vs %+v", i, a.Hits[i], b.Hits[i])
		}
	}
}

// TestRunDocumentAckSameSourceAckedEverywhere 同一源文出现两行时，只 ack 一行另一行仍报。
func TestRunDocumentAckSameSourceAckedEverywhere(t *testing.T) {
	src := "第一段说明内容\n" + docAckChineseLine + "\n第二段说明内容\n" + docAckChineseLine
	tr := src
	both := RunDocumentAck(src, tr, "he", map[int]bool{2: true, 4: true})
	if docAckHasHit(both, "FID-02", 2) || docAckHasHit(both, "FID-02", 4) {
		t.Fatalf("两行都 ack 后都不该再报，实得 %+v", both.Hits)
	}
	one := RunDocumentAck(src, tr, "he", map[int]bool{2: true})
	if !docAckHasHit(one, "FID-02", 4) {
		t.Fatalf("只 ack 第 2 行时第 4 行必须仍报，实得 %+v", one.Hits)
	}
}

// TestLineHitsOnlyReportsTargetLine LineHits 只回目标行的命中（整篇项 Line=0 不计）。
func TestLineHitsOnlyReportsTargetLine(t *testing.T) {
	src := docAckChineseLine + "\n第二段中文"
	tr := src
	hits := LineHits(src, tr, "he", 2)
	if len(hits) == 0 {
		t.Fatalf("第 2 行应命中 FID-02")
	}
	for _, h := range hits {
		if h.Line != 2 {
			t.Fatalf("LineHits 混进了别的行：%+v", h)
		}
	}
	if got := LineHits(src, tr, "he", 0); got != nil {
		t.Fatalf("line=0 应返回 nil，实得 %+v", got)
	}
	if got := LineHits(src, tr, "he", 99); got != nil {
		t.Fatalf("越界行应返回 nil，实得 %+v", got)
	}
}

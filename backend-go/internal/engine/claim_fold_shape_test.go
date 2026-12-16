// ============ claim_fold_shape_test.go · 方案 §3.4 救援候选折行/拒收的形状锁（2026-12-16）============
// 行为层由 docgate 集成锁覆盖；本锁钉住两处源码锚点，防"救援采纳直接写 cand、段内换行泄漏"
// 这一族在后续重构里静默回潮（折叠与拒收是同一缺陷的兜底+源头两道）。
package engine

import (
	"os"
	"strings"
	"testing"
)

// TestDocGateRescueCandidateFoldAndReject 钉住救援候选折行与段内换行拒收两处源码锚点。
func TestDocGateRescueCandidateFoldAndReject(t *testing.T) {
	b, err := os.ReadFile("gates.go")
	if err != nil {
		t.Fatalf("读取 gates.go 失败：%v", err)
	}
	src := string(b)
	if !strings.Contains(src, "foldedCand := docGateFoldTr(cand)") {
		t.Fatal("救援候选写回必须先过 docGateFoldTr（段内换行折行）")
	}
	if !strings.Contains(src, "orderedTr[j] = foldedCand") {
		t.Fatal("救援采纳必须写折叠后的候选，不得直接写原始 cand")
	}
	if !strings.Contains(src, "strings.ContainsAny(cand, \"\\r\\n\")") {
		t.Fatal("救援候选含段内换行必须拒收（提示词回显泄漏源头）")
	}
}

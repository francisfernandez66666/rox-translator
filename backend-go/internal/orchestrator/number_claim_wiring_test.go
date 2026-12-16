// ============ number_claim_wiring_test.go · 工单工作流认领层接线锁（2026-12-16）============
// 钉住：文本工单工作流 runGate 走 gate.RunWithTermsAndClaims、runQA 走 qa.CheckWithClaims，
// 并且两步都先挂请求级认领缓存（无缓存认领层不会启用）。
package orchestrator

import (
	"os"
	"strings"
	"testing"
)

// TestWorkflowClaimWiring 工作流闸门/质检必须接上认领层并挂缓存。
func TestWorkflowClaimWiring(t *testing.T) {
	b, err := os.ReadFile("workflow.go")
	if err != nil {
		t.Fatalf("读取 workflow.go 失败：%v", err)
	}
	src := string(b)
	for _, want := range []string{
		"gate.RunWithTermsAndClaims(p.SourceText, lc, cursor, termReqs, ctx, w.claimResolver())",
		"qa.CheckWithClaims(ctx, p.SourceText, p.Translations, w.claimResolver())",
		"qa.ScreenPairWithClaims(ctx, p.SourceText, tr, lc, w.claimResolver())",
		"ctx = withClaimCache(ctx)",
		"w.Engine.NumberClaims",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("workflow.go 缺认领层接线锚点：%s", want)
		}
	}
}

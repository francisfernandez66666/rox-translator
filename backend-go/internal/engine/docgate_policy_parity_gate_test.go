// ============ docgate_policy_parity_gate_test.go · 职责说明 ============
// J2（2026-12-13 工单152）：文档门禁「首判」与「复判」必须同一把尺子。
//
// 背景（现网缺陷）：首判走 `translationqa.RunDocument`（内部只用内嵌 BaselinePolicy），
// 而后面三处复判走 `RunDocumentAckWithProduct(..., BrandPolicyFromCtx(ctx))`.
// 同一行于是被两套品牌口径各判一次：首判按基线判「专名应原样出现」，
// 复判按租户覆盖判「已覆盖」——客户面看到的是首判多出来的那条 P0。
//
// 两条腿：
//
//	① 行为腿：租户把 `ROX LEAD-AI` 覆盖成 `ROX 领航`（lang=de）后，
//	   基线口径（旧首判）会报 TERM-03，policy 口径（现首判）不报；两者**不等值**本身证明
//	   「口径分叉」是可观测的，而 gates.go 必须选 policy 那一侧；
//	② 源码腿：首判调用点必须用 `RunDocumentAckWithClaims` + `BrandPolicyFromCtx(ctx)`
//	   （2026-12-16 认领层接线由 WithProduct 升级为 WithClaims，仍带 ctx policy），
//	   且不许退回无 policy 的 `RunDocument`（变异体 M0516）。
//
// =============================================
package engine

import (
	"context"
	"strings"
	"testing"

	"translator/internal/translationqa"
)

// term03Details 收集报告里的 TERM-03 明细（只看知识库专名这一条）。
func term03Details(r *translationqa.Report) []string {
	var out []string
	for _, h := range r.Hits {
		if h.ID == "TERM-03" {
			out = append(out, h.Detail)
		}
	}
	return out
}

// TestDocGateFirstVerdictHonorsCtxPolicy 行为腿：首判必须用 ctx 里的品牌 policy。
func TestDocGateFirstVerdictHonorsCtxPolicy(t *testing.T) {
	const src = "ROX LEAD-AI 平台为企业提供 AI 获客能力"
	const tr = "ROX 领航 平台为企业提供 AI 获客能力"
	policy := translationqa.ResolveBrands([]translationqa.TenantBrandEntry{
		{Source: "ROX LEAD-AI", Canonical: "ROX 领航", Lang: "de"},
	})
	ctx := translationqa.WithBrandPolicy(context.Background(), policy)

	// 旧首判口径（基线）：基线要求逐字 ROX LEAD-AI，译文写的是本地化写法 ⇒ 报 TERM-03。
	// 这条腿同时是「口径分叉确实存在」的证据；如果这里也不报，说明 J1 把基线改宽了，
	// 那么下面那条等值断言就失去射程（测试会自己红在 t.Fatalf 上）。
	if got := term03Details(translationqa.RunDocument(src, tr, "de")); len(got) == 0 {
		t.Fatalf("基线口径应报 TERM-03（ROX LEAD-AI 未逐字出现），实得 %v", got)
	}

	// 现首判口径（ctx policy）：租户已把该词覆盖成 ROX 领航，译文命中 ⇒ 不报。
	ack := map[int]bool{}
	report := translationqa.RunDocumentAckWithProduct(src, tr, "", "de", ack,
		translationqa.BrandPolicyFromCtx(ctx))
	if got := term03Details(report); len(got) != 0 {
		t.Fatalf("首判必须用 ctx policy（ROX 领航 已覆盖），实得 TERM-03=%v", got)
	}

	// 复判同源：同一 policy 直调一次，hit 集合必须与首判等值（这就是 J2 的「同一把尺子」）。
	re := translationqa.RunDocumentAckWithProduct(src, tr, "", "de", map[int]bool{},
		translationqa.BrandPolicyFromCtx(ctx))
	if len(re.Hits) != len(report.Hits) {
		t.Fatalf("首判与复判 hit 数不等值：首判 %d，复判 %d", len(report.Hits), len(re.Hits))
	}
}

// TestDocGateFirstVerdictUsesPolicyCall 源码腿：首判调用点必须 policy 同源。
func TestDocGateFirstVerdictUsesPolicyCall(t *testing.T) {
	srcText := readEngineSrc(t, "gates.go")
	// 首判那一行（docReport := translationqa.RunDocument…）必须是 policy 版本。
	if strings.Contains(srcText, "docReport := translationqa.RunDocument(") {
		t.Fatalf("gates.go 仍有首判走无 policy 的 RunDocument（J2 口径分叉回归，变异体 M0516）")
	}
	if !strings.Contains(srcText, "docReport := translationqa.RunDocumentAckWithClaims(") {
		t.Fatalf("gates.go 首判必须走 RunDocumentAckWithClaims（带 ctx policy + 认领层）")
	}
	// 首判**那一行**必须带 ctx policy（不能只数全文件出现次数：文件别处还有 4 处 policy 调用，
	// 只数次数会让"首判退回基线"这种单点破坏照样绿——本批变异体 M0502 首跑就卡在这里）。
	firstLine := ""
	for _, ln := range strings.Split(srcText, "\n") {
		if strings.Contains(ln, "docReport := translationqa.RunDocumentAckWithClaims(") {
			firstLine = ln
			break
		}
	}
	if firstLine == "" {
		t.Fatalf("gates.go 找不到首判调用行（docReport := translationqa.RunDocumentAckWithClaims…）")
	}
	if !strings.Contains(firstLine, "BrandPolicyFromCtx(ctx)") {
		t.Fatalf("首判那一行必须传 BrandPolicyFromCtx(ctx)（变异体 M0502：退回 BaselinePolicy 即口径分叉）")
	}
}

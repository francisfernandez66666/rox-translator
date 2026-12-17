// ============ source_fragment_test.go · 源文碎片降级锁（工单153 C 条）============
//
// 锁定 SourceFragmented 认形态不认值（`**5****\.1` 与 `**7****\.2` 都识别），
// 且合法标题 `**3\.7 标题**` 不被误伤；跑整篇门禁时四类断言（FID-01/SRC-02a/STR-03/FID-07）
// 对碎片编号零 P0、归档 SA-FRAG；关档 DOC_SOURCE_FRAGMENT_NONBLOCK=0 逐字节回退。
// =============================================
package translationqa

import (
	"strings"
	"testing"
)

// TestSourceFragmentedShapeNotValue 碎片判据认形态不认值，且合法转义标题不误伤。
func TestSourceFragmentedShapeNotValue(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want bool
	}{
		{"工单153本例", `**5****\.1 三条路线总览**`, true},
		{"换数字仍识别", `**7****\.2 另一个章节**`, true},
		{"反斜杠粘数字", `**5\1 章节**`, true},
		{"粗体碎片无转义", `**5****.3 章节**`, true},
		// ★ 2026-12-17 EE8 B1：副本式两段四星碎片夹转义点（工单点名的 5.4 源文形态）。
		{"两段四星夹转义点", `**5****\.****4**** 与市场上其他方案**`, true},
		{"两段四星夹转义点换数字", `**5****\.****3**** 路线**`, true},
		{"双星碎片夹转义点", `**5**\.3 章节**`, true},
		{"合法转义标题不误伤", `**3\.7 系统接口清单**`, false},
		{"普通粗体标题不误伤", `**5.1 三条路线总览**`, false},
		{"普通正文数字不误伤", `覆盖 5.1 和 16-Language`, false},
	}
	for _, c := range cases {
		if got := SourceFragmented(c.src); got != c.want {
			t.Errorf("%s：SourceFragmented(%q)=%v，want %v", c.name, c.src, got, c.want)
		}
	}
}

// TestSourceFragmentNoP0ArchivesSAFRAG 碎片编号四类断言零 P0、归档 SA-FRAG。
func TestSourceFragmentNoP0ArchivesSAFRAG(t *testing.T) {
	src := strings.Join([]string{
		`**5****\.1 三条路线总览**`,
		`正文占位行`,
	}, "\n")
	tr := strings.Join([]string{
		`**Overview of 5 routes**`,
		`body placeholder line`,
	}, "\n")
	// productText 与译文同形（产物也用另一种表达，没有 5.1 字面量）。
	r := runDocumentCore(src, tr, tr, "en", nil, BaselinePolicy())
	for _, h := range r.Hits {
		if h.ID == idFID01 || h.ID == idSRC02A || h.ID == idSTR03 || h.ID == idFID07 {
			t.Errorf("碎片编号的四类断言不应报 P0，实际：%s %s %s", h.ID, h.Severity, h.Detail)
		}
		// ★ U2：源文畸形归档只进 SourceIssues，绝不进 Hits（M0541：误写进 Hits 须红）。
		//   本夹具源不含 0901，正常流程下不会有 SRC-01 命中，出现即归档走错了出口。
		if h.ID == idSRC01 {
			t.Fatalf("Hits 中不应有 SA-FRAG/SRC-01 归档（归档只进 SourceIssues），实际：%s %s", h.ID, h.Detail)
		}
	}
	found := false
	for _, si := range r.SourceIssues {
		if si.ID == "SA-FRAG" {
			found = true
		}
	}
	if !found {
		t.Fatalf("碎片编号应归档 SA-FRAG，实际：%+v", r.SourceIssues)
	}
}

// TestSourceFragmentCopyStyleNoP0ArchivesSAFRAG 工单 EE8 点名的副本式 5.4（`**5****\.****4****`）：
// 整篇门禁四类断言（FID-01/SRC-02a/STR-03/FID-07）零 P0，畸形只归档 SA-FRAG 不进 Hits。
// 与 TestSourceFragmentNoP0ArchivesSAFRAG 同构，只是碎片形态换成"两段星夹转义点"。
func TestSourceFragmentCopyStyleNoP0ArchivesSAFRAG(t *testing.T) {
	src := strings.Join([]string{
		`**5****\.****4**** 与市场上其他方案**`,
		`正文占位行`,
	}, "\n")
	tr := strings.Join([]string{
		`**4 Comparison with other market solutions**`,
		`body placeholder line`,
	}, "\n")
	// 先钉形态识别本身：副本式必须被 SourceFragmented 认出，否则下面的零 P0 是假绿。
	if !SourceFragmented(strings.Split(src, "\n")[0]) {
		t.Fatal("副本式 `**5****\\.****4****` 未被识别为碎片形态")
	}
	r := runDocumentCore(src, tr, tr, "en", nil, BaselinePolicy())
	for _, h := range r.Hits {
		if h.ID == idFID01 || h.ID == idSRC02A || h.ID == idSTR03 || h.ID == idFID07 {
			t.Errorf("副本式碎片编号四类断言不应报 P0，实际：%s %s %s", h.ID, h.Severity, h.Detail)
		}
		if h.ID == idSRC01 {
			t.Fatalf("Hits 中不应有 SA-FRAG/SRC-01 归档（归档只进 SourceIssues），实际：%s %s", h.ID, h.Detail)
		}
	}
	found := false
	for _, si := range r.SourceIssues {
		if si.ID == "SA-FRAG" {
			found = true
		}
	}
	if !found {
		t.Fatalf("副本式碎片编号应归档 SA-FRAG，实际：%+v", r.SourceIssues)
	}
}

// TestSourceFragmentDisabledRollback 关档后 SourceFragmented 恒 false。
func TestSourceFragmentDisabledRollback(t *testing.T) {
	t.Setenv("DOC_SOURCE_FRAGMENT_NONBLOCK", "0")
	if SourceFragmented(`**5****\.1 三条路线总览**`) {
		t.Fatal("关档后 SourceFragmented 应恒 false")
	}
}

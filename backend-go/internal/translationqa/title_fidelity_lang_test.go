// ============ title_fidelity_lang_test.go · 标题保真语言维度锁（工单153 A 条）============
//
// 锁定 checkTitleFidelity 的 lang 维度：en 的 `0901 Copy` 不再假阳性（工单153 #1），
// he 的既有口径逐字不变，无定稿词表的语种走 U2 归档 SA-05 而非 P0。
// 关档 DOC_TITLE_FIDELITY_LANG=0 逐字节回到旧函数（en 重新 P0）。
// =============================================
package translationqa

import (
	"strings"
	"testing"
)

// runTitleDoc 用最小两行文档跑一次门禁，返回报告。
func runTitleDoc(srcLine, trLine, lang string) *Report {
	src := strings.Join([]string{srcLine, "正文占位行"}, "\n")
	tr := strings.Join([]string{trLine, "body placeholder line"}, "\n")
	return runDocumentCore(src, tr, "", lang, nil, BaselinePolicy())
}

// TestTitleFidelityEnCopyNoHit en 译文 0901 Copy 不应判标题保真 P0/P1。
func TestTitleFidelityEnCopyNoHit(t *testing.T) {
	r := runTitleDoc("# Project 0901 副本", "# Project 0901 Copy", "en")
	for _, h := range r.Hits {
		if h.ID == idSRC01 {
			t.Fatalf("en 译文 0901 Copy 不应判标题保真 P0/P1，实际：%s/%s %s", h.Severity, h.Detail, h.ID)
		}
	}
}

// TestTitleFidelityHeCopyStillP0 he 译文用英文 Copy 仍应判副本未保真 P0。
func TestTitleFidelityHeCopyStillP0(t *testing.T) {
	r := runTitleDoc("# Project 0901 副本", "# Project 0901 Copy", "he")
	found := false
	for _, h := range r.Hits {
		if h.ID == idSRC01 && strings.Contains(h.Detail, "副本未保真") {
			found = true
		}
	}
	if !found {
		t.Fatalf("he 译文用英文 Copy（不含 עותק）仍应判副本未保真 P0，报告：%+v", r.Hits)
	}
}

// TestTitleFidelityHeCanonicalNoHit he 译文含定稿写法 עותק 应零命中。
func TestTitleFidelityHeCanonicalNoHit(t *testing.T) {
	r := runTitleDoc("# Project 0901 副本", "# Project 0901 עותק", "he")
	for _, h := range r.Hits {
		if h.ID == idSRC01 {
			t.Fatalf("he 译文含定稿写法 עותק 不应命中，实际：%s", h.Detail)
		}
	}
}

// TestTitleFidelityNoWordlistArchivesSA05 无词表语种走 U2 归档 SA-05，不判 P0/P1。
func TestTitleFidelityNoWordlistArchivesSA05(t *testing.T) {
	r := runTitleDoc("# Project 0901 副本", "# Project 0901 something", "xx")
	for _, h := range r.Hits {
		if h.ID == idSRC01 {
			t.Fatalf("无词表语种 xx 不应把副本含义判成 P0/P1，实际：%s", h.Detail)
		}
	}
	found := false
	for _, si := range r.SourceIssues {
		if si.ID == "SA-05" {
			found = true
		}
	}
	if !found {
		t.Fatalf("无词表语种应归档 SA-05 到 SourceIssues，实际：%+v", r.SourceIssues)
	}
}

// TestTitleFidelityDisabledRollback 关档后 en 0901 Copy 回到 P0（逐字节回退）。
func TestTitleFidelityDisabledRollback(t *testing.T) {
	t.Setenv("DOC_TITLE_FIDELITY_LANG", "0")
	r := runTitleDoc("# Project 0901 副本", "# Project 0901 Copy", "en")
	found := false
	for _, h := range r.Hits {
		if h.ID == idSRC01 && strings.Contains(h.Detail, "副本未保真") {
			found = true
		}
	}
	if !found {
		t.Fatalf("关档后 en 0901 Copy 应回到 P0（逐字节回退），实际：%+v", r.Hits)
	}
}

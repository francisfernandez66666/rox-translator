// ============ source_anomaly_dynamic_gate_test.go · 源文异常去行号（2026-12-10 方案 D1/D2） ============
//
// 旧判据把（待画）写死在第 83 行、761 写死在第 192 行、音译品牌写死在第 1 行：
// 同一形态挪个位置就静默 PASS（现网工单 148 亲自踩到）。本族锁三件事：
//   - 形态跟行走：挪到第 2 行仍命中，行号只在报告里点名；
//   - 登记表是唯一口径：SA-01/02/03/04/10 全部由 registry 的 match_kind 驱动；
//   - kill-switch 逐字回退：DOC_SOURCE_ANOMALY_DYNAMIC=0 时只有旧固定行才命中。
//
// =============================================================================
package translationqa

import (
	"fmt"
	"strings"
	"testing"
)

func dynamicAnomalyReport(t *testing.T, srcLines, trLines []string) *Report {
	t.Helper()
	if len(srcLines) != len(trLines) {
		t.Fatalf("测试夹具必须行数相等，源=%d 译=%d", len(srcLines), len(trLines))
	}
	return RunDocumentAck(strings.Join(srcLines, "\n"), strings.Join(trLines, "\n"), "he", nil)
}

func dynamicHasHit(r *Report, id string, line int) bool {
	for _, h := range r.Hits {
		if h.ID == id && h.Line == line {
			return true
		}
	}
	return false
}

// TestSourceAnomalyMovesWithLine 是本批核心：把（待画）从第 83 行挪到第 2 行仍须判 P1。
func TestSourceAnomalyMovesWithLine(t *testing.T) {
	src := []string{"前文", "3.2 路径图（待画）", "后文"}
	tr := []string{"前文", "", "后文"}
	r := dynamicAnomalyReport(t, src, tr)
	if !dynamicHasHit(r, idSRC01, 2) {
		t.Fatalf("（待画）在第 2 行也必须命中 SRC-01@2：%+v", r.Hits)
	}
	var found bool
	for _, h := range r.Hits {
		if h.ID == idSRC01 && h.Line == 2 && h.Severity == "P1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("待画未译出应是 TRANS P1（不是 P0），实得 %+v", r.Hits)
	}
	// SourceIssue 的行号也必须现读，不许再写死 "83"。
	var line string
	for _, si := range r.SourceIssues {
		if si.ID == "SA-01" {
			line = si.Line
		}
	}
	if line != "2" {
		t.Fatalf("SA-01 归档行号应为现读的 2，实得 %q", line)
	}
	// 反向对照：译出含义后不再判 TRANS，只归 SOURCE。
	tr[1] = "3.2 תרשים דרכים (ממתין לאיור)"
	ok := dynamicAnomalyReport(t, src, tr)
	if dynamicHasHit(ok, idSRC01, 2) {
		t.Fatalf("待画已译出却仍判 SRC-01：%+v", ok.Hits)
	}
}

// TestSourceAnomalyDynamicCoversAllFourKinds 覆盖原来的 4 个 case（83/95,97/192/1）。
func TestSourceAnomalyDynamicCoversAllFourKinds(t *testing.T) {
	// 761 碎片挪到第 2 行。
	r := dynamicAnomalyReport(t,
		[]string{"前文", "**7****6****1 组织架构与协作机制**", "后文"},
		[]string{"前文", "**6.1 ארגון ומנגנון שיתוף פעולה**", "后文"})
	if !dynamicHasHit(r, idSRC01, 2) {
		t.Errorf("761 碎片被改写成 6.1 必须命中（原 case 192 去行号）：%+v", r.Hits)
	}
	// 标题音译品牌挪到第 2 行。
	r = dynamicAnomalyReport(t,
		[]string{"前文", "# ROX LEAD-AI 项目", "后文"},
		[]string{"前文", "# רוקס LEAD-AI פרויקט", "后文"})
	if !dynamicHasHit(r, idDEL03, 2) {
		t.Errorf("标题音译品牌必须命中（原 case 1 去行号）：%+v", r.Hits)
	}
	// 空标题补写：编号 3.5 挪到第 2 行。
	r = dynamicAnomalyReport(t,
		[]string{"前文", "**3.5**", "后文"},
		[]string{"前文", "**3.5 תוכנית בניית מאגר ידע**", "后文"})
	if !dynamicHasHit(r, idSRC02A, 2) {
		t.Errorf("空标题被补写必须命中（原 case 95/97 去行号）：%+v", r.Hits)
	}
}

// TestSourceAnomalyKillSwitchReverts 四个 case 的旧固定行行为必须逐字保留。
func TestSourceAnomalyKillSwitchReverts(t *testing.T) {
	t.Setenv("DOC_SOURCE_ANOMALY_DYNAMIC", "0")
	// 第 2 行：旧判据不该命中（动态腿已被关掉）。
	src, tr := []string{"前文", "3.2 路径图（待画）", "后文"}, []string{"前文", "", "后文"}
	r := dynamicAnomalyReport(t, src, tr)
	if dynamicHasHit(r, idSRC01, 2) {
		t.Fatalf("kill-switch 后第 2 行不应命中旧判据：%+v", r.Hits)
	}
	// 第 83 行：旧判据仍按 P0 命中，证明回退不是整体关掉。
	src83, tr83 := make([]string, 83), make([]string, 83)
	for i := range src83 {
		src83[i], tr83[i] = fmt.Sprintf("行 %d", i+1), fmt.Sprintf("שורה %d", i+1)
	}
	src83[82], tr83[82] = "3.2 路径图（待画）", ""
	legacy := dynamicAnomalyReport(t, src83, tr83)
	if !dynamicHasHit(legacy, idSRC01, 83) {
		t.Fatalf("kill-switch 后原 case 83 应仍按 P0 命中：%+v", legacy.Hits)
	}
	for _, h := range legacy.Hits {
		if h.ID == idSRC01 && h.Line == 83 && h.Severity != "P0" {
			t.Fatalf("旧判据 severity 应仍为 P0，实得 %s", h.Severity)
		}
	}
}

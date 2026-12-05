// ============ gate_warning_wording_gate_test.go · 职责说明 ============
// ★ 2026-12-04 E2 锁：客户可见文案（`gate_warnings`）说人话，内部检查码只进日志。
//
// 缺陷现场（工单 T20261202163403KCP）：客户拿到的告警是
//
//	希伯来语 文档门禁阻断 STR-04@55：枚举序号 源=[④] 译=[]
//
// `STR-04`、`@55` 是内部检查码与行内偏移——运维拿它对代码，客户只能看到一串乱码。
// 本批把客户面改成「第 55 段 + 发生了什么」，而 `STR-04@55` 继续进 observability 日志。
//
// 三层判据：
//  1. 行为层：真跑一次文档门禁（含修复与阻断两档），生成的所有警告里零内部码；
//  2. 源码层（负向）：`warnings = append` 的行里不许出现 `h.ID` / `@%d`；
//  3. 源码层（正向对照）：同一函数里 `"check", h.ID` 必须在——证明内部码只是**换了个出口**，
//     而不是被整段删掉（否则运维再也对不上账，这种"修好"比原来更坏）。
//
// ========================================
package engine

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

// e2InternalPattern 客户面禁止出现的四种内部记号。
// 名单来自方案 §4-E2：检查码、行内偏移、判据函数名、原因码。
var e2InternalPattern = regexp.MustCompile(`STR-\d\d|@\d+|IsTranslationUsable|length_explosion`)

// TestGateWarningsHaveNoInternalIDs 行为层：修复腿 + 阻断腿生成的警告都不带内部码。
func TestGateWarningsHaveNoInternalIDs(t *testing.T) {
	// 第一档：STR-04 可修复（`④` 丢了）——客户面应看到「已回贴 1 处（第 1 段）」。
	e := &Engine{}
	src := "|④ 分发|说明|"
	texts := []string{src}
	m := map[string]map[string]string{"he": {src: "|Distribution|notes|"}}
	ws, _ := e.applySegmentGatesDetailed(context.Background(), m, false, texts, "")
	if len(ws) == 0 {
		t.Fatal("修复腿必须出至少一条警告（否则这条判据空转）")
	}
	for _, w := range ws {
		if loc := e2InternalPattern.FindString(w); loc != "" {
			t.Fatalf("客户面警告里出现内部记号 %q：%q", loc, w)
		}
	}

	// 第二档：DOC_GATE_BLOCK=1 应急档——连环境变量名都不许出现在客户面。
	t.Setenv("DOC_GATE_BLOCK", "1")
	m2 := map[string]map[string]string{"he": {src: "Distribution"}}
	ws2, _ := e.applySegmentGatesDetailed(context.Background(), m2, false, texts, "")
	if docGateBlockMessage(ws2) == "" {
		t.Fatal("DOC_GATE_BLOCK=1 时必须仍出阻断（正向对照）")
	}
	for _, w := range ws2 {
		if loc := e2InternalPattern.FindString(w); loc != "" {
			t.Fatalf("应急档客户面警告里出现内部记号 %q：%q", loc, w)
		}
		if strings.Contains(w, "DOC_GATE_BLOCK") {
			t.Fatalf("客户面不许出现环境变量名：%q", w)
		}
	}
}

// TestGateWarningsSourceKeepsIDsInLogs 源码层：客户面 append 不带 h.ID，日志面仍带。
func TestGateWarningsSourceKeepsIDsInLogs(t *testing.T) {
	src := dropGoComments(readEngineSource(t, "gates.go"))
	lines := strings.Split(src, "\n")
	appends := 0
	for i, ln := range lines {
		if !strings.Contains(ln, "warnings = append") {
			continue
		}
		appends++
		// 只判这一条语句本身；跨行的 append 也要看下一行（本仓风格最多折一行）。
		stmt := ln
		if i+1 < len(lines) {
			stmt += "\n" + lines[i+1]
		}
		if strings.Contains(stmt, "h.ID") {
			t.Fatalf("客户面警告不许拼检查码 h.ID（第 %d 行）：%s", i+1, stmt)
		}
		if strings.Contains(stmt, "@%d") {
			t.Fatalf("客户面警告不许拼 `@偏移`（第 %d 行）：%s", i+1, stmt)
		}
	}
	if appends < 5 {
		t.Fatalf("扫到的 warnings append 只有 %d 处，射程可疑（锚点漂了？）", appends)
	}
	// 正向对照：内部码必须还在日志出口上，否则运维再也对不上账。
	if !strings.Contains(src, `"check", h.ID`) {
		t.Fatal("日志里必须仍带检查码（\"check\", h.ID）——E2 只是换出口，不是删证据")
	}
}

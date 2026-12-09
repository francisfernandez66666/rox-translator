// ============ docgate_p0_rescue_gate_test.go 职责说明 ============
// 文档门禁 P0「定点重译 + 兜底」的行为锁（★ 2026-12-08 ②）。
//
// 背景（owner 裁决）：判死的句子，连同上下文抽出，换「校对复核流程」重新跑，最多三次；
// 三次仍不过就整篇正常交付（选项 b），但必须在「未译出清单 / 审批台 / 客户提示」里点名。
//
// 这里钉六件事：
//  1. 候选集只收可救类（FID-02/03/05）与数字类（FID-01/SRC-02a，只重译不许降级）；
//  2. 采纳判据只认「该行 P0 归零」（LineHits），不认 ctxRetryProblem 的数字/脚本两档；
//  3. 轮次上限（缺省 3、硬夹 3、0/非数字 ⇒ 0）；
//  4. nil hooks / DOC_GATE_RESCUE=0 时两条腿零调用；
//  5. 兜底写 m[src]=src + ack + DocP0 + 真实段号；
//  6. DOC_GATE_ACK=0 时兜底腿不执行（不出现"标记了未译出却仍被拒"的半态）。
//
// 全部纯计算：fetch 是测试桩，不拨模型、不落库。
// ==========================================================
package engine

import (
	"context"
	"strings"
	"testing"

	"translator/internal/translationqa"
)

// docRescueSrc/docRescueBad/docRescueGood 三个固定夹具：
//   - src 是 10 个汉字的纯中文源段（长度 ≥8，FID-03 分母成立）；
//   - bad 3 个拉丁字母（字符占比 0.30 < 0.60 ⇒ 仍 FID-03 P0，但无中文 ⇒ 无 FID-02）；
//   - good 10 个希伯来字母（字符占比 1.00，无中文 ⇒ P0 归零）。
const (
	docRescueSrc  = "甲乙丙丁戊己庚辛壬癸"
	docRescueBad  = "abc"
	docRescueGood = "אבגדהוזחטיכ"
)

// docRescueRun 用给定 hooks/开关跑一次 he 文档闸门，返回警告与 fallback 账本。
func docRescueRun(t *testing.T, src, tr string, hooks *docGateRescueHooks) ([]string, *segGateFallback) {
	t.Helper()
	m := map[string]map[string]string{"he": {src: tr}}
	return docGateTestEngine().applySegmentGatesDetailedRetry(
		context.Background(), m, false, []string{src}, "", hooks)
}

// TestDocGateRescueTargetsSelectsOnlyRescuable 只收 FID-02/03/05/01/SRC-02a，数字类 allowFallback=false。
func TestDocGateRescueTargetsSelectsOnlyRescuable(t *testing.T) {
	src := make([]string, 15)
	tr := make([]string, 15)
	for i := 0; i < 15; i++ {
		src[i] = "段" + string(rune('甲'+i))
		tr[i] = "translated"
	}
	rep := &translationqa.Report{Hits: []translationqa.Hit{
		{ID: "FID-02", Line: 3, Severity: "P0"},
		{ID: "FID-03", Line: 3, Severity: "P0"},
		{ID: "FID-05", Line: 7, Severity: "P0"},
		{ID: "FID-04", Line: 9, Severity: "P1"},
		{ID: "TERM-02", Line: 0, Severity: "P0"},
		{ID: "SRC-02a", Line: 11, Severity: "P0"},
		{ID: "FID-01", Line: 12, Severity: "P0"},
	}}
	got := docGateRescueTargets(rep, src, tr, nil, "he", translationqa.BaselinePolicy())
	if len(got) != 4 {
		t.Fatalf("可救档漏收：候选应 4 条（3/7/11/12），实得 %d：%+v", len(got), got)
	}
	// 按行号升序输出。
	want := []string{src[2], src[6], src[10], src[11]}
	for i, tg := range got {
		if tg.text != want[i] {
			t.Fatalf("第 %d 条候选应为 %q，实得 %q（顺序必须按行号）", i, want[i], tg.text)
		}
	}
	if got[0].reason != ctxRetryReasonDocP0 {
		t.Fatalf("候选 reason 必须是 %q，实得 %q", ctxRetryReasonDocP0, got[0].reason)
	}
	if !got[0].allowFallback || !got[1].allowFallback {
		t.Fatalf("FID-02/05 的可救类必须 allowFallback=true")
	}
	if got[2].allowFallback || got[3].allowFallback {
		t.Fatalf("SRC-02a/FID-01 的数字类必须 allowFallback=false（绝不降级）")
	}
}

// TestDocGateRescueTargetsSkipsEmptyOld 已有译文为空 ⇒ 不送（归缺失档）。
func TestDocGateRescueTargetsSkipsEmptyOld(t *testing.T) {
	src := []string{"第一段内容示例", "第二段内容示例"}
	tr := []string{"translated one", ""}
	rep := &translationqa.Report{Hits: []translationqa.Hit{{ID: "FID-02", Line: 2, Severity: "P0"}}}
	if got := docGateRescueTargets(rep, src, tr, nil, "he", translationqa.BaselinePolicy()); len(got) != 0 {
		t.Fatalf("old 为空的行不该进候选，实得 %+v", got)
	}
}

// TestDocGateRescueTargetsSkipsAcked 已按原文保留的行不再送重译（不白花钱）。
func TestDocGateRescueTargetsSkipsAcked(t *testing.T) {
	src := make([]string, 8)
	tr := make([]string, 8)
	for i := range src {
		src[i] = "示例段" + string(rune('甲'+i))
		tr[i] = "translated"
	}
	rep := &translationqa.Report{Hits: []translationqa.Hit{{ID: "FID-05", Line: 7, Severity: "P0"}}}
	if got := docGateRescueTargets(rep, src, tr, map[int]bool{7: true}, "he", translationqa.BaselinePolicy()); len(got) != 0 {
		t.Fatalf("acked 行不该进候选，实得 %+v", got)
	}
}

// TestDocGateRescueTargetsOrderedByLine 命中乱序 ⇒ 候选按行号升序。
func TestDocGateRescueTargetsOrderedByLine(t *testing.T) {
	const n = 260
	src := make([]string, n)
	tr := make([]string, n)
	for i := range src {
		src[i] = "示例段" + string(rune('一'+i%20)) + string(rune('0'+i%10))
		tr[i] = "translated"
	}
	rep := &translationqa.Report{Hits: []translationqa.Hit{
		{ID: "FID-05", Line: 258, Severity: "P0"},
		{ID: "FID-02", Line: 89, Severity: "P0"},
		{ID: "FID-03", Line: 123, Severity: "P0"},
	}}
	got := docGateRescueTargets(rep, src, tr, nil, "he", translationqa.BaselinePolicy())
	if len(got) != 3 {
		t.Fatalf("候选应 3 条，实得 %d", len(got))
	}
	for i, want := range []int{89, 123, 258} {
		if got[i].text != src[want-1] {
			t.Fatalf("第 %d 条候选应来自第 %d 行，实得 %q", i, want, got[i].text)
		}
	}
}

// TestApplySegmentGatesRescueNilHooksUnchanged nil hooks ⇒ 不重译、仍阻断；
// hooks 返回合格候选 ⇒ 该行 P0 归零、commit 恰被调一次。
func TestApplySegmentGatesRescueNilHooksUnchanged(t *testing.T) {
	ws, _ := docRescueRun(t, docRescueSrc, docRescueSrc, nil)
	if docGateBlockMessage(ws) == "" {
		t.Fatalf("nil hooks 时不允许静默改行为：必须仍阻断，实得 %v", ws)
	}

	fetched, committed := 0, 0
	hooks := &docGateRescueHooks{
		fetch: func(_ context.Context, _ string, targets []ctxRetryTarget) map[string]string {
			fetched++
			out := map[string]string{}
			for _, tg := range targets {
				out[tg.text] = docRescueGood
			}
			return out
		},
		commit: func(_ context.Context, _, _, _ string) { committed++ },
	}
	ws2, _ := docRescueRun(t, docRescueSrc, docRescueSrc, hooks)
	if fetched != 1 {
		t.Fatalf("fetch 应被调 1 次，实得 %d", fetched)
	}
	if committed != 1 {
		t.Fatalf("commit 应被调 1 次，实得 %d", committed)
	}
	if block := docGateBlockMessage(ws2); block != "" {
		t.Fatalf("合格候选被采纳后不该再阻断，实得 %q", block)
	}
}

// TestApplySegmentGatesRescueKillSwitch DOC_GATE_RESCUE=0 ⇒ fetch 一次都不被调用。
func TestApplySegmentGatesRescueKillSwitch(t *testing.T) {
	t.Setenv("DOC_GATE_RESCUE", "0")
	calls := 0
	hooks := &docGateRescueHooks{
		fetch: func(_ context.Context, _ string, _ []ctxRetryTarget) map[string]string {
			calls++
			return nil
		},
	}
	ws, _ := docRescueRun(t, docRescueSrc, docRescueSrc, hooks)
	if calls != 0 {
		t.Fatalf("开关关闭时 fetch 不许被调用，实得 %d", calls)
	}
	if docGateBlockMessage(ws) == "" {
		t.Fatalf("开关关闭时必须维持旧阻断行为")
	}
}

// TestDocGateRescueAdoptsOnlyWhenLineP0Cleared 0.30 占比的候选（仍 FID-03 P0）不许写进 m；
// 合格候选才采纳。这条钉的是「误收」——采纳判据不许改回 ctxRetryProblem。
func TestDocGateRescueAdoptsOnlyWhenLineP0Cleared(t *testing.T) {
	committed := 0
	hooks := &docGateRescueHooks{
		fetch: func(_ context.Context, _ string, targets []ctxRetryTarget) map[string]string {
			out := map[string]string{}
			for _, tg := range targets {
				out[tg.text] = docRescueBad
			}
			return out
		},
		commit: func(_ context.Context, _, _, _ string) { committed++ },
	}
	ws, fb := docRescueRun(t, docRescueSrc, docRescueSrc, hooks)
	if committed != 0 {
		t.Fatalf("仍被判死的候选不许 commit，实得 %d", committed)
	}
	_ = ws
	if fb == nil || len(fb.DocP0["he"]) != 1 {
		t.Fatalf("三次用尽仍 P0 必须进 DocP0 点名，实得 %+v", fb)
	}

	// 换成合格候选：同一夹具下必须采纳。
	hooks2 := &docGateRescueHooks{
		fetch: func(_ context.Context, _ string, targets []ctxRetryTarget) map[string]string {
			out := map[string]string{}
			for _, tg := range targets {
				out[tg.text] = docRescueGood
			}
			return out
		},
		commit: func(_ context.Context, _, _, _ string) { committed++ },
	}
	ws2, fb2 := docRescueRun(t, docRescueSrc, docRescueSrc, hooks2)
	if committed != 1 {
		t.Fatalf("合格候选采纳后 commit 应恰 1 次，实得 %d", committed)
	}
	if docGateBlockMessage(ws2) != "" {
		t.Fatalf("合格候选采纳后不该阻断，实得 %q", docGateBlockMessage(ws2))
	}
	if len(fb2.DocP0["he"]) != 0 {
		t.Fatalf("采纳后不该再点名：%+v", fb2.DocP0)
	}
}

// TestDocGateRescueRoundsBounded 轮次上限：3/1/0 ⇒ fetch 调 3/1/0 次。
func TestDocGateRescueRoundsBounded(t *testing.T) {
	for _, tc := range []struct {
		env  string
		want int
	}{
		{"3", 3},
		{"1", 1},
		{"0", 0},
	} {
		t.Run("rounds="+tc.env, func(t *testing.T) {
			t.Setenv("DOC_GATE_RESCUE_ROUNDS", tc.env)
			calls := 0
			hooks := &docGateRescueHooks{
				fetch: func(_ context.Context, _ string, targets []ctxRetryTarget) map[string]string {
					calls++
					out := map[string]string{}
					for _, tg := range targets {
						out[tg.text] = docRescueBad // 每轮都救不活
					}
					return out
				},
			}
			docRescueRun(t, docRescueSrc, docRescueSrc, hooks)
			if calls != tc.want {
				t.Fatalf("轮次上限失效：DOC_GATE_RESCUE_ROUNDS=%s 时 fetch 应调 %d 次，实得 %d", tc.env, tc.want, calls)
			}
		})
	}
}

// TestDocGateRescueRoundsClampedToThree 99 夹到 3；非数字 ⇒ 0。
func TestDocGateRescueRoundsClampedToThree(t *testing.T) {
	for _, tc := range []struct {
		env  string
		want int
	}{
		{"99", 3},
		{"abc", 0},
	} {
		t.Run("rounds="+tc.env, func(t *testing.T) {
			t.Setenv("DOC_GATE_RESCUE_ROUNDS", tc.env)
			calls := 0
			hooks := &docGateRescueHooks{
				fetch: func(_ context.Context, _ string, targets []ctxRetryTarget) map[string]string {
					calls++
					out := map[string]string{}
					for _, tg := range targets {
						out[tg.text] = docRescueBad
					}
					return out
				},
			}
			docRescueRun(t, docRescueSrc, docRescueSrc, hooks)
			if calls != tc.want {
				t.Fatalf("轮次上限失效：DOC_GATE_RESCUE_ROUNDS=%s 时 fetch 应调 %d 次，实得 %d", tc.env, tc.want, calls)
			}
		})
	}
}

// TestDocGateRescueFallbackNamesLine 三轮用尽仍 P0 ⇒ 写原文 + ack + DocP0 + 真实段号，且不再阻断。
func TestDocGateRescueFallbackNamesLine(t *testing.T) {
	hooks := &docGateRescueHooks{
		fetch: func(_ context.Context, _ string, _ []ctxRetryTarget) map[string]string {
			return nil // 复核腿没给出候选（关/预算/全被丢）
		},
	}
	ws, fb := docRescueRun(t, docRescueSrc, docRescueBad, hooks)
	if block := docGateBlockMessage(ws); block != "" {
		t.Fatalf("兜底后不该再阻断（整篇正常交付），实得 %q", block)
	}
	if fb == nil || len(fb.DocP0["he"]) != 1 || fb.DocP0["he"][0] != docRescueSrc {
		t.Fatalf("兜底点名丢失：必须进 DocP0，实得 %+v", fb)
	}
	if fb.Counts["he"] != 1 {
		t.Fatalf("兜底必须计入未译出计数，实得 %d", fb.Counts["he"])
	}
	joined := strings.Join(ws, "\n")
	if !strings.Contains(joined, "文档门禁未通过（第 1 段）") || !strings.Contains(joined, "已按原文保留") {
		t.Fatalf("警告必须带真实段号与「已按原文保留」，实得：%s", joined)
	}
}

// TestDocGateRescueFallbackSkippedWhenAckOff DOC_GATE_ACK=0 ⇒ 兜底腿不执行（仍阻断）。
func TestDocGateRescueFallbackSkippedWhenAckOff(t *testing.T) {
	t.Setenv("DOC_GATE_ACK", "0")
	hooks := &docGateRescueHooks{
		fetch: func(_ context.Context, _ string, _ []ctxRetryTarget) map[string]string {
			return nil
		},
	}
	ws, fb := docRescueRun(t, docRescueSrc, docRescueBad, hooks)
	if fb == nil || len(fb.DocP0["he"]) != 0 {
		t.Fatalf("ACK 关掉后不许点名（兜底腿不执行）：%+v", fb)
	}
	if docGateBlockMessage(ws) == "" {
		t.Fatalf("ACK 关掉后必须维持旧阻断行为")
	}
}

// TestSegmentHintNoteDocGateTier 提示词新增「文档门禁」档；未知档仍回空串。
func TestSegmentHintNoteDocGateTier(t *testing.T) {
	got := segmentHintNote(ctxRetryReasonDocP0)
	if !strings.Contains(got, "target language") || !strings.Contains(got, "Chinese characters") {
		t.Fatalf("文档门禁档必须给目标语言硬要求，实得 %q", got)
	}
	if segmentHintNote("随便") != "" {
		t.Fatalf("未知档必须仍回空串")
	}
}

// TestDocGateC3RollbackAckHonorsSwitch DOC_GATE_ACK 同时管 C3 回退行的 ack（③ 的唯一回滚出口）：
// 开着 ⇒ 回退行不再被 FID-02 判死；关掉 ⇒ 回到旧的「回退后仍被自己判死」。
func TestDocGateC3RollbackAckHonorsSwitch(t *testing.T) {
	// 标记分散在行中（①在前缀、②在句中）⇒ repairEnumerationLines 判 unfixable，按原文回退。
	const src = "① 需求管理 ② 线索分派"
	const tr = "Requirements and clues"

	ws, fb := docRescueRun(t, src, tr, nil)
	if block := docGateBlockMessage(ws); block != "" {
		t.Fatalf("ACK 开着时 C3 回退行必须被 ack（不该再被 FID-02 判死），实得 %q", block)
	}
	if fb == nil || fb.Counts["he"] != 1 {
		t.Fatalf("C3 回退仍要计入 fallback 账本，实得 %+v", fb)
	}

	t.Setenv("DOC_GATE_ACK", "0")
	ws2, _ := docRescueRun(t, src, tr, nil)
	if docGateBlockMessage(ws2) == "" {
		t.Fatalf("DOC_GATE_ACK=0 必须回到旧行为：回退行仍被同一道门禁判死")
	}
}

// TestDocGateRescueTargetsUsesRealGateIDs 跨包接线锁：候选集里的 ID 字面量必须真的能命中
// translationqa 产出的报告。若哪天 gate.go 改了断言编号而这里没跟，本用例会先红，
// 而不是让「定点重译」在生产上静默变成一条永不触发的死腿。
func TestDocGateRescueTargetsUsesRealGateIDs(t *testing.T) {
	src := []string{
		"甲乙丙丁戊己庚辛壬癸", // FID-02（纯中文残留）
		"费用1000元",    // FID-01（数字缺失；srcLen<8 ⇒ 不触发 FID-03）
		"阿联酋市场分析报告",  // FID-05（专名未按对照表）
		"这是普通测试内容样例", // SRC-02a（译文多出 999）
	}
	tr := []string{
		"甲乙丙丁戊己庚辛壬癸",    // 原文照抄 ⇒ FID-02
		"עלות",          // 丢了 1000 ⇒ FID-01
		"דוח ניתוח שוק", // 不含「阿联酋」的任何对照译法 ⇒ FID-05
		"זה 999 תוכן",   // 源文没有 999 ⇒ SRC-02a
	}
	rep := translationqa.RunDocument(strings.Join(src, "\n"), strings.Join(tr, "\n"), "he")
	got := docGateRescueTargets(rep, src, tr, nil, "he", translationqa.BaselinePolicy())
	byText := map[string]ctxRetryTarget{}
	for _, tg := range got {
		byText[tg.text] = tg
	}
	for _, want := range []struct {
		text  string
		allow bool
	}{
		{src[0], true},  // FID-02 可兜底
		{src[1], false}, // FID-01 只重译
		{src[2], true},  // FID-05 可兜底
		{src[3], false}, // SRC-02a 只重译
	} {
		tg, ok := byText[want.text]
		if !ok {
			t.Fatalf("真实门禁报告里的这一行没进候选（ID 字面量漂了？）：%q；报告=%+v", want.text, rep.Hits)
		}
		if tg.allowFallback != want.allow {
			t.Fatalf("行 %q 的 allowFallback 应为 %v，实得 %v", want.text, want.allow, tg.allowFallback)
		}
	}
}

// TestMergeDocGateNotes 兜底点名合并：DocP0 必须出现在「未译出内容」素材里，
// 且序号口径与既有 notes 一致（有物理行号写行、否则写段）。
func TestMergeDocGateNotes(t *testing.T) {
	const src = "这是兜底后仍保留的源段"
	items := mergeDocGateNotes(nil, []string{src}, []string{"前置段", src})
	if len(items) != 1 {
		t.Fatalf("DocP0 必须合并进未译出清单，实得 %d 条", len(items))
	}
	if items[0].Line != 2 || items[0].Unit != "段" {
		t.Fatalf("无物理行号时应写第 2 段，实得 %d/%s", items[0].Line, items[0].Unit)
	}
	if !strings.Contains(items[0].Reason, "文档门禁三次复核重译仍未通过") {
		t.Fatalf("点名原因必须写明文档门禁三次重译未过，实得 %q", items[0].Reason)
	}
	withMap := mergeDocGateNotes(nil, []string{src}, []string{"前置段", src}, map[string]int{src: 42})
	if len(withMap) != 1 || withMap[0].Line != 42 || withMap[0].Unit != "行" {
		t.Fatalf("有物理行号时应写第 42 行，实得 %+v", withMap)
	}
	if got := mergeDocGateNotes(items, nil, []string{src}); len(got) != len(items) {
		t.Fatalf("DocP0 为空时不许改动清单，实得 %d", len(got))
	}
}

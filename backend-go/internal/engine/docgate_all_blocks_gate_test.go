// ============ docgate_all_blocks_gate_test.go 职责说明 ============
// 文档门禁「一次报全」的行为锁（★ 2026-12-08 ①）。
//
// 背景：工单 T202612070001337KY 的驳回串里只有第 89 段——`reject_reason` 取的是
// docGateBlockMessage 返回的**第一条**含标记词的警告，而同篇还有 123/228/258 三段 P0
// 一条都不显示，客户每轮只能看到一条信息，必然要试 N 轮。
//
// 这里钉四件事：
//  1. 聚合行包含全部 P0 段号，且标记词「文档门禁阻断」恰好出现一次；
//  2. 超过 20 条封顶时写「另有 N 处未列出」（事实不丢）；
//  3. DOC_GATE_ALL_BLOCKS=0 逐字节回退（旧前缀、无聚合行）；
//  4. DOC_GATE_BLOCK=1 的合成行不叠加（有真实 P0 时聚合行已承担阻断）。
//
// 全部纯计算，不拨模型、不落库。
// ==========================================================
package engine

import (
	"context"
	"strings"
	"testing"

	"translator/internal/config"
	"translator/internal/llm"
)

// docAllBlocksChineseLine 纯中文译文行（只触发 FID-02：trLetters=0 ⇒ FID-03 不触发）。
const docAllBlocksChineseLine = "甲乙丙丁戊己庚辛壬癸"

// docGateTestEngine 只装配「高频词判定会 fail-open」所需的最小引擎：
// 真实 llm.Client + 空 Key ⇒ CallChat 立即报错、judgeHighfreqTerms 返回空表，
// 与 &Engine{} 的同路径行为一致，但不会在 nil LLM 上 panic。
func docGateTestEngine() *Engine {
	cfg := config.Default()
	return &Engine{LLM: llm.NewClient(cfg), Cfg: cfg}
}

// applyDocGates 用 he 文档跑一次段落闸门。
func applyDocGates(t *testing.T, texts []string, translations []string) []string {
	t.Helper()
	if len(texts) != len(translations) {
		t.Fatalf("夹具错误：texts/translations 长度不等")
	}
	m := map[string]string{}
	for i, src := range texts {
		m[src] = translations[i]
	}
	ws, _ := docGateTestEngine().applySegmentGatesDetailed(context.Background(),
		map[string]map[string]string{"he": m}, false, texts, "")
	return ws
}

// TestDocGateAllBlocksAggregatesEveryP0 三条 P0 ⇒ 一条聚合行含全部段号、标记词恰好 1 次。
func TestDocGateAllBlocksAggregatesEveryP0(t *testing.T) {
	texts := []string{"第一段内容", "第二段内容", "第三段内容"}
	ws := applyDocGates(t, texts, []string{docAllBlocksChineseLine, docAllBlocksChineseLine, docAllBlocksChineseLine})
	block := docGateBlockMessage(ws)
	if block == "" {
		t.Fatalf("三条 P0 必须出阻断，实得 %v", ws)
	}
	if n := strings.Count(block, "文档门禁阻断"); n != 1 {
		t.Fatalf("标记词必须恰好 1 次，实得 %d：%s", n, block)
	}
	if !strings.Contains(block, "共 3 处") {
		t.Fatalf("聚合行只留首条（缺少共 3 处）：%s", block)
	}
	for _, seg := range []string{"第 1 段", "第 2 段", "第 3 段"} {
		if !strings.Contains(block, seg) {
			t.Fatalf("聚合行缺少 %s：%s", seg, block)
		}
	}
	if !strings.Contains(block, "希伯来语") {
		t.Fatalf("每条 item 必须带语言标签：%s", block)
	}
}

// TestDocGateAllBlocksCapsAtTwenty 25 条 P0 ⇒ 只列 20 条 + 「另有 5 处未列出」。
func TestDocGateAllBlocksCapsAtTwenty(t *testing.T) {
	const n = 25
	texts := make([]string, n)
	trs := make([]string, n)
	for i := 0; i < n; i++ {
		// 同一源文重复出现是合法形态：finalize 的去重键带行号，每行仍各报一条。
		texts[i] = docAllBlocksChineseLine
		trs[i] = docAllBlocksChineseLine
	}
	ws := applyDocGates(t, texts, trs)
	block := docGateBlockMessage(ws)
	if block == "" {
		t.Fatalf("25 条 P0 必须出阻断")
	}
	if !strings.Contains(block, "共 25 处") {
		t.Fatalf("聚合行必须报总数 25：%s", block)
	}
	if !strings.Contains(block, "另有 5 处未列出") {
		t.Fatalf("封顶失效（缺少「另有 5 处未列出」）：%s", block)
	}
	if n := strings.Count(block, "文档门禁阻断"); n != 1 {
		t.Fatalf("封顶后标记词仍须恰好 1 次，实得 %d", n)
	}
}

// TestDocGateAllBlocksDetailTruncated 单条 Detail 截到 40 runes + 省略号。
func TestDocGateAllBlocksDetailTruncated(t *testing.T) {
	long := strings.Repeat("测", 60)
	ws := applyDocGates(t, []string{long}, []string{long})
	block := docGateBlockMessage(ws)
	if block == "" {
		t.Fatalf("长中文残留必须出阻断")
	}
	if strings.Contains(block, strings.Repeat("测", 50)) {
		t.Fatalf("Detail 未截断（聚合行仍含 50 个连续「测」）：%s", block)
	}
	if !strings.Contains(block, "…") {
		t.Fatalf("截断必须带省略号：%s", block)
	}
}

// TestDocGateAllBlocksKillSwitchReverts DOC_GATE_ALL_BLOCKS=0 ⇒ 旧前缀、无聚合行、无「另有」。
func TestDocGateAllBlocksKillSwitchReverts(t *testing.T) {
	t.Setenv("DOC_GATE_ALL_BLOCKS", "0")
	texts := []string{"第一段内容", "第二段内容"}
	ws := applyDocGates(t, texts, []string{docAllBlocksChineseLine, docAllBlocksChineseLine})
	block := docGateBlockMessage(ws)
	if block == "" || !strings.Contains(block, "第 1 段") {
		t.Fatalf("回退档必须仍返回行号最小的那条阻断：%q", block)
	}
	joined := strings.Join(ws, "\n")
	if strings.Contains(joined, "共 ") || strings.Contains(joined, "另有") {
		t.Fatalf("回滚开关失效（回退档出现聚合行）：%s", joined)
	}
	if !strings.Contains(joined, "文档门禁阻断") {
		t.Fatalf("回退档的逐 hit 行必须保留旧前缀「文档门禁阻断」：%s", joined)
	}
}

// TestDocGateAllBlocksForcedSyntheticOnlyWhenNoP0 DOC_GATE_BLOCK=1：
// 修好了（0 条 P0）出无段号合成行；有真实 P0 时聚合行承担阻断，不再叠加合成行。
func TestDocGateAllBlocksForcedSyntheticOnlyWhenNoP0(t *testing.T) {
	t.Setenv("DOC_GATE_BLOCK", "1")
	// 修好：C3 能确定性补回 ①，最终 0 条 P0。
	ws := applyDocGates(t, []string{"① 需求说明"}, []string{"דרישה"})
	block := docGateBlockMessage(ws)
	if block == "" || !strings.Contains(block, "本次未交付") || strings.Contains(block, "第 ") {
		t.Fatalf("修好后必须出无段号合成行，实得：%q", block)
	}

	// 有真实 P0：① 被修好 + 另一行中文残留 ⇒ 聚合行承担阻断，标记词仍 1 次。
	ws2 := applyDocGates(t, []string{"① 需求说明", "第二段内容"}, []string{"דרישה", docAllBlocksChineseLine})
	block2 := docGateBlockMessage(ws2)
	if block2 == "" {
		t.Fatalf("有真实 P0 时必须阻断")
	}
	if n := strings.Count(strings.Join(ws2, "\n"), "文档门禁阻断"); n != 1 {
		t.Fatalf("聚合行与合成行不许叠加（标记词应 1 次，实得 %d）：%v", n, ws2)
	}
}

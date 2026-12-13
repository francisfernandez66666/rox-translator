// ============ term_contract_gate_test.go · 工单150 A2/A3/A4：术语全量送达与预算分层 ============
// D2 形状锁：三个生成腿（批量 user / 逐段 dynNotes / 复核批）都接术语契约，且只在 user 可变区。
// D3 行为锁：>2000 rune 长文中后段术语也能取到；硬约束不占 12 条软预算。
// ============================================
package engine

import (
	"context"
	"os"
	"strings"
	"testing"
)

// TestTermContractSourceFullText A2：ctx 载体必须用全量源文（采样外的尾部术语也能命中）。
func TestTermContractSourceFullText(t *testing.T) {
	head := strings.Repeat("普通内容 ", 1000) // >2000 rune
	tail := "科目"
	ctx := WithTermContractSource(context.Background(), []string{head, tail})
	note := termContractNote(ctx, "he", 12)
	if !strings.Contains(note, "科目→סעיף") {
		t.Fatalf("尾部（采样外）术语必须进入契约，实得 %q", note)
	}
}

// TestTermContractNoopWithoutData A2：未注入源文 / 无数据语种 no-op。
func TestTermContractNoopWithoutData(t *testing.T) {
	if got := termContractNote(context.Background(), "he", 12); got != "" {
		t.Fatalf("未注入源文应 no-op，实得 %q", got)
	}
	ctx := WithTermContractSource(context.Background(), []string{"线索"})
	if got := termContractNote(ctx, "xx-none", 12); got != "" {
		t.Fatalf("无数据语种应 no-op，实得 %q", got)
	}
}

// TestTermContractHardNotBudgeted A4：TERM-01 硬约束不参与 12 条软预算截断。
func TestTermContractHardNotBudgeted(t *testing.T) {
	// 造 19 词全命中（glossary 全部词），软预算给 1：硬约束仍须全部出现在契约里。
	src := "线索 成交 到店 评分模型 分层分组引擎 归因 知识库 接口 科目 战败 沉睡 AI POC 阿联酋 欧美 第三方 越投越准 孵化池 副本"
	ctx := WithTermContractSource(context.Background(), []string{src})
	note := termContractNote(ctx, "he", 1)
	hardSection := note
	// 逐条硬约束（documentBlacklist 9 条）必须都在（不受软预算=1 影响）。
	for _, term := range []string{"线索→לידים", "评分模型→מודל ניקוד", "科目→סעיף", "POC→"} {
		if !strings.Contains(hardSection, term) {
			t.Errorf("硬约束 %q 被软预算截掉：%q", term, note)
		}
	}
	// 软条目确实被预算限制：非硬约束条目（如 沉睡）不应全量出现。
	if strings.Contains(note, "沉睡→") {
		t.Error("软条目应受 softBudget=1 限制，不应全量出现")
	}
}

// TestTermContractWiredAtAllEntries D2：批量 user / 逐段 dynNotes / 改写腿三处都接了契约。
func TestTermContractWiredAtAllEntries(t *testing.T) {
	eng, err := os.ReadFile("engine.go")
	if err != nil {
		t.Fatal(err)
	}
	src := stripGoCommentsForGate(string(eng))
	// 批量 user 消息（callBatch）：termContractNote 必须出现，且不在 sysBatch 构造里。
	if !strings.Contains(src, `if tcn := termContractNote(ctx, targetLang, 12); tcn != "" {`) {
		t.Fatal("批量首翻 user 消息缺术语契约")
	}
	// 逐段 dynNotes：termContractNoteForText 必须在 dynNotes 段。
	if !strings.Contains(src, "dynNotes.WriteString(termContractNoteForText(zhText, targetLang))") {
		t.Fatal("逐段兜底腿 dynNotes 缺术语契约")
	}
	// 改写腿 translateWithFeedbackEx：ctxNote 必须接契约。
	if !strings.Contains(src, "ctxNote += termContractNoteForText(zhText, targetLang)") {
		t.Fatal("降级改写腿 ctxNote 缺术语契约")
	}
	// file.go 的 qaTerms 必须用全量 texts，不是 qaSample。
	file, _ := os.ReadFile("file.go")
	if !strings.Contains(string(file), "translationqa.TermsFor(strings.Join(texts, \"\\n\"), lc)") {
		t.Fatal("file.go 定稿术语注入仍用 qaSample，采样外术语收不到")
	}
	// 反向对照：termContractNote 绝不能进 sysBatch（B4 稳定缓存前缀）。
	idx := strings.Index(src, "sysBatch")
	if idx >= 0 && strings.Contains(src[idx:idx+400], "termContractNote") {
		t.Fatal("术语契约进了 sysBatch 稳定前缀，会打碎缓存")
	}
}

// TestAdaptiveRateWired E3：自适应调速接进复核腿与批量链。
func TestAdaptiveRateWired(t *testing.T) {
	reason, err := os.ReadFile("review_reason.go")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(reason), "adaptiveWaitBefore(ctx, base, model)"); n < 2 {
		t.Fatalf("复核腿流式/非流式两支都应按域调速，实得 %d 处", n)
	}
	if !strings.Contains(string(reason), "adaptiveObserve(ctx, base, model, err)") {
		t.Fatal("复核腿调用后须观测结果更新 AIMD")
	}
	eng, _ := os.ReadFile("engine.go")
	if !strings.Contains(string(eng), "if werr := adaptiveWaitBefore(ctx, base, model); werr != nil {") {
		t.Fatal("批量链未按域调速")
	}
	// E4：404 不回落初翻模型（cfgFail 分支必须在 single fallback 之前短路）。
	if !strings.Contains(string(eng), "if err != nil && !cfgFail {") {
		t.Fatal("404/401 配置故障未 fail-fast，仍会回落初翻模型掩盖")
	}
}

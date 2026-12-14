// ============ gate_segment_numbering_gate_test.go 职责说明 ============
// 文档门禁「段号口径」的一致性锁（★ 2026-12-14 H2 / G2）。
//
// 背景：现网 `第 54 段` 与 `seg_index=197` 差 143 段——两个数都来自 `Hit.Line`，
// 却因为旧遍历把未译出段整段丢掉而整体前移。客户按段号去对照编辑器，找到的是
// 另一段内容；运维按 `seg_index` 去查库，查到的是另一行。两边都说"有这一段"，
// 实际指向两个不同的段。
//
// 这里钉三件事：
//  1. 客户可见段号 == texts 下标（1 基）== 审计日志的 `line` / `seg_index`（同一变量）；
//  2. 段号格式化只有一个出口 `docHitLineLabel`：`Line==0` ⇒「全文」，
//     有物理行号映射时附「（行 N）」，且映射取不到时**不许**编一个行号；
//  3. 聚合行与逐条告警**共用**同一个 `hitLabel` 闭包——两处各拼一遍就会再次分叉。
//
// 全部本地计算（空 Key 引擎让高频词判定 fail-open）：不拨模型、不落库。
// ==========================================================
package engine

import (
	"context"
	"strings"
	"testing"
)

// TestGatesSegmentNumberingMatchesTexts 5 段里两段未译出：命中的段号必须仍是 3、5，
// 不许因为中间缺译而前移成 2、4。这是现网那段 143 段偏移的最小复现夹具。
func TestGatesSegmentNumberingMatchesTexts(t *testing.T) {
	texts := []string{
		"甲乙丙丁戊己庚辛壬癸", // 1：有译文（中文残留 ⇒ P0）
		"第二段内容同样未译出", // 2：缺译（占序位、进 empty 桶）
		"子丑寅卯辰巳午未申酉", // 3：有译文（中文残留 ⇒ P0）
		"第四段内容同样未译出", // 4：缺译（占序位、进 empty 桶）
		"丙丁戊己庚辛壬癸子丑", // 5：有译文（中文残留 ⇒ P0）
	}
	ws, _ := docGateTestEngine().applySegmentGatesDetailedRetry(
		context.Background(), map[string]map[string]string{
			"he": {
				texts[0]: texts[0],
				texts[2]: texts[2],
				texts[4]: texts[4],
			},
		}, false, texts, "", nil)
	block := docGateBlockMessage(ws)
	if block == "" {
		t.Fatalf("中文残留必须阻断，实得警告：%v", ws)
	}
	for _, want := range []string{"第 1 段", "第 3 段", "第 5 段"} {
		if !strings.Contains(block, want) {
			t.Fatalf("命中段号必须与 texts 下标等值（缺 %q）：%q", want, block)
		}
	}
	for _, bad := range []string{"第 2 段", "第 4 段"} {
		if strings.Contains(block, bad) {
			t.Fatalf("未译出段必须占序位，不许把后面的段报成 %q：%q", bad, block)
		}
	}
}

// TestGatesSegmentNumberingPhysicalLine 物理行号后缀由 ctx 注入，且只对该源段生效：
// 第 5 段挂「（行 197）」，第 3 段没有映射就不许编行号。
func TestGatesSegmentNumberingPhysicalLine(t *testing.T) {
	texts := []string{
		"甲乙丙丁戊己庚辛壬癸",
		"丙丁戊己庚辛壬癸子丑",
	}
	ctx := WithDocGateLineMap(context.Background(), map[string]int{texts[1]: 197})
	ws, _ := docGateTestEngine().applySegmentGatesDetailedRetry(
		ctx, map[string]map[string]string{
			"he": {texts[0]: texts[0], texts[1]: texts[1]},
		}, false, texts, "", nil)
	block := docGateBlockMessage(ws)
	if !strings.Contains(block, "第 2 段（行 197）") {
		t.Fatalf("物理行号映射必须落到客户可见段号上，实得 %q", block)
	}
	if strings.Contains(block, "第 1 段（行") {
		t.Fatalf("没有映射的段不许编行号，实得 %q", block)
	}
}

// TestDocHitLineLabelFormats 段号格式化唯一出口的行为表：
// 整篇断言（Line<=0）⇒「全文」；段号越界 / 无映射 / 映射为 0 ⇒ 只写段号。
func TestDocHitLineLabelFormats(t *testing.T) {
	src := "某一段源文"
	cases := []struct {
		name string
		line int
		src  string
		lm   map[string]int
		want string
	}{
		{"whole-doc", 0, src, nil, "全文"},
		{"negative-is-whole", -1, src, nil, "全文"},
		{"segment-only", 7, src, nil, "第 7 段"},
		{"segment-with-line", 7, src, map[string]int{src: 197}, "第 7 段（行 197）"},
		{"line-map-zero-ignored", 7, src, map[string]int{src: 0}, "第 7 段"},
		{"line-map-other-key", 7, src, map[string]int{"other": 9}, "第 7 段"},
		{"empty-src-skips-map", 7, "", map[string]int{"": 197}, "第 7 段"},
	}
	for _, c := range cases {
		if got := docHitLineLabel(c.line, c.src, c.lm); got != c.want {
			t.Fatalf("%s: docHitLineLabel(%d,%q,…) 应为 %q，实得 %q", c.name, c.line, c.src, c.want, got)
		}
	}
}

// TestGatesSegmentNumberingSingleSource 接线锁：客户可见段号、`line` 与 `seg_index`
// 必须来自同一个变量，且聚合行/逐条告警共用 `hitLabel` 闭包。
//
// 为什么用源码形态判：这条链的缺陷不是"某处算错"，而是**两处各拼一遍**（一次前移、
// 一次不前移）。段号本身是运行时值，抓不到"两处用了不同来源"这件事；能抓的只有
// "这里只有一个来源"这个结构事实。
func TestGatesSegmentNumberingSingleSource(t *testing.T) {
	src := readEngineSrc(t, "gates.go")
	// 唯一格式化出口：hitLabel 必须薄委托 docHitLineLabel，且从段号回填源文。
	mustHave := []string{
		"hitLabel := func(line int) string {",
		"src = orderedSrc[line-1]",
		"return docHitLineLabel(line, src, lm)",
	}
	for _, want := range mustHave {
		if !strings.Contains(src, want) {
			t.Fatalf("段号唯一出口被拆掉了（缺 %q）：两处各拼一遍迟早分叉", want)
		}
	}
	// 聚合行与逐条告警各用一次，别处不许再直接拼 h.Line。
	if n := strings.Count(src, "hitLabel(h.Line)"); n != 2 {
		t.Fatalf("hitLabel(h.Line) 应恰有 2 处（聚合行 + 逐条告警），实得 %d", n)
	}
	// 审计日志的 line 与 seg_index 必须同一个值：客户看到的段号 == 运维查库的段号。
	if !strings.Contains(src, `"line", h.Line, "seg_index", h.Line`) {
		t.Fatalf("日志的 line/seg_index 必须是同一个变量（否则客户段号与库内段号对不上）")
	}
	// 整篇断言（Line==0）只能由 docHitLineLabel 解释成「全文」，不许在调用方写「第 0 段」。
	if !strings.Contains(src, `return "全文"`) {
		t.Fatalf("docHitLineLabel 必须把 Line==0 解释成「全文」（「第 0 段」是内部形态）")
	}
}

// ============ reasoning_tag_gate_test.go · 职责说明 ============
// ★ 2026-12-04 D7「思考内容隔离」的机械锁（第三道闸：内联思考标签）。
//
// 为什么需要这一道闸：D1/D4 把「思考」收进 reasoning_content 字段与独立的 SSE 增量里，
// 但**有的网关不守这个字段**，直接把 `<thought>…</thought>`／`<thinking>…</thinking>`／
// `<reasoning>…</reasoning>` 塞进正文。这类产物如果直接交付：
//
//	① 客户在成品里读到模型的自我盘算（比"没有译文"坏得多）；
//	② 更隐蔽的一种是**思考段里恰好带着结构事实**（`④`、数字），采纳判据对着它作判断，
//	   剥掉标签后结构就丢了 —— 所以剥必须发生在结构保真/纯度判据**之前**。
//
// 本文件三条判据（缺一条就等于没做）：
//
//	A. 纯函数三形态：正常正文不动／整段思考被剥空／思考+正文只留正文；
//	B. **三处接线**逐处行为：复核回执进门（reviewChatOnce）、批量逐条（reviewBatchApply，
//	   必须在结构判据之前）、最终后处理（PostProcessTranslation，任何出站正文都过它）；
//	C. 接线全集锁：本包非测试源码里 `stripReasoningTags(` 的调用点必须恰好落在
//	   review_reason.go / engine.go / postprocess.go 这三个文件（摘掉任一处即红）。
//
// 运行：go test ./internal/engine/ -run 'TestReasoning|TestStripReasoning|TestReviewDialStrips|TestPostProcessStrips|TestBatchApplyStrips|TestStripReasoningWiring'
// ========================================
package engine

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"translator/internal/config"
)

// TestStripReasoningTagsThreeShapes A 段：三种形态逐档。
func TestStripReasoningTagsThreeShapes(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"正常正文一字不动", "La distribución ya está lista.", "La distribución ya está lista."},
		{"整段思考被剥空", "<thought>先把 ④ 拆出来，再想措辞……</thought>", ""},
		{"思考+正文只留正文", "<thinking>plan</thinking>ההפצה מוכנה", "ההפצה מוכנה"},
		{"思考在中间", "前半<reasoning>想一下</reasoning>后半", "前半后半"},
		{"大小写与属性都认", "<Thought type=\"x\">想</Thought>正文", "正文"},
		{"闭标签缺失 ⇒ 到这里全算思考", "正文<thought>没闭合的思考", "正文"},
		{"多段连续剥净", "<thought>a</thought>正文<thought>b</thought>", "正文"},
	}
	for _, tc := range cases {
		if got := stripReasoningTags(tc.in); got != tc.want {
			t.Fatalf("%s：stripReasoningTags(%q) = %q，期望 %q", tc.name, tc.in, got, tc.want)
		}
	}
}

// TestReviewDialStripsInlineReasoning B 段①：复核回执进门就剥（单段腿）。
// 这条同时覆盖"网关把思考塞进正文"的真实形态：回执里必须只剩正文。
func TestReviewDialStripsInlineReasoning(t *testing.T) {
	e, up := rrEngine(t, func(int) (int, string, string, int) {
		return 200, "<thought>先想 ④ 怎么放</thought>ההפצה מוכנה", "stop", 20
	})

	content, _, err, _, reason := e.reviewDial(context.Background(),
		config.C.OnlineAPIBase, config.C.OnlineAPIKey, config.C.OnlineModel,
		[]map[string]string{{"role": "user", "content": "x"}}, 512)
	if reason != "" {
		t.Fatalf("剥掉思考后正文可用，原因码应为空，实得 %q（err=%v）", reason, err)
	}
	if content != "ההפצה מוכנה" {
		t.Fatalf("复核回执带思考标签没被剥净：got %q", content)
	}
	if strings.Contains(content, "thought") || strings.Contains(content, "先想") {
		t.Fatalf("思考内容进了正文：%q", content)
	}
	if len(up.snapshot()) != 1 {
		t.Fatalf("这一次应当恰好一枪（无重拨），实得 %d", len(up.snapshot()))
	}
}

// TestReviewDialAllThoughtCountsAsEmpty B 段①后半：整段思考被剥空 ⇒ empty，不是"空正文可用"。
func TestReviewDialAllThoughtCountsAsEmpty(t *testing.T) {
	e, _ := rrEngine(t, func(int) (int, string, string, int) {
		return 200, "<thinking>只有思考，没有正文</thinking>", "stop", 20
	})
	_, _, _, _, reason := e.reviewDial(context.Background(),
		config.C.OnlineAPIBase, config.C.OnlineAPIKey, config.C.OnlineModel,
		[]map[string]string{{"role": "user", "content": "x"}}, 512)
	if reason != reviewEmpty {
		t.Fatalf("剥空必须记 empty（旧形态会当成一次成功回复），实得 %q", reason)
	}
}

// TestPostProcessStripsInlineReasoning B 段③：任何出站正文都过最终后处理，思考不许带出去。
func TestPostProcessStripsInlineReasoning(t *testing.T) {
	cases := []struct{ in, want string }{
		{"<thought>plan</thought>Hallo Welt", "Hallo Welt"},
		{"<t><thinking>x</thinking>Hallo Welt</t>", "Hallo Welt"}, // 标签被包在契约里
		{"Hallo Welt", "Hallo Welt"},                              // 正常正文一字不动（正向对照）
	}
	for _, tc := range cases {
		if got := PostProcessTranslation(tc.in, "de"); got != tc.want {
			t.Fatalf("PostProcessTranslation(%q) = %q，期望 %q", tc.in, got, tc.want)
		}
	}
}

// TestBatchApplyStripsReasoningBeforeStructureCheck B 段②：批量回执必须"先剥、后判结构"。
//
// 靶子刻意选"思考段里带 ④、正文里丢了 ④"：旧顺序（结构判据在前）会拿思考里的 ④
// 当成这一条的结构事实而放行，剥完标签正文就少了 ④ —— 客户拿到的那一行结构丢了。
func TestBatchApplyStripsReasoningBeforeStructureCheck(t *testing.T) {
	// 这一条只判"剥 + 判结构"的先后，不需要上游：零值 Engine 足够（reviewBatchApply 不读 Cfg/St）。
	e := &Engine{}
	sources := []string{"④ 分发：按区域分配"}
	out := []string{"④ Distribution: allocate by region"}
	content := "1. <thought>这一条有 ④</thought>Distribution: allocate by region"

	answered := e.reviewBatchApply(context.Background(), sources, out, content, "en")
	if !answered[0] {
		t.Fatalf("回执给了编号 1，answered 应为 true（判据是\"解析出编号\"，不是\"采纳成功\"）")
	}
	if !strings.Contains(out[0], "④") {
		t.Fatalf("思考段里的 ④ 被当成结构事实放行，正文丢 ④ 却采纳了：%q", out[0])
	}
	if out[0] != "④ Distribution: allocate by region" {
		t.Fatalf("丢失结构的那一条必须保留原译文，实得 %q", out[0])
	}
}

// TestStripReasoningWiring C 段：接线全集锁（摘任一处即红）。
func TestStripReasoningWiring(t *testing.T) {
	// 期望现场：三处接线（reviewChatOnce 内外两个分支同属"复核回执进门"这一处）。
	wantFiles := map[string]int{
		"review_reason.go": 2, // ① 流式支 + 非流式支（同一个语义：复核回执进门）
		"engine.go":        1, // ② 批量逐条（结构判据之前）
		"postprocess.go":   1, // ③ 最终后处理（所有出站正文）
	}
	// 扫本包全部非测试源文件：出现调用点却不在清单里 ⇒ 判红（新的出站腿必须显式登记）。
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("列本包源文件失败：%v", err)
	}
	got := map[string]int{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src := dropGoComments(readEngineSource(t, f))
		for _, line := range strings.Split(src, "\n") {
			trimmed := strings.TrimSpace(line)
			// 定义行不算调用点。
			if strings.HasPrefix(trimmed, "func stripReasoningTags(") {
				continue
			}
			if strings.Contains(line, "stripReasoningTags(") {
				got[f]++
			}
		}
	}
	for f, n := range wantFiles {
		if got[f] != n {
			t.Fatalf("%s 的 stripReasoningTags 接线数 = %d，期望 %d（摘掉或加错位置都会被这条抓住）", f, got[f], n)
		}
	}
	for f, n := range got {
		if _, ok := wantFiles[f]; !ok {
			t.Fatalf("%s 新增了 %d 处 stripReasoningTags 接线却不在登记表里：新出站腿必须显式登记（否则本锁射程不全）", f, n)
		}
	}
	if len(got) != len(wantFiles) {
		t.Fatalf("接线文件集合不符：got %v want %v", got, wantFiles)
	}
}

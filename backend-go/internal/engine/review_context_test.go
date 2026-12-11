// ============ review_context_test.go · 批量复核上下文注入（2026-12-10 方案 B1/B2/B3） ============
//
// 用户裁决：底座/搭建/接口是 IT 常见词，不建 KB，靠复核带上下文 + 推理档思考理解语境。
// 本族锁三件事：
//
//	B1 reviewBatchPrompt 有语境时输出【语境】行、无语境时逐字回到旧行为；
//	B2 通用指令含"按语境判断/按目标语习惯译"，且**不含**任何具体词（防按词打补丁回潮）；
//	B3 单段复核 ReviewTranslation 不吃批量语境载体（fail-open，不造假语境）。
//
// =============================================
package engine

import (
	"context"
	"strings"
	"testing"
)

func TestReviewBatchPromptCarriesContext(t *testing.T) {
	srcs := []string{"AI 搭建", "共享底座", "接口清单"}
	trs := []string{"AI קונסטרוקציה", "יסוד קולקטיבי", "פרוטוקולים"}
	ctxs := []string{"前文：角色智能体群 | 后文：评分模型", "前文：AI 搭建 | 后文：知识库", "前文：系统 | 后文：鉴权"}

	withCtx := reviewBatchPrompt(srcs, trs, ctxs, "he", "", "")
	// 只数"行首"的【语境】——通用指令里提到【语境】不算（那是说明不是数据行）。
	n := 0
	for _, line := range strings.Split(withCtx, "\n") {
		if strings.HasPrefix(line, "【语境】") {
			n++
		}
	}
	if n != len(srcs) {
		t.Fatalf("有语境时应有 %d 行【语境】，实得 %d", len(srcs), n)
	}
	if !strings.Contains(withCtx, "角色智能体群") {
		t.Fatal("语境内容未进入提示词")
	}

	// B3 fail-open：无语境时不得出现【语境】行，且与旧行为一致（无该标记）。
	noCtx := reviewBatchPrompt(srcs, trs, nil, "he", "", "")
	for _, line := range strings.Split(noCtx, "\n") {
		if strings.HasPrefix(line, "【语境】") {
			t.Fatalf("无语境时不应输出【语境】数据行（fail-open）：%s", line)
		}
	}
}

func TestReviewBatchPromptContextNotLeakedInstruction(t *testing.T) {
	p := reviewBatchPrompt([]string{"共享底座"}, []string{"יסוד"}, []string{"邻段：价格"}, "he", "", "")
	// 【语境】只作消歧，提示词必须明确"不要翻译它/不要写进译文"。
	if !strings.Contains(p, "不要翻译它") || !strings.Contains(p, "不要把它") {
		t.Fatalf("语境防泄漏指令缺失：%s", p)
	}
}

func TestReviewInstructionIsWordAgnostic(t *testing.T) {
	p := reviewBatchPrompt([]string{"任意词"}, []string{"tr"}, nil, "he", "", "")
	// B2：通用方法指令必须在；但不得列举 底座/搭建/接口 等具体词，也不得给希伯来语答案。
	if !strings.Contains(p, "按目标语习惯的术语翻译") || !strings.Contains(p, "不要按源文字面直译") {
		t.Fatal("缺少语境驱动的通用审校指令")
	}
	for _, banned := range []string{"底座", "搭建", "接口", "תשתית", "ממשק"} {
		if strings.Contains(p, banned) {
			t.Fatalf("审校提示词不得写死具体词/答案（按词打补丁回潮）：%s", banned)
		}
	}
}

func TestWithReviewBatchContextFailOpen(t *testing.T) {
	if got := reviewBatchContextsFromCtx(context.Background()); got != nil {
		t.Fatalf("未注入时应返回 nil，实得 %v", got)
	}
	ctx := WithReviewBatchContext(context.Background(), []string{"a", "b"})
	if got := reviewBatchContextsFromCtx(ctx); len(got) != 2 || got[0] != "a" {
		t.Fatalf("注入后读取不符：%v", got)
	}
	// 空切片不得创建无效载体。
	if got := reviewBatchContextsFromCtx(WithReviewBatchContext(context.Background(), nil)); got != nil {
		t.Fatalf("空语境不应注入：%v", got)
	}
}

func TestReviewContextKillSwitch(t *testing.T) {
	t.Setenv("DOC_REVIEW_CONTEXT", "0")
	if !reviewContextDisabled() {
		t.Fatal("DOC_REVIEW_CONTEXT=0 应关闭语境注入")
	}
	t.Setenv("DOC_REVIEW_CONTEXT", "1")
	if reviewContextDisabled() {
		t.Fatal("DOC_REVIEW_CONTEXT=1 应保持开启")
	}
}

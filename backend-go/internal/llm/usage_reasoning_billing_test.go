// ============ 本文件职责中文说明 ============
// D8「思考 token 计费」机械锁（2026-12-04，工单 T20261202163403KCP 复盘批）。
//
// 用户裁决 2：复核腿烧掉的思考 token **由客户承担**。要守住三件事，缺一件就是账单失真：
//
//	① **口径唯一**：输出量一律 `Usage.EffectiveCompletion()` = max(completion, reasoning)；
//	② **两路一致**：非流式 `CallChat` 与流式 `StreamChat` 必须把**同一个值**交给
//	   用量收集器（CollectorFrom(ctx).Add）与单次探针（probeUsage）；
//	③ **不多收**：供应商已把思考计入 completion 时，max 恒等（不许写成相加，那是双计）。
//
// 为什么判据要落在源码形态上：行为腿只能证明"这一份夹具算对了"；
// 把 `uc.Add(prompt, outTok+reasoning)` 写成相加，两条腿的**夹具里 reasoning 恰好为 0**
// 时行为腿照样绿。所以本锁同时点名两处归集点的**入参形态**。
//
// 全部走 httptest 本地假端点，不依赖外网。
// =============================================
package llm

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// TestReasoningBillingBothLegsAgree 两路一致：同一份 usage 在两路下给出同一个输出 token 数。
//
// 夹具刻意让 reasoning(90) > completion(5)：这正是"思考单列且不计入 completion"那一档，
// 也是唯一能区分 max 与"只取 completion"的档位。
func TestReasoningBillingBothLegsAgree(t *testing.T) {
	const body = `{"choices":[{"message":{"content":"译文","reasoning_content":"想"},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":10,"completion_tokens":5,"completion_tokens_details":{"reasoning_tokens":90}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	c := newTestClient(t, nil)
	// 非流式腿。
	ucCall := &UsageCollector{}
	_, _, err := c.CallChat(WithUsageCollector(context.Background(), ucCall), srv.URL+"/v1", "k", "m", nil, 64, false, 0.3)
	if err != nil {
		t.Fatalf("CallChat: %v", err)
	}
	// 流式腿：同一份 usage 放在尾包（SSE 只吐正文增量）。
	sse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		f := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"译\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"文\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{}}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"completion_tokens_details\":{\"reasoning_tokens\":90}}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		f.Flush()
	}))
	defer sse.Close()
	ucStream := &UsageCollector{}
	if _, _, err := c.StreamChat(WithUsageCollector(context.Background(), ucStream), sse.URL+"/v1", "k", "m", nil, 64, 0.3, nil); err != nil {
		t.Fatalf("StreamChat: %v", err)
	}

	_, callOut := ucCall.Totals()
	_, streamOut := ucStream.Totals()
	if callOut != 90 || streamOut != 90 {
		t.Fatalf("两路输出 token 都应为 max(5,90)=90，实得 CallChat=%d StreamChat=%d", callOut, streamOut)
	}
	// 反向对照：若口径退化成"只取 completion"，两条腿都会是 5——证明上面的 90 确有射程。
	if callOut == 5 || streamOut == 5 {
		t.Fatal("反向对照失效：读数等于 completion，说明 reasoning 那一维根本没进计费")
	}
}

// TestReasoningBillingNoDoubleCount 不多收：思考已含在 completion 内时，max 恒等（不许相加）。
func TestReasoningBillingNoDoubleCount(t *testing.T) {
	u := Usage{PromptTokens: 10, CompletionTokens: 120}
	u.CompletionTokensDetails.ReasoningTokens = 40
	if got := u.EffectiveCompletion(); got != 120 {
		t.Fatalf("思考已计入 completion 时必须恒等 120，实得 %d（相加会多收 40）", got)
	}
	// 反向对照：相加形态给出 160 ≠ 120，证明这条等值判据不是恒真。
	if sum := u.CompletionTokens + u.CompletionTokensDetails.ReasoningTokens; sum == u.EffectiveCompletion() {
		t.Fatal("反向对照失效：相加与 max 相等，夹具里思考必然为 0")
	}
}

// TestReasoningBillingProbeMatchesCollector 单次探针与收集器同源同值（D3 的预算判据靠它）。
func TestReasoningBillingProbeMatchesCollector(t *testing.T) {
	const body = `{"choices":[{"message":{"content":"译文"},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":10,"completion_tokens":5,"completion_tokens_details":{"reasoning_tokens":77}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	c := newTestClient(t, nil)
	uc := &UsageCollector{}
	var probeOut int64
	ctx := WithUsageCollector(context.Background(), uc)
	ctx = WithUsageProbe(ctx, func(_, out int64) { probeOut = out })
	if _, _, err := c.CallChat(ctx, srv.URL+"/v1", "k", "m", nil, 64, false, 0.3); err != nil {
		t.Fatalf("CallChat: %v", err)
	}
	_, out := uc.Totals()
	if probeOut != out || out != 77 {
		t.Fatalf("探针与收集器必须同源同值（都是 77），实得 probe=%d collector=%d", probeOut, out)
	}
}

// TestReasoningBillingSingleWritePoint 源码形态：两处归集点的入参都是 max 口径的值。
//
// 判据只问"Add 的第二个实参是不是那个已归一化的局部变量"，不问整份表达式——
// 表达式可以随意重构，但**归一化必须在 Add 之前发生**，否则相加/只取 completion
// 会在某一次重构里悄悄回来（本仓 §一·11「多把尺子」的典型形态）。
func TestReasoningBillingSingleWritePoint(t *testing.T) {
	raw, err := os.ReadFile("client.go")
	if err != nil {
		t.Fatalf("读 client.go 失败，守卫腿无对象：%v", err)
	}
	src := stripGoComments(string(raw))
	// 正向前提：归一化就在两处 Add 的上游。
	for _, want := range []string{
		"outTok := cr.Usage.EffectiveCompletion()",
		"uc.Add(cr.Usage.PromptTokens, outTok)",
		"uc.Add(prompt, completion)",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("client.go 缺形态 %q ⇒ 归集点或归一化被挪走，判据前提不在了", want)
		}
	}
	// 负向：归集点不许出现相加形态（那是双计）。
	for _, bad := range []string{
		"uc.Add(cr.Usage.PromptTokens, cr.Usage.CompletionTokens+",
		"uc.Add(prompt, completion+",
		"uc.Add(prompt, completion +",
	} {
		if strings.Contains(src, bad) {
			t.Errorf("client.go 出现 %q ⇒ 思考 token 被双计（用户裁决 2 只要求不白送，不是多收）", bad)
		}
	}
	// 射程自证：两处 Add 必须都在（只留一处说明有一条腿绕过计费）。
	if n := strings.Count(src, "uc.Add("); n < 3 {
		t.Fatalf("uc.Add( 只有 %d 处（chat 两路 + embed 一路 = 3）⇒ 扫描面疑似失明", n)
	}
}

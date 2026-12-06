// ============ 本文件职责中文说明 ============
// D1「思考隔离」机械锁（2026-12-04，工单 T20261202163403KCP 复盘批）。
//
// 要守的两条事实（缺一条就是客户拿到"先一大段思考再给译文"的产物）：
//
//	① **类型隔离**：`reasoning_content` 与 `content` 是两个字段，任何路径都不得相加；
//	② **流式隔离**：`delta.reasoning_content` 只许累加长度计数，**永不**写进正文缓冲 / 不回调 onDelta。
//
// 另外锁住 D8 的计费口径：`Usage.EffectiveCompletion` = max(completion, reasoning)，
// 且非流式（CallChat）与流式（StreamChat）两条腿必须把**同一个**口径交给收集器与 OnUsage。
//
// 每条判据都配反向对照：把"相加"那一路写成局部实现，断言它与实际产物**不相等**——
// 否则一条恒真的断言看起来也像有射程（AGENTS §三「断言自己会撒谎」那一族）。
// 全部走 httptest 本地假端点，不依赖外网。
// =============================================
package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// TestReasoningContentNeverMergedIntoContent 类型隔离：反序列化后 Content 只有正文。
func TestReasoningContentNeverMergedIntoContent(t *testing.T) {
	raw := `{"choices":[{"message":{"content":"这是一个可用的译文","reasoning_content":"先想一下：用户要的是希伯来语……"},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":10,"completion_tokens":5,"completion_tokens_details":{"reasoning_tokens":40}}}`
	var cr ChatResponse
	if err := json.Unmarshal([]byte(raw), &cr); err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if len(cr.Choices) != 1 {
		t.Fatalf("夹具形态不对：choices=%d", len(cr.Choices))
	}
	got := cr.Choices[0].Message.Content
	if got != "这是一个可用的译文" {
		t.Fatalf("Content 被污染了（思考混进了正文）：%q", got)
	}
	// 字段还在（用于观测/计费），只是不许进正文。
	if cr.Choices[0].Message.ReasoningContent == "" {
		t.Fatal("reasoning_content 没被解析到——字段名写错会让隔离腿变成'没有思考可隔离'的空转")
	}
	// 反向对照：若有人把两者相加，结果必然与 Content 不同 ⇒ 上面那条断言确有射程。
	if merged := cr.Choices[0].Message.Content + cr.Choices[0].Message.ReasoningContent; merged == got {
		t.Fatal("反向对照失效：相加后与正文相等，说明夹具里根本没有思考内容")
	}
}

// TestEffectiveCompletionIsMaxOfCompletionAndReasoning 计费口径：max 语义的四个档位。
func TestEffectiveCompletionIsMaxOfCompletionAndReasoning(t *testing.T) {
	cases := []struct {
		name       string
		completion int64
		reasoning  int64
		want       int64
	}{
		{"供应商未回传思考", 120, 0, 120},
		{"思考已含在 completion 内", 120, 40, 120},
		{"思考单列且不计入 completion", 40, 120, 120},
		{"两者都为 0", 0, 0, 0},
	}
	for _, c := range cases {
		u := Usage{CompletionTokens: c.completion}
		u.CompletionTokensDetails.ReasoningTokens = c.reasoning
		if got := u.EffectiveCompletion(); got != c.want {
			t.Errorf("%s：EffectiveCompletion=%d，期望 %d", c.name, got, c.want)
		}
	}
}

// TestCallChatBillsReasoningTokens 非流式腿：思考 token 单列时，收集器与 OnUsage 拿到 max。
func TestCallChatBillsReasoningTokens(t *testing.T) {
	body := `{"choices":[{"message":{"content":"译文","reasoning_content":"想"},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":10,"completion_tokens":5,"completion_tokens_details":{"reasoning_tokens":90}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	c := newTestClient(t, nil)
	var hooked int64
	c.OnUsage = func(_ context.Context, _ string, _, completion int64) error {
		hooked = completion
		return nil
	}
	uc := &UsageCollector{}
	ctx := WithUsageCollector(context.Background(), uc)
	content, _, err := c.CallChat(ctx, srv.URL+"/v1", "k", "m", nil, 64, false, 0.3)
	if err != nil {
		t.Fatalf("CallChat: %v", err)
	}
	if content != "译文" {
		t.Fatalf("正文被污染：%q", content)
	}
	if _, comp := uc.Totals(); comp != 90 {
		t.Errorf("收集器输出 token 应为 max(5,90)=90，实得 %d", comp)
	}
	if hooked != 90 {
		t.Errorf("OnUsage 输出 token 应为 90，实得 %d（计费与收集器各用一把尺子）", hooked)
	}
}

// reasoningSSE 假端点：先推思考增量、再推正文增量，尾包 usage 单列 reasoning_tokens。
func reasoningSSE(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	f := w.(http.Flusher)
	chunk := func(data string) {
		_, _ = io.WriteString(w, "data: "+data+"\n\n")
		f.Flush()
	}
	chunk(`{"choices":[{"delta":{"reasoning_content":"先想"}}]}`)
	chunk(`{"choices":[{"delta":{"reasoning_content":"一下"}}]}`)
	chunk(`{"choices":[{"delta":{"content":"שלום"}}]}`)
	chunk(`{"choices":[{"delta":{"content":" עולם"},"finish_reason":"stop"}]}`)
	chunk(`{"choices":[{"delta":{}}],"usage":{"prompt_tokens":8,"completion_tokens":4,"completion_tokens_details":{"reasoning_tokens":30}}}`)
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	f.Flush()
}

// TestStreamChatKeepsReasoningOutOfContent 流式隔离：正文与增量里都不许出现思考。
func TestStreamChatKeepsReasoningOutOfContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reasoningSSE(w)
	}))
	defer srv.Close()

	c := newTestClient(t, nil)
	uc := &UsageCollector{}
	ctx := WithUsageCollector(context.Background(), uc)
	beforeReasoning := obsReasoningChars.Load()
	var deltas []string

	full, _, err := c.StreamChat(ctx, srv.URL+"/v1", "k", "m", nil, 64, 0.3, func(s string) { deltas = append(deltas, s) })
	if err != nil {
		t.Fatalf("StreamChat: %v", err)
	}
	if full != "שלום עולם" {
		t.Fatalf("正文被思考污染了：%q", full)
	}
	joined := strings.Join(deltas, "")
	if strings.Contains(joined, "先想") || strings.Contains(joined, "一下") {
		t.Fatalf("思考增量被推给了调用方（客户会先看到一段思考）：%v", deltas)
	}
	if joined != full {
		t.Fatalf("增量拼接应与最终正文等值：%q vs %q", joined, full)
	}
	// 计费腿：max(4, 30) = 30
	if _, comp := uc.Totals(); comp != 30 {
		t.Errorf("流式输出 token 应为 max(4,30)=30，实得 %d", comp)
	}
	// 观测腿：思考字符数只记长度（"先想"+"一下" = 4 runes），不落内容。
	if got := obsReasoningChars.Load() - beforeReasoning; got != 4 {
		t.Errorf("思考字符计数应为 4，实得 %d（这条计数器是排障时唯一能回答『思考烧了多少』的读数）", got)
	}
	// 反向对照：若把思考拼进正文，正文长度必然大于源正文——证明上面那份等值判据不是恒真。
	if len([]rune(full)) >= len([]rune(full+"先想一下")) {
		t.Fatal("反向对照失效：拼接后长度没有增长，判据无射程")
	}
}

// TestStreamChatReasoningIsolationSourceWiring 守卫级腿：按源码数形态，防"行为恰好通过"的假绿。
//
// 行为腿只能证明"这一次的 SSE 里没混进去"；它判不出有人把累加行挪到正文分支之后
// （那时 delta 与 full 都已经被写过）。所以这一腿直接点名两条禁止形态。
func TestStreamChatReasoningIsolationSourceWiring(t *testing.T) {
	src, err := os.ReadFile("client.go")
	if err != nil {
		t.Fatalf("读 client.go 失败，守卫腿无对象：%v", err)
	}
	text := stripGoComments(string(src))
	// 正向前提：累加与正文写入两条都在（文件被改名/重写时先红这一条，而不是让负向恒真）。
	for _, want := range []string{
		"reasoning += int64(len([]rune(ch.Delta.ReasoningContent)))",
		"full.WriteString(ch.Delta.Content)",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("client.go 缺形态 %q——判据的前提不在了（先核实现，别先改判据）", want)
		}
	}
	// 负向：思考不许进正文缓冲、不许回调。
	for _, bad := range []string{
		"full.WriteString(ch.Delta.ReasoningContent)",
		"onDelta(ch.Delta.ReasoningContent)",
	} {
		if strings.Contains(text, bad) {
			t.Errorf("client.go 出现 %q ⇒ 思考会进客户屏幕与入库正文", bad)
		}
	}
}

// TestReviewReasoningReadoutWiredBothLegs 方案 D1 的观测腿：每次带思考的调用都要有一行可读读数。
//
// 为什么必须按源码形态数调用点：`/metrics` 的累计计数只能回答"总共烧了多少"，
// 回答不了"这一枪的 reason_chars/out_chars/finish/budget 各是多少"。后者正是
// 复核腿空产物时把 `err="<nil>"` 翻译成 actionable 读数的唯一现场证据。
// 两路（CallChat/StreamChat）必须共用同一个函数；各写一行迟早口径漂开。
func TestReviewReasoningReadoutWiredBothLegs(t *testing.T) {
	raw, err := os.ReadFile("client.go")
	if err != nil {
		t.Fatalf("读 client.go 失败，守卫腿无对象：%v", err)
	}
	src := stripGoComments(string(raw))
	// 正向：唯一函数里必须点名这四个长度/档位字段，且两路各调用一次。
	for _, want := range []string{
		`observability.Info(ctx, "复核腿思考读数"`,
		`"reason_chars", reasonChars`, `"out_chars", outChars`,
		`"finish", finish`, `"budget", budget`,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("client.go 缺形态 %q ⇒ 排障读数不完整", want)
		}
	}
	calls := strings.Count(src, "recordReviewReasoningReadout(ctx,")
	if calls != 2 {
		t.Fatalf("两路调用点应恰好 2 个，实得 %d ⇒ 有一路复核调用没有思考读数", calls)
	}
	// 负向：读数里不许带思考/译文正文（只记长度与档位）。
	for _, bad := range []string{
		`"reason", ReasoningContent`, `"content", content`,
	} {
		if strings.Contains(src, bad) {
			t.Errorf("client.go 出现 %q ⇒ 客户资料进了日志", bad)
		}
	}
}

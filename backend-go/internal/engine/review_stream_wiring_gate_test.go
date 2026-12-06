// ============ review_stream_wiring_gate_test.go · 职责说明 ============
// ★ 2026-12-04 D4 锁：复核腿「没有前端 sink 也走流式」的接线只有一处，且三条腿都挂上。
//
// 缺陷本体（工单 T20261202163403KCP）：复核档是推理模型，一次生成 40–125 s，
// 而全站共用的 `Transport.ResponseHeaderTimeout=60s` 在**响应头到达之前**就把请求掐掉。
// 唯一的正解是「让响应头先到」＝走 SSE（流式），而不是把 60 s 抬大（那会让所有腿都更久才失败）。
//
// 这条链最容易退化的两个形态（本锁各配一条判据）：
//
//	① **某条腿忘了挂** ⇒ 它仍然用 CallChat，超时照旧；日志里只会是"复核腿又 timeout"，
//	   而**没有任何读数**指向"这条腿根本没走流式"（同 §一·12「有自动降级的链路」那一族）。
//	② **误用 `WithStreamSuppressed`** ⇒ 它抑制的是**初翻腿**的流式输出，会让同一条链上的
//	   初翻腿一起静默；两条语义混成一个开关，症状在客户屏幕上（初翻不出字）而不是日志里。
//
// 因此本文件分两层：
//   - 接线层：三条腿的函数体里必须都有 `reviewStreamCtx(`（按调用点全集数）；
//   - 行为层：假上游真收 `"stream":true`，且批量回执能被解析、采纳；REVIEW_STREAM_FIRST=0 时退回非流式。
//
// 全程 httptest 假上游、内存 Store、自钉 sqlite 方言。
// ==================================================
package engine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"translator/internal/config"
)

// rswUpstream 记一次假上游请求的形态（是否流式），并按形态回 SSE 或 JSON。
type rswUpstream struct {
	mu     sync.Mutex
	stream []bool
}

// rswEngine 造一台按 `stream` 字段分派的假上游；reply 决定回执正文（两种形态同一个内容）。
func rswEngine(t *testing.T, reply string) (*Engine, *rswUpstream) {
	t.Helper()
	up := &rswUpstream{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Stream bool `json:"stream"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		up.mu.Lock()
		up.stream = append(up.stream, body.Stream)
		up.mu.Unlock()

		if !body.Stream {
			w.Header().Set("Content-Type", "application/json")
			b, _ := json.Marshal(map[string]any{
				"choices": []any{map[string]any{
					"message":       map[string]any{"content": reply},
					"finish_reason": "stop",
				}},
				"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 20},
			})
			_, _ = w.Write(b)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		f := w.(http.Flusher)
		// 正文分两片推下来（真实复核腿也是多片），尾包带 usage。
		half := len(reply) / 2
		for _, part := range []string{reply[:half], reply[half:]} {
			chunk, _ := json.Marshal(map[string]any{
				"choices": []any{map[string]any{"delta": map[string]any{"content": part}}},
			})
			_, _ = io.WriteString(w, "data: "+string(chunk)+"\n\n")
			f.Flush()
		}
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":20}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		f.Flush()
	}))
	t.Cleanup(srv.Close)

	old := config.C
	cfg := config.Default()
	cfg.DatabaseDriver = "sqlite" // 自钉方言（AGENTS §一·4）
	cfg.OnlineAPIBase = srv.URL + "/v1"
	cfg.OnlineAPIKey = "test-key"
	cfg.OnlineAPIKeyIsPlaceholder = false
	cfg.OnlineModel = "test-model"
	config.C = cfg
	t.Cleanup(func() { config.C = old })

	e := NewEngine(cfg, nil, nil, nil)
	e.St = newTestStore(t)
	setStageModels(t, e.St, config.StageModels{
		config.StageReview: {Provider: "review", APIBase: srv.URL + "/v1", APIKey: "k", Model: "review/M"},
	})
	// ⚠️ 顺序陷阱（同 rrEngine）：newTestStore 内部会 config.C = config.Default()，
	// 会把假上游 base/key 整个换回现网配置 ⇒ 必须在它之后钉回本夹具。
	config.C = cfg
	return e, up
}

// rswStreamFlags 取每次请求的 stream 读数。
func (u *rswUpstream) rswStreamFlags() []bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]bool, len(u.stream))
	copy(out, u.stream)
	return out
}

// TestReviewStreamCtxKeepsExistingSink 已有内层 sink 时**不覆盖**（覆盖＝客户能看到的审校稿变丢弃）。
func TestReviewStreamCtxKeepsExistingSink(t *testing.T) {
	t.Setenv("REVIEW_STREAM_FIRST", "")
	var called int
	base := withStreamSinkInner(context.Background(), func(string) { called++ })
	got := reviewStreamCtx(base)
	sink := streamSinkInnerFromCtx(got)
	if sink == nil {
		t.Fatal("原本就有 sink，返回后反而丢了")
	}
	sink("x")
	if called != 1 {
		t.Fatalf("必须仍是原来那个 sink（实得调用计数 %d）", called)
	}
}

// TestReviewStreamCtxKillSwitch REVIEW_STREAM_FIRST=0 ⇒ 不装丢弃 sink（应急退回纯非流式）。
func TestReviewStreamCtxKillSwitch(t *testing.T) {
	t.Setenv("REVIEW_STREAM_FIRST", "0")
	if streamSinkInnerFromCtx(reviewStreamCtx(context.Background())) != nil {
		t.Fatal("REVIEW_STREAM_FIRST=0 时不许装丢弃 sink（否则回滚开关是假的）")
	}
	t.Setenv("REVIEW_STREAM_FIRST", "")
	if streamSinkInnerFromCtx(reviewStreamCtx(context.Background())) == nil {
		t.Fatal("默认档必须装丢弃 sink——否则复核腿仍会撞 60s 响应头超时")
	}
}

// TestReviewStreamWiringAllThreeLegs 接线层：三条腿（改写/审校/批量）各有一处。
func TestReviewStreamWiringAllThreeLegs(t *testing.T) {
	cases := []struct {
		anchor string
		why    string
	}{
		{"func (e *Engine) translateWithFeedbackEx(", "改写腿（translateWithFeedbackEx）"},
		{"func (e *Engine) ReviewTranslation(", "单段审校腿（ReviewTranslation）"},
		{"func (e *Engine) reviewBatchChunkDepth(", "批量审校腿（reviewBatchChunkDepth）"},
	}
	src := dropGoComments(readEngineSource(t, "engine.go"))
	for _, c := range cases {
		body := funcBody(src, c.anchor, t)
		if !strings.Contains(body, "reviewStreamCtx(") {
			t.Errorf("%s 未挂 reviewStreamCtx( ⇒ 这条腿仍走 CallChat，40–125 s 超时照旧", c.why)
		}
	}
	// 负向：复核链不许误用"抑制初翻流式"的那个开关（语义不同，见文件头 ②）。
	rr := dropGoComments(readEngineSource(t, "review_reason.go"))
	if strings.Contains(rr, "WithStreamSuppressed") {
		t.Error("review_reason.go 出现 WithStreamSuppressed ⇒ 会把同链的初翻腿一起静默")
	}
	if !strings.Contains(rr, "withStreamSinkInner") {
		t.Error("review_reason.go 丢了 withStreamSinkInner：丢弃 sink 的唯一形态不在了")
	}
}

// TestReviewBatchLegDialsStream 行为层：批量腿真发出 `"stream":true`，且回执能被解析采纳。
func TestReviewBatchLegDialsStream(t *testing.T) {
	t.Setenv("REVIEW_STREAM_FIRST", "")
	e, up := rswEngine(t, "1. First revised\n2. Second revised")
	src := []string{"第一段", "第二段"}
	tr := []string{"First", "Second"}
	out := e.ReviewTranslationBatch(context.Background(), src, tr, "en", config.StageReview)
	if len(out) != 2 || !strings.Contains(out[0], "First revised") || !strings.Contains(out[1], "Second revised") {
		t.Fatalf("批量流式回执未被采纳：%v", out)
	}
	flags := up.rswStreamFlags()
	if len(flags) == 0 || !flags[0] {
		t.Fatalf("批量腿首拨必须是流式（实得 %v）——这是绕开 60s 响应头超时的唯一正解", flags)
	}
}

// TestReviewSingleLegDialsStream 行为层：单段审校腿同样走流式。
func TestReviewSingleLegDialsStream(t *testing.T) {
	t.Setenv("REVIEW_STREAM_FIRST", "")
	e, up := rswEngine(t, "First revised")
	got := e.ReviewTranslation(context.Background(), "原文", "First", "en", config.StageReview)
	if !strings.Contains(got, "First revised") {
		t.Fatalf("单段流式回执未被采纳：%q", got)
	}
	flags := up.rswStreamFlags()
	if len(flags) == 0 || !flags[0] {
		t.Fatalf("单段腿首拨必须是流式（实得 %v）", flags)
	}
}

// TestReviewStreamKillSwitchDialsNonStream REVIEW_STREAM_FIRST=0 ⇒ 真退回非流式（行为跟随，不是只回显）。
func TestReviewStreamKillSwitchDialsNonStream(t *testing.T) {
	t.Setenv("REVIEW_STREAM_FIRST", "0")
	e, up := rswEngine(t, "First revised")
	got := e.ReviewTranslation(context.Background(), "原文", "First", "en", config.StageReview)
	if !strings.Contains(got, "First revised") {
		t.Fatalf("非流式回执未被采纳：%q", got)
	}
	flags := up.rswStreamFlags()
	if len(flags) == 0 || flags[0] {
		t.Fatalf("REVIEW_STREAM_FIRST=0 时必须真退回非流式（实得 %v）", flags)
	}
}

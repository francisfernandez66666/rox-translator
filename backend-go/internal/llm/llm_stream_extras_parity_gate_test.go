// ============ 本文件职责中文说明 ============
// D4b「流式腿与同步腿的厂商私有字段同口径」机械锁（2026-12-04）。
//
// 背景：`WithChatExtraParams` 挂在 ctx 上（现网唯一用途＝关掉推理模型的思维链、
// 以及未来按供应商传私有采样参数）。旧形态只有 `CallChat` 读它，`StreamChat` 不读 ⇒
// 同一份 ctx 走流式时**静默丢掉**私有字段：不报错、不断言失败，只是两条腿对同一家供应商
// 行为不同（AGENTS §一·11「多把尺子」）。
//
// 本锁按三条腿判：
//
//	① 同一 ctx 分别走两条腿，请求体里的 extras **逐键相等**；
//	② 两条腿都必须拒绝 extras 对标准字段（model/messages/max_tokens/temperature/stream）的覆盖；
//	③ 源码级：StreamChat 必须在 `json.Marshal(payload)` **之前**合并 extras（位置写错＝死码）。
//
// 全部走 httptest 本地假端点。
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

// parityServer 同一端点同时服务非流式与流式请求，把请求体交回夹具。
func parityServer(t *testing.T, captured *[]map[string]interface{}) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var m map[string]interface{}
		if err := json.Unmarshal(body, &m); err != nil {
			t.Errorf("请求体不是合法 JSON：%v", err)
		}
		*captured = append(*captured, m)
		if stream, _ := m["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			f := w.(http.Flusher)
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{}}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2}}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			f.Flush()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
	}))
}

// extrasOf 取出请求体里的厂商私有键（扣掉标准字段），用于两条腿逐键比对。
func extrasOf(m map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{}
	for k, v := range m {
		if chatReservedPayloadKeys[k] || k == "stream_options" {
			continue
		}
		out[k] = v
	}
	return out
}

// TestStreamAndCallChatCarrySameExtras 主判据：同一 ctx 两条腿的 extras 逐键相等。
func TestStreamAndCallChatCarrySameExtras(t *testing.T) {
	var got []map[string]interface{}
	srv := parityServer(t, &got)
	defer srv.Close()

	c := newTestClient(t, nil)
	msgs := []map[string]string{{"role": "user", "content": "hi"}}
	// 用真实形态（NoThinkingExtra）当夹具，避免自造一个没人会用的键。
	ctx := WithChatExtraParams(context.Background(), NoThinkingExtra())

	if _, _, err := c.CallChat(ctx, srv.URL+"/v1", "k", "real-model", msgs, 100, false, 0.3); err != nil {
		t.Fatalf("CallChat: %v", err)
	}
	if _, _, err := c.StreamChat(ctx, srv.URL+"/v1", "k", "real-model", msgs, 100, 0.3, nil); err != nil {
		t.Fatalf("StreamChat: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("夹具没收到两条请求：%d", len(got))
	}
	a, b := extrasOf(got[0]), extrasOf(got[1])
	if len(a) == 0 {
		t.Fatal("非流式请求体里没有 extras——夹具/上下文没挂上，后面的比对会变成两边都空")
	}
	if len(a) != len(b) {
		t.Fatalf("两条腿的 extras 键数不等：CallChat=%v StreamChat=%v", a, b)
	}
	for k, va := range a {
		vb, has := b[k]
		if !has {
			t.Errorf("StreamChat 丢了私有键 %q（流式腿与同步腿口径不一致）", k)
			continue
		}
		ja, _ := json.Marshal(va)
		jb, _ := json.Marshal(vb)
		if string(ja) != string(jb) {
			t.Errorf("私有键 %q 值不等：CallChat=%s StreamChat=%s", k, ja, jb)
		}
	}
	// 对照腿：标准字段在流式腿里照旧由入参决定（不是被 extras 顺手改掉）。
	if got[1]["model"] != "real-model" {
		t.Errorf("流式腿 model 被改：%v", got[1]["model"])
	}
	if v, _ := got[1]["max_tokens"].(float64); v != 100 {
		t.Errorf("流式腿 max_tokens 被改：%v", got[1]["max_tokens"])
	}
	if s, _ := got[1]["stream"].(bool); !s {
		t.Error("流式腿没有带 stream=true")
	}
}

// TestBothLegsRejectReservedKeyOverride 两条腿都拒绝对标准字段的覆盖。
func TestBothLegsRejectReservedKeyOverride(t *testing.T) {
	var got []map[string]interface{}
	srv := parityServer(t, &got)
	defer srv.Close()

	c := newTestClient(t, nil)
	msgs := []map[string]string{{"role": "user", "content": "hi"}}
	ctx := WithChatExtraParams(context.Background(), map[string]interface{}{
		"model": "evil", "messages": "evil", "max_tokens": 999999, "temperature": 9.9, "stream": false,
		"thinking": map[string]interface{}{"type": "disabled"},
	})
	if _, _, err := c.CallChat(ctx, srv.URL+"/v1", "k", "real-model", msgs, 100, false, 0.3); err != nil {
		t.Fatalf("CallChat: %v", err)
	}
	if _, _, err := c.StreamChat(ctx, srv.URL+"/v1", "k", "real-model", msgs, 100, 0.3, nil); err != nil {
		t.Fatalf("StreamChat: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("夹具没收到两条请求：%d", len(got))
	}
	for i, name := range []string{"CallChat", "StreamChat"} {
		m := got[i]
		if m["model"] != "real-model" {
			t.Errorf("%s：model 被 extras 覆盖（症状是译文突然变差而不是报错）", name)
		}
		if v, _ := m["max_tokens"].(float64); v != 100 {
			t.Errorf("%s：max_tokens 被覆盖：%v", name, m["max_tokens"])
		}
		if _, ok := m["messages"].([]interface{}); !ok {
			t.Errorf("%s：messages 被覆盖成 %T", name, m["messages"])
		}
		if _, has := m["thinking"]; !has {
			t.Errorf("%s：拒绝保留键时连带丢掉了合法私有键（注入腿变死码）", name)
		}
	}
	if s, _ := got[1]["stream"].(bool); !s {
		t.Error("StreamChat：stream 字段被 extras 关掉了，这条腿会退化成非流式请求")
	}
}

// TestStreamExtrasMergedBeforeMarshal 源码级位置锁：合并必须在序列化之前。
//
// 行为腿判不出"合并写在 Marshal 之后"——那时代码照样编译、extras 却永远进不了请求体，
// 而假端点收到的体里没有 extras，看起来与"没挂 extras"完全同形。
func TestStreamExtrasMergedBeforeMarshal(t *testing.T) {
	src, err := os.ReadFile("client.go")
	if err != nil {
		t.Fatalf("读 client.go 失败：%v", err)
	}
	text := stripGoComments(string(src))
	start := strings.Index(text, "func (c *Client) StreamChat(")
	if start < 0 {
		t.Fatal("找不到 StreamChat（判据锚点已漂）")
	}
	rest := text[start:]
	end := strings.Index(rest, "\nfunc ")
	if end < 0 {
		end = len(rest)
	}
	body := rest[:end]

	mergeAt := strings.Index(body, "ChatExtraParamsFromCtx(ctx)")
	marshalAt := strings.Index(body, "json.Marshal(payload)")
	if mergeAt < 0 {
		t.Fatal("StreamChat 没有合并厂商私有字段——同一 ctx 走流式就丢 extras")
	}
	if marshalAt < 0 {
		t.Fatal("StreamChat 里找不到 json.Marshal(payload)（判据锚点已漂，先核实现）")
	}
	if mergeAt > marshalAt {
		t.Fatal("合并写在序列化之后 ⇒ 字段永远进不了请求体（编译通过、行为静默失效）")
	}
	// 保留键过滤也必须在这一段里（只复制一半＝标准字段能被 extras 改掉）。
	if !strings.Contains(body, "chatReservedPayloadKeys[k]") {
		t.Error("StreamChat 合并 extras 时没有跳过保留键")
	}
}

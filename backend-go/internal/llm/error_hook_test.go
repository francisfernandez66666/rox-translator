// ============ 本文件职责中文说明 ============
// S5「模型报错可观测」上报咽喉（internal/llm/error_hook.go）的行为锁（★ 2026-11-29）。
//
// 为什么这一层必须单测，而不是只在 api 层测「站内信有没有发出去」：
// 上报咽喉是**脱敏的唯一落点**——api 层拿到的 ErrorEvent 里已经没有密钥、没有完整响应体。
// 一旦这一层的脱敏腿被摘掉（或上游换了一种错误文案形态），api 层的所有断言都会照常绿灯，
// 而站内信/告警正文里会带着客户的 apiKey 或整段供应商响应体。这是本仓最典型的
// 「读数要为事实背书」的反面：越安静的泄漏越没人发现。
//
// 五条判据（每条各治一病）：
//
//	A 脱敏与截断：detail 里 sk-/Bearer/长十六进制串一律抹掉、压成单行、≤160 字；
//	  ★ 必须配正向对照（`sk-<redacted>` 真的在），否则「detail 是空串」也会让负向全绿。
//	B provider 只取 host：endpoint 里的路径与查询串（可能带签名）不许进事件。
//	C observer 自己 panic 不许击穿模型调用链（旁路观测的底线）。
//	D 未注册 observer 时零副作用（单测/工具不注册时不产生任何事件）。
//	E fail* 三个助手「先上报、再原样返回」：返回的 err 与传入的是同一个（调用方重试口径不变），
//	  且 kind 分别落到 chat/stream/embed（三条腿不许混成一条——运营要能一眼看出是流式还是嵌入坏了）。
//
// 运行：cd backend-go && go test -count=1 ./internal/llm/ -run TestErrorHook
// ============================================
package llm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// captureErrorEvents 注册一个收集器并保证用例结束后清空全局 observer。
// 为什么必须清：errObserver 是进程级单例，残留会让同包其它用例的上报串进来（假红/假绿都难查）。
func captureErrorEvents(t *testing.T) *[]ErrorEvent {
	t.Helper()
	got := make([]ErrorEvent, 0, 2)
	SetErrorObserver(func(ev ErrorEvent) { got = append(got, ev) })
	t.Cleanup(func() { SetErrorObserver(nil) })
	return &got
}

// TestErrorHookRedactsSecret 判据 A＋B：脱敏、截断、单行、host-only。
func TestErrorHookRedactsSecret(t *testing.T) {
	got := captureErrorEvents(t)

	const (
		rawKey    = "sk-abcdef1234567890"
		rawBearer = "Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig"
		rawHex    = "0123456789abcdef0123456789abcdef"
		rawSecret = "SIGNED_QUERY_SECRET"
	)
	// 响应体刻意写成「多行 + 密钥 + 长串」：真实供应商报错最常见的三种形态一次凑齐。
	body := rawKey + "\nAuthorization: " + rawBearer + "\ntrace " + rawHex
	err := &StatusError{Code: 401, Body: body}

	ctx := WithUsageStage(context.Background(), UsageStageReview)
	reportLLMError(ctx, "chat", "https://api.example.com/v1/chat/completions?token="+rawSecret, "hunyuan-mt-7b", err)

	if len(*got) != 1 {
		t.Fatalf("observer 应收到 1 条事件，实得 %d", len(*got))
	}
	ev := (*got)[0]
	if ev.Provider != "api.example.com" {
		t.Fatalf("Provider 必须只取 host（路径/查询串可能带签名），实得 %q", ev.Provider)
	}
	if strings.Contains(ev.Provider, rawSecret) {
		t.Fatalf("Provider 里出现了查询串里的密钥 %q", rawSecret)
	}
	if ev.Model != "hunyuan-mt-7b" || ev.Kind != "chat" || ev.Status != 401 {
		t.Fatalf("基本字段不对: model=%q kind=%q status=%d", ev.Model, ev.Kind, ev.Status)
	}
	if ev.Stage != UsageStageReview {
		t.Fatalf("Stage 必须从 ctx 取到 %q，实得 %q", UsageStageReview, ev.Stage)
	}
	if ev.At.IsZero() || time.Since(ev.At) > time.Minute {
		t.Fatalf("At 应是本次上报时刻，实得 %v", ev.At)
	}

	// 负向：三类密钥形态都不许原样出现。
	for _, bad := range []string{rawKey, rawBearer, rawHex, rawSecret} {
		if strings.Contains(ev.Detail, bad) {
			t.Fatalf("detail 里泄漏了 %q：%q", bad, ev.Detail)
		}
	}
	// 正向对照：脱敏必须「真的动过手」，而不是把整段错误洗成空串（否则上面四条负向恒真）。
	if !strings.Contains(ev.Detail, "sk-<redacted>") {
		t.Fatalf("detail 必须保留脱敏后的痕迹 sk-<redacted>，实得 %q", ev.Detail)
	}
	if !strings.Contains(ev.Detail, "Bearer <redacted>") {
		t.Fatalf("detail 必须保留脱敏后的痕迹 Bearer <redacted>，实得 %q", ev.Detail)
	}
	if strings.ContainsAny(ev.Detail, "\r\n") {
		t.Fatalf("detail 必须压成单行（后台是表格/卡片），实得 %q", ev.Detail)
	}
	if n := utf8.RuneCountInString(ev.Detail); n > redactDetailMax+1 {
		t.Fatalf("detail 截断到 %d 字（含省略号 %d），实得 %d 字", redactDetailMax, redactDetailMax+1, n)
	}
}

// TestErrorHookTruncatesLongDetail 判据 A 的截断腿单独钉一次：
// 上面那条用真实密钥形态顺带覆盖了脱敏，但「没有密钥、只是很长」这一档才是运营最常看到的
// （供应商把整段 JSON 响应体塞进 message）。
// ⚠️ 刻意用**带空格**的长串：连续 40+ 的字母数字会被 reSecretLong 整段抹成 <redacted>，
// 那样测到的是脱敏腿而不是截断腿（两个判据必须各有一个有射程的靶子）。
func TestErrorHookTruncatesLongDetail(t *testing.T) {
	got := captureErrorEvents(t)
	long := strings.TrimSpace(strings.Repeat("field invalid ", 40))
	reportLLMError(context.Background(), "embed", "https://e.example.com/v1/embeddings", "bge-m3", errors.New(long))
	if len(*got) != 1 {
		t.Fatalf("observer 应收到 1 条事件，实得 %d", len(*got))
	}
	if n := utf8.RuneCountInString((*got)[0].Detail); n != redactDetailMax+1 {
		t.Fatalf("长 detail 必须截到 %d 字 + 省略号，实得 %d 字（%q）", redactDetailMax, n, (*got)[0].Detail)
	}
	if !strings.HasSuffix((*got)[0].Detail, "…") {
		t.Fatalf("超长 detail 必须以省略号结尾（让读的人知道还有下文），实得 %q", (*got)[0].Detail)
	}
}

// TestErrorHookObserverPanicIsContained 判据 C：observer 自己炸了也不许影响调用主链。
func TestErrorHookObserverPanicIsContained(t *testing.T) {
	SetErrorObserver(func(ErrorEvent) { panic("observer 自己坏了") })
	t.Cleanup(func() { SetErrorObserver(nil) })

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("observer panic 不许穿透到调用方（旁路观测的底线），实得 panic=%v", r)
		}
	}()
	reportLLMError(context.Background(), "chat", "https://api.example.com/v1/chat/completions", "m", errors.New("boom"))
}

// TestErrorHookNoObserverIsSilent 判据 D：未注册时零副作用。
func TestErrorHookNoObserverIsSilent(t *testing.T) {
	SetErrorObserver(nil)
	reportLLMError(context.Background(), "chat", "https://api.example.com", "m", errors.New("boom"))
	reportLLMError(context.Background(), "chat", "https://api.example.com", "m", nil) // nil err 也必须早退
}

// TestFailHelpersKeepErrorIdentity 判据 E：三个 fail* 助手「先上报、再原样返回」。
func TestFailHelpersKeepErrorIdentity(t *testing.T) {
	got := captureErrorEvents(t)
	base := errors.New("upstream boom")
	const endpoint = "https://api.example.com/v1/x"

	if _, _, err := failChat(context.Background(), endpoint, "m-chat", base); err != base {
		t.Fatalf("failChat 必须原样返回同一个 err（调用方重试口径据此短路），实得 %v", err)
	}
	if _, _, err := failStream(context.Background(), endpoint, "m-stream", base); err != base {
		t.Fatalf("failStream 必须原样返回同一个 err，实得 %v", err)
	}
	if vec, err := failEmbed(context.Background(), endpoint, "m-embed", base); err != base || vec != nil {
		t.Fatalf("failEmbed 必须返回 (nil, 同一个 err)，实得 (%v, %v)", vec, err)
	}

	if len(*got) != 3 {
		t.Fatalf("三条腿各应上报 1 条，实得 %d", len(*got))
	}
	// 三条腿的 kind 不许混成一条：运营要能一眼看出是流式还是嵌入坏了。
	wantKinds := []string{"chat", "stream", "embed"}
	wantModels := []string{"m-chat", "m-stream", "m-embed"}
	for i := range wantKinds {
		if (*got)[i].Kind != wantKinds[i] || (*got)[i].Model != wantModels[i] {
			t.Fatalf("第 %d 条应为 kind=%s model=%s，实得 kind=%s model=%s",
				i, wantKinds[i], wantModels[i], (*got)[i].Kind, (*got)[i].Model)
		}
	}
}

// TestClassifyLLMErrorFamilies 判据 A 的分类腿：
// HTTP 失败取状态码；超时/取消/空流这三类「非 HTTP」必须带前缀（后台要能分清该去换键还是等一等）。
func TestClassifyLLMErrorFamilies(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantPrefix string
	}{
		{"http401", &StatusError{Code: 401, Body: "bad key"}, 401, "api key 无效"},
		{"http429", &StatusError{Code: 429}, 429, "rate_limited"},
		{"timeout", context.DeadlineExceeded, 0, "timeout: "},
		{"canceled", context.Canceled, 0, "canceled: "},
		{"no_usage", errNoStreamUsage, 0, "no_usage: "},
		{"plain", errors.New("dial tcp: i/o timeout"), 0, "dial tcp"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, detail := classifyLLMError(c.err)
			if status != c.wantStatus {
				t.Fatalf("status 期望 %d，实得 %d（detail=%q）", c.wantStatus, status, detail)
			}
			if !strings.HasPrefix(detail, c.wantPrefix) {
				t.Fatalf("detail 期望以 %q 开头，实得 %q", c.wantPrefix, detail)
			}
		})
	}
}

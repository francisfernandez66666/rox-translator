// ============ daily_quota_429_test.go · 职责说明 ============
// F-07（2026-12-13 上线前字节级 UAT 批）：**日用量墙必须回 429 + `Retry-After`**。
//
// 缺陷形态：对外契约（`openapi.v1.json`、`admin_openapi.go` 的中英内置文档）与前端
// `useChat.tsx` 的 `code === 'daily_quota_exceeded'` 分支都已经承诺 429，而后端
// `writeGateError` 只认 `insufficient_balance → 402`、其余一律 400 ⇒ 日墙落进「其余」。
// 客户与 SDK 看到的是「参数错」（400），不是「今日额度用完、多久后恢复」（429 + 退避头）。
//
// 三件各自答一件事，缺一件就是少测一维：
//
//	D1 行为：`daily_quota_exceeded` 的 quotaErr 经 `writeGateError` 出 429 +
//	   `code=daily_quota_exceeded` + `Retry-After ∈ [1,86400]`（0 会被 WithRetryAfter 当「不用等」不写头）；
//	D2 射程：生产代码里 `s.writeGateError(` 的调用点**恰好 11 处**（tickets 5 / stream 2 /
//	   chat_image 1 / chat_audio 3）。新增一处而没进这张台账 ⇒ 那个入口的日墙仍是 400，
//	   而单测看不见（它测的是函数、不是接线）——这正是「闸门全绿而契约是裂的」那一族；
//	D3 算法同源：429 分支的秒数只许取 `store.SecondsUntilUTCDayEnd`（日界与日计数器同一个
//	   `dayStartUnix`），禁止 handler 里现拼 86400 或 `time.Until(...)` 第二把尺子。
//
// ⚠️ 刻意**不**翻转的两档：`precheckTicketBalance`（余额预检）与 T40/T71 那两条 UAT 走的是
// 裸 `apiErr` ⇒ 仍是 400 QUOTA_EXCEEDED。余额预检的语义不是「今日额度」，把它也打成 429
// 会让客户端去等一个不会自己恢复的墙（见 F-07 方案 §D 与既有 T40/T71 断言）。
//
// 方言：本文件用 `newQuotaSaveProbe` 那套真 Store 夹具（自钉 SQLite + config.C，AGENTS §一·4）。
// 运行：env DB_DRIVER=sqlite go test -count=1 ./internal/api/ -run 'TestDailyQuota429|TestWriteGateErrorCallSites'
// ============================================
package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"translator/internal/billing"
)

// TestDailyQuota429 D1：日墙档真出 429，且退避头落在承诺区间。
func TestDailyQuota429(t *testing.T) {
	s := &Server{}
	gerr := billing.NewQuotaErr("已达到今日用量上限", "daily_quota_exceeded")
	req := httptest.NewRequest(http.MethodPost, "/api/tickets/create", nil)
	rec := httptest.NewRecorder()
	s.writeGateError(rec, req, gerr)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("日墙必须回 429（对外契约与前端分支都写着），got %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"code":"daily_quota_exceeded"`) {
		t.Fatalf("错误码必须是 daily_quota_exceeded（SDK 按它分支），got %s", body)
	}
	// 文案原样透出：前端 toast 读 message，QPS/组织墙那些既有话术不许被这一档改写。
	if !strings.Contains(body, "已达到今日用量上限") {
		t.Fatalf("文案必须原样保留，got %s", body)
	}
	ra := rec.Header().Get("Retry-After")
	n, err := strconv.Atoi(ra)
	if err != nil {
		t.Fatalf("429 必须带整数 Retry-After（0 不写头＝客户端立刻重打必拒的墙），got %q", ra)
	}
	if n < 1 || n > 86400 {
		t.Fatalf("Retry-After 必须落在 [1,86400]（距下一个 UTC 日界），got %d", n)
	}

	// 反向对照：非日墙档**不许**凭空带退避头（给没有冷却的拒绝加头＝客户端白等）。
	for _, c := range []struct {
		name string
		gerr error
		want int
	}{
		{"余额→402 无退避头", billing.NewQuotaErr("组织积分已耗尽", "insufficient_balance"), http.StatusPaymentRequired},
		{"QPS→400 无退避头", billing.NewQuotaErr("请求过于频繁，请稍后再试", ""), http.StatusBadRequest},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec2 := httptest.NewRecorder()
			s.writeGateError(rec2, httptest.NewRequest(http.MethodPost, "/api/x", nil), c.gerr)
			if rec2.Code != c.want {
				t.Fatalf("状态码应为 %d，got %d", c.want, rec2.Code)
			}
			if ra2 := rec2.Header().Get("Retry-After"); ra2 != "" {
				t.Fatalf("非日墙档不许带 Retry-After，got %q", ra2)
			}
		})
	}
}

// TestWriteGateErrorCallSites D2/D3：调用点台账（恰好 11 处、逐文件点名）＋ 秒数单一来源。
//
// 判据读**源码**而不是行为：行为腿（上面 D1）只能证明"这个函数会回 429"，
// 证明不了"每一个闸门拒绝入口都调它"。两半合起来才是这条修法的完整射程。
func TestWriteGateErrorCallSites(t *testing.T) {
	// 生产调用点台账（按文件点名）：改这个 map 就是一次"确认这个新入口也吃 429"的评审动作。
	want := map[string]int{
		"tickets.go":    5, // 文本建单 gate/precheck、文件建单 gate/precheck、手动 run
		"stream.go":     2, // 即时翻译流式与整篇两条
		"chat_image.go": 1, // 图片即时翻译
		"chat_audio.go": 3, // 语音识别两条 + 语音翻译一条
	}
	total := 0
	for f, n := range want {
		src := stripGoLineComments(readGateFile(t, f))
		if got := strings.Count(src, "s.writeGateError("); got != n {
			t.Fatalf("%s 里 s.writeGateError( 出现 %d 次，台账 %d —— 新增调用点必须同步进这张表并确认它吃 429（F-07 射程）", f, got, n)
		}
		total += n
	}
	if total != 11 {
		t.Fatalf("调用点总数台账应为 11，got %d（方案实读 tickets 5/stream 2/chat_image 1/chat_audio 3）", total)
	}

	// D3：429 分支的秒数只许来自 store.SecondsUntilUTCDayEnd 那一个算法。
	body := goFuncBody(t, stripGoCommentsForFormatGate(readGateFile(t, "tickets.go")), "func (s *Server) writeGateError(")
	if !strings.Contains(body, "store.SecondsUntilUTCDayEnd(") {
		t.Fatal("writeGateError 的日墙秒数必须委托 store.SecondsUntilUTCDayEnd（日界唯一算法），禁止现拼 86400/time.Until")
	}
	for _, bad := range []string{"86400", "time.Until("} {
		if strings.Contains(body, bad) {
			t.Fatalf("writeGateError 里出现了 %q ⇒ 第二把日界尺子（与日计数器 dayStartUnix 迟早差一天）", bad)
		}
	}
}

// ============ review_batch_parallel_gate_test.go · 职责说明 ============
// 复核批量腿「并发化 + 预算分档」的闸门锁（★ 2026-12-07，工单 T202612070001337KY）。
//
// 病灶（现网实测）：job120 的 83 分钟里初翻只花 7ms（268 段全命中记忆），
// 复核腿却发生 152 次调用、中位间隔 20s——因为 `ReviewTranslationBatch` 是**串行 for 循环**，
// 且 15 段/批 ≈ 3750 字必撞旧上限 32768，思考链吃满后 `budget_exhausted` 拆半（9 次），
// 调用数翻几倍。两处修法各有一条锁：
//
//	M1 并发：批与批之间可真并行（不是"看起来并行了但仍串行"）
//	M2 分档：待产出字符越长，预算上限档越高（32768 → 49152 → 65536）
//
// 方言口径（AGENTS §一·4）：本族固定内存 SQLite + 假上游，不碰外网。
// ============================================
package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"translator/internal/config"
	"translator/internal/llmsource"
	"translator/internal/tenant"
)

// reviewParStub 复核批假上游：每次调用睡 delay，记录"同时在飞的峰值"。
// 回执按 `N. 译文` 逐行给出，让 reviewBatchApply 能解析成功（不触发重拨）。
type reviewParStub struct {
	delay        time.Duration
	inflight     atomic.Int32
	peak         atomic.Int32
	calls        atomic.Int32
	failFirst429 int32 // >0：前 N 次直接回 429（测限流退避重拨）
}

// handler 并行复核假上游：按请求里的编号条数回执，并统计峰值并发。
func (u *reviewParStub) handler(w http.ResponseWriter, r *http.Request) {
	cur := u.inflight.Add(1)
	defer u.inflight.Add(-1)
	callNo := u.calls.Add(1)
	if callNo <= u.failFirst429 {
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"message":"rate limited"}}`)
		return
	}
	for {
		old := u.peak.Load()
		if cur <= old || u.peak.CompareAndSwap(old, cur) {
			break
		}
	}
	// 解析请求里有多少条编号（"1.\n【原文】..."），按条回执
	var body struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	user := ""
	for _, m := range body.Messages {
		if m.Role == "user" {
			user = m.Content
		}
	}
	n := strings.Count(user, "\n【原文】")
	if n == 0 {
		n = 1
	}
	time.Sleep(u.delay)
	var sb strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&sb, "%d. New translation sentence for this item.\n", i)
	}
	raw, _ := json.Marshal(sb.String())
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"choices":[{"message":{"content":%s},"finish_reason":"stop"}]}`, raw)
}

// reviewParEngine 装配：内存 SQLite + 假上游 + 标准方言。
func reviewParEngine(t *testing.T, u *reviewParStub) *Engine {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(u.handler))
	t.Cleanup(srv.Close)

	old := config.C
	cfg := config.Default()
	cfg.DatabaseDriver = "sqlite"
	cfg.OnlineAPIBase = srv.URL + "/v1"
	cfg.OnlineAPIKey = "test-key"
	cfg.OnlineModel = "test-model"
	cfg.ModelRoutes = nil // 阶段路由置空：否则 resolveStageModel 会用真实供应商基址（测试打 401）
	config.C = cfg
	t.Cleanup(func() { config.C = old })

	// ★ P0-5（2026-12-13）：llmsource 的 live 快照是**进程级单例**，本包前序用例（或失败分支）
	//   可能已灌入真实供应商基址；TTL 内懒探不会重读库，复核腿就会绕过假上游打 401、
	//   拿回 `reason!=""` 而保留原译文——表现是「第 1 段未被复核回执覆盖」的偶发红。
	//   这里显式清零快照并在收尾再清一次，防跨用例串状态（根因那层已由 newTestStore 的
	//   具名 shared-cache DSN 承担，本层是隔离兜底）。
	llmsource.ResetForTest()
	t.Cleanup(llmsource.ResetForTest)

	e := NewEngine(cfg, nil, nil, nil)
	e.St = newTestStore(t)
	// 测试库可能种了 stage_models / online_api_base（真实供应商基址）⇒ 复核会绕过假上游打 401。
	// 阶段路由置空 + 库内全局 LLM 配置指回假上游（llmsource 懒探会读库，不能只改 cfg）。
	_ = e.St.SetConfig("stage_models", "")
	_ = e.St.SetConfig("online_api_base", srv.URL+"/v1")
	_ = e.St.SetConfig("online_api_key", "test-key")
	_ = e.St.SetConfig("online_model", "test-model")
	return e
}

// TestReviewBatchConcurrencyClamp 档位钳位逐条现读（0/非法走默认 3；1 保留；99 钳 8）。
func TestReviewBatchConcurrencyClamp(t *testing.T) {
	cases := []struct {
		env  string
		want int
	}{
		{"", 3}, {"0", 3}, {"abc", 3}, {"1", 1}, {"3", 3}, {"6", 6}, {"99", 8},
	}
	for _, c := range cases {
		t.Setenv("REVIEW_BATCH_CONCURRENCY", c.env)
		if got := reviewBatchConcurrency(); got != c.want {
			t.Errorf("REVIEW_BATCH_CONCURRENCY=%q ⇒ %d，期望 %d", c.env, got, c.want)
		}
	}
}

// TestReviewBatchRunsChunksInParallel 真并发：2 段/批 → 4 批、并发 4，峰值必须在飞 ≥2。
// 反证：把循环改回串行（M0419），峰值恒为 1，本条必须红。
func TestReviewBatchRunsChunksInParallel(t *testing.T) {
	t.Setenv("REVIEW_BATCH_CONCURRENCY", "4")
	t.Setenv("REVIEW_BATCH_MAX", "2")
	t.Setenv("REVIEW_REASONING_ALLOWANCE", "1")
	t.Setenv("REVIEW_STREAM_FIRST", "0")
	// llmsource 快照是进程级单例：本包前面的测试可能已灌入真实基址，TTL 内不会重读。
	// 设 0 ⇒ 每次现查库内配置（下面已把库内 online_api_base 指回假上游）。
	t.Setenv("LLM_CONFIG_RELOAD_TTL_SEC", "0")
	t.Setenv("REVIEW_BATCH_STAGGER_MS", "0") // 本条只测"能不能并行"，错峰另有用例 // 关流式首拨：否则每次批会多一次回退调用，干扰并发读数
	// ★ 2026-12-13 工单150 §七 E3：按声明配额（复核档默认 50 RPM）派生的初始间隔是 1.2s，
	//   远大于本用例假上游的 150ms 响应 ⇒ 按域调速会把 4 个批**顺序**放行，峰值恒 1。
	//   那是调速腿的射程（由 adaptive 包 Seed/Wait 用例与 M0491 钉住），不是"并发结构退化成串行"。
	//   本条要证的仍是「批与批之间是真并发」，故关掉调速隔离变量；反证 M0419（循环改回串行）
	//   在本档下峰值同样恒 1，射程不变。
	t.Setenv("ADAPTIVE_RATE_LIMIT", "0")

	u := &reviewParStub{delay: 150 * time.Millisecond}
	e := reviewParEngine(t, u)
	ctx := tenant.WithTenant(context.Background(), 1)

	src := make([]string, 8)
	tr := make([]string, 8)
	for i := range src {
		src[i] = "Source paragraph with enough characters for batching purposes."
		tr[i] = "Old translation sentence for this item."
	}
	start := time.Now()
	out := e.ReviewTranslationBatch(ctx, src, tr, "en", config.StageAIInitial)
	elapsed := time.Since(start)

	if len(out) != len(tr) {
		t.Fatalf("回执长度应为 %d，实得 %d", len(tr), len(out))
	}
	for i, v := range out {
		if !strings.Contains(v, "New translation") {
			t.Fatalf("第 %d 段未被复核回执覆盖（%q）⇒ 并发分批漏批", i+1, v)
		}
	}
	if peak := u.peak.Load(); peak < 2 {
		t.Fatalf("复核批的峰值在飞调用只有 %d ⇒ 仍是串行（并发化没生效）；耗时 %s，调用次数 %d，out=%v", peak, elapsed, u.calls.Load(), out)
	}
}

// TestReviewBudgetCeilingTiersByChars 预算上限按待产出字符数分三档。
func TestReviewBudgetCeilingTiersByChars(t *testing.T) {
	cases := []struct {
		name  string
		chars int64
		want  int
	}{
		{"短批守 32768", 1500, reviewBudgetCeilingTier1},
		{"中批抬到 49152", 3750, reviewBudgetTier2},
		{"长批抬到 65536", 9000, reviewBudgetCeiling},
	}
	for _, c := range cases {
		if got := reviewBudgetCeilingFor(c.chars); got != c.want {
			t.Errorf("%s：reviewBudgetCeilingFor(%d)=%d，期望 %d", c.name, c.chars, got, c.want)
		}
		// 夹出来的实发预算不得超过该档上限，且长批必须**高于**旧上限（分档有实际收益）
		got := reviewBudgetClamp(c.chars)
		if got > c.want {
			t.Errorf("%s：reviewBudgetClamp(%d)=%d 超过档上限 %d", c.name, c.chars, got, c.want)
		}
	}
	// 现网形态：15 段 × 250 字 = 3750 字，旧上限 32768 会撞顶；分档后必须拿到 49152。
	if got := reviewBudgetClamp(3750); got <= reviewBudgetCeilingTier1 {
		t.Fatalf("15 段/批（3750 字）应拿到高于旧上限 %d 的预算，实得 %d（分档没生效）", reviewBudgetCeilingTier1, got)
	}
}

// TestReviewBatchStaggerKnob 错峰档位：0 合法（回滚）、默认 300、超限钳 2000、非法走默认。
func TestReviewBatchStaggerKnob(t *testing.T) {
	cases := []struct {
		env  string
		want time.Duration
	}{
		{"", 300 * time.Millisecond}, {"0", 0}, {"500", 500 * time.Millisecond},
		{"9999", 2000 * time.Millisecond}, {"abc", 300 * time.Millisecond},
	}
	for _, c := range cases {
		t.Setenv("REVIEW_BATCH_STAGGER_MS", c.env)
		if got := reviewBatchStagger(); got != c.want {
			t.Errorf("REVIEW_BATCH_STAGGER_MS=%q ⇒ %v，期望 %v", c.env, got, c.want)
		}
	}
}

// TestReviewDialRetriesOnceOnRateLimit 429 必须做**一次同尺寸**延迟重拨（不拆半），
// 成功后正常采纳；反证：把退避设 0（关闭）⇒ 首拨 429 直接放弃、回执保留原译文。
func TestReviewDialRetriesOnceOnRateLimit(t *testing.T) {
	t.Setenv("REVIEW_STREAM_FIRST", "0")
	t.Setenv("REVIEW_BATCH_STAGGER_MS", "0")
	t.Setenv("REVIEW_BATCH_CONCURRENCY", "1")
	t.Setenv("REVIEW_RATE_LIMIT_BACKOFF_MS", "10") // 测试用短退避
	t.Setenv("LLM_CONFIG_RELOAD_TTL_SEC", "0")
	t.Setenv("REVIEW_REASONING_ALLOWANCE", "1")

	u := &reviewParStub{delay: 0, failFirst429: 1}
	e := reviewParEngine(t, u)
	ctx := tenant.WithTenant(context.Background(), 1)
	src := []string{"Source paragraph with enough characters for batching purposes."}
	tr := []string{"Old translation sentence for this item."}
	out := e.ReviewTranslationBatch(ctx, src, tr, "en", config.StageAIInitial)
	if !strings.Contains(out[0], "New translation") {
		t.Fatalf("首拨 429 后应退避重拨并采纳，实得 %q（退避没生效）", out[0])
	}
	if n := u.calls.Load(); n < 2 {
		t.Fatalf("应至少两次调用（首拨 429 + 重拨），实得 %d", n)
	}

	// 反向：退避 0（关闭）⇒ 首拨 429 后放弃，保留原译文
	t.Setenv("REVIEW_RATE_LIMIT_BACKOFF_MS", "0")
	u2 := &reviewParStub{delay: 0, failFirst429: 1}
	e2 := reviewParEngine(t, u2)
	out2 := e2.ReviewTranslationBatch(ctx, src, tr, "en", config.StageAIInitial)
	if strings.Contains(out2[0], "New translation") {
		t.Fatalf("退避关闭时不应重拨，实得 %q", out2[0])
	}
}

// ============ 本文件职责中文说明 ============
// 救援梯（review_rescue.go）与「退避收敛成一处」（engine.go 三处固定睡眠 + reviewDial 重拨）
// 的机械锁 —— 工单150 §七 E1/E2/E3/E4。
//
// 为什么需要这一族：救援梯 + 三层重试最坏会打出「1020 次请求打同一把 Key」，
// 而它的坏形态全部**不报错**——
//
//	· 并发写死 4 ⇒ 运营按账号配额下调不了，只能等 429；
//	· 连续 429 不止损 ⇒ 剩余段继续一枪枪白烧，客户白等；
//	· 四套退避并存 ⇒ AIMD 已经等过一遍，固定睡眠又等一遍（多付一份延迟，读数上看不出来）；
//	· 收手原因不分档 ⇒ 运维把"上游在拒"读成"换个模型/抬预算"。
//
// 所以这里既有**行为腿**（真打假上游数发枪数/并发），也有**源码位置腿**
// （`!adaptiveRateLimitEnabled(e)` 必须包住那三处 `sleepCtx`，回滚档行为逐字恢复）。
// ========================================
package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"translator/internal/config"
)

// rescueProbe 假上游：只回 429，并记下「发了多少枪 / 同时在飞几枪 / 碰过哪些段」。
type rescueProbe struct {
	mu        sync.Mutex
	calls     int
	inFlight  int
	maxFlight int
	seen      map[string]int // 整段 user 文本 → 次数（同一段会被两枪：复核模型 + 回落初翻模型）
}

// handler 救援梯假上游：统计拨号数、峰值并发与不同请求数。
func (p *rescueProbe) handler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	key := ""
	for _, m := range body.Messages {
		if m.Role == "user" {
			key = m.Content
		}
	}
	p.mu.Lock()
	p.calls++
	p.inFlight++
	if p.inFlight > p.maxFlight {
		p.maxFlight = p.inFlight
	}
	p.seen[key]++
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.inFlight--
		p.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusTooManyRequests)
	fmt.Fprint(w, `{"error":{"message":"rate limit exceeded"}}`)
}

// snapshot 读出救援拨号统计快照，供熔断/并发断言使用。
func (p *rescueProbe) snapshot() (calls, maxFlight, distinct int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls, p.maxFlight, len(p.seen)
}

// rescueTestEngine 装配：内存 Store + 假上游（全部 429）+ 钉死 sqlite 方言。
func rescueTestEngine(t *testing.T, p *rescueProbe) *Engine {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(p.handler))
	t.Cleanup(srv.Close)

	old := config.C
	cfg := config.Default()
	cfg.DatabaseDriver = "sqlite"
	cfg.OnlineAPIBase = srv.URL + "/v1"
	cfg.OnlineAPIKey = "test-key"
	cfg.OnlineModel = "test-model"
	config.C = cfg
	t.Cleanup(func() { config.C = old })

	e := NewEngine(cfg, nil, nil, nil)
	e.St = newTestStore(t)
	return e
}

// TestRescueConcurrencyAnd429Stop 行为腿（E1+E2）：
//
//	① 并发档从 env 派生后**真的生效**（同时在飞不超过配置值）；
//	② 连续 429 达到阈值后**不再发枪**（碰过的段数远小于段总数，且不超过 阈值+并发）；
//	③ 收手原因出 `rate_limited`（不是 `empty`——混档会把运维支去改提示词）。
func TestRescueConcurrencyAnd429Stop(t *testing.T) {
	// 固定档位：串行（1）+ 阈值 3 + 不影响行为的关档项。
	t.Setenv("ADAPTIVE_RATE_LIMIT", "1") // 开 AIMD（E3 的互斥腿据此跳过固定睡眠）
	t.Setenv("ADAPTIVE_REVIEW_RPM", "0") // 不让 50 RPM 的保守间隔把用例拖成分钟级
	t.Setenv("ADAPTIVE_RESCUE_CONCURRENCY", "1")
	t.Setenv("ADAPTIVE_RESCUE_MAX_429", "3")
	t.Setenv("REVIEW_STREAM_FIRST", "0") // 只走非流式：一枪就是一次 HTTP
	t.Setenv("REVIEW_RATE_LIMIT_BACKOFF_MS", "0")

	p := &rescueProbe{seen: map[string]int{}}
	e := rescueTestEngine(t, p)

	problems := make([]ProblemSegment, 0, 40)
	for i := 0; i < 40; i++ {
		problems = append(problems, ProblemSegment{
			Source:    fmt.Sprintf("第%d段源文需要重译", i),
			Diagnosis: "数字缺失/句式不自然",
		})
	}
	out := e.RescueProblemSegmentsDetailed(context.Background(), problems, "en")

	calls, maxFlight, distinct := p.snapshot()
	if maxFlight > 1 {
		t.Fatalf("并发档配 1 但实测同时在飞 %d 枪 ⇒ ADAPTIVE_RESCUE_CONCURRENCY 没生效（旧形态写死 4）", maxFlight)
	}
	if distinct > 3+1 {
		t.Fatalf("连续 429 达阈值后仍在发枪：碰过 %d 段（阈值 3 + 并发 1），共 %d 枪 ⇒ 止损没接上", distinct, calls)
	}
	if distinct >= len(problems) {
		t.Fatalf("40 段全部打完了（%d 段）⇒ 连续限流止损完全没生效", distinct)
	}
	if out.Exhausted != reviewRateLimited {
		t.Fatalf("收手原因应为 rate_limited，实得 %q（与 empty 混档会把运维支去改提示词）", out.Exhausted)
	}
	if out.Failures[reviewRateLimited] < 3 {
		t.Fatalf("限流失败计数应 ≥3，实得 %d（%v）⇒ 失败原因没从 reviewDial 回传到救援梯", out.Failures[reviewRateLimited], out.Failures)
	}
}

// TestRescueExhaustedWordingIsCustomerSafe E4 行为腿：客户侧只出**事实**，
// 不出原因档、不出承诺、不出"请重试"。
func TestRescueExhaustedWordingIsCustomerSafe(t *testing.T) {
	// 没有收手 ⇒ 空串（"没发生"与"发生了但没话说"必须不同形）。
	if got := (RescueOutcome{}).GateWarning("英语"); got != "" {
		t.Fatalf("未收手时不该出告警，实得 %q", got)
	}
	// 收手但一段都没救回 ⇒ 一句事实话术。
	out := RescueOutcome{Exhausted: reviewRateLimited, Unresolved: 7}
	got := out.GateWarning("英语")
	for _, want := range []string{"英语", "7", "段未能重译", "已按原文保留"} {
		if !strings.Contains(got, want) {
			t.Fatalf("客户侧话术缺 %q，实得 %q", want, got)
		}
	}
	for _, banned := range []string{"rate_limited", "限流", "429", "超时", "鉴权", "重试", "请联系"} {
		if strings.Contains(got, banned) {
			t.Fatalf("客户侧话术出现内部原因/承诺 %q，实得 %q", banned, got)
		}
	}
}

// TestRescueSourceShapeLocks 源码位置腿（E1+E3）：
//   - 并发槽**不许**再写死 4（必须走 adaptiveRescueConcurrency）；
//   - 三处固定睡眠必须被 `!adaptiveRateLimitEnabled(e)` 包住（回滚档逐字恢复旧行为）；
//   - reviewDial 的退避重拨必须走 `reviewRateLimitBackoffFor(e)`。
func TestRescueSourceShapeLocks(t *testing.T) {
	rescue := readEngineTestFile(t, "review_rescue.go")
	if strings.Contains(rescue, "make(chan struct{}, 4)") {
		t.Fatal("review_rescue.go 仍写死并发 4 ⇒ ADAPTIVE_RESCUE_CONCURRENCY 形同虚设（E1）")
	}
	if !strings.Contains(rescue, "make(chan struct{}, adaptiveRescueConcurrency())") {
		t.Fatal("review_rescue.go 的并发槽没走 adaptiveRescueConcurrency()（E1）")
	}
	// 并发槽只许建一次：每次调用各建一个 channel 会让每枪都拿到空槽＝完全不限流。
	if n := strings.Count(rescue, "make(chan struct{}"); n != 1 {
		t.Fatalf("并发槽应只建 1 个（实得 %d 处）⇒ 每枪新建 channel 等于不限流", n)
	}

	eng := readEngineTestFile(t, "engine.go")
	for _, want := range []string{
		"isRateLimited(err) && !adaptiveRateLimitEnabled(e) && !sleepCtx(ctx, 2*time.Second)",
		"isRateLimited(err) && !adaptiveRateLimitEnabled(e) && !sleepCtx(ctx, 5*time.Second)",
	} {
		if !strings.Contains(eng, want) {
			t.Fatalf("engine.go 缺「AIMD 开档跳过固定睡眠」的形态：%s（E3）", want)
		}
	}
	if n := strings.Count(eng, "!adaptiveRateLimitEnabled(e) && !sleepCtx(ctx, 2*time.Second)"); n != 2 {
		t.Fatalf("2s 固定睡眠应有 2 处（降级链 + 单 fallback），实得 %d 处（E3）", n)
	}

	rr := readEngineTestFile(t, "review_reason.go")
	if !strings.Contains(rr, "reviewRateLimitBackoffFor(e)") {
		t.Fatal("reviewDial 的限流重拨没用 reviewRateLimitBackoffFor(e) ⇒ AIMD 开档时会白等两遍（E3）")
	}
}

// readEngineTestFile 读本包源码（用例在包目录下跑，相对路径即可）。
func readEngineTestFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("读 %s 失败：%v", name, err)
	}
	return string(b)
}

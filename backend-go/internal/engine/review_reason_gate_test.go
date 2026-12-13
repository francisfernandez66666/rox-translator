// ============ review_reason_gate_test.go · 职责说明 ============
// ★ 2026-12-04 D3／D6「复核腿失败原因码 + 零产出熔断 + 档位三级」的机械锁。
//
// 缺陷本体（现网工单 T20261202163403KCP）：复核腿整轮失效，日志里只有一句
// 「复核模型改写腿不可用」（err 打成 `<nil>`）与一堆「返回空产物」——**分不清**
// "模型太慢"、"预算被思考吃光"、"上游 429"、"上层把这一单取消了"这四种成因，
// 于是每一种的修法都无从下手。本文件把这条链收成对外契约：
//
//	① 十档原因码逐字钉住（改字即红，同 AGENTS §13 的分档契约口径）；
//	② 判定顺序：**先判预算耗尽，再判普通空/截断**（顺序反了会把"抬预算能救"写成"放弃"）；
//	③ 加宽重拨只做一次（×2、上限 16384），且重拨成功时原因码必须回到空串；
//	④ 熔断只记"真拨过的失败"，冷却窗口内三条腿都不拨，REVIEW_BACKOFF_OFF=1 可应急放开；
//	⑤ 档位三级（env ＞ 库内键 ＞ 默认）与 0 档语义（不收 0，关熔断只走 OFF 开关）；
//	⑥ 源码里**不存在** review_skipped_budget 这一档（"跳过润色"不是本批的处方）。
//
// 全程 httptest 假上游（零真实 LLM 调用）、内存 Store、自钉 sqlite 方言（AGENTS §一·4）。
// ========================================
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"translator/internal/config"
	"translator/internal/llm"
)

// rrCall 记一次假上游收到的读数。
type rrCall struct {
	maxTokens int
}

// rrUpstream 假上游：可按调用序号回不同状态码/正文/finish/用量。
// url 记服务地址，供"把复核阶段模型指到这台假上游"用（健康面判据要能看到显式配置）。
type rrUpstream struct {
	mu    sync.Mutex
	calls []rrCall
	url   string
	reply func(idx int) (status int, content, finish string, completion int)
}

// rrResp 组装 OpenAI 兼容回执（含 usage.completion_tokens——D3 的预算判据靠它）。
func rrResp(content, finish string, completion int) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"message":       map[string]any{"role": "assistant", "content": content},
			"finish_reason": finish,
		}},
		"usage": map[string]any{"completion_tokens": completion},
	})
	return string(b)
}

// rrEngine 造一台假上游引擎；返回的 up 可读每次请求的 max_tokens。
func rrEngine(t *testing.T, reply func(idx int) (status int, content, finish string, completion int)) (*Engine, *rrUpstream) {
	t.Helper()
	up := &rrUpstream{reply: reply}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MaxTokens int `json:"max_tokens"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		up.mu.Lock()
		idx := len(up.calls)
		up.calls = append(up.calls, rrCall{maxTokens: body.MaxTokens})
		up.mu.Unlock()
		status, content, finish, completion := up.reply(idx)
		if status != 0 && status != 200 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":{"message":"upstream refused"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, rrResp(content, finish, completion))
	}))
	t.Cleanup(srv.Close)

	old := config.C
	cfg := config.Default()
	cfg.DatabaseDriver = "sqlite" // 自钉方言：防 UAT 矩阵的 PG env 泄漏（AGENTS §一·4）
	cfg.OnlineAPIBase = srv.URL + "/v1"
	cfg.OnlineAPIKey = "test-key"
	// ★ 夹具：config.Default() 在没配 env 时生成**随机占位 Key** 并把来源标记钉成 true。
	//   本夹具的 Key 是我们自己给的可用值，必须把占位标记清掉——否则客户端按"占位 Key"
	//   走本地短路（不真发请求），假上游一次都拨不到（同 image_retry_19_test.go）。
	cfg.OnlineAPIKeyIsPlaceholder = false
	cfg.OnlineModel = "test-model"
	config.C = cfg
	t.Cleanup(func() { config.C = old })

	e := NewEngine(cfg, nil, nil, nil)
	e.breaker = NewBreaker(3, time.Minute)
	// 健康面（ReviewHealth）要先判"有没有显式配复核阶段模型"，所以这里挂一个内存库
	// 并把 review 阶段指到这台假上游——否则一律落 degraded/unknown，
	// "冷却中必须报 backoff"这条判据就永远测不到。
	e.St = newTestStore(t)
	setStageModels(t, e.St, config.StageModels{
		config.StageReview: {Provider: "review", APIBase: srv.URL + "/v1", APIKey: "k", Model: "review/M"},
	})
	up.url = srv.URL
	// ⚠️ 顺序陷阱（本批真踩）：newTestStore 内部会 `config.C = config.Default()`（它自己的
	//   cleanup 恢复成进来那一刻的 config.C），而 config.Default() 读的是**真 env** ⇒
	//   上一行刚设好的假上游 base/key 会被整个换回现网配置。所以这里在 newTestStore 之后
	//   再把 config.C 钉回本夹具（否则用例会打到真上游，收到 401 而不是假回执）。
	config.C = cfg
	return e, up
}

// (u *rrUpstream) snapshot 取当前调用读数。
func (u *rrUpstream) snapshot() []rrCall {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]rrCall, len(u.calls))
	copy(out, u.calls)
	return out
}

// TestReviewReasonCodesVerbatim ① 十档原因码逐字钉住（对外排障契约，改字即红）。
func TestReviewReasonCodesVerbatim(t *testing.T) {
	got := []string{
		reviewOff, reviewNoStage, reviewTimeout, reviewRateLimited, reviewAuth,
		reviewBudgetDead, reviewTruncated, reviewEmpty, reviewUpstream, reviewCancelled,
	}
	want := []string{
		"off", "no_stage_model", "timeout", "rate_limited", "auth",
		"budget_exhausted", "truncated", "empty", "upstream", "cancelled",
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("原因码契约漂了：\n实得 %v\n期望 %v", got, want)
	}
}

// TestReviewFailureReasonOrder ② 判定顺序与各档行为。
func TestReviewFailureReasonOrder(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name       string
		err        error
		content    string
		finish     string
		budget     int
		completion int64
		want       string
	}{
		// 空 + length + 用量顶到预算 95% ⇒ 预算被思考吃光（可救），**不是** truncated。
		{"预算吃光", nil, "  ", "length", 1000, 990, reviewBudgetDead},
		// 空 + length 但用量远没到预算 ⇒ 上游提前收尾（不可救），必须落到 truncated。
		{"空且提前收尾", nil, "", "length", 1000, 10, reviewTruncated},
		{"空且正常收尾", nil, "", "stop", 1000, 0, reviewEmpty},
		{"有正文但被截断", nil, "半截译文", "length", 1000, 1000, reviewTruncated},
		{"正常", nil, "完整译文", "stop", 1000, 50, ""},
		{"429", &llm.StatusError{Code: 429, Body: "rate"}, "x", "", 1000, 0, reviewRateLimited},
		{"401", &llm.StatusError{Code: 401, Body: "auth"}, "x", "", 1000, 0, reviewAuth},
		{"上层取消", context.Canceled, "", "", 1000, 0, reviewCancelled},
		{"超时", context.DeadlineExceeded, "", "", 1000, 0, reviewTimeout},
		{"其它上游错误", errors.New("connection reset by peer"), "", "", 1000, 0, reviewUpstream},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := reviewFailureReason(ctx, c.err, c.content, c.finish, c.budget, c.completion); got != c.want {
				t.Fatalf("原因码 = %q, want %q", got, c.want)
			}
		})
	}
	// 上层取消必须压过 deadline：ctx 已取消时即使是 DeadlineExceeded 也记 cancelled
	// （动作不同：一个是"别等这单了"，一个是"抬超时"）。
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if got := reviewFailureReason(cctx, context.DeadlineExceeded, "", "", 1000, 0); got != reviewCancelled {
		t.Fatalf("ctx 已取消时应记 cancelled，实得 %q", got)
	}
}

// TestReviewDialRedialsBudgetOnce ③ 预算被思考吃光 ⇒ 加宽 ×2 重拨一次；重拨成功则原因码回空。
func TestReviewDialRedialsBudgetOnce(t *testing.T) {
	e, up := rrEngine(t, func(idx int) (int, string, string, int) {
		if idx == 0 {
			return 200, "", "length", 1000 // 第一次：预算吃光
		}
		return 200, "完整审校稿", "stop", 40
	})
	msgs := []map[string]string{{"role": "user", "content": "审校"}}
	content, _, err, budget, reason := e.reviewDial(context.Background(), up.url+"/v1", "k", "review/M", msgs, 1000)
	if reason != "" || content != "完整审校稿" {
		t.Fatalf("加宽后应拿到可用产物：reason=%q content=%q err=%v", reason, content, err)
	}
	if budget != 2000 {
		t.Fatalf("重拨预算应为 2×1000=2000，实得 %d", budget)
	}
	calls := up.snapshot()
	if len(calls) != 2 {
		t.Fatalf("应恰好两次调用（首拨 + 一次加宽），实得 %d", len(calls))
	}
	if calls[1].maxTokens != 2000 {
		t.Fatalf("第二次请求的 max_tokens 应为 2000，实得 %d", calls[1].maxTokens)
	}
	// 加宽先按 2×；只有越过 reviewBudgetCeiling×2 才钳到新上限（2026-12-06）。
	if got := reviewRedialBudget(20000); got != 40000 {
		t.Fatalf("2× 档应为 40000，实得 %d", got)
	}
	// ★ 2026-12-07 预算分档后顶层上限抬到 65536：50000 的 2× 已不再撞顶（100000 < 131072），
	//   所以"撞顶"要用顶档本身来验，而不是拿 50000 当替身。
	if got, want := reviewRedialBudget(reviewBudgetCeiling), reviewBudgetCeiling*2; got != want {
		t.Fatalf("加宽上限应为主预算 2 倍（%d），实得 %d", want, got)
	}
	if got := reviewRedialBudget(50000); got != 100000 {
		t.Fatalf("50000 的 2× 应为 100000（新上限下不再钳顶），实得 %d", got)
	}
}

// TestReviewDialStopsAfterOneRedial ③ 加宽一次仍空 ⇒ 收手并如实记档（不无限重拨）。
func TestReviewDialStopsAfterOneRedial(t *testing.T) {
	e, up := rrEngine(t, func(idx int) (int, string, string, int) {
		b := 1000
		if idx > 0 {
			b = 2000
		}
		return 200, "", "length", b
	})
	msgs := []map[string]string{{"role": "user", "content": "审校"}}
	_, _, _, budget, reason := e.reviewDial(context.Background(), up.url+"/v1", "k", "review/M", msgs, 1000)
	if reason != reviewBudgetDead {
		t.Fatalf("加宽后仍空应保持 budget_exhausted，实得 %q", reason)
	}
	if budget != 2000 {
		t.Fatalf("最终预算应为 2000，实得 %d", budget)
	}
	if n := len(up.snapshot()); n != 2 {
		t.Fatalf("只许加宽一次（共 2 次调用），实得 %d", n)
	}
}

// TestReviewCoolingSkipsDial ④ 熔断后三条腿都不拨；REVIEW_BACKOFF_OFF=1 可应急放开。
func TestReviewCoolingSkipsDial(t *testing.T) {
	t.Setenv("REVIEW_FAIL_STREAK", "1")
	t.Setenv("REVIEW_BACKOFF_SEC", "3600")
	e, up := rrEngine(t, func(idx int) (int, string, string, int) {
		return 200, "审校稿", "stop", 10
	})
	ctx := context.Background()
	e.reviewNoteOutcome(ctx, false, reviewEmpty) // 连续 1 次零产出 ⇒ 熔断
	if !e.reviewCooling() {
		t.Fatal("REVIEW_FAIL_STREAK=1 时一次失败后应处于冷却窗口")
	}
	if got := e.ReviewHealth(ctx); got != "degraded" && got != "backoff" {
		// 没配阶段模型时 health 报 degraded（先判配置面），配了则报 backoff；
		// 这里只要求它**不许**在冷却时报 ok。
		t.Fatalf("冷却中 health 不许报 ok，实得 %q", got)
	}
	if got := e.ReviewTranslation(ctx, "原文", "译文", "ja", config.StageReview); got != "" {
		t.Fatalf("冷却窗口内应跳过审校返回空串，实得 %q", got)
	}
	if n := len(up.snapshot()); n != 0 {
		t.Fatalf("冷却窗口内一次都不许拨上游，实得 %d 次", n)
	}
	// 应急放开：REVIEW_BACKOFF_OFF=1 ⇒ 立刻恢复拨号。
	t.Setenv("REVIEW_BACKOFF_OFF", "1")
	if e.reviewCooling() {
		t.Fatal("REVIEW_BACKOFF_OFF=1 时应放开熔断")
	}
	_ = e.ReviewTranslation(ctx, "原文", "译文", "ja", config.StageReview)
	if n := len(up.snapshot()); n == 0 {
		t.Fatal("放开熔断后必须真的拨一次上游")
	}
}

// TestReviewTierOrder ⑤ 档位三级：env ＞ 库内键 ＞ 默认；0/脏值不冒充档位。
func TestReviewTierOrder(t *testing.T) {
	e := &Engine{St: newTestStore(t)}
	// 默认档。
	if got := e.reviewFailStreak(); got != 3 {
		t.Fatalf("review_fail_streak 默认应为 3，实得 %d", got)
	}
	if got := e.reviewBackoff(); got != 300*time.Second {
		t.Fatalf("review_backoff_sec 默认应为 300s，实得 %v", got)
	}
	if got := e.reviewBatchMax(); got != 15 {
		t.Fatalf("review_batch_max 默认应为 15，实得 %d", got)
	}
	// 库内键生效。
	if err := e.St.SetConfig("review_fail_streak", "5"); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}
	if err := e.St.SetConfig("review_backoff_sec", "60"); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}
	if err := e.St.SetConfig("review_batch_max", "8"); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}
	if got := e.reviewFailStreak(); got != 5 {
		t.Fatalf("库内 review_fail_streak=5 应生效，实得 %d", got)
	}
	if got := e.reviewBackoff(); got != 60*time.Second {
		t.Fatalf("库内 review_backoff_sec=60 应生效，实得 %v", got)
	}
	if got := e.reviewBatchMax(); got != 8 {
		t.Fatalf("库内 review_batch_max=8 应生效，实得 %d", got)
	}
	// env 压过库内键。
	t.Setenv("REVIEW_FAIL_STREAK", "7")
	t.Setenv("REVIEW_BACKOFF_SEC", "120")
	t.Setenv("REVIEW_BATCH_MAX", "20")
	if got := e.reviewFailStreak(); got != 7 {
		t.Fatalf("env 应压过库内键，实得 %d", got)
	}
	if got := e.reviewBackoff(); got != 120*time.Second {
		t.Fatalf("env 应压过库内键，实得 %v", got)
	}
	if got := e.reviewBatchMax(); got != 20 {
		t.Fatalf("env 应压过库内键，实得 %d", got)
	}
	// 越界钳位：不许把 0 读成一个"真档位"（0 会被 ConfigInt 读成"没表态"）。
	t.Setenv("REVIEW_FAIL_STREAK", "0")
	t.Setenv("REVIEW_BACKOFF_SEC", "0")
	t.Setenv("REVIEW_BATCH_MAX", "0")
	if got := e.reviewFailStreak(); got != 1 {
		t.Fatalf("越界 0 应钳到下界 1，实得 %d", got)
	}
	if got := e.reviewBackoff(); got != 1*time.Second {
		t.Fatalf("越界 0 应钳到下界 1s，实得 %v", got)
	}
	if got := e.reviewBatchMax(); got != 5 {
		t.Fatalf("越界 0 应钳到下界 5，实得 %d", got)
	}
	// 库内脏值（0）不许冒充档位：ConfigInt 把 0 读成"没表态"⇒ 回落默认。
	// ⚠️ 必须先清掉上面那三枚 env——env 档优先于库档，留着 "0" 时读到的是
	// clampInt(0)=下界，而不是"库内 0 回落默认"（本批首跑就红在这一条）。
	t.Setenv("REVIEW_FAIL_STREAK", "")
	t.Setenv("REVIEW_BACKOFF_SEC", "")
	t.Setenv("REVIEW_BATCH_MAX", "")
	if err := e.St.SetConfig("review_fail_streak", "0"); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}
	if got := e.reviewFailStreak(); got != 3 {
		t.Fatalf("库内 0 应回落默认 3，实得 %d", got)
	}
}

// TestReviewBatchMaxChunking D5：批量腿按上限拆批，拆出来的每批都 ≤ 上限。
func TestReviewBatchMaxChunking(t *testing.T) {
	t.Setenv("REVIEW_BATCH_MAX", "5")
	e, up := rrEngine(t, func(idx int) (int, string, string, int) {
		return 200, "", "length", 1 // 让每批都以"不可用"收手，只看它切了几批
	})
	src := make([]string, 12)
	tr := make([]string, 12)
	for i := range src {
		src[i] = "源"
		tr[i] = "译"
	}
	out := e.ReviewTranslationBatch(context.Background(), src, tr, "ja", config.StageReview)
	if len(out) != 12 {
		t.Fatalf("拆批不许改变返回长度，实得 %d", len(out))
	}
	// 12 段 / 每批 5 ⇒ 3 批。每批"预算吃光"会各自加宽一次 ⇒ 最多 6 次调用；
	// 这里只判**至少** 3 批真的发出去了（每批首拨各一次）。
	if n := len(up.snapshot()); n < 3 {
		t.Fatalf("12 段按每批 5 应至少切出 3 批，实得 %d 次调用", n)
	}
}

// TestReviewSkippedBudgetCodeDoesNotExist ⑥ 源码里不存在 review_skipped_budget 这一档。
//
// 「润色超出预算就跳过」不是本批的处方（用户裁决 3：硬等）。留下这个原因码，
// 下一个人就会顺着它把"跳过"写回来，而屏幕上不会有任何红。
func TestReviewSkippedBudgetCodeDoesNotExist(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读 %s: %v", f, err)
		}
		if strings.Contains(string(b), "review_skipped_budget") {
			t.Fatalf("%s 里出现了 review_skipped_budget —— 跳过润色不是本批的处方", f)
		}
		n++
	}
	if n < 20 {
		t.Fatalf("扫描面只有 %d 个非测试文件，判据疑似失明", n)
	}
}

// TestReviewLegsCarryGlossaryRAG 工单 T202612060807257R3 的根因锁（2026-12-06）：
// 定稿术语此前只在初翻腿注入，复核腿没有 ⇒ 初翻正确的 `לידים` 被审校改回 `לידה`，
// TERM-01 P0 整单驳回。这里钉住「同一份 TermsFor 字典也进两条复核腿」。
func TestReviewLegsCarryGlossaryRAG(t *testing.T) {
	block := reviewTermsBlock(nil, []string{"曝光→线索→沟通→到店→成交"}, "he")
	if !strings.Contains(block, "线索→לידים") {
		t.Fatalf("复核 RAG 缺定稿译法：%q", block)
	}
	// ★ 工单150 §八：12 个目标语全部补齐定稿术语，en 也走同一条注入链（数据即开关）。
	// 旧口径「非 he 不注入」已被本批作废——那正是「he 之外一条约束都没有」的缺口。
	if other := reviewTermsBlock(nil, []string{"线索"}, "en"); !strings.Contains(other, "线索→Lead") {
		t.Errorf("en 应注入该语种的定稿术语（线索→Lead），实得 %q", other)
	}
	// 真正未投放术语数据的语种仍须 no-op（不回退 he、不借用 en）。
	if none := reviewTermsBlock(nil, []string{"线索"}, "xx-unknown"); none != "" {
		t.Errorf("无术语数据的语种必须 no-op，实得 %q", none)
	}
	raw, err := os.ReadFile("engine.go")
	if err != nil {
		t.Fatalf("读 engine.go 失败：%v", err)
	}
	src := stripGoCommentsForGate(string(raw))
	if n := strings.Count(src, "reviewTermsBlock("); n != 3 {
		t.Fatalf("单段腿+批量腿+定义应恰好 3 处，实得 %d ⇒ 有一条腿漏了 RAG", n)
	}
}

// TestReviewBatchSplitsAfterOutputFailure 2026-12-06：整批复核吐不出正文时拆半重跑。
// 8 段一批发 1 次 → 拆 4+4 发 2 次 → 再拆 2+2+2+2 发 4 次，共 7 次；
// 限流/鉴权/取消不在 reviewReasonAllowsSplit 里，拆半判据不能变成无条件重试。
func TestReviewBatchSplitsAfterOutputFailure(t *testing.T) {
	t.Setenv("REVIEW_BATCH_MAX", "20")
	e, up := rrEngine(t, func(idx int) (int, string, string, int) {
		return 200, "", "length", 1 // 空 + length 但用量没顶预算 ⇒ truncated（可拆族）
	})
	src := make([]string, 8)
	tr := make([]string, 8)
	for i := range src {
		src[i] = "源文"
		tr[i] = "译文"
	}
	out := e.ReviewTranslationBatch(context.Background(), src, tr, "ja", config.StageReview)
	if len(out) != 8 {
		t.Fatalf("拆半不许改变返回长度，实得 %d", len(out))
	}
	if n := len(up.snapshot()); n < 7 {
		t.Fatalf("8 段整批失败应拆成 1+2+4 共 7 次调用，实得 %d ⇒ 拆半没接上", n)
	}
	if reviewReasonAllowsSplit(reviewRateLimited) || reviewReasonAllowsSplit(reviewCancelled) {
		t.Error("限流/取消不许拆半重跑（那是白拨，不是预算问题）")
	}
}

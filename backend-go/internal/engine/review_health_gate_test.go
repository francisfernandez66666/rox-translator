// ============ review_health_gate_test.go · 职责说明 ============
// ★ 2026-12-04 D6 锁：复核腿健康面五档词 + 零产出熔断的「只记真拨过的失败」+ 下界 1 可自恢复。
//
// 为什么健康面要单独一条锁：`/api/health` 是匿名可达的公开面，它出的词会被运营直接当成
// 「这条腿现在能不能干活」。词错了不会让任何请求失败，只会让**人的动作**错：
//
//	· 报 `ok` 而实际没配模型 ⇒ 运营永远不去配第 ② 张卡（现网工单 39 次「复核腿不可用」的现场）；
//	· 报 `degraded` 而其实是冷却中 ⇒ 运维去改配置，而真凶在"等 300 秒"；
//	· 报 `backoff` 而其实是运营主动关的 ⇒ 有人半夜去查一个正常态。
//
// 所以本锁把五档逐字钉住，并钉死判定**顺序**（off 必须先于 degraded）。
//
// 熔断那两条同样是"读数要分得开"：
//
//	① 只有**真拨过阶段模型**的失败才计数——没配模型（degraded）与运营关闭（off）都不是复核腿的成败；
//	   `cancelled` 是上层放弃这一单，也不是模型答不出，一次批量撤单不该把全站复核腿押进冷却。
//	② 冷却下界 1s 是为了让"到期自己再试"这条判据能被真跑到——只有进没有出的熔断是第二起事故。
//
// 全程 httptest 假上游、内存 Store、自钉 sqlite 方言（AGENTS §一·4）。
// ==================================================
package engine

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"translator/internal/config"
)

// rhSetPolicy 把 ops_policy 原文写进夹具库（健康面第一档判据靠它）。
func rhSetPolicy(t *testing.T, e *Engine, raw string) {
	t.Helper()
	if err := e.St.SetConfig("ops_policy", raw); err != nil {
		t.Fatalf("写 ops_policy 失败: %v", err)
	}
}

// TestReviewHealthFiveWords 五档词逐档判一次（每一档都配一个**只有它成立**的夹具）。
func TestReviewHealthFiveWords(t *testing.T) {
	ctx := context.Background()

	// unknown：引擎未装配（启动早期）——不许读成"没配"（degraded 的动作是去配，方向不同）。
	if got := (*Engine)(nil).ReviewHealth(ctx); got != "unknown" {
		t.Fatalf("nil 引擎应报 unknown，实得 %q", got)
	}
	e0 := &Engine{}
	if got := e0.ReviewHealth(ctx); got != "unknown" {
		t.Fatalf("存储未就绪应报 unknown，实得 %q", got)
	}

	// off：运营主动关。★ 必须在**没配阶段模型**的夹具上判，否则"先判 off 还是先判 degraded"测不到。
	eOff, _ := rrEngine(t, func(int) (int, string, string, int) { return 200, "x", "stop", 1 })
	setStageModels(t, eOff.St, config.StageModels{})
	rhSetPolicy(t, eOff, `{"quality":{"instant_review_enabled":false}}`)
	if got := eOff.ReviewHealth(ctx); got != "off" {
		t.Fatalf("运营关闭 + 没配模型必须报 off（不是 degraded），实得 %q", got)
	}

	// degraded：没配复核阶段模型（动作＝去配第 ② 张卡）。
	eDeg, _ := rrEngine(t, func(int) (int, string, string, int) { return 200, "x", "stop", 1 })
	setStageModels(t, eDeg.St, config.StageModels{})
	rhSetPolicy(t, eDeg, `{"quality":{"instant_review_enabled":true}}`)
	if got := eDeg.ReviewHealth(ctx); got != "degraded" {
		t.Fatalf("没配复核阶段模型应报 degraded，实得 %q", got)
	}

	// backoff：配了模型但连续零产出、正在冷却（动作＝等）。
	eCool, _ := rrEngine(t, func(int) (int, string, string, int) { return 200, "x", "stop", 1 })
	t.Setenv("REVIEW_FAIL_STREAK", "1")
	t.Setenv("REVIEW_BACKOFF_SEC", "3600")
	rhSetPolicy(t, eCool, `{"quality":{"instant_review_enabled":true}}`)
	eCool.reviewNoteOutcome(ctx, false, reviewEmpty)
	if got := eCool.ReviewHealth(ctx); got != "backoff" {
		t.Fatalf("冷却中应报 backoff，实得 %q", got)
	}

	// ok：配了模型、不在冷却。
	eOK, _ := rrEngine(t, func(int) (int, string, string, int) { return 200, "x", "stop", 1 })
	rhSetPolicy(t, eOK, `{"quality":{"instant_review_enabled":true}}`)
	if got := eOK.ReviewHealth(ctx); got != "ok" {
		t.Fatalf("配了模型且不在冷却应报 ok，实得 %q", got)
	}
}

// TestReviewBreakerIgnoresNonDials 熔断只记真拨过的失败：没配模型 / 上层取消都不计。
func TestReviewBreakerIgnoresNonDials(t *testing.T) {
	t.Setenv("REVIEW_FAIL_STREAK", "1")
	t.Setenv("REVIEW_BACKOFF_SEC", "3600")
	ctx := context.Background()

	// cancelled：直接记账入口必须放行（不是"模型答不出"）。
	e, _ := rrEngine(t, func(int) (int, string, string, int) { return 200, "x", "stop", 1 })
	e.reviewNoteOutcome(ctx, false, reviewCancelled)
	if e.reviewCooling() {
		t.Fatal("cancelled 不许计入熔断——一次批量撤单会把全站复核腿押进冷却")
	}
	// 正向对照：同样的失败理由换成 empty 必须真计（否则这条锁是空转）。
	e.reviewNoteOutcome(ctx, false, reviewEmpty)
	if !e.reviewCooling() {
		t.Fatal("真拨过的空产物必须计入熔断（否则熔断形同虚设）")
	}

	// 没配阶段模型：这条腿压根没拨阶段模型（dialedStage=false），不许记账。
	e2, _ := rrEngine(t, func(int) (int, string, string, int) { return 500, "", "stop", 0 })
	setStageModels(t, e2.St, config.StageModels{})
	rhSetPolicy(t, e2, `{"quality":{"instant_review_enabled":true}}`)
	if got := e2.ReviewTranslation(ctx, "原文", "译文", "ja", config.StageReview); got != "" {
		t.Fatalf("上游 500 时应保留初翻返回空串，实得 %q", got)
	}
	if e2.reviewCooling() {
		t.Fatal("没配阶段模型时失败不许计入熔断（degraded 的动作是去配，不是等）")
	}
}

// TestReviewBreakerSelfRecovers 冷却下界 1s ⇒ 到期必须自己恢复（只有进没有出的熔断是第二起事故）。
func TestReviewBreakerSelfRecovers(t *testing.T) {
	t.Setenv("REVIEW_FAIL_STREAK", "1")
	t.Setenv("REVIEW_BACKOFF_SEC", "1")
	ctx := context.Background()
	e, _ := rrEngine(t, func(int) (int, string, string, int) { return 200, "x", "stop", 1 })
	e.reviewNoteOutcome(ctx, false, reviewEmpty)
	if !e.reviewCooling() {
		t.Fatal("一次失败后应进入冷却")
	}
	time.Sleep(1100 * time.Millisecond)
	if e.reviewCooling() {
		t.Fatal("冷却 1s 到期后必须自己恢复（IsOpen 在到期时应当清状态）")
	}
	if got := e.ReviewHealth(ctx); got != "ok" {
		t.Fatalf("恢复后健康面应回到 ok，实得 %q", got)
	}
}

// TestReviewHealthWiredInHealthEndpoint 接线层：/api/health 必须出 "review" 键，
// 且启动早期（Engine 未装配）默认 "unknown"——不许默认 "ok"（那会把"没判"写成"能干活"）。
func TestReviewHealthWiredInHealthEndpoint(t *testing.T) {
	b, err := os.ReadFile("../api/server.go")
	if err != nil {
		t.Fatalf("读 server.go: %v", err)
	}
	src := dropGoComments(string(b))
	if !strings.Contains(src, `reviewWord := "unknown"`) {
		t.Error(`健康面 review 的缺省档必须是 "unknown"（不是 off/ok）`)
	}
	if !strings.Contains(src, "s.Engine.ReviewHealth(r.Context())") {
		t.Error("健康面必须由引擎的 ReviewHealth 出词（唯一事实源），不许 handler 自己拼")
	}
	if !strings.Contains(src, `"review":`) && !strings.Contains(src, `"review": `) {
		t.Error(`健康面响应体缺 "review" 键`)
	}
}

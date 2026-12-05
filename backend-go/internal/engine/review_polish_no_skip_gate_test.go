// ============ review_polish_no_skip_gate_test.go · 职责说明 ============
// ★ 2026-12-04 D5 锁：润色腿「超预算就硬等，绝不跳过」（用户裁决 3）。
//
// 背景：复核档是推理模型，思考链与正文共享 max_tokens。旧形态一旦撞到 `finish=length`
// 且正文为空，就**整轮放弃**——客户拿到的是"永不提升"的初翻，而日志里只有一个空产物。
// 当时讨论过的"备选方案"是加一档 `review_skipped_budget`（记一句"预算不够，本轮跳过"然后继续）。
// 用户否决：宁可多等一次加宽重拨，也不许把"没做"写成一种正常终态。
//
// 为什么"跳过"这个原因码特别危险：它一旦存在，下一位排查的人就会顺着它把跳过分支写回来，
// 而屏幕上不会有任何红——客户看到的是"质量没变好"，没人能说出是模型没答还是我们没问。
//
// 本锁守三条：
//
//	① 源码里**不存在** `review_skipped_budget` 这一档（反向扫描非测试文件）；
//	② 预算耗尽 ⇒ 恰好一次 2× 加宽重拨（**硬等**，不是跳过）；
//	③ 重拨仍空 ⇒ 如实回 `budget_exhausted`，由调用方保留旧稿（不是"本轮跳过"）。
//
// ========================================
package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReviewPolishNoSkipCodeDoesNotExist ① 源码零 `review_skipped_budget`。
func TestReviewPolishNoSkipCodeDoesNotExist(t *testing.T) {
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
			t.Fatalf("%s 里出现了 review_skipped_budget —— 跳过润色不是本批的处方（用户裁决 3）", f)
		}
		n++
	}
	if n < 20 {
		t.Fatalf("扫描面只有 %d 个非测试文件，判据疑似失明", n)
	}
}

// TestReviewPolishHardWaitsBudgetOnce ②③ 预算耗尽 → 一次 2× 重拨；仍空 → budget_exhausted。
func TestReviewPolishHardWaitsBudgetOnce(t *testing.T) {
	// 本用例只验"预算耗尽后的加宽重拨"这一条语义，与 D4 的流式腿无关：
	// 假上游只回 JSON，开着流式会让每次 reviewChatOnce 多一次"流式不支持→回退"的请求，
	// 调用计数就不再是"重拨次数"的直接读数。D4 有自己的行为锁。
	t.Setenv("REVIEW_STREAM_FIRST", "0")
	e, up := rrEngine(t, func(idx int) (int, string, string, int) {
		// 两次都"预算被思考吃光"：completion 顶到当次预算的 95% 以上且正文空、finish=length。
		// 首拨预算 2000、重拨预算 4000（idx 每次 reviewChatOnce 只发一个请求，见上面的 REVIEW_STREAM_FIRST=0）。
		if idx == 0 {
			return 200, "", "length", 2000
		}
		return 200, "", "length", 4000
	})
	ctx := context.Background()
	content, _, _, budget, reason := e.reviewDial(ctx, up.url+"/v1", "k", "review/M",
		[]map[string]string{{"role": "user", "content": "x"}}, 2000)
	if reason != reviewBudgetDead {
		t.Fatalf("两次都吃光预算时应如实回 budget_exhausted，实得 %q", reason)
	}
	if content != "" {
		t.Fatalf("预算耗尽不许有正文，实得 %q", content)
	}
	if budget != 4000 {
		t.Fatalf("最终预算应为加宽后的 4000，实得 %d", budget)
	}
	if n := len(up.snapshot()); n != 2 {
		t.Fatalf("必须硬等一次加宽重拨（共 2 次调用），实得 %d 次——多拨是白烧钱、少拨是跳过", n)
	}
}

// TestReviewPolishDialHasSingleRedial 源码形态：重拨只有一处、不是循环。
//
// 判据问"`reviewRedialBudget(` 在 reviewDial 函数体里出现几次"——出现两次意味着
// "重拨之后还能再重拨"，那正是把硬等退化成无限重试的形态（客户的钱包先炸）。
func TestReviewPolishDialHasSingleRedial(t *testing.T) {
	src := dropGoComments(readEngineSource(t, "review_reason.go"))
	body := funcBody(src, "func (e *Engine) reviewDial(", t)
	if n := strings.Count(body, "reviewRedialBudget("); n != 1 {
		t.Fatalf("reviewDial 里 reviewRedialBudget( 出现 %d 次（应恰好 1 次）⇒ 重拨被写成循环或多档", n)
	}
	if strings.Contains(body, "for ") {
		t.Fatal("reviewDial 里出现循环 ⇒ 预算重拨不再是「一次硬等」")
	}
}

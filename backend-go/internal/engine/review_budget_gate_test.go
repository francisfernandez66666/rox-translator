// ============ review_budget_gate_test.go · 职责说明 ============
// ★ 2026-12-04 D2「复核腿输出预算按待产出译文定档」的等值锁＋接线锁。
//
// 缺陷本体（现网工单 T20261202163403KCP）：复核模型先吐思考链、再吐正文，而两者共享
// 同一个 max_tokens。旧形态三条腿各写一个固定值（单段 2048／批量 4096／改写沿用初翻档），
// 实测 250 字输入在 2048 档烧掉 8131 字符思考 ⇒ finish=length、正文为空 ⇒ 客户永远
// 停在初翻，日志里只有一句"返回空产物"。
//
// 三层判据（缺一层就会出现"改了一条腿、另两条复发"）：
//  1. 纯函数层：clamp 的上下限与比例档；
//  2. 等值层：REVIEW_REASONING_ALLOWANCE=0 时三条腿**逐字回到旧预算**（回滚开关必须真能回滚）；
//  3. 接线层：源码里三条腿必须真的调用 reviewBudgetFor／reviewBudgetForBatch，
//     批量腿不许再退回 strings.Join 定档（行为锁测不到"某一处被摘掉"，因为它往往先返回空串）。
//
// 只跑纯函数与源码扫描，不起上游、不碰真库。
// ========================================
package engine

import (
	"os"
	"strings"
	"testing"
)

// TestReviewBudgetClamp 纯函数层：比例档 + 下限 + 上限三档各判一次。
func TestReviewBudgetClamp(t *testing.T) {
	cases := []struct {
		name  string
		chars int64
		want  int
	}{
		{"短文本走下限", 1, reviewBudgetFloor},
		{"比例档生效", 200, 200 * reviewBudgetRatio}, // 3200，落在区间内
		{"长文本走上限", 100000, reviewBudgetCeiling},
		{"恰好下限", int64(reviewBudgetFloor / reviewBudgetRatio), reviewBudgetFloor},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := reviewBudgetClamp(c.chars); got != c.want {
				t.Fatalf("reviewBudgetClamp(%d) = %d, want %d", c.chars, got, c.want)
			}
		})
	}
}

// TestReviewBudgetTracksTranslation 复核预算跟的是**待产出译文**的长度，不是源文。
func TestReviewBudgetTracksTranslation(t *testing.T) {
	short := strings.Repeat("א", 50)
	long := strings.Repeat("א", 400)
	if reviewBudget(short) >= reviewBudget(long) {
		t.Fatalf("预算必须随译文变长：short=%d long=%d", reviewBudget(short), reviewBudget(long))
	}
	// 400 字 × 16 = 6400，仍在区间内（不被上限吞掉）。
	if got, want := reviewBudget(long), 400*reviewBudgetRatio; got != want {
		t.Fatalf("reviewBudget(400 字) = %d, want %d", got, want)
	}
}

// TestReviewBudgetLegacyRestore 回滚开关：REVIEW_REASONING_ALLOWANCE=0 时三条腿逐字回旧档。
//
// 为什么必须判"逐字等值"而不是"差不多"：这个开关的用途是现网出事时**不用重编译**就退回
// 改造前行为。若它只回退一部分，运维按下开关后看到的现象会与改造前一模一样地坏，
// 于是下一个判断必然是"开关没生效"或"回滚也没用"——两种都会把排障带偏。
func TestReviewBudgetLegacyRestore(t *testing.T) {
	t.Setenv("REVIEW_REASONING_ALLOWANCE", "0")
	if got := reviewBudgetFor(strings.Repeat("א", 400), 2048); got != 2048 {
		t.Fatalf("单段腿回滚后应为 2048，实得 %d", got)
	}
	if got := reviewBudgetFor(strings.Repeat("א", 400), 3072); got != 3072 {
		t.Fatalf("改写腿回滚后应沿用调用方传入的旧档，实得 %d", got)
	}
	if got := reviewBudgetForBatch([]string{"a", "b"}, []string{"x", "y"}); got != 4096 {
		t.Fatalf("批量腿回滚后应为 4096，实得 %d", got)
	}
}

// TestReviewBudgetForBatchFloorAndCeiling 批量腿：正文按整批求和，思考由旧档 4096 兜住。
func TestReviewBudgetForBatchFloorAndCeiling(t *testing.T) {
	// 小批量 ⇒ 不许低于旧档（1024 的下限会把整批正文挤掉）。
	if got := reviewBudgetForBatch([]string{"短"}, []string{"短"}); got != 4096 {
		t.Fatalf("小批量预算应为旧档 4096，实得 %d", got)
	}
	// 救援批：译文为空，只有源文可依据（旧形态 strings.Join(translations) = "" ⇒ 定档 1024）。
	src := make([]string, 20)
	tr := make([]string, 20)
	for i := range src {
		src[i] = strings.Repeat("א", 100)
	}
	// 2026-12-06 上限抬到 32768 后，20×100 字 = 32000 token 仍落在比例档（不再顶上限）。
	if got, want := reviewBudgetForBatch(src, tr), 20*100*reviewBudgetRatio; got != want {
		t.Fatalf("20×100 字救援批应按比例定档 %d，实得 %d（上限 %d）", want, got, reviewBudgetCeiling)
	}
	// 逐对取 max：译文比源文长时按译文算。
	if got, want := reviewBudgetForBatch([]string{"短"}, []string{strings.Repeat("א", 300)}), 300*reviewBudgetRatio; got != want {
		t.Fatalf("逐对应取 max(源,译)：got %d want %d", got, want)
	}
}

// TestReviewBudgetWiring 接线层：三条腿各在自己的函数体里调用对应助手。
//
// 只判"文件里出现过这个名字"是空锁（定义处就在同一个文件里）；这里按**函数体切片**判，
// 并额外要求批量腿的预算**不再**由 strings.Join(translations) 定档。
func TestReviewBudgetWiring(t *testing.T) {
	b, err := os.ReadFile("engine.go")
	if err != nil {
		t.Fatalf("读 engine.go: %v", err)
	}
	src := string(b)
	bodyOf := func(name string) string {
		i := strings.Index(src, "func "+name)
		if i < 0 {
			t.Fatalf("找不到函数 %s（锚点漂了，判据已失效）", name)
		}
		rest := src[i:]
		if j := strings.Index(rest, "\nfunc "); j > 0 {
			return rest[:j]
		}
		return rest
	}

	if body := bodyOf("(e *Engine) translateWithFeedbackEx("); !strings.Contains(body, "reviewBudgetFor(") {
		t.Fatalf("改写腿必须走 reviewBudgetFor")
	}
	if body := bodyOf("(e *Engine) ReviewTranslation("); !strings.Contains(body, "reviewBudgetFor(") {
		t.Fatalf("单段复核腿必须走 reviewBudgetFor")
	}
	batch := bodyOf("(e *Engine) reviewBatchChunkDepth(")
	if !strings.Contains(batch, "reviewBudgetForBatch(") {
		t.Fatalf("批量复核腿必须走 reviewBudgetForBatch")
	}
	if strings.Contains(batch, `reviewBudgetFor(strings.Join(`) {
		t.Fatalf("批量腿不许退回 strings.Join(translations) 定档（救援批译文为空 ⇒ 定档 1024）")
	}
}

// TestReviewBudgetCeilingRaised 2026-12-06 现网工单 137 的读数锁：
// 2 万字符思考在 8192 档仍吐不出正文；主预算上限抬到 32768，重拨上限同步翻倍。
// 超长批不再靠无限堆单枪预算解决，而是由 reviewBatchChunkDepth 拆半兜底。
func TestReviewBudgetCeilingRaised(t *testing.T) {
	if reviewBudgetCeiling < 32768 {
		t.Fatalf("复核预算上限应至少 32768，实得 %d（工单 137 的 2 万字符思考在 8192 档必空）", reviewBudgetCeiling)
	}
	if got := reviewBudgetClamp(100000); got != reviewBudgetCeiling {
		t.Errorf("长文本应夹到上限 %d，实得 %d", reviewBudgetCeiling, got)
	}
	if got := reviewRedialBudget(reviewBudgetCeiling); got != reviewBudgetCeiling*2 {
		t.Errorf("重拨上限应为主预算 2 倍，实得 %d", got)
	}
}

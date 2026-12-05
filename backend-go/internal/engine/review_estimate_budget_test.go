// ============ review_estimate_budget_test.go · 职责说明 ============
// ★ 2026-12-04 D8「预估与实发预算同尺」的机械锁。
//
// 缺陷本体：D2 起复核腿的实发 max_tokens 由 `reviewBudget(上一版译文)` 给出
// （字符数 × 16，夹 [1024, 8192]，其中含思考链开销）；而预估侧 `EstimateChatTokens`
// 的校对腿仍写 `review + src + out + out`，第二个 out 恒等于 src —— 预估按「输出 1:1」
// 算、实发按「输出最多 16× 字符」算。这正是 AGENTS §一·5④ 那族「预估与实扣两把尺子」：
// 客户按预估备的钱不够花，而两条腿各自都"看着对"。
//
// 本文件三条判据（缺一条就等于没做）：
//
//	A. `reviewOutFloorTokens` 与实发 `reviewBudget` **共用同一组常量**（上下限逐档等值）；
//	B. 预估的校对腿真用上了这一档（长源文的 max 必须严格大于"旧 1:1 公式"给出的值）；
//	C. 源码级接线：`leg2` 那一行必须引用 `reviewOutFloorTokens(`，且 pro 档 1.5 倍余量仍在
//	   （`maxTok + maxTok/2`）——只做 B 的行为锁测不到"哪天有人把它改回常量"。
//
// 运行：go test ./internal/engine/ -run 'TestReviewEstimate'
// ========================================
package engine

import (
	"strings"
	"testing"
)

// TestReviewEstimateFloorSharesBudgetConstants A 段：预估侧的"输出上界"必须与实发预算同源。
//
// 三档逐档等值：短文本撞下限、中等文本走比例、超长文本撞上限。
// 这条锁的射程是「两处常量不许分叉」——若有人把 reviewOutFloorTokens 改成另一组数字，
// 预估会悄悄比实发小（客户按预估备钱不够花），而两条腿各自都"自洽"。
func TestReviewEstimateFloorSharesBudgetConstants(t *testing.T) {
	cases := []struct {
		name      string
		srcTokens int64
		want      int64
	}{
		{"短源文撞下限", 1, reviewBudgetFloor},
		{"中等源文走比例", 200, 200 * reviewBudgetRatio},
		{"超长源文撞上限", 100000, reviewBudgetCeiling},
		{"零值兜底不返回 0", 0, reviewBudgetFloor},
	}
	for _, tc := range cases {
		if got := reviewOutFloorTokens(tc.srcTokens); got != tc.want {
			t.Fatalf("%s：reviewOutFloorTokens(%d) = %d，期望 %d（必须与 reviewBudgetClamp 同源）",
				tc.name, tc.srcTokens, got, tc.want)
		}
		// 与"实发那一条尺子"直接比对：同一份字符数喂给 reviewBudget，夹出来的档必须相同。
		// 两处各写一份数字时这条会红——而单看任一处都看不出来。
		if tc.srcTokens > 0 {
			viaBudget := int64(reviewBudget(strings.Repeat("字", int(tc.srcTokens))))
			if got := reviewOutFloorTokens(tc.srcTokens); got != viaBudget {
				t.Fatalf("%s：预估侧 %d ≠ 实发侧 %d（同一份长度两把尺子）", tc.name, got, viaBudget)
			}
		}
	}
}

// TestReviewEstimateUpperBoundUsesReviewBudget B 段：行为锁——长源文的 max 必须**严格大于**
// 旧 1:1 公式给出的值，否则等于 D8 没做（旧公式是 `leg2 = review + src + out + out`）。
func TestReviewEstimateUpperBoundUsesReviewBudget(t *testing.T) {
	// 250 字符的希伯来语/中文量级文本：ScriptTokens 约 250，reviewBudget 会撞上限 8192，
	// 与旧公式（输出按 250 计）差出数倍——判别力足够，不靠"刚好差一个 token"。
	src := strings.Repeat("字", 250)
	initial, review := ChatLegFixedTokens("", "he", "zh")
	srcTok := ScriptTokens(src)
	leg1 := initial + srcTok + srcTok

	oldLeg2 := review + srcTok + srcTok + srcTok // 旧形态：输出按 1:1 折中
	oldMax := leg1 + oldLeg2
	oldMax += oldMax / 2

	_, gotMax := EstimateChatTokens(src, []string{"he"}, "pro", "", "zh")
	if gotMax <= oldMax {
		t.Fatalf("校对腿预估仍是旧 1:1 口径：max=%d ≤ 旧公式 %d（reviewOutFloorTokens 没被用上）",
			gotMax, oldMax)
	}

	// 精确等值：max 必须等于「leg1 + (review + src + out + reviewOutFloorTokens(src)」再乘 1.5 档。
	newLeg2 := review + srcTok + srcTok + reviewOutFloorTokens(srcTok)
	wantMax := leg1 + newLeg2
	wantMax += wantMax / 2
	if gotMax != wantMax {
		t.Fatalf("pro 档 max 与公式不符：got %d want %d（改了任一项都要同步这条锁）", gotMax, wantMax)
	}

	// min 腿不受影响：它只走初翻那一腿（正向对照，防"顺手把区间两端一起改"）。
	gotMin, _ := EstimateChatTokens(src, []string{"he"}, "pro", "", "zh")
	if gotMin != leg1 {
		t.Fatalf("min 腿只该是初翻腿：got %d want %d", gotMin, leg1)
	}

	// 快速档没有校对腿 ⇒ 上限就是初翻那一腿（2026-10-17 用户令，别被本批顺手改坏）。
	fastMin, fastMax := EstimateChatTokens(src, []string{"he"}, "fast", "", "zh")
	if fastMin != leg1 || fastMax != leg1 {
		t.Fatalf("快速档不该有校对腿：min=%d max=%d want=%d", fastMin, fastMax, leg1)
	}
}

// TestReviewEstimateKeepsFixedAllowance B 段续：校对腿的**固定指令开销**不许被"改成按比例"时弄丢。
// 用一个极小源文（指令开销占绝对多数）判：pro 与 fast 的差必须 ≥ review 那一份固定开销。
func TestReviewEstimateKeepsFixedAllowance(t *testing.T) {
	src := "a"
	_, review := ChatLegFixedTokens("", "he", "zh")
	fastMin, fastMax := EstimateChatTokens(src, []string{"he"}, "fast", "", "zh")
	proMin, proMax := EstimateChatTokens(src, []string{"he"}, "pro", "", "zh")
	if fastMin != fastMax {
		t.Fatalf("快速档 min/max 应收成一点：%d/%d", fastMin, fastMax)
	}
	if proMin != fastMin {
		t.Fatalf("min 腿不该变：pro=%d fast=%d", proMin, fastMin)
	}
	if diff := proMax - fastMax; diff < review {
		t.Fatalf("校对腿固定开销丢了：pro-fast=%d < review 固定开销 %d", diff, review)
	}
}

// TestReviewEstimateLeg2ReferencesBudgetHelper C 段：源码级接线锁。
//
// 为什么要源码锁：B 段是行为锁，能证明"此刻算得对"，但测不到"哪天有人把它换成一个常量"——
// 常量在短文本上与 reviewBudget 恰好同值，行为锁会继续绿。
func TestReviewEstimateLeg2ReferencesBudgetHelper(t *testing.T) {
	src := dropGoComments(readEngineSource(t, "costmodel.go"))
	body := funcBody(src, "func EstimateChatTokens(", t)

	// 接线点：校对腿必须引用 reviewOutFloorTokens（唯一那把尺子）。
	if !strings.Contains(body, "reviewOutFloorTokens(") {
		t.Fatalf("EstimateChatTokens 的校对腿没有引用 reviewOutFloorTokens——预估又退回按 1:1 折中")
	}
	// 旧形态的痕迹：`+ out + out` 连续两次输出项必须已经不存在（那正是 D8 要消灭的口径）。
	if strings.Contains(body, "+ out + out") {
		t.Fatalf("校对腿仍是 `+ out + out`（输出按 1:1），D8 被改回去了")
	}
	// pro 档 1.5 倍质检重译余量仍在（改了它等于整体下调预估）。
	if !strings.Contains(body, "maxTok + maxTok/2") {
		t.Fatalf("pro 档 1.5 倍余量不见了：maxTok/2 是质检重译的期望余量，删它＝低估")
	}
}

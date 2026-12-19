// ============ batch_gap_retry_test.go · 高解析率块漏槽补拨的机械锁（2026-12-19 工单 E2N）============
// 钉住 C 条：首拨解析率 ≥90% 但漏槽的块补拨一次（最多 batchGapRetryMaxRounds 轮），
// 低解析率块仍走 bs=5 二次收编、不进补拨；关档逐字节回退；持续漏槽不放大调用量。
// 复用 batch_length_split_test.go 的 lenStub / lenTestEngine / lenRun 夹具（同包）。
// ============================================
package engine

import (
	"fmt"
	"strings"
	"testing"
)

// gapBatchCalls 数带编号契约的批量调用（排除 slots=0 的逐段兜底腿）。
func gapBatchCalls(u *lenStub) int {
	n := 0
	for _, c := range u.recorded() {
		if len(c.slots) > 0 {
			n++
		}
	}
	return n
}

// TestBatchGapRetryOnce C1：首拨 10 段回 9（9/10），补拨漏槽回 1 ⇒ 10/10 译出、批量调用恰 2。
func TestBatchGapRetryOnce(t *testing.T) {
	t.Setenv("BATCH_GAP_RETRY", "on")
	u := &lenStub{fn: func(slots []string, _ int) (string, string) {
		if len(slots) == 10 {
			// 首拨：只回前 9 槽，漏第 10 槽（hit=9/10，不进 poor）。
			var sb strings.Builder
			for i := 0; i < 9; i++ {
				fmt.Fprintf(&sb, "<s%d>EN:%s</s%d>\n", i+1, slots[i], i+1)
			}
			return sb.String(), "stop"
		}
		return lenEcho(slots), "stop" // 补拨那 1 槽：全回
	}}
	e := lenTestEngine(t, u)
	texts := make([]string, 10)
	for i := range texts {
		texts[i] = fmt.Sprintf("seg%d", i)
	}
	out, _ := lenRun(t, e, texts, 10)
	for i := range texts {
		if out[i] == "" {
			t.Errorf("第 %d 段未译出 ⇒ 补拨没接手", i+1)
		}
	}
	if got := gapBatchCalls(u); got != 2 {
		t.Errorf("批量调用应恰 2 次（首拨 + 补拨），实得 %d", got)
	}
}

// TestBatchGapRetryOffRollback C2：关档无补拨，漏槽落到逐段兜底。
func TestBatchGapRetryOffRollback(t *testing.T) {
	t.Setenv("BATCH_GAP_RETRY", "0")
	u := &lenStub{fn: func(slots []string, _ int) (string, string) {
		var sb strings.Builder
		for i := 0; i < 9 && i < len(slots); i++ {
			fmt.Fprintf(&sb, "<s%d>EN:%s</s%d>\n", i+1, slots[i], i+1)
		}
		return sb.String(), "stop"
	}}
	e := lenTestEngine(t, u)
	texts := make([]string, 10)
	for i := range texts {
		texts[i] = fmt.Sprintf("seg%d", i)
	}
	lenRun(t, e, texts, 10)
	if got := gapBatchCalls(u); got != 1 {
		t.Errorf("关档后批量调用应只有首拨 1 次，实得 %d", got)
	}
}

// TestBatchGapRetryDoesNotTouchPoorBlocks C3：hit<9/10 的块走 bs=5 二次收编，不进补拨。
func TestBatchGapRetryDoesNotTouchPoorBlocks(t *testing.T) {
	t.Setenv("BATCH_GAP_RETRY", "on")
	u := &lenStub{fn: func(slots []string, _ int) (string, string) {
		if len(slots) == 10 {
			// 首拨只回 5 槽（hit=5/10 < 9/10）⇒ poor 块，走 bs=5 二次收编。
			var sb strings.Builder
			for i := 0; i < 5; i++ {
				fmt.Fprintf(&sb, "<s%d>EN:%s</s%d>\n", i+1, slots[i], i+1)
			}
			return sb.String(), "stop"
		}
		return lenEcho(slots), "stop" // bs=5 的二次收编全回
	}}
	e := lenTestEngine(t, u)
	texts := make([]string, 10)
	for i := range texts {
		texts[i] = fmt.Sprintf("seg%d", i)
	}
	out, _ := lenRun(t, e, texts, 10)
	for i := range texts {
		if out[i] == "" {
			t.Errorf("第 %d 段未译出", i+1)
		}
	}
	// 调用序列：首拨 10 → 二次收编 5+5；不应出现单段补拨（size=1 的批量调用）。
	for _, c := range u.recorded() {
		if len(c.slots) == 1 {
			t.Errorf("低解析率块不该进补拨，出现了单槽补拨调用：%v", c.slots)
		}
	}
}

// TestBatchGapRetryBounded C4：上游持续漏槽 ⇒ 补拨最多 batchGapRetryMaxRounds 轮。
func TestBatchGapRetryBounded(t *testing.T) {
	t.Setenv("BATCH_GAP_RETRY", "on")
	if batchGapRetryMaxRounds != 1 {
		t.Fatalf("补拨轮次上限应为 1，实得 %d（M0586 变异靶子）", batchGapRetryMaxRounds)
	}
	u := &lenStub{fn: func(slots []string, _ int) (string, string) {
		if len(slots) == 10 {
			var sb strings.Builder
			for i := 0; i < 9; i++ {
				fmt.Fprintf(&sb, "<s%d>EN:%s</s%d>\n", i+1, slots[i], i+1)
			}
			return sb.String(), "stop" // 首拨漏第 10
		}
		return "", "stop" // 补拨也空 ⇒ 兜底腿接手
	}}
	e := lenTestEngine(t, u)
	texts := make([]string, 10)
	for i := range texts {
		texts[i] = fmt.Sprintf("seg%d", i)
	}
	lenRun(t, e, texts, 10)
	if got := gapBatchCalls(u); got != 2 {
		t.Errorf("持续漏槽也只应补拨 1 轮（批量调用 2 次），实得 %d", got)
	}
}

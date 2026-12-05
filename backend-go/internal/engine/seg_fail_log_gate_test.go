// ============ seg_fail_log_gate_test.go · 职责说明 ============
// ★ 2026-12-04 A3 锁：同一段只打**一行**「段未译出（首次）」WARN，且日志里不含源文。
//
// 缺陷现场（工单 T20261202163403KCP）：同一段被五条腿反复重拨，日志里同一条失败
// 打了 18 行（`短格译文长度爆炸 … ratio=24…168 limit=80`），真正的第一因被淹掉。
// A3 的取向不是"少记"，而是"记一次就够"——首次一行点名（段号 + 原因 + 第几次），
// 之后只累加库内计数（工单详情看得到"试了几次"）。
//
// 三条硬口径（每条都有对应用例）：
//  1. 同一键只打一次；换一段/换语种照常出声（不是把日志静音）。
//  2. **源文只进库、永不进日志**：抓包内容里不许出现源文（客户资料）。
//  3. 段号是 1 起（与 `STR-04@55` 同源）；无 ctx 表时如实写 0（0＝未知，不冒充）。
//
// ========================================
package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// segFailWarnMsg 与 seg_rescue.go 里的字面量逐字一致（改词要同步改这里）。
const segFailWarnMsg = "段未译出（首次）"

// segFailRecs 取出 msg 等于 want 的所有日志记录（解析失败的行直接跳过）。
func segFailRecs(c *warnCapture, want string) []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]map[string]any, 0, 4)
	for _, line := range strings.Split(strings.TrimSpace(c.buf.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if m, _ := rec["msg"].(string); m == want {
			out = append(out, rec)
		}
	}
	return out
}

// TestSegFailLogsOnlyFirstPerKey 同一键只打一次；不同段/语种照常。
func TestSegFailLogsOnlyFirstPerKey(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "3")
	c := captureWarnSlog(t)
	e := &Engine{}
	ctx := withSegmentIndex(context.Background(), []string{"产品说明书", "另一段"})

	for i := 0; i < 4; i++ {
		e.noteSegmentFailure(ctx, "he", "产品说明书", "length_explosion", "rescue")
	}
	if n := c.count(segFailWarnMsg); n != 1 {
		t.Fatalf("同一段必须只打 1 行（现网 18 行的止血点），实得 %d 行", n)
	}
	// 换语种、换段：各打一次（去重按 (ticket,lang,hash)，不是全局静音）。
	e.noteSegmentFailure(ctx, "en", "产品说明书", "empty", "rescue")
	e.noteSegmentFailure(ctx, "he", "另一段", "empty", "rescue")
	if n := c.count(segFailWarnMsg); n != 3 {
		t.Fatalf("不同语种/不同段必须各自出声，期望 3 行，实得 %d 行", n)
	}
}

// TestSegFailLogCarriesNoSource 源文只进库、永不进日志。
func TestSegFailLogCarriesNoSource(t *testing.T) {
	resetSegRescueLedger()
	c := captureWarnSlog(t)
	e := &Engine{}
	const secret = "客户内部报价单：单价 12.5 万"
	ctx := withSegmentIndex(context.Background(), []string{secret})
	e.noteSegmentFailure(ctx, "he", secret, "empty", "rescue")

	recs := segFailRecs(c, segFailWarnMsg)
	if len(recs) != 1 {
		t.Fatalf("首次失败必须出声一行（否则这条隐私判据空转），实得 %d 行", len(recs))
	}
	c.mu.Lock()
	raw := c.buf.String()
	c.mu.Unlock()
	if strings.Contains(raw, "客户内部报价单") || strings.Contains(raw, "12.5") {
		t.Fatalf("日志里出现了源文内容（客户资料泄漏）：%s", raw)
	}
	// 段号与原因码必须在：运维靠这两项对账。
	if got, _ := recs[0]["frag"].(float64); int(got) != 1 {
		t.Fatalf("frag 必须是 1 起段号，实得 %v", recs[0]["frag"])
	}
	if got, _ := recs[0]["reason"].(string); got != "empty" {
		t.Fatalf("reason 必须原样透出，实得 %q", got)
	}
}

// TestSegFailLogFragZeroWhenUnknown 无 ctx 表 ⇒ frag=0（0＝未知，不冒充第 1 段）。
func TestSegFailLogFragZeroWhenUnknown(t *testing.T) {
	resetSegRescueLedger()
	c := captureWarnSlog(t)
	e := &Engine{}
	e.noteSegmentFailure(context.Background(), "he", "即时翻译的一段", "empty", "rescue")
	recs := segFailRecs(c, segFailWarnMsg)
	if len(recs) != 1 {
		t.Fatalf("必须出声一行，实得 %d 行", len(recs))
	}
	if got, _ := recs[0]["frag"].(float64); int(got) != 0 {
		t.Fatalf("无 ctx 表时 frag 必须写 0（不许猜成第 1 段），实得 %v", recs[0]["frag"])
	}
}

// TestSegFailEmptyReasonSilent 空 reason（成功路径）一次都不许打 WARN。
func TestSegFailEmptyReasonSilent(t *testing.T) {
	resetSegRescueLedger()
	c := captureWarnSlog(t)
	e := &Engine{}
	e.noteSegmentFailure(context.Background(), "he", "产品说明书", "", "rescue")
	if n := c.count(segFailWarnMsg); n != 0 {
		t.Fatalf("成功路径不许打「段未译出」，实得 %d 行", n)
	}
}

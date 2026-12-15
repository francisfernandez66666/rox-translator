// ============ docgate_overall_ack_test.go · 工单153 D1：整篇断言 ack 覆盖 ============
//
// 工单153 #7/#8：未译段按原文保留中文（如"2 个月 POC"），行级断言被 ack 跳过，
// 但 SRC-02a 是整篇循环、不受 ack 保护，normalizeNumberPair 剥源侧"2 个月"不剥译侧中文
// ⇒ 假报「译文新增 2」。STR-03 同理（源编号行被按原文保留时不应报缺失）。
// 本锁：ack 行不报整篇假命中；关档 DOC_GATE_OVERALL_ACK=0 回到旧行为（假命中复现）。
// =============================================
package translationqa

import (
	"strings"
	"testing"
)

// TestOverallAckSkipsSRC02AOnPreservedLine ack 行跳过整篇 SRC-02a，关档假命中复现。
func TestOverallAckSkipsSRC02AOnPreservedLine(t *testing.T) {
	// 第 1 行是未译出、按原文保留的中文段；第 2 行正常译文。
	src := strings.Join([]string{"2 个月 POC 上线，按阶段迭代", "正文占位行"}, "\n")
	tr := strings.Join([]string{"2 个月 POC 上线，按阶段迭代", "body placeholder line"}, "\n")
	ack := map[int]bool{1: true} // 第 1 行已按原文保留

	r := runDocumentCore(src, tr, "", "en", ack, BaselinePolicy())
	for _, h := range r.Hits {
		if h.ID == idSRC02A && h.Line == 1 && strings.Contains(h.Detail, "：2") {
			t.Fatalf("ack 行不应报译文新增 2（工单153 #7/#8），实际：%s", h.Detail)
		}
	}

	// 关档回退：DOC_GATE_OVERALL_ACK=0 ⇒ ack 不覆盖整篇断言，假命中复现。
	t.Setenv("DOC_GATE_OVERALL_ACK", "0")
	r2 := runDocumentCore(src, tr, "", "en", ack, BaselinePolicy())
	found := false
	for _, h := range r2.Hits {
		if h.ID == idSRC02A && h.Line == 1 && strings.Contains(h.Detail, "：2") {
			found = true
		}
	}
	if !found {
		t.Fatalf("关档应回到旧行为（ack 行报假命中），实际：%+v", r2.Hits)
	}
}

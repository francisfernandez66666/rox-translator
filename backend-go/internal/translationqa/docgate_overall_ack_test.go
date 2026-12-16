// ============ docgate_overall_ack_test.go · 工单153 D1：整篇断言 ack 覆盖 ============
//
// 工单153 #7/#8：未译段按原文保留中文（如"2 个月 POC"），行级断言被 ack 跳过，
// 但 SRC-02a 是整篇循环、不受 ack 保护，旧版 normalizeNumberPair 剥源侧"2 个月"不剥译侧中文
// ⇒ 假报「译文新增 2」。STR-03 同理（源编号行被按原文保留时不应报缺失）。
// 本锁：ack 行不报整篇假命中。
// ★ 2026-12-16 方案 P3 撤除写法补丁后，normalizeNumberPair 不再剥"2 个月"，源译两侧都有"2"
// ⇒ 关档 DOC_GATE_OVERALL_ACK=0 也不再制造该假命中（假命中的机制已随补丁一起消失）。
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

	// 关档 DOC_GATE_OVERALL_ACK=0：ack 不再覆盖整篇断言，但写法补丁已撤除，
	// normalizeNumberPair 不再单边剥"2 个月"，源译两侧数字一致 ⇒ 仍不应报假命中。
	t.Setenv("DOC_GATE_OVERALL_ACK", "0")
	r2 := runDocumentCore(src, tr, "", "en", ack, BaselinePolicy())
	for _, h := range r2.Hits {
		if h.ID == idSRC02A && h.Line == 1 && strings.Contains(h.Detail, "：2") {
			t.Fatalf("写法补丁撤除后，关档也不应再报译文新增 2，实际：%s", h.Detail)
		}
	}
}

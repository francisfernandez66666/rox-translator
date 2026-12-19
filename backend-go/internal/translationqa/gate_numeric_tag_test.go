// ============ gate_numeric_tag_test.go · 成对数字标签 STR-05 判据的机械锁（2026-12-19 工单 E2N）============
// 钉住 B 条门禁侧：译文出现源文没有的成对同号数字标签 <1>x</1> ⇒ STR-05 P0；
// 开闭不同号、源文本身含该标签、<br> 等合法标记一律不报。
// ============================================
package translationqa

import "testing"

// TestSTR05NumericSlotTagLeak B4：数字标签结构判据的正反证。
func TestSTR05NumericSlotTagLeak(t *testing.T) {
	cases := []struct {
		name, src, tr string
		wantP0        bool
	}{
		{"译有源无", "plain text", "plain <1>x</1> text", true},
		{"源有同样标签", "a <1>keep</1> b", "a <1>keep</1> b", false},
		{"开闭不同号", "plain", "plain <1>x</2>", false},
		{"合法 br", "a<br>b", "a<br>b", false},
		{"双位数标签", "plain", "plain <12>hi</12>", true},
		{"标签体含尖括号", "plain", "plain <1>a<b>c</1>", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := RunDocumentAck(c.src, c.tr, "en", nil)
			got := false
			for _, h := range r.Hits {
				if h.ID == idSTR05 && h.Severity == "P0" && h.Detail == "译文出现源文没有的编号标签" {
					got = true
				}
			}
			if got != c.wantP0 {
				t.Errorf("STR-05 数字标签判据 got=%v want=%v；报告=%+v", got, c.wantP0, r.Hits)
			}
		})
	}
}

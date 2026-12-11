// ============ fid07_product_gate_test.go · 交付产物数字守恒（2026-12-10 方案 A1） ============
//
// 工单 T2026121013130574Z（DB id=148）实证：逐段真值 seg26 = `ירידה של 80%+`（正确），
// 但客户拿到的交付文件第 24 行 = `ירידה של`（80%+ 被吞），工单 gate_warnings 明写
// 「产物数字 231/222 少 9」却只 WARN 不 BLOCK。FID-07 把这条观测升级为可阻断断言：
// 判的是**交付产物整篇**与源文整篇的数字多重集，复用 FID-01 同一把 segGate.NumberAudit。
// =============================================
package translationqa

import (
	"strings"
	"testing"
)

// TestFID07ProductNumberConservation 交付产物少数字 ⇒ P0；数字齐全 ⇒ 不误报。
// 反向对照（同一用例内）：逐段真值正确但产物丢数字必须红——这正是工单 148 的形态。
func TestFID07ProductNumberConservation(t *testing.T) {
	src := "|单线索成本|200–500 元|50–100 元|降低 80%\\+|\n"
	badProduct := "|עלות לליד|200–500 יואן|50–100 יואן|ירידה של|\n"       // 80%+ 被吞
	goodProduct := "|עלות לליד|200–500 יואן|50–100 יואן|ירידה של 80%+|\n" // 数字齐全

	for _, c := range []struct {
		name, product string
		wantP0        bool
	}{
		{"产物丢数字", badProduct, true},
		{"产物数字齐全", goodProduct, false},
	} {
		rep := RunDocumentAckWithProduct(src, goodProduct, c.product, "he", nil, BaselinePolicy())
		got := false
		for _, h := range rep.Hits {
			if h.ID == idFID07 && h.Severity == "P0" {
				got = true
			}
		}
		if got != c.wantP0 {
			t.Errorf("%s：FID-07 P0=%v，期望 %v（state=%s hits=%+v）", c.name, got, c.wantP0, rep.State, rep.Hits)
		}
	}
}

// TestFID07SkippedWhenNoProduct 旧入口（无 productText）不得跑 FID-07——离线 CLI/单测逐字不变。
func TestFID07SkippedWhenNoProduct(t *testing.T) {
	src := "降低 80%\\+"
	rep := RunDocumentAckWithPolicy(src, "ירידה של", "he", nil, BaselinePolicy())
	for _, h := range rep.Hits {
		if h.ID == idFID07 {
			t.Fatalf("旧入口不应跑 FID-07，实得 %+v", h)
		}
	}
}

// TestFID07KillSwitch DOC_FID07_PRODUCT=0 ⇒ 整条断言不跑（只退新增腿）。
func TestFID07KillSwitch(t *testing.T) {
	t.Setenv("DOC_FID07_PRODUCT", "0")
	src := "|单线索成本|降低 80%\\+|\n"
	bad := "|עלות לליד|ירידה של|\n"
	rep := RunDocumentAckWithProduct(src, src, bad, "he", nil, BaselinePolicy())
	for _, h := range rep.Hits {
		if h.ID == idFID07 {
			t.Fatalf("kill-switch 生效时不应有 FID-07，实得 %+v", h)
		}
	}
}

// TestFID07StructuralNumbersNotFlagged 结构数字（锚点/编号）不得误报——
// 用一段含 Markdown 编号但数字齐全的源译对照，确认 missing 为空。
func TestFID07StructuralNumbersNotFlagged(t *testing.T) {
	src := strings.Join([]string{"### **0****6****  组织与岗位要求**", "费用 3,000 元", "编号 761"}, "\n")
	product := strings.Join([]string{"### **06** ארגון ודרישות תפקיד", "עלות 3,000 יואן", "מספר 761"}, "\n")
	rep := RunDocumentAckWithProduct(src, src, product, "he", nil, BaselinePolicy())
	for _, h := range rep.Hits {
		if h.ID == idFID07 {
			t.Fatalf("数字齐全的产物不应误报 FID-07：%+v", h)
		}
	}
}

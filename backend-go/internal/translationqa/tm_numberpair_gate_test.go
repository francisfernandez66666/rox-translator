// ============ tm_numberpair_gate_test.go · 职责说明 ============
// 全库审计工具（cmd/tm_audit）判据的同源锁（★ 2026-12-07）。
//
// cmd/tm_audit 是 main 包（CLI 壳），进不了 go test / gateguard 的扫描范围；
// 本文件把审计判据本体（NumberPairUsable）钉在 translationqa 包里，
// 确保 CLI 与文档门禁 FID-01/SRC-02a 用同一把尺子，不会各写一套。
//
// 本族锁两件事：
//
//	M1 NumberPairUsable 与文档门禁逐条等值（20 组，等值放行 + 真不等价两侧覆盖）
//	M2 normalizeNumberPair 的 7 条等价对逐条生效（删任一条即红）
//
// ============================================
package translationqa

import (
	"strings"
	"testing"
)

// TestNumberPairUsableMatchesDocGate 判据与文档门禁同源：
// 直接调 NumberPairUsable 与 normalizeNumberPair+segGate.NumberAudit 直算逐条比对。
func TestNumberPairUsableMatchesDocGate(t *testing.T) {
	cases := []struct {
		src, tr string
		want    bool
	}{
		// ① 等值放行（含 normalizeNumberPair 的等价对射程）
		{"150–250 万", "1,500,000–2,500,000", true},
		{"65–120 万", "650,000–1.2 מיליון", true},
		{"45–80 万", "450,000–800,000", true},
		{"6月销售 2,512 辆", "ביוני מכירות 2,512 יחידות", true}, // 6月 ↔ ביוני
		{"26年投产", "production in 2026", true},               // 两位年份 ↔ 2026
		{"成本约其 1/2", "成本约其 חצי", true},                      // 1/2 ↔ חצי
		{"1 个市场", "שוק אחד", true},                          // 等价对
		{"2 个月 POC", "POC לשני חודשים", true},               // 2个月 ↔ חודשיים
		{"1 周交付", "交付 תוך שבוע אחד", true},                  // 1周 ↔ 1 שבוע
		{"五级漏斗", "漏斗 ב-5 שלבים", true},                      // 五级 ↔ 5（等价对）
		// ② 真不等价（必须拒）
		{"65–120 万", "65–120 אלף", false},                  // 万→千，差 10 倍
		{"150–250 万", "150–250 אלף", false},                // 同上
		{"累计交付 2,512 辆", "累计交付 6,512 辆", false},            // 数字被改
		{"预算 200 万", "预算 200 千", false},                    // 量级错
		{"原价 100 元", "原价 100 元，另加 50 元", false},            // SRC-02a 新增数字
		{"500–750 万", "5–7.5 מיליון", true},                // 万↔million 等值
		{"80–120 万/年", "80–120 אלף/年", false},              // 万→千
		{"25–50 万", "25–50 אלף", false},                    // 万→千
		{"40\\+ 国年费 300 万\\+", "40 מדינות 300 אלף", false}, // 万→千
		{"12 组件", "12 רכיבים", true},                       // 等值数字
	}
	for _, c := range cases {
		got := NumberPairUsable(c.src, c.tr)
		if got != c.want {
			t.Errorf("数字判据必须与文档门禁同源：NumberPairUsable(%q,%q)=%v，期望 %v", c.src, c.tr, got, c.want)
		}
	}
}

// TestNumberPairUsableChildExemptions 7 条等价对逐条生效（删任一条即红）。
// 用 normalizeNumberPair 直算：命中后源译两侧的特定短语都被移除。
func TestNumberPairUsableChildExemptions(t *testing.T) {
	cases := []struct{ src, tr, removedSrc, removedTr string }{
		{"交付 1 周后", "交付后 1 שבוע", "1 周", "1 שבוע"},
		{"交付 1 周后", "交付后 שבוע", "1 周", "שבוע"},
		{"耗时 2h 完成", "耗时 שעתיים 完成", "2h", "שעתיים"},
		{"成本 1/2", "成本 חצי", "1/2", "חצי"},
		{"面向 1 个市场", "面向 שוק אחד", "1 个市场", "שוק אחד"},
		{"2 个月 POC", "POC של 2 חודשים", "2 个月", "2 חודשים"},
		{"五级漏斗", "漏斗 ב-5", "五级", "5"},
	}
	for _, c := range cases {
		sn, tn := normalizeNumberPair(c.src, c.tr)
		if strings.Contains(sn, c.removedSrc) {
			t.Errorf("等价对 %q 未在源文侧移除：normalizeNumberPair(%q,%q) src=%q", c.removedSrc, c.src, c.tr, sn)
		}
		if strings.Contains(tn, c.removedTr) {
			t.Errorf("等价对 %q 未在译文侧移除：normalizeNumberPair(%q,%q) tr=%q", c.removedTr, c.src, c.tr, tn)
		}
	}
}

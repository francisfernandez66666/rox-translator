// ============ tm_numberpair_gate_test.go · 职责说明 ============
// 全库审计工具（cmd/tm_audit）判据的同源锁（★ 2026-12-07）。
//
// cmd/tm_audit 是 main 包（CLI 壳），进不了 go test / gateguard 的扫描范围；
// 本文件把审计判据本体（NumberPairUsable）钉在 translationqa 包里，
// 确保 CLI 与文档门禁 FID-01/SRC-02a 用同一把尺子，不会各写一套。
//
// 本族锁两件事（★ 2026-12-16 方案 P2 撤除静态写法表后重钉口径）：
//
//	M1 NumberPairUsable 与文档门禁逐条等值（20 组）：数值/量级等值放行；写法等价
//	   （6月↔ביוני、1/2↔חצי、2个月↔חודשיים 等 7 条）规则层一律判缺失（严格口径），
//	   放行交给认领层回执（见 claims.go 的 NumberPairUsableWithClaims）。
//	M2 normalizeNumberPair 不再移除任何写法短语，只做结构归一（剥 * / P0）。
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
		// ① 数值/量级等值放行（确定性换算，规则层保留）
		{"150–250 万", "1,500,000–2,500,000", true},
		{"65–120 万", "650,000–1.2 מיליון", true},
		{"45–80 万", "450,000–800,000", true},
		{"500–750 万", "5–7.5 מיליון", true}, // 万↔million 等值
		{"12 组件", "12 רכיבים", true},        // 等值数字
		// ★ 写法等价（6月/26年/1/2/1个市场/2个月/1周/五级）规则层一律判缺失（严格口径）；
		//   放行交给认领层回执，不再靠静态补丁表。
		{"6月销售 2,512 辆", "ביוני מכירות 2,512 יחידות", false}, // 6月 写法
		{"26年投产", "production in 2026", false},               // 两位年份写法
		{"成本约其 1/2", "成本约其 חצי", false},                      // 1/2 写法
		{"1 个市场", "שוק אחד", false},                          // 写法等价
		{"2 个月 POC", "POC לשני חודשים", false},               // 2个月 写法
		{"1 周交付", "交付 תוך שבוע אחד", false},                  // 1周 写法
		{"五级漏斗", "漏斗 ב-5 שלבים", false},                      // 五级 写法
		// ② 真不等价（必须拒）
		{"65–120 万", "65–120 אלף", false},                  // 万→千，差 10 倍
		{"150–250 万", "150–250 אלף", false},                // 同上
		{"累计交付 2,512 辆", "累计交付 6,512 辆", false},            // 数字被改
		{"预算 200 万", "预算 200 千", false},                    // 量级错
		{"原价 100 元", "原价 100 元，另加 50 元", false},            // SRC-02a 新增数字
		{"80–120 万/年", "80–120 אלף/年", false},              // 万→千
		{"25–50 万", "25–50 אלף", false},                    // 万→千
		{"40\\+ 国年费 300 万\\+", "40 מדינות 300 אלף", false}, // 万→千
	}
	for _, c := range cases {
		got := NumberPairUsable(c.src, c.tr)
		if got != c.want {
			t.Errorf("数字判据必须与文档门禁同源：NumberPairUsable(%q,%q)=%v，期望 %v", c.src, c.tr, got, c.want)
		}
	}
}

// TestNumberPairUsableStructuralNormalization 结构归一锁：normalizeNumberPair 只剥
// Markdown 粗体碎片与 P0 标签（与语种/写法无关的确定性变形），**不再移除任何写法短语**
// （6月/1周/1/2/2个月/五级 等 7 条已撤除，改由认领层回执放行）。
// 删掉剥 * 或剥 P0 的分支会红；把任一写法短语特化分支加回来也会红。
func TestNumberPairUsableStructuralNormalization(t *testing.T) {
	// ① 结构归一必须生效。
	sn, tn := normalizeNumberPair("**5****\\.1", "P0 组件 **5****.1")
	if strings.Contains(sn, "*") || strings.Contains(tn, "*") {
		t.Errorf("Markdown 粗体碎片未被剥：src=%q tr=%q", sn, tn)
	}
	if strings.Contains(tn, "P0") {
		t.Errorf("P0 组件标签未被剥：tr=%q", tn)
	}
	// ② 写法短语必须原样保留（静态写法补丁已撤除）。
	for _, c := range []struct{ src, tr, keepSrc, keepTr string }{
		{"交付 1 周后", "交付后 1 שבוע", "1 周", "1 שבוע"},
		{"耗时 2h 完成", "耗时 שעתיים 完成", "2h", "שעתיים"},
		{"成本 1/2", "成本 חצי", "1/2", "חצי"},
		{"面向 1 个市场", "面向 שוק אחד", "1 个市场", "שוק אחד"},
		{"2 个月 POC", "POC של 2 חודשים", "2 个月", "2 חודשים"},
		{"五级漏斗", "漏斗 ב-5", "五级", "5"},
		{"6月投产", "production in June", "6月", "June"},
	} {
		sn, tn := normalizeNumberPair(c.src, c.tr)
		if !strings.Contains(sn, c.keepSrc) || !strings.Contains(tn, c.keepTr) {
			t.Errorf("写法短语不得被静态补丁移除（应交认领层）：(%q,%q) → src=%q tr=%q", c.src, c.tr, sn, tn)
		}
	}
}

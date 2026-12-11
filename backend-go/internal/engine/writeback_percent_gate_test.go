// ============ writeback_percent_gate_test.go · 写回表格 cell 尾部数字守恒（2026-12-10 方案 A2） ============
//
// 工单 148 seg26 真值取回后复现：逐段真值是 `ירידה של 80%\+`（模型照抄了源文的 Markdown
// 转义），而交付文件是 `ירידה של`——80%+ 整段消失。根因不是翻译，是交付前剥尾巴：
// `numericTail` 的数字族不认反斜杠 ⇒ `80%\+` 被判成符号残渣剥掉。
// 本族锁：带转义与不带转义的数字尾巴都逐字节保留；真残渣仍然被剥（反向对照）。
// =====================================================================================
package engine

import (
	"strings"
	"testing"
)

func TestWritebackKeepsCellTrailingPercent(t *testing.T) {
	src := "降低 80%\\+"
	for _, c := range []struct {
		name, in, want string
	}{
		{"模型照抄转义", "ירידה של 80%\\+", "ירידה של 80%\\+"},
		{"模型给裸加号", "ירידה של 80%+", "ירידה של 80%+"},
	} {
		got := deliveryTranslations("he", map[string]string{src: c.in})[src]
		if got != c.want {
			t.Errorf("%s：交付尾巴应逐字节保真 %q，实得 %q", c.name, c.want, got)
		}
	}
	// 反向对照：真残渣（`（） =；=-×；30`）仍必须剥，别为了数字把旧判据放塌。
	garbage := "Realized=…; () =；=-×；30"
	cleaned := stripTrailingSymbolGarbage(garbage)
	if strings.Contains(cleaned, "；=-×；30") {
		t.Fatalf("真残渣仍应被剥掉，实得 %q", cleaned)
	}
}

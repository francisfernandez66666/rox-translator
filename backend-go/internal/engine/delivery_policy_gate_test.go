// ============ delivery_policy_gate_test.go · 交付策略开关与 P1 警告（2026-12-10 方案 C2/D3） ============
//
// D3：客户说的"附录"是 AppendUntranslatedNotes 自动追加的说明节。开关关掉时只停追加，
// 不改译文、不假装未译出已译出；env 优先于库内配置，默认保持现状。
// C2：高频词漂移只升 P1 进警告面，绝不阻断交付——用显式 [P1] 前缀把级别写清。
//
// ============================================================================
package engine

import (
	"context"
	"os"
	"strings"
	"testing"

	"translator/internal/gate"
)

func TestDeliveryUntranslatedNotesSwitch(t *testing.T) {
	// 默认必须保持现状，不能因为本批改造偷偷改变现网交付形态。
	t.Setenv("DELIVERY_UNTRANSLATED_NOTES", "")
	if !(&Engine{}).deliveryUntranslatedNotesEnabled() {
		t.Fatal("默认应追加未译出说明节（交付策略不变）")
	}
	for _, off := range []string{"0", "off", "false", "NO"} {
		t.Setenv("DELIVERY_UNTRANSLATED_NOTES", off)
		if (&Engine{}).deliveryUntranslatedNotesEnabled() {
			t.Fatalf("env=%q 应关掉说明节", off)
		}
	}
	t.Setenv("DELIVERY_UNTRANSLATED_NOTES", "1")
	if !(&Engine{}).deliveryUntranslatedNotesEnabled() {
		t.Fatal("env=1 应显式打开说明节（覆盖关掉的档位）")
	}
}

// TestHighfreqConsistencyWarningIsP1Only 钉死 C2：漂移告警带 P1 级别且不改变译文。
func TestHighfreqConsistencyWarningIsP1Only(t *testing.T) {
	tbl := HighfreqTermTable{terms: []gate.TermRequirement{
		{Source: "底座", Target: "תשתית", FromHighfreq: true},
	}}
	ctx := withHighfreqTerms(context.Background(), tbl)
	src := "共享底座 + AI 底座 + 平台底座"
	// 只有 1 处用统一译法，另外 2 处漂移 ⇒ 后检出 P1 警告。
	translations := map[string]string{"he": "תשתית משותפת + רגלי AI + בסיס"}
	w := (&Engine{}).highfreqConsistencyCheck(ctx, "he", src, translations)
	if len(w) == 0 {
		t.Fatal("高频词漂移应出警告（P1 面），不能静默放过")
	}
	if !strings.Contains(strings.Join(w, "\n"), "[P1]") {
		t.Fatalf("警告必须显式标 [P1]，实得 %+v", w)
	}
	if translations["he"] != "תשתית משותפת + רגלי AI + בסיס" {
		t.Fatal("后检只读不改译文（P1 不阻断交付）")
	}
}

// TestDeliveryNotesSwitchGuardsBothMouths 结构锁：纯文案与图片两个追加口都必须过策略开关。
// 只测 helper 本身会放过"helper 对了但调用点没接"的假绿，所以这里现读源文件数调用点。
func TestDeliveryNotesSwitchGuardsBothMouths(t *testing.T) {
	b, err := os.ReadFile("file.go")
	if err != nil {
		t.Fatalf("读 file.go: %v", err)
	}
	src := stripGoCommentsForDelivery(string(b))
	if n := strings.Count(src, "if !e.deliveryUntranslatedNotesEnabled() {"); n != 2 {
		t.Fatalf("未译出说明节两个交付口都必须过策略开关，实得 %d 处", n)
	}
}

// TestHighfreqFirstPassInjection 钉死 C1b：首翻提示词注入硬措辞且无备选，kill-switch 逐字回退。
func TestHighfreqFirstPassInjection(t *testing.T) {
	tbl := HighfreqTermTable{terms: []gate.TermRequirement{
		{Source: "底座", Target: "תשתית", FromHighfreq: true},
	}}
	ctx := withHighfreqTerms(context.Background(), tbl)
	note := firstPassHighfreqNote(ctx)
	if !strings.Contains(note, "必须始终使用同一译法") || !strings.Contains(note, "底座 → תשתית") {
		t.Fatalf("首翻提示词缺硬统一要求：%q", note)
	}
	if strings.Contains(note, "或") || strings.Contains(note, "建议") {
		t.Fatalf("首翻不给备选/建议措辞（分叉就是这么来的）：%q", note)
	}
	t.Setenv("DOC_HIGHFREQ_FIRST", "0")
	if got := firstPassHighfreqNote(ctx); got != "" {
		t.Fatalf("kill-switch 后首翻注入应逐字为空，实得 %q", got)
	}
}

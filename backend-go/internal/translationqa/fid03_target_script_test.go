// ============ fid03_target_script_test.go · 职责说明 ============
// 工单162（2026-12-16）C 条锁：文档门禁 FID-03 的字符占比分子从"任意体系字母都算已翻译"
// 改为"只计目标语对应书写体系的字母"。旧口径让 en 目标语译成希伯来语时占比照样高而放行。
// 夹具按【目标书写体系 / 外来书写体系】组织，体系映射复用 textscript（不另立 lang 表）。
// ============================================
package translationqa

import "testing"

// TestFID03TargetScriptRatio 反向：拉丁体系目标语收到外来体系译文 ⇒ 低占比触发 FID-03；
// 另一组不同目标体系（西里尔）同样按体系计算。正向：en/ru/he 各自正常译文不得回归。
func TestFID03TargetScriptRatio(t *testing.T) {
	const src = "快速试错并复盘季度进展" // 去标记后 11 个汉字，超过 srcLen<8 的不适用门槛
	reverse := []struct {
		name, target, tr string
	}{
		{"拉丁目标←希伯来外来", "en", "POC ניסיונות וטעויות מהירים"},
		{"西里尔目标←希伯来外来", "ru", "кв ניסיונות וטעויות מהירים"},
	}
	for _, c := range reverse {
		t.Run(c.name, func(t *testing.T) {
			ratio := translatedCharRatio(src, c.tr, c.target)
			if ratio < 0 || ratio >= 0.60 {
				t.Errorf("跨体系串语应触发 FID-03：target=%s ratio=%.2f tr=%q", c.target, ratio, c.tr)
			}
		})
	}
	forward := []struct{ name, src, target, tr string }{
		{"拉丁目标正常译文", src, "en", "Rapid trial and error and quarterly review"},
		{"西里尔目标正常译文", src, "ru", "Быстрые пробы и ошибки за квартал"},
		{"希伯来目标正常译文", src, "he", "ניסיונות וטעויות מהירים וסקירה רבעונית"},
		// 阿拉伯数字是各体系通用数字语言，不得进分母压低占比造成假阳性。
		{"带数字的源行正常译文", "2024" + src + "650,000–1,200,000", "en", "In 2024, rapid trial and error and quarterly review, 650,000–1,200,000"},
	}
	for _, c := range forward {
		t.Run(c.name, func(t *testing.T) {
			ratio := translatedCharRatio(c.src, c.tr, c.target)
			if ratio >= 0 && ratio < 0.60 {
				t.Errorf("正常译文不得触发 FID-03：target=%s ratio=%.2f tr=%q", c.target, ratio, c.tr)
			}
		})
	}
}

// TestFID03DigitsNeverInDenominator 用户口径（2026-12-16）：阿拉伯数字是所有国家通用的
// 数字语言，既不算目标语"已译字符"、也不得进分母。两行源文的字母完全相同，只差数字，
// 占比必须逐位相等——否则带数字的源行会被系统性压低占比、误触 FID-03。
func TestFID03DigitsNeverInDenominator(t *testing.T) {
	const letters = "快速试错并复盘季度进展"
	const tr = "Rapid trial and error and quarterly review"
	plain := translatedCharRatio(letters, tr, "en")
	numeric := translatedCharRatio("2024"+letters+"650,000–1,200,000", tr, "en")
	if plain != numeric {
		t.Errorf("阿拉伯数字进入 FID-03 分母：无数字 %.4f vs 带数字 %.4f", plain, numeric)
	}
}

// TestFID03TargetScriptReport 报告级锁：调用点确实把 lang 传进来了（不是只改了函数签名）。
func TestFID03TargetScriptReport(t *testing.T) {
	src := "快速试错并复盘季度进展"
	tr := "POC ניסיונות וטעויות מהירים"
	r := RunDocument(src, tr, "en")
	found := false
	for _, h := range r.Hits {
		if h.ID == idFID03 {
			found = true
		}
	}
	if !found {
		t.Errorf("en 目标语的跨体系串语行必须命中 FID-03，实得 hits=%v", r.Hits)
	}
}

// TestFID03TargetScriptGuardOffRollback 开关 DOC_FID03_TARGET_SCRIPT=0 逐字节回退：
// 旧口径任意体系字母都算已翻译，同一串语行的占比不再触发 FID-03。
func TestFID03TargetScriptGuardOffRollback(t *testing.T) {
	t.Setenv("DOC_FID03_TARGET_SCRIPT", "0")
	src := "快速试错并复盘季度进展"
	tr := "POC ניסיונות וטעויות מהירים"
	if ratio := translatedCharRatio(src, tr, "en"); ratio < 0 || ratio < 0.60 {
		t.Errorf("关档应回到旧口径（占比高、不触发 FID-03），实得 %.2f", ratio)
	}
}

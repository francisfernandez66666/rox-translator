// ============ script_consistency_unified_test.go · 职责说明 ============
// 工单162（2026-12-16）脚本污染闭环 A 条的判据锁：ScriptConsistent 删除
// "拉丁体系目标语整类提前返回"后，所有已知语种统一走 textscript.TargetConsistency
// 同一把尺。夹具按【目标书写体系 / 外来书写体系】维度组织，判据里不含任何具体语种
// 字面量（U5 反针对性）——换一个新语种只要 LangToScript 有映射就自动受保护。
// ============================================
package gate

import "testing"

// TestScriptConsistentCrossScriptPollution 跨体系串语必拦：至少两组不同目标体系，
// 译文主体为另一体系的字母簇即判不纯。拉丁体系目标语是本批核心回归
// （工单162：en 段拿到 he 译文，旧码整类放行）。
func TestScriptConsistentCrossScriptPollution(t *testing.T) {
	cases := []struct {
		name, src, target, translation string
	}{
		{"拉丁目标←希伯来外来", "2 个月 POC，快速试错", "en", "2 חודשים POC, ניסיונות וטעויות מהירים"},
		{"拉丁目标←西里尔外来", "通过渠道投放", "en", "Через канал"},
		{"西里尔目标←韩文外来", "通过渠道投放", "ru", "Через 신호 канал"},
		{"阿拉伯目标←希腊外来", "通过渠道投放", "ar", "Μέσω καναλιού"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if ScriptConsistent(c.target, c.src, c.translation) {
				t.Errorf("跨体系串语必须判不纯：目标体系=%s 译文=%q", c.target, c.translation)
			}
		})
	}
}

// TestScriptConsistentSameScriptWithLatinBrand 同体系正常译文 + 拉丁品牌词必放行：
// 品牌/技术词的拉丁白名单是 TargetConsistency 内部通用规则（对任何目标语都合法），
// 删掉整类提前返回不得误杀品牌名。四组覆盖四个不同目标体系。
func TestScriptConsistentSameScriptWithLatinBrand(t *testing.T) {
	cases := []struct{ name, src, target, translation string }{
		{"拉丁目标+品牌", "通过 Facebook 投放渠道", "en", "Through Facebook channel"},
		{"西里尔目标+品牌", "通过 Facebook 投放渠道", "ru", "Через Facebook канал"},
		{"希伯来目标+品牌", "通过 Facebook 投放渠道", "he", "דרך Facebook פרסום"},
		{"汉字目标+品牌", "通过 Facebook 投放渠道", "zh", "通过 Facebook 渠道投放"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !ScriptConsistent(c.target, c.src, c.translation) {
				t.Errorf("同体系正常译文+拉丁品牌词不得误杀：目标体系=%s 译文=%q", c.target, c.translation)
			}
		})
	}
}

// TestScriptConsistentFailSoft 与语种无关的三档 fail-soft 不回归：
// 脚本中立格（两侧纯拉丁/数字）、未知语种（映射缺）、空译文（交给别的判据）。
func TestScriptConsistentFailSoft(t *testing.T) {
	for _, c := range []struct{ src, translation string }{
		{"650,000–1,200,000<br>", "650,000–1,200,000<br>"},
		{"SaaS", "SaaS"},
		// tv12 数字格：中文源有汉字、译文只有数字与 <br> 标签字母 ⇒ 无从判纯度，不得误杀。
		{"65–120 万<br>", "650,000–1,200,000<br>"},
		{"25–50 万", "250,000–500,000"},
	} {
		if !ScriptConsistent("en", c.src, c.translation) {
			t.Errorf("脚本中立格不得判不纯：src=%q tr=%q", c.src, c.translation)
		}
	}
	if !ScriptConsistent("xx", "通过渠道投放", "anything") {
		t.Error("未知语种必须 fail-soft 放行（缺映射不误杀）")
	}
	if !ScriptConsistent("en", "通过渠道投放", "") {
		t.Error("空译文必须 fail-soft 放行（交给别的判据）")
	}
}

// TestScriptConsistentGuardOffRollback 开关 SCRIPT_CONSISTENCY_GUARD=0 的逐字节回退锁：
// 只恢复拉丁体系目标语的旧提前返回；其它体系目标语不受开关影响，仍照判。
func TestScriptConsistentGuardOffRollback(t *testing.T) {
	t.Setenv("SCRIPT_CONSISTENCY_GUARD", "0")
	if !ScriptConsistent("en", "2 个月 POC，快速试错", "2 חודשים POC") {
		t.Error("关档应恢复旧的拉丁体系整类放行分支")
	}
	if ScriptConsistent("he", "通过渠道投放", "Через канал") {
		t.Error("关档只回退拉丁体系早退，其它体系目标语仍须拦截跨体系串语")
	}
}

// TestScriptConsistentCheck11Wiring 接线锁：检查 11（RunWithTerms）随唯一出口自动覆盖
// 拉丁体系目标语；首跑/发版恢复/孤儿补偿三入口共用这条链，无独立旁路（方案 E 条回归锁）。
func TestScriptConsistentCheck11Wiring(t *testing.T) {
	g := RunWithTerms("2 个月 POC，快速试错", "en", "2 חודשים POC, ניסיונות וטעויות מהירים", nil)
	if g.Pass {
		t.Fatalf("跨体系串语不得过检查 11：checks=%v", g.Checks)
	}
	found := false
	for _, ck := range g.Checks {
		if ck.Name == CheckScriptConsistency && !ck.Pass {
			found = true
		}
	}
	if !found {
		t.Errorf("必须点名「%s」失败项，实得 %v", CheckScriptConsistency, g.Checks)
	}
}

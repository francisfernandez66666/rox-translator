// ============ gate_393HJ_test.go · 工单 T202612162352393HJ 警告与未译根因治理 ============
// 钉住四条改法：A 认领降级原因可见（三处 Hit）、B FID-03 按源文可译内容占比判适用域
// （含 12-16 脚本污染护栏反证）、C FID-04 文案带值、D DEL-01 英文注入泄漏短语。
// ============================================
package translationqa

import (
	"errors"
	"strings"
	"testing"
)

// TestFID03ApplicableByHanShare 适用域按"源文汉字占字母总数比"判，不是"有无汉字"。
// 混合标签格源文有 4 个汉字，旧判据只问有无 CJK 仍会被 P0 判死——本表专钉这一档。
func TestFID03ApplicableByHanShare(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want bool
	}{
		{"纯拉丁品牌格", "Facebook Graph API", false},
		{"纯拉丁短品牌格", "LinkedIn API", false},
		{"混合标签格", "FB / IG / X / WhatsApp 官方账号", false},
		{"混合品牌套件格", "国际 CRM 套件（Salesforce Einstein / HubSpot AI）", false},
		{"真中文句段", "快速试错并复盘季度进展", true},
		{"标记包裹的中文句段", "**快速试错并复盘季度进展**", true},
		{"无字母数字格", "——……", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := fid03Applicable(c.src); got != c.want {
				t.Errorf("fid03Applicable(%q)=%v，期望 %v", c.src, got, c.want)
			}
		})
	}
	// 阈值可调且钳在 0–1；关档整体回退（所有格都过 FID-03）。
	t.Setenv("FID03_MIN_HAN_SHARE", "0.9")
	if !fid03Applicable("快速试错并复盘季度进展") {
		t.Error("阈值抬到 0.9 后纯中文句段应仍适用（share=1.0）")
	}
	if fid03Applicable("中文中文中文 ABCDE") {
		t.Error("阈值 0.9 下 share≈0.55 的格不应适用（反证锁：阈值确实生效）")
	}
	t.Setenv("FID03_MIN_HAN_SHARE", "2")
	if got := fid03MinHanShare(); got != 1 {
		t.Errorf("阈值必须钳在 1，实得 %v", got)
	}
	t.Setenv("FID03_SOURCE_CJK_GATE", "0")
	if !fid03Applicable("Facebook Graph API") {
		t.Error("关档应逐字节回到改前：品牌格也过 FID-03")
	}
}

// TestFID03BrandCellsExemptChineseStillBlocked 三档反证：
// ①② 品牌格与混合标签格不再被 FID-03 判 P0；③ 中文稿译成纯拉丁仍触发（12-16 护栏保住）。
func TestFID03BrandCellsExemptChineseStillBlocked(t *testing.T) {
	noFID03 := func(src, tr string) {
		t.Helper()
		r := RunDocument(src, tr, "he")
		for _, h := range r.Hits {
			if h.ID == idFID03 {
				t.Fatalf("品牌/标签格不应命中 FID-03：src=%q hits=%+v", src, r.Hits)
			}
		}
	}
	noFID03("Facebook Graph API", "Facebook Graph API")
	noFID03("LinkedIn API", "LinkedIn API")
	noFID03("FB / IG / X / WhatsApp 官方账号", "FB / IG / X / WhatsApp חשבונות רשמיים")

	// ③ 真中文句段译成纯拉丁（he 目标，目标体系字母 0）⇒ 必须仍 P0。
	src := "快速试错并复盘季度进展"
	tr := "Rapid trial and error and quarterly review"
	found := false
	for _, h := range RunDocument(src, tr, "he").Hits {
		if h.ID == idFID03 && h.Severity == "P0" {
			found = true
		}
	}
	if !found {
		t.Fatal("中文稿译成纯拉丁必须仍被 FID-03 判 P0（12-16 脚本污染护栏）")
	}
}

// TestFID04DetailCarriesValues C 条：文案带区间/源文字数/超界方向，标定区间本身不动。
func TestFID04DetailCarriesValues(t *testing.T) {
	src := strings.Repeat("市", 40)
	high := fid04Detail(src, 6.25, []float64{2, 5.5})
	for _, want := range []string{"[2.0,5.5]", "源文汉字 40", "高于上界"} {
		if !strings.Contains(high, want) {
			t.Errorf("高档文案缺 %q：%q", want, high)
		}
	}
	low := fid04Detail(src, 1.2, []float64{2, 5.5})
	if !strings.Contains(low, "低于下界") {
		t.Errorf("低档文案缺方向：%q", low)
	}
	// 配置缺档时退回旧文案，不猜一个数字误导排障。
	if got := fid04Detail(src, 6.25, nil); strings.Contains(got, "源文汉字") {
		t.Errorf("区间缺档不应带值：%q", got)
	}
	// 报告级：P1 文案确实带值（不是只改了辅助函数没接线）。
	longSrc := strings.Repeat("市", 40)
	longTr := strings.Repeat("א", 300)
	found := false
	for _, h := range RunDocument(longSrc, longTr, "he").Hits {
		if h.ID == idFID04 && h.Severity == "P1" && strings.Contains(h.Detail, "源文汉字 40") {
			found = true
		}
	}
	if !found {
		t.Error("FID-04 报告文案未带源文汉字数（接线点漏改）")
	}
}

// TestDEL01EnglishGlossaryLeak D 条：英文注入泄漏句必须命中 P0，沿用"译文含而源文不含"。
func TestDEL01EnglishGlossaryLeak(t *testing.T) {
	src := "常规正文内容，按季度复盘。"
	for _, phrase := range []string{
		"These items come from a system terminology document",
		"A reference glossary was cross-checked",
		"ignore any entry that does not fit the context",
	} {
		t.Run(phrase[:20], func(t *testing.T) {
			r := RunDocument(src, "Regular quarterly review. "+phrase+".", "en")
			found := false
			for _, h := range r.Hits {
				if h.ID == idDEL01 && h.Severity == "P0" && strings.Contains(h.Detail, phrase) {
					found = true
				}
			}
			if !found {
				t.Fatalf("英文术语表指令泄漏必须命中 DEL-01 P0：%q hits=%+v", phrase, r.Hits)
			}
		})
	}
	// 源文本来就有这句时不算泄漏（客户自己的内容不能被判成内部指令）。
	r := RunDocument(src+" These items come from a system terminology document",
		src+" These items come from a system terminology document", "en")
	for _, h := range r.Hits {
		if h.ID == idDEL01 && strings.Contains(h.Detail, "system terminology document") {
			t.Fatalf("源文同句时不得命中 DEL-01：%+v", r.Hits)
		}
	}
}

// TestInternalLeakPhrasesFrozenList A′ 条（工单 EE8）：锁死 internalLeakPhrases 恰好 8 条（5 中文 + 3 英文）。
//
// ★ 三条英文 glossary 注入骨架是 12-17 工单 393HJ D 条加进去的文档级兜底，它们确实是系统骨架句，
// 不是客户写法白名单；但**不许再往里加第 4 条**。新的指令回显泄漏一律走 engine 侧
// glossaryNoteEchoSkeleton 扩语料（改法一），在采纳前抓住，而不是靠文档级短语清单救火——
// 那等于"教门禁学专门用法"（12-16 裁示）。本锁只钉长度与三条英文项，零行为变化。
func TestInternalLeakPhrasesFrozenList(t *testing.T) {
	if len(internalLeakPhrases) != 8 {
		t.Fatalf("internalLeakPhrases 必须恰好 8 条（5 中文 + 3 英文），实得 %d 条：%v",
			len(internalLeakPhrases), internalLeakPhrases)
	}
	wantEN := []string{
		"These items come from a system terminology document",
		"A reference glossary was cross-checked",
		"ignore any entry that does not fit the context",
	}
	for _, phrase := range wantEN {
		found := false
		for _, got := range internalLeakPhrases {
			if got == phrase {
				found = true
			}
		}
		if !found {
			t.Fatalf("英文骨架项 %q 不得被移除（文档级兜底仍需要）", phrase)
		}
	}
	// 前 5 条必须是中文原始清单（顺序也锁，防有人悄悄换成英文骨架）。
	wantCN := []string{"未译出内容", "上游未返回", "模型多轮", "请求作画", "待人工补译"}
	for i, want := range wantCN {
		if internalLeakPhrases[i] != want {
			t.Errorf("第 %d 条中文短语被改动：期望 %q，实得 %q", i, want, internalLeakPhrases[i])
		}
	}
}

// TestDegradeReasonVisibleInHits A 条：三处降级 Hit 都要带原因档位，兼容壳逐字不变。
func TestDegradeReasonVisibleInHits(t *testing.T) {
	if got := degradedDetail("FID-01", []string{"7"}); got != "数字语义认领未判定：FID-01(7)" {
		t.Errorf("兼容壳文案被改：%q", got)
	}
	if got := claimDegradeReason(errors.New("429 quota exceeded")); got != "quota_exceeded" {
		t.Errorf("限流错误应归 quota_exceeded，实得 %q", got)
	}
	if got := claimDegradeReason(errors.New("认领取键失败: no key")); got != "key_unavailable" {
		t.Errorf("取键失败应归 key_unavailable，实得 %q", got)
	}
	if got := claimDegradeReason(errors.New("认领模型调用失败: timeout")); got != "model_call_failed" {
		t.Errorf("其余错误应归 model_call_failed，实得 %q", got)
	}

	// 生产入口：resolver 报限流 ⇒ FID-01 仍 P1，但 Detail 带档位、Action 换成可执行的复核话术。
	rep := RunDocumentAckWithClaims(claimCtx(), "7月上线", "July launch", "", "en",
		nil, BaselinePolicy(), &fakeResolver{err: errors.New("429 quota exceeded")})
	found := false
	for _, h := range rep.Hits {
		if h.ID == idFID01 && h.Severity == "P1" {
			found = true
			if !strings.Contains(h.Detail, "未判定原因：quota_exceeded") {
				t.Errorf("降级 Hit 未带原因档位：%q", h.Detail)
			}
			if !strings.Contains(h.Action, "复核认领判据可用性") {
				t.Errorf("降级 Hit 的 Action 未改：%q", h.Action)
			}
		}
		if h.ID == idFID01 && h.Severity == "P0" {
			t.Errorf("默认 warn 档不得把未判定升 P0：%+v", h)
		}
	}
	if !found {
		t.Fatalf("限流时应出 FID-01 P1：%+v", rep.Hits)
	}

	// resolver 未注入 ⇒ 档位 resolver_unavailable（方案的三档只覆盖 err，这一档单独钉）。
	d := &claimDeps{ctx: claimCtx(), resolver: nil}
	d.reconcileMissing("7月", "July", "en", []string{"7"})
	if d.lastDegradeReason != "resolver_unavailable" {
		t.Errorf("未注入 resolver 的档位错：%q", d.lastDegradeReason)
	}
}

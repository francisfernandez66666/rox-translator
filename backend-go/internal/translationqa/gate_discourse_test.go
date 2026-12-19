// ============ gate_discourse_test.go · 话语开头 P1 观测的机械锁（2026-12-19 工单 E2N）============
// 钉住 D 条：译文出现源文没有的话语开头（Please note that…）⇒ DEL-04 P1、不阻断；
// 源文含对应提示语、或话语开头不在句首、或关档 ⇒ 零命中。
// ============================================
package translationqa

import "testing"

// TestDiscoursePrefaceP1NotBlock D1：话语开头 P1 命中且非 BLOCK。
func TestDiscoursePrefaceP1NotBlock(t *testing.T) {
	r := RunDocumentAck("The team built a CRM.", "Please note that the team built a CRM.", "en", nil)
	hit := false
	for _, h := range r.Hits {
		if h.ID == idDEL04 {
			hit = true
			if h.Severity != "P1" {
				t.Errorf("DEL-04 必须 P1，实得 %s", h.Severity)
			}
		}
		if h.ID != idDEL04 && h.Severity == "P0" {
			t.Errorf("话语开头不该引出别的 P0：%+v", h)
		}
	}
	if !hit {
		t.Errorf("话语开头未命中 DEL-04：%+v", r.Hits)
	}
	if r.State == "BLOCK" {
		t.Errorf("P1 观测不得阻断交付，实得 %s", r.State)
	}
}

// TestDiscoursePrefaceNoFalsePositive D2：源文有提示语 / 非句首 / 关档 ⇒ 零命中。
func TestDiscoursePrefaceNoFalsePositive(t *testing.T) {
	cases := []struct {
		name, src, tr, lang string
	}{
		{"源文有注意", "请注意团队搭建了 CRM", "Please note that the team built a CRM", "zh"},
		{"源文有 note that", "note that this matters", "Note that this matters", "en"},
		{"非句首", "plain text", "Text with please note that inside", "en"},
		{"正常译文", "plain text", "A plain translation", "en"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := RunDocumentAck(c.src, c.tr, c.lang, nil)
			for _, h := range r.Hits {
				if h.ID == idDEL04 {
					t.Errorf("不该命中 DEL-04：%q ⇒ %q（%s）", c.src, c.tr, h.Detail)
				}
			}
		})
	}
}

// TestDiscoursePrefaceKillSwitch D2 补充：关档整条不跑。
func TestDiscoursePrefaceKillSwitch(t *testing.T) {
	t.Setenv("DOC_DISCOURSE_PREFACE_OBSERVE", "0")
	if docDiscourseObserveEnabled() {
		t.Fatal("关档后 docDiscourseObserveEnabled 应为 false")
	}
	r := RunDocumentAck("plain", "Please note that plain", "en", nil)
	for _, h := range r.Hits {
		if h.ID == idDEL04 {
			t.Errorf("关档后不得命中 DEL-04：%+v", h)
		}
	}
}

// ============ engine_purity_note_test.go · 提示词纯度尾注的机械锁（2026-12-19 工单 E2N）============
// 钉住 D 条：purityInstructionNote 中英两支都含「禁话语开头」约束句；
// 提示词改动无 kill-switch（B4 缓存前缀一次性换档），测试不得写成"关档回退"。
// ============================================
package engine

import (
	"os"
	"strings"
	"testing"
)

// TestPurityInstructionForbidsPreface D3：中英两支提示词都含新约束句。
func TestPurityInstructionForbidsPreface(t *testing.T) {
	en := purityInstructionNote("en")
	zh := purityInstructionNote("zh")
	wantEn := "Do not add prefaces, discourse openers, or explanatory sentences that are not present in the source."
	wantZh := "不得添加源文没有的开场白、提示性开头语或解释句。"
	if !strings.Contains(en, wantEn) {
		t.Errorf("英文支缺话语开头约束：%q", en)
	}
	if !strings.Contains(zh, wantZh) {
		t.Errorf("中文支缺话语开头约束：%q", zh)
	}
	// 两支都保留原有「不复述原文」约束（不因新增而丢失）。
	if !strings.Contains(en, "Do not reproduce the source text") || !strings.Contains(zh, "不得复述原文") {
		t.Error("新约束不得覆盖原有抗回声约束")
	}
}

// TestPurityNoteNoSwitchAnchor D3 补充：源码锚点——提示词改动无开关，
// 与 DEL-04 判据开关（DOC_DISCOURSE_PREFACE_OBSERVE，在 gate.go）分离。
func TestPurityNoteNoSwitchAnchor(t *testing.T) {
	b, err := os.ReadFile("engine.go")
	if err != nil {
		t.Fatalf("读 engine.go: %v", err)
	}
	s := string(b)
	start := strings.Index(s, "func purityInstructionNote(")
	if start < 0 {
		t.Fatal("找不到 purityInstructionNote")
	}
	next := strings.Index(s[start:], "\nfunc ")
	if next < 0 {
		next = len(s) - start
	}
	body := s[start : start+next]
	if strings.Contains(body, "Getenv") {
		t.Error("purityInstructionNote 不得自带开关（提示词改动走 B4 缓存前缀一次性换档）")
	}
}

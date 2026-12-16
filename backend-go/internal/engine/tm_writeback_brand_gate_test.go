// ============ engine/tm_writeback_brand_gate_test.go · 职责说明 ============
// 译文记忆写回前的品牌自锁（2026-12-09 工单 T20261209095528FK5 批）。
// 钉住两件事：音译写法不许写进记忆（下一单直出会复现驳回）；
// 两个写回点仍统一走 tmWriteUsable，开关只退新增腿、不删既有数字判据。
// =============================================
package engine

import (
	"os"
	"strings"
	"testing"

	"translator/internal/translationqa"
)

// TestTMWriteBackRejectsBrandTransliteration 正向：字面写法放行且数字判据仍在。
// 反向：音译写法必须拒绝；关 TM_BRAND_GUARD 后只退品牌腿。
func TestTMWriteBackRejectsBrandTransliteration(t *testing.T) {
	p := translationqa.BaselinePolicy()
	src := "通用智能体平台 （Coze / Dify 等 30,000+）"
	if translationqa.BrandVerbatimUsable(src, "平台 (קוז / דיפיי) 30,000+", "he", p) {
		t.Fatal("音译写法未被写库判据拒绝")
	}
	if !translationqa.BrandVerbatimUsable(src, "平台 (Coze / Dify) 30,000+", "he", p) {
		t.Fatal("字面写法应放行")
	}
	if !tmBrandGuardEnabled() {
		t.Fatal("TM_BRAND_GUARD 默认应为开")
	}
	t.Setenv("TM_BRAND_GUARD", "0")
	if tmBrandGuardEnabled() {
		t.Fatal("TM_BRAND_GUARD=0 未生效")
	}
}

// TestTMWriteBackBrandGuardAllCallSites 正向：两处 tmStore 仍走 tmWriteUsable。
// 反向：tmWriteUsable 里必须同时有数字判据与品牌判据，少一条即红。
func TestTMWriteBackBrandGuardAllCallSites(t *testing.T) {
	b, err := os.ReadFile("engine.go")
	if err != nil {
		t.Fatalf("读取 engine.go 失败：%v", err)
	}
	src := string(b)
	if n := strings.Count(src, "e.tmWriteUsable("); n < 2 {
		t.Fatalf("写回点至少 2 处走 tmWriteUsable，实得 %d", n)
	}
	body, err := os.ReadFile("instruction_echo.go")
	if err != nil {
		t.Fatalf("读取 instruction_echo.go 失败：%v", err)
	}
	fn := string(body)
	for _, anchor := range []string{
		"translationqa.NumberPairUsableWithClaims(ctx, src, out, targetLang, e.NumberClaims)",
		"translationqa.BrandVerbatimUsable(src, out, targetLang",
		"tmBrandGuardEnabled()",
	} {
		if !strings.Contains(fn, anchor) {
			t.Errorf("tmWriteUsable 缺少判据 %q", anchor)
		}
	}
}

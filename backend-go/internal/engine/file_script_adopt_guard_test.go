// ============ file_script_adopt_guard_test.go · 职责说明 ============
// 工单162（2026-12-16）B 条采纳链锁：fileTranslationRejectReason 在骨架判据之后、
// echo 应急档之前调 gate.ScriptConsistent，堵住「不过闸门」的写入点
// （KB 命中预填 / identity 预填 / 极简补译 / 文档门禁定点重译候选采纳）
// 拿到跨体系串语候选的漏洞。原因码与采纳布尔同源，避免两把尺子。
// ============================================
package engine

import (
	"context"
	"testing"
)

// TestFileScriptAdoptGuardRejectsForeignScript 拉丁体系目标语收到其它体系译文必须拒
// （核心回归）；其它目标体系同样一视同仁；正常译文 + 拉丁品牌词不得误杀。
func TestFileScriptAdoptGuardRejectsForeignScript(t *testing.T) {
	e := &Engine{}
	ctx := context.Background()
	cases := []struct {
		name, src, out, target, wantReason string
	}{
		{"拉丁目标←希伯来串语", "2 个月 POC，快速试错", "2 חודשים POC, ניסיונות וטעויות מהירים", "en", usabilityForeignScriptInTarget},
		{"西里尔目标←韩文串语", "通过渠道投放", "Через 신호 канал", "ru", usabilityForeignScriptInTarget},
		{"拉丁目标正常英文", "2 个月 POC，快速试错", "2 months POC, rapid trial and error", "en", ""},
		{"希伯来目标正常译文", "通过渠道投放", "דרך ערוץ פרסום", "he", ""},
		{"拉丁目标品牌词保留", "通过 Facebook 投放渠道", "Through Facebook channel", "en", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := e.fileTranslationRejectReason(ctx, c.src, c.out, c.target)
			if got != c.wantReason {
				t.Errorf("原因码=%q，期望 %q", got, c.wantReason)
			}
			if usable := e.fileTranslationUsable(ctx, c.src, c.out, c.target); usable != (c.wantReason == "") {
				t.Errorf("采纳布尔=%v 与原因码 %q 不一致（诊断与采纳两把尺子？）", usable, c.wantReason)
			}
		})
	}
}

// TestFileScriptAdoptGuardOffRollback 开关 FILE_SCRIPT_ADOPT_GUARD=0 逐字节回退：
// 不再插入该判据，串语候选的采纳结论与旧码一致（放行）。
func TestFileScriptAdoptGuardOffRollback(t *testing.T) {
	t.Setenv("FILE_SCRIPT_ADOPT_GUARD", "0")
	e := &Engine{}
	if got := e.fileTranslationRejectReason(context.Background(),
		"2 个月 POC，快速试错", "2 חודשים POC, ניסיונות וטעויות מהירים", "en"); got != "" {
		t.Errorf("关档后不得再插脚本判据，实得原因码 %q", got)
	}
}

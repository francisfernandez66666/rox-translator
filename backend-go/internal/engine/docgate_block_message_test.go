// ============ docgate_block_message_test.go · 职责说明 ============
// ★ 2026-12-04 E1 锁：文档门禁的拒绝串只许出现**一次**「文档门禁阻断」。
//
// 缺陷现场（工单 T20261202163403KCP 的 rejection_reason）：
//
//	ROX … 副本.md: 文档门禁阻断：希伯来语 文档门禁阻断 STR-04@55：枚举序号 源=[④] 译=[]
//
// 同一个词出现两次，原因是 `docGateBlockMessage` 返回的那一串**自己已含**标记词，
// 而 `file.go` 又给它拼了一次前缀。客户读到的是一句自我重复的话，像系统坏了。
//
// 本文件两层判据，缺一不可：
//  1. 行为层：`docGateBlockMessage` 从警告列表里取出的串，标记词**恰好 1 次**；
//     同时保留正向对照——它**仍然能命中**（防负向锁把整单阻断功能一起删掉，C3b 的要求）。
//  2. 源码层：`file.go` 的拒绝分支必须写 `Error: block`，不许再拼 `"文档门禁阻断：" + block`。
//     只看行为层的话，"前缀拼在别处"仍可能复发。
//
// ========================================
package engine

import (
	"strings"
	"testing"
)

// TestDocGateBlockMessageSingleMarker 标记词恰好出现一次，且仍能被识别（正向对照）。
func TestDocGateBlockMessageSingleMarker(t *testing.T) {
	warnings := []string{
		"希伯来语 译文未通过质量校验(目标语言合理)",
		"希伯来语 文档门禁阻断（第 55 段）：枚举序号 源=[④] 译=[]",
	}
	block := docGateBlockMessage(warnings)
	if block == "" {
		t.Fatal("正向对照失败：文档门禁阻断警告必须仍能被 docGateBlockMessage 找到（否则整单阻断功能被删掉了）")
	}
	if n := strings.Count(block, "文档门禁阻断"); n != 1 {
		t.Fatalf("拒绝串里「文档门禁阻断」必须恰好 1 次，实得 %d 次：%q", n, block)
	}
}

// TestDocGateBlockMessageIgnoresWarnings 只有 P1 警告时不许阻断（防"见警告就拒"）。
func TestDocGateBlockMessageIgnoresWarnings(t *testing.T) {
	if got := docGateBlockMessage([]string{"希伯来语 文档门禁警告（第 3 段）：术语覆盖率偏低"}); got != "" {
		t.Fatalf("只有警告没有阻断时 docGateBlockMessage 必须回空串，实得 %q", got)
	}
}

// TestFileDeliveryBlockReturnsBlockAsIs 源码层：file.go 的拒绝分支直接把 block 交出去。
func TestFileDeliveryBlockReturnsBlockAsIs(t *testing.T) {
	src := dropGoComments(readEngineSource(t, "file.go"))
	// 正向：正确形态在位。
	if !strings.Contains(src, "return &FileTranslateResult{Skill: \"translation\", Error: block}") {
		t.Fatal("file.go 的文档门禁拒绝分支必须直接返回 block（E1 的正确形态不见了）")
	}
	// 负向：旧的双前缀写法不许回来。
	if strings.Contains(src, "\"文档门禁阻断：\" + block") {
		t.Fatal("file.go 又给 block 拼了一次「文档门禁阻断：」前缀 ⇒ 客户面会出现两次同一个词（E1 复发）")
	}
}

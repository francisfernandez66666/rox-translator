// ============ seg_rescue_ledger_test.go · 职责说明 ============
// ★ 2026-12-04 B 包锁：段级救援账本「一处记账、六处受管」。
//
// 缺陷现场（工单 T20261202163403KCP）：同一段在硬闸 3 轮 / 定向补译 / 上下文重译 /
// 复核补漏 / 极简补译之间被反复重拨——日志里同一条失败打了 18 行，账单上同一段反复计费。
// 各条腿**各有各的上限**，但互不知情，于是"这一段的总额"是它们的乘积。
//
// 本锁分三层，缺一层就会留下一种复发形态：
//  1. 行为层：总额封顶（默认 3；`SEG_RESCUE_MAX=0` = 旧行为，一次都不限）；
//  2. 语义层：空 reason（拨成功）只记账、不记失败行；有 reason 才累加 attempts；
//  3. 接线层：六处救援腿必须**都在**（按函数体计数）。只测账本函数本身会漏掉
//     "账本写好了但某条腿没挂上"——那正是本批要治的形态。
//
// ⚠️ 全局账本是进程级单例：每条用例开头必须 resetSegRescueLedger()，否则上一条的计数会串进来。
//
// ========================================
package engine

import (
	"context"
	"strings"
	"testing"
)

// TestSegRescueLedgerTotalCap 行为层：总额封顶，且耗尽后 allow 恒 false。
func TestSegRescueLedgerTotalCap(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "2")
	e := &Engine{}
	ctx := context.Background()
	const src = "产品说明书"

	if !e.rescueAllow(ctx, "he", src) {
		t.Fatal("第 1 次必须允许（账本还是空的）")
	}
	e.rescueMark(ctx, "he", src, "length_explosion")
	if !e.rescueAllow(ctx, "he", src) {
		t.Fatal("第 1 次记账后仍应允许（总额=2）")
	}
	e.rescueMark(ctx, "he", src, "length_explosion")
	if e.rescueAllow(ctx, "he", src) {
		t.Fatal("第 2 次记账后必须拒绝——这正是「18 行日志」的止血点")
	}
	// 键隔离：另一语种/另一段不受影响（账本按 (ticket,lang,hash) 记，不是全局计数）。
	if !e.rescueAllow(ctx, "en", src) || !e.rescueAllow(ctx, "he", "另一段") {
		t.Fatal("账本必须按键隔离，不许一段耗尽拖累全部")
	}
}

// TestSegRescueLedgerZeroRestoresLegacy SEG_RESCUE_MAX=0 ⇒ 应急回滚位：一次都不限。
func TestSegRescueLedgerZeroRestoresLegacy(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "0")
	e := &Engine{}
	ctx := context.Background()
	const src = "产品说明书"
	for i := 0; i < 10; i++ {
		e.rescueMark(ctx, "he", src, "empty")
	}
	if !e.rescueAllow(ctx, "he", src) {
		t.Fatal("SEG_RESCUE_MAX=0 必须退回旧行为（账本关闭、不设总额），否则应急回滚位是假的")
	}
}

// TestSegRescueMarkEmptyReasonCountsOnly 空 reason（拨成功）也占账，但不写失败行。
func TestSegRescueMarkEmptyReasonCountsOnly(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("SEG_RESCUE_MAX", "2")
	e := &Engine{}
	ctx := context.Background()
	const src = "产品说明书"
	e.rescueMark(ctx, "he", src, "") // 成功也要占一次预算（账本记的是「花掉的调用」）
	e.rescueMark(ctx, "he", src, "")
	if e.rescueAllow(ctx, "he", src) {
		t.Fatal("成功调用同样消耗总额——否则一段可以被无限重试到成功，预算形同虚设")
	}
}

// TestSegmentFragIndexIsOneBased 段号口径：1 起；未知回 0（0 不冒充任何一段）。
func TestSegmentFragIndexIsOneBased(t *testing.T) {
	texts := []string{"第一段", "第二段", "第一段"} // 重复段取首次下标
	ctx := withSegmentIndex(context.Background(), texts)
	if got := segmentFragIndex(ctx, "第一段"); got != 1 {
		t.Fatalf("首段必须回 1（与 STR-04@55 / 「第 N 段」同口径），实得 %d", got)
	}
	if got := segmentFragIndex(ctx, "  第二段  "); got != 2 {
		t.Fatalf("首尾空白必须归一后回查到第 2 段，实得 %d", got)
	}
	if got := segmentFragIndex(ctx, "不存在的段"); got != 0 {
		t.Fatalf("未知段必须回 0（不许猜），实得 %d", got)
	}
	if got := segmentFragIndex(context.Background(), "第一段"); got != 0 {
		t.Fatalf("没挂 ctx 表时必须回 0，实得 %d", got)
	}
}

// TestSegRescueWiringCoversAllLegs 接线层：六处救援腿一处都不许漏。
// 计数口径＝函数体内 `rescueAllow(` 的出现次数；下界按"该腿至少有一道闸"给，
// 多写一处（同一条腿的第二个分支）不会判红，但**漏掉整条腿**必红。
func TestSegRescueWiringCoversAllLegs(t *testing.T) {
	cases := []struct {
		file   string
		anchor string
		min    int
		why    string
	}{
		{"file.go", "func (e *Engine) HandleFile(", 2, "硬闸批量重译 + 逐段定向补译"},
		{"file.go", "func (e *Engine) retranslateWithContextTargets(", 1, "上下文重译"},
		{"file.go", "func (e *Engine) reviewBatchSafe(", 1, "复核补漏（空槽）"},
		{"instruction_echo.go", "func (e *Engine) retryLineUntilUsableDiag(", 2, "逐行重译主循环 + 复核模型腿"},
		{"chat_usability.go", "func (e *Engine) repairChatTranslations(", 2, "即时链极简补译 + 兜底模型"},
	}
	for _, c := range cases {
		src := dropGoComments(readEngineSource(t, c.file))
		body := funcBody(src, c.anchor, t)
		n := strings.Count(body, "rescueAllow(")
		// 2026-12-08：DocP0 救援改走独立账本，这一条腿的挂载点换成 docGateRescueAllow。
		if strings.Contains(c.anchor, "retranslateWithContextTargets") {
			n += strings.Count(body, "docGateRescueAllow(")
		}
		if n < c.min {
			t.Errorf("%s 里 `rescueAllow(` 只有 %d 处（下界 %d）⇒ 救援腿「%s」没挂账本",
				c.anchor, n, c.min, c.why)
		}
	}
}

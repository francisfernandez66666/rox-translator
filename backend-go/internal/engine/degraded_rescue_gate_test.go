// ============ degraded_rescue_gate_test.go · 职责说明 ============
// 工单149 C线「降级态显式化 + 两套账本保护」的行为锁。核心不变式：
//   1. 硬闸账本 rescueMark 与 DocP0 独立账本 docGateRescueMark 都要豁免
//      「提示词回显 / 降级跳过」这类非有效调用（工单149 段197 是被 DocP0 账本耗尽的）；
//   2. 真正拨了没改进（ctx_retry_not_improved）仍要计费——反向对照，防止账本形同虚设；
//   3. 关档时回到「按尝试次数计费」旧口径；
//   4. 降级档位通过 ctx 传递，满能力档保持原回落行为。
// 全局账本是进程级单例：每条用例开头必须 resetSegRescueLedger()。
// ============================================
package engine

import (
	"context"
	"testing"
)

// TestEchoDoesNotConsumeLedger 回显不计费——两套账本都要覆盖。
func TestEchoDoesNotConsumeLedger(t *testing.T) {
	t.Setenv("RESCUE_DEGRADED_GUARD", "1")
	const src = "65–120 万"
	for _, tc := range []struct {
		name string
		mark func(*Engine, context.Context, string, string)
	}{
		{"硬闸账本", func(e *Engine, c context.Context, s, r string) { e.rescueMark(c, "he", s, r) }},
		{"DocP0账本", func(e *Engine, c context.Context, s, r string) { e.docGateRescueMark(c, "he", s, r) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetSegRescueLedger()
			t.Setenv("SEG_RESCUE_MAX", "1")
			t.Setenv("DOC_GATE_RESCUE_SEG_MAX", "1")
			e := &Engine{}
			ctx := context.Background()
			// 三次回显都不该计费：账本仍允许（若计费，第一次就耗尽）。
			for i := 0; i < 3; i++ {
				tc.mark(e, ctx, src, "isProseInstructionEcho")
			}
			if !e.rescueAllow(ctx, "he", src) {
				t.Fatal("回显不该消耗硬闸账本")
			}
			if !e.docGateRescueAllow(ctx, "he", src) {
				t.Fatal("回显不该消耗 DocP0 账本")
			}
		})
	}
}

// TestRealFailureStillConsumes 反向对照：真拨了没改进仍计费。
func TestRealFailureStillConsumes(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("RESCUE_DEGRADED_GUARD", "1")
	t.Setenv("SEG_RESCUE_MAX", "1")
	e := &Engine{}
	ctx := context.Background()
	const src = "真失败的段"
	e.rescueMark(ctx, "he", src, "ctx_retry_not_improved")
	if e.rescueAllow(ctx, "he", src) {
		t.Fatal("真实失败必须计费——否则账本形同虚设")
	}
}

// TestDegradedGuardSwitchFallback 关档时回到按尝试次数计费（包括回显）。
func TestDegradedGuardSwitchFallback(t *testing.T) {
	resetSegRescueLedger()
	t.Setenv("RESCUE_DEGRADED_GUARD", "0")
	t.Setenv("SEG_RESCUE_MAX", "1")
	e := &Engine{}
	ctx := context.Background()
	const src = "关档段"
	e.rescueMark(ctx, "he", src, "isProseInstructionEcho")
	if e.rescueAllow(ctx, "he", src) {
		t.Fatal("关档时回显应照旧计费，逐字节回到旧行为")
	}
}

// TestQualityTierCtx 降级档位通过 ctx 传递，未设置按满能力。
func TestQualityTierCtx(t *testing.T) {
	if qualityDegradedFromCtx(context.Background()) {
		t.Fatal("未设置应默认满能力")
	}
	ctx := WithQualityTier(context.Background(), true)
	if !qualityDegradedFromCtx(ctx) {
		t.Fatal("降级档位应能通过 ctx 传递")
	}
}

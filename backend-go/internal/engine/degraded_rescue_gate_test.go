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
	"os"
	"strings"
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

// TestQualityTierWiredAtAllEntries C2.2 接线锁：降级档位必须在所有会走到
// 「跳过回落重试」判断的入口写入 ctx——translateWithFeedbackEx（核心实现，
// 覆盖引擎主链与 review_rescue）、ReviewTranslation、ReviewTranslationBatch。
// 只接一处会让另外两条腿的跳过判断恒不触发（本次审计抓到的半接线形态）。
func TestQualityTierWiredAtAllEntries(t *testing.T) {
	for _, tc := range []struct {
		file, marker string
	}{
		{"engine.go", "func (e *Engine) translateWithFeedbackEx("},
		{"engine.go", "func (e *Engine) ReviewTranslation("},
		{"engine.go", "func (e *Engine) ReviewTranslationBatch("},
		{"file.go", "func (e *Engine) retranslateWithContextTargets("},
	} {
		b, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatalf("读 %s 失败：%v", tc.file, err)
		}
		i := strings.Index(string(b), tc.marker)
		if i < 0 {
			t.Fatalf("%s 找不到入口 %s", tc.file, tc.marker)
		}
		// 取入口后固定 800 字符——打标写在函数体最前面，不会越过这段；
		// 不做函数边界截断（注释里的 "func" 字样会误切）。
		tail := string(b)[i:]
		if len(tail) > 800 {
			tail = tail[:800]
		}
		if !strings.Contains(tail, "WithQualityTier") {
			t.Errorf("%s 的 %s 入口未写降级档位（半接线）", tc.file, tc.marker)
		}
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

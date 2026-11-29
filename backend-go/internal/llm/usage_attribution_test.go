// ============ usage_attribution_test.go · 职责说明 ============
// 工单与阶段 ctx 归因：覆盖、空值兼容、上下游透传。
// ============================================================
package llm

import (
	"context"
	"testing"
)

func TestTicketUsageAttributionContext(t *testing.T) {
	base := context.Background()
	if TicketIDFromCtx(WithTicketID(base, 0)) != 0 || UsageStageFromCtx(WithUsageStage(base, "")) != "" {
		t.Fatal("非正 ticket_id 与空 stage 必须等价于未注入")
	}
	ctx := WithTicketID(base, 42)
	ctx = WithUsageStage(ctx, UsageStageAIInitial)
	if TicketIDFromCtx(ctx) != 42 || UsageStageFromCtx(ctx) != UsageStageAIInitial {
		t.Fatalf("归因未透传: ticket=%d stage=%q", TicketIDFromCtx(ctx), UsageStageFromCtx(ctx))
	}
	ctx = WithUsageStage(ctx, UsageStageReview)
	if UsageStageFromCtx(ctx) != UsageStageReview {
		t.Fatalf("阶段应覆盖旧值，实得 %q", UsageStageFromCtx(ctx))
	}
}

// ============ usage_attribution.go · 职责说明 ============
// 引擎侧阶段归因助手：只登记生命周期，不参与金额计算。
// ============================================================
package engine

import (
	"context"

	"translator/internal/llm"
	"translator/internal/observability"
	"translator/internal/tenant"
)

func (e *Engine) markUsageStage(ctx context.Context, stage, status string) {
	if e == nil || e.St == nil || stage == "" {
		return
	}
	ticketID := llm.TicketIDFromCtx(ctx)
	if ticketID <= 0 {
		return
	}
	if err := e.St.MarkTicketUsageStage(tenant.FromContext(ctx), ticketID, stage, status); err != nil {
		observability.Warn(ctx, "工单阶段消耗登记失败", "ticket", ticketID, "stage", stage, "error", err.Error())
	}
}

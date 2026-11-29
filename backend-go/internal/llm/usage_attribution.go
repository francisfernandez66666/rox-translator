// ============ usage_attribution.go · 职责说明 ============
// 工单用量归因：把 ticket_id 与阶段名随 ctx 传到统一计费钩子。
// 阶段只描述调用发生在哪一步，不改变 task_type 的计费与平台成本语义。
// ============================================================
package llm

import "context"

const (
	UsageStageKBMatch          = "kb_match"
	UsageStageDomainDetect     = "domain_detect"
	UsageStageKBEmbed          = "kb_embed"
	UsageStageAIInitial        = "ai_initial"
	UsageStageEvalsInitial     = "evals_initial"
	UsageStageReview           = "review"
	UsageStageEvalsReview      = "evals_review"
	UsageStageGate             = "gate"
	UsageStageCultureGate      = "culture_gate"
	UsageStageQA               = "qa"
	UsageStageApproval         = "approval"
	UsageStageFeedback         = "feedback"
	UsageStageFileExtract      = "file_extract"
	UsageStageFileInitial      = "file_initial"
	UsageStageFileReview       = "file_review"
	UsageStageFileRepair       = "file_repair"
	UsageStageFileContextRetry = "file_context_retry"
	UsageStageOCRFix           = "ocr_fix"
	UsageStageWritebackName    = "writeback_name"
	UsageStageFileWriteback    = "file_writeback"
	UsageStageTTS              = "tts"
	UsageStageFileDispatch     = "file_dispatch"
)

type ticketIDKey struct{}
type usageStageKey struct{}

// WithTicketID 把工单主键注入 ctx；非正数等价于未注入。
func WithTicketID(ctx context.Context, ticketID int64) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if ticketID <= 0 {
		return ctx
	}
	return context.WithValue(ctx, ticketIDKey{}, ticketID)
}

// TicketIDFromCtx 返回当前调用所属工单；未注入返回 0。
func TicketIDFromCtx(ctx context.Context) int64 {
	if ctx == nil {
		return 0
	}
	id, _ := ctx.Value(ticketIDKey{}).(int64)
	return id
}

// WithUsageStage 覆盖当前调用阶段；空串等价于不改变。
func WithUsageStage(ctx context.Context, stage string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if stage == "" {
		return ctx
	}
	return context.WithValue(ctx, usageStageKey{}, stage)
}

// UsageStageFromCtx 返回当前调用阶段；未注入返回空串。
func UsageStageFromCtx(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	stage, _ := ctx.Value(usageStageKey{}).(string)
	return stage
}

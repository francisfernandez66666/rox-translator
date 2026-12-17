// ============ usage_attribution.go · 职责说明 ============
// 工单用量归因：把 ticket_id 与阶段名随 ctx 传到统一计费钩子。
// 阶段只描述调用发生在哪一步，不改变 task_type 的计费与平台成本语义。
// ============================================================
package llm

import "context"

// 本组常量是 LLM 使用量归因的阶段名，跨包共用同一组字面量。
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

// ticketIDKey 是工单号在 ctx 中的私有载体键。
type ticketIDKey struct{}
// usageStageKey 是当前用量阶段在 ctx 中的私有载体键。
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

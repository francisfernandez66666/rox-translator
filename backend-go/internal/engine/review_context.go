// ============ review_context.go · 批量复核的段落语境载体（2026-12-10 方案 B1） ============
//
// 用户裁决：底座/搭建/接口是 IT 开发常见词，不该逐词建 KB；正解是让复核模型
// **带着上下文、用推理档的思考能力**理解语境。
//
// 现码缺口：reviewBatchPrompt（engine.go）逐段只给【原文】【译文】，模型孤立看
// "共享底座"必然译成"腿/集体基础"；而带语境的积木 buildSegmentContext（file.go:773）
// 只在救援腿 translateSegmentWithContext 用，批量复核腿没消费。
//
// 本文件用一个**请求级 ctx 载体**把每段的语境参考传进批量复核，不改
// ReviewTranslationBatch / reviewBatchPrompt 的公开签名（改签名会波及多处调用与夹具）。
// 与 WithSegmentContext（单段救援语义）分开，避免两套语义共用一个键互相污染。
// =============================================
package engine

import (
	"context"
	"os"
	"strings"
)

// reviewBatchContextKey 批量复核逐段语境的 context 键。
type reviewBatchContextKey struct{}

// WithReviewBatchContext 给本次批量复核注入逐段语境参考。
// contexts 下标与 sources/translations 一一对应；长度不等时 reviewBatchPrompt 会 fail-open
// （缺失的那段不输出【语境】行，行为与改造前逐字一致）。
func WithReviewBatchContext(ctx context.Context, contexts []string) context.Context {
	if len(contexts) == 0 {
		return ctx
	}
	return context.WithValue(ctx, reviewBatchContextKey{}, contexts)
}

// reviewBatchContextsFromCtx 取批量复核语境；未注入时返回 nil（fail-open）。
func reviewBatchContextsFromCtx(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(reviewBatchContextKey{}).([]string)
	return v
}

// reviewContextDisabled 语境注入开关（默认开）。
// DOC_REVIEW_CONTEXT=0|off|false ⇒ 批量复核不注入语境，回到逐段孤句审校的旧行为。
func reviewContextDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_REVIEW_CONTEXT"))) {
	case "0", "off", "false":
		return true
	}
	return false
}

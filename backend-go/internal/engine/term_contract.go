// ============ term_contract.go · 工单150 A/B/C 线：术语契约全链载体 ============
//
// 与 12-11 数字契约完全对称，治四类结构性缺陷：
//  1. 判据按整篇 + 全量术语表判 P0，首翻只按前 2000 rune 采样 + 12 条预算教 ⇒ 长文中后段"只判不教"；
//  2. 复核/救援词表只在复核模型健康时送达，429/冷却/404 一降级硬约束随弱模型一起消失；
//  3. 同一事实在五面各存一份、canonical 冲突无人对账（本文件只消费 glossary 唯一出口）；
//  4. 段级采纳不认术语，错译要等整篇门禁才发现，此时救援账本已耗尽。
//
// 本文件只做三件事：
//   - 把本单**全量**源文段挂进 ctx（WithTermContractSource），仿 WithNumberContractSource；
//   - 从同一 ctx 按语种取命中项，格式化成 user 可变区的硬要求（不进 system 稳定前缀，B4 缓存不变式）；
//   - 分层预算：TERM-01 硬约束不参与 12 条截断；软条目继续受预算。
//
// 硬约定：术语内容与判据同源，一律走 translationqa.TermsFor / HardTermsFor / IsHardTerm；
// 本文件不写任何第二套词表或 contains 表（AGENTS §一·11）。
// ============================================
package engine

import (
	"context"
	"fmt"
	"os"
	"strings"

	"translator/internal/translationqa"
)

// termContractSourceKey 本单全量源文段的 ctx 键（★ 用全量而非 qaSample）。
type termContractSourceKey struct{}

// WithTermContractSource 把本单全量源文段写进 ctx；空切片原样返回 ctx。
//
// ★ 调用位置必须在 HandleFile 的语言循环之前（file.go 的 WithNumberContractSource 之后），
// 不能放进 `for _, lc := range finalLangs` 内——那里被 `lc != "he"` 提前 continue，
// 会导致非 he 语言拿不到契约，等于按语言开后门。
func WithTermContractSource(ctx context.Context, texts []string) context.Context {
	if len(texts) == 0 {
		return ctx
	}
	return context.WithValue(ctx, termContractSourceKey{}, texts)
}

// termContractTexts 取本单全量源文段；未设置返回 nil。
func termContractTexts(ctx context.Context) []string {
	v, _ := ctx.Value(termContractSourceKey{}).([]string)
	return v
}

// termConstraintAllLegsEnabled B1–B3 开关（env TERM_CONSTRAINT_ALL_LEGS > system_config，默认开）。
// 控制：降级改写腿保术语载荷、跳过段确定性术语回填、两套账本豁免。
// 关档时逐字节回到 12-11 的行为（降级腿不注入、无回填、账本照常计费）。
func termConstraintAllLegsEnabled(e *Engine) bool {
	if v := os.Getenv("TERM_CONSTRAINT_ALL_LEGS"); v != "" {
		if on, ok := parseSwitchBool(v); ok {
			return on
		}
	}
	if e != nil && e.St != nil {
		if v, err := e.St.GetConfig("term_constraint_all_legs"); err == nil && v != "" {
			if on, ok := parseSwitchBool(v); ok {
				return on
			}
		}
	}
	return true
}

// termContractEnabled 术语契约注入总开关（env TERM_CONTRACT_FULLTEXT > system_config，默认开）。
// 关档时三处生成腿（首翻 user / 逐段兜底 / 复核批）逐字不改提示词、不产出读数。
func termContractEnabled(e *Engine) bool {
	if v := os.Getenv("TERM_CONTRACT_FULLTEXT"); v != "" {
		if on, ok := parseSwitchBool(v); ok {
			return on
		}
	}
	if e != nil && e.St != nil {
		if v, err := e.St.GetConfig("term_contract_fulltext"); err == nil && v != "" {
			if on, ok := parseSwitchBool(v); ok {
				return on
			}
		}
	}
	return true
}

// termPair 内部统一术语对（从 translationqa.TermPair 投影，避免 engine 直接依赖其结构字段扩展）。
type termPair struct {
	Source  string
	Target  string
	Aliases []string
}

// termContractPairs 从 ctx 的全量源文按语种取本语种命中项；ctx 未注入返回 nil。
func termContractPairs(ctx context.Context, lang string) []termPair {
	texts := termContractTexts(ctx)
	if len(texts) == 0 {
		return nil
	}
	out := make([]termPair, 0)
	for _, p := range translationqa.TermsFor(strings.Join(texts, "\n"), lang) {
		out = append(out, termPair{Source: p.Source, Target: p.Target, Aliases: p.Aliases})
	}
	return out
}

// termContractSplit 把命中项分为硬约束（TERM-01 P0，不截断）与软条目（受预算）。
func termContractSplit(ctx context.Context, lang string, softBudget int) (hard, soft []termPair) {
	pairs := termContractPairs(ctx, lang)
	for _, p := range pairs {
		if translationqa.IsHardTerm(p.Source, lang) {
			hard = append(hard, p)
		} else if softBudget <= 0 || len(soft) < softBudget {
			soft = append(soft, p)
		}
	}
	return hard, soft
}

// formatTermContract 是发送侧与预估侧共用的唯一 formatter（A5：改提示词不改预估是历史病根）。
// hard 不参与截断；soft 已由调用方按预算裁过。返回空串 ⇒ 调用方逐字不加。
func formatTermContract(hard, soft []termPair) string {
	if len(hard) == 0 && len(soft) == 0 {
		return ""
	}
	var b strings.Builder
	if len(hard) > 0 {
		b.WriteString("定稿术语（硬约束，必须逐字使用，不得改成近义词）：")
		for i, p := range hard {
			if i > 0 {
				b.WriteString("；")
			}
			fmt.Fprintf(&b, "%s→%s", p.Source, p.Target)
			for _, a := range p.Aliases {
				fmt.Fprintf(&b, "（可用 %s）", a)
			}
		}
		b.WriteString("。")
	}
	if len(soft) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("定稿术语（统一译法）：")
		for i, p := range soft {
			if i > 0 {
				b.WriteString("；")
			}
			fmt.Fprintf(&b, "%s→%s", p.Source, p.Target)
		}
		b.WriteString("。")
	}
	return b.String()
}

// termContractNote 生成可拼进 user 尾（dynNotes）的术语契约块；全量源文、按语种、分层预算。
// ★ 二次核验：开关必须带 Engine 读取（env > system_config），传 nil 会让库配置关档失效。
func termContractNote(e *Engine, ctx context.Context, lang string, softBudget int) string {
	if !termContractEnabled(e) {
		return ""
	}
	hard, soft := termContractSplit(ctx, lang, softBudget)
	return formatTermContract(hard, soft)
}

// termContractNoteForText 供逐段 dynNotes 用：以**本段源文**为口径取命中项（A3）。
// 与全量载体互补：全量保证"判得到的都教到"，逐段保证长文中后段也被单独教一次。
func termContractNoteForText(e *Engine, text, lang string) string {
	if !termContractEnabled(e) || strings.TrimSpace(text) == "" {
		return ""
	}
	hard := make([]termPair, 0)
	soft := make([]termPair, 0)
	for _, p := range translationqa.TermsFor(text, lang) {
		tp := termPair{Source: p.Source, Target: p.Target, Aliases: p.Aliases}
		if translationqa.IsHardTerm(p.Source, lang) {
			hard = append(hard, tp)
		} else {
			soft = append(soft, tp)
		}
	}
	return formatTermContract(hard, soft)
}

// termContractReadout 供 D1 观测：命中条数、硬/软条数、被预算截断条数、路径、档位。
// truncated 只统计被 12 条软预算挤掉的软条目；硬约束不参与截断（A4）。
func termContractReadout(ctx context.Context, lang, path string, softBudget int) (hits, hard, soft, truncated int, degraded bool) {
	all := termContractPairs(ctx, lang)
	hits = len(all)
	hd, sf := termContractSplit(ctx, lang, softBudget)
	hard, soft = len(hd), len(sf)
	allSoft := 0
	for _, p := range all {
		if !translationqa.IsHardTerm(p.Source, lang) {
			allSoft++
		}
	}
	if allSoft > softBudget && softBudget > 0 {
		truncated = allSoft - softBudget
	}
	degraded = qualityDegradedFromCtx(ctx)
	_ = path
	return
}

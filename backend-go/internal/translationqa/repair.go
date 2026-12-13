// ============ translationqa/repair.go · 职责说明 ============
// 译前术语注入与译后修复字典的实现。
//
// 两个入口：
//   - TermsFor(source, lang)：按源文实际命中的术语，给出翻译系统定稿的唯一译法，
//     供引擎合并进本单领域词表；没有外部 IO，也不改模型本身。
//   - Repair(source, translation, lang)：按修复字典做“唯一正确解”替换；
//     context 级规则只标记不替换，人工级规则绝不进自动流程。
//
// 这两条腿与 gate.go 的 23 条断言共用同一份内嵌产物，避免提示词、修复、门禁三处各写一套词表。
// =============================================
package translationqa

import (
	"context"
	"fmt"
	"strings"

	segGate "translator/internal/gate"
)

// promptConstraintKey 是私有 ctx 键，防止与其他包的 context 值碰撞。
type promptConstraintKey struct{}

// WithPromptConstraints 把本单的“不越界补全”约束挂进 ctx。
func WithPromptConstraints(ctx context.Context, source, lang string) context.Context {
	text := PromptConstraints(source, lang)
	if text == "" {
		return ctx
	}
	return context.WithValue(ctx, promptConstraintKey{}, text)
}

// PromptConstraintsFromCtx 取本单约束句；没有则返回空串，调用方逐字不加。
func PromptConstraintsFromCtx(ctx context.Context) string {
	if v, ok := ctx.Value(promptConstraintKey{}).(string); ok {
		return v
	}
	return ""
}

// TermPair 一条供提示词使用的术语对。
type TermPair struct {
	Source  string   // 源文写法
	Target  string   // 翻译系统定稿的目标语写法
	Aliases []string // 允许的旧写法/词干/超串；命中即视为已遵循（只放行，不进 Banned）
}

// TermsFor 返回源文中实际出现、且属于目标语术语表的定稿译法。
//
// ★ 工单150 A1：canonical 唯一出口＝glossary.targets[lang]（带语种维度）。
// 该语种在 glossary 没有行 ⇒ 返回空切片（no-op），与改造前非 he 行为逐字一致；
// 不回退 en、不借用 he——"没数据"必须显式表现为没数据，不许静默伪造第二把尺子。
func TermsFor(source, lang string) []TermPair {
	_ = loadAll()
	out := make([]TermPair, 0, len(glossaryData.Entries))
	for _, e := range glossaryData.Entries {
		target, aliases, ok := e.TermFor(lang)
		if !ok || strings.TrimSpace(e.Source) == "" {
			continue
		}
		if !strings.Contains(source, e.Source) {
			continue
		}
		out = append(out, TermPair{Source: e.Source, Target: target, Aliases: aliases})
	}
	return out
}

// LangHasTermData 该语种在 glossary 是否至少有一条定稿术语（★ 工单150 A2：数据即开关）。
// he 恒 true（存量基线）。非 he 靠这个判定"要不要跑整篇术语断言"——查不到即 no-op。
func LangHasTermData(lang string) bool {
	if lang == "" || lang == "he" {
		return true
	}
	_ = loadAll()
	for _, e := range glossaryData.Entries {
		if _, _, ok := e.TermFor(lang); ok {
			return true
		}
	}
	return false
}

// IsHardTerm 判断 (源词, 语种) 是否会触发 TERM-01 P0（文档级黑名单命中）。
// ★ 工单150 A4：硬约束不参与 12 条软预算截断；判据来源就是 documentBlacklist，
// 不在别处另写一份"硬词清单"。doc 面的 Banned 三档不并集，这里只认本语种那条规则。
func IsHardTerm(source, lang string) bool {
	if lang == "" {
		lang = "he"
	}
	_ = loadAll()
	for _, rule := range documentBlacklist {
		ruleLang := rule.Lang
		if ruleLang == "" {
			ruleLang = "he"
		}
		if ruleLang == lang && rule.Source == source {
			return true
		}
	}
	return false
}

// HardTermsFor 返回源文中命中的 TERM-01 硬约束（canonical + aliases），供 A4 预算分层。
func HardTermsFor(source, lang string) []TermPair {
	out := make([]TermPair, 0)
	for _, p := range TermsFor(source, lang) {
		if IsHardTerm(p.Source, lang) {
			out = append(out, p)
		}
	}
	return out
}

// TermP0Violation 段级救援采纳的术语条款（★ 工单150 C1，独立原因码出口）。
// 只拦 P0 黑名单级：源文命中硬约束词，译文既不含 canonical 也不含任何 alias ⇒ 拒绝采纳。
// 判据复用 A1 的唯一出口（TermsFor/IsHardTerm）与唯一匹配尺子（gate.TermFollows），
// 不在救援代码或 instruction_echo 里另写 contains 表；不动 fileTranslationRejectReason 的全局语义。
// 只加这一层，不动 TERM-05 P1 警告语义。
func TermP0Violation(source, out, lang string) string {
	if strings.TrimSpace(out) == "" {
		return ""
	}
	for _, p := range HardTermsFor(source, lang) {
		if !segGate.TermFollows(out, p.Target, p.Aliases) {
			return p.Source + "→" + p.Target
		}
	}
	return ""
}

// Repair 执行译后自动修复，返回修复后的译文与实际替换次数。
// 只有 mode=auto 且源文确实包含对应源词时才替换；context 级规则不在这里动手。
//
// ★ 工单150 A1.1：按语种档位匹配规则（Lang 空＝he）。某语种在 repair_dict 没有规则 ⇒ no-op，
// 与改造前非 he 行为逐字一致；不借用 he 的规则去改其它语种的产物。
func Repair(source, translation, lang string) (string, int) {
	if strings.TrimSpace(translation) == "" {
		return translation, 0
	}
	if lang == "" {
		lang = "he"
	}
	_ = loadAll()
	out := translation
	fixed := 0
	for _, rule := range repairData.Rules {
		ruleLang := rule.Lang
		if ruleLang == "" {
			ruleLang = "he"
		}
		if ruleLang != lang {
			continue
		}
		if rule.Mode != "auto" || strings.TrimSpace(rule.Right) == "" {
			continue
		}
		if !strings.Contains(source, rule.Source) {
			continue
		}
		for _, wrong := range rule.Wrong {
			if wrong == "" || wrong == rule.Right || !strings.Contains(out, wrong) {
				continue
			}
			n := strings.Count(out, wrong)
			out = strings.ReplaceAll(out, wrong, rule.Right)
			fixed += n
		}
	}
	return out, fixed
}

// PromptConstraints 返回按源文实际命中情况拼出的“不越界补全”约束句。
// 它只进本单提示词，不进 system 前缀，避免打碎稳定缓存前缀。
//
// ★ 工单150 A1（二次核验补接线）：旧的 `lang != "he"` 早退让 11 个目标语连通用约束都拿不到。
// 现按数据启用：he 输出与改造前逐字一致；其它语种在 glossary 有该语种行时才送通用约束，
// 且「副本」的定稿译法取该语种 canonical——绝不借用 he 的 עותק。无数据语种 no-op。
func PromptConstraints(source, lang string) string {
	if lang == "" {
		lang = "he"
	}
	if lang != "he" && !LangHasTermData(lang) {
		return ""
	}
	var b strings.Builder
	b.WriteString("仅做通顺性与格式统一性补全：不得新增源文没有的实体、数值、结论或解释；")
	if hasFragmented761(source) || strings.Contains(source, "761") {
		b.WriteString("源文的 761 等编号碎片必须原样保留；")
	}
	if strings.Contains(source, "（待画）") {
		b.WriteString("占位说明按源文含义译出，不补写实质内容；")
	}
	// 标题里的「0901 副本」是源文自带的版本标记，属源文异常保真项。
	// 上游必须告诉模型定稿译法，否则下游 SRC-01 只能判死、模型却从未被教过。
	if strings.Contains(source, "0901") && strings.Contains(source, "副本") {
		if lang == "he" {
			b.WriteString("标题中的编号 0901 必须原样保留，「副本」按定稿译法 עותק 译出，不得改写成版本、影印或其它近义词；")
		} else if pairs := TermsFor("副本", lang); len(pairs) > 0 {
			b.WriteString(fmt.Sprintf("标题中的编号 0901 必须原样保留，「副本」按定稿译法 %s 译出，不得改写成版本、影印或其它近义词；", pairs[0].Target))
		}
	}
	b.WriteString("空标题与空白单元格保持为空；导出标记与换行标记按源文保留。\n")
	return b.String()
}

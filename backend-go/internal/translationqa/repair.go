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
	"strings"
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
	Source string // 源文写法
	Target string // 翻译系统定稿的目标语写法
}

// TermsFor 返回源文中实际出现、且属于目标语术语表的定稿译法。
// 当前只对 he 首批数据生效；其他语言返回空切片，保持既有提示词逐字不变。
func TermsFor(source, lang string) []TermPair {
	if lang != "he" {
		return nil
	}
	_ = loadAll()
	out := make([]TermPair, 0, len(glossaryData.Entries))
	for _, e := range glossaryData.Entries {
		if strings.TrimSpace(e.Source) == "" || strings.TrimSpace(e.Target) == "" {
			continue
		}
		if !strings.Contains(source, e.Source) {
			continue
		}
		out = append(out, TermPair{Source: e.Source, Target: e.Target})
	}
	return out
}

// Repair 执行译后自动修复，返回修复后的译文与实际替换次数。
// 只有 mode=auto 且源文确实包含对应源词时才替换；context 级规则不在这里动手。
func Repair(source, translation, lang string) (string, int) {
	if lang != "he" || strings.TrimSpace(translation) == "" {
		return translation, 0
	}
	_ = loadAll()
	out := translation
	fixed := 0
	for _, rule := range repairData.Rules {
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
func PromptConstraints(source, lang string) string {
	if lang != "he" {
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
		b.WriteString("标题中的编号 0901 必须原样保留，「副本」按定稿译法 עותק 译出，不得改写成版本、影印或其它近义词；")
	}
	b.WriteString("空标题与空白单元格保持为空；导出标记与换行标记按源文保留。\n")
	return b.String()
}

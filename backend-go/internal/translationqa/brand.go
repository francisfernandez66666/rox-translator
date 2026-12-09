// ============ translationqa/brand.go · 职责说明 ============
// 品牌专名的唯一事实源与对外读取口。
//
// 这条链的历史缺陷是「门禁拿 brand_knowledge.json 判 P0，翻译链却只认租户 KB，
// 救援提示词又只认 properNounOptions」——三处各读各的，模型从未收到门禁要判的要求。
// 本文件把三处统一到一个 BrandPolicy：内嵌定稿基线 + 可选租户 KB 覆盖，
// 再由 gate.go / repair.go / engine 侧共同消费，禁止调用方自建第二张品牌表。
//
// 判定口径全部与 gate.go 的 TERM-03 共用 containsLoose（剥 Markdown 转义并折叠空白），
// Verbatim 只由「规定写法等于源文写法」推导，不按目标语言分支。
// =============================================
package translationqa

import (
	"context"
	"sort"
	"strings"
)

// BrandExpectation 一条品牌期望：源文写法 → 规定写法。
// Lang 为空表示对所有语言生效（内嵌基线的形态）；非空表示租户按语言给出的覆盖。
// Verbatim 为真时要求译文逐字保留源文写法，不允许音译、翻译、缩写或删除。
type BrandExpectation struct {
	Source    string
	Canonical string
	Lang      string
	Verbatim  bool
	Origin    string // "baseline" 或 "tenant-kb"，只用于日志排障，不进判据分支
}

// TenantBrandEntry 是 store 的 KBEntry 薄适配，保留语言维度。
// 没有语言维度的 map 压平会让「极石→ROX（多语言）」和「奇瑞→צ'רי（仅 he）」混成一把尺子。
type TenantBrandEntry struct {
	Source    string
	Canonical string
	Lang      string
}

type brandKey struct {
	source string
	lang   string
}

// BrandPolicy 是品牌事实源快照；构造后只读，调用方拿到的都是值拷贝。
// 查找时优先同语言覆盖，其次回落语言无关的基线条目。
type BrandPolicy struct {
	entries map[brandKey]BrandExpectation
}

// BaselinePolicy 返回仅含内嵌 brand_knowledge.json 的 policy。
// 离线 CLI/UAT 用它保持与改造前逐字节一致的行为。
func BaselinePolicy() BrandPolicy {
	_ = loadAll()
	p := BrandPolicy{entries: make(map[brandKey]BrandExpectation, len(brandData.Entries))}
	for _, b := range brandData.Entries {
		if strings.TrimSpace(b.Name) == "" || strings.TrimSpace(b.Canonical) == "" {
			continue
		}
		e := BrandExpectation{
			Source:    b.Name,
			Canonical: b.Canonical,
			Lang:      "",
			Verbatim:  b.Name == b.Canonical,
			Origin:    "baseline",
		}
		p.entries[brandKey{source: e.Source, lang: ""}] = e
	}
	return p
}

// ResolveBrands 在基线之上叠加租户 KB 品牌条目。
// 相同 (Source, Lang) 的租户条目覆盖基线；租户 Lang 为空时覆盖该源词的全部语言。
// tenant 为空等价于 BaselinePolicy——「名单取不到」是 fail-soft，不把正常交付误判为缺品牌。
func ResolveBrands(tenant []TenantBrandEntry) BrandPolicy {
	p := BaselinePolicy()
	for _, t := range tenant {
		src := strings.TrimSpace(t.Source)
		canon := strings.TrimSpace(t.Canonical)
		if src == "" || canon == "" {
			continue
		}
		e := BrandExpectation{
			Source:    src,
			Canonical: canon,
			Lang:      strings.TrimSpace(t.Lang),
			Verbatim:  src == canon,
			Origin:    "tenant-kb",
		}
		p.entries[brandKey{source: src, lang: e.Lang}] = e
	}
	return p
}

// For 返回源段命中、且适用于 lang 的品牌期望副本。
// lang 为空表示汇总全部写法（只用于生成语言无关提示词）；排序保证提示词逐字节稳定。
func (p BrandPolicy) For(source, lang string) []BrandExpectation {
	if strings.TrimSpace(source) == "" {
		return nil
	}
	exact := make([]BrandExpectation, 0, len(p.entries))
	generic := make([]BrandExpectation, 0, len(p.entries))
	seen := map[string]bool{}
	for _, e := range p.entries {
		if !containsLoose(source, e.Source) {
			continue
		}
		if lang != "" && e.Lang != "" && e.Lang != lang {
			continue
		}
		if lang != "" && e.Lang == lang {
			if !seen[e.Source] {
				exact = append(exact, e)
				seen[e.Source] = true
			}
			continue
		}
		if !seen[e.Source] {
			generic = append(generic, e)
			seen[e.Source] = true
		}
	}
	out := append(exact, generic...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Source != out[j].Source {
			return out[i].Source < out[j].Source
		}
		return out[i].Lang < out[j].Lang
	})
	return out
}

// Sources 返回全部源文品牌名（去重排序），供 FID-02 的中文专名例外复用同一张表。
func (p BrandPolicy) Sources() []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(p.entries))
	for k := range p.entries {
		if !seen[k.source] {
			seen[k.source] = true
			out = append(out, k.source)
		}
	}
	sort.Strings(out)
	return out
}

// isPolicyCJK 判断中文片段是否属于 policy 登记的专名，语义与旧 isKnowledgeBaseCJK 一致。
// 门禁的 FID-02 例外改走它，避免引擎切了 policy 后仍按全局基线放行。
func isPolicyCJK(p BrandPolicy, s string) bool {
	for _, src := range p.Sources() {
		if src == s || strings.Contains(src, s) {
			return true
		}
	}
	return false
}

// CanonicalFor 返回 (name, lang) 的规定写法；无命中返回空串。
func (p BrandPolicy) CanonicalFor(name, lang string) string {
	for _, e := range p.For(name, lang) {
		if e.Source == name {
			return e.Canonical
		}
	}
	return ""
}

// BrandUsable 段级全量判据：源段命中的每个品牌都必须在译文里出现其规定写法。
// 与 TERM-03 同源，供 DocP0 重译候选采纳前复核（整篇 Line=0 的行级判据看不见它）。
func BrandUsable(src, tr, lang string, p BrandPolicy) bool {
	for _, e := range p.For(src, lang) {
		if e.Canonical == "" || !containsLoose(tr, e.Canonical) {
			return false
		}
	}
	return true
}

// BrandVerbatimUsable 段级写库判据：只约束 Verbatim 条目（规定写法＝源文写法）。
// 非 Verbatim 条目（如 奇瑞→צ'רי）由 KB/glossary 链负责，不在这里另起一套。
func BrandVerbatimUsable(src, tr, lang string, p BrandPolicy) bool {
	for _, e := range p.For(src, lang) {
		if !e.Verbatim || e.Canonical == "" {
			continue
		}
		if !containsLoose(tr, e.Canonical) {
			return false
		}
	}
	return true
}

// BrandMissLines 把整篇 TERM-03 命中映射到需要重译的行（1 基）。
// 两侧均用 containsLoose，与 TERM-03 的匹配语义完全一致；不在本函数里另写归一规则。
func BrandMissLines(source, translation, name, canonical string) []int {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(canonical) == "" {
		return nil
	}
	srcLines := strings.Split(source, "\n")
	trLines := strings.Split(translation, "\n")
	out := make([]int, 0, 2)
	for i := 0; i < len(srcLines) && i < len(trLines); i++ {
		if containsLoose(srcLines[i], name) && !containsLoose(trLines[i], canonical) {
			out = append(out, i+1)
		}
	}
	return out
}

type brandPolicyKey struct{}
type brandPromptKey struct{}

// WithBrandPolicy 把本次单的品牌 policy 挂进 ctx，供门禁与救援腿共享。
func WithBrandPolicy(ctx context.Context, p BrandPolicy) context.Context {
	return context.WithValue(ctx, brandPolicyKey{}, p)
}

// BrandPolicyFromCtx 取 ctx 里的品牌 policy；未设置时回落 baseline，保证夹具零改动。
func BrandPolicyFromCtx(ctx context.Context) BrandPolicy {
	if ctx == nil {
		return BaselinePolicy()
	}
	if p, ok := ctx.Value(brandPolicyKey{}).(BrandPolicy); ok {
		return p
	}
	return BaselinePolicy()
}

// WithBrandPromptConstraint 写入本单品牌硬要求；命中为空时返回原 ctx，提示词逐字节不变。
func WithBrandPromptConstraint(ctx context.Context, source string, p BrandPolicy) context.Context {
	text := BrandPromptConstraint(source, p)
	if text == "" {
		return ctx
	}
	return context.WithValue(ctx, brandPromptKey{}, text)
}

// BrandPromptConstraintFromCtx 取本单品牌硬要求；没有则返回空串。
func BrandPromptConstraintFromCtx(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(brandPromptKey{}).(string)
	return v
}

// BrandVerbatimNames 返回源段命中、需要原样保留的品牌名（去重排序，最多 8 个）。
// 提示词与运行日志共用它，避免「提示词说注入了 A，日志却记着 B」的两把尺子。
func BrandVerbatimNames(source string, p BrandPolicy) []string {
	const maxItems = 8
	seen := map[string]bool{}
	names := make([]string, 0, maxItems)
	for _, e := range p.For(source, "") {
		if !e.Verbatim || seen[e.Source] {
			continue
		}
		seen[e.Source] = true
		if len(names) < maxItems {
			names = append(names, e.Source)
		}
	}
	return names
}

// BrandPromptConstraint 按源文实际命中拼出语言无关的品牌硬要求。
// 只收 Verbatim 条目，按 Source 排序去重，最多 8 个；超出部分截断但不静默——
// 截断只影响提示词强度，TERM-03 判据仍对全表生效。
func BrandPromptConstraint(source string, p BrandPolicy) string {
	names := BrandVerbatimNames(source, p)
	if len(names) == 0 {
		return ""
	}
	return " Hard requirement: keep these brand/product names in their exact knowledge-base spelling: " +
		strings.Join(names, "; ") + ". Do not transliterate, translate, abbreviate or omit them.\n"
}

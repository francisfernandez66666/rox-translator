// ============ brand_lang_gate_test.go · 职责说明 ============
// J1（2026-12-13 工单152）：品牌基线条目的**语言维度**行为锁。
//
// 背景（现网缺陷）：`BaselinePolicy()` 旧形态对每条内嵌品牌硬写 `Lang:""`，
// 于是 `For(source, lang)` 的语言过滤对基线**结构性无效**——`奇瑞 → צ'רי`（只对 he 成立）
// 也被 en 判据要求，英文译文里没出现希伯来写法就判「知识库专名应原样出现」（P0 整单驳回）。
//
// 三条腿：
//   - `lang=he` 的条目在 `For(src,"he")` 命中；
//   - 同一条目在 `For(src,"en")` **不命中**（被语言过滤挡住）；
//   - `lang=""` 的基线条目在两种语言下都命中（向后兼容，不许把全部基线一起挡掉）。
//
// 反证：把 `Lang` 写回空串（M0515）⇒ 第二条腿红；把语言过滤摘掉 ⇒ 同样红。
// 纯内存，不触 DB、不读网络。
// =============================================
package translationqa

import "testing"

// brandFor 取 policy 对某源段/语种命中的规定写法集合（便于逐条断言）。
func brandFor(p BrandPolicy, src, lang string) map[string]bool {
	out := map[string]bool{}
	for _, e := range p.For(src, lang) {
		out[e.Canonical] = true
	}
	return out
}

// TestBrandBaselineLangScoped he 专用条目只在 he 生效。
func TestBrandBaselineLangScoped(t *testing.T) {
	p := BaselinePolicy()

	if got := brandFor(p, "奇瑞汽车", "he"); !got["צ'רי"] {
		t.Fatalf("奇瑞 在 he 下必须命中基线写法 צ'רי，实得 %v", got)
	}
	if got := brandFor(p, "奇瑞汽车", "en"); len(got) != 0 {
		t.Fatalf("奇瑞 是 he 专用条目，en 下必须不命中，实得 %v", got)
	}
	// 语种归属必须在数据里，不在代码里：任何条目只要声明了 lang，就必须有该维度。
	found := false
	for _, b := range BrandSnapshot().Entries {
		if b.Name == "奇瑞" {
			found = true
			if b.Lang != "he" {
				t.Fatalf("奇瑞 条目的 lang 必须为 he（现读 %q），否则 J1 回归", b.Lang)
			}
		}
	}
	if !found {
		t.Fatal("品牌知识库里找不到 奇瑞，测试失去射程")
	}
}

// TestBrandBaselineLangAgnosticStillApplies lang="" 的条目在任意目标语下都命中（向后兼容）。
func TestBrandBaselineLangAgnosticStillApplies(t *testing.T) {
	p := BaselinePolicy()
	for _, lang := range []string{"he", "en", "ja", ""} {
		got := brandFor(p, "ROX LEAD-AI 平台", lang)
		if !got["ROX LEAD-AI"] {
			t.Fatalf("语言无关基线在 lang=%q 下必须命中 ROX LEAD-AI，实得 %v", lang, got)
		}
	}
}

// TestResolveBrandsLangOverrideKeepsScoping 租户覆盖保留语言维度：
// 同一源词给出 he 专用覆盖时，不得把 en 的基线一起顶掉（两把尺子不许合并）。
func TestResolveBrandsLangOverrideKeepsScoping(t *testing.T) {
	p := ResolveBrands([]TenantBrandEntry{
		{Source: "ROX LEAD-AI", Canonical: "ROX 领航", Lang: "he"},
	})
	he := brandFor(p, "ROX LEAD-AI", "he")
	if !he["ROX 领航"] {
		t.Fatalf("he 覆盖必须生效，实得 %v", he)
	}
	en := brandFor(p, "ROX LEAD-AI", "en")
	if !en["ROX LEAD-AI"] {
		t.Fatalf("en 必须仍拿基线写法，实得 %v", en)
	}
	if en["ROX 领航"] {
		t.Fatalf("he 覆盖不许泄漏到 en，实得 %v", en)
	}
}

// TestBrandForDeterministicPerSource J1 附带的确定性锁：
// 同一源词同时有「语言无关基线」与「某语言覆盖」时，`For` 的结果不许随 map 迭代顺序变化。
// 旧形态按迭代顺序抢 `seen`，同一份输入两次调用可能一次给覆盖、一次给基线（现网实测可复现）。
func TestBrandForDeterministicPerSource(t *testing.T) {
	p := ResolveBrands([]TenantBrandEntry{
		{Source: "ROX LEAD-AI", Canonical: "ROX 领航", Lang: "de"},
	})
	// 源段同时含 `ROX`（基线）与 `ROX LEAD-AI`（de 覆盖），只看后者的口径。
	pick := func(lang string) string {
		for _, e := range p.For("ROX LEAD-AI 平台", lang) {
			if e.Source == "ROX LEAD-AI" {
				return e.Canonical + "|" + e.Lang
			}
		}
		return ""
	}
	want := ""
	for i := 0; i < 50; i++ {
		got := pick("de")
		if want == "" {
			want = got
			if want != "ROX 领航|de" {
				t.Fatalf("de 覆盖必须优先于基线，实得 %q", want)
			}
			continue
		}
		if got != want {
			t.Fatalf("第 %d 次返回 %q，与首次 %q 不一致（map 迭代顺序泄漏进判据）", i, got, want)
		}
	}
	// lang 为空时优先语言无关基线（提示词聚合面），同样必须稳定。
	for i := 0; i < 50; i++ {
		if got := pick(""); got != "ROX LEAD-AI|" {
			t.Fatalf("第 %d 次：lang 为空应取语言无关基线，实得 %q", i, got)
		}
	}
}

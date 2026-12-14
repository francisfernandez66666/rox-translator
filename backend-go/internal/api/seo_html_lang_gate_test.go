// ============ 本文件职责中文说明 ============
// F-01（2026-12-13 上线前字节级 UAT 批）：服务端直出页 `<html lang>` 与页面语种不一致。
//
// 现网形态（logs/PROD_20261213/P23.body）：`GET /?lang=th` 的 `<title>` 已是泰文，
// 而 `<html lang="zh-CN">` 仍是构建期静态值。根因不是某处读错值，而是**没有任何一跳回写根元素属性**：
// 语种解析（seoLangFromRequest）与文案注入（injectRouteMeta / injectProductMeta）都在，
// 但两者没接上。前端 tokens.css 的 `html:lang(…)` 字号/行高档全依赖这个属性，
// 写错就静默退默认档（不报错、不白屏），因此必须有机械锁。
//
// 三条判据（改这一族前必读）：
//  1. **插入腿**：裸 `<html>`（seoSampleHTML 的形态）注入后必须出现 lang 属性，且 `<html` 仍只有一份；
//  2. **替换腿**：带 `<html lang="zh-CN">` 的入口必须被换掉（不许两份、不许保留旧值）；
//  3. **码源唯一**：值必须与 hreflang 走同一个 `seoHreflangCode`（`zh → zh-Hans`、`zh_hant → zh-Hant`），
//     下设锁判"合法 BCP47（不含下划线）"——两处各写一份码表时，页面文案与根属性迟早说两种语言。
//
// ============================================
package api

import (
	"strings"
	"testing"

	"translator/internal/store"
)

// TestInjectRouteMetaSetsHTMLLang F-01 主线：四种语种 + 插入/替换/空值反向对照。
func TestInjectRouteMetaSetsHTMLLang(t *testing.T) {
	meta, isApp, ok := seoMetaForPath("/pricing")
	if !ok || isApp {
		t.Fatal("pricing meta 不存在 ⇒ 本条判据无靶子（判红而不是跳过）")
	}
	cases := []struct {
		lang     string // 内部语种码（seoLangFromRequest 的产出）
		wantLang string // 期望写进 <html lang> 的 BCP47 值
	}{
		{"zh", "zh-Hans"},
		{"zh_hant", "zh-Hant"},
		{"th", "th"},
		{"en", "en"},
	}
	for _, c := range cases {
		out := injectRouteMeta(seoSampleHTML, meta, c.lang, "LangCross", "https", "example.com", "/pricing", false)
		want := `<html lang="` + c.wantLang + `"`
		if !strings.Contains(out, want) {
			t.Fatalf("lang=%s 必须注入 %s，实得 %s", c.lang, want, out[:min(len(out), 200)])
		}
		// 插入腿：不许伪造第二份根元素（补一个 <html> 到 doctype 之前会把页面弄坏）。
		if n := strings.Count(strings.ToLower(out), "<html"); n != 1 {
			t.Fatalf("lang=%s 注入后 <html 应恰好一份，实得 %d", c.lang, n)
		}
		// 码源唯一：BCP47 不许出现下划线形态（那是内部码，hreflang/根属性都不认）。
		if strings.Contains(want, "_") {
			t.Fatalf("lang=%s 的期望值 %q 含下划线 ⇒ 判据自己写错了码源", c.lang, c.wantLang)
		}
	}

	// 替换腿：基线 index.html 是 `<html lang="zh-CN">`（中文访客无 JS 时的正确缺省），SSR 必须覆盖它。
	withStatic := strings.Replace(seoSampleHTML, "<html>", `<html lang="zh-CN">`, 1)
	out := injectRouteMeta(withStatic, meta, "th", "LangCross", "https", "example.com", "/pricing", false)
	if strings.Contains(out, "zh-CN") {
		t.Fatalf("静态 lang=\"zh-CN\" 必须被替换掉（现网 P23 就是这个形态）：%s", out[:min(len(out), 200)])
	}
	if !strings.Contains(out, `<html lang="th"`) {
		t.Fatalf("替换腿必须写入目标语种，实得 %s", out[:min(len(out), 200)])
	}
	if n := strings.Count(strings.ToLower(out), "<html"); n != 1 {
		t.Fatalf("替换腿不许产生第二份 <html，实得 %d", n)
	}

	// 反向对照：code 为空 ⇒ 输入逐字节不变（空语种不表态，**不猜**）。
	if got := seoSetHTMLLang(seoSampleHTML, ""); got != seoSampleHTML {
		t.Fatalf("code 为空时必须原样返回：got %q", got)
	}
	// 反向对照：入口里没有 <html> ⇒ 原样返回（不许往 doctype 前面塞一个根元素）。
	if got := seoSetHTMLLang(`<!doctype html><head></head>`, "en"); got != `<!doctype html><head></head>` {
		t.Fatalf("找不到 <html> 时必须原样返回：got %q", got)
	}
	// 替换腿的特例：<html> 上还有别的属性时只换 lang，其余属性一字不动。
	if got := seoSetHTMLLang(`<html class="no-js" lang='zh-CN'>`, "en"); got != `<html class="no-js" lang="en">` {
		t.Fatalf("替换 lang 时不许动其它属性：got %q", got)
	}
}

// TestProductPageHTMLLangMatchesHreflangCode F-01 接线腿（对外页直出面）：
// 根属性与同一请求的 hreflang 自指码**同源**，且即使在没铺 hreflang 的语种上也是合法 BCP47。
func TestProductPageHTMLLangMatchesHreflangCode(t *testing.T) {
	srv, _ := newProductAPIServer(t)
	srv.Dist = newProductDist(t)
	p, err := srv.Store.CreateProduct(1, store.ProductInput{Name: "整机产品"})
	if err != nil {
		t.Fatalf("建档失败: %v", err)
	}
	if err := srv.Store.SetProductStatus(1, p.ID, store.ProductStatusLive); err != nil {
		t.Fatalf("切 live 失败: %v", err)
	}
	row, ok, err := srv.Store.GetProductScoped(1, p.ID)
	if err != nil || !ok {
		t.Fatalf("读回产品失败 ok=%v err=%v", ok, err)
	}
	base := "/p/" + row.TenantCode + "/" + row.PageCode

	// ja：站点码表里的语种（会被铺进 hreflang），根属性必须与那条 hreflang 的码逐字相同。
	if code, page := callHTML(t, srv, base+"?lang=ja"); code != 200 {
		t.Fatalf("ja 直出应 200，实得 %d", code)
	} else {
		if !strings.Contains(page, `<html lang="ja"`) {
			t.Fatalf(`ja 请求的 <html lang> 必须是 "ja"，实得 %s`, page[:min(len(page), 200)])
		}
		if !strings.Contains(page, `hreflang="ja"`) {
			t.Fatalf("ja 请求必须铺 hreflang=\"ja\"（两处码源同源的对照腿）")
		}
	}
	// zh_hant：内部码带下划线，根属性必须是 zh-Hant（BCP47），否则前端 html:lang 档位静默不命中。
	if _, page := callHTML(t, srv, base+"?lang=zh_hant"); true {
		if !strings.Contains(page, `<html lang="zh-Hant"`) {
			t.Fatalf(`zh_hant 请求的 <html lang> 必须是 BCP47 形态 "zh-Hant"，实得 %s`, page[:min(len(page), 200)])
		}
		if strings.Contains(page, `lang="zh_hant"`) {
			t.Fatalf("根属性不许出现内部下划线码（浏览器不认）")
		}
	}
}

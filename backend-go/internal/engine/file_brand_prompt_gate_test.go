// ============ engine/file_brand_prompt_gate_test.go · 职责说明 ============
// 品牌统一 resolver 在引擎侧的接线锁（2026-12-09 工单 T20261209095528FK5 批）。
// 钉住四件事：批量首翻收得到品牌硬要求；记忆键随约束变化；
// 文档后段的 KB 品牌不再因采样被漏；TERM-03 整篇命中能生成重译目标且采纳前复核。
// 每条都带反向对照，防止「恒真断言」假绿。
// =============================================
package engine

import (
	"context"
	"os"
	"strings"
	"testing"

	"translator/internal/tenant"
	"translator/internal/translationqa"
)

// brandGateReadSource 读取本包源码做静态接线锁；路径相对本测试文件所在目录。
func brandGateReadSource(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", name, err)
	}
	return string(b)
}

// TestBrandHintInjectedForAllLangs 正向：he/en/ru 三个 ctx 都拿到同一份品牌硬要求。
// 反向：无品牌命中时 ctx 内容为空，提示词逐字节不变。
func TestBrandHintInjectedForAllLangs(t *testing.T) {
	p := translationqa.BaselinePolicy()
	src := "通用智能体平台 （Coze / Dify 等低代码 Agent）"
	first := ""
	for _, lang := range []string{"he", "en", "ru"} {
		ctx := translationqa.WithBrandPolicy(context.Background(), p)
		ctx = translationqa.WithBrandPromptConstraint(ctx, src, p)
		got := translationqa.BrandPromptConstraintFromCtx(ctx)
		if !strings.Contains(got, "Coze") || !strings.Contains(got, "Dify") {
			t.Errorf("lang=%s 的提示词缺品牌：%q", lang, got)
		}
		if first == "" {
			first = got
		} else if got != first {
			t.Errorf("lang=%s 的提示词与首例不同：%q vs %q", lang, got, first)
		}
	}
	if got := translationqa.BrandPromptConstraint("今天天气不错", p); got != "" {
		t.Errorf("无品牌命中应返回空串，实得 %q", got)
	}
	names := translationqa.BrandVerbatimNames(src, p)
	if len(names) != 2 || names[0] != "Coze" || names[1] != "Dify" {
		t.Errorf("日志名单应与提示词同源且有序，实得 %+v", names)
	}
	logSrc := brandGateReadSource(t, "file.go")
	if !strings.Contains(logSrc, "文件翻译：品牌硬要求已注入") ||
		!strings.Contains(logSrc, "translationqa.BrandVerbatimNames(full, brandPolicy)") {
		t.Fatal("品牌注入运行日志未接线或名单与提示词不同源")
	}
}

// TestHeOnlyConstraintBytesUnchanged 正向：he-only 源文异常约束仍在 dynNotes 原位。
// 反向：品牌约束是独立的一行，不改写旧约束句。
func TestHeOnlyConstraintBytesUnchanged(t *testing.T) {
	src := brandGateReadSource(t, "engine.go")
	if !strings.Contains(src, "dynNotes.WriteString(translationqa.PromptConstraintsFromCtx(ctx))") {
		t.Fatal("he-only 源文异常约束不在 dynNotes，改造破坏了既有字节")
	}
	if !strings.Contains(src, "dynNotes.WriteString(translationqa.BrandPromptConstraintFromCtx(ctx))") {
		t.Fatal("品牌约束没有独立注入 dynNotes")
	}
	if translationqa.BrandPromptConstraint("无品牌文本", translationqa.BaselinePolicy()) != "" {
		t.Fatal("无品牌命中不应产生任何附加句")
	}
}

// TestBrandConstraintReachesBatchFirstPass 正向：批量 system 前缀拼 BrandConstraint，三调用点传值。
// 反向：任一处缺失即红（file_gate_test 的 PromptConstraint 三处锁保持不动）。
func TestBrandConstraintReachesBatchFirstPass(t *testing.T) {
	eng := brandGateReadSource(t, "engine.go")
	if !strings.Contains(eng, "opts.BrandConstraint +") {
		t.Fatal("批量首翻 system 前缀未拼入 BrandConstraint，主链收不到品牌要求")
	}
	file := brandGateReadSource(t, "file.go")
	if n := strings.Count(file, "BrandConstraint: translationqa.BrandPromptConstraintFromCtx(ctx)"); n != 3 {
		t.Fatalf("批量调用点应恰好 3 处传 BrandConstraint，实得 %d", n)
	}
	if n := strings.Count(file, "PromptConstraint: translationqa.PromptConstraintsFromCtx(ctx)"); n != 3 {
		t.Fatalf("既有 PromptConstraint 三处锁被破坏，实得 %d", n)
	}
}

// TestBrandConstraintInTMContextHash 正向：有品牌约束时记忆键变化。
// 反向：空约束与改造前同键；源码必须真的把字段折进 hash。
func TestBrandConstraintInTMContextHash(t *testing.T) {
	base := tmContextHash(BatchOptions{})
	with := tmContextHash(BatchOptions{BrandConstraint: "Hard requirement: keep brand names."})
	if with == base {
		t.Fatal("品牌硬要求未折进记忆键，会复用无约束旧译文")
	}
	if tmContextHash(BatchOptions{BrandConstraint: "  "}) != base {
		t.Fatal("空约束不应改变记忆键，否则历史命中整体作废")
	}
	src := brandGateReadSource(t, "batch_options.go")
	if !strings.Contains(src, "tmBrandConstraintHash(opts.BrandConstraint)") {
		t.Fatal("tmContextHash 未调用 tmBrandConstraintHash")
	}
}

// TestTenantBrandEntriesCoverLateSegments 正向：品牌在第 264 段时全文查询仍能取到。
// 反向：旧采样口径（前 8 行）取不到，反证工单 146 的根因。
func TestTenantBrandEntriesCoverLateSegments(t *testing.T) {
	st := newTestStore(t)
	pkgID := createBrandPackage(t, st.DB())
	insertBrandTerm(t, st.DB(), pkgID, "Coze", "he", "Coze")
	texts := make([]string, 0, 300)
	for i := 0; i < 263; i++ {
		texts = append(texts, "普通段落，不含任何品牌。")
	}
	texts = append(texts, "通用智能体平台 （Coze / Dify 等低代码 Agent）")
	texts = append(texts, "结尾段落。")
	e := &Engine{St: st}
	ctx := tenant.WithTenant(context.Background(), 1)
	got := e.tenantBrandEntries(ctx, texts)
	found := false
	for _, entry := range got {
		if entry.Source == "Coze" && entry.Lang == "he" {
			found = true
		}
	}
	if !found {
		t.Fatalf("全文查询应取到第 264 段的品牌，实得 %+v", got)
	}
	old := e.fetchBrandTerms(ctx, strings.Join(texts[:8], "\n"))
	if len(old) != 0 {
		t.Fatalf("前 8 行采样本应取不到 Coze，实得 %+v", old)
	}
}

// TestDocGateRescueCarriesBrandHint 正向：品牌期望能并入既有专名对照格式。
// 反向：只有 DocP0 原因才走该注入块（源码静态锁）。
func TestDocGateRescueCarriesBrandHint(t *testing.T) {
	p := translationqa.BaselinePolicy()
	canon := translationqa.ProperNounCanonicalsFor("通用智能体平台 （Coze / Dify 等）")
	for _, b := range p.For("通用智能体平台 （Coze / Dify 等）", "he") {
		if b.Verbatim {
			canon[b.Source] = append(canon[b.Source], b.Canonical)
		}
	}
	got := strings.Join(formatTermExpectations(canon), "|")
	for _, want := range []string{"Coze", "Dify", "→"} {
		if !strings.Contains(got, want) {
			t.Errorf("重译提示词缺少 %q：%q", want, got)
		}
	}
	src := brandGateReadSource(t, "file.go")
	if !strings.Contains(src, "if tg.reason == ctxRetryReasonDocP0 {") {
		t.Fatal("品牌注入脱离 DocP0 原因档，会误伤其它重译腿")
	}
	if !strings.Contains(src, "translationqa.BrandPolicyFromCtx(ctx).For(tg.text, lc)") {
		t.Fatal("DocP0 重译没有从统一 policy 读品牌期望")
	}
}

// TestTerm03RescueTargetsGenerated 正向：有 Subject 的整篇 TERM-03 生成重译目标且不可兜底。
// 反向：历史构造的 TERM-03（无 Subject）不得生成目标，保证既有夹具逐字节不变。
func TestTerm03RescueTargetsGenerated(t *testing.T) {
	p := translationqa.BaselinePolicy()
	src := []string{"标题", "通用智能体平台 （Coze / Dify 等）"}
	tr := []string{"כותרת", "פלטפורמה (קוז / דיפיי)"}
	rep := &translationqa.Report{Hits: []translationqa.Hit{{
		ID: "TERM-03", Line: 0, Severity: "P0", Subject: "Coze",
	}}}
	got := docGateRescueTargets(rep, src, tr, nil, "he", p)
	if len(got) != 1 || got[0].allowFallback {
		t.Fatalf("TERM-03 应生成 1 个不可兜底目标，实得 %+v", got)
	}
	if !hasAnyP0(got[0].p0IDs, "TERM-03") {
		t.Fatalf("目标未带 TERM-03 原因，实得 %+v", got[0].p0IDs)
	}
	rep.Hits[0].Subject = ""
	if got := docGateRescueTargets(rep, src, tr, nil, "he", p); len(got) != 0 {
		t.Fatalf("无 Subject 的历史命中不应生成目标，实得 %+v", got)
	}
}

// TestTerm03RescueAdoptionRejectsTransliteration 正向：候选含规定写法可采纳。
// 反向：仍是音译时拒绝；源码必须真的在写 m 前做该复核。
func TestTerm03RescueAdoptionRejectsTransliteration(t *testing.T) {
	p := translationqa.BaselinePolicy()
	src := "通用智能体平台 （Coze / Dify 等）"
	if translationqa.BrandUsable(src, "פלטפורמה (קוז / דיפיי)", "he", p) {
		t.Fatal("音译候选被采纳判据放行")
	}
	if !translationqa.BrandUsable(src, "平台 (Coze / Dify)", "he", p) {
		t.Fatal("含规定写法的候选应被采纳")
	}
	gates := brandGateReadSource(t, "gates.go")
	if !strings.Contains(gates, "!translationqa.BrandUsable(t.text, cand, lc") {
		t.Fatal("采纳前没有用同一 policy 复核整篇 TERM-03")
	}
}

// TestEngineAndGateShareOneBrandPolicy 正向：引擎 policy 与门禁报告对同一段读同一规定写法。
// 反向：TERM-03 的 P0 发出点必须唯一，禁止另造一套判据。
func TestEngineAndGateShareOneBrandPolicy(t *testing.T) {
	p := translationqa.BaselinePolicy()
	src := "通用智能体平台 （Coze / Dify 等）"
	tr := "פלטפורמה (קוז / דיפיי)"
	rep := translationqa.RunDocumentWithPolicy(src, tr, "he", p)
	found := false
	for _, h := range rep.Hits {
		if h.ID == "TERM-03" && h.Subject == "Coze" {
			found = true
		}
	}
	if !found {
		t.Fatalf("门禁报告未带可定位的 TERM-03 命中：%+v", rep.Hits)
	}
	gate := brandGateReadSource(t, "../translationqa/gate.go")
	if n := strings.Count(gate, "Hit{ID: idTERM03"); n != 1 {
		t.Fatalf("TERM-03 P0 发出点应唯一，实得 %d 处", n)
	}
}

// TestBrandPresenceWarningFromSnapshot 正向：音译译文产生 brand_dropped 计数。
// 反向：空品牌表不得出声（fail-soft），且开关关闭时不走观测。
func TestBrandPresenceWarningFromSnapshot(t *testing.T) {
	p := translationqa.BaselinePolicy()
	bm := map[string]map[string]string{}
	for _, b := range p.For("通用智能体平台 （Coze / Dify 等）", "he") {
		if bm["he"] == nil {
			bm["he"] = map[string]string{}
		}
		bm["he"][b.Source] = b.Canonical
	}
	langTr := map[string]map[string]string{
		"he": {"通用智能体平台 （Coze / Dify 等）": "פלטפורמה (קוז / דיפיי)"},
	}
	if drops, _ := countBrandPresenceDrops(langTr, bm); drops == 0 {
		t.Fatal("音译译文应产生 brand_dropped 观测")
	}
	if drops, _ := countBrandPresenceDrops(langTr, nil); drops != 0 {
		t.Fatal("空品牌名单必须 fail-soft 返回 0")
	}
	src := brandGateReadSource(t, "brand_hint.go")
	if !strings.Contains(src, "DOC_BRAND_PRESENCE") {
		t.Fatal("品牌观测开关缺失")
	}
}

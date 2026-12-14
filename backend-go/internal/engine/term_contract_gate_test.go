// ============ term_contract_gate_test.go · 工单150 A2/A3/A4：术语全量送达与预算分层 ============
// D2 形状锁：三个生成腿（批量 user / 逐段 dynNotes / 复核批）都接术语契约，且只在 user 可变区。
// D3 行为锁：>2000 rune 长文中后段术语也能取到；硬约束不占 12 条软预算。
// ============================================
package engine

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"translator/internal/adaptive"
	"translator/internal/config"
	"translator/internal/llm"
)

// TestTermContractSourceFullText A2：ctx 载体必须用全量源文（采样外的尾部术语也能命中）。
func TestTermContractSourceFullText(t *testing.T) {
	head := strings.Repeat("普通内容 ", 1000) // >2000 rune
	tail := "科目"
	ctx := WithTermContractSource(context.Background(), []string{head, tail})
	note := termContractNote(nil, ctx, "he", 12)
	if !strings.Contains(note, "科目→סעיף") {
		t.Fatalf("尾部（采样外）术语必须进入契约，实得 %q", note)
	}
}

// TestTermContractNoopWithoutData A2：未注入源文 / 无数据语种 no-op。
func TestTermContractNoopWithoutData(t *testing.T) {
	if got := termContractNote(nil, context.Background(), "he", 12); got != "" {
		t.Fatalf("未注入源文应 no-op，实得 %q", got)
	}
	ctx := WithTermContractSource(context.Background(), []string{"线索"})
	if got := termContractNote(nil, ctx, "xx-none", 12); got != "" {
		t.Fatalf("无数据语种应 no-op，实得 %q", got)
	}
}

// TestTermContractSwitchOffIsNoop §三关档对照：TERM_CONTRACT_FULLTEXT=0 时三处注入一律空串，
// 重新打开后同一夹具必须恢复——防止"关档恒空"的空转锁（反向对照）。
func TestTermContractSwitchOffIsNoop(t *testing.T) {
	ctx := WithTermContractSource(context.Background(), []string{"线索 科目"})
	t.Setenv("TERM_CONTRACT_FULLTEXT", "0")
	if got := termContractNote(nil, ctx, "he", 12); got != "" {
		t.Fatalf("关档后批量 user 契约应为空，实得 %q", got)
	}
	if got := termContractNoteForText(nil, "科目", "he"); got != "" {
		t.Fatalf("关档后逐段兜底契约应为空，实得 %q", got)
	}
	t.Setenv("TERM_CONTRACT_FULLTEXT", "1")
	if got := termContractNote(nil, ctx, "he", 12); !strings.Contains(got, "线索→לידים") {
		t.Fatalf("开档后同一夹具必须恢复，实得 %q", got)
	}
	// 形状锁：开关函数必须带 Engine，调用点不许再传 nil（否则 system_config 档位永远读不到）。
	src, _ := os.ReadFile("term_contract.go")
	if strings.Contains(string(src), "termContractEnabled(nil)") {
		t.Fatal("开关调用传 nil，system_config 档位被短路（只剩 env 生效）")
	}
}

// TestTermLegSwitchesOffIsNoop §三关档对照：两条降级/救援开关关档后判据消失，
// 重开后恢复（反向对照，防恒假锁）。ADAPTIVE_RATE_LIMIT 由 adaptive/aimd_test.go 覆盖。
func TestTermLegSwitchesOffIsNoop(t *testing.T) {
	t.Setenv("TERM_CONSTRAINT_ALL_LEGS", "0")
	if termConstraintAllLegsEnabled(nil) {
		t.Error("TERM_CONSTRAINT_ALL_LEGS=0 时降级腿保约束应关闭")
	}
	t.Setenv("TERM_CONSTRAINT_ALL_LEGS", "1")
	if !termConstraintAllLegsEnabled(nil) {
		t.Error("TERM_CONSTRAINT_ALL_LEGS=1 时降级腿保约束应恢复")
	}
	t.Setenv("TERM_RESCUE_TARGET", "0")
	if termRescueEnabled() {
		t.Error("TERM_RESCUE_TARGET=0 时救援采纳术语条款应关闭")
	}
	t.Setenv("TERM_RESCUE_TARGET", "1")
	if !termRescueEnabled() {
		t.Error("TERM_RESCUE_TARGET=1 时救援采纳术语条款应恢复")
	}
}

// TestTermContractHardNotBudgeted A4：TERM-01 硬约束不参与 12 条软预算截断。
func TestTermContractHardNotBudgeted(t *testing.T) {
	// 造 19 词全命中（glossary 全部词），软预算给 1：硬约束仍须全部出现在契约里。
	src := "线索 成交 到店 评分模型 分层分组引擎 归因 知识库 接口 科目 战败 沉睡 AI POC 阿联酋 欧美 第三方 越投越准 孵化池 副本"
	ctx := WithTermContractSource(context.Background(), []string{src})
	note := termContractNote(nil, ctx, "he", 1)
	hardSection := note
	// 逐条硬约束（documentBlacklist 9 条）必须都在（不受软预算=1 影响）。
	for _, term := range []string{"线索→לידים", "评分模型→מודל ניקוד", "科目→סעיף", "POC→"} {
		if !strings.Contains(hardSection, term) {
			t.Errorf("硬约束 %q 被软预算截掉：%q", term, note)
		}
	}
	// 软条目确实被预算限制：非硬约束条目（如 沉睡）不应全量出现。
	if strings.Contains(note, "沉睡→") {
		t.Error("软条目应受 softBudget=1 限制，不应全量出现")
	}
}

// TestTermContractWiredAtAllEntries D2：批量 user / 逐段 dynNotes / 改写腿三处都接了契约。
func TestTermContractWiredAtAllEntries(t *testing.T) {
	eng, err := os.ReadFile("engine.go")
	if err != nil {
		t.Fatal(err)
	}
	src := stripGoCommentsForGate(string(eng))
	// 批量 user 消息（callBatch）：termContractNote 必须出现，且不在 sysBatch 构造里。
	if !strings.Contains(src, `if tcn := termContractNote(e, ctx, targetLang, 12); tcn != "" {`) {
		t.Fatal("批量首翻 user 消息缺术语契约")
	}
	// 逐段 dynNotes：termContractNoteForText 必须在 dynNotes 段。
	if !strings.Contains(src, "dynNotes.WriteString(termContractNoteForText(e, zhText, targetLang))") {
		t.Fatal("逐段兜底腿 dynNotes 缺术语契约")
	}
	// 改写腿 translateWithFeedbackEx：ctxNote 必须接契约。
	if !strings.Contains(src, "ctxNote += termContractNoteForText(e, zhText, targetLang)") {
		t.Fatal("降级改写腿 ctxNote 缺术语契约")
	}
	// file.go 的 qaTerms 必须用全量 texts，不是 qaSample。
	file, _ := os.ReadFile("file.go")
	if !strings.Contains(string(file), "translationqa.TermsFor(strings.Join(texts, \"\\n\"), lc)") {
		t.Fatal("file.go 定稿术语注入仍用 qaSample，采样外术语收不到")
	}
	// 反向对照：termContractNote 绝不能进 sysBatch（B4 稳定缓存前缀）。
	idx := strings.Index(src, "sysBatch")
	if idx >= 0 && strings.Contains(src[idx:idx+400], "termContractNote") {
		t.Fatal("术语契约进了 sysBatch 稳定前缀，会打碎缓存")
	}
}

// TestTermContractWiredAtRescueAndReviewEntries D2 补锁：方案点名的四条入口
// （retranslateWithContextTargets / ReviewTranslation / ReviewTranslationBatch / DocP0 救援）
// 必须各自接到术语读数或术语载荷，防"只改函数没接调用点"在救援/复核链复发。
func TestTermContractWiredAtRescueAndReviewEntries(t *testing.T) {
	eng, err := os.ReadFile("engine.go")
	if err != nil {
		t.Fatal(err)
	}
	src := stripGoCommentsForGate(string(eng))
	funcBody := func(s, sig string) string {
		i := strings.Index(s, sig)
		if i < 0 {
			return ""
		}
		rest := s[i:]
		if j := strings.Index(rest[1:], "\nfunc "); j > 0 {
			return rest[:j+1]
		}
		return rest
	}
	for _, sig := range []string{
		"func (e *Engine) ReviewTranslation(",
		"func (e *Engine) reviewBatchChunkDepth(",
	} {
		body := funcBody(src, sig)
		if body == "" {
			t.Fatalf("缺复核入口 %s", sig)
		}
		if !strings.Contains(body, "reviewTermsBlock(e,") {
			t.Fatalf("%s 未接同源术语载荷", sig)
		}
	}
	file, err := os.ReadFile("file.go")
	if err != nil {
		t.Fatal(err)
	}
	fsrc := stripGoCommentsForGate(string(file))
	body := funcBody(fsrc, "func (e *Engine) retranslateWithContextTargets(")
	if body == "" {
		t.Fatal("缺上下文重译入口")
	}
	if !strings.Contains(body, `termContractReadout(ctx, lc, "retranslate", 12)`) {
		t.Fatal("救援腿 D1 读数未接线")
	}
	if !strings.Contains(body, "translationqa.TermP0Violation(tg.text") {
		t.Fatal("救援采纳层未接术语判据")
	}
	if !strings.Contains(body, "WithSegmentTermExpectations") {
		t.Fatal("DocP0 定点重译未接专名/术语期望")
	}
}

// TestAdaptiveWaitObserveSameDomain E2/E3 行为锁：429 退避必须作用到同域的下一次 Wait。
// 旧实现 Wait 按 (endpoint,model) 查、Observe 按 (+keyFP) 记，两次域键不同 ⇒
// 形状锁全绿但 AIMD 在现网恒空转。这里用真实 StatusError + 真实控制器现跑一次。
func TestAdaptiveWaitObserveSameDomain(t *testing.T) {
	t.Setenv("ADAPTIVE_RATE_LIMIT", "1")
	const key = "sk-testing-key-123456"
	d := adaptive.Domain{Endpoint: "https://gate.example/v1", Model: "review-model", KeyFP: llm.KeyFingerprint(key)}
	adaptiveCtl.Reset(d)
	t.Cleanup(func() { adaptiveCtl.Reset(d) })
	se := &llm.StatusError{Code: 429, Endpoint: d.Endpoint, Model: d.Model,
		KeyFingerprint: d.KeyFP, RetryAfter: 250 * time.Millisecond}
	(&Engine{}).adaptiveObserve(context.Background(), d.Endpoint, d.Model, key, se)
	if iv := adaptiveCtl.IntervalOf(d); iv <= 0 {
		t.Fatalf("429 后同域间隔应增长，实得 %v", iv)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if werr := (&Engine{}).adaptiveWaitBefore(ctx, d.Endpoint, d.Model, key, 0); werr == nil {
		t.Fatal("退避未作用到同域下一次 Wait（域键不一致，AIMD 空转）")
	}
}

// TestAdaptiveRateWired E3：自适应调速接进复核腿与批量链。
func TestAdaptiveRateWired(t *testing.T) {
	reason, err := os.ReadFile("review_reason.go")
	if err != nil {
		t.Fatal(err)
	}
	// ★ 方案 B5（2026-12-13）：adaptiveReviewDefaultRPM 由常量改为**方法**（档位三级
	// env > system_config > 默认 50），源码锚点同步到带 () 的调用形态。
	if n := strings.Count(string(reason), "e.adaptiveWaitBefore(ctx, base, model, key, e.adaptiveReviewDefaultRPM())"); n < 2 {
		t.Fatalf("复核腿流式/非流式两支都应按域调速，实得 %d 处", n)
	}
	if !strings.Contains(string(reason), "e.adaptiveObserve(ctx, base, model, key, err)") {
		t.Fatal("复核腿调用后须观测结果更新 AIMD")
	}
	eng, _ := os.ReadFile("engine.go")
	if !strings.Contains(string(eng), "if werr := e.adaptiveWaitBefore(ctx, base, model, key, 0); werr != nil {") {
		t.Fatal("批量链未按域调速")
	}
	// ★ 二次核验补锁：Wait 与 Observe 必须共用同一把域函数（含 key 指纹）。
	// 旧实现 Wait 按 (endpoint,model)、Observe 按 (+keyFP)，429 退避写进另一把域键，
	// 后续请求永远等不到——形状相似但语义空转，必须钉死。
	rate, _ := os.ReadFile("adaptive_rate.go")
	if !strings.Contains(string(rate), "KeyFP: llm.KeyFingerprint(key)") {
		t.Fatal("Wait 域缺 key 指纹，与 Observe 不同域")
	}
	if n := strings.Count(string(rate), "adaptiveDomainFromStatus(endpoint, model, key"); n < 2 {
		t.Fatalf("Wait/Observe 未共用同一域函数，实得 %d 处", n)
	}
	// E4：404 不回落初翻模型（cfgFail 分支必须在 single fallback 之前短路）。
	if !strings.Contains(string(eng), "if err != nil && !cfgFail {") {
		t.Fatal("404/401 配置故障未 fail-fast，仍会回落初翻模型掩盖")
	}
	// E4 二次核验补锁：file.go 的上下文重译腿（StageReview）拿到 404/401 后，
	// 必须在"回落初翻模型"那一行之前打降级标并短路，不能只靠 SingleLangTranslate 内部。
	file, _ := os.ReadFile("file.go")
	iCfg := strings.Index(string(file), "if code, cfgFail := isUpstreamConfigFailure(err); cfgFail {")
	iFallback := strings.Index(string(file), "e.SingleLangTranslate(cctx, seg, targetLang, nil, DetectSourceLang(seg), config.StageAIInitial)")
	if iCfg < 0 || iFallback < 0 || iCfg > iFallback {
		t.Fatal("文件救援腿的 404/401 配置故障未在初翻回落前短路打标")
	}
}

// TestAdaptiveSwitchEnvOverDB §7.4：调速总开关「env > system_config > 默认开」。
//
// 三条读数必须都在：库关 env 未表态 ⇒ 关；库关但 env=1 ⇒ 开（env 优先）；
// 库开而 env=0 ⇒ 关。只测前两条会让「env 关不掉库里的开」这种半套优先级一路绿。
func TestAdaptiveSwitchEnvOverDB(t *testing.T) {
	s := newTestStore(t)
	if err := s.SetConfig("adaptive_rate_limit", "0"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADAPTIVE_RATE_LIMIT", "")
	if adaptiveRateLimitEnabled(&Engine{St: s}) {
		t.Fatal("库里 adaptive_rate_limit=0 时应关闭")
	}
	t.Setenv("ADAPTIVE_RATE_LIMIT", "1")
	if !adaptiveRateLimitEnabled(&Engine{St: s}) {
		t.Fatal("env=1 必须压过库里的 0（env > system_config）")
	}
	if err := s.SetConfig("adaptive_rate_limit", "1"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADAPTIVE_RATE_LIMIT", "off")
	if adaptiveRateLimitEnabled(&Engine{St: s}) {
		t.Fatal("env=off 必须压过库里的 1")
	}
	// 非法 env 不算表态：继续读库（拼错一个词不许把限流阀关掉）。
	t.Setenv("ADAPTIVE_RATE_LIMIT", "maybe")
	if !adaptiveRateLimitEnabled(&Engine{St: s}) {
		t.Fatal("非法 env 应回落到库内 1，实得关闭")
	}
}

// TestAdaptiveRPMFromStageCandidates §7.3 E2：初始间隔必须按声明配额派生。
//
// 判据只看「能按 (端点,模型) 找到那个 RPM」与「端点末尾斜杠不同也算同一域」，
// 不在测试里复制 60s/rpm 的换算（那是 Controller.Seed 的射程，见 adaptive 包用例）。
func TestAdaptiveRPMFromStageCandidates(t *testing.T) {
	s := newTestStore(t)
	sm := config.StageModels{
		"review": {
			APIBase: "https://gw.example/v1/",
			Model:   "review-model",
			Candidates: []config.StageCandidate{
				{APIBase: "https://gw.example/v1", Model: "review-model", RPM: 50},
				{APIBase: "https://gw.example/v1", Model: "backup-model", RPM: 20},
			},
		},
	}
	raw, err := json.Marshal(sm)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetConfig("stage_models", string(raw)); err != nil {
		t.Fatal(err)
	}
	e := &Engine{St: s, Cfg: config.C}
	if got := e.adaptiveRPMFor("https://gw.example/v1", "review-model"); got != 50 {
		t.Fatalf("review-model 应读到声明 50 RPM，实得 %d", got)
	}
	if got := e.adaptiveRPMFor("https://gw.example/v1/", "backup-model"); got != 20 {
		t.Fatalf("末尾斜杠不应影响同域匹配，实得 %d", got)
	}
	if got := e.adaptiveRPMFor("https://gw.example/v1", "undeclared"); got != 0 {
		t.Fatalf("未声明的模型必须返回 0（保持不限速），实得 %d", got)
	}
}

// TestAdaptiveWaitLogsDomain E1：真等待必须留一行带域标签的 `adaptive_wait_ms` 读数。
//
// 现网 41 条 429 无法定位是哪个端点/模型/Key 被限，就是因为旧日志没有域标签。
// 这里按源码判（该行只在真等待分支里出现），行为侧由 adaptive 包的 Seed/Wait 用例承担。
func TestAdaptiveWaitLogsDomain(t *testing.T) {
	raw, err := os.ReadFile("adaptive_rate.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	if !strings.Contains(src, `"adaptive_wait_ms"`) {
		t.Fatal("真等待后必须打 adaptive_wait_ms 读数（E1）")
	}
	for _, field := range []string{`"endpoint", d.Endpoint`, `"model", d.Model`, `"key", d.KeyFP`} {
		if !strings.Contains(src, field) {
			t.Fatalf("等待日志缺域标签 %s（排障无法定位是哪把 Key 被限）", field)
		}
	}
	// 开关必须走 Engine（能读 system_config），不许退回包级 env-only 判定。
	if !strings.Contains(src, "adaptiveRateLimitEnabled(e)") {
		t.Fatal("调速开关未接 system_config（§7.4 env > system_config）")
	}
}

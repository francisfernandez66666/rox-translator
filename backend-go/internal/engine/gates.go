// ============ 本文件职责中文说明 ============
// 输出质量闸门：主翻译路径（文本 HandleText / 文件 HandleFile）在翻译完成后对译文
// 施加的约束与文化校验层（整改 R1）。
//   - gateCtx：主翻译路径的质量闸门上下文，自带调用方租户的安全句（避雷词/风格/替换对），
//     避免每条译文逐次查库；newGateCtx 负责加载调用方租户及其共享宿主（租户1）的安全句。
//   - check：对单条译文执行约束闸门 gate.Run（数字/金额/单位/专有名词一致性等硬校验）
//     与语言文化闸门 culture.Run（避雷词/格式/语气），retry=true 时约束项首轮不过带反馈重翻一次。
//   - applyOutputGates / applySegmentGates：分别面向文本主路径与文件主路径的批量闸门校验，
//     返回仅以警告形式透出的违规提示，绝不静默丢弃译文内容。
//
// =============================================
package engine

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"

	"translator/internal/config"
	"translator/internal/culture"
	"translator/internal/fileproc"
	"translator/internal/gate"
	"translator/internal/numberclaim"
	"translator/internal/observability"
	"translator/internal/store"
	"translator/internal/tenant"
	"translator/internal/translationqa"
)

// gateRecheckMax 闸门"检查 + 带反馈重译"的合并计数上限（方案 §6.4 Q2 / D2，2026-11-21 补齐）。
// 默认 2 ＝ 首轮检查 1 次 + 最多 1 次带反馈重译，与补齐前的单次重译行为等价；
// env TRANS_GATE_RECHECK_MAX 可配更大的值做多次重检（如 3 ⇒ 首检 + 2 次重译），
// 空/非法/非正一律回退 2，防止误配置把重译次数放大到成本失控。
// 灰度期间可临时设 1（= 只首检、不重译）观察触发率，见方案 §10 D-2。
func gateRecheckMax() int {
	if v := strings.TrimSpace(os.Getenv("TRANS_GATE_RECHECK_MAX")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return 2
}

// gateCtx 主翻译路径（整改 R1）输出质量闸门上下文：
// 自带调用方租户的安全句（避雷词 / 风格 / 替换对），避免每次逐条查库。
type gateCtx struct {
	safety []*store.KBSafetyPhrase
	e      *Engine
	tid    int64
	orgID  int64
	// ★ H1 术语强制：本批译文共享的术语命中缓存（key=srcLang|source|lang）
	termCache map[string][]gate.TermRequirement
	// ★ 2026-10-29 第十一轮（T-B）：本请求的 KB 可见包白名单（每请求只装配一次）。
	//   用集合而不是 *kb.PackScope，免得 gates.go 为一个字段类型再 import internal/kb。
	allow map[int64]bool
}

// kbAllow 懒装配本请求的可见包白名单（企业/组织链/行业/角色/语言文化）。
//
// 为什么懒：纯模型请求（无 KB）不该为它多查几跳；第一次真要用术语时才装配，
// 之后同一个 gateCtx 复用（gateCtx 是每请求一份）。
func (g *gateCtx) kbAllow(ctx context.Context) map[int64]bool {
	if g.allow == nil {
		g.allow = packAllowSet(g.e.userScope(ctx, g.tid))
	}
	return g.allow
}

// termReqs 查询并缓存「源文命中 → 该语种规定译法」的 KB 术语要求（layer=1）。
//
// ★ 2026-10-29 第十一轮（T-B）：查询范围从「本租户」扩到**当前用户的 KB 可见域**
// （企业/组织链/行业/角色/语言文化；装配规则只由 BuildUserPackScope 一处负责）。
// 为什么不是「tenant 0 全量」：tenant 0 下挂着所有行业包和所有角色包，全量放进来
// ＝财务租户拿到销售术语、两个行业互相冲突（本仓「多把尺子」那一族）。
func (g *gateCtx) termReqs(ctx context.Context, source, lang string) []gate.TermRequirement {
	if g.e == nil || g.e.St == nil || g.tid <= 0 {
		return nil
	}
	srcLang := DetectSourceLang(source)
	key := srcLang + "|" + source + "|" + lang
	if v, ok := g.termCache[key]; ok {
		return v
	}
	ents, err := g.e.St.FindTermsBySubstringAllowed(srcLang, source, g.kbAllow(ctx))
	if err != nil {
		ents = nil
	}
	seen := map[string]int{} // key → out 里主译法的下标（同 source 的其它译法收进 Aliases）
	var out []gate.TermRequirement
	for _, ent := range ents {
		if ent == nil || ent.Layer != 1 || ent.TargetLang != lang {
			continue
		}
		if strings.TrimSpace(ent.SourceText) == "" || strings.TrimSpace(ent.TargetText) == "" {
			continue
		}
		// ★ 2026-10-26 P2-03：目标文本书写系统与目标语言明显不符的脏术语（如 target_lang=en
		//   却把目标写成中文「英语」）不得进入硬闸——否则任何含源词的正文都会被判「未体现」。
		//   入库/导入侧也会拦（api/kb.go、api/admin_kb.go），这里是第二道防线，防存量脏行。
		//   品牌术语（module=brand）豁免：品牌名可能刻意保留汉字（如中文品牌在英文文案里
		//   仍写中文），不能按“书写系统不符”判脏。
		if ent.Module != "brand" && !gate.TargetTextMatchesLang(lang, ent.TargetText) {
			observability.Warn(context.Background(), "跳过目标书写系统不符的术语",
				"term_id", ent.ID, "target_lang", lang, "source_len", len([]rune(ent.SourceText)))
			continue
		}
		// ★ 2026-10-29 第十一轮：同一个 source 只留一条主译法（按 SQL 的 pack_type 优先级取第一条）。
		//   RunWithTerms 要求**每条**要求的 target 都出现；两条不同译法会让这句话永远过不了闸
		//   （每段重翻 + 一条 KB术语遵循 警告），这正是 T-A-0 查重的根因。
		// ★ 2026-11-20（方案 #8）：同 source 的其它译法不再丢弃，收进 Aliases 供未来的
		//   一致性后检/别名判定消费；主译法仍是第一条，ForceTerms/RunWithTerms 口径不变。
		k := strings.ToLower(ent.SourceText) + "\x00" + ent.TargetLang
		if idx, ok := seen[k]; ok {
			if out[idx].Target != ent.TargetText {
				out[idx].Aliases = append(out[idx].Aliases, ent.TargetText)
			}
			continue
		}
		seen[k] = len(out)
		out = append(out, gate.TermRequirement{Source: ent.SourceText, Target: ent.TargetText})
	}
	g.termCache[key] = out
	return out
}

// newGateCtx 构造输出闸门上下文，加载调用方租户及共享宿主（租户1）的安全句。
func (e *Engine) newGateCtx(ctx context.Context) gateCtx {
	gc := gateCtx{e: e, termCache: map[string][]gate.TermRequirement{}}
	if e.St == nil {
		return gc
	}
	tid := tenant.FromContext(ctx)
	gc.tid = tid
	if uid := tenant.UserFromContext(ctx); uid > 0 {
		if u, uerr := e.St.GetUser(uid, tid); uerr == nil && u != nil {
			gc.orgID = u.OrgID
		}
	}
	if tid > 0 {
		if ph, err := e.St.ListSafetyPhrases(tid); err == nil {
			gc.safety = ph
		}
		// 共享宿主（租户1）投放的全局安全句对本租户同样生效
		if ph, err := e.St.ListSafetyPhrases(1); err == nil {
			gc.safety = append(gc.safety, ph...)
		}
	}
	return gc
}

// strictLabelTerm 固定标签的确定性译法：源段逐字等于某条术语源文、≤8 字、且唯一命中。
//
// 为什么需要这一档（2026-10-29 第十一轮 T-C）：现有硬闸只在「译文残留中文源词」时确定性覆写
// （gate.ForceTerms），全英文译文走的是「重翻一次 + 警告」——那一句到底对不对是概率性的。
// 固定 UI 标签（`卖出胜负` 这类）本来就是"一个词对应一个译法"，可以确定性收口。
//
// 边界三条，一条都不许放宽：逐字相等（不是包含）、≤8 字（长句仍走重翻）、唯一命中（两条不同译法不猜）。
func strictLabelTerm(source string, terms []gate.TermRequirement) (string, bool) {
	s := strings.TrimSpace(source)
	if s == "" || len([]rune(s)) > 8 {
		return "", false
	}
	hit, n := "", 0
	for _, t := range terms {
		if strings.TrimSpace(t.Source) == s && strings.TrimSpace(t.Target) != "" {
			hit, n = t.Target, n+1
		}
	}
	if n != 1 {
		return "", false
	}
	return hit, true
}

// check 对单条译文执行约束闸门（gate.Run 8 项硬校验）与语言文化闸门（culture.Run 避雷词/格式/语气）。
// retry=true 时若约束项首轮不过，则带反馈让模型重翻一次（仅文本主路径使用，文件主路径为成本考虑不重翻）。
// 返回（修正后译文，警告列表）；任何情况下均不静默丢弃译文内容（仅以警告形式透出）。
func (g *gateCtx) check(source, lang, translated string, retry bool, e *Engine, ctx context.Context) (string, []string) {
	var warnings []string
	tr := translated
	if strings.TrimSpace(tr) == "" {
		return tr, warnings
	}
	// 1) 约束闸门：数字/金额/单位/专有名词一致性等硬校验
	// ★ H1 术语强制 100%：命中术语且译文残留源术语字面 → 直接以规定译法覆写；
	//   剩余违规（第三种写法）带术语要求重翻一次，仍违规则记警告（不静默放行）。
	terms := g.termReqs(ctx, source, lang)
	if len(terms) > 0 {
		if forced, n := gate.ForceTerms(source, tr, terms); n > 0 {
			tr = forced
			warnings = append(warnings, fmt.Sprintf("%s 术语强制替换 %d 处（KB 规定译法覆写）", langLabel(lang), n))
		}
	}
	// ★ 2026-12-16 方案 §3.2：段级闸门走带认领复核的变体（数字写法由回执放行），
	// resolver=nil/无缓存时与 RunWithTerms 逐字节一致。
	gr := gate.RunWithTermsAndClaims(source, lang, tr, terms, ctx, e.NumberClaims)
	if !gr.Pass {
		// ★ 2026-11-21：复核链路关闭时，这条"带反馈重译"腿（走复核模型）整段不跑；
		//   下面的"未通过质量校验"警告照旧出栈——关的是复核调用，不是闸门本身。
		if retry && e.ReviewEnabled(ctx) {
			// ★ 方案 §6.4 Q2 / D2（2026-11-21 补齐）：把单次带反馈重译扩成可配置的多次重检循环。
			//   合并计数：首轮 gate.RunWithTerms 已算 1 次检查，故再重译 gateRecheckMax()-1 次；
			//   默认 N=2 ⇒ 最多 1 次重译，与补齐前行为逐字节一致（不改变成本/延迟基线）。
			//   每轮重译后立刻重跑闸门，一旦过闸即 break，绝不多做无谓的模型调用。
			for round := 1; round < gateRecheckMax() && !gr.Pass; round++ {
				msg := "请修正以下质量问题后重新翻译：" + firstGateFail(gr.Checks)
				// ★ 重译结果的采纳门槛＝「过闸」∧「过可用性判定」两条同时成立（2026-10-19 现网图片单）。
				//   闸门查的是数字/格式/术语/脚本这几项**形态**，它对「一整句英文指令回显」是放行的；
				//   而重译腿的提示词本身就是一句指令（「请严格按照意见修正重译」），模型偶发把这句
				//   **译成目标语言回吐** ⇒ 过闸即被采纳，客户屏幕上出现
				//   `<target language is reasonable. Please strictly follow the revision suggestions and
				//   retranslate the text.`（现网实证：源段是符号 `<`，闸门打回后重译回吐该句，
				//   它曾覆盖掉 identity 预填的原文）。
				//   IsTranslationUsable 里的 nonLinguisticMustStayVerbatim / hasInstructionEcho 正是
				//   为这一类回显而设，此处漏接＝那道判定对「文件重译腿」完全无感（同 RC-2 的装配级教训：
				//   判定函数存在且有单测，装配漏一处照样复发）。
				// ★ 2026-11-20 P3（用户拍板）：问题段落走**复核模型**（StageReview）重译，
				//   输入只有原文+诊断（TranslateWithFeedback 天然不带初翻）⇒ 不走初翻链路。
				//   采纳门槛用 fileTranslationUsable（含 P0 骨架判据），与写入点同一把尺子。
				//   失败不回落初翻——由上层按"回落原文+md 标注"处理（见 applySegmentGates/review_rescue）。
				// ★ 2026-12-04 C4（四处采纳点之四）：重译腿也一样要过「结构不许变差」这一道。
				//   它是**另一条腿**（带诊断从源文重译，不经 ReviewTranslation*），
				//   漏了这里就等于「结构保真只管润色腿、不管重译腿」——下一份单段件会以另一形态复发。
				//   ⚠️ 基准传**源文**不是旧稿：这一腿的旧稿刚被闸门判为不合格（现网最常见是数字不一致），
				//   拿它当基准会得出「修正错的数字＝丢事实」的反结论，等于把重译腿整个废掉。
				//   新稿在这条合取里本来还要过 `gate.RunWithTerms` 的源文级数字/枚举校验，
				//   这里的源文级结构判定是同一方向的加严。
				if fixed := e.TranslateWithFeedback(ctx, source, lang, msg, config.StageReview); strings.TrimSpace(fixed) != "" &&
					reviewOutputKeepsStructure(source, source, fixed) == "" &&
					e.fileTranslationUsable(ctx, source, fixed, lang) && gate.RunWithTermsAndClaims(source, lang, fixed, terms, ctx, e.NumberClaims).Pass {
					tr = fixed
					gr = gate.RunWithTermsAndClaims(source, lang, tr, terms, ctx, e.NumberClaims) // 采纳后重跑闸门，过闸即止
				}
			}
		}
		if gr = gate.RunWithTermsAndClaims(source, lang, tr, terms, ctx, e.NumberClaims); !gr.Pass {
			// ★ 2026-10-29 第十一轮（T-C）：固定标签（源段逐字等于术语源文、≤8 字、唯一命中）
			//   直接采用规定译法——否则全英文译文只能靠重翻一次（概率性）。长句/包含关系不走这一档。
			if fixed, ok := strictLabelTerm(source, terms); ok && fixed != tr {
				tr = fixed
				if gr = gate.RunWithTermsAndClaims(source, lang, tr, terms, ctx, e.NumberClaims); gr.Pass {
					warnings = append(warnings, fmt.Sprintf("%s 固定标签按术语表采用 %q", langLabel(lang), fixed))
				} else {
					warnings = append(warnings, fmt.Sprintf("%s 固定标签按术语表采用 %q；仍有其他校验未通过(%s)", langLabel(lang), fixed, firstGateFail(gr.Checks)))
				}
			} else {
				warnings = append(warnings, fmt.Sprintf("%s 译文未通过质量校验(%s)", langLabel(lang), firstGateFail(gr.Checks)))
			}
		}
	}
	// 2) 语言文化闸门：输出侧避雷词 / 格式 / 语气校验（仅警告透出，不在主路径静默丢弃）
	cr := culture.Run(lang, tr, g.safety)
	if !cr.Pass {
		warnings = append(warnings, fmt.Sprintf("%s 语言文化提示：%s", langLabel(lang), strings.Join(cr.Reasons, ";")))
	}
	return tr, warnings
}

// enforceTermDrift 术语漂移硬闸（★ 2026-11-23 用户令三项升级之一）：
// 整篇一致性后检（CheckTermConsistency）此前只出 WARN，漂移照样交付。
// 这里在**单段层面**跑同一把尺子：漂移段先带术语反馈重译一次（与 gc.check 的
// 采纳门槛同一把尺子：可用性 ∧ 漂移消除 ∧ 过 RunWithTerms），仍漂移才回落为 WARN——
// 不静默交付，也不无上限烧调用（一次重译封顶，与 gateRecheckMax 口径一致）。
func (g *gateCtx) enforceTermDrift(ctx context.Context, e *Engine, source, lang, tr string, retry bool, terms []gate.TermRequirement, snap []gate.TermRequirement) (string, []string) {
	var warnings []string
	if len(snap) == 0 || strings.TrimSpace(tr) == "" || strings.TrimSpace(source) == "" {
		return tr, warnings
	}
	drifts := gate.CheckTermConsistency(source, tr, snap)
	if len(drifts) == 0 {
		return tr, warnings
	}
	if retry && e.ReviewEnabled(ctx) {
		msg := "请修正以下术语一致性问题后重新翻译：" + drifts[0].Detail
		if fixed := e.TranslateWithFeedback(ctx, source, lang, msg, config.StageReview); strings.TrimSpace(fixed) != "" &&
			e.fileTranslationUsable(ctx, source, fixed, lang) &&
			len(gate.CheckTermConsistency(source, fixed, snap)) == 0 &&
			gate.RunWithTermsAndClaims(source, lang, fixed, terms, ctx, e.NumberClaims).Pass {
			return fixed, warnings
		}
	}
	for _, c := range drifts {
		if !c.Pass {
			warnings = append(warnings, fmt.Sprintf("%s %s（%s）", langLabel(lang), c.Name, c.Detail))
		}
	}
	return tr, warnings
}

// applyOutputGates 文本主路径（HandleText）：对全部目标语言译文做一次性质量闸门校验。
func (e *Engine) applyOutputGates(ctx context.Context, source string, translations map[string]string, retry bool) []string {
	if len(translations) == 0 {
		return nil
	}
	gc := e.newGateCtx(ctx)
	// ★ P3：每个目标语构建一个高频词统一表（KB 词已剔除），注入 ctx 供复核重译腿/一致性后检消费。
	var warnings []string
	for lc, tr := range translations {
		hfCtx := withHighfreqTerms(ctx, e.BuildHighfreqTermTable(ctx, []string{source}, lc, &gc))
		fixed, ws := gc.check(source, lc, tr, retry, e, hfCtx)
		if fixed != tr {
			translations[lc] = fixed
		}
		warnings = append(warnings, ws...)
		warnings = append(warnings, e.highfreqConsistencyCheck(hfCtx, lc, source, translations)...)
	}
	return capWarnings(warnings)
}

// highfreqConsistencyCheck 对单个目标语译文跑高频词一致性后检，漂移则告警（保交付，不判死）。
// 真正的"抽出重译"由 gc.check 的复核重译腿承担（StageReview）；这里只做兜底信号。
func (e *Engine) highfreqConsistencyCheck(ctx context.Context, lc, source string, translations map[string]string) []string {
	tbl := highfreqTermsFromCtx(ctx)
	checks := gate.CheckTermConsistency(source, translations[lc], tbl.AsSnapshot())
	var w []string
	for _, c := range checks {
		if !c.Pass {
			// ★ 2026-12-10 方案 C2：语义统一属润色，只升 P1 进警告面、绝不阻断交付。
			// 前缀把级别显式写给客户/QA，避免被当成硬闸失败。
			w = append(w, fmt.Sprintf("%s [P1] %s", langLabel(lc), c.Detail))
		}
	}
	return w
}

// applySegmentGates 文件主路径（HandleFile）：对流式分段译文按语言做质量闸门校验。
// retry=true 时约束闸门首轮不过则带反馈重翻一次（文件交付物如成本表必须保证数字/格式正确，
// 整改：原「文件不重翻」会导致硬闸失效、错误直接落入成品文件）。
// applySegmentGatesDetailed 是 applySegmentGates 的**带记账**形态：除警告列表外，
// 还回传文档门禁"按原文回退"的段（供 HandleFile 并入 untranslated）。见 gates.go 底部 C3 段。
func (e *Engine) applySegmentGatesDetailed(ctx context.Context, langTranslations map[string]map[string]string, retry bool, texts []string, header string) ([]string, *segGateFallback) {
	return e.applySegmentGatesDetailedRetry(ctx, langTranslations, retry, texts, header, nil)
}

// docGateRescueHooks 文档门禁 P0 定点重译的注入点（两段式）。
//
//   - fetch：给定目标段，返回「源段 → 候选译文」。只拨模型、不写任何账；
//     是否采纳由 gates.go 用**同一道文档门禁**重跑判定（不许由注入点自己说"救回了"）。
//   - commit：某一段的候选被门禁判定采纳后调用，由 file.go 落 TM / 模型命中 / 救回账本。
//
// 其余调用点（含单测里的 &Engine{}）一律传 nil ⇒ 不重译，行为与改造前逐字节一致。
type docGateRescueHooks struct {
	fetch  func(ctx context.Context, lc string, targets []ctxRetryTarget) map[string]string
	commit func(ctx context.Context, lc, src, cand string)
}

// docGateSourcePathKey 是「本次文件工单的源 md 路径」在 ctx 里的载体键。
// 门禁阶段本来拿不到文件路径，方案 A3 要求先临时写回、读回真产物再判 FID-07；
// 只在 HandleFile 调门禁前注入，文本链/单测不注入 ⇒ 逐字保持旧行为。
type docGateSourcePathKey struct{}

// WithDocGateSourcePath 把源 md 路径交给本次门禁调用（只供 FID-07 临时写回用）。
func WithDocGateSourcePath(ctx context.Context, path string) context.Context {
	if path == "" {
		return ctx
	}
	return context.WithValue(ctx, docGateSourcePathKey{}, path)
}

// docGateSourcePathFromCtx 取回本单源文档路径（段号→物理行换算用）。
func docGateSourcePathFromCtx(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	p, _ := ctx.Value(docGateSourcePathKey{}).(string)
	return p
}

// docGateLineMapKey 是「片段 → 物理行号」映射在 ctx 里的载体键（★ H2）。
// 有它时客户可见的段号后面附「（行 N）」，口径与 untranslatedNotesFromSegments
// 的 segmentLineOf 完全一致；没有它（文本链/单测）就只写段号，行为与改造前一致。
type docGateLineMapKey struct{}

// WithDocGateLineMap 把物理行号映射交给本次门禁调用（只影响客户可见文案，不改任何判据）。
func WithDocGateLineMap(ctx context.Context, lm map[string]int) context.Context {
	if len(lm) == 0 {
		return ctx
	}
	return context.WithValue(ctx, docGateLineMapKey{}, lm)
}

// docGateLineMapFromCtx 取回本单的「段号→物理行号」映射（H 条物理行口径）。
// 读不到就回 nil，调用方按原下标退回去，绝不因为缺上下文把整道门拆掉。
func docGateLineMapFromCtx(ctx context.Context) map[string]int {
	if ctx == nil {
		return nil
	}
	lm, _ := ctx.Value(docGateLineMapKey{}).(map[string]int)
	return lm
}

// docCoverage 每个语种的「本单完成度账本」（★ G1）。
//
// 三桶互斥：Translated + Identity + Empty == Total，且 Total 只数**非空段**
// （与 untranslatedNotesFromSegments 跳过空段同口径）。Cause 取本单 run-scoped 主因，
// 取值与复核腿原因码同源（auth / rate_limited / timeout / empty …）。
//
// 为什么必须有这本账：旧形态门禁只看「已译子集」，于是"没译"被当成"译错"——
// 驳回串把上游断掉的 187 段归因成门禁质量问题，客户读到的是一份错误归因。
type docCoverage struct {
	Total      int
	Translated int
	Identity   int
	Empty      int
	Cause      string
}

// docCoverageEnabled G1/G2「完成度账本 + 未译出段进 ack」的 kill-switch（默认开）。
// `DOC_GATE_COVERAGE=0|off|false` ⇒ 回到"只收已译子集"的旧形态（逐字节回退左侧三桶与遍历）。
func docCoverageEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_GATE_COVERAGE"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// docFailureCounter 本单 run-scoped 失败原因计数（G1 的 Cause 来源）。
//
// 复用复核腿的 ctx sink（`withRescueFailSink`/`noteRescueFailure`），因此**不新增第二套通道**；
// 并发的复核腿会同时上报，所以计数必须带锁。tie-break 按固定优先级，保证同一份输入
// 永远得到同一个 cause（读数要可复算，不许每次跑出不同主因）。
type docFailureCounter struct {
	mu sync.Mutex
	n  map[string]int
}

// newDocFailureCounter 建一个空的失败原因计数器（G3 事实句用「主导原因」）。
// 计数只用于点名，不参与门禁通过与否的判定——原因再多也不改变交付策略。
func newDocFailureCounter() *docFailureCounter {
	return &docFailureCounter{n: map[string]int{}}
}

// note 记一次失败原因，供 G3 事实句挑"主导原因"。
func (c *docFailureCounter) note(reason string) {
	if c == nil || reason == "" {
		return
	}
	c.mu.Lock()
	c.n[reason]++
	c.mu.Unlock()
}

// dominant 返回计数最大的原因码；同票按「越不可救越优先」的固定次序取第一个。
func (c *docFailureCounter) dominant() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	order := []string{
		reviewAuth, reviewRateLimited, reviewTimeout,
		reviewBudgetDead, reviewTruncated, reviewEmpty,
		reviewUpstream, reviewCancelled, reviewNoStage, reviewOff,
	}
	best, bestN := "", 0
	for _, k := range order {
		if n := c.n[k]; n > bestN {
			best, bestN = k, n
		}
	}
	return best
}

// docCoverageCauseLabel 把原因码译成客户可读的一档事实话术（AGENTS §19 族一：说清是哪一族）。
// 空串（本单没有观测到失败）/不认识的档位 ⇒ 「上游未返回可用译文」——这是最诚实的兜底：
// 未译出的**事实**成立，只是本单拿不到更细的成因。
func docCoverageCauseLabel(cause string) string {
	switch cause {
	case reviewAuth:
		return "上游鉴权失败"
	case reviewRateLimited:
		return "上游限流"
	case reviewTimeout:
		return "上游超时"
	case reviewEmpty:
		return "模型未返回可用译文"
	case reviewBudgetDead:
		return "模型输出预算耗尽"
	case reviewTruncated:
		return "模型输出被截断"
	case reviewUpstream:
		return "上游不可用"
	case reviewCancelled:
		return "任务已取消"
	case reviewNoStage:
		return "未配置复核模型"
	case reviewOff:
		return "复核模型未启用"
	}
	return "上游未返回可用译文"
}

// docCoverageFactLine 生成驳回串**首行**的事实句（G3）。
//
// 只有真的存在未译出段时才返回非空；多语种时逐语种点名，单语种时按方案原句
// （`本单 {n}/{total} 段未译出（原因：{causeLabel}），已按原文保留并在交付文档末尾点名`）。
// 这一句回答的是"客户拿到的是什么"，门禁命中列在它之后——两件事不许再揉成一句。
func docCoverageFactLine(coverage map[string]docCoverage) string {
	if len(coverage) == 0 {
		return ""
	}
	lcs := make([]string, 0, len(coverage))
	for lc, c := range coverage {
		if c.Empty > 0 {
			lcs = append(lcs, lc)
		}
	}
	if len(lcs) == 0 {
		return ""
	}
	sort.Strings(lcs)
	cause := ""
	parts := make([]string, 0, len(lcs))
	for _, lc := range lcs {
		c := coverage[lc]
		if cause == "" {
			cause = c.Cause
		}
		if len(lcs) == 1 {
			parts = append(parts, fmt.Sprintf("%d/%d 段", c.Empty, c.Total))
		} else {
			parts = append(parts, fmt.Sprintf("%s %d/%d 段", langLabel(lc), c.Empty, c.Total))
		}
	}
	return fmt.Sprintf("本单 %s未译出（原因：%s），已按原文保留并在交付文档末尾点名",
		strings.Join(parts, "、"), docCoverageCauseLabel(cause))
}

// docHitLineLabel 把文档门禁命中的 `Hit.Line` 格式化成客户可读位置（★ H2）。
//
// `Line==0` 是**整篇断言**（不是"第 0 段"）；`Line>0` 是 1 基段号，有物理行号映射时
// 再附「（行 N）」——口径与 untranslatedNotesFromSegments 的 segmentLineOf 完全一致。
// 两处调用点（聚合行 / 逐条告警）必须共用本函数，禁止各拼一遍（否则又会长出两个口径）。
func docHitLineLabel(line int, src string, lm map[string]int) string {
	if line <= 0 {
		return "全文"
	}
	label := fmt.Sprintf("第 %d 段", line)
	if lm != nil && src != "" {
		if phys, ok := lm[src]; ok && phys > 0 {
			label += fmt.Sprintf("（行 %d）", phys)
		}
	}
	return label
}

// docGateProductText 构造「交付产物的文本形态」供 FID-07 判整篇数字守恒。
// ★ 2026-12-10 方案 A3：优先用真实源 md + ApplyAlignedText 临时写回再读回——
// 这是客户真正拿到的产物，专抓「逐段真值对、写回产物错」的脱钩（工单 148 seg26）。
// 没有源路径时（离线 CLI/单测/文本链）退回"逐段交付形态按源序 join"：
// deliveryTranslations 剥残渣 + FoldTranslationNewlines 折行，与写回链同源，
// 保证 FID-07 在离线判据上仍可复现，但不会把结构数字误判为丢失。
func docGateProductText(ctx context.Context, lc string, orderedSrc, orderedTr []string) string {
	if len(orderedSrc) == 0 || len(orderedSrc) != len(orderedTr) {
		return ""
	}
	raw := make(map[string]string, len(orderedSrc))
	for i, s := range orderedSrc {
		raw[s] = orderedTr[i]
	}
	if srcPath := docGateSourcePathFromCtx(ctx); srcPath != "" {
		tmp, err := os.CreateTemp("", "docgate-product-*.md")
		if err == nil {
			name := tmp.Name()
			tmp.Close()
			defer os.Remove(name)
			if werr := fileproc.ApplyAlignedText(".md", srcPath, name, raw); werr == nil {
				if b, rerr := os.ReadFile(name); rerr == nil && len(b) > 0 {
					return string(b)
				}
			} else {
				observability.Warn(ctx, "FID-07 临时写回失败，退回逐段交付形态重建", "lang", lc, "error", werr.Error())
			}
		}
	}
	delivered := deliveryTranslations(lc, raw)
	lines := make([]string, len(orderedSrc))
	for i, s := range orderedSrc {
		lines[i] = fileproc.FoldTranslationNewlines(delivered[s])
	}
	return strings.Join(lines, "\n")
}

// applySegmentGatesDetailedRetry 是 applySegmentGatesDetailed 的实现体（★ 2026-12-08 ②）。
// rescue 为 nil 时与改造前逐字节一致；非 nil 时在 he 文档门禁块内追加「P0 定点重译 + 兜底」。
func (e *Engine) applySegmentGatesDetailedRetry(ctx context.Context, langTranslations map[string]map[string]string, retry bool, texts []string, header string, rescue *docGateRescueHooks) ([]string, *segGateFallback) {
	fallback := &segGateFallback{
		Counts:   map[string]int{},
		Segments: map[string][]string{},
		DocP0:    map[string][]string{},
	}
	if len(langTranslations) == 0 {
		return nil, fallback
	}
	gc := e.newGateCtx(ctx)
	// ★ 2026-12-14 G1：本单完成度账本与失败原因计数。
	//   DOC_GATE_COVERAGE 关 ⇒ 不启用（coverage 空、不装 sink），遍历退回"只收已译子集"，
	//   与改造前逐字节一致（回滚档）。sink 复用复核腿那一份通道，不新造第二套。
	covOn := docCoverageEnabled()
	coverage := make(map[string]docCoverage, len(langTranslations))
	var failCount *docFailureCounter
	if covOn {
		failCount = newDocFailureCounter()
		ctx = withRescueFailSink(ctx, failCount.note)
	}
	// ★ 2026-11-21 用户令「翻译不出的内容要带上下文进复核模型重新翻译」的**闸门侧落点**：
	// 文件链的带反馈重译（check 里那一腿）此前只送「原文 + 驳回意见」，没有语境——
	// 而现网实证的错法恰恰是**语境型**：表格 cell `25–50 万` 被译成 `25–50 אלף ¥`（万→千），
	// 同一列上一行写的是 `450,000–800,000`，只看这一格模型读不出它是什么量级。
	// 所以这里把「表头 ＋ 前后各两段」的语境挂进 ctx，由 translateWithFeedbackEx 拼进提示词。
	// 段索引按**源段首次出现**建表（同一段重复出现在多行时取第一次，够用且确定）。
	idxByText := make(map[string]int, len(texts))
	for i, t := range texts {
		if _, ok := idxByText[t]; !ok {
			idxByText[t] = i
		}
	}
	var warnings []string
	// ★ 2026-12-08 ①：全语言共用一份 P0 汇总。标记词「文档门禁阻断」在一份拒绝串里只许出现一次；
	//   逐 hit 行改成「文档门禁未通过」（不含标记词），由这条聚合行承担阻断与说明。
	//   aggOn=false（DOC_GATE_ALL_BLOCKS=0）时整条腿不启用，逐 hit 行保持旧前缀与旧长度（字节级回退）。
	docGateAgg := make([]string, 0, 8)
	aggOn := docGateAllBlocksEnabled()
	for lc, m := range langTranslations {
		// ★ 2026-11-23：新硬闸的运营配置读数（拉丁白名单 / 全角标点容忍度）。
		//   缺省=内置词表+0 容忍；白名单键 `latin_allowlist_<lang>` 逗号分隔，运营自助扩。
		if e.St != nil {
			if raw, cerr := e.St.GetConfig("latin_allowlist_" + lc); cerr == nil && strings.TrimSpace(raw) != "" {
				gate.SetLatinAllowlist(lc, strings.Split(raw, ","))
			}
			gate.SetCJKPunctMax(lc, e.St.ConfigIntAllowZero("cjk_punct_max", 0))
		}
		// ★ P3：按语言收集全篇源段，构建一次高频词表（KB 已剔除），整篇一致性后检。
		sources := make([]string, 0, len(m))
		for orig := range m {
			sources = append(sources, orig)
		}
		hfCtx := withHighfreqTerms(ctx, e.BuildHighfreqTermTable(ctx, sources, lc, &gc))
		hfSnap := highfreqTermsFromCtx(hfCtx).AsSnapshot()
		for orig, tr := range m {
			if tr == SensitivePlaceholderText { // ★ S8：拦截占位段不进质量闸门
				continue
			}
			// ★ 2026-11-30 译后修复钩子：只处理修复字典里“唯一正确解”的自动条目；
			// 需语境判断的条目不在这里替换，交给后面的 WARN/人工抽检。
			if fixed, n := translationqa.Repair(orig, tr, lc); n > 0 {
				tr = fixed
				m[orig] = fixed
				warnings = append(warnings, fmt.Sprintf("%s 译后修复 %d 处（按修复字典）", langLabel(lc), n))
			}
			// ★ 2026-11-21：带语境重译——这一段若来自源文清单，就把它的表头/邻段挂进 ctx。
			// 取不到索引（文本主路径、或源段与清单对不上）⇒ 原样 ctx，行为与改造前逐字一致。
			segCtx := hfCtx
			if i, ok := idxByText[orig]; ok {
				if note := buildSegmentContext(texts, i, header); strings.TrimSpace(note) != "" {
					segCtx = WithSegmentContext(hfCtx, note)
				}
			}
			fixed, ws := gc.check(orig, lc, tr, retry, e, segCtx)
			if fixed != tr {
				m[orig] = fixed
			}
			warnings = append(warnings, ws...)
			// ★ 术语漂移硬闸（2026-11-23）：单段层面先重译一次，仍漂移才回落 WARN。
			driftTr, dw := gc.enforceTermDrift(ctx, e, orig, lc, fixed, retry, gc.termReqs(segCtx, orig, lc), hfSnap)
			if driftTr != fixed {
				m[orig] = driftTr
			}
			warnings = append(warnings, dw...)
		}
		// 整篇一致性后检（跨段分歧必须整篇看）。
		joinedSrc, joinedTr := strings.Join(sources, "\n"), ""
		for _, s := range sources {
			joinedTr += m[s] + "\n"
		}
		for _, c := range gate.CheckTermConsistency(joinedSrc, joinedTr, highfreqTermsFromCtx(hfCtx).AsSnapshot()) {
			if !c.Pass {
				warnings = append(warnings, fmt.Sprintf("%s %s", langLabel(lc), c.Detail))
			}
		}

		// ★ 2026-11-30 文档级门禁改造：段落级闸门跑完后，再按源文行序跑一次整篇断言。
		// ★ 工单150 A2：从 `lc == "he"` 改为按语种档位选断言集——he 存量 + 任何在 glossary
		// 有术语数据的语种都跑整篇断言；FID-04 长度比仍是 he 专属（RunDocument 内部 lang=="he" 守卫）。
		// 非 he 语种新增的是术语/专名断言，不是把 he 的全套门禁整体搬过去。
		// 行级断言依赖行号对齐，因此这里必须用 texts 的原始顺序，不能用 map 遍历顺序。
		if docGateLangEnabled(lc) {
			// ★ 2026-12-14 G2：`ack`/`ackOn` 的声明必须上移到建表循环**之前**——
			//   未译出段也要写 ack（它们同样「已按原文保留」），而建表时就用到它们。
			//   两处声明必须一起上移：只挪一个会 undefined。
			// ★ 2026-12-08 ③：ack 键是 orderedSrc 的 1 基下标；C3 回退行、② 兜底行与
			//   G2 未译出段都要写进来，否则「已按原文保留」的行会被同一道门禁用 FID-02/03 再判一次（自伤）。
			//   ackOn=false（DOC_GATE_ACK=0）⇒ ack 恒空、兜底腿不执行 ⇒ C3 回到旧的「回退后仍被自己判死」，
			//   这是这一档唯一的回滚出口（② 的三轮重译仍可单独用 DOC_GATE_RESCUE 关）。
			ack := map[int]bool{}
			ackOn := docGateAckEnabled()
			orderedSrc := make([]string, 0, len(texts))
			orderedTr := make([]string, 0, len(texts))
			// ★ 2026-12-14 G1/G2：本语种完成度账本（值拷贝，循环后写回；map 元素不可取址）。
			cov := coverage[lc]
			// buckets 逐段记「这一段落进了哪一桶」（'t' 已译 / 'i' 身份 / 'e' 未译 / 0 空段）。
			// 门禁内还有两条腿会把**已译行**改成按原文交付（C3 枚举回退、② 兜底），
			// 它们必须把账从 translated 挪进 empty——否则事实句会写「0 段未译出」，
			// 而交付文档末尾点名了三段，两处读数互相打脸。
			var buckets []byte
			// ★ 2026-12-14 G2：遍历**全集**（旧形态 `if _, ok := m[s]; ok` 把未译出段整段丢掉，
			//   于是「没译」被当成「译错」，段号也随之整体前移——现网 `第 54 段` 与 `seg_index=197`
			//   差 143 段就是这个形态）。段号必须与 texts 下标等值，H 的判据全靠这一条。
			//   DOC_GATE_COVERAGE 关 ⇒ 逐字节回到旧循环。
			if !covOn {
				for _, s := range texts {
					if _, ok := m[s]; ok {
						orderedSrc = append(orderedSrc, s)
						// ★ 2026-12-10（工单 T20261209231842Z8D）：门禁用**交付产物的形态**判行数。
						// 写回侧 mdApplyLine→mdNormalizeTranslation 会把段内 \n 折成空格，
						// 271 段交付仍是 271 行；若门禁拿 m[s] 原文 join，一段串台的 6 个 \n
						// 会把 271 放大成 277，STR-01 误报整单驳回。折行与写回同一把尺子
						// （fileproc.FoldTranslationNewlines 薄委托 mdFoldNewlines），禁止另写 replacer。
						orderedTr = append(orderedTr, docGateFoldTr(m[s]))
					}
				}
			} else {
				buckets = make([]byte, len(texts))
				for i, s := range texts {
					orderedSrc = append(orderedSrc, s) // 空段也占序位：否则后面的段号整体前移
					v := strings.TrimSpace(m[s])
					switch {
					case strings.TrimSpace(s) == "":
						// 空段：不进三桶（与 untranslatedNotesFromSegments 跳过空段同口径），但占序位。
						orderedTr = append(orderedTr, "")
					case NeedsIdentityDelivery(s):
						// 数字/货币/日期/时间/符号/代码/单字母：交付形态**只能**是它自己。
						// ★ 这不是「未译出」（AGENTS §19 族二），不计 coverage.empty。
						//   判据按**源文**判、不按 m 里存了什么判：identity 段本该不进上游，
						//   谁往 m 里写了什么都不该改变交付形态。
						orderedTr = append(orderedTr, docGateFoldTr(s))
						cov.Identity++
						buckets[i] = 'i'
						if ackOn {
							ack[i+1] = true
						}
					case v != "" && !IsFailurePlaceholder(v):
						orderedTr = append(orderedTr, docGateFoldTr(v))
						cov.Translated++
						buckets[i] = 't'
					default:
						// 真未译出：缺键 / 空串 / `[翻译失败]` 占位。
						// ★ 判据必须与 untranslatedNotesFromSegments 同一把尺子：只认「空 / 占位」，
						//   **不认 `tr == s`**——identity 预填与 C3 回退都是 m[s]==s，拿它当判据会把
						//   数字/日期/符号行整片算成未译出（客户面多出一批指向不存在问题的点名）。
						//   交付形态＝原文，并写 ack：已知未译出，不参与 FID-02/03 判定。
						orderedTr = append(orderedTr, docGateFoldTr(s))
						cov.Empty++
						buckets[i] = 'e'
						if ackOn {
							ack[i+1] = true
						}
					}
					// total 只数非空段（空段只占序位、不进三桶）⇒ 三桶互斥成立。
					if strings.TrimSpace(s) != "" {
						cov.Total++
					}
				}
				coverage[lc] = cov
			}
			// markDeliveredAsSource：门禁内把「已译行」改成按原文交付时调用（idx 为 0 基段下标）。
			// 只挪 't'→'e'，不碰 identity 与本来就未译出的行，保证三桶互斥不被改坏。
			markDeliveredAsSource := func(idx int) {
				if !covOn || idx < 0 || idx >= len(buckets) || buckets[idx] != 't' {
					return
				}
				buckets[idx] = 'e'
				c := coverage[lc]
				if c.Translated > 0 {
					c.Translated--
				}
				c.Empty++
				coverage[lc] = c
			}
			// ★ J2（2026-12-13 工单152）：首判与复判必须**同一把尺**——旧形态首判走 RunDocument
			// （内部 BaselinePolicy），复判走 BrandPolicyFromCtx(ctx)，于是同一行两次判、两套品牌口径，
			// 现网「第 0 段 知识库专名应原样出现」就是首判的多余产物。这里与下面三处复判逐字同源。
			docReport := translationqa.RunDocumentAckWithClaims(ctx, strings.Join(orderedSrc, "\n"), strings.Join(orderedTr, "\n"), docGateProductText(ctx, lc, orderedSrc, orderedTr), lc, ack, translationqa.BrandPolicyFromCtx(ctx), e.NumberClaims)
			// docGateTouched 记录本轮真的发生过修复/回退（供 DOC_GATE_BLOCK 应急档判"该不该补阻断"）。
			docGateTouched := false
			// ★ 2026-12-04 C3：文档门禁从「发现即整单拒」改成「先确定性修、再按原文回退、最后才拒」。
			//   现网工单 T20261202163403KCP 就是被一行 `④ 分发` 丢了 `④` 整单驳回的——那一处
			//   可以纯字符串补回，没理由让客户一份成品都拿不到。只消化 STR-04；其它 P0（行数/
			//   管道符…）不是确定性可修形态，继续阻断（硬修会造出更坏的结果）。
			if docGateRepairEnabled() && translationqa.EnumerationBlocked(docReport) {
				fixedLines, n, bad := repairEnumerationLines(orderedSrc, orderedTr)
				changed := false
				fixedAt := make([]int, 0, n)
				for i := 0; i < len(fixedLines) && i < len(orderedTr); i++ {
					if fixedLines[i] == orderedTr[i] {
						continue
					}
					orderedTr[i] = fixedLines[i]
					m[orderedSrc[i]] = fixedLines[i]
					fixedAt = append(fixedAt, i+1)
					changed = true
				}
				if n > 0 {
					// ★ 2026-12-04 E2：客户面只说人话（段号 + 发生了什么），内部检查码只进日志。
					warnings = append(warnings, fmt.Sprintf("%s 枚举序号已回贴 %d 处（第 %s 段）",
						langLabel(lc), n, joinInts(fixedAt)))
				}
				for _, i := range bad {
					// 回退行**按原文交付**（不是空行、不是坏候选），并计入未译出清单——
					// 否则客户看到的是「全都译了」，而正文里夹着一行中文（AGENTS §19 族一最坏形态）。
					orderedTr[i] = orderedSrc[i]
					m[orderedSrc[i]] = orderedSrc[i]
					markDeliveredAsSource(i) // 账从 translated 挪进 empty（G1 事实句与文末点名同源）
					// ★ 2026-12-08 ③：同批写 ack——回退行是「按原文保留」的决定，
					//   不该被同一道门禁再判一次 FID-02/03（C3 自伤的原形态）。
					if ackOn {
						ack[i+1] = true
					}
					if fallback != nil {
						fallback.Counts[lc]++
						fallback.Segments[lc] = append(fallback.Segments[lc], orderedSrc[i])
					}
					changed = true
					// ★ 2026-12-04 E2：同上，客户面不带检查码。
					warnings = append(warnings, fmt.Sprintf(
						"%s 第 %d 段枚举序号缺失且无法自动回贴，已按原文保留", langLabel(lc), i+1))
				}
				if changed {
					docReport = translationqa.RunDocumentAckWithClaims(ctx, strings.Join(orderedSrc, "\n"), strings.Join(orderedTr, "\n"), docGateProductText(ctx, lc, orderedSrc, orderedTr), lc, ack, translationqa.BrandPolicyFromCtx(ctx), e.NumberClaims)
					docGateTouched = true
				}
			}
			// ★ 2026-12-17 工单 EE8 B2：章节编号 STR-03 的确定性回贴腿，与上面的枚举腿同构。
			//   3.6 源文是合法转义标题、译文真丢了编号 ⇒ 纯字符串贴回源文自己的 raw token
			//   （含 `\.`），不再整单拒；贴不回去的（译行不是标题）按原文交付并点名。
			//   5.4 源文碎片由改法三归档 SA-FRAG，HeadingNumbersBlocked 不再读到它，本腿空转。
			//   独立 kill-switch DOC_HEADING_REPAIR=0 ⇒ 本腿不跑，逐字节回到旧行为。
			if docHeadingRepairEnabled() && translationqa.HeadingNumbersBlocked(docReport) {
				fixedLines, n, bad := repairHeadingNumbers(orderedSrc, orderedTr)
				changed := false
				fixedAt := make([]int, 0, n)
				for i := 0; i < len(fixedLines) && i < len(orderedTr); i++ {
					if fixedLines[i] == orderedTr[i] {
						continue
					}
					orderedTr[i] = fixedLines[i]
					m[orderedSrc[i]] = fixedLines[i]
					fixedAt = append(fixedAt, i+1)
					changed = true
				}
				if n > 0 {
					// 客户面只说人话（段号 + 发生了什么），内部检查码只进日志。
					warnings = append(warnings, fmt.Sprintf("%s 章节编号已回贴 %d 处（第 %s 段）",
						langLabel(lc), n, joinInts(fixedAt)))
				}
				for _, i := range bad {
					// 回退行按原文交付并计入未译出清单（G1 事实句与文末点名同源）。
					orderedTr[i] = orderedSrc[i]
					m[orderedSrc[i]] = orderedSrc[i]
					markDeliveredAsSource(i)
					if ackOn {
						ack[i+1] = true // 与枚举回退同形：按原文保留的决定不再被同一门禁二次判
					}
					if fallback != nil {
						fallback.Counts[lc]++
						fallback.Segments[lc] = append(fallback.Segments[lc], orderedSrc[i])
					}
					changed = true
					warnings = append(warnings, fmt.Sprintf(
						"%s 第 %d 段章节编号缺失且无法自动回贴，已按原文保留", langLabel(lc), i+1))
				}
				if changed {
					docReport = translationqa.RunDocumentAckWithClaims(ctx, strings.Join(orderedSrc, "\n"), strings.Join(orderedTr, "\n"), docGateProductText(ctx, lc, orderedSrc, orderedTr), lc, ack, translationqa.BrandPolicyFromCtx(ctx), e.NumberClaims)
					docGateTouched = true
				}
			}
			// ★ 2026-12-08 ②：P0 定点重译 + 兜底。总闸同时管住两条腿：
			//   nil hooks（含 &Engine{} 单测）/ DOC_GATE_RESCUE=0 / ctx 已取消 ⇒ 两条腿都不跑
			//   （不含 C3 回退行的夹具，行为与改造前逐字节一致）；C3 写下的 ack 仍照常生效（③ 不依赖 ②）。
			rescueOn := rescue != nil && rescue.fetch != nil && docGateRescueEnabled() && ctx.Err() == nil
			if rescueOn {
				for round := 1; round <= docGateRescueRounds(); round++ {
					if ctx.Err() != nil {
						break // 每轮前查取消：客户取消后不许再拨模型
					}
					targets := docGateRescueTargets(docReport, orderedSrc, orderedTr, ack, lc, translationqa.BrandPolicyFromCtx(ctx))
					if len(targets) == 0 {
						break
					}
					cands := rescue.fetch(ctx, lc, targets) // 注入点只返回候选，不动 m、不记账
					if len(cands) == 0 {
						break // 复核腿关/预算耗尽/全部被 fileTranslationUsable 丢：本轮无候选
					}
					adopted := 0
					seen := make(map[string]bool, len(targets))
					for _, t := range targets {
						if seen[t.text] { // 同源文多行：一段只试一次、两行一起写
							continue
						}
						seen[t.text] = true
						cand, ok := cands[t.text]
						// ★ 2026-12-16 方案 §3.4：候选含段内换行（提示词回显泄漏形态）一律拒收，
						// 与 tmWriteUsable 的"段级译文含换行拒写"同口径——折叠只是兜底，
						// 源头是模型把术语指令译成目标语吐出，不该被当合法候选采纳。
						if !ok || cand == "" || cand == t.old || strings.ContainsAny(cand, "\r\n") {
							observability.Info(ctx, "文档门禁定点重译候选决策", "lang", lc, "round", round,
								"line", docGateLineOf(orderedSrc, t.text), "checks", t.p0IDs,
								"decision", docGateCandidateDecision(true, nil), "mark", ctxRetryMarker)
							continue
						}
						if !docGateHasSource(orderedSrc, t.text) {
							continue
						}
						// ★ 采纳判据：临时写副本、只对该行重跑门禁，P0 清零才算救活。
						//   不许改回 ctxRetryProblem——那一档阈值是 0.15/0.10，与 FID-03 的 0.60
						//   不是同一把尺子，会把「仍被门禁判死的候选」写进 m（误收）。
						trial := append([]string(nil), orderedTr...)
						for j := range orderedSrc {
							if orderedSrc[j] == t.text {
								trial[j] = cand
							}
						}
						if p0 := docGateLineP0IDsWithClaims(ctx, orderedSrc, trial, lc, t.text, e.NumberClaims, translationqa.BrandPolicyFromCtx(ctx)); len(p0) > 0 {
							observability.Info(ctx, "文档门禁定点重译候选决策", "lang", lc, "round", round,
								"line", docGateLineOf(orderedSrc, t.text), "checks", p0,
								"decision", docGateCandidateDecision(false, p0), "mark", ctxRetryMarker)
							continue // 仍被判死 ⇒ 丢弃候选（绝不写 m）
						}
						// ★ 2026-12-09：整篇 TERM-03 不被行级 LineHits 看见，候选写 m 前
						// 必须用同一 policy 再确认一次品牌规定写法已出现。
						if hasAnyP0(t.p0IDs, "TERM-03") &&
							!translationqa.BrandUsable(t.text, cand, lc, translationqa.BrandPolicyFromCtx(ctx)) {
							observability.Info(ctx, "文档门禁定点重译候选决策", "lang", lc, "round", round,
								"line", docGateLineOf(orderedSrc, t.text), "checks", []string{"TERM-03"},
								"decision", docGateCandidateDecision(false, []string{"TERM-03"}), "mark", ctxRetryMarker)
							continue
						}
						// ★ 2026-12-16 方案 §3.4：救援候选写回前统一折行（与写回链同一把尺子 docGateFoldTr）。
						// 旧版直接写原始 cand，段内换行（提示词回显泄漏形态）逃过折行 ⇒ he 272/278 行数误报。
						foldedCand := docGateFoldTr(cand)
						for j := range orderedSrc {
							if orderedSrc[j] == t.text {
								orderedTr[j] = foldedCand // 同源文的所有行一起换（m 是源文→译文）
							}
						}
						m[t.text] = foldedCand // 写 m 的唯一位置
						if rescue.commit != nil {
							rescue.commit(ctx, lc, t.text, cand) // TM/模型命中/救回账本仍在 file.go
						}
						observability.Info(ctx, "文档门禁定点重译候选决策", "lang", lc, "round", round,
							"line", docGateLineOf(orderedSrc, t.text), "checks", t.p0IDs,
							"decision", docGateCandidateDecision(false, nil), "mark", ctxRetryMarker)
						docGateTouched = true
						adopted++
					}
					// 无论本轮是否采纳都按最新译文重跑：采纳了要确认真的没复发（也可能引出新 P0），
					// 一条都没采纳也要重跑，让下一轮基于最新报告重新抽句——复核模型是随机的，
					// 同一行连试三次是 owner 明确要的口径（「重试三次」），不是"同样输入必然同样结果"。
					docReport = translationqa.RunDocumentAckWithClaims(ctx, strings.Join(orderedSrc, "\n"), strings.Join(orderedTr, "\n"), docGateProductText(ctx, lc, orderedSrc, orderedTr), lc, ack, translationqa.BrandPolicyFromCtx(ctx), e.NumberClaims)
					if adopted > 0 {
						observability.Info(ctx, "文档门禁定点重译", "lang", lc, "round", round,
							"candidates", len(targets), "adopted", adopted, "mark", ctxRetryMarker)
					}
				}
			}
			// ★ 2026-12-08 ② 兜底：轮次用尽仍是 P0 且 allowFallback 的行按原文保留 + ack + 点名。
			//   与总闸同生共死（nil hooks / 开关关 ⇒ 不兜底），且必须 DOC_GATE_ACK 开着——
			//   否则会出现「标记了未译出却还是被拒」的半态（回到"修不了就阻断"）。
			if rescueOn && ackOn {
				for _, t := range docGateRescueTargets(docReport, orderedSrc, orderedTr, ack, lc, translationqa.BrandPolicyFromCtx(ctx)) {
					if !t.allowFallback {
						continue
					}
					first := 0
					for i, s := range orderedSrc {
						if s != t.text {
							continue
						}
						if first == 0 {
							first = i + 1
						}
						orderedTr[i] = s
						m[s] = s
						ack[i+1] = true
						markDeliveredAsSource(i) // 同 C3：这笔账必须进 empty，不许只在文末点名
						if fallback != nil {
							fallback.Counts[lc]++
							fallback.Segments[lc] = append(fallback.Segments[lc], s)
						}
						docGateTouched = true
					}
					if first > 0 {
						// ★ 点名源：m[src]=src 之后 untranslatedNotesFromSegments 会把这一段当"已译出"，
						//   必须单独记进 DocP0，由 file.go 的 notesFor 合并进「未译出内容」一节（§4.1.8）。
						if fallback != nil {
							dup := false
							for _, s := range fallback.DocP0[lc] {
								if s == t.text {
									dup = true
									break
								}
							}
							if !dup {
								fallback.DocP0[lc] = append(fallback.DocP0[lc], t.text)
							}
						}
						warnings = append(warnings, fmt.Sprintf(
							"%s 文档门禁未通过（第 %d 段）：三次复核重译仍未通过，已按原文保留并在交付文档末尾点名（该段计入未译出）",
							langLabel(lc), first))
					}
				}
			}
			// ★ 2026-12-08 ③：终跑用带 ack 的同一条判据；acked 行不再参与行级项。
			// ★ 终跑复判与首判/救援同用认领层入口（只换了带认领回执的同一把规则层尺子）。
			docReport = translationqa.RunDocumentAckWithClaims(ctx, strings.Join(orderedSrc, "\n"), strings.Join(orderedTr, "\n"), docGateProductText(ctx, lc, orderedSrc, orderedTr), lc, ack, translationqa.BrandPolicyFromCtx(ctx), e.NumberClaims)
			blockedAt := make([]int, 0, 2)
			// ★ 2026-12-14 H2：客户可见位置只有一个格式化助手（`Line==0` ⇒「全文」；
			//   `Line>0` ⇒「第 N 段」，有物理行号映射时再附「（行 N）」）。
			//   两处调用点共用它，禁止各拼一遍——否则「第 0 段」这种形态会从另一处长回来。
			lm := docGateLineMapFromCtx(ctx)
			hitLabel := func(line int) string {
				src := ""
				if line > 0 && line <= len(orderedSrc) {
					src = orderedSrc[line-1]
				}
				return docHitLineLabel(line, src, lm)
			}
			for _, h := range docReport.Hits {
				prefix := "文档门禁警告"
				detail := h.Detail
				if h.Severity == "P0" {
					blockedAt = append(blockedAt, h.Line)
					if docGateAllBlocksEnabled() {
						// ★ 2026-12-08 ①：客户面逐条只说「哪一段 + 发生了什么」，检查码与行内偏移
						//   一律只进日志（运维要能拿 `STR-04@55` 与代码对账，客户不需要）。
						//   逐 hit 行**不带标记词**，标记词由聚合行承担（一份拒绝串只出现一次）。
						prefix = "文档门禁未通过"
						detail = clipRunes(strings.TrimSpace(h.Detail), 40)
						docGateAgg = append(docGateAgg, fmt.Sprintf("%s %s %s", langLabel(lc), hitLabel(h.Line), detail))
					} else {
						// 回退档：旧前缀、旧长度——「回退」的定义是逐字节回到改造前。
						prefix = "文档门禁阻断"
					}
				}
				warnings = append(warnings, fmt.Sprintf("%s %s（%s）：%s",
					langLabel(lc), prefix, hitLabel(h.Line), detail))
				observability.Warn(ctx, "文档级门禁命中",
					"lang", lc, "check", h.ID, "line", h.Line, "seg_index", h.Line,
					"severity", h.Severity, "detail", h.Detail)
			}
			// ★ DOC_GATE_BLOCK=1：即使修好了也阻断（"今天先别改交付口径"的应急档）。
			//   判据是「本轮真的修复/回退过」，不是「警告里有没有文档门禁字样」——
			//   修好之后 docReport 已经没有命中，用后者会把应急档判成空转（本批单测真踩）。
			// ★ 2026-12-08 ①：一次报全开着且有真实 P0 时，聚合行已承担阻断与说明，不再叠加合成行
			//   （否则标记词出现两次）。回退档必须保留旧的带段号合成行——字节级回退。
			if docGateBlockForced() && docGateTouched {
				switch {
				case len(blockedAt) > 0 && aggOn:
					// 聚合行承担阻断与说明：不追加。
				case len(blockedAt) > 0:
					warnings = append(warnings, fmt.Sprintf(
						"%s 文档门禁阻断（第 %s 段）：文档校验未通过，本次未交付", langLabel(lc), joinInts(blockedAt)))
				default:
					warnings = append(warnings, fmt.Sprintf(
						"%s 文档门禁阻断：文档校验未通过，本次未交付", langLabel(lc)))
				}
			}
			// ★ 2026-12-14 G1：本语种 run-scoped 主因（复核/救援腿失败原因计数最大者）。
			//   放在门禁收尾处取，才包含本轮定点重译/兜底的失败；DOC_GATE_COVERAGE 关 ⇒ 不写，
			//   事实句整条不出现（字节级回滚）。
			if covOn {
				c := coverage[lc]
				// ★ 2026-12-18 工单168 C线：优先取本单未译出成因账的主因（含质量类 reason）。
				//   旧版只看 review 腿的 failCount，cjk_skeleton 等质量码进不了 dominant()
				//   的枚举 ⇒ 真有 429 时恒报"上游限流"，与段级失败账矛盾。
				//   账本空 / UNTRANSLATED_CAUSE=0 ⇒ 逐字节回落到原 failCount 口径。
				if cause := dominantUntranslatedCause(ctx, lc); cause != "" {
					c.Cause = cause
				} else {
					c.Cause = failCount.dominant()
				}
				coverage[lc] = c
			}
		}
	}
	// ★ 2026-12-08 ①：全语言一条聚合行（标记词恰好 1 次；封顶 20 条 + 另有 N 处；整行再截 600 runes）。
	// ★ 2026-12-11 工单149 D线：只在展示层合并同源数字问题，docGateAgg 之外的
	// Report.Hits / Counts / 三态全部原样（救援目标不能丢）。关档时 docRootCauseAgg 原样返回。
	if len(docGateAgg) > 0 {
		docGateAgg = docRootCauseAgg(docGateAgg)
		shown, extra := docGateAgg, 0
		if len(shown) > docGateAggShowMax {
			extra = len(shown) - docGateAggShowMax
			shown = shown[:docGateAggShowMax]
		}
		body := strings.Join(shown, "；")
		if extra > 0 {
			body += fmt.Sprintf("；…（另有 %d 处未列出）", extra)
		}
		blockLine := clipRunes(fmt.Sprintf("文档门禁阻断：文档校验未通过，本次未交付（共 %d 处）：%s", len(docGateAgg), body), 600)
		// ★ 2026-12-14 G3：驳回串**首行**必须是事实句——「本单 n/total 段未译出（原因：…），
		//   已按原文保留并在交付文档末尾点名」，门禁命中列在它之后。两件事揉成一句时，
		//   客户/客服读到的是"文档校验没通过"，而归因其实是上游没返回（现网 T152 就是这个形态）。
		//   docGateBlockMessage 按「文档门禁阻断」取整条 warning ⇒ 事实句与阻断句必须放在
		//   **同一个 warning 元素**里（分两条元素时 reject_reason 只会拿到事实句、阻断信息丢失）。
		//   DOC_GATE_COVERAGE 关 ⇒ coverage 为空 ⇒ 逐字节回到旧单行形态。
		if fact := docCoverageFactLine(coverage); fact != "" {
			blockLine = fact + "\n" + blockLine
		}
		warnings = append(warnings, blockLine)
	}
	return capWarnings(warnings), fallback
}

// docRootCauseAggEnabled 展示层「按根因聚合」开关（默认开）。
// `DOC_ROOT_CAUSE_AGG=0|off|false` ⇒ 回到逐 Hit 计数（工单 149 之前的行为）。
// 只影响客户可见的拒绝文案，绝不改 Report.Hits / Counts / 三态——
// docGateRescueTargets 要从 Hits 读目标，合并 Hits 会抹掉段 197 的救援。
func docRootCauseAggEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_ROOT_CAUSE_AGG"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// docRootCauseAgg 把同一段里的「数字缺失 / 译文新增数字 / 产物数字未落齐」合成一条根因。
//
// 2026-12-11 工单149：同一处「65 万→50 万」在报告里被拆成 FID-01、SRC-02a、FID-07
// 三条 P0，客户看到「共 4 处」却只有 2 个真问题，排查被误导。
// 实现只处理 docGateAgg（展示层字符串），按「第 N 段」前缀分组：
// 同段的「数字缺失」「译文新增源文没有的数字」合并为一条「数字不等价」；
// 整篇层的「交付产物数字未落齐」并入它缺失数字所在的段（按数字字面量匹配）。
// 输入顺序保持稳定，不涉及任何门禁判据。
func docRootCauseAgg(items []string) []string {
	if !docRootCauseAggEnabled() || len(items) < 2 {
		return items
	}
	type group struct {
		idx  int
		line string
	}
	lineOf := func(s string) string {
		if a := strings.Index(s, "第 "); a >= 0 {
			if b := strings.Index(s[a:], " 段"); b > 0 {
				return s[a : a+b+len(" 段")]
			}
		}
		return ""
	}
	isNumeric := func(s string) bool {
		return strings.Contains(s, "数字缺失") ||
			strings.Contains(s, "译文新增源文没有的数字") ||
			strings.Contains(s, "交付产物数字未落齐")
	}
	// 记录每个段号第一次出现数字类条目的下标；后续同段数字类合并进去。
	seen := map[string]int{}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if !isNumeric(item) {
			out = append(out, item)
			continue
		}
		ln := lineOf(item)
		if ln == "" {
			out = append(out, item)
			continue
		}
		if gi, ok := seen[ln]; ok {
			// 合并细节：去掉「第 N 段 」前缀后拼到主条目，保留全部数字读数。
			// ★ 工单153 F 条：内嵌分隔用顿号「、」而非分号「；」——驳回串 body 用「；」join 各元素，
			//   若元素内部也用「；」，客户按「；」一数就比「共 N 处」多（工单153 共9处实列10条）。
			//   顿号是元素内明细分隔，与元素间「；」分层，计数 len(docGateAgg) 天然等于明细条数。
			detail := strings.TrimSpace(strings.TrimPrefix(item, ln))
			if detail != "" && !strings.Contains(out[gi], detail) {
				out[gi] += "、" + detail
			}
			continue
		}
		seen[ln] = len(out)
		out = append(out, item)
	}
	return out
}

// docGateAggShowMax 拒绝串里最多列出多少条 P0（超出写「另有 N 处未列出」，事实不丢）。
const docGateAggShowMax = 20

// docGateAllBlocksEnabled 文档门禁「一次报全」的 kill-switch（默认开）。
// `DOC_GATE_ALL_BLOCKS=0|off|false` ⇒ 退回旧行为：逐 hit 行自带「文档门禁阻断」、无聚合行、
// docGateBlockMessage 仍返回行号最小的那一条。回退必须是**字节级**的（前缀与 Detail 长度都不动）。
func docGateAllBlocksEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_GATE_ALL_BLOCKS"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// docGateRescueEnabled 文档门禁「P0 定点重译 + 兜底」的 kill-switch（默认开）。
// `DOC_GATE_RESCUE=0|off|false` ⇒ 不重译、不兜底（回到"修不了就阻断"）。
func docGateRescueEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_GATE_RESCUE"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// docGateLangEnabled 该语种是否跑整篇文档门禁（★ 工单150 A2：按语种档位选断言集）。
// he 存量恒开；其它语种由 glossary 是否有该语种的定稿术语数据决定（数据即开关），
// 避免给完全没有术语数据的语种凭空套上 he 口径的 STR/FID 全套断言。
func docGateLangEnabled(lang string) bool {
	if lang == "he" {
		return true
	}
	return translationqa.LangHasTermData(lang)
}

// docGateAckEnabled ack 与兜底腿的 kill-switch（默认开）。
// `DOC_GATE_ACK=0|off|false` ⇒ ack 恒空、兜底腿不执行（C3 回到"回退后仍被自己判死"的旧行为）。
// 兜底腿与它同生共死：不许出现"标记了未译出却还是被拒"的半态。
func docGateAckEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_GATE_ACK"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// docGateProductLinesEnabled 交付产物行数口径开关（默认开，工单153 D2）。
// `DOC_GATE_PRODUCT_LINES=0` ⇒ docGateFoldTr 不再折行，STR-01 的 translation 回到
// 「逐段原值 join」形态（段内 \n 会放大行数，逐字节回到工单161 的 271/274 旧行为）。
// 开档下 orderedTr 每段过 FoldTranslationNewlines，与写回产物同一把尺子——
// 前置复现坐实：工单161 he seg88 一段含 3 个 \n 正是 271→274 的来源，折行后归 271。
func docGateProductLinesEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_GATE_PRODUCT_LINES"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// docGateFoldTr 按行数口径开关决定段级译文是否折行（与写回链同一把尺子 U3）。
func docGateFoldTr(tr string) string {
	if docGateProductLinesEnabled() {
		return fileproc.FoldTranslationNewlines(tr)
	}
	return tr
}

// docGateRescueMaxRounds 重译轮次硬上限（owner 口径「重试三次」）。
const docGateRescueMaxRounds = 3

// docGateRescueRounds 返回本单实际轮次：
//
//	空/缺省 ⇒ 3；0 或非数字 ⇒ 0（只兜底不重译）；>3 ⇒ 夹到 3。
//
// 与 rescueAllow（seg_rescue.go，跨腿共享的"这段还能试几次"）是两把尺子：后者永远更硬。
func docGateRescueRounds() int {
	raw := strings.TrimSpace(os.Getenv("DOC_GATE_RESCUE_ROUNDS"))
	if raw == "" {
		return docGateRescueMaxRounds
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0
	}
	if n > docGateRescueMaxRounds {
		return docGateRescueMaxRounds
	}
	return n
}

// docGateRescueTargets 从文档门禁报告里挑出「可救」的行级 P0，按源文序返回（一行一条）；acked 行不算。
//
// 只收 FID-02（中文残留）/ FID-03（未译行）/ FID-05（专名）：这三类的共同点是
// 「看着语境就能救」——这一行本该是什么语言、这一格在表里属于谁。
// FID-01 / SRC-02a 是数字类，**也进候选**（重译一次可能就对），但该行 allowFallback=false：
// 编造/丢失数字必须继续阻断，绝不降级（方案 §〇·4；同一行同时有 FID-02 与 SRC-02a 时仍按 false）。
// FID-04 / DEL-* 不进：FID-04 是 P1；DEL-01 是内部措辞泄漏（属于"该重写不该降级"的档）。
// ★ 2026-12-09：TERM-03 从「整篇项一律不救」改为**可重译、不可兜底**——
// 工单 146 的 Coze/Dify 就是 TERM-03 整篇 P0 被跳过、模型从未拿到反馈。
// 按 Hit.Subject（源品牌名）把整篇命中映射到具体源行；无 Subject 的历史夹具仍按旧规则跳过。
//
// 每轮都以「上一轮刚重跑出来的报告」为输入，所以救回来的行自然从候选里消失。
func docGateRescueTargets(r *translationqa.Report, orderedSrc, orderedTr []string, ack map[int]bool, lang string, p translationqa.BrandPolicy) []ctxRetryTarget {
	if r == nil {
		return nil
	}
	// 按行去重：同一行同时命中 FID-02+FID-03 是常态（工单 138 的 §89 就是），只送一次。
	type row struct {
		text  string
		old   string
		allow bool
		ids   map[string]bool
	}
	byLine := map[int]*row{}
	addTarget := func(line int, id string, allow bool) {
		if line <= 0 || line > len(orderedSrc) || line > len(orderedTr) {
			return // 越界与 Line=0 的整篇项不直接送；整篇项由调用方展开成具体行
		}
		if ack[line] {
			return // 已按原文保留的行不再送重译
		}
		old := orderedTr[line-1]
		if strings.TrimSpace(old) == "" {
			return // 未译出段由既有「缺失」档处理，不重复送
		}
		rr, ok := byLine[line]
		if !ok {
			rr = &row{text: orderedSrc[line-1], old: old, allow: true, ids: map[string]bool{}}
			byLine[line] = rr
		}
		rr.ids[id] = true
		if !allow {
			rr.allow = false // 数字/品牌一票否决降级
		}
	}
	joinedSrc, joinedTr := strings.Join(orderedSrc, "\n"), strings.Join(orderedTr, "\n")
	for _, h := range r.Hits {
		if h.Severity != "P0" {
			continue
		}
		switch h.ID {
		case "FID-02", "FID-03", "FID-05":
			addTarget(h.Line, h.ID, true) // 允许"重译仍不过 ⇒ 按原文兜底并点名"
		case "FID-01", "SRC-02a":
			addTarget(h.Line, h.ID, false) // 数字类：重译可试，绝不降级
		case "TERM-01":
			// ★ 工单150 C2：整篇门禁发现的术语 P0 此前走 default:continue，模型从未拿到反馈。
			// TERM-01 是行级命中（Hit.Line>0），直接映射为段级重译目标；Subject 是命中的源词，
			// 救援腿据此从 termContractNote 拿到该词的定稿译法（同源出口）。
			// allow=true：术语重译仍不过 ⇒ 可按原文兜底并点名（不是数字/品牌的一票否决档）。
			addTarget(h.Line, h.ID, true)
		case "TERM-03":
			if strings.TrimSpace(h.Subject) == "" {
				continue // 历史构造命中无 Subject，保持旧行为
			}
			canonical := p.CanonicalFor(h.Subject, lang)
			if canonical == "" {
				continue
			}
			for _, ln := range translationqa.BrandMissLines(joinedSrc, joinedTr, h.Subject, canonical) {
				addTarget(ln, h.ID, false) // 品牌同数字：可重译，不按中文原文兜底
			}
		default:
			continue
		}
	}
	if len(byLine) == 0 {
		return nil
	}
	lines := make([]int, 0, len(byLine))
	for ln := range byLine {
		lines = append(lines, ln)
	}
	sort.Ints(lines) // 按行号升序 = 源文序（与 ctxRetryTargets 的档内顺序一致，排障读数能对上）
	out := make([]ctxRetryTarget, 0, len(lines))
	for _, ln := range lines {
		rr := byLine[ln]
		ids := make([]string, 0, len(rr.ids))
		for id := range rr.ids {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		out = append(out, ctxRetryTarget{
			text:          rr.text,
			old:           rr.old,
			reason:        ctxRetryReasonDocP0,
			allowFallback: rr.allow,
			docGate:       true,
			p0IDs:         ids,
		})
	}
	return out
}

// docGateLineP0IDs 返回「这一行还剩哪些 P0」——② 采纳判据的唯一实现。
// 判据唯一实现是 translationqa.LineHits，不许在这里另写行级判据；返回 ID 排序去重，
// 供候选决策日志与 docGateLineP0Count 共用一把尺。
func docGateLineP0IDs(orderedSrc, orderedTr []string, lc, src string, policies ...translationqa.BrandPolicy) []string {
	return docGateLineP0IDsWithClaims(nil, orderedSrc, orderedTr, lc, src, nil, policies...)
}

// docGateLineP0IDsWithClaims 带认领回执的行级 P0 判据（救援候选采纳与文档级同一把尺子）。
// resolver 为 nil/ctx 为 nil ⇒ 与旧版 docGateLineP0IDs 逐字节一致。
func docGateLineP0IDsWithClaims(ctx context.Context, orderedSrc, orderedTr []string, lc, src string,
	resolver numberclaim.Resolver, policies ...translationqa.BrandPolicy) []string {
	p := translationqa.BaselinePolicy()
	if len(policies) > 0 {
		p = policies[0]
	}
	line := 0
	for i, s := range orderedSrc {
		if s == src {
			line = i + 1 // 同源文取首个下标：两行内容相同，行级判据也相同
			break
		}
	}
	if line == 0 {
		return nil
	}
	seen := map[string]bool{}
	for _, h := range translationqa.LineHitsWithPolicyAndClaims(ctx,
		strings.Join(orderedSrc, "\n"), strings.Join(orderedTr, "\n"), lc, line, p, resolver) {
		if h.Severity == "P0" {
			seen[h.ID] = true
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// docGateLineP0Count 数「这一行还剩几条 P0」——薄委托 docGateLineP0IDs。
//
// ★ J3（2026-12-13 工单152）：policy 必须由调用方透传，**禁止**在这里回落 BaselinePolicy。
// 现读全仓零调用者（注释里点名的"候选决策日志"调用方并不存在），保留函数是为了口径完整：
// 将来接上时若忘了传 ctx policy，就会拿默认档去数 ctx policy 判过的行——与首复判分叉同一族。
func docGateLineP0Count(orderedSrc, orderedTr []string, lc, src string, policies ...translationqa.BrandPolicy) int {
	return len(docGateLineP0IDs(orderedSrc, orderedTr, lc, src, policies...))
}

// docGateLineOf 源段在文档里的首个物理行号（同源文重复取首个，与判据同源）。
func docGateLineOf(orderedSrc []string, src string) int {
	for i, s := range orderedSrc {
		if s == src {
			return i + 1
		}
	}
	return 0
}

// docGateCandidateDecision 一次定点重译候选的三态归因（只供日志，不参与采纳）。
func docGateCandidateDecision(unchanged bool, stillP0 []string) string {
	if unchanged {
		return "unchanged"
	}
	if len(stillP0) > 0 {
		return "still_p0:" + strings.Join(stillP0, ",")
	}
	return "adopted"
}

// docGateHasSource 源段是否还在 orderedSrc 里（m 增删后采纳/兜底都要再确认一次，避免悬空写）。
func docGateHasSource(orderedSrc []string, src string) bool {
	for _, s := range orderedSrc {
		if s == src {
			return true
		}
	}
	return false
}

// segGateFallback 文档门禁"按原文回退"的记账（语言 → 段数与段清单）。
// 由 applySegmentGatesDetailed 回给 HandleFile 并入 untranslated/untranslated_segments。
type segGateFallback struct {
	Counts   map[string]int
	Segments map[string][]string
	// DocP0 因文档门禁轮次用尽仍未通过、被"按原文保留"的源段（只给文末点名用，不参与计数判据）。
	// 与 Segments 分开：C3 的 STR-04 回退有自己的原因文案，混在一起会让点名说错成因。
	DocP0 map[string][]string
}

// applySegmentGates 保持原签名的薄壳（测试与旧调用点零改动）。
func (e *Engine) applySegmentGates(ctx context.Context, langTranslations map[string]map[string]string, retry bool, texts []string, header string) []string {
	w, _ := e.applySegmentGatesDetailed(ctx, langTranslations, retry, texts, header)
	return w
}

// docGateRepairEnabled 文档门禁「先修再拒」的 kill-switch（默认开）。
// `DOC_GATE_REPAIR=0|off|false` ⇒ 跳过修复与回退，退回旧的「整单阻断」行为。
func docGateRepairEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_GATE_REPAIR"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// docHeadingRepairEnabled 章节编号确定性回贴腿的 kill-switch（默认开，工单 EE8 B2）。
// `DOC_HEADING_REPAIR=0|off|false` ⇒ 该修复腿整体不跑，逐字节回到旧的"缺号即整单拒"。
// 与 DOC_GATE_REPAIR 独立：那个总闸管枚举腿，本开关只管章节编号腿，便于单独反证。
func docHeadingRepairEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_HEADING_REPAIR"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// docGateBlockForced 应急档：`DOC_GATE_BLOCK=1` ⇒ 即使修好了也阻断。
func docGateBlockForced() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_GATE_BLOCK"))) {
	case "1", "on", "true":
		return true
	}
	return false
}

// docGateBlockMessage 从警告列表里提取文档级门禁的阻断信息。
// 文档级 BLOCK 必须阻止交付；只在警告里出现是「假绿」，这里把它升级成硬错误。
func docGateBlockMessage(warnings []string) string {
	for _, w := range warnings {
		if strings.Contains(w, "文档门禁阻断") {
			return w
		}
	}
	return ""
}

// firstGateFail 取首个未通过约束项的描述，便于在警告/重翻反馈中提示。
// Detail 存在时一并附带（如哈萨克语必须使用西里尔字母），让重翻反馈对模型可执行。
func firstGateFail(checks []gate.Check) string {
	for _, c := range checks {
		if !c.Pass {
			if c.Detail != "" {
				return c.Name + "（" + c.Detail + "）"
			}
			return c.Name
		}
	}
	return ""
}

// langLabel 语言代码转可读标签。
func langLabel(lc string) string {
	if n, ok := config.LangNames[lc]; ok && n != "" {
		return n
	}
	return lc
}

// joinInts 把段号列表拼成「55」「55、56」这种客户可读形态。
// ★ 2026-12-04 E2：客户面不出现 `@55` 这类内部偏移写法。
func joinInts(ns []int) string {
	if len(ns) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(ns))
	for _, n := range ns {
		parts = append(parts, strconv.Itoa(n))
	}
	return strings.Join(parts, "、")
}

// capWarnings 限制警告条数，避免大文件产生海量提示。
//
// ★ 2026-12-02 加固：文档级门禁项豁免 100 条配额。
// 原实现直接截前 100 条，而文档门禁项是在 applySegmentGates 末尾 append 的；
// 段落级警告一旦超限，末尾的「文档门禁阻断」就会被截掉，file.go 的
// docGateBlockMessage 从 cap 之后的列表里找不到阻断文案 ⇒ 假绿带病交付。
// 文档门禁项既保留原文案（docGateBlockMessage 依赖「阻断」二字），也不占配额。
func capWarnings(ws []string) []string {
	if len(ws) <= 100 {
		return ws
	}
	out := make([]string, 0, 100)
	ordinary := 0
	for _, w := range ws {
		isDocGate := strings.Contains(w, "文档门禁")
		if isDocGate || ordinary < 100 {
			out = append(out, w)
			if !isDocGate {
				ordinary++
			}
		}
	}
	return out
}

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
	"strconv"
	"strings"

	"translator/internal/config"
	"translator/internal/culture"
	"translator/internal/gate"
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
	gr := gate.RunWithTerms(source, lang, tr, terms)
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
				if fixed := e.TranslateWithFeedback(ctx, source, lang, msg, config.StageReview); strings.TrimSpace(fixed) != "" &&
					e.fileTranslationUsable(ctx, source, fixed, lang) && gate.RunWithTerms(source, lang, fixed, terms).Pass {
					tr = fixed
					gr = gate.RunWithTerms(source, lang, tr, terms) // 采纳后重跑闸门，过闸即止
				}
			}
		}
		if gr = gate.RunWithTerms(source, lang, tr, terms); !gr.Pass {
			// ★ 2026-10-29 第十一轮（T-C）：固定标签（源段逐字等于术语源文、≤8 字、唯一命中）
			//   直接采用规定译法——否则全英文译文只能靠重翻一次（概率性）。长句/包含关系不走这一档。
			if fixed, ok := strictLabelTerm(source, terms); ok && fixed != tr {
				tr = fixed
				if gr = gate.RunWithTerms(source, lang, tr, terms); gr.Pass {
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
			gate.RunWithTerms(source, lang, fixed, terms).Pass {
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
			w = append(w, fmt.Sprintf("%s %s", langLabel(lc), c.Detail))
		}
	}
	return w
}

// applySegmentGates 文件主路径（HandleFile）：对流式分段译文按语言做质量闸门校验。
// retry=true 时约束闸门首轮不过则带反馈重翻一次（文件交付物如成本表必须保证数字/格式正确，
// 整改：原「文件不重翻」会导致硬闸失效、错误直接落入成品文件）。
func (e *Engine) applySegmentGates(ctx context.Context, langTranslations map[string]map[string]string, retry bool, texts []string, header string) []string {
	if len(langTranslations) == 0 {
		return nil
	}
	gc := e.newGateCtx(ctx)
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
		// 只对希伯来语首批数据生效（术语表与知识库都是 he 口径），其他语言维持既有行为。
		// 行级断言依赖行号对齐，因此这里必须用 texts 的原始顺序，不能用 map 遍历顺序。
		if lc == "he" {
			orderedSrc := make([]string, 0, len(texts))
			orderedTr := make([]string, 0, len(texts))
			for _, s := range texts {
				if _, ok := m[s]; ok {
					orderedSrc = append(orderedSrc, s)
					orderedTr = append(orderedTr, m[s])
				}
			}
			docReport := translationqa.RunDocument(strings.Join(orderedSrc, "\n"), strings.Join(orderedTr, "\n"), lc)
			for _, h := range docReport.Hits {
				prefix := "文档门禁警告"
				if h.Severity == "P0" {
					prefix = "文档门禁阻断"
				}
				warnings = append(warnings, fmt.Sprintf("%s %s %s@%d：%s", langLabel(lc), prefix, h.ID, h.Line, h.Detail))
			}
		}
	}
	return capWarnings(warnings)
}

// docGateBlockMessage 从警告列表里提取文档级门禁的阻断信息。
// 文档级 BLOCK 必须阻止交付；只在警告里出现是“假绿”，这里把它升级成硬错误。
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
		isDocGate := strings.Contains(w, "文档门禁阻断") || strings.Contains(w, "文档门禁警告")
		if isDocGate || ordinary < 100 {
			out = append(out, w)
			if !isDocGate {
				ordinary++
			}
		}
	}
	return out
}

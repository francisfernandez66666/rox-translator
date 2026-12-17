// ============ 本文件职责中文说明 ============
// DEF-01（2026-10-24 云端 UAT）：文件工单「指令回显」判据。
//
// 现网形态：上传 4 行中文 txt，Hunyuan-MT-7B 把 system 里的货币保真/纯度尾注
// （currencyInstructionNote / purityInstructionNote）当成待译内容，输出成两段英文「规范说明」，
// 真实第 2/3 行被替代；IsTranslationUsable 的现有判据（同文/尖括号/回绝/短格爆炸）全部放行，
// 回显被写进 langTranslations，硬闸按「键存在=已译出」跳过，最终 1,037 积分的坏交付。
//
// 本判据三条互补（宁可判缺失走极简指令重译，也不把回显交给客户）：
//  1. 与「本目标语/中英两套提示词」的字符 4-gram 重合度差分（译文像指令、源文不像）；
//  2. 指令特征词（Renminbi/币种/不得复述原文…）在译文出现而源文没有；
//  3. 长源文（>12 rune）的译文长度爆炸（>max(6×源文, 200)）——语言无关的兜底网。
//
// ============================================
package engine

import (
	"context"
	"os"
	"strings"
	"sync"
	"unicode"

	"translator/internal/config"
	"translator/internal/domain"
	"translator/internal/gate"
	"translator/internal/llm"
	"translator/internal/numberclaim"
	"translator/internal/translationqa"
)

// fileScriptAdoptGuardEnabled 采纳链脚本一致性开关（2026-12-16 工单162 B 条，默认开）。
// `FILE_SCRIPT_ADOPT_GUARD=0|off|false` ⇒ 不插入该判据，逐字节回到旧采纳链。
// 与 A 的 SCRIPT_CONSISTENCY_GUARD 独立：A 关档时本判据对拉丁体系目标语仍会放行
// （共同薄委托到 gate.ScriptConsistent），这是"关档即整体回退"的预期行为。
func fileScriptAdoptGuardEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("FILE_SCRIPT_ADOPT_GUARD"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// instructionCorpusCache 指令语料缓存（key=targetLang|uiLang），只生成一次。
var instructionCorpusCache sync.Map // key: targetLang|uiLang → string

// instructionEchoMarkers 来自本系统自己的两条提示词尾注（中英两套）的特征词。
// 只用于「源文没有、译文却有」的差分判定，不会误杀正常翻译这些词的正文。
var instructionEchoMarkers = []string{
	"renminbi", "currency symbol", "do not repeat the original text",
	"do not annotate original words", "currency rule", "monetary amounts",
	"人民币", "币种符号", "金额币种保真", "不得复述原文", "不得以括号",
}

// instructionEchoTopics 特征词的**跨语种等价组**（★ 2026-10-26 用户令「源文含特征词即豁免」）：
// 源文命中组内任一种写法 ⇒ 这一行本来就在讲这件事，译文出现同族词是**如实翻译**而不是回显，
// 三条判据（重合度差分／最长连续命中／特征词差分）一律不判。
//
// ★ 为什么这一档必须由「组」而不是「单个词面」成立：原口径只在**特征词字面**同时出现在
// 源文与译文时才豁免，而现网主形态恰恰是**中文原文 + 英文译文**——源文里的「金额」永远
// 装不下英文 "monetary amounts"，于是「报价单/合同/费用表」这一整族客户文本的正确译文被
// 当成回显杀掉（实测六个正确译文杀掉四个，最低整段覆盖率 0.227 也照杀）。
// ⇒ 组内必须中英同族成对：只塞英文那一侧＝把主形态排除在豁免之外，等于没修。
//
// ⚠️ 代价如实交代：真的讲钱/讲输出规范的源文遇上模型回显时，本判据**放行**。
// 这一档换来的正是「不整句丢失」，而长文爆炸那条兜底网（hasLongTextExpansion）**不吃豁免**，
// 因为「30 字源文吐成 350 字」与主题无关，任何一行正确译文都不可能靠主题词解释成膨胀 6 倍。
var instructionEchoTopics = [][]string{
	// 币种与金额（本系统尾注「金额币种保真」那一族的同族词）
	{"renminbi", "人民币", "rmb", "cny", "币种", "货币符号", "币种符号", "金额币种保真",
		"currency symbol", "currency rule", "monetary amounts", "amount", "金额", "报价", "价格"},
	// 复述原文（尾注「不得复述原文」那一族）
	{"do not repeat the original text", "without reproducing the original text",
		"不得复述原文", "不要复述原文", "不复述", "复述原文"},
	// 附注原词（尾注「不得以括号或其他任何形式在译文中附注原词」那一族）
	{"do not annotate original words", "不得以括号", "不得附注原词", "不附注原词", "括号附注"},
	// 回译（尾注「不得附加回译」那一族）
	{"back-translation", "back translation", "回译"},
	// 输出契约与占位标记（outputContractNote 那一族）
	{"output contract", "输出要求", "只输出译文", "只输出结果", "标签外不得",
		"placeholder symbol", "占位符号", "占位符", "【原文】", "待審校譯文", "待审校译文"},
	// 术语对照（outputContractNote 里点名的「不要术语对照」）
	{"术语对照", "glossary", "术语表"},
}

// sourceHasEchoTopic 源文是否本来就在讲这些特征词所指的事（跨语种等价，任一组成员命中即算）。
func sourceHasEchoTopic(src string) bool {
	low := strings.ToLower(src)
	if low == "" {
		return false
	}
	for _, group := range instructionEchoTopics {
		for _, alias := range group {
			if strings.Contains(low, strings.ToLower(alias)) {
				return true
			}
		}
	}
	return false
}

// promptNoteEchoCorpusEnabled 采纳侧"系统注入指令回显语料"开关（默认开，工单 EE8 A 条）。
// `PROMPT_NOTE_ECHO_CORPUS=0|off|false` ⇒ 不追加 glossaryNote 骨架，逐字节回到旧语料。
// 在调用点现读（不写 instructionCorpusCache）——缓存 key 只有 targetLang|uiLang，
// 塞进缓存会让关档测试在缓存命中时失真。
func promptNoteEchoCorpusEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("PROMPT_NOTE_ECHO_CORPUS"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// glossaryNoteEchoSkeleton 用真正的构造函数 glossaryNote 生成"系统实际注入的指令骨架"语料，
// 供采纳侧回显判据识别"模型把注入骨架整段回吐进正文"这一形态（工单 EE8 三条 DEL-01）。
//
// ★ 为什么只收这一个源：glossaryNote 是本单实证的泄漏源（engine.go 逐段腿 dynNotes 与
// 批量腿 sysBatch 都注入它）；numberContractFromCtx / PromptConstraintsFromCtx /
// BrandPromptConstraintFromCtx 都依赖 ctx，空 ctx 下返回空串，segmentTermExpectNote 需要实参，
// 塞进来只会造出测试里恒空的假语料。将来若实证它们也回显，按同一形态各加一个纯骨架函数，
// 不在这里空口扩展。
// ★ 反过杀：只收固定句干（term 用一对占位词），不收 per-request 词表条目本身——
// 正常译文里出现 "Lead" 这类词不得因此被判回显；靠 longestGramRun≥20 + diff≥0.20
// 抓整段照抄（实测回吐段 run≈157，正常译文 run≈4）。
func glossaryNoteEchoSkeleton() string {
	return glossaryNote("system terminology", []domain.Term{{Src: "术语", Tgt: "term"}})
}

// instructionCorpus 取本目标语在「中文界面提示词 + 英文界面提示词」两套指令下的全文。
// 现网回显是「中文尾注被翻成英文」——英文那一套正好覆盖该形态；中文那一套覆盖原样回吐。
func instructionCorpus(targetLang, uiLang string) string {
	key := targetLang + "|" + uiLang
	if v, ok := instructionCorpusCache.Load(key); ok {
		return v.(string)
	}
	// ★ 2026-11-22：源语言取 zh（而不是空串）——`magnitudeInstructionNote` 只在中文源文时追加，
	// 而真实中文工单/即时翻译的提示词正是 source=zh；语料用空串会让那条尾注落在回显检测的射程之外
	// （模型把它原样念回来时，corpus 里没有那段 4-gram，判据看不见）。
	zh := translateInstruction("zh", targetLang, "zh") + outputContractNote("zh")
	en := translateInstruction("zh", targetLang, "en") + outputContractNote("en")
	corpus := zh + "\n" + en
	instructionCorpusCache.Store(key, corpus)
	return corpus
}

// normalizeEchoText 只留字母/数字并转小写：去掉标点/空白/项目符号，避免格式差异影响 4-gram。
func normalizeEchoText(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// gramCoverage 计算 text 的 4-gram 有多大比例出现在 corpus 中（0~1）。
// 用「gram 是否为 corpus 子串」而不是集合交集：中文/英文分词差异下更稳，也避免建大 map。
func gramCoverage(text, corpus string) float64 {
	t := []rune(text)
	if len(t) < 4 || corpus == "" {
		return 0
	}
	total, hit := 0, 0
	for i := 0; i+4 <= len(t); i++ {
		total++
		if strings.Contains(corpus, string(t[i:i+4])) {
			hit++
		}
	}
	if total == 0 {
		return 0
	}
	return float64(hit) / float64(total)
}

// longestGramRun 最长连续命中 4-gram 的字符长度（近似「整句照抄」）。
func longestGramRun(text, corpus string) int {
	t := []rune(text)
	best, run := 0, 0
	for i := 0; i+4 <= len(t); i++ {
		if strings.Contains(corpus, string(t[i:i+4])) {
			if run == 0 {
				run = 4
			} else {
				run++
			}
			if run > best {
				best = run
			}
		} else {
			run = 0
		}
	}
	return best
}

// instrEchoRunFloorGrams 「最长连续命中 4-gram」那条分支的字符地板。
//
// ★ 为什么从 12 抬到 20（2026-10-25 管线集成测实测出来的**判据过杀**，不是收紧不够）：
// 归一化会剥掉空格，于是**一个常见领域词**就能凑够 12 字符——现读样本：
// 源文「支持多格式文件翻译」的正常译文 "Multi-format file translation is supported"
// 最长命中 13（"translationi"，来自我们自己英文尾注里的 translation/translated），
// 而它整段与指令语料的 4-gram 重合度只有 0.353，其余字节全是源文带来的实义内容。
// 本判据要抓的是**整句照抄**，代价对比：
//   - 判过杀 ⇒ 这一段的正确译文被丢弃、极简重译腿再丢一次，最终**原文当未译出交付**（现网就是这一形态）；
//   - 判漏一截 ⇒ 重合度那条分支（outCov≥0.55）与特征词差分那条分支仍然在拦。
//
// 真回显样本（尾注整段译成英文，204 归一字符）的最长命中实测 **27**，与 13 有足够间距，
// 故地板取 20（≈ 连续 3~4 个英文词照抄）；两边读数都由
// instruction_echo_overreach_test.go 逐字钉住，改判据必须同时改那两条锁。
const instrEchoRunFloorGrams = 20

// isProseInstructionEcho 判断候选译文是否是「指令正文的翻译/回吐」。
func isProseInstructionEcho(src, out, targetLang, uiLang string) bool {
	return isProseInstructionEchoWithNum(src, out, targetLang, uiLang, nil)
}

// isProseInstructionEchoWithClaims 带数字语义认领的回显判据（引擎采纳链用）。
func isProseInstructionEchoWithClaims(ctx context.Context, src, out, targetLang, uiLang string, resolver numberclaim.Resolver) bool {
	return isProseInstructionEchoWithNum(src, out, targetLang, uiLang, func() bool {
		return isCorrectNumericDeliveryWithClaims(ctx, src, out, targetLang, resolver)
	})
}

// isProseInstructionEchoWithNum 判据体：numericOK 为 nil 时回退规则层豁免。
func isProseInstructionEchoWithNum(src, out, targetLang, uiLang string, numericOK func() bool) bool {
	// ★ 2026-11-22 tv12：纯数量表达的正确换算译文（`45–80 万`→`450,000–800,000`，
	//   长度 ≥12 触发 4-gram 覆盖率）被当成"回显指令语料"误杀——它与指令语料毫无关系，
	//   只是数字格式相似。与骨架判据共用 §15.4 的同一把尺子（数字守恒＋源段数字占主导），
	//   不对长句/丢量级放行；放在最前面，后面语料统计一步都不跑。
	if numericOK == nil {
		numericOK = func() bool { return isCorrectNumericDelivery(src, out) }
	}
	if numericOK() {
		return false
	}
	srcN := normalizeEchoText(src)
	outN := normalizeEchoText(out)
	if len([]rune(outN)) < 12 {
		return false
	}
	// ★ 2026-10-26 用户令「源文含特征词即豁免」（现网 6 段实测 4 段被误杀）：
	// 源文本来就在讲币种／复述／附注／回译／输出契约／术语对照这些事，译文里出现同族词是**如实翻译**。
	// 原先只有一条 `srcCov ≥ 0.60` 的整段豁免——它要求源文**整段**像提示词，
	// 而现网误杀那几段 srcCov 实测 0.0（一句话讲人民币，整句却不像我们的尾注），结构性够不到。
	// 放在语料计算之前：豁免命中即不再算两次 4-gram。
	if sourceHasEchoTopic(src) {
		return false
	}
	corpus := normalizeEchoText(instructionCorpus(targetLang, uiLang))
	// ★ 2026-12-17 工单 EE8 A 条：把系统实际注入的 glossaryNote 骨架纳入回显语料，
	// 让"指令骨架被整段回吐进正文"在采纳前 fileTranslationRejectReason 就被抓住，
	// DEL-01 退为文档级兜底。开关在每次调用现读，关档逐字节回到旧语料。
	if promptNoteEchoCorpusEnabled() {
		corpus = normalizeEchoText(corpus + glossaryNoteEchoSkeleton())
	}
	outCov := gramCoverage(outN, corpus)
	srcCov := gramCoverage(srcN, corpus)
	// 源文本身就是讲翻译规范/货币规则：整段豁免（特征词组够不到的形态由这一条兜住）
	if srcCov >= 0.60 {
		return false
	}
	if outCov >= 0.55 && outCov-srcCov >= 0.30 {
		return true
	}
	if longestGramRun(outN, corpus) >= instrEchoRunFloorGrams && outCov-srcCov >= 0.20 {
		return true
	}
	lowOut, lowSrc := strings.ToLower(out), strings.ToLower(src)
	for _, m := range instructionEchoMarkers {
		if strings.Contains(lowOut, m) && !strings.Contains(lowSrc, m) {
			return true
		}
	}
	return false
}

// hasLongTextExpansion 长源文（>12 rune）的长度爆炸兜底：语言无关地抓「一段 30 字被吐成 350 字说明」。
func hasLongTextExpansion(src, out string) bool {
	sr := len([]rune(strings.TrimSpace(src)))
	or := len([]rune(strings.TrimSpace(out)))
	if sr <= 12 || or == 0 {
		return false // ≤12 由 hasLengthExplosion 管
	}
	limit := 6 * sr
	if limit < 200 {
		limit = 200
	}
	return or > limit
}

// echoGuardOff 指令回显判据是否被关到"仅保留现有可用性"这一应急档。
// 档位＝env `FILE_ECHO_GUARD` ＞ `system_config.file_echo_guard` ＞ 默认开（方案 §10.1.1 那一行）。
// 只有字面 0 关（含脏值在内的一律保持开）：把打错的一个字符读成"关掉回显闸"＝
// 整条文件链把提示词回显当译文写进产物，而管理台看上去"我只是改了个配置"。
// ⚠️ 原先只读 env ⇒ 运营在管理台填 0 完全不生效，必须重启进程才关得掉，
// 与方案里「env ＞ system_config ＞ 代码默认」的三级口径不符（本批对账补齐）。
func (e *Engine) echoGuardOff() bool {
	if v := strings.TrimSpace(os.Getenv("FILE_ECHO_GUARD")); v != "" {
		return v == "0"
	}
	if e != nil && e.St != nil {
		if v, _ := e.St.GetConfig("file_echo_guard"); strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v) == "0"
		}
	}
	return false
}

// fileTranslationRejectReason 文件译文可用性判据的**唯一实现体**：按序跑完全部门槛，
// 返回第一个拒绝项的可读名（空串＝可用）。判据顺序与旧 fileTranslationUsable 逐字一致，
// 只是把"哪一条拒了"从布尔值升级为原因名——供救援腿诊断日志点名，不改任何采纳行为。
// ★ 为什么把判据体挪到这里而不是在日志侧复刻一遍：AGENTS §一·11 的"两把尺子"纪律——
//
//	采纳判据与诊断读数必须读同一组纯函数，否则诊断会说"骨架拒的"而实际是"回显拒的"。
func (e *Engine) fileTranslationRejectReason(ctx context.Context, src, out, targetLang string) string {
	// ★ 2026-12-04 A1：直接透出可用性判据的**子原因码**（empty／same_as_source／…），
	// 不再返回 "IsTranslationUsable" 这个黑箱名——下游据此分类记账（A2 表）与收手（B 账本）。
	// 源码锁 usability_reason_gate_test.go 会扫全仓，禁止任何 `=="IsTranslationUsable"` 分支长回来。
	if issue := translationUsabilityIssueWithClaims(ctx, src, out, targetLang, e.NumberClaims); issue != "" {
		return issue
	}
	// ★ P0 骨架判据补强（2026-11-20，Q5 定案）：带品牌英文的骨架（旧判据靠 hasLetterRun
	//   会放行）在此拦下。放在 echoGuardOff() 之前——骨架是交付正确性问题，不受 echo 应急档控制。
	if isSkeletonForLangWithClaims(ctx, src, out, targetLang, e.NumberClaims) {
		return "IsSkeletonForLang"
	}
	// ★ 2026-12-16 工单162 B 条：采纳链的脚本一致性。主链检查 11 只保护走
	// applySegmentGates 的段，而本函数还被 KB 命中预填、identity 预填、极简补译、
	// 文档门禁定点重译候选采纳等**不过闸门**的写入点调用；那些点若拿到串语候选，
	// 只有 A 单独改仍会漏进 langTranslations。此处复用 A 的唯一出口统一堵住。
	// 放在 echoGuardOff() 之前——串语是交付正确性问题，不受 echo 应急档控制。
	if fileScriptAdoptGuardEnabled() && !gate.ScriptConsistent(targetLang, src, out) {
		return usabilityForeignScriptInTarget
	}
	// ★ 2026-11-22 tv13 终轮：数字格被吞成 1–3 个字母的静默垃圾（L150 → `ו`），
	//   旧判据全放行。放在 echo 应急档之前——交付正确性问题不受 echo 开关影响。
	if isNumericCellShortLetterGarbage(src, out) {
		return "isNumericCellShortLetterGarbage"
	}
	if e.echoGuardOff() {
		return ""
	}
	ui := uiLangFromCtx(ctx)
	if isProseInstructionEchoWithClaims(ctx, src, out, targetLang, ui, e.NumberClaims) {
		return "isProseInstructionEcho"
	}
	if hasLongTextExpansion(src, out) {
		return "hasLongTextExpansion"
	}
	return ""
}

// fileTranslationUsable 文件全链路写入点的统一判据：现有可用性 + 指令回显 + 长文爆炸。
// 应急档（FILE_ECHO_GUARD=0 或 system_config.file_echo_guard=0）仅保留现有可用性判据。
// ★ 2026-11-22：薄委托到 fileTranslationRejectReason（判据逻辑只有一份，原因名给诊断用）。
func (e *Engine) fileTranslationUsable(ctx context.Context, src, out, targetLang string) bool {
	return e.fileTranslationRejectReason(ctx, src, out, targetLang) == ""
}

// tmWriteUsable 译文记忆写回判据 = 采纳判据 + 段级数字等价。
//
// 为什么比采纳判据严：写回的译文会在下一单直出，数字错不会被交付门禁以外的任何环节拦住；
// 采纳判据只保证"这次能用"，写回判据必须保证"下次还能用"。
// ★ 2026-12-07 工单 138：写库判据只查可用性，差 10 倍的译法入库后反复命中、整单驳回；
// 数字判据与文档门禁 FID-01/SRC-02a 同源（translationqa.NumberPairUsable），不许另写一套。
// 与 fileTranslationUsable 刻意分开：文本逐行链/采纳链仍走旧判据，本条只管记忆写回两处。
func (e *Engine) tmWriteUsable(ctx context.Context, src, out, targetLang string) bool {
	// ★ 2026-12-10（工单 T20261209231842Z8D）：段级译文含换行一律拒写。
	// 文件提取的每段本来就是单行（fileproc 按行切），模型吐出 \n 只可能是串台/多段说明
	// （本单第 84 段吐了 6 行的 glossary 说明）。这种产物写进 TM 后每单命中、反复污染，
	// 且写回侧会折行掩盖症状——必须在入库前掐断。复核终稿提交同样过这一道。
	if strings.ContainsAny(out, "\r\n") {
		return false
	}
	if !e.fileTranslationUsable(ctx, src, out, targetLang) {
		return false
	}
	// 品牌专名写回判据与 TERM-03 同源；记忆跨租户复用，只认随代码发布的 baseline，
	// 不把某租户的覆盖译法写进公共记忆再命中别的租户。
	// ★ 2026-12-16 方案 §3.2：写库判据接认领层，保证"交付判过的合法写法也能写进 TM"。
	// resolver=nil（关档）时 WithClaims 内部退回规则层口径，逐字节等价旧版。
	if !translationqa.NumberPairUsableWithClaims(ctx, src, out, targetLang, e.NumberClaims) {
		return false
	}
	if tmBrandGuardEnabled() &&
		!translationqa.BrandVerbatimUsable(src, out, targetLang, translationqa.BaselinePolicy()) {
		return false
	}
	return true
}

// TextTranslationUsable 文本链路（逐行翻译/重发）可用的导出判据：
// 与文件链路同一把尺子（IsTranslationUsable + 指令回显 + 长文爆炸），避免文本工单再走一套。
func (e *Engine) TextTranslationUsable(ctx context.Context, src, out, targetLang string) bool {
	return e.fileTranslationUsable(ctx, src, out, targetLang)
}

// TranslateMinimalLine 单行极简补译的一枪（供只想自己控轮数的调用方使用）。
func (e *Engine) TranslateMinimalLine(ctx context.Context, src, targetLang string) (string, bool) {
	return e.translateSegmentMinimal(ctx, src, targetLang)
}

// LineRetryMax 单行补译的轮数档位（system_config text_line_retry_max，默认 3，钳 1~5）。
// ★ 2026-10-26 从 orchestrator 上移到 engine（唯一实现）：文本逐行链与图片原位链
//
//	要的是**同一件事**——"这一行还没翻出来，再给它几枪"。两处各读一次配置、各写一套钳位，
//	迟早长出一行翻三枪、另一行翻五枪那种"同一动作两个成本"的形态（AGENTS 那条"多把尺子"）。
//	⚠️ 走 ConfigInt 而不是 ConfigIntAllowZero：**这一族没有 0 档语义**，
//	配 0 或负数＝脏值，按默认走（裁决九-4 的钳位口径），不许把脏值读成"一枪都不打"。
func (e *Engine) LineRetryMax() int {
	n := 3
	if e != nil && e.St != nil {
		n = e.St.ConfigInt("text_line_retry_max", 3)
	}
	if n < 1 {
		n = 1
	}
	if n > 5 {
		n = 5
	}
	return n
}

// LineDeadStreakMin 判「上游断了」所需的**连续**空/失败占位数
// （system_config text_line_upstream_dead_streak，默认 3，钳 2~10）。
// 为什么取"连续"而不是"累计"：单行偶发失败很常见（超时／供应商抖动），下一行恢复正常就该继续翻；
// 连续三行全空才是"整批上游没在返回"的形态。下界给 2 是刻意不让配成 1——
// 一行失败就把整语种打成回填，等于把一次抖动放大成一份缺全文。
// 与 LineRetryMax 同族：文本逐行链与图片原位链共用，档位只在这一处读。
func (e *Engine) LineDeadStreakMin() int {
	n := 3
	if e != nil && e.St != nil {
		n = e.St.ConfigInt("text_line_upstream_dead_streak", 3)
	}
	if n < 2 {
		n = 2
	}
	if n > 10 {
		n = 10
	}
	return n
}

// RetryLineUntilUsable 单行补译梯（全仓唯一实现）：极简指令连打 N 轮，任一轮过统一判据即返回。
// 参数：ctx=上下文（取消即止损），src=这一行的原文，targetLang=目标语言。
// 返回：可用的译文；ok=false 表示 N 轮都没拿到可用形态 ⇒ **调用方按原文回落**（绝不留空行）。
// 四条设计取向：
//  1. 采纳判据只用**同一把** fileTranslationUsable（含回显/长文爆炸）——梯自己判"非空"就等于另立尺子；
//  2. 同一行连着两轮吐出一模一样的坏形态 ⇒ 收手（现网 7B 模型对短指令式源文有这种恒同形态，
//     再打也不会有新答案，白扣客户的积分）；
//  3. 每轮都是**单段请求**，不与其他行同批：长度爆炸那一族的病因就在批量上下文里
//     （裁决八-3d），把这一行单独送才是对症下药。
//  4. ★ 2026-10-27（工单 136 复盘）：主模型连打 N 轮之后**再换一族模型问一次**。
//     上面的取向 2 已经点破规律——"同一个模型对同一形态的答案是恒定的"，那 N 轮全空之后
//     继续用同一个模型重拨，第 N+1 轮的结果必然是第 1 轮的重放（现网实证：图片工单 136
//     首翻 + 硬闸 5 轮 + 逐行 3 轮全是初翻模型 Hy，八次调用八次空槽；轮次上限 2026-10-28 已收敛为 3）。
//     而链路上本来就有第二族模型（校对腿，现网配 GPT），它**从未被用来"翻"过任何一段**——
//     只用来"审"已有译文。这一档把它补上：初翻模型翻不出的形态，换一族模型往往一次就过
//     （同一句话走单条腿实测，Hy 给出的译文完全正确，说明"翻不出来"从来不是这句话的属性，
//     而是"批量形态 + 这个模型"的组合属性）。
func (e *Engine) RetryLineUntilUsable(ctx context.Context, src, targetLang string) (string, bool) {
	v, ok, _ := e.retryLineUntilUsableDiag(ctx, src, targetLang)
	return v, ok
}

// retryDiag 补译梯的**诊断读数**（只为排障存在，不参与任何判定）。
//
// ★ 2026-10-27（工单 136 复盘 C 项）为什么需要它：失败之后只知道"这行没翻出来"是不够的——
// "上游压根没回"（换模型/换问法才可能救）与"上游回了但被我们判死"（判据过杀，要改判据）
// 在交付面上**同形**（都写"仍为空"），而两种成因的修法完全相反。本单排障时正是因为缺这一层，
// 只能拿交付 .md 反推。
//
// ⚠️ 刻意**不**记候选原文：模型输出是客户内容的衍生物，日志不进客户面但也不该承担泄漏风险
// （AGENTS 日志口径）。所以这里只留"长度 + 形态分类"，形态用现成的判据函数反推。
type retryDiag struct {
	MainRounds   int    // 主模型实际打了几轮（被取消/恒同形态提前收手时小于 LineRetryMax）
	ReviewTried  bool   // 是否走到了换模型档
	LastCandLen  int    // 最后一轮候选的字符数（0 ⇒ 上游连空串都没给）
	LastCandKind string // empty / placeholder / explosion / echo / skeleton / unusable（见 candidateKind）
}

// retryLineUntilUsableDiag 补译梯本体，额外返回诊断读数。
// 与 RetryLineUntilUsable 是**同一个实现**——不许各写一份（本仓「多把尺子」那一族）。
func (e *Engine) retryLineUntilUsableDiag(ctx context.Context, src, targetLang string) (string, bool, retryDiag) {
	rounds := e.LineRetryMax()
	diag := retryDiag{}
	last := ""
	for r := 0; r < rounds; r++ {
		if ctx.Err() != nil {
			break
		}
		// ★ 2026-12-04 B（接线点 4）：补译梯与文件链各救援腿共用同一本账。
		//   即时链没有工单上下文，账本走进程内 LRU（同一条源文被反复补译同样要封顶）。
		if !e.rescueAllow(ctx, targetLang, src) {
			break
		}
		diag.MainRounds++
		v, ok := e.translateSegmentMinimal(ctx, src, targetLang)
		if !ok || strings.TrimSpace(v) == "" {
			diag.LastCandLen = 0
			diag.LastCandKind = "empty"
			e.rescueMark(ctx, targetLang, src, "empty")
			continue
		}
		diag.LastCandLen = len([]rune(strings.TrimSpace(v)))
		if e.fileTranslationUsable(ctx, src, v, targetLang) {
			e.rescueMark(ctx, targetLang, src, "")
			return v, true, diag
		}
		diag.LastCandKind = e.candidateKind(ctx, src, v, targetLang)
		// ★ 2026-12-04 B：这一次真拨了上游、产物被判据拒 ⇒ 记一次（失败行只在首失败时打）。
		e.rescueMark(ctx, targetLang, src, diag.LastCandKind)
		if v == last {
			break
		}
		last = v
	}
	// ★ 换模型档（取向 4）：主模型的 N 轮已经全部落空，改用校对模型单独翻这一段。
	// 只在主模型腿真的没救时才走到这里，所以对正常单的成本影响为零；
	// 判据仍然只用 fileTranslationUsable——换模型不是换尺子。
	// ★ 2026-12-04 B：换模型这一枪同样受账本约束（它比主模型更贵，更需要封顶）。
	if ctx.Err() == nil && e.rescueAllow(ctx, targetLang, src) {
		diag.ReviewTried = true
		if v, ok := e.translateSegmentByReviewModel(ctx, src, targetLang); ok {
			diag.LastCandLen = len([]rune(strings.TrimSpace(v)))
			if e.fileTranslationUsable(ctx, src, v, targetLang) {
				e.rescueMark(ctx, targetLang, src, "")
				return v, true, diag
			}
			diag.LastCandKind = e.candidateKind(ctx, src, v, targetLang)
			e.rescueMark(ctx, targetLang, src, diag.LastCandKind)
		} else {
			diag.LastCandLen = 0
			diag.LastCandKind = "empty"
			e.rescueMark(ctx, targetLang, src, "review_empty")
		}
	}
	// ★ 2026-12-17 E1：把补译梯的诊断读数透传进本单成因账（判据本体一行未改）。
	// 即时链（无 HandleFile ctx）没有账本，这里天然空转；只有文件链能读到。
	noteUntranslatedCause(ctx, targetLang, src, untranslatedDiagCause(diag.LastCandKind))
	return "", false, diag
}

// candidateKind 把"被判死的那份候选"归到一档成因（**只分类，不回传原文**）。
//
// 分类顺序即优先级：空/占位 → 长度爆炸 → 骨架（中文被洗空）→ 指令回显 → 其余不可用。
// 每一档对应的修法都不同，所以分类必须用**现成的判据函数**反推，
// 不许在这里另写一套"看起来像什么"的启发式（否则日志与判据会各说各话）。
func (e *Engine) candidateKind(ctx context.Context, src, cand, lang string) string {
	t := strings.TrimSpace(cand)
	switch {
	case t == "":
		return "empty"
	case IsFailurePlaceholder(t):
		return "placeholder"
	case IsLengthExplosion(src, t) || hasLongTextExpansion(src, t):
		return "explosion"
	}
	// 骨架档：后处理之后没有任何连续两个字母 ⇒ 汉字被 StripChineseInNonZh 洗掉只剩标点
	// （工单 136 的邻座缺陷，判据 3″ 抓的就是它）。
	if !hasLetterRun(PostProcessTranslation(t, lang), 2) {
		return "skeleton"
	}
	if !e.echoGuardOff() && isProseInstructionEchoWithClaims(ctx, src, t, lang, uiLangFromCtx(ctx), e.NumberClaims) {
		return "echo"
	}
	return "unusable"
}

// translateSegmentByReviewModel 用**校对模型**单独翻一段（补译梯的换模型档，唯一实现）。
//
// 与 translateSegmentMinimal 的分工：那个走主模型（初翻档），这个走校对档
// （system_config.stage_models.review / 环境变量，现网配的是另一家模型）。
// 三个要点：
//  1. 走 SingleLangTranslate 而不是 TranslateOne——后者会先查 KB/TM 精确命中，
//     一旦库里有一条"原文→原文"的脏行就会短路返回原文、一个模型调用都不打，
//     换模型档等于被同一条脏行原地挡回（那正是本档要绕开的形态）。
//  2. 仍然带 WithMinimalInstruction：不带中文尾注的那一档对短段更稳（见 engine.go 的取用点）。
//  3. 空串一律按失败返回，让调用方继续走"按原文回落 + 点名"的既有出口。
func (e *Engine) translateSegmentByReviewModel(ctx context.Context, seg, targetLang string) (string, bool) {
	if e == nil {
		return "", false
	}
	// ★ 2026-11-21：复核链路关闭时这一档（换复核模型补译）不拨模型，交给调用方走既有回落出口。
	if !e.ReviewEnabled(ctx) {
		return "", false
	}
	callCtx := WithMinimalInstruction(ctx)
	if llm.TicketIDFromCtx(ctx) > 0 {
		callCtx = llm.WithUsageStage(callCtx, llm.UsageStageFileRepair)
	}
	v, err := e.SingleLangTranslate(callCtx, seg, targetLang, nil,
		DetectSourceLang(seg), config.StageReview)
	if err != nil || strings.TrimSpace(v) == "" {
		return "", false
	}
	return v, true
}

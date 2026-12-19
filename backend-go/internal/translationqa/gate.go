// ============ translationqa/gate.go · 职责说明 ============
// 文档级翻译质量门禁的 25 条断言实现（23 + FID-07 + DEL-04）。
//
// 输入是整篇源文与整篇译文（按行对齐），输出是 PASS/WARN/BLOCK 三态报告。
// 关键纪律：
//   - 所有命中先分 TRANS（翻译系统责任）与 SOURCE（源文/导出责任）；SOURCE 只归档，不改状态。
//   - P0 只由 TRANS 类触发；语义判断（SRC-02b）只做 P1 人工抽检。
//   - 源文异常一律保真，不把“修好源文”当成绩。
//   - 数字、URL、术语匹配全部走归一化/词边界，不让合规本地化误报。
//
// =============================================
package translationqa

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	segGate "translator/internal/gate"
	"translator/internal/numberclaim"
	"translator/internal/textscript"
)

// docFID03TargetScriptEnabled FID-03 目标语脚本口径开关（2026-12-16 工单162 C 条，默认开）。
// `DOC_FID03_TARGET_SCRIPT=0|off|false` ⇒ 回到旧两参 translatedCharRatio（任意体系字母
// 都算"已翻译"），逐字节回退。translationqa 是无 store 依赖的纯门禁包，沿用纯 env 形态。
func docFID03TargetScriptEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_FID03_TARGET_SCRIPT"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// fid03MinHanShare 读 FID03_MIN_HAN_SHARE（默认 0.5，钳 0–1）。
// 0.5 的实证依据：真实 textscript.Share 下纯品牌格 share=0.00、混合标签格 0.11–0.14、
// 真中文句段 1.00——三者被这一条线干净分开（见 fid03_target_script_test.go 表驱动用例）。
func fid03MinHanShare() float64 {
	raw := strings.TrimSpace(os.Getenv("FID03_MIN_HAN_SHARE"))
	if raw == "" {
		return 0.5
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0.5
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// fid03SourceCJKGateEnabled 读 FID03_SOURCE_CJK_GATE（默认 on；0/off/false 整体回退改前）。
func fid03SourceCJKGateEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("FID03_SOURCE_CJK_GATE"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// fid03Applicable 判 FID-03（目标语字符占比）是否适用于本格。
//
// ★ 2026-12-17 工单 393HJ B 条：不能用"源文有无汉字"判适用域——`官方账号`、
// `国际 CRM 套件` 源文都有 4 个汉字，仍会被 P0 判死。正确判据是**源文可译内容占比**：
//   - A 纯品牌/编号格（汉字极少、拉丁为主）⇒ 不适用，原样保留正确；
//   - B 混合标签格（少量汉字 + 大段品牌）⇒ 不适用 FID-03，由 FID-02/TERM-05 覆盖；
//   - C 真中文句段（汉字占主导）⇒ 适用，译成纯拉丁仍是脚本污染，必须触发。
//
// 这里只判"这一格该不该用这把尺子"，translatedCharRatio 本体一行不改——
// 12-16 脚本污染护栏的第二档（目标字母 0 但其它体系字母非 0 ⇒ ratio=0）仍在。
func fid03Applicable(src string) bool {
	if !fid03SourceCJKGateEnabled() {
		return true // 关档逐字节回到改前：所有格都过 FID-03
	}
	counts := textscript.Share(stripMarkup(src))
	han := counts[textscript.Han]
	if han == 0 {
		return false // 纯拉丁/数字/标记格：没有可译中文，FID-03 无从谈起
	}
	total := 0
	for _, n := range counts {
		total += n
	}
	if total == 0 {
		return false
	}
	return float64(han)/float64(total) >= fid03MinHanShare()
}

// docFID07Disabled FID-07 的 kill-switch（默认开）。
// `DOC_FID07_PRODUCT=0|off|false` ⇒ 整条断言不跑，回到"产物数字只 WARN 不阻断"的旧行为。
// 只退新增腿，不动 FID-01/SRC-02a 任何逐段数字判据。
func docFID07Disabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_FID07_PRODUCT"))) {
	case "0", "off", "false":
		return true
	}
	return false
}

// docDiscourseObserveEnabled DEL-04 话语开头 P1 观测的 kill-switch（默认开）。
// `DOC_DISCOURSE_PREFACE_OBSERVE=0|off|false` ⇒ 整条断言不跑，行为逐字回退。
// 只退新增腿；提示词侧的约束句（engine.purityInstructionNote）无开关，属 B4 缓存前缀一次性换档。
func docDiscourseObserveEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_DISCOURSE_PREFACE_OBSERVE"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// 断言编号常量：报告里直接用这些字面量，调用方不需要再抄一份。
const (
	idSTR01  = "STR-01"
	idSTR02  = "STR-02"
	idSTR03  = "STR-03"
	idSTR04  = "STR-04"
	idSTR05  = "STR-05"
	idSTR06  = "STR-06"
	idSRC01  = "SRC-01"
	idSRC02A = "SRC-02a"
	idSRC02B = "SRC-02b"
	idTERM01 = "TERM-01"
	idTERM02 = "TERM-02"
	idTERM03 = "TERM-03"
	idTERM04 = "TERM-04"
	idTERM05 = "TERM-05"
	idFID01  = "FID-01"
	idFID02  = "FID-02"
	idFID03  = "FID-03"
	idFID04  = "FID-04"
	idFID05  = "FID-05"
	idFID06  = "FID-06"
	idFID07  = "FID-07" // ★ 2026-12-10：交付产物数字守恒（整篇产物层，区别于逐段的 FID-01/SRC-02a）
	idDEL01  = "DEL-01"
	idDEL02  = "DEL-02"
	idDEL03  = "DEL-03"
	idDEL04  = "DEL-04" // ★ 2026-12-19 E2N：译文话语开头 P1 观测（非阻断）
)

// 黑名单规则：源文出现 Source 时，译文出现任一 Banned 即判 TRANS P0。
// 这是文档级唯一事实源；段落级 internal/gate 的希伯来词表只管段落，不在此汇总。
//
// ★ 工单150 A1.1：每条加 Lang 维度与 Aliases。
// Lang 为空表示仅 he（历史行为）；Required 凡 glossary 收录的词必须与 glossary.targets[lang].target
// 逐字相等（D6 跨面等值锁）。Aliases 只放行（用 segGate.TermFollows 判），不进 Banned。
// Banned 按射程留在本面、不并集、不继承——`科目` 文档级含 תחומים、段级只有 מדעים 是有意的。
var documentBlacklist = []struct {
	Source   string
	Required string
	Banned   []string
	Lang     string   // 空＝he（历史兼容）；其它语种按码匹配
	Aliases  []string // 允许的旧写法/词干/超串；命中即视为已遵循，不进 Banned
}{
	{"线索", "לידים", []string{"רמזים", "סימפטומים", "ניצולים", "לידה"}, "he", []string{"ליד"}},
	{"评分模型", "מודל ניקוד", []string{"דיפלוי זיכרון", "מודל דירוג זיכרון"}, "he", []string{"מודל ניקוד ללידים"}},
	{"分层分组引擎", "מנוע פילוח וקיבוץ", []string{"מחלקות מפורגנות", "מחלקות מגובשות"}, "he", nil},
	{"归因", "ייחוס", []string{"תפרידה", "להצבעה", "תפעול"}, "he", nil},
	{"孵化池", "בריכת אינקובציה", []string{"מאגר הדגירה", "בריכת הפרית"}, "he", nil},
	{"第三方", "ממקורות צד שלישי", []string{"משלושה צדדים"}, "he", nil},
	{"POC", "פיילוט (POC)", []string{"פיור-טוסט", "פיור-פרוק"}, "he", nil},
	{"科目", "סעיף", []string{"מדעים", "תחומים"}, "he", nil},
	{"ROX LEAD-AI", "ROX LEAD-AI", []string{"רוקס ליד־איי"}, "he", nil},
}

// 专名对照：源文专名允许的目标语写法。缺一即 FID-05 P0。
// 这张表保留 he 基线写法（含历史合法变体），供 ProperNounCanonicalsFor 与存量测试逐字读取；
// 其它语种的专名由 glossary.targets[lang] 经 properNounOptionsFor 提供（D6 等值锁覆盖交集词）。
var properNounOptions = map[string][]string{
	"阿联酋": {"איחוד האמירויות", "איחו״ל", "איחו\"ל"},
	"欧美":  {"אירופה וארה״ב", "אירופה/אמריקה", "באירופה ובארה״ב", "אירופה/ארה״ב", "באירופה ובארה\"ב"},
	"奇瑞":  {"צ'רי", "צ׳רי"},
}

// ProperNounCanonicalsFor 返回源段命中的专名 → 允许译法副本；无命中返回空 map。
// 与 FID-05 的判据共用 properNounOptions 这一张表；map 与 slice 都深拷贝，
// 调用方修改返回值不得污染判据表（单一事实源仍在本文件）。
//
// ★ 本签名是 he 基线的兼容入口（历史调用方与存量测试逐字不变）。
// 需要按语种取值时用 ProperNounCanonicalsForLang。
func ProperNounCanonicalsFor(src string) map[string][]string {
	return properNounCanonicalsFor(src, "", true)
}

// ProperNounCanonicalsForLang 按语种返回专名允许译法（★ 工单150 A1.1）。
// lang=he 与 ProperNounCanonicalsFor 逐字一致；其它语种从 glossary.targets[lang] 取专名词的
// canonical + aliases，查不到即 no-op（不回退 he、不回退 en）。
func ProperNounCanonicalsForLang(src, lang string) map[string][]string {
	return properNounCanonicalsFor(src, lang, false)
}

// properNounNames 专名词集合（FID-05 与 glossary 专名条目的交集由 D6 锁钉）。
var properNounNames = []string{"阿联酋", "欧美", "奇瑞"}

// properNounCanonicalsFor 取某源词在目标语的合法专名写法集合（legacyHe 兼容旧 he 扁平表）。
func properNounCanonicalsFor(src, lang string, legacyHe bool) map[string][]string {
	out := make(map[string][]string, len(properNounNames))
	for _, name := range properNounNames {
		if !strings.Contains(src, name) {
			continue
		}
		if legacyHe || lang == "he" {
			if vals, ok := properNounOptions[name]; ok {
				out[name] = append([]string(nil), vals...)
			}
			continue
		}
		// 非 he：只从 glossary 专名词取该语种 canonical + aliases。
		for _, e := range glossaryData.Entries {
			if e.Source != name {
				continue
			}
			if target, aliases, ok := e.TermFor(lang); ok {
				vals := append([]string{target}, aliases...)
				out[name] = vals
			}
			break
		}
	}
	return out
}

// 内部工单措辞：译文出现而源文对应位置没有时判 DEL-01 P0。
// internalLeakPhrases 内部措辞泄漏清单（命中条件：译文含而源文不含 ⇒ P0）。
// ★ 2026-12-17 工单 393HJ D 条：补三条英文 glossary 注入指令——工单 165 的 EN 产物
//
//	第 29 行仍有 `These items come from a system terminology document…`，原 5 条中文短语射程外。
//	清单只认提示词骨架句，不是静态品牌/写法白名单（12-16 裁示：不教门禁认写法）。
var internalLeakPhrases = []string{
	"未译出内容", "上游未返回", "模型多轮", "请求作画", "待人工补译",
	"These items come from a system terminology document",
	"A reference glossary was cross-checked",
	"ignore any entry that does not fit the context",
}

// ===== 话语开头 P1 观测（★ 2026-12-19 工单 E2N，DEL-04）=====
//
// 模型偶尔自带 "Please note that…" 这类话语开头，内容其实有源、只是多了一句开场白。
// 判 P0 会误杀，故只做 P1 观测：源文没有对应提示语、且译文以这些开头时记一条 WARN，
// 人工复核吸收，绝不自动删句。两张窄表不是品牌/写法白名单（12-16 裁示不教门禁认写法），
// 只是「模型行为伪影」的观测清单；不进 internalLeakPhrases（那条被 8 条冻结锁钉死）。
var discoursePrefaces = []string{
	"please note that", "it should be noted that", "note that", "please be advised that",
}

// discourseSourceCues 源文命中其中任一条 ⇒ 话语开头是正常翻译，不报。
var discourseSourceCues = []string{"注意", "请注意", "留意", "需知", "note that", "please note"}

// 翻译引入的标记：源文没有而译文有的才判 STR-05 P0；<br> 属源文自带，不在此列。
var translationLeakTags = []string{"<sN>", "</sN>", "<s1>", "</s1>", "<t>", "</t>"}

// numericSlotTagRe 成对纯数字槽位标签的粗筛（★ 2026-12-19 工单 E2N）。
// 模型偶尔把批量契约 <sN> 写成 <1>，嵌套 <s1><1>…</1></s1> 的 <1> 会漏进交付表头。
// 标签体 [^<>]{0,900} 与 engine.stripNumericSlotTags 的「体不含 '<'、≤900 rune」严格同源。
// Go RE2 无反向引用，开闭是否同号由 HasNumericSlotTag 用两个捕获组在 Go 里比。
var numericSlotTagRe = regexp.MustCompile(`<(\d{1,3})>[^<>]{0,900}</(\d{1,3})>`)

// HasNumericSlotTag 判字符串里有没有「开闭同号的成对数字标签」。
// 只把 <1>x</1> 算命中，<1>x</2> 不算——与 engine 侧 stripNumericSlotTags 口径一致
// （B5 parity 锁跨包调用本函数对账）。导出是刻意的：判据唯一入口，供验收/对账复用。
func HasNumericSlotTag(s string) bool {
	for _, m := range numericSlotTagRe.FindAllStringSubmatch(s, -1) {
		if m[1] == m[2] {
			return true
		}
	}
	return false
}

// 文档门禁用到的正则集合：标题编号、URL、中文残留。
// ★ 2026-12-16 方案 P3 撤除：旧版这里还有 reTwoDigitYear/reMonth6/reHebrewJune/
// reTwoMonths/reHebrewDualMonth 五条"6月↔ביוני、2个月↔חודשיים、26年↔2026"的写法正则，
// 属"再补一条写法实例"的邪路（且无条件对所有语种生效，en 的 5-6月 被抹 6 是漏判）。
// 数字写法等价改由 engine 认领层（SEMANTIC CLAIM）按证据回执判定，规则层只做结构归一。
var (
	// ★ 2026-12-11 工单149 B线：去掉 `^` 锚，章节编号可从标题行任意位置抽取。
	// 希伯来语等 RTL 目标语里模型会把编号写在词后（בסיס פלטפורם 5.2 + ...），
	// 旧的行首锚会把它判成「章节编号缺失」——那是排版假设错误，不是译文真丢编号。
	// 只在 headingNumber 内用 isHeadingLine 守卫限定「标题行」，不放宽到正文任意数字。
	reHeadingNumber = regexp.MustCompile(`(\d+(?:\\?\.\d+)*)`)
	// ★ 2026-12-04 C2：`reCircled` 已删除——枚举标记的 rune 区间唯一事实源在 gate 包，
	//   文档级改走 segGate.EnumerationAudit / EnumerationLabels，此处不再保留第二份。
	reURL    = regexp.MustCompile(`https?://[^\s)]+`)
	reCJKRun = regexp.MustCompile(`\p{Han}{3,}`)
)

// normalizeNumberPair 只做**结构归一**（与语种、写法无关的确定性变形），供数字差集比对。
// ★ 2026-12-16 方案 P2/P3 撤除：旧版在此剥 6月/2个月/26年、套 numberEquivalentPairs 七条
// 硬编码等价对——那批是"教门禁认写法"的补丁，误报与掩盖并存。写法等价改由认领层处理，
// 这里仅保留：剥 Markdown 粗体碎片（**5****\.1 不当成 5/1 两个数）、剥组件标签 P0。
func normalizeNumberPair(src, tr string) (string, string) {
	// 源译两侧的 Markdown 粗体碎片都要剥：`**5****\.1` 与 `**5****.3****` 不得被拆成 5/1 两个数。
	src = strings.ReplaceAll(src, "*", "")
	tr = strings.ReplaceAll(tr, "*", "")
	// P0 是组件编号标签，不是数值；两侧一起剥，避免目标语 P0 被拆出数字 0。
	src = strings.ReplaceAll(src, "P0", "")
	tr = strings.ReplaceAll(tr, "P0", "")
	return src, tr
}

// NumberEquivalenceHintsFor 保留签名以兼容存量调用点；方案 §3.2 起提示词侧改由认领回执
// （NumberContract）生成"该写法已被接受"的说明，静态写法补丁表已撤除，故恒返回空。
func NumberEquivalenceHintsFor(src string) []string {
	return nil
}

// NumberPairUsable 段级数字等价判据：供译文记忆写回前自锁、全库审计复用。
// 与 RunDocument 的 FID-01/SRC-02a 共用 normalizeNumberPair + gate.NumberAudit 同一把尺子，
// 禁止在此另写归一/换算逻辑（AGENTS §一·11）。
// miss 对应 FID-01（源有译无，上文 gate.go:277/282）；extra 对应 SRC-02a（译有源无，
// gate.go:401-411）——文档级 FID-01 与 SRC-02a 都是 P0、无 WARN 分流，所以这里两侧都拒，
// 不许"放宽 extra 只留 miss"，否则译文新增数字会被写进库再复现。
//
// ★ 2026-12-07 工单 T202612070001337KY：写库判据只查"可用性"不查数字等价，
// 差 10 倍的译法（万→千）被写进库，下一单命中即整单驳回。写库必须与交付同一把尺子。
func NumberPairUsable(src, tr string) bool {
	a, b := normalizeNumberPair(src, tr)
	miss, extra := segGate.NumberAudit(a, b)
	return len(miss) == 0 && len(extra) == 0
}

// EnumerationBlocked 判断报告里是否还有未消化的枚举序号阻断（STR-04 的 P0）。
//
// 用途：文档门禁的"先修再拒"逻辑（engine/docgate_repair.go）只消化 STR-04 这一类，
// 其余 P0（STR-01 行数、STR-02 管道符…）必须继续阻断。把"哪一类算可修"收在这里，
// 调用方就不再硬编码 `"STR-04"` 字面量（idSTR04 是包内常量，对外只能经这个判据）。
func EnumerationBlocked(r *Report) bool {
	if r == nil {
		return false
	}
	for _, h := range r.Hits {
		if h.ID == idSTR04 && h.Severity == "P0" {
			return true
		}
	}
	return false
}

// RunDocument 执行文档级门禁（23 条断言）。
//
// source 与 translation 必须是同一篇文档的整篇文本；lang 为目标语言码。
// 返回的 Report 已算好三态、退出码与计数，调用方只负责落盘/展示/触发重试。
// 所有命中先分 TRANS（翻译系统责任）与 SOURCE（源文/导出责任）：SOURCE 只归档不改状态，
// P0 只由 TRANS 类触发；语义判断（SRC-02b）只做 P1 人工抽检。
//
// ★ 与 NumberPairUsable 的关系：本函数的 FID-01/SRC-02a 与它共用
// normalizeNumberPair + gate.NumberAudit 同一把尺子；写库前自锁与全库审计都走那条薄委托，
// 不许在别处另写数字归一/换算（否则"写库放行、交付驳回"的裂口会重新长出来）。
func RunDocument(source, translation, lang string) *Report {
	return RunDocumentAckWithPolicy(source, translation, lang, nil, BaselinePolicy())
}

// RunDocumentWithPolicy 同 RunDocument，但使用调用方传入的品牌 policy。
// 引擎侧一律走它，保证「提示词看到的品牌」与「门禁判的品牌」同源；
// 离线 CLI 仍走 RunDocument 的 baseline 包装，行为逐字节不变。
func RunDocumentWithPolicy(source, translation, lang string, p BrandPolicy) *Report {
	return RunDocumentAckWithPolicy(source, translation, lang, nil, p)
}

// RunDocumentAck 同 RunDocument，但允许调用方声明「这些行已经按原文保留、不必再判行级项」。
//
// 用途：engine 的 C3 修复腿与文档门禁兜底腿都会把不可救的行写成**中文源文**并按原文交付；
// 若不 ack，同一道门禁下一跳就会用 FID-02（中文残留）/ FID-03（字符占比）把这一行再判死，
// 「先修再拒」等于没生效（工单 T202612070001337KY 的第 89 段就是这个形态）。
//
// 边界（三条，缺一条就会把真问题一起放走）：
//  1. 只跳过行级项：STR-02 / STR-04 / STR-05 / FID-01..05 / DEL-01 / DEL-02 / TERM-01 /
//     SRC-01 / SRC-02a 的行内判定（这些 Hit 的 Line 就是该行；SRC-01/DEL-02/标题保真都在
//     主循环里由 checkSourceAnomalies / checkTitleFidelity 产出）；
//  2. 整篇项基本不变：TERM-02 汇总、TERM-04/05、STR-03、SRC-02a 的整篇 URL/专名腿、
//     FID-06 一律照跑 —— 它们不是"某一行的事"，ack 一行不能把它们带走；
//     例外（★ 2026-12-18 工单168）：TERM-03 新增"品牌词所在全部源行都已 ack"的过滤，
//     未译出段按原文保留时品牌词带不进译文属"没译"非"译错"，不得整篇判死（同 DOC_GATE_OVERALL_ACK 开关）；
//  3. STR-01 行对齐不变：ack 不参与行数比较，行数不齐照旧 P0。
//
// ack 的键是**源文行号（1 基）**，与 orderedSrc 的 1 基下标同源。
func RunDocumentAck(source, translation, lang string, ack map[int]bool) *Report {
	return RunDocumentAckWithPolicy(source, translation, lang, ack, BaselinePolicy())
}

// RunDocumentAckWithPolicy 旧签名的门禁入口（离线 CLI / 单测 / 既有夹具全部走这里）。
// ★ 2026-12-10（方案 A3）：productText 不进这个签名——Go 没有可选参数，改签名要动 8 个
// 调用点并破坏夹具。它委托 runDocumentCore 并传空 productText ⇒ FID-07 不跑，行为逐字不变。
func RunDocumentAckWithPolicy(source, translation, lang string, ack map[int]bool, p BrandPolicy) *Report {
	return runDocumentCoreWithDeps(source, translation, "", lang, ack, p, nil)
}

// RunDocumentAckWithProduct 是文件链专用入口：多传一份 productText（写回后的整篇交付产物）。
// 只有它跑 FID-07（交付产物数字守恒）——专抓「逐段真值对、写回产物错」的脱钩。
// 引擎侧 3 处调用点改用本函数；其余 5 处保持旧函数不动。
// ★ 2026-12-16：本入口仍不接认领层（内部 deps=nil）——认领层只在 WithClaims 入口启用，
// 保证离线 CLI/存量夹具逐字节不变。
func RunDocumentAckWithProduct(source, translation, productText, lang string, ack map[int]bool, p BrandPolicy) *Report {
	return runDocumentCoreWithDeps(source, translation, productText, lang, ack, p, nil)
}

// RunDocumentAckWithClaims 是 2026-12-16 认领层入口：在 WithProduct 基础上多传 ctx 与 resolver。
// 数字/概念语义写法认领叠加在规则层之上（减免层，不是第二把尺子）：
// resolver=nil 或判据不可用 ⇒ 规则层缺失降 P1 警告（§2.4），绝不新增 P0。
// 旧入口（RunDocument*/WithProduct）内部传 nil deps，行为逐字节不变。
func RunDocumentAckWithClaims(ctx context.Context, source, translation, productText, lang string,
	ack map[int]bool, p BrandPolicy, resolver numberclaim.Resolver) *Report {
	return runDocumentCoreWithDeps(source, translation, productText, lang, ack, p, &claimDeps{ctx: ctx, resolver: resolver})
}

// runDocumentCore 6 参旧签名（存量测试夹具直接调用它）：委托 7 参版传 nil deps。
// 保持签名不变是为了不改十几个 `_test.go` 夹具——它们是回归基线的锚点。
func runDocumentCore(source, translation, productText, lang string, ack map[int]bool, p BrandPolicy) *Report {
	return runDocumentCoreWithDeps(source, translation, productText, lang, ack, p, nil)
}

// runDocumentCoreWithDeps 文档门禁唯一判据体。
// productText 为空 ⇒ 跳过 FID-07（逐字等价于改造前）；非空 ⇒ 追加产物级数字守恒断言。
// deps 为 nil ⇒ 不接认领层（旧语义）；非 nil ⇒ FID-01/FID-07/SRC-02a/SRC-01 走认领减免。
func runDocumentCoreWithDeps(source, translation, productText, lang string, ack map[int]bool, p BrandPolicy, deps *claimDeps) *Report {
	_ = loadAll()
	if p.entries == nil {
		p = BaselinePolicy() // 零值等价于基线，防止夹具漏传 policy 时静默丢判据
	}
	r := &Report{
		State:          "PASS",
		Baseline:       configData.Baseline,
		Version:        configData.Version,
		AssertionTotal: configData.AssertionCount,
		Manifest: &JobManifest{
			SourceAnomalyRegistry: registryData.Version,
			GlossaryVersion:       glossaryData.Version,
			NormalizationVersion:  configData.Version,
		},
	}
	srcLines := strings.Split(source, "\n")
	trLines := strings.Split(translation, "\n")

	// STR-01：行对齐是后续所有行级断言的前提。对不齐就不猜行号。
	if len(srcLines) != len(trLines) {
		diff := len(trLines) - len(srcLines)
		if diff < 0 {
			diff = -diff
		}
		limit := str01Limit(len(srcLines))
		if diff > limit {
			r.Hits = append(r.Hits, Hit{ID: idSTR01, Class: "TRANS", Line: 0, Severity: "P0",
				Detail: fmt.Sprintf("源译行数 %d/%d，超过阈值 %d", len(srcLines), len(trLines), limit),
				Action: "回填缺失行或裁剪多余行"})
		}
		r.Undetermined = append(r.Undetermined, "行对齐失败，后续行级断言未执行")
		return finalize(r)
	}

	// 章节上下文：TERM-02 按 h2 小节判定，跨小节变体只记 WARN。
	sectionOfLine := make([]string, len(srcLines))
	currentSection := "开篇"
	for i := range srcLines {
		if n := headingNumber(srcLines[i]); n != "" {
			currentSection = n
		}
		sectionOfLine[i] = currentSection
	}

	// 跨行累积状态。
	termVariants := map[string]map[string]map[string]bool{} // 源词 -> 小节 -> 译法集合
	srcURLs, trURLs := collectURLs(source), collectURLs(translation)

	for i := range srcLines {
		src, tr := srcLines[i], trLines[i]
		line := i + 1

		// ★ 2026-12-08 ③：已按原文保留的行跳过全部**行级**项（整篇项在循环外，不受影响）。
		//   继续用循环而不是抽 checkLine：行级断言全部内联在这里，抽函数等于把 130 行搬一次。
		if ack[line] {
			continue
		}

		// STR-02：表格列数守恒。
		if strings.Count(src, "|") != strings.Count(tr, "|") {
			r.Hits = append(r.Hits, Hit{ID: idSTR02, Class: "TRANS", Line: line, Severity: "P0",
				Detail: fmt.Sprintf("管道符数量 %d/%d", strings.Count(src, "|"), strings.Count(tr, "|")),
				Action: "按源文重建该行"})
		}

		// STR-04：枚举序号多重集逐行守恒。
		// ★ 2026-12-04 C2：判据唯一实现在 gate.EnumerationAudit（文档级与段级共用同一份，
		//   连 §2.5 的「同序号纯数字行首」容忍腿也一起共用）。这里**不许**再自带 rune 集合：
		//   修前那份 reCircled 只认三族、与 gate 的枚举表是两把尺子，任一侧加一族就会出现
		//   「段级报、文档级不报」的分裂。Detail 仍保持 `枚举序号 源=[…] 译=[…]` 便于历史日志对账。
		//   文档级刻意**不设门槛**：逐行对齐后任何标记缺失都是事实损失；段级才需要精度阈值
		//   （单标记触发重译会白烧模型调用，见 gate.enumerationStrictApplicable）。
		if missing, duplicated, _ := segGate.EnumerationAudit(src, tr); len(missing) > 0 || len(duplicated) > 0 {
			r.Hits = append(r.Hits, Hit{ID: idSTR04, Class: "TRANS", Line: line, Severity: "P0",
				Detail: fmt.Sprintf("枚举序号 源=%v 译=%v", segGate.EnumerationLabels(src), segGate.EnumerationLabels(tr)),
				Action: "补序号；重号保留首个"})
		}

		// STR-05：只抓翻译引入的标记，<br> 归 SOURCE-MARKUP。
		for _, tag := range translationLeakTags {
			if strings.Contains(tr, tag) && !strings.Contains(src, tag) {
				r.Hits = append(r.Hits, Hit{ID: idSTR05, Class: "TRANS", Line: line, Severity: "P0",
					Detail: fmt.Sprintf("译文出现源文没有的标签 %s", tag), Action: "剥离标签并还原语义"})
			}
		}
		// ★ 2026-12-19 E2N：成对数字槽位标签 <1>x</1> 的结构判据。
		// 不进 translationLeakTags（那会把合法 <1> 别名也判 P0）；只按「源无译有」判，
		// 且开闭必须同号（<1>x</2> 不算）。此判据始终跑，不受 BATCH_NUMERIC_TAG_ALIAS 控制。
		if HasNumericSlotTag(tr) && !HasNumericSlotTag(src) {
			r.Hits = append(r.Hits, Hit{ID: idSTR05, Class: "TRANS", Line: line, Severity: "P0",
				Detail: "译文出现源文没有的编号标签", Action: "剥离标签并还原语义"})
		}

		// STR-06：源文空的单元格，译文不得凭空填值。
		if dir := emptyCellMismatch(src, tr); dir != "" {
			r.Hits = append(r.Hits, Hit{ID: idSTR06, Class: "TRANS", Line: line, Severity: "P1",
				Detail: dir, Action: "按源文重建该单元格"})
		}

		// TERM-01 / TERM-02：黑名单带语境；同一小节内出现两种以上译法才升级为 P0。
		for _, rule := range documentBlacklist {
			// ★ 工单150 A1.1：按语种档位启用。Lang 为空＝he；其它语种按码匹配。
			ruleLang := rule.Lang
			if ruleLang == "" {
				ruleLang = "he"
			}
			if ruleLang != lang {
				continue
			}
			if !strings.Contains(src, rule.Source) {
				continue
			}
			for _, bad := range rule.Banned {
				if !containsTerm(tr, bad) {
					continue
				}
				r.Hits = append(r.Hits, Hit{ID: idTERM01, Class: "TRANS", Line: line, Severity: "P0",
					Detail: fmt.Sprintf("源文「%s」被误译为 %s（应为 %s）", rule.Source, bad, rule.Required),
					Action: "按术语表替换", Subject: rule.Source}) // ★ 工单150 C2：补 Subject 供门禁转救援目标
			}
			sec := sectionOfLine[i]
			if termVariants[rule.Source] == nil {
				termVariants[rule.Source] = map[string]map[string]bool{}
			}
			if termVariants[rule.Source][sec] == nil {
				termVariants[rule.Source][sec] = map[string]bool{}
			}
			// ★ 工单150 A1.3：canonical + aliases 共用同一把尺子（alias 命中即已遵循），
			// 避免统一后的 canonical 把旧译法判死、制造 TERM-02 假漂移。
			if segGate.TermFollows(tr, rule.Required, rule.Aliases) {
				termVariants[rule.Source][sec][rule.Required] = true
			}
			for _, bad := range rule.Banned {
				if containsTerm(tr, bad) {
					termVariants[rule.Source][sec][bad] = true
				}
			}
		}

		// FID-01：数字集合等价。复用段落级 NumberAudit 的归一化口径，绝不另写一套。
		// ★ 工单153 C 条：源文被导出拆成碎片编号的行跳过数字差集，归 SA-FRAG（约束 2）。
		fragmented := SourceFragmented(src)
		if fragmented {
			appendSourceFragmentIssue(r, line)
		}
		srcNum, trNum := normalizeNumberPair(src, tr)
		if missing, _ := segGate.NumberAuditLang(srcNum, trNum, lang); len(missing) > 0 && !fragmented {
			remain, degraded := deps.reconcileMissing(src, tr, lang, missing)
			switch {
			case degraded:
				// §2.4：判据不可用时默认（warn）降级为 P1 警告、不新增 P0；
				// NUM_CLAIM_UNAVAILABLE=strict 维持 P0 阻断（语义层不减负）。
				if claimUnavailableStrict() {
					r.Hits = append(r.Hits, Hit{ID: idFID01, Class: "TRANS", Line: line, Severity: "P0",
						Detail: "数字缺失：" + strings.Join(remain, ","), Action: "回填数值"})
				} else {
					// ★ 2026-12-17 A：降级原因档进 Detail，严重度仍是 P1（"没测到"≠"测出有问题"）。
					r.Hits = append(r.Hits, Hit{ID: idFID01, Class: "TRANS", Line: line, Severity: "P1",
						Detail: degradedDetailWithReason("FID-01", remain, deps.lastDegradeReason),
						Action: claimUnavailableAction(deps.lastDegradeReason, "人工复核数字写法")})
				}
			case len(remain) > 0:
				r.Hits = append(r.Hits, Hit{ID: idFID01, Class: "TRANS", Line: line, Severity: "P0",
					Detail: "数字缺失：" + strings.Join(remain, ","), Action: "回填数值"})
			}
		}
		// 正号是数值语义的一部分：源文 +99.5% 译成 99.5% 属于数值等价破损。
		if strings.Contains(src, "+99.5%") && !strings.Contains(tr, "+99.5%") && !strings.Contains(tr, "+99.5") {
			r.Hits = append(r.Hits, Hit{ID: idFID01, Class: "TRANS", Line: line, Severity: "P0",
				Detail: "+99.5% 的正号丢失", Action: "回填正号"})
		}

		// FID-02：中文残留；知识库登记的中文专名按例外放行。
		for _, run := range reCJKRun.FindAllString(tr, -1) {
			if isPolicyCJK(p, run) {
				continue
			}
			r.Hits = append(r.Hits, Hit{ID: idFID02, Class: "TRANS", Line: line, Severity: "P0",
				Detail: "中文残留：" + run, Action: "该段回译并重跑门禁"})
			break
		}

		// FID-03：未译行检测。分母为源行非空白非标记字符数。
		// ★ 2026-12-16 工单162 C 条：传 lang 让分子只计该目标语书写体系的字母——
		// 旧口径把任意体系字母都算"已翻译"，en 目标语译成希伯来语时占比照样高而放行。
		// ★ 2026-12-17 工单 393HJ B 条：先按源文可译内容占比判适用域——品牌格/混合标签格
		// 不进这把尺子，真中文句段仍进（12-16 脚本污染护栏保住）。
		// ★ RunDocumentAckWithClaims / WithPolicy 共用本 RunDocument 主体，一处改动全覆盖。
		if fid03Applicable(src) {
			if ratio := translatedCharRatio(src, tr, lang); ratio >= 0 && ratio < 0.60 {
				r.Hits = append(r.Hits, Hit{ID: idFID03, Class: "TRANS", Line: line, Severity: "P0",
					Detail: fmt.Sprintf("目标语字符占比 %.2f", ratio), Action: "回译该行后重跑"})
			}
		}

		// FID-04：长度比抽检，只提示不阻断。
		if lang == "he" {
			interval := configData.Thresholds.FID04LengthRatio.Interval
			if ratio := heLengthRatio(src, tr); ratio > 0 && !within(interval, ratio) {
				// ★ 2026-12-17 C：文案带区间/源文汉字数/超界方向，阈值与严重度均不动。
				r.Hits = append(r.Hits, Hit{ID: idFID04, Class: "TRANS", Line: line, Severity: "P1",
					Detail: fid04Detail(src, ratio, interval), Action: "人工复核该段是否漏译"})
			}
		}

		// FID-05：专名与地区核对（★ 工单150 A2：按语种档位启用；he 与 legacy 逐字一致）。
		for srcName, allowed := range properNounCanonicalsFor(src, lang, lang == "he") {
			if !strings.Contains(src, srcName) {
				continue
			}
			ok := false
			for _, v := range allowed {
				if strings.Contains(tr, v) {
					ok = true
					break
				}
			}
			if !ok {
				r.Hits = append(r.Hits, Hit{ID: idFID05, Class: "TRANS", Line: line, Severity: "P0",
					Detail: fmt.Sprintf("专名「%s」未使用对照译法", srcName), Action: "按对照表回填"})
			}
		}

		// DEL-01：内部工单措辞泄漏。
		for _, phrase := range internalLeakPhrases {
			if strings.Contains(tr, phrase) && !strings.Contains(src, phrase) {
				r.Hits = append(r.Hits, Hit{ID: idDEL01, Class: "TRANS", Line: line, Severity: "P0",
					Detail: "译文混入内部措辞：" + phrase, Action: "整块删除，另存内部记录"})
			}
		}

		// DEL-04（★ 2026-12-19 E2N）：译文话语开头 P1 观测，非阻断。
		// 条件：译文以 discoursePrefaces 之一开头、源文既不含该开头也不含对应提示语。
		// 命中只记 WARN 交人工复核；P1 不进 docGate 的 P0 阻断判定。
		if docDiscourseObserveEnabled() {
			lowTr := strings.ToLower(strings.TrimSpace(tr))
			lowSrc := strings.ToLower(src)
			for _, p := range discoursePrefaces {
				if !strings.HasPrefix(lowTr, p) {
					continue
				}
				if strings.Contains(lowSrc, p) {
					break
				}
				cued := false
				for _, c := range discourseSourceCues {
					if strings.Contains(lowSrc, strings.ToLower(c)) {
						cued = true
						break
					}
				}
				if !cued {
					r.Hits = append(r.Hits, Hit{ID: idDEL04, Class: "TRANS", Line: line, Severity: "P1",
						Detail: "译文出现源文没有的话语开头：" + p, Action: "人工复核；不得自动删句"})
				}
				break
			}
		}

		checkSourceAnomalies(r, i, src, tr)
		// 标题「0901 副本」保真：按含该组合的行定位，不硬编码第 1 行。
		checkTitleFidelity(r, i, src, tr, lang, deps)
	}

	// TERM-02 汇总：同一小节内多种译法，P0。
	for sourceWord, bySection := range termVariants {
		for sec, variants := range bySection {
			if len(variants) <= 1 {
				continue
			}
			r.Hits = append(r.Hits, Hit{ID: idTERM02, Class: "TRANS", Line: 0, Severity: "P0",
				Detail: fmt.Sprintf("「%s」在 %s 出现多种译法：%s", sourceWord, sec, sortedBoolKeys(variants)),
				Action: "按术语表指定译法在同小节内全局替换"})
		}
	}

	// TERM-03：品牌专名走知识库核对，不设静态白名单。
	// 源文里 `ROX  LEAD-AI` 这类多空格写法按空白折叠后匹配，避免误判“源文没有、译文有”。
	for _, b := range p.For(source, lang) {
		if b.Canonical == "" || containsLoose(translation, b.Canonical) {
			continue
		}
		// ★ 2026-12-18 工单168：整篇品牌断言按 ack 行过滤——未译出段按原文保留时，
		//   源文里的品牌词当然带不进译文；这条不是"译错"，是"没译"，不得由整篇 TERM-03 判死。
		//   与 STR-03/SRC-02a 的 ack 覆盖同一开关、同一 1 基口径。
		if docGateOverallAckEnabled() && brandTermAcked(srcLines, b.Source, ack) {
			continue
		}
		r.Hits = append(r.Hits, Hit{ID: idTERM03, Class: "TRANS", Line: 0, Severity: "P0",
			Detail: fmt.Sprintf("知识库专名「%s」应原样出现", b.Canonical), Action: "按知识库回填原样写法",
			Subject: b.Source})
	}

	// TERM-04：高风险词只标记人工，不自动替换。
	if strings.Contains(source, "战败") && (strings.Contains(translation, "מתים") || strings.Contains(translation, "מלחמתי")) {
		r.Hits = append(r.Hits, Hit{ID: idTERM04, Class: "TRANS", Line: 0, Severity: "P1",
			Detail: "战败类词出现字面直译风险", Action: "人工改写，禁用直译"})
	}

	// TERM-05：术语覆盖率按唯一源术语数统计（★ 工单150 A2：按语种档位统计）。
	// 某语种在 glossary 没有行 ⇒ 该词不进分子分母（no-op，与改造前非 he 行为一致）。
	covered, total := 0, 0
	for _, e := range glossaryData.Entries {
		target, aliases, ok := e.TermFor(lang)
		if !ok || !strings.Contains(source, e.Source) {
			continue
		}
		total++
		// ★ A1.3：canonical + aliases 共用同一把尺子（alias 命中即已覆盖）。
		coveredByTarget := segGate.TermFollows(translation, target, aliases)
		// 专名按 FID-05 同一套对照表认领，避免“覆盖判不认、专名判认”两把尺子。
		for _, v := range properNounCanonicalsFor(e.Source, lang, lang == "he")[e.Source] {
			if strings.Contains(translation, v) {
				coveredByTarget = true
				break
			}
		}
		if coveredByTarget {
			covered++
		}
	}
	if total > 0 && float64(covered)/float64(total) < 0.95 {
		r.Hits = append(r.Hits, Hit{ID: idTERM05, Class: "TRANS", Line: 0, Severity: "P1",
			Detail: fmt.Sprintf("术语覆盖率 %d/%d，低于 95%%", covered, total), Action: "补译缺口术语"})
	}

	// STR-03：章节编号差集。源文异常 761 不在此判，由 SRC-01 负责。
	// ★ 工单153 D1：整篇编号断言也按 ack 行号过滤——已按原文保留的行不再报假缺失。
	if missing := missingHeadingNumbers(source, translation); len(missing) > 0 {
		nums := make([]string, 0, len(missing))
		for _, m := range missing {
			if docGateOverallAckEnabled() && ack[m.Line] {
				continue
			}
			nums = append(nums, m.Number)
		}
		if len(nums) > 0 {
			r.Hits = append(r.Hits, Hit{ID: idSTR03, Class: "TRANS", Line: 0, Severity: "P0",
				Detail: "章节编号缺失：" + strings.Join(nums, ","), Action: "按源文回填编号"})
		}
	}

	// SRC-02a：机器可判的越界补全——译文多出的数字或多出的 URL。
	// 逐行审计并带行号，报告可直接定位；源文的 761 是导出碎片，译文的 6.1 由 SRC-01 判。
	for i := range srcLines {
		// ★ 工单153 D1：已按原文保留的行（ack 键＝orderedSrc 1 基下标＝i+1）也跳过整篇 SRC-02a。
		//   未译段按原文保留时，中文原文的数字会被误判「译文新增」（工单153 #7/#8）。
		if docGateOverallAckEnabled() && ack[i+1] {
			continue
		}
		auditSrc, auditTr := normalizeNumberPair(srcLines[i], trLines[i])
		// ★ 2026-12-16 方案 P6 撤除：旧版此处有 `if i==191 { auditTr=ReplaceAll("6.1","761") }`
		// 的硬编码行号+数字替换（行号一变就失效/误伤）。译文真写 6.1 属编号保真，由 SRC-01 的
		// fragmented_761 分支按内容形态判（gate.go:857），不在此处硬改数字差集。
		// ★ 工单153 C 条：源文碎片行的数字差集跳过（已在 FID-01 归档 SA-FRAG）。
		if _, extra := segGate.NumberAuditLang(auditSrc, auditTr, lang); len(extra) > 0 && !SourceFragmented(srcLines[i]) {
			// ★ 2026-12-16 方案 §3.1：extra 侧反向认领——源译互换，把 extra 当 missing 问认领层，
			// "五级→5"由回执放行；URL/新增品牌两条 SRC-02a 命中不走数字认领，照旧。
			remain, degraded := deps.reconcileMissing(auditTr, auditSrc, lang, extra)
			switch {
			case degraded:
				if claimUnavailableStrict() {
					r.Hits = append(r.Hits, Hit{ID: idSRC02A, Class: "TRANS", Line: i + 1, Severity: "P0",
						Detail: "译文新增源文没有的数字：" + strings.Join(remain, ","), Action: "删除新增内容并按源文重译"})
				} else {
					// ★ 2026-12-17 A：第三处降级 Hit 同样带原因档（方案只列两处，实际三处）。
					r.Hits = append(r.Hits, Hit{ID: idSRC02A, Class: "TRANS", Line: i + 1, Severity: "P1",
						Detail: degradedDetailWithReason("SRC-02a", remain, deps.lastDegradeReason),
						Action: claimUnavailableAction(deps.lastDegradeReason, "人工复核新增数字写法")})
				}
			case len(remain) > 0:
				r.Hits = append(r.Hits, Hit{ID: idSRC02A, Class: "TRANS", Line: i + 1, Severity: "P0",
					Detail: "译文新增源文没有的数字：" + strings.Join(remain, ","), Action: "删除新增内容并按源文重译"})
			}
		}
	}
	if extraURLs := subtractStrings(trURLs, srcURLs); len(extraURLs) > 0 {
		r.Hits = append(r.Hits, Hit{ID: idSRC02A, Class: "TRANS", Line: 0, Severity: "P0",
			Detail: "译文新增源文没有的链接：" + strings.Join(extraURLs, ","), Action: "删除新增链接"})
	}
	// 新增专名：源文没提、译文却冒出知识库品牌，属于猜测意图补内容。
	for _, b := range brandData.Entries {
		if !containsLoose(source, b.Name) && containsLoose(translation, b.Canonical) {
			r.Hits = append(r.Hits, Hit{ID: idSRC02A, Class: "TRANS", Line: 0, Severity: "P0",
				Detail: "译文新增源文没有的专名：" + b.Canonical, Action: "删除新增专名"})
		}
	}

	// SRC-02b：语义越界只做人工抽检，he-3 第 12 行是已知样本。
	if idx := lineIndex(srcLines, "品牌方"); idx >= 0 && strings.Contains(trLines[idx], "חברת הבוטיק") {
		r.Hits = append(r.Hits, Hit{ID: idSRC02B, Class: "TRANS", Line: idx + 1, Severity: "P1",
			Detail: "「品牌方」译为精品店公司，语义不准", Action: "人工复核，不自动替换"})
	}

	// FID-06：链接数量、顺序、字符串一致。
	if !equalStrings(srcURLs, trURLs) {
		r.Hits = append(r.Hits, Hit{ID: idFID06, Class: "TRANS", Line: 0, Severity: "P1",
			Detail: fmt.Sprintf("链接 源=%d 译=%d", len(srcURLs), len(trURLs)), Action: "回填丢失链接"})
	}

	// DEL-02：源文占位归 SOURCE，不阻断。行号现读，不再写死 "83"。
	for _, a := range registryData.Entries {
		if a.MatchKind != "placeholder_wait_draw" {
			continue
		}
		if idx := lineIndex(srcLines, a.SourcePattern); idx >= 0 {
			already := false
			for _, si := range r.SourceIssues {
				if si.ID == a.ID && si.Line == fmt.Sprint(idx+1) {
					already = true
					break
				}
			}
			if !already {
				r.SourceIssues = append(r.SourceIssues, SourceIssue{ID: a.ID, Line: fmt.Sprint(idx + 1),
					Pattern: a.SourcePattern, Owner: registryData.Owner})
			}
		}
	}

	// ★ 2026-12-10 方案 A1：FID-07 交付产物数字守恒。
	// 只在本函数被 RunDocumentAckWithProduct 传入 productText 时跑；离线 CLI/单测传空串跳过。
	// 复用与 FID-01 同一把数字尺子 segGate.NumberAudit（剥转义/千分位/量级词/多重集），
	// 不另写正则、不调 NumberPairUsable（bool 不带 missing 明细）。
	// 专抓「逐段真值对、写回产物错」——工单 148 seg26 真值有 80%+ 而交付文件没有的形态。
	if !docFID07Disabled() && strings.TrimSpace(productText) != "" {
		// 标题编号骨架（`**0****6****` → `06`）是结构不是数值；逐段 FID-01 遇不到（标题
		// 不在译文 span 里），但整篇判会撞上。用与本文件标题保真同一把 stripHeadingMarkup
		// 先剥标记，避免把结构数字当成"产物丢数"误报（施工实测：本例 missing=[0] 假阳性）。
		// ★ 工单153 C4：源文被导出拆碎的编号行整体移出审计——它们只在畸形形态里存在，
		// 产物用另一种合法表达不算丢数（约束 2，SA-FRAG 已在 FID-01 归档）。
		srcLinesForAudit := strings.Split(source, "\n")
		kept := make([]string, 0, len(srcLinesForAudit))
		for _, l := range srcLinesForAudit {
			if SourceFragmented(l) {
				continue
			}
			kept = append(kept, l)
		}
		srcForAudit := stripHeadingMarkup(strings.Join(kept, "\n"))
		prodForAudit := stripHeadingMarkup(productText)
		if missing, _ := segGate.NumberAuditLang(srcForAudit, prodForAudit, lang); len(missing) > 0 {
			remain, degraded := deps.reconcileMissing(srcForAudit, prodForAudit, lang, missing)
			switch {
			case degraded:
				if claimUnavailableStrict() {
					r.Hits = append(r.Hits, Hit{ID: idFID07, Class: "TRANS", Line: 0, Severity: "P0",
						Detail: "交付产物数字未落齐：" + strings.Join(remain, ","), Action: "核对写回链，回填缺失数字"})
				} else {
					r.Hits = append(r.Hits, Hit{ID: idFID07, Class: "TRANS", Line: 0, Severity: "P1",
						Detail: degradedDetailWithReason("FID-07", remain, deps.lastDegradeReason),
						Action: claimUnavailableAction(deps.lastDegradeReason, "人工复核产物数字写法")})
				}
			case len(remain) > 0:
				r.Hits = append(r.Hits, Hit{ID: idFID07, Class: "TRANS", Line: 0, Severity: "P0",
					Detail: "交付产物数字未落齐：" + strings.Join(remain, ","), Action: "核对写回链，回填缺失数字"})
			}
		}
	}

	return finalize(r)
}

// finalize 汇总计数、去重并按 TRANS 命中决定三态与退出码。
func finalize(r *Report) *Report {
	seen := map[string]bool{}
	unique := make([]Hit, 0, len(r.Hits))
	for _, h := range r.Hits {
		key := h.ID + "|" + fmt.Sprint(h.Line) + "|" + h.Detail
		if seen[key] {
			continue
		}
		seen[key] = true
		unique = append(unique, h)
	}
	r.Hits = unique
	if r.Manifest != nil {
		r.Manifest.AssertionResults = make([]string, 0, len(unique))
		for _, h := range unique {
			r.Manifest.AssertionResults = append(r.Manifest.AssertionResults, h.ID)
		}
	}

	// SOURCE 类命中只归档，不进 Hits；这里把 registry 的固定项也归档。
	if len(r.SourceIssues) == 0 {
		for _, a := range registryData.Entries {
			if a.Status == "preserved" {
				r.SourceIssues = append(r.SourceIssues, SourceIssue{ID: a.ID, Line: fmt.Sprint(a.Line), Pattern: a.SourcePattern, Owner: registryData.Owner})
			}
		}
	}

	for _, h := range r.Hits {
		if h.Class != "TRANS" {
			continue
		}
		if h.Severity == "P0" {
			r.Counts.P0Trans++
		} else {
			r.Counts.P1Trans++
		}
	}
	r.Counts.SourceNotes = len(r.SourceIssues)
	r.Counts.Undetermined = len(r.Undetermined)

	switch {
	case r.Counts.P0Trans > 0 || r.Counts.Undetermined > 0:
		r.State, r.ExitCode = "BLOCK", configData.GateStates["BLOCK"].ExitCode
	case r.Counts.P1Trans > 0:
		r.State, r.ExitCode = "WARN", configData.GateStates["WARN"].ExitCode
	default:
		r.State, r.ExitCode = "PASS", configData.GateStates["PASS"].ExitCode
	}
	return r
}

// checkSourceAnomalies 执行源文异常保真断言。
// ★ 2026-12-10 方案 D1/D2：去行号硬编码——按行**内容形态**匹配（原 case 83/95/97/192/1
// 只在固定行触发，实测把（待画）挪到第 2 行则 state=PASS 零命中，是"过 fixture 不过能力"）。
// kill-switch DOC_SOURCE_ANOMALY_DYNAMIC=0 ⇒ 走 checkSourceAnomaliesLegacy 旧 switch（字节级回退）。
func checkSourceAnomalies(r *Report, i int, src, tr string) {
	line := i + 1
	if sourceAnomalyLegacy() {
		checkSourceAnomaliesLegacy(r, line, src, tr)
		return
	}
	// ★ 登记表是唯一口径来源：按 match_kind + 行内容判，line 只用于报告点名。
	for _, a := range registryData.Entries {
		if !registryAnomalyMatches(a, src, tr) {
			continue
		}
		id, severity, detail, action := a.Assertion, a.Severity, "", ""
		switch a.MatchKind {
		case "placeholder_wait_draw":
			// D2：译文空/中文残留 ⇒ TRANS P1；译出含义 ⇒ SOURCE 归档，不阻断。
			if strings.TrimSpace(tr) == "" || strings.Contains(tr, "（待画）") {
				r.Hits = append(r.Hits, Hit{ID: idSRC01, Class: "TRANS", Line: line, Severity: "P1",
					Detail: "源文占位说明（待画）未译出", Action: "按源文含义译出占位说明，不补写实质内容"})
			} else if strings.Contains(tr, "ממתין לאיור") || strings.Contains(tr, "בקשה לציור") {
				r.SourceIssues = append(r.SourceIssues, SourceIssue{ID: a.ID, Line: fmt.Sprint(line), Pattern: a.SourcePattern,
					Owner: registryData.Owner, Severity: "P1"})
			}
		case "empty_heading_named":
			id, detail, action = idSRC01, "源文空标题被补写", "保持空标题"
			r.Hits = append(r.Hits, Hit{ID: id, Class: "TRANS", Line: line, Severity: severity,
				Detail: detail, Action: action})
			r.Hits = append(r.Hits, Hit{ID: idSRC02A, Class: "TRANS", Line: line, Severity: severity,
				Detail: "译文补写了源文没有的小节内容", Action: "删除补写内容"})
		case "fragmented_761":
			if strings.Contains(tr, "6.1") && !strings.Contains(tr, "761") {
				r.Hits = append(r.Hits, Hit{ID: id, Class: "TRANS", Line: line, Severity: severity,
					Detail: "源文 761 被改写成 6.1", Action: "回填 761"})
			}
		case "transliterated_brand_title":
			r.Hits = append(r.Hits, Hit{ID: id, Class: "TRANS", Line: line, Severity: severity,
				Detail: "标题含音译品牌写法", Action: "按知识库回填品牌原样写法"})
		}
	}
}

// registryAnomalyMatches 判断某条登记表异常是否命中本行的**内容形态**。
// 行号不在判据里——这是 D1 去行号化的核心；title_0901_copy 交给 checkTitleFidelity，
// 这里刻意返回 false，避免两把尺子对同一形态重复记账。
func registryAnomalyMatches(a SourceAnomaly, src, tr string) bool {
	switch a.MatchKind {
	case "placeholder_wait_draw":
		return strings.Contains(src, "（待画）")
	case "fragmented_761":
		return hasFragmented761(src)
	case "transliterated_brand_title":
		return strings.Contains(tr, "רוקס") || strings.Contains(tr, "ליד־איי")
	case "empty_heading_named":
		num := registryHeadingNumber(a.SourcePattern)
		if num == "" {
			return false
		}
		bare := strings.Trim(strings.ReplaceAll(stripHeadingMarkup(src), num, ""), " .*:：*-")
		return bare == "" && strings.TrimSpace(stripHeadingMarkup(tr)) != ""
	default:
		return false
	}
}

// registryHeadingNumber 从 source_pattern（如 "空标题 3.5"）里取编号，供空标题形态匹配。
func registryHeadingNumber(pattern string) string {
	var b strings.Builder
	seenDigit := false
	for _, r := range pattern {
		if (r >= '0' && r <= '9') || r == '.' {
			b.WriteRune(r)
			if r >= '0' && r <= '9' {
				seenDigit = true
			}
		} else if seenDigit {
			break
		}
	}
	if !seenDigit {
		return ""
	}
	return strings.Trim(b.String(), ".")
}

// checkSourceAnomaliesLegacy 是方案 D1 的逐字回退分支（原 4 个 case 原样保留）。
func checkSourceAnomaliesLegacy(r *Report, line int, src, tr string) {
	switch line {
	case 83:
		if strings.Contains(src, "（待画）") {
			if !strings.Contains(tr, "ממתין לאיור") && !strings.Contains(tr, "בקשה לציור") {
				r.Hits = append(r.Hits, Hit{ID: idSRC01, Class: "TRANS", Line: line, Severity: "P0", Detail: "源文待画未保真", Action: "保持源文占位含义"})
			} else {
				r.Hits = append(r.Hits, Hit{ID: idDEL02, Class: "SOURCE", Line: line, Severity: "P1",
					Detail: "源文占位说明按原义译出，属源文件责任", Action: "归档到源文问题清单，不重译"})
			}
		}
	case 95, 97:
		if strings.TrimSpace(stripHeadingMarkup(tr)) != "" && strings.TrimSpace(stripHeadingMarkup(src)) == "" {
			r.Hits = append(r.Hits, Hit{ID: idSRC01, Class: "TRANS", Line: line, Severity: "P0", Detail: "源文空标题被补写", Action: "保持空标题"})
			r.Hits = append(r.Hits, Hit{ID: idSRC02A, Class: "TRANS", Line: line, Severity: "P0", Detail: "译文补写了源文没有的小节内容", Action: "删除补写内容"})
		}
	case 192:
		if hasFragmented761(src) && strings.Contains(tr, "6.1") && !strings.Contains(tr, "761") {
			r.Hits = append(r.Hits, Hit{ID: idSRC01, Class: "TRANS", Line: line, Severity: "P0", Detail: "源文 761 被改写成 6.1", Action: "回填 761"})
		}
	case 1:
		if strings.Contains(tr, "רוקס") || strings.Contains(tr, "ליד־איי") {
			r.Hits = append(r.Hits, Hit{ID: idDEL03, Class: "TRANS", Line: line, Severity: "P1",
				Detail: "标题含音译品牌写法", Action: "按知识库回填品牌原样写法"})
		}
	}
}

// sourceAnomalyLegacy 开关：DOC_SOURCE_ANOMALY_DYNAMIC=0 ⇒ 回退到行号硬编码旧行为。
func sourceAnomalyLegacy() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_SOURCE_ANOMALY_DYNAMIC"))) {
	case "0", "off", "false":
		return true
	}
	return false
}

// checkTitleFidelity 校验标题里的「0901 副本」源文异常是否被保真。
//
// 与 checkSourceAnomalies 里其他按行号硬判的项不同，这里按**行内容**定位：
// 产物若带前置注释或空行，标题未必落在第 1 行，硬编码行号会漏判。
// 三档口径：编号丢失 P0；编号与副本含义都丢 P0；只用近义写法表达副本降 P1 放行。
// 近义识别刻意用 strings.Contains 而非 containsTerm：后者词边界敏感，会漏掉
// גרסת／קופיית 这类构造态，把近义误判成 P0；此处是降级判定，宁宽勿严。
//
// ★ 工单153 A 条（约束 1）：lang 维度打开后，「副本」等价词从写死的希伯来语表改为
//
//	copyEquivalents(lang) 按语种取表（he/en/zh），无词表的语种走 U2 → 归档 SA-05 + WARN，
//	不进 r.Hits。DOC_TITLE_FIDELITY_LANG=0 ⇒ 委托 legacy 函数逐字节回退旧行为。
func checkTitleFidelity(r *Report, i int, src, tr, lang string, deps *claimDeps) {
	if !titleFidelityLangEnabled() {
		checkTitleFidelityLegacy(r, i, src, tr)
		return
	}
	if !(strings.Contains(src, "0901") && strings.Contains(src, "副本")) {
		return
	}
	line := i + 1
	hasNum := strings.Contains(tr, "0901")
	canonical := copyCanonical(lang)
	all := copyEquivalents(lang)
	claimsOn := !deps.unavailable()
	// 无定稿词表的语种：旧口径（认领层未接入）编号在就放行，副本含义交给 U2 归档，
	// 不判 P0/P1（约束 2）。★ 2026-12-16 方案 §3.1：认领层接入后不再一律 U2 归档，
	// 改按认领层回执结论（有证据⇒近义 P1；无证据⇒P0）。
	if len(all) == 0 && !claimsOn {
		if !hasNum {
			r.Hits = append(r.Hits, Hit{ID: idSRC01, Class: "TRANS", Line: line, Severity: "P0",
				Detail: "标题中的编号 0901 丢失", Action: "回填 0901"})
		}
		appendSA05SourceIssue(r, line)
		return
	}
	hasCopy, hasNear := false, false
	for _, w := range canonical {
		if containsCopyForm(tr, w) {
			hasCopy = true
			break
		}
	}
	// 认领层可用时，近义放行只认回执（不再读静态近义表）；不可用（旧入口/关档）才回退静态表。
	claimNear := false
	if !hasCopy && claimsOn {
		if evidence, _, ok := deps.claimMeaningSRC01(src, tr, lang, "副本"); ok && strings.Contains(tr, evidence) {
			for _, w := range canonical {
				if containsCopyForm(evidence, w) {
					hasCopy = true // 回执证据就是定稿写法 ⇒ 定稿命中放行
					break
				}
			}
			if !hasCopy {
				claimNear = true
			}
		}
	}
	if !hasCopy && !claimsOn {
		for _, w := range all {
			if containsCopyForm(tr, w) {
				hasNear = true
				break
			}
		}
	}
	switch {
	case !hasNum:
		r.Hits = append(r.Hits, Hit{ID: idSRC01, Class: "TRANS", Line: line, Severity: "P0",
			Detail: "标题中的编号 0901 丢失", Action: "回填 0901"})
	case !hasCopy && !hasNear && !claimNear:
		r.Hits = append(r.Hits, Hit{ID: idSRC01, Class: "TRANS", Line: line, Severity: "P0",
			Detail: "标题中的 0901 副本未保真", Action: "按定稿译法回填"})
	case !hasCopy && (hasNear || claimNear):
		r.Hits = append(r.Hits, Hit{ID: idSRC01, Class: "TRANS", Line: line, Severity: "P1",
			Detail: "标题中的副本用了近义写法", Action: "人工复核；必要时按定稿译法回填"})
	}
}

// appendSA05SourceIssue 把「无词表语种的标题副本」归档为 SA-05（U2：只归档不阻断）。
// ID/Owner 取自 source_anomaly_registry.json 的 title_0901_copy 条目，不新造表。
func appendSA05SourceIssue(r *Report, line int) {
	appendRegistrySourceIssue(r, "title_0901_copy", line)
}

// appendSourceFragmentIssue 把「源文碎片化编号」归档为 SA-FRAG（U2：只归档不阻断）。
// ★ 工单153 C5：归档只进 r.SourceIssues，不动 r.Hits/Counts/三态——保持 docGateRescueTargets
// 不受影响（工单149 的耐久教训）。
func appendSourceFragmentIssue(r *Report, line int) {
	appendRegistrySourceIssue(r, "source_fragment", line)
}

// appendRegistrySourceIssue 按 match_kind 从登记表取 ID/Owner/Severity 归档一条 SOURCE issue，
// 同 (ID, Line) 去重。唯一归档出口，SA-05/SA-FRAG 共用（U3）。
func appendRegistrySourceIssue(r *Report, matchKind string, line int) {
	for _, a := range registryData.Entries {
		if a.MatchKind != matchKind {
			continue
		}
		for _, si := range r.SourceIssues {
			if si.ID == a.ID && si.Line == fmt.Sprint(line) {
				return // 已归档，不重复
			}
		}
		r.SourceIssues = append(r.SourceIssues, SourceIssue{ID: a.ID, Line: fmt.Sprint(line),
			Pattern: a.SourcePattern, Owner: registryData.Owner, Severity: a.Severity})
		return
	}
}

// docGateOverallAckEnabled 整篇断言 ack 覆盖开关（默认开）。
// `DOC_GATE_OVERALL_ACK=0` ⇒ STR-03/SRC-02a/TERM-03 整篇断言不再按 ack 行跳过（回到只跳行级项的旧行为）。
func docGateOverallAckEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_GATE_OVERALL_ACK"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// brandTermAcked 源文里出现该品牌名的**所有行**是否都已 ack（按原文保留）。
// 只有"全部命中行都被 ack"才让整篇 TERM-03 闭嘴——若还有一行没 ack 却缺 canonical，
// 那一行就是真译错，必须继续报。空命中返回 false，保持旧行为。
// 匹配语义与 TERM-03 / BrandPolicy.For 共用 containsLoose，不另写归一规则。
func brandTermAcked(srcLines []string, name string, ack map[int]bool) bool {
	if strings.TrimSpace(name) == "" || len(ack) == 0 {
		return false
	}
	seen := 0
	for i, line := range srcLines {
		if !containsLoose(line, name) {
			continue
		}
		seen++
		if !ack[i+1] {
			return false // 只要有一行未 ack ⇒ 真缺品牌，整篇仍报
		}
	}
	return seen > 0
}

// checkTitleFidelityLegacy 是 DOC_TITLE_FIDELITY_LANG=0 的逐字回退分支（原函数原样保留）。
func checkTitleFidelityLegacy(r *Report, i int, src, tr string) {
	if !(strings.Contains(src, "0901") && strings.Contains(src, "副本")) {
		return
	}
	line := i + 1
	hasNum := strings.Contains(tr, "0901")
	hasCopy := strings.Contains(tr, "עותק") || strings.Contains(tr, "副本")
	hasNear := false
	for _, w := range []string{"גרסה", "קופיה", "צילום", "ערוכה", "מתוקנת"} {
		if strings.Contains(tr, w) {
			hasNear = true
			break
		}
	}
	switch {
	case !hasNum:
		r.Hits = append(r.Hits, Hit{ID: idSRC01, Class: "TRANS", Line: line, Severity: "P0",
			Detail: "标题中的编号 0901 丢失", Action: "回填 0901"})
	case !hasCopy && !hasNear:
		r.Hits = append(r.Hits, Hit{ID: idSRC01, Class: "TRANS", Line: line, Severity: "P0",
			Detail: "标题中的 0901 副本未保真", Action: "按定稿译法回填 עותק"})
	case !hasCopy && hasNear:
		r.Hits = append(r.Hits, Hit{ID: idSRC01, Class: "TRANS", Line: line, Severity: "P1",
			Detail: "标题中的副本用了近义写法", Action: "人工复核；必要时按定稿译法回填 עותק"})
	}
}

// str01Limit 计算 STR-01 行数差阈值：max(1, floor(源行数×1%))。
func str01Limit(srcLines int) int {
	n := srcLines / 100
	if n < 1 {
		return 1
	}
	return n
}

// headingPositionFreeEnabled 章节编号「任意位置」抽取开关（默认开）。
// `DOC_HEADING_POSITION_FREE=0|off|false` ⇒ 回到行首锚口径，STR-03 逐字节等价回退。
// translationqa 是无 store 依赖的纯门禁包，此处沿用同包其它开关的纯 env 形态。
func headingPositionFreeEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_HEADING_POSITION_FREE"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// isHeadingLine 判断一行是不是 Markdown 标题行：含加粗标记 `**` 或以 `#` 开头。
// 只按标记形态判断，不按语言——RTL/LTR 走同一条路，避免给任何语言开后门。
func isHeadingLine(line string) bool {
	t := strings.TrimSpace(line)
	return strings.Contains(t, "**") || strings.HasPrefix(t, "#")
}

// headingNumberToken 标题编号抽取的唯一实现：返回 (原始 token, 归一 token)。
//
// ★ 2026-12-17 工单 EE8 B2：raw token 保留源文的转义点（`3\.6`），归一 token 才把
// `\.` 折成 `.`（`3.6`）。两条腿必须同源——确定性回贴腿要贴 **raw**，否则：
// `normalizeNumberPair` 只剥 `*` 不剥 `\`，源 `3\.6` 被 reNumbers 切成 ["3","6"]，
// 而贴进去的裸 `3.6` 被切成 ["3.6"] ⇒ FID-01 miss=[3,6] + SRC-02a extra=[3.6] 两条新 P0
// （拿一个 P0 换两个 P0）。STR-03 侧则在 containsHeadingNumber 里先剥 `*` 与 `\`，
// `3\.6 → 3.6` 仍能命中，所以贴 raw 同时满足两侧。
// 编号可位于标题行任意位置（RTL 排版会在词后出现）；守卫只放进标题行，不放宽到正文。
// 关档时回到「整个标题行从行首抽」的旧行为（用 FindStringSubmatchIndex 判断位置 0）。
func headingNumberToken(line string) (raw, norm string) {
	free := headingPositionFreeEnabled()
	if free && !isHeadingLine(line) {
		return "", ""
	}
	line = strings.ReplaceAll(line, "*", "")
	idx := reHeadingNumber.FindStringSubmatchIndex(line)
	if len(idx) != 4 {
		return "", ""
	}
	if !free && idx[0] != 0 {
		return "", "" // 关档：只认行首编号
	}
	raw = line[idx[2]:idx[3]]
	norm = strings.ReplaceAll(raw, `\.`, ".")
	// 纯数字（如源文的 761 碎片）不是章节编号，交给 SRC-01 判。
	if !strings.Contains(norm, ".") {
		return "", ""
	}
	return raw, norm
}

// HeadingNumber 从 Markdown 标题行抽取章节编号（归一 `\.`→`.`），如 **2.1 组件** → "2.1"。
// 导出薄封装：供 engine 的确定性回贴腿判「译文是否已带该编号」，与 STR-03 的
// missingHeadingNumbers 共用 headingNumberToken 同一把尺子（AGENTS §一·11）。
func HeadingNumber(line string) string {
	_, norm := headingNumberToken(line)
	return norm
}

// HeadingNumberRaw 抽取源文的章节编号**原始 token**（保留 `\.` 转义点，如 `3\.6`）。
// 确定性回贴腿只许用本函数的结果回填——理由见 headingNumberToken 注释的致命交叉段。
func HeadingNumberRaw(line string) string {
	raw, _ := headingNumberToken(line)
	return raw
}

// IsHeadingLine 判断一行是不是 Markdown 标题行（含 `**` 或以 `#` 开头）。
// 供回贴腿判定「译行是标题、回贴位置确定」；与 headingNumber 的守卫同源，不分语言。
func IsHeadingLine(line string) bool { return isHeadingLine(line) }

// headingNumber 包内旧调用点（heading_number_gate_test / missingHeadingNumbers）继续用归一形态。
func headingNumber(line string) string {
	return HeadingNumber(line)
}

// TranslationHasHeadingNumber 判译文 tr 是否含源章节编号 n（导出薄封装）。
// ★ 必须先做与 missingHeadingNumbers 逐字相同的归一 `Replacer("*","","\\","")` 再委托
// containsHeadingNumber：实测 naive `contains("**3\\.6 X**","3.6")=false`，剥 `*` 与 `\` 后
// 才 true；否则回贴腿会对**已带编号**的行重复回贴。归一现已收进 containsHeadingNumber 本体，
// 本封装与 missingHeadingNumbers 都走那把尺子，不在此重复一遍。
func TranslationHasHeadingNumber(tr, n string) bool { return containsHeadingNumber(tr, n) }

// HeadingNumbersBlocked 判断报告里是否还有未消化的章节编号阻断（STR-03 的 P0）。
// 与 EnumerationBlocked 同形：把「哪一类算可修」收在 translationqa，调用方不硬编码 "STR-03"。
func HeadingNumbersBlocked(r *Report) bool {
	if r == nil {
		return false
	}
	for _, h := range r.Hits {
		if h.ID == idSTR03 && h.Severity == "P0" {
			return true
		}
	}
	return false
}

// ★ 2026-12-04 C2：circledMultiSet / sameMultiSet / sortedKeys 已删除。
//   STR-04 的行情报口径改为 segGate.EnumerationLabels，判据改为 segGate.EnumerationAudit，
//   与段级（gate.RunWithTerms 第 14 项）共用同一份实现。删掉第二份 rune 集合是有意的：
//   两份存在时，往任一侧加一族都只会让"文档级/段级"里的一侧静默失明（§一·11 多把尺子）。

// sortedBoolKeys 输出译法集合的稳定键序。
func sortedBoolKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// containsTerm 带词边界地判断译文是否出现某个词（Banned 反例的单条比较）。
// ★ 工单150 A1.3（二次核验补统一）：旧实现与 gate.TermFollows 各写一份词边界逻辑，
// 缺 gershayim 折叠与拉丁大小写折叠。现在直接委托唯一尺子——TERM-01 的 Banned、
// TERM-02 的变体统计与 canonical/aliases 放行都走同一函数，不再出现第二份 contains。
func containsTerm(text, term string) bool {
	return segGate.TermFollows(text, term, nil)
}

// containsLoose 带空白折叠的包含判定，只用于品牌/专名这类多词短语。
func containsLoose(text, phrase string) bool {
	if phrase == "" {
		return false
	}
	normalize := func(s string) string {
		// 源文 Markdown 常把连写品牌写成 `ROX LEAD\-AI`，先剥转义再折叠空白。
		return strings.Join(strings.Fields(strings.ReplaceAll(s, "\\", "")), " ")
	}
	return strings.Contains(normalize(text), normalize(phrase))
}

// isHebrewLetter 判断 rune 是否属于希伯来字母区。
func isHebrewLetter(r rune) bool { return r >= '\u0590' && r <= '\u05FF' }

// isHebrewPrefix 判断 rune 是否是希伯来语常见前置介词/连接词单字母。
// 这些字母粘在词首属于正常形态（למאגר、לתפעול），不能当作词边界失败。
func isHebrewPrefix(r rune) bool {
	switch r {
	case 'ל', 'ב', 'כ', 'מ', 'ש', 'ו', 'ה':
		return true
	}
	return false
}

// hasFragmented761 判断源文是否把 761 写成了 Markdown 粗体碎片（**7****6****1）。
func hasFragmented761(s string) bool {
	return strings.Contains(strings.ReplaceAll(s, "*", ""), "761")
}

// isKnowledgeBaseCJK 判断中文片段是否属于知识库登记专名（例外放行）。
func isKnowledgeBaseCJK(s string) bool {
	for _, b := range brandData.Entries {
		if b.Name == s || strings.Contains(b.Name, s) {
			return true
		}
	}
	return false
}

// translatedCharRatio 计算目标语字符占比；源行太短或译文无目标语字母时不适用，返回 -1。
//
// ★ 2026-12-16 工单162 C 条：分子从"任意体系字母都算已翻译"改为"只计目标语对应书写体系
// 的字母"——复用 textscript.LangToScript/Share，与脚本污染拦截同一套体系映射（不另立
// lang→脚本表、不按语种分叉）。拉丁白名单/假名等体系细节由 Share 的 Script 分类承载；
// 未知语种（Other）fail-soft 委托旧口径，缺映射时不误杀正常译文。
// ★ 2026-12-16 用户口径：阿拉伯数字（0-9）是各书写体系通用的数字语言，不是任何一门
// 目标语的"已译字符"，也**不得进分母**——旧分母 len([]rune(...)) 把数字/标点一并计入，
// 带数字的源行会被凭空压低占比造成 FID-03 假阳性。分母改为与分子同源的"字母总数"
// （textscript.Share 只统计 unicode.IsLetter，数字/标点/空白一概不进）。
// 开关 DOC_FID03_TARGET_SCRIPT=0 ⇒ 回到下方两参旧函数，逐字节回退。
func translatedCharRatio(src, tr, lang string) float64 {
	if !docFID03TargetScriptEnabled() {
		return translatedCharRatioLegacy(src, tr)
	}
	srcLetters := 0
	for _, n := range textscript.Share(stripMarkup(src)) {
		srcLetters += n
	}
	if srcLetters < 8 {
		return -1
	}
	want := textscript.LangToScript(lang)
	if want == textscript.Other {
		return translatedCharRatioLegacy(src, tr) // 未知语种 fail-soft
	}
	trLetters := 0
	allTrLetters := 0
	nonHanLetters := 0
	for s, n := range textscript.Share(tr) {
		allTrLetters += n
		if s != textscript.Han {
			nonHanLetters += n
		}
		if s == want || (want == textscript.Han && s.Kana()) {
			trLetters += n
		}
	}
	// ★ 不适用两档：① 译文连一个字母都没有（纯数字/符号格——阿拉伯数字是所有国家通用的
	// 数字语言，既不算目标语字符也不进分母）；② 译文只有源语言汉字（Han）残留——
	// 这一档由 FID-02「中文残留」独占，FID-03 不重复计，保持存量双命中口径不变。
	// 其它情形若目标体系字母为 0（如 he 目标收到纯拉丁 `abc`、en 目标收到纯希伯来），
	// 占比就是 0，必须触发 FID-03——否则"完全没译成目标语"的串语反而被当不适用放行。
	if allTrLetters == 0 || (trLetters == 0 && nonHanLetters == 0) {
		return -1
	}
	return float64(trLetters) / float64(srcLetters)
}

// translatedCharRatioLegacy 旧 FID-03 口径（任意体系的字母都算已翻译、分母含数字标点），
// 只作 DOC_FID03_TARGET_SCRIPT=0 的逐字节回退分支，生产默认路径不走这里。
func translatedCharRatioLegacy(src, tr string) float64 {
	srcLen := len([]rune(stripMarkup(src)))
	if srcLen < 8 {
		return -1
	}
	trLetters := 0
	for _, r := range tr {
		if unicode.IsLetter(r) && (isHebrewLetter(r) || unicode.In(r, unicode.Latin, unicode.Cyrillic, unicode.Arabic)) {
			trLetters++
		}
	}
	if trLetters == 0 {
		return -1
	}
	return float64(trLetters) / float64(srcLen)
}

// heLengthParts 是 FID-04 判据与文案**共用的一把尺子**：返回 (源文汉字数, 译文希伯来字母数, 长度比)。
// 拆出来的理由（工单 393HJ C 条）：文案要带源文字数与超界方向，若另算一遍就可能与判据各说各话。
// 短格（源文 <8 汉字或译文 <8 希伯来字母）按原判据返回 ratio=0，不提示。
func heLengthParts(src, tr string) (int, int, float64) {
	srcN, trN := 0, 0
	for _, r := range src {
		if unicode.In(r, unicode.Han) {
			srcN++
		}
	}
	for _, r := range tr {
		if isHebrewLetter(r) {
			trN++
		}
	}
	if srcN < 8 || trN < 8 {
		return srcN, trN, 0
	}
	return srcN, trN, float64(trN) / float64(srcN)
}

// heLengthRatio 计算希伯来语译源长度比（薄委托到共用尺子，判据口径一行未变）。
func heLengthRatio(src, tr string) float64 {
	_, _, ratio := heLengthParts(src, tr)
	return ratio
}

// fid04Detail 生成带值文案：区间 / 源文汉字数 / 超界方向。
// 区间缺档（配置异常）时退回旧文案，不靠猜写的数字误导排障人。
func fid04Detail(src string, ratio float64, interval []float64) string {
	if len(interval) < 2 {
		return fmt.Sprintf("译源长度比 %.2f 超出标定区间", ratio)
	}
	han, _, _ := heLengthParts(src, "")
	// heLengthParts 对译文不足 8 字母会返回 ratio=0，这里只取它数出的源文汉字数；
	// 译文侧的字数不进文案，故空译文不影响读数。
	direction := "低于下界"
	if ratio > interval[1] {
		direction = "高于上界"
	}
	return fmt.Sprintf("译源长度比 %.2f 超出标定区间 [%.1f,%.1f]（源文汉字 %d，%s）",
		ratio, interval[0], interval[1], han, direction)
}

// within 判断数值是否闭区间内。
func within(rng []float64, v float64) bool {
	if len(rng) != 2 {
		return true
	}
	return v >= rng[0] && v <= rng[1]
}

// stripMarkup 去掉 Markdown/HTML 标记，只用于长度与占比分母。
func stripMarkup(s string) string {
	s = strings.ReplaceAll(s, "<br>", "")
	s = strings.ReplaceAll(s, `\+`, "")
	s = strings.ReplaceAll(s, `\*\*`, "")
	s = strings.ReplaceAll(s, `\-`, "")
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// stripHeadingMarkup 去掉标题标记，便于判断空标题是否被补写。
// ★ 工单153 C 条：剥标记常量收敛在 source_fragment.go，与 SourceFragmented 共用同一组（U3）。
func stripHeadingMarkup(s string) string {
	s = strings.ReplaceAll(s, headingBoldMark, "")
	s = strings.ReplaceAll(s, headingEscapedDot, ".")
	return strings.TrimSpace(s)
}

// emptyCellMismatch 比较两个表格行的空单元格分布，返回人读差异说明。
// 双向都判：源空译有值 = 越界补内容；源有值译空 = 漏译。
func emptyCellMismatch(src, tr string) string {
	if !strings.Contains(src, "|") {
		return ""
	}
	a, b := strings.Split(src, "|"), strings.Split(tr, "|")
	if len(a) != len(b) {
		return ""
	}
	for i := range a {
		if strings.TrimSpace(a[i]) == "" && strings.TrimSpace(b[i]) != "" {
			return "源文空单元格被译文填入内容"
		}
		if strings.TrimSpace(a[i]) != "" && strings.TrimSpace(b[i]) == "" {
			return "源文有值单元格在译文中被置空"
		}
	}
	return ""
}

// collectURLs 按出现顺序抽取 URL。
func collectURLs(s string) []string { return reURL.FindAllString(s, -1) }

// subtractStrings 返回 b 中不在 a 里的字符串（保序、去重）。
func subtractStrings(a, b []string) []string {
	set, out := map[string]bool{}, make([]string, 0)
	for _, s := range a {
		set[s] = true
	}
	seen := map[string]bool{}
	for _, s := range b {
		if !set[s] && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// equalStrings 判断两个字符串切片是否逐项相等。
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// lineIndex 找首个包含 needle 的行下标，找不到返回 -1。
func lineIndex(lines []string, needle string) int {
	for i, l := range lines {
		if strings.Contains(l, needle) {
			return i
		}
	}
	return -1
}

// missingHeadingNumbers 返回源文有、译文没有的章节编号集合。
//
// ★ K1（2026-12-13 工单152）：标题集合只从**源文**抽，译文侧改成「全文是否出现该编号」。
// 旧形态两侧都用 headingNumber（该判据依赖 `**` 粗体标记），于是
// `**3\.7 系统接口清单**` → `3.7 System API List`（编号在、粗体被正常译掉）被判
// 「章节编号缺失」⇒ STR-03 是 P0 ⇒ 整单驳回。
// 「编号有没有被保留」这个问题的答案不该取决于译文还留不留粗体——
// 译文侧是否仍是标题是**版式**问题，不是数字保持问题。
//
// 反向方向不受影响：译文里真的没有 `3.7` 这个字面量 ⇒ 仍判缺失（K3）。
// HeadingNumberMiss 是一条「源文有、译文无」的章节编号缺失，带源文 1 基行号。
// ★ 工单153 D1：带行号才能让整篇 STR-03 按 ack 行号过滤（已按原文保留的行不再报假缺失）。
type HeadingNumberMiss struct {
	Line   int
	Number string
}

// missingHeadingNumbers 返回源文有、译文没有的章节编号集合（带源文行号）。
//
// ★ 工单153 C2：SourceFragmented 为真的行不进 srcSet——碎片编号的「缺失」是源文畸形传导，
// 译文用另一种合法表达不算丢编号，按约束 2 归档（SA-FRAG 已在 FID-01 记过），不进 STR-03。
// ★ 2026-12-13 K1：编号只从**源文**抽，译文侧改成「全文是否出现该编号」。
func missingHeadingNumbers(source, translation string) []HeadingNumberMiss {
	type srcNum struct{ line int }
	srcSet := map[string]srcNum{}
	for i, l := range strings.Split(source, "\n") {
		if SourceFragmented(l) {
			continue
		}
		if n := headingNumber(l); n != "" {
			if _, exists := srcSet[n]; !exists {
				srcSet[n] = srcNum{line: i + 1}
			}
		}
	}
	// ★ 2026-12-17 EE8 B2：剥标记归一只在 containsHeadingNumber 本体做一次——
	// missingHeadingNumbers 与导出的 TranslationHasHeadingNumber 共用同一把尺子，
	// 不在调用点各剥一遍（两把尺子迟早分叉）。
	out := make([]HeadingNumberMiss, 0, len(srcSet))
	for n, meta := range srcSet {
		if !containsHeadingNumber(translation, n) {
			out = append(out, HeadingNumberMiss{Line: meta.line, Number: n})
		}
	}
	// ★ 2026-12-13：编号之间可能互相包含（`3.7` vs `3.71`）。逐个独立判，字面出现即保留。
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out
}

// containsHeadingNumber 判断 text 中是否出现章节编号 n（字面，带数字边界）。
// 边界规则：编号左右紧邻的字符都不能是数字，避免 `3.7` 命中 `13.7`／`3.71`。
// 点号不作左边界限制（`3.7.1` 这类子编号文本里出现父编号属正常阅读形态）。
//
// ★ 2026-12-17 EE8 B2：剥 Markdown 粗体/斜体标记与转义点的归一**收在本体唯一一次**——
// 译文可能写成 `**3.7**` 或 `3\.7`，归一后才能命中。missingHeadingNumbers 与导出的
// TranslationHasHeadingNumber 都调本函数（不再各自剥一遍），保证两把尺子永远同源。
func containsHeadingNumber(text, n string) bool {
	text = strings.NewReplacer("*", "", "\\", "").Replace(text)
	if n == "" || text == "" {
		return false
	}
	for from := 0; from < len(text); {
		rel := strings.Index(text[from:], n)
		if rel < 0 {
			return false
		}
		s := from + rel
		e := s + len(n)
		leftOK := s == 0 || text[s-1] < '0' || text[s-1] > '9'
		rightOK := e >= len(text) || text[e] < '0' || text[e] > '9'
		if leftOK && rightOK {
			return true
		}
		from = s + 1
	}
	return false
}

// LineHits 只跑第 line 行（1 基）的行级断言；整篇项不计。
//
// 实现是"把其余行全部 ack 掉再走同一条 RunDocumentAck"——判据与整篇**完全同源**，
// 不存在第二份行级实现（同一件事只许有一把尺子）。
// 供 engine 的定点重译腿判断"这一枪有没有真把这一行修好"（文档门禁 ② 的采纳判据）。
//
// line <= 0 或 line > 源文行数 ⇒ 返回 nil（整篇项/越界都不可按行判）。
// 注意：被 ack 的行不参与 TERM-02 的跨行累积，所以这里只对"这一行自己的断言"负责。
func LineHits(source, translation, lang string, line int) []Hit {
	return LineHitsWithPolicy(source, translation, lang, line, BaselinePolicy())
}

// LineHitsWithPolicy 与 LineHits 同源，但使用调用方传入的品牌 policy。
func LineHitsWithPolicy(source, translation, lang string, line int, p BrandPolicy) []Hit {
	return LineHitsWithPolicyAndClaims(context.Background(), source, translation, lang, line, p, nil)
}

// LineHitsWithPolicyAndClaims 带认领回执的行级命中（方案 §3.1 段/行复用同一把尺子）。
// resolver 为 nil 或无 ctx ⇒ 与旧版 LineHitsWithPolicy 逐字节一致（不改旧行为）。
func LineHitsWithPolicyAndClaims(ctx context.Context, source, translation, lang string, line int,
	p BrandPolicy, resolver numberclaim.Resolver) []Hit {
	srcLines := strings.Split(source, "\n")
	if line <= 0 || line > len(srcLines) {
		return nil
	}
	ack := make(map[int]bool, len(srcLines)-1)
	for i := 1; i <= len(srcLines); i++ {
		if i != line {
			ack[i] = true
		}
	}
	var deps *claimDeps
	if ctx != nil && resolver != nil {
		deps = &claimDeps{ctx: ctx, resolver: resolver}
	}
	r := runDocumentCoreWithDeps(source, translation, "", lang, ack, p, deps)
	out := make([]Hit, 0, 4)
	for _, h := range r.Hits {
		if h.Line == line {
			out = append(out, h)
		}
	}
	return out
}

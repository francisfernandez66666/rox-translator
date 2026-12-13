// ============ hebrew_terms.go · 职责说明 ============
// S6「希伯来语语境黑名单」检查（★ 2026-11-29 批）。
//
// 背景（现网实证，tv13 外部审计 + 本批复核）：希伯来语交付件里有一批**词义完全跑偏**的
// 术语——`线索`（销售线索）被译成 סימפטומים（症状）、`成交`被译成 חסד（仁慈/恩惠）、
// `科目`被译成 מדעים（科学）、`画像`被译成 תמונות（图片）。这些不是"风格不统一"，
// 而是读者会据此得出相反结论的事实级错误（`成交`写成"恩惠"、`欧美`写成"中东"）。
//
// 为什么 KB 硬闸（检查 9）不够：KB 只回答"源文出现术语时，译文里**有没有**规定译法"。
// 模型完全可以在同一段里既写出规定译法、又在另一处写出历史错译；也可能整段没命中 KB
// （词条未投放/租户包不同）。本文件补的是**反向**判据：源文含该概念时，译文里
// **出现历史错译即不通过**——两条腿方向相反、缺一不可。
//
// 三条纪律（改这一族之前必读）：
//  1. 判据**必须带语境**：只在源文含对应中文概念时才判。无条件拦 `תמונות`（图片）、
//     `חסד`（恩惠）这类正常希伯来语词会把正确译文判死（AGENTS §一·19「只砍模型多出来的」）。
//  2. 表**只此一份**：`HebrewTermRules()` 是唯一事实源，KB 投放的 TSV
//     （`internal/engine/testdata/he_terms_20261129.tsv`）由跨包等值锁与它逐条比对，
//     禁止在 seed 脚本或测试里另抄一份词表（抄一份＝两把尺子，改一处必然漏一处）。
//  3. 纯函数、无 IO、无网络：黑名单是编译期常量，闸门在文件链的每段/每批上都会跑。
//
// ========================================
package gate

import (
	"fmt"
	"strings"
)

// CheckHebrewTerms 「希伯来语术语纠错」检查项名称（对外可见文案）。
const CheckHebrewTerms = "希伯来语术语纠错"

// HebrewTermRule 一条希伯来语术语纠错规则：
//   - Source   中文源概念（判据的**语境闸**：源文不含它时整条跳过）；
//   - Required 规定译法（KB 投放的锁定译法，同时用于失败文案给运营看）；
//   - Banned   历史错译（源文含 Source 且译文含其中任一条 ⇒ 不通过）。
//
// 一个 Source 对应多条 Banned 是常态（`线索`在历史交付里出现过四种错译），
// 它们是同一概念的不同坏法，不是四个独立概念。
type HebrewTermRule struct {
	Source   string
	Required string
	Banned   []string
	// Lang ★ 工单150 A1.1：空＝he（历史兼容）；其它语种按码匹配。
	// 段级独有的 8 词与各语种植入副本由 HebrewTermRulesFor(lang) 提供。
	Lang string
	// Aliases ★ 工单150 A1.3：允许的旧写法；命中即视为已遵循，不进 Banned。
	// 与 canonical 共用 TermFollows 一把尺子（gate/term_match.go）。
	Aliases []string
}

// hebrewTermRules 希伯来语术语纠错表（唯一事实源）。
//
// 现读 **17 条**：DOCX 表 1 的 16 条错映射 ＋ 本批复核新增的 `欧美`（历史译文把
// 「欧美市场」写成 המזרח התיכון「中东」——这是方向性事实错误，读者会按错误区域做投放决策）。
// 方案 §19.6 文字里那句"16 条"是 DOCX 口径，代码按 17 条实现，数量说明写在这里与
// `he_terms_data_gate_test.go`，两边必须同时改（少一条由 M0392 变异体判红）。
//
// 排序：按 Source 首次出现在现网交付里的行号粗排（线索/成交/科目…），保证失败清单稳定。
var hebrewTermRules = []HebrewTermRule{
	// ★ 工单150 §1.2：3 处 canonical 冲突按 glossary 统一；旧写法进 Aliases 放行（不判死旧译文）。
	{Source: "线索", Required: "לידים", Banned: []string{"סימפטומים", "ניצולים", "לידה", "קווי ידיעה"}, Aliases: []string{"ליד"}},
	{Source: "成交", Required: "סגירת עסקה", Banned: []string{"חסד"}},
	{Source: "科目", Required: "סעיף", Banned: []string{"מדעים"}},
	{Source: "漏斗", Required: "משפך המרה", Banned: []string{"פיפואיד"}},
	{Source: "看板", Required: "לוח מחוונים", Banned: []string{"לוח מחוות דעת"}},
	{Source: "归因", Required: "ייחוס", Banned: []string{"להצבעה"}},
	{Source: "孵化池", Required: "בריכת אינקובציה", Banned: []string{"בריכת הפרית"}},
	{Source: "接口清单", Required: "רשימת ממשקים", Banned: []string{"רשימת פרוטוקולים"}},
	{Source: "知识库", Required: "מאגר ידע", Banned: []string{"אגן הידע"}},
	{Source: "分层分组引擎", Required: "מנוע פילוח וקיבוץ", Banned: []string{"מנוע מחלקות מגובשות"}},
	{Source: "评分模型", Required: "מודל ניקוד", Banned: []string{"מודל דירוג זיכרון"}, Aliases: []string{"מודל ניקוד ללידים"}},
	{Source: "核心编制", Required: "צוות ליבה", Banned: []string{"צוות חילוץ"}},
	{Source: "第一个可用版本", Required: "הגרסה הזמינה הראשונה", Banned: []string{"ייצא הראשון"}},
	{Source: "画像", Required: "פרופיל", Banned: []string{"תמונות"}},
	{Source: "评论线程", Required: "שרשורי תגובות", Banned: []string{"סידור תווים"}},
	{Source: "按席位", Required: "לפי מושב", Banned: []string{"לפי מיקום", "לפי מקום"}},
	{Source: "欧美", Required: "אירופה וארה״ב", Banned: []string{"המזרח התיכון"}, Aliases: []string{"אירופה וארה\"ב"}},
}

// HebrewTermRules 返回术语纠错表的**副本**（唯一事实源出口）。
//
// 为什么返回副本：调用方（seed 脚本的跨包等值锁、管理台只读读数）只应读取，
// 返回内部切片会让任何一次 append/改字段静默改掉闸门判据本身（闸门被数据反过来改写
// 是本仓最不愿见到的一类事故）。Banned 也逐条拷贝。
func HebrewTermRules() []HebrewTermRule {
	out := make([]HebrewTermRule, len(hebrewTermRules))
	for i, r := range hebrewTermRules {
		banned := make([]string, len(r.Banned))
		copy(banned, r.Banned)
		aliases := make([]string, len(r.Aliases))
		copy(aliases, r.Aliases)
		out[i] = HebrewTermRule{Source: r.Source, Required: r.Required, Banned: banned, Lang: r.Lang, Aliases: aliases}
	}
	return out
}

// HebrewTermRulesFor 返回某语种在段级术语纠错表的规则副本（★ 工单150 A1.1）。
// he 与 HebrewTermRules() 同源逐字一致；非 he 从 termRulesByLang 取该语种的投放副本，
// 查不到即返回 nil（no-op，不借用 he 的表）。
func HebrewTermRulesFor(lang string) []HebrewTermRule {
	if lang == "" || lang == "he" {
		return HebrewTermRules()
	}
	rules, ok := termRulesByLang[lang]
	if !ok {
		return nil
	}
	out := make([]HebrewTermRule, len(rules))
	copy(out, rules)
	return out
}

// checkHebrewTermsKeep 执行「术语纠错」检查（检查 15）。
//
// ★ 工单150 A1.1：不再 `target != "he"` 早退，改为按语种查表；查不到即 no-op（与今天非 he 一致）。
// 非 he 语种的规则 Banned 为空（§8.3 不预造反例）⇒ 不会产生误杀，只在有实证错译时登记。
//
// 不适用时返回 nil（调用方跳过、不记 Check）：
//   - 该语种没有段级术语规则（he 之外未投放的语种）；
//   - 源文不含表中任何中文概念（没有语境，就没有"该概念被译错"这回事）。
func checkHebrewTermsKeep(source, target, translation string) *Check {
	rules := HebrewTermRulesFor(target)
	if len(rules) == 0 {
		return nil
	}
	// ★ §8.3：非 he 语种 Banned 为空是正常状态（不预造反例误杀正常译文）。
	// 没有任何 Banned 可判时这条检查是空转，直接 no-op，不产出 Pass:true 噪音 Check；
	// 一旦运营登记了实证错译（Banned 非空），这里自动激活。
	hasBanned := false
	for _, r := range rules {
		if len(r.Banned) > 0 {
			hasBanned = true
			break
		}
	}
	if !hasBanned || !hebrewTermsApplicableFor(source, rules) {
		return nil
	}
	viols := hebrewTermViolationsFor(source, translation, rules)
	if len(viols) == 0 {
		return &Check{Name: CheckHebrewTerms, Pass: true}
	}
	return &Check{Name: CheckHebrewTerms, Pass: false, Detail: strings.Join(viols, "；")}
}

// HebrewTermViolations 返回 he 基线下的错译说明（兼容入口；等价于 HebrewTermViolationsFor(he)）。
func HebrewTermViolations(source, translation string) []string {
	return hebrewTermViolationsFor(source, translation, hebrewTermRules)
}

// hebrewTermViolationsFor 按给定规则集判错译（唯一实现，纯函数）。
func hebrewTermViolationsFor(source, translation string, rules []HebrewTermRule) []string {
	tr := strings.TrimSpace(translation)
	if tr == "" {
		return nil
	}
	var out []string
	for _, r := range rules {
		if strings.TrimSpace(r.Source) == "" || !strings.Contains(source, r.Source) {
			continue // 语境闸：源文没提这个概念，不判
		}
		for _, bad := range r.Banned {
			if bad == "" || !termContains(tr, bad) {
				continue
			}
			out = append(out, fmt.Sprintf("源文「%s」被误译为 %s（应为 %s）", r.Source, bad, r.Required))
		}
	}
	return out
}

// hebrewTermsApplicableFor 判断源文是否命中给定规则集里至少一个中文概念（语境闸唯一实现）。
func hebrewTermsApplicableFor(source string, rules []HebrewTermRule) bool {
	for _, r := range rules {
		if strings.Contains(source, r.Source) {
			return true
		}
	}
	return false
}

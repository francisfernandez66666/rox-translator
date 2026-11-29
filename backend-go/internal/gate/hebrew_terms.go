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
	{Source: "线索", Required: "ליד", Banned: []string{"סימפטומים", "ניצולים", "לידה", "קווי ידיעה"}},
	{Source: "成交", Required: "סגירת עסקה", Banned: []string{"חסד"}},
	{Source: "科目", Required: "סעיף", Banned: []string{"מדעים"}},
	{Source: "漏斗", Required: "משפך המרה", Banned: []string{"פיפואיד"}},
	{Source: "看板", Required: "לוח מחוונים", Banned: []string{"לוח מחוות דעת"}},
	{Source: "归因", Required: "ייחוס", Banned: []string{"להצבעה"}},
	{Source: "孵化池", Required: "בריכת אינקובציה", Banned: []string{"בריכת הפרית"}},
	{Source: "接口清单", Required: "רשימת ממשקים", Banned: []string{"רשימת פרוטוקולים"}},
	{Source: "知识库", Required: "מאגר ידע", Banned: []string{"אגן הידע"}},
	{Source: "分层分组引擎", Required: "מנוע פילוח וקיבוץ", Banned: []string{"מנוע מחלקות מגובשות"}},
	{Source: "评分模型", Required: "מודל ניקוד ללידים", Banned: []string{"מודל דירוג זיכרון"}},
	{Source: "核心编制", Required: "צוות ליבה", Banned: []string{"צוות חילוץ"}},
	{Source: "第一个可用版本", Required: "הגרסה הזמינה הראשונה", Banned: []string{"ייצא הראשון"}},
	{Source: "画像", Required: "פרופיל", Banned: []string{"תמונות"}},
	{Source: "评论线程", Required: "שרשורי תגובות", Banned: []string{"סידור תווים"}},
	{Source: "按席位", Required: "לפי מושב", Banned: []string{"לפי מיקום", "לפי מקום"}},
	{Source: "欧美", Required: "אירופה וארה\"ב", Banned: []string{"המזרח התיכון"}},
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
		out[i] = HebrewTermRule{Source: r.Source, Required: r.Required, Banned: banned}
	}
	return out
}

// HebrewTermViolations 返回"源文含该概念、译文却出现历史错译"的逐条说明。
//
// 参数：
//
//	source      —— 源文（中文）。只用它判**语境**：不含该概念时整条规则跳过。
//	translation —— 译文（希伯来语）。空串直接返回 nil（空译由检查 1 负责，不在这里重复判）。
//
// 返回空切片 ⇒ 通过。调用方（checkHebrewTermsKeep）负责把它收成 Check 项。
// 纯函数：同一份输入永远同一串输出（顺序＝表顺序，不排序、不 map 遍历）。
func HebrewTermViolations(source, translation string) []string {
	tr := strings.TrimSpace(translation)
	if tr == "" {
		return nil
	}
	var out []string
	for _, r := range hebrewTermRules {
		if strings.TrimSpace(r.Source) == "" || !strings.Contains(source, r.Source) {
			continue // 语境闸：源文没提这个中文概念，不判（正常希伯来语用词不受影响）
		}
		for _, bad := range r.Banned {
			if bad == "" || !strings.Contains(tr, bad) {
				continue
			}
			out = append(out, fmt.Sprintf("源文「%s」被误译为 %s（应为 %s）", r.Source, bad, r.Required))
		}
	}
	return out
}

// checkHebrewTermsKeep 执行「希伯来语术语纠错」检查（检查 15）。
//
// 不适用时返回 nil（调用方跳过、不记 Check）：
//   - 目标语不是 he（这条判据是希伯来语专用，其他语种的错译归各自的数据/语义闸）；
//   - 源文不含表中任何中文概念（没有语境，就没有"该概念被译错"这回事）。
//
// 与检查 14 同形：只在**真适用**时产生 Check 项，普通文本/其他语种零影响。
func checkHebrewTermsKeep(source, target, translation string) *Check {
	if target != "he" {
		return nil
	}
	if !hebrewTermsApplicable(source) {
		return nil
	}
	viols := HebrewTermViolations(source, translation)
	if len(viols) == 0 {
		return &Check{Name: CheckHebrewTerms, Pass: true}
	}
	return &Check{Name: CheckHebrewTerms, Pass: false, Detail: strings.Join(viols, "；")}
}

// hebrewTermsApplicable 判断源文是否命中表中至少一个中文概念（语境闸的唯一实现）。
func hebrewTermsApplicable(source string) bool {
	for _, r := range hebrewTermRules {
		if strings.Contains(source, r.Source) {
			return true
		}
	}
	return false
}

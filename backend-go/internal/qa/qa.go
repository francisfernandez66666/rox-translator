// ============ 本文件职责中文说明 ============
// 确定性 QA 质检包：零 LLM 调用的纯规则译文检查。
// 检查项：
//   - empty        译文为空（error）
//   - same         译文与源文完全相同（warning，含字母/CJK 才报）
//   - number       数字集合不一致——漏译/错译数字（error）
//   - placeholder  {xx}/%s/%d/<tag> 占位符缺失或多出（error）
//   - length       译文长度 < 源文 30% 且源文 >20 字符，疑似漏翻（warning）
//   - punctuation  zh/ja 目标语言句末应为全角标点却为半角（warning）
//
// 输出 Report（总数/错误数/警告数/明细），供工单流水线 qa 步骤与下载对照表消费。
// =============================================
// Package qa 提供确定性 QA 质检：零 LLM 调用的纯规则译文检查（空译文/同文/数字/
// 占位符/长度/标点），输出聚合报告供工单流水线消费。
package qa

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"translator/internal/gate"
	"translator/internal/numberclaim"
)

// claimHook 认领复核钩子：对某语言对规则层判出的数字缺失做语义认领，返回复核后的缺失。
// Check（旁路 CLI/存量夹具）传 nil ⇒ 逐字节不变；CheckWithClaims 注入实现。
type claimHook func(lang, src, tgt string, missing []string) []string

// CheckWithClaims 是 Check 的认领层变体（方案 §3.2）：数字缺失经语义认领放行则不报 error。
// extra 的连续枚举 warning 档照旧（只复核 missing，不动 extra 的 warning 语义）。
// resolver=nil/无缓存 ⇒ 与 Check 逐字节一致。
func CheckWithClaims(ctx context.Context, source string, translations map[string]string,
	resolver numberclaim.Resolver) *Report {
	var hook claimHook
	if resolver != nil && ctx != nil && numberclaim.CacheFrom(ctx) != nil {
		hook = func(lang, src, tgt string, missing []string) []string {
			if len(missing) == 0 {
				return missing
			}
			claims := make([]numberclaim.Claim, 0, len(missing))
			for _, lit := range missing {
				v, _ := strconv.ParseFloat(strings.ReplaceAll(lit, ",", ""), 64)
				claims = append(claims, numberclaim.Claim{Literal: lit, Value: v})
			}
			accepted, err := resolver.ClaimNumbers(ctx, src, tgt, lang, claims)
			if err != nil || len(accepted) == 0 {
				return missing
			}
			ok := make(map[string]bool, len(accepted))
			for _, c := range accepted {
				ok[c.Literal] = true
			}
			out := make([]string, 0, len(missing))
			for _, lit := range missing {
				if !ok[lit] {
					out = append(out, lit)
				}
			}
			return out
		}
	}
	return checkWithHook(source, translations, hook)
}

// checkWithHook Check 的内部实现：hook 非 nil 时在 number 分支复核缺失。
func checkWithHook(source string, translations map[string]string, hook claimHook) *Report {
	r := &Report{}
	langs := make([]string, 0, len(translations))
	for lc := range translations {
		langs = append(langs, lc)
	}
	sort.Strings(langs)
	for _, lc := range langs {
		target := translations[lc]
		for _, iss := range checkOneWithHook(source, target, lc, hook) {
			if len(r.Issues) < maxIssues {
				r.Issues = append(r.Issues, iss)
			}
			if iss.Level == "error" {
				r.Errors++
			} else {
				r.Warnings++
			}
		}
	}
	r.Pass = r.Errors == 0
	return r
}

// checkOneWithHook 对单语言对执行检查：hook 非 nil 时数字缺失先经认领复核。
func checkOneWithHook(source, target, lang string, hook claimHook) []Issue {
	out := checkOne(source, target, lang)
	if hook == nil || len(out) == 0 {
		return out
	}
	// 只对 number error 的缺失做复核：解析既有 issue 的 Detail 不便，改用规则层重算。
	src, tgt := strings.TrimSpace(source), strings.TrimSpace(target)
	missing, extra := gate.NumberAuditLang(src, tgt, lang)
	if len(missing) == 0 {
		return out
	}
	remain := hook(lang, src, tgt, missing)
	if len(remain) == len(missing) {
		return out // 无认领命中，保持原报告
	}
	// 剔除被认领放行的 number 问题后按剩余缺失/extra 重建（不得把 extra 真问题一起吞掉）。
	filtered := make([]Issue, 0, len(out))
	for _, iss := range out {
		if iss.Rule == "number" && iss.Level == "error" {
			continue
		}
		filtered = append(filtered, iss)
	}
	if len(remain) > 0 || len(extra) > 0 {
		if len(remain) > 0 || !isContiguousEnumer(extra) {
			filtered = append(filtered, Issue{Lang: lang, Rule: "number", Level: "error",
				Detail: fmt.Sprintf("数字不一致：缺失=%v 多出=%v", remain, extra)})
		} else {
			filtered = append(filtered, Issue{Lang: lang, Rule: "number", Level: "warning",
				Detail: fmt.Sprintf("译文多出连续枚举序号：%v（疑似注释残留）", extra)})
		}
	}
	return filtered
}

// Issue 单条质检问题
type Issue struct {
	Lang   string `json:"lang"`   // 目标语言代码
	Rule   string `json:"rule"`   // 规则名：empty/same/number/placeholder/length/punctuation
	Level  string `json:"level"`  // 级别：error / warning
	Detail string `json:"detail"` // 人读说明
}

// Report 一份工单的质检汇总
type Report struct {
	Errors   int     `json:"errors"`           // error 级问题数
	Warnings int     `json:"warnings"`         // warning 级问题数
	Issues   []Issue `json:"issues,omitempty"` // 问题明细（上限 50 条截断）
	Pass     bool    `json:"pass"`             // 无 error 视为通过
}

// 占位符正则：{name} / %s %d %f / HTML/XML 标签
var phRe = regexp.MustCompile(`\{[^{}]*\}|%[sdf]|</?[a-zA-Z][a-zA-Z0-9]*[^<>]*/?>`)

// PlaceholderRe 占位符识别正则对外视图（★ D19 掩码-回填闭环与 QA 检测同源）。
var PlaceholderRe = phRe

// maxIssues 明细截断上限（防超大报告撑爆 payload）
const maxIssues = 50

// Check 对「源文→各语言译文」执行全部规则检查。
// 参数：source=源文本；translations=语言 → 译文。
// 返回：质检报告（Pass = Errors == 0）。
func Check(source string, translations map[string]string) *Report {
	return checkWithHook(source, translations, nil)
}

// checkOne 对单语言对执行六项规则。
func checkOne(source, target, lang string) []Issue {
	var out []Issue
	src := strings.TrimSpace(source)
	tgt := strings.TrimSpace(target)

	// empty：译文为空
	if tgt == "" {
		out = append(out, Issue{Lang: lang, Rule: "empty", Level: "error", Detail: "译文为空"})
		return out
	}

	// same：译文与源文完全相同（源文需含文字内容才有意义）
	if tgt == src && containsLetter(src) {
		out = append(out, Issue{Lang: lang, Rule: "same", Level: "warning", Detail: "译文与源文相同，疑似未翻译"})
	}

	// number：数字集合必须一致（★ 2026-11-29 批 S2「数字单尺」）
	// 判据**只有一处**：gate.NumberAudit（归一值多重集比对：量级词/千分位/Markdown 转义/区间共用词）。
	// 旧形态在本包拿 numRe 排序后做**字符串精确比对**，于是 `65–120 万` vs `650,000–1,200,000`
	// 被误判成「数字不一致」→ quality_flagged + ScreenPair −40（连带污染 TM 写入预筛）。
	// 现在这里只做薄委托，并按历史语义分档：
	//   missing 非空 ⇒ error；extra 非空且不是「从 1 开始的连续枚举序号」⇒ error，是 ⇒ warning
	//   （★ 2026-09-09 枚举序号豁免：模型追加术语对照/编辑注释的序号残留，由后处理注释块截断兜底清理，
	//    不应因序号把整条合法译文标成 error）。
	if missing, extra := gate.NumberAuditLang(src, tgt, lang); len(missing) > 0 || len(extra) > 0 {
		if len(missing) > 0 || !isContiguousEnumer(extra) {
			out = append(out, Issue{Lang: lang, Rule: "number", Level: "error",
				Detail: fmt.Sprintf("数字不一致：缺失=%v 多出=%v", missing, extra)})
		} else {
			out = append(out, Issue{Lang: lang, Rule: "number", Level: "warning",
				Detail: fmt.Sprintf("译文多出连续枚举序号：%v（疑似注释残留）", extra)})
		}
	}

	// placeholder：占位符集合必须一致
	sp, tp := phRe.FindAllString(src, -1), phRe.FindAllString(tgt, -1)
	sort.Strings(sp)
	sort.Strings(tp)
	if fmt.Sprint(sp) != fmt.Sprint(tp) {
		out = append(out, Issue{Lang: lang, Rule: "placeholder", Level: "error",
			Detail: fmt.Sprintf("占位符不一致：源=%v 译=%v", sp, tp)})
	}

	// structure：多段源文必须保留段落结构（2026-10-24 DEF-02）。
	// 文本工单的建单页承诺「支持多段，每段一行」；模型把某段当指令吞掉时，
	// 只靠 length（译文过短）拦不住——本例译文总长度比源文还长。
	if sl, tl := nonEmptyLineCount(src), nonEmptyLineCount(tgt); sl >= 2 && tl < sl {
		out = append(out, Issue{Lang: lang, Rule: "structure", Level: "error",
			Detail: fmt.Sprintf("段落结构缺失：源文 %d 段，译文 %d 段", sl, tl)})
	}

	// length：疑似漏翻（译文过短）
	srcRunes, tgtRunes := len([]rune(src)), len([]rune(tgt))
	if srcRunes > 20 && tgtRunes*10 < srcRunes*3 {
		out = append(out, Issue{Lang: lang, Rule: "length", Level: "warning",
			Detail: fmt.Sprintf("译文长度仅为源文 %d%%，疑似漏翻", tgtRunes*100/srcRunes)})
	}

	// punctuation：zh/ja 句末半角句号提示（应全角）
	if (lang == "zh" || lang == "zh_hant" || lang == "ja") && strings.HasSuffix(tgt, ".") {
		out = append(out, Issue{Lang: lang, Rule: "punctuation", Level: "warning",
			Detail: "句末为半角句号，目标语言应使用全角标点"})
	}
	return out
}

// nonEmptyLineCount 统计非空行数（只按 \n 切；全空白行不计）。
func nonEmptyLineCount(s string) int {
	n := 0
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

// MissingLineCounts 返回各语言「译文非空行数少于源文」的缺口（无缺口为 0）。
// 供工单结构失败后的增量重发使用：只重译缺口/错误行，正确行复用。
func MissingLineCounts(source string, translations map[string]string) map[string]int {
	sl := nonEmptyLineCount(source)
	out := map[string]int{}
	if sl < 2 {
		return out
	}
	for lang, tr := range translations {
		if tl := nonEmptyLineCount(tr); tl < sl {
			out[lang] = sl - tl
		}
	}
	return out
}

// containsLetter 判断字符串是否含字母或 CJK 字符（区分纯数字/符号行）。
func containsLetter(s string) bool {
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r >= 0x4E00 {
			return true
		}
	}
	return false
}

// isContiguousEnumer 判断 extra 是否为从 1 开始的连续枚举序号（1,2,3,…，可含序数点 1. 2. 3.）。
// 多出的数字恰为 1..N 连续时视为「枚举序号残留」，否则视为真实数字异常。
func isContiguousEnumer(extra []string) bool {
	if len(extra) == 0 {
		return false
	}
	seen := map[int64]bool{}
	max := int64(0)
	for _, e := range extra {
		s := strings.TrimSuffix(strings.TrimSuffix(e, "."), ",")
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 1 {
			return false
		}
		// 小数不符合枚举特征（如 1.5；但 1. 2. 这类带序数点的算枚举）
		if strings.HasSuffix(e, ".") {
			// 结尾序数点已剥离，属合法枚举
		} else if strings.Contains(e, ".") {
			return false
		}
		seen[n] = true
		if n > max {
			max = n
		}
	}
	// 必须恰好覆盖 1..max 全部整数
	for i := int64(1); i <= max; i++ {
		if !seen[i] {
			return false
		}
	}
	return true
}

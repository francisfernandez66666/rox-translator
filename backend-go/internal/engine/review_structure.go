// ============ review_structure.go · 职责说明 ============
// 润色（复核）采纳前的「结构不许变差」判定（★ 2026-12-04 C4，本批止血点）。
//
// 为什么需要这一道：现网工单 T20261202163403KCP 的 `④ 分发` 在初翻时是对的，复核模型
// 把它改写成不带 `④` 的一行；文档门禁随后照实报 STR-04，工单被整单驳回——
// 也就是说「初翻正确、润色改坏、门禁发现、交付失败」这条链上，**没有任何一道拦在采纳点**。
// 本文件补的就是那一处：润色稿比上一版少了源文结构事实 ⇒ 不采纳，保留上一版。
//
// 判据方向刻意是「**新稿不许比旧稿少**」，不是「等于源文」：
//   - 旧稿本身可能就不完美（初翻也可能丢标记），这里只防润色把它改坏；
//   - 多出来的标记/数字从不构成缺陷（补充说明是合法译法），只有「少」才承载事实损失。
//
// 这与 AGENTS §一·19「只砍模型多出来的，绝不砍模型没写够的」方向一致，只是这次被保护的是
// 上一版已有的结构事实。
// ========================================
package engine

import (
	"regexp"
	"strings"

	"translator/internal/gate"
)

// 结构保真的三种拒绝原因（对外排障契约，逐字钉在单测里）。
const (
	reviewLostEnum      = "review_lost_enum"   // 枚举标记比上一版少
	reviewLostNumber    = "review_lost_number" // 数字 token 比上一版少
	reviewLineCountDrop = "review_line_count"  // 行数比上一版少
)

// reviewNumTokenRe 数字 token 抽取（只用于「上一版有、新稿没有」这一种比较）。
// 与 file_fidelity.go 的 fidelityNumRe 同形，但刻意分开声明：那一份服务交付保真告警，
// 这一份服务采纳判定；把两者合成一个变量，将来任一侧调整口径就会同时改变两条闸门的射程。
var reviewNumTokenRe = regexp.MustCompile(`[0-9]+(?:[.,][0-9]+)*`)

// reviewOutputKeepsStructure 判断新稿相对**比较基准**有没有丢掉结构事实。
//
// 参数：
//   - src：源文（当前不参与判定，只为调用点对称与将来按源判预留）；
//   - baseline：比较基准。两个采纳族传的东西**不同，这是刻意的**：
//     ① 润色腿（单段/批量/文件采纳面）传「上一版译文」——目的是"润色只能改好、不能改坏"，
//     初翻本身可能不完美，只防它被砍掉已有事实；
//     ② 重译腿（gc.check 的采纳闸）传**源文**——那一腿的旧稿刚刚被闸门判为不合格，
//     拿它当基准会得到"修正错了的数字也算丢事实"这种自相矛盾的结论
//     （现网最常见的驳回项就是数字不一致，照旧稿比就永远修不好）。
//     新稿在这一腿本来就要过 `gate.RunWithTerms` 的源文级数字/枚举校验，
//     这里的源文级结构判定是同一方向的加严，不会与它打架。
//   - newTr：新稿。
//
// 返回 ""＝可以采纳；否则返回原因名（review_lost_enum / review_lost_number / review_line_count）。
//
// 单段件恒为 1 行，行数比较自然通过；批量腿按条传入各自的旧稿，因此一条坏稿只丢那一条。
func reviewOutputKeepsStructure(src, baseline, newTr string) string {
	_ = src
	// 空稿不是"结构变差"，而是"这一轮没产出"，由调用方的非空判据处理；
	// 这里直接放行，避免把"复核失败"误记成"结构丢失"（原因码会指向错误的修法）。
	if strings.TrimSpace(newTr) == "" {
		return ""
	}
	if lineCount(newTr) < lineCount(baseline) {
		return reviewLineCountDrop
	}
	oldMarks, newMarks := gate.EnumerationMarkers(baseline), gate.EnumerationMarkers(newTr)
	for key, want := range oldMarks {
		if newMarks[key] < want {
			return reviewLostEnum
		}
	}
	oldNums := numberTokenSet(baseline)
	if len(oldNums) == 0 {
		return ""
	}
	newNums := numberTokenSet(newTr)
	for tok := range oldNums {
		if !newNums[tok] {
			return reviewLostNumber
		}
	}
	return ""
}

// lineCount 文本的物理行数（不计末尾换行带来的空行，避免"旧稿带尾换行、新稿不带"造成假丢失）。
func lineCount(s string) int {
	s = strings.TrimRight(s, "\r\n")
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

// numberTokenSet 抽取文本里的数字 token 集合（去重；用于「旧稿有、新稿没有」判定）。
func numberTokenSet(s string) map[string]bool {
	out := make(map[string]bool)
	for _, tok := range reviewNumTokenRe.FindAllString(s, -1) {
		out[tok] = true
	}
	return out
}

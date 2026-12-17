// ============ source_fragment.go · 源文碎片化标题的唯一形态判据（工单153 C 条）============
//
// 约束 2：源文档畸形不作为判驳回逻辑——畸形只归档/降级，不进 P0 阻断。
// 工单153 的 `**5****\.1 三条路线总览**` 是导出链把标题编号拆成粗体碎片+转义点的形态：
// 源侧经 headingNumber/stripHeadingMarkup 剥标记后「确实」得到规范 5.1，于是 STR-03 报
// 「章节编号缺失 5.1」、FID-01 报「数字缺失 5.1」、SRC-02a 报「新增 5」、FID-07 报
// 「产物数字未落齐 5.1」——四条 P0 全是同一个源文畸形传导，不是译文丢数。
//
// 本文件提供唯一出口 SourceFragmented(src)：按**形态正则**识别这类碎片，
// 不按行号、不按具体数字（任何 `**7****\.2` 都同样识别）。四处断言入口统一按它豁免+归档（U3）。
//
// 剥标记常量也收敛在这里，stripHeadingMarkup 与本报告共用同一组，避免两把尺子（AGENTS §一·11）。
// =============================================
package translationqa

import (
	"os"
	"regexp"
	"strings"
)

// 标题标记的剥除常量——stripHeadingMarkup 与碎片识别共用同一组。
const (
	headingBoldMark   = "**"
	headingEscapedDot = `\.`
)

// 碎片形态正则集合：粗体碎片 / 反斜杠粘数字，两条独立判据共用 SourceFragmented 出口。
var (
	// reFragBoldSplit：数字被 ≥2 个连续星号的粗体碎片切开，如 `5****\.1` / `5****\.****4` /
	// `5****.3` / `0****4` / `5**\.3`（碎片化编号，认形态不认数字值、不认具体星数）。
	// ★ 2026-12-17 工单 EE8 B1：旧式 `[0-9]\*{4}\\?\.?[0-9]` 只认恰好四星且只容一段碎片，
	// 工单源文 `**5****\.****4****`（两段四星夹转义点）匹配失败 ⇒ 被当合法标题进 srcSet，
	// 译文缺号即 STR-03 P0——工单153 C 条要消灭的「源文畸形传导成 P0」换了新形态。
	// 扩为 `\*{2,}`（允许任意 ≥2 星）与可选的第二段碎片 `(?:\*{2,})?`，覆盖副本式与修订版两类。
	// `3\.6`（合法转义点、无星碎片）/ `5.4`（普通标题）/ 正文数字仍不匹配，反向对照不失效。
	reFragBoldSplit = regexp.MustCompile(`[0-9]\*{2,}\\?\.?(?:\*{2,})?[0-9]`)
	// reFragBackslashDigit：反斜杠**直接**跟数字，如 `5\1`（导出碎片）。
	// 刻意要求反斜杠后是数字而非点：`**3\.7 标题**` 是合法标题（转义点是正常 Markdown
	// 写法，heading_number_gate_test 大量使用），绝不能被当成碎片，否则 STR-03 反向对照失效。
	reFragBackslashDigit = regexp.MustCompile(`[0-9]\\[0-9]`)
)

// SourceFragmented 报告 src 是否是一行「被导出拆碎的标题编号」。
// 判据认形态不认值：粗体碎片 `****` 切开的编号，或反斜杠直接粘数字的写法。
// 普通 Markdown 标题 `**5.1 标题**` / `**3\.7 标题**`（转义点是合法写法）不会被识别。
func SourceFragmented(src string) bool {
	if !sourceFragmentNonBlockEnabled() {
		return false // 关档：恒 false，四处断言逐字节回到旧行为
	}
	return reFragBoldSplit.MatchString(src) || reFragBackslashDigit.MatchString(src)
}

// sourceFragmentNonBlockEnabled 源文碎片降级开关（默认开）。
// `DOC_SOURCE_FRAGMENT_NONBLOCK=0` ⇒ SourceFragmented 恒 false，回到当前断言行为。
func sourceFragmentNonBlockEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_SOURCE_FRAGMENT_NONBLOCK"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

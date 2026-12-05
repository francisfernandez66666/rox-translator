// ============ enumeration.go · 职责说明 ============
// S1「编号/枚举标记守恒」检查（★ 2026-11-29 批）。
//
// 背景（现网实证）：希伯来语交付件第 66 行源文写 ①–⑥，译文写成 ①–⑤ 且 ⑤ 出现两次
// （`5. הפעלה` 与 `התאמה` 错位）——⑥ 整条丢失、⑤ 被顶替。全仓此前**没有任何**枚举标记判据：
// 数字保持只看阿拉伯数字，`qa.structure` 只数非空行，于是「少一条、重一条」在两道闸门之间静默通过。
//
// 本文件只做一件事：把「源侧有几个同族枚举标记、译侧是不是逐号覆盖」变成一个确定性判据。
// 三族标记互不顶替（① 与 ⑴ 是两个不同的族），因为排版上它们表达的是两套并列结构。
// ========================================
package gate

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// CheckEnumerationKeep 「枚举标记守恒」检查项名称（对外可见文案）。
const CheckEnumerationKeep = "枚举标记守恒"

// 枚举标记三族的 rune 区间（每族各 20 个，1..20）。
//   - ①–⑳  U+2460..U+2473（CIRCLED DIGIT）
//   - ⑴–⒇  U+2474..U+2487（PARENTHESIZED DIGIT）
//   - ⒈–⒛  U+2488..U+249B（DIGIT FULL STOP）
const (
	enumFamCircled     = 0
	enumFamParen       = 1
	enumFamFullStop    = 2
	enumFamCircledBase = 0x2460
	enumFamParenBase   = 0x2474
	enumFamFullStopBse = 0x2488
	enumFamSize        = 20
)

// enumMarkerOf 判断一个 rune 是否属于枚举标记，返回（族号, 序号 1..20）。
// 不属于任何一族返回 ok=false。序号从 1 开始（与人类读法一致，也让 ① 的键就是 1）。
func enumMarkerOf(r rune) (fam, n int, ok bool) {
	switch {
	case r >= enumFamCircledBase && r < enumFamCircledBase+enumFamSize:
		return enumFamCircled, int(r-enumFamCircledBase) + 1, true
	case r >= enumFamParenBase && r < enumFamParenBase+enumFamSize:
		return enumFamParen, int(r-enumFamParenBase) + 1, true
	case r >= enumFamFullStopBse && r < enumFamFullStopBse+enumFamSize:
		return enumFamFullStop, int(r-enumFamFullStopBse) + 1, true
	}
	return 0, 0, false
}

// enumKey 把（族, 序号）编码成一个 int 键：族号×100 + 序号。
// 这样 `EnumerationMarkers` 的签名保持 map[int]int 的同时，三族互不顶替
// （①→1、⑴→101、⒈→201；任何两族都不会撞键）。
func enumKey(fam, n int) int { return fam*100 + n }

// enumKeyLabel 把编码键还原成人读标记（族号×100+序号），供失败 Detail 使用。
func enumKeyLabel(key int) string {
	fam, n := key/100, key%100
	var base rune
	switch fam {
	case enumFamCircled:
		base = enumFamCircledBase
	case enumFamParen:
		base = enumFamParenBase
	case enumFamFullStop:
		base = enumFamFullStopBse
	default:
		return fmt.Sprintf("%d", key)
	}
	if n < 1 || n > enumFamSize {
		return fmt.Sprintf("%d", key)
	}
	return string(base + rune(n-1))
}

// EnumerationMarkers 统计文本里每种枚举标记的出现次数。
//
// 返回的键是「族号×100 + 序号」（见 enumKey），因此三族天然隔离：
// 源文写 ① 而译文写 ⑴ 会被判成「① 缺失 + ⑴ 多出」，不会被当成同一个号顶替。
// 纯函数：无标记返回空 map（调用方据此跳过整条检查）。
func EnumerationMarkers(s string) map[int]int {
	m := make(map[int]int)
	for _, r := range s {
		if fam, n, ok := enumMarkerOf(r); ok {
			m[enumKey(fam, n)]++
		}
	}
	return m
}

// EnumerationAudit 双向枚举标记审计（纯函数）。
//
// 返回：
//   - missing：源侧有、译侧一次都没有的标记（按源侧多重集口径）；
//   - duplicated：源侧出现 c 次、译侧出现 >c 次的标记（「⑤ 重复」就是这一档）；
//   - extra：译侧有、源侧一次都没有的标记（只记 warning，不判死——见 Check 的调用方）。
//
// 三份清单都按编码键升序返回，保证读数稳定（同一份输入永远同一串输出）。
//
// ★ 2026-12-04 §2.5 选项 B（用户已拍板）：「同序号纯数字行首」视为该序号仍被表达。
//
//	理由是它不损失事实——`① 需求` 交付成 `1. Requirements` 仍是同一条结构事实；
//	而 `④ 分发` 交付成 `3. …` 是**换了一个号**，必须判缺（只容忍同序号，不放宽成"任意数字"）。
//	容忍腿按行配对生效（两侧行数相等时），因此文档级逐行调用与段级单行调用口径一致；
//	行数不等（多行片段被合并/拆开）时不启用容忍——那时"哪一行对应哪一行"本身不可知。
func EnumerationAudit(source, translation string) (missing, duplicated, extra []int) {
	src := EnumerationMarkers(source)
	tr := EnumerationMarkers(translation)
	tolerated := toleratedOrdinals(source, translation)
	for k, sc := range src {
		tc := tr[k]
		switch {
		case tc == 0:
			// 容忍只对「缺失」这一档生效；重复/多出仍按原文判（那是排版事实问题，不是表达方式差异）。
			if tolerated[k%100] {
				continue
			}
			missing = append(missing, k)
		case tc > sc:
			duplicated = append(duplicated, k)
		}
	}
	for k, tc := range tr {
		if tc > 0 && src[k] == 0 {
			extra = append(extra, k)
		}
	}
	sort.Ints(missing)
	sort.Ints(duplicated)
	sort.Ints(extra)
	return missing, duplicated, extra
}

// toleratedOrdinals 返回「译侧已用同序号纯数字行首表达」的序号集合（1..20）。
//
// 只按行配对计算：源译行数相等才启用（见 EnumerationAudit 注释）。一行只认**第一个**
// 行首序号——`1. a 2. b` 这种一行多条是源文结构被压平，属于另一族问题，不在容忍射程内。
func toleratedOrdinals(source, translation string) map[int]bool {
	srcLines := strings.Split(source, "\n")
	trLines := strings.Split(translation, "\n")
	if len(srcLines) != len(trLines) {
		return nil
	}
	out := make(map[int]bool)
	for i := range srcLines {
		// 源行没有标记时，译行的数字序号与这条检查无关，不收集（避免把无关数字当容忍依据）。
		if len(EnumerationMarkers(srcLines[i])) == 0 {
			continue
		}
		if n, ok := leadingDigitOrdinal(trLines[i]); ok {
			out[n] = true
		}
	}
	return out
}

// leadingDigitOrdinal 抽取一行行首的纯数字序号：`4.`／`4)`／`(4)`／`4、`／`4．`。
// 允许前置空白与常见列表/表格修饰符（`|`、`>`、`-`、`*`、`+`、`#`），
// 与 enumerationStrictApplicable 的行首判定保持同一套"什么算行首"口径。
func leadingDigitOrdinal(line string) (int, bool) {
	rs := []rune(line)
	i := skipLeadingDecorations(rs)
	if i >= len(rs) {
		return 0, false
	}
	// (4) 形态
	if rs[i] == '(' {
		j := i + 1
		n := 0
		for j < len(rs) && rs[j] >= '0' && rs[j] <= '9' {
			n = n*10 + int(rs[j]-'0')
			j++
		}
		if j > i+1 && j < len(rs) && rs[j] == ')' && n >= 1 && n <= enumFamSize {
			return n, true
		}
		return 0, false
	}
	// 4. / 4) / 4、 / 4． 形态
	j := i
	n := 0
	for j < len(rs) && rs[j] >= '0' && rs[j] <= '9' {
		n = n*10 + int(rs[j]-'0')
		j++
	}
	if j == i || j >= len(rs) || n < 1 || n > enumFamSize {
		return 0, false
	}
	switch rs[j] {
	case '.', ')', '、', '．':
		return n, true
	}
	return 0, false
}

// enumerationFamilyTotal 某一族的标记总数（用于「同族至少 2 个才判」的门槛）。
func enumerationFamilyTotal(m map[int]int) map[int]int {
	tot := make(map[int]int, 3)
	for k, c := range m {
		tot[k/100] += c
	}
	return tot
}

// enumerationApplicable 判断这条检查是否适用：源侧必须**存在某一族且该族标记 ≥2 个**。
//
// fail-soft 的第一层：单个 ① 出现在正文里（如「① 号文件」）不构成并列结构，
// 对它做守恒判定只会误伤；源侧根本没有标记时整条检查跳过（不产生 Check 项）。
// ★ 这一档只服务**段级重译触发**（`gate.RunWithTerms` 第 14 项）：单标记触发重译＝每一次
//
//	正文里出现一个 ① 都要多烧一轮模型，精度不值得。
func enumerationApplicable(src map[int]int) bool {
	for _, c := range enumerationFamilyTotal(src) {
		if c >= 2 {
			return true
		}
	}
	return false
}

// enumerationLooseApplicable 段级宽松档的谓词包装：签名与严格档一致，判定仍只看同族 ≥2。
// 存在的唯一理由是让 checkEnumerationKeep 的判定体只接一种谓词签名（两档共用一份判定）。
func enumerationLooseApplicable(_ string, src map[int]int) bool { return enumerationApplicable(src) }

// enumerationStrictApplicable 段级**严格档**的适用性谓词（交付判定）。
//
// 适用条件（任一成立）：
//   - 源段以枚举标记开头（跳过前置空白与 `|`/`>`/`-`/`*`/`+`/`#` 这类列表/表格修饰符）；
//   - 同族标记 ≥2（沿用 enumerationApplicable）。
//
// 为什么行首单标记要单独提一档：行首标记是**排版结构 token**，`④ 分发` 这一格
// 丢了 `④` 就是丢了一条并列事实（现网缺陷本体）；而正文中零散出现的单个 ①
// （「① 号文件」）不构成结构，对它判死只会误伤。
func enumerationStrictApplicable(source string, src map[int]int) bool {
	if enumerationApplicable(src) {
		return true
	}
	return leadingEnumerationMarker(source)
}

// leadingEnumerationMarker 判断一行在跳过空白与列表/表格修饰符后，第一个有效字符是不是枚举标记。
// 与 leadingDigitOrdinal 共用同一套"行首修饰符"口径（两者一起决定容忍腿的射程）。
func leadingEnumerationMarker(s string) bool {
	rs := []rune(s)
	i := skipLeadingDecorations(rs)
	if i >= len(rs) {
		return false
	}
	_, _, ok := enumMarkerOf(rs[i])
	return ok
}

// checkEnumerationKeep 执行「枚举标记守恒」检查；不适用时返回 nil（调用方跳过、不记 Check）。
//
// 判定：
//   - missing 非空 ⇒ 不通过（少了一条）；
//   - duplicated 非空 ⇒ 不通过（同号顶替了两条，必然伴随某号丢失）；
//   - extra 非空但前两项都为空 ⇒ **通过**，只在 Detail 里留一行读数。
//
// 为什么 extra 不判死：译侧多出一个源侧没有的号，常见于模型把「1. 2. 3.」这类普通序号
// 也渲染成了 ①②③（或反过来），它不改变源侧信息的完整性；把它判死会让这条闸门
// 在正常排版差异上反复误杀（AGENTS §一·19「只砍模型多出来的」方向在这里刻意反用：
// 多出来的标记不承载源侧事实，缺/重才承载）。
//
// ★ 2026-12-04 C1：判定体仍然只有这一份，`applicable` 只是把"要不要检查"分了两档；
//
//	禁止为严格档复制一份判定（两处判定迟早对"重复算不算失败"给出不同答案）。
func checkEnumerationKeep(source, translation string, applicable func(string, map[int]int) bool) *Check {
	src := EnumerationMarkers(source)
	if !applicable(source, src) {
		return nil
	}
	missing, duplicated, extra := EnumerationAudit(source, translation)
	if len(missing) == 0 && len(duplicated) == 0 {
		c := &Check{Name: CheckEnumerationKeep, Pass: true}
		if len(extra) > 0 {
			c.Detail = "译侧多出标记（不判死）: " + joinEnumKeys(extra)
		}
		return c
	}
	var parts []string
	if len(missing) > 0 {
		parts = append(parts, "缺失: "+joinEnumKeys(missing))
	}
	if len(duplicated) > 0 {
		parts = append(parts, "重复: "+joinEnumKeys(duplicated))
	}
	if len(extra) > 0 {
		parts = append(parts, "多出: "+joinEnumKeys(extra))
	}
	return &Check{Name: CheckEnumerationKeep, Pass: false, Detail: strings.Join(parts, "；")}
}

// CheckEnumerationKeepStrict 段级「严格档」枚举标记守恒检查（交付判定，供文档门禁/救援腿共用）。
//
// 与 gate.RunWithTerms 第 14 项（宽松档）的差别只有适用性：本档把「源段以枚举标记开头」
// 也算作结构事实。判定体仍是同一个 checkEnumerationKeep，对外 Name 仍是 CheckEnumerationKeep
// （前端/词典不需要多一个键）。
func CheckEnumerationKeepStrict(source, translation string) *Check {
	return checkEnumerationKeep(source, translation, enumerationStrictApplicable)
}

// EnumerationLabels 把一段文本里的枚举标记渲染成稳定顺序的人读清单（`①, ②`）。
// 文档级 STR-04 的 Detail 用它，保证与历史日志 `枚举序号 源=[…] 译=[…]` 可对账。
func EnumerationLabels(s string) []string {
	m := EnumerationMarkers(s)
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	return labelsOf(keys)
}

// labelsOf 把编码键清单渲染成人读标记切片（保留给 EnumerationLabels 与 joinEnumKeys 共用）。
func labelsOf(keys []int) []string {
	labels := make([]string, 0, len(keys))
	for _, k := range keys {
		labels = append(labels, enumKeyLabel(k))
	}
	return labels
}

// EnumerationKeyLabel 把单个编码键还原成人读标记（供引擎侧确定性回贴使用）。
// 导出它的唯一理由是让"哪几个标记要补"这件事只在 gate 一处知道 rune 区间，
// 引擎不要为了拼 `④ ` 再抄一遍 U+2460 表（AGENTS §一·11 多把尺子）。
func EnumerationKeyLabel(key int) string { return enumKeyLabel(key) }

// LeadingEnumerationRun 返回一行**行首连续前缀**里的枚举标记（按出现顺序的编码键）。
//
// 判定口径：
//   - 跳过前置空白与列表/表格修饰符（`|`、`>`、`-`、`*`、`+`、`#`）；
//   - 从第一个有效字符起，必须连续是**同一族、序号逐个 +1** 的枚举标记；
//   - 标记之间允许夹空白（`① ② ③` 与 `①②③` 同解）；遇到非标记字符即停。
//
// 返回 nil 表示"行首不是枚举标记"。调用方（docgate_repair）另需自行确认
// "源行没有任何前缀之外的标记"——本函数只回答前缀是什么，不做全文审计。
func LeadingEnumerationRun(s string) []int {
	rs := []rune(s)
	i := skipLeadingDecorations(rs)
	var out []int
	lastFam, lastN := -1, 0
	for i < len(rs) {
		fam, n, ok := enumMarkerOf(rs[i])
		if !ok {
			break
		}
		if lastFam >= 0 && (fam != lastFam || n != lastN+1) {
			break // 换族或跳号：前缀到此为止，后续不算"连续"
		}
		out = append(out, enumKey(fam, n))
		lastFam, lastN = fam, n
		i++
		// 标记之间允许空白（`① ②`），但不允许其他字符
		for i < len(rs) && unicode.IsSpace(rs[i]) {
			i++
		}
	}
	return out
}

// skipLeadingDecorations 跳过行首空白与列表/表格修饰符，返回第一个有效字符下标。
// 这与 leadingEnumerationMarker / leadingDigitOrdinal 共用同一套"什么算行首"口径。
func skipLeadingDecorations(rs []rune) int {
	i := 0
	for i < len(rs) {
		r := rs[i]
		if unicode.IsSpace(r) || r == '|' || r == '>' || r == '-' || r == '*' || r == '+' || r == '#' {
			i++
			continue
		}
		break
	}
	return i
}

// joinEnumKeys 把编码键清单渲染成人读标记串（①, ② …）。
func joinEnumKeys(keys []int) string {
	return strings.Join(labelsOf(keys), ", ")
}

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
func EnumerationAudit(source, translation string) (missing, duplicated, extra []int) {
	src := EnumerationMarkers(source)
	tr := EnumerationMarkers(translation)
	for k, sc := range src {
		tc := tr[k]
		switch {
		case tc == 0:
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
func enumerationApplicable(src map[int]int) bool {
	for _, c := range enumerationFamilyTotal(src) {
		if c >= 2 {
			return true
		}
	}
	return false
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
func checkEnumerationKeep(source, translation string) *Check {
	src := EnumerationMarkers(source)
	if !enumerationApplicable(src) {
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

// joinEnumKeys 把编码键清单渲染成人读标记串（①, ② …）。
func joinEnumKeys(keys []int) string {
	labels := make([]string, 0, len(keys))
	for _, k := range keys {
		labels = append(labels, enumKeyLabel(k))
	}
	return strings.Join(labels, ", ")
}

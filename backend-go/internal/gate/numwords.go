// ============ numwords.go · 数字的语言词表（★ I2，2026-12-13 工单152）============
//
// 背景（现网假阳性）：源文 `1 个市场` → 译文 `one market`，旧判据只认阿拉伯数字，
// 于是 `one` 不算「1 还在」⇒ 判「数字保持（缺失: 1）」⇒ 走一轮白重译，重译仍判死。
//
// 修法只做**单向认领**：源文有阿拉伯数字、译文里没有对应数字，但存在该语言的高置信基数词 ⇒
// 视为「数字还在、写法变了」。方向不许反过来（译文多写一个 `one` 不因此免检），
// 也不许把词表扩到 `a`/`an`/`bir` 这类多义词——那种扩法会把真漏译一起放走。
//
// 缺语种（含 qa 的占位串 "_"、TM 预筛面）⇒ 立刻 false ⇒ 回到只比对阿拉伯数字的旧口径。
// 关档 `NUM_LANG_LEXICON=0|off|false` 同样回到旧口径（回滚 I2）。
// ========================================
package gate

import (
	"os"
	"strings"
)

// numWordsByLang 是「语言码 → (数字词 → 归一值)」。
//
// 只收 1..10 这一类**高置信**基数：它们在业务文本里几乎总是指数量，且拉丁词有词边界保护。
// 非拉丁语种（zh/ja/ko/ru）按子串匹配——那些文字的基数词本身就短，且没有大小写/词形变化干扰。
var numWordsByLang = map[string]map[string]float64{
	"en": {"one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10},
	"de": {"eins": 1, "zwei": 2, "drei": 3, "vier": 4, "fünf": 5, "sechs": 6, "sieben": 7, "acht": 8, "neun": 9, "zehn": 10},
	"fr": {"un": 1, "deux": 2, "trois": 3, "quatre": 4, "cinq": 5, "six": 6, "sept": 7, "huit": 8, "neuf": 9, "dix": 10},
	"es": {"uno": 1, "dos": 2, "tres": 3, "cuatro": 4, "cinco": 5, "seis": 6, "siete": 7, "ocho": 8, "nueve": 9, "diez": 10},
	"pt": {"um": 1, "dois": 2, "três": 3, "quatro": 4, "cinco": 5, "seis": 6, "sete": 7, "oito": 8, "nove": 9, "dez": 10},
	"ru": {"один": 1, "одна": 1, "два": 2, "две": 2, "три": 3, "четыре": 4, "пять": 5, "шесть": 6, "семь": 7, "восемь": 8, "девять": 9, "десять": 10},
	"zh": {"一": 1, "二": 2, "三": 3, "四": 4, "五": 5, "六": 6, "七": 7, "八": 8, "九": 9, "十": 10},
	"ja": {"一": 1, "二": 2, "三": 3, "四": 4, "五": 5, "六": 6, "七": 7, "八": 8, "九": 9, "十": 10},
	"ko": {"일": 1, "이": 2, "삼": 3, "사": 4, "오": 5, "육": 6, "칠": 7, "팔": 8, "구": 9, "십": 10},
}

// numWordLangEnabled 是 I2 的 kill-switch（默认开）。
// 关档后 numberWordPresent 立刻 false ⇒ 与改造前逐字节一致（只比对阿拉伯数字）。
func numWordLangEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("NUM_LANG_LEXICON"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// normalizeNumWordLang 把调用方的 lang 收成词表键。
// 只做小写 + 剥地域段（`zh-hant`/`zh_Hant` → `zh`）；词表外的值原样返回（查不到即缺语种）。
func normalizeNumWordLang(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	if i := strings.IndexAny(l, "-_"); i >= 0 {
		l = l[:i]
	}
	return l
}

// numberWordPresent 报告 text 里是否出现了 value 对应、且属于 lang 的数字词。
// 这是「数字还在、写法变了」的**唯一**认领口，调用方（missingNumbersLang）不再各写一份。
func numberWordPresent(text string, value float64, lang string) bool {
	// ★ 2026-12-16 方案 D1 摘线：数字词写法认领（one..ten 静态枚举）属"再补一条写法"的邪路，
	// 改由 engine 认领层（SEMANTIC CLAIM）接管；规则层只做确定性数值比对。
	// numWordsByLang 词表与 NUM_LANG_LEXICON 开关原样保留，仅此处返回值置 false ⇒
	// 调用点 number.go:554 的认领分支恒不生效。关档恢复时把 enabled 改回 numWordLangEnabled() 即可逐字节回退。
	enabled := false
	if !enabled || !numWordLangEnabled() {
		return false
	}
	words := numWordsByLang[normalizeNumWordLang(lang)]
	if len(words) == 0 {
		return false
	}
	for w, v := range words {
		if !numValuesEqual(v, value) {
			continue
		}
		if containsNumberWord(text, w) {
			return true
		}
	}
	return false
}

// containsNumberWord 判断 text 是否包含数字词 w。
// 拉丁词必须过**词边界**（与 AGENTS §18 那条「敏感词拉丁词条必须词边界」同一口径），
// 否则 `one` 会在 `money`/`stone` 里被命中，把真漏译放走；CJK/西里尔等按子串。
func containsNumberWord(text, w string) bool {
	if w == "" || text == "" {
		return false
	}
	if !isASCIIWord(w) {
		return strings.Contains(text, w)
	}
	for from := 0; from < len(text); {
		rel := strings.Index(text[from:], w)
		if rel < 0 {
			return false
		}
		s := from + rel
		e := s + len(w)
		leftOK := s == 0 || !isLatinWordByte(text[s-1])
		rightOK := e >= len(text) || !isLatinWordByte(text[e])
		if leftOK && rightOK {
			return true
		}
		from = s + 1
	}
	return false
}

// isASCIIWord 报告 w 是否只由 ASCII 字母组成（决定用词边界还是子串）。
func isASCIIWord(w string) bool {
	for i := 0; i < len(w); i++ {
		if !isASCIILetter(w[i]) {
			return false
		}
	}
	return true
}

// isLatinWordByte 是「拉丁词内字符」：字母/数字/下划线。
// 数字算词内是为了让 `one2` 不算命中 `one`（那种形态是标识符而不是数量词）。
func isLatinWordByte(c byte) bool {
	return isASCIILetter(c) || (c >= '0' && c <= '9') || c == '_'
}

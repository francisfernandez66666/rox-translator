// ============ number.go · 职责说明 ============
// 「数字保持」检查项的归一化比对实现（★ 2026-10-10 批次 ⑫）。
// 背景：旧判据把源文与译文各拆成数字串后做字符串精确等值，千分位（1,000 vs 1000）、
// 数量词换算（1.5 million vs 150万）、中文数字写法（3 steps vs 三步）全部误判为丢数字，
// 现网实证工单 T20261010132330UEM 重译 8 次仍判死后 rejected。
// 本文件提供：
//   - stripNumSeparators：剥千分位逗号/数字间空格（仅「数字+分隔符+恰好3位数字」形态）；
//   - suffixMultiplier：认领紧跟数字后的数量词词缀（万/亿/k/K/M/million/B/billion）；
//   - missingNumbers：主判据——返回源文有而译文（归一后）找不到的数字字面量清单；
//   - cnNumberReadings / containsCnNumber：中文数字「单向认领」（只放行「数字还在、写法变了」，
//     绝不放行「数字没了」——译文侧的阿拉伯数字仍必须能对回源文）。
//
// 检查项名称「数字保持」是对外可见文案，保持不变（常量 CheckNumberKeep）。
// ========================================
package gate

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// CheckNumberKeep 「数字保持」检查项名称（对外可见文案）。
// orchestrator 依赖该名字判定「数字类失败」走短重试（≤2 次），改名会连带打断那条链路。
const CheckNumberKeep = "数字保持"

// numSuffixMults 数量词词缀 → 基数乘子表。
// 顺序敏感：长词缀（million/billion）必须排在单字母（M/B）之前，否则 "1.5 million"
// 会先被 'M' 截断成 1.5×1e6 后残留 "illion"。中文词缀（万/亿）无需词边界保护。
//
// ★ 2026-11-21（上下文重译批收尾）补**目标语自身的量级词**：希伯来语文档把 `150–250 万`
// 正确译成 `1.5–2.5 מיליון` 时，旧表只认中文「万/亿」与英文 million/billion ⇒
// 判据拿 1500000 去比译文里的 1.5，报「数字保持（缺失: 150, 250）」——
// 数字一个没丢，错的是尺子的语种射程（同 AGENTS「两把尺子各有射程」那一族；
// 这条假警会进 `gate_warnings` 变成客户看到的「质检存疑」，代价是真漏译被淹掉）。
// 只收**整词**量级（千/百万/十亿/万亿）：缩写（тыс./млн/مليون? 实为整词）留给下一批按真样本补。
// ⚠️ 加词条前先跑 TestSuffixMultiplierShadowGuard：短词条排在长词条前面会让长词条永远匹配不到
// （ASCII 侧有词边界兜底，非 ASCII 侧没有——那一档只能靠表内的顺序）。
var numSuffixMults = []struct {
	suf  string
	mult float64
}{
	// 拉丁/英文（含法/西/葡/意/德/荷/波/土/印尼/越 的同源写法）
	{"million", 1e6}, {"Million", 1e6}, {"millions", 1e6},
	{"billion", 1e9}, {"Billion", 1e9},
	{"milliard", 1e9}, {"milliards", 1e9},
	{"milliarde", 1e9}, {"milliarden", 1e9},
	{"milione", 1e6}, {"milioni", 1e6},
	{"miliardo", 1e9}, {"miliardi", 1e9},
	{"miljoen", 1e6}, {"miljard", 1e9}, {"duizend", 1e3},
	{"milion", 1e6}, {"miliony", 1e6}, {"milionów", 1e6},
	{"miliard", 1e9}, {"miliardy", 1e9}, {"miliardów", 1e9},
	{"tysiąc", 1e3}, {"tysiące", 1e3}, {"tysięcy", 1e3},
	{"milyon", 1e6}, {"milyar", 1e9}, {"bin", 1e3},
	{"juta", 1e6}, {"miliar", 1e9}, {"ribu", 1e3},
	{"millón", 1e6}, {"millones", 1e6},
	{"milhão", 1e6}, {"milhões", 1e6}, {"bilhão", 1e9}, {"bilhões", 1e9},
	{"triệu", 1e6}, {"tỷ", 1e9}, {"tỉ", 1e9}, {"nghìn", 1e3}, {"ngàn", 1e3},
	{"mille", 1e3},
	// 中文/日文/韩文量级词
	{"万", 1e4}, {"億", 1e8}, {"兆", 1e12}, {"亿", 1e8},
	{"만", 1e4}, {"억", 1e8}, {"조", 1e12},
	// 俄语（词形随格变化，收三种主格/属格常见形）
	{"миллион", 1e6}, {"миллиона", 1e6}, {"миллионов", 1e6},
	{"миллиард", 1e9}, {"миллиарда", 1e9}, {"миллиардов", 1e9},
	{"тысяча", 1e3}, {"тысячи", 1e3}, {"тысяч", 1e3},
	// 阿拉伯语（单数/复数）
	{"مليون", 1e6}, {"ملايين", 1e6}, {"مليار", 1e9}, {"مليارات", 1e9},
	// 希伯来语
	{"מיליון", 1e6}, {"מיליונים", 1e6}, {"מיליארד", 1e9}, {"מיליארדים", 1e9},
	// ★ 2026-11-22 真值验收 tv8 的 L159：`25–50 万` → `250–500 אלף`（千）被判「数字保持（缺失: 25, 50）」。
	//   与上面「目标语量级词」同一条修法，漏的是「千」这一档：缺 `אלף` 时判据拿 250 去比 25，
	//   差一个量级 ⇒ 报缺失。数字一个没丢，错的是尺子的语种射程；
	//   代价是这条假警会写进 gate_warnings 变成客户看到的「质检存疑」，把同批真漏译淹掉。
	//   复数形 `אלפים` 与单数同乘子，放前面只为可读性（遮蔽守卫只在乘子不同时才判红）。
	{"אלפים", 1e3}, {"אלף", 1e3},
	// 单字母缩写放最后（必须晚于上面的整词）
	{"k", 1e3}, {"K", 1e3}, {"M", 1e6}, {"B", 1e9},
	// 「mil」=西/葡「千」：必须排在 milione/miliard/milion/milhar 之后，
	// 否则 "1 milione" 会被截成 "1 mil"（ASCII 词边界会兜住字母尾巴，但非 ASCII 词不会）。
	{"mil", 1e3},
}

// cnNumChars 中文数字字符全集（含 〇 与「两」变体），供边界判定用：
// 认领命中时要求读法两侧不紧邻其他中文数字字符，防止「三」误命中「十三」「三百」。
const cnNumChars = "零〇一二两三四五六七八九十百千万点"

// cnDigits 中文数字单字表（下标即数值）。★ 必须经 cnDigitRunes 按字节下标取 rune——
// 直接对多字节 UTF-8 字符串做下标索引会切出半个字符。
const cnDigits = "零一二三四五六七八九"

// cnDigitRunes cnDigits 的 rune 展开（启动期一次），供中文数字读写两侧按**下标=数值**安全取值，
// 避免任何调用方再对多字节字符串做字节下标索引（半个字符事故的唯一机械防线）。
var cnDigitRunes = []rune(cnDigits)

// reThousandSep 千分位形态：数字 + （逗号或空格）+ 恰好 3 位数字 + 后面不再是数字。
// 刻意要求「恰好 3 位」：避免把 "3 5"（空格分隔的并列数字）或 "2026,10,10"（日期）
// 误剥成一个大数——那会把旧判据下合法的译文打成假丢数字。
// 说明：Go 的 RE2 不支持 (?!) 前瞻，故第 3 组用 ([^0-9]|$) 捕获尾随字符并在替换里原样保留。
var reThousandSep = regexp.MustCompile(`([0-9])(?:[,,] ?| )([0-9]{3})([^0-9]|$)`)

// stripNumSeparators 剥除千分位分隔符（"1,000"→"1000"、"1 500 000"→"1500000"）。
// 循环应用直到稳定：'1,500,000' 第一遍剥成 '1500,000'，第二遍剥成 '1500000'。
// 纯函数：空串/无分隔符/纯符号原样返回，不 panic。
func stripNumSeparators(s string) string {
	for {
		next := reThousandSep.ReplaceAllString(s, "${1}${2}${3}")
		if next == s {
			return next
		}
		s = next
	}
}

// stripMarkdownNumberEscapes 去掉 Markdown 反斜杠转义（`2\.1`→`2.1`、`99\.5%`→`99.5%`）。
//
// 为什么必须做（2026-11-21 tv7 真值实测）：交付源件的标题常写成 `**2\.1 组件**`
// （点被转义，免得被当成有序列表），而译文通常写 `2.1`。不归一就会把同一个数拆成
// `2` 与 `1` 两个数去比 `2.1` ⇒ **每个小节标题都报一次**「数字保持（缺失: 2, 1）」。
// 现网同一份文档里 2.1／3.5／3.6 三条同时命中，客户看到的是满屏「质检存疑」。
//
// 只丢反斜杠本身、保留被转义的字符；不动任何非转义内容（纯归一，不参与出栈）。
func stripMarkdownNumberEscapes(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case '.', ',', '-', '~', '%':
				continue // 丢掉反斜杠，下一轮原样保留被转义的字符
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// suffixMultiplier 识别紧跟在数字后面的数量词词缀并返回应乘回的基数（无词缀返回 1）。
// 只处理「跟在数字后面」的词缀（允许一个空白间隔），不做跨词猜测：
// 拉丁词缀后若紧跟字母（km / MB / Millions）视为普通单词不认领，
// 避免 "5 km" 被当成 5000、"3MB" 被当成 3e6。
func suffixMultiplier(rest string) float64 {
	_, mult := suffixEntry(rest)
	return mult
}

// suffixEntry 与 suffixMultiplier 同一把尺子，额外返回**命中的词面**（无词缀返回空串）。
//
// 为什么要有词面：上下文重译要把「源文写的 `300 万` 必须写成 3000000」原样告诉模型，
// 光有乘子拼不出那句话；而另写一份"找词缀"的实现就是第二把尺子
// （AGENTS §一·11——两处对「万」的识别迟早分叉，症状是提示词里的换算值与判据不一致）。
func suffixEntry(rest string) (string, float64) {
	r := strings.TrimLeft(rest, " \t")
	for _, e := range numSuffixMults {
		if !strings.HasPrefix(r, e.suf) {
			continue
		}
		// 拉丁词缀（ASCII 首字母）需要词边界保护：词缀后紧跟字母＝更长的英文单词。
		if e.suf[0] < 0x80 {
			tail := r[len(e.suf):]
			if tail != "" {
				if c := tail[0]; c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
					continue
				}
			}
		}
		return e.suf, e.mult
	}
	return "", 1
}

// numRangeSeps 数值区间的连接符（半角/全角/波浪/中文「至」）。
// 中文量级词在区间里**只写在末端**（"45–80 万"＝45万–80万），单独看第一个数会读成 45。
const numRangeSeps = "-–—－~～至"

// rangeSuffixMultiplier 识别「区间 + 共用数量词」形态并返回该数量词的基数（无则返回 1）。
//
// ★ 2026-11-21 真值验收暴露的假警：源文 `45–80 万`（表格 cell）被模型正确译成
// `450,000–800,000` 时，旧判据只给**第二个**数字乘 1e4（第一个数后面紧跟的是区间符，不是「万」），
// 于是拿 45 去比 450000 ⇒ 报「数字保持（缺失: 45, 80）」——数字其实一个没丢，错的是尺子。
// 判据方向：区间内所有数字共用末端那一个量级词（中文/英文都是这个读法）。
func rangeSuffixMultiplier(srcNorm string, end int) float64 {
	m, _, _ := rangeSuffixInfo(srcNorm, end)
	return m
}

// rangeSuffixInfo 与 rangeSuffixMultiplier 同口径，额外给出**区间右端的数值**（含它自己的量级词）
// 与**命中的词面**（供上下文重译把换算说给模型听，见 suffixEntry 的说明）。
func rangeSuffixInfo(srcNorm string, end int) (mult float64, rightVal float64, word string) {
	i := end
	// 允许数字与区间符之间有空格
	for i < len(srcNorm) && (srcNorm[i] == ' ' || srcNorm[i] == '\t') {
		i++
	}
	if i >= len(srcNorm) {
		return 1, 0, ""
	}
	// ★ 必须按 rune 解码，不能拿单字节转 rune：区间符（–—～至）是多字节字符，
	//   按字节取会把首字节当 rune，`ContainsRune` 永远判不中（本批首跑真踩）。
	r, size := utf8.DecodeRuneInString(srcNorm[i:])
	if !strings.ContainsRune(numRangeSeps, r) {
		return 1, 0, ""
	}
	i += size
	// 跳过区间符后的空格
	for i < len(srcNorm) && (srcNorm[i] == ' ' || srcNorm[i] == '\t') {
		i++
	}
	// 区间右端必须还是一个数字（否则不是数值区间，如 "2026-11" 这类日期已在 reNumbers 之外）
	start := i
	for i < len(srcNorm) && (srcNorm[i] >= '0' && srcNorm[i] <= '9' || srcNorm[i] == '.' || srcNorm[i] == ',') {
		i++
	}
	if i == start {
		return 1, 0, ""
	}
	rv, err := strconv.ParseFloat(srcNorm[start:i], 64)
	if err != nil {
		return 1, 0, ""
	}
	w, m := suffixEntry(srcNorm[i:])
	return m, rv * m, w
}

// plausibleRangeLeft 「区间共用末端量级词」这条规则的合理性检查。
//
// ★ 2026-11-21 tv7 真值实测抓到的第二种假警：译文把区间**混着写**——
// `65–120 万` 译成 `650,000–1.2 מיליון`（左端写全、右端带量级词）。
// 此时若照旧把右端的 1e6 乘到左端 65 上，得到 6.5e11，于是 65 万判「缺失」。
// 判据：乘完之后必须与右端处在同一量级（十分之一到十倍之间）才算"共用末端量级词"；
// 否则说明左端本来就是写全的，不该再乘。
//
// 这条不会放过「真丢量级」：`45–80 万` 对 `45–80` 时右端无数级词（mult=1）⇒ 规则根本不适用，
// 460 万 vs 80 仍然判缺失（见 TestNumberKeepRangeSharedSuffix 的 fail 腿）。
func plausibleRangeLeft(v, mult, rightVal float64) bool {
	if mult == 1 || rightVal <= 0 {
		return false
	}
	cand := v * mult
	return cand <= rightVal*10 && cand >= rightVal/10
}

// extractNumValues 从（已剥千分位的）文本中抽取全部数字的数值。
// 每个数字先按字面解析为浮点，再乘上其后紧跟的数量词基数（"150万"→150×1e4）；
// 区间形态（"45–80 万"）里所有数字共用区间末端那一个基数（见 rangeSuffixMultiplier）。
// 解析失败的 token（理论上是畸形小数）直接跳过，不参与比对。
func extractNumValues(s string) []float64 {
	locs := reNumbers.FindAllStringIndex(s, -1)
	vals := make([]float64, 0, len(locs))
	for _, loc := range locs {
		// ★ I1（2026-12-13 工单152）：`B2B`/`H100`/`COVID-19`/`ISO9001` 里的数字是标识符的一部分，
		// 不是可翻译的数值；不跳过它就会让 `B 端 → B2B` 被判成「多出一个 2」。
		if numLitTouchesLatin(s, loc) {
			continue
		}
		v, err := strconv.ParseFloat(s[loc[0]:loc[1]], 64)
		if err != nil {
			continue // 畸形字面量跳过，不 panic
		}
		mult := suffixMultiplier(s[loc[1]:])
		if mult == 1 {
			// 第一个数后面跟的是区间符 ⇒ 取区间末端的量级词（仅在量级对得上时才共用，见 plausibleRangeLeft）
			if rm, right, _ := rangeSuffixInfo(s, loc[1]); plausibleRangeLeft(v, rm, right) {
				mult = rm
			}
		}
		vals = append(vals, v*mult)
	}
	return vals
}

// numValuesEqual 两个归一值是否相等（数字保持与双向审计共用的一把尺子）。
// 容差取相对 1e-12（数量词乘法的浮点舍入误差量级 ≈1e-16，留 4 个数量级余量），
// 既放行 "1.5 million" vs 1500000 的乘法抖动，又不会把 2000000001 误认成 2e9。
func numValuesEqual(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	scale := b
	if a > scale {
		scale = a
	}
	tol := scale * 1e-12
	if tol < 1e-9 {
		tol = 1e-9 // 极小值下的绝对下限，防 0.3*1e4 一类抖动漏放
	}
	return d <= tol
}

// numValueIn 判断 vals 中是否存在与 v 数值相等的元素（薄委托 numValuesEqual）。
func numValueIn(vals []float64, v float64) bool {
	for _, x := range vals {
		if numValuesEqual(x, v) {
			return true
		}
	}
	return false
}

// isASCIILetter 报告 c 是否 ASCII 字母（标识符边界检查用）。
func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// identNumSymmetricEnabled 标识符内数字的「两侧对称」判据开关（默认开）。
// `IDENT_NUM_SYMMETRIC=0` ⇒ 回到工单152 的 `||` 判定（逐字节回退）。
// 纯 env 形态：gate 是 translationqa/qa/engine 共用的基础包，无 store 依赖。
func identNumSymmetricEnabled() bool {
	v := strings.TrimSpace(os.Getenv("IDENT_NUM_SYMMETRIC"))
	switch strings.ToLower(v) {
	case "0", "off", "false":
		return false
	}
	return true
}

// numLitTouchesLatin 报告数字字面量 s[loc[0]:loc[1]] 是否**粘连**在拉丁标识符里。
//
// ★ I1（2026-12-13 工单152）：`B2B`、`H100`、`ISO9001`、`COVID-19` 里的数字是标识符的一部分，
// 不是可翻译的数值。旧判据把它们当数字：`B 端 → B2B` 被判「多出一个 2」（现网假阳性）。
//
// ★ 工单153 B 条（约束 1，通用判据）：从「任一侧粘连即排除」（`||`）改为「**两侧同时被字母包裹才排除**」（`&&`）。
// 旧 `||` 把 `16-Language`（"16 语言助手"的合法英译，左侧是空格、右侧跨 `-` 是 L）的 16
// 当标识符内数字剔除，源侧 `16 语言` 却保留 ⇒ 假「数字缺失 16」（工单153 #2）。
// `&&` 下 `B2B` 的 2（左 B 右 B）仍排除；`16-Language`/`COVID-19`/`H100` 这类
// 「只一侧粘字母」的数值重新参与守恒比对——源译同形时差集仍为 0，不会制造假阳性。
// 刻意不枚举任何「已知前缀白名单」（H100/ISO9001 等），那等于针对性补丁，违反约束 1。
//
// 跨 `-`/`_` 仍保留（标识符内部连接符）；`150万`、`45–80`（en dash 多字节）、`4.8`、
// `5-10`（纯数字区间左邻是数字）左右都不是字母，行为逐字不变。
func numLitTouchesLatin(s string, loc []int) bool {
	before := latinGluedBefore(s, loc[0])
	after := latinGluedAfter(s, loc[1])
	if identNumSymmetricEnabled() {
		return before && after
	}
	return before || after // 关档：工单152 原判定
}

// latinGluedBefore 从 i 往左看：跳过连续的 `-`/`_`，第一个非连接符若是 ASCII 字母则判粘连。
func latinGluedBefore(s string, i int) bool {
	for j := i - 1; j >= 0; j-- {
		c := s[j]
		if c == '-' || c == '_' {
			continue
		}
		return isASCIILetter(c)
	}
	return false
}

// latinGluedAfter 从 i 往右看，规则同 latinGluedBefore。
func latinGluedAfter(s string, i int) bool {
	for j := i; j < len(s); j++ {
		c := s[j]
		if c == '-' || c == '_' {
			continue
		}
		return isASCIILetter(c)
	}
	return false
}

// cnIntRead 0..9999 整数的常规中文读法（"15"→十五、"23"→二十三、"2026"→二千零二十六）。
// 刻意不做完整进位乘法（≥10000 不产出读法，交由数量词乘子那条腿比对）。
func cnIntRead(n int) string {
	if n == 0 {
		return "零"
	}
	var b strings.Builder
	th := n / 1000
	rem := n % 1000
	if th > 0 {
		b.WriteRune(cnDigitRunes[th])
		b.WriteString("千")
	}
	hu := rem / 100
	rem %= 100
	if hu > 0 {
		b.WriteRune(cnDigitRunes[hu])
		b.WriteString("百")
	}
	// 跳位补零：千位后直接进十/个位（2026→二千零二十六）、百位后直接进个位（105→一百零五）。
	if th > 0 && hu == 0 && rem > 0 {
		b.WriteString("零")
	}
	te := rem / 10
	un := rem % 10
	if te > 0 {
		// 独立 10~19 省略「一」（十五，不写一十五）；百/千之后的十位按正式读法带「一」（一百一十）。
		if te > 1 || th > 0 || hu > 0 {
			b.WriteRune(cnDigitRunes[te])
		}
		b.WriteString("十")
	} else if un > 0 && hu > 0 {
		b.WriteString("零") // 105 → 一百零五
	}
	if un > 0 {
		b.WriteRune(cnDigitRunes[un])
	}
	return b.String()
}

// cnIntReadings 返回整数的中文读法候选（含「两」变体：二千/二百 位置口语读两千/两百，
// 数值 2 另收独立的「两」）。调用方对全部候选逐一尝试命中，任一命中即认领。
func cnIntReadings(n int) []string {
	if n < 0 || n > 9999 {
		return nil
	}
	r := cnIntRead(n)
	out := []string{r}
	if v := strings.Replace(r, "二千", "两千", 1); v != r {
		out = append(out, v)
	}
	if v := strings.Replace(r, "二百", "两百", 1); v != r {
		out = append(out, v)
	}
	if n == 2 {
		out = append(out, "两")
	}
	return out
}

// cnNumberReadings 把数字字面量（整数或小数，整数部分 ≤9999）转成中文读法候选。
// 小数按「点+逐位」读（1.5→一点五）。超出射程（整数部分 >9999）返回 nil——
// 那类数字正常写法就是阿拉伯数字，中文认领不适用。
func cnNumberReadings(lit string) []string {
	intPart, frac := lit, ""
	if i := strings.IndexByte(lit, '.'); i >= 0 {
		intPart, frac = lit[:i], lit[i+1:]
	}
	n, err := strconv.Atoi(intPart)
	if err != nil || n > 9999 || n < 0 {
		return nil
	}
	ints := cnIntReadings(n)
	if frac == "" {
		return ints
	}
	outs := make([]string, 0, len(ints))
	for _, base := range ints {
		var b strings.Builder
		b.WriteString(base)
		b.WriteString("点")
		for _, d := range []byte(frac) {
			if d < '0' || d > '9' {
				return nil // 畸形小数部分不认领
			}
			b.WriteRune(cnDigitRunes[d-'0'])
		}
		outs = append(outs, b.String())
	}
	return outs
}

// containsCnNumber 判断译文是否包含读法 reading，且命中处两侧不紧邻其他中文数字字符。
// 边界判定是防误放行的关键：源文 3 的读法「三」不得命中译文里的「十三」「三百」，
// 源文 20 的读法「二十」不得命中「二十三」——那等于放行了数字被改动。
func containsCnNumber(tr, reading string) bool {
	if reading == "" {
		return false
	}
	runes := []rune(tr)
	pat := []rune(reading)
	for i := 0; i+len(pat) <= len(runes); i++ {
		if string(runes[i:i+len(pat)]) != reading {
			continue
		}
		if i > 0 && strings.ContainsRune(cnNumChars, runes[i-1]) {
			continue // 左邻是数字字符：这是更长数字的一部分
		}
		if i+len(pat) < len(runes) && strings.ContainsRune(cnNumChars, runes[i+len(pat)]) {
			continue // 右邻是数字字符：同上
		}
		return true
	}
	return false
}

// NumbersPreserved 报告 source 里的数字（含量级词换算）是否在 translation 里全都找得到。
//
// ★ 2026-11-21 新增的唯一理由：engine 侧判「纯数量表达的纯数值译文是否可用」需要同一把尺子，
// 而 missingNumbers 是本包私有。这里只做**薄委托**，不另写一套比对——
// 「数字保持」的判据永远只有 missingNumbers 一处（同 §一·11「三把尺子」那条纪律）。
func NumbersPreserved(source, translation string) bool {
	return len(missingNumbers(source, translation)) == 0
}

// missingNumbers 「数字保持」主判据（纯函数）：返回源文有、译文（归一后）找不到的
// 数字字面量清单（去重、按源文出现序）。比对三步：
//  1. 两侧同形态归一（剥千分位）后按「数值+数量词乘子」等值比对（"1,000"≡"1000"≡"1000.0"，
//     "150万"≡"1,500,000"≡"1.5 million"）；
//  2. 数值比对不中时做中文数字单向认领（"3 steps"→"三步"）；
//  3. 仍不中才计入缺失。方向刻意单向：译文多出的数字不检查（保持旧语义），
//     译文侧的阿拉伯数字必须能对回源文。
//
// missingNumbers 是 missingNumbersLang 的旧口径包装（lang="" ⇒ 只比对阿拉伯数字）。
// 保留它是为了 NumbersPreserved（engine 侧多个无语种读点）行为逐字节不变。
func missingNumbers(source, translation string) []string {
	return missingNumbersLang(source, translation, "")
}

// missingNumbersLang 是「数字保持」主判据的带语种版本（★ I2）。
// 与 missingNumbers 的唯一区别：阿拉伯数字比对不上时，再问一次目标语的数字词表
// （`1 个市场 → one market`）。缺语种 ⇒ numberWordPresent 立刻返回 false，行为回到旧口径。
func missingNumbersLang(source, translation, lang string) []string {
	// ★ 先剥 Markdown 转义再剥千分位：`2\.1` 与 `2.1` 必须视为同一个数（见 stripMarkdownNumberEscapes）。
	srcNorm := stripNumSeparators(stripMarkdownNumberEscapes(source))
	trVals := extractNumValues(stripNumSeparators(stripMarkdownNumberEscapes(translation)))
	locs := reNumbers.FindAllStringIndex(srcNorm, -1)
	var missing []string
	seen := map[string]bool{}
	for _, loc := range locs {
		// ★ I1：`B2B`/`H100`/`COVID-19`/`ISO9001` 里的数字不是可翻译数值，不判缺失。
		if numLitTouchesLatin(srcNorm, loc) {
			continue
		}
		lit := srcNorm[loc[0]:loc[1]]
		if seen[lit] {
			continue
		}
		v, err := strconv.ParseFloat(lit, 64)
		if err != nil {
			continue // 畸形字面量不参与判定，也不计入缺失
		}
		mult := suffixMultiplier(srcNorm[loc[1]:])
		if mult == 1 {
			// 区间形态（"45–80 万"）：第一个数后面跟的是区间符，量级词在区间末端。
			// 只在量级对得上时共用（混写形态 `650,000–1.2 מיליון` 左端已写全，不该再乘）。
			if rm, right, _ := rangeSuffixInfo(srcNorm, loc[1]); plausibleRangeLeft(v, rm, right) {
				mult = rm
			}
		}
		if numValueIn(trVals, v*mult) {
			continue
		}
		// 中文数字单向认领：只放行「数字还在、写法变了」；对原文（未剥分隔符形态）检索，
		// 千分位剥除不影响中文数字。
		found := false
		for _, rd := range cnNumberReadings(lit) {
			if containsCnNumber(translation, rd) {
				found = true
				break
			}
		}
		// ★ I2：目标语数字词认领（`1 个市场 → one market`）。同样只放行「数字还在、写法变了」，
		// 缺语种/关档/词表外的值一律 false ⇒ 严格回到旧口径。
		if !found && numberWordPresent(translation, v*mult, lang) {
			found = true
		}
		if !found {
			missing = append(missing, lit)
			seen[lit] = true
		}
	}
	return missing
}

// NumberExpectation 源文一个数字的**归一化目标值**（供上下文重译把"该写成什么"说给模型听）。
type NumberExpectation struct {
	Source string  // 源文写法（数字字面量 + 量级词，已剥千分位与反斜杠转义）
	Value  float64 // 换算后的绝对值（"300 万" → 3000000）
}

// NumberExpectations 返回源文中**需要换算量级**的数字目标值（去重、按源文出现序）。
//
// ★ 2026-11-22 第九轮真值复跑（tv9）实证：`年费 300 万+` 被交付成 `300 שנק' ומעלה`
// （量级整个丢了）。产品闸门判出来了、这一段也确实进了上下文重译（reason=数字保持），
// 但提示词里只有**通用示例**（"300 万+ means 3,000,000+"），模型照旧写 300。
// 这一族的修法不是再加一道闸（判据已经判对），而是把**这一段的换算结果**直接给它：
// 「"300 万" 必须写成 3000000」比"万 是 10000 倍"近得多。
//
// 只收 mult != 1 的那些：普通数字（"40"、"2.1"）写出来就是它自己，列进去只是噪音，
// 而提示词越长越容易把纯翻译模型带偏（同 segmentContextNote 头注第 3 条）。
//
// ⚠️ 归一化必须与 missingNumbers **同一套**（reNumbers／suffixEntry／rangeSuffixInfo／
// plausibleRangeLeft）：这里给出的目标值与判据要求的值永远相等，否则提示词会教模型写一个
// 判据仍然判缺失的数——那是比不提示更坏的一族（AGENTS §一·11「多把尺子」）。
func NumberExpectations(source string) []NumberExpectation {
	srcNorm := stripNumSeparators(stripMarkdownNumberEscapes(source))
	locs := reNumbers.FindAllStringIndex(srcNorm, -1)
	out := make([]NumberExpectation, 0, len(locs))
	seen := make(map[string]bool, len(locs))
	for _, loc := range locs {
		lit := srcNorm[loc[0]:loc[1]]
		if seen[lit] {
			continue
		}
		v, err := strconv.ParseFloat(lit, 64)
		if err != nil {
			continue // 畸形字面量不参与（与 missingNumbers 同口径）
		}
		word, mult := suffixEntry(srcNorm[loc[1]:])
		if mult == 1 {
			// 区间形态：左端数字的量级词写在右端（与 missingNumbers 同一条规则、同一个合理性检查）。
			if rm, right, rw := rangeSuffixInfo(srcNorm, loc[1]); plausibleRangeLeft(v, rm, right) {
				mult, word = rm, rw
			}
		}
		seen[lit] = true
		if mult == 1 {
			continue // 无需换算的数字不列（噪音）
		}
		src := lit
		if word != "" {
			src = lit + " " + word
		}
		out = append(out, NumberExpectation{Source: src, Value: v * mult})
	}
	return out
}

// NumberAudit 双向数字审计（★ 2026-11-29 批 S2「数字单尺」）。
//
// 这是全仓「数字是否一致」的**唯一判据出口**：`missingNumbers` 只回答「源有译无」，
// 而 qa 的文本工单质检还需要「译有源无」这一侧。旧形态是 qa 自己拿 `numRe` 排序后做
// **字符串精确比对**，于是同一个数换个写法（`65–120 万` vs `650,000–1,200,000`）就被判成
// 「数字不一致」→ 写进 `quality_flagged` 并让 `ScreenPair` 扣 40 分（连带污染 TM 写入预筛）。
// 现在两侧都走这里：归一值多重集比对，量级词/千分位/Markdown 转义/区间共用词全部同一套。
//
// 返回：
//   - missing：源文有而译文（归一后）找不到的字面量（去重、按源文出现序，直接复用 missingNumbers）；
//   - extra：译文有而源文对不上的字面量（去重、按译文出现序）。
//
// 判定方向（与 qa 的历史语义一致，调用方据此分档）：
//   - missing 非空 ⇒ 一律 error；
//   - extra 非空 ⇒ 由调用方判是否「从 1 开始的连续枚举序号」（那类降级 warning），其余 error。
//
// fail-soft：解析失败的畸形字面量跳过、不参与比对（既不判缺失也不判多出）。
//
// ★ I2（2026-12-13 工单152）：本函数保留 lang="" 的旧口径（只比对阿拉伯数字），
// 内部薄委托 NumberAuditLang。`NumberPairUsable` 与 TM 预筛面刻意继续走它，理由见 NumberAuditLang。
func NumberAudit(source, translation string) (missing, extra []string) {
	return NumberAuditLang(source, translation, "")
}

// NumberAuditLang 是 NumberAudit 的「带目标语言」版本（★ I2）。
//
// 唯一增量：源文的阿拉伯数字在译文里找不到时，再按 `numwords.go` 的语言数字词表认领一次
// （`1 个市场 → one market` 不再被判「缺失 1」）。方向仍是单向（只放行「数字还在、写法变了」），
// 不新增误杀：词表只收高置信基数，缺语种（含 qa 的占位串 "_"）自动退回只比对阿拉伯数字。
//
// 射程按调用点逐个定档（不是漏改）：
//   - 有真实目标语的：translationqa 文档门禁三处、qa.checkOne、engine 的两处上下文重译；
//   - `NumberPairUsable(src,tr)` **保持两参**：它是 TM 写回自锁 + instruction_echo 的可用性判据，
//     方向是 fail-open，拿不到 lang 时按旧口径最安全。
func NumberAuditLang(source, translation, lang string) (missing, extra []string) {
	missing = missingNumbersLang(source, translation, lang)

	// extra 侧：译文数字按归一值**多重集**匹配源文（同一个值出现几次就只能认领几次）。
	// 必须走与 missingNumbers 完全相同的归一管线（剥转义 → 剥千分位 → 量级词 → 区间共用词），
	// 否则「1,200,000 有源 120 万」会被判成多出一个数（AGENTS §一·11 两把尺子）。
	srcVals := extractNumValues(stripNumSeparators(stripMarkdownNumberEscapes(source)))
	trNorm := stripNumSeparators(stripMarkdownNumberEscapes(translation))
	used := make([]bool, len(srcVals))
	seen := map[string]bool{}
	for _, loc := range reNumbers.FindAllStringIndex(trNorm, -1) {
		// ★ I1：标识符内数字（`B2B`/`H100`）不参与 extra 判定，理由同 extractNumValues。
		if numLitTouchesLatin(trNorm, loc) {
			continue
		}
		lit := trNorm[loc[0]:loc[1]]
		v, err := strconv.ParseFloat(lit, 64)
		if err != nil {
			continue // 畸形字面量不参与判定
		}
		mult := suffixMultiplier(trNorm[loc[1]:])
		if mult == 1 {
			if rm, right, _ := rangeSuffixInfo(trNorm, loc[1]); plausibleRangeLeft(v, rm, right) {
				mult = rm
			}
		}
		val := v * mult
		matched := false
		for i, sv := range srcVals {
			if used[i] || !numValuesEqual(sv, val) {
				continue
			}
			used[i] = true
			matched = true
			break
		}
		if matched || seen[lit] {
			continue
		}
		seen[lit] = true
		extra = append(extra, lit)
	}
	return missing, extra
}

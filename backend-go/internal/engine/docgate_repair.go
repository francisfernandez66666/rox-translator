// ============ docgate_repair.go · 职责说明 ============
// 文档门禁「先修、再回退、最后才拒」的确定性修复腿（★ 2026-12-04 C3）。
//
// 背景（现网工单 T20261202163403KCP）：文档级 STR-04 报「枚举序号 源=[④] 译=[]」，
// 整单被驳回、客户一份成品都没拿到。而这一处**是确定性可修的**——译行只是把行首的
// `④` 丢了，补回去就能交付。旧形态只有"发现"没有"处置"，于是把一次排版级小事升级成
// 整单失败（同 AGENTS §19「回落原文＋点名」方向：能交付就不要整单拒）。
//
// 本文件只解决一件事：把「源行标记全在行首连续前缀、译行少了一个」这一形态
// 用纯字符串操作修好，并把修不了的行**按原文交付**（不猜位置、不给空行）。
// 它刻意不做的事：
//   - 不修「源行标记分散在行中」（`① 需求 ② 线索`）——位置不可知，猜错比丢更坏；
//   - 不修「译侧已有重号/多号」——哪个才是真的不可知；
//   - 不修「译行为空」——那是未译出，归 A/B 的救援腿。
//
// 调用点唯一：engine/gates.go 的文档门禁块。纯函数、无 IO、可单测。
// ========================================
package engine

import (
	"strings"

	"translator/internal/gate"
	"translator/internal/translationqa"
)

// repairEnumerationLines 对文档级枚举序号命中做**确定性**修复。
//
// 参数 srcLines/trLines 必须按段一一对应（行数不等时整段不修：那是 STR-01 的射程）。
// 返回：
//   - out：修复后的译文行（与 trLines 等长；未改动的行原样复制）；
//   - fixed：真正补上标记的行数；
//   - unfixable：无法确定性修复、需要按原文交付的**下标**（0 基，对应 trLines）。
//
// 规则（每条都有对应单测与反证）：
//  1. 源行标记**全部**位于行首连续前缀且同族连号 ⇒ 把译侧缺的标记按源序补在译行开头。
//     若译行已用**同序号纯数字行首**表达了该序号（§2.5 B 的容忍腿），`EnumerationAudit`
//     不会把它算进 missing，因此这里天然不会补出 `4. ④` 这种双序号。
//  2. 源行有标记**分散在行中** ⇒ unfixable（不猜位置）。
//  3. 译侧已有重号/多号 ⇒ unfixable（不判断哪个是真的）。
//  4. 译文为空 ⇒ 不算修复也不算 unfixable（归未译出救援腿，避免原因码指错）。
func repairEnumerationLines(srcLines, trLines []string) (out []string, fixed int, unfixable []int) {
	if len(srcLines) == 0 || len(srcLines) != len(trLines) {
		return nil, 0, nil
	}
	out = make([]string, len(trLines))
	copy(out, trLines)
	for i := range srcLines {
		src, tr := srcLines[i], trLines[i]
		if strings.TrimSpace(tr) == "" {
			continue // 规则 4：未译出，不在此处处置
		}
		missing, duplicated, _ := gate.EnumerationAudit(src, tr)
		if len(duplicated) > 0 {
			unfixable = append(unfixable, i) // 规则 3
			continue
		}
		if len(missing) == 0 {
			continue
		}
		// 规则 2：源侧标记必须**全部**落在行首连续前缀里。
		// 「前缀里的标记数」与「源行标记总数」不等 ⇒ 有标记分散在行中 ⇒ 不猜位置。
		prefix := gate.LeadingEnumerationRun(src)
		if len(prefix) == 0 || countMarkers(src) != len(prefix) {
			unfixable = append(unfixable, i)
			continue
		}
		// 按源序挑出缺失的标记（missing 已排除容忍档）。
		// 若 missing 里有前缀之外的键，说明形态与上面的判断矛盾，宁可判 unfixable。
		add := make([]string, 0, len(missing))
		for _, key := range prefix {
			for _, m := range missing {
				if m == key {
					add = append(add, gate.EnumerationKeyLabel(key))
					break
				}
			}
		}
		if len(add) != len(missing) {
			unfixable = append(unfixable, i)
			continue
		}
		out[i] = insertAfterLeadingDecorations(tr, strings.Join(add, "")+" ")
		fixed++
	}
	return out, fixed, unfixable
}

// repairHeadingNumbers 对文档级 STR-03「章节编号缺失」做**确定性**回贴（工单 EE8 B2）。
//
// 与 repairEnumerationLines 同构：仅处理"源行有编号、译行是标题但编号被丢"这一种
// 位置已知、可纯字符串补回的形态；补不回去的按原文交付并点名，不猜位置、不给空行。
//
// 参数 srcLines/trLines 必须按段一一对应（行数不等整段不修，那是 STR-01 的射程）。
// 返回 out/fixed/unfixable（下标 0 基，对应 trLines）语义与 repairEnumerationLines 一致。
//
// 规则（每条都有对应单测，含致命交叉锁）：
//  1. 译行为空 ⇒ 不修不判（归未译出救援腿，避免原因码指错）；
//  2. SourceFragmented(src) 为真 ⇒ 跳过（改法三已归档 SA-FRAG，不把畸形当合法编号）；
//  3. 源行无编号 / 译行已带该编号 ⇒ 跳过（TranslationHasHeadingNumber 内部剥 `*` 与 `\`，
//     已带 `**3\.6 X**` 也算带，绝不重复回贴）；
//  4. 译行不是标题行 ⇒ unfixable（不能把编号插进正文行，位置不可知）；
//  5. 回贴用 HeadingNumberRaw 的 **raw token**（含 `\.`），不是归一后的裸 3.6——
//     贴裸编号会造出 FID-01 miss + SRC-02a extra 两条新 P0（详见 headingNumberToken 注释）。
func repairHeadingNumbers(srcLines, trLines []string) (out []string, fixed int, unfixable []int) {
	if len(srcLines) == 0 || len(srcLines) != len(trLines) {
		return nil, 0, nil
	}
	out = make([]string, len(trLines))
	copy(out, trLines)
	for i := range srcLines {
		src, tr := srcLines[i], trLines[i]
		if strings.TrimSpace(tr) == "" {
			continue // 规则 1：未译出，归救援腿
		}
		if translationqa.SourceFragmented(src) {
			continue // 规则 2：畸形已归档，不当合法编号回贴
		}
		n := translationqa.HeadingNumber(src)
		if n == "" {
			continue // 源行不是带编号的标题
		}
		if translationqa.TranslationHasHeadingNumber(tr, n) {
			continue // 规则 3：译行已带编号（含转义写法），不重复回贴
		}
		if !translationqa.IsHeadingLine(tr) {
			unfixable = append(unfixable, i) // 规则 4：正文行不猜位置
			continue
		}
		raw := translationqa.HeadingNumberRaw(src)
		if raw == "" {
			unfixable = append(unfixable, i) // 编号抽取两侧不一致 ⇒ 宁可按原文
			continue
		}
		out[i] = insertAfterLeadingDecorations(tr, raw+" ") // 规则 5：贴 raw
		fixed++
	}
	return out, fixed, unfixable
}

// countMarkers 统计一段文本里所有族的枚举标记总数。
func countMarkers(s string) int {
	n := 0
	for _, c := range gate.EnumerationMarkers(s) {
		n += c
	}
	return n
}

// insertAfterLeadingDecorations 把前缀串插在"行首修饰符之后"。
//
// 为什么不是无条件拼在最前面：表格行 `|④ 分发|…|` 的译文也是 `|…|`，
// 拼在最前面会得到 `④ |…|`——标记跑到表格外面，比丢标记更坏
// （实时链的原位回填与 Markdown 渲染都会因此错位）。列表 `- 条目` 同理。
// 行首没有修饰符时退化为 "前缀 + 原文"，与规则 1 的字面形态一致。
func insertAfterLeadingDecorations(line, prefix string) string {
	rs := []rune(line)
	i := 0
	for i < len(rs) {
		r := rs[i]
		if r == ' ' || r == '\t' || r == '|' || r == '>' || r == '-' || r == '*' || r == '+' || r == '#' {
			i++
			continue
		}
		break
	}
	// 修饰符后面紧跟的空白一并跳过，避免 `|  ④` 这种多余空格
	for i < len(rs) && (rs[i] == ' ' || rs[i] == '\t') {
		i++
	}
	return string(rs[:i]) + prefix + string(rs[i:])
}

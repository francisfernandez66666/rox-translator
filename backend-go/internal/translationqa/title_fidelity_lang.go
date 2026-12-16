// ============ title_fidelity_lang.go · 标题保真「副本」等价形态的语言维度 ============
//
// 为什么要有这张表（工单153 A 条 / 约束 1「门控不做针对性修复」）：
// checkTitleFidelity 旧实现把「副本」的等价词写死成希伯来语（עותק + 一组近义词）
// 加中文（副本），对英语译文 `...0901 Copy` 也会判「副本未保真」P0——
// 编号在、含义也在，只是用了英语词，属于 he-only 判据跑到 en 的假阳性（工单153 #1）。
//
// 本文件把「目标语里怎么表达副本」变成按语种取表的唯一出口（与 repair.go 的
// LangHasTermData 同族：数据即语言维度）。判据本身（编号有没有、有没有任一等价词）
// 仍在 gate.go 的 checkTitleFidelity，本文件只提供词表与开关，不复制判据（U3）。
//
// 关键口径：没有定稿词表的语种**不判失败**——要求模型猜一个没定稿的词属于源文异常
// 处置范畴（U2），由 checkTitleFidelity 归档为 SA-05 + WARN，不进 r.Hits。
// =============================================
package translationqa

import (
	"os"
	"strings"
)

// copyEquivalents 返回目标语里「副本」的一组等价写法（定稿写法 + 近义写法）。
// 命中任一词即视为副本含义已保真；近义词仍走 P1 人工复核那一档，由调用方区分。
//
// 词表口径：
//   - he：沿用历史定稿写法 עותק 与既有近义表（גרסה/קופיה/…），逐字不变；
//   - en：copy 为定稿写法，duplicate/version/transcript 为近义；
//   - zh：副本为定稿写法，拷贝/复本为近义；
//   - 其它语种：返回空表（非 nil 的空 slice 语义相同）——调用方据此走 U2 归档，不判 P0。
//
// 返回值是新切片，调用方修改不得污染判据表（单一事实源在本文件）。
func copyEquivalents(lang string) []string {
	canonical, near := copyForms(lang)
	out := make([]string, 0, len(canonical)+len(near))
	out = append(out, canonical...)
	out = append(out, near...)
	return out
}

// copyCanonical 返回该语种的「定稿写法」集合（hasCopy 档）。
// ★ 2026-12-16 方案 §1.1 P4：定稿写法的唯一事实源是 glossary.targets[lang]（D6 已钉），
// 不再从 copyForms 静态表取——copyForms 仅保留给近义档使用（近义放行已交认领层）。
// glossary 查不到该语种时回退 copyForms 的定稿写法（如 zh 简体），保证既有行为不回归。
func copyCanonical(lang string) []string {
	_ = loadAll()
	l := strings.ToLower(strings.TrimSpace(lang))
	for i := range glossaryData.Entries {
		if glossaryData.Entries[i].Source != "副本" {
			continue
		}
		if target, _, ok := glossaryData.Entries[i].TermFor(l); ok {
			return []string{target}
		}
		// zh-hant 词条的规范写法也适用于 lang=zh（简体同形"副本"）。
		if l == "zh" {
			if target, _, ok := glossaryData.Entries[i].TermFor("zh-hant"); ok {
				return []string{target}
			}
		}
		break
	}
	canonical, _ := copyForms(lang)
	return append([]string(nil), canonical...)
}

// containsCopyForm 判断文本是否含有等价词 form。拉丁词（en/zh 词表里的 copy/copy 等）
// 大小写不敏感——译文 "0901 Copy" 与词表 "copy" 是同一个词；希伯来语/中文无大小写概念，
// ToLower 对它们无副作用，统一走同一个出口（约束 1 不自造第二把尺）。
func containsCopyForm(text, form string) bool {
	return strings.Contains(strings.ToLower(text), strings.ToLower(form))
}

// copyForms 是词表唯一事实源：定稿写法 + 近义写法分开返回，供调用方分 P0/P1 两档。
func copyForms(lang string) (canonical, near []string) {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "he":
		return []string{"עותק", "副本"}, []string{"גרסה", "קופיה", "צילום", "ערוכה", "מתוקנת"}
	case "en":
		return []string{"copy", "副本"}, []string{"duplicate", "version"}
	case "zh":
		return []string{"副本"}, []string{"拷贝", "复本", "copy"}
	default:
		return nil, nil
	}
}

// titleFidelityLangEnabled 标题保真语言维度开关（默认开）。
// `DOC_TITLE_FIDELITY_LANG=0|off|false` ⇒ 回到无 lang 的旧函数行为
// （逐字节回退，含 en 的 0901 Copy 假阳性）。translationqa 是无 store 依赖的纯门禁包，
// 沿用同包其它开关的纯 env 形态。
func titleFidelityLangEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DOC_TITLE_FIDELITY_LANG"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// ============ decide.go · 硬闸词库自动裁决（2026-11-25）============
// 与 tier3 老清洗彻底分开：这里不 Repair、不 Delete，只产出
// KEEP / REPLACE:<canonical> / DEMOTE_LAYER2 三种动作。
//
// canonical 映射按 (tenant_id, package_id, source_text, target_lang) 键控，
// 只覆盖用户拍板的汽车行业包(18)与 ROX 极石租户(tenant 1)；其它包即使
// 同名词条有错译也不 REPLACE，只按冲突/结构/模型证据降层。
// ============================================================
package main

import (
	"fmt"
	"strings"

	"translator/internal/gate"
	"translator/internal/qualityjudge"
)

// canonicalKey 是知识条目的规范去重键（语种+归一词面），用于同一实体的多写法归并。
type canonicalKey struct {
	TenantID  int64
	PackageID int64
	Source    string
	Lang      string
}

// hardgateCanonical 是唯一 REPLACE 白名单。改这里等于改定案译法，必须重跑相关语种 job。
var hardgateCanonical = map[canonicalKey]string{
	{0, 18, "经销商", "en"}: "dealer",
	{0, 18, "经销商", "ru"}: "дилер",
	{1, 18, "经销商", "en"}: "dealer",
	{1, 18, "经销商", "ru"}: "дилер",
}

// 本组常量集中 kb-clean 的判定阈值与档位名，避免散落成无出处的魔数。
const (
	actionKeep    = "KEEP"
	actionReplace = "REPLACE"
	actionDemote  = "DEMOTE_LAYER2"
)

// hardDecision 单行裁决结果；NewText 仅 REPLACE 时非空。
type hardDecision struct {
	Action  string
	NewText string
	Reason  string
	Flags   []string
}

// conflictWinners 在同 (source_text,target_lang) 的多条 layer=1 里选唯一保留者。
// 优先级：canonical 命中 > tier2 > tier3 > tier1 > 最小 id。
func conflictWinners(entries []cleanEntry) map[string]int64 {
	best := map[string]int64{}
	rank := map[string]int{}
	for _, e := range entries {
		k := e.SrcText + "\x00" + e.TgtLang
		if _, ok := hardgateCanonical[canonicalKey{e.TenantID, e.PackageID, e.SrcText, e.TgtLang}]; !ok {
			// canonical 未命中本行时仍要与同组 canonical 行比较，故 rank 只按 tier。
		}
		r := tierRank(e.Tier)
		id, exists := best[k]
		if !exists || r < rank[k] || (r == rank[k] && e.ID < id) {
			best[k] = e.ID
			rank[k] = r
		}
	}
	// canonical 行必须赢（即使 tier 低）：再扫一遍直接覆盖。
	for _, e := range entries {
		if _, ok := hardgateCanonical[canonicalKey{e.TenantID, e.PackageID, e.SrcText, e.TgtLang}]; ok {
			best[e.SrcText+"\x00"+e.TgtLang] = e.ID
		}
	}
	return best
}

// tierRank 把分层名折算成可比较的序值，便于按层级高低排序。
func tierRank(tier int) int {
	switch tier {
	case 2:
		return 0
	case 3:
		return 1
	case 1:
		return 2
	default:
		return 3
	}
}

// decideHardGate 纯函数：证据 + 确定性标记 → 动作。无网络、无 DB。
func decideHardGate(e cleanEntry, r qualityjudge.Result, jerr error, minScore float64, winners map[string]int64) hardDecision {
	var flags []string
	key := canonicalKey{e.TenantID, e.PackageID, e.SrcText, e.TgtLang}
	canonical, hasCanonical := hardgateCanonical[key]
	if hasCanonical {
		flags = append(flags, "C1_CANONICAL")
	}
	k := e.SrcText + "\x00" + e.TgtLang
	if len(winners) > 0 && winners[k] != 0 && winners[k] != e.ID {
		flags = append(flags, "CONFLICT")
	}
	if !gate.TargetTextMatchesLang(e.TgtLang, e.TgtText) {
		flags = append(flags, "SCRIPT")
	}
	if strings.TrimSpace(e.SrcText) != "" && strings.TrimSpace(e.SrcText) == strings.TrimSpace(e.TgtText) {
		flags = append(flags, "SAME_FORM")
	}
	if jerr != nil || !r.Conclusive {
		flags = append(flags, "UNKNOWN")
	} else if r.Term < minScore || r.Semantic < minScore {
		flags = append(flags, "MODEL_LOW")
	}

	d := hardDecision{Flags: flags}
	switch {
	case hasCanonical:
		if strings.TrimSpace(e.TgtText) == canonical {
			d.Action, d.Reason = actionKeep, "canonical 已生效"
			return d
		}
		d.Action = actionReplace
		d.NewText = canonical
		d.Reason = fmt.Sprintf("canonical 映射命中：%q → %q", e.TgtText, canonical)
		return d
	case jerr != nil || !r.Conclusive:
		d.Action, d.Reason = actionKeep, "判据无法判定，固定保留（UNKNOWN）"
		return d
	case containsFlag(flags, "CONFLICT"), containsFlag(flags, "SCRIPT"),
		containsFlag(flags, "SAME_FORM"), containsFlag(flags, "MODEL_LOW"):
		d.Action, d.Reason = actionDemote, "可疑硬闸词降层至 L2（数据保留）: "+strings.Join(flags, ",")
		return d
	default:
		d.Action, d.Reason = actionKeep, "证据达标且无确定性标记"
		return d
	}
}

// containsFlag 判断标志位切片里是否含指定项，空切片恒为 false。
func containsFlag(flags []string, want string) bool {
	for _, f := range flags {
		if f == want {
			return true
		}
	}
	return false
}

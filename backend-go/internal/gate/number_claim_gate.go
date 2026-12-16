// ============ number_claim_gate.go · 段级「数字保持」检查的认领复核变体（2026-12-16）============
//
// 方案 §3.2：检查4「数字保持」新增带 claims 变体，Orchestrator 按检查项名字
// （CheckNumberKeep）走短重试的契约不变。本变体复用 RunWithTerms 的全部检查，
// 只对唯一失败的「数字保持」项做一次语义认领复核：规则层判缺失但若认领层给出逐字证据
// （如 7月→July、从0到1→from scratch），把该项翻回通过，避免白白重译一轮。
//
// 不动 RunWithTerms 本身（存量调用点与夹具逐字节不变）；判据不可用/无 resolver 时
// 结果与 RunWithTerms 完全一致。gate 包只依赖 numberclaim 的接口与类型（无 store），
// 生产实现在 qualityjudge 注入，无循环依赖。
// =============================================
package gate

import (
	"context"
	"strconv"
	"strings"

	"translator/internal/numberclaim"
)

// checkNumbersClaimed 对规则层判缺失的数字做一次语义认领；全部被认领才返回 true。
// ctx/resolver 缺失或判据不可用 ⇒ false（维持严格口径，交付数字守卫不因"没测到"而放行）。
func checkNumbersClaimed(ctx context.Context, source, translation, lang string, resolver numberclaim.Resolver, missing []string) bool {
	if resolver == nil || ctx == nil || numberclaim.CacheFrom(ctx) == nil || len(missing) == 0 {
		return false
	}
	claimed := literalClaims(missing)
	accepted, err := resolver.ClaimNumbers(ctx, source, translation, lang, claimed)
	if err != nil || len(accepted) == 0 {
		return false
	}
	ok := make(map[string]bool, len(accepted))
	for _, c := range accepted {
		ok[c.Literal] = true
	}
	for _, lit := range missing {
		if !ok[lit] {
			return false // 部分认领不放行（保守，与段级同口径）
		}
	}
	return true
}

// literalClaims 把规则层缺失字面量转成认领入参（Value 由字面量归一解析）。
func literalClaims(lits []string) []numberclaim.Claim {
	out := make([]numberclaim.Claim, 0, len(lits))
	for _, lit := range lits {
		v, _ := strconv.ParseFloat(strings.ReplaceAll(lit, ",", ""), 64)
		out = append(out, numberclaim.Claim{Literal: lit, Value: v})
	}
	return out
}

// filterClaimed 把规则层判缺失的字面量交给认领层复核，返回提交回执后仍未被认领的项。
// 认领不可用/出错/无缓存（锁语种与调用上限）⇒ 原样返回，维持严格规则层口径。
func filterClaimed(ctx context.Context, sourceSeg, targetSeg, lang string, lits []string, resolver numberclaim.Resolver) []string {
	if resolver == nil || ctx == nil || numberclaim.CacheFrom(ctx) == nil || len(lits) == 0 {
		return lits
	}
	accepted, err := resolver.ClaimNumbers(ctx, sourceSeg, targetSeg, lang, literalClaims(lits))
	if err != nil || len(accepted) == 0 {
		return lits
	}
	ok := make(map[string]bool, len(accepted))
	for _, c := range accepted {
		ok[c.Literal] = true
	}
	out := make([]string, 0, len(lits))
	for _, lit := range lits {
		if !ok[lit] {
			out = append(out, lit)
		}
	}
	return out
}

// NumberAuditLangWithClaims 是 NumberAuditLang 的认领层变体（方案 §3.2 引擎采纳/救援）：
// 规则层决定判什么（归一/量级/双向多重集不变），认领层只做"写法等价"减免——
// missing 侧正向问（证据逐字出现在译文），extra 侧源译互换反向问（证据逐字出现在源段）。
// resolver/ctx/cache 缺失或认领不可用 ⇒ 逐字节等于 NumberAuditLang。
func NumberAuditLangWithClaims(ctx context.Context, source, translation, lang string,
	resolver numberclaim.Resolver) (missing, extra []string) {
	missing, extra = NumberAuditLang(source, translation, lang)
	if resolver == nil || ctx == nil || numberclaim.CacheFrom(ctx) == nil {
		return missing, extra
	}
	if len(missing) > 0 {
		missing = filterClaimed(ctx, source, translation, lang, missing, resolver)
	}
	if len(extra) > 0 {
		extra = filterClaimed(ctx, translation, source, lang, extra, resolver)
	}
	return missing, extra
}

// NumbersPreservedWithClaims 是 NumbersPreserved 的认领层变体（方案 §3.2 交付数字守卫）：
// 规则层判缺失但若认领层给出逐字证据，视为"数字还在、只是写法变了"，不回落原文。
// resolver=nil ⇒ 与 NumbersPreserved 逐字节一致（旧签名调用点不变）。
func NumbersPreservedWithClaims(ctx context.Context, source, translation, lang string, resolver numberclaim.Resolver) bool {
	if NumbersPreserved(source, translation) {
		return true
	}
	missing := missingNumbersLang(source, translation, lang)
	return checkNumbersClaimed(ctx, source, translation, lang, resolver, missing)
}

// RunWithClaims 是 Run 的认领层变体（无术语要求时使用；方案 §3.2）。
// resolver/ctx/cache 缺失时与 Run 逐字节一致。
func RunWithClaims(source, target, translation string, ctx context.Context,
	resolver numberclaim.Resolver) *GateResult {
	return RunWithTermsAndClaims(source, target, translation, nil, ctx, resolver)
}

// RunWithTermsAndClaims 带认领复核的闸门：先跑完整 RunWithTerms，再对"数字保持"失败项复核。
// 任一其它检查失败都不受影响；resolver=nil/ctx=nil 时逐字节等价 RunWithTerms。
func RunWithTermsAndClaims(source, target, translation string, terms []TermRequirement,
	ctx context.Context, resolver numberclaim.Resolver) *GateResult {
	res := RunWithTerms(source, target, translation, terms)
	if res == nil || resolver == nil || ctx == nil || numberclaim.CacheFrom(ctx) == nil {
		return res // 无认领依赖：原样返回
	}
	if res.Pass {
		return res // 全过无需复核
	}
	// 定位唯一关心的"数字保持"失败项。
	idx := -1
	for i := range res.Checks {
		if res.Checks[i].Name == CheckNumberKeep && !res.Checks[i].Pass {
			idx = i
			break
		}
	}
	if idx < 0 {
		return res
	}
	// 用带语种的规则层判据重取缺失（RunWithTerms 的检查4是两参无 lang 口径，这里认领按 target 传）。
	missing := missingNumbersLang(source, translation, target)
	if len(missing) == 0 {
		return res
	}
	claims := make([]numberclaim.Claim, 0, len(missing))
	for _, lit := range missing {
		v, _ := strconv.ParseFloat(strings.ReplaceAll(lit, ",", ""), 64)
		claims = append(claims, numberclaim.Claim{Literal: lit, Value: v})
	}
	accepted, err := resolver.ClaimNumbers(ctx, source, translation, target, claims)
	if err != nil || len(accepted) == 0 {
		return res // 判据不可用或无回执：维持原失败判定
	}
	// 所有缺失都被认领 ⇒ 该项翻回通过并重算总 Pass。
	ok := make(map[string]bool, len(accepted))
	for _, c := range accepted {
		ok[c.Literal] = true
	}
	allCovered := true
	for _, lit := range missing {
		if !ok[lit] {
			allCovered = false
			break
		}
	}
	if !allCovered {
		return res // 仅部分认领：段级仍判失败（保守，与文档级"部分认领保留未认领项"同取向）
	}
	res.Checks[idx] = Check{CheckNumberKeep, true, ""}
	res.Pass = true
	for i := range res.Checks {
		if !res.Checks[i].Pass {
			res.Pass = false
			break
		}
	}
	return res
}

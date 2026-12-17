// ============ claims.go · 文档门禁的数字语义认领编排（2026-12-16）============
//
// 方案《数字语义认领门禁与写法补丁治理_20261216.md》§3.1/§3.2 的文档级接线：
// 规则层（gate.NumberAuditLang）仍是唯一数字尺子，认领层是叠加的**减免层**——
// 判出的缺失拿去问一次模型并做证据校验，命中则从缺失里剔除；判据不可用时不新增 P0，
// 按 §2.4 降级为 P1 警告（"没测到"不能变成"测出有问题"）。
//
// 本文件只编排（构造入参、调 Resolver、翻译结果为 Hit 降档），不做判据实现：
// 证据校验在 qualityjudge，接口在 numberclaim，两者都不在本包，避免循环依赖。
// =============================================
package translationqa

import (
	"context"
	"os"
	"strconv"
	"strings"

	segGate "translator/internal/gate"
	"translator/internal/numberclaim"
)

// claimUnavailableStrict 读 NUM_CLAIM_UNAVAILABLE（默认 warn；strict 为可选严格档）。
// warn：判据不可用时候选的缺失降为 P1 警告、不阻断（"没测到"≠"测出有问题"）；
// strict：维持 P0 阻断（语义层不减负，与改造前规则层收口后的严重度一致）。
func claimUnavailableStrict() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("NUM_CLAIM_UNAVAILABLE"))) {
	case "strict":
		return true
	}
	return false
}

// claimDeps 文档门禁的认领依赖：ctx（带请求级缓存）+ Resolver（生产注入，可 nil）。
// 旧入口内部传 nil ⇒ 完全不接认领层，保持改造前的 P0 语义（离线 CLI/单测夹具）。
type claimDeps struct {
	ctx      context.Context
	resolver numberclaim.Resolver
	// lastDegradeReason 最近一次 reconcileMissing 降级的档位（请求级，非全局）。
	// 由 gate.go 在调用后立刻读走拼进 P1 文案——不新增返回值，避免触碰所有调用点。
	lastDegradeReason string
}

// unavailable 判据是否不可用（无依赖 / 无 resolver / 无 ctx）。
func (d *claimDeps) unavailable() bool {
	return d == nil || d.resolver == nil || d.ctx == nil
}

// literalsToClaims 把规则层返回的缺失字面量转成认领入参（Value 由字面量归一解析）。
func literalsToClaims(lits []string) []numberclaim.Claim {
	out := make([]numberclaim.Claim, 0, len(lits))
	for _, lit := range lits {
		clean := strings.ReplaceAll(lit, ",", "")
		v, _ := strconv.ParseFloat(clean, 64)
		out = append(out, numberclaim.Claim{Literal: lit, Value: v})
	}
	return out
}

// acceptedLiterals 把认领回执折算回被放行的字面量集合（供从缺失里剔除）。
func acceptedLiterals(claims []numberclaim.Claim) map[string]bool {
	out := make(map[string]bool, len(claims))
	for _, c := range claims {
		out[c.Literal] = true
	}
	return out
}

// reconcileMissing 对规则层判缺失的数字做认领，返回 (仍缺失, 是否降级)。
//   - deps 为 nil（旧入口）⇒ 维持原判，不认领、不降级；
//   - resolver 可用且有回执 ⇒ 命中的字面量剔除，剩余仍缺失；
//   - resolver 不可用/出错/超限 ⇒ 不产生认领，整批标降级（调用方出 P1 而非 P0）。
func (d *claimDeps) reconcileMissing(sourceSeg, targetSeg, lang string, missing []string) (remain []string, degraded bool) {
	if d == nil || len(missing) == 0 {
		return missing, false
	}
	if d.unavailable() {
		d.lastDegradeReason = "resolver_unavailable"
		return missing, true
	}
	claims, err := d.resolver.ClaimNumbers(d.ctx, sourceSeg, targetSeg, lang, literalsToClaims(missing))
	if err != nil {
		d.lastDegradeReason = claimDegradeReason(err)
		return missing, true
	}
	d.lastDegradeReason = ""
	accepted := acceptedLiterals(claims)
	remain = make([]string, 0, len(missing))
	for _, lit := range missing {
		if !accepted[lit] {
			remain = append(remain, lit)
		}
	}
	return remain, false
}

// claimDegradeReason 把认领接口的错误归到三档可自助判断的原因词（+未注入档）。
// 只做只读分类，不碰错误本身、不改严重度；档位名是排障契约，不许随文案美化改名。
func claimDegradeReason(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "quota"), strings.Contains(msg, "配额"),
		strings.Contains(msg, "429"), strings.Contains(msg, "限流"):
		return "quota_exceeded"
	case strings.Contains(msg, "取键失败"), strings.Contains(msg, "key_unavailable"),
		strings.Contains(msg, "401"), strings.Contains(msg, "403"):
		return "key_unavailable"
	}
	return "model_call_failed"
}

// degradedDetailWithReason 带降级原因档位的警告文案（工单 393HJ A 条）。
// reason 为空时逐字等于旧文案——存量断言零改，开关关档也能原样回退。
func degradedDetailWithReason(kind string, lits []string, reason string) string {
	base := "数字语义认领未判定：" + kind + "(" + strings.Join(lits, ",") + ")"
	if strings.TrimSpace(reason) == "" {
		return base
	}
	return base + "（未判定原因：" + reason + "）"
}

// degradedDetail 降级警告文案（§2.4 固定前缀，供人工复核区分"真缺失"与"没测到"）。
// 保留原签名作兼容壳：没有原因档位时文案逐字不变。
func degradedDetail(kind string, lits []string) string {
	return degradedDetailWithReason(kind, lits, "")
}

// claimUnavailableAction 给出降级警告的处置话术：有原因档才点名"复核判据可用性"，
// 无档位（兼容壳/关档）保持旧 Action 逐字不变。
func claimUnavailableAction(reason, fallback string) string {
	if strings.TrimSpace(reason) == "" {
		return fallback
	}
	return "复核认领判据可用性后重跑"
}

// claimMeaningSRC01 为 SRC-01 认领"副本"概念：返回 evidence/reason 与是否可用。
// 仅做薄委托，不动 checkTitleFidelity 的编号/近义结构分档（§3.3 不动清单）。
func (d *claimDeps) claimMeaningSRC01(sourceSeg, targetSeg, lang, concept string) (evidence, reason string, ok bool) {
	if d.unavailable() {
		return "", "", false
	}
	ev, rs, err := d.resolver.ClaimMeaning(d.ctx, sourceSeg, targetSeg, lang, concept)
	if err != nil || strings.TrimSpace(ev) == "" {
		return "", "", false
	}
	return ev, rs, true
}

// NumberPairUsableWithClaims 是 NumberPairUsable 的认领层变体（方案 §3.2，写库判据同源）。
// 规则层 miss+extra 双向尺不变；写法等价由认领层回执放行——否则"交付判过的合法写法写不进
// TM、审计又报坏"，回到 AGENTS §一·11 的裂口。判据不可用时按严格口径（不放行），
// 因为写库是"下一次直出"的判据，宁可少写不可写错（与交付侧 P1 降级取向不同）。
func NumberPairUsableWithClaims(ctx context.Context, src, tr, lang string, resolver numberclaim.Resolver) bool {
	// resolver 为 nil（认领层关档/离线）⇒ 退回规则层口径（与两参旧版同源），不拒绝一切写库。
	if resolver == nil {
		return NumberPairUsable(src, tr)
	}
	a, b := normalizeNumberPair(src, tr)
	miss, extra := segGate.NumberAuditLang(a, b, lang)
	d := &claimDeps{ctx: ctx, resolver: resolver}
	if len(miss) > 0 {
		remain, degraded := d.reconcileMissing(a, b, lang, miss)
		if degraded || len(remain) > 0 {
			return false
		}
	}
	if len(extra) > 0 {
		remain, degraded := d.reconcileMissing(b, a, lang, extra) // 反向：源译互换
		if degraded || len(remain) > 0 {
			return false
		}
	}
	return true
}

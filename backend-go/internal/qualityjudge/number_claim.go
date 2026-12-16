// ============ number_claim.go · 数字/概念语义认领的生产实现（2026-12-16）============
//
// 方案《数字语义认领门禁与写法补丁治理_20261216.md》§2 的生产腿：复用 Judge 已有的
// resolveStageKey("initial_evals")（密钥自解密、源与值唯一写点）、judgeCtx（平台成本）、
// NoThinkingExtra（关思考，防 64 tokens 下先吐思维链）、严格 JSON 解析。
//
// 判据形态与 Evaluate 不同（不是"忠实度打分"，是"某个写法是否承载了源文那个数字/概念"），
// 因此另开实现、不复用 Evaluate；但两者共用同一 Judge 实例与同一取键链，避免两把尺子。
//
// ★ 证据回执的六条硬校验（§2.3）全在本文件实现：Evidence 逐字出现在目标段、不含阿拉伯数字、
// Literal/Value 对得上本批 missing、同一 Evidence 不认领两个不同 Value、Reason 含数值/概念映射
// 且不是纯格式占位符、逐条 observability.Info 审计。任一条不满足即丢弃该条，维持规则层缺失判定。
// =============================================
package qualityjudge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"translator/internal/config"
	"translator/internal/llm"
	"translator/internal/numberclaim"
	"translator/internal/observability"
)

// claimSysPrompt 认领腿 system：只回答"源文数字/概念是否被译文某个写法承载"。
// 反例（yyyy-MM-dd 格式占位符不算承载 2026年9月15日）必须给，防真丢数被 LLM 放行。
const claimSysPrompt = "你是翻译数字与含义保真审核员。判断源文中的数字（或指定概念）在译文里是否由某个写法承载。\n" +
	"允许的承载写法：月份名（July=7月）、序数词、数量习语（from scratch=从0到1）、不同历法或计数习惯、目标语定稿译法。\n" +
	"必须给出证据：证据必须是译文里逐字出现的原文片段，不许凭空捏造；证据里不许含阿拉伯数字（否则规则层本就放行，轮不到你）。\n" +
	"必须给出映射说明：写清这个写法为什么承载了该数字/概念的数值或含义。\n" +
	"反例（这些不算承载，必须拒绝）：\n" +
	"- 格式占位符 yyyy / MM / dd / HH / mm / ss / TBD / xxxx 不算承载任何具体数字；例如「2026年9月15日」译成「yyyy-MM-dd HH:mm:ss」属于真丢数；\n" +
	"- 无关位置的数字不算证据；一个写法不能同时承载两个不同的数值。\n" +
	"只输出 JSON，不要解释正文。"

// claimMaxTokens 认领腿输出预算：按条目数上调，下限 64（与 reviewMaxTokens 同档）。
const claimMaxTokens = 160

// reClaimArabicDigit 证据里的阿拉伯数字（§2.3 第2条：Evidence 不得含数字）。
var reClaimArabicDigit = regexp.MustCompile(`[0-9]`)

// formatOnlyTokens 纯格式占位符词（§2.3 第5条：Reason 用这些词不算映射说明）。
var formatOnlyTokens = []string{"yyyy", "mm", "dd", "hh", "ss", "tbd", "xxxx"}

// claimNumbersOut / claimMeaningOut 严格 JSON 输出结构。
type claimNumbersOut struct {
	Claims []numberclaim.Claim `json:"claims"`
}

// claimMeaningOut 概念认领的严格 JSON 输出：证据片段 + 映射说明。
type claimMeaningOut struct {
	Evidence string `json:"evidence"`
	Reason   string `json:"reason"`
}

// NumberClaimResolver 是 numberclaim.Resolver 的生产实现，挂在 *Judge 上（复用取键链与 client）。
type NumberClaimResolver struct {
	judge   *Judge
	timeout time.Duration // 单段超时（秒由 env 注入后转 Duration）
}

// NewNumberClaimResolver 构造认领实现；judge 未初始化返回 nil（调用方按"判据不可用"降级）。
func NewNumberClaimResolver(j *Judge) *NumberClaimResolver {
	if j == nil || j.client == nil || j.st == nil {
		return nil
	}
	sec := claimTimeoutSec()
	return &NumberClaimResolver{judge: j, timeout: time.Duration(sec) * time.Second}
}

// claimTimeoutSec 读 NUM_CLAIM_TIMEOUT_SEC（默认 20s，钳 5–60）。
func claimTimeoutSec() int {
	v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("NUM_CLAIM_TIMEOUT_SEC")))
	if err != nil || v <= 0 {
		return 20
	}
	if v < 5 {
		return 5
	}
	if v > 60 {
		return 60
	}
	return v
}

// claimMaxPerTicket 读 NUM_CLAIM_MAX_PER_TICKET（默认 20；0=关认领，由开关层处理）。
func claimMaxPerTicket() int {
	v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("NUM_CLAIM_MAX_PER_TICKET")))
	if err != nil || v < 0 {
		return 20
	}
	return v
}

// NumberClaimsEnabled 认领层总开关 NUM_SEMANTIC_CLAIM（默认开；0|off|false 关）。
// 关档时 Resolver 注入 nil ⇒ 认领层逐字节关闭（规则层已收口，见方案 §2.4 口径澄清）。
func NumberClaimsEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("NUM_SEMANTIC_CLAIM"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// ClaimNumbers 对规则层判缺失的数字做一次语义认领，返回通过 §2.3 六条校验的回执。
func (r *NumberClaimResolver) ClaimNumbers(ctx context.Context, sourceSeg, targetSeg, lang string,
	missing []numberclaim.Claim) ([]numberclaim.Claim, error) {
	if r == nil || r.judge == nil || len(missing) == 0 {
		return nil, fmt.Errorf("认领判据未初始化或缺失列表为空")
	}
	cache := numberclaim.CacheFrom(ctx)
	key := numberclaim.CacheKeyFor(sourceSeg, targetSeg, lang, missing)
	if cached, ok := cache.GetNumbers(key); ok {
		return cached, nil
	}
	limit := claimMaxPerTicket()
	if !cache.TakeCall(lang, limit) {
		return nil, fmt.Errorf("认领调用超过每单每语言上限 %d", limit)
	}
	base, keyBase, model, err := r.judge.resolveStageKey(ctx, "initial_evals")
	if err != nil {
		return nil, fmt.Errorf("认领取键失败: %w", err)
	}
	langName := config.LangNames[lang]
	if langName == "" {
		langName = lang
	}
	missingJSON, _ := json.Marshal(missing)
	user := fmt.Sprintf("源文：%s\n译文（%s）：%s\n规则层判缺失的数字：%s\n请逐条判断是否被译文写法承载，只输出 JSON {\"claims\":[{\"literal\":\"...\",\"value\":0,\"evidence\":\"...\",\"reason\":\"...\"}]}。",
		sourceSeg, langName, targetSeg, string(missingJSON))
	callCtx, cancel := context.WithTimeout(judgeCtx(ctx), r.timeout)
	defer cancel()
	callCtx = llm.WithChatExtraParams(callCtx, llm.NoThinkingExtra())
	content, finish, err := r.judge.client.CallChat(callCtx, base, keyBase, model,
		[]map[string]string{{"role": "system", "content": claimSysPrompt}, {"role": "user", "content": user}},
		claimMaxTokens, false, 0.0)
	if err != nil {
		return nil, fmt.Errorf("认领模型调用失败: %w", err)
	}
	if strings.EqualFold(strings.TrimSpace(finish), "length") {
		return nil, fmt.Errorf("认领输出被截断（finish=length）")
	}
	var out claimNumbersOut
	if json.Unmarshal([]byte(extractJSONObject(content)), &out) != nil {
		return nil, fmt.Errorf("认领输出 JSON 无效")
	}
	accepted := validateClaims(ctx, out.Claims, missing, targetSeg, lang)
	cache.PutNumbers(key, accepted)
	cache.RecordAccepted(lang, sourceSeg, accepted) // 供重译提示词回灌（§3.2 NumberContract，按语种隔离）
	return accepted, nil
}

// ClaimMeaning 认领"源文概念在译文里由哪个写法承载"（SRC-01 的「副本」）。
// 与 ClaimNumbers 共用 system 骨架、取键链与证据校验，只把"数值映射"换成"概念映射"。
func (r *NumberClaimResolver) ClaimMeaning(ctx context.Context, sourceSeg, targetSeg, lang, concept string) (string, string, error) {
	if r == nil || r.judge == nil || strings.TrimSpace(concept) == "" {
		return "", "", fmt.Errorf("认领判据未初始化或概念为空")
	}
	cache := numberclaim.CacheFrom(ctx)
	key := numberclaim.CacheKeyForMeaning(sourceSeg, targetSeg, lang, concept)
	if ev, reason, ok := cache.GetMeaning(key); ok {
		return ev, reason, nil
	}
	limit := claimMaxPerTicket()
	if !cache.TakeCall(lang, limit) {
		return "", "", fmt.Errorf("认领调用超过每单每语言上限 %d", limit)
	}
	base, keyBase, model, err := r.judge.resolveStageKey(ctx, "initial_evals")
	if err != nil {
		return "", "", fmt.Errorf("认领取键失败: %w", err)
	}
	langName := config.LangNames[lang]
	if langName == "" {
		langName = lang
	}
	user := fmt.Sprintf("源文：%s\n译文（%s）：%s\n待保真的概念：%s\n请指出译文里哪个逐字片段承载了这个概念，并说明映射关系，只输出 JSON {\"evidence\":\"...\",\"reason\":\"...\"}。",
		sourceSeg, langName, targetSeg, concept)
	callCtx, cancel := context.WithTimeout(judgeCtx(ctx), r.timeout)
	defer cancel()
	callCtx = llm.WithChatExtraParams(callCtx, llm.NoThinkingExtra())
	content, finish, err := r.judge.client.CallChat(callCtx, base, keyBase, model,
		[]map[string]string{{"role": "system", "content": claimSysPrompt}, {"role": "user", "content": user}},
		claimMaxTokens, false, 0.0)
	if err != nil {
		return "", "", fmt.Errorf("认领模型调用失败: %w", err)
	}
	if strings.EqualFold(strings.TrimSpace(finish), "length") {
		return "", "", fmt.Errorf("认领输出被截断（finish=length）")
	}
	var out claimMeaningOut
	if json.Unmarshal([]byte(extractJSONObject(content)), &out) != nil {
		return "", "", fmt.Errorf("认领输出 JSON 无效")
	}
	if !validEvidence(out.Evidence, targetSeg) || !validReason(out.Reason, concept) {
		return "", "", fmt.Errorf("概念认领回执未通过证据校验")
	}
	observability.Info(ctx, "概念语义认领", "lang", lang, "concept", concept,
		"evidence", out.Evidence, "reason", out.Reason)
	cache.PutMeaning(key, out.Evidence, out.Reason)
	return out.Evidence, out.Reason, nil
}

// validateClaims 执行 §2.3 六条硬校验，返回全部通过的回执；任一条不满足即丢弃该条。
func validateClaims(ctx context.Context, claims []numberclaim.Claim, missing []numberclaim.Claim, targetSeg, lang string) []numberclaim.Claim {
	// 建 missing 的值集合与字面量集合（第3条：不许 LLM 自造数字）。
	allowed := make(map[string]float64, len(missing))
	for _, m := range missing {
		allowed[m.Literal] = m.Value
	}
	// 第4条：同一 Evidence 不得认领两个不同 Value。
	evidenceValue := make(map[string]float64)
	out := make([]numberclaim.Claim, 0, len(claims))
	for _, c := range claims {
		// 第1条：证据逐字出现在目标段。
		if !validEvidence(c.Evidence, targetSeg) {
			continue
		}
		// 第2条：证据不含阿拉伯数字。
		if reClaimArabicDigit.MatchString(c.Evidence) {
			continue
		}
		// 第3条：Literal/Value 能在本批 missing 逐项对上。
		want, ok := allowed[c.Literal]
		if !ok || !numValueClose(want, c.Value) {
			continue
		}
		// 第4条：同一证据不认领两个不同值。
		if prev, exists := evidenceValue[c.Evidence]; exists && !numValueClose(prev, c.Value) {
			continue
		}
		evidenceValue[c.Evidence] = c.Value
		// 第5条：Reason 非空且含映射说明，纯格式占位符词不算。
		if !validReason(c.Reason, c.Literal) {
			continue
		}
		observability.Info(ctx, "数字语义认领", "lang", lang,
			"literal", c.Literal, "value", c.Value, "evidence", c.Evidence, "reason", c.Reason)
		out = append(out, c)
	}
	return out
}

// validEvidence 第1条：证据非空且逐字出现在目标段。
func validEvidence(evidence, targetSeg string) bool {
	return strings.TrimSpace(evidence) != "" && strings.Contains(targetSeg, evidence)
}

// validReason 第5条：Reason 非空、不是纯格式占位符、且写出数值/概念映射（含 literal 或数词或映射动词）。
func validReason(reason, literal string) bool {
	r := strings.ToLower(strings.TrimSpace(reason))
	if r == "" {
		return false
	}
	// 纯格式占位符词（可能多个拼在一起）剥掉后若无剩余 ⇒ 不算映射（防 yyyy-MM-dd 放行真丢数）。
	joined := strings.Join(strings.Fields(r), "")
	for _, tok := range formatOnlyTokens {
		joined = strings.ReplaceAll(joined, tok, "")
	}
	joined = strings.Trim(joined, "-_/:. ,")
	if joined == "" {
		return false
	}
	// 必须出现：字面量本身（阿拉伯数字/中文数词/英文数词/月名）或显式映射词。
	markers := []string{literal, "月", "month", "表示", "意为", "即", "承载", "写法", "copy", "副本",
		"carry", "means", "stands for", "is the", "from scratch", "zero", "one", "two", "three",
		"four", "five", "six", "seven", "eight", "nine", "ten", "july", "june", "november"}
	for _, mk := range markers {
		m := strings.ToLower(mk)
		if m != "" && strings.Contains(r, m) {
			return true
		}
	}
	return false
}

// numValueClose 数值近似相等（浮点归一值比对，1e-6 容差）。
func numValueClose(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d <= 1e-6
}

// extractJSONObject 从可能带前后解释的模型输出里截取第一个 {...} JSON 对象。
func extractJSONObject(s string) string {
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return s
	}
	depth, inStr, esc := 0, false, false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr {
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1]
			}
		}
	}
	return s[start:]
}

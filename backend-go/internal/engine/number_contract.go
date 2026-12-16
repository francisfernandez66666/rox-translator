// ============ number_contract.go · 职责说明 ============
// 数字契约与降级态档位的请求级载体（2026-12-11 工单 149 通用能力批 A/C 线）。
//
// 背景：同一文档自 12-02 起连续驳回 9 次，其中「65–120 万」被译成「500,000–1.2 百万」
// 一类量级错译反复出现。根因不是判据错（gate.NumberAudit 早已覆盖量级换算），
// 而是「该写成什么」这个精确结果只在门禁判错后的救援腿才喂给模型，首翻/复核全靠模型自算。
//
// 本文件只做两件事：
//  1. 把源文算出的数字契约挂进请求 ctx，供首翻（user 消息）、逐段兜底、复核批三处消费；
//  2. 把复核腿是否处于降级态（冷却/回落弱模型）挂进 ctx，供救援链避免白烧账本。
//
// 两者都是请求级读数，不新增单例、不引入跨请求串台风险。
//
// 硬约定：契约内容全部来自 gate.NumberExpectations + formatNumberExpectations，
// 本文件不写任何第二套数字正则或换算表（AGENTS §一·11「同一件事只许一把尺子」）。
// ============================================
package engine

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"translator/internal/gate"
	"translator/internal/numberclaim"
)

// NumberClaimHintsForSource 返回某语种某源段已获认领的写法证据，供重译提示词回灌
// （方案 §3.2：替代 P2 的 NumberEquivalenceHintsFor 静态表）。
// 输入 ctx 带本任务认领缓存，命中过的写法（如 July 承载 7月）以"已被接受、勿改成数字字面量"
// 的形态回灌；按语种隔离（同一 ctx 共享缓存的多语种并发不得串用证据）；无回执返回空串，提示词逐字不变。
func NumberClaimHintsForSource(ctx context.Context, lang, source string) string {
	cache := numberclaim.CacheFrom(ctx)
	if cache == nil {
		return ""
	}
	claims := cache.AcceptedForSource(lang, source)
	if len(claims) == 0 {
		return ""
	}
	parts := make([]string, 0, len(claims))
	for _, c := range claims {
		parts = append(parts, fmt.Sprintf("%q 承载源文数字 %s（已接受，勿改成数字字面量）", c.Evidence, c.Literal))
	}
	return "已被接受的等价写法：" + strings.Join(parts, "；") + "。"
}

// numberContractSourceKey 本单源文段的 ctx 键。
//
// 为什么单独存源文而不是复用 PromptConstraintsFromCtx：后者的载体
// （translationqa/promptConstraintKey）只存「由源文生成的约束句文本」，
// 拿不到原始源文，也就无法调 gate.NumberExpectations 算换算值。
type numberContractSourceKey struct{}

// WithNumberContractSource 把本单全量源文段写进 ctx；空切片原样返回 ctx。
//
// ★ 调用位置必须在 HandleFile 的语言循环之前（file.go 的 qaSample 之后），
// 不能放进 `for _, lc := range finalLangs` 内——那里被 `lc != "he"` 提前 continue，
// 会导致非 he 语言拿不到契约，等于按语言开后门。
func WithNumberContractSource(ctx context.Context, texts []string) context.Context {
	if len(texts) == 0 {
		return ctx
	}
	return context.WithValue(ctx, numberContractSourceKey{}, texts)
}

// numberContractSourceFromCtx 取本单源文段；未设置返回 nil。
func numberContractSourceFromCtx(ctx context.Context) []string {
	v, _ := ctx.Value(numberContractSourceKey{}).([]string)
	return v
}

// numberContractFromCtx 把本单源文换算成一句可直接拼进提示词的英文硬要求。
//
// 返回空串的条件（调用方据此逐字不加，保证关档/无量级词时提示词字节不变）：
//   - 开关 NUM_CONTRACT_INJECT 关闭；
//   - ctx 未注入源文；
//   - 源文里没有需要换算量级的数字（gate.NumberExpectations 只收 mult≠1 的那些）。
//
// 换算口径与判据同源：gate.NumberExpectations → formatNumberExpectations → segmentNumberExpectNote。
func numberContractFromCtx(ctx context.Context) string {
	if !numberContractInjectionEnabled(nil) {
		return ""
	}
	texts := numberContractSourceFromCtx(ctx)
	if len(texts) == 0 {
		return ""
	}
	exps := gate.NumberExpectations(strings.Join(texts, "\n"))
	if len(exps) == 0 {
		return ""
	}
	vals := formatNumberExpectations(exps)
	note := segmentNumberExpectNote(vals)
	return strings.TrimSpace(note)
}

// qualityTierKey 本次请求复核腿是否处于降级态的 ctx 键。
//
// 降级态指：阶段模型处于零产出冷却窗口、或上游不可用回落到初翻模型。
// 这类产物不适合承接「算术 + 指令遵循」的高难救援，账本也不该为它记失败次数。
type qualityTierKey struct{}

// WithQualityTier 把降级档位写进 ctx；false 也写入（要能覆盖上游继承下来的 true）。
func WithQualityTier(ctx context.Context, degraded bool) context.Context {
	return context.WithValue(ctx, qualityTierKey{}, degraded)
}

// qualityDegradedFromCtx 读降级档位；未设置按 false（满能力）处理。
func qualityDegradedFromCtx(ctx context.Context) bool {
	v, _ := ctx.Value(qualityTierKey{}).(bool)
	return v
}

// parseSwitchBool 解析 0/off/false/no 与 1/on/true/yes 两族开关值。
// 返回 (值, 是否可识别)；无法识别时由调用方继续回落下一档，避免把拼错的值当成关档。
func parseSwitchBool(v string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "0", "off", "false", "no":
		return false, true
	case "1", "on", "true", "yes":
		return true, true
	default:
		return true, false
	}
}

// numberContractInjectionEnabled 数字契约注入开关（env > system_config，默认开）。
//
// env NUM_CONTRACT_INJECT、system_config num_contract_inject；
// 关掉时三处生成腿（首翻 user / 逐段兜底 / 复核批）逐字不改提示词。
func numberContractInjectionEnabled(e *Engine) bool {
	if v := os.Getenv("NUM_CONTRACT_INJECT"); v != "" {
		if on, ok := parseSwitchBool(v); ok {
			return on
		}
	}
	if e != nil && e.St != nil {
		if v, err := e.St.GetConfig("num_contract_inject"); err == nil && v != "" {
			if on, ok := parseSwitchBool(v); ok {
				return on
			}
		}
	}
	return true
}

// rescueDegradedGuardEnabled 降级态账本保护开关（env > system_config，默认开）。
//
// env RESCUE_DEGRADED_GUARD、system_config rescue_degraded_guard；
// 关掉时两套账本（硬闸 rescueMark / DocP0 docGateRescueMark）恢复「按尝试次数计费」旧口径。
func rescueDegradedGuardEnabled(e *Engine) bool {
	if v := os.Getenv("RESCUE_DEGRADED_GUARD"); v != "" {
		if on, ok := parseSwitchBool(v); ok {
			return on
		}
	}
	if e != nil && e.St != nil {
		if v, err := e.St.GetConfig("rescue_degraded_guard"); err == nil && v != "" {
			if on, ok := parseSwitchBool(v); ok {
				return on
			}
		}
	}
	return true
}

// envIntDefault 读取整数型环境开关；缺失/非法一律回落默认值。
// 只用于本文件的应急位，不扩散到其它包。
func envIntDefault(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

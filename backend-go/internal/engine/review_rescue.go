// ============ review_rescue.go · 问题段落复核救援（2026-11-20 P3 核心） ============
//
// 用户拍板（三次澄清）："充分利用复核模型的推理能力和翻译质量提升能力，发现问题的部分
// 全部抽出、以复核模型的结果为准、不走初翻链路。"
//
// 落点：凡被闸门判有问题的段落 → 丢弃初翻 → 用 translateWithFeedbackEx(stage=StageReview)
// 基于【原文+诊断】重译（该提示词天然不带初翻）→ 结果直接采纳；
// 复核也救不了 → 回落原文 + md 标注（用户："复核+推理都救不了，初翻也救不了"）。
//
// ★ 2026-12-13 工单150 §七 E（本文件）：
//
//	E1 并发档由 `ADAPTIVE_RESCUE_CONCURRENCY` 派生（旧形态写死 4，运营无法按账号配额下调）；
//	E2 连续限流止损：达到 `ADAPTIVE_RESCUE_MAX_429` 即整条救援提前收手，剩余段走"回落原文+点名"；
//	E4 收手原因（`rate_limited`/`empty`/`timeout`/`auth`）进日志与出栈读数，客户侧只说"该段未能重译"。
//
// ★★ 2026-12-14 用户裁决（E4 接线口径，改这块前必读）：
//
//	本文件这套「问题段落复核救援」当前**全仓零生产调用点**——文件链的实际重译走
//	`gates.go` 的 `gc.check → ctxRetryProblem`（基于原文+诊断重译），而客户侧「哪几段未译出、
//	已按原文保留」的事实由 `gate_warnings + untranslated_segments + DocP0` 三条读数覆盖。
//	⇒ 本批**不**把救援梯接回翻译流程（那会新增一轮复核调用、与现有重译重复，改变成本与耗时，
//	属于另一个决策）。`RescueOutcome`/`GateWarning` 作为库 API 保留，将来接线时一并消费；
//	**禁止**为了让 E4 的文案"有落点"而在别处再拼一份同义告警（两套客户话术迟早打架）。
//
// ========================================
package engine

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"translator/internal/config"
	"translator/internal/observability"
)

// ProblemSegment 一个被闸门判有问题的源段。
type ProblemSegment struct {
	Source    string // 源文（重译的唯一输入）
	Diagnosis string // 诊断意见（来自 firstGateFail 等）
}

// RescueOutcome 救援梯的一整轮读数（E4）。
//
// `Fixed` 是"源段 → 复核重译结果"（只含成功且过可用性判据的段）；
// `Exhausted` 是提前收手的原因档（空串＝没有提前收手），取值与复核腿的原因码同源：
// `rate_limited` / `empty` / `timeout` / `auth`（AGENTS §19 族一「说清楚是哪一族」）。
// `Failures` 按原因码计数，只进日志与运维面，不上客户屏。
type RescueOutcome struct {
	Fixed     map[string]string
	Exhausted string
	Failures  map[string]int
	// Unresolved 未救回的段数（＝ len(problems) - len(Fixed)）。客户侧读数只出这个数与
	// 一句事实话术，不出原因档——原因（限流/鉴权/超时/空）只进运维面日志。
	Unresolved int
}

// GateWarning 把"收手"折成**一句客户可见**的提示（E4）。
//
// 口径（AGENTS §19 族一）：只陈述事实"哪一语种、几段未救回、已按原文保留"，
// **不带原因、不带承诺、不给人去点的事**。没有收手（Exhausted==""）时返回空串，
// 由调用方按"零告警"处理——"没发生"与"发生了但没话说"必须不同形。
func (o RescueOutcome) GateWarning(langName string) string {
	if o.Exhausted == "" || o.Unresolved <= 0 {
		return ""
	}
	return langName + " 有 " + strconv.Itoa(o.Unresolved) + " 段未能重译，已按原文保留"
}

// RescueProblemSegments 用复核模型批量救援问题段落（薄壳：只回结果映射）。
//
// 未出现在映射里的段由调用方按"回落原文 + md 标注"处理（不回落初翻）。
func (e *Engine) RescueProblemSegments(ctx context.Context, problems []ProblemSegment, lang string) map[string]string {
	return e.RescueProblemSegmentsDetailed(ctx, problems, lang).Fixed
}

// RescueProblemSegmentsDetailed 与 RescueProblemSegments 同一实现，额外回出收手原因与失败分档。
//
// 并发上限走 `adaptiveRescueConcurrency()`（E1），连续限流达阈值整条收手（E2），
// 失败不 panic（recoverPipeline 由调用方包）。
func (e *Engine) RescueProblemSegmentsDetailed(ctx context.Context, problems []ProblemSegment, lang string) RescueOutcome {
	out := RescueOutcome{Fixed: make(map[string]string, len(problems)), Failures: map[string]int{}}
	if len(problems) == 0 {
		return out
	}
	// ★ 2026-11-21：复核链路关闭时不救援，调用方按既有出口「回落原文 + md 标注」处理。
	if !e.ReviewEnabled(ctx) {
		return out
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var hits atomic.Int32
	max429 := adaptiveRescueMax429()
	// rateLimited 已达到阈值：置一次就不许再复位（"收手"是整轮的终态）。
	stopped := atomic.Bool{}
	// 收手用独立 ctx：取消后不再发枪、在飞的那一枪由它自己的 ctx 退出。
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cctx = withRescueFailSink(cctx, func(reason string) {
		mu.Lock()
		out.Failures[reason]++
		mu.Unlock()
		if reason != reviewRateLimited {
			return
		}
		n := int(hits.Add(1))
		if max429 > 0 && n >= max429 && stopped.CompareAndSwap(false, true) {
			observability.Warn(ctx, "救援梯连续限流达到阈值，提前收手（剩余段按原文保留）",
				"lang", lang, "rate_limited", n, "threshold", max429, "exhausted_reason", reason)
			cancel()
		}
	})
	// 并发槽只建一次（E1）：每次调用各建一个 channel ＝ 每枪都拿到空槽，等于完全不限流。
	sem := make(chan struct{}, adaptiveRescueConcurrency())
	// 诊断语料与源文都为空、或已收手 ⇒ 不再发枪（发出去也只会白烧一次调用）。
	for _, p := range problems {
		if p.Source == "" || p.Diagnosis == "" {
			continue
		}
		if stopped.Load() {
			break
		}
		wg.Add(1)
		go func(seg ProblemSegment) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-cctx.Done():
				return
			}
			defer func() { <-sem }()
			// ★ 核心：stage=StageReview，输入只有原文+诊断（translateWithFeedbackEx 的提示词
			//   只有【原文】，不带初翻）——"不走初翻链路"由函数结构保证。
			fixed := e.translateWithFeedbackEx(cctx, seg.Source, lang, seg.Diagnosis, config.StageReview, nil)
			if fixed == "" {
				return // 复核失败：调用方回落原文+标注
			}
			// 采纳门槛：与文件写入点同一把尺子（含 P0 骨架判据 + 指令回显 + 长文爆炸）+ 后处理纯度清洗。
			fixed = PostProcessTranslation(fixed, lang)
			if !e.fileTranslationUsable(cctx, seg.Source, fixed, lang) {
				observability.Warn(ctx, "复核救援产物未过可用性判据，回落原文",
					"lang", lang, "src_len", len([]rune(seg.Source)), "exhausted_reason", reviewEmpty)
				return
			}
			mu.Lock()
			out.Fixed[seg.Source] = fixed
			mu.Unlock()
		}(p)
	}
	wg.Wait()
	// E4：整轮收手原因只出**一档**（按优先级取"动作最不同"的那一档）。
	// 限流 ⇒ 等；鉴权 ⇒ 换 Key；空/超时 ⇒ 换模型或抬预算（AGENTS §三 那条「读数要分得开」）。
	switch {
	case stopped.Load():
		out.Exhausted = reviewRateLimited
	case out.Failures[reviewAuth] > 0 && len(out.Fixed) == 0:
		out.Exhausted = reviewAuth
	case out.Failures[reviewTimeout] > 0 && len(out.Fixed) == 0:
		out.Exhausted = reviewTimeout
	case len(out.Fixed) == 0 && out.Failures[reviewEmpty] > 0:
		out.Exhausted = reviewEmpty
	}
	if out.Exhausted != "" {
		out.Unresolved = len(problems) - len(out.Fixed)
		// 客户侧只说"该段未能重译，已按原文保留"；原因进运维面（本条日志）。
		observability.Warn(ctx, "救援梯未能救回问题段落，按原文保留",
			"lang", lang, "problems", len(problems), "fixed", len(out.Fixed),
			"exhausted_reason", out.Exhausted, "failures", out.Failures)
	}
	return out
}

// ============ E1/E2 档位与环境变量 ============

// adaptiveRescueConcurrency 救援梯并发档：env `ADAPTIVE_RESCUE_CONCURRENCY`，默认 4，钳 1–8。
//
// 为什么默认 4（与改造前写死的 4 一致）：救援是**带诊断的重译**（提示词更长、也更慢），
// 而它只在闸门判有问题的段上跑；4 路是"够快且不炸限流"的折中。
// 钳 1＝显式串行档（排障/回滚），钳 8 防"配错成 100 把上游打挂"（与 `reviewBatchConcurrency` 同口径）。
func adaptiveRescueConcurrency() int {
	n := envPositiveInt("ADAPTIVE_RESCUE_CONCURRENCY", 4)
	if n < 1 {
		n = 1
	}
	if n > 8 {
		n = 8
	}
	return n
}

// adaptiveRescueMax429 连续限流止损阈值：env `ADAPTIVE_RESCUE_MAX_429`，默认 12，钳 0–100。
//
// **0 是真实档位＝不设止损**（回滚档，行为与改造前一致），故不能走 `envPositiveInt`
// （它会把 0 当非法回默认）；负数与非法值当"没表态"落回默认（AGENTS §25-b 那条口径）。
func adaptiveRescueMax429() int {
	n := 12
	if v := strings.TrimSpace(os.Getenv("ADAPTIVE_RESCUE_MAX_429")); v != "" {
		if x, err := strconv.Atoi(v); err == nil && x >= 0 {
			n = x
		}
	}
	if n > 100 {
		n = 100
	}
	return n
}

// ============ 复核腿失败原因的回传通道（E2/E4） ============
//
// 为什么用 ctx 值而不是改 `translateWithFeedbackEx` 的签名：那条函数是"带驳回意见重译"
// 的唯一实现，调用方有六处（引擎主链、文档门禁、rescue…），改签名会把"只关心结果"的
// 五处一起改成 `_` 赋值——而失败原因只有救援梯需要。ctx 值是**按调用树**传递的，
// 救援梯自己装 sink，其他调用点天然零改动、也不会互相串数。

type rescueFailSinkKey struct{}

// withRescueFailSink 在 ctx 上装一个"复核腿失败原因"接收器（只给救援梯用）。
func withRescueFailSink(ctx context.Context, fn func(reason string)) context.Context {
	return context.WithValue(ctx, rescueFailSinkKey{}, fn)
}

// noteRescueFailure 上报一次复核腿失败原因（空串＝没有失败，不上报）。
//
// 唯一调用点＝`reviewDial`（它是所有复核/改写腿的咽喉，reason 在那里算出来）。
func noteRescueFailure(ctx context.Context, reason string) {
	if reason == "" {
		return
	}
	if fn, _ := ctx.Value(rescueFailSinkKey{}).(func(string)); fn != nil {
		fn(reason)
	}
}

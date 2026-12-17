// ============ semantic_sample.go · 职责说明 ============
// S4「语义回译抽检闸」（★ 2026-11-29 批，默认开）。
//
// 背景（现网实证）：结构闸（S1）、数字闸（S2）都只看"形状有没有变"，而 tv13 那批交付里
// 有一类缺陷是**形状完好、意思反了**——`成交`写成 חסד（恩惠）、`欧美`写成 המזרח התיכון（中东）。
// 这类译文所有既有闸门全绿：编号在、数字在、行数对、残留中文为 0，客户读到的是相反的事实。
//
// 判据式：文件交付前，每语言按**确定性等距**抽 `SEMANTIC_SAMPLE_PER_TICKET` 段（默认 2，0=关，钳 0–5），
// 把「源段 + 该段译文」交给语义判据（回译 + 打分，复用 `qualityjudge` 的 initial_evals 档），
// 任一段判不通过 ⇒ 该语言进 `FileTranslateData.SemanticFlagged` 并在 `gate_warnings` 点名。
//
// 三条取向（改这一族之前必读）：
//  1. **不自动整单重译**：Judge 是主观分，重译容易在阈值两侧震荡、烧掉整单成本
//     （与 `applyEvalDisposition` 同一取向）。这里只出信号，交给人判断。
//  2. **判据只有一把尺子**：是否通过由 `SemanticSampler` 的实现回答（生产＝qualityjudge，
//     阈值/回译提示词/复核兜底全在那一处）。本文件**不**再定义一个阈值常量——
//     引擎侧自建阈值＝第二把尺子，两处迟早给出相反结论（AGENTS §一·11）。
//  3. **fail-open 朝"照常交付"**：抽检不可用（没配阶段模型/超时/网络抖动）只出一行警告、
//     **不标记**该语言。把上游抖动写成"这份译文有问题"会让客户重跑一整单，
//     比"这一次没抽到"坏得多（同 AGENTS §一·3「库读不到就沿用上一份快照」）。
//
// 成本：平台承担。每次抽检的 ctx 带 `llm.PlatformSemanticSample` 标记，
// 计费钩子只落留痕行、不扣客户积分；对外报价 `points_semantic_sample: 0`（无 omitempty）。
// ========================================
package engine

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"translator/internal/config"
	"translator/internal/llm"
	"translator/internal/observability"
)

// SemanticSampler 语义抽检判据（生产实现＝qualityjudge.Judge，由 cmd/server 注入）。
//
// 为什么是「通过与否 + 说明」而不是一个分数：分数阈值在 qualityjudge 内部（`minScore`，
// 可从 system_config 调），引擎侧再拿分数和一个自己写的阈值比较＝两把尺子。
// 这里只要判据的**结论**，阈值口径永远只有一处。
type SemanticSampler interface {
	// EvaluateVerdict 判定「该段译文是否忠实于源段」。
	// 返回 err 表示判据不可用（配置缺失/超时/回译失败），调用方按 fail-open 处理。
	EvaluateVerdict(ctx context.Context, source, translation, lang string) (pass bool, reason string, err error)
}

// 本组常量定义语义抽检的档位名与默认阈值，判据与文案共用同一组字面量。
const (
	// semanticSampleEnv 每单每语言抽检段数（0=关）。运行期 env，改档需重启进程。
	semanticSampleEnv = "SEMANTIC_SAMPLE_PER_TICKET"
	// semanticSampleDefault 默认 2：用户 2026-11-29 拍板「S4 默认开」。
	// 取 2 而不是 1：单段偶然被误判时还有第二段可以对照；取 3 以上则每单成本线性上涨。
	semanticSampleDefault = 2
	// semanticSampleMax 上限 5：再多就是"整单质检"，与"抽检"的定位不符，也把交付延迟拉长。
	semanticSampleMax = 5
	// semanticSampleTimeoutEnv 单段抽检预算（秒）。默认 45s：判据内部是两次模型调用
	// （回译 + 打分），单次 20s 上下；给足余量但不许无限等——它跑在交付前，卡住就是客户干等。
	semanticSampleTimeoutEnv = "SEMANTIC_SAMPLE_TIMEOUT_SEC"
	// semanticSampleTimeoutDefault 默认 45 秒。
	semanticSampleTimeoutDefault = 45
	// semanticSampleTimeoutMin/Max 钳位：低于 5s 两次模型调用物理上跑不完（必然全超时，
	// 等于把这一档做成空转）；高于 180s 则一单最多 N 语言 × 5 段 × 3 分钟，交付面不可接受。
	semanticSampleTimeoutMin = 5
	semanticSampleTimeoutMax = 180
)

// semanticSampleCount 读取抽检段数档位（env > 默认；钳 0..semanticSampleMax）。
// 脏值（非数字/负数/超上限）折回档位而不报错——同 AGENTS §一·5「列表分页脏参数折回档位」。
func semanticSampleCount() int {
	raw := strings.TrimSpace(os.Getenv(semanticSampleEnv))
	if raw == "" {
		return semanticSampleDefault
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return semanticSampleDefault
	}
	if n < 0 {
		return 0 // 负数按 0（关）处理：显式写 -1 的人意图是关掉，不该被"折回默认 2"
	}
	if n > semanticSampleMax {
		return semanticSampleMax
	}
	return n
}

// semanticSampleTimeout 单段抽检预算。
func semanticSampleTimeout() time.Duration {
	raw := strings.TrimSpace(os.Getenv(semanticSampleTimeoutEnv))
	sec := semanticSampleTimeoutDefault
	if raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			sec = n
		}
	}
	if sec < semanticSampleTimeoutMin {
		sec = semanticSampleTimeoutMin
	}
	if sec > semanticSampleTimeoutMax {
		sec = semanticSampleTimeoutMax
	}
	return time.Duration(sec) * time.Second
}

// semanticSampleIndexes 从候选段下标里**确定性等距**取至多 n 个。
//
// 为什么不用随机：同一份文件重跑要抽出同一批段，否则「这次抽到、上次没抽到」的差异
// 会被读成"译文时好时坏"；等距同时保证覆盖文档首/中/尾，不会连续抽到同一段上下文。
func semanticSampleIndexes(candidates []int, n int) []int {
	if n <= 0 || len(candidates) == 0 {
		return nil
	}
	if n >= len(candidates) {
		return append([]int(nil), candidates...)
	}
	out := make([]int, 0, n)
	for k := 0; k < n; k++ {
		out = append(out, candidates[k*len(candidates)/n])
	}
	return out
}

// semanticSampleCandidates 选出"值得抽检"的段下标（按 texts 顺序）。
//
// 排除三类（它们没有"意思对不对"这回事，送进去只会诱判据误判）：
//   - 空段；
//   - 该段没有译文（上游漏译由既有硬闸负责，这里不重复判）；
//   - 单字符/纯数字/纯符号等 identity 段（`NeedsIdentityDelivery`）——这类"译文＝原文"
//     是设计，交给语义判据只会被读成"没翻"。
//
// 另外排除"译文与源文逐字相同"的段：那是 KB 规定不译/品牌名保留的正常形态。
func semanticSampleCandidates(texts []string, tr map[string]string) []int {
	var out []int
	for i, src := range texts {
		s := strings.TrimSpace(src)
		if s == "" || NeedsIdentityDelivery(s) {
			continue
		}
		dst := strings.TrimSpace(tr[src])
		if dst == "" || dst == s {
			continue
		}
		out = append(out, i)
	}
	return out
}

// semanticSampleWarnings 执行语义抽检，返回（被判有问题的语言, 警告文案）。
//
// 参数：
//
//	ctx              —— 请求级 ctx（用量/追踪挂在上面；本函数只在它之上追加平台成本标记）；
//	texts            —— 按提取顺序的源文段（与 langTranslations 的键同源）；
//	langTranslations —— 语言 → 原文→译文；
//	langs            —— 本单最终目标语言（顺序稳定，用于警告文案顺序）。
//
// 失败语义：
//   - 抽检器未注入 / 档位为 0 ⇒ 返回空（这一档未启用，不算缺陷）；
//   - 判据返回 err ⇒ 只出警告、不标记（fail-open，见文件头取向 3）；
//   - 判据判不通过 ⇒ 该语言进 flagged，并**停止**继续抽这一语言（已足够下结论，
//     继续抽只会多花钱、多等时间）。
func (e *Engine) semanticSampleWarnings(ctx context.Context, texts []string,
	langTranslations map[string]map[string]string, langs []string) (flagged []string, warnings []string) {
	if e == nil || e.SemEval == nil {
		return nil, nil
	}
	n := semanticSampleCount()
	if n <= 0 {
		return nil, nil
	}
	timeout := semanticSampleTimeout()
	for _, lc := range langs {
		tr := langTranslations[lc]
		if len(tr) == 0 {
			continue
		}
		candidates := semanticSampleCandidates(texts, tr)
		idxs := semanticSampleIndexes(candidates, n)
		if len(idxs) == 0 {
			continue
		}
		for _, idx := range idxs {
			src := texts[idx]
			// 平台承担标记：判据内部的模型调用只落留痕行，不进客户余额/日额。
			callCtx, cancel := context.WithTimeout(llm.WithPlatformCost(ctx, llm.PlatformSemanticSample), timeout)
			pass, reason, err := e.SemEval.EvaluateVerdict(callCtx, src, tr[src], lc)
			cancel()
			if err != nil {
				// 不可用 ≠ 不合格：一次抖动不许把整单打成"有问题的译文"。
				warnings = append(warnings, formatSemanticUnavailable(lc, idx+1, err))
				observability.Warn(ctx, "语义抽检不可用（fail-open，不标记该语言）",
					"lang", lc, "segment", idx+1, "error", err.Error())
				continue
			}
			if pass {
				continue
			}
			flagged = append(flagged, lc)
			warnings = append(warnings, formatSemanticFlagged(lc, idx+1, reason))
			observability.Warn(ctx, "语义抽检未通过（不自动重译，交人工判断）",
				"lang", lc, "segment", idx+1, "reason", reason)
			break // 该语言已有结论，不再为同一语言多花调用
		}
	}
	return flagged, warnings
}

// langNameOrCode 语言显示名（取 config.LangNames 的唯一事实源）；查不到就回语言码本身。
// 客户文案里出现裸 `he` 比"希伯来语"难读，但也不能因此自造一张映射表（那是第二把尺子）。
func langNameOrCode(lang string) string {
	if n := strings.TrimSpace(config.LangNames[lang]); n != "" {
		return n
	}
	return lang
}

// formatSemanticFlagged 客户可见的失败文案（只报事实，不承诺"稍后重试/人工复核"——AGENTS §一·19）。
func formatSemanticFlagged(lang string, segment int, reason string) string {
	msg := "语义抽检未通过：" + langNameOrCode(lang) + " 第 " + strconv.Itoa(segment) + " 段译文与源文意思不一致"
	if r := strings.TrimSpace(reason); r != "" {
		msg += "（" + r + "）"
	}
	return msg
}

// formatSemanticUnavailable 抽检不可用的警告（口径与"未通过"分开：一个是"没测到"，一个是"测出来有问题"）。
func formatSemanticUnavailable(lang string, segment int, err error) string {
	return "语义抽检不可用：" + langNameOrCode(lang) + " 第 " + strconv.Itoa(segment) +
		" 段本次未判定（不影响交付）：" + err.Error()
}

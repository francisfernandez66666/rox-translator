// ============ 本文件职责中文说明 ============
// 复核／改写腿的**失败原因码、健康面状态词、熔断与批量档位**的唯一实现处。
//
// 背景（2026-12-04 工单 T20261202163403KCP 复盘）：复核档是推理模型，思考链与正文共享
// max_tokens；旧形态预算按初翻那把尺子定档（2048），现网实测 250 字输入能烧掉 8131 字符
// 思考 ⇒ 正文为空、finish=length，而日志里只留一句「返回空产物」——**读的人分不清**
// "模型太慢"、"上游没拨通"、"预算被思考吃光"、"上层把这一单取消了"这四种成因，
// 于是每一种的修法都无从下手。本文件把这条链的读数收成对外契约：
//
//	① 十档原因码（逐字钉在单测里，AGENTS §13 同族）；
//	② 健康面五档状态词（off / degraded / backoff / ok / unknown，与 ocr_fix 同形）；
//	③ 零产出熔断（只计真拨过的失败，冷却到期自己恢复——只有进没有出的熔断是第二起事故）；
//	④ 批量段数档位（env > 库内小写键 > 代码缺省，钳位只有一处）。
//
// ⚠️ 本文件刻意**不**给复核腿关思考（用户裁决 2：思考要留着，只是不许进结果、且要计费）。
// ========================================
package engine

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"translator/internal/config"
	"translator/internal/llm"
	"translator/internal/observability"
)

// 复核腿失败原因码（**对外排障契约**：逐字钉在 review_reason_gate_test.go 里，改字即红）。
//
// 为什么这十档必须分开：它们对应的**动作完全不同**——
//
//	timeout / rate_limited / upstream ⇒ 看上游与网关（等/换/查）；
//	auth                             ⇒ 换 Key（重拨一万次也不会好）；
//	budget_exhausted                 ⇒ 抬预算（这一次的加宽动作就写在 D3 里）；
//	truncated                        ⇒ 产物半截，绝不能交付（保上一版）；
//	empty                            ⇒ 模型确实没给内容（问法与模型能力）；
//	cancelled                        ⇒ 上层把这一单放弃了（不是模型慢）；
//	off / no_stage_model             ⇒ 配置面（别去修模型）。
const (
	reviewOff         = "off"              // 运营关（ReviewEnabled=false）
	reviewNoStage     = "no_stage_model"   // 没配复核阶段模型（→ 健康面 degraded）
	reviewTimeout     = "timeout"          // ctx 或传输超时
	reviewRateLimited = "rate_limited"     // 429
	reviewAuth        = "auth"             // 401/403
	reviewBudgetDead  = "budget_exhausted" // 空 + finish=length + completion≈budget
	reviewTruncated   = "truncated"        // 非空但 finish=length（或空但用量没顶到预算）
	reviewEmpty       = "empty"            // 空 + finish=stop
	reviewUpstream    = "upstream"         // 其它非空 err
	reviewCancelled   = "cancelled"        // 上层取消（不是模型慢）
)

// reviewFailureReason 把一次复核调用的结果归成一档原因码；空串＝可用。
//
// 参数：ctx=调用上下文（判取消）；err=调用错误；content=产物；finish=finish_reason；
// budget=本次 max_tokens；completion=本次真实输出 token（由 llm.WithUsageProbe 观察）。
//
// ★ 判定顺序钉死：**先判预算耗尽，再判普通空/截断**。
//
//	空产物 + finish=length 有两种成因：思考把预算吃光（可加宽重拨）与上游提前收尾（不可救）。
//	两者的读数都长得像"空"，顺序反了就会把"抬预算能救"的那一档写成"截断"直接放弃。
func reviewFailureReason(ctx context.Context, err error, content, finish string, budget int, completion int64) string {
	if err != nil {
		return reviewErrorReason(ctx, err)
	}
	if strings.TrimSpace(content) == "" {
		if finish == "length" && budget > 0 && completion >= int64(budget)*95/100 {
			return reviewBudgetDead
		}
		if finish == "length" {
			return reviewTruncated
		}
		return reviewEmpty
	}
	if finish == "length" {
		return reviewTruncated
	}
	return ""
}

// reviewErrorReason 把 error 归成一档（与 reviewFailureReason 分开只为让顺序一眼看全）。
func reviewErrorReason(ctx context.Context, err error) string {
	// 上层取消优先于一切：它不是模型的问题，也不该计进熔断（AGENTS §21 ocr_fix 同口径）。
	if ctx != nil && ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
		return reviewCancelled
	}
	if errors.Is(err, context.Canceled) {
		return reviewCancelled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return reviewTimeout
	}
	var se *llm.StatusError
	if errors.As(err, &se) {
		switch se.Code {
		case 429:
			return reviewRateLimited
		case 401, 403:
			return reviewAuth
		}
	}
	if isRateLimited(err) {
		return reviewRateLimited
	}
	if isAuthErr(err) {
		return reviewAuth
	}
	// ★ 只把"真到点"归 timeout（url.Error 包着的超时 Timeout()=true 仍会被 isTimeoutErr 抓到）。
	// 连接被重置 / DNS 解析失败 / 连接被拒属于**上游不可达**，动作是"查上游"而不是"抬超时"——
	// 旧写法把 isNetworkError 一起算进 timeout，会让排障的人对着一个根本没超时的故障去调预算。
	if isTimeoutErr(err) {
		return reviewTimeout
	}
	return reviewUpstream
}

// isTimeoutErr 判断错误链里是否带"超时"语义（net.Error.Timeout / 文案兜底）。
// 与 isNetworkError 分开：网络不可达与"等到点了"在排障上动作不同（前者查路由、后者抬超时或走流式）。
func isTimeoutErr(err error) bool {
	if err == nil {
		return false
	}
	var ne interface{ Timeout() bool }
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "timeout") || strings.Contains(low, "timed out") ||
		strings.Contains(low, "deadline exceeded")
}

// isAuthErr 判断是否为 401/403（凭证失效）。与 llm.IsAuthError 同一口径的薄封装：
// 本包已有 isRateLimited/isServerError 的形制，这里只补一个"凭证"档给原因码用。
func isAuthErr(err error) bool {
	return llm.IsAuthError(err)
}

// errText 把 error 转成日志字段：nil 出空串。
//
// 旧形态在日志里写 `fmt.Sprint(err)`，nil 会打成 `"<nil>"` ⇒ 「模型返回空产物」那一档
// 在日志上看起来像一次真实错误（现网 87/207 条复核失败就是这么来的）。
// 读数要为事实背书：没有错误就说没有，别让排障的人去查一个不存在的上游故障。
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// reviewChatOnce 执行**一次**复核调用，并把这一次的真实输出 token 取回来。
//
// 为什么需要 reviewChatOnce 而不是直接调 e.LLM.CallChat：
// `budget_exhausted` 那一档的判据是「finish=length 且 completion 顶到预算的 95%」，
// 而 CallChat/StreamChat 的返回值里没有用量（用量走共享的 UsageCollector，只有累计值）。
// ⇒ 用 llm.WithUsageProbe 在**这一次调用**的作用域里取一个局部变量，与计费归集同源同值。
//
// ★ D4：ctx 里挂了内层 sink 就走 StreamChat（目的不是给用户看，而是让响应头先到，
// 从而绕开 Transport 上写死的 60s ResponseHeaderTimeout）；流式失败**透明回退**非流式，
// 绝不把"这家网关不支持流式"写成"这一轮没有复核"。
func (e *Engine) reviewChatOnce(ctx context.Context, base, key, model string,
	messages []map[string]string, budget int) (content, finish string, err error, completion int64) {
	callCtx := llm.WithUsageProbe(ctx, func(_, out int64) { completion = out })
	// ★ 方案 C：本次调用的输入 token 估算只走唯一估算口 ScriptTokens
	// （costmodel.go；禁另写 runes/4——那是第二把尺子）。
	est := 0
	for _, m := range messages {
		est += int(ScriptTokens(m["content"]))
	}
	// ★ 方案 C：TPM 预算闸。不通过 ⇒ 本次**不发请求**，返回一次类型化 429
	// （既有五处分档自动按"限流"处理）。
	if !e.adaptiveTokenBudget(ctx, base, model, key, est) {
		return "", "", errAdaptiveTPMBudget(), completion
	}
	// ★ 方案 D3：域级并发闸。拿槽在 Wait 之前、CallChat 之后释放（defer）。
	release, aerr := e.adaptiveAcquire(ctx, base, model, key)
	if aerr != nil {
		return "", "", aerr, completion
	}
	if release != nil {
		defer release()
	}
	if sink := streamSinkInnerFromCtx(callCtx); sink != nil {
		// ★ 工单150 §七 E3：拨号前按域等待，回来按结果更新 AIMD（429 乘性减/成功加性增）。
		if werr := e.adaptiveWaitBefore(ctx, base, model, key, e.adaptiveReviewDefaultRPM()); werr != nil {
			return "", "", werr, completion
		}
		c, f, serr := e.LLM.StreamChat(callCtx, base, key, model, messages, budget, e.Cfg.FallbackTemp, sink)
		e.adaptiveObserve(ctx, base, model, key, serr)
		e.adaptiveNoteTokens(base, model, key, int(completion))
		if serr == nil {
			// ★ 2026-12-04 D7 第 3 道闸（接线点①）：复核回执进门就剥内联思考标签。
			//   放在这里而不是各采纳点，是因为**三条复核腿（单段/批量/文件救援）都从这条函数取回执**；
			//   剥空 ⇒ 交 reviewFailureReason 判 empty，而不是把"剥空"当成"译文是空串"混过去。
			return stripReasoningTags(c), f, nil, completion
		}
		// ⚠️ 这一档的已知分叉：回退之前可能已经吐出去半截稿（收不回），而 done 是非流式那一份。
		// 方向上是"多看了半截"而不是"少看了内容"，并且必须出声——
		// 否则"网关不支持流式"这个传输问题会静默退化成"复核腿没生效"的功能问题。
		observability.Warn(ctx, "复核流式腿失败，已透明回退非流式（本段 delta 与 done 可能不同一份）",
			"err", serr.Error(), "budget", budget)
	}
	// ★ 工单150 §七 E3：非流式支同域等待 + 观测（与流式支同一把控制器）。
	if werr := e.adaptiveWaitBefore(ctx, base, model, key, e.adaptiveReviewDefaultRPM()); werr != nil {
		return "", "", werr, completion
	}
	content, finish, err = e.LLM.CallChat(callCtx, base, key, model, messages, budget, false, e.Cfg.FallbackTemp)
	e.adaptiveObserve(ctx, base, model, key, err)
	e.adaptiveNoteTokens(base, model, key, int(completion))
	// ★ 2026-12-04 D7 第 3 道闸（接线点①，非流式那一支）：与上面流式支同一口径。
	return stripReasoningTags(content), finish, err, completion
}

// reviewStreamCtx 给"没有前端 sink"的复核腿装一个**丢弃 sink**（D4）。
//
// 只为一件事：让响应头先到，从而绕开 60s ResponseHeaderTimeout（现网 40–125s 那族超时的唯一正解）。
// 三条口径：
//
//	① 已经有内层 sink（ReviewTranslation 在 pro 档给客户出声那一支）时**不覆盖**——
//	   覆盖＝把"客户能看到的审校稿"变成丢弃；
//	② `REVIEW_STREAM_FIRST=0|off|false` 时不装（应急退回纯非流式）；
//	③ 装的是**内层单参 sink**（streamSinkInnerKey）：**禁止**复用 WithStreamSuppressed
//	   （那个键的语义是"抑制初翻腿的流式输出"，会让同一条链上的初翻腿一起静默，
//	   而那条链没有 sink、症状不可见——两条语义混成一个开关就是 AGENTS §一·11 那族）。
func reviewStreamCtx(ctx context.Context) context.Context {
	if !reviewStreamFirst() || streamSinkInnerFromCtx(ctx) != nil {
		return ctx
	}
	return withStreamSinkInner(ctx, func(string) {})
}

// reviewRedialBudget 「预算被思考吃光」那一档的加宽：×2，上限 reviewBudgetCeiling×2。
// 2026-12-06：现网工单 137 的 2 万字符思考在 8192 档吐不出正文，上限随主预算抬到 32768；
// 重拨仍空时由批量腿的拆半重试兜底，不在这里无限加码。
func reviewRedialBudget(budget int) int {
	n := budget * 2
	const cap = reviewBudgetCeiling * 2
	if n > cap {
		n = cap
	}
	return n
}

// reviewReasonAllowsSplit 只有「模型答了但没给可用正文」这一族才拆半重试。
// 限流/鉴权/超时/取消拆批只会重复白拨（尤其同一把 Key 正在被限），一律不拆。
func reviewReasonAllowsSplit(reason string) bool {
	switch reason {
	case reviewBudgetDead, reviewTruncated, reviewEmpty:
		return true
	}
	return false
}

// reviewDial 执行一次复核调用；若判成「预算被思考吃光」则做**一次** 2× 加宽重拨。
//
// 为什么只重拨一次：`budget_exhausted` 与"上游提前收尾"在读数上长得像，
// 加宽一次仍空 ⇒ 那就是模型真答不出（再抬预算只是把白等拉长），必须收手并如实记档。
// 为什么重拨不算"第二次尝试"：它是同一次尝试的加宽，不是新一轮（B 包的 3 次账本不含它）。
// 返回：content / finish / err / 实际使用的预算 / 最终原因码（空串＝可用）。
func (e *Engine) reviewDial(ctx context.Context, base, key, model string,
	messages []map[string]string, budget int) (string, string, error, int, string) {
	content, finish, err, completion := e.reviewChatOnce(ctx, base, key, model, messages, budget)
	reason := reviewFailureReason(ctx, err, content, finish, budget, completion)
	if reason == reviewBudgetDead {
		nb := reviewRedialBudget(budget)
		observability.Warn(ctx, "复核腿输出预算被思考吃光，加宽预算重拨一次",
			"budget", budget, "retry_budget", nb, "completion", completion)
		content, finish, err, completion = e.reviewChatOnce(ctx, base, key, model, messages, nb)
		budget = nb
		reason = reviewFailureReason(ctx, err, content, finish, budget, completion)
	}
	// ★ 2026-12-07 补腿：**限流**也做一次"同尺寸"延迟重拨。
	//   背景（现网 job124 实测）：复核批并发化后 18 个批在 6 秒内齐发，同一把 Key 被 RPM 限流，
	//   13 个批瞬间 rate_limited，而 12-06 的口径是"限流不拆、保留原译文" ⇒ 整篇润色直接归零。
	//   这里刻意**不拆半**（拆分只会更密集地撞限流），只是等一个退避窗口后用**同样的 messages 与预算**
	//   再打一枪；`REVIEW_RATE_LIMIT_BACKOFF_MS=0` 可关闭（回滚到"限流即放弃"）。
	// 是否**允许重拨**只看档位本身（0=关闭，回滚到"限流即保留原译文"）。
	// ★ 2026-12-14 修正：E3 只该"跳过固定睡眠"，绝不能连重拨一起跳过——
	//   AIMD 开档时 reviewRateLimitBackoffFor(e) 返回 0（下一枪前的 adaptiveWaitBefore
	//   已按域退避过，再固定睡一遍是白等两遍），但重拨本身仍必须发生，否则整篇润色
	//   在 429 后直接归零（这正是 12-07 加这条重拨要救的现网形态）。
	if reason == reviewRateLimited && len(messages) > 0 && reviewRateLimitBackoff() > 0 {
		if wait := reviewRateLimitBackoffFor(e); wait > 0 {
			observability.Warn(ctx, "复核腿被限流，退避后同尺寸重拨一次",
				"wait_ms", wait.Milliseconds(), "budget", budget)
			if !sleepCtx(ctx, wait) {
				return content, finish, err, budget, reason // ctx 已取消：如实返回限流原因
			}
		}
		content, finish, err, completion = e.reviewChatOnce(ctx, base, key, model, messages, budget)
		reason = reviewFailureReason(ctx, err, content, finish, budget, completion)
	}
	// ★ 2026-12-13 E2：把这一枪的失败原因上报给救援梯（ctx 上没装 sink 时它什么也不做，
	//   所以主链/门禁那五处调用点零改动）。救援梯据此做"连续限流收手"。
	noteRescueFailure(ctx, reason)
	return content, finish, err, budget, reason
}

// reviewRateLimitBackoffFor 是 `reviewRateLimitBackoff()` 的"按引擎开档"版本（工单150 §七 E3）：
//
// AIMD 开档时它返回 0——`reviewChatOnce` 之前已经过 `adaptiveAcquire`/`Wait` 的按域退避，
// 再睡固定窗口就是"白等两遍"；关档（`ADAPTIVE_RATE_LIMIT=0` 回滚档）时逐字恢复旧行为。
// 自由的 `reviewRateLimitBackoff()` 保留原样：它是档位本身（env 解析），不掺运行期开关。
func reviewRateLimitBackoffFor(e *Engine) time.Duration {
	if adaptiveRateLimitEnabled(e) {
		return 0
	}
	return reviewRateLimitBackoff()
}

// reviewRateLimitBackoff 限流退避窗口：env `REVIEW_RATE_LIMIT_BACKOFF_MS`，默认 3000ms，钳 0–15000。
// 0 = 关闭该重拨（回滚档，行为与 12-06 的"限流即保留原译文"完全一致）。
// 为什么默认 3s：现网 429 是 RPM 型突发，等一个窗口就能过；等太久会把"整单 40 分钟"重新拉长。
// ⚠️ 这里**不能**用 envPositiveInt：0 是合法的"关闭"档，而 envPositiveInt 会把 0 当非法回默认。
func reviewRateLimitBackoff() time.Duration {
	n := 3000
	if v := strings.TrimSpace(os.Getenv("REVIEW_RATE_LIMIT_BACKOFF_MS")); v != "" {
		if x, err := strconv.Atoi(v); err == nil && x >= 0 {
			n = x
		}
	}
	if n > 15000 {
		n = 15000
	}
	return time.Duration(n) * time.Millisecond
}

// reviewStreamFirst 流式优先的应急回滚开关：`REVIEW_STREAM_FIRST=0|off|false` ⇒ 退回纯非流式。
// 默认开：40–125 s 那一族超时的唯一正解是"让响应头先到"，而不是把全站共用的
// ResponseHeaderTimeout 从 60 s 抬大（那会让所有腿都更久才失败）。
func reviewStreamFirst() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("REVIEW_STREAM_FIRST"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// ============ 思考内容隔离（D7 第 3 道闸） ============

// stripReasoningTags 剥掉内联的思考段；剥完为空 ⇒ 调用方按 empty 处理（不是"译文是空串"）。
//
// 有的网关不守 reasoning_content 字段，直接把思考塞进正文（`<thought>…</thought>正文`）。
// 这类产物如果直接交付，客户会在译文里读到模型的自我盘算——比"没有译文"坏得多。
// 三道闸分工（D7）：① 类型隔离（ReasoningContent 与 Content 两字段）；
// ② 流式隔离（SSE 只拼 delta.content）；③ 本函数（内联标签）。
func stripReasoningTags(s string) string {
	for {
		low := strings.ToLower(s)
		start, closeTag := -1, ""
		for _, pair := range [][2]string{
			{"<thought", "</thought>"},
			{"<thinking", "</thinking>"},
			{"<reasoning", "</reasoning>"},
		} {
			i := strings.Index(low, pair[0])
			if i < 0 || (start >= 0 && i >= start) {
				continue
			}
			start, closeTag = i, pair[1]
		}
		if start < 0 {
			return s
		}
		// 闭标签缺失 ⇒ 从这里到结尾全是思考，整段丢掉。
		rel := strings.Index(low[start:], closeTag)
		if rel < 0 {
			return s[:start]
		}
		s = s[:start] + s[start+rel+len(closeTag):]
	}
}

// ============ 熔断与档位（D6） ============

// reviewFailStreak 触发复核腿熔断的**连续失败轮数**（默认 3，钳 1–10）。
// 档位三级：env `REVIEW_FAIL_STREAK` ＞ `system_config.review_fail_streak` ＞ 3。
// **不收 0**：0 会被 ConfigInt 读成"库里没表态"，于是运营以为关掉了、实际仍是默认值
// （关熔断的唯一出口是 REVIEW_BACKOFF_OFF=1，见 reviewBackoffOff）。
func (e *Engine) reviewFailStreak() int {
	if v := strings.TrimSpace(os.Getenv("REVIEW_FAIL_STREAK")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return clampInt(n, 1, 10)
		}
	}
	n := 3
	if e != nil && e.St != nil {
		n = e.St.ConfigInt("review_fail_streak", 3)
	}
	return clampInt(n, 1, 10)
}

// reviewBackoff 熔断后的冷却时长（默认 300s，钳 1–3600s）。
// 档位三级：env `REVIEW_BACKOFF_SEC` ＞ `system_config.review_backoff_sec` ＞ 300。
//
// 下界取 1s 的唯一理由与 ocr_fix 同：让"冷却到期会自己再试一次"这条判据能被单测真跑到。
// 一个只有进没有出的熔断，本身就是第二起事故。
func (e *Engine) reviewBackoff() time.Duration {
	if v := strings.TrimSpace(os.Getenv("REVIEW_BACKOFF_SEC")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return time.Duration(clampInt(n, 1, 3600)) * time.Second
		}
	}
	n := 300
	if e != nil && e.St != nil {
		n = e.St.ConfigInt("review_backoff_sec", 300)
	}
	return time.Duration(clampInt(n, 1, 3600)) * time.Second
}

// reviewBackoffOff 熔断应急关闭（`REVIEW_BACKOFF_OFF=1`）。
// 刻意与"把秒数设成 0"分开：0 一旦同时表示"立刻重试"与"永不再试"，两者必然打架。
func reviewBackoffOff() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("REVIEW_BACKOFF_OFF"))) {
	case "1", "on", "true", "yes":
		return true
	}
	return false
}

// reviewBatchMax 复核批量腿的单批段数上限（env `REVIEW_BATCH_MAX` ＞ 库内 `review_batch_max` ＞ 15）。
//
// 区间 5–20，**不收 0**：0 会被 ConfigInt 读成"库里没表态"，于是运营以为关掉了、实际仍是 15。
// 回滚到旧口径就存 20（旧实现一批最多 20 段）。
func (e *Engine) reviewBatchMax() int {
	if v := strings.TrimSpace(os.Getenv("REVIEW_BATCH_MAX")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return clampInt(n, 5, 20)
		}
	}
	n := 15
	if e != nil && e.St != nil {
		n = e.St.ConfigInt("review_batch_max", 15)
	}
	return clampInt(n, 5, 20)
}

// reviewCooling 复核腿是否处于零产出冷却窗口内。**唯一读点**——
// 拨不拨（三条腿的入口）与健康面报什么词（ReviewHealth）必须问同一个问题，
// 两处各判一次迟早长出一句"health 说 ok、实际根本没拨"。
func (e *Engine) reviewCooling() bool {
	if reviewBackoffOff() {
		return false
	}
	return e.reviewBreaker().IsOpen()
}

// reviewBreaker 取（并按需建）复核腿的熔断器。懒建理由与 ocr_fix 同：
// `Engine{}` 零值在单测与启动早期都要能用；参数在那一刻从 env 读，改 env 需重启生效。
func (e *Engine) reviewBreaker() *Breaker {
	e.reviewBreakMu.Lock()
	defer e.reviewBreakMu.Unlock()
	if e.reviewBreak == nil {
		e.reviewBreak = NewBreaker(e.reviewFailStreak(), e.reviewBackoff())
	}
	return e.reviewBreak
}

// reviewNoteOutcome 按本轮是否拿到可用产物记一笔：成功即清零，失败计一次。
//
// 只在**真拨过**之后调用（off / no_stage_model 那些提前返回的分支压根没拨＝没资格记账，
// 否则一次配置缺项就能把这条腿押进冷却）。
// `cancelled` 同样不计：那是**上层把这一单放弃了**（客户关页面/工单被撤），
// 不是复核模型答不出；把它记进熔断，会让一次批量撤单把全站的复核腿一起押进冷却。
func (e *Engine) reviewNoteOutcome(ctx context.Context, ok bool, reason string) {
	if reviewBackoffOff() {
		return
	}
	if ok {
		e.reviewBreaker().Reset()
		return
	}
	if reason == reviewCancelled {
		return
	}
	if e.reviewBreaker().Fail("review_no_output") {
		observability.Warn(ctx, "复核腿连续零产出，进入冷却",
			"streak", e.reviewFailStreak(), "backoff_sec", int(e.reviewBackoff().Seconds()),
			"reason", "review_no_output")
	}
}

// ReviewHealth 健康面状态词：off / degraded / backoff / ok / unknown。
//
// 五档各自的动作不同（与 ocr_fix 四档同形，多一个 unknown）：
//
//	off      ⇒ 正常态（运营关了），别去修；
//	degraded ⇒ 该有人去配复核阶段模型（管理台模型配置第 ② 张卡）；
//	backoff  ⇒ 配了但连续零产出、正在冷却，动作是**等**（到期自己会再试）；
//	ok       ⇒ 显式配了且能用；
//	unknown  ⇒ 启动早期/存储未就绪，不判。
func (e *Engine) ReviewHealth(ctx context.Context) string {
	if e == nil {
		return "unknown"
	}
	if !e.ReviewEnabled(ctx) {
		return "off"
	}
	if e.St == nil {
		return "unknown"
	}
	if _, _, _, ok := e.resolveStageModel(ctx, config.StageReview); !ok {
		return "degraded"
	}
	if e.reviewCooling() {
		return "backoff"
	}
	return "ok"
}

// clampInt 把 n 夹进 [lo, hi]。
func clampInt(n, lo, hi int) int {
	if n < lo {
		n = lo
	}
	if n > hi {
		n = hi
	}
	return n
}

// ============ 管理台回显用的三个薄导出口（R1） ============
//
// 为什么必须导出：`/api/admin/config/review` 的回显口径是"现读**读侧钳位后**的生效值"，
// 而钳位实现只在这三个包内函数里。handler 若自己再算一遍 min/max 就是第二把尺子
// （AGENTS §一·11 那族），改一侧漏一侧＝回显与链路各说各话。
// 这三个函数**只读**，不参与翻译链，也不得被判定逻辑调用。

// ReviewFailStreak 回显熔断触发轮数（读侧钳位后）。
func (e *Engine) ReviewFailStreak() int { return e.reviewFailStreak() }

// ReviewBackoffSec 回显熔断冷却秒数（读侧钳位后）。
func (e *Engine) ReviewBackoffSec() int { return int(e.reviewBackoff().Seconds()) }

// ReviewBatchMax 回显批量腿单批段数上限（读侧钳位后）。
func (e *Engine) ReviewBatchMax() int { return e.reviewBatchMax() }

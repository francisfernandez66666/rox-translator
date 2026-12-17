// ============ error_hook.go · 职责说明 ============
// S5「模型报错可观测」的**唯一上报口**（★ 2026-11-29）。
//
// 背景（现网实证）：上游 401/欠费/超时/解码失败发生时，链路只会把错误一层层往上抛，
// 最终表现是「客户说译文没出来」，而超管后台没有任何读数——运营既不知道是哪一家供应商、
// 哪个模型、哪一档出的问题，也不知道是第一次还是已经连续失败一小时。
//
// 三条口径（改这一族之前必读）：
//  1. **脱敏是硬约束**：事件里只允许 provider host、model、kind、status、stage 与
//     截断到 160 字的错误片段。**绝不允许**出现 apiKey、完整响应体、客户原文——
//     这些字段一旦进了站内信/后台，就成了一条从内部面板导出客户数据的通道。
//  2. **fail-soft**：observer 未注册、observer 自己 panic、上报失败 ⇒ 一律吞掉并只留一行
//     observability.Warn。上报是旁路观测，任何情况下都不许影响模型调用主链。
//  3. **一个咽喉**：所有上报都经 `reportLLMError`，判定/去重/投递在 api 层一处完成。
//     在 client.go 各处直接写日志/写库＝第二把尺子（同 AGENTS §一·13 守卫链纪律）。
//
// ============================================================
package llm

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"translator/internal/observability"
)

// ErrorEvent 一次上游失败事件（已脱敏）。字段口径：
//   - Provider：endpoint 的 host（不含路径/查询串，避免把带签名的 URL 带出去）；
//   - Model：请求里的模型名（运营换档时要能一眼看出打的是哪个）；
//   - Kind：chat / stream / embed 三类调用腿；
//   - Status：HTTP 状态码；0 表示非 HTTP 类失败（超时/网络/解码）；
//   - Stage：ctx 上的阶段标记（ai_initial/review/ocr_fix…），空串表示未标注；
//   - Detail：错误片段（已脱敏、≤160 字）。
type ErrorEvent struct {
	Provider string    `json:"provider"`
	Model    string    `json:"model"`
	Kind     string    `json:"kind"`
	Status   int       `json:"status"`
	Stage    string    `json:"stage,omitempty"`
	Detail   string    `json:"detail"`
	At       time.Time `json:"at"`
}

// ErrorObserver 接收脱敏后的事件（api 层实现去重/缓冲/站内信）。
type ErrorObserver func(ErrorEvent)

// 本组变量是上游错误分类的可读档位名，日志与排障共用同一组字面量。
var (
	errObserverMu sync.RWMutex
	errObserver   ErrorObserver
)

// SetErrorObserver 注册/清除（传 nil）错误观察者。进程级单例：重复注册以后一次为准。
// 为什么不是每个 Client 一个：错误是"这家供应商/这个模型此刻坏了"的全局事实，
// 按 Client 分开会让同一故障在多个客户端各报一遍（站内信刷屏）。
func SetErrorObserver(fn ErrorObserver) {
	errObserverMu.Lock()
	defer errObserverMu.Unlock()
	errObserver = fn
}

// currentErrorObserver 读快照（持读锁，避免与热更新竞争）。
func currentErrorObserver() ErrorObserver {
	errObserverMu.RLock()
	defer errObserverMu.RUnlock()
	return errObserver
}

// reportLLMError 上报一次上游失败（唯一咽喉）。
//
// 参数：ctx=调用方 ctx（取阶段标记）；kind=chat/stream/embed；endpoint=完整地址（只取 host）；
// model=模型名；err=原始错误（**只**用于提取状态码与脱敏片段）。
func reportLLMError(ctx context.Context, kind, endpoint, model string, err error) {
	if err == nil {
		return
	}
	obs := currentErrorObserver()
	if obs == nil {
		return // 未注册＝不启用（生产由 cmd/server 注册；单测/工具不注册时不产生任何副作用）
	}
	ev := ErrorEvent{
		Provider: providerHost(endpoint),
		Model:    strings.TrimSpace(model),
		Kind:     kind,
		Stage:    UsageStageFromCtx(ctx),
		At:       time.Now(),
	}
	ev.Status, ev.Detail = classifyLLMError(err)
	// observer 自己的 panic 也不许击穿模型调用链（旁路观测的底线）。
	defer func() {
		if r := recover(); r != nil {
			observability.Warn(ctx, "模型错误观察者 panic（已忽略，不影响调用主链）", "panic", r)
		}
	}()
	obs(ev)
}

// failChat / failStream / failEmbed 是 client.go 上游失败返回点的统一写法：
// 「先上报、再原样返回」——返回的 err 一个字符都不改（调用方的错误判定/重试口径不变）。
// ★ 只包**上游失败**；OnUsage（余额不足等计费错误）与 ctx 取消**不**走这里——
// 那两类不是"模型坏了"，混进来会让超管对着一条余额告警去查供应商。
func failChat(ctx context.Context, endpoint, model string, err error) (string, string, error) {
	reportLLMError(ctx, "chat", endpoint, model, err)
	return "", "", err
}

// failStream 把流式调用失败归一成统一错误文案与档位，不重试、只上报。
func failStream(ctx context.Context, endpoint, model string, err error) (string, string, error) {
	reportLLMError(ctx, "stream", endpoint, model, err)
	return "", "", err
}

// failEmbed 把向量化调用失败归一成统一错误与空结果，避免调用方各自拼文案。
func failEmbed(ctx context.Context, endpoint, model string, err error) ([][]float32, error) {
	reportLLMError(ctx, "embed", endpoint, model, err)
	return nil, err
}

// providerHost 从 endpoint 里只取 host（失败回空串，绝不把带签名的 URL 原样带出去）。
func providerHost(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return u.Host
}

// classifyLLMError 把错误拆成（HTTP 状态码, 脱敏片段）。
// 状态码 0＝非 HTTP 类（超时/网络/解码/空流），详情里点明是哪一族。
func classifyLLMError(err error) (int, string) {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Code, redactErrorDetail(se.Error())
	}
	// 超时/取消：context 的错误链里能认出（供应商侧超时也常是 url.Error 包着 context.DeadlineExceeded）。
	if errors.Is(err, context.DeadlineExceeded) {
		return 0, "timeout: " + redactErrorDetail(err.Error())
	}
	if errors.Is(err, context.Canceled) {
		return 0, "canceled: " + redactErrorDetail(err.Error())
	}
	if errors.Is(err, errNoStreamUsage) {
		return 0, "no_usage: " + redactErrorDetail(err.Error())
	}
	return 0, redactErrorDetail(err.Error())
}

// redactDetailMax 详情上限（字符数）。取 160：够看清供应商那句报错，又装不下一整段响应体。
const redactDetailMax = 160

// 本组变量是错误回调链的兜底实现，随环境装配可替换。
var (
	// 常见密钥形态：sk-xxx / Bearer xxx / 32 位以上 hex 或 base64 串。
	// 这不是"防住所有形态"（不可能），而是把**最可能被顺手打出来的那几类**抹掉。
	reSecretSk     = regexp.MustCompile(`sk-[A-Za-z0-9_\-]{6,}`)
	reSecretBearer = regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._\-]+`)
	reSecretLong   = regexp.MustCompile(`\b[A-Fa-f0-9]{32,}\b|\b[A-Za-z0-9+/_\-]{40,}={0,2}\b`)
)

// redactErrorDetail 脱敏 + 压成单行 + 截断。
// 为什么压成单行：后台是表格/卡片，换行会把一行事件撑成一段，且便于日志单行 grep。
func redactErrorDetail(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = reSecretSk.ReplaceAllString(s, "sk-<redacted>")
	s = reSecretBearer.ReplaceAllString(s, "Bearer <redacted>")
	s = reSecretLong.ReplaceAllString(s, "<redacted>")
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > redactDetailMax {
		r := []rune(s)
		s = string(r[:redactDetailMax]) + "…"
	}
	return s
}

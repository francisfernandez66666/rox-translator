// ============ 本文件职责中文说明 ============
// S5「模型报错可观测」的 api 侧落点（★ 2026-11-29）。
//
// 为什么需要这一层：llm 包只能知道"这一次调用失败了"，它不知道"这个故障值不值得叫醒运营"。
// 判定（哪些算故障、多频繁才算新事件、发给谁、在后台哪一栏展示）全部收在本文件一处；
// llm 侧只经 `reportLLMError` 上报脱敏后的事件（见 internal/llm/error_hook.go）。
//
// 三条硬口径（改这一族之前必读）：
//  1. **去重窗口 60s、键＝(kind, status, model)**：上游 401 时一条流水线上每一行都会失败，
//     不去重＝一分钟几百条站内信，运营会关掉铃铛，而那正好是这条链路存在的理由。
//     窗口内重复命中**只累加计数**（出栈带 `hits`），不再写缓冲、不再发通知。
//  2. **fail-soft**：本文件的任何失败（告警写库失败、站内信没人可发）都只留一行 WARN，
//     绝不影响模型调用主链——它是旁路观测，不是业务步骤。
//  3. **脱敏在 llm 侧完成**：这里拿到的 ErrorEvent 里没有 apiKey、没有完整响应体。
//     本文件**禁止**再去拼 endpoint/请求体——拼一次就是把一条导出通道装回来。
//
// 展示面：
//   - `GET /api/system/model-errors`（仅平台超管）：最近事件（新到旧，最多 50 条）；
//   - `GET /api/system/health` 的 `model_errors` 字段（仅平台超管）：只给汇总读数
//     （总数／未恢复的键数／最近一条时间），租户管理员那一档**整条键缺席**——
//     供应商名与模型名是平台内部事实，不该出现在客户面（同 AGENTS §一·11 平台成本只在超管面出栈）。
//
// ============================================
package api

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"translator/internal/auth"
	"translator/internal/llm"
	"translator/internal/observability"
	"translator/internal/store"
)

// ============ 环形缓冲 + 去重窗口 ============

const (
	// modelErrorRingSize 后台展示的最近事件条数。取 50：够看清"最近一小时哪几家在坏"，
	// 又不至于让一个整夜故障把第一屏全占满（更久远的排障看 journal）。
	modelErrorRingSize = 50
	// modelErrorDedupWindow 同一 (kind, status, model) 的去重窗口。
	// 取 60s：上游整条不通时，每分钟最多一条站内信——运营能在铃铛里看见，但不会被刷屏逼着关铃铛。
	modelErrorDedupWindow = 60 * time.Second
)

// modelErrorEntry 一条展示用事件（Event ＋ 去重窗口内的命中次数）。
type modelErrorEntry struct {
	llm.ErrorEvent
	Hits int `json:"hits"` // 本条代表的故障在窗口内累计命中次数（≥1）
}

// modelErrorRing 固定容量环形缓冲（新事件覆盖最旧）+ 去重窗口。
// 为什么用环形而不是"切片头删"：一条持续故障会持续追加，切片头删是 O(n) 且每次都要搬内存。
type modelErrorRing struct {
	mu      sync.Mutex
	cap     int
	buf     []modelErrorEntry
	next    int  // 下一个写入位
	full    bool // 是否已经绕过一圈（决定遍历长度）
	lastHit map[string]time.Time
	hits    map[string]int // 当前窗口内累计命中（窗口过期时随 lastHit 一起重置）
}

// newModelErrorRing 构造环形缓冲；cap ≤0 时回落到默认档。
func newModelErrorRing(cap int) *modelErrorRing {
	if cap <= 0 {
		cap = modelErrorRingSize
	}
	return &modelErrorRing{
		cap:     cap,
		buf:     make([]modelErrorEntry, 0, cap),
		lastHit: map[string]time.Time{},
		hits:    map[string]int{},
	}
}

// dedupKey 去重键：kind + status + model。
// 为什么不含 provider：同一个模型名在多 provider 下极少重名，而 provider 让键变多会让
// "同一家换了个入口又报一遍"绕过去重（现网形态正是负载均衡把请求分到两个 base）。
func dedupKey(ev llm.ErrorEvent) string {
	return ev.Kind + "|" + itoa(ev.Status) + "|" + ev.Model
}

// add 收录一条事件。返回 accepted=false 表示落在去重窗口内（只累加 hits，不新增条目）。
// 参数 now：调用方传入当前时刻（单测可注入，避免 sleep 等窗口）。
func (r *modelErrorRing) add(ev llm.ErrorEvent, now time.Time) (modelErrorEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	key := dedupKey(ev)
	if last, ok := r.lastHit[key]; ok && now.Sub(last) < modelErrorDedupWindow {
		// 窗口内重复：累加命中次数并**就地更新**那一条的 Hits（让人看到"这条已经 37 次了"）。
		r.hits[key]++
		n := r.hits[key]
		for i := range r.buf {
			if dedupKey(r.buf[i].ErrorEvent) == key {
				r.buf[i].Hits = n
				return r.buf[i], false
			}
		}
		// 理论上不会到这里（窗口内有 lastHit 必然有对应条目），兜底按新事件处理。
	}
	r.lastHit[key] = now
	r.hits[key] = 1
	entry := modelErrorEntry{ErrorEvent: ev, Hits: 1}

	if len(r.buf) < r.cap {
		r.buf = append(r.buf, entry)
		r.next = len(r.buf) % r.cap
		return entry, true
	}
	r.buf[r.next] = entry
	r.next = (r.next + 1) % r.cap
	r.full = true
	return entry, true
}

// snapshot 返回新到旧的副本（调用方拿到的是拷贝，可安全序列化）。
func (r *modelErrorRing) snapshot() []modelErrorEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]modelErrorEntry, 0, len(r.buf))
	if !r.full {
		for i := len(r.buf) - 1; i >= 0; i-- {
			out = append(out, r.buf[i])
		}
		return out
	}
	// 已绕圈：从 next-1 往回走 cap 步即新到旧。
	for i := 1; i <= len(r.buf); i++ {
		idx := (r.next - i + len(r.buf)) % len(r.buf)
		out = append(out, r.buf[idx])
	}
	return out
}

// summary 汇总读数（给 health 用）：总数、涉及的键数、最近一条时间。
func (r *modelErrorRing) summary() map[string]interface{} {
	entries := r.snapshot()
	keys := map[string]struct{}{}
	var latest time.Time
	for _, e := range entries {
		keys[dedupKey(e.ErrorEvent)] = struct{}{}
		if e.At.After(latest) {
			latest = e.At
		}
	}
	out := map[string]interface{}{
		"total": len(entries),
		"keys":  len(keys),
	}
	if !latest.IsZero() {
		out["last_at"] = latest.UTC().Format(time.RFC3339)
	}
	return out
}

// reset 清空（仅单测使用：进程级单例需要可复位，否则用例之间互相污染）。
func (r *modelErrorRing) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = r.buf[:0]
	r.next = 0
	r.full = false
	r.lastHit = map[string]time.Time{}
	r.hits = map[string]int{}
}

// modelErrors 进程级单例：错误是"这家供应商/这个模型此刻坏了"的全局事实，
// 按请求/按租户各记一份会让同一故障在后台显示 N 遍（与 llm 侧 observer 单例同一理由）。
var modelErrors = newModelErrorRing(modelErrorRingSize)

// ============ 上报 → 告警 + 站内信 ============

// RecordModelError llm 错误观察者（cmd/server 组合根注册进 llm.SetErrorObserver）。
// 导出是为了让组合根能拿到它——它是**唯一**入口，api 包内没有第二个上报点。
//
// 职责三件：① 去重收录；② 首次命中写一条平台告警（超管告警中心可见）；
// ③ 首次命中给全部平台超管发站内信（铃铛）。三件都 fail-soft。
func (s *Server) RecordModelError(ev llm.ErrorEvent) {
	now := time.Now()
	entry, accepted := modelErrors.add(ev, now)
	if !accepted {
		return // 去重窗口内：缓冲里的 hits 已就地更新，不再重复通知
	}
	title := "模型调用失败：" + modelErrorHeadline(ev)
	body := modelErrorBody(ev, entry.Hits)
	// ② 告警中心（平台租户 0＝全局事实；与 watchdog 的 "model" kind 同族，超管按 kind 筛得到）
	if s.Store != nil {
		if err := s.Store.CreateAlert(0, modelErrorSeverity(ev), "model", body); err != nil {
			observability.Warn(context.Background(), "模型失败告警写库失败（已忽略）", "err", err.Error())
		}
	}
	// ③ 站内信（收件人名单只走 superAdminRecipients 那一把尺子）
	if n := s.notifySuperAdmins(title, body, store.NotifyRefModelError, 0); n == 0 {
		// 没人可发不是缺陷（部署里可能只有租户账号），但要留一行便于排障"为什么铃铛没响"。
		observability.Warn(context.Background(), "模型失败站内信没有收件人（已忽略）",
			"model", ev.Model, "status", ev.Status)
	}
}

// modelErrorHeadline 一句话标题：供应商/模型 + 状态码。
// 只取已脱敏字段（provider 是 host，model 是运营自己配的名字）。
func modelErrorHeadline(ev llm.ErrorEvent) string {
	parts := make([]string, 0, 3)
	if ev.Provider != "" {
		parts = append(parts, ev.Provider)
	}
	if ev.Model != "" {
		parts = append(parts, ev.Model)
	}
	if ev.Status > 0 {
		parts = append(parts, "HTTP "+itoa(ev.Status))
	} else {
		parts = append(parts, "非 HTTP 失败")
	}
	return strings.Join(parts, " / ")
}

// modelErrorBody 正文：一行说清"哪一档、什么错、能不能自愈"。
// ⚠️ 这里只允许拼 ev 里的字段；detail 已在 llm 侧脱敏并截断到 160 字。
func modelErrorBody(ev llm.ErrorEvent, hits int) string {
	var b strings.Builder
	b.WriteString("供应商：")
	if ev.Provider == "" {
		b.WriteString("（未取到）")
	} else {
		b.WriteString(ev.Provider)
	}
	b.WriteString("；模型：")
	if ev.Model == "" {
		b.WriteString("（未取到）")
	} else {
		b.WriteString(ev.Model)
	}
	b.WriteString("；调用腿：")
	b.WriteString(modelErrorKindLabel(ev.Kind))
	if ev.Stage != "" {
		b.WriteString("；阶段：")
		b.WriteString(ev.Stage)
	}
	if hits > 1 {
		b.WriteString("；窗口内已发生 ")
		b.WriteString(itoa(hits))
		b.WriteString(" 次")
	}
	if ev.Detail != "" {
		b.WriteString("；详情：")
		b.WriteString(ev.Detail)
	}
	return b.String()
}

// modelErrorKindLabel 调用腿的中文名（后台正文用；状态词本身仍是 chat/stream/embed）。
func modelErrorKindLabel(kind string) string {
	switch kind {
	case "chat":
		return "同步对话"
	case "stream":
		return "流式对话"
	case "embed":
		return "向量嵌入"
	default:
		if kind == "" {
			return "（未标注）"
		}
		return kind
	}
}

// modelErrorSeverity 严重度分档。
// 401/403（换键/换权限才有救）与 402（欠费）＝critical：这类不会自愈，没人处理就一直失败；
// 429（限流）与其它（超时/网络/解码）＝warning：可能自愈，但仍要让人看见。
func modelErrorSeverity(ev llm.ErrorEvent) string {
	switch ev.Status {
	case 401, 402, 403:
		return "critical"
	}
	return "warning"
}

// ============ 出栈 ============

// handleModelErrors 最近模型失败事件（**仅平台超管**）。
//
// 为什么不是 requireAdminUser：那个助手只判 role_level≥4、不判 tenant_id，
// 企业租户里被提到 4 级的账号也能过（同 admin_assist_proxy.go 收严那一批的教训）。
// 这里要的是「平台视角的人」，判据只能是 auth.IsSuperAdmin（AGENTS §一·15）。
func (s *Server) handleModelErrors(w http.ResponseWriter, r *http.Request) {
	u := s.authUser(r)
	if u == nil {
		s.writeAuthzError(w, r, errNotLogin)
		return
	}
	if !auth.IsSuperAdmin(u) {
		s.writeAuthzError(w, r, &apiErr{"仅平台超管可见"})
		return
	}
	writeJSON(w, 200, map[string]interface{}{
		"success":    true,
		"errors":     modelErrors.snapshot(),
		"window_sec": int(modelErrorDedupWindow / time.Second),
	})
}

// modelErrorHealth 给 /api/system/health 用的汇总读数（只由超管那一支调用）。
func modelErrorHealth() map[string]interface{} {
	return modelErrors.summary()
}

// sortModelErrorEntries 按时间升序（给需要稳定序的用例/导出用；出栈默认新到旧）。
func sortModelErrorEntries(list []modelErrorEntry) {
	sort.SliceStable(list, func(i, j int) bool { return list[i].At.Before(list[j].At) })
}

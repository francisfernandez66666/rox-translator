// ============ 本文件职责中文说明 ============
// S5「模型报错可观测」api 侧落点（internal/api/model_errors.go）的行为锁（★ 2026-11-29）。
//
// 这一层要钉的四件事，每一件都对应一种「闸门绿着而产品在撒谎」的形态：
//
//	A 去重窗口：上游整条不通时每一行都会失败。不去重 ⇒ 一分钟几百条站内信 ⇒ 运营关铃铛
//	  ⇒ 这条链路存在的理由消失。窗口内必须「只累加 hits、不再通知」。
//	B 出栈权限：`/api/system/model-errors` 与 health 的 `model_errors` **只给平台超管**。
//	  ★ 不能用 requireAdminUser 那种「等级 ≥4」的尺子——企业租户里被提到 4 级的账号也能过，
//	  而供应商 host 与模型名是平台内部事实（同 AGENTS §一·11 平台成本只在超管面出栈）。
//	  租户管理员那一档是**整条键缺席**，不是出 0（出 0 会被读成"没有失败"）。
//	C 投递：首次命中必须同时写平台告警（超管告警中心）＋超管站内信（铃铛），且 ref_type 必须
//	  在 store.NotifyRefTypes 名单里——名单外的值前端铃铛没有落点，点进去是一条死路。
//	D fail-soft：告警写库失败／没有收件人都不许影响模型调用主链（旁路观测不是业务步骤）。
//
// 两条测试写法纪律（本仓踩过的坑）：
//  1. `modelErrors` 是**进程级单例**，每个用例开头 reset、结束再 reset（t.Cleanup），
//     否则用例之间互相污染，红的会是下一条用例。
//  2. 去重窗口的「时间」由 `ring.add(ev, now)` 注入——**不许 sleep 60s** 去等窗口过期，
//     那是靠调度器碰运气的假判据（同 AGENTS §三 并发用例那条）。
//
// 运行：cd backend-go && go test -count=1 ./internal/api/ -run TestModelError
// ============================================
package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"translator/internal/auth"
	"translator/internal/config"
	"translator/internal/kb"
	"translator/internal/llm"
	"translator/internal/store"
)

// modelErrFixture 一套「KB + Store + 两枚 JWT」的最小服务栈（与生产装配同序：kb.Open → store.New）。
type modelErrFixture struct {
	srv       *Server
	st        *store.Store
	super     string // 平台超管 JWT（tenant_id=0，等级 4）
	tenantAdm string // 租户管理员 JWT（tenant_id=7，等级 3）
	superUser *store.User
}

// newModelErrFixture 建栈并签发两枚 JWT；方言按 AGENTS §一·4 自钉 SQLite。
func newModelErrFixture(t *testing.T) *modelErrFixture {
	t.Helper()
	old := config.C
	cfg := config.Default()
	cfg.DatabaseDriver = "sqlite"
	config.C = cfg
	t.Cleanup(func() { config.C = old })

	kdb, err := kb.Open(filepath.Join(t.TempDir(), "modelerrors.db"))
	if err != nil {
		t.Fatalf("打开 KB 失败: %v", err)
	}
	t.Cleanup(func() { _ = kdb.Close() })
	if err := kdb.EnsureTenantMigration(); err != nil {
		t.Fatalf("KB 迁移失败: %v", err)
	}
	st, err := store.New(kdb.RawDB())
	if err != nil {
		t.Fatalf("创建 Store 失败: %v", err)
	}
	super, err := st.CreateUser(0, "s5_super", "hash", "S5 平台超管", store.RoleSuperAdmin, 0, 0)
	if err != nil {
		t.Fatalf("创建超管失败: %v", err)
	}
	ta, err := st.CreateUser(7, "s5_tenant_admin", "hash", "S5 租户管理员", store.RoleTenantAdmin, 0, 0)
	if err != nil {
		t.Fatalf("创建租户管理员失败: %v", err)
	}
	stok, err := auth.Sign(super, time.Hour)
	if err != nil {
		t.Fatalf("签发超管 JWT 失败: %v", err)
	}
	ttok, err := auth.Sign(ta, time.Hour)
	if err != nil {
		t.Fatalf("签发租户管理员 JWT 失败: %v", err)
	}
	return &modelErrFixture{
		srv:       &Server{Store: st, DB: kdb},
		st:        st,
		super:     stok,
		tenantAdm: ttok,
		superUser: super,
	}
}

// resetModelErrors 清空进程级单例（用例开头与结束各一次）。
func resetModelErrors(t *testing.T) {
	t.Helper()
	modelErrors.reset()
	t.Cleanup(modelErrors.reset)
}

// TestModelErrorDedupWindow 判据 A：窗口内只累加 hits、不再新增条目；窗口过期后算新事件。
// ★ 三条读数必须一起看：accepted 标记、hits、snapshot 长度。
// 只看其中一条会放过两种坏法——「不去重」（长度=2）与「去了重但 hits 不涨」（运营看不出严重程度）。
func TestModelErrorDedupWindow(t *testing.T) {
	r := newModelErrorRing(10)
	base := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	ev := llm.ErrorEvent{Provider: "api.example.com", Model: "m1", Kind: "chat", Status: 401, At: base}

	if _, ok := r.add(ev, base); !ok {
		t.Fatalf("首次命中必须 accepted=true")
	}
	e2, ok := r.add(ev, base.Add(59*time.Second))
	if ok {
		t.Fatalf("窗口内（59s）重复命中必须 accepted=false（否则一分钟几百条站内信）")
	}
	if e2.Hits != 2 {
		t.Fatalf("窗口内第二次命中 hits 必须累加到 2，实得 %d", e2.Hits)
	}
	snap := r.snapshot()
	if len(snap) != 1 || snap[0].Hits != 2 {
		t.Fatalf("窗口内应只有 1 条且 hits=2，实得 len=%d hits=%d", len(snap), snap[0].Hits)
	}

	// 窗口过期（61s）⇒ 新事件；hits 归 1，snapshot 变 2 条。
	e3, ok := r.add(ev, base.Add(61*time.Second))
	if !ok || e3.Hits != 1 {
		t.Fatalf("窗口过期后必须算新事件（accepted=true, hits=1），实得 ok=%v hits=%d", ok, e3.Hits)
	}
	if n := len(r.snapshot()); n != 2 {
		t.Fatalf("窗口过期后 snapshot 应为 2 条，实得 %d", n)
	}

	// 键的三个维度各判一次：换 model / 换 status / 换 kind 都必须是**不同的键**。
	// 只测其中一个会让「键写少了某一维」在闸门上不可见。
	for _, other := range []llm.ErrorEvent{
		{Provider: "api.example.com", Model: "m2", Kind: "chat", Status: 401, At: base.Add(60 * time.Second)},
		{Provider: "api.example.com", Model: "m1", Kind: "chat", Status: 429, At: base.Add(60 * time.Second)},
		{Provider: "api.example.com", Model: "m1", Kind: "stream", Status: 401, At: base.Add(60 * time.Second)},
	} {
		if _, ok := r.add(other, base.Add(60*time.Second)); !ok {
			t.Fatalf("不同 (kind,status,model) 必须是新键，实得被去重：%+v", other)
		}
	}
}

// TestModelErrorRingCapNewestFirst 判据 A 的环形缓冲腿：容量封顶、出栈新到旧。
func TestModelErrorRingCapNewestFirst(t *testing.T) {
	r := newModelErrorRing(3)
	base := time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		ev := llm.ErrorEvent{Model: fmt.Sprintf("m%d", i), Kind: "chat", Status: 500, At: base.Add(time.Duration(i) * time.Second)}
		if _, ok := r.add(ev, ev.At); !ok {
			t.Fatalf("第 %d 条应是新键", i)
		}
	}
	snap := r.snapshot()
	if len(snap) != 3 {
		t.Fatalf("容量 3 时 snapshot 必须恰好 3 条（覆盖最旧），实得 %d", len(snap))
	}
	want := []string{"m3", "m2", "m1"}
	for i, w := range want {
		if snap[i].Model != w {
			t.Fatalf("snapshot[%d] 期望 %s（新到旧），实得 %s", i, w, snap[i].Model)
		}
	}
}

// TestModelErrorsSuperAdminOnly 判据 B：出栈权限三档（超管 200 / 租户管理员 403 / 匿名 401）。
func TestModelErrorsSuperAdminOnly(t *testing.T) {
	f := newModelErrFixture(t)
	resetModelErrors(t)
	// 预置一条，证明「超管拿到的是真数据」而不是空数组恒绿。
	modelErrors.add(llm.ErrorEvent{Provider: "api.example.com", Model: "m1", Kind: "chat", Status: 401, At: time.Now()}, time.Now())

	mux := http.NewServeMux()
	mux.HandleFunc("/api/system/model-errors", f.srv.handleModelErrors)
	call := func(bearer string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/system/model-errors", nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	rec := call(f.super)
	if rec.Code != http.StatusOK {
		t.Fatalf("平台超管应 200，实得 %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Success   bool              `json:"success"`
		Errors    []modelErrorEntry `json:"errors"`
		WindowSec int               `json:"window_sec"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("超管回执解析失败: %v body=%s", err, rec.Body.String())
	}
	if !out.Success || len(out.Errors) != 1 || out.Errors[0].Model != "m1" {
		t.Fatalf("超管回执必须带真实事件，实得 %s", rec.Body.String())
	}
	if out.WindowSec != int(modelErrorDedupWindow/time.Second) {
		t.Fatalf("window_sec 必须与去重窗口常量等值（%d），实得 %d", int(modelErrorDedupWindow/time.Second), out.WindowSec)
	}

	rec = call(f.tenantAdm)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("租户管理员必须 403（供应商/模型名是平台内部事实），实得 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "FORBIDDEN") {
		t.Fatalf("403 必须走统一错误码（FORBIDDEN），实得 %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "api.example.com") {
		t.Fatalf("403 回执里不许带供应商 host（拒绝时也不许泄漏），实得 %s", rec.Body.String())
	}

	rec = call("")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("匿名必须 401（前端只在 401 走重登录），实得 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "UNAUTHORIZED") {
		t.Fatalf("401 必须走统一错误码（UNAUTHORIZED），实得 %s", rec.Body.String())
	}
}

// TestModelErrorHealthOnlyForSuperAdmin 判据 B 的第二面：health 的 `model_errors` 键。
// ★ 判据是「键在不在」而不是「值是不是 0」——出 0 会被读成"没有失败"，与"你看不到"完全两回事。
func TestModelErrorHealthOnlyForSuperAdmin(t *testing.T) {
	f := newModelErrFixture(t)
	resetModelErrors(t)
	f.srv.RecordModelError(llm.ErrorEvent{Provider: "api.example.com", Model: "m1", Kind: "stream", Status: 401, At: time.Now()})

	healthOf := func(bearer string) (int, map[string]interface{}) {
		req := httptest.NewRequest(http.MethodGet, "/api/system/health", nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		rec := httptest.NewRecorder()
		f.srv.handleSystemHealth(rec, req)
		var body struct {
			Success bool                   `json:"success"`
			Health  map[string]interface{} `json:"health"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body.Health
	}

	code, health := healthOf(f.super)
	if code != http.StatusOK {
		t.Fatalf("超管 health 应 200，实得 %d", code)
	}
	raw, ok := health["model_errors"]
	if !ok {
		t.Fatalf("超管 health 必须带 model_errors 汇总，实得 %v", health)
	}
	summary, ok := raw.(map[string]interface{})
	if !ok {
		t.Fatalf("model_errors 应是对象，实得 %T", raw)
	}
	if total, _ := summary["total"].(float64); total != 1 {
		t.Fatalf("model_errors.total 应为 1，实得 %v", summary["total"])
	}

	code, health = healthOf(f.tenantAdm)
	if code != http.StatusOK {
		t.Fatalf("租户管理员 health 仍应 200（只是看不到那一条），实得 %d", code)
	}
	if _, ok := health["model_errors"]; ok {
		t.Fatalf("租户管理员那一档 model_errors 必须**整条键缺席**（不是出 0），实得 %v", health["model_errors"])
	}
	// 正向对照：其余健康读数照旧在位（防「整块 health 被摘掉」也被这条负向锁放行）。
	if _, ok := health["kb_entries"]; !ok {
		t.Fatalf("租户管理员的 health 其余字段不许受影响，实得 %v", health)
	}
}

// TestModelErrorRecordNotifiesAndDedups 判据 C：首次命中写告警 + 站内信；窗口内第二次不重复通知。
func TestModelErrorRecordNotifiesAndDedups(t *testing.T) {
	f := newModelErrFixture(t)
	resetModelErrors(t)
	ev := llm.ErrorEvent{
		Provider: "api.example.com", Model: "hunyuan-mt-7b", Kind: "chat",
		Status: 401, Stage: "ai_initial", Detail: "api key 无效 (401)", At: time.Now(),
	}
	f.srv.RecordModelError(ev)
	f.srv.RecordModelError(ev) // 窗口内：只累加 hits

	alerts, err := f.st.ListAlerts(0, "", 50)
	if err != nil {
		t.Fatalf("读取告警失败: %v", err)
	}
	var modelAlerts []*store.Alert
	for _, a := range alerts {
		if a.Kind == "model" {
			modelAlerts = append(modelAlerts, a)
		}
	}
	if len(modelAlerts) != 1 {
		t.Fatalf("平台告警中心应有且仅有 1 条 kind=model 告警，实得 %d", len(modelAlerts))
	}
	if modelAlerts[0].Level != "critical" {
		t.Fatalf("401 的严重度必须是 critical（换键才有救、不会自愈），实得 %s", modelAlerts[0].Level)
	}

	notes, err := f.st.ListNotifications(f.superUser.ID, 50, 0)
	if err != nil {
		t.Fatalf("读取站内信失败: %v", err)
	}
	var modelNotes []*store.Notification
	for _, n := range notes {
		if n.RefType == store.NotifyRefModelError {
			modelNotes = append(modelNotes, n)
		}
	}
	if len(modelNotes) != 1 {
		t.Fatalf("窗口内第二次命中不许再发站内信，实得 %d 条", len(modelNotes))
	}
	if !strings.Contains(modelNotes[0].Title, "hunyuan-mt-7b") || !strings.Contains(modelNotes[0].Body, "api.example.com") {
		t.Fatalf("站内信必须点名供应商与模型（运营据此决定换键还是等），实得 title=%q body=%q",
			modelNotes[0].Title, modelNotes[0].Body)
	}

	snap := modelErrors.snapshot()
	if len(snap) != 1 || snap[0].Hits != 2 {
		t.Fatalf("缓冲应只有 1 条且 hits=2，实得 len=%d", len(snap))
	}
}

// TestModelErrorRecordFailSoftWithoutStore 判据 D：Store 为 nil 时不许 panic（旁路观测的底线）。
func TestModelErrorRecordFailSoftWithoutStore(t *testing.T) {
	resetModelErrors(t)
	srv := &Server{} // 无 Store：告警写不了、也没有收件人
	srv.RecordModelError(llm.ErrorEvent{Model: "m", Kind: "chat", Status: 429, At: time.Now()})
	if n := len(modelErrors.snapshot()); n != 1 {
		t.Fatalf("缓冲仍应收录这条事件（fail-soft 不等于不记录），实得 %d", n)
	}
}

// TestModelErrorRefTypeRegistered 判据 C 的名单腿：ref_type 必须在 store.NotifyRefTypes 里。
// 名单外的值前端铃铛没有落点（noticeRouting 跨语言等值锁会红），点进去是一条死路。
func TestModelErrorRefTypeRegistered(t *testing.T) {
	n := 0
	for _, k := range store.NotifyRefTypes {
		if k == store.NotifyRefModelError {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("NotifyRefTypes 里必须恰好有一条 %q，实得 %d", store.NotifyRefModelError, n)
	}
}

// TestModelErrorSeverityAndBody 纯函数腿：严重度分档与正文口径。
// 401/402/403＝critical（不会自愈）；其余（429/超时/解码）＝warning（可能自愈但仍要看见）。
func TestModelErrorSeverityAndBody(t *testing.T) {
	cases := []struct {
		status int
		want   string
	}{
		{401, "critical"}, {402, "critical"}, {403, "critical"},
		{429, "warning"}, {500, "warning"}, {0, "warning"},
	}
	for _, c := range cases {
		if got := modelErrorSeverity(llm.ErrorEvent{Status: c.status}); got != c.want {
			t.Fatalf("status=%d 的严重度应为 %s，实得 %s", c.status, c.want, got)
		}
	}

	// 非 HTTP 失败：标题必须说"非 HTTP 失败"，不许留一个空的状态码位。
	if h := modelErrorHeadline(llm.ErrorEvent{Provider: "api.example.com", Model: "m"}); !strings.Contains(h, "非 HTTP 失败") {
		t.Fatalf("status=0 的标题必须点明非 HTTP 失败，实得 %q", h)
	}
	// 字段缺失：正文必须写"（未取到）"，不许把空串拼成"供应商：；模型："这种读不通的句子。
	body := modelErrorBody(llm.ErrorEvent{Kind: "embed"}, 1)
	if !strings.Contains(body, "（未取到）") || !strings.Contains(body, "向量嵌入") {
		t.Fatalf("缺字段正文必须可读且带调用腿中文名，实得 %q", body)
	}
	// 窗口内多次：正文必须写出次数（运营据此判断是"偶发"还是"一直坏"）。
	if b := modelErrorBody(llm.ErrorEvent{Model: "m", Kind: "chat", Status: 429}, 7); !strings.Contains(b, "窗口内已发生 7 次") {
		t.Fatalf("hits>1 时正文必须写出次数，实得 %q", b)
	}
}

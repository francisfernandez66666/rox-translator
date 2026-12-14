// ============ tickets_concurrency_leak_test.go · 职责说明 ============
// F-06（2026-12-13 上线前字节级 UAT 批）：**计费闸拒绝分支必须归还并发名额**。
//
// 缺陷形态：`handleTicketCreate` / `handleTicketCreateFile` 从 `gateUsage` 拿到 `release`
// 之后，日限额 / 余额 / 预算墙三支直接 `return`，没有调用 `release`
// ⇒ 每被拒一次吃掉该租户一个并发槽位。`SetConcurrent(tid,1)` 下第一条被日墙拒绝就把
// 唯一槽位锁死，此后所有请求都回「并发请求过多」而不是真实的日墙错误——
// 客户看到的是一句与事实无关的话，运营去查并发配置也查不出东西。
//
// 为什么必须**两条 handler 各判一次**：这是同一个缺陷在两个入口上的两份拷贝，
// 只测 `handleTicketCreate` 时，改好一处、留着另一处（文件工单）照样全绿——
// 正是 AGENTS §三「判据级断言代替不了守卫级」那一族。
//
// 判据三件（每 handler 各一份）：
//
//	C1 第一次被日墙拒绝：429 + code=daily_quota_exceeded（真实原因，不是并发）；
//	C2 **紧接着第二次仍回日墙**（若槽位泄漏，这里会变成「并发请求过多」400）——
//	   这一条才是"归还没发生"的判别式，只看第一次什么都测不到；
//	C3 反向对照：两次拒绝之后 `billing.TryAcquire(tid)` **仍能成功**（槽位真被归还）。
//
// ⚠️ 修法刻意不用 `defer release()`：`precheckTicketBalance` 内部已 `defer release()`
// 接管成功/预检失败路径，handler 再加 defer 会双释放；`chanSem` 的 `rel` 是
// `func(){ <-s.ch }`，对空 channel 调两次＝goroutine 永久阻塞（不是"容量虚增"）。
//
// 方言：自钉 SQLite 内存库 + 显式钉死 config.C（AGENTS §一·4）。
// 运行：env DB_DRIVER=sqlite go test -count=1 ./internal/api/ -run 'TestTicketCreate.*Concurrency'
// ============================================
package api

import (
	"bytes"
	"database/sql"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"translator/internal/auth"
	"translator/internal/billing"
	"translator/internal/config"
	"translator/internal/db"
	"translator/internal/iam"
	"translator/internal/store"
	"translator/internal/tenant"
)

// concurrencyLeakProbe 一个"日墙必然拒绝 + 并发上限 1"的最小服务器夹具。
type concurrencyLeakProbe struct {
	s   *Server
	tid int64
	tok string
}

// newConcurrencyLeakProbe 装配夹具：
//   - 租户 perms `max_daily_tokens=1`（日墙口径只认 tokens，见 daily_budget.go D1）；
//   - 预填当日 usage_daily 行 total=10 ⇒ `CheckDailyQuota` 必拒（不碰 ledger 兜底）；
//   - `billing.SetConcurrent(tid,1)` ⇒ 泄漏一次就没有第二个槽位可用。
func newConcurrencyLeakProbe(t *testing.T) *concurrencyLeakProbe {
	t.Helper()
	pinSqliteDialect(t)
	// 上传目录换到临时目录：文件工单会在 Cfg.UploadDir/tickets 下落盘（不许写进仓库）。
	config.C.UploadDir = t.TempDir()

	sqlDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	st, err := store.New(sqlDB)
	if err != nil {
		t.Fatal(err)
	}
	ts, err := tenant.NewStore(sqlDB)
	if err != nil {
		t.Fatal(err)
	}
	// 日墙 = 1 token：配合下面 usage_daily 的 total=10 恒拒。
	tn, err := ts.Create("uatconc", "并发泄漏探针租", "", `{"max_daily_tokens":1}`)
	if err != nil {
		t.Fatal(err)
	}
	u, err := st.CreateUser(tn.ID, "uatconc-admin", auth.PasswordHash("pw123456"), "并发探针管理员", iam.RoleTenantAdmin, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := auth.Sign(u, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// 当日计数器：有行即信任（DailyUsage 的 O(1) 分支），10 ≥ 1 ⇒ 日墙命中。
	day := time.Now().UTC().Format("2006-01-02")
	if _, err := db.Exec(sqlDB, db.CurrentDialect(),
		`INSERT INTO usage_daily (tenant_id, day, total) VALUES (?,?,?)`, tn.ID, day, int64(10)); err != nil {
		t.Fatalf("预填 usage_daily 失败: %v", err)
	}
	billing.SetConcurrent(tn.ID, 1)
	t.Cleanup(func() { billing.SetConcurrent(tn.ID, 3) }) // 还原默认档，别把全局态漏给别的用例

	return &concurrencyLeakProbe{
		s:   &Server{Store: st, Ten: ts, Cfg: config.C, Bill: billing.NewService(st)},
		tid: tn.ID,
		tok: tok,
	}
}

// callGateReject 发一次请求并断言"是日墙这一档"（C1 的复用体）。
func (p *concurrencyLeakProbe) assertDailyWall(t *testing.T, rec *httptest.ResponseRecorder, nth string) {
	t.Helper()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("%s：日墙拒绝应 429，got %d body=%s", nth, rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"code":"daily_quota_exceeded"`) || !strings.Contains(body, "已达到今日用量上限") {
		t.Fatalf("%s：必须是日墙这一档（code+文案），got %s", nth, body)
	}
}

// TestTicketCreateConcurrencySlotReturnedOnGateReject C1/C2/C3（文本工单）。
func TestTicketCreateConcurrencySlotReturnedOnGateReject(t *testing.T) {
	p := newConcurrencyLeakProbe(t)
	post := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/tickets/create",
			strings.NewReader(`{"source_text":"你好","target_langs":"en"}`))
		req.Header.Set("Authorization", "Bearer "+p.tok)
		// 显式钉租户上下文：gateUsage 的 currentTenant 读它（缺省回落 1 会把闸打到别的租户上）。
		req = req.WithContext(tenant.WithTenant(req.Context(), p.tid))
		rec := httptest.NewRecorder()
		p.s.handleTicketCreate(rec, req)
		return rec
	}
	first := post()
	p.assertDailyWall(t, first, "第一次")
	// C2：槽位若泄漏，第二次会在 TryAcquire 就撞「并发请求过多」（400），而不是到达日墙。
	second := post()
	p.assertDailyWall(t, second, "第二次（槽位必须已被归还）")

	// C3：槽位真归还——直接向 billing 再要一个名额必须成功，且要能立刻还回去。
	ok, rel := p.s.Bill.TryAcquire(p.tid)
	if !ok {
		t.Fatal("两次日墙拒绝后并发名额仍被占用 ⇒ F-06 泄漏仍在（release 没归到 gate 拒绝分支）")
	}
	if rel == nil {
		t.Fatal("TryAcquire 成功却没拿到释放闭包（配额语义被改坏）")
	}
	rel()
}

// TestTicketCreateFileConcurrencySlotReturnedOnGateReject C1/C2/C3（文件工单）。
//
// 与文本工单同一条纪律，但走的是另一份 handler 拷贝——只修一处的形态在这里现形。
func TestTicketCreateFileConcurrencySlotReturnedOnGateReject(t *testing.T) {
	p := newConcurrencyLeakProbe(t)
	post := func() *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, err := mw.CreateFormFile("files", "a.docx")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write([]byte("docx-bytes")); err != nil {
			t.Fatal(err)
		}
		_ = mw.WriteField("target_langs", "en")
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/tickets/create-file", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+p.tok)
		req = req.WithContext(tenant.WithTenant(req.Context(), p.tid))
		rec := httptest.NewRecorder()
		p.s.handleTicketCreateFile(rec, req)
		return rec
	}
	first := post()
	p.assertDailyWall(t, first, "文件第一次")
	second := post()
	p.assertDailyWall(t, second, "文件第二次（槽位必须已被归还）")

	ok, rel := p.s.Bill.TryAcquire(p.tid)
	if !ok {
		t.Fatal("文件建单两次日墙拒绝后并发名额仍被占用 ⇒ F-06 在文件入口的拷贝没修")
	}
	rel()
}

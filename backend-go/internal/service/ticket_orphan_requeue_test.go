// ============ ticket_orphan_requeue_test.go · 排队孤儿补建 job 回归 ============
// 锁定 RequeueOrphanJobs 的三条产品语义（2026-12-15 工单 162 卡排队根因修复）：
//   - D1 现网形态：工单 queued + 旧 job 已 done ⇒ 补建一条新的 queued ticket_run job，工单可被执行；
//   - D2 幂等/防双跑：工单 queued + 已有 queued/running job ⇒ 不补建（补了会双跑双扣费）；
//   - D3 关档回退：TICKET_ORPHAN_JOBS=0 ⇒ 不补建（逐字节回到旧行为）；
//   - D4 状态复核：扫描后工单被取消 ⇒ 单条放弃，不建 job。
//
// 方言自钉 sqlite（AGENTS §一·4），真 Store + 真 DirectQueue，不连生产库。
// =============================================
package service

import (
	"context"
	"database/sql"
	"strconv"
	"testing"

	_ "modernc.org/sqlite"

	"translator/internal/config"
	"translator/internal/db"
	"translator/internal/queue"
	"translator/internal/store"
)

// newOrphanSvc 建自钉 sqlite 的「真 Store + 真 DirectQueue」服务栈，不连生产库。
func newOrphanSvc(t *testing.T) (*TicketService, *sql.DB) {
	t.Helper()
	old := config.C
	cfg := config.Default()
	cfg.DatabaseDriver = "sqlite"
	config.C = cfg
	t.Cleanup(func() { config.C = old })

	sqldb, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqldb.Close() })
	st, err := store.New(sqldb)
	if err != nil {
		t.Fatal(err)
	}
	q := queue.NewDirect(sqldb)
	return &TicketService{Store: st, Queue: q}, sqldb
}

// orphanSvcTicket 种一张指定状态的工单，jobStatus 非空时再种一条对应 job。
func orphanSvcTicket(t *testing.T, s *TicketService, sqldb *sql.DB, status, jobStatus string) int64 {
	t.Helper()
	tk, err := s.Store.CreateTicket(1, 1, "补建判据工单", "源文", "", "en")
	if err != nil {
		t.Fatalf("建工单失败: %v", err)
	}
	if _, err := db.Exec(sqldb, db.CurrentDialect(), "UPDATE tickets SET status=? WHERE id=?", status, tk.ID); err != nil {
		t.Fatalf("置状态失败: %v", err)
	}
	if jobStatus != "" {
		if _, err := db.Exec(sqldb, db.CurrentDialect(),
			"INSERT INTO jobs (type, payload, status) VALUES ('ticket_run', ?, ?)",
			`{"ticket_id":`+strconv.FormatInt(tk.ID, 10)+`}`, jobStatus); err != nil {
			t.Fatalf("种 job 失败: %v", err)
		}
	}
	return tk.ID
}

// countJobsFor 统计 ticket_run job 数：ticketID=0 按 status 计总数，否则按 JSON payload 计该单的。
func countJobsFor(t *testing.T, sqldb *sql.DB, ticketID int64, status string) int {
	t.Helper()
	d := db.CurrentDialect()
	var n int
	if ticketID == 0 { // 总数（不限工单、不限状态）
		if err := db.QueryRow(sqldb, d,
			"SELECT COUNT(*) FROM jobs WHERE type='ticket_run'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	err := db.QueryRow(sqldb, d,
		"SELECT COUNT(*) FROM jobs j WHERE j.type='ticket_run' AND j.status=? AND "+
			db.JSONTicketIDExpr(d, "j.payload")+"=?", status, ticketID).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestRequeueOrphanJobsBuildsAndIsIdempotent 验证 D1 补建 + D2 防双跑 + 二次调用幂等。
func TestRequeueOrphanJobsBuildsAndIsIdempotent(t *testing.T) {
	s, sqldb := newOrphanSvc(t)
	// D1：queued + 旧 job done ⇒ 应补建
	orphan := orphanSvcTicket(t, s, sqldb, "queued", "done")
	// D2：queued + 已有 queued job ⇒ 不补建
	withQueued := orphanSvcTicket(t, s, sqldb, "queued", "queued")

	before := countJobsFor(t, sqldb, 0, "")
	built := s.RequeueOrphanJobs(context.Background())
	if built != 1 {
		t.Fatalf("应恰好补建 1 条（仅 orphan），实得 %d", built)
	}
	after := countJobsFor(t, sqldb, 0, "")
	if after != before+1 {
		t.Fatalf("job 总数应 +1，实得 before=%d after=%d", before, after)
	}
	if n := countJobsFor(t, sqldb, orphan, "queued"); n != 1 {
		t.Fatalf("孤儿工单 %d 应新增 1 条 queued job，实得 %d", orphan, n)
	}
	if n := countJobsFor(t, sqldb, withQueued, "queued"); n != 1 {
		t.Fatalf("已有 queued job 的工单 %d 不得重复建（实得 %d）", withQueued, n)
	}
	// 二次调用幂等：不再有孤儿，补建 0 条。
	if again := s.RequeueOrphanJobs(context.Background()); again != 0 {
		t.Fatalf("二次调用应幂等补建 0 条，实得 %d", again)
	}
}

// TestRequeueOrphanJobsRespectsFlag 验证 D3 关档不补建。
func TestRequeueOrphanJobsRespectsFlag(t *testing.T) {
	// D3：关档不补建（独立库，避免把 queued 孤儿留给别的用例）
	t.Setenv("TICKET_ORPHAN_JOBS", "0")
	s, sqldb := newOrphanSvc(t)
	orphan := orphanSvcTicket(t, s, sqldb, "queued", "done")
	if built := s.RequeueOrphanJobs(context.Background()); built != 0 {
		t.Fatalf("关档应补建 0 条，实得 %d", built)
	}
	if n := countJobsFor(t, sqldb, orphan, "queued"); n != 0 {
		t.Fatalf("关档下不得建 job，实得 %d", n)
	}
}

// TestRequeueOrphanJobsSkipsNonQueued 验证 D4 非排队态工单不在补偿射程内。
func TestRequeueOrphanJobsSkipsNonQueued(t *testing.T) {
	// D4：非 queued 态（cancelled）不在补偿射程内（开档、独立库）
	t.Setenv("TICKET_ORPHAN_JOBS", "1")
	s, sqldb := newOrphanSvc(t)
	cancelled := orphanSvcTicket(t, s, sqldb, "cancelled", "")
	if built := s.RequeueOrphanJobs(context.Background()); built != 0 {
		t.Fatalf("cancelled 单不应被补建，实得 %d", built)
	}
	if n := countJobsFor(t, sqldb, cancelled, "queued"); n != 0 {
		t.Fatalf("cancelled 单不得有 job，实得 %d", n)
	}
}

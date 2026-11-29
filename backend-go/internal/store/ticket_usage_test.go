// ============ ticket_usage_test.go · 职责说明 ============
// 工单消耗聚合：全部阶段含 evals、排结算行、租户隔离、零成本阶段与历史无归因。
// ============================================================
package store

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
	"translator/internal/config"
	"translator/internal/db"
)

func newTicketUsageStore(t *testing.T) *Store {
	t.Helper()
	old := config.C
	cfg := config.Default()
	cfg.DatabaseDriver = "sqlite"
	config.C = cfg
	t.Cleanup(func() { config.C = old })
	conn, err := sql.Open("sqlite", "file:ticket_usage_test?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	s, err := New(conn)
	if err != nil {
		t.Fatalf("创建 Store 失败: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return s
}

func TestTicketUsageForIDsIncludesAllStagesAndExcludesSettle(t *testing.T) {
	s := newTicketUsageStore(t)
	if err := s.MarkTicketUsageStage(1, 10, "file_writeback", "success"); err != nil {
		t.Fatal(err)
	}
	rows := []struct {
		tid, ticket, cost int64
		task, stage, kind string
	}{
		{1, 10, 1000, "translate", "ai_initial", "charge"},
		{1, 10, 500, "evals", "evals_initial", "log"},
		{1, 10, 2000, "translate", "review", "charge"},
		{1, 10, 9999, "settle_exhausted", "", "settle"},
		{2, 10, 777, "translate", "ai_initial", "charge"},
	}
	for _, r := range rows {
		if _, err := db.Exec(s.db, db.CurrentDialect(),
			`INSERT INTO usage_ledger (tenant_id,user_id,ticket_id,task_type,stage,quantity,cost,charge_kind)
			 VALUES (?,?,?,?,?,?,?,?)`, r.tid, 7, r.ticket, r.task, r.stage, r.cost, r.cost, r.kind); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.TicketUsageForIDs(1, []int64{10, 11})
	if err != nil {
		t.Fatal(err)
	}
	sum, ok := got[10]
	if !ok || !sum.Recorded {
		t.Fatal("有账本/阶段记录的工单必须 Recorded=true")
	}
	if sum.TotalTokens != 3500 {
		t.Fatalf("总消耗应含 evals 且排 settle/他租户，实得 %d", sum.TotalTokens)
	}
	for stage, want := range map[string]int64{"ai_initial": 1000, "evals_initial": 500, "review": 2000, "file_writeback": 0} {
		if st, ok := sum.Stages[stage]; !ok || st.Tokens != want {
			t.Fatalf("阶段 %s 应=%d，实得 %+v", stage, want, st)
		}
	}
	if _, ok := got[11]; ok {
		t.Fatal("历史无归因工单不应被伪造成 Recorded=true")
	}
}

func TestLogUsageAttributedPersistsTicketAndStage(t *testing.T) {
	s := newTicketUsageStore(t)
	if err := s.LogUsageAttributed(1, 7, 30, "review", "translate", "p", "m", "en", 1000, "text", "pro"); err != nil {
		t.Fatal(err)
	}
	var ticketID int64
	var stage string
	if err := db.QueryRow(s.db, db.CurrentDialect(),
		`SELECT ticket_id,stage FROM usage_ledger WHERE tenant_id=1 AND user_id=7`).Scan(&ticketID, &stage); err != nil {
		t.Fatal(err)
	}
	if ticketID != 30 || stage != "review" {
		t.Fatalf("归因列应写入 ticket_id/stage，实得 %d/%q", ticketID, stage)
	}
}

func TestMarkTicketUsageStageUpsertsStatus(t *testing.T) {
	s := newTicketUsageStore(t)
	if err := s.MarkTicketUsageStage(1, 20, "qa", "running"); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkTicketUsageStage(1, 20, "qa", "success"); err != nil {
		t.Fatal(err)
	}
	got, err := s.TicketUsageForIDs(1, []int64{20})
	if err != nil {
		t.Fatal(err)
	}
	if st := got[20].Stages["qa"]; st.Status != "success" || st.Tokens != 0 {
		t.Fatalf("零成本阶段应保留 success/0，实得 %+v", st)
	}
}

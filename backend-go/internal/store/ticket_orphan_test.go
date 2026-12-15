// ============ ticket_orphan_test.go · 排队孤儿工单判据回归 ============
// 锁定 FindQueuedTicketsWithoutJob 的判据边界（2026-12-15 工单 162 卡排队根因）：
//   - queued + 无 job            ⇒ 孤儿（发版掐断后 job 已 done 的现网形态）
//   - queued + done/dead job     ⇒ 孤儿（终态 job 不再可执行）
//   - queued + queued job        ⇒ 非孤儿（即将被领，补建会双跑双扣费）
//   - queued + running job       ⇒ 非孤儿（worker 正在跑）
//   - pending_approval 无 job    ⇒ 非孤儿（不在排队态，本补偿只管 queued）
//
// 方言自钉 sqlite（AGENTS §一·4）；改名/改判据即红。
// =============================================
package store

import (
	"database/sql"
	"strconv"
	"testing"

	_ "modernc.org/sqlite"

	"translator/internal/config"
	"translator/internal/db"
)

// newOrphanStore 建自钉 sqlite 方言的内存 Store（AGENTS §一·4）。
func newOrphanStore(t *testing.T) *Store {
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
	st, err := New(sqldb)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// orphanFixture 种一张指定状态工单 + 可选地种一条指定状态 job。
func orphanFixture(t *testing.T, st *Store, status string, jobStatus string) int64 {
	t.Helper()
	tk, err := st.CreateTicket(1, 1, "孤儿判据工单", "源文", "", "en")
	if err != nil {
		t.Fatalf("建工单失败: %v", err)
	}
	if _, err := db.Exec(st.db, db.CurrentDialect(), "UPDATE tickets SET status=? WHERE id=?", status, tk.ID); err != nil {
		t.Fatalf("置状态失败: %v", err)
	}
	if jobStatus != "" {
		if _, err := db.Exec(st.db, db.CurrentDialect(),
			"INSERT INTO jobs (type, payload, status) VALUES ('ticket_run', ?, ?)",
			`{"ticket_id":`+strconv.FormatInt(tk.ID, 10)+`}`, jobStatus); err != nil {
			t.Fatalf("种 job 失败: %v", err)
		}
	}
	return tk.ID
}

// TestFindQueuedTicketsWithoutJob 验证孤儿判据的五种形态边界。
func TestFindQueuedTicketsWithoutJob(t *testing.T) {
	st := newOrphanStore(t)

	orphanNoJob := orphanFixture(t, st, "queued", "")
	orphanDone := orphanFixture(t, st, "queued", "done")
	orphanDead := orphanFixture(t, st, "queued", "dead")
	withQueuedJob := orphanFixture(t, st, "queued", "queued")
	withRunningJob := orphanFixture(t, st, "queued", "running")
	notQueued := orphanFixture(t, st, "pending_approval", "")

	ids, err := st.FindQueuedTicketsWithoutJob()
	if err != nil {
		t.Fatalf("FindQueuedTicketsWithoutJob 失败: %v", err)
	}
	got := make(map[int64]bool, len(ids))
	for _, id := range ids {
		got[id] = true
	}
	want := map[int64]bool{orphanNoJob: true, orphanDone: true, orphanDead: true}
	for id := range want {
		if !got[id] {
			t.Fatalf("工单 %d 应判为孤儿却未返回（实得 ids=%v）", id, ids)
		}
	}
	for _, id := range []int64{withQueuedJob, withRunningJob, notQueued} {
		if got[id] {
			t.Fatalf("工单 %d 不应判为孤儿（有活跃 job 或非 queued 态），实得 ids=%v", id, ids)
		}
	}
	if len(ids) != len(want) {
		t.Fatalf("孤儿数应为 %d，实得 %d（ids=%v）", len(want), len(ids), ids)
	}
}

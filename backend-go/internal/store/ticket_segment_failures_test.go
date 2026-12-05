// ============ 本文件职责中文说明 ============
// A2 闸门：`ticket_segment_failures`（逐段未译出记账）的数据层锁（★ 2026-12-04）。
//
// 守四件事：
//  1. 建表幂等（重复调用不报错，老库启动自动补）；
//  2. 唯一键 (ticket_id, lang, src_hash) 生效：同键重复失败**只累加 attempts、不插新行**，
//     且只有第一次返回 first=true（A3 的"只打一行 WARN"就靠这个布尔）；
//  3. 每单行数上限 5000：超出只累加已有行、不再插新行（防超长文档撑爆表）；
//  4. 键必须是 sha256(源文)（与 B 的进程内账本同键，两处各算一遍哈希迟早分叉）。
//
// 方言口径（AGENTS §一·4）：主腿固定内存 SQLite 并显式钉 config.C.DatabaseDriver；
// PG 腿在 `DB_DRIVER=postgres DB_DSN=...`（run_uat 主矩阵）下真跑，环境不具备时 Skip 并留注释。
// ============================================
package store

import (
	"database/sql"
	"os"
	"testing"

	_ "modernc.org/sqlite"

	"translator/internal/config"
	"translator/internal/db"
)

// tsfTestStore 建内存 SQLite Store（显式钉方言，防 UAT PG 矩阵的 env 泄漏进本包）。
func tsfTestStore(t *testing.T) *Store {
	t.Helper()
	old := config.C
	cfg := config.Default()
	cfg.DatabaseDriver = "sqlite"
	config.C = cfg
	t.Cleanup(func() { config.C = old })

	conn, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	s, err := New(conn)
	if err != nil {
		t.Fatalf("创建 Store 失败: %v", err)
	}
	return s
}

// TestSegmentFailuresMigrateIdempotent 建表幂等：重复迁移不报错，表可用。
func TestSegmentFailuresMigrateIdempotent(t *testing.T) {
	s := tsfTestStore(t)
	for i := 0; i < 3; i++ {
		if err := s.TicketSegmentFailuresMigrate(); err != nil {
			t.Fatalf("第 %d 次迁移失败: %v", i+1, err)
		}
	}
	if _, _, err := s.RecordSegmentFailure(SegmentFailure{
		TicketID: 1, Lang: "he", FragIndex: 55, SrcHash: SegmentSrcHash("④ 分发"),
		SrcText: "④ 分发", Reason: "same_as_source", Stage: "initial",
	}); err != nil {
		t.Fatalf("迁移后写入失败: %v", err)
	}
}

// TestSegmentFailuresAccumulate 同键重复失败只累加 attempts，不插新行；首次标记只有一次。
func TestSegmentFailuresAccumulate(t *testing.T) {
	s := tsfTestStore(t)
	src := "④ 分发"
	rec := SegmentFailure{
		TicketID: 136, Lang: "he", FragIndex: 55, SrcHash: SegmentSrcHash(src),
		SrcText: src, Reason: "same_as_source", Stage: "initial",
	}

	n, first, err := s.RecordSegmentFailure(rec)
	if err != nil || n != 1 || !first {
		t.Fatalf("首次失败应 attempts=1 first=true，得 n=%d first=%v err=%v", n, first, err)
	}
	rec.Reason = "length_explosion"
	rec.Stage = "rescue"
	n, first, err = s.RecordSegmentFailure(rec)
	if err != nil || n != 2 || first {
		t.Fatalf("第二次失败应 attempts=2 first=false，得 n=%d first=%v err=%v", n, first, err)
	}

	rows, err := s.ListSegmentFailures(136)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("同键应只留一行，实际 %d 行（唯一键没生效）", len(rows))
	}
	if rows[0].Attempts != 2 || rows[0].Reason != "length_explosion" || rows[0].Stage != "rescue" {
		t.Fatalf("累加/刷新语义不对: %+v", rows[0])
	}
}

// TestSegmentFailuresKeyIsolation 唯一键必须带 lang 与 src_hash 两维：
// 同一段在两种语言下各记一行；同语种不同源文各记一行。
func TestSegmentFailuresKeyIsolation(t *testing.T) {
	s := tsfTestStore(t)
	base := SegmentFailure{TicketID: 7, FragIndex: 1, SrcText: "产品", Reason: "refusal", Stage: "initial"}
	for _, lang := range []string{"he", "ja"} {
		r := base
		r.Lang = lang
		r.SrcHash = SegmentSrcHash(base.SrcText)
		if _, _, err := s.RecordSegmentFailure(r); err != nil {
			t.Fatalf("写入 %s 失败: %v", lang, err)
		}
	}
	r := base
	r.Lang = "he"
	r.SrcHash = SegmentSrcHash("产品说明书")
	r.SrcText = "产品说明书"
	if _, _, err := s.RecordSegmentFailure(r); err != nil {
		t.Fatalf("写入另一源文失败: %v", err)
	}
	rows, err := s.ListSegmentFailures(7)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("两语种+不同源文应 3 行，实际 %d 行", len(rows))
	}
}

// TestSegmentFailuresPerTicketCap 撞每单上限后不再插新行（已有行仍可累加）。
func TestSegmentFailuresPerTicketCap(t *testing.T) {
	s := tsfTestStore(t)
	const tid = 999
	now := "2026-12-04T00:00:00Z"
	// 直接批量灌满上限（走产品接口会因"数行数"变成 O(n²)，这里只测上限语义本身）。
	for i := 0; i < SegmentFailurePerTicketCap; i++ {
		if _, err := s.db.Exec(`INSERT INTO ticket_segment_failures
			(ticket_id, lang, frag_index, src_hash, src_text, reason, stage, attempts, created_at, updated_at)
			VALUES (?, 'he', ?, ?, 'x', 'empty', 'initial', 1, ?, ?)`,
			tid, i, SegmentSrcHash("x"+string(rune(i))), now, now); err != nil {
			t.Fatalf("灌第 %d 行失败: %v", i, err)
		}
	}
	rec := SegmentFailure{TicketID: tid, Lang: "he", FragIndex: 1, SrcHash: SegmentSrcHash("brand-new"),
		SrcText: "brand-new", Reason: "refusal", Stage: "initial"}
	n, first, err := s.RecordSegmentFailure(rec)
	if err != nil {
		t.Fatalf("撞上限不应报错: %v", err)
	}
	if n != 0 || first {
		t.Fatalf("撞上限应跳过插入，得 n=%d first=%v", n, first)
	}
	// 已有行不受上限影响：仍可累加（这是"超出只累加计数"的另一半）。
	existing := SegmentFailure{TicketID: tid, Lang: "he", FragIndex: 0,
		SrcHash: SegmentSrcHash("x" + string(rune(0))), SrcText: "x", Reason: "refusal", Stage: "rescue"}
	if n, first, err := s.RecordSegmentFailure(existing); err != nil || n != 2 || first {
		t.Fatalf("上限内已有行应能累加，得 n=%d first=%v err=%v", n, first, err)
	}
}

// TestSegmentFailuresRejectsBadInput 必填项缺失即拒（不静默落一行无成因的记录）。
func TestSegmentFailuresRejectsBadInput(t *testing.T) {
	s := tsfTestStore(t)
	cases := []SegmentFailure{
		{TicketID: 0, Lang: "he", SrcHash: "h", Reason: "r", Stage: "s"},
		{TicketID: 1, Lang: "", SrcHash: "h", Reason: "r", Stage: "s"},
		{TicketID: 1, Lang: "he", SrcHash: "", Reason: "r", Stage: "s"},
		{TicketID: 1, Lang: "he", SrcHash: "h", Reason: "", Stage: "s"},
		{TicketID: 1, Lang: "he", SrcHash: "h", Reason: "r", Stage: ""},
	}
	for i, c := range cases {
		if _, _, err := s.RecordSegmentFailure(c); err == nil {
			t.Fatalf("第 %d 个缺字段的入参应报错", i)
		}
	}
}

// TestSegmentFailuresPostgres PG 方言腿：建表 + upsert 在真驱动上跑一次。
// 环境不具备时 Skip（SQLite 腿已覆盖同名 SQL 的解析与执行，环境缺失不是回归）。
func TestSegmentFailuresPostgres(t *testing.T) {
	dsn := os.Getenv("DB_DSN")
	if os.Getenv("DB_DRIVER") != "postgres" || dsn == "" {
		t.Skip("PG 方言腿需要 DB_DRIVER=postgres DB_DSN=...（run_uat 主矩阵提供）")
	}
	prev := config.C
	cfg := config.Default()
	cfg.DatabaseDriver = "postgres"
	config.C = cfg
	t.Cleanup(func() { config.C = prev })

	conn, err := db.Open(db.Config{Driver: db.DriverPostgres, DSN: dsn})
	if err != nil {
		t.Fatalf("打开 PG 失败（矩阵环境下这算回归）: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	s, err := New(conn)
	if err != nil {
		t.Fatalf("store.New(PG) 失败: %v", err)
	}
	const tid = 999998
	t.Cleanup(func() { _, _ = s.db.Exec(`DELETE FROM ticket_segment_failures WHERE ticket_id=$1`, tid) })
	rec := SegmentFailure{TicketID: tid, Lang: "he", FragIndex: 55, SrcHash: SegmentSrcHash("④ 分发"),
		SrcText: "④ 分发", Reason: "same_as_source", Stage: "initial"}
	if n, first, err := s.RecordSegmentFailure(rec); err != nil || n != 1 || !first {
		t.Fatalf("PG 首次写入失败: n=%d first=%v err=%v", n, first, err)
	}
	if n, _, err := s.RecordSegmentFailure(rec); err != nil || n != 2 {
		t.Fatalf("PG 累加失败: n=%d err=%v", n, err)
	}
	rows, err := s.ListSegmentFailures(tid)
	if err != nil || len(rows) != 1 || rows[0].Attempts != 2 {
		t.Fatalf("PG 读取不对: rows=%+v err=%v", rows, err)
	}
}

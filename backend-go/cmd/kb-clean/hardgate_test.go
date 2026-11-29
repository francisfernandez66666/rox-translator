package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"translator/internal/config"
	"translator/internal/db"
	"translator/internal/qualityjudge"
)

func hardGateFixture(t *testing.T) *sql.DB {
	t.Helper()
	old := config.C
	cfg := config.Default()
	cfg.DatabaseDriver = "sqlite"
	config.C = cfg
	t.Cleanup(func() { config.C = old })
	raw, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "hardgate.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	for _, ddl := range []string{
		`CREATE TABLE kb_pack_sources (id INTEGER PRIMARY KEY, tier INTEGER, lang TEXT)`,
		`CREATE TABLE kb_entries (id INTEGER PRIMARY KEY, tenant_id INTEGER, package_id INTEGER,
			layer INTEGER, source_lang TEXT, source_text TEXT, target_lang TEXT, target_text TEXT, module TEXT,
			vector BLOB, created_at TEXT, updated_at TEXT)`,
		`CREATE TABLE tm_segments (zh_hash TEXT, zh TEXT, tenant_id INTEGER, pack_id INTEGER, en TEXT, ru TEXT, he TEXT, module TEXT)`,
	} {
		if _, err := raw.Exec(ddl); err != nil {
			t.Fatal(ddl, err)
		}
	}
	_, _ = raw.Exec(`INSERT INTO kb_pack_sources(id,tier,lang) VALUES (1,1,'en'),(16,1,'ru'),(314,3,'he'),(5,1,'en')`)
	rows := [][]interface{}{
		{29161, 0, 18, 1, "zh", "经销商", "en", "Retail shop", "scrape:1"},
		{29498, 0, 18, 1, "zh", "经销商", "ru", "Магазин", "scrape:16"},
		{29234, 0, 20, 1, "zh", "经销商", "en", "Distributor", "scrape:5"},
		{79689, 1, 18, 1, "zh", "经销商", "en", "Retail shop", "scrape:1"},
		{79699, 1, 18, 1, "zh", "经销商", "ru", "Магазин", "scrape:16"},
		{7, 0, 18, 1, "zh", "供应商", "en", "supplier", "scrape:314"},
		{8, 0, 18, 2, "zh", "客户", "en", "Customer", "scrape:314"},
		{9, 0, 18, 1, "he", "משתמש", "he", "משתמש", "scrape:314"},
		{12, 0, 18, 1, "zh", "manual", "en", "manual", "scrape:314"},
		{10, 0, 18, 1, "zh", "空值", "en", "", "scrape:314"},
		{11, 0, 18, 1, "zh", "奇瑞", "en", "Chery", "brand"},
	}
	for _, r := range rows {
		if _, err := db.Exec(raw, db.CurrentDialect(),
			`INSERT INTO kb_entries(id,tenant_id,package_id,layer,source_lang,source_text,target_lang,target_text,module) VALUES(?,?,?,?,?,?,?,?,?)`, r...); err != nil {
			t.Fatal(err)
		}
	}
	return raw
}

func TestLoadHardGateEntriesFullScope(t *testing.T) {
	raw := hardGateFixture(t)
	got, err := loadHardGateEntries(raw, "", 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]bool{29161: true, 29498: true, 29234: true, 79689: true, 79699: true, 7: true}
	if len(got) != len(want) {
		t.Fatalf("硬闸范围条数不符: got=%d want=%d (%+v)", len(got), len(want), got)
	}
	for _, e := range got {
		if !want[e.ID] {
			t.Fatalf("不该进硬闸清洗池 id=%d module=%s layer=%d src=%q", e.ID, e.Module, e.Layer, e.SrcLang)
		}
		if e.Tier == 0 && e.ID != 7 {
			t.Fatalf("tier 未带出 id=%d", e.ID)
		}
	}
}

func TestHardGateCanonicalSelfCheck(t *testing.T) {
	if err := assertCanonicalDecision(); err != nil {
		t.Fatal(err)
	}
}

func TestDecideHardGateScopeAndActions(t *testing.T) {
	good := qualityjudge.Result{Conclusive: true, Pass: true, Term: 90, Semantic: 90}
	low := qualityjudge.Result{Conclusive: true, Pass: false, Term: 30, Semantic: 40, Reason: "low"}

	cases := []struct {
		name   string
		e      cleanEntry
		r      qualityjudge.Result
		err    error
		want   string
		newTxt string
	}{
		{"canonical_en", cleanEntry{ID: 29161, TenantID: 0, PackageID: 18, SrcText: "经销商", TgtLang: "en", TgtText: "Retail shop"}, good, nil, actionReplace, "dealer"},
		{"canonical_ru", cleanEntry{ID: 29498, TenantID: 0, PackageID: 18, SrcText: "经销商", TgtLang: "ru", TgtText: "Магазин"}, good, nil, actionReplace, "дилер"},
		{"out_of_scope_package", cleanEntry{ID: 29234, TenantID: 0, PackageID: 20, SrcText: "经销商", TgtLang: "en", TgtText: "Distributor"}, low, nil, actionDemote, ""},
		{"unknown_keep", cleanEntry{ID: 7, TenantID: 0, PackageID: 18, SrcText: "供应商", TgtLang: "en", TgtText: "supplier"}, qualityjudge.Result{}, context.DeadlineExceeded, actionKeep, ""},
		{"model_low_demote", cleanEntry{ID: 8, TenantID: 0, PackageID: 18, SrcText: "客户", TgtLang: "en", TgtText: "Customer"}, low, nil, actionDemote, ""},
		{"good_keep", cleanEntry{ID: 7, TenantID: 0, PackageID: 18, SrcText: "供应商", TgtLang: "en", TgtText: "supplier"}, good, nil, actionKeep, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := decideHardGate(tc.e, tc.r, tc.err, 70, nil)
			if d.Action != tc.want || d.NewText != tc.newTxt {
				t.Fatalf("got action=%s new=%q, want %s/%q (flags=%v)", d.Action, d.NewText, tc.want, tc.newTxt, d.Flags)
			}
		})
	}
}

func TestConflictWinnersCanonicalWins(t *testing.T) {
	entries := []cleanEntry{
		{ID: 29234, TenantID: 0, PackageID: 20, SrcText: "经销商", TgtLang: "en", TgtText: "Distributor", Tier: 1},
		{ID: 29161, TenantID: 0, PackageID: 18, SrcText: "经销商", TgtLang: "en", TgtText: "Retail shop", Tier: 1},
	}
	winners := conflictWinners(entries)
	if got := winners["经销商\x00en"]; got != 29161 {
		t.Fatalf("canonical 行未胜出: got=%d want=29161", got)
	}
}

type fakeHardJudge struct{}

func (fakeHardJudge) Evaluate(context.Context, string, string, string) (qualityjudge.Result, error) {
	return qualityjudge.Result{Conclusive: true, Pass: true, Term: 95, Semantic: 95}, nil
}

// A2/A10 行为锁：REPORT 跑完必须产出 evidence/decision，且一行库都不写。
func TestRunHardGateReportDoesNotWrite(t *testing.T) {
	raw := hardGateFixture(t)
	var before int
	if err := raw.QueryRow("SELECT COUNT(*) FROM kb_entries").Scan(&before); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := runHardGate(context.Background(), raw, nil, fakeHardJudge{}, "en", 0, out, false, 70); err != nil {
		t.Fatal(err)
	}
	ev, err := os.ReadFile(filepath.Join(out, "evidence.jsonl"))
	if err != nil || len(ev) == 0 {
		t.Fatalf("evidence 为空: err=%v", err)
	}
	dec, err := os.ReadFile(filepath.Join(out, "decision.jsonl"))
	if err != nil || len(dec) == 0 {
		t.Fatalf("decision 为空: err=%v", err)
	}
	var after int
	if err := raw.QueryRow("SELECT COUNT(*) FROM kb_entries").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatalf("REPORT 不该写库: before=%d after=%d", before, after)
	}
	if _, err := os.Stat(filepath.Join(out, "backup.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("REPORT 不该产生 backup: err=%v", err)
	}
}

func TestNoRepairInHardGateSource(t *testing.T) {
	b, err := os.ReadFile("hardgate.go")
	if err != nil {
		t.Fatal(err)
	}
	if !noRepairInHardGateSource(string(b)) {
		t.Fatal("hardgate.go 里出现了 Repair 调用")
	}
}

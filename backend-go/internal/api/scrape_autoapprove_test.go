package api

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"translator/internal/config"
	"translator/internal/qualityjudge"
	"translator/internal/store"
)

type fakeStageJudge struct {
	r   qualityjudge.Result
	err error
}

func (f fakeStageJudge) Evaluate(context.Context, string, string, string) (qualityjudge.Result, error) {
	return f.r, f.err
}

func TestDeterministicPhraseGate(t *testing.T) {
	cases := []struct {
		name string
		p    *store.KBStagedPhrase
		want bool
	}{
		{"ok", &store.KBStagedPhrase{Lang: "en", Phrase: "cheap", Replacement: "affordable"}, true},
		{"empty", &store.KBStagedPhrase{Lang: "en", Phrase: "cheap", Replacement: "  "}, false},
		{"same_form", &store.KBStagedPhrase{Lang: "en", Phrase: "cheap", Replacement: "cheap"}, false},
		{"script_mismatch", &store.KBStagedPhrase{Lang: "en", Phrase: "cheap", Replacement: "便宜"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := deterministicPhraseOK(tc.p); got != tc.want {
				t.Fatalf("got=%t want=%t", got, tc.want)
			}
		})
	}
}

// A12 行为锁：pending 池经 autoDisposeStaged 后必须清零，且词按判据落 L2，不残留人工入口。
func TestAutoDisposeStagedLeavesNoPending(t *testing.T) {
	old := config.C
	cfg := config.Default()
	cfg.DatabaseDriver = "sqlite"
	config.C = cfg
	t.Cleanup(func() { config.C = old })
	raw, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "staged.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	st, err := store.New(raw)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := st.CreateKBPackage(store.SharedHostTenant, 0, "auto", "汽车行业", store.PackIndustry, store.PackRoleSource)
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.StageEntriesBatch([]*store.KBStagedEntry{{
		TargetPackID: pkg.ID, PackType: store.PackIndustry, SourceID: 1,
		SrcLang: "zh", SrcText: "经销商", TgtLang: "en", TgtText: "dealer", Tier: 1, Layer: 1,
	}})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st}
	if err := s.autoDisposeStaged(context.Background()); err != nil {
		t.Fatal(err)
	}
	pending, _ := st.ListStagedEntries("", "pending", "", 0, 0)
	if len(pending) != 0 {
		t.Fatalf("pending 未清零: %d", len(pending))
	}
	approved, _ := st.ListStagedEntries("", "approved", "", 0, 0)
	if len(approved) != 1 {
		t.Fatalf("应有 1 条 approved 痕迹，实际 %d", len(approved))
	}
	var layer int
	if err := raw.QueryRow("SELECT layer FROM kb_entries WHERE source_text=? AND target_lang=?", "经销商", "en").Scan(&layer); err != nil {
		t.Fatal(err)
	}
	if layer != 2 {
		t.Fatalf("无判据时应降 L2，实际 layer=%d", layer)
	}
}

func TestDisposeStagedEntryNoHumanQueue(t *testing.T) {
	good := fakeStageJudge{r: qualityjudge.Result{Conclusive: true, Pass: true, Term: 90, Semantic: 90}}
	bad := fakeStageJudge{r: qualityjudge.Result{Conclusive: true, Pass: false, Term: 20, Semantic: 30, Reason: "low"}}
	broken := fakeStageJudge{err: errors.New("429")}

	cases := []struct {
		name      string
		judge     stagedJudge
		e         *store.KBStagedEntry
		approve   bool
		wantLayer int
	}{
		{
			name: "zh_pass_keeps_layer1", judge: good,
			e:       &store.KBStagedEntry{SrcLang: "zh", SrcText: "经销商", TgtLang: "en", TgtText: "dealer", Layer: 1},
			approve: true, wantLayer: 1,
		},
		{
			name: "zh_low_demotes_to_layer2", judge: bad,
			e:       &store.KBStagedEntry{SrcLang: "zh", SrcText: "供应商", TgtLang: "en", TgtText: "supplier", Layer: 1},
			approve: true, wantLayer: 2,
		},
		{
			name: "judge_error_demotes_to_layer2", judge: broken,
			e:       &store.KBStagedEntry{SrcLang: "zh", SrcText: "客户", TgtLang: "en", TgtText: "Customer", Layer: 1},
			approve: true, wantLayer: 2,
		},
		{
			name: "non_zh_demotes_to_layer2", judge: good,
			e:       &store.KBStagedEntry{SrcLang: "he", SrcText: "לקוח", TgtLang: "en", TgtText: "customer", Layer: 1},
			approve: true, wantLayer: 2,
		},
		{
			name: "script_mismatch_rejects", judge: good,
			e:       &store.KBStagedEntry{SrcLang: "zh", SrcText: "客户", TgtLang: "en", TgtText: "英语", Layer: 1},
			approve: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			approve, layer, reason := disposeStagedEntry(context.Background(), tc.judge, tc.e)
			if approve != tc.approve || (approve && layer != tc.wantLayer) {
				t.Fatalf("got approve=%t layer=%d reason=%s; want approve=%t layer=%d", approve, layer, reason, tc.approve, tc.wantLayer)
			}
			if reason == "" {
				t.Fatal("原因不能为空（审计需要）")
			}
		})
	}
}

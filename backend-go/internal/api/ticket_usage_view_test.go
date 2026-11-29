// ============ ticket_usage_view_test.go · 职责说明 ============
// 工单列表消耗出参：账本汇总、阶段明细、历史回退三态。
// ============================================================
package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"translator/internal/auth"
	"translator/internal/llm"
	"translator/internal/store"
	"translator/internal/tenant"
)

func ticketRowByID(t *testing.T, body map[string]interface{}, id int64) map[string]interface{} {
	t.Helper()
	for _, raw := range ticketIDsFromRaw(t, body) {
		m := raw.(map[string]interface{})
		if int64(m["id"].(float64)) == id {
			return m
		}
	}
	t.Fatalf("列表里没有工单 %d", id)
	return nil
}

func TestChargeUsageRealtimeCarriesTicketStage(t *testing.T) {
	p := newPlatformCostProbe(t)
	tk, err := p.s.Store.CreateTicket(p.tid, p.memberID, "归因工单", "原文", "", "en")
	if err != nil {
		t.Fatal(err)
	}
	ctx := tenant.WithTenant(context.Background(), p.tid)
	ctx = tenant.WithUser(ctx, p.memberID)
	ctx = llm.WithTicketID(ctx, tk.ID)
	ctx = llm.WithUsageStage(ctx, llm.UsageStageEvalsInitial)
	ctx = llm.WithPlatformCost(ctx, llm.PlatformEvals)
	if err := p.s.ChargeUsageRealtime(ctx, "judge", 1000, 0); err != nil {
		t.Fatal(err)
	}
	sum, err := p.s.Store.TicketUsageForIDs(p.tid, []int64{tk.ID})
	if err != nil {
		t.Fatal(err)
	}
	st, ok := sum[tk.ID].Stages[llm.UsageStageEvalsInitial]
	if !ok || st.Tokens <= 0 {
		t.Fatalf("evals 用量必须带 ticket_id/stage 入账，实得 %+v", sum[tk.ID])
	}
}

func TestTicketListUsageLedgerAndLegacyFallback(t *testing.T) {
	s, _, _ := newF44Probe(t)
	u, err := s.Store.CreateUser(1, "ticket_usage_user", "hash", "工单消耗测试", store.RoleUser, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := auth.Sign(u, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := s.Store.CreateTicket(1, u.ID, "账本工单", "原文", "", "en")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Store.MarkTicketUsageStage(1, ledger.ID, "qa", "success"); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.LogUsageAttributed(1, 1, ledger.ID, "ai_initial", "translate", "p", "m", "en", 400000, "text", "pro"); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.LogUsageAttributed(1, 1, ledger.ID, "evals_initial", "evals", "p", "m", "en", 200000, "platform", "pro"); err != nil {
		t.Fatal(err)
	}
	legacy, err := s.Store.CreateTicket(1, u.ID, "历史工单", "原文", "", "en")
	if err != nil {
		t.Fatal(err)
	}
	legacy.TokensBilled = 400000
	if err := s.Store.UpdateTicket(legacy); err != nil {
		t.Fatal(err)
	}

	code, body := callTicketsListRaw(t, s, tok, "")
	if code != http.StatusOK {
		t.Fatalf("列表应 200，实得 %d: %v", code, body)
	}
	sum, err := s.Store.TicketUsageForIDs(1, []int64{ledger.ID})
	if err != nil {
		t.Fatal(err)
	}
	row := ticketRowByID(t, body, ledger.ID)
	if row["usage_source"] != "ledger" {
		t.Fatalf("新单必须走账本，实得 %v", row["usage_source"])
	}
	if got, want := row["points_consumed"], float64(s.Store.PointsFromTokens(sum[ledger.ID].TotalTokens)); got != want {
		t.Fatalf("总消耗应等于阶段账本汇总，实得 %v 期望 %v", got, want)
	}
	stages, ok := row["usage_stages"].([]interface{})
	if !ok || len(stages) != 3 {
		t.Fatalf("应含初翻/evals/零成本 QA 三阶段，实得 %#v", row["usage_stages"])
	}
	var stagePoints int64
	for _, raw := range stages {
		stagePoints += int64(raw.(map[string]interface{})["points"].(float64))
	}
	if stagePoints != int64(row["points_consumed"].(float64)) {
		t.Fatalf("阶段明细合计必须等于列内总计，实得 %d/%v", stagePoints, row["points_consumed"])
	}
	legacyRow := ticketRowByID(t, body, legacy.ID)
	if legacyRow["usage_source"] != "legacy" {
		t.Fatalf("历史单必须回退 legacy，实得 %v", legacyRow["usage_source"])
	}
	if got, want := legacyRow["points_consumed"], float64(s.Store.PointsFromTokens(legacy.TokensBilled)); got != want {
		t.Fatalf("历史汇总应回退 tokens_billed，实得 %v 期望 %v", got, want)
	}
	if arr, ok := legacyRow["usage_stages"].([]interface{}); !ok || len(arr) != 0 {
		t.Fatalf("历史单阶段必须为空数组，实得 %#v", legacyRow["usage_stages"])
	}
}

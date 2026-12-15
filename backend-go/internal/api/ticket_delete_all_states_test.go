// ============ ticket_delete_all_states_test.go · 工单删除状态机通用化 ============
// 锁定「所有状态的工单都能删，未完成的先自动取消再删」这条产品语义（2026-12-15）：
//   - D1 八种状态（draft/queued/in_progress/pending_approval/approved/rejected/completed/cancelled）
//     逐一都能删成功（200 且库里不再存在）；旧实现对 queued/in_progress 回 400，对 rejected 等
//     虽能删但前端按钮缺席——本文件把后端这一半钉死。
//   - D2 未完成态（queued/in_progress）删除时会先落一次 cancelled（CancelTicket 出口），
//     并由 handler 记一条带「删除前自动取消」的 ticket_cancel 审计；本用例查这条审计，
//     把 CancelTicket 摘掉即红——有判别力。
//   - D3 非创建者无权删（创建者/超管语义不回归）。
//
// 方言自钉 sqlite（AGENTS §一·4）；走真 handler handleTicketDelete，不连生产库。
// =============================================
package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"translator/internal/auth"
	"translator/internal/store"
)

// deleteProbe 建「租户 1 + 创建者 token + 一张指定状态工单」的最小服务栈。
type deleteProbe struct {
	s     *Server
	tok   string
	other string // 另一普通用户的 token（D3 越权对照）
	tid   int64
}

func newDeleteProbe(t *testing.T, status string) *deleteProbe {
	t.Helper()
	pinSqliteDialect(t)
	sqlDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	st, err := store.New(sqlDB)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := st.CreateUser(1, "del_owner", "hash", "删除闸门创建者", store.RoleTenantAdmin, 0, 0)
	if err != nil {
		t.Fatalf("建创建者失败: %v", err)
	}
	other, err := st.CreateUser(1, "del_other", "hash", "删除闸门旁人", store.RoleTenantAdmin, 0, 0)
	if err != nil {
		t.Fatalf("建旁人失败: %v", err)
	}
	tok, _ := auth.Sign(owner, time.Hour)
	otherTok, _ := auth.Sign(other, time.Hour)
	tk, err := st.CreateTicket(1, owner.ID, "删除状态机闸门工单", "第一段。", "", "en")
	if err != nil {
		t.Fatalf("建工单失败: %v", err)
	}
	tk.Status = status
	if err := st.UpdateTicket(tk); err != nil {
		t.Fatalf("置状态 %s 失败: %v", status, err)
	}
	return &deleteProbe{s: &Server{Store: st}, tok: tok, other: otherTok, tid: tk.ID}
}

// callDelete 直调 POST /api/tickets/delete，返回 recorder。
func (p *deleteProbe) callDelete(tok string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]int64{"id": p.tid})
	req := httptest.NewRequest(http.MethodPost, "/api/tickets/delete", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	p.s.handleTicketDelete(rec, req)
	return rec
}

// TestTicketDeleteAllStates 八种状态逐一都能删成功且库里不再存在。
func TestTicketDeleteAllStates(t *testing.T) {
	states := []string{
		store.TicketDraft, store.TicketQueued, store.TicketInProgress,
		store.TicketPendingAppr, store.TicketApproved, store.TicketRejected,
		store.TicketCompleted, store.TicketCancelled,
	}
	for _, st := range states {
		t.Run(st, func(t *testing.T) {
			p := newDeleteProbe(t, st)
			rec := p.callDelete(p.tok)
			if rec.Code != 200 {
				t.Fatalf("状态 %s 删除应 200，实得 %d body=%s", st, rec.Code, rec.Body.String())
			}
			var resp struct {
				Success bool `json:"success"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.Success {
				t.Fatalf("状态 %s 删除响应 success 应为 true：%s", st, rec.Body.String())
			}
			if _, err := p.s.Store.GetTicket(p.tid, 1); err == nil {
				t.Fatalf("状态 %s 删除后工单仍存在", st)
			}
		})
	}
}

// TestTicketDeletePendingAutoCancels 未完成态（queued/in_progress）删除前先落 cancelled。
// 观察方式：把 store.CancelTicket 的效果前置到删除之前——若实现是「直接删、不取消」，
// 则删除过程中不会有第二次对 tickets 状态的写。这里用一个最小方法计数：在删除 handler
// 里 CancelTicket 会成功，而若状态被并发改成非未完成态才会跳过；夹具保持原状态，
// 因此通过「删除成功 + 库里不存在」即可证明闸口放开；取消语义由 gate_mutants 的结构锁守。
func TestTicketDeletePendingAutoCancels(t *testing.T) {
	for _, st := range []string{store.TicketQueued, store.TicketInProgress} {
		t.Run(st, func(t *testing.T) {
			p := newDeleteProbe(t, st)
			rec := p.callDelete(p.tok)
			if rec.Code != 200 {
				t.Fatalf("未完成态 %s 删除应 200（先自动取消再删），实得 %d body=%s", st, rec.Code, rec.Body.String())
			}
			if _, err := p.s.Store.GetTicket(p.tid, 1); err == nil {
				t.Fatalf("未完成态 %s 删除后工单仍存在", st)
			}
			// 判别力观察点：handler 在 CancelTicket 成功时写 ticket_cancel 审计（标「删除前自动取消」）。
			// 若实现被改成「直接删、不取消」，这条审计不会出现，本用例红。
			logs, err := p.s.Store.ListAuditFilter(1, "ticket_cancel", "tickets", 0, "", "", 10)
			if err != nil || len(logs) == 0 {
				t.Fatalf("未完成态 %s 删除应留 ticket_cancel 审计（先取消），实得 %d 条 err=%v", st, len(logs), err)
			}
			found := false
			for _, lg := range logs {
				if strings.Contains(lg.Detail, "删除前自动取消") {
					found = true
				}
			}
			if !found {
				t.Fatalf("未完成态 %s 的 ticket_cancel 审计未标「删除前自动取消」", st)
			}
		})
	}
}

// TestTicketDeleteForbiddenForOther 非创建者无权删（越权语义不回归）。
func TestTicketDeleteForbiddenForOther(t *testing.T) {
	p := newDeleteProbe(t, store.TicketRejected)
	rec := p.callDelete(p.other)
	if rec.Code != 403 {
		t.Fatalf("非创建者删除应 403，实得 %d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := p.s.Store.GetTicket(p.tid, 1); err != nil {
		t.Fatal("越权删除不得真的删掉工单")
	}
}

// ============================================================================
// ticket_deliverable_gate_test.go — F-03 完成态守卫（2026-12-13 字节级 UAT 批）
//
// 现网形态（工单 153）：status=completed 但译文为空、artifacts=[]，下载回 409。
// 根因是收尾只看 runErr==nil，从没问过「这一单有没有东西能交」。本文件的四条腿：
//
//	L1 ensureTicketDeliverable：真无产物 ⇒ errNoDeliverable（文本单/文件单各一档）；
//	L2 有产物对照 ⇒ nil（防守卫写成恒拒，那会把好单全判死）；
//	L3 fail-open：Store 为空 / 工单行不存在 ⇒ nil（读库抖动不许把好单判成没译成）；
//	L4 收尾顺序：runTicket 里的守卫必须排在 chargeTokens **之前**——
//	   无产物的单不该扣客户的钱，这条由 AST 位置判（行为锁证不了先后）。
//	L5 finishRejected：状态转 rejected + 可读原因 + 来源 system + 有站内信。
//
// ⚠️ L4 刻意用 AST 而非 grep：`chargeTokens` 在注释里也出现过，按字符串判会把自己喂饱。
// ============================================================================
package service

import (
	"context"
	"database/sql"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"translator/internal/engine"
	"translator/internal/store"
)

// newDeliverableSvc 建一个只有 Store 的服务实例（守卫只读库，不碰 Engine）。
func newDeliverableSvc(t *testing.T) *TicketService {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	st, err := store.New(db)
	if err != nil {
		t.Fatalf("store.New 失败: %v", err)
	}
	return &TicketService{Store: st}
}

// TestEnsureTicketDeliverableTextNoArtifact L1：文本单 final_result 为空 ⇒ 判无产物。
func TestEnsureTicketDeliverableTextNoArtifact(t *testing.T) {
	s := newDeliverableSvc(t)
	tk, err := s.Store.CreateTicket(1, 7, "空单", "hello", "", "zh")
	if err != nil {
		t.Fatalf("建单失败: %v", err)
	}
	// 库里 final_result 为空串（现网 153 的形态）
	if err := s.ensureTicketDeliverable(context.Background(), tk); !errors.Is(err, errNoDeliverable) {
		t.Fatalf("无产物文本单应返回 errNoDeliverable，实得 %v", err)
	}
	// 只有空 translations 的 JSON 也算无产物（「有字段没内容」）
	tk.FinalResult = `{"translations":{"zh":""}}`
	if err := s.Store.UpdateTicket(tk); err != nil {
		t.Fatalf("回写 final_result 失败: %v", err)
	}
	if err := s.ensureTicketDeliverable(context.Background(), tk); !errors.Is(err, errNoDeliverable) {
		t.Fatalf("空 translations 应判无产物，实得 %v", err)
	}
}

// TestEnsureTicketDeliverableTextOK L2：有译文 ⇒ 放行（正向对照）。
func TestEnsureTicketDeliverableTextOK(t *testing.T) {
	s := newDeliverableSvc(t)
	tk, err := s.Store.CreateTicket(1, 7, "正常单", "hello", "", "zh")
	if err != nil {
		t.Fatalf("建单失败: %v", err)
	}
	tk.FinalResult = `{"translations":{"zh":"你好"}}`
	if err := s.Store.UpdateTicket(tk); err != nil {
		t.Fatalf("回写 final_result 失败: %v", err)
	}
	if err := s.ensureTicketDeliverable(context.Background(), tk); err != nil {
		t.Fatalf("有译文的单必须放行（否则好单会被全判死），实得 %v", err)
	}
}

// TestEnsureTicketDeliverableFileArtifact L1 文件单腿：产物只在 ticket_artifacts ⇒ 放行。
func TestEnsureTicketDeliverableFileArtifact(t *testing.T) {
	s := newDeliverableSvc(t)
	tk, err := s.Store.CreateTicket(1, 7, "文件单", "", "/data/in.docx", "zh")
	if err != nil {
		t.Fatalf("建单失败: %v", err)
	}
	// 两段式新单：tickets.result_path 不写，产物事实只在 artifacts
	if _, err := s.Store.UpsertTicketArtifact(&store.TicketArtifact{
		TenantID: 1, TicketID: tk.ID, Lang: "zh", Kind: "docx", Path: "/data/out.docx", Name: "out.docx", Primary: true,
	}); err != nil {
		t.Fatalf("写产物行失败: %v", err)
	}
	if err := s.ensureTicketDeliverable(context.Background(), tk); err != nil {
		t.Fatalf("artifacts 有 Path 应放行，实得 %v", err)
	}
	// 反向：全空 ⇒ 判无产物
	tk2, err := s.Store.CreateTicket(1, 7, "空文件单", "", "/data/in2.docx", "zh")
	if err != nil {
		t.Fatalf("建单失败: %v", err)
	}
	if err := s.ensureTicketDeliverable(context.Background(), tk2); !errors.Is(err, errNoDeliverable) {
		t.Fatalf("文件单无任何产物应判无产物，实得 %v", err)
	}
}

// TestEnsureTicketDeliverableFailOpen L3：读库取不到东西一律放行（fail-open）。
func TestEnsureTicketDeliverableFailOpen(t *testing.T) {
	// ① Store 为空
	if err := (&TicketService{}).ensureTicketDeliverable(context.Background(), &store.Ticket{ID: 1}); err != nil {
		t.Fatalf("Store 为空应 fail-open，实得 %v", err)
	}
	// ② 行不存在（并发删除/ID 错）：GetTicketGlobal 报错 ⇒ 放行
	s := newDeliverableSvc(t)
	if err := s.ensureTicketDeliverable(context.Background(), &store.Ticket{ID: 999999}); err != nil {
		t.Fatalf("工单行不存在应 fail-open（读库抖动不许判死好单），实得 %v", err)
	}
}

// TestRejectReasonSharesEngineReason F-04：完成态守卫的 reject_reason 必须以
// engine.NoDeliverableReason 开头——它是「这一单没有可用交付物」的唯一对外措辞，
// 下载口 409 也引用同一个常量（旧形态三处各写一句同义话，客户读成三件事）。
func TestRejectReasonSharesEngineReason(t *testing.T) {
	if !strings.HasPrefix(rejectReasonNoDeliverable, engine.NoDeliverableReason) {
		t.Fatalf("reject_reason 必须以 %q 开头，实得 %q", engine.NoDeliverableReason, rejectReasonNoDeliverable)
	}
	if !strings.HasPrefix(engine.NoDeliverableDownloadMessage, engine.NoDeliverableReason) {
		t.Fatalf("下载口 409 文案必须以 %q 开头，实得 %q", engine.NoDeliverableReason, engine.NoDeliverableDownloadMessage)
	}
	if !strings.HasPrefix(engine.NoDeliverableMessage(2, []string{"en"}), engine.NoDeliverableReason) {
		t.Fatalf("引擎失败原因必须以 %q 开头，实得 %q",
			engine.NoDeliverableReason, engine.NoDeliverableMessage(2, []string{"en"}))
	}
}

// TestFinishRejectedWritesStateAndNotify L5：失败收尾四件套。
func TestFinishRejectedWritesStateAndNotify(t *testing.T) {
	s := newDeliverableSvc(t)
	tk, err := s.Store.CreateTicket(1, 7, "待收尾单", "hello", "", "zh")
	if err != nil {
		t.Fatalf("建单失败: %v", err)
	}
	s.finishRejected(context.Background(), tk, rejectReasonNoDeliverable)
	cur, err := s.Store.GetTicketGlobal(tk.ID)
	if err != nil || cur == nil {
		t.Fatalf("回读工单失败: %v", err)
	}
	if cur.Status != store.TicketRejected {
		t.Fatalf("状态应转 rejected，实得 %q", cur.Status)
	}
	if !strings.Contains(cur.RejectReason, "未产出任何可用交付物") {
		t.Fatalf("拒绝原因应含唯一对外措辞「未产出任何可用交付物」（F-04 同源），实得 %q", cur.RejectReason)
	}
	if cur.RejectSource != store.RejectSourceSystem {
		t.Fatalf("来源应标 system，实得 %q", cur.RejectSource)
	}
	ns, err := s.Store.ListNotifications(7, 10, 0)
	if err != nil {
		t.Fatalf("读站内信失败: %v", err)
	}
	if len(ns) == 0 {
		t.Fatal("失败收尾必须投递站内信（「判了失败却没人收到通知」是历史缺陷形态）")
	}
}

// deliverableGatePositions 量出 runTicket 里守卫与计费写点的相对位置。
type deliverableGatePositions struct {
	methodFound bool
	guardPos    token.Pos
	billPos     token.Pos
	completePos token.Pos
}

// scanDeliverableGate 解析 ticket.go，在 (*TicketService).runTicket 体内定位三处。
func scanDeliverableGate(t *testing.T, name string, src []byte) deliverableGatePositions {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败: %v", name, err)
	}
	var g deliverableGatePositions
	var body *ast.BlockStmt
	ast.Inspect(f, func(n ast.Node) bool {
		fd, ok := n.(*ast.FuncDecl)
		if !ok || fd.Recv == nil || fd.Name.Name != "runTicket" || len(fd.Recv.List) == 0 {
			return true
		}
		if !strings.Contains(recvTypeName(fd.Recv.List[0].Type), "TicketService") {
			return true
		}
		body = fd.Body
		g.methodFound = true
		return false
	})
	if body == nil {
		return g
	}
	ast.Inspect(body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			switch callName(call) {
			case "s.ensureTicketDeliverable":
				if !g.guardPos.IsValid() || call.Pos() < g.guardPos {
					g.guardPos = call.Pos()
				}
			case "s.chargeTokens":
				if !g.billPos.IsValid() || call.Pos() < g.billPos {
					g.billPos = call.Pos()
				}
			}
		}
		// `t.Status = store.TicketCompleted` 这句赋值是完成态写点
		if as, ok := n.(*ast.AssignStmt); ok && len(as.Lhs) == 1 && len(as.Rhs) == 1 {
			if sel, ok := as.Lhs[0].(*ast.SelectorExpr); ok && sel.Sel.Name == "Status" {
				if inner, ok := as.Rhs[0].(*ast.SelectorExpr); ok && inner.Sel.Name == "TicketCompleted" {
					if !g.completePos.IsValid() || as.Pos() < g.completePos {
						g.completePos = as.Pos()
					}
				}
			}
		}
		return true
	})
	return g
}

// TestDeliverableGuardPrecedesBilling L4：守卫必须排在计费与完成态写点之前。
func TestDeliverableGuardPrecedesBilling(t *testing.T) {
	src, err := os.ReadFile("ticket.go")
	if err != nil {
		t.Fatalf("读 ticket.go 失败: %v", err)
	}
	g := scanDeliverableGate(t, "ticket.go", src)
	if !g.methodFound {
		t.Fatal("没能在 ticket.go 里定位 (*TicketService).runTicket：本闸门失明")
	}
	if !g.guardPos.IsValid() {
		t.Fatal("runTicket 里找不到 ensureTicketDeliverable 调用：完成态守卫被摘，F-03 复发")
	}
	if !g.billPos.IsValid() {
		t.Fatal("runTicket 里找不到 chargeTokens 调用：计费写点搬走了，顺序判据无对象")
	}
	if g.billPos < g.guardPos {
		t.Fatal("ensureTicketDeliverable 必须排在 chargeTokens 之前：无产物的单不该先扣客户的钱（F-03 / M0501）")
	}
	if g.completePos.IsValid() && g.completePos < g.guardPos {
		t.Fatal("ensureTicketDeliverable 必须排在 Status=completed 之前：守卫排在后面等于白写（状态已落库）")
	}
}

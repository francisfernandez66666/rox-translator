// ============ ticket_orphan.go · 排队孤儿工单唯一查询出口 ============
// 职责：找出「ticket.status='queued' 但账本里没有任何可执行 ticket_run job」的工单 ID。
// 这类工单是发版掐断/状态回退漏建 job 的产物——工单在排队，却没有 worker 会来领，
// 界面上永久停在「排队中」。补偿方（service）据此补建 job，让队列与工单状态重新自洽。
//
// ★ 判据边界（与 queue.DirectQueue.Reserve 严格对齐，禁止在调用方另造第二套）：
//   - 活跃 job = status='queued' OR status='running'（running 含租约未过期者）。
//     只要存在任一活跃 job 就不算孤儿——即使它还没被认领（queued），也即将被 worker 领走，
//     此时再建 job 就会双跑双扣费。
//   - done/failed/dead 是终态 job，不再可执行，对应 queued 工单即为孤儿，需补建。
//   - 只认 type='ticket_run'：邮件等其他 job 与工单执行无关，不得混进判据。
//
// 方言：payload 取 ticket_id 用 db.JSONTicketIDExpr(d, ...)（SQLite/PG 两侧同口径）。
// =============================================
package store

import (
	"translator/internal/db"
)

// FindQueuedTicketsWithoutJob 返回所有「排队中但无活跃 job」的工单 ID（升序，稳定顺序）。
// 只读，不改任何状态；补建动作由 service 层负责（store 不持有 queue，避免反向依赖）。
func (s *Store) FindQueuedTicketsWithoutJob() ([]int64, error) {
	d := db.CurrentDialect()
	q := `SELECT t.id FROM tickets t
	      WHERE t.status='queued'
	        AND NOT EXISTS (
	            SELECT 1 FROM jobs j
	            WHERE j.type='ticket_run' AND j.status IN ('queued','running')
	              AND ` + db.JSONTicketIDExpr(d, "j.payload") + ` = t.id
	        )
	      ORDER BY t.id`
	rows, err := db.Query(s.db, d, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

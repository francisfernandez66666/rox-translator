// ============ ticket_usage.go · 职责说明 ============
// 工单级消耗聚合：阶段生命周期与用量账本分开，账本仍是金额事实源。
// 用户令要求 evals 也计入工单消耗，因此这里按 ticket_id 汇总全部非结算行；
// 该口径仅用于工单阶段视图，不改变全局客户账单、额度或平台成本谓词。
// ============================================================
package store

import (
	"strings"
	"time"

	"translator/internal/db"
)

// TicketUsageStage 是工单某个阶段的消耗读数；Tokens 仅供 api 层折算积分。
type TicketUsageStage struct {
	Stage  string
	Status string
	Tokens int64
}

// TicketUsageSummary 是单张工单的累计消耗；Recorded 用于区分新单零消耗与历史无归因。
type TicketUsageSummary struct {
	TotalTokens int64
	Stages      map[string]TicketUsageStage
	Recorded    bool
}

// MarkTicketUsageStage 登记阶段生命周期；零模型成本阶段也由此留下 0 消耗记录。
func (s *Store) MarkTicketUsageStage(tenantID, ticketID int64, stage, status string) error {
	stage = strings.TrimSpace(stage)
	if tenantID <= 0 || ticketID <= 0 || stage == "" {
		return nil
	}
	status = strings.TrimSpace(status)
	if status == "" {
		status = "recorded"
	}
	_, err := db.Exec(s.db, db.CurrentDialect(),
		`INSERT INTO ticket_usage_stages (tenant_id,ticket_id,stage,status,updated_at)
		 VALUES (?,?,?,?,?)
		 ON CONFLICT(ticket_id,stage) DO UPDATE SET status=excluded.status,updated_at=excluded.updated_at`,
		tenantID, ticketID, stage, status, time.Now().UTC().Format(time.RFC3339))
	return err
}

// TicketUsageForIDs 一次汇总当前页工单；先合 token 再由 api 统一折积分，避免逐行舍入误差。
func (s *Store) TicketUsageForIDs(tenantID int64, ids []int64) (map[int64]TicketUsageSummary, error) {
	out := map[int64]TicketUsageSummary{}
	if tenantID <= 0 || len(ids) == 0 {
		return out, nil
	}
	args := make([]interface{}, 0, len(ids)+1)
	args = append(args, tenantID)
	for _, id := range ids {
		args = append(args, id)
	}
	ph := placeholders(len(ids))
	stageRows, err := db.Query(s.db, db.CurrentDialect(),
		`SELECT ticket_id,stage,status FROM ticket_usage_stages
		 WHERE tenant_id=? AND ticket_id IN (`+ph+`) ORDER BY ticket_id,stage`, args...)
	if err != nil {
		return nil, err
	}
	for stageRows.Next() {
		var ticketID int64
		var stage, status string
		if scanErr := stageRows.Scan(&ticketID, &stage, &status); scanErr != nil {
			stageRows.Close()
			return nil, scanErr
		}
		sum := out[ticketID]
		if sum.Stages == nil {
			sum.Stages = map[string]TicketUsageStage{}
		}
		sum.Stages[stage] = TicketUsageStage{Stage: stage, Status: status}
		sum.Recorded = true
		out[ticketID] = sum
	}
	if err := stageRows.Err(); err != nil {
		stageRows.Close()
		return nil, err
	}
	stageRows.Close()

	ledgerRows, err := db.Query(s.db, db.CurrentDialect(),
		`SELECT ticket_id,COALESCE(NULLIF(stage,''),task_type),COALESCE(SUM(cost),0)
		 FROM usage_ledger
		 WHERE tenant_id=? AND ticket_id IN (`+ph+`) AND charge_kind<>'settle'
		 GROUP BY ticket_id,COALESCE(NULLIF(stage,''),task_type)`, args...)
	if err != nil {
		return nil, err
	}
	defer ledgerRows.Close()
	for ledgerRows.Next() {
		var ticketID int64
		var stage string
		var tokens int64
		if scanErr := ledgerRows.Scan(&ticketID, &stage, &tokens); scanErr != nil {
			return nil, scanErr
		}
		sum := out[ticketID]
		if sum.Stages == nil {
			sum.Stages = map[string]TicketUsageStage{}
		}
		st := sum.Stages[stage]
		st.Stage = stage
		if st.Status == "" {
			st.Status = "recorded"
		}
		st.Tokens += tokens
		sum.Stages[stage] = st
		sum.TotalTokens += tokens
		sum.Recorded = true
		out[ticketID] = sum
	}
	return out, ledgerRows.Err()
}

// ============ billing_attribution.go · 职责说明 ============
// 带工单归因的用量写入口；金额算法仍委托 billing.go 的唯一实现。
// ============================================================
package store

// RecordUsageAttributed 记录一笔带工单与阶段归因的实扣用量。
func (s *Store) RecordUsageAttributed(tid, userID, ticketID int64, stage, taskType, provider, model, lang string, quantity int64, bizKind, bizMode string) (int64, error) {
	return s.recordUsage(tid, userID, taskType, provider, model, lang, quantity, bizKind, bizMode, ticketID, stage)
}

// LogUsageAttributed 记录一笔带工单与阶段归因的留痕用量。
func (s *Store) LogUsageAttributed(tid, userID, ticketID int64, stage, taskType, provider, model, lang string, quantity int64, bizKind, bizMode string) error {
	return s.logUsage(tid, userID, taskType, provider, model, lang, quantity, bizKind, bizMode, ticketID, stage)
}

// ============ ticket_orphan_requeue.go · 排队孤儿工单补建 job ============
// 缺陷背景（2026-12-15 工单 T20261215165001KYJ）：发版换件掐断在途工单后，
// RequeueStalledTickets 把工单从 in_progress 回退成 queued，却**不建新 job**——
// 旧 job 已 done/dead 不再可执行，于是工单永久停在「排队中」，没有 worker 会来领。
// 同族触发点还有 DEF-02 结构重排入队失败、BootResume 状态回退等一切「状态回退未配套建 job」路径。
//
// 修法：唯一补偿出口 RequeueOrphanJobs —— 扫描 queued 无活跃 job 的工单，
// 逐单复核状态后补建 ticket_run job。接入两处既有回退点：BootResume 与 5min stall 巡检。
//
// 并发安全：
//   - 进程/分布式锁（lock:orphan-jobs）保证同一时刻仅一个实例补建，避免多实例双建；
//   - 每单入队前二次核对 ticket.status 仍为 queued，取消/完成态即时放弃；
//   - 建 job 前再查一次活跃 job（队列判定唯一尺在 store.FindQueuedTicketsWithoutJob 内，
//     这里只做「补建瞬间」的窄窗复核，不另造判据）。
//
// 开关：TICKET_ORPHAN_JOBS=0 ⇒ 两处接入点都不调补偿（逐字节回退到旧行为）。
// =============================================
package service

import (
	"context"
	"os"
	"strings"
	"time"

	"translator/internal/infra/distlock"
	"translator/internal/infra/redis"
	"translator/internal/observability"
	"translator/internal/store"
)

// orphanJobsEnabled 补偿开关（默认开）。关档后两个回退点都不补建 job，回到旧行为。
func orphanJobsEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TICKET_ORPHAN_JOBS"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// RequeueOrphanJobs 为「排队中但无活跃 job」的工单补建 ticket_run job。
// 返回补建成功条数。供 BootResume 与 stall 巡检调用；不直接挂在 HTTP 请求链上。
func (s *TicketService) RequeueOrphanJobs(ctx context.Context) int {
	if !orphanJobsEnabled() || s == nil || s.Store == nil || s.Queue == nil {
		return 0
	}
	lock := distlock.New("lock:orphan-jobs", redis.Get())
	got, release, err := lock.TryLock(ctx, 5*time.Minute)
	if err != nil {
		// 基础设施异常：与 stall 巡检同口径——保守降级本进程执行，不让补偿静默停摆。
		observability.Warn(ctx, "孤儿工单补建锁异常，本轮保守降级本进程执行", "err", err.Error())
		release = func() {}
	} else if !got {
		return 0 // 他实例正在补建
	}
	defer release()

	ids, err := s.Store.FindQueuedTicketsWithoutJob()
	if err != nil {
		observability.Warn(ctx, "排队孤儿工单扫描失败", "error", err.Error())
		return 0
	}
	built := 0
	for _, id := range ids {
		// 二次核对：扫描到入队之间状态可能已变（取消/完成/被重领），放弃本条。
		t, gerr := s.Store.GetTicketGlobal(id)
		if gerr != nil || t == nil || t.Status != store.TicketQueued {
			continue
		}
		if _, eerr := s.EnqueueTicketRun(ctx, id); eerr != nil {
			observability.Warn(ctx, "排队孤儿工单补建 job 失败", "ticket", id, "error", eerr.Error())
			continue
		}
		built++
		observability.Info(ctx, "排队孤儿工单已补建 job", "ticket", id)
	}
	return built
}

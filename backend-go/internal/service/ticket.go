// ============ ticket.go · 职责说明 ============
// service 包工单服务层实现。
// 连接 API 层与编排器的桥梁。
//   - EnqueueTicketRun：工单入队（API 层调用，立即返回 ticket_no）
//   - StartWorkers：goroutine 工作池，循环 Reserve → 分发执行 → Ack/Fail
//   - safeProcessJob/processJob：按任务类型分发；捕获 panic 转为任务失败，避免击穿进程
//   - runTicket：按工单类型执行——纯文本走五步编排流水线；文件走提取→翻译→原格式回写
//   - chargeTokens/dispatchCompletedWebhook：完成时按真实 token 计费并推送 webhook
//   - StartStallSweep/BootResume：卡死巡检重置 + 启动断点续跑
//   - 文件翻译硬闸结束后对漏翻段落追加 warning 轨迹与站内通知
//
// 队列接缝：仅依赖 queue.Queue 接口（当前 direct 实现；未来 kafka driver 单文件接入）。
// =============================================
// Package service 提供服务层：连接 API 与编排器的桥梁，负责工单入队、worker 工作池、
// 文本/文件翻译执行、Token 实费计费、webhook 回调、卡死巡检与启动断点续跑。
package service

import (
	"context"
	"encoding/json"
	"errors" // ★ F-42-a：errors.Is 识别余额耗尽哨兵（store.ErrInsufficientBalance）
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"translator/internal/billing"
	"translator/internal/db"
	"translator/internal/engine"
	"translator/internal/fileproc"
	"translator/internal/infra/distlock"
	"translator/internal/infra/redis"
	"translator/internal/kb"
	"translator/internal/llm"
	"translator/internal/mail"
	"translator/internal/observability"
	"translator/internal/orchestrator"
	"translator/internal/queue"
	"translator/internal/store"
	"translator/internal/tenant"
)

// TicketService 工单服务。
type TicketService struct {
	Store      *store.Store
	Engine     *engine.Engine
	Ten        *tenant.Store
	DB         *kb.KBDatabase
	Queue      queue.Queue
	Bill       *billing.Service // 计费服务（用量流水；可 nil）
	Mailer     mail.Sender      // 默认邮件发送器（注册验证码/重置码等）；可 nil
	InfoMailer mail.Sender      // 专用邮箱发送器（产品手册等）；可 nil
	Notifier   queue.Notifier   // 多实例唤醒信号器（Redis 启用时注入；nil=轮询）

	stopCh  chan struct{}
	mu      sync.Mutex
	started bool
}

// NewTicketService 创建工单服务。参数 q=队列实现（direct）；bill=计费服务（可 nil）。
func NewTicketService(st *store.Store, eng *engine.Engine, ts *tenant.Store, db *kb.KBDatabase, q queue.Queue, bill *billing.Service) *TicketService {
	return &TicketService{Store: st, Engine: eng, Ten: ts, DB: db, Queue: q, Bill: bill, stopCh: make(chan struct{})}
}

// EnqueueTicketRun 将工单翻译任务入队（立即返回，不阻塞 HTTP）。
// 入队成功后敲一次 Notifier：唤醒正阻塞在 Wait 上的 worker，省掉最长 1s 的轮询空等；
// Notifier 为 nil（未启用 Redis 的标准单实例形态）时不敲信号也会被轮询捞起，功能不降级。
func (s *TicketService) EnqueueTicketRun(ctx context.Context, ticketID int64) (int64, error) {
	id, err := s.Queue.Enqueue(ctx, "ticket_run", queue.NewTicketPayload(ticketID), queue.DefaultMaxAttempts)
	if err == nil && s.Notifier != nil {
		_ = s.Notifier.Signal(ctx)
	}
	return id, err
}

// StartWorkers 启动 n 个 worker goroutine（幂等；重复调用忽略）。
// started 标志由 mu 保护：多实例/多处重复调用只会起一份协程，避免同进程内自己抢自己的租约。
// workerID 带进程启动纳秒戳，保证多实例部署下互相不重名（租约按 leased_by 判定归属）。
func (s *TicketService) StartWorkers(n int) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.mu.Unlock()
	if n <= 0 {
		n = 2
	}
	workerID := fmt.Sprintf("worker-%d", time.Now().UnixNano())
	for i := 0; i < n; i++ {
		go s.workerLoop(fmt.Sprintf("%s-%d", workerID, i))
	}
}

// Stop 停止工作池（优雅停机时调用；在途任务由租约超时机制回收）。
// select+default 的写法让重复调用安全：已关闭再 close 会 panic。
func (s *TicketService) Stop() {
	select {
	case <-s.stopCh:
	default:
		close(s.stopCh)
	}
}

// 单任务执行上限（★ 2026-10-26 用户令）：
//   - 文本：25 分钟（旧口径，保持）；
//   - 图片：120 分钟；音频：180 分钟——OCR/ASR/TTS/原位回填是本地子进程或大模型。
//
// ★ 2026-11-22 质量达标后整体加长（用户令）：原文本 25 分钟被 199 行文件实测 25.7 分钟
//
//	撞穿，末段复核调用全吃 "context deadline exceeded" ⇒ 52/271 段未译出。
//	四档统一抬升：文本 25→60、文件 60→120、图片 60→120、音频 90→180 分钟；
//	60s 租约心跳继续兜住长任务，不会被 RecoverStale 误回收。
const (
	ticketJobTimeout     = 60 * time.Minute
	fileJobTimeout       = 120 * time.Minute
	mediaImageJobTimeout = 120 * time.Minute
	mediaAudioJobTimeout = 180 * time.Minute
)

// mediaTimeoutForFiles 返回图片/音频文件的专属执行上限；无媒体文件返回 0。
// 判据只看扩展名，缺 FileName 时回落 FilePath；拿不到即按文本档，不猜。
func mediaTimeoutForFiles(files []*store.TicketFile) time.Duration {
	hasImage := false
	for _, f := range files {
		if f == nil {
			continue
		}
		ext := strings.ToLower(filepath.Ext(f.FileName))
		if ext == "" {
			ext = strings.ToLower(filepath.Ext(f.FilePath))
		}
		if fileproc.IsAudioFormat(ext) {
			return mediaAudioJobTimeout // 音频最长，优先
		}
		if fileproc.IsImageFormat(ext) {
			hasImage = true
		}
	}
	if hasImage {
		return mediaImageJobTimeout
	}
	return 0
}

// jobExecTimeout 按任务类型/源文件扩展名给出执行上限。
// ticket_run 先看 ticket_files；旧工单无 ticket_files 行时回落 tickets.file_path。
// 查询失败一律回落文本档 25 分钟（fail-soft，不让一次库读失败把任务判成短命）。
func (s *TicketService) jobExecTimeout(job *queue.Job) time.Duration {
	if job == nil || job.Type != "ticket_run" || s.Store == nil {
		return ticketJobTimeout
	}
	id, err := queue.ParseTicketPayload(job.Payload)
	if err != nil {
		return ticketJobTimeout
	}
	if files, ferr := s.Store.TicketFiles(id); ferr == nil && len(files) > 0 {
		if d := mediaTimeoutForFiles(files); d > 0 {
			return d
		}
		return fileJobTimeout // 文件工单（含 .md/.docx/.pdf）不受 25 分钟文本预算限制
	}
	if t, terr := s.Store.GetTicketGlobal(id); terr == nil && t != nil && strings.TrimSpace(t.FilePath) != "" {
		if d := mediaTimeoutForFiles([]*store.TicketFile{{FileName: t.FilePath}}); d > 0 {
			return d
		}
		return fileJobTimeout
	}
	return ticketJobTimeout
}

// workerLoop 单个 worker 的主循环：领取→执行→Ack/Fail；空闲时 1s 轮询。
func (s *TicketService) workerLoop(workerID string) {
	for {
		select {
		case <-s.stopCh:
			return
		default:
		}
		// 领取动作本身给 5 分钟上限（含 Notifier 等待）：这是个短操作，超时只代表「本轮没活」，
		// 与任务执行时长无关，所以绝不能把这条 ctx 传给执行逻辑。
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		// 多实例唤醒：有信号器时阻塞等待（最长 1s），否则直接领取（等价于原轮询节奏）
		if s.Notifier != nil {
			s.Notifier.Wait(ctx, time.Second)
		}
		job, err := s.Queue.Reserve(ctx, workerID, queue.DefaultLeaseSec)
		cancel()
		if err != nil || job == nil {
			if err != nil {
				log.Printf("[worker] 领取任务出错 worker=%s err=%v", workerID, err)
			}
			select { // ★ D9：关停信号立即退出（ctx 已被 cancel 不可复用，以 stopCh 为准）
			case <-time.After(1 * time.Second):
			case <-s.stopCh:
				return
			}
			continue
		}
		// 执行 ctx 与领取 ctx 完全分离：默认 25 分钟只管**文本任务**；
		// 文件任务（.md/.docx/.pdf，含 199 行表格这种 25 分钟量级）放宽到 60 分钟，
		// 媒体任务图片 60 / 音频 90 分钟。租约心跳每 60s 续期，长任务不会被误回收。
		execTimeout := s.jobExecTimeout(job)
		if execTimeout != ticketJobTimeout {
			// 这一行同时是对外排障读数与发版验收证据（换件后这里必须能被打出来）。
			observability.Info(context.Background(), "工单执行上限已放宽（文件/媒体不受文本预算限制）",
				"ticket", job.ID, "timeout", execTimeout.String())
		}
		jctx, jcancel := context.WithTimeout(context.Background(), execTimeout)
		// ★ 2026-09-04 加固：租约续期心跳——长任务处理期间定期刷新 jobs.leased_at，
		//   防止处理时长逼近/超过租约窗口（默认 30m）时被 RecoverStale 或其他实例
		//   误回收（running→queued 双跑）。任务结束/取消时停止。
		hbStop := make(chan struct{})
		go func() {
			t := time.NewTicker(60 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-t.C:
					if herr := s.Queue.Heartbeat(context.Background(), job.ID, workerID); herr != nil {
						log.Printf("[worker] 租约续期失败 job=%d: %v", job.ID, herr)
					}
				case <-hbStop:
					return
				}
			}
		}()
		perr := s.safeProcessJob(jctx, job)
		close(hbStop)
		jcancel()
		if perr != nil {
			_ = s.Queue.MarkFailed(context.Background(), job.ID, perr.Error())
			// ★ F-04（2026-09-25 UAT 修复批）死信告警：此前「重试耗尽置 dead」只写
			// jobs.error 字段，零告警零指标——SMTP 故障期验证码/欢迎邮件成片死在队列里
			// 无人知晓（入队即回 success:true 的三层「假话」最后一环）。
			// 判据：Reserve 已把 attempts 自增为「本次是第 N 次尝试」，与 MarkFailed 的
			// dead 条件（attempts>=max_attempts）同式。告警走普通 CreateAlert（同 kind open
			// 去重）：故障期只刷一条「有邮件死信」，细节留在 jobs 表，避免 SMTP 全挂时刷屏。
			if job.Type == "mail_send" && job.Attempts >= job.MaxAttempts {
				var p queue.MailPayload
				_ = json.Unmarshal(job.Payload, &p)
				_ = s.Store.CreateAlert(0, "critical", "mail_dead",
					fmt.Sprintf("邮件任务 %d 重试 %d 次耗尽转死信 to=%s subject=%q err=%s",
						job.ID, job.Attempts, p.To, p.Subject, perr.Error()))
			}
		} else {
			_ = s.Queue.MarkDone(context.Background(), job.ID)
		}
	}
}

// safeProcessJob panic 防护（整改 D4）：worker goroutine 不在 net/http 的连接级
// recover 保护内——引擎/KB/文件深处一次 panic 即击穿整个进程，任务滞留至租约超期。
// 此处兜底把 panic 转为任务失败，交由 MarkFailed 的重试/死信机制收场。
func (s *TicketService) safeProcessJob(ctx context.Context, job *queue.Job) (perr error) {
	defer func() {
		if r := recover(); r != nil {
			perr = fmt.Errorf("worker panic: %v", r)
			log.Printf("[worker] panic recovered job=%d type=%s: %v\n%s", job.ID, job.Type, r, debug.Stack())
		}
	}()
	return s.processJob(ctx, job)
}

// processJob 按任务类型分发执行。
func (s *TicketService) processJob(ctx context.Context, job *queue.Job) error {
	switch job.Type {
	case "ticket_run":
		ticketID, err := queue.ParseTicketPayload(job.Payload)
		if err != nil {
			return nil // 载荷损坏：标记完成避免毒丸死循环
		}
		return s.runTicket(ctx, ticketID)
	case "mail_send":
		return s.processMailJob(job)
	default:
		return nil // 未知类型直接完成（防毒丸）
	}
}

// EnqueueMail 将邮件投递异步化：入队由 worker 发送，失败自动重试直至死信。
// 参数 useInfo=true 时使用专用邮箱（产品手册等）；否则默认邮箱。
func (s *TicketService) EnqueueMail(ctx context.Context, msg *mail.Message, useInfo bool) (int64, error) {
	id, err := s.Queue.Enqueue(ctx, "mail_send", queue.NewMailPayload(msg, useInfo), 5)
	if err == nil && s.Notifier != nil {
		_ = s.Notifier.Signal(ctx)
	}
	return id, err
}

// processMailJob 消费邮件任务：还原 mail.Message 并经对应 sender 发送。
func (s *TicketService) processMailJob(job *queue.Job) error {
	var p queue.MailPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return nil // 载荷损坏：标记完成避免毒丸
	}
	m := p.ToMailMessage()
	var sender mail.Sender
	if p.UseInfo && s.InfoMailer != nil {
		sender = s.InfoMailer
	} else if s.Mailer != nil {
		sender = s.Mailer
	} else {
		log.Printf("[mail-worker] 无可用 sender（use_info=%v），丢弃任务 %d", p.UseInfo, job.ID)
		return nil
	}
	if err := sender.Send(m); err != nil {
		log.Printf("[mail-worker] 发送失败 to=%s 任务 %d: %v", m.To, job.ID, err)
		return err // 触发重试/死信
	}
	log.Printf("[mail-worker] 已发送 to=%s 任务 %d", m.To, job.ID)
	return nil
}

// 工单失败错误码前缀：余额不足（OpenAPI 状态接口据此返回独立出参 error_code）
const errInsufficientCode = "insufficient_balance"

// errTicketRequeued DEF-02：结构失败已自动重排，当前副本不得走失败收尾/计费完成。
var errTicketRequeued = errors.New("ticket requeued for structure repair")

// errNoDeliverable F-03：完成态守卫的哨兵。运行期它只用于把收尾分支导向
// finishRejected；真正的对外文案在 rejectReasonNoDeliverable（要随 catalog_en 同步英译）。
var errNoDeliverable = errors.New("no deliverable")

// rejectReasonNoDeliverable F-03 的客户可见原因：只讲事实、不承诺补救。
// ★ F-04（2026-12-13）：原因核心句必须引用 engine.NoDeliverableReason——它是
// 「这一单没有可用交付物」的唯一对外措辞，api 下载口 409 也引用同一个常量。
// 这里只追加「模型未返回可用结果」这一句**本单特有的事由**，不许改写核心句。
var rejectReasonNoDeliverable = engine.NoDeliverableReason + "（模型未返回可用结果），请重新发起翻译"

// runTicket 执行单个工单的翻译流程并投递通知。
func (s *TicketService) runTicket(ctx context.Context, ticketID int64) error {
	t, err := s.Store.GetTicketGlobal(ticketID)
	if err != nil {
		return fmt.Errorf("工单不存在: %w", err)
	}
	// 已完成/已取消的工单不重跑
	if t.Status == store.TicketCompleted {
		return nil
	}
	// ★ 注入租户到 ctx：异步工单 ctx 源自 context.Background()，而实时计费钩子
	// （eng.LLM.OnUsage）靠 tenant.FromContext 取租户扣费，必须显式注入，
	// 否则 tid=0 不计费（白嫖）。t.TenantID 同时覆盖 OpenAPI 任务归属租户。
	ctx = tenant.WithTenant(ctx, t.TenantID)
	ctx = llm.WithTicketID(ctx, t.ID)
	// ★ 性能优化 B1：注入发起用户到 ctx，修正实时计量 user_id 恒为 0 的缺陷
	//   （个人/组织用量看板此前失真）。OpenAPI 任务回退其归属用户 APIUserID。
	if t.CreatedBy > 0 {
		ctx = tenant.WithUser(ctx, t.CreatedBy)
	} else if t.APIUserID > 0 {
		ctx = tenant.WithUser(ctx, t.APIUserID)
	}
	// ★ 注入创建人组织（2026-08-26 KB继承链）：异步工单按「发起用户当前所在部门」
	//   的祖先链决定部门包可见范围；OpenAPI 任务（CreatedBy=0）回退其归属用户 APIUserID。
	creatorUID := t.CreatedBy
	if creatorUID <= 0 && t.APIUserID > 0 {
		creatorUID = t.APIUserID
	}
	if creatorUID > 0 {
		if cu, uerr := s.Store.GetUser(creatorUID, t.TenantID); uerr == nil && cu != nil {
			if cu.OrgID > 0 {
				ctx = engine.WithUserOrg(ctx, cu.OrgID)
			}
			if cu.JobRole != "" { // ★ 角色功能（2026-09-19）：工单按创建人职业角色装配角色包
				ctx = engine.WithUserJobRole(ctx, cu.JobRole)
			}
		}
	}
	// ★ 余额预检（强制计费时）：可用额度 = 未过期台账 + 永久余额（双桶口径，评审整改 A1），
	//   与 gateUsage/CheckBalance/DeductWithGrants 保持一致；不足快速失败，单独错误码提示充值/升级套餐
	// ★ 计费豁免（2026-09-02 需求6）：超管建单的工单 tenant_id=0（平台上下文）跳过余额预检，
	//   与 gateUsage 建单豁免保持一致——避免超管平台视角工单异步执行被误判「余额不足」拒绝。
	if s.Bill != nil && s.Bill.Enabled() && t.TenantID > 0 {
		if grants, perm, berr := s.Store.TenantRemainTotal(t.TenantID); berr == nil && grants+perm <= 0 {
			t.Status = store.TicketRejected
			t.RejectReason = errInsufficientCode + ": 余额不足，请充值或升级套餐"
			// ★ F-42-b：建单/入队预检属系统写入，来源标 'system'（不得进人工重翻分支）
			t.RejectSource = store.RejectSourceSystem
			_ = s.Store.UpdateTicket(t)
			return fmt.Errorf("%s: 余额不足，请充值或升级套餐", errInsufficientCode)
		}
	}
	// ★ 认领防覆盖（UAT 修复②）：仅当仍为 queued 才翻 in_progress——
	//   用户在认领窗口内已取消时尊重取消态，静默退出（job 由 MarkDone 收尾），
	//   消除「cancel 先写 cancelled、认领后写 in_progress 覆盖之」的时序竞态。
	if cur, ge := s.Store.GetTicketGlobal(t.ID); ge == nil && cur != nil && cur.Status == store.TicketCancelled {
		return nil
	}
	// ★ P1-5 修复（2026-09-14）：并发认领互斥——CAS 把 draft/queued/rejected 原子推进到
	//   in_progress，抢不到（已被其他 worker 认领或进入终态）即静默退出。
	//   旧实现仅挡 completed，in_progress 工单可被第二个 job 再次执行（双跑双扣费）。
	claimed, cerr := s.Store.ClaimTicketForRun(t.ID)
	if cerr != nil {
		return fmt.Errorf("工单认领失败: %w", cerr)
	}
	if claimed == 0 {
		log.Printf("[ticket-run] 工单 %d 已被其他 worker 认领或处于不可执行态，本 job 跳过", t.ID)
		return nil
	}
	// 库里的状态已被 ClaimTicketForRun 原子推进，这里只同步内存对象，
	// 免得后续按 t 落库（失败收尾等）时把 in_progress 又覆盖回 queued。
	t.Status = store.TicketInProgress

	// ★ 心跳保活（评审整改 R3）：长翻译阶段内业务状态不变化，60s 触碰一次 updated_at，
	//   防止卡死巡检把仍在运行的工单误判重排（重复执行/双扣费的根源）。
	// ★ 取消传播（2026-08-26 UAT 缺陷修复②）：此前用户取消仅改库内状态，
	//   执行中的 goroutine 无感知——继续消耗 LLM token 直到自然结束；
	//   且与「认领方回写 in_progress」存在覆盖竞态。现以 3s 轮询监视取消态，
	//   命中即取消执行 ctx，LLM 调用链随 ctx 立即中断。
	hbStop := make(chan struct{})
	defer close(hbStop)
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()
	// 两个 ticker 故意不合并：心跳只要比 20min 卡死阈值密若干倍即可（60s），
	// 取消监视则越早掐断越少烧 LLM 钱（3s），共用一个周期必然迁就其中一方。
	go func() {
		tk := time.NewTicker(60 * time.Second)
		wt := time.NewTicker(3 * time.Second)
		defer tk.Stop()
		defer wt.Stop()
		for {
			select {
			case <-tk.C:
				_ = s.Store.TouchTicket(t.ID)
			case <-wt.C:
				if cur, gerr := s.Store.GetTicketGlobal(t.ID); gerr == nil && cur != nil &&
					(cur.Status == "cancelled") {
					runCancel()
					return
				}
			case <-hbStop:
				return
			}
		}
	}()
	ctx = runCtx

	// ★ 注入用量收集器：本工单全链路（初翻/校对/Judge/文化闸门/embedding）
	// 的真实 token 用量自动归集，完成后按实费计费。
	ctx = s.Engine.WithUsageRecorder(ctx)
	// ★ 缩翻（任务7）：工单最长字符限制注入 ctx（0=未启用；>0=译文总长不得超过该值）
	if t.MaxLength > 0 {
		ctx = engine.WithMaxLength(ctx, int(t.MaxLength))
	}

	var runErr error
	if t.FilePath != "" {
		runErr = s.runFileTicket(ctx, t)
	} else {
		runErr = s.runTextTicket(ctx, t)
	}

	// ★ DEF-02：结构重发是正常调度动作，不是失败；当前 job 直接完成，新 job 会认领 queued 工单。
	if errors.Is(runErr, errTicketRequeued) {
		billing.Flush()
		return nil
	}
	if runErr != nil {
		// ★ 取消语义（UAT 修复②配套）：ctx 被取消监视器触发时，状态已是 cancelled——
		//   保持之，不再覆盖为 rejected、不投失败通知。
		if ctx.Err() != nil {
			if cur, ge := s.Store.GetTicketGlobal(t.ID); ge == nil && cur != nil && cur.Status == "cancelled" {
				billing.Flush()
				return nil
			}
		}
		billing.Flush()
		// ★ F-42-a（2026-09-25 UAT 修复批）：翻译途中余额烧穿的中止原因要从 cause 链
		//   里认出来。此前只写 runErr.Error()（旧值 'context canceled'，见 orchestrator/flow.go
		//   :121 的 context.Cause 修复），既无错误码可取，又会被重翻分支当成人工驳回意见。
		//   命中 ErrInsufficientBalance 时改写为与 :293 预检逐字一致的文案，88/90 两型合流：
		//   预检拦下的与烧穿中止的在库内是同一条可读理由，OpenAPI 侧按前缀取 insufficient_balance 码。
		// ★ F-03：失败收尾抽成 finishRejected，完成态守卫（无产物）与本支共用同一段落库逻辑。
		reason := runErr.Error()
		if errors.Is(runErr, store.ErrInsufficientBalance) {
			reason = errInsufficientCode + ": 余额不足，请充值或升级套餐"
		}
		s.finishRejected(ctx, t, reason)
		return runErr
	}
	// ★ 收尾守卫（评审整改 R3）：复查当前状态——
	//   ① cancelled：用户已取消，放弃计费/完成态/通知（产物留档不下载）；
	//   ② queued：被卡死巡检重排（说明另一副本已接管本工单），本副本退出，
	//      杜绝双份 chargeTokens 扣费与重复通知。
	//   注意不可扩大化：pending_approval/approved/completed 是流水线自身步骤写入的合法中间态。
	if cur, ge := s.Store.GetTicketGlobal(t.ID); ge == nil && cur != nil &&
		(cur.Status == "cancelled" || cur.Status == store.TicketQueued) {
		if cur.Status == store.TicketQueued {
			s.Store.LogAudit(t.TenantID, 0, "ticket_dup_exit", "tickets",
				fmt.Sprintf("工单 %s 检测到已被巡检重排，本副本放弃收尾（防双扣费）", t.TicketNo))
		}
		return nil
	}
	// ★ F-03（2026-12-13 上线前字节级 UAT 批）：完成态守卫——「跑完了」不等于「有东西可交」。
	//   现网工单 153 就是 completed + 空译文 + artifacts=[]（下载回 409），根因是收尾只看 runErr==nil。
	//   守卫排在计费之前：无产物的单不该扣客户的钱（模型没产出，本单实际没译成）。
	//   读库失败一律 fail-open（读库抖不许把好单判死，同 AGENTS §一·10），只有三读齐全且
	//   判据说「无产物」才落 rejected。
	if derr := s.ensureTicketDeliverable(ctx, t); derr != nil {
		billing.Flush()
		observability.Warn(ctx, "工单完成态守卫：无产物，改判 rejected", "ticket_no", t.TicketNo, "file", t.FilePath != "")
		s.finishRejected(ctx, t, rejectReasonNoDeliverable)
		return derr
	}
	// ★ Token 实费计费：聚合本工单全链路真实 token × 均摊系数（强制计费时扣余额；
	// 扣减失败仅告警不回滚——翻译成果已产出，欠费由告警跟进）
	billing.Flush()
	billed := s.chargeTokens(ctx, t)
	t.TokensBilled = billed
	t.Status = store.TicketCompleted
	// 产物保留期打点：ticket_retention_days（默认 14 天；0=永久）。到期由后台每日扫描清理文件，
	// 核心译文不受影响——文本工单存 final_result、文件工单回写 tm_segments 长期沉淀。
	retentionDays := 14
	if v, _ := s.Store.GetConfig("ticket_retention_days"); v != "" {
		if n, perr := strconv.Atoi(v); perr == nil && n >= 0 {
			retentionDays = n
		}
	}
	expireHint := "结果文件长期保留"
	expiresAt := ""
	if retentionDays > 0 {
		exp := time.Now().AddDate(0, 0, retentionDays)
		expiresAt = exp.Format(time.RFC3339)
		expireHint = fmt.Sprintf("结果文件保留 %d 天（至 %s），请尽快下载", retentionDays, exp.Format("2006-01-02"))
	}
	// ★ #40②（2026-09-21）：完成态 + 到期打点 + 站内信收进一个事务（旧实现三条独立写且 `_ =`
	//   吞错，会留下「已完成却无 result_expires_at」——留存扫描永远漏掉这类工单，产物无限堆积）。
	//   守卫把上面「先查后改」的 R3 判断下沉为条件 UPDATE，堵住 TOCTOU 窗口。
	applied, ferr := s.Store.FinishTicket(&store.TicketFinishInput{
		Ticket:    t,
		ExpiresAt: expiresAt,
		Notify: &store.Notification{
			UserID:  t.CreatedBy,
			Title:   fmt.Sprintf("翻译工单完成：%s", t.Title),
			Body:    fmt.Sprintf("工单号 %s 翻译完成。%s；译文已沉淀至翻译记忆长期有效。", t.TicketNo, expireHint),
			RefType: "ticket",
			RefID:   t.ID,
		},
		ExcludeStatuses: []string{"cancelled", store.TicketQueued},
	})
	if ferr != nil {
		observability.Error(ctx, "工单完成收尾写库出错（状态/到期/通知未落库，需人工核对）", "ticket_no", t.TicketNo, "err", ferr.Error())
		return ferr
	}
	if !applied {
		observability.Warn(ctx, "工单完成收尾守卫命中（已取消或被巡检重排），放弃收尾与 webhook", "ticket_no", t.TicketNo)
		return nil
	}
	// ★ Webhook 完成回调（OpenAPI 轮询之外的推送通道）：带 task_id 与 token 消耗
	s.dispatchCompletedWebhook(ctx, t)
	return nil
}

// failureNotifyTitle 工单失败通知标题（★ 2026-10-10 批次 ⑬）：
// 标题去空白后非空用原标题；空白（含「未命名工单」i18n 兜底词当真标题入库的形态、
// 以及纯空白串）改用工单号兜底，产出「翻译工单失败：T20261010132330UEM」形态。
// 只影响新生成的失败通知，不清洗存量库行。
// finishRejected 失败收尾（F-03 抽出）：状态 + 可读原因 + 来源 + 站内信同事务落库。
// 三个调用支（运行期错误、欠费归一、无产物守卫）共用本段，避免各写一份「有人判失败但没人收到通知」。
// 注意：ExcludeStatuses 只排 cancelled——排队中被巡检重排的单应停在 queued，
// 由另一副本继续跑（这里不额外排 queued，保持既有失败分支的语义一字不动）。
func (s *TicketService) finishRejected(ctx context.Context, t *store.Ticket, reason string) {
	t.Status = store.TicketRejected
	t.RejectReason = reason
	// ★ F-42-b：本处是系统失败收尾，来源标 'system'
	t.RejectSource = store.RejectSourceSystem
	// ★ #40②（2026-09-21）：状态 + 失败通知同事务落库（旧实现两条独立写且忽略错误，
	//   会出现「工单已判失败但无人收到通知」）；写失败必须大声记录，不再 `_ =` 吞掉。
	// ★ 2026-10-10 批次 ⑬：标题走 failureNotifyTitle 兜底——前端建单时标题留空会把
	//   「未命名工单」i18n 兜底词当真标题入库，失败通知出现「翻译工单失败：未命名工单」；
	//   现在标题空白时改用工单号（不清洗存量库行）。
	notify := &store.Notification{
		UserID: t.CreatedBy,
		Title:  failureNotifyTitle(t),
		// ★ F-42-a：正文改取 t.RejectReason（欠费型/无产物型都已是用户可读文案）
		Body:    fmt.Sprintf("工单号 %s 失败原因：%s", t.TicketNo, t.RejectReason),
		RefType: "ticket",
		RefID:   t.ID,
	}
	if applied, ferr := s.Store.FinishTicket(&store.TicketFinishInput{
		Ticket: t, Notify: notify, ExcludeStatuses: []string{"cancelled"},
	}); ferr != nil {
		observability.Error(ctx, "工单失败收尾写库出错（状态/通知未落库，需人工核对）", "ticket_no", t.TicketNo, "err", ferr.Error())
	} else if !applied {
		observability.Warn(ctx, "工单失败收尾守卫命中（已取消），放弃失败态与通知写入", "ticket_no", t.TicketNo)
	}
}

// ensureTicketDeliverable F-03 完成态守卫：确认这一单真能交付，否则返回 errNoDeliverable。
//
// 判据只走 store.TicketDeliverable（与 api 下载口同一实现）——两侧各写一份是这一族
// 缺陷反复出现的形态。取数用**库里的行**（GetTicketGlobal）而不是内存里的 t：
// FinalResult/ResultPath 的写点在 orchestrator 与回写链上，内存对象不保证同步。
//
// fail-open 三档：Store 为空、任一读库出错、行已不存在（并发删除）都放行——
// 读库抖动不许把一张好单判成「没译成」，同 AGENTS §一·10「新增防护不拿可用性交押金」。
func (s *TicketService) ensureTicketDeliverable(ctx context.Context, t *store.Ticket) error {
	if s.Store == nil || t == nil {
		return nil
	}
	cur, err := s.Store.GetTicketGlobal(t.ID)
	if err != nil || cur == nil {
		return nil
	}
	var files []*store.TicketFile
	var arts []*store.TicketArtifact
	if cur.FilePath != "" {
		if files, err = s.Store.TicketFiles(t.ID); err != nil {
			return nil
		}
		if arts, err = s.Store.ListTicketArtifacts(t.ID); err != nil {
			return nil
		}
	}
	if store.TicketDeliverable(cur, files, arts) {
		return nil
	}
	return errNoDeliverable
}

// failureNotifyTitle 给失败通知起一个不含内部原因的客户可读标题。
func failureNotifyTitle(t *store.Ticket) string {
	if v := strings.TrimSpace(t.Title); v != "" {
		return fmt.Sprintf("翻译工单失败：%s", v)
	}
	return fmt.Sprintf("翻译工单失败：%s", t.TicketNo)
}

// chargeTokens 工单级「实收计费 token」回填：读取 ctx 收集器里**扣费现场**记下的实收合计。
// ★ 性能优化 B1（修双重计费资损）：实时计量钩子（eng.LLM.OnUsage → ChargeUsageRealtime）
//
//	已是唯一扣费来源，每次 LLM 调用即扣减并支持余额不足中止；本函数**不再二次扣费**，
//	只回填展示值。强制计费开关仅影响实时路径是否落账，与这里无关。
//
// ★ F-49①（〇-U 批 I-4，2026-09-26 UAT）：返回值口径由「真实 token」改为「实收计费 token」。
//
//	旧写法返回 UsageTokens 的裸合计，而 tickets.tokens_billed 的字段注释、以及对外的
//	points_used/points_billed 出参都按「真实用量×均摊系数」解释（store/tickets.go:31），
//	实际扣费也是按系数后的量落台账 —— 于是客户拿报文折算，**恰差 markup 那一半**（现值 2）。
//	现在直接读扣费现场累计的实收值（与 usage_ledger.quantity 逐笔等值），不再在展示侧复算公式。
//	注意：历史行的 tokens_billed 仍是裸用量（markup 曾随策略/模式变化，无法事后回填），
//	本轮只保证新单自洽，不改写历史账。
func (s *TicketService) chargeTokens(ctx context.Context, t *store.Ticket) int64 {
	if s.Engine == nil {
		return 0
	}
	billed, _ := s.Engine.UsageBilledTokens(ctx)
	if billed <= 0 {
		return 0 // 无 LLM 调用（纯 KB 命中/缓存直返）：实收为 0，出参照实报 0
	}
	return billed
}

// dispatchCompletedWebhook 投递工单完成 webhook 事件（OpenAPI 任务完成推送）。
func (s *TicketService) dispatchCompletedWebhook(ctx context.Context, t *store.Ticket) {
	if s.Store == nil {
		return
	}
	// ★ F-49①（〇-U 批 I-4）：推送里的 points_used 直接取工单行的实收值（t.TokensBilled 折积分），
	// 不再在推送侧用 UsageTokens 复算一遍——SDK/客户拿轮询接口与 webhook 两条通道对同一单，
	// 必须**同一口径、同一数值**（旧写法读的是裸用量，比实收少一个 markup）。
	s.Store.DispatchWebhook(t.TenantID, "translation.completed", map[string]interface{}{
		"event":       "translation.completed",
		"tenant_id":   t.TenantID,
		"task_id":     t.ID,
		"ticket_no":   t.TicketNo,
		"type":        map[bool]string{true: "files", false: "text"}[t.FilePath != ""],
		"title":       t.Title,
		"points_used": s.Store.PointsFromTokens(t.TokensBilled), // 积分口径（token 裸值不外发，2026-09-19）
		"time":        time.Now().Format(time.RFC3339),
	})
}

// runTextTicket 纯文本工单：编排流水线（pro=全步骤；fast=初翻+校对，见 orchestrator 模式覆盖）。
func (s *TicketService) runTextTicket(ctx context.Context, t *store.Ticket) error {
	// ★ F-14 后端半（2026-09-25 UAT 修复批）：实时计量钩子（billing_api.meterUsage）取
	// usage_ledger.biz_mode 的来源是 ctx 注入的 mode——文件路径（runFileTicket :585）有注入，
	// 文本工单 worker 路径从不注入 ⇒ biz_mode='' ⇒ 台账「模式」列显「-」。
	// 空 mode 按库口径归一为 pro（fast|pro，空=专业校对），与计费文案侧一致。
	textMode := t.Mode
	if textMode == "" {
		textMode = "pro"
	}
	ctx = tenant.WithMode(ctx, textMode)
	// ★ 2026-11-21：文本工单同样打复核链路作用域（见 runFileTicket 同款注释）。
	ctx = engine.WithReviewScope(ctx, engine.ReviewScopeTicket)
	wf := orchestrator.NewWorkflow(s.Store, s.Engine, s.Ten, s.DB)
	if wf == nil {
		return fmt.Errorf("编排器未初始化")
	}
	err := wf.Executor.Execute(ctx, t, func(step string, ok bool, errMsg string) {})
	// ★ DEF-02（2026-10-24）：结构失败 → 整单重新入队（上限 ticket_repair_max=3）。
	//   重发时 runAIInitial 读回旧译文，正确行复用，只重译缺失/错误行（见 orchestrator/text_lines.go）。
	// ★ 2026-10-26（W3／BUG-01、BUG-06 的顺序修复）：这一问必须**问在 return err 之前**。
	//   旧形态是 `if err != nil { return err }` 挡在前面，而"漏段"恰恰是**带错误返回**的那一类
	//   （硬闸按段落数判失败 ⇒ 流水线以 err 收尾）——于是那 3 次重排预算在现网一次都走不到：
	//   坏单直接落 failed，客户拿到的是缺段成品，而日志里只有一句流水线错误。
	//   两支现在分开走：结构预算够 ⇒ 重排（吞掉本轮错误是因为它已被"重排"这个更好的出口接住）；
	//   预算用尽或不是结构失败 ⇒ **照旧把原始错误报出去**，不吞、不假装完成（AGENTS §一·8 同族）。
	if wf.StructureRetryNeeded(t) {
		ok, rerr := s.Store.RequeueTicketForRepair(t.ID)
		if rerr != nil || !ok {
			observability.Warn(ctx, "文本工单结构重排失败，按完成态收尾", "ticket", t.ID, "error", fmt.Sprint(rerr))
			return nil
		}
		if _, eerr := s.EnqueueTicketRun(ctx, t.ID); eerr != nil {
			observability.Warn(ctx, "文本工单结构重排入队失败，按完成态收尾", "ticket", t.ID, "error", eerr.Error())
			return nil
		}
		observability.Info(ctx, "文本工单结构失败，已自动重新入队", "ticket", t.ID, "max_repair", 3, "pipeline_error", fmt.Sprint(err))
		return errTicketRequeued
	}
	if err != nil {
		return err
	}
	// 计费统一在 runTicket 完成态按真实 token 聚合扣减（chargeTokens）
	return nil
}

// lowBalanceThreshold 低额告警绝对阈值：读 system_config low_balance_alert_tokens。
// ★ 缺陷核实修复（2026-09-16 D2）：旧实现硬编码 100000 与注释不符——超管改配置不生效。
// 缺失/非法/非正数回退默认 100000（与 store 种子值口径一致）。
func (s *TicketService) lowBalanceThreshold() int64 {
	if s.Store != nil {
		if v, _ := s.Store.GetConfig("low_balance_alert_tokens"); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
				return n
			}
		}
	}
	return 100000
}

// StartStallSweep 卡死工单巡检：每 5 分钟扫描 in_progress 且 updated_at 超过 20 分钟的工单，
// 重置为 queued 触发断点续传（worker 收尾前已有取消复查，重排安全）。防信号量饿死类静默卡死。
// ★ 同周期顺带执行商业化巡检：订单15min超时自动关闭（CloseStalePendingOrders）
//   - 超时单的券额度回收（ReleaseStaleCouponRedemptions，#41）+ 低额提醒（24h去重）。
//
// 阶段二：多实例部署下用分布式锁保证巡检同一时刻仅一个实例执行（避免重复告警/重复下单关闭）。
func (s *TicketService) StartStallSweep() {
	// 分布式锁（Redis 启用时跨实例互斥；未启用则进程内锁，单实例行为不变）。
	lock := distlock.New("lock:stallsweep", redis.Get())
	go func() {
		t := time.NewTicker(5 * time.Minute)
		for range t.C {
			// 非阻塞获取：拿不到说明其他实例正在巡检，本实例直接跳过本轮（尽力而为）。
			// TTL 取 6 分钟（略大于 5 分钟轮询周期）：正常路径靠 release 主动释放，
			// TTL 只兜「持锁实例崩溃」的残留，最多让集群多等一轮，不会长期锁死巡检。
			got, release, err := lock.TryLock(context.Background(), 6*time.Minute)
			// ★ P1-4（2026-09-18）：Redis 异常与「他实例持锁」语义不同——异常时原写法
			//   `err != nil || !got → continue` 会让全集群巡检静默停摆；改为保守降级
			//   本进程执行（关单/低额提醒/重排均幂等，宁可偶发重复不可停摆）。
			if err != nil {
				observability.Warn(context.Background(), "stall 巡检分布式锁异常，本轮保守降级本进程执行", "err", err.Error())
				release = func() {}
			} else if !got {
				continue
			}
			// 用一层匿名函数包住本轮巡检：defer release() 的作用域因此是「本轮」而不是
			// 整个 goroutine ——写在 for 里会等 goroutine 退出才释放（即永远持锁）。
			func() {
				defer release()
				s.Store.CloseStalePendingOrders() // ★ 订单15min超时自动关闭
				// ★ 优惠券（#41）：上一步把超时单置 cancelled 后，这里释放其占用的券核销额度，
				//   否则「下单没用券成功、单又超时」的失败尝试会把总配额吃干净（活动还没开始就显示已抢完）。
				s.Store.ReleaseStaleCouponRedemptions()
				s.Store.TenantLowBalanceAlerts(s.lowBalanceThreshold()) // ★ 低额提醒(24h去重)
				n, rerr := s.Store.RequeueStalledTickets(20 * time.Minute)
				if rerr != nil {
					return
				}
				// ★ 2026-12-15 孤儿补偿：RequeueStalledTickets 只把 ticket 翻回 queued，
				//   不建 job；若旧 job 已 done/dead，工单将永久排队无人领取。补建 job 让
				//   「已重新排队」这句告警名副其实。判据唯一出口在 store.FindQueuedTicketsWithoutJob。
				built := s.RequeueOrphanJobs(context.Background())
				if n > 0 || built > 0 {
					s.Store.CreateAlert(0, "warning", "stall",
						fmt.Sprintf("检测到 %d 个翻译卡死工单（>20min 无进展），已重新排队并为 %d 个孤儿工单补建任务续跑", n, built))
				}
			}()
		}
	}()
}

// runFileTicket 文件翻译工单执行主流程：解析目标语言→按模式(fast/pro)驱动引擎管线→
// 阶段进度回调（提取20/初翻40/校对60/回写80）→产物落盘与工单状态推进。
// 参数：ctx=取消/超时上下文（暂停与硬闸重试依赖）；t=工单对象；返回错误（含回显重试语义）。
func (s *TicketService) runFileTicket(ctx context.Context, t *store.Ticket) error {
	// ★ 性能优化（不换库 Phase A3）：文件翻译（尤其 PDF 转换）期间 Go 侧会累积大量
	//   段落/译文缓冲与 KB 向量检索结果；转换子进程退出后其峰值已释放，但 Go 的
	//   GC 默认保留 RSS 不立即归还 OS。本 defer 在工单收尾时主动归还，给 1G 机器上的
	//   后续转换子进程（pdf2docx/LibreOffice）留出内存空间，规避累积式 OOM。
	defer debug.FreeOSMemory()
	langs := parseLangs(t.TargetLangs)
	mode := t.Mode // fast | pro（空=pro）
	// ★ 工单双模式（2026-09-13）：交付方式 restore 还原文件（默认）/ text 纯文案（anydoc 提取，交付 .md）
	delivery := t.Delivery
	if delivery == "" {
		delivery = "restore"
	}
	// ★ 运营策略引擎（2026-09-05）：注入模式到 ctx，异步工单实时计量按 fast/pro 区分免费/扣费
	ctx = tenant.WithLang(tenant.WithMode(ctx, mode), firstLangOf(langs)) // ★ C4：模式+主目标语种注入
	// ★ 2026-11-21：翻译工单打上复核链路作用域（供 ops_policy.quality.ticket_review_enabled 分档）。
	//   只此一处打标：引擎里所有复核腿都按 ctx 作用域取档，逐个调用点注标记必然漏一处。
	ctx = engine.WithReviewScope(ctx, engine.ReviewScopeTicket)
	markUsage := func(stage, status string) {
		if err := s.Store.MarkTicketUsageStage(t.TenantID, t.ID, stage, status); err != nil {
			observability.Warn(ctx, "工单文件阶段消耗登记失败", "ticket", t.ID, "stage", stage, "error", err.Error())
		}
	}
	ctx = llm.WithUsageStage(ctx, llm.UsageStageFileExtract)
	markUsage(llm.UsageStageFileExtract, "running")
	markUsage(llm.UsageStageFileInitial, "running")
	reviewOn := mode != "fast" && s.Engine.ReviewEnabled(ctx)
	if reviewOn {
		markUsage(llm.UsageStageFileReview, "running")
	} else {
		markUsage(llm.UsageStageFileReview, "skipped")
	}
	// ★ 归属登记用创建者 ID（评审整改 C1）：OpenAPI 任务回退其归属用户
	ownerUID := t.CreatedBy
	if ownerUID <= 0 && t.APIUserID > 0 {
		ownerUID = t.APIUserID
	}
	// ★ 进度阶梯回调：把引擎内部阶段映射为步骤状态（前端锚点：提取20/初翻40/校对60/回写80）。
	// 同时归集细粒度「初翻/校对」逐段进度：引擎以 "file_translate|初翻|en" / "file_translate|校对|en"
	// 上报（done/total 为该语言段数），此处按语言累加，落库为单条 file_translate 轨迹的 JSON。
	// 按语言各记一份 done/total：多语言并发时每个协程只覆盖自己那一格（不是累加器，
	// 引擎按语言各自上报 0..N 的游标），汇总时才求和，写竞争面最小。
	type segProg struct {
		mu      sync.Mutex
		init    map[string]int64
		initT   map[string]int64
		review  map[string]int64
		reviewT map[string]int64
	}
	sp := &segProg{init: map[string]int64{}, initT: map[string]int64{}, review: map[string]int64{}, reviewT: map[string]int64{}}
	// ★ 性能优化 B4：逐段进度落库节流——每 1s 或每 100 段才写一次 ticket_state，
	//   避免上千段 × 多语言把 SQLite 写事务堆成瓶颈（与计量批量落库协同缓解 SQLITE_BUSY）。
	var progLastWrite time.Time
	progWriteCount := 0
	finalizeFileTranslate := func() {
		sp.mu.Lock()
		// 四个 map 求和成一条全局进度（锁内算完即解锁，落库在锁外）
		var id, it, rd, rt int64
		for _, v := range sp.init {
			id += v
		}
		for _, v := range sp.initT {
			it += v
		}
		for _, v := range sp.review {
			rd += v
		}
		for _, v := range sp.reviewT {
			rt += v
		}
		// 手工拼 JSON：字段全是整数、无用户文本，不存在需要转义的内容（含文本的 payload 不可照此写）
		payload := fmt.Sprintf(`{"init_done":%d,"init_total":%d,"review_done":%d,"review_total":%d}`, id, it, rd, rt)
		sp.mu.Unlock()
		s.Store.SetTicketState(t.ID, "file_translate", "success", payload)
	}
	progFn := func(step string, done, total int) {
		if strings.Contains(step, "|") {
			parts := strings.Split(step, "|")
			stage, lang := parts[1], parts[2]
			sp.mu.Lock()
			if stage == "初翻" {
				sp.init[lang] = int64(done)
				sp.initT[lang] = int64(total)
			} else if stage == "校对" {
				sp.review[lang] = int64(done)
				sp.reviewT[lang] = int64(total)
			}
			var id, it, rd, rt int64
			for _, v := range sp.init {
				id += v
			}
			for _, v := range sp.initT {
				it += v
			}
			for _, v := range sp.review {
				rd += v
			}
			for _, v := range sp.reviewT {
				rt += v
			}
			payload := fmt.Sprintf(`{"init_done":%d,"init_total":%d,"review_done":%d,"review_total":%d}`, id, it, rd, rt)
			sp.mu.Unlock()
			// ★ 性能优化 B4：节流落库（每 1s 或每 100 段一次；最终态由 finalizeFileTranslate 落）
			progWriteCount++
			if time.Since(progLastWrite) >= time.Second || progWriteCount%100 == 0 {
				progLastWrite = time.Now()
				s.Store.SetTicketState(t.ID, "file_translate", "running", payload)
			}
			return
		}
		switch {
		case strings.Contains(step, "第1步"):
			s.Store.SetTicketState(t.ID, "file_extract", "running", "")
			markUsage(llm.UsageStageFileExtract, "running")
		case strings.Contains(step, "第2步"):
			s.Store.SetTicketState(t.ID, "file_translate", "running", "")
			markUsage(llm.UsageStageFileInitial, "running")
		case strings.Contains(step, "第3步"):
			s.Store.SetTicketState(t.ID, "file_writeback", "running", "")
			markUsage(llm.UsageStageFileWriteback, "running")
		}
	}
	// 多文件模式：并行处理（信号量限制同时 3 个，避免打爆 LLM API）
	files, _ := s.Store.TicketFiles(t.ID)
	if len(files) > 0 {
		var mu sync.Mutex
		var okCount, failCount, unTotal, degradedFiles int64
		var firstErr string
		// ★ 2026-10-21 UAT 收口 M2：工单级交付注记（降级语言 + 质量闸门告警），收尾统一落库。
		//   过去这两份数据只进站内信与日志，工单详情面（客户屏幕上那张脸）读不到任何一件，
		//   前端早就按 detail.ticket.degraded_langs 渲染横幅，Go 侧却从没出过这个键。
		var degradedLangsAll, gateWarningsAll []string
		s.Store.SetTicketState(t.ID, "file_extract", "running",
			fmt.Sprintf("total=%d mode=%s", len(files), normalizeMode(mode)))
		sem := make(chan struct{}, 3) // 同时最多 3 个文件在翻译
		var wg sync.WaitGroup
		for _, f := range files {
			wg.Add(1)
			go func(tf *store.TicketFile) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				// ★ 2026-10-30 组5：两段式交付——把产物事件接收器注入 ctx（每个文件一份 ctx，
				//   接收器绑定该文件的 ticket_files 行，多文件并发时不会串行）。
				//   引擎每落一件产物（md 先、原格式后）就登记一行 ticket_artifacts：
				//   md 一落地，详情页 3 秒轮询就能看见，不必等整单完成。
				fctx := llm.WithUsageStage(engine.WithArtifactSink(ctx, s.fileArtifactSink(ctx, t, tf, ownerUID)), llm.UsageStageFileInitial)
				res := s.Engine.HandleFile(fctx, tf.FilePath,
					// ★B3：工单队列通道不接逐段事件（emit=nil，方案 A2 前端改动点 4：段落中间态
					//   需落库+轮询暴露，放二期）；体验口径见 API 文档「SSE 通道有实时段落、任务通道完成后可得」。
					// ★ #65：source_name 传 DB 里的原件展示名（tf.FileName），引擎据此取产物名——
					//   落盘名 tf.FilePath 带内部纳秒前缀，只能当唯一性标识，绝不能进交付物文件名。
					map[string]interface{}{"target_langs": langs, "mode": mode, "delivery": delivery, "source_name": tf.FileName}, progFn, nil)
				// ★ 2026-12-09：逐段真值必须在 Error 早退**之前**落。文档门禁驳回时引擎仍带出
				//   SourceSegments/Translations（Error 文案不变），这一段稿子是否会被丢弃不该由
				//   「结果有没有 Error」决定；无真值的失败结果由 persistTicketSegments 自己早退。
				s.persistTicketSegments(t, tf.FilePath, res)
				mu.Lock()
				defer mu.Unlock()
				if res.Error != "" || len(res.Files) == 0 {
					_ = s.Store.SetTicketFileError(tf.ID, res.Error)
					failCount++
					if firstErr == "" {
						firstErr = tf.FileName + ": " + res.Error
					}
					return
				}
				// ★ 2026-10-30 组5：**不再把多语言产物打成一个 zip 落盘**。
				//   zip 只表达"最终态"（两段式的 md 先行在包里完全看不见），且产物进包后没有身份
				//   （哪一语种、哪一档、是不是降级件全靠文件名猜）。取件改由 ticket_artifacts 表承担；
				//   旧下载端点在 API 层按需流式打包（不落盘），旧客户端零改动。
				//   result_path 仍要写（保留期清理、归属登记与历史客户端都读它），写**首个主产物**。
				storePath := s.firstArtifactPathFor(t.ID, tf.ID)
				if storePath == "" && len(res.Files) > 0 {
					storePath = res.Files[0] // 引擎没发事件（历史/异常路径）时的兜底，口径与改造前一致
				}
				// ★ G18：产物路径落库失败必须出声——0 行影响不会报错，否则工单看着成功、artifact 路径却是空的。
				if storePath != "" {
					if serr := s.Store.SetTicketFileResult(tf.ID, storePath); serr != nil {
						observability.Warn(ctx, "工单文件产物路径落库失败", "ticket", t.ID, "file", tf.FileName, "error", serr.Error())
						s.Store.CreateNotification(t.CreatedBy,
							fmt.Sprintf("产物路径登记失败：%s", tf.FileName),
							fmt.Sprintf("%s 翻译已完成，但产物路径未能登记（%s）；请打开工单核对产物，必要时联系管理员。", tf.FileName, serr.Error()),
							store.NotifyRefTicket, t.ID)
					}
					s.Store.RegisterArtifact(storePath, t.TenantID, ownerUID, t.ID) // ★ 归属登记（C1）
				}
				// ★ 双模式（2026-09-13）：纯文案旁路产物登记（还原模式兜底附加物）
				if p := s.persistTextOutputs(t, ownerUID, res.TextFiles); p != "" {
					_ = s.Store.SetTicketFileTextResult(tf.ID, p)
				}
				// ★ 双模式：版式还原失败已降级纯文案——文件级通知（工单仍成功），汇总轨迹在循环后
				if len(res.Data.DegradedLangs) > 0 {
					degradedFiles++
					s.Store.CreateNotification(t.CreatedBy,
						fmt.Sprintf("文件版式还原失败已交付纯文案：%s", tf.FileName),
						fmt.Sprintf("%s 翻译已完成，但版式还原失败（%s），已以纯文案 .md 交付；如需还原版式可重新发起还原模式工单。",
							tf.FileName, strings.Join(res.Data.DegradedLangs, "/")),
						store.NotifyRefTicket, t.ID)
				}
				// ★ M2：把每个文件的降级语言与闸门告警汇总到工单级注记（跨文件去重在落库时做）。
				degradedLangsAll = append(degradedLangsAll, res.Data.DegradedLangs...)
				gateWarningsAll = append(gateWarningsAll, res.Data.GateWarnings...)
				okCount++
				// doneN = 本轮成功数 + 库里已标 error 的文件数（重跑同一工单时进度才不会倒退）
				doneN := okCount + failedCount(s.Store, t.ID)
				// 进度落库前主动放锁、写完再抢回来：持锁做写事务会把同批其他文件的协程
				// 全部串到最慢的一次 DB 写后面。重新加锁是为了与本函数入口的 defer mu.Unlock()
				// 配对——这一区间内绝不能 return，否则 deferred Unlock 解的是未加的锁（panic）。
				mu.Unlock()
				s.Store.SetTicketState(t.ID, "file_translate", "running",
					fmt.Sprintf("progress=%d/%d", doneN, len(files)))
				mu.Lock()
				// ★ 逐段对照真值已在 HandleFile 之后、Error 早退之前落（见上），此处不再重复写。
				s.bumpTmHitsFromTranslations(t.TenantID, res.Data.Translations) // ★ 自闭环计数（不自动入库）
				// ★ 漏翻可见性：聚合各文件未译出段数，收尾统一落轨迹+通知
				unTotal += int64(untranslatedTotal(res.Data.Untranslated))
				// ★ F-01（2026-10-24）：超过阈值仍缺 ⇒ 打「质检存疑」，不判失败/不退款；
				//   缺失段清单已在 res.Data.untranslated_segments 与 gate_warnings 中显式可见。
				if s.Engine != nil && s.Engine.LeakRatioExceeded(res.Data.Untranslated, res.Data.TotalTexts) {
					if ferr := s.Store.SetTicketQualityFlagged(t.ID); ferr != nil {
						observability.Warn(ctx, "文件工单质检存疑标记落库失败", "ticket", t.ID, "error", ferr.Error())
					}
				}
			}(f)
		}
		wg.Wait()
		finalizeFileTranslate()
		markUsage(llm.UsageStageFileExtract, "success")
		markUsage(llm.UsageStageFileInitial, "success")
		if reviewOn {
			markUsage(llm.UsageStageFileReview, "success")
		}
		s.Store.SetTicketState(t.ID, "file_extract", "success", "")
		if okCount > 0 {
			markUsage(llm.UsageStageQA, "success")
			markUsage(llm.UsageStageFileWriteback, "success")
			// 校对（pro 流水线内含 QA，此处为阶梯标记）与回写完成
			s.Store.SetTicketState(t.ID, "file_qa", "success",
				fmt.Sprintf("ok=%d fail=%d", okCount, failCount))
			s.Store.SetTicketState(t.ID, "file_writeback", "success", "")
			// ★ 双模式（2026-09-13）：任一文件版式还原失败降级 → 回写步骤置 warning（阶梯语义仍完成）
			// ★ G18：打包失败与降级合并成一条 warning（避免后写覆盖前写丢掉信息）。
			wbNotes := []string{}
			if degradedFiles > 0 {
				wbNotes = append(wbNotes, fmt.Sprintf("degraded_files=%d（版式还原失败，已以纯文案 .md 交付，详见通知）", degradedFiles))
			}
			if len(wbNotes) > 0 {
				s.Store.SetTicketState(t.ID, "file_writeback", "warning", strings.Join(wbNotes, "；"))
			}
		}
		// ★ 漏翻可见性（2026-08-26）：硬闸结束后仍有缺失时，追加 warning 轨迹 + 通知创建人
		if unTotal > 0 {
			s.Store.SetTicketState(t.ID, "file_qa", "warning",
				fmt.Sprintf("untranslated=%d（模型未能译出已保留原文，建议人工检查产物）", unTotal))
			s.Store.CreateNotification(t.CreatedBy,
				fmt.Sprintf("文件翻译完成但有 %d 段未译出：%s", unTotal, t.Title),
				"部分段落模型未能译出已保留原文，请打开产物人工检查；必要时可重新发起工单。",
				store.NotifyRefTicket, t.ID)
		}
		// ★ M2：工单级交付注记落库。必须在 wg.Wait() 之后写——各文件并发生成，
		//   提前写只能拿到先跑完那一份，客户看到的降级清单会随调度顺序变化。
		//   0 行影响不会报错，所以落库失败必须出声（否则详情面静默回到「一切正常」）。
		if err := s.Store.SetTicketDeliveryNotes(t.ID, degradedLangsAll, gateWarningsAll); err != nil {
			observability.Warn(ctx, "工单交付注记落库失败（降级提示将不可见）", "ticket", t.ID, "error", err.Error())
		}
		if okCount == 0 && failCount == int64(len(files)) && firstErr != "" {
			return fmt.Errorf("%s", firstErr)
		}
		return nil
	}
	// 旧单文件路径（★B3：emit=nil 同队列通道口径，不接逐段事件）
	// ★ #65：不传 source_name——tickets 表这一路径没有「原件展示名」列（Title 用户可改，
	//   不能当文件名用），由引擎回落「落盘名剥内部时间戳标记」，同样不会把纳秒前缀交付出去。
	s.Store.SetTicketState(t.ID, "file_translate", "running", "single")
	// ★ 2026-10-30 组5：两段式交付——产物事件接收器（旧单文件工单没有 ticket_files 行，
	//   所以 file_id 记 0；与「单文件旧单 file_id=0」的列口径一致）。
	fctx := llm.WithUsageStage(engine.WithArtifactSink(ctx, s.fileArtifactSink(ctx, t, nil, ownerUID)), llm.UsageStageFileInitial)
	res := s.Engine.HandleFile(fctx, t.FilePath, map[string]interface{}{"target_langs": langs, "mode": mode, "delivery": delivery}, progFn, nil)
	// ★ 2026-12-09：驳回单同样留逐段真值（引擎在文档门禁阻断时带出 Data，只是 Error 非空）。
	//   放在 Error 早退之前，才能查到「被门禁打掉的那一稿最后是什么」，而不是只剩诊断串。
	s.persistTicketSegments(t, t.FilePath, res)
	if res.Error != "" {
		return fmt.Errorf("%s", res.Error)
	}
	finalizeFileTranslate()
	markUsage(llm.UsageStageFileExtract, "success")
	markUsage(llm.UsageStageFileInitial, "success")
	if reviewOn {
		markUsage(llm.UsageStageFileReview, "success")
	}
	// 翻译完成 → 校对标记 → 进入回写阶段
	markUsage(llm.UsageStageQA, "success")
	s.Store.SetTicketState(t.ID, "file_qa", "success", "")
	s.Store.SetTicketState(t.ID, "file_writeback", "running", "")
	// ★ 漏翻可见性（2026-08-26）：硬闸结束后仍有缺失 → warning 轨迹 + 站内通知
	if un := untranslatedTotal(res.Data.Untranslated); un > 0 {
		s.Store.SetTicketState(t.ID, "file_qa", "warning",
			fmt.Sprintf("untranslated=%d（模型未能译出已保留原文，建议人工检查产物）", un))
		s.Store.CreateNotification(t.CreatedBy,
			fmt.Sprintf("文件翻译完成但有 %d 段未译出：%s", un, t.Title),
			"部分段落模型未能译出已保留原文，请打开产物人工检查；必要时可重新发起工单。",
			store.NotifyRefTicket, t.ID)
	}
	// ★ 2026-10-30 组5：不再打 zip——产物逐件登记在 ticket_artifacts，旧下载端点按需流式打包。
	//   result_path 写**首个主产物**（保留期清理 / 归属登记 / 历史客户端读它）。
	storePath := s.firstArtifactPathFor(t.ID, 0)
	if storePath == "" && len(res.Files) > 0 {
		storePath = res.Files[0] // 引擎没发事件（历史/异常路径）的兜底
	}
	if storePath != "" {
		_ = s.Store.SetTicketResultPath(t.ID, storePath)
		s.Store.RegisterArtifact(storePath, t.TenantID, ownerUID, t.ID) // ★ 归属登记（C1）
	}
	for _, fp := range res.Files { // ★ 逐产物归属登记（C1）
		s.Store.RegisterArtifact(fp, t.TenantID, ownerUID, t.ID)
	}
	markUsage(llm.UsageStageFileWriteback, "success")
	s.Store.SetTicketState(t.ID, "file_writeback", "success", "")
	// ★ 双模式（2026-09-13）：纯文案旁路产物登记；降级语言另发通知并回置 warning 轨迹
	if p := s.persistTextOutputs(t, ownerUID, res.TextFiles); p != "" {
		_ = s.Store.SetTicketTextResultPath(t.ID, p)
	}
	if len(res.Data.DegradedLangs) > 0 {
		s.Store.SetTicketState(t.ID, "file_writeback", "warning",
			fmt.Sprintf("degraded=%s（版式还原失败，已以纯文案 .md 交付）", strings.Join(res.Data.DegradedLangs, "/")))
		s.Store.CreateNotification(t.CreatedBy,
			fmt.Sprintf("文件版式还原失败已交付纯文案：%s", t.Title),
			fmt.Sprintf("翻译已完成，但 %s 版式还原失败，已以纯文案 .md 交付；如需还原版式可重新发起还原模式工单。",
				strings.Join(res.Data.DegradedLangs, "/")),
			store.NotifyRefTicket, t.ID)
	}
	// ★ 逐段对照真值已在 HandleFile 之后、Error 早退之前落（见上），此处不再重复写。
	s.bumpTmHitsFromTranslations(t.TenantID, res.Data.Translations) // ★ 自闭环计数（不自动入库）
	// ★ M2：单文件路径同样落工单级交付注记（降级语言 + 闸门告警），口径与多文件路径一致。
	if err := s.Store.SetTicketDeliveryNotes(t.ID, res.Data.DegradedLangs, res.Data.GateWarnings); err != nil {
		observability.Warn(ctx, "工单交付注记落库失败（降级提示将不可见）", "ticket", t.ID, "error", err.Error())
	}
	return nil
}

// untranslatedTotal 汇总各语言未译出段数（引擎硬闸收尾统计，2026-08-26 漏翻可见性）。
func untranslatedTotal(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

// failedCount 统计工单内处理失败的文件数。
// 口径以库里的 ticket_files.error 为准（由 SetTicketFileError 写入），不看内存累加器：
// 因此本次运行之外（断点续跑/巡检重排前）已标错的文件也会计入，进度与统计不会因重跑而偏小。
func failedCount(s *store.Store, ticketID int64) int64 {
	files, _ := s.TicketFiles(ticketID)
	var n int64
	for _, f := range files {
		if f.Error != "" {
			n++
		}
	}
	return n
}

// fileArtifactSink 两段式交付的产物接收器（引擎每落一件产物调一次）。
//
// 为什么落在这里而不是引擎里：产物行是**工单事实**（tenant/ticket/file_id/落库时序），
// 引擎只负责"我落了一件文件、它是哪个语种哪一档"，归属与幂等由服务层决定。
// 三条口径（方案 §5.3）：
//  1. 逐件 Upsert（唯一键幂等）——同一件重发（如写回失败后把 md 标 degraded）只更新不加行；
//  2. **同路径收敛**：收到 original 而该 (file_id, lang, path) 已有 md 行（`.md` 输入件那一档）
//     ⇒ 把那一行置 is_primary=1，不插第二行（UI 只画一个按钮，B10）；
//  3. 每条一行 observability.Info（不刷屏：一件产物一条，便于现网核对"md 到底先到没"）。
//
// 失败只出声不判死：文件已经在盘上、res.Files 仍会带出，登记失败不该把已完成的翻译打成失败。
func (s *TicketService) fileArtifactSink(ctx context.Context, t *store.Ticket, tf *store.TicketFile, ownerUID int64) func(engine.Artifact) {
	return func(a engine.Artifact) {
		if t == nil || s.Store == nil || strings.TrimSpace(a.Path) == "" {
			return
		}
		var fileID int64
		if tf != nil {
			fileID = tf.ID
		}
		rec := &store.TicketArtifact{
			TenantID: t.TenantID,
			TicketID: t.ID,
			FileID:   fileID,
			Lang:     a.Lang,
			Kind:     a.Kind,
			Path:     a.Path,
			// name 与磁盘文件名解耦只是"展示名可以另起"的许可，本批取 basename：
			// 旧下载/打包的条目名就是 basename，取它才能让「按需 zip 的条目名与旧口径逐字一致」（B9/T76-2）。
			Name:     filepath.Base(a.Path),
			Primary:  a.Primary,
			Degraded: a.Degraded,
		}
		if info, serr := os.Stat(a.Path); serr == nil {
			rec.Size = info.Size()
		}
		if a.Kind == engine.ArtifactKindOriginal {
			// 同路径收敛：md 与 original 指向同一文件（.md 输入件）⇒ 只留 md 那一行并置主产物。
			if md, ferr := s.Store.FindTicketArtifact(t.ID, fileID, a.Lang, engine.ArtifactKindMD, a.Path); ferr == nil && md != nil {
				if perr := s.Store.SetTicketArtifactPrimary(md.ID); perr != nil {
					observability.Warn(ctx, "工单产物同路径收敛失败（主产物标记未落库）", "ticket", t.ID, "lang", a.Lang, "error", perr.Error())
				}
				s.Store.RegisterArtifact(a.Path, t.TenantID, ownerUID, t.ID)
				observability.Info(ctx, "工单产物就绪（md 即主产物，同路径收敛）",
					"ticket", t.ID, "file_id", fileID, "lang", a.Lang, "name", rec.Name)
				return
			}
		}
		if _, uerr := s.Store.UpsertTicketArtifact(rec); uerr != nil {
			observability.Warn(ctx, "工单产物登记失败（详情页将看不到这一件）",
				"ticket", t.ID, "lang", a.Lang, "kind", a.Kind, "error", uerr.Error())
			return
		}
		s.Store.RegisterArtifact(a.Path, t.TenantID, ownerUID, t.ID) // ★ 归属登记（C1）
		observability.Info(ctx, "工单产物已登记",
			"ticket", t.ID, "file_id", fileID, "lang", a.Lang, "kind", a.Kind,
			"primary", a.Primary, "degraded", a.Degraded, "size", rec.Size)
	}
}

// firstArtifactPathFor 取该（工单, 文件）下第一个主产物路径（result_path 的兼容写法）。
// 两段式之后 result_path 只承载「首个主产物」这一件事：下载走 artifacts/按需打包，
// 但保留期清理、归属登记与历史客户端仍读它，所以必须写、且**不能**再写一个 zip。
// 判据顺序：优先 is_primary 行（original，或 .md 输入件收敛后的 md），否则按登记顺序取第一行。
func (s *TicketService) firstArtifactPathFor(ticketID, fileID int64) string {
	if s.Store == nil || ticketID <= 0 {
		return ""
	}
	list, err := s.Store.ListTicketArtifacts(ticketID)
	if err != nil {
		return ""
	}
	fallback := ""
	for _, a := range list {
		if a == nil || a.FileID != fileID || a.Path == "" {
			continue
		}
		if fallback == "" {
			fallback = a.Path
		}
		if a.Primary {
			return a.Path
		}
	}
	return fallback
}

// persistTicketSegments 把「源文段 → 译文段」的**精确配对**落进 ticket_segments 真值表。
//
// 为什么需要：PDF 文件工单的源文与译本是**两次独立**的 pdf2docx 转换产物，段落切分粒度
// 必然不同（实测同一工单源 504 段 / 译本 578 段）。对照编辑器旧实现按下标 min() 硬对齐，
// 抽查 20 对全部错位（源「新车上市当天官网多语齐发」↔ 译「Method B: Integrate into Skills
// for calling via Lark」），前端双栏编辑器显示成「大量块不匹配」。而翻译这一段当时手上本就有
// SourceSegments[i] ↔ Translations[lang][SourceSegments[i]] 的真值，直接落库即可。
//
// 独立性：写的是**新增的独立表**，不改 translation_edits / tickets 的任何字段；对照接口
// （EditorSegment）形状不变，故前端无感知。写失败只记日志——附加数据，缺了自动回退旧口径。
// 未译出的段也写入（target 留空），保证段序号与源文一侧严格对齐，不产生「跳号」。
// 参数：t=工单；filePath=本次处理的源文件；res=引擎文件翻译结果（含不序列化的真值字段）。
func (s *TicketService) persistTicketSegments(t *store.Ticket, filePath string, res *engine.FileTranslateResult) {
	// 防御性早退：失败结果（只带 Error 的 FileTranslateResult）与测试/历史构造的 res
	// 都没有有序源文段。此时**不能**改用 Translations 的 map 键补写——map 无顺序，
	// 写出来的 seg_index 是随机序，宁可什么都不写让读取侧回退旧口径。
	if t == nil || res == nil || filePath == "" || len(res.Data.SourceSegments) == 0 {
		return
	}
	src := res.Data.SourceSegments
	for lang, tr := range res.Data.Translations {
		if len(tr) == 0 {
			// 该语言一条「原文→译文」都没有：写一张全空 target 的表没有信息量，
			// 还会让 segmentsFromStore 命中并把空段喂给编辑器，不如留空走回退。
			continue
		}
		rows := make([]store.TicketSegment, 0, len(src))
		for i, s0 := range src {
			rows = append(rows, store.TicketSegment{
				SegIndex: i,
				Source:   s0,
				Target:   strings.TrimSpace(tr[s0]), // 未命中=未译出，留空保持段序对齐
			})
		}
		if err := s.Store.SaveTicketSegments(t.TenantID, t.ID, filePath, lang, rows); err != nil {
			// 失败**不返回 error**：主交付物此时已落盘，真值表只是对照编辑器的附加数据，
			// 缺了只是回退到旧的按下标对齐口径，没理由把整单打回重跑（重跑还要再吃一遍积分）。
			// 日志口径沿用本文件既有的标准库 log（observability 需要 ctx，本函数没有 ctx 形参）。
			log.Printf("[segments] 逐段对照真值落库失败（工单 %d / %s，不影响交付）: %v", t.ID, lang, err)
		}
	}
}

// persistTextOutputs 登记纯文案旁路产物（还原模式）。
// ★ 2026-10-30 组5（两段式）：**不再打 zip**——每一份 md 都已由 fileArtifactSink 逐件登记，
// 产物行是"这张单交付过什么"的唯一事实源；这里只做归属登记并返回首件路径
// （tickets.text_result_path 仍要写：保留期清理与历史读点会读它）。
func (s *TicketService) persistTextOutputs(t *store.Ticket, ownerUID int64, paths []string) string {
	first := ""
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if first == "" {
			first = p
		}
		s.Store.RegisterArtifact(p, t.TenantID, ownerUID, t.ID)
	}
	return first
}

// normalizeMode 模式归一化（轨迹展示用）。
func normalizeMode(m string) string {
	if m == "fast" {
		return "fast"
	}
	return "pro"
}

// bumpTmHitsFromTranslations TM 自闭环计数：模型最终译文按 (原文,语言,译文) 累计；
// 达到 tm_review_threshold（默认100）自动生成待审候选并告警提醒超管。绝不直接写入正式 TM。
// ★ 性能优化 B5：改为单次批量 upsert（单事务），避免大文件逐条 INSERT+SELECT 产生数千次 DB 往返。
func (s *TicketService) bumpTmHitsFromTranslations(tid int64, translations map[string]map[string]string) {
	if s.DB == nil || s.Store == nil || len(translations) == 0 || tid <= 0 {
		return
	}
	th := int64(100)
	if v, _ := s.Store.GetConfig("tm_review_threshold"); v != "" {
		if x, e := strconv.ParseInt(v, 10, 64); e == nil && x > 0 {
			th = x
		}
	}
	var pairs []store.TmHitPair
	for lc, m := range translations {
		for src, tgt := range m {
			pairs = append(pairs, store.TmHitPair{Zh: src, Lang: lc, Trans: tgt})
		}
	}
	created := s.Store.BumpTmHitsBatch(tid, pairs, th)
	for _, preview := range created {
		s.Store.CreateAlert(tid, "warning", "tm_review",
			fmt.Sprintf("相同翻译累计达 %d 次，已生成待审候选：%s", th, preview))
	}
}

// parseLangs 解析逗号分隔语言串。
// firstLangOf ★ C4：主目标语种（target_langs 首个；空=通配）。
func firstLangOf(langs []string) string {
	if len(langs) > 0 {
		return langs[0]
	}
	return ""
}

// parseLangs 解析逗号分隔的语言列表，忽略空项。
// 全空时兜底单一 en（工单执行必须有一个目标语言，缺省不能把空列表传给引擎）。
func parseLangs(s string) []string {
	var out []string
	for _, p := range splitComma(s) {
		if p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		out = []string{"en"}
	}
	return out
}

// splitComma 逗号分隔（兼容中英文逗号）。
func splitComma(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == ',' || r == '，' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(r)
	}
	out = append(out, cur)
	return out
}

// 编译期引用占位：保持 KBDatabase 字段类型引用（跨构建标签保留导入）。
var _ = kb.KBDatabase{} // 保持 DB 字段类型引用

// BootResume 启动断点续跑：把上次进程退出时遗留的 in_progress 工单重置为 queued，
// worker 立即接管（配合各步骤幂等：提取/翻译/回写均可安全重来）。
func (s *TicketService) BootResume() {
	// ★ 启动即强制释放所有在途 ticket 任务：上一进程必然已死，剩余租约无意义。
	//   不释放则新 worker 需等满租约（默认 30min）才能接管，表现为「卡死」。
	// ★ 修复（2026-08-26 P1-c）：入队类型是 ticket_run，旧 SQL 的 type='ticket' 永远匹配 0 行，
	//   断点续跑的租约释放形同虚设——统一更正为 ticket_run。
	if s.DB != nil {
		// ★ P1-4 修复（2026-09-14）：只回收「无租约」或「租约已陈旧」（120s 未心跳）的
		//   running 任务——旧实现无条件重置全部 running，多实例部署下任一实例重启会把
		//   其他实例正在执行的任务重置回队（注释假设「上一进程必然已死」仅单实例成立），
		//   造成同一工单双跑双扣费。健康 worker 心跳间隔 60s，120s 宽限可稳定区分死活；
		//   本实例崩溃遗留任务的租约同样在 120s 后被回收，「卡死」顾虑不受损。
		grace := time.Now().Add(-120 * time.Second).Format(time.RFC3339)
		// ★ P1-5（2026-09-18）：旧写法 RawDB().Exec 裸用 `?` 占位符——lib/pq（PG 生产）
		//   下直接报错且错误被丢弃，崩溃租约回收在 PG 上从未生效；改走 db.Exec 方言包装。
		if _, rerr := db.Exec(s.DB.RawDB(), db.CurrentDialect(), "UPDATE jobs SET status='queued', leased_by='', leased_at='' WHERE type='ticket_run' AND status='running' AND (leased_by='' OR leased_at='' OR leased_at<?)", grace); rerr != nil {
			log.Printf("[boot-resume] 租约回收 SQL 执行失败: %v", rerr)
		}
	}
	if n, err := s.Store.RequeueStalledTickets(0); err == nil && n > 0 {
		log.Printf("[boot-resume] 已重新排队 %d 个中断工单", n)
	}
	// ★ 2026-12-15 孤儿补偿：上面的状态回退只改 ticket.status，不建 job——旧 job 已 done/dead
	//   时工单会永久卡在 queued（工单 162 现网形态）。这里为所有「queued 无活跃 job」的工单补建。
	//   关档 TICKET_ORPHAN_JOBS=0 时 RequeueOrphanJobs 直接返回 0，逐字节回退到旧行为。
	if built := s.RequeueOrphanJobs(context.Background()); built > 0 {
		log.Printf("[boot-resume] 已为 %d 个排队孤儿工单补建 job", built)
	}
}

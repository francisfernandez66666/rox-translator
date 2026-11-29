// ============ sink.go · 职责说明 ============
// 实时计量批量落库（性能优化 B2/B3，不换库）：
// 此前每次 LLM 调用都经 ChargeUsageRealtime → RecordUsage 开一条 BEGIN IMMEDIATE 写事务
// （双桶扣减 + ledger INSERT）。大文件翻译上千段 × 多语言 = 上千个串行写事务，
// 多租户并发时全部排队撞 busy_timeout 报 SQLITE_BUSY。
//
// 本文件把实时计量改为「内存累积 + 周期批量落库」：
//   - Record() 仅追加到内存缓冲，并维护每租户的内存影子余额（seed 自 DB），余额不足立即
//     触发 abort（保留「余额耗尽即停」语义，延迟 ≤ 刷新周期）；
//   - 后台 flusher 每 flushInterval（默认 2s）或缓冲达 maxBatch（默认 200）触发一次，
//     按租户分组、每租户单事务（RecordUsageBatch / LogUsageBatch）批量扣减+多行落账，
//     写事务从「每秒 N 个」降到「每周期每租户 1 个」。
//
// 强制计费开关由 Service.Enabled() 决定：开启走扣减批次，关闭走留痕批次（仅 INSERT ledger）。
// =============================================
package billing

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"translator/internal/observability"
	"translator/internal/store"
)

// sinkBufferCap ★ #39（2026-09-21）：缓冲硬上限（条）。触顶丢最旧属最后防线，
// 现在丢弃不再是静默的——按租户统计后写 critical 告警（见 flush 尾部）。
const sinkBufferCap = 50000

// usageRecord 单条待落库计量（携带 abort 回调以支持余额不足即时中止）。
type usageRecord struct {
	Tid      int64
	UID      int64
	TaskType string
	Provider string
	Model    string
	Lang     string // ★ C4：目标语种（''=通配定价）
	Quantity int64  // 已含对外计费系数（markup）后的计费量
	BizKind  string
	BizMode  string
	TicketID int64
	Stage    string
	When     time.Time // ★ B2 口径修正（2026-09-12）：入队时刻=用量实际发生时刻，落账用此时间
	Abort    func()
}

// UsageSink 实时计量批量缓冲（进程级单例）。
type UsageSink struct {
	mu       sync.Mutex
	svc      *Service
	buf      []usageRecord
	shadow   map[int64]int64 // 每租户内存影子余额（token 量，已含 markup）
	shadowOk map[int64]bool  // 影子是否已 seed
	// ★ P1 多实例闭环（2026-09-15）：seed 时间戳——影子超 TTL 强制回读 DB 重 seed，
	// 把「他实例余额变动（充值/退款/任务奖励等）」造成的影子过期窗口从「无限期」
	// 收敛到 shadowReseedTTL（默认 5 秒）；与跨实例失效广播（shadowsync.go）叠加，
	// 即使某变动点遗漏广播调用，最迟 5 秒后影子也会自愈到真实值。
	shadowAt map[int64]time.Time

	flushInterval time.Duration
	maxBatch      int

	wake chan struct{}
	stop chan struct{}
}

// shadowReseedTTL 影子余额最大过期时长：超时后 Record 强制回读 DB 重 seed。
// 取值权衡：足够短（多实例漂移窗口 ≤5s，且 abort 判定本就有 flush 兜底）、
// 又足够长（高频租户 Record 密集时不放大 DB 读——每次回读是单行索引查询，5 秒一次可忽略）。
const shadowReseedTTL = 5 * time.Second

// RecordUsage 进程级入口：把一条实时计量追加到批量缓冲（供 llm.OnUsage 钩子调用）。
// abort 在余额不足时用于中止整次翻译；可为 nil。
func RecordUsage(tid, uid int64, taskType, provider, model, lang string, quantity int64, bizKind, bizMode string, abort func()) {
	RecordUsageAttributed(tid, uid, 0, "", taskType, provider, model, lang, quantity, bizKind, bizMode, abort)
}

// RecordUsageAttributed 把工单与阶段归因带进批量落账；金额算法与非工单路径完全相同。
func RecordUsageAttributed(tid, uid, ticketID int64, stage, taskType, provider, model, lang string, quantity int64, bizKind, bizMode string, abort func()) {
	DefaultSink.Record(usageRecord{
		Tid: tid, UID: uid, TaskType: taskType, Provider: provider, Model: model, Lang: lang,
		Quantity: quantity, BizKind: bizKind, BizMode: bizMode, TicketID: ticketID, Stage: stage,
		When: time.Now(), Abort: abort,
	})
}

// DefaultSink 进程级单例（由 InitGlobalSink 绑定 Store 与 Service）。
var DefaultSink = &UsageSink{
	shadow:        map[int64]int64{},
	shadowOk:      map[int64]bool{},
	shadowAt:      map[int64]time.Time{},
	flushInterval: 2 * time.Second,
	maxBatch:      200,
	wake:          make(chan struct{}, 1),
	stop:          make(chan struct{}),
}

// InitGlobalSink 绑定 Store 与 Service 并启动 flusher（main 启动时调用一次）。
// svc 可为 nil（billing 未启用时仅做安全兜底，不落库）。
// ★ P1 多实例闭环（2026-09-15）：Redis 启用时同时启动影子余额跨实例失效订阅
// （shadowsync.go），充值/退款广播的失效信号由全部实例消费。
func InitGlobalSink(svc *Service) {
	DefaultSink.mu.Lock()
	DefaultSink.svc = svc
	DefaultSink.mu.Unlock()
	// ★ P1 多实例闭环（2026-09-15）：把 store 层「租户余额变动」统一钩子接到影子失效——
	// 所有充值/发放/退款/清零写点（store/balancehook.go）自动触发本进程影子清除与
	// 跨实例广播；漏接点由 Record 的 TTL 重 seed（shadowReseedTTL=5s）兜底自愈。
	store.OnTenantBalanceChanged = InvalidateShadow
	startShadowInvalidateWatcher(DefaultSink) // Redis 未启用时内部直接返回（单实例降级）
	// ★ #39（2026-09-21）：先回收上次停机残留的 spool（补账），再放行 flusher。
	if svc != nil && svc.Store != nil {
		DefaultSink.recoverSpool()
	}
	go DefaultSink.run()
}

// Invalidate 使指定租户的影子余额失效，下次 Record 时重新从数据库 seed。
// 用途：发放试用/充值/退款等余额变动后立即调用，避免内存影子余额仍停留在旧值
// （此前发放试用后若影子在「余额为 0」时被 seed，会一直负化并误触发 abort，
// 表现为「已发放试用仍提示组织 token 已耗尽」）。
func (s *UsageSink) Invalidate(tid int64) {
	s.mu.Lock()
	delete(s.shadowOk, tid)
	delete(s.shadow, tid)
	delete(s.shadowAt, tid)
	s.mu.Unlock()
}

// InvalidateShadow 进程级入口：使某租户影子余额失效（发放/充值后调用）。
// ★ P1 多实例闭环（2026-09-15）：除清本进程影子外，Redis 启用时向全部实例广播
// 失效信号（shadowsync.go）——其他实例的影子缓存同步失效，消除「A 实例充值后
// B 实例影子负化误中止在途翻译」的多实例缺陷。
func InvalidateShadow(tid int64) {
	DefaultSink.Invalidate(tid)
	broadcastShadowInvalidate(tid)
}

// Flush 进程级入口：同步冲刷实时计量缓冲（P3 修复——交互路径响应前调用，
// 保证余额/台账即时可见，消除 2s 批量 flush 带来的计费可见延迟）。
func Flush() {
	DefaultSink.Flush()
}

// Flush 同步冲刷当前缓冲（阻塞至本批落库完成；无待落库时立即返回）。
// 调用方应为低频交互路径（对话/文件翻译结束、余额查询前），高频场景继续走周期批量。
func (s *UsageSink) Flush() {
	s.mu.Lock()
	if len(s.buf) == 0 || s.svc == nil || s.svc.Store == nil {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	s.flush()
}

// Stop 停止 flusher（优雅停机时调用，执行一次最终 flush）。
// ★ #39（2026-09-21）：最终 flush 后仍留在缓冲的记录不再随进程消失——转磁盘 spool，
// 下次启动自动回收落账（停机路径拿不到落库结果，故只告警不向上抛错）。
func (s *UsageSink) Stop() {
	select {
	case <-s.stop:
	default:
		close(s.stop)
	}
	s.flush()
	if n, _ := s.spoolPending(); n > 0 {
		observability.Error(context.Background(), "优雅停机仍有未落库计量，已转 spool 待下次启动回收", "rows", strconv.Itoa(n))
	}
}

// pendingForLocked 汇总缓冲区内指定租户「已记录未落库」的计费量（调用方须持有 s.mu）。
// 用途：TTL 重 seed 时扣除本实例在途消费，防止回读 DB 把尚未 flush 的扣减看丢。
func (s *UsageSink) pendingForLocked(tid int64) int64 {
	var sum int64
	for _, r := range s.buf {
		if r.Tid == tid {
			sum += r.Quantity
		}
	}
	return sum
}

// Record 追加一条计量；必要时触发即时中止与唤醒 flusher。
func (s *UsageSink) Record(r usageRecord) {
	s.mu.Lock()
	if s.svc == nil || s.svc.Store == nil {
		s.mu.Unlock()
		return // billing 未初始化：安全丢弃（与「未启用不计费」一致）
	}
	// 防御：手工构造的 UsageSink（如测试）未初始化影子 map 时补齐，避免 nil map 赋值 panic
	if s.shadow == nil {
		s.shadow = map[int64]int64{}
	}
	if s.shadowOk == nil {
		s.shadowOk = map[int64]bool{}
	}
	if s.shadowAt == nil {
		s.shadowAt = map[int64]time.Time{}
	}
	// seed 影子余额（每租户一次 DB 读）
	// ★ P2-2 修复（2026-09-14）：seed 失败不得置位 shadowOk——旧实现 err!=nil 也标记已 seed，
	//   shadow 保持 0 → 下一条记录立即负化误中止余额充足租户的在途任务。失败时保持未 seed，
	//   下次 Record 重试 seed。
	// ★ P1 多实例闭环（2026-09-15）：seed 有效期 shadowReseedTTL（默认 5s），过期强制回读
	//   DB 重 seed——他实例的充值/退款等余额变动即便未收到广播信号，最迟 5 秒后本实例
	//   影子也会自愈。重 seed 时扣除本实例缓冲内「待落库已用量」（local pending），
	//   避免 TTL 回读把本实例尚未 flush 的消费看丢（fail-open 少扣风险）。
	if !s.shadowOk[r.Tid] || time.Since(s.shadowAt[r.Tid]) > shadowReseedTTL {
		if g, p, err := s.svc.Store.TenantRemainTotal(r.Tid); err == nil {
			s.shadow[r.Tid] = g + p - s.pendingForLocked(r.Tid) // 真实双桶 - 本实例缓冲已计
			s.shadowOk[r.Tid] = true
			s.shadowAt[r.Tid] = time.Now()
		}
		// err != nil：保持未 seed，shadow 记 0 且本条不判负（下面只在 shadowOk 时才 abort）
	}
	s.shadow[r.Tid] -= r.Quantity
	// ★ 余额不足立即中止（保留实时中止语义）：仅强制计费时生效；
	//   seed 未成功（shadowOk=false）时不判定，避免把「未知余额」当成「零余额」误中止。
	if s.svc.Enabled() && s.shadowOk[r.Tid] && s.shadow[r.Tid] < 0 && r.Abort != nil {
		r.Abort()
	}
	s.buf = append(s.buf, r)
	over := len(s.buf) >= s.maxBatch
	s.mu.Unlock()
	if over {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

// run flusher 主循环。
func (s *UsageSink) run() {
	ticker := time.NewTicker(s.flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-s.wake:
			s.flush()
		case <-ticker.C:
			s.flush()
		}
	}
}

// flush 取出当前缓冲并按租户分组批量落库（调用方需自行保证并发安全由 mu 保护）。
func (s *UsageSink) flush() {
	s.mu.Lock()
	if len(s.buf) == 0 {
		s.mu.Unlock()
		return
	}
	batch := s.buf
	s.buf = nil
	// ★ 影子账本自愈（修复 P0-2）：按租户回读真实双桶余额并重算影子。
	// 每周期每租户一次 DB 读，符合「每周期每租户一次写事务」的批处理目标，不破坏性能优化；
	// 同时保证外部充值/退款或上次扣减失败后，影子不会永久负化导致租户被冻结。
	if s.svc != nil && s.svc.Store != nil {
		byTid := map[int64]int64{}
		for _, r := range batch {
			byTid[r.Tid] += r.Quantity
		}
		if s.shadow == nil {
			s.shadow = map[int64]int64{}
		}
		if s.shadowOk == nil {
			s.shadowOk = map[int64]bool{}
		}
		if s.shadowAt == nil {
			s.shadowAt = map[int64]time.Time{}
		}
		for tid, pending := range byTid {
			if g, p, err := s.svc.Store.TenantRemainTotal(tid); err == nil {
				s.shadow[tid] = g + p - pending // 真实余额 - 本批待落库量，保持乐观准确
				s.shadowOk[tid] = true
				s.shadowAt[tid] = time.Now() // ★ TTL 基准同步刷新（多实例闭环）
			}
		}
	}
	s.mu.Unlock()

	groups := map[int64][]usageRecord{}
	for _, r := range batch {
		groups[r.Tid] = append(groups[r.Tid], r)
	}
	enforced := s.svc.Enabled()
	var failed []usageRecord
	for tid, recs := range groups {
		rows := make([]store.UsageBatchRow, 0, len(recs))
		for _, r := range recs {
			rows = append(rows, store.UsageBatchRow{
				UserID: r.UID, TaskType: r.TaskType, Provider: r.Provider,
				Model: r.Model, Lang: r.Lang, Quantity: r.Quantity, BizKind: r.BizKind, BizMode: r.BizMode,
				TicketID: r.TicketID, Stage: r.Stage,
				OccurredAt: r.When.UTC().Format(time.RFC3339), // ★ C22：台账域写点统一 UTC（比较口径同为 UTC）
			})
		}
		var err error
		if enforced {
			_, err = s.svc.Store.RecordUsageBatch(tid, rows)
		} else {
			err = s.svc.Store.LogUsageBatch(tid, rows)
		}
		if err != nil {
			if errors.Is(err, store.ErrInsufficientBalance) {
				var owed int64
				for _, r := range recs {
					owed += r.Quantity
				}
				// ★ A1 误报防线（2026-09-12）：清零双桶是终局动作，执行前必须回读权威余额复核。
				//   真实剩余 ≥ 本批应扣 → 判定为瞬态误报（锁竞争/瞬时读写偏斜），回插重试而非结算清零；
				//   复核查询失败 → 按瞬态错误回插，绝不清零。
				if g, p, terr := s.svc.Store.TenantRemainTotal(tid); terr != nil {
					log.Printf("[usagesink] flush tenant=%d 欠费复核查询失败，回插重试: %v", tid, terr)
					failed = append(failed, recs...)
					continue
				} else if g+p >= owed {
					log.Printf("[usagesink] flush tenant=%d 余额不足误报（真实剩余 %d ≥ 应扣 %d），回插重试", tid, g+p, owed)
					failed = append(failed, recs...)
					continue
				}
				// ★ 欠费结算（2026-09-12 决策，替代原「丢弃计费」fail-open）：
				//   ① 中止在途任务（保留原语义）——仅当批次含交互任务（Abort!=nil）；
				//      ★ P0-1 修复（2026-09-14）：纯后台批次（如 KB 向量重建，Abort 恒 nil）
				//      不再触发清零停服——后台任务耗穿余额只留痕告警，不能销毁用户付费权益。
				//   ② 双桶余额按欠费额有界清零停用（SettleExhausted，事务内复核 + 调整流水）——
				//      已消耗的 LLM 成本按「扣到归零」结算，杜绝收入泄漏；
				//   ③ critical 告警留痕（充值后从 0 重新计量）。
				interactive := false
				for _, r := range recs {
					if r.Abort != nil {
						interactive = true
						break
					}
				}
				settled := int64(0)
				if interactive {
					for _, r := range recs {
						if r.Abort != nil {
							r.Abort()
						}
					}
					consumed, serr := s.svc.Store.SettleExhausted(tid, owed)
					if errors.Is(serr, store.ErrSettleNotNeeded) {
						// ★ A1 竞态收口：事务内复核发现余额实际足够（并发消费改变事实），回插重试
						log.Printf("[usagesink] flush tenant=%d 事务内复核余额足够（并发消费），回插重试", tid)
						failed = append(failed, recs...)
						continue
					}
					if serr != nil {
						log.Printf("[usagesink] flush tenant=%d 欠费清零失败: %v", tid, serr)
					}
					settled = consumed
				}
				// ★ C20（2026-09-12）：欠费批次改走 LogUsageBatch——「留痕不扣费」。
				//   旧实现整批无痕丢弃，已发生的真实 LLM 成本在账本上完全消失，
				//   对账/风控/申诉均无依据。清零后按日志口径落 ledger（不扣费），
				//   告警附批次明细供人工追偿/豁免。
				if lerr := s.svc.Store.LogUsageBatch(tid, rows); lerr != nil {
					log.Printf("[usagesink] flush tenant=%d 欠费批次留痕失败（成本无痕风险）: %v", tid, lerr)
				}
				detail := make([]string, 0, 6)
				byProv := map[string]int64{}
				for _, r := range recs {
					byProv[r.Provider+"/"+r.TaskType] += r.Quantity
				}
				for k, v := range byProv {
					if len(detail) < 5 {
						detail = append(detail, fmt.Sprintf("%s:%d", k, v))
					}
				}
				if interactive {
					_ = s.svc.Store.CreateAlert(tid, "critical", "billing_exhausted",
						fmt.Sprintf("租户本周期用量 %d token 超出剩余余额：服务已停用，欠费已按余额有界结算（实耗清零 %d token，已落调整流水；该批用量留痕不扣费：%s，共 %d 笔），充值后从 0 重新计量",
							owed, settled, strings.Join(detail, " / "), len(recs)))
					log.Printf("[usagesink] flush tenant=%d 余额不足：已中止在途并按欠费有界清零（结算 %d token）", tid, settled)
				} else {
					// 纯后台批次：不清零不停服（P0-1），仅告警留痕待人工处理
					_ = s.svc.Store.CreateAlert(tid, "critical", "billing_background_exhausted",
						fmt.Sprintf("后台任务（无交互中止钩子）耗穿租户余额：本批 %d token 已留痕不扣费、未触发停服清零（%s），请人工核查余额与后台任务配额",
							owed, strings.Join(detail, " / ")))
					log.Printf("[usagesink] flush tenant=%d 后台批次余额不足：仅留痕不清零（欠费 %d token）", tid, owed)
				}
				continue
			}
			// 其余错误（如 SQLITE_BUSY/磁盘抖动）：回插缓冲，下一周期重试，避免 fail-open 少计费
			log.Printf("[usagesink] flush tenant=%d 失败，回插缓冲重试: %v", tid, err)
			failed = append(failed, recs...)
		}
	}
	if len(failed) > 0 {
		s.mu.Lock()
		// 内存护栏：缓冲超过 5 万条时丢弃最旧部分，防止持续故障下无限膨胀
		s.buf = append(failed, s.buf...)
		// ★ #39（2026-09-21 评审缺陷⑩）：触顶丢弃此前是静默的——真实 LLM 成本既不落账
		//   也不告警，属于无声收入泄漏。现按租户统计丢弃量并逐租户写 critical 告警，
		//   把「账都没有」变成「有账可追」（金额/笔数足以人工补录或豁免）。
		dropped := map[int64]struct {
			tokens int64
			rows   int
		}{}
		if n := len(s.buf) - sinkBufferCap; n > 0 {
			for _, r := range s.buf[:n] {
				c := dropped[r.Tid]
				c.tokens += r.Quantity
				c.rows++
				dropped[r.Tid] = c
			}
			s.buf = s.buf[n:]
		}
		s.mu.Unlock()
		for tid, c := range dropped {
			observability.Error(context.Background(), "计量缓冲触顶丢弃（收入泄漏，需人工补录）",
				"tenant_id", strconv.FormatInt(tid, 10), "tokens", strconv.FormatInt(c.tokens, 10), "rows", strconv.Itoa(c.rows))
			if s.svc != nil && s.svc.Store != nil {
				_ = s.svc.Store.CreateAlert(tid, "critical", "usage_sink_dropped",
					fmt.Sprintf("计量落库持续失败导致缓冲触顶丢弃：%d 笔 / %d token 未落账未扣费，请核对 DB 写入状况并人工补录", c.rows, c.tokens))
			}
		}
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

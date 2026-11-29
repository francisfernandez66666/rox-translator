// ============ packscraper.go · 职责说明 ============
// api 包「行业包/语言文化包自动采集」调度接线（2026-09-01 新功能）。
// 纯低占用驱动：后台每 scrape_poll_sec 探测一次，低占用（无进行中翻译任务、
// LLM 错误率低、RSS 低于水位）才触发采集；高占用自动暂停（Crawler 内部按块续传）。
// 首日铺底：scrape_seed_once=1 且无每日完成标记时，启动即跑一轮全量。
// 采集产生新待审条目后通知全部超管（复用 notifications 站内信）。
// =============================================
package api

import (
	"context"
	"log"
	"strconv"
	"sync/atomic"
	"time"
	"translator/internal/db"

	"translator/internal/crawler"
	"translator/internal/infra/distlock"
	"translator/internal/infra/redis"
	"translator/internal/observability"
	"translator/internal/store"
)

// startPackScraper 启动数据采集调度器（由 startWatchdog 调用）。
// 后台 goroutine 生命周期与服务进程一致；Store/Engine 缺失时直接跳过。
func (s *Server) startPackScraper() {
	if s.Store == nil {
		return
	}
	go func() {
		// 探测周期（默认 300 秒；0/非法回退默认）
		poll := s.Store.ConfigInt("scrape_poll_sec", 300)
		if poll <= 0 {
			poll = 300
		}
		var running int32 // 防止并发重入（单飞）
		// ★ 横向扩容（2026-09-09 技术债①P0）：跨实例分布式锁防止多实例重复采集/重复通知。
		//   锁 TTL 默认 30min（> 单轮采集最长），distlock 自带看门狗续期；
		//   未启用 Redis 时降级进程内锁（单实例兼容）。采集进度本就有断点续传（多实例共享），加锁即安全。
		lock := distlock.New("scrape:lock", redis.Get())
		lockTTL := time.Duration(s.Store.ConfigInt("scrape_lock_ttl_sec", 1800)) * time.Second
		if lockTTL <= 0 {
			lockTTL = 1800 * time.Second
		}
		runOnce := func() {
			if !atomic.CompareAndSwapInt32(&running, 0, 1) {
				return
			}
			defer atomic.StoreInt32(&running, 0)
			// 分布式锁：抢不到说明他实例正在采集，直接跳过本轮（非阻塞）
			ok, release, err := lock.TryLock(context.Background(), lockTTL)
			if err != nil {
				// ★ P1-4（2026-09-18）：Redis 异常不再跳过本轮——保守降级本进程执行。
				//   进程内已有 running 单飞防重入，采集本身按块断点续传（幂等），
				//   多实例同时抖出重复采集的代价远小于数据源长期不更新的停摆。
				observability.Warn(context.Background(), "采集分布式锁异常，本轮保守降级本进程执行", "err", err.Error())
				release = func() {}
			} else if !ok {
				return // 他实例持锁中，跳过
			}
			defer release()
			if err := s.runPackScrapeOnce(); err != nil {
				log.Printf("[crawler] 采集轮失败: %v", err)
			}
			// ★ 零人工：pending 自动处置放在调度层，采集本身报错也要跑；
			//   否则 RunDaily 提前 return 会让人工 approve 入口成为唯一出口。
			if err := s.autoDisposeStaged(context.Background()); err != nil {
				observability.Warn(context.Background(), "[crawler] pending 自动处置失败", "err", err.Error())
			}
		}
		// 首日铺底：scrape_seed_once=1（默认）且尚未有每日完成标记 → 启动立即跑一轮
		if s.Store.ConfigInt("scrape_seed_once", 1) == 1 && s.Store.DailyMarker() == "" {
			log.Println("[crawler] 首日铺底：启动即采集一轮全量")
			runOnce()
		}
		// 之后按探测周期轮询：低占用才触发（RunDaily 内部逐块检测，高占用自动暂停）
		ticker := time.NewTicker(time.Duration(poll) * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if s.Store == nil {
				continue
			}
			runOnce()
		}
	}()
	log.Println("数据采集调度器已启动（低占用驱动，scrape_poll_sec 可配）")
}

// runPackScrapeOnce 执行一轮采集并处理通知。
// 返回错误（仅记录日志，不中断调度循环）。
func (s *Server) runPackScrapeOnce() error {
	c := crawler.New(s.Store)
	if s.Engine != nil {
		c.LLM = s.Engine.LLM
		// ★ 2026-11-23 tier3 质量治理：注入语义门（initial_evals 档 Judge，自解密 Key），
		// 阈值/抽样由 system_config 控制，Judge 缺失时 newQualityJudge 返回 nil 自动降级。
		c.Quality = newQualityJudge(s.Cfg, s.Engine, s.Store)
	}
	// 低占用探针：无进行中翻译任务 + LLM 错误率低 + RSS 低于水位
	// （Probe 返回 true=低占用可采集，与 Crawler.Idle 契约一致）
	c.Probe = func() bool { return s.lowOccupancyForScrape() }
	done, err := c.RunDaily(context.Background())
	if err != nil {
		return err
	}
	// 自动审批模式：采集即落正式库。
	// ★ 增量重建逻辑：只有当本轮真的产生了新条目时，才触发向量索引重建与缓存失效。
	//   此举避免了在「高占用暂停」或「无新数据」的轮次中反复进行全量 Embedding，大幅降低平台成本。
	s.invKB()
	if done > 0 {
		s.rebuildIndexAsync()
	}
	// 自动审批模式下新增数据直接落正式库（待审数基本不变），告知超管可去「已通过」复核/驳回/改正
	if done > 0 {
		if pending := s.Store.ScrapeStagedSummary().PendingEntries; pending > 0 {
			s.notifySuperAdmins("行业/语言文化包采集完成",
				"本次采集已完成并自动清洗/审批/通过，新数据已热加载到正式库。另有 "+itoa(pending)+" 条待审数据可前往「数据源」面板查看。",
				store.NotifyRefKbScrape, 0)
		} else {
			s.notifySuperAdmins("行业/语言文化包采集完成",
				"本次采集已完成并自动清洗/审批/通过，新数据已热加载到正式库。可前往「数据源」面板按「已通过」筛选查看/驳回/改正。",
				store.NotifyRefKbScrape, 0)
		}
	}
	return nil
}

// lowOccupancyForScrape 判定当前是否低占用（可采集）。
// 三条同时满足才算低占用：①无进行中/排队翻译任务 ②LLM 错误率低于阈值 ③RSS 低于水位。
// 任一不满足即高占用，采集暂停（断点续传）。
func (s *Server) lowOccupancyForScrape() bool {
	// ① 无进行中翻译任务（jobs 表 ticket_run 无 running/queued）
	if s.Store != nil {
		var n int64
		if err := db.QueryRow(s.Store.DB(), db.CurrentDialect(),
			"SELECT COUNT(*) FROM jobs WHERE type='ticket_run' AND status IN ('queued','running')").Scan(&n); err == nil && n > 0 {
			return false
		}
	}
	// ② LLM 错误率低于阈值（默认 5%）
	if s.Engine != nil {
		threshold := s.Store.ConfigFloat("scrape_idle_err_rate", 0.05)
		if s.Engine.ErrorRate() >= threshold {
			return false
		}
	}
	// ③ RSS 低于水位（默认 600MB；非 Linux 读取为 0 → 视为低占用）
	memMB := s.Store.ConfigInt("scrape_idle_mem_mb", 600)
	if rssKB := selfRSSKB(); rssKB > 0 && rssKB/1024 >= int64(memMB) {
		return false
	}
	return true
}

// ★ #46（2026-10-14）：本文件原有的一份 notifySuperAdmins（按角色字面量裸 SQL 圈人，
// 不看 tenant_id 也不看账号状态，停用号照发）已删除，采集通知改走
// notify_recipients.go 的唯一写点——收件人口径与鉴权侧同源，见那里的文件头说明。

// itoa 便捷 int→string（strconv 薄包装，通知文案拼接用）。
func itoa(v int) string {
	return strconv.Itoa(v)
}

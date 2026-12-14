// ============ metrics.go · 职责说明 ============
// api 包内部实现文件。
// =============================================
package api

// ============ 本文件职责中文说明 ============
// 本文件实现系统级指标收集与 Prometheus 文本格式导出：
//   - Metrics 进程内计数器（原子递增），提供 HTTP 请求数、翻译成功/失败数、累计计量 token 等指标
//   - metricsText：将收集的指标快照渲染为 Prometheus 文本格式（含版本/运行时长/Go 运行时/LLM 健康/平台规模）
//   - handleMetrics：/metrics 接口（监控探针无鉴权，仅暴露聚合指标，不涉及租户数据）
// 用途：被 Prometheus 等监控系统抓取，用于服务健康与平台运营可视化。

import (
	"fmt"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"translator/internal/db"
	"translator/internal/engine"
	"translator/internal/fileproc"
	"translator/internal/infra/distlock"
	"translator/internal/llm"
	"translator/internal/store"
)

// ============ 系统级指标收集（Prometheus 文本格式导出） ============

// Metrics 进程内指标计数器（原子递增，/metrics 时快照输出）。
type Metrics struct {
	// mu 保护以下三个计数映射（惰性初始化 + 遍历需加锁，防 concurrent map writes 崩溃）
	mu sync.RWMutex
	// HTTP 请求计数：path → 计数（按请求路径标签聚合）
	httpReqs map[string]*int64
	// 翻译成功/失败计数：kind(text/file/openapi/ticket) → count
	translationsOK   map[string]*int64
	translationsFail map[string]*int64
	// 累计计量 token（成本核算口径，计费计量累加）
	usageTokens int64
	// 服务启动时间（用于计算 uptime）
	startedAt time.Time

	// ★ H11：HTTP 时延环形缓冲（近 4096 个请求样本，P99 SLI 数据源）
	durRing  [4096]float64
	durPos   int
	durCount int

	// ★ 慢 SQL 批 P2⑥（2026-10-11）：昂贵段（ReadMemStats＋平台规模 DB 读）的 TTL 快照。
	// 取证形态：Prometheus 抓取间隔若被配成秒级，每次抓取都付一次 runtime.ReadMemStats（STW）
	// 加一轮租户/余额/KB/jobs 现查——旧实现还把余额腿写成**每租户一次 EnsureBalance+SELECT**
	// （N+1 且在只读观测面上做 INSERT，抓取器把主库当写库打）。
	// 取向：这些全是 gauge，观测语义允许 ≤TTL 的滞后；counter 腿（HTTP/翻译/token）保持实时。
	scaleMu      sync.Mutex
	scaleText    string
	scaleExpires time.Time
}

// metricsScaleTTL 昂贵段快照窗口（METRICS_SCALE_TTL_SEC，默认 10s，0=每次都现算的排障档）。
// 判据口径与 probeTTL/sysConfigCacheTTL 一致：非法/负数回落默认，不引入第二套编码。
func metricsScaleTTL() time.Duration {
	if v := os.Getenv("METRICS_SCALE_TTL_SEC"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return time.Duration(n) * time.Second
		}
	}
	return 10 * time.Second
}

// newMetrics 初始化指标收集器：创建空计数映射并记录启动时间。
// 返回: 已初始化的 *Metrics 实例。
func newMetrics() *Metrics {
	return &Metrics{
		httpReqs:         map[string]*int64{},
		translationsOK:   map[string]*int64{},
		translationsFail: map[string]*int64{},
		startedAt:        time.Now(),
	}
}

// countHTTP 记录一次 HTTP 请求（按路径标签聚合计数）。
// 参数 path: 请求路径；无返回。并发安全（写锁 + 原子递增）。
func (m *Metrics) countHTTP(path string) {
	if m == nil {
		return
	}
	// 惰性初始化该路径的计数器（加写锁，避免 concurrent map writes 崩溃）
	m.mu.Lock()
	v, ok := m.httpReqs[path]
	if !ok {
		v = new(int64)
		m.httpReqs[path] = v
	}
	m.mu.Unlock()
	atomic.AddInt64(v, 1)
}

// countTranslate 记录一次翻译结果（按 kind 与成功/失败分别计数）。
// 参数 kind: 翻译类型(text/file/openapi/ticket)；ok: 是否成功。无返回。
// observeHTTP 计数 + 时延采样（withMetrics 每请求调用）。
func (m *Metrics) observeHTTP(path string, durMs float64) {
	m.countHTTP(path)
	if m == nil {
		return
	}
	m.mu.Lock()
	m.durRing[m.durPos] = durMs
	m.durPos = (m.durPos + 1) % len(m.durRing)
	if m.durCount < len(m.durRing) {
		m.durCount++
	}
	m.mu.Unlock()
}

// P99 最近样本窗口的 P99 时延（ms；无样本返回 0）。
func (m *Metrics) P99() float64 {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	vals := make([]float64, 0, m.durCount)
	vals = append(vals, m.durRing[:m.durCount]...)
	m.mu.RUnlock()
	if len(vals) == 0 {
		return 0
	}
	sort.Float64s(vals)
	i := int(float64(len(vals)-1) * 0.99)
	return vals[i]
}

// TranslationsTotals 翻译成功/失败累计总数（SLO 增量采样用）。
func (m *Metrics) TranslationsTotals() (int64, int64) {
	if m == nil {
		return 0, 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var ok, fail int64
	for _, v := range m.translationsOK {
		ok += atomic.LoadInt64(v)
	}
	for _, v := range m.translationsFail {
		fail += atomic.LoadInt64(v)
	}
	return ok, fail
}

// countTranslate 按调用类别累计翻译请求计数（成功/失败分桶，nil 安全）。
func (m *Metrics) countTranslate(kind string, ok bool) {
	if m == nil {
		return
	}
	// 加写锁防 map 并发写；计数仍用原子递增
	m.mu.Lock()
	var v *int64
	var m2 map[string]*int64
	// 按结果选择成功或失败计数映射
	if ok {
		m2 = m.translationsOK
	} else {
		m2 = m.translationsFail
	}
	v, ok2 := m2[kind]
	if !ok2 {
		v = new(int64)
		m2[kind] = v
	}
	m.mu.Unlock()
	atomic.AddInt64(v, 1)
}

// addUsage 累加计量 token（成本核算口径，与计费计量联动）。
// 参数 tokens: 本次用量 token 数（<=0 忽略）。无返回。
func (m *Metrics) addUsage(tokens int64) {
	if m == nil || tokens <= 0 {
		return
	}
	atomic.AddInt64(&m.usageTokens, tokens)
}

// metricsText 生成 Prometheus 文本格式指标快照（供 /metrics 导出）。
// 返回: Prometheus 文本格式的指标字符串；metrics 未初始化时返回空串。
func (s *Server) metricsText() string {
	var sb strings.Builder
	now := time.Now()
	m := s.metrics
	if m == nil {
		return ""
	}
	// 版本与启动信息（固定 gauge）
	sb.WriteString("# HELP translator_info 版本与启动信息\n")
	sb.WriteString("# TYPE translator_info gauge\n")
	sb.WriteString(fmt.Sprintf("translator_info{version=\"2.0.0-go\"} 1\n"))
	sb.WriteString(fmt.Sprintf("# HELP translator_uptime_seconds 服务运行秒数\n# TYPE translator_uptime_seconds gauge\ntranslator_uptime_seconds %d\n", int(now.Sub(m.startedAt).Seconds())))

	// 运行时指标：goroutine 数（便宜，保持实时）；堆两档与平台规模在**昂贵段快照**里（P2⑥）
	sb.WriteString("# HELP go_goroutines 当前 goroutine 数\n# TYPE go_goroutines gauge\n")
	sb.WriteString(fmt.Sprintf("go_goroutines %d\n", runtime.NumGoroutine()))
	sb.WriteString(s.expensiveScaleSegment())

	// HTTP 请求：按路径排序输出，保证指标文本稳定
	// ★ 死锁修复（2026-08-26 冒烟暴露）：原实现 L131 与 L143 两次 RLock、仅一次
	//   RUnlock——每次导出净泄漏一把读锁，此后 countHTTP 的写锁永久排队，
	//   整个 HTTP 服务假死（Prometheus 首次抓取即引爆）。现合并为单次配对加解锁。
	m.mu.RLock()
	paths := make([]string, 0, len(m.httpReqs))
	for p := range m.httpReqs {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		sb.WriteString(fmt.Sprintf("translator_http_requests_total{path=%q} %d\n", p, atomic.LoadInt64(m.httpReqs[p])))
	}

	// 翻译计数：合并成功/失败 key 集合，按 kind + result 输出
	sb.WriteString("# HELP translator_translations_total 翻译调用总数\n# TYPE translator_translations_total counter\n")
	kinds := map[string]bool{}
	// 汇总成功与失败计数中的全部翻译种类，去重
	for k := range m.translationsOK {
		kinds[k] = true
	}
	for k := range m.translationsFail {
		kinds[k] = true
	}
	kindList := make([]string, 0, len(kinds))
	// 收集去重后的种类列表，便于后续排序输出
	for k := range kinds {
		kindList = append(kindList, k)
	}
	sort.Strings(kindList)
	for _, k := range kindList {
		okN := int64(0)
		if v, ok := m.translationsOK[k]; ok {
			okN = atomic.LoadInt64(v)
		}
		failN := int64(0)
		if v, ok := m.translationsFail[k]; ok {
			failN = atomic.LoadInt64(v)
		}
		sb.WriteString(fmt.Sprintf("translator_translations_total{kind=%q,result=\"ok\"} %d\n", k, okN))
		sb.WriteString(fmt.Sprintf("translator_translations_total{kind=%q,result=\"fail\"} %d\n", k, failN))
	}
	m.mu.RUnlock()

	// 计量 token：累计计量量（成本口径）
	sb.WriteString("# HELP translator_usage_tokens_total 累计计量 token（成本口径）\n# TYPE translator_usage_tokens_total counter\n")
	sb.WriteString(fmt.Sprintf("translator_usage_tokens_total %d\n", atomic.LoadInt64(&m.usageTokens)))

	// LLM 健康：主模型熔断状态与错误率（引擎可用时输出）
	if s.Engine != nil {
		open := 0
		if s.Engine.BreakerOpen() {
			open = 1
		}
		sb.WriteString("# HELP translator_llm_breaker_open 主模型熔断状态（1=熔断中）\n# TYPE translator_llm_breaker_open gauge\n")
		sb.WriteString(fmt.Sprintf("translator_llm_breaker_open %d\n", open))
		sb.WriteString("# HELP translator_llm_error_rate LLM 调用窗口错误率(0~1)\n# TYPE translator_llm_error_rate gauge\n")
		sb.WriteString(fmt.Sprintf("translator_llm_error_rate %v\n", s.Engine.ErrorRate()))

		// ★ 工单150 §七 E1：429 自适应调速累计观测。
		//   429 是突发型，单条日志会被采样丢掉；只有累计量能在「限流开始变多」那天被看板看见。
		//   只出总数，不出端点/模型/Key（域内细节留在日志里按 trace_id 追）。
		st := engine.AdaptiveStats()
		sb.WriteString("# HELP translator_adaptive_rate_limited_total 429 触发的乘性减次数\n# TYPE translator_adaptive_rate_limited_total counter\n")
		sb.WriteString(fmt.Sprintf("translator_adaptive_rate_limited_total %d\n", st.RateLimited))
		sb.WriteString("# HELP translator_adaptive_wait_ms_total 按域调速真等待毫秒累计\n# TYPE translator_adaptive_wait_ms_total counter\n")
		sb.WriteString(fmt.Sprintf("translator_adaptive_wait_ms_total %d\n", st.WaitMs))
		sb.WriteString("# HELP translator_adaptive_wait_total 按域调速真等待次数\n# TYPE translator_adaptive_wait_total counter\n")
		sb.WriteString(fmt.Sprintf("translator_adaptive_wait_total %d\n", st.WaitCount))
		// ★ 方案 A5/L4（2026-12-13）：当前有状态的域数（瞬时 gauge，出的是计数不是域内细节）。
		sb.WriteString("# HELP translator_adaptive_domains 当前有状态的调速域数\n# TYPE translator_adaptive_domains gauge\n")
		sb.WriteString(fmt.Sprintf("translator_adaptive_domains %d\n", st.Domains))
		// ★ 方案 L4：401/403 凭证失效累计次数（不调速，只观测——这是"Key 死了"的看板读数）。
		sb.WriteString("# HELP translator_adaptive_auth_failures_total 凭证失效(401/403)观测次数（不调速）\n# TYPE translator_adaptive_auth_failures_total counter\n")
		sb.WriteString(fmt.Sprintf("translator_adaptive_auth_failures_total %d\n", st.AuthFailures))
		// ★ 方案 C：TPM 预算拦截次数（声明了 tpm 且窗口内超额时不发请求）。
		sb.WriteString("# HELP translator_adaptive_tpm_blocked_total TPM 预算拦截次数\n# TYPE translator_adaptive_tpm_blocked_total counter\n")
		sb.WriteString(fmt.Sprintf("translator_adaptive_tpm_blocked_total %d\n", st.TpmBlocked))
	}

	// ★ B1（2026-09-19 流式与性能增强方案）：prompt 缓存命中 + 流式 TTFT 观测。
	//   积分口径红线——cached_tokens 属内部成本信号，只出现在 /metrics（监控侧），
	//   严禁进用户面页面与公开接口响应；B4 前缀重组的收益验证全靠这组序列。
	obs := llm.Observability()
	sb.WriteString("# HELP translator_llm_prompt_tokens_total chat 累计输入 token（缓存命中率分母）\n# TYPE translator_llm_prompt_tokens_total counter\n")
	sb.WriteString(fmt.Sprintf("translator_llm_prompt_tokens_total %d\n", obs.PromptTokens))
	sb.WriteString("# HELP translator_llm_cached_tokens_total chat 累计命中 prompt 缓存的输入 token\n# TYPE translator_llm_cached_tokens_total counter\n")
	sb.WriteString(fmt.Sprintf("translator_llm_cached_tokens_total %d\n", obs.CachedTokens))
	sb.WriteString("# HELP translator_llm_cache_hit_rate prompt 缓存命中率（0~1，进程累计口径）\n# TYPE translator_llm_cache_hit_rate gauge\n")
	sb.WriteString(fmt.Sprintf("translator_llm_cache_hit_rate %v\n", obs.CacheRate))
	sb.WriteString("# HELP translator_llm_stream_calls_total 流式调用完成数（usage 可信）\n# TYPE translator_llm_stream_calls_total counter\n")
	sb.WriteString(fmt.Sprintf("translator_llm_stream_calls_total %d\n", obs.StreamCalls))
	sb.WriteString("# HELP translator_llm_stream_ttft_avg_ms 流式平均首 token 延迟（ms，请求发出→首个非空 delta）\n# TYPE translator_llm_stream_ttft_avg_ms gauge\n")
	sb.WriteString(fmt.Sprintf("translator_llm_stream_ttft_avg_ms %.1f\n", obs.StreamTtftAvgMs))
	// ★ N-01（2026-10-25 补腿）：单次 prompt 超阈值的调用数——与 llm 侧那条
	//   llm_prompt_token_over_threshold 的 WARN 同源（同一个判定点、同一个计数器）。
	//   这条序列的存在理由：文化规则块／术语表膨胀是**渐进**的，单条日志会被采样丢掉，
	//   只有计数能在「成本开始失控」那天被看板看见；同样只出监控侧，不进客户面。
	sb.WriteString("# HELP translator_llm_prompt_over_threshold_total 单次 prompt token 超阈值（默认 8000，env LLM_PROMPT_TOKEN_WARN_THRESHOLD 可调）的调用数\n# TYPE translator_llm_prompt_over_threshold_total counter\n")
	sb.WriteString(fmt.Sprintf("translator_llm_prompt_over_threshold_total %d\n", obs.PromptLargeCalls))
	// ★ 2026-12-04 D1：流式调用累计思考字符数（只记长度，不含内容）。
	//   这条序列存在的理由：思考段（reasoning_content）绝不进正文与 delta，但"它到底有多长"
	//   是判断「预算是不是被思考吃掉」的唯一读数——没有它，`finish_reason=length` 那一族
	//   只能靠猜（现网实测 2048 预算下 4567 字符思考 → 正文只剩 156）。只出监控侧，不进客户面。
	sb.WriteString("# HELP translator_llm_reasoning_chars_total 流式调用累计思考字符数（只记长度，不含内容；D1）\n# TYPE translator_llm_reasoning_chars_total counter\n")
	sb.WriteString(fmt.Sprintf("translator_llm_reasoning_chars_total %d\n", obs.ReasoningChars))

	// 子进程监控指标（fileproc 包收集）
	procSnap := fileproc.GetProcMetrics().Snapshot()
	sb.WriteString("# HELP translator_fileproc_starts_total 子进程启动总数\n# TYPE translator_fileproc_starts_total counter\n")
	sb.WriteString(fmt.Sprintf("translator_fileproc_starts_total %d\n", procSnap.Starts))
	sb.WriteString("# HELP translator_fileproc_success_total 子进程成功完成总数\n# TYPE translator_fileproc_success_total counter\n")
	sb.WriteString(fmt.Sprintf("translator_fileproc_success_total %d\n", procSnap.Success))
	sb.WriteString("# HELP translator_fileproc_failures_total 子进程失败总数（非超时）\n# TYPE translator_fileproc_failures_total counter\n")
	sb.WriteString(fmt.Sprintf("translator_fileproc_failures_total %d\n", procSnap.Failures))
	sb.WriteString("# HELP translator_fileproc_timeouts_total 子进程超时总数\n# TYPE translator_fileproc_timeouts_total counter\n")
	sb.WriteString(fmt.Sprintf("translator_fileproc_timeouts_total %d\n", procSnap.Timeouts))
	sb.WriteString("# HELP translator_fileproc_sigkills_total 子进程 SIGKILL 总数\n# TYPE translator_fileproc_sigkills_total counter\n")
	sb.WriteString(fmt.Sprintf("translator_fileproc_sigkills_total %d\n", procSnap.Sigkills))
	sb.WriteString("# HELP translator_fileproc_running 当前运行中的子进程数\n# TYPE translator_fileproc_running gauge\n")
	sb.WriteString(fmt.Sprintf("translator_fileproc_running %d\n", procSnap.Running))
	sb.WriteString("# HELP translator_fileproc_queue_waits_total 队列等待次数（超过2s）\n# TYPE translator_fileproc_queue_waits_total counter\n")
	sb.WriteString(fmt.Sprintf("translator_fileproc_queue_waits_total %d\n", procSnap.QueueWaits))
	sb.WriteString("# HELP translator_fileproc_avg_duration_ms 子进程平均执行时间（毫秒）\n# TYPE translator_fileproc_avg_duration_ms gauge\n")
	sb.WriteString(fmt.Sprintf("translator_fileproc_avg_duration_ms %.2f\n", procSnap.AvgDurationMs))

	// ★ P0-4（2026-09-18）：模型退化输出观测计数（engine/postprocess 检出，清洗仍照常交付）
	sb.WriteString("# HELP translator_suspect_output_total 检出疑似模型退化输出总数（按目标语言）\n# TYPE translator_suspect_output_total counter\n")
	{
		sus := engine.SuspectOutputSnapshot()
		langs := make([]string, 0, len(sus))
		for l := range sus {
			langs = append(langs, l)
		}
		sort.Strings(langs)
		for _, l := range langs {
			sb.WriteString(fmt.Sprintf("translator_suspect_output_total{lang=%q} %d\n", l, sus[l]))
		}
	}

	// ★ 0AR 第 8 波（㊶）：译文脚本纯度腿的观测计数（按语种×动作）。
	// 有了这两档计数，"上游又在往译文里拼回译"才是一个问得出来的事实，而不是等客户截图。
	sb.WriteString("# HELP translator_translation_purity_total 译文脚本纯度腿动作总数（按语种×动作：review_rejected/review_batch_rejected/tail_stripped/prompt_echo_stripped）\n# TYPE translator_translation_purity_total counter\n")
	{
		pur := engine.PuritySnapshot()
		keys := make([]string, 0, len(pur))
		for k := range pur {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			l, action, ok := strings.Cut(k, "|")
			if !ok {
				continue
			}
			sb.WriteString(fmt.Sprintf("translator_translation_purity_total{lang=%q,action=%q} %d\n", l, action, pur[k]))
		}
	}

	// ★ P1-4（2026-09-18）：分布式锁异常累计次数——非 0 说明周期任务正在走「保守降级本进程执行」路径
	sb.WriteString("# HELP translator_distlock_errors_total Redis 分布式锁获取异常总数（调用方已降级本地执行）\n# TYPE translator_distlock_errors_total counter\n")
	sb.WriteString(fmt.Sprintf("translator_distlock_errors_total %d\n", distlock.ErrCount()))

	// ★ P1 防篡改可观测（2026-09-15）：审计写入失败累计——audit_logs 为普通表，
	// 写入失败若静默丢失则「谁改了数据无留痕」；计数暴露后 Prometheus 可对增长告警。
	sb.WriteString("# HELP translator_audit_write_failures_total 审计日志写入失败累计数（>0 且持续增长需排查 DB/磁盘）\n# TYPE translator_audit_write_failures_total counter\n")
	sb.WriteString(fmt.Sprintf("translator_audit_write_failures_total %d\n", store.AuditWriteFailures()))

	return sb.String()
}

// expensiveScaleSegment 组「昂贵段」文本（堆两档＋平台规模四档），TTL 快照窗口内直接吃缓存（P2⑥）。
// 单飞语义：scaleMu 罩住重算全程——并发抓取最坏让后到的那次排队等一轮查询，
// 不会两台监控同时各打一遍库；这条观测面本来就是低频腿，排队比放大便宜。
// 各档读失败只**省略该档**（与旧实现同口径：宁可少一档，不许凭空造假 0）。
func (s *Server) expensiveScaleSegment() string {
	ttl := metricsScaleTTL()
	if s.metrics == nil || ttl <= 0 {
		return s.buildScaleSegment() // 无采集器的测试服务器／排障档：现算，不写缓存
	}
	m := s.metrics
	m.scaleMu.Lock()
	defer m.scaleMu.Unlock()
	if time.Now().Before(m.scaleExpires) {
		return m.scaleText
	}
	seg := s.buildScaleSegment()
	m.scaleText = seg
	m.scaleExpires = time.Now().Add(ttl)
	return seg
}

// buildScaleSegment 现算昂贵段本体（ReadMemStats 的 STW 与四条聚合 SQL 都只在这一条腿上发生）。
// 规模腿从旧实现的「List＋每租户一次 GetBalance（每次还带 EnsureBalance 的 INSERT）」
// 收敛成**两条聚合 SQL**：只读观测面把抓取器当写库打是 P2⑥ 的取证本体；
// 余额合计口径相应从「启用租户逐个求和」变为「balance_accounts 全表求和」——
// 对 gauge 观测语义等价（停用户行的余额本来就该计入平台负债），并在下方注释钉死。
func (s *Server) buildScaleSegment() string {
	var sb strings.Builder
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	sb.WriteString("# HELP go_heap_bytes Go 堆内存字节\n# TYPE go_heap_bytes gauge\n")
	sb.WriteString(fmt.Sprintf("go_heap_bytes %d\n", mem.HeapAlloc))
	sb.WriteString("# HELP go_alloc_bytes 累计分配字节\n# TYPE go_alloc_bytes counter\n")
	sb.WriteString(fmt.Sprintf("go_alloc_bytes %d\n", mem.TotalAlloc))

	if s.Store != nil {
		// 启用租户数（聚合 COUNT，不再 List 全表遍历）
		var active int
		if err := db.QueryRow(s.Store.DB(), db.CurrentDialect(),
			"SELECT COUNT(*) FROM tenants WHERE status='active'").Scan(&active); err == nil {
			sb.WriteString("# HELP translator_tenants_active 启用租户数\n# TYPE translator_tenants_active gauge\n")
			sb.WriteString(fmt.Sprintf("translator_tenants_active %d\n", active))
		}
		// 平台余额合计（全表 SUM；缺行的租户余额记 0，与旧实现「EnsureBalance 补 0 再读」同值）
		var totalBalance int64
		if err := db.QueryRow(s.Store.DB(), db.CurrentDialect(),
			"SELECT COALESCE(SUM(balance),0) FROM balance_accounts").Scan(&totalBalance); err == nil {
			sb.WriteString("# HELP translator_balance_tokens_total 平台余额总 token\n# TYPE translator_balance_tokens_total gauge\n")
			sb.WriteString(fmt.Sprintf("translator_balance_tokens_total %d\n", totalBalance))
		}
		// 知识库条目总数（全平台汇总）
		if s.DB != nil {
			if total, _, _, err := s.DB.Stats(0); err == nil {
				sb.WriteString("# HELP translator_kb_entries_total 知识库条目总数\n# TYPE translator_kb_entries_total gauge\n")
				sb.WriteString(fmt.Sprintf("translator_kb_entries_total %d\n", total))
			}
		}
		// ★ P2-7（2026-09-18）：队列积压深度——jobs 表 queued 态计数，供告警规则判断
		// worker 全忙/卡死导致的排队长尾（此前只有熔断/错误率，积压不可见）。
		var queued int
		if err := db.QueryRow(s.Store.DB(), db.CurrentDialect(),
			"SELECT COUNT(*) FROM jobs WHERE status='queued'").Scan(&queued); err == nil {
			sb.WriteString("# HELP translator_jobs_queued 排队中的任务数（持续升高说明 worker 不足或卡死）\n# TYPE translator_jobs_queued gauge\n")
			sb.WriteString(fmt.Sprintf("translator_jobs_queued %d\n", queued))
		}
	}
	return sb.String()
}

// metricsToken 惰性读取 METRICS_TOKEN（评审整改 D1）：非空时 /metrics 要求
// Authorization: Bearer <token>——生产经 Caddy 公网暴露的指标端点不再裸奔；
// 未配置时保持无鉴权（本地开发/内网抓取友好）。
var (
	metricsTokenOnce sync.Once
	metricsTokenVal  string
)

// metricsToken 惰性读取 METRICS_TOKEN 环境变量（仅解析一次）。
func metricsToken() string {
	metricsTokenOnce.Do(func() { metricsTokenVal = strings.TrimSpace(os.Getenv("METRICS_TOKEN")) })
	return metricsTokenVal
}

// handleMetrics 导出 Prometheus 指标接口（/metrics）。
// 安全默认：未配置 METRICS_TOKEN 时直接 401 关闭（杜绝默认公开泄露租户活跃度）；
// 本地开发可显式设 METRICS_PUBLIC=1 重新放开无鉴权。配置 METRICS_TOKEN 后需 Bearer 鉴权。
func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if tok := metricsToken(); tok != "" {
		h := r.Header.Get("Authorization")
		if h != "Bearer "+tok {
			writeJSON(w, 401, map[string]string{"error": "未授权"})
			return
		}
	} else if os.Getenv("METRICS_PUBLIC") != "1" {
		writeJSON(w, 401, map[string]string{"error": "METRICS_TOKEN 未配置，/metrics 已关闭；本地开发请设 METRICS_PUBLIC=1"})
		return
	}
	// 输出 Prometheus 文本格式（指定版本 0.0.4）
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(s.metricsText()))
}

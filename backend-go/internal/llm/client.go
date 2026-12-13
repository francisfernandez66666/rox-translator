// ============ 本文件职责中文说明 ============
// LLM 客户端：OpenAI 兼容 chat/completions 与智谱 embedding-2 嵌入调用。
// 核心能力（2026-08-26 评审整改 R1/R6/R7）：
//   - 三路独立信号量：chat 后台槽（LLM_CHAT_CONCURRENT，默认 2）+ 交互保留槽（1，
//     仅带 Interactive 标记的请求可抢占，保证前台划译级请求不被批任务饿死）
//   - embed 槽（LLM_EMBED_CONCURRENT，默认 6）——Chat 与 Embed 分属两家供应商、
//     账号限额互不相干，此前共用一个 3 槽信号量是文件并翻卡顿的首要根因；
//   - 排队观测：任一信号量等待 >1s 打 [llm-queue] 日志；
//   - 调用级 context 超时 + transport 层响应头/握手超时兜底（整改 D3）、
//     429 触发降级模型重试、嵌入向量 L2 归一化。
//
// =============================================
package llm

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"translator/internal/config"
	"translator/internal/infra/concurrency"
	"translator/internal/infra/redis"
	"translator/internal/observability"
)

// DefaultChatConcurrent chat 后台默认并发槽；DefaultEmbedConcurrent embed 默认并发槽。
const (
	DefaultChatConcurrent  = 2 // 交互另有 1 个保留槽，总 chat 上限=3（与历史口径一致）
	DefaultEmbedConcurrent = 6
	// ★ 文件/后台批任务专用并发池（整改：大文件翻译高并发曾打满共享交互信号量，
	//   拖垮全站）。与交互池彻底隔离。容量需匹配主机规格——过大会把小规格 VM 的
	//   CPU/网络/磁盘打满，反而让全站（含即时翻译与健康检查）无响应。默认取保守值，
	//   大规格主机可用 LLM_FILE_CHAT_CONCURRENT / LLM_FILE_EMBED_CONCURRENT 调大。
	DefaultFileChatConcurrent  = 6
	DefaultFileEmbedConcurrent = 12
)

// Client LLM 客户端
type Client struct {
	cfg   *config.Config // 全局配置（模型/温度等参数来源）
	http  *http.Client   // HTTP 客户端（含代理与全局超时）
	proxy *url.URL       // 代理地址（PROXY_URL/HTTPS_PROXY/HTTP_PROXY 环境变量解析结果）

	// ★ 三路独立信号量（评审整改 R1/R6）：超过容量的调用排队等待，不无限叠加。
	//   chatSem：后台批任务共用（Redis 全局上限，未启用则进程内）；
	//   chatFast：交互保留槽（进程内，容量 1，批任务不可占用）；
	//   embSem：嵌入调用独立池（智谱侧额度与 SiliconFlow 无关）。
	// 阶段二：后台/文件/embed 池经 concurrency.Semaphore 实现——Redis 启用时跨实例共享上限，
	// 未启用 Redis 自动降级为进程内 channel（单实例行为不变）。
	chatSem  concurrency.Semaphore
	chatFast concurrency.Semaphore
	embSem   concurrency.Semaphore

	// ★ 文件/后台批任务专用信号量（与交互池隔离，避免大文件翻译饿死交互请求）。
	fileChatSem concurrency.Semaphore
	fileEmbSem  concurrency.Semaphore

	// 知识库 Embed 阶段覆盖（stage_models.kb_embed；空=用全局 Embed 配置）。
	// ★ R7：读改一律持锁——引擎每请求都可能调用 SetEmbedOverride，裸写字段是数据竞争。
	embedMu                         sync.Mutex
	embedBase, embedKey, embedModel string

	// OnUsage 实时计费钩子：每次 LLM 调用产生真实 token 用量后回调（边工作边计费）。
	// 返回 error（如余额不足）时，本次 LLM 调用向上返回该错误，从而中止翻译，
	// 防止「后置计费」被取消/断开绕过（白嫖）。nil 表示不启用实时计费（仅归集用量）。
	OnUsage func(ctx context.Context, model string, prompt, completion int64) error

	// ★ H2 双轨约束解码：true 表示当前路由供应商声明支持术语约束扩展
	//   （x_term_constraints / guided 类），CallChat/StreamChat 会随请求注入。
	//   由 main.go 按 model_routes 的 supports_constraints 一致性统一设定；
	//   不支持时引擎自然降级为 H1 事后强制闭环。
	SupportsConstraints bool

	// inflight 当前在途 LLM 调用数（观测用，原子计数）
	inflight atomic.Int64
}

// SetEmbedOverride 设置知识库 Embed 阶段覆盖端点（stage_models.kb_embed，超管维护）。
func (c *Client) SetEmbedOverride(base, key, model string) {
	c.embedMu.Lock()
	defer c.embedMu.Unlock()
	c.embedBase, c.embedKey, c.embedModel = base, key, model
}

// embedOverride 快照读取（持锁拷贝，消除竞态）。
func (c *Client) embedOverride() (base, key, model string) {
	c.embedMu.Lock()
	defer c.embedMu.Unlock()
	return c.embedBase, c.embedKey, c.embedModel
}

// embedOverrideCtxKey 请求级 Embed 覆盖端点键（整改 R3：消除全局可变状态的跨请求污染）。
// 此前的全局 SetEmbedOverride 会被并发请求 last-writer-wins 串味，导致本请求无 kb_embed 阶段
// 配置却误用其他请求的 Embed 模型；改为经 ctx 透传后，覆盖仅对当前请求生效。
type embedOverrideCtxKey struct{}

// WithEmbedOverride 把 kb_embed 阶段覆盖端点注入 ctx（仅对当前请求生效）。
// 参数：ctx=上下文，base/key/model=覆盖的 Embed 端点。
func WithEmbedOverride(ctx context.Context, base, key, model string) context.Context {
	return context.WithValue(ctx, embedOverrideCtxKey{}, [3]string{base, key, model})
}

// embedOverrideFromCtx 读取请求级 Embed 覆盖；未设置返回 ok=false。
func embedOverrideFromCtx(ctx context.Context) (base, key, model string, ok bool) {
	if v, yes := ctx.Value(embedOverrideCtxKey{}).([3]string); yes {
		return v[0], v[1], v[2], true
	}
	return "", "", "", false
}

// Inflight 当前在途 LLM 调用数（/status 与排障观测用）。
func (c *Client) Inflight() int64 { return c.inflight.Load() }

// envInt 读整型环境变量（非法或缺省返回 def）。
func envInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// NewClient 构造函数：初始化并返回实例。
func NewClient(cfg *config.Config) *Client {
	tr := &http.Transport{
		// ★ 禁用 HTTP/2：siliconflow 偶发 h2 流挂起（roundTrip 2min+ 无响应），
		//   HTTP/1.1 下未观测到该问题；同时缩短整体超时快速失败。
		TLSClientConfig:       &tls.Config{NextProtos: []string{"http/1.1"}},
		ForceAttemptHTTP2:     false,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second, // 响应头兜底（体级超时仍由各调用 ctx 控制）
		IdleConnTimeout:       90 * time.Second,
	}
	if p := getenvAny("PROXY_URL", "HTTPS_PROXY", "HTTP_PROXY"); p != "" {
		// 配置 HTTP 代理（用于公司内网/受限网络访问 LLM API）
		if u, err := url.Parse(p); err == nil {
			tr.Proxy = http.ProxyURL(u)
		}
	}
	return &Client{
		cfg: cfg,
		// ★ 整改 D3：移除 Client 级全局 45s Timeout——它会先于调用方 ctx（120s）触发，
		//   使长输出（maxTokens=8192 全量重翻/大块批量）在慢供应商下被伪超时→降级链
		//   双倍调用双倍计费。挂起防护改由 Transport 层（响应头 60s/握手 15s/空闲回收）
		//   + 各调用点 context.WithTimeout 分级承担。
		http: &http.Client{Transport: tr},
		// ★ 三路信号量容量可经环境变量调整（评审整改 R1）；阶段二：Redis 启用时跨实例共享上限。
		//   chatFast 保留槽固定进程内容量 1（交互 QoS 本地优先，不被全局容量稀释）。
		chatSem:  concurrency.New("sem:llm:chat", envInt("LLM_CHAT_CONCURRENT", DefaultChatConcurrent), redis.Get()),
		chatFast: concurrency.New("", 1, nil), // 恒进程内
		embSem:   concurrency.New("sem:llm:embed", envInt("LLM_EMBED_CONCURRENT", DefaultEmbedConcurrent), redis.Get()),
		// ★ 文件/后台批任务专用池（容量可经环境变量调整）
		fileChatSem: concurrency.New("sem:llm:filechat", envInt("LLM_FILE_CHAT_CONCURRENT", DefaultFileChatConcurrent), redis.Get()),
		fileEmbSem:  concurrency.New("sem:llm:fileembed", envInt("LLM_FILE_EMBED_CONCURRENT", DefaultFileEmbedConcurrent), redis.Get()),
	}
}

// ============ 交互标记（QoS 保留槽判定，评审整改 R6） ============

// interactiveKey ctx 存取键：交互式请求（前台 /api/chat* 与 OpenAPI 同步短文翻译）置位，
// 使 doChat 可抢占 chatFast 保留槽，不被后台批量任务排队饿死。
type interactiveKey struct{}

// WithInteractive 标记本次请求为交互式（QoS 保留槽资格）。ctx 值随引擎内部包装链透传。
func WithInteractive(ctx context.Context) context.Context {
	return context.WithValue(ctx, interactiveKey{}, true)
}

// isInteractive 读取交互标记。
func isInteractive(ctx context.Context) bool {
	v, _ := ctx.Value(interactiveKey{}).(bool)
	return v
}

// InteractiveFromContext 导出读点（engine 按链分预算用；交互链对首字延迟敏感）。
func InteractiveFromContext(ctx context.Context) bool { return isInteractive(ctx) }

// fileModeKey ctx 存取键：文件/后台批任务（大文档翻译、批量模型补漏等）置位后，
// doChat/embedChunk 改用「文件专用信号量池」（容量更大、与交互池隔离），
// ★ 避免长文档高并发打满共享交互信号量、饿死前台即时翻译、乃至拖垮全站。
type fileModeKey struct{}

// WithFileMode 标记本次请求走文件/后台批任务专用信号量池。
func WithFileMode(ctx context.Context) context.Context {
	return context.WithValue(ctx, fileModeKey{}, true)
}

// WithoutFileMode 让**这一次调用**不占用文件/后台批任务专用池（影子覆盖 fileModeKey）。
//
// ★ 2026-10-29 现网实证（第三次归因，前两次都错在"以为请求发出去了"）：
// ③（ocr_fix）跑在文件工单内部，于是继承了 `WithFileMode` ⇒ 它排在 `fileChatSem`（cap 6）后面，
// 而图片件自己那一批翻译正好把这个池占满（实测 `[llm-queue] kind=fileChat waited=18.17s inflight=6`）。
// 15 秒的单次预算**在队列里就耗光**，请求根本没到模型——日志上却与"模型太慢"同形（都是 timeout）。
// 表现：`calls:3, tokens:0, latency_ms:44999`，且关掉思维链、换模型、抬超时**全都不动**。
// 它不是"后台批任务"，而是用户正在等的同步判定 ⇒ 走交互通道（保留槽＋后台槽双通道）。
//
// 为什么用"影子覆盖"而不是新造一套 ctx 树：`context.WithValue` 后写的同名键优先，
// 于是本函数只在**这一支**上把标记翻成 false，调用方那棵树一个字不动（同一个工单的翻译腿照旧走文件池）。
func WithoutFileMode(ctx context.Context) context.Context {
	if !isFileMode(ctx) {
		return ctx
	}
	return context.WithValue(ctx, fileModeKey{}, false)
}

// isFileMode 读取文件模式标记。
func isFileMode(ctx context.Context) bool {
	v, _ := ctx.Value(fileModeKey{}).(bool)
	return v
}

// acquireWaitTimeout 信号量获牌等待上限（LLM_ACQUIRE_TIMEOUT_SEC，默认 90s）。
// ★ 防死锁整改：文件翻译等大并发场景会把全局 chatSem/embSem 打满，若无上限，
//
//	等待方在无 deadline 的 ctx 下会永久阻塞（持一锁等另一锁的循环等待），拖垮整个
//	worker 池乃至全站。加此上限后，久等不到即报错返回，由上层降级/重试，绝不会卡死。
func acquireWaitTimeout() time.Duration {
	if v := strings.TrimSpace(os.Getenv("LLM_ACQUIRE_TIMEOUT_SEC")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return 90 * time.Second
}

// acquireChat 获取 chat 并发名额：交互请求可使用后台槽+保留槽（先试后台、再双通道竞争），
// 后台任务只能使用后台槽。文件/后台批任务（isFileMode）使用独立的大容量文件池，
// 与交互池彻底隔离。等待超过 1s 打观测日志（评审整改 R7）。
// 返回 (释放函数, 错误)；ctx 取消或等待超时时排队中的调用立即返回错误（防永久阻塞）。
// 阶段二：后台/文件池为 concurrency.Semaphore（Redis 全局上限或进程内），保留槽恒进程内。
func (c *Client) acquireChat(ctx context.Context) (func(), error) {
	start := time.Now()
	// ★ 文件/后台批任务：走专用信号量池（容量更大，且与交互池隔离，避免饿死前台）。
	if isFileMode(ctx) {
		acqCtx, cancel := withAcqTimeout(ctx)
		defer cancel()
		rel, err := c.fileChatSem.Acquire(acqCtx)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("llm 文件翻译 chat 并发槽获取超时（请稍后重试）")
		}
		c.noteAcquired("fileChat", start)
		return rel, nil
	}
	if isInteractive(ctx) {
		// 非阻塞优先取后台槽（避免保留槽被无关紧要地占用）
		if rel, ok := c.chatSem.TryAcquire(); ok {
			c.noteAcquired("chat", start)
			return rel, nil
		}
	}
	// ★ 防死锁：以等待上限派生 ctx，避免无 deadline 的调用在信号量打满时永久卡死。
	//   交互请求可在「本地保留槽」与「全局后台槽」间二选一竞争，保证前台不饿死。
	if isInteractive(ctx) {
		acqCtx, cancel := withAcqTimeout(ctx)
		defer cancel()
		rel, err := concurrency.AcquireEither(acqCtx, c.chatFast, c.chatSem)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("llm chat 并发槽获取超时（信号量可能已耗尽，请稍后重试）")
		}
		c.noteAcquired("chat", start)
		return rel, nil
	}
	acqCtx, cancel := withAcqTimeout(ctx)
	defer cancel()
	rel, err := c.chatSem.Acquire(acqCtx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("llm chat 并发槽获取超时（信号量可能已耗尽，请稍后重试）")
	}
	c.noteAcquired("chat", start)
	return rel, nil
}

// acquireEmbed 获取 embed 并发名额（独立池，不与 chat 抢占）。
// 文件/后台批任务走专用文件池（容量更大、与交互池隔离）。同样带等待上限，
// 避免嵌入调用在信号量打满时永久阻塞。
func (c *Client) acquireEmbed(ctx context.Context) (func(), error) {
	start := time.Now()
	if isFileMode(ctx) {
		acqCtx, cancel := withAcqTimeout(ctx)
		defer cancel()
		rel, err := c.fileEmbSem.Acquire(acqCtx)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("llm 文件翻译 embed 并发槽获取超时（请稍后重试）")
		}
		c.noteAcquired("fileEmbed", start)
		return rel, nil
	}
	acqCtx, cancel := withAcqTimeout(ctx)
	defer cancel()
	rel, err := c.embSem.Acquire(acqCtx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("llm embed 并发槽获取超时（信号量可能已耗尽，请稍后重试）")
	}
	c.noteAcquired("embed", start)
	return rel, nil
}

// withAcqTimeout 派生带等待上限的 ctx（防永久阻塞，见 acquireWaitTimeout），返回 cancel 由调用方 defer 释放。
func withAcqTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, acquireWaitTimeout())
}

// noteAcquired 记录在途数并按需输出排队观测日志。
func (c *Client) noteAcquired(kind string, start time.Time) {
	c.inflight.Add(1)
	if d := time.Since(start); d > time.Second {
		log.Printf("[llm-queue] kind=%s waited=%s inflight=%d", kind, d.Round(10*time.Millisecond), c.inflight.Load())
	}
}

// getenvAny 依次读取多个环境变量，返回首个非空值。
// 参数：keys=环境变量名列表；返回首个非空环境变量值（全空返回 ""）。
func getenvAny(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(lookupEnv(k)); v != "" {
			return v
		}
	}
	return ""
}

// ChatResponse OpenAI 兼容响应
type ChatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"` // 模型返回的文本内容
			// ★ 2026-12-04 D1（思考隔离第一道：类型隔离）：
			//   推理系网关（DeepSeek-R1 / GLM-Z1 / 部分 OpenAI 兼容代理）把思维链放在
			//   `reasoning_content`，与 `content` 是**两个字段**。
			//   任何代码路径都不得把两者相加——相加的后果不是报错，而是客户拿到
			//   "先吐一大段思考再给译文"的产物，且计费与内容双双失真。
			//   这一字段当前只用于**观测与计费**（见 Usage.CompletionTokensDetails），
			//   **禁止**把它拼进 Content（锁＝llm_reasoning_isolation_gate_test.go）。
			ReasoningContent string `json:"reasoning_content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"` // 结束原因（如 stop / length）
	} `json:"choices"`
	Usage Usage `json:"usage"` // 本次调用真实 token 用量（OpenAI 兼容 usage 字段）
}

// Usage 单次 LLM 调用的真实 token 用量（按实际费用计费的数据来源）
type Usage struct {
	PromptTokens     int64 `json:"prompt_tokens"`     // 输入 token 数
	CompletionTokens int64 `json:"completion_tokens"` // 输出 token 数
	// ★ B1 缓存度量（2026-09-19）：OpenAI 兼容 usage.prompt_tokens_details.cached_tokens。
	//   仅进程内观测（/metrics），供应商不回传时保持 0；计费口径不变，仍按 prompt-completion 结算。
	PromptTokensDetails struct {
		CachedTokens int64 `json:"cached_tokens"` // 命中 prompt 缓存的输入 token 数
	} `json:"prompt_tokens_details"`
	// ★ 2026-12-04 D8（用户裁决 2「复核思考 token 由客户承担」）：
	//   OpenAI 系把思维链 token 单列在这里（`completion_tokens_details.reasoning_tokens`）。
	//   计费口径见 EffectiveCompletion：取 max(completion, reasoning)——
	//   主流供应商已把思考计入 completion（max 恒等、不会多收），
	//   若某家单列且不计入，max 正好把它补上。这个取法**只会让账单变多、不会变少**。
	CompletionTokensDetails struct {
		ReasoningTokens int64 `json:"reasoning_tokens"` // 思维链消耗的 token 数（供应商不回传时为 0）
	} `json:"completion_tokens_details"`
}

// EffectiveCompletion 返回本次调用应计费的输出 token 量。
//
// 口径（★ 2026-12-04 D8，用户裁决 2）：`max(completion_tokens, reasoning_tokens)`。
// 为什么不是相加：主流供应商的 `completion_tokens` **已经包含**思考 token，相加会重复计费；
// 为什么不是只取 completion：有的网关单列 reasoning 且不计入 completion，
// 只取 completion 会让"客户资料烧掉的思考"白送（裁决 2 明确由客户承担）。
// 为什么 max 是安全方向：两条分支下它都不小于真实用量，只会多收、不会少收。
func (u Usage) EffectiveCompletion() int64 {
	if u.CompletionTokensDetails.ReasoningTokens > u.CompletionTokens {
		return u.CompletionTokensDetails.ReasoningTokens
	}
	return u.CompletionTokens
}

// Total 返回输入+输出合计 token 数。
func (u Usage) Total() int64 { return u.PromptTokens + u.CompletionTokens }

// ============ ★ B1 LLM 观测面（prompt 缓存命中 + 流式首 token 延迟，2026-09-19） ============
// 进程级累计计数器，与计费链路（OnUsage/usage_ledger）解耦——只供 /metrics 导出，
// 用于观察 B4 前缀重组后缓存是否真实生效、以及流式 TTFT 的改善幅度。
// 红线：cached_tokens 属内部成本信号，一律不进用户面页面与公开接口响应（积分口径）。
var (
	obsPromptTokens atomic.Int64 // chat 累计输入 token（缓存命中率分母；embed 不计，保持口径纯净）
	obsCachedTokens atomic.Int64 // 其中命中 prompt 缓存的输入 token（分子）
	obsStreamCalls  atomic.Int64 // 完成且可信计费的流式调用次数
	obsTtftSumMs    atomic.Int64 // TTFT 样本毫秒合计
	obsTtftCnt      atomic.Int64 // TTFT 样本数（每调用 1 个：首个非空 delta）
	// ★ N-01（2026-10-25）：单次调用 prompt 超阈值的次数（/metrics 导出，配 WARN 日志一起看）。
	//   阈值判据看的是「这一次调用有多大」，不是「这单累计多大」——文化规则块／术语表膨胀
	//   这类问题只在单次调用维度现形，累计值会被大量正常小请求摊平。
	obsPromptLargeCalls atomic.Int64
	// ★ 2026-12-04 D1：流式思考字符数累计（只记长度，不记内容）。
	//   它的用途只有一个：回答"复核腿一枪到底烧了多少思考"——现网 39/39 条
	//   「复核模型改写腿不可用」而日志里看不出是"没吐字"还是"全吐在思考里"。
	//   **禁止**把这个值写进任何客户可见面（客户资料不进日志，AGENTS §21 同族）。
	obsReasoningChars atomic.Int64
)

// recordReviewReasoningChars 归集一次流式调用的思考字符数（只记长度，不记内容）。
// 参数 n: 本次调用累计的思考字符数（runes）。≤0 时什么都不做。
func recordReviewReasoningChars(n int64) {
	if n > 0 {
		obsReasoningChars.Add(n)
	}
}

// recordReviewReasoningReadout 每次带思考的调用打**一行**观测（方案 D1 的第三件：排障可读）。
//
// 为什么必须单独一行：`/metrics` 只有累计字符数，回答不了"这一枪烧了多少思考、正文剩多少、
// finish 是哪档、预算多大"——复核腿空产物时这四项缺一不可，否则排障又回到 `err="<nil>"`。
// 口径红线：只记**长度与档位**（reason_chars/out_chars/finish/budget/stream），
// 思考内容与译文内容一概不进日志（客户资料不落日志，AGENTS §19 族一）。
// 两路调用点（CallChat / StreamChat）共用这一个函数，禁止各写一行——两行口径迟早漂。
func recordReviewReasoningReadout(ctx context.Context, reasonChars, outChars int, finish string, budget int, stream bool) {
	if reasonChars <= 0 {
		return
	}
	observability.Info(ctx, "复核腿思考读数",
		"reason_chars", reasonChars, "out_chars", outChars,
		"finish", finish, "budget", budget, "stream", stream)
}

// DefaultPromptTokenWarnThreshold 单次调用 prompt token 告警阈值默认值（8,000）。
// 可用 env LLM_PROMPT_TOKEN_WARN_THRESHOLD 覆盖（≤0 视为未配置→默认）。
const DefaultPromptTokenWarnThreshold = 8000

// promptTokenWarnThreshold 现读阈值（每次调用现读，运维改 env 后重启即生效，不必重新构建）。
func promptTokenWarnThreshold() int {
	return envInt("LLM_PROMPT_TOKEN_WARN_THRESHOLD", DefaultPromptTokenWarnThreshold)
}

// LLMObservability /metrics 快照形状（字段全为内部观测口径）
type LLMObservability struct {
	PromptTokens    int64   // chat 累计输入 token
	CachedTokens    int64   // 累计命中缓存的输入 token
	CacheRate       float64 // 缓存命中率 0~1（无样本时 0）
	StreamCalls     int64   // 流式调用完成数
	StreamTtftAvgMs float64 // 平均首 token 延迟 ms（无样本时 0）
	TtftSamples     int64   // TTFT 样本数（子毫秒调用会记 0ms，样本数用于判断均值可信度）
	// PromptLargeCalls 单次 prompt 超阈值的调用数（N-01 成本失控监控腿；与上面各字段同属内部观测）。
	PromptLargeCalls int64
	// ReasoningChars 流式调用累计思考字符数（★ 2026-12-04 D1；只记长度，不含内容）。
	ReasoningChars int64
}

// Observability 取进程级 LLM 观测快照（api 层 /metrics 导出用）。
func Observability() LLMObservability {
	p, c, n := obsPromptTokens.Load(), obsCachedTokens.Load(), obsTtftCnt.Load()
	var rate, ttft float64
	if p > 0 {
		rate = float64(c) / float64(p)
	}
	if n > 0 {
		ttft = float64(obsTtftSumMs.Load()) / float64(n)
	}
	return LLMObservability{PromptTokens: p, CachedTokens: c, CacheRate: rate,
		StreamCalls: obsStreamCalls.Load(), StreamTtftAvgMs: ttft, TtftSamples: n,
		PromptLargeCalls: obsPromptLargeCalls.Load(), ReasoningChars: obsReasoningChars.Load()}
}

// recordChatUsageObs 归集一次 chat 调用（非流式/流式共用）的输入侧观测：prompt 与缓存命中量。
// 参数 ctx=调用上下文（日志带 trace_id，可直接定位到那一单），model=本轮实际使用的模型名，
// prompt/cached=供应商回传的真实输入 token 与缓存命中 token。
// ★ N-01（2026-10-25 补腿）：同一条咽喉上顺带判「单次 prompt 是否超阈值」——
// 超阈值只出 WARN + 计数器，**不拒发、不改计费**（阈值是成本信号，不是正确性判据；
// 把它做成拦截会把一次配置膨胀打成用户可见的翻译失败）。
// 这是唯一判定点：非流式与流式两条腿都走这里，再长出第三处调用＝同一件事两把尺子。
func recordChatUsageObs(ctx context.Context, model string, prompt, cached int64) {
	if prompt > 0 {
		obsPromptTokens.Add(prompt)
		if th := promptTokenWarnThreshold(); prompt > int64(th) {
			obsPromptLargeCalls.Add(1)
			observability.Warn(ctx, "llm_prompt_token_over_threshold",
				"model", model, "prompt_tokens", prompt, "threshold", th)
		}
	}
	if cached > 0 {
		obsCachedTokens.Add(cached)
	}
}

// ============ Token 用量收集器（ctx 传播，计费聚合用） ============

// UsageCollector 并发安全的 token 用量累计器：随 ctx 注入并自动传播到全部下游
// LLM 调用（初翻/校对/Judge/文化闸门/embedding），任务结束时一次性读取汇总值计费。
// 三类计数各管一件事，禁止混用：
//   - prompt/completion：**真实**消耗（供应商回吐的裸 token 数），用于内部成本核算与观测；
//   - billed：**对外计费口径**的 token 数（每次调用经 markup 均摊后的实收量，与 usage_ledger.quantity 逐笔同值）；
//   - freeBilled：**即时翻译免费档**本该收的对外计费口径量（与那一行 `usage_ledger.quantity` 逐笔同值，
//     但**没有**扣钱）。它是「等值积分」那一维的唯一现场读数，与 billed 是**两只不同的桶**。
//
// ★ F-49（〇-U 批 I-4，2026-09-26 UAT）：对外出参 points_used 此前由展示侧**再乘一次 markup**
// 折算，而 markup 的真实取值在租户策略/翻译模式里逐次解析（billing_api.ChargeUsageRealtime），
// 展示侧那份公式一旦漂移（默认值不同、忘了读模式因子），客户拿报文就对不上账。
// 现在把「实收多少」在扣费现场记进同一个收集器，出参只做透传——一条折算链，杜绝长期漂移。
//
// ★ 2026-11-01（用户拍板「显示等值积分并注明免扣」）：加第三只桶。判据本体是 F-49① 那句
// **「出参 points_used ＝ 实扣」**——免费腿一分钱没扣，所以 `billed` 必须保持 0。
// 旧形态只有这一只桶，于是免费腿的出参由展示侧那条「取不到实收就保守回退真实用量」兜底，
// 兜成的是**报文写着「消耗 N 积分」而余额一动不动**（读数给"扣了钱"背书，正是 F-49① 立约要消灭的形态）；
// 把等值量直接记进 `billed` 又会让那条承诺当场打破（同一个数既是实收又是等值，两者在免费档根本不同值）。
// ⇒ 只能另开一只桶：等值量记 `freeBilled`，实收那一维一字不动。
type UsageCollector struct {
	mu         sync.Mutex // 保护并发累加（多语言并发翻译同时写）
	prompt     int64      // 累计输入 token
	completion int64      // 累计输出 token
	billed     int64      // 累计对外计费 token（真实用量×均摊系数，逐笔等于台账 quantity）
	freeBilled int64      // 累计「本该收但按免费档没扣」的对外计费口径 token（逐笔等于免费留痕行的 quantity）
}

// AddBilled 累加一次调用的**对外计费** token 量（由实时计量钩子调用，参数=即将落台账的 quantity）。
func (c *UsageCollector) AddBilled(n int64) {
	if c == nil || n <= 0 {
		return
	}
	c.mu.Lock()
	c.billed += n
	c.mu.Unlock()
}

// AddFreeBilled 累加一次**即时翻译免费档**的等值 token 量（参数=那一行留痕的 quantity）。
// ⚠️ 与 AddBilled 的分工是「钱」这一维：本函数**只记账面等值、不代表扣了钱**，
// 调用点只许在 `ChargeUsageRealtime` 的免费分支里（全仓唯一拿得到真实 billed 的地方），
// 任何别的分支调用它都会让「等值」与「本该收」脱钩。
func (c *UsageCollector) AddFreeBilled(n int64) {
	if c == nil || n <= 0 {
		return
	}
	c.mu.Lock()
	c.freeBilled += n
	c.mu.Unlock()
}

// BilledTotal 返回累计的对外计费 token 量；收集器缺失（未注入）时返回 -1，
// 调用方据此区分「确实一分没收」与「没有计量口径可用」，不得与 0 混同。
func (c *UsageCollector) BilledTotal() int64 {
	if c == nil {
		return -1
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.billed
}

// FreeBilledTotal 返回累计的「免费档等值」token 量；收集器缺失时返回 -1（口径同 BilledTotal）。
func (c *UsageCollector) FreeBilledTotal() int64 {
	if c == nil {
		return -1
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.freeBilled
}

// Add 累加一次调用的 token 用量。
func (c *UsageCollector) Add(prompt, completion int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.prompt += prompt
	c.completion += completion
	c.mu.Unlock()
}

// Totals 返回累计的（输入, 输出）token 数。
func (c *UsageCollector) Totals() (int64, int64) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.prompt, c.completion
}

// Total 返回累计的输入+输出合计 token 数。
func (c *UsageCollector) Total() int64 {
	p, n := c.Totals()
	return p + n
}

// usageCollectorKey ctx 存取键（私有类型防碰撞）
type usageCollectorKey struct{}

// WithUsageCollector 向 ctx 注入用量收集器（引擎/API 层在进入翻译前调用）。
func WithUsageCollector(ctx context.Context, uc *UsageCollector) context.Context {
	return context.WithValue(ctx, usageCollectorKey{}, uc)
}

// CollectorFrom 从 ctx 取收集器；未注入返回 nil（调用方判空）。
func CollectorFrom(ctx context.Context) *UsageCollector {
	uc, _ := ctx.Value(usageCollectorKey{}).(*UsageCollector)
	return uc
}

// UsageProbe 单次调用的用量观察口（prompt, completion）。
//
// ★ 2026-12-04 D3：复核腿要判「这一次是不是被预算掐死」（finish=length 且 completion≈budget），
// 但 CallChat/StreamChat 的返回值只有 (content, finish, err)——计费归集走的是共享的
// UsageCollector，它只有累计值，拿不到"这一次"的量（多语言并发时更分不清）。
//
// 为什么不改函数签名：CallChat/StreamChat 有几十个调用点，改签名＝把一次观测需求扩散成
// 全仓改动。为什么不在 Collector 上加 last：那个收集器是跨调用共享的，并发下 last 属于谁
// 没有定义。⇒ 只加一个 ctx 作用域的观察口，只在**已经算出真实用量**的那一行旁边回调，
// 与计费归集同源同值（不新增第二把尺子：探针读的就是 uc.Add 同一个变量）。
type UsageProbe func(prompt, completion int64)

// usageProbeKey ctx 存取键（私有类型防碰撞）。
type usageProbeKey struct{}

// WithUsageProbe 向 ctx 注入单次调用用量观察口。
func WithUsageProbe(ctx context.Context, fn UsageProbe) context.Context {
	return context.WithValue(ctx, usageProbeKey{}, fn)
}

// probeUsage 回调 ctx 里的观察口；未注入则什么都不做。
func probeUsage(ctx context.Context, prompt, completion int64) {
	if fn, _ := ctx.Value(usageProbeKey{}).(UsageProbe); fn != nil {
		fn(prompt, completion)
	}
}

// abortKey ctx 存取键：实时计费钩子在余额不足时取出取消函数，中止整次翻译任务。
// 否则仅当前 LLM 调用失败、引擎对单段错误容忍并继续，其余段会被供应商「免费」翻译（白嫖漏洞）。
type abortKey struct{}

// WithAbort 向 ctx 注入余额不足时的中止函数（引擎在翻译任务入口创建并注入）。
func WithAbort(ctx context.Context, fn func()) context.Context {
	return context.WithValue(ctx, abortKey{}, fn)
}

// AbortFromCtx 取余额不足中止函数；未注入返回 nil。
func AbortFromCtx(ctx context.Context) func() {
	fn, _ := ctx.Value(abortKey{}).(func())
	return fn
}

// chatPayload 请求体（map 以便按模型附加参数）
// ★ H2 术语约束解码（双轨之「事前约束」轨）。
// TermConstraint 单条术语约束：源术语 → 规定译法。
type TermConstraint struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

// termConstraintsKey 是术语约束在 ctx 中的键。
type termConstraintsKey struct{}

// WithTermConstraints 把术语约束挂到 ctx（引擎仅在客户端 SupportsConstraints 时注入）。
func WithTermConstraints(ctx context.Context, cs []TermConstraint) context.Context {
	if len(cs) == 0 {
		return ctx
	}
	return context.WithValue(ctx, termConstraintsKey{}, cs)
}

// TermConstraintsFromCtx 读取 ctx 中的术语约束（无则 nil）。
func TermConstraintsFromCtx(ctx context.Context) []TermConstraint {
	cs, _ := ctx.Value(termConstraintsKey{}).([]TermConstraint)
	return cs
}

// chatExtraKey ctx 存取键：本次调用要附加的**厂商私有请求体字段**（如 SiliconFlow 对 GLM-Z1 系的
// `thinking:{"type":"disabled"}`）。
//
// 为什么走 ctx 而不是把 CallChat 的八个参数撑成十个：与 termConstraintsKey 同一条形制——
// 这类字段是"某一条腿知道自己打的是哪一家、要什么行为"的局部知识，
// 塞进公共签名会让所有 40+ 个调用点都跟着改，而其中绝大多数永远用不到。
type chatExtraKey struct{}

// WithChatExtraParams 挂一组厂商私有字段到本次调用（nil/空 ⇒ 与不挂完全等价）。
// ⚠️ 只该由"知道自己打的是哪一家"的那条腿挂：全局默认挂上，
// 就是给所有供应商发一个它们可能不认的字段（表现是偶发 400，而 400 在降级链里会被读成"上游断了"）。
func WithChatExtraParams(ctx context.Context, extra map[string]interface{}) context.Context {
	if len(extra) == 0 {
		return ctx
	}
	return context.WithValue(ctx, chatExtraKey{}, extra)
}

// ChatExtraParamsFromCtx 读取厂商私有字段（无则 nil）。导出给引擎侧与断言用。
func ChatExtraParamsFromCtx(ctx context.Context) map[string]interface{} {
	m, _ := ctx.Value(chatExtraKey{}).(map[string]interface{})
	return m
}

// NoThinkingExtra 关掉思维链的厂商私有字段（SiliconFlow/DeepSeek 系认这一形制）。
//
// ★ 全仓唯一一份（2026-11-24 从 engine 上移到本包）：原来它住在
// `internal/engine/ocr_reconcile.go` 的 noThinkingExtra，而 qualityjudge 的复核腿
// 也需要它——再抄一份就是 AGENTS §一·11「多把尺子」的形态（两份迟早一份改了另一份没改）。
// 下沉到 llm 的理由与 termConstraintsKey 同源：这是"某条腿知道自己打的是哪一家"的局部知识，
// 不该让 engine 与 qualityjudge 为了三个字互相 import。
//
// 为什么写死、不留开关：主模型可能是推理系，先吐思维链再给 JSON 会把 max_tokens 与超时一起吃光
// （ocr_fix 六次运行全是 tokens:0 / timeout；复核腿 64 tokens 下不关思维链 17/20 截断成空）。
// 留一个"复开推理"的 env 开关，下一个人遇到某家回 400 就会打开它，症状原样复发。
//
// 每次返回**新 map**：调用方可能就地改（探针就这么干），共享一份会让下一次调用带上上一轮的字段。
func NoThinkingExtra() map[string]interface{} {
	return map[string]interface{}{"thinking": map[string]interface{}{"type": "disabled"}}
}

// chatReservedPayloadKeys OpenAI 兼容体的**标准字段**：厂商私有字段永远不许覆盖它们。
//
// 为什么要在这一层挡而不是指望调用方写对：一个写错的 extra 把 `model`/`messages` 换掉，
// 症状是"译文突然变差"而不是报错——最难查的那一类（读数正常、内容错）。
// 标准字段一律以本函数的入参为准，私有字段只配**新增**键。
var chatReservedPayloadKeys = map[string]bool{
	"model": true, "messages": true, "max_tokens": true,
	"temperature": true, "top_p": true, "top_k": true, "repetition_penalty": true, "stream": true,
}

// chatPayload 为 OpenAI 兼容 chat/completions 请求体（map 形态便于附加厂商私有字段）。
type chatPayload map[string]interface{}

// CallChat 调用 chat/completions，返回 content。baseURL 以 /v1 结尾。
// 参数：baseURL=API 基础地址，apiKey=密钥，model=模型名，messages=对话消息列表，
// maxTokens=最大生成 token 数，hunyuan=true 时附加专有采样参数，fallbackTemp=兜底温度。
// 返回：模型输出内容与 finishReason。
func (c *Client) CallChat(ctx context.Context, baseURL, apiKey, model string, messages []map[string]string,
	maxTokens int, hunyuan bool, fallbackTemp float64) (string, string, error) {

	payload := chatPayload{
		"model":      model,
		"messages":   messages,
		"max_tokens": maxTokens,
	}
	// ★ H2：声明支持约束解码的供应商——随请求注入术语约束（OpenAI 兼容扩展字段）
	if cs := TermConstraintsFromCtx(ctx); len(cs) > 0 && c.SupportsConstraints {
		payload["x_term_constraints"] = cs
	}
	// ★ 2026-10-29：厂商私有字段（本批唯一的用途＝③ 关掉 GLM-Z1 的思维链）。
	// 合并顺序放在标准字段**之后**并跳过保留键 ⇒ 私有字段只能新增，改不动 model/messages/max_tokens。
	for k, v := range ChatExtraParamsFromCtx(ctx) {
		if chatReservedPayloadKeys[k] {
			continue
		}
		payload[k] = v
	}
	if hunyuan {
		// 混元模型：附加专属采样参数（温度/核采样/惩罚）
		payload["temperature"] = c.cfg.HunyuanTemp
		payload["top_p"] = c.cfg.HunyuanTopP
		payload["top_k"] = c.cfg.HunyuanTopK
		payload["repetition_penalty"] = c.cfg.HunyuanRepetition
	} else {
		payload["temperature"] = fallbackTemp // 通用模型用兜底温度
	}

	endpoint := strings.TrimRight(baseURL, "/") + "/chat/completions"
	return c.doChat(ctx, endpoint, apiKey, payload)
}

// CallChatFallback 调用并处理 429 → 降级模型。
// 参数：baseURL/apiKey/model=请求配置，messages=消息，maxTokens=最大 token，
// fallbackTemp=温度，onRateLimited=触发 429 时的回调（可选）。
// 返回：content 与 finishReason；429 时自动换 cfg.HunyuanFallbackModel 重试。
//
// ⚠️ 2026-12-13 工单150 §7.2 登记：本函数**生产零调用方**（调用点仅 client_test.go 三例），
// 刻意不再接线。它做的正是裁决否掉的那件事——429 后固定睡 2s 并换 HunyuanFallbackModel 重试；
// 而 429 的正确对策是**按域自适应调速、不换初翻模型**（换模型不释放原上游配额，见 internal/adaptive）。
// 现役 429 处理在 engine.adaptiveWaitBefore/adaptiveObserve（§七 E2/E3，接复核腿与批量链）。
// 保留此函数只为既有单测的行为锁；新增调用点前先回答「为什么不走 adaptive」。
func (c *Client) CallChatFallback(ctx context.Context, baseURL, apiKey, model string,
	messages []map[string]string, maxTokens int, fallbackTemp float64,
	onRateLimited func()) (content string, finishReason string, err error) {

	content, finishReason, err = c.CallChat(ctx, baseURL, apiKey, model, messages, maxTokens, false, fallbackTemp)
	if err == nil {
		return // 首次调用成功
	}
	// 限流（HTTP 429）：触发回调、短暂等待后用降级模型重试
	if isRateLimit(err) && onRateLimited != nil {
		onRateLimited()
		if !sleepCtx(ctx, 2*time.Second) {
			return // ★ D9：取消即止损（保留原始错误返回）
		}
		fallback := c.cfg.HunyuanFallbackModel
		content, finishReason, err = c.CallChat(ctx, baseURL, apiKey, fallback, messages, maxTokens, false, 0.1)
	}
	return
}

// doChat 实际执行 chat 请求：构造请求、单次调用超时、全局并发限流、状态码校验与响应解析。
// 参数：endpoint=完整接口地址，apiKey=密钥，payload=请求体。
// 返回：模型输出内容与 finishReason。
func (c *Client) doChat(ctx context.Context, endpoint, apiKey string, payload chatPayload) (string, string, error) {
	model := ""
	if m, ok := payload["model"].(string); ok {
		model = m
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	if err != nil {
		return failChat(ctx, endpoint, model, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	// ★ 单次调用超时保护：调用方 ctx 未设超时时默认 120s
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 120*time.Second)
		defer cancel()
		req = req.WithContext(ctx)
	}

	// ★ chat 并发限流：后台任务共用 chatSem，交互请求另可抢占保留槽（评审整改 R1/R6）
	rel, err := c.acquireChat(ctx)
	if err != nil {
		return failChat(ctx, endpoint, model, err)
	}
	defer c.inflight.Add(-1)
	defer rel()

	resp, err := c.http.Do(req)
	if err != nil {
		return failChat(ctx, endpoint, model, err)
	}
	defer resp.Body.Close()

	// 状态码分类处理：429 限流、401 密钥无效、其余非 200 返回错误体摘要
	// ★ D15（2026-09-12）：改抛类型化 StatusError——限流/鉴权判定不再依赖
	// 文案子串（供应商改措辞即失灵），errors.As 直达状态码。
	if resp.StatusCode == 429 {
		return failChat(ctx, endpoint, model, statusErrorFromResponse(resp, endpoint, model, apiKey, 429, ""))
	}
	// ★ 修法 E（2026-10-04 〇-AR 第 2 波 · 缺陷 ⑭/#13）：401/403 也改抛**类型化** StatusError。
	//   旧形态这里退裸 fmt.Errorf("api key 无效 (401)")，于是两条判定同时失灵：
	//   ① engine.isServerError 只认 errors.As 的 *StatusError ⇒ P1-6 那条「5xx/401 一并降级到
	//      备用供应商」的既定行为从没为 401 发生过（主键错了就死在主供应商上，备用腿一次都不拨）；
	//   ② 引擎重试环拿不到「这是认证类失败」的信号 ⇒ 同一张废键在「多语种 × 三轮」里被打满
	//      （现网读数：P95 因此多拖约 6.6s，还白烧两次出站调用）。
	//   文案仍保留 `api key 无效 (401)` 这句字面量（A9 的发版验收脚本 grep 的就是它，
	//   见 deploy/check_upstream_401.sh 与其保鲜锁），响应体摘要非空时追加在后面。
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return failChat(ctx, endpoint, model, statusErrorFromResponse(resp, endpoint, model, apiKey, resp.StatusCode, string(b)))
	}
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return failChat(ctx, endpoint, model, statusErrorFromResponse(resp, endpoint, model, apiKey, resp.StatusCode, string(b)))
	}

	// 解析 OpenAI 兼容响应（限制读取 4MB 防异常大响应）
	var cr ChatResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&cr); err != nil {
		return failChat(ctx, endpoint, model, fmt.Errorf("解析响应: %w", err))
	}
	if len(cr.Choices) == 0 {
		return failChat(ctx, endpoint, model, fmt.Errorf("LLM 无 choices"))
	}
	// ★ 真实 token 用量归集：ctx 注入收集器时累加（供按实际费用计费）
	// ★ 2026-12-04 D8：输出量取 EffectiveCompletion＝max(completion, reasoning)，
	//   让"复核腿烧掉的思考"也进客户账单（用户裁决 2）。口径解释见 Usage.EffectiveCompletion。
	outTok := cr.Usage.EffectiveCompletion()
	if uc := CollectorFrom(ctx); uc != nil {
		uc.Add(cr.Usage.PromptTokens, outTok)
	}
	// ★ 2026-12-04 D3：单次用量观察口（与上面归集同源同值，只供复核腿判"预算耗尽"）。
	probeUsage(ctx, cr.Usage.PromptTokens, outTok)
	// ★ B1 观测面：输入侧 prompt 与缓存命中量归集（仅 /metrics，计费行为不变）
	recordChatUsageObs(ctx, model, cr.Usage.PromptTokens, cr.Usage.PromptTokensDetails.CachedTokens)
	// ★ 实时计费：每次 chat 调用后立即扣减，余额不足则中止翻译（边工作边计费，防白嫖）
	if c.OnUsage != nil {
		if err := c.OnUsage(ctx, model, cr.Usage.PromptTokens, outTok); err != nil {
			return "", "", err
		}
	}
	// ★ 2026-12-04 D1：非流式那一支的排障读数（两路共用同一个函数，口径不漂）。
	//   ReasoningContent 只在这里量长度，绝不并进下面的 content。
	content := strings.TrimSpace(cr.Choices[0].Message.Content)
	// doChat 的预算从 payload 现读（本函数没有 maxTokens 形参，别再造第二个入参）。
	budget, _ := payload["max_tokens"].(int)
	recordReviewReasoningReadout(ctx, len([]rune(cr.Choices[0].Message.ReasoningContent)),
		len([]rune(content)), cr.Choices[0].FinishReason, budget, false)
	return content, cr.Choices[0].FinishReason, nil
}

// ★ D20（2026-09-12）：token 级流式调用（chat 路径）。
// onDelta 收到 OpenAI 兼容 SSE 的增量文本；结束块必须携带 usage（stream_options.include_usage），
// 否则视为不可信供应商——返回 errNoStreamUsage 让调用方回退非流式重发（计费口径不蒸发，
// 代价是极小概率用户看到一次重复输出，仅出现于不兼容 stream_options 的端点）。
var errNoStreamUsage = errors.New("stream 未回传 usage（不可计费）")

// StreamChat 流式 chat：endpoint 语义同 CallChat；hunyuan 参数不支持流式（返回错误走回退）。
// 返回：完整累计文本、finishReason、错误（含“不支持流式”类错误，调用方应回退 CallChat）。
func (c *Client) StreamChat(ctx context.Context, baseURL, apiKey, model string,
	messages []map[string]string, maxTokens int, temp float64, onDelta func(string)) (string, string, error) {

	endpoint := strings.TrimRight(baseURL, "/") + "/chat/completions"
	payload := chatPayload{
		"model":          model,
		"messages":       messages,
		"max_tokens":     maxTokens,
		"temperature":    temp,
		"stream":         true,
		"stream_options": map[string]interface{}{"include_usage": true},
	}
	// ★ H2：流式路径同样注入术语约束（与 CallChat 同规则）
	if cs := TermConstraintsFromCtx(ctx); len(cs) > 0 && c.SupportsConstraints {
		payload["x_term_constraints"] = cs
	}
	// ★ 2026-12-04 D4b：厂商私有字段（WithChatExtraParams）必须与 CallChat **同一口径**合并。
	//   旧形态只有 CallChat 读这里，于是"某条腿走流式就丢了厂商私有字段"——
	//   这个差异**不会报错**，只会让两家行为不同（AGENTS §一·11 多把尺子）。
	//   合并顺序与保留键过滤逐字照抄 CallChat：私有字段只能**新增**键，
	//   改不动 model/messages/max_tokens/temperature/stream。
	//   锁＝llm_stream_extras_parity_gate_test.go（同一 ctx 分别走两条腿，请求体 extras 逐键相等）。
	for k, v := range ChatExtraParamsFromCtx(ctx) {
		if chatReservedPayloadKeys[k] {
			continue
		}
		payload[k] = v
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	if err != nil {
		return failStream(ctx, endpoint, model, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 180*time.Second)
		defer cancel()
		req = req.WithContext(ctx)
	}
	rel, err := c.acquireChat(ctx)
	if err != nil {
		return failStream(ctx, endpoint, model, err)
	}
	defer c.inflight.Add(-1)
	defer rel()

	// ★ B1：TTFT 起点取「请求发出前一刻」（信号量排队时间不计入模型首 token 延迟，
	// 排队劣化由 [llm-queue] 日志与路由耗时统计另行承担）
	ttftStart := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		return failStream(ctx, endpoint, model, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == 429:
		return failStream(ctx, endpoint, model, statusErrorFromResponse(resp, endpoint, model, apiKey, 429, ""))
	// ★ 修法 E：流式腿与同步腿同一口径（401/403 类型化，判定不靠文案子串），
	//   否则「非流式已经短路重试了、流式还在三试」——对话面正是走这条腿。
	// ★ 工单150 §七 E1：带域标签 + Retry-After，供 AIMD 定点调速。
	case resp.StatusCode == 401, resp.StatusCode == 403:
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return failStream(ctx, endpoint, model, statusErrorFromResponse(resp, endpoint, model, apiKey, resp.StatusCode, string(b)))
	case resp.StatusCode != 200:
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return failStream(ctx, endpoint, model, statusErrorFromResponse(resp, endpoint, model, apiKey, resp.StatusCode, string(b)))
	}
	// 非 SSE 响应（mock/不兼容端点返回 application/json）：不消费，判为不支持流式
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		return failStream(ctx, endpoint, model, errors.New("端点不支持流式（Content-Type="+ct+"）"))
	}

	var (
		full         strings.Builder
		finish       string
		prompt       int64
		completion   int64
		reasoning    int64 // ★ 2026-12-04 D1：思考 token 单独累计，**永不写进正文缓冲**
		cached       int64 // ★ B1：usage.prompt_tokens_details.cached_tokens（内部观测，不参与计费判定）
		ttftRecorded bool
	)
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(line[5:])
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
					// ★ 2026-12-04 D1（思考隔离第二道：流式隔离）：
					//   推理系网关会把思维链按 delta.reasoning_content 分片推下来。
					//   这里**只累加到独立计数、禁止写进 full/onDelta**——
					//   写进去的后果是客户看到"先一大段思考再译文"，且该文本会被当成译文
					//   入库与计费（锁＝llm_reasoning_isolation_gate_test.go 的流式腿）。
					ReasoningContent string `json:"reasoning_content"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens     int64 `json:"prompt_tokens"`
				CompletionTokens int64 `json:"completion_tokens"`
				// ★ 2026-12-04 D8：思考 token 读在这里，计费取 max(completion, reasoning)。
				CompletionTokensDetails struct {
					ReasoningTokens int64 `json:"reasoning_tokens"`
				} `json:"completion_tokens_details"`
				// ★ B1：部分兼容端点在尾包 usage 里回传缓存命中明细（无则为 0，不影响计费）
				PromptTokensDetails struct {
					CachedTokens int64 `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue // 心跳/非 JSON 分片
		}
		for _, ch := range chunk.Choices {
			// ★ 2026-12-04 D1：思考增量只累加长度计数，绝不进正文、绝不回调 onDelta。
			if ch.Delta.ReasoningContent != "" {
				reasoning += int64(len([]rune(ch.Delta.ReasoningContent)))
			}
			if ch.Delta.Content != "" {
				// ★ B1：首个非空 delta 即 TTFT 样本（每调用只记 1 个）
				if !ttftRecorded {
					ttftRecorded = true
					obsTtftSumMs.Add(time.Since(ttftStart).Milliseconds())
					obsTtftCnt.Add(1)
				}
				full.WriteString(ch.Delta.Content)
				if onDelta != nil {
					onDelta(ch.Delta.Content)
				}
			}
			if ch.FinishReason != nil && *ch.FinishReason != "" {
				finish = *ch.FinishReason
			}
		}
		if chunk.Usage != nil {
			prompt = chunk.Usage.PromptTokens
			completion = chunk.Usage.CompletionTokens
			cached = chunk.Usage.PromptTokensDetails.CachedTokens
			// 尾包若单列思考 token，按 D8 口径并入计费输出量
			// （max(completion, reasoning)，与 Usage.EffectiveCompletion 同一把尺子）。
			if rt := chunk.Usage.CompletionTokensDetails.ReasoningTokens; rt > completion {
				completion = rt
			}
		}
	}
	if err := sc.Err(); err != nil {
		return failStream(ctx, endpoint, model, err)
	}
	if prompt == 0 && completion == 0 {
		return failStream(ctx, endpoint, model, errNoStreamUsage)
	}
	// ★ B1 观测面：流式调用完成后归集（走到这里即 usage 可信）
	recordChatUsageObs(ctx, model, prompt, cached)
	obsStreamCalls.Add(1)
	// ★ 2026-12-04 D1：思考字符数只进观测，用于回答"这条腿到底一枪烧了多少"；
	//   不进正文、不进客户日志（客户资料不许落日志，AGENTS §21 同族）。
	if reasoning > 0 {
		recordReviewReasoningChars(reasoning)
		// ★ 2026-12-04 D1：与上面非流式支同一把尺子（只记长度与档位，思考内容零落盘）。
		recordReviewReasoningReadout(ctx, int(reasoning), len([]rune(full.String())), finish, maxTokens, true)
	}
	if uc := CollectorFrom(ctx); uc != nil {
		uc.Add(prompt, completion)
	}
	// ★ 2026-12-04 D3：单次用量观察口（与上面归集同源同值，只供复核腿判"预算耗尽"）。
	probeUsage(ctx, prompt, completion)
	if c.OnUsage != nil {
		if err := c.OnUsage(ctx, model, prompt, completion); err != nil {
			return "", "", err
		}
	}
	return strings.TrimSpace(full.String()), finish, nil
}

// isRateLimit 判断错误是否为限流（错误消息包含 "429"）。
// 参数：err=待判断错误；返回是否为限流错误。
func isRateLimit(err error) bool {
	if err == nil {
		return false
	}
	var se *StatusError
	if errors.As(err, &se) {
		return se.Code == 429 // ★ D15：类型判定优先
	}
	return strings.Contains(err.Error(), "429") // 兼容旧文案/透传错误
}

// keyFingerprint 只取密钥短指纹（★ 工单150 §七 E1：sha256 前 8 位 hex），
// 供排障定位是哪把 Key，绝不把明文密钥（含末几位）写进日志。空 Key 返回空串。
// 调用方若需在拨号前按同一域等待，必须走 KeyFingerprint 这个导出出口，
// 保证 Wait 与 Observe 算出的域键逐字相等（两把尺子会让退避永远打不到下一次请求）。
func keyFingerprint(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:4])
}

// KeyFingerprint 是 keyFingerprint 的唯一导出出口（拨号前按域等待用）。
// 指纹口径与 StatusError.KeyFingerprint 同一函数，禁止调用方自己拼 sha256 截断位数。
func KeyFingerprint(key string) string { return keyFingerprint(key) }

// parseRetryAfter 解析 Retry-After 头（整数秒或 HTTP-date）；无头/非法返回 0，钳 0–60s。
func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if sec, err := strconv.Atoi(v); err == nil {
		d := time.Duration(sec) * time.Second
		if d < 0 {
			return 0
		}
		if d > 60*time.Second {
			return 60 * time.Second
		}
		return d
	}
	if t, err := http.ParseTime(v); err == nil {
		d := time.Until(t)
		if d < 0 {
			return 0
		}
		if d > 60*time.Second {
			return 60 * time.Second
		}
		return d
	}
	return 0
}

// statusErrorFromResponse ★ 工单150 §七 E1：构造带域标签的类型化错误，字段全部来自本次真实请求/响应。
func statusErrorFromResponse(resp *http.Response, endpoint, model, apiKey string, code int, body string) *StatusError {
	return &StatusError{
		Code:            code,
		Body:            body,
		Auth:            code == 401 || code == 403,
		Endpoint:        endpoint,
		Model:           model,
		KeyFingerprint:  keyFingerprint(apiKey),
		RetryAfter:      parseRetryAfter(resp.Header.Get("Retry-After")),
		RateLimitLimit:  resp.Header.Get("X-RateLimit-Limit"),
		RateLimitRemain: resp.Header.Get("X-RateLimit-Remaining"),
		RateLimitReset:  resp.Header.Get("X-RateLimit-Reset"),
	}
}

// StatusError ★ D15：LLM HTTP 非 2xx 的类型化错误（承载状态码供 errors.As 判定）。
type StatusError struct {
	Code int
	Body string // 非 200 响应体摘要（≤500B）
	// Auth ★ 修法 E（2026-10-04）：401/403 这类「换键/换权限才有救」的失败标记。
	// 判定一律走这个字段或 Code，不许再看文案子串（供应商改措辞即失灵）。
	Auth bool

	// ★ 工单150 §七 E1：域标签 + 限流读数。现网 429/404 日志此前不带这些字段，
	// 排障只能靠配置反推是哪个上游哪把 Key 限流；带上后可定点定位与自适应调速。
	// Endpoint / Model 是请求实际用的端点与模型；KeyFingerprint 只存短指纹（不泄漏密钥）。
	Endpoint        string
	Model           string
	KeyFingerprint  string
	RetryAfter      time.Duration // Retry-After 响应头（秒或 HTTP-date 已归一成时长）；无头为 0
	RateLimitLimit  string        // X-RateLimit-Limit 原值
	RateLimitRemain string        // X-RateLimit-Remaining 原值
	RateLimitReset  string        // X-RateLimit-Reset 原值
}

// Error 实现 error 接口：429 统一归一化为 rate_limited 标记，便于上游限流识别。
// ★ 修法 E：认证类失败保留历史字面量 `api key 无效 (401)`——A9 发版验收脚本
// （deploy/check_upstream_401.sh）与它的保鲜锁 grep 的就是这句，改文案等于把门禁扫瞎；
// 供应商原文只在非空时追加在后面，绝不替换前缀。
func (e *StatusError) Error() string {
	if e.Code == 429 {
		return "rate_limited: HTTP 429"
	}
	if e.Auth || e.Code == 401 || e.Code == 403 {
		lead := "api key 无效 (401)"
		if e.Code == 403 {
			lead = "api key 无访问权限 (403)"
		}
		if b := strings.TrimSpace(e.Body); b != "" {
			return lead + ": " + b
		}
		return lead
	}
	return fmt.Sprintf("LLM API HTTP %d: %s", e.Code, e.Body)
}

// IsAuthError ★ 修法 E：判定「这是密钥/权限类失败」——重试与降级口径据此短路。
// 参数 err: 任意 error（含被 %w 包装过的）。
// 返回: true 表示重试没有意义（键不会自己变对），调用方应尽快收手并把日志抬到 WARN/ERROR。
// 注意：429 不属于这一族（限流是时间窗问题，退避后重试正是它的解法）。
func IsAuthError(err error) bool {
	if err == nil {
		return false
	}
	var se *StatusError
	if errors.As(err, &se) {
		return se.Auth || se.Code == 401 || se.Code == 403
	}
	return false
}

// EmbedResponse 嵌入响应（OpenAI 兼容 embeddings 格式，兼容 SiliconFlow 智谱等）
type EmbedResponse struct {
	Data []struct {
		Embedding []float64 `json:"embedding"` // 嵌入向量（float64 数组）
	} `json:"data"`
	Usage Usage `json:"usage"` // 嵌入调用 token 用量（KB 匹配成本归集）
}

// Embed 单条文本嵌入（默认 SiliconFlow BAAI/bge-m3，1024 维），返回 L2 归一化向量。
// 参数：text=待嵌入文本；返回归一化后的 float32 向量。
func (c *Client) Embed(ctx context.Context, text string) ([]float32, error) {
	vecs, err := c.EmbedBatch(ctx, []string{text})
	if err != nil {
		return nil, err
	}
	if len(vecs) == 0 {
		return nil, fmt.Errorf("embedding 为空")
	}
	return vecs[0], nil
}

// EmbedBatch 批量嵌入，返回归一化向量列表。
// 参数：texts=待嵌入文本列表，batchSize=可选分片大小（默认 32）。
// 返回：归一化向量列表（顺序与输入一致）。
//
// ★ 2026-09-29 〇-AD：在本函数的**唯一入口**上打平台承担标记——Embed（单条）内部就
//
//	委托到这里（见 Embed），检索侧 engine.go 的逐条回源、file.go 的管线级预取、
//	索引重建与 CLI 补向量全部共用这一条 HTTP 通路，故一处生效即覆盖全系统嵌入调用。
//	落点选这里而不是各调用方逐个标：漏标一处就是继续扣客户积分，而这条政策
//	（知识库 Embedding 对用户免费）是已对外承诺的口径，必须结构性成立而非依赖调用方自觉。
//	反向风险（把该收费的用量一起免掉）不成立：embed 在本产品里只服务知识库匹配/索引，
//	没有任何「按嵌入向客户收费」的通路。
func (c *Client) EmbedBatch(ctx context.Context, texts []string, batchSize ...int) ([][]float32, error) {
	ctx = WithUsageStage(ctx, UsageStageKBEmbed)
	ctx = WithPlatformCost(ctx, PlatformKBEmbed)
	bs := 32
	if len(batchSize) > 0 && batchSize[0] > 0 {
		bs = batchSize[0]
	}
	var out [][]float32
	// 按分片逐批调用（控制单请求大小）
	for i := 0; i < len(texts); i += bs {
		end := i + bs
		if end > len(texts) {
			end = len(texts)
		}
		chunk := texts[i:end]
		vecs, err := c.embedChunk(ctx, chunk)
		if err != nil {
			return nil, err
		}
		out = append(out, vecs...)
	}
	return out, nil
}

// embedChunk 实际执行一批文本的嵌入请求并做 L2 归一化。
// 参数：texts=单批文本；返回归一化向量列表。
func (c *Client) embedChunk(ctx context.Context, texts []string) ([][]float32, error) {
	// 阶段覆盖（kb_embed）：超管在分阶段模型里配置的 Embed 端点优先（R7：持锁快照读取）
	base, key, model := c.cfg.EmbedAPIBase, c.cfg.EmbedAPIKey, c.cfg.EmbedModel
	// 优先级：ctx 请求级覆盖 > 全局快照覆盖 > 默认配置（整改 R3）
	if cb, ck, cm, cok := embedOverrideFromCtx(ctx); cok && cb != "" && cm != "" {
		base, key, model = cb, ck, cm
	} else if eb, ek, em := c.embedOverride(); eb != "" && em != "" {
		base, key, model = eb, ek, em
	}
	payload := map[string]interface{}{
		"model": model,
		"input": texts,
	}
	body, _ := json.Marshal(payload)
	endpoint := strings.TrimRight(base, "/") + "/embeddings"
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	if err != nil {
		return failEmbed(ctx, endpoint, model, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)

	// 嵌入请求单次 60s 超时
	timeout := 60 * time.Second
	ctx2, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req = req.WithContext(ctx2)

	// ★ embed 独立并发限流（评审整改 R1）：不与 chat 抢占——两家供应商额度本就独立
	acqCtx, cancel := withAcqTimeout(ctx2)
	defer cancel()
	rel, err := c.embSem.Acquire(acqCtx)
	if err != nil {
		return failEmbed(ctx, endpoint, model, err)
	}
	defer c.inflight.Add(-1)
	defer rel()

	resp, err := c.http.Do(req)
	if err != nil {
		return failEmbed(ctx, endpoint, model, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return failEmbed(ctx, endpoint, model, fmt.Errorf("embedding HTTP %d: %s", resp.StatusCode, string(b)))
	}
	// 解析嵌入响应（限制读取 8MB）
	var er EmbedResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&er); err != nil {
		return failEmbed(ctx, endpoint, model, err)
	}
	// ★ embedding token 用量归集（KB 匹配成本计入租户账单）
	if uc := CollectorFrom(ctx2); uc != nil {
		uc.Add(er.Usage.PromptTokens, er.Usage.CompletionTokens)
	}
	// ★ 实时计费：每次 embed 调用后立即扣减，余额不足则中止（边工作边计费，防白嫖）
	if c.OnUsage != nil {
		if err := c.OnUsage(ctx2, model, er.Usage.PromptTokens, er.Usage.CompletionTokens); err != nil {
			return nil, err
		}
	}
	// 转 float32 并做 L2 归一化（除以向量模长，便于余弦相似度点积检索）
	out := make([][]float32, len(er.Data))
	for i, d := range er.Data {
		v := make([]float32, len(d.Embedding))
		var sum float64
		for j, x := range d.Embedding {
			f := float32(x)
			v[j] = f
			sum += float64(f) * float64(f) // 累加平方和求模长
		}
		norm := float64(0)
		if sum > 0 {
			norm = sqrtF(sum) // 模长
		}
		if norm > 0 {
			for j := range v {
				v[j] = v[j] / float32(norm) // 归一化：每个分量除以模长
			}
		}
		out[i] = v
	}
	return out, nil
}

// sqrtF 计算平方根（封装 math.Sqrt）。
func sqrtF(x float64) float64 {
	return math.Sqrt(x)
}

// lookupEnv 读取环境变量（封装 os.Getenv）。
func lookupEnv(k string) string {
	return os.Getenv(k)
}

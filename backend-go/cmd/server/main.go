// ============ main.go · 职责说明 ============
// cmd/server 包服务入口。
// 解析命令行参数（监听地址/前端目录/KB 索引/KB 缓存库）、加载配置、
// 依次初始化术语数据库、租户存储、SaaS 平台存储（admin 账号/默认三级包/余额账户）、
// 知识库向量索引、翻译引擎、评估器与模型路由策略，最后启动 HTTP 服务。
// =============================================
package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"flag"
	"log"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	httppprof "net/http/pprof" // 注册 pprof Handler（仅经下方独立回环监听器暴露，外网不可达）
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"translator/internal/api"
	"translator/internal/auth"
	"translator/internal/billing"
	"translator/internal/config"
	"translator/internal/engine"
	"translator/internal/evals"
	"translator/internal/fileproc"
	"translator/internal/kb"
	"translator/internal/knowledge"
	"translator/internal/llm"
	"translator/internal/observability"
	"translator/internal/sensitive"
	"translator/internal/store"
	"translator/internal/tenant"

	// Redis 单例（阶段二）：REDIS_ADDR 非空即启用分布式锁/信号量/配额；空则降级进程内。
	"translator/internal/infra/redis"

	// PostgreSQL 驱动注册（P0-3）：当选型 DB_DRIVER=postgres 时由连接器(db.Open)使用。
	// 未启用时仅为 inert 依赖，不影响 SQLite 默认路径。
	_ "github.com/lib/pq"
)

// main 服务启动入口。
func main() {
	// ★ 性能优化（不换库 Phase A3）：低配机器（1G）上给 Go 运行时的软内存上限留足余量给
	//   文档转换子进程（pdf2docx/LibreOffice）。未显式设置 GOMEMLIMIT 时默认 650Mi，
	//   部署可经环境变量覆盖（见 deploy/systemd/prod.conf）。
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(650 << 20)
	}
	// ★ 结构化日志（工作流 C）：以 slog JSON 日志器替换默认 logger，全链路带 trace_id。
	slog.SetDefault(observability.NewLogger())
	// ★ #41 S3 第一步：启动阶段计时器必须在日志器之后、任何耗时步骤之前建立，
	//   否则第一段会把「日志器初始化之前」的耗时算进后面某段（起点错，读数就全错）。
	//   它只出声、不拦启动（见 boot_timer.go 口径②）。
	boot := newBootStager()
	// 命令行参数：监听地址、前端静态目录、KB 向量索引与 KB 缓存库路径
	addr := flag.String("addr", "127.0.0.1:8787", "HTTP 监听地址（★ S1：开发默认回环；对外部署须显式绑定且 DB_DRIVER=postgres）")
	frontend := flag.String("frontend", "", "前端 dist 目录（默认相对路径 ./frontend/dist）")
	kbNpz := flag.String("kb", "", "知识库 .npz 文件路径；留空则不加载")
	kbDB := flag.String("kbdb", "", "知识库 SQLite 缓存路径（默认 <npz 同名>.db）")
	initDB := flag.Bool("init-db", false, "仅初始化数据库 schema（建表/扩展/默认数据）后退出，用于 PostgreSQL 切流前置")
	flag.Parse()

	cfg := config.Default()
	// ★ 生产密钥强校验（评审整改 D2）：REQUIRE_PROD_SECRETS=1 时（systemd drop-in 显式开启），
	//   三把关键凭证任一缺失即拒绝启动——杜绝「随机兜底密钥」静默上线
	//   （JWT 默认值可伪造 token；ADMIN_TOKEN 随机则支付回调头注入永远对不上）。
	if os.Getenv("REQUIRE_PROD_SECRETS") == "1" {
		var missing []string
		for _, k := range []string{"JWT_SECRET", "ADMIN_INIT_PASSWORD", "ADMIN_TOKEN"} {
			if os.Getenv(k) == "" {
				missing = append(missing, k)
			}
		}
		if len(missing) > 0 {
			log.Fatalf("[init] 生产密钥强校验已开启（REQUIRE_PROD_SECRETS=1），缺少环境变量: %s；请参照部署指南 §六 配置后重启", strings.Join(missing, ", "))
		}
	}
	// ★ 生产标记（S1 方言闸门与 #40 Redis 闸门共用一份判定，避免两处口径漂移）：
	//   REQUIRE_PROD_SECRETS=1（systemd drop-in）或 APP_ENV=prod/production 任一即视为生产。
	envFlag := strings.ToUpper(strings.TrimSpace(os.Getenv("APP_ENV")))
	prodMark := os.Getenv("REQUIRE_PROD_SECRETS") == "1" || envFlag == "PROD" || envFlag == "PRODUCTION"
	// ★ S1（2026-09-12 决策：存储统一 PostgreSQL，SQLite 退出生产）：
	//   生产强拒 PG 外选项——REQUIRE_PROD_SECRETS=1 或 APP_ENV=prod/production 时 SQLite 直接 FATAL；
	//   非回环监听（对外可达）同样禁止 SQLite；仅回环监听允许 SQLite 作为开发/测试便捷态（大声告警）。
	if config.C.DatabaseDriver != "postgres" {
		if prodMark {
			log.Fatalf("[config] S1 拒绝启动：生产标记（REQUIRE_PROD_SECRETS/APP_ENV）已开启但 DB_DRIVER=%s；生产唯一受支持方言为 postgres，请设置 DB_DRIVER + DB_DSN 后重启", config.C.DatabaseDriver)
		}
		if !isLoopbackListen(*addr) {
			log.Fatalf("[config] S1 拒绝启动：监听地址 %s 非回环（对外可达）而 DB_DRIVER=%s；SQLite 仅限本机开发/测试（-addr 127.0.0.1:8787），对外部署必须 DB_DRIVER=postgres", *addr, config.C.DatabaseDriver)
		}
		log.Printf("[config] ⚠️ 开发模式 SQLite（回环 %s）：生产统一 PostgreSQL，SQLite 不享受并发行锁语义（扣费/队列按 SQLite 写锁兜底），禁止对外部署", *addr)
	}

	// ★ 加载可执行目录 / 项目根的 config.json（model 字段）
	exeDir, _ := filepath.Abs(filepath.Dir(os.Args[0]))
	cfg.LoadConfigFromJSON(exeDir)
	uploadDir, _ := filepath.Abs(cfg.UploadDir)
	os.MkdirAll(uploadDir, 0o755) // 确保上传目录存在
	cfg.UploadDir = uploadDir

	// ★ 阶段二：Redis 单例初始化（REDIS_ADDR 非空启用分布式能力，空则降级进程内实现）。
	// ★ #40（2026-09-21 评审缺陷①）：Redis 是分布式锁/限流/并发名额的唯一后端，此前「静默降级为进程内」
	//   等于每个副本各数各的锁——正是工单收尾守卫（service/ticket.go R3）要防的双份扣费/双份通知来源。
	//   现把降级升级为「显式声明 + 可观测」：
	//   ① REQUIRE_REDIS=1（★ 多副本部署必须开）→ 未配地址或探活失败一律拒绝启动，不留含糊空间；
	//   ② 生产标记但未声明 REQUIRE_REDIS → 大声 ERROR/WARN 后放行。原因：现役主站为单副本，
	//      其 secrets.env 是否带 REDIS_ADDR 无法在本地核实，硬闸门会让下一次发布直接停站；
	//      扩副本前必须先接 Redis 并显式开 REQUIRE_REDIS（见 deploy/systemd/prod.conf、部署指南 §八-D）；
	//   ③ 无论放行与否，判定结果写进 redis.Availability() 并由 /api/health 暴露
	//      （distributed=redis|unreachable|in-process），监控可据此告警，不再是「能跑但没人知道会炸」。
	redis.Init(cfg.RedisAddr, cfg.RedisPassword)
	var redisErr error // 探活只做一次：失败原因既进日志文案也进健康检查
	if redis.Enabled() {
		redisErr = redis.Ping()
	}
	requireRedis := os.Getenv("REQUIRE_REDIS") == "1"
	switch {
	case redis.Enabled() && redisErr != nil:
		redis.SetAvailability("unreachable")
		if requireRedis {
			log.Fatalf("[init] #40 拒绝启动：REQUIRE_REDIS=1 但 REDIS_ADDR=%s 探活失败（%v）；分布式锁/限流不可用会放大为重复扣费，请修复 Redis 或撤掉 REQUIRE_REDIS", cfg.RedisAddr, redisErr)
		}
		if prodMark {
			log.Printf("[init] ❗ #40 生产环境 Redis 探活失败（%v）：锁/限流/并发名额逐次降级为进程内实现，多副本在此状态下会产生重复扣费/重复通知——单副本可继续，扩副本前必须修复 Redis 并设 REQUIRE_REDIS=1", redisErr)
		} else {
			log.Printf("[init] ⚠️ 非生产环境 Redis 探活失败（%v）：分布式锁/限流/并发名额降级为进程内实现，多副本部署禁止带此状态", redisErr)
		}
	case !redis.Enabled():
		redis.SetAvailability("in-process")
		if requireRedis {
			log.Fatalf("[init] #40 拒绝启动：REQUIRE_REDIS=1（多副本口径）但未配置 REDIS_ADDR；缺 Redis 时锁/配额只在单进程内生效，请配置 Redis 或撤掉 REQUIRE_REDIS")
		}
		if prodMark {
			log.Printf("[init] ❗ #40 生产环境未配置 REDIS_ADDR：分布式锁/限流/并发名额走进程内实现，仅单副本安全；扩副本前必须接 Redis 并设 REQUIRE_REDIS=1（见 deploy/systemd/prod.conf）")
		} else {
			log.Printf("[init] Redis 未配置（非生产）：分布式锁/限流/并发名额走进程内实现")
		}
	default:
		redis.SetAvailability("redis")
		log.Printf("[init] Redis 已启用: %s", cfg.RedisAddr)
	}

	// ★ #41 S3 读数：配置装载＋Redis 探活这一段是**纯网络往返**（PG 还没连），
	//   现网 Redis 未配时这里应当接近 0ms；若这里就花掉几百毫秒，要查的是 DNS/连接而不是启动代码。
	boot.stage("配置与Redis探活")

	// 解析前端 dist 目录（默认 ../frontend/dist，存在 index.html 才启用）
	distDir := *frontend
	if distDir == "" {
		distDir, _ = filepath.Abs(filepath.Join("..", "frontend", "dist"))
		if _, err := os.Stat(filepath.Join(distDir, "index.html")); err != nil {
			distDir = "" // dist 不存在则禁用静态托管
		}
	} else {
		abs, err := filepath.Abs(distDir)
		if err == nil {
			distDir = abs
		}
	}

	var db *kb.KBDatabase
	var kbIndex *kb.Index

	// ★ P0 修复（2026-09-16 双实例 e2e 实测，见《核实与修复_测试盲区补全_20260916.md》）：
	//   迁移单飞锁必须【先于 kb.Open】获取——双实例并发启动时 kb.Open 的 PG 建表 DDL
	//   会撞 pg_class_relname_nsp_index 唯一索引竞态（23505），败方 db=nil 退化启动
	//   ⇒ Store=nil ⇒ 登录 500 + USDT 对账协程空指针 crash 杀进程。
	//   锁前置后全部 DDL/种子单飞串行；锁持有独立连接（原实现挂 db.RawDB()，
	//   而 db 恰恰是竞态受害者，鸡生蛋问题）。
	var releaseMigLock func()
	if config.C.DatabaseDriver == "postgres" && config.C.DatabaseDSN != "" {
		if lockDB, lerr := sql.Open("postgres", config.C.DatabaseDSN); lerr == nil {
			inner := acquireMigrateLock(lockDB)
			releaseMigLock = func() {
				inner()
				_ = lockDB.Close() // 单飞锁随专用连接释放
			}
		} else {
			log.Printf("[migrate] 迁移单飞锁独立连接打开失败（跳过单飞，风险自负）: %v", lerr)
		}
	}
	// ★ #41 S3 读数：这一段是「另开一条 PG 连接 ＋ 拿 session 级 advisory lock」
	//   （顺带上面那次 dist 目录解析＝一次 os.Stat，量级可忽略，故不单开一段）。
	//   双实例并发启动时第二台会在这里排队（R3 那条风险登记看的就是这个数），
	//   平时应为一次连接往返的量级。
	boot.stage("迁移单飞锁获取")

	// 打开术语数据库
	dbPath := *kbDB
	if dbPath == "" {
		dbPath = cfg.DBPath // 回退配置默认路径
	}
	var openErr error
	db, openErr = kb.Open(dbPath)
	if openErr != nil {
		// 打开失败仅告警，不阻塞启动（后续功能受限）
		log.Printf("警告: 术语数据库打开失败: %v", openErr)
		db = nil
	} else {
		if config.C.DatabaseDriver == "postgres" {
			log.Printf("术语数据库已打开(PostgreSQL): %s", config.MaskDSN(config.C.DatabaseDSN))
		} else {
			log.Printf("术语数据库已打开(SQLite): %s", dbPath)
		}
	}
	// ★ #41 S3 读数：kb.Open 在建连之外还跑术语库的建表 DDL（持锁期间），
	//   现网 schema 已是目标态时应当很轻；若这里几十上百毫秒，说明幂等补列在重复扫表。
	boot.stage("术语库kb.Open")

	// ★ 运维整改（2026-09-16）：PG 多实例滚动发布迁移单飞——kb/tenant/saas store 共享
	//   同一连接，全部 schema 迁移在建连后立刻执行；两实例并发跑 CREATE INDEX/回填/
	//   去重 DELETE 会锁等待与竞态。session 级 advisory lock（第二实例排队等锁，
	//   sqlite 方言单进程天然互斥跳过），锁覆盖 kb.Open、整段迁移与 Ensure* 种子。
	//   （锁获取已前置到 kb.Open 之前，见上——独立连接版。）
	// ★ 多租户迁移：tm_segments 加 tenant_id 列 + 既有数据归入 rox
	if db != nil {
		if err := db.EnsureTenantMigration(); err != nil {
			log.Printf("警告: 租户迁移失败: %v", err)
		}
	}

	// ★ 租户存储（含默认租户 rox）
	var ts *tenant.Store
	if db != nil {
		ts, _ = tenant.NewStore(db.RawDB()) // 共享同一 SQLite 连接
		if ts != nil {
			if id, err := ts.EnsureDefault(); err != nil {
				log.Printf("警告: 默认租户初始化失败: %v", err)
			} else {
				log.Printf("默认租户 rox 就绪 (id=%d)", id)
			}
		}
	}

	// ★ SaaS 平台存储（users/tickets/kb包/计费/审计/系统配置等）
	var st *store.Store
	if db != nil {
		var storeErr error
		st, storeErr = store.New(db.RawDB())
		if storeErr != nil {
			log.Printf("[init] 存储初始化失败（Store 将为 nil，登录等接口不可用）: %v", storeErr)
		}
		if st != nil {
			// 初始 admin 账号（密码来自 ADMIN_INIT_PASSWORD，未配置则随机生成并打印）
			initPwd := os.Getenv("ADMIN_INIT_PASSWORD")
			if initPwd == "" {
				initPwd = genRandomPass(12)
				// ★ B1（2026-09-12 日志脱敏）：随机初始密码不再打印 stdout（journalctl/云日志
				//   长期留存=凭据泄漏面），改写 0600 本机文件，日志仅提示路径。
				pwdFile := filepath.Join(cfg.UserDataDir, "admin-initial-password.txt")
				if werr := os.WriteFile(pwdFile, []byte(initPwd+"\n"), 0o600); werr != nil {
					log.Printf("[init] ⚠️ 未配置 ADMIN_INIT_PASSWORD 且初始密码文件写入失败(%v)：无法登录，请设置 ADMIN_INIT_PASSWORD 后重启", werr)
				} else {
					log.Printf("[init] 未配置 ADMIN_INIT_PASSWORD：随机初始超管密码已写入 %s（chmod 600，登录后立即修改并删除该文件）", pwdFile)
				}
			}
			adminEmail := os.Getenv("ADMIN_EMAIL")
			if err := st.EnsureAdmin(1, "admin", auth.PasswordHash(initPwd), "系统管理员", adminEmail); err != nil {
				log.Printf("警告: admin 账号初始化失败: %v", err)
			}
			_ = st.EnsureBalance(0)
			_ = st.EnsureDefaultPackages(0)
			if err := st.EnsureDefaultPackages(1); err != nil {
				log.Printf("警告: 默认 KB 包初始化失败: %v", err)
			}
			if err := st.EnsureBalance(1); err != nil {
				log.Printf("警告: 默认余额账户初始化失败: %v", err)
			}
		}
	}
	if releaseMigLock != nil {
		releaseMigLock() // 迁移单飞锁：迁移与种子全部完成后释放
	}
	// ★ #41 S3 读数：整段「租户迁移＋tenant.Store 播种＋store.New＋EnsureAdmin/EnsureBalance/
	//   EnsureDefaultPackages×2」都在这一个数里，锁也在这一刻才释放。方案里的 S3-c（迁移短路）
	//   要不要做，只看这一行现网的 ms——**不许**为把它压小去动 acquireMigrateLock 的语义。
	boot.stage("租户与平台迁移播种")

	// ★ P0 修复（2026-09-16 双实例 e2e 实测）：PG 生产方言下存储初始化失败必须 fail-fast。
	//   旧行为退化启动（Store=nil）后：登录/鉴权全 500、USDT 等周期协程空指针 crash，
	//   假活进程占用端口且 /status 仍报 ok（基础设施层健康），比拒绝启动危险得多。
	//   fail-fast 交由 supervisor/滚动发布重试；sqlite 单机开发场景不受影响。
	if config.C.DatabaseDriver == "postgres" && st == nil {
		log.Fatal("[init] PG 方言下平台存储初始化失败，拒绝退化启动（fail-fast，等待重启重试）")
	}

	// ★ 阶段一 PG 切流落地点：--init-db 仅初始化 schema（建表/默认数据）后退出，
	// 供 cutover 脚本在迁移前一次性建立 PG 表结构（含 pgvector 列）。
	if *initDB {
		if config.C.DatabaseDriver == "postgres" {
			log.Printf("[init-db] PostgreSQL schema 已初始化: %s", config.MaskDSN(config.C.DatabaseDSN))
		} else {
			log.Printf("[init-db] SQLite schema 已初始化: %s", cfg.DBPath)
		}
		log.Println("[init-db] 退出（未启动 HTTP 服务）")
		os.Exit(0)
	}

	// 加载知识库向量索引 (.npz)
	npzPath := *kbNpz
	if npzPath != "" {
		idx, err := kb.LoadNPZ(npzPath)
		if err != nil {
			log.Printf("警告: 知识库索引加载失败 %s: %v", npzPath, err)
		} else {
			kbIndex = idx
			log.Printf("知识库向量索引已加载: %d 条", len(idx.IDs))
		}
	}
	// ★ #41 S3 读数：LoadNPZ 读的是本地 13.4 MB npz（解压＋解析全量 float32），
	//   与上面那几段数据库步骤**没有数据依赖**——它若真的贵，S3-b（与迁移段并行）才值得做；
	//   本阶段先按这一行读数决定，不在没有读数时动数据可见性（那是三步里唯一中风险的一步）。
	boot.stage("向量索引LoadNPZ")

	// 创建翻译引擎（挂载 DB 与向量索引）
	eng := engine.NewEngine(cfg, db, kbIndex, ts)
	// ★ S8 敏感词兑底闸：装载平台词包（文件缺失/空=闸口关闭，热加载免重启）
	eng.Sensitive = sensitive.New(cfg.SensitiveWordsFile)
	log.Printf("[sensitive] 词包 %s 词条数=%d（0=兑底闸未启用）", cfg.SensitiveWordsFile, eng.Sensitive.Count())
	eng.NPZPath = npzPath // 向量索引文件路径（重建时写回）
	if st != nil {
		eng.St = st
		// ★ 2026-11-29 S4：语义回译抽检判据（阈值 0/依赖缺失 ⇒ nil，这一档不启用）。
		//   必须排在 eng.St 赋值之后：适配器要读 system_config 判阈值与阶段模型。
		eng.SemEval = newQualitySemanticSampler(cfg, eng, st)
		// ★ 2026-12-16 数字语义认领层（方案《数字语义认领门禁与写法补丁治理》）：
		//   NUM_SEMANTIC_CLAIM=0 / MAX_PER_TICKET=0 / 依赖缺失 ⇒ nil，认领层关闭。
		eng.NumberClaims = newNumberClaimResolver(cfg, eng, st)
	}
	// ★ #41 S3 读数：引擎构造＋敏感词词包装载（本地文件，纯 CPU/IO）。
	boot.stage("引擎与敏感词装载")

	// 加载模型路由策略（system_config.model_routes，admin 可热更新）
	if st != nil {
		// ★ 存量迁移（S0-S1 安全整改）：历史明文的供应商 Key 一次性加密回写，
		//   消除「备份/psql 顺手导出即泄 Key」的敞口（D3 只保证了新保存路径）。
		if v, err := st.GetConfig("model_routes"); err == nil && v != "" {
			var raw []config.ProviderConfig
			if json.Unmarshal([]byte(v), &raw) == nil {
				dirty := false
				for i := range raw {
					if raw[i].APIKey != "" && !strings.HasPrefix(raw[i].APIKey, store.SecretEncPrefix) {
						raw[i].APIKey = store.EncryptSecret(raw[i].APIKey)
						dirty = true
					}
				}
				if dirty {
					if b, e := json.Marshal(raw); e == nil && st.SetConfig("model_routes", string(b)) == nil {
						log.Printf("[init] model_routes 存量明文密钥已加密回写")
					}
				}
			}
		}
		// ★ 模型路由与全局 Key 的水合整体委托给 hydrateLLMKeys（内部走 llmsource.Resolve）：
		//   旧形态在这里自己读一遍 model_routes、解密、赋给 cfg，再另起一段读后台配置——
		//   同一个优先序被抄成两处，运行期热加载就只能覆盖其中一处（㊻ 的根因形态）。
		//   现在读库、解密、停用坏路由、三档取值全在 llmsource 那一把尺子里，
		//   启动期与运行期调的是同一个 Resolve，"重启才生效"从此不再是配置语义的一部分。
		if src := hydrateLLMKeys(cfg, st); src == llmKeyFromNone {
			// 日志文案刻意不含任何 Key 片段：这一行会被 systemd journal 与运维看板原样采集
			log.Println("[llmkey] 三档来源均无可用全局 Key，已落 critical 告警（见 /api/health.llm_global_key）")
		}
		if n := len(cfg.ModelRoutes); n > 0 {
			log.Printf("模型路由策略已加载: %d 条", n)
		}
	}

	// ★ evals 评估器（Judge 用 Online Key；可用 EVALS_JUDGE_KEY 覆盖）。
	// 占位 Key 传空 → 评估器自动禁用，避免必失败的空转调用。
	judgeKey := cfg.OnlineAPIKey
	if cfg.OnlineAPIKeyIsPlaceholder {
		judgeKey = ""
	}
	if v := os.Getenv("EVALS_JUDGE_KEY"); v != "" {
		judgeKey = v // 环境变量优先覆盖
	}
	if st != nil {
		eng.Evals = evals.New(cfg, llm.NewClient(cfg), st, judgeKey)
	}
	// ★ #41 S3 读数：这一段＝model_routes 存量明文一次性加密回写＋LLM 三档来源水合＋评估器构造。
	//   水合委托给 hydrateLLMKeys（内部走 llmsource.Resolve，与运行期热加载同一个构造函数），
	//   它的成本是一次 system_config 读＋若干次解密，**不该是秒级**；若这里是秒级，
	//   要查的是那次读库走的连接池，而不是启动代码。
	boot.stage("LLM配置水合与评估器")

	// 创建 HTTP 服务
	srv := api.NewServer(cfg, eng, db, distDir, st, ts)

	// ★ S5（2026-11-29）：模型失败可观测。
	//   llm 侧只在**上游失败**返回点经 reportLLMError 上报（internal/llm/error_hook.go），
	//   这里把观察者接到 api 层那一个咽喉（RecordModelError：去重 → 平台告警 → 超管站内信）。
	//   注册位置在 NewServer 之后：观察者要写库（CreateAlert / CreateNotificationsBatch），
	//   必须等 Store 装好。重复注册以后一次为准（进程级单例）。
	//   ⚠️ 不注册时 llm 侧一次副作用都不产生——单测/运维工具跑 llm 包不会往库里写站内信。
	llm.SetErrorObserver(srv.RecordModelError)

	// ★ 四期 W4 收口（2026-11-15）：把 outbox relay + consumer 装进组合根。
	//   NewRelay/NewConsumer 此前只在测试里出现（审计 §3.4「买了引擎没装到车上」）。
	//   初始恒关，watchdog 的 "outbox-relay" 槽每轮按 OUTBOX_RELAY / system_config 拨开关。
	//   装配放在 NewServer 之后没问题：槽每轮现取指针，不在启动时捕获。
	if st != nil {
		api.InstallOutboxRelay(st.DB())
	}

	// ★ 四期 W5 收口（2026-11-15）：assist 接待引擎并进主服务进程。
	//   InstallAssistLocal 此前零调用者（审计 §3.3「并进程没有发生」）。
	//   装配失败只 WARN：/assist-api/* 由 handleAssistOpen 回落旧代理，主站照常启动。
	installAssistLocal(cfg, st)

	// ★ 四期 W3 KN9/KN11：装配知识服务客户端（:8791）。
	//   LoadConfig 缺省只补 addr/baseURL/driver，绝不补 DSN；未配 KNOWLEDGE_* 时客户端存在但不可达，
	//   健康面据此报 unavailable（真实可见），不会因「没配就假装绿」掩盖依赖缺失。
	//   同一客户端既用于 /api/health 探针，也用于数据层切读（ServiceRead=on 时销售事实等读口改走它）。
	kc := knowledge.NewClient(knowledge.LoadConfig())
	srv.KnowledgeClient = kc
	if st != nil {
		st.SetKnowledgeClient(kc)
	}

	// ★ 边工作边计费：将实时扣费钩子挂到引擎的 LLM 客户端。
	// 每次 chat/embed 调用产生真实 token 用量后立即扣减租户余额，余额不足即中止翻译，
	// 覆盖即时翻译 / 翻译工单 / OpenAPI 三类入口，杜绝后置计费被取消绕过的白嫖。
	// ★ H7：usage 回调双写——计费 + 路由 token 成本统计（动态权重数据源）
	prevUsage := srv.ChargeUsageRealtime
	eng.LLM.OnUsage = func(ctx context.Context, model string, prompt, completion int64) error {
		eng.ObserveRouteTokens(model, prompt, completion)
		return prevUsage(ctx, model, prompt, completion)
	}
	// ★ H2 术语约束解码能力探测：所有存活主/备 chat 路由均声明 supports_constraints
	//   才启用事前注入（任一不支持即整链路降级 H1，避免 x_term_constraints 打到普通端点）。
	if eng.LLM != nil && len(config.C.ModelRoutes) > 0 {
		supportAll := true
		for _, rt := range config.C.ModelRoutes {
			if rt.APIBase == "" {
				continue
			}
			if !rt.SupportsConstraints {
				supportAll = false
				break
			}
		}
		eng.LLM.SupportsConstraints = supportAll
		if supportAll {
			log.Printf("[init] H2 术语约束解码已启用（全部 %d 条路由声明 supports_constraints）", len(config.C.ModelRoutes))
		}
	}
	// ★ 评估器（evals）使用独立 LLM client：同样挂上计费钩子，
	//   否则 Judge（初翻评估/校对评估）调用不进入 usage_ledger（调用了但白嫖）。
	if eng.Evals != nil {
		eng.Evals.LLM.OnUsage = srv.ChargeUsageRealtime
	}

	// ★ 性能优化 B2/B3：启动实时计量批量落库（把逐 LLM 调用的写事务合并为周期批量），
	//   彻底消除并发翻译下的 SQLITE_BUSY。
	billing.InitGlobalSink(srv.Bill)
	// ★ #41 S3 读数：到这里是「HTTP 服务装配＋计费钩子＋批量落库 sink」，纯构造、不该有网络腿；
	//   这一段若贵，查的是构造期做了取数，而不是构造本身。
	boot.stage("HTTP服务装配与计费钩子")

	// 文件处理依赖健康检查（Python/LibreOffice）
	// ★ #41 S3-a（2026-10-14）：把这一腿挪出 bind 之前的关键路径。它内部串行 fork 4 次 Python
	//   子进程做 import 探测（fpdf／pymupdf／pdf2docx／anydoc），是 1.6G 机器启动期最可疑的
	//   秒级构成（方案 §四·S3-a 实测清单第 9 步；演示单元"约 3.4 秒才 bind"的嫌疑主体）。
	//   ★ 为什么挪出去安全（读代码确认过，不是推测）：CheckHealth 自带 sync.Once，
	//   运行期全部消费方（GetPythonPath／GetLibreOfficePath／anydoc.go 的 AnydocAvail）
	//   都经由同一个入口，首次调用会阻塞等 Once 跑完 ⇒ 每个调用方看到的语义与串行时完全一致，
	//   不存在"读到半成品"；异步化的同时把"环境缺依赖"这条告警从"挡启动"变成"只出声"。
	//   ⚠️ 唯一可观测代价：`[fileproc-health]` 那几行现在出现在服务已监听之后（内容一字不变、
	//   只是时点后移）——发版验收要认这条，别当回归查。
	go func() {
		hcStart := time.Now()
		fileproc.CheckHealth()
		// 后台腿用自己的起点，不与主流程的 stager 抢写 last（那是数据竞争）。
		bootAsyncDone("fileproc依赖自检(后台)", hcStart)
	}()

	// ★ #41 S2（2026-10-14）：启动之前先问 systemd 有没有交来监听 fd。
	//   顺序有讲究：这一句必须排在下面那条启动日志**之前**，因为那条日志要带上
	//   "这一支到底走了接管还是自绑"——走了哪条分支必须由同一个读数说出口，
	//   不许另起一行日志（log 棘轮按 cmd/ 行数计数，见 AGENTS §一·2）。
	sdLn, sdHow := systemdSocketListener()

	log.Printf("能言 v2.0.0-go 服务已启动: http://localhost%s（%s）", *addr, sdHow)
	s := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 30 * time.Second, // 请求头读取超时防慢速攻击
		// ★ 慢 SQL 批 P1④（2026-10-11）：写侧与空闲兜底。刻意**不设 ReadTimeout**——
		// 大文件上传在慢线路上是合法长请求，body 读超时会把正常上传打成套 4xx，代价大于收益。
		// · IdleTimeout：keep-alive 空闲连接 2 分钟回收（现网取证：空闲期连接成组挂在 40 上限下）；
		// · WriteTimeout：30 分钟＝比任何合法同步腿都宽（单任务 25 分钟硬上限在 worker 内，
		//   不占 HTTP 请求），它抓的是"handler 挂死后一直占着连接"那一族，不是给正常流量设的坎。
		//   SSE 走豁免：sseHeaders 里把本请求写超时清成无限（Unwrap 链两层包装器都已配），
		//   所以这条超时**不会**掐翻译流；将来若有新的长流式面，也必须同样在入口清写超时。
		WriteTimeout: 30 * time.Minute,
		IdleTimeout:  2 * time.Minute,
	}

	// 优雅停机：监听 SIGTERM/SIGINT，先停止接收新请求并等待在途请求完成（最多 10 秒）再退出。
	// 保障：systemd restart / 手动重启时正在进行的翻译任务不会被强行掐断，SQLite 数据一致。
	// ★ #55（2026-09-22）：quit 与 signal.Notify 提到 goroutine 外先装好，
	//   这样下面注册的看门狗自愈钩子一定能把信号送进同一条停机链路（不存在「信号先于监听」竞态）。
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGTERM, syscall.SIGINT)

	// ★ 看门狗自愈重启改为「优雅停机」而非后台协程直接 os.Exit（报告 §4.1-10）：
	//   os.Exit 会跳过下面整段停机链路，尤其 billing.DefaultSink.Stop() 的最终批量落库
	//   ——缓冲区里已发生未落库的 LLM 用量会随进程消失（收入泄漏、影子余额与 DB 背离）。
	//   这里只委托「发一个和 systemd 重启完全等价的信号」，停机顺序保持唯一真源在本文件；
	//   api 包侧另有宽限期兜底（超时未退出才 flush + 硬退），确保自愈能力不被委托失败吞掉。
	api.RegisterSelfRestartHook(func(reason string) {
		// 这两条在运行期触发（slog 早已初始化），故走 observability 口径而非标准库 log，
		// 不抬 log.Printf 存量基线（AGENTS.md 二 / 棘轮 cmd/ 盲区已于 #55 补齐）
		observability.Warn(context.Background(), "看门狗请求自愈重启（转 SIGTERM 走优雅停机）", "reason", reason)
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			observability.Error(context.Background(), "向自身发送 SIGTERM 失败，进程将由 api 侧宽限期兜底硬退出", "err", err.Error())
		}
	})

	go func() {
		sig := <-quit
		log.Printf("收到退出信号 %v，正在优雅停机…", sig)
		// ★ 停机顺序修正（2026-09-16 账务缺陷）：必须先 Shutdown 等在途请求排空，
		//   再 Stop 计量 sink。旧顺序先 Stop 后 Shutdown——Stop 已做最终 flush 且 flusher
		//   协程退出，但随后最长 10s 窗口内 Record() 仍继续入缓冲（Record 不检查 stop 态），
		//   这批真实 LLM 用量永不落库不扣费（收入泄漏 + 影子余额与 DB 背离）。
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.Shutdown(ctx); err != nil {
			log.Printf("优雅停机超时，强制退出: %v", err)
			s.Close()
		}
		billing.DefaultSink.Stop() // 在途请求已排空：做最终批量落库后退出 flusher
		log.Println("服务已安全退出")
	}()

	// pprof 诊断端点（三期）：仅绑定本机回环地址，外网/反代不可达。
	// 用途：内存增长定位（curl 127.0.0.1:18787/debug/pprof/heap > heap.out 后 go tool pprof 分析）。
	// 端口可经 PPROF_ADDR 覆盖；设为 off 关闭。
	pprofAddr := os.Getenv("PPROF_ADDR")
	if pprofAddr == "" {
		pprofAddr = "127.0.0.1:18787"
	}
	// ★ D-8（2026-09-29）：这条 mux 一直没有鉴权，安全属性全靠「没人把 PPROF_ADDR 改成 0.0.0.0」。
	//   现在启动期就判：非回环且无 PPROF_TOKEN → FATAL 拒启（对齐 REQUIRE_PROD_SECRETS 范式，
	//   不做「打印告警继续跑」——对外裸奔的 /debug/pprof 是能被直接拿来提 token 的面）。
	//   判定与包装抽到 pprof_guard.go（纯函数，单测不真起端口就能覆盖四态）。
	pprofToken := os.Getenv("PPROF_TOKEN")
	if err := pprofGuard(pprofAddr, pprofToken); err != nil {
		log.Fatalf("[init] pprof 配置不安全，拒绝启动: %v", err)
	}
	if !strings.EqualFold(pprofAddr, "off") {
		go func() {
			mux := http.NewServeMux()
			mux.HandleFunc("/debug/pprof/", httppprof.Index)
			mux.HandleFunc("/debug/pprof/cmdline", httppprof.Cmdline)
			mux.HandleFunc("/debug/pprof/profile", httppprof.Profile)
			mux.HandleFunc("/debug/pprof/symbol", httppprof.Symbol)
			mux.HandleFunc("/debug/pprof/trace", httppprof.Trace)
			srv := &http.Server{Addr: pprofAddr, Handler: pprofAuth(pprofToken, mux), ReadHeaderTimeout: 10 * time.Second}
			log.Printf("pprof 诊断端点已启动: http://%s/debug/pprof/（回环直连免鉴权；非回环必须带 %s）", pprofAddr, "X-PPROF-Token")
			if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Printf("pprof 端点启动失败（不影响主服务）: %v", err)
			}
		}()
	}

	// ★ #41 S3 的**总判据读数**：这一行的 total_ms 就是「进程起点 → 能服务」，
	//   也即 socket activation 下重启窗口里 backlog 排队的上限时长（方案 §四·S3 验收第 1 条）。
	//   S3-b（LoadNPZ 并行）要不要做、S3-c（迁移短路）要不要做，只看这里与上面各段的 ms，
	//   不许拿"读代码推的估计"当投入依据——那正是在最便宜的环节优化最贵地方的老路子。
	boot.stage("可服务（listener就绪）")

	// ★ #41 S2：有 systemd 交来的 fd 就用它 Serve，没有就回退今天的 ListenAndServe。
	//   这一句是本批唯一的行为改动点，也是"停 socket 单元即刻回现状"的那条兜底腿。
	if err := serveHTTP(s, sdLn); err != nil && err != http.ErrServerClosed {
		log.Fatalf("HTTP 服务启动失败: %v", err)
	}
}

// genRandomPass 生成 n 位随机密码（大写+小写+数字混合，初始密码临时用）。
func genRandomPass(n int) string {
	if n < 8 {
		n = 8
	}
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	out := make([]byte, n)
	for i := range out {
		idx, err := rand.Int(rand.Reader, big.NewInt(int64(len(charset))))
		if err != nil {
			out[i] = 'a'
			continue
		}
		out[i] = charset[idx.Int64()]
	}
	return string(out)
}

// migrateAdvisoryKey 迁移单飞锁键（translator 专属，避免与其他应用锁冲突）。
const migrateAdvisoryKey = int64(620250916)

// acquireMigrateLock PG 迁移单飞锁（2026-09-16 运维整改）：
// 滚动发布时第二实例在 pg_try_advisory_lock 上排队，等第一实例迁移+种子完成后
// 才开始跑自己的迁移链，消除 CREATE INDEX/回填/去重 DELETE 的并发竞态。
// 会话级锁：持锁专用连接断开（进程退出）即自动释放；最长排队 10 分钟后放行并告警。
// 返回 release 必须在迁移段结束后调用；获取失败时返回空函数（不阻塞启动）。
func acquireMigrateLock(d *sql.DB) (release func()) {
	ctx := context.Background()
	conn, err := d.Conn(ctx)
	if err != nil {
		log.Printf("[migrate] 迁移单飞锁取专用连接失败（跳过单飞，风险自负）: %v", err)
		return func() {}
	}
	deadline := time.Now().Add(10 * time.Minute)
	for {
		var ok bool
		if qerr := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", migrateAdvisoryKey).Scan(&ok); qerr != nil {
			log.Printf("[migrate] pg_try_advisory_lock 失败（跳过单飞，风险自负）: %v", qerr)
			_ = conn.Close()
			return func() {}
		}
		if ok {
			log.Printf("[migrate] 迁移单飞锁已获取（key=%d）", migrateAdvisoryKey)
			break
		}
		if time.Now().After(deadline) {
			log.Printf("[migrate] ⚠️ 迁移单飞锁等待超时 10 分钟，继续执行（确认另一实例未卡死）")
			break
		}
		log.Printf("[migrate] 另一实例迁移中，1s 后重试…")
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	return func() {
		if _, uerr := conn.ExecContext(context.Background(), "SELECT pg_advisory_unlock($1)", migrateAdvisoryKey); uerr != nil {
			log.Printf("[migrate] 迁移单飞锁释放失败（连接关闭将自动释放）: %v", uerr)
		}
		_ = conn.Close()
	}
}

// isLoopbackListen 判断监听地址是否仅绑定回环（127.0.0.1/[::1]/localhost:port）。
// 空 host（":8787"）视为全网卡监听 → 非回环。★ S1 生产判定用。
func isLoopbackListen(addr string) bool {
	host := addr
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		host = addr[:i]
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	if hps, err := net.LookupHost(host); err == nil && len(hps) > 0 {
		for _, ip := range hps {
			if parsed := net.ParseIP(ip); parsed == nil || !parsed.IsLoopback() {
				return false
			}
		}
		return true
	}
	return false
}

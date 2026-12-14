// ============ 本文件职责中文说明 ============
// 运行时配置：定义 LLM 供应商路由（ProviderConfig / ModelRoutes 多模型路由权重策略）、
// 翻译/Embedding 模型、模型降级（Hunyuan fallback、首调用超时、熔断阈值）、
// 相似度阈值、目录路径、采样参数等；提供 Default() 默认配置（密钥全部来自环境变量，
// 未配置时生成随机临时值并打告警，不泄露任何硬编码密钥），
// 以及从 config.json / 环境变量覆盖配置的加载逻辑。
// ========================================
// Package config 提供运行时配置：定义 LLM 供应商路由、模型降级与熔断、
// 相似度阈值、采样参数、目录路径等全局配置，并提供默认值与环境变量/配置文件加载逻辑。
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ProviderConfig LLM 供应商路由项（模型路由策略）
type ProviderConfig struct {
	Provider string `json:"provider"` // 供应商标识（用于计量成本核算）
	APIBase  string `json:"api_base"` // 供应商 API 基地址
	APIKey   string `json:"api_key"`  // 供应商 API 密钥
	Model    string `json:"model"`    // 该供应商下使用的模型名
	Weight   int    `json:"weight"`   // 权重，越高越优先（0 表示仅作 fallback）
	// ★ 2026-11-22：该账户的配额读数（RPM/TPM，0=未声明）。同端点同模型配多把 Key 时，
	//   引擎按调用轮次均衡分拨，避免单账户 RPM 撞顶；字段为可选，老配置零值行为不变。
	RPM int `json:"rpm,omitempty"`
	TPM int `json:"tpm,omitempty"`
	// ★ H2：供应商声明支持术语约束解码（logit/guided 扩展）。全部启用路由都为 true 时，
	//   引擎随请求注入 x_term_constraints；否则保持 H1 事后强制闭环（双轨降级）。
	SupportsConstraints bool `json:"supports_constraints"`
	// ★ B5（方案 B Phase 2 能力位）：供应商声明支持「自动前缀缓存」（隐式命中型，
	//   DeepSeek/OpenAI/通义/豆包路线——无需任何请求体改动，前缀逐字节一致即命中）。
	//   本期只做声明位：供 Phase 3 灰度窗格按路由统计 cached/prompt 比与 TTFT，
	//   不做需额外 API 的显式缓存对象管理（Gemini cachedContent 一类，防存储费倒挂）。
	SupportsCache bool `json:"supports_cache"`
}

// 流程阶段标识（stage_models 的键）
const (
	StageKBMatch   = "kb_match"   // 知识库匹配兜底翻译
	StageAIInitial = "ai_initial" // 初翻
	StageEvals     = "evals"      // LLM-as-Judge 评估（旧键，兼容保留）
	StageReview    = "review"     // 审校

	// 业务五阶段（面向流程的模型配置）
	StageKBEmbed      = "kb_embed"      // 知识库 Embed 向量模型
	StageInitialEvals = "initial_evals" // 初翻 Evals 评估模型
	StageReviewEvals  = "review_evals"  // 校对 Evals 评估模型

	// ★ 2026-10-04（R-1 修法 D 收尾）：kb_screen 此前只在 engine/kb_screen.go 里以
	//   字面量出现，既没登记、管理台也就配不了这一档（引擎确实在读它）。
	//   登记进名单后它与其他阶段同源；此前那种「代码里有、名单里没有」的键正是
	//   「引擎会用、运营看不见」的配置黑洞形态。
	StageKBScreen = "kb_screen" // 知识库候选筛查（批量判"这条术语值不值得入库"）

	// ★ 2026-10-28 主方案 §8：OCR 文本 AI 判定与补偿（只吃清洗层标出的 uncertain/quarantine 行）。
	//   走 model_routes/stage_models，运营可在管理台单独配一个便宜的小模型；
	//   未配置时引擎回退全局主模型（同其它 stage 的既有口径）。
	StageOcrFix = "ocr_fix"

	// ★ 2026-11-07 引导页「自由描述 → 候选字段」判定档（一期产品面 X 组）。
	//   ⚠️ 这一档**不适用**上面那句"未配置时回退全局主模型"：它的活是按 JSON 抽取，与 ③ 同形，
	//   而 §21 的 ocr_fix 现网实证已经证明「拿全局**翻译**模型干判定题」= 全是 tokens:0 白等满预算。
	//   所以 engine/onboard_draft.go 只认这一档的显式配置，没配就一次都不拨（fail-open 出空草稿）。
	//   登记进本名单＝管理台读面/写面自动出现第 ⑨ 张卡（两份名单都从这一处派生，见 AllStages 注释）。
	StageOnboardDraft = "onboard_draft"
)

// ★ R-1 修法 D（2026-10-04）：阶段键的**单一事实源**。
//
// 为什么要这一份函数而不是各处写死清单：管理台读面白名单（api/admin_models.go
// 的 handleStageModels）此前是手抄的五项，漏了 kb_match ⇒ 运营**看不见也配不了**
// 这一档；而保存面又是覆盖式全量提交，「看不见」直接等于「被删掉」。
// 引擎侧确实在用 kb_match（orchestrator/workflow.go、engine/file.go、engine/text.go
// 都以 StageKBMatch 取模），所以这是「引擎会用、管理台看不见」的配置黑洞。
// 规则：**新增任何取模点必须先登记到这里**，读面与写面都从这一份派生。
//
// 含 StageEvals（旧键）：它仍被 evals.New 当作 initial/review 之外的历史回落读，
// 不进管理台卡片也无妨——写面现在对「本次未提交的键」做保留合并，不会再被抹掉。
func AllStages() []string {
	return []string{
		StageKBMatch, StageAIInitial, StageKBEmbed,
		StageInitialEvals, StageReview, StageReviewEvals, StageKBScreen, StageEvals, StageOcrFix,
		StageOnboardDraft,
	}
}

// StageCandidate 阶段内单个候选模型（阶段内多模型故障切换的一档）。
// 字段与 StageModel 主档一致，weight 用于阶段内定主次（降序，越大越优先）。
// 注意：api_key 存库时为 enc:v1: 密文，读出后由调用方解密。
type StageCandidate struct {
	Provider string `json:"provider"`      // 供应商标识（计量分组用，可为空自动推断）
	APIBase  string `json:"api_base"`      // OpenAI 兼容 API 基地址
	APIKey   string `json:"api_key"`       // API 密钥（为空继承全局默认密钥；存库为密文）
	Model    string `json:"model"`         // 模型名
	Weight   int    `json:"weight"`        // 阶段内主次，降序；相等时按配置顺序
	RPM      int    `json:"rpm,omitempty"` // 该账户每分钟请求配额（0=未声明）
	TPM      int    `json:"tpm,omitempty"` // 该账户每分钟 token 配额（0=未声明）
}

// StageModel 单个流程阶段的模型配置（stage_models 中的一项）。
//
// ★ 向后兼容（2026-11-21 阶段内多模型）：
//   - 旧的「单模型」形态只有 provider/api_base/api_key/model 四个字段，Candidates 为空——
//     引擎与后端一律按「只有主档一个候选」处理，行为与此前完全相同。
//   - 新形态在 Candidates 里列出阶段内的备用模型；主档 + Candidates 一起按 Weight 降序
//     参与阶段内故障切换。主档自身也有 Weight（默认 0，即最低优先），便于统一排序。
type StageModel struct {
	Provider   string           `json:"provider"`             // 供应商标识（计量分组用，可为空自动推断）
	APIBase    string           `json:"api_base"`             // 该阶段主模型 LLM API 基地址（必填才启用该阶段独立模型）
	APIKey     string           `json:"api_key"`              // 该阶段主模型 API 密钥（为空继承全局默认密钥；存库为密文）
	Model      string           `json:"model"`                // 该阶段主模型名（必填才启用该阶段独立模型）
	Weight     int              `json:"weight"`               // 主档在阶段内的主次（降序）；单模型形态忽略
	RPM        int              `json:"rpm,omitempty"`        // 该账户每分钟请求配额（0=未声明，同 StageCandidate）
	TPM        int              `json:"tpm,omitempty"`        // 该账户每分钟 token 配额（0=未声明，同 StageCandidate）
	Candidates []StageCandidate `json:"candidates,omitempty"` // 阶段内备用模型列表（可选，空=单模型形态）
}

// HasCandidates 该阶段是否配置了阶段内多模型（主档 + 至少一个备用）
func (s StageModel) HasCandidates() bool { return len(s.Candidates) > 0 }

// StageModels 各流程阶段模型配置映射（system_config 键 "stage_models"）
// 键为流程阶段标识（kb_match / ai_initial / evals / review）。
type StageModels map[string]StageModel

// SSOProviderConfig 单 IdP 配置（阶段六：企业身份联合登录）。
// Type 取值：oidc（标准 OpenID Connect 发现）/ feishu（飞书）/ dingtalk（钉钉）。
type SSOProviderConfig struct {
	Name            string `json:"name"`              // 提供方标识（路由用，如 "azure"、"feishu"）
	DisplayName     string `json:"display_name"`      // 前端展示名（如 "Azure AD"）
	Type            string `json:"type"`              // oidc / feishu / dingtalk
	ClientID        string `json:"client_id"`         // OAuth2 / OIDC client_id
	ClientSecret    string `json:"client_secret"`     // client_secret
	Issuer          string `json:"issuer"`            // oidc 发现文档基地址（Type=oidc 必填）
	AuthURL         string `json:"auth_url"`          // 非 oidc 时手动指定授权端点
	TokenURL        string `json:"token_url"`         // 非 oidc 时手动指定令牌端点
	UserinfoURL     string `json:"userinfo_url"`      // 非 oidc 时手动指定用户信息端点
	RedirectURL     string `json:"redirect_url"`      // 回调地址（需与 IdP 注册一致）
	Scopes          string `json:"scopes"`            // 空格分隔的作用域（缺省 openid email profile）
	AutoProvision   bool   `json:"auto_provision"`    // 无匹配账号时自动按邮箱开通（默认 false）
	DefaultTenantID int64  `json:"default_tenant_id"` // 自动开通归属租户（缺省 1）
}

// OriginAPIKey* 是在线翻译密钥的**来源档位**（字段 Config.OnlineAPIKeyOrigin 的取值）。
// 词面值与 internal/llmsource 的 From* 常量逐字一致：那边是「一次解析结果的来源」，这边是「进程配置里
// 这把密钥的来源锚点」，两侧用两套拼法会让同一行日志里出现两种词，运维排障要先翻译一遍。
// 为什么在这里再写一份字面量而不是引用 llmsource：llmsource 依赖本包，本包反向 import 它就是循环依赖
// （AGENTS §一·1.3「禁止基础包 import internal/store」同族形态）。
const (
	OriginAPIKeyEnv   = "env"   // 启动时环境变量真给了密钥 ⇒ 只有这一档有"库不许覆盖"的优先级
	OriginAPIKeyDB    = "db"    // 来自 system_config.online_api_key（启动水合／管理台保存写回的都算）
	OriginAPIKeyRoute = "route" // 来自模型路由主路由带的密钥
	OriginAPIKeyNone  = "none"  // 三档皆空 ⇒ 现值是随机占位符（调用必 401）
)

// Config 保存运行时配置（等价于 Python lib.py 的模块级配置）
type Config struct {
	// 翻译 LLM（SiliconFlow）
	OnlineAPIBase string // 在线翻译 API 基地址
	OnlineAPIKey  string // 在线翻译 API 密钥
	OnlineModel   string // 在线翻译默认模型

	// OnlineAPIKeyIsPlaceholder 标记 OnlineAPIKey 是否为启动时生成的随机占位值
	//（环境变量未配置）。占位 Key 调用外部 LLM 必失败，依赖方（如 Evals）应据此禁用。
	OnlineAPIKeyIsPlaceholder bool
	// OnlineAPIKeyOrigin 是「这个 Key 是从哪一档来的」的**构造期来源锚点**（★ 2026-10-05 〇-AR 第 5 波补腿）。
	// 取值见 OriginAPIKey* 常量；只有启动时环境变量真给了密钥才是 OriginAPIKeyEnv。
	//
	// 为什么要单独一个来源字段、不拿 IsPlaceholder 反推：占位标记是**派生状态**，
	// 水合（llmsource.Snapshot.ApplyTo）与管理台保存都会把它翻成 false，
	// 于是「库里读来的 Key」在后续解析里长得和「env 配的 Key」一模一样——
	// env 档的优先级会短路库读，结果就是**启动那一刻从库里水合来的那份把这台永久钉死在旧值上**，
	// 运营之后在管理台改 Key 这台永远不跟（现网实证：演示单元启动日志 `上游模型配置已热加载 from=env`，
	// 而它的 env 根本没配 SILICONFLOW_API_KEY，同一段启动日志前一行就是「未配置…已生成随机占位 Key」）。
	OnlineAPIKeyOrigin string
	OnlineTimeout      int // 在线调用超时秒数

	// 模型路由策略：按权重选主模型，失败后按顺序降级。空则用 Online* 单供应商。
	ModelRoutes []ProviderConfig // 多供应商路由列表（权重路由/降级链）

	// Embedding（默认 SiliconFlow BAAI/bge-m3；可通过 kb_embed 阶段覆盖）
	EmbedAPIBase string // Embedding API 基地址
	EmbedAPIKey  string // Embedding API 密钥
	EmbedModel   string // Embedding 模型名（如 BAAI/bge-m3，1024 维）

	// 模型降级
	HunyuanMTModel       string          // Hunyuan 多语翻译模型名
	HunyuanFallbackModel string          // Hunyuan 不支持语种或失败时的降级模型
	HunyuanMTLangCode    map[string]bool // Hunyuan 支持的目标语言代码集合
	// HunyuanFirstTimeoutSec Hunyuan 主模型首次调用超时秒数；超时立即降级到 fallback
	HunyuanFirstTimeoutSec int

	// 主模型熔断恢复
	BreakerThreshold   int // 连续失败多少次触发熔断（默认 5）
	BreakerCoolDownSec int // 熔断冷却秒数（默认 1800）

	// 用户数据目录
	UserDataDir        string // 用户数据根目录
	DBPath             string // 知识库 SQLite 路径
	SensitiveWordsFile string // ★ S8 敏感词包文件路径（一行一词，# 注释；mtime 热加载）
	EmbPath            string // 向量文件路径（npz）
	IndexStamp         string // 索引时间戳文件路径

	// 数据库后端（P0-3 起点：SQLite→PostgreSQL 可切换基石）
	// DatabaseDriver：后端驱动，"sqlite"（默认）或 "postgres"。
	// DatabaseDSN：postgres 连接串；sqlite 后端忽略（改用 DBPath）。
	DatabaseDriver string
	DatabaseDSN    string

	// 连接池参数（仅 postgres 生效；sqlite 单写者忽略）
	DBMaxOpenConns           int
	DBMaxIdleConns           int
	DBConnMaxLifetimeMinutes int

	// Redis（阶段二：分布式锁/信号量/配额计数；空=未启用，自动降级进程内实现）
	RedisAddr     string // Redis 地址（如 127.0.0.1:6379）；空则禁用
	RedisPassword string // Redis 密码（空则无密码）

	// SSO / OIDC（阶段六：企业身份联合登录）。SSOProviders 为空则未启用。
	SSOProviders   []SSOProviderConfig // 各 IdP 配置（oidc/feishu/dingtalk）
	SSOFrontendURL string              // 登录成功后重定向的前端基址（如 https://app.example.com）

	// 上传/输出目录
	UploadDir string // 上传文件目录
	OutputDir string // 输出文件目录

	// 采样参数
	HunyuanTemp       float64 // 主模型温度
	HunyuanTopP       float64 // 主模型 top_p
	HunyuanTopK       int     // 主模型 top_k
	HunyuanRepetition float64 // 主模型重复惩罚
	FallbackTemp      float64 // 降级模型温度（低温度保证确定性）

	// 相似度阈值
	HighSim  float64 // 语义命中高相似阈值（默认 0.90）
	MedSim   float64 // 参考例句中等相似阈值（默认 0.75）
	TopK     int     // 语义检索返回条数
	TopFuzzy int     // 模糊匹配返回条数

	// 语义命中要求命中行中文与输入达到的 CJK 字符重叠率；
	// 低于该值视为"语义相近但非同一句"，不直接替换翻译，改走模型
	SemHitCharOverlap float64 // CJK 字符重叠率下限（默认 0.55）

	// 管理后台访问凭证（租户管理接口鉴权）
	// ★ H6 竞速路由：true 时对「pro/异步非流式」调用启用主/次供应商对冲
	//   （慢分位触发，先成者胜）。默认关，灰度验证成本后再放开。
	// ★ H7 成本/延迟感知动态选路：按路由实时 P95/错误率/token 成本调权重。
	DynamicRouting bool
	HedgeEnabled   bool
	HedgeDelayMs   int // 对冲基础延迟（有 P50 样本时取 max(基础值, 1.5×P50)，上限 8s）

	// ★ H4：工单反馈 TM 自动入库的 QA 预筛分数线（0-100）。
	//   ScreenPair 得分 >= 阈值 → 直写正式 TM；低于阈值 → 进 tm_review 人审池。
	//   0 表示用默认 80（保证达标率 >80% 的同时拦截数字/占位符错误）。
	TMFeedbackMinQAScore int

	AdminToken string

	// CORS 允许的跨域来源（同源部署无需配置；前后端分离时通过 CORS_ALLOWED_ORIGINS 环境变量指定，逗号分隔）
	CORSOrigins []string
}

// DefaultDatabaseDriver 默认数据库后端（P0-3：当前为 SQLite，后续可切换 PostgreSQL）。
const DefaultDatabaseDriver = "sqlite"

// C 保存最近一次 Default() 返回的全局配置指针；供无需显式传参的深层调用
// （如 kb.Open 经连接器选择驱动）读取数据库后端配置。仅作只读用途。
var C *Config

// HunyuanMTLangSet 返回支持的语言代码集合
func HunyuanMTLangSet() map[string]bool {
	return map[string]bool{
		"zh": true, "en": true, "fr": true, "pt": true, "es": true, "ja": true,
		"tr": true, "ru": true, "ar": true, "ko": true, "th": true, "it": true,
		"de": true, "vi": true, "ms": true, "id": true, "tl": true, "hi": true,
		"zh_hant": true, "pl": true, "cs": true, "nl": true, "km": true,
		"my": true, "fa": true, "gu": true, "ur": true, "te": true, "mr": true,
		"he": true, "bn": true, "ta": true, "uk": true, "bo": true, "kk": true,
		"mn": true, "ug": true, "yue": true,
	}
}

// TRANSLATE_LANGS：知识库匹配+AI 完整覆盖的 34 种语言（2026-09-01 扩列：
// 在原 9 语基础上补齐用户侧 34 语口径，IsKBLang 逐语言门控 KB 检索层）
var TranslateLangs = []string{"en", "ru", "ar", "es", "pt", "fr", "kk", "de", "zh_hant",
	"ja", "ko", "th", "tr", "it", "pl", "sv", "ms", "id_lang", "vi", "mn", "nl", "uk",
	"hi", "fa", "he", "el", "my", "km", "lo", "tl", "gu", "ur", "te", "mr"}

// ALL_LANGS：DB 语言列（34 列，2026-09-01 由 16 列扩到 34）
// 顺序即 tm_segments 建表/查询扫描契约顺序：保持原有 16 列在前，新增 18 列在后，
// 与 kb/db.go langCols / scanRow / Stats 等一一对应，勿随意调序。
var AllLangs = []string{"en", "ru", "ar", "es", "pt", "fr", "kk", "de", "zh_hant",
	"ms", "id_lang", "th", "tr", "it", "pl", "sv",
	"ja", "ko", "vi", "mn", "nl", "uk", "hi", "fa", "he", "el", "my", "km", "lo", "tl",
	"gu", "ur", "te", "mr"}

// LangNames：语言代码 → 中文名
// ★ #23（2026-09-19）：新增 "zh"——外语→简体中文方向的目标语言展示名
// （纯模型直翻路径 TranslateOtherLang 用这个名字组织提示词与前端回显；
// 注意 zh 刻意不进 TranslateLangs/AllLangs，那两张表是 KB/TM 列契约口径）
var LangNames = map[string]string{
	"en": "英语", "ru": "俄语", "ar": "阿拉伯语", "es": "西班牙语", "pt": "葡萄牙语",
	"fr": "法语", "kk": "哈萨克语（哈萨克斯坦）", "de": "德语", "zh_hant": "繁体中文", "zh": "简体中文",
	"ms": "马来语", "id_lang": "印尼语", "th": "泰语", "tr": "土耳其语",
	"it": "意大利语", "pl": "波兰语", "sv": "瑞典语",
	"ja": "日语", "ko": "韩语", "mn": "蒙古语", "vi": "越南语", "id": "印尼语",
	"nl": "荷兰语", "uk": "乌克兰语", "hi": "印地语", "fa": "波斯语", "he": "希伯来语",
	"el": "希腊语", "my": "缅甸语", "km": "柬埔寨语", "lo": "老挝语", "tl": "菲律宾语",
	"gu": "古吉拉特语", "ur": "乌尔都语", "te": "泰卢固语", "mr": "马拉地语",
	"bn": "孟加拉语", "ta": "泰米尔语", "bo": "藏语", "ug": "维吾尔语", "yue": "粤语",
}

// LangNamesEn：语言代码 → 英文名（与 LangNames 同源，供英文界面使用；★ #23 同步补 zh）
var LangNamesEn = map[string]string{
	"en": "English", "ru": "Russian", "ar": "Arabic", "es": "Spanish", "pt": "Portuguese",
	"fr": "French", "kk": "Kazakh (Kazakhstan)", "de": "German", "zh_hant": "Traditional Chinese", "zh": "Chinese (Simplified)",
	"ms": "Malay", "id_lang": "Indonesian", "th": "Thai", "tr": "Turkish",
	"it": "Italian", "pl": "Polish", "sv": "Swedish",
	"ja": "Japanese", "ko": "Korean", "mn": "Mongolian", "vi": "Vietnamese", "id": "Indonesian",
	"nl": "Dutch", "uk": "Ukrainian", "hi": "Hindi", "fa": "Persian", "he": "Hebrew",
	"el": "Greek", "my": "Burmese", "km": "Khmer", "lo": "Lao", "tl": "Filipino",
	"gu": "Gujarati", "ur": "Urdu", "te": "Telugu", "mr": "Marathi",
	"bn": "Bengali", "ta": "Tamil", "bo": "Tibetan", "ug": "Uyghur", "yue": "Cantonese",
}

// KBFlag：KB 语言对应的国旗
var Flags = map[string]string{
	"en": "🇬🇧", "ru": "🇷🇺", "ar": "🇸🇦", "es": "🇪🇸", "pt": "🇵🇹",
	"fr": "🇫🇷", "kk": "🇰🇿", "de": "🇩🇪", "zh_hant": "🇹🇼",
}

// Default 返回默认配置（密钥一律从环境变量读取，未配置时生成随机临时值并告警）
func Default() *Config {
	// 代码级默认值集中定义（字段区不可内插）：供应商端点/模型、熔断与采样阈值、相似度与 CORS 白名单
	c := &Config{
		OnlineAPIBase:          "https://api.siliconflow.cn/v1",
		OnlineAPIKey:           os.Getenv("SILICONFLOW_API_KEY"),
		OnlineModel:            "tencent/Hunyuan-MT-7B",
		OnlineTimeout:          120,
		EmbedAPIBase:           "https://api.siliconflow.cn/v1",
		EmbedAPIKey:            getenvFirst("ONLINE_API_KEY", "SILICONFLOW_API_KEY"),
		EmbedModel:             "BAAI/bge-m3",
		HunyuanMTModel:         "tencent/Hunyuan-MT-7B",
		HunyuanFallbackModel:   "THUDM/GLM-4-9B-0414",
		HunyuanFirstTimeoutSec: 30,
		DynamicRouting:         os.Getenv("DYNAMIC_ROUTING") == "1",
		HedgeEnabled:           os.Getenv("HEDGE_ENABLED") == "1",
		HedgeDelayMs:           getenvInt("HEDGE_DELAY_MS", 1500),
		TMFeedbackMinQAScore:   80,
		BreakerThreshold:       5,
		BreakerCoolDownSec:     1800,
		HunyuanMTLangCode:      HunyuanMTLangSet(),
		HunyuanTemp:            0.7,
		HunyuanTopP:            0.6,
		HunyuanTopK:            20,
		HunyuanRepetition:      1.05,
		FallbackTemp:           0.1,
		HighSim:                0.90,
		MedSim:                 0.75,
		TopK:                   4,
		TopFuzzy:               3,
		SemHitCharOverlap:      0.55,
		AdminToken:             "",
		// 默认仅允许本地开发来源；生产同源部署（Caddy 反代）不受影响。
		// 同时包容 Vite 默认 5173 与本项目 start.sh -f 实际使用的 5174（修复开发态 /api 跨域失败）。
		CORSOrigins: []string{"http://localhost:5173", "http://127.0.0.1:5173",
			"http://localhost:5174", "http://127.0.0.1:5174", "http://localhost:8080"},
	}

	// ★ 密钥安全：不再内置任何硬编码密钥。
	// 未配置环境变量时生成随机临时值，保证进程可用但不泄露真实凭证；
	// 随机 Key 调用外部 LLM 会鉴权失败，属预期行为（提示通过环境变量配置）。
	if c.OnlineAPIKey == "" {
		c.OnlineAPIKey = "sk-" + randHex(16) // 随机占位，避免硬编码
		c.OnlineAPIKeyIsPlaceholder = true
		log.Println("[config] 警告: 未配置 SILICONFLOW_API_KEY，已生成随机占位 Key（LLM 调用将失败）")
	}
	// ★ 来源锚点只在构造期钉一次（〇-AR 第 5 波补腿）：此后水合／管理台保存改的是**值**，
	//   不许把来源一起改写成 env——否则 llmsource 的「env 优先」会把这台钉死在它启动时水合到的旧值上。
	//   另一档也必须显式钉成 none：留空串会让"这台没配 env"和"字段还没被写过"两种状态同形，
	//   读到空串的人只能靠猜（而本批缺陷的根恰好就是"用派生状态反推来源"）。
	if c.OnlineAPIKey != "" && !c.OnlineAPIKeyIsPlaceholder {
		c.OnlineAPIKeyOrigin = OriginAPIKeyEnv
	} else {
		c.OnlineAPIKeyOrigin = OriginAPIKeyNone
	}
	if c.EmbedAPIKey == "" {
		c.EmbedAPIKey = randHex(24) // 随机占位
		log.Println("[config] 警告: 未配置 ONLINE_API_KEY，已生成随机占位 Key（Embedding 调用将失败）")
	}
	if v := os.Getenv("ADMIN_TOKEN"); v != "" {
		c.AdminToken = v
	} else {
		// 未配置时随机生成管理凭证，避免默认值泄露
		c.AdminToken = randHex(24)
		log.Println("[config] 警告: 未配置 ADMIN_TOKEN，已生成随机管理凭证（回调校验将无法通过）")
	}
	// 环境变量逐项覆盖：CORS 允许来源（逗号分隔，空项剔除），未配置保留本地开发默认
	if v := os.Getenv("CORS_ALLOWED_ORIGINS"); v != "" {
		// 逗号分隔的来源列表；空项剔除
		var origins []string
		for _, o := range strings.Split(v, ",") {
			if o = strings.TrimSpace(o); o != "" {
				origins = append(origins, o)
			}
		}
		c.CORSOrigins = origins
	}
	// API 端点/密钥/模型名环境变量覆盖（ONLINE_MODEL 同步改主模型与 Hunyuan 模型）
	if v := os.Getenv("ONLINE_API_BASE"); v != "" {
		c.OnlineAPIBase = v
	}
	if v := os.Getenv("EMBED_API_BASE"); v != "" {
		c.EmbedAPIBase = v
	}
	if v := os.Getenv("EMBED_API_KEY"); v != "" {
		c.EmbedAPIKey = v
	}
	if v := os.Getenv("EMBED_MODEL"); v != "" {
		c.EmbedModel = v
	}
	if v := os.Getenv("ONLINE_MODEL"); v != "" {
		c.OnlineModel = v
		c.HunyuanMTModel = v
	}
	// 数据目录与派生路径：UserDataDir 缺省回退用户应用支持目录，随后拼出词表/DB/索引/上传/输出路径
	if v := os.Getenv("USER_DATA_DIR"); v != "" {
		c.UserDataDir = v
	}
	if c.UserDataDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "."
		}
		c.UserDataDir = filepath.Join(home, "Library", "Application Support", "能言")
	}
	c.SensitiveWordsFile = filepath.Join(c.UserDataDir, "sensitive_words.txt")
	if v := os.Getenv("SENSITIVE_WORDS_FILE"); v != "" {
		c.SensitiveWordsFile = v
	}
	c.DBPath = filepath.Join(c.UserDataDir, "tm.sqlite3")
	c.EmbPath = filepath.Join(c.UserDataDir, "tm_embeddings.npz")
	c.IndexStamp = filepath.Join(c.UserDataDir, ".index_stamp")
	c.UploadDir = filepath.Join(c.UserDataDir, "_uploads")
	c.OutputDir = filepath.Join(c.UserDataDir, "_output")

	// 数据库后端（★ S1 决策 2026-09-12）：环境变量 DB_DRIVER/DB_DSN 选型；开发默认 sqlite（仅回环，
	// 由 main.go S1 闸口强制生产 postgres），生产统一 PostgreSQL。
	if v := os.Getenv("DB_DRIVER"); v != "" {
		c.DatabaseDriver = v
	} else if c.DatabaseDriver == "" {
		c.DatabaseDriver = DefaultDatabaseDriver
	}
	if v := os.Getenv("DB_DSN"); v != "" {
		c.DatabaseDSN = v
	}
	// Redis（阶段二）：REDIS_ADDR 非空即启用分布式能力，空则降级进程内。
	if v := os.Getenv("REDIS_ADDR"); v != "" {
		c.RedisAddr = v
	}
	if v := os.Getenv("REDIS_PASSWORD"); v != "" {
		c.RedisPassword = v
	}
	// SSO / OIDC（阶段六）：SSO_PROVIDERS 为 JSON 数组（SSOProviderConfig 列表）；
	// SSO_FRONTEND_URL 为登录成功后重定向的前端基址。
	if v := strings.TrimSpace(os.Getenv("SSO_PROVIDERS")); v != "" {
		var providers []SSOProviderConfig
		if err := json.Unmarshal([]byte(v), &providers); err != nil {
			log.Printf("[config] SSO_PROVIDERS 解析失败（应为 JSON 数组）：%v", err)
		} else {
			c.SSOProviders = providers
		}
	}
	if v := strings.TrimSpace(os.Getenv("SSO_FRONTEND_URL")); v != "" {
		c.SSOFrontendURL = v
	}
	// ★ PostgreSQL 后端强校验（阶段一切流落地）：选型 postgres 但缺 DSN 直接拒绝，
	// 避免「启动后才发现连不上」的半吊子状态（此前缺省回退 sqlite，会静默写错库）。
	if c.DatabaseDriver == "postgres" && strings.TrimSpace(c.DatabaseDSN) == "" {
		log.Fatal("[config] 已选择 PostgreSQL 后端（DB_DRIVER=postgres），但 DB_DSN 为空，无法连接数据库；请在 secrets.env 配置 DB_DSN 后重启")
	}
	// 连接池（仅 postgres 生效）：经环境变量可调，未配置由 db.Open 取默认（MaxOpen=20）
	if v := os.Getenv("DB_MAX_OPEN_CONNS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.DBMaxOpenConns = n
		}
	}
	if v := os.Getenv("DB_MAX_IDLE_CONNS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.DBMaxIdleConns = n
		}
	}
	if v := os.Getenv("DB_CONN_MAX_LIFETIME_MIN"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.DBConnMaxLifetimeMinutes = n
		}
	}

	C = c // 暴露为全局只读配置，供连接器等深层调用读取
	return c
}

// LoadConfigFromJSON 尝试从项目根/可执行目录加载 config.json（model 字段）
func (c *Config) LoadConfigFromJSON(exeDir string) {
	paths := []string{
		filepath.Join(exeDir, "config.json"),
		filepath.Join(exeDir, "..", "config.json"),
		"config.json",
	}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var m map[string]interface{}
		if json.Unmarshal(data, &m) == nil {
			if model, ok := m["model"].(string); ok && model != "" {
				c.OnlineModel = model
				c.HunyuanMTModel = model
			}
		}
		return
	}
}

// getenvFirst 依次读取多个环境变量，返回首个非空值。
// getenvInt 环境变量整型读取（缺省/非法回退 def）。
func getenvInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// getenvFirst 按给定键名顺序返回第一个非空环境变量值。
func getenvFirst(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

// randHex 生成 n 字节随机数并以十六进制字符串返回（密钥占位 / 临时凭证生成）。
func randHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// 随机源不可用时回退固定值（仅用于占位，不用于安全边界）
		return strings.Repeat("0", n*2)
	}
	return hex.EncodeToString(buf)
}

// MaskDSN 数据源掩码（★ B1 日志脱敏，2026-09-12）：抹掉连接串中的密码段，
// 供启动日志安全打印 DSN。支持两种形态：
//   - URL：postgres://user:password@host/db → postgres://user:****@host/db
//   - key=value：password=xxx / passfile 等 → password=****
//
// 参数：dsn=原始连接串；返回脱敏后的可打印形式。
func MaskDSN(dsn string) string {
	if dsn == "" {
		return ""
	}
	// URL 形态：scheme://user:pass@
	if i := strings.Index(dsn, "://"); i >= 0 {
		rest := dsn[i+3:]
		if at := strings.Index(rest, "@"); at >= 0 {
			userinfo := rest[:at]
			if c := strings.Index(userinfo, ":"); c >= 0 {
				return dsn[:i+3] + userinfo[:c] + ":****" + rest[at:]
			}
		}
	}
	// key=value 形态
	if idx := strings.Index(dsn, "password="); idx >= 0 {
		end := len(dsn)
		if sp := strings.IndexAny(dsn[idx:], " \t'\""); sp > 0 {
			end = idx + sp
		}
		return dsn[:idx] + "password=****" + dsn[end:]
	}
	return dsn
}

// MaskEmail 邮箱打码（★ B1）：a***@domain（本地名仅保留首字符）。
// 参数：email=原始邮箱；返回脱敏形式（不含 @ 时整体保留前 2 字符+***）。
func MaskEmail(email string) string {
	if email == "" {
		return ""
	}
	if at := strings.Index(email, "@"); at > 0 {
		return email[:1] + "***" + email[at:]
	}
	if len(email) > 2 {
		return email[:2] + "***"
	}
	return "***"
}

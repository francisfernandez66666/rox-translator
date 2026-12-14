// ============ admin_models.go · 职责说明 ============
// api 包内部实现文件。
// =============================================
package api

// ============ 本文件职责中文说明 ============
// 模型配置 / 模型路由策略 / 策略参数（handleModels / handleModelRoutes / handlePolicy 系列）
// 安全要点：全部接口仅超管可访问（requireAdminUser）；模型与策略属平台级配置，
// 租户管理员无权读写。所有写操作均记录审计日志（LogAudit）。
// ========================================

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"

	"translator/internal/config"
	apierrors "translator/internal/errors"
	"translator/internal/llmsource"
	"translator/internal/secret"
	"translator/internal/store"
	"translator/internal/tenant"
)

// ============ 密钥静态加密辅助（评审整改 D3） ============
//
// 库内 system_config.model_routes / stage_models 的 api_key 一律以 enc:v1: AES-GCM
// 密文落库（密钥派生自 JWT_SECRET）；内存/热同步链路使用明文；前端只见过掩码。

// loadRoutesDecrypted 读取 model_routes 并解密为明文副本。
func (s *Server) loadRoutesDecrypted() []config.ProviderConfig {
	rs := []config.ProviderConfig{}
	if s.Store == nil {
		return rs
	}
	if v, e := s.Store.GetConfig("model_routes"); e == nil && v != "" {
		_ = json.Unmarshal([]byte(v), &rs)
		for i := range rs {
			rs[i].APIKey = store.DecryptSecret(rs[i].APIKey)
			if rs[i].APIKey == "" && strings.HasPrefix(v, "enc:") {
				log.Printf("[models] 路由 %s(%s) 密钥解密失败（疑 JWT_SECRET 轮换未同步），已跳过", rs[i].Provider, rs[i].Model)
			}
		}
	}
	return rs
}

// encryptRoutes 入库前加密副本的 api_key（不改原切片）。
func encryptRoutes(rs []config.ProviderConfig) []config.ProviderConfig {
	out := make([]config.ProviderConfig, len(rs))
	copy(out, rs)
	for i := range out {
		out[i].APIKey = store.EncryptSecret(out[i].APIKey)
	}
	return out
}

// ============ 掩码回填的可用性判据（方案 F4，2026-12-13 工单152） ============
//
// 为什么这三条要收成一处：三个写侧（全局/路由/阶段卡）都在做"提交的是掩码 ⇒ 回填库内旧值"，
// 而回填源本身可能就是掩码（库里存量 model_routes[1] 就是 12 字符掩码）。旧写法把这个
// "源可用吗"的判定各写一份，于是改一处、另两处照旧把掩码当明文写回去——
// 一次"保存成功"掩盖掉一条永不可用的路由（AGENTS §一·11「多把尺子」那一族）。

// usableOldKey 回填源的判据：非空 ∧ 非掩码。传入值必须已是**解密后的明文**
// （路由/阶段卡由调用方先解；全局槽用 decryptUsableOldKey）。
func usableOldKey(old string) bool {
	return strings.TrimSpace(old) != "" && !secret.IsSecretMasked(old)
}

// decryptUsableOldKey 给全局槽用：online_api_key 落库是 enc:v1: 密文，先解再判可用。
// 返回值 ok=false 时调用方必须 400 整批拒收（顺序照 §一·3：校验全在第一个 SetConfig 之前）。
func decryptUsableOldKey(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return "", false
	}
	plain := store.DecryptSecret(raw)
	if !usableOldKey(plain) {
		return "", false
	}
	return plain, true
}

// findRouteKeyByIdentity 按 api_base+model 双字段在旧路由里找密钥（F4 第 3 条的身份匹配退路）。
func findRouteKeyByIdentity(old []config.ProviderConfig, base, model string) (string, bool) {
	for _, o := range old {
		if o.APIBase == base && o.Model == model {
			return o.APIKey, true
		}
	}
	return "", false
}

// backfillRouteKeys 回填 merged[off:] 那一族（req.Routes）的掩码密钥。
//
// 对齐规则（F4 第 3 条）：`len(oldRoutes) == len(rows)` 才按位置对齐（面板整表回传是既有契约）；
// 否则退回 api_base+model 身份匹配；仍匹配不到 ⇒ 返回 error（由调用方 400，库内零改动）。
// 禁止"猜一个最近似的"——那会把掩码填成别人的 Key，401 被读成"Key 失效"。
func backfillRouteKeys(merged []config.ProviderConfig, off int, oldRoutes []config.ProviderConfig) error {
	rows := merged[off:]
	align := len(oldRoutes) == len(rows)
	for i := range rows {
		if !hasMask(rows[i].APIKey) {
			continue
		}
		var oldKey string
		var ok bool
		if align {
			oldKey, ok = oldRoutes[i].APIKey, true
		} else {
			oldKey, ok = findRouteKeyByIdentity(oldRoutes, rows[i].APIBase, rows[i].Model)
		}
		if !ok || !usableOldKey(oldKey) {
			return fmt.Errorf("第 %d 条路由的密钥是掩码值且库内没有可用密钥：请在面板重填该条路由密钥，或清空该条并停用", i+1)
		}
		rows[i].APIKey = oldKey
	}
	return nil
}

// backfillRoutesByIdentity handleModelRoutesSave 的既有口径：按 api_base+model 身份回填。
// F4 只给它补"源可用吗"那一道判——命中后旧值本身是掩码/空的，一律 400，不许把掩码当源。
func backfillRoutesByIdentity(routes []config.ProviderConfig, old []config.ProviderConfig) error {
	for i := range routes {
		if !hasMask(routes[i].APIKey) {
			continue
		}
		oldKey, ok := findRouteKeyByIdentity(old, routes[i].APIBase, routes[i].Model)
		if !ok || !usableOldKey(oldKey) {
			return fmt.Errorf("第 %d 条路由的密钥是掩码值且库内没有可用密钥：请在面板重填该条路由密钥，或清空该条并停用", i+1)
		}
		routes[i].APIKey = oldKey
	}
	return nil
}

// findStageCandKeyByIdentity 阶段卡候选的身份匹配（api_base+model）。
func findStageCandKeyByIdentity(old []config.StageCandidate, base, model string) (string, bool) {
	for _, o := range old {
		if o.APIBase == base && o.Model == model {
			return o.APIKey, true
		}
	}
	return "", false
}

// --- 阶段内多模型（stage_models 的 Candidates）加解密辅助 ---
// 主档与每个候选的 api_key 都要同样处理，统一在这里做，避免两处逻辑分叉。

// decryptStage 把阶段主档 + 所有候选的 api_key 从密文解成明文（返回副本，不改入参）。
func decryptStage(sm config.StageModel) config.StageModel {
	sm.APIKey = store.DecryptSecret(sm.APIKey)
	for i := range sm.Candidates {
		sm.Candidates[i].APIKey = store.DecryptSecret(sm.Candidates[i].APIKey)
	}
	return sm
}

// encryptStage 把阶段主档 + 所有候选的 api_key 加密（返回副本，不改入参）。
func encryptStage(sm config.StageModel) config.StageModel {
	sm.APIKey = store.EncryptSecret(sm.APIKey)
	if len(sm.Candidates) > 0 {
		cands := make([]config.StageCandidate, len(sm.Candidates))
		copy(cands, sm.Candidates)
		for i := range cands {
			cands[i].APIKey = store.EncryptSecret(cands[i].APIKey)
		}
		sm.Candidates = cands
	}
	return sm
}

// maskStage 把阶段主档 + 所有候选的 api_key 掩码（返回副本，不改入参）。
func maskStage(sm config.StageModel) config.StageModel {
	sm.APIKey = maskKey(sm.APIKey)
	if len(sm.Candidates) > 0 {
		cands := make([]config.StageCandidate, len(sm.Candidates))
		copy(cands, sm.Candidates)
		for i := range cands {
			cands[i].APIKey = maskKey(cands[i].APIKey)
		}
		sm.Candidates = cands
	}
	return sm
}

// llmKeyState 查询某个以密文落库的密钥配置（如 embed_api_key）的当前状态。
//   - 入参 key：system_config 中的配置键名（其值应为 store.EncryptSecret 产生的 enc:v1: 密文）。
//   - 返回 (是否已设置, 脱敏后的掩码)：未配置/解密失败均返回 (false, "")。
//
// 用途：在「全局模型」tab 的 GET 接口中向前端返回密钥是否已配置及掩码展示，
//
//	避免将真实密钥明文回传到前端。
func (s *Server) llmKeyState(key string) (bool, string) {
	// 从 system_config 读取密文（为空或读取失败视为未配置）
	v, err := s.Store.GetConfig(key)
	if err != nil || v == "" {
		return false, ""
	}
	// 解密（密钥派生自 JWT_SECRET；解密失败返回空串，同样视为未配置）
	dec := store.DecryptSecret(v)
	if dec == "" {
		return false, ""
	}
	// 解密成功：对明文做掩码（仅首尾若干字符可见）后返回
	return true, maskKey(dec)
}

// handleModels 读取模型配置（仅超管）：
// 读取全局配置（全局默认单模型 + system_config.model_routes 全局路由）。
//
// 返回 model 单模型 + routes 多供应商路由。
func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	if _, err := s.requireAdminUser(r); err != nil {
		// 未登录 401／等级不足 403（★ F-64③ 批 I-10：旧写法两条都回 403，前端只在 401 走重登录链路）
		s.writeAuthzError(w, r, err)
		return
	}
	// 读全局配置（★ 〇-AR 第 5 波「每台热加载」：三件套读的是**这台此刻生效的快照**，不是开机 cfg）
	// 快照读点统一走 liveLLM（本包唯一入口，见 llmsource_read.go 文件头）。
	// 为什么管理台也要惰性重探：这一页是运营"改完想立刻看一眼有没有生效"的那个面，
	// 只等下一次翻译请求才换快照的话，它会一直显示旧值＝"我配了但你说是空的"，
	// 于是运营反复保存、甚至去重启进程。探测本身有默认 5 秒节流，不会把这一页打成读库风暴。
	// 路由表本身仍读库内原文（loadRoutesDecrypted）：编辑面要显示"存着什么"，
	// 含被快照停用的坏路由——把停用路由从表里抹掉，等于让运营下一次整表保存时把它永久删掉。
	snap := s.liveLLM(r.Context())
	base := snap.OnlineAPIBase
	key := snap.OnlineAPIKey
	model := snap.OnlineModel
	routes := s.loadRoutesDecrypted()
	if routes == nil {
		routes = []config.ProviderConfig{}
	}
	maskedRoutes := make([]config.ProviderConfig, 0, len(routes))
	for _, rt := range routes {
		rt.APIKey = maskKey(rt.APIKey)
		maskedRoutes = append(maskedRoutes, rt)
	}
	// ★ LLM Key 合并：除原有的「在线模型」单模型与多供应商路由外，
	//   本接口额外返回 Embedding 密钥（KB 向量重建用）的状态，供「全局模型」tab 渲染。
	// 读取 embed_api_key 是否已配置及其掩码（库内为密文，这里解密后脱敏）。
	embSet, embMask := s.llmKeyState("embed_api_key")
	// 翻译密钥是否已真实配置：占位随机 Key（未配置环境变量时生成的 sk-xxxx）视为「未配置」，
	// 避免前端把占位 Key 误判为已生效，导致翻译实际失败却显示正常。
	// 判据取快照的 Placeholder（构造期来源标记，与 /api/health 的 llm_global_key 同一把尺子）。
	transSet := key != "" && !snap.Placeholder
	writeJSON(w, 200, map[string]interface{}{"success": true,
		// model：在线翻译/工单任务密钥（api_key 已掩码；set 表示是否真实配置）
		"model":     map[string]interface{}{"api_base": base, "api_key": maskKey(key), "model": model, "set": transSet},
		"embedding": map[string]interface{}{"set": embSet, "masked": embMask, "api_base": s.Cfg.EmbedAPIBase},
		"routes":    maskedRoutes})
}

// handleModelsSave 保存模型配置（仅超管）：
// 保存全局配置——单模型字段（api_base+model）作为主路由合并写入 model_routes，
// 并热更新运行配置；routes 全量覆盖全局路由。
//
// 支持多供应商路由（ChatGPT/Gemini 等 OpenAI 兼容端点）。
func (s *Server) handleModelsSave(w http.ResponseWriter, r *http.Request) {
	u, err := s.requireAdminUser(r)
	if err != nil {
		// 未登录 401／等级不足 403（★ F-64③ 批 I-10：旧写法两条都回 403，前端只在 401 走重登录链路）
		s.writeAuthzError(w, r, err)
		return
	}
	var req struct {
		APIBase string                  `json:"api_base"` // 模型 API 基础地址（在线翻译用；可为空=不修改）
		APIKey  string                  `json:"api_key"`  // 在线翻译/工单任务 API Key（掩码值不覆盖原密钥）
		Model   string                  `json:"model"`    // 在线翻译模型名称
		Routes  []config.ProviderConfig `json:"routes"`   // 多供应商路由（可为空=清空；平台统一网关多供应商调度）
		// ★ LLM Key 合并（2026-08-27）：将原本独立的 /api/admin/llm-key 接口功能并入本接口
		EmbedAPIKey  string `json:"embed_api_key"`  // KB 向量重建用的 Embedding Key（掩码值不覆盖原密钥）
		EmbedAPIBase string `json:"embed_api_base"` // Embedding 网关地址（如智谱 …/api/paas/v4）
		// clear_keys：显式清空某个密钥作用域，取值 "translation"（在线翻译 Key）或 "embedding"（向量重建 Key）。
		// 前端「清除」按钮即发送该字段，避免把空串误当作「清空」而误删。
		ClearKeys []string `json:"clear_keys"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrValidation, "请求格式错误"))
		return
	}
	// 保存全局配置
	if s.Store == nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrInternal, "平台存储未初始化"))
		return
	}
	// 读取现有全局路由并解密（库内为 enc:v1: 密文或历史明文，回填需明文）
	oldRoutes := s.loadRoutesDecrypted()
	// 构建新路由列表：单模型字段优先作为主路由（api_base+model 非空），其余来自 routes
	merged := make([]config.ProviderConfig, 0, len(req.Routes)+1)
	off := 0 // 合并列表前面 prepend 的全局项条数（0 或 1）
	if req.APIBase != "" && req.Model != "" {
		// ★ 方案 F4 第 3 条去重（2026-12-13 工单152）：req.Routes 里若已有同一条 global 项，
		//   不再 prepend 第二条——否则每保存一次列表长一条，运营看到的"路由表"会自己增生。
		dup := false
		for _, rt := range req.Routes {
			if rt.Provider == "global" && rt.APIBase == req.APIBase && rt.Model == req.Model {
				dup = true
				break
			}
		}
		if !dup {
			merged = append(merged, config.ProviderConfig{
				Provider: "global", APIBase: req.APIBase, APIKey: req.APIKey, Model: req.Model, Weight: 100,
			})
			off = 1
		}
	}
	for _, rt := range req.Routes {
		// ★ B5（方案 B Phase 2 同批必修）：结构体透传，不再逐字段手构——
		//   旧写法会静默吞掉 ProviderConfig 的新能力位（SupportsConstraints 曾被丢过，
		//   SupportsCache 若同样处理将永远存不进库）。
		merged = append(merged, rt)
	}
	// ★ 方案 F4（2026-12-13 工单152）：掩码回填**不许以掩码为源**，且回填必须"同槽"。
	//
	// 旧写法（下方已被替换的那段）按 `merged[i] ↔ oldRoutes[i]` 同一下标回填，
	// 并假定"合并列表结构与库内一致"。这个前提有两个不成立的入口：
	//  ① 路由 tab 的保存口（handleModelRoutesSave）从不 prepend 全局项 ⇒ oldRoutes[0] 是第一条真路由；
	//     「全局模型」tab 保存时 merged[0]（全局槽）会拿到**别家路由的 Key**，401 归因指向"Key 失效"。
	//  ② 列表自增：库里有全局项时同一份 mForm 会拼出 [全局] + [全局, 路由…]，每保存一次多一条。
	// 覆盖顺序：先判全局槽（只从 online_api_key 取），再回填路由那一族（长度断言 / 身份匹配 / 拒）。
	if off == 1 && hasMask(merged[0].APIKey) {
		// 全局槽的密钥只从 online_api_key 回填，**绝不从 oldRoutes 借**。
		// 键名从 llmsource 常量抄（AGENTS §一·3⑥ 第一条：按字段名直觉拼键名会落在探测清单外）。
		raw, _ := s.Store.GetConfig(llmsource.KeyOnlineKey)
		plain, okKey := decryptUsableOldKey(raw)
		if !okKey {
			s.writeError(w, r, apierrors.New(apierrors.ErrValidation,
				"全局模型的密钥是掩码值且库内没有可用密钥：请在面板重填全局模型密钥，或清除后重配"))
			return
		}
		merged[0].APIKey = plain
	}
	if err := backfillRouteKeys(merged, off, oldRoutes); err != nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrValidation, err.Error()))
		return
	}
	// ★ 入库前整体加密（评审整改 D3：库内不再存任何明文供应商 Key）
	//
	// ★★ 顺序是这一段的修法本体（〇-AR 第 5 波，㊻ 的另一半）：**先落库、落成了才碰进程侧**。
	// 旧写法把 `s.Cfg.ModelRoutes = merged` 排在 SetConfig 之前，于是写库失败当场 500 返回时，
	// 这一台的内存里已经是客户没提交成功的那份配置，库里还是旧的——
	// 同一租户在两台实例上会拿到两套上游（一台按新配置、其余按库跑），
	// 而且表现是"保存失败但有些请求已经变了"，比整批没生效更难归因。
	b, _ := json.Marshal(encryptRoutes(merged))
	if err := s.Store.SetConfig("model_routes", string(b)); err != nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrInternal, publicErrMessage(r.Context(), err)))
		return
	}
	// 清空作用域先处理：clear_keys 指定的密钥直接从库里删（先于写入，避免刚写又被清）
	for _, sc := range req.ClearKeys {
		if sc == "translation" {
			// 清除在线翻译 Key：库内三项（密钥/网关/模型）置空
			_ = s.Store.SetConfig("online_api_key", "")
			_ = s.Store.SetConfig("online_api_base", "")
			_ = s.Store.SetConfig("online_model", "")
		}
		if sc == "embedding" {
			// 清除 Embedding Key：库内密钥/网关置空
			_ = s.Store.SetConfig("embed_api_key", "")
			_ = s.Store.SetConfig("embed_api_base", "")
		}
	}
	// 在线翻译 Key 持久化：仅在非空且非掩码时写入（掩码串表示前端未改动、保留原值）。
	if req.APIKey != "" && !hasMask(req.APIKey) {
		_ = s.Store.SetConfig("online_api_key", store.EncryptSecret(req.APIKey))
	}
	if req.APIBase != "" {
		_ = s.Store.SetConfig("online_api_base", req.APIBase)
	}
	if req.Model != "" {
		_ = s.Store.SetConfig("online_model", req.Model)
	}
	// Embedding Key 持久化（KB 向量重建用）：同样仅在非空且非掩码时写入，密文落库。
	if req.EmbedAPIKey != "" && !hasMask(req.EmbedAPIKey) {
		_ = s.Store.SetConfig("embed_api_key", store.EncryptSecret(req.EmbedAPIKey))
	}
	if req.EmbedAPIBase != "" {
		_ = s.Store.SetConfig("embed_api_base", req.EmbedAPIBase)
	}
	// —— 以下全部是"库已经写成这样了"才做的本进程同步（★ 热同步用明文）——
	// 若单模型字段非空，同时更新全局默认单模型（引擎回退链的最终兜底）
	if req.APIBase != "" {
		s.Cfg.OnlineAPIBase = req.APIBase
	}
	if req.APIKey != "" && !hasMask(req.APIKey) {
		s.Cfg.OnlineAPIKey = req.APIKey
		s.Cfg.OnlineAPIKeyIsPlaceholder = false
		// ★ 来源锚点跟着值一起改（〇-AR 第 5 波现网补腿）：这一把是**刚写进库的**，不是 env 给的。
		//   留着旧档位（env 配置过的部署上就是 "env"）会让本进程后面每一次解析都短路库读，
		//   于是"这台只认这次保存的值、以后库里再怎么改都不跟"——正是本波要消灭的机群分叉。
		s.Cfg.OnlineAPIKeyOrigin = config.OriginAPIKeyDB
	}
	if req.Model != "" {
		s.Cfg.OnlineModel = req.Model
	}
	// 清除作用域的进程侧腿：运行配置恢复占位/清空。
	// ⚠️ 这一条不许跟着"库读回来"那条统一路径走：环境变量那档优先于库，
	//    本进程 cfg 里此刻装的还是启动期那把 Key，光删库里的行它不会自己松手，
	//    "清除"按钮就会变成点了没反应（表现和缺陷本体一样是"配置与实际不符"）。
	for _, sc := range req.ClearKeys {
		if sc == "translation" {
			s.Cfg.OnlineAPIKey = ""
			s.Cfg.OnlineAPIKeyIsPlaceholder = true
			// 清除＝这把 Key 的来源没了；档位不一起改的话，下一轮解析仍按旧档位短路（同上条补腿）
			s.Cfg.OnlineAPIKeyOrigin = config.OriginAPIKeyNone
		}
		if sc == "embedding" {
			s.Cfg.EmbedAPIKey = ""
		}
	}
	// Embedding 一族的进程侧现值（不在 llmsource 快照射程内，仍按字段同步）
	if req.EmbedAPIKey != "" && !hasMask(req.EmbedAPIKey) {
		s.Cfg.EmbedAPIKey = req.EmbedAPIKey
	}
	if req.EmbedAPIBase != "" {
		s.Cfg.EmbedAPIBase = req.EmbedAPIBase
	}
	// ★ 把本进程的"当前生效"整体换成刚写库这一份（〇-AR 第 5 波「每台热加载」的写入侧）。
	// 为什么还要 Publish：热加载腿是**惰性**的（引擎取配置时才按 TTL 探库），
	// 若这里不发，改完配置的这一台要等到下一次翻译请求（且超过 TTL）才换上新配置，
	// 而管理台紧接着的 GET 就已经在读快照了——"我保存了但它显示旧的"。
	// PublishFrom 同时钉住"这份是从这座库读的、什么时候读的"，TTL 节流因此不会白探一次库。
	// 其余实例不必重启：它们各自的 TTL 探测探到指纹变化即换上新快照。
	// ApplyTo 保留的是既有口径：路由与三件套仍回写运行配置——启动期一次性判定
	// （H2 能力位探测）与 Embedding 一族还在问 cfg，B5 那条能力位热同步断言也钉在这上面。
	if s.Cfg != nil {
		snap := llmsource.Resolve(s.Cfg, s.Store)
		snap.ApplyTo(s.Cfg)
		llmsource.PublishFrom(s.Store, snap)
	}
	s.Store.LogAudit(s.effTenant(r, u), u.ID, "model_save", "system", fmt.Sprintf("%d 条全局路由", len(merged)))
	writeJSON(w, 200, map[string]interface{}{"success": true})
}

// handleModelRoutes 读取模型路由策略（super_admin）。★ 输出掩码（评审整改 D3）
func (s *Server) handleModelRoutes(w http.ResponseWriter, r *http.Request) {
	if _, err := s.requireAdminUser(r); err != nil {
		// 未登录 401／等级不足 403（★ F-64③ 批 I-10：旧写法两条都回 403，前端只在 401 走重登录链路）
		s.writeAuthzError(w, r, err)
		return
	}
	routes := s.loadRoutesDecrypted()
	masked := make([]config.ProviderConfig, len(routes))
	for i, rt := range routes {
		rt.APIKey = maskKey(rt.APIKey)
		masked[i] = rt
	}
	writeJSON(w, 200, map[string]interface{}{"success": true, "routes": masked})
}

// handleModelRoutesSave 保存模型路由策略（仅超管）
// 覆盖式保存：全量提交，空数组表示清空路由回退单供应商 Online* 配置。
func (s *Server) handleModelRoutesSave(w http.ResponseWriter, r *http.Request) {
	u, err := s.requireAdminUser(r)
	if err != nil {
		// 未登录 401／等级不足 403（★ F-64③ 批 I-10：旧写法两条都回 403，前端只在 401 走重登录链路）
		s.writeAuthzError(w, r, err)
		return
	}
	var req struct {
		Routes []config.ProviderConfig `json:"routes"` // 模型路由全量配置（空数组=清空路由回退单供应商）
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrValidation, "请求格式错误"))
		return
	}
	// 校验：非空时必须每条含 api_base/model/api_key
	for i, rt := range req.Routes {
		if rt.APIBase == "" || rt.Model == "" {
			s.writeError(w, r, apierrors.New(apierrors.ErrValidation, fmt.Sprintf("第 %d 条路由缺少 api_base/model", i+1)))
			return
		}
		if rt.Provider == "" {
			req.Routes[i].Provider = "global"
		}
	}
	// 掩码密钥不覆盖：保留原值（旧库读出后先解密再回填）
	// ★ 方案 F4：命中旧值后还要判**旧值本身可用**（非空∧非掩码），不合格 400 整批不收——
	//   旧写法只判"提交的是掩码"，库里那条若本身就是掩码就原样再写回，路由继续静默停用。
	if len(req.Routes) > 0 {
		old := s.loadRoutesDecrypted()
		if err := backfillRoutesByIdentity(req.Routes, old); err != nil {
			s.writeError(w, r, apierrors.New(apierrors.ErrValidation, err.Error()))
			return
		}
	}
	// ★ 入库加密（评审整改 D3）；★ 〇-AR 第 5 波：先落库，落成才同步本进程（与 handleModelsSave 同口径）
	b, _ := json.Marshal(encryptRoutes(req.Routes))
	if err := s.Store.SetConfig("model_routes", string(b)); err != nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrInternal, publicErrMessage(r.Context(), err)))
		return
	}
	// 把"当前生效"整份换成刚写库这一份：其余实例靠各自的 TTL 探测追上来，这一台立刻到位。
	// ApplyTo 同 handleModelsSave：路由与三件套要回写 cfg（启动期判定与既有 B5 断言都读那里），
	// 但必须在 SetConfig 成功之后——旧写法先改 cfg 再写库，写库失败就留下"这台新、库旧"的分叉。
	if s.Cfg != nil {
		snap := llmsource.Resolve(s.Cfg, s.Store)
		snap.ApplyTo(s.Cfg)
		llmsource.PublishFrom(s.Store, snap)
	}
	s.Store.LogAudit(s.effTenant(r, u), u.ID, "model_routes_save", "system", fmt.Sprintf("%d 条", len(req.Routes)))
	writeJSON(w, 200, map[string]interface{}{"success": true})
}

// ============ 各流程阶段模型配置（仅超管） ============

// handleStageModels 读取各流程阶段模型配置（仅超管）。
// 返回的档位**一律从 config.AllStages() 派生**（★ R-1 修法 D，2026-10-04）：
// 旧写法在这里手抄五项、漏了 kb_match，而引擎确实拿 kb_match 取模
// （orchestrator/workflow.go 与 engine/file.go、engine/text.go），于是运营既看不见也配不了；
// 又因为保存面是覆盖式提交，"看不见"直接等于"每次保存都把它删掉"。
// 现在读面缺项也补一个空档返回，前端才能把它渲染出来。
func (s *Server) handleStageModels(w http.ResponseWriter, r *http.Request) {
	if _, err := s.requireAdminUser(r); err != nil {
		// 未登录 401／等级不足 403（★ F-64③ 批 I-10：旧写法两条都回 403，前端只在 401 走重登录链路）
		s.writeAuthzError(w, r, err)
		return
	}
	stages := config.StageModels{}
	if s.Store != nil {
		if v, err := s.Store.GetConfig("stage_models"); err == nil && v != "" {
			_ = json.Unmarshal([]byte(v), &stages)
			// ★ 库内密文 → 明文后再掩码输出（评审整改 D3）；主档 + 所有候选一起解
			for k := range stages {
				stages[k] = decryptStage(stages[k])
			}
		}
	}
	// 掩码所有 API Key 再返回（密钥仅保存后返回一次）；输出的档位＝config.AllStages() 派生
	out := config.StageModels{}
	for _, k := range config.AllStages() {
		out[k] = maskStage(stages[k])
	}
	writeJSON(w, 200, map[string]interface{}{"success": true, "stages": out})
}

// handleStageModelsSave 保存各流程阶段配置（仅超管）。
// 语义（★ R-1 修法 D，2026-10-04 从「整表替换」改为「按提交键合并」）：
//   - 本次提交里出现过的键：有 api_base+model 即覆盖，两者皆空即清空该档（删除键，回落全局/路由）；
//   - 本次没出现的键：保留库里旧值，不再被顺手抹掉（旧形态下客户端少渲染一张卡＝每次保存都删一档真实配置）；
//   - 名单（config.AllStages()）外的键：直接 400 拒收，不再原样落库成永不生效的死配置。
//
// 密钥面：库内密文存储；回显是掩码（sk-****），提交值仍为掩码时按该档旧真值回填，绝不把掩码写回库。
func (s *Server) handleStageModelsSave(w http.ResponseWriter, r *http.Request) {
	u, err := s.requireAdminUser(r)
	if err != nil {
		// 未登录 401／等级不足 403（★ F-64③ 批 I-10：旧写法两条都回 403，前端只在 401 走重登录链路）
		s.writeAuthzError(w, r, err)
		return
	}
	var req struct {
		Stages config.StageModels `json:"stages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrValidation, "请求格式错误"))
		return
	}
	if s.Store == nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrInternal, "平台存储未初始化"))
		return
	}
	// 读取旧配置并解密，掩码密钥保留原值（主档 + 所有候选一起解）
	old := config.StageModels{}
	if v, err := s.Store.GetConfig("stage_models"); err == nil && v != "" {
		_ = json.Unmarshal([]byte(v), &old)
		for k := range old {
			old[k] = decryptStage(old[k])
		}
	}
	// 遍历请求中各阶段配置，做校验与缺省值补全
	// ★ 合法阶段名单只有一份：config.AllStages()（修法 D 的派生源，禁止在此再抄一份字面量）
	allowed := map[string]bool{}
	for _, k := range config.AllStages() {
		allowed[k] = true
	}
	// submitted 必须在下面那个循环**之前**采集：循环里的 delete 会把「这一档本次被清空」
	// 这一事实抹掉，事后按 req.Stages 的键集合判定就会把被清空的档误判成"没提交"而保留旧值。
	submitted := map[string]bool{}
	for k := range req.Stages {
		submitted[k] = true
	}
	for k := range req.Stages {
		sm := req.Stages[k]
		// 名单外的键一律拒：旧写法把任意 JSON 键原样落库，
		// 于是"阶段名拼错"会留下一条永不生效的配置，运营看面板以为配上了（静默坏死）。
		if !allowed[k] {
			// ★ AGENTS §一·8：新增错误响应走统一出口（结构化 code，前端/SDK 才能按 code 分支）
			s.writeError(w, r, apierrors.New(apierrors.ErrValidation, fmt.Sprintf("未知流程阶段 %s", k)))
			return
		}
		if sm.APIBase == "" && sm.Model == "" && len(sm.Candidates) == 0 {
			// 清空该阶段 → 删除键
			delete(req.Stages, k)
			continue
		}
		if sm.APIBase == "" || sm.Model == "" {
			s.writeError(w, r, apierrors.New(apierrors.ErrValidation, fmt.Sprintf("阶段 %s 主模型缺少 api_base 或 model", k)))
			return
		}
		// ★ 方案 B4（2026-12-13 工单152）：rpm/tpm 写侧校验，越界 400 **整批不收**。
		// 0 是真实档位＝"未声明"（不是非法值）；负数是脏值，一并拒收
		// （读侧仍留钳位兜住旁路 SQL 写进来的脏值，两侧边界同一个数）。
		// 上界取 100000 RPM / 10000000 TPM：比任何真实账户配额高两个数量级，
		// 只用来拦"多点了一位"那类笔误，不替运营猜业务上限。
		if sm.RPM < 0 || sm.RPM > 100000 {
			s.writeError(w, r, apierrors.New(apierrors.ErrValidation,
				fmt.Sprintf("阶段 %s 主模型 rpm 超出范围（0–100000）", k)))
			return
		}
		if sm.TPM < 0 || sm.TPM > 10000000 {
			s.writeError(w, r, apierrors.New(apierrors.ErrValidation,
				fmt.Sprintf("阶段 %s 主模型 tpm 超出范围（0–10000000）", k)))
			return
		}
		// 候选必填校验：半成品候选（缺 api_base/model）不能入库参与故障切换
		for ci, c := range sm.Candidates {
			if c.APIBase == "" || c.Model == "" {
				s.writeError(w, r, apierrors.New(apierrors.ErrValidation,
					fmt.Sprintf("阶段 %s 第 %d 个备用模型缺少 api_base 或 model", k, ci+1)))
				return
			}
			if c.RPM < 0 || c.RPM > 100000 {
				s.writeError(w, r, apierrors.New(apierrors.ErrValidation,
					fmt.Sprintf("阶段 %s 第 %d 个备用模型 rpm 超出范围（0–100000）", k, ci+1)))
				return
			}
			if c.TPM < 0 || c.TPM > 10000000 {
				s.writeError(w, r, apierrors.New(apierrors.ErrValidation,
					fmt.Sprintf("阶段 %s 第 %d 个备用模型 tpm 超出范围（0–10000000）", k, ci+1)))
				return
			}
		}
		// 旧的解密态配置（主档 + 候选），用于掩码按位置回填
		oldSM := old[k]

		// provider 缺省补全（主档）
		if sm.Provider == "" {
			sm.Provider = "stage_" + k
		}
		// 掩码回填：主档 key 为掩码 ⇒ 用旧主档真值；候选 key 为掩码 ⇒ 同槽回填。
		//
		// ★ 方案 F4 第 4 条（2026-12-13 工单152）：**不许以掩码为源**，且不许"回填不到就置空"。
		//   旧写法：主档直接取 oldSM.APIKey（它可能就是掩码），候选按**下标**取、下标越界就
		//   `APIKey = ""`——后者把"回填不到"静默写成"继承全局密钥"，运营删掉第一个候选后保存，
		//   第二个候选会拿到被删那条的 Key（用别家的 Key 打自己的端点，401 被读成"Key 失效"）。
		if hasMask(sm.APIKey) {
			if !usableOldKey(oldSM.APIKey) {
				s.writeError(w, r, apierrors.New(apierrors.ErrValidation,
					fmt.Sprintf("阶段 %s 主模型的密钥是掩码值且库内没有可用密钥：请在面板重填该阶段主模型密钥，或清空该阶段", k)))
				return
			}
			sm.APIKey = oldSM.APIKey
		}
		if len(sm.Candidates) > 0 {
			cands := make([]config.StageCandidate, len(sm.Candidates))
			copy(cands, sm.Candidates)
			// 位置对齐只在「条数相等 ∧ 每一对 api_base+model 都等值」时成立。
			alignCands := len(oldSM.Candidates) == len(cands)
			if alignCands {
				for i := range cands {
					if cands[i].APIBase != oldSM.Candidates[i].APIBase || cands[i].Model != oldSM.Candidates[i].Model {
						alignCands = false
						break
					}
				}
			}
			for i := range cands {
				if cands[i].Provider == "" {
					cands[i].Provider = "stage_" + k
				}
				if !hasMask(cands[i].APIKey) {
					continue
				}
				var oldKey string
				var ok bool
				if alignCands {
					oldKey, ok = oldSM.Candidates[i].APIKey, true
				} else {
					oldKey, ok = findStageCandKeyByIdentity(oldSM.Candidates, cands[i].APIBase, cands[i].Model)
				}
				if !ok || !usableOldKey(oldKey) {
					s.writeError(w, r, apierrors.New(apierrors.ErrValidation,
						fmt.Sprintf("阶段 %s 第 %d 个备用模型的密钥是掩码值且库内没有可用密钥：请重填该候选密钥，或删除该候选", k, i+1)))
					return
				}
				cands[i].APIKey = oldKey
			}
			sm.Candidates = cands
		}
		req.Stages[k] = sm
	}
	// ★ 覆盖式的边界（修法 D 配套，2026-10-04）：只有**本次提交里出现过的键**才参与覆盖/删除，
	//   没出现的键保留旧值。旧写法是「整表替换」，客户端只要少渲染一张卡（历史上的 kb_match，
	//   以及旧键 evals），保存一次就把那一档的真实配置从库里抹掉，且面板上看不出发生过什么。
	//   清空某档的正路仍是显式提交该档的空值（上面那条 delete 分支），语义没有变松。
	//   ⚠️ submitted 必须在上面那个循环之前采集：循环里的 delete 会把"提交过"这一事实抹掉，
	//      事后按 req.Stages 的键集合判定会漏判所有被清空的档（把它们当成"没提交"而保留旧值）。
	stored := config.StageModels{}
	for k, sm := range old {
		if !submitted[k] {
			stored[k] = encryptStage(sm) // 旧值已是解密态，回写要重新加密（主档 + 候选）
		}
	}
	for k, sm := range req.Stages {
		stored[k] = encryptStage(sm)
	}
	b, _ := json.Marshal(stored)
	if err := s.Store.SetConfig("stage_models", string(b)); err != nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrInternal, publicErrMessage(r.Context(), err)))
		return
	}
	s.Store.LogAudit(s.effTenant(r, u), u.ID, "stage_models_save", "system", fmt.Sprintf("%d 阶段", len(stored)))
	writeJSON(w, 200, map[string]interface{}{"success": true})
}

// ============ 策略参数（仅超管） ============

// handlePolicy 读取翻译策略参数（仅超管；经 X-Tenant-ID 切换生效租户，未配置回退全局默认）
func (s *Server) handlePolicy(w http.ResponseWriter, r *http.Request) {
	u, err := s.requireAdminUser(r)
	if err != nil {
		// 未登录 401／等级不足 403（★ F-64③ 批 I-10：旧写法两条都回 403，前端只在 401 走重登录链路）
		s.writeAuthzError(w, r, err)
		return
	}
	pc := tenant.PolicyConfig{}
	if s.Ten != nil {
		pc, _ = s.Ten.GetPolicyConfig(s.effTenant(r, u))
	}
	high := pc.HighSim
	med := pc.MedSim
	evals := pc.EvalsPassThreshold
	if high <= 0 {
		high = s.Cfg.HighSim
	}
	if med <= 0 {
		med = s.Cfg.MedSim
	}
	if evals <= 0 {
		evals = 75
	}
	// ★ 跨部门降级检索开关（2026-08-26 KB继承链）：nil=默认开；输出解析后的布尔供前端渲染
	cross := true
	if pc.CrossDeptFallback != nil {
		cross = *pc.CrossDeptFallback == 1
	}
	// ★ 数据回流开关（评审整改 D7）：默认参与共建
	feedbackOut := pc.DataFeedbackOptOut != nil && *pc.DataFeedbackOptOut == 1
	writeJSON(w, 200, map[string]interface{}{"success": true, "policy": map[string]interface{}{
		"high_sim":              high,
		"med_sim":               med,
		"evals_pass_threshold":  evals,
		"cross_dept_fallback":   cross,
		"data_feedback_opt_out": feedbackOut,
	}})
}

// handlePolicySave 保存翻译策略参数（仅超管）
func (s *Server) handlePolicySave(w http.ResponseWriter, r *http.Request) {
	u, err := s.requireAdminUser(r)
	if err != nil {
		// 未登录 401／等级不足 403（★ F-64③ 批 I-10：旧写法两条都回 403，前端只在 401 走重登录链路）
		s.writeAuthzError(w, r, err)
		return
	}
	var req struct {
		Policy             map[string]float64 `json:"policy"`
		CrossDeptFallback  *bool              `json:"cross_dept_fallback"`   // 跨部门降级检索（nil=不修改）
		DataFeedbackOptOut *bool              `json:"data_feedback_opt_out"` // ★ 数据回流关闭开关（D7；nil=不修改）
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrValidation, "请求格式错误"))
		return
	}
	if s.Ten == nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrInternal, "租户存储未初始化"))
		return
	}
	// 以当前策略为底做增量合并：仅覆盖显式传入且 >0 的数值字段，未传字段保持原值
	cur, _ := s.Ten.GetPolicyConfig(s.effTenant(r, u))
	pc := cur
	if v, ok := req.Policy["high_sim"]; ok && v > 0 {
		pc.HighSim = v
	}
	if v, ok := req.Policy["med_sim"]; ok && v > 0 {
		pc.MedSim = v
	}
	if v, ok := req.Policy["evals_pass_threshold"]; ok && v > 0 {
		pc.EvalsPassThreshold = v
	}
	// ★ 跨部门开关：显式传入才修改（bool→*int 三态存储）
	if req.CrossDeptFallback != nil {
		v := 0
		if *req.CrossDeptFallback {
			v = 1
		}
		pc.CrossDeptFallback = &v
	}
	if req.DataFeedbackOptOut != nil {
		v := 0
		if *req.DataFeedbackOptOut {
			v = 1
		}
		pc.DataFeedbackOptOut = &v
	}
	if err := s.Ten.SetPolicyConfig(s.effTenant(r, u), pc); err != nil {
		// F-64②：策略是「读现值→增量合并→整份写回」，写回失败＝租户配置存储故障（500）；
		// 旧写法回 200 会让管理台提示「已保存」而实际没落库（下次进面板看到旧值，用户反复重试）。
		s.writeError(w, r, apierrors.New(apierrors.ErrInternal, publicErrMessage(r.Context(), err)))
		return
	}
	// ★ F-63（2026-09-26 批 I-3）：detail 原为空串。策略是「增量合并」语义（未提交的键保持原值），
	//   所以轨迹只记本次实际提交的键值对；map 迭代无序，先排序保证同一提交两次渲染文本可比对。
	changed := make([]string, 0, len(req.Policy)+2)
	for k, v := range req.Policy {
		if v > 0 {
			changed = append(changed, fmt.Sprintf("%s=%g", k, v))
		}
	}
	if req.CrossDeptFallback != nil {
		changed = append(changed, fmt.Sprintf("cross_dept_fallback=%v", *req.CrossDeptFallback))
	}
	if req.DataFeedbackOptOut != nil {
		changed = append(changed, fmt.Sprintf("data_feedback_opt_out=%v", *req.DataFeedbackOptOut))
	}
	sort.Strings(changed)
	policyDetail := "本次提交 0 项（仅触达保存，无键变更）"
	if len(changed) > 0 {
		policyDetail = fmt.Sprintf("策略变更 %d 项｜%s", len(changed), strings.Join(changed, "｜"))
	}
	s.Store.LogAudit(s.effTenant(r, u), u.ID, "policy_save", "tenants", policyDetail)
	writeJSON(w, 200, map[string]interface{}{"success": true})
}

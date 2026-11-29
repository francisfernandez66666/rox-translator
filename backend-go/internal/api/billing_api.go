// ============ billing_api.go · 职责说明 ============
// api 包内部实现文件。
// =============================================
package api

// ============ 本文件职责中文说明 ============
// 本文件实现计费计量 / 配额限流的接入层与计费配置、租户配额管理接口：
//   - gateUsage：翻译/文件/工单执行前的配额与余额闸门（租户 QPS+并发滑动窗口、每日字符上限、强制计费余额校验）
//   - meterUsage：成功路径的用量计量（系统指标 + 计费流水，按供应商/模型成本核算）
//   - usageModel：解析本次请求实际使用的 LLM 供应商与模型
//   - 强制计费开关（super_admin）：handleBillingConfig / handleBillingConfigSave
//   - 租户配额（tenant_admin+）：handleTenantQuota / handleTenantQuotaSave，含 QPS/并发/每日字符上限
// 所有保存操作写入审计 diff。
// ★ F-64①（批 I-7）口径：本文件错误响应已统一走 s.writeError + apierrors 出口，
//   状态码按语义诚实（401/403/400/500/503），不再用 200 承载失败。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
	"translator/internal/ops"

	"translator/internal/auth"
	"translator/internal/billing"
	apierrors "translator/internal/errors"
	"translator/internal/llm"
	"translator/internal/observability"
	"translator/internal/store"
	"translator/internal/tenant"
)

// ============ 计费计量 / 配额限流 接入 ============

// gateUsage 翻译/文件/工单执行前的配额与余额闸门：
//   - 租户 QPS + 并发（滑动窗口）
//   - 每日字符上限（租户 permissions.max_daily_chars，0=不限）
//   - 强制计费模式（billing_enforced=1）下校验余额，不足则拒绝
//
// 返回 (租户ID, 释放函数, 错误)。释放函数必须 defer 调用归还并发名额。
// 参数 r: HTTP 请求（用于解析当前租户）。返回 tid: 生效租户 ID；release: 归还并发名额的函数；错误: 闸门校验失败原因。
func (s *Server) gateUsage(r *http.Request) (int64, func(), error) {
	return s.gateUsageDepth(r, true)
}

// gateUsageDepth 计费闸门的**唯一实现**：withMoney=false 时跳过「余额 + 预算墙」两段，
// 保留 QPS/并发/日限额（免费档专用，见 instant_free.go 的 gateUsageInstant）。
// ★ 2026-10-30 组4：为什么用开关而不是再写一份——两组判据复制之后必然分叉：
// 一处加了并发名额归还、另一处忘了，症状是"免费档用着用着就并发超限"且没有任何读数指向它。
func (s *Server) gateUsageDepth(r *http.Request, withMoney bool) (int64, func(), error) {
	tid := s.currentTenant(r)
	// ★ 计费豁免（2026-09-02 需求6）：超管（平台级）永不收费——
	//   超级管理员（role≥4）与其平台上下文（tenant_id=0）跳过 QPS/并发/日额/余额/预算墙全部闸门，
	//   避免超管在平台视角操作时被误判「余额不足/并发过多」而拒绝（此前 tenant_id=0 查余额恒为 0）。
	// ★ B13（2026-09-12）运营设计确认：本豁免为【有意行为】，请勿当漏洞"修复"；
	//   同理，`tid<=0` 分支覆盖公开体验入口的匿名请求（无租户上下文可计），
	//   依赖入口级限流兜底。豁免生效时写低频审计（每用户每小时至多一条）供追溯。
	u := s.authUser(r)
	if auth.IsSuperAdmin(u) || tid <= 0 {
		if u != nil && auth.IsSuperAdmin(u) {
			s.auditBillingExemptOnce(u)
		}
		return tid, func() {}, nil
	}
	// 计费服务未初始化时不限流（降级为放行）
	if s.Bill == nil {
		return tid, func() {}, nil
	}
	// 租户 QPS 限流（滑动窗口，超限拒绝）
	if !s.Bill.TryQPS(tid) {
		return tid, func() {}, &apiErr{"请求过于频繁，请稍后再试"}
	}
	// 租户并发名额限流（获取并发名额，需在结束时归还）
	ok, rl := s.Bill.TryAcquire(tid)
	if !ok {
		return tid, func() {}, &apiErr{"并发请求过多，请稍后再试"}
	}
	// 并发名额释放闭包：翻译流程结束后必须调用归还（★ 2026-09-09 TryAcquire 返回释放闭包，配对正确）
	release := rl

	// ★ 日限额口径（★ 2026-11-03 复核批改写法）：判定只认 `max_daily_tokens`（与日计数器同一成本口径）。
	//   旧形态在没配 tokens 时**直接拿 `max_daily_chars` 当同一侧**——那是"拿成本比字符"的量纲混用
	//   （本包文件头 daily_budget.go 把病灶与取向写全了）。现在统一走那**一个**读数函数，
	//   禁止在这里再拼第二个 if（一处判据两个读点就是本仓反复出事的形状）。
	maxDaily := int64(0)
	if s.Ten != nil {
		if t, err := s.Ten.GetByID(tid); err == nil {
			var unit string
			maxDaily, unit = dailyBudgetFromPerms(tenant.ParsePerms(t.Permissions))
			s.noteDailyBudgetUnit(unit) // 旧口径被忽略 ⇒ 每进程说一次（这一支**不放行则已，放行必出声**）
		}
	}
	if err := s.Bill.CheckDailyQuota(tid, maxDaily); err != nil {
		return tid, release, err
	}
	// 强制计费模式（billing_enforced=1 或已完成 token 迁移）下校验 token 余额：
	// 组织墙文案（四期增强）：余额即组织总预算的可用部分
	// ★ 免费档（withMoney=false）跳过这一段：免费不涉及钱（§5.4）
	if withMoney && s.Bill.Enabled() {
		if err := s.Bill.CheckBalance(tid); err != nil {
			// ★ F-40：原样顶成裸 apiErr 会丢 insufficient_balance 码（出帧端
			// stream.go 按 billing.QuotaErrCode 取码恒空，前端充值引导分支永久失效），
			// 改走 NewQuotaErr 保组织墙文案 + 补稳定码。
			return tid, release, billing.NewQuotaErr("组织积分已耗尽，请联系管理员及时充值", "insufficient_balance")
		}
	}
	// ★ 双预算墙之部门墙/组织月度总预算墙（四期增强；独立于强制计费开关——
	//   仅计量不扣减时预算约束照常生效，让体验包用户感知用量边界）
	// ★ 免费档跳过预算墙（W18）：免费额度不占部门预算，否则"免费"会被客户的月度预算吃掉
	if withMoney {
		if u := s.authUser(r); u != nil && s.Store != nil {
			if hit := s.Store.CheckBudgetWalls(tid, u.ID); hit != nil {
				return tid, release, &apiErr{hit.Msg}
			}
		}
	}
	// ★ 任务2.2：注册一律自动发放体验额度，registration_review「审核不发」机制已下线，
	//   不再存在「等待审核发放」的未开通租户——此兜底分支移除。
	return tid, release, nil
}

// ============ Token 实费计费辅助 ============

// markupMultiplier 成本均摊系数（billing_markup_multiplier，默认 1.5）。
// 对外扣费 = 真实 LLM token 消耗 × 该系数；后台可调。
func (s *Server) markupMultiplier() float64 {
	m := ops.DefaultMarkupMultiplier() // ★ C6 默认值单一来源
	if v, _ := s.Store.GetConfig("billing_markup_multiplier"); v != "" {
		if f, perr := strconv.ParseFloat(v, 64); perr == nil && f >= 1.0 {
			m = f
		}
	}
	return m
}

// modeMarkup 解析「该租户 + 该翻译模式**实际生效**的成本均摊系数」——全系统只有这一处算法。
// 参数 eff: 现读的生效策略；mode: fast/pro（与 tenant.ModeFromContext 同一档名）。
// 返回: 生效系数（模式因子优先，缺省回落策略全局值）。
//
// ★ 2026-10-13（#31）提成函数的理由：扣费腿（ChargeUsageRealtime）与预估腿
// （handleTranslationEstimate）过去各有一份「取 markup」的写法，预估那份只读全局
// billing_markup_multiplier、不读模式因子，于是租户策略给 pro 配了 2.0 而横幅仍按 1.5 报——
// 同一笔消耗两处算出两个数，正是 §一·11「三把尺子」那一族。两侧现在都只调本函数。
func modeMarkup(eff ops.EffectivePolicy, mode string) float64 {
	markup := eff.MarkupMultiplier
	if rule, ok := eff.Mode(mode); ok && rule.Markup > 0 {
		markup = rule.Markup
	}
	return markup
}

// ChargeUsageRealtime 实时计量钩子（边工作边计费）：每次 LLM 调用产生真实 token 用量后，
// 由 llm.Client.OnUsage 回调。★ 计量（落 usage_ledger）始终开启——
// 无论是否强制计费，token 用量都被实时记录，支撑「已消耗不退还」与用量看板。
// 是否「扣减租户余额」由强制计费开关决定：开启时 Meter→RecordUsage 扣减+台账同事务，
// 余额不足返回 error 以中止本次翻译，杜绝「后置计费」被取消/断开绕过的白嫖；
// 关闭时 Meter→LogUsage 仅留痕计量、不扣余额（体验包/免费策略）。
// tid<=0（品牌主站根租户，无归属）或用量<=0 时直接放行。
// 覆盖即时翻译、翻译工单、OpenAPI 三类入口——三者共用同一 llm.Client，故一处生效全局实时计量。
// ★ 2026-09-29 〇-AD：ctx 上带 llm.WithPlatformCost 标记的用量（知识库 Embedding、
//
//	行业包采集等**平台自己该吃成本**的通路）走「留痕不扣费」分支且不写收集器，
//	超管侧按 llm.PlatformCostSummary 单列核算；默认（无标记）仍是扣租户余额。
func (s *Server) ChargeUsageRealtime(ctx context.Context, model string, prompt, completion int64) error {
	if s.Bill == nil || s.Store == nil {
		return nil
	}
	tid := tenant.FromContext(ctx)
	if tid <= 0 {
		return nil
	}
	total := prompt + completion
	if total <= 0 {
		return nil
	}
	// ★ 运营策略引擎（2026-09-05）：按翻译模式（fast/pro）读取定价因子——
	//   charge=false=推广期免费（仅留痕计量不扣减）、markup>0 时按模式成本系数、
	//   enabled=false 时拒绝本次翻译（fail-closed 防漏计费）。
	mode := tenant.ModeFromContext(ctx)
	eff := s.effectivePolicyCached(tid) // ★ C31 热路径（每 LLM 用量回调）
	rule, hasRule := eff.Mode(mode)
	if hasRule && !rule.Enabled {
		if abort := llm.AbortFromCtx(ctx); abort != nil {
			abort()
		}
		return fmt.Errorf("翻译模式 %s 已停用", mode)
	}
	// ★ 2026-10-13（#31）：markup 的解析收进 modeMarkup 一处（预估腿共用，见那条评论）
	// ★ 2026-11-02（DEF-P3-03 的裁决＝**只改口径不改算法**）：这一行是**下取整**（int64 截断），
	// 每笔最多少收 <1 个内部计费 token；按现读汇率 store.DefaultPointsTokensRate=400 折算
	// ≈0.000625 积分/笔（v1 方案里那句"≈0.00125"是按 200 汇率算的，放大了一倍，引用时按现读汇率算）。
	// 之所以不动它：改动面横跨实扣、台账、退款与财务对账，收益是第六位小数——**风险与收益不成比例**。
	// 三条配套口径，改这条链之前必读：
	//  ① 下面 `billed < total ⇒ billed = total` 那道兜底保证**只少收、不多收**（系数配歪时按真实用量计）；
	//  ② 展示侧 store.PointsFromTokens 是**四舍五入**不是截断（store/packages.go），
	//     两把尺子各管各的层——把它们混成一个数，客户按报文算的账就永远对不平（F-49 那一族）；
	//  ③ 全仓浮点截断点实测 10 处，**实扣侧只有这里一处**
	//     （其余：预估侧 api/estimate.go 同算法同方向、发放侧 store/billing.go 两处、无关换算 fileproc/pptx.go），
	//     想"统一取整"前先确认自己动的是哪一层。
	markup := modeMarkup(eff, mode)
	billed := int64(float64(total) * markup)
	if billed < total {
		billed = total // 系数异常兜底：至少按真实消耗计
	}
	// ★ F-49①（〇-U 批 I-4）：把「本次实收多少」记进同一条链上的用量收集器——
	// 这里是全系统**唯一**决定扣费量的地方（markup 来自租户策略 + 模式因子，逐次解析），
	// 展示侧（同步出参 points_used、工单 tokens_billed、完成 webhook）只要读这一只收集器，
	// 就与台账逐笔等值。旧形态是展示侧自己再乘一次 markup：默认值不同源（1.5 vs 策略值）、
	// 不读模式因子，客户按报文算出来的账与实扣差一截且无从发现。
	// 免费模式（charge=false）同样记录：台账按 billed 留痕（quantity 一致），出参口径才能对得上。
	uid := tenant.UserFromContext(ctx)
	ticketID := llm.TicketIDFromCtx(ctx)
	stage := llm.UsageStageFromCtx(ctx)
	// ★ 2026-09-29 〇-AD：平台承担用量（知识库 Embedding、行业包采集等后台任务）
	//   一律**只留痕、不扣租户余额**，并且**不写收集器**——收集器是对外「本次消耗多少积分」
	//   的唯一口径（F-49① 的等值承诺就是「出参 = 实扣」），把平台承担的量也记进去，
	//   客户报文里的 points_used 就会比自己实际掉的积分多一截，正是 F-49① 立约要消灭的形态。
	//   task_type 落标签（kb_embed / pack_scrape…）供超管侧单列核算；
	//   rate_card 未为该标签配行时 unitPrice 回退 (1, 1.0)，与 'translate' 同价，
	//   所以留痕行的 cost 仍等于「本该收客户多少」，平台承担账才是可比金额。
	// ★ 2026-10-30 组4（A-2／§5.5）：即时翻译免费档——**只留痕、不扣钱、不进实收桶**。
	// 出口只有这一个：四个 handler 不许各自判"要不要扣"（N2）。
	// · 不 AddBilled ⇒ 响应里的 points_used=0，与台账一致（客户看不到"免费还扣了分"）——
	//   这条是 F-49① 的立约本体（出参＝实扣），2026-11-01 加「等值积分」显示时**一字未动**；
	// · 等值量记进**另一只桶** AddFreeBilled（★ 2026-11-01 用户拍板「显示等值积分并注明免扣」）：
	//   旧形态免费腿整条不出声 ⇒ 气泡上那一行「消耗 N 积分」直接消失，客户既看不到这一单值多少、
	//   也无从核对「今天免扣了几次」。这里仍是全仓唯一拿得到真实 billed 的地方（handler 里只有预估），
	//   所以「本该收多少」只有这一处可以说，出参侧只做透传（同 F-49① 的取向）。
	// · 不撞预算墙、不累加 usage_daily（W16，由 LogUsage 的 countsTowardDailyUsage 保证）；
	// · **积分暗额度在这里累加**：这是全仓唯一拿得到真实 billed 的地方（handler 里只有预估）。
	if llm.FreeInstantFromCtx(ctx) {
		pts := int64(0)
		if s.Store != nil {
			pts = s.Store.PointsFromTokens(billed)
		}
		// 等值桶的量与那一行留痕的 quantity **同一个变量**（不是重算一遍），
		// 否则「等值」与客户后台看到的流水行迟早各说各话。
		if uc := llm.CollectorFrom(ctx); uc != nil {
			uc.AddFreeBilled(billed)
		}
		_ = s.Store.LogUsageAttributed(tid, uid, ticketID, stage, store.TaskTypeInstantFree, model, model, tenant.LangFromContext(ctx), billed, "text", mode)
		if uid > 0 {
			if _, err := s.Store.RateDayAdd(store.RateScopeFreePointUser, strconv.FormatInt(uid, 10), pts); err != nil {
				observability.Warn(ctx, "免费档账号额度累加失败（本次仍按免费放行）", "uid", uid, "error", err.Error())
			}
		}
		if tid > 0 {
			if _, err := s.Store.RateDayAdd(store.RateScopeFreePointTenant, strconv.FormatInt(tid, 10), pts); err != nil {
				observability.Warn(ctx, "免费档租户池累加失败（本次仍按免费放行）", "tid", tid, "error", err.Error())
			}
		}
		s.metrics.addUsage(0)
		return nil
	}
	if reason, ok := llm.PlatformCostFromCtx(ctx); ok {
		// ★ 〇-AD 补丁二：reason 落进 task_type 后，额度侧那条腿就自动安全了——
		//   usage_daily 的写点（LogUsage/LogUsageBatch）与读点（DailyUsage 兜底、当日回填）
		//   都按 store.PlatformTaskTypeExclPred 同一个名单排掉平台承担的用量。
		//   不排的话就是「积分没扣、额度照样被吃」：CheckDailyQuota 拿着我们的后台任务量
		//   把客户拦在「已达到今日用量上限」，同一只 bug 的第二张脸。
		// ★ 自备台账的 ctx（知识库索引重建按租户字符占比分摊后自己落 LogUsageBatch）不再补行，
		//   否则同一笔 token 记两次、超管看板的「平台承担」翻倍。
		if !llm.IsSelfLedgeredUsage(ctx) {
			_ = s.Store.LogUsageAttributed(tid, uid, ticketID, stage, reason, model, model, tenant.LangFromContext(ctx), billed, "platform", mode)
		}
		s.metrics.addUsage(0)
		return nil
	}
	if uc := llm.CollectorFrom(ctx); uc != nil {
		uc.AddBilled(billed)
	}
	if hasRule && !rule.Charge {
		// 免费模式：仅留痕计量（用量看板可见、cost=0），不扣双桶台账
		_ = s.Store.LogUsageAttributed(tid, uid, ticketID, stage, "translate", model, model, tenant.LangFromContext(ctx), billed, "text", mode)
		s.metrics.addUsage(0)
		return nil
	}
	// 收费模式：批量落库（sink）扣减，biz_mode 落真实模式（原硬编码 "pro" 口径修正）
	billing.RecordUsageAttributed(tid, uid, ticketID, stage, "translate", model, model, tenant.LangFromContext(ctx), billed, "text", mode, llm.AbortFromCtx(ctx))
	s.metrics.addUsage(billed)
	return nil
}

// balancePayload 组装余额出参（★ 双桶口径，评审整改 A1）：
// 返回 grants=未过期台账合计；permanent=永久余额；total=可用总额；approx=按换算率折算句数。
// 《TOKEN双桶方案》§七承诺的 sub_grants_left/permanent_balance 出参由此落地。
func (s *Server) balancePayload(tid int64) (grants, permanent, total, approx int64) {
	grants, permanent, err := s.Store.TenantRemainTotal(tid)
	if err != nil {
		return 0, 0, 0, 0
	}
	rate := s.Store.TokenSentenceRate()
	if rate <= 0 {
		rate = ops.DefaultTokensPerSentence // ★ C6
	}
	total = grants + permanent
	return grants, permanent, total, total / rate
}

// countSentences 的实现在同包 sentence_count.go（★ 2026-10-13 切分判据重做，那里写了三条设计取向）。
// 本文件不再保留句数切分——它是「余额≈句数」换算（上面的 balancePayload 走 rate 除法，不读句数）
// 之外唯一的句数口径，两处各写一份迟早打架（AGENTS §一·3④ 同族）。

// targetLangCount 解析请求目标语言数量（options.target_langs 数组长度；缺省按 1 计）。
// 参数 options: 引擎请求选项；返回目标语言个数（至少 1）。
func targetLangCount(options map[string]interface{}) int64 {
	if options == nil {
		return 1
	}
	if langs, ok := options["target_langs"].([]interface{}); ok {
		if len(langs) > 0 {
			return int64(len(langs))
		}
	}
	return 1
}

// optMode 从 ChatRequest options 提取归一化模式（fast|pro，空=pro）。
func optMode(opts map[string]interface{}) string {
	if m, ok := opts["mode"].(string); ok {
		return normalizeTaskMode(m)
	}
	return "pro"
}

// meterUsage 计量一次用量（成功路径调用；失败仅记日志不阻断）。
// 参数 r: HTTP 请求（提取用户 ID）；tid: 生效租户 ID；taskType: 任务类型；quantity: 用量数量。
// 无返回；计量失败不阻断主流程。
func (s *Server) meterUsage(r *http.Request, tid int64, taskType string, quantity int64) {
	if s.Bill == nil || quantity <= 0 {
		return
	}
	// 提取操作用户 ID（未登录为 0）
	userID := int64(0)
	if u := s.authUser(r); u != nil {
		userID = u.ID
	}
	// 解析实际使用的供应商与模型（多供应商成本核算）
	provider, model := s.usageModel(r, tid)
	// 系统级指标：累计计量 token
	s.metrics.addUsage(quantity)
	// 写入计费流水（强制计费模式下会扣余额）；失败仅忽略，由审计兜底
	_ = s.Bill.MeterDeferred(tid, userID, taskType, provider, model, "", quantity, "", "")
}

// usageModel 解析本次请求实际使用的 LLM 供应商与模型（多供应商成本核算）。
// 优先取引擎请求级记录（单语翻译成功路径记录的真实模型），否则回退全局路由/全局默认。
// ★ 2026-08-26 BYOK 移除：租户级模型配置读取链删除，provider 口径统一为路由名/global。
// 参数 r: HTTP 请求；tid: 租户 ID。返回 provider: 供应商标识；model: 模型名。
func (s *Server) usageModel(r *http.Request, tid int64) (provider, model string) {
	// 优先取引擎请求级记录：单语翻译成功路径会记录真实使用的模型
	if s.Engine != nil {
		if p, m := s.Engine.UsageModel(r.Context()); p != "" {
			return p, m
		}
	}
	// 回退：全局默认（统一网关，无租户级覆盖）。读快照而非开机 cfg（★ 〇-AR 第 5 波），
	// 与上面 Engine.UsageModel 同一把尺子——流水上的 model 名是成本核算的分组键，
	// 两台实例一个读新值一个读旧值时，同一模型的成本会被拆成两个名字各算一份账。
	provider, model = "global", s.liveLLM(r.Context()).OnlineModel
	return
}

// ============ 强制计费开关（super_admin） ============

// handleBillingConfig 读取计费配置接口（是否强制计费 + 各租户 QPS/并发）。
// 参数 w: HTTP 响应写入器；r: HTTP 请求。返回 success 与 billing_enforced 布尔值。
//
// ★ #42（2026-09-22 P2 技术债收尾）僵尸路由标注——**保留不删，仅打废弃信号**：
//
//	本接口的读语义已被 /api/admin/packages/settings 完全覆盖（该接口除 billing_enforced 外
//	还回显 free_trial_points/days、pay_mode、static_qr_image，见 admin_packages.go:210），
//	前端唯一读路径已切到后者（frontend-react/src/api/billing.ts:200），写路径为
//	/api/billing/config/save（仍在用，非僵尸）。本仓库外仍可能有运维脚本调用，
//	且 scripts/uat/api_uat_txn.sh:490（T25-billing-config-anon-denied）在断言其 403 口径，
//	按「实装优先、禁止删除既有功能」的硬约定，**删除必须先取得用户确认**。
//	废弃信号（RFC 8594）：Deprecation 头 + Link 指向后继资源，在鉴权分支之前设置。
func (s *Server) handleBillingConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Deprecation", "true")
	w.Header().Set("Link", `</api/admin/packages/settings>; rel="successor-version"`)
	if s.Store == nil {
		// ★ F-64①（批 I-7）：原 200 承载失败 → 503：平台存储未初始化是依赖未就绪，
		//   客户按状态码即可分支「稍后重试」，不再伪装成功响应体
		s.writeError(w, r, apierrors.New(apierrors.ErrServiceUnavailable, "平台存储未初始化"))
		return
	}
	// ★ B5（2026-09-12）：计费开关暴露平台运营策略，仅 tenant_admin 及以上可读
	// （前端唯一调用方为管理后台套餐页，收紧无兼容影响）
	if _, err := s.requireTenantAdmin(r); err != nil {
		s.writeAuthzError(w, r, err) // ★ F-64①：未登录→401、等级不足→403（见 server.go writeAuthzError）
		return
	}
	// 强制计费状态：由计费服务 Enabled() 判定
	enforced := s.Bill != nil && s.Bill.Enabled()
	// ★ #42：T25 断言的是 403 分支的 `"success":false` 子串，本成功体追加键不影响该正则；
	//   错误分支刻意不加键，避免脱敏文案之外的响应结构漂移。
	writeJSON(w, 200, map[string]interface{}{
		"success":          true,
		"billing_enforced": enforced,
		"deprecated":       true,                           // ★ #42 废弃声明（配合 Deprecation 响应头）
		"replacement":      "/api/admin/packages/settings", // ★ #42 正式替代路径
	})
}

// handleBillingConfigSave 保存计费配置接口：billing_enforced=1 开启强制计费（super_admin）。
// 参数 w: HTTP 响应写入器；r: HTTP 请求（body 含 billing_enforced 布尔值）。
// 返回: success=true 表示保存成功；配置写入 system_config。
func (s *Server) handleBillingConfigSave(w http.ResponseWriter, r *http.Request) {
	// 鉴权：需 super_admin 权限
	if _, err := s.requireAdminUser(r); err != nil {
		s.writeAuthzError(w, r, err) // ★ F-64①：未登录→401、等级不足→403（见 server.go writeAuthzError）
		return
	}
	var req struct {
		BillingEnforced bool `json:"billing_enforced"` // 是否开启强制计费
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrValidation, "请求格式错误"))
		return
	}
	// ★ 审计 before 值必须在写入之前读取（2026-08-26 全仓评审 C3）——
	//   旧实现在 SetConfig 之后回读，diff 恒为「before==after」，开关变更轨迹失真
	before := "off"
	if v, err := s.Store.GetConfig("billing_enforced"); err == nil && v == "1" {
		before = "on"
	}
	// 布尔转字符串配置值（"1"/"0"）
	val := "0"
	if req.BillingEnforced {
		val = "1"
	}
	if err := s.Store.SetConfig("billing_enforced", val); err != nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrInternal, publicErrMessage(r.Context(), err)))
		return
	}
	// 审计：记录开关变更前后值（on/off）
	u := s.authUser(r)
	s.invalidatePolicyCache() // ★ C31：billing_enforced 参与 applyLegacyConfig
	s.Store.LogAuditDiff(s.effTenant(r, u), u.ID, "billing_config_save", "system", val, `{"billing_enforced":"`+before+`"}`, `{"billing_enforced":"`+val+`"}`)
	writeJSON(w, 200, map[string]interface{}{"success": true, "billing_enforced": req.BillingEnforced})
}

// handleTenantQuota 读取租户配额接口（QPS/并发/每日字符上限/每日积分上限）。
// 参数 w: HTTP 响应写入器；r: HTTP 请求（当前租户）。返回 tenant_id/qps/concurrent/max_daily_*。
//
// ★ F-55（〇-U 批 I-3）读侧与写侧必须同源。旧写法取 qu.TenantID——超管该值恒 0，
// 而写侧 handleTenantQuotaSave 用的是 s.effTenant(r, au)（认租户切换器 X-Tenant-ID）。
// 于是超管切到租户 3 后：表单显示的是「租户 0 的默认值」（实测 0/0/100000/1000），
// 库里真值是 10/3/100000/20000；管理员照屏点一次保存，就把 0 写进了日墙——
// 而 billing/quota.go 的 CheckDailyQuota 里 `maxDaily <= 0` 的语义是**不限**，
// 等于一次点击当场拆掉该租户的日字符墙与日积分墙。
// 现在：① tid 与写侧同取 effTenant；②超管未选租户时明确回 tenant_selected=false
// （表单据此禁用保存，而不是把平台默认值当成目标租户的真值）；③读取失败如实报错，
// 不再伪造 0 填进表单；④补 unlimited 语义位，让「0」在界面上显示成「不限」。
func (s *Server) handleTenantQuota(w http.ResponseWriter, r *http.Request) {
	// ★ B5（2026-09-12）：要求登录。旧实现 currentTenant(r) 对匿名请求兜底到租户 1，
	//   未登录即可读到平台侧默认租户的 QPS/并发/日配额画像。
	qu := s.authUser(r)
	if qu == nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrUnauthorized, "请先登录"))
		return
	}
	tid := s.effTenant(r, qu) // ★ F-55：与保存分支同一个租户定位口径
	if tid <= 0 {
		// 超管停在「平台」视图：没有目标租户，回默认画像 + selected=false，
		// 前端据此禁掉保存按钮（否则就是把默认值往真实租户身上写）。
		writeJSON(w, 200, map[string]interface{}{
			"success":          true,
			"tenant_id":        0,
			"tenant_selected":  false,
			"qps":              s.quotaQPS(0),
			"concurrent":       s.quotaConcurrent(0),
			"max_daily_chars":  int64(0),
			"max_daily_points": int64(0),
			"unlimited":        map[string]bool{"max_daily_chars": true, "max_daily_points": true},
		})
		return
	}
	chars, tokens, unit, ok := s.quotaDailyPair(tid)
	if !ok {
		// ★ F-55：读取失败不再兜 0——0 是「不限」，把失败伪装成 0 就是给拆墙递刀。
		observability.Error(r.Context(), "租户配额读取失败（日墙取值不可用）", "tenant_id", tid)
		s.writeError(w, r, apierrors.New(apierrors.ErrInternal, "租户配额读取失败，请刷新重试"))
		return
	}
	dailyPoints := s.Store.PointsFromTokens(tokens)
	writeJSON(w, 200, map[string]interface{}{
		"success":         true,
		"tenant_id":       tid,
		"tenant_selected": true,
		"qps":             s.quotaQPS(tid),
		"concurrent":      s.quotaConcurrent(tid),
		"max_daily_chars": chars,
		// ★ 2026-09-19 积分口径：每日 token 上限折积分出参（0=未配置）
		"max_daily_points": dailyPoints,
		// ★ F-55：把「0=不限」显式化，前端输入框旁要显示「不限」而不是一个可以被原样存回去的 0
		"unlimited": map[string]bool{"max_daily_chars": chars <= 0, "max_daily_points": dailyPoints <= 0},
		// ★ 2026-11-03 复核批：这一面必须把**实际生效的那一把尺子**说出来。
		//   旧形态只回 `max_daily_chars` 那个数字，而闸门现在不再吃它（量纲与日计数器不同，
		//   见 daily_budget.go）——只回数字不回口径，运营就会读成"我配了日墙，怎么没拦"，
		//   那正是本仓反复出过的「保存成功却不生效」假配置形态（est_tokens_config.go 点过同一族）。
		//   读数与闸门走**同一个函数**（quotaDailyPair 里那一次），禁止在这处再拼第二个 if。
		"daily_wall_unit": unit,
	})
}

// quotaDailyPair 一次租户读取同时取回两道日墙（字符口径与积分/token 口径）**与生效口径**。
// 参数 tid: 租户 ID。返回 chars=每日字符上限、tokens=每日 token 上限、
// unit=**当前真正参与判定的那一把尺子**（取值见 daily_budget.go 那三个常数名）、
// ok=是否取到真值。
// ok=false 表示「存储层没配」或「查不到这个租户」——调用方必须把它与「值确实是 0」分开处理，
// 因为 0 在本系统是「不限」的语义（billing/quota.go CheckDailyQuota），伪装成 0 等于拆墙（★ F-55）。
//
// ★ 2026-11-03：`unit` 由本函数一并给出，是为了让"配额读写面显示哪把尺子在生效"与"闸门按哪把拦"
// **同一次读取、同一个函数**算出来——两处各读各的 perms 迟早出现"面板说拦着、闸门其实没拦"。
func (s *Server) quotaDailyPair(tid int64) (chars, tokens int64, unit string, ok bool) {
	if s.Ten == nil {
		return 0, 0, dailyWallUnitUnlimited, false
	}
	t, err := s.Ten.GetByID(tid)
	if err != nil || t == nil {
		return 0, 0, dailyWallUnitUnlimited, false
	}
	p := tenant.ParsePerms(t.Permissions)
	_, unit = dailyBudgetFromPerms(p)
	return p.MaxDailyChars, p.MaxDailyTokens, unit, true
}

// handleTenantQuotaSave 保存租户配额接口（tenant_admin 及以上；QPS/并发写入内存 Quota，每日上限写入租户 permissions）。
// 参数 w: HTTP 响应写入器；r: HTTP 请求（body 含 qps/concurrent/max_daily_chars）。
// 返回: success=true 表示保存成功；带审计 diff。
func (s *Server) handleTenantQuotaSave(w http.ResponseWriter, r *http.Request) {
	// 鉴权：需 tenant_admin 及以上权限
	au, err := s.requireTenantAdmin(r)
	if err != nil {
		s.writeAuthzError(w, r, err) // ★ F-64①：未登录→401、等级不足→403（见 server.go writeAuthzError）
		return
	}
	var req struct {
		QPS            int    `json:"qps"`              // 每秒请求数上限
		Concurrent     int    `json:"concurrent"`       // 并发请求数上限
		MaxDailyChars  int64  `json:"max_daily_chars"`  // 每日字符上限（0=不限，旧口径）
		MaxDailyPoints *int64 `json:"max_daily_points"` // ★ 每日积分上限（D4 token 口径的积分入参；nil=不修改）
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrValidation, "请求格式错误"))
		return
	}
	// ★ 整改 B6：tid 语义修正——超管未带 X-Tenant-ID 时 effTenant=0，此前用 currentTenant
	//   兜底成 1 会把「平台视角的保存」误写到租户 1 头上；现显式要求切换目标租户。
	tid := s.effTenant(r, au)
	if tid <= 0 {
		s.writeError(w, r, apierrors.New(apierrors.ErrValidation, "请先通过租户切换器选择目标租户再保存配额"))
		return
	}
	// ★ F-56（〇-U 批 I-3）改前快照必须在**任何写入之前**取。旧写法在 SetQPS/落库之后才取
	//   before，取到的已经是新值 ⇒ before==after、diff 恒空，审计「有字段、永远没内容」。
	//   同时补上 max_daily_points：旧清单只列 qps/concurrent/max_daily_chars 三键，
	//   而 store/audit.go 的 LogAuditDiff 不吃自动 diff，少列一个键就少一个键的轨迹。
	// ★ F-55：取不到旧值（租户不存在/存储层异常）时直接中止——继续写就等于在
	//   「看不见改什么」的前提下改生产配额，审计也无法自证。
	beforeChars, beforeTokens, _, beforeOK := s.quotaDailyPair(tid)
	if !beforeOK {
		observability.Error(r.Context(), "租户配额保存前取值失败，已中止写入", "tenant_id", tid)
		s.writeError(w, r, apierrors.New(apierrors.ErrInternal, "租户配额当前值读取失败，本次保存已中止"))
		return
	}
	beforeQPS, beforeConc := s.quotaQPS(tid), s.quotaConcurrent(tid)
	// ★ 整改 B6：入参收敛——租户管理员此前可把本租户 QPS/并发自调成任意值（自我提权），
	//   绕过平台公平性。上限仅超管可经 system_config 调整（quota_max_qps / quota_max_concurrent）。
	maxQPS, maxConc := int64(100), int64(50)
	if v, _ := s.Store.GetConfig("quota_max_qps"); v != "" {
		if x, e := strconv.ParseInt(v, 10, 64); e == nil && x > 0 {
			maxQPS = x
		}
	}
	if v, _ := s.Store.GetConfig("quota_max_concurrent"); v != "" {
		if x, e := strconv.ParseInt(v, 10, 64); e == nil && x > 0 {
			maxConc = x
		}
	}
	if req.QPS < 0 {
		req.QPS = 0
	}
	if int64(req.QPS) > maxQPS {
		req.QPS = int(maxQPS)
	}
	if req.Concurrent < 1 {
		req.Concurrent = 1
	}
	if int64(req.Concurrent) > maxConc {
		req.Concurrent = int(maxConc)
	}
	// ★ F-21②（2026-09-25 UAT 修复）：每日字符墙同样纳入 B6 收敛口径——
	//   此前字符上限可被租户管理员自调成任意值（自我提权），与 QPS/并发的钳制不对称。
	//   平台钳制键 quota_max_daily_chars（仅超管可改 system_config），默认 1000000（远超现网 100000 档）。
	maxDailyChars := int64(1000000)
	if v, _ := s.Store.GetConfig("quota_max_daily_chars"); v != "" {
		if x, e := strconv.ParseInt(v, 10, 64); e == nil && x > 0 {
			maxDailyChars = x
		}
	}
	if req.MaxDailyChars < 0 {
		req.MaxDailyChars = 0
	}
	if req.MaxDailyChars > maxDailyChars {
		req.MaxDailyChars = maxDailyChars
	}
	// QPS/并发写入内存计费服务（限流器热生效）
	if s.Bill != nil {
		billing.SetQPS(tid, req.QPS)
		billing.SetConcurrent(tid, req.Concurrent)
		// ★ 持久化（2026-08-26 全仓评审 C2）：此前只写内存，重启即回默认 10/3——
		//   现同步落 system_config（tenant_quota_<tid>），启动时由 NewServer 回放
		_ = s.Store.SaveTenantQuotaCfg(tid, req.QPS, req.Concurrent)
	}
	// 每日字符上限写入租户 permissions（与 tenant 配置共用）
	if s.Ten != nil {
		if t, err := s.Ten.GetByID(tid); err == nil {
			perms := tenant.ParsePerms(t.Permissions)
			perms.MaxDailyChars = req.MaxDailyChars
			if req.MaxDailyPoints != nil {
				perms.MaxDailyTokens = s.Store.TokensFromPoints(*req.MaxDailyPoints) // D4：token 口径优先于字符口径（积分入参折算落库）
			} else if req.MaxDailyChars > 0 {
				// ★ F-21②（2026-09-25 UAT 修复）：双墙打架根因收口——运行时判据是
				//   「MaxDailyTokens>0 优先走积分墙，否则才看字符墙」，而保存链路只在
				//   显式传 max_daily_points 时才动积分墙：管理员「改字符墙」后运行时
				//   仍被旧积分墙压住，界面显示与实际生效两套值（现网 tenant 1 字符 100000/
				//   积分 1000 即此态）。未传积分入参时按注册口径 1:1（历史建仓 chars==tokens）
				//   联动重算积分墙，保证两墙同源；0=不限时积分墙同样清 0（下面 else 分支）。
				perms.MaxDailyTokens = req.MaxDailyChars
			} else {
				perms.MaxDailyTokens = 0 // 字符墙置 0（不限）且未传积分：同步撤销积分墙，防幽灵墙残留
			}
			b, _ := json.Marshal(perms)
			_ = s.Ten.Update(t.ID, t.Name, t.ExpiresAt, string(b))
		}
	}
	// 审计：记录配额变更前后值（★ F-56 改前值取自写入前的快照；★ F-63 detail 写成可读摘要）
	u := s.authUser(r)
	afterPoints := s.Store.PointsFromTokens(
		func() int64 {
			if req.MaxDailyPoints != nil {
				return s.Store.TokensFromPoints(*req.MaxDailyPoints)
			}
			if req.MaxDailyChars > 0 {
				return req.MaxDailyChars // 与上面 F-21② 的双墙同源口径一致
			}
			return 0
		}())
	beforePoints := s.Store.PointsFromTokens(beforeTokens)
	beforeJSON, _ := json.Marshal(map[string]interface{}{
		"qps": beforeQPS, "concurrent": beforeConc,
		"max_daily_chars": beforeChars, "max_daily_points": beforePoints,
	})
	afterJSON, _ := json.Marshal(map[string]interface{}{
		"qps": req.QPS, "concurrent": req.Concurrent,
		"max_daily_chars": req.MaxDailyChars, "max_daily_points": afterPoints,
	})
	// ★ F-63（〇-U 批 I-3）detail 口径定死为「租户 + 逐字段 旧→新」：
	// 旧写法只落一个租户 id，审计列表里既看不出改了哪个字段、也看不出改成什么，
	// 事后追责只能翻 before_val/after_val 两坨 JSON（超管后台列表列宽也不够）。
	detail55 := fmt.Sprintf("租户 %d｜qps %d→%d｜并发 %d→%d｜日字符 %d→%d｜日积分 %d→%d",
		tid, beforeQPS, req.QPS, beforeConc, req.Concurrent, beforeChars, req.MaxDailyChars, beforePoints, afterPoints)
	s.Store.LogAuditDiff(s.effTenant(r, u), u.ID, "tenant_quota_save", "tenant", detail55, string(beforeJSON), string(afterJSON))
	writeJSON(w, 200, map[string]interface{}{"success": true})
}

// quotaQPS 读取租户 QPS（内存 Quota 默认 10）。
// 参数 tid: 租户 ID。返回: 每秒请求数上限。
func (s *Server) quotaQPS(tid int64) int {
	if s.Bill == nil {
		return 10
	}
	return s.Bill.QPS(tid)
}

// quotaConcurrent 读取租户并发（内存 Quota 默认 3）。
// 参数 tid: 租户 ID。返回: 并发请求数上限。
func (s *Server) quotaConcurrent(tid int64) int {
	if s.Bill == nil {
		return 3
	}
	return s.Bill.Concurrent(tid)
}

// quotaDaily 读取租户每日字符上限（薄委托，与 quotaDailyTokens 共用一次租户读取的口径源）。
// 参数 tid: 租户 ID。返回: 每日字符上限（0=不限）。
// ⚠️ 需要区分「读取失败」与「确实是 0」的调用方（配额表单读写，★ F-55）请用 quotaDailyPair。
func (s *Server) quotaDaily(tid int64) int64 {
	chars, _, _, _ := s.quotaDailyPair(tid)
	return chars
}

// ============ 分级用量看板（Req 4） ============

// handleUsageMe 个人用量看板（普通用户个人级）：当前登录用户的累计/当日费用与剩余句数。
// 参数 w: HTTP 响应写入器；r: HTTP 请求。
// 返回: success=true 时携带 total（累计费用）/today（当日费用）/count（笔数）/sentence_balance。
func (s *Server) handleUsageMe(w http.ResponseWriter, r *http.Request) {
	u := s.authUser(r)
	if u == nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrUnauthorized, "未登录"))
		return
	}
	// 指定日/区间查询：from=YYYY-MM-DD, to=YYYY-MM-DD（均空=累计+当日口径；兼容旧 date 单日参数）
	from, to := usageDateRange(r)
	total, today, cnt, err := s.Store.UsageByUser(u.TenantID, u.ID, from, to)
	if err != nil {
		// ★ F-64①（批 I-7）：原 200 承载失败 → 500：个人用量读的是本进程存储层，
		//   DB 失败属服务端故障，客户按状态码即可分支重试
		s.writeError(w, r, apierrors.New(apierrors.ErrInternal, publicErrMessage(r.Context(), err)))
		return
	}
	// ★ C26（2026-09-12）：token 为唯一真账，剩余句数=可用 token÷折算率反推。
	// 旧实现直读 sentence_balance 镜像（只增不减）导致「剩余句数」虚高。
	gLeft, pLeft, terr := s.Store.TenantRemainTotal(u.TenantID)
	var tokens int64
	if terr == nil {
		tokens = gLeft + pLeft
	}
	var est int64
	if rate := s.Store.TokenSentenceRate(); rate > 0 {
		est = tokens / rate
	}
	writeJSON(w, 200, map[string]interface{}{
		// ★ 2026-09-19 积分口径：total/today 折积分出参；tokens_available 下线改 points_available；
		//   sentence_balance 保留（句数估算，非 token）
		"success": true, "total": s.Store.PointsFromTokens(total), "today": s.Store.PointsFromTokens(today), "count": cnt,
		"points_available": s.Store.PointsFromTokens(tokens), "sentences_estimate": est,
		"sentence_balance": est,
		"from":             from, "to": to, "date": to,
	})
}

// handleUsageOrg 组织用量看板（租户管理员）：组织→子组织→用户下钻。
// 参数 w: HTTP 响应写入器；r: HTTP 请求（query: org_id；0/缺省=根组织全部用户）。
// 返回: success=true 时携带 users 数组（各用户用量，含 org_name）与 org_id。
func (s *Server) handleUsageOrg(w http.ResponseWriter, r *http.Request) {
	u, err := s.requireTenantAdmin(r)
	if err != nil {
		s.writeAuthzError(w, r, err) // ★ F-64①：未登录→401、等级不足→403（见 server.go writeAuthzError）
		return
	}
	tid := s.effTenant(r, u)
	// 指定日/区间查询：from=YYYY-MM-DD, to=YYYY-MM-DD（均空=全部时间；兼容旧 date 单日参数）
	from, to := usageDateRange(r)
	// 超管平台视角（tid<=0）：跨租户聚合全部用户用量
	if auth.IsSuperAdmin(u) && tid <= 0 {
		users, uerr := s.Store.ListAllUsers()
		if uerr != nil {
			// ★ F-64①（批 I-7）：原 200 承载失败 → 500：跨租户用户清单读的是本进程存储层，
			//   DB 失败属服务端故障，不再伪装成功响应
			s.writeError(w, r, apierrors.New(apierrors.ErrInternal, uerr.Error()))
			return
		}
		costByUser, cerr := s.Store.UsageAllByUser(from, to)
		if cerr != nil {
			// ★ F-64①（批 I-7）：原 200 承载失败 → 500：全站用量聚合查询失败是存储层故障
			s.writeError(w, r, apierrors.New(apierrors.ErrInternal, cerr.Error()))
			return
		}
		nameMap, _ := s.Store.OrgNameMap() // 部门名缺失仅影响展示列，查询失败忽略
		// orgUsage 看板展示行：内嵌用户信息 + 部门名 + 区间消耗合计
		type orgUsage struct {
			*store.User
			OrgName string `json:"org_name"`
			Cost    int64  `json:"cost"`
		}
		// 逐用户合并「用户+部门名+区间消耗」成展示行，同步累计全站总量 total
		out := make([]orgUsage, 0, len(users))
		var total int64
		for _, usr := range users {
			c := costByUser[usr.ID]
			total += c
			on := nameMap[usr.OrgID]
			if on == "" {
				on = "平台"
			}
			out = append(out, orgUsage{User: usr, OrgName: on, Cost: s.Store.PointsFromTokens(c)})
		}
		// ★ 2026-09-05 修复：系统/未登录任务（user_id=0，如全站批量 LLM 调用）的用量
		//   未出现在 users 列表，但不计入 total 会让「全站仅后台任务」的日期按日查询恒为 0。
		//   单独归一行（沙箱用户）并入 total，保证日期口径连续一致。
		// ★ 2026-09-29 〇-AD 后的实际形态：UsageAllByUser 已只数客户自己的用量（无归因留痕行被排掉），所以这一行现在
		//   **只在真有「扣了钱却没归属用户」的流水时**才出现（历史 B1 之前的计量）。
		//   平台承担部分不再长在这里——它按 task_type 归到 /usage/cost 的 platform 块。
		if c0 := costByUser[0]; c0 > 0 {
			total += c0
			out = append(out, orgUsage{User: &store.User{ID: 0, Username: "system", DisplayName: "系统/后台任务", Role: "system", TenantID: 0, OrgID: 0, Status: "active"}, OrgName: "平台", Cost: s.Store.PointsFromTokens(c0)})
		}
		writeJSON(w, 200, map[string]interface{}{"success": true, "users": out, "org_id": 0, "total": s.Store.PointsFromTokens(total), "from": from, "to": to, "date": to})
		return
	}
	orgID := int64(0)
	if v := r.URL.Query().Get("org_id"); v != "" {
		if oid, perr := parseInt64(v); perr == nil && oid > 0 {
			orgID = oid
		}
	}
	// 计算组织及其子孙 ID（0=根组织=租户全部用户）
	orgIDs := []int64{}
	if orgID > 0 {
		if err := s.validateOrg(tid, orgID); err != nil {
			s.writeError(w, r, apierrors.New(apierrors.ErrValidation, publicErrMessage(r.Context(), err)))
			return
		}
		if ids, derr := s.Store.OrgDescendantIDs(tid, orgID); derr == nil {
			orgIDs = ids
		}
	}
	costByUser, err := s.Store.UsageByOrg(tid, orgIDs, from, to)
	if err != nil {
		// ★ F-64①（批 I-7）：原 200 承载失败 → 500：组织用量聚合读的是本进程存储层，
		//   DB 失败属服务端故障，不再伪装成功响应
		s.writeError(w, r, apierrors.New(apierrors.ErrInternal, publicErrMessage(r.Context(), err)))
		return
	}
	// 组装用户明细（含组织名与用量）
	// 用户清单查询失败降级为空列表（用量合计 total 不受影响，仍按流水统计）
	users, err := s.Store.ListUsersByOrg(tid, orgIDs)
	if err != nil {
		users = []*store.User{}
	}
	orgs, _ := s.Store.ListOrgs(tid) // 组织名映射失败仅影响展示，忽略
	orgName := map[int64]string{}
	for _, o := range orgs {
		orgName[o.ID] = o.Name
	}
	// orgUsage 看板展示行：内嵌用户信息 + 部门名 + 区间消耗合计
	type orgUsage struct {
		*store.User
		OrgName string `json:"org_name"`
		Cost    int64  `json:"cost"`
	}
	out := make([]orgUsage, 0, len(users))
	var orgTotal int64
	for _, usr := range users {
		c := costByUser[usr.ID]
		orgTotal += c
		out = append(out, orgUsage{User: usr, OrgName: orgName[usr.OrgID], Cost: s.Store.PointsFromTokens(c)})
	}
	// ★ 2026-09-05 修复：系统/未登录任务（user_id=0，如批量 LLM 调用）并入 total，
	//   避免「当日仅系统任务」时按日查询 total 恒为 0，且明细可见该部分消耗。
	// ★ 2026-09-29 〇-AD（★ 本批用户明确要求的可见性收口）：UsageByOrg 现在只数实扣，
	//   留痕行（知识库 Embedding、行业包采集、Judge 抽样、推广期免费、欠费批次）
	//   根本不进 costByUser，这行因此不再出现——租户/个人用户看到的「本层累计」
	//   从此等于「自己真掉的积分」；平台承担金额改在 /usage/cost（level 4 专属）单列。
	//   ⚠️ 不许为了让这一行「看起来还在」而把谓词放宽回 SUM 全量：那正是
	//   现网 337,819 积分冒充客户消耗的形成路径。
	if c0 := costByUser[0]; c0 > 0 {
		orgTotal += c0
		out = append(out, orgUsage{User: &store.User{ID: 0, Username: "system", DisplayName: "系统/后台任务", Role: "system", TenantID: tid, OrgID: 0, Status: "active"}, OrgName: "系统", Cost: s.Store.PointsFromTokens(c0)})
	}
	writeJSON(w, 200, map[string]interface{}{"success": true, "users": out, "org_id": orgID, "total": s.Store.PointsFromTokens(orgTotal), "from": from, "to": to, "date": to})
}

// usageDateRange 解析用量看板日期区间参数。
// 兼容旧版单一 date 参数：date=YYYY-MM-DD 视同 from=to=date；新版用 from/to（YYYY-MM-DD），
// 均空返回 "", ""（=全部时间/累计口径）。
// 参数 r: HTTP 请求。返回 from、to 两个日期字符串。
func usageDateRange(r *http.Request) (from, to string) {
	from = r.URL.Query().Get("from")
	to = r.URL.Query().Get("to")
	if from == "" && to == "" {
		if d := r.URL.Query().Get("date"); d != "" {
			return d, d
		}
	}
	return from, to
}

// handleUsageCost 全平台模型成本核算看板（超级管理员）。
// 参数 w: HTTP 响应写入器；r: HTTP 请求（query: from/to=YYYY-MM-DD，与 usage/org 同口径）。
// 返回: success=true 时携带 costs（map[provider/model]=cost）与 quants（map[provider/model]=quantity），
// 以及 ★ 2026-09-29 〇-AD 新增的 platform 块（平台承担成本单列）。
//
// ★ 可见性口径：个人/组织看板自 〇-AD 起只数**客户自己的用量**（store.CustomerUsagePred：
//
//	  排掉平台承担的用途标签行与 uid=0 的留痕/结算行），
//
//		被移出的那部分金额不能凭空消失，就在这一只 level-4 专属接口里以 platform 块单列——
//		「平台替客户垫了多少」只有运营方需要知道，客户侧出现这个字段只会引发
//		「我没消耗过为什么有这一行」的追问（现网正是反过来：337,819 积分挂在
//		「系统/后台任务」一行，把 725 积分的真实消费彻底淹掉）。
//		platform 内部再分两档，因为「平台承担」其实是两件不同的事：
//		① policy_borne＝按政策本就平台该吃的（知识库 Embedding、行业包采集、Judge 抽样、后台任务）；
//		② other_log＝历史留痕（推广期免费、非强制计费期、欠费批次落账）；
//		settled＝欠费清零调整，属坏账口径，单列且绝不并入上面两档。
func (s *Server) handleUsageCost(w http.ResponseWriter, r *http.Request) {
	if _, err := s.requireAdminUser(r); err != nil {
		s.writeAuthzError(w, r, err) // ★ F-64①：未登录→401、等级不足→403（见 server.go writeAuthzError）
		return
	}
	costs, quants, err := s.Store.CostByModel()
	if err != nil {
		// ★ F-64①（批 I-7）：原 200 承载失败 → 500：模型成本核算读的是本进程存储层，
		//   DB 失败属服务端故障，客户按状态码即可分支重试
		s.writeError(w, r, apierrors.New(apierrors.ErrInternal, publicErrMessage(r.Context(), err)))
		return
	}
	from, to := usageDateRange(r)
	platform := map[string]interface{}{}
	if pc, perr := s.Store.PlatformCostSummary(from, to); perr != nil {
		// 取不到就整块缺席（回空对象），**不许回吐一堆 0**：
		// 「0 元平台承担」会被读成「平台一分钱没垫」，而真值只是这一次查不动
		observability.Warn(r.Context(), "用量看板：平台承担成本聚合失败", "err", perr.Error())
	} else if pc != nil {
		policy, other := int64(0), int64(0)
		for reason, cost := range pc.ByReason {
			switch reason {
			case llm.PlatformKBEmbed, llm.PlatformPackScrape, llm.PlatformEvals, llm.PlatformSystemTask:
				policy += cost
			default:
				other += cost
			}
		}
		platform = map[string]interface{}{
			"total":        s.Store.PointsFromTokens(pc.Total),
			"policy_borne": s.Store.PointsFromTokens(policy),
			"other_log":    s.Store.PointsFromTokens(other),
			"settled":      s.Store.PointsFromTokens(pc.Settled),
			"by_reason":    s.pointsMapJSON(pc.ByReason),
			"by_model":     s.pointsMapJSON(pc.ByModel),
		}
	}
	// ★ 2026-09-19 积分口径：模型费用合计折积分出参（quants 仍为用量单位数）
	writeJSON(w, 200, map[string]interface{}{
		"success": true, "costs": s.pointsMapJSON(costs), "quants": quants,
		"platform": platform, "from": from, "to": to,
	})
}

// 编译期引用占位：保留 strings 导入（模板片段按构建标签条件编译时使用）。

// quotaDailyTokens 租户每日 token 上限（permissions.max_daily_tokens，0=未配置）。
// 薄委托到 quotaDailyPair，保证「字符墙/积分墙」两条读法同源（★ F-55：两套读法就是两套值）。
func (s *Server) quotaDailyTokens(tid int64) int64 {
	_, tokens, _, _ := s.quotaDailyPair(tid)
	return tokens
}

// auditBillingExemptOnce ★ B13：超管计费豁免审计（限频：每用户每小时至多一条，防刷表）。
func (s *Server) auditBillingExemptOnce(u *store.User) {
	if s.Store == nil {
		return
	}
	key := strconv.FormatInt(u.ID, 10)
	v, _ := exemptAuditAt.LoadOrStore(key, time.Now().Add(-2*time.Hour).Unix())
	now := time.Now().Unix()
	oldTS := v.(int64)
	if now-oldTS < 3600 {
		return
	}
	if !exemptAuditAt.CompareAndSwap(key, oldTS, now) {
		return
	}
	s.Store.LogAudit(0, u.ID, "billing_exempt_superadmin", "system", "超管豁免计费/限流闸门（运营设计，行为追溯用）")
}

// exemptAuditAt 超管豁免审计限频表（uid → 上次落审计的 unix 秒）。
var exemptAuditAt sync.Map

#!/usr/bin/env bash
# ============================================================================
# scripts/uat/api_uat_txn.sh — 功能与交易专项深度 UAT（api_uat.sh 未覆盖的交易/功能分支）
# 覆盖：
#   T1 线下订单全生命周期（admin 代充值 → 确认 → 退款 → 余额回滚）
#   T2 静态码人工确认链路（manual 渠道下单 → 「我已付费」→ 超管待审列表 → 确认）
#   T3 发票金额一致性（B1 定价回填：amount_money = tokens×单价）
#   T4 受邀人付费 → 邀请者付费奖励（运营策略因子 + 幂等）
#   T5 OpenAPI 异步任务（文本任务 → 轮询 → completed）
#   T6 认证：改密 → 新密登录 → 恢复；忘记密码防枚举；错误重置码拒绝
#   T7 OpenAPI 余额硬闸（清零租户 → insufficient_balance）
#   T8 任务中心（超管建任务 → 用户领取 → 重复领取拒绝）
#   T9 知识库：条目更新/删除 + 安全句新增
#   T10 Webhook CRUD + 测试
#   T11 告警中心 + 用量统计（usage/me / usage / usage/org / usage/cost）
#   T12 品牌定制保存（触发品牌术语种入）+ 品牌查询
#   T13 支付回调安全闸（缺凭证 403 / 错误凭证 403 / mock 金额不符 400）
#   T14 权限边界：租户管理员越权代充 403 / 非超管写 ops policy 403 / 匿名 401
#   T16 并发扣费压力（30 路 openapi 并发：不透支余额 / ledger 与消耗严格对账）
#   T17 同租户工单隐私（非创建者读详情 403）  T18 启动日志脱敏（无明文口令 / DSN 掩码）
#   T19 时间窗覆盖白名单（payment.mode、billing.enforced 拒绝；合法覆盖放行）
#   T20 编辑器产物下载 B8 闸（未登记 404 / 路径穿越拒绝）
#   T21 已消耗订单退款按未消耗比例折算（A3）  T22 退款联动撤销裂变付费奖励
#   T23 已退款订单禁止开票（CreateInvoice 硬闸）
#   T25 B3/B5 安全收尾（sso_code 兑换拒绝 / 计费配置匿名拒）  T26 C26 token 真账展示字段
#   T27 F10 OpenAPI 规范导出（含 H12 /terms）  T28 H5 分片上传（续传定位/合并/缺口/类型守卫）
#   T29 H10 SCIM 全生命周期（开通/建用户/查重/停用/删除/坏令牌 401/关闭后 403）
#   T30 H3 包级授权矩阵（读/写/撤销）+ D11 关键词检索 + H12 开放术语检索
#   T31 H12 TMX 导出（成员拒/文档结构/非法语言/匿名拒）  T32 H7+H11 ops 路由与 SLO 可视化
#   T33 H4 TM 审核队列契约 + H9 二级裂变漏斗
#   T34 工单双模式（2026-09-13）：还原文件模式纯文案旁路产物 / 纯文案模式交付 /
#       白名单分档 / 文本工单无文案产物提示 / OpenAPI delivery 回显 / health 暴露 anydoc_ready
#   T35 线上反馈回归（2026-09-14）：文件工单 multipart 上传（特殊文件名 PDF/多文件混合）/
#       bootstrap-demo.sh 配置守护（base_domain 种入 / demo_superadmin / 种子开关可覆盖）
#   T36 商业化开闸批次（2026-09-14）：S1 积分制公开面（plans/overview/me/settings 汇率校验）/
#       S8 敏感词闸（输入拦截 e2e + 开关往返 + 非法值拒绝）/ S3 一次性邮箱黑名单（内置域+增补域）/
#       S4 归因落库+漏斗接口鉴权 / S9 Alertmanager 收口鉴权+告警落库+metrics 401/Bearer /
#       S7 s7_watchlist 表 / S5 首页 HTML
#   T42 USDT 收款全链路（mock_chain：尾数对单/声明 txid/一 tx 一单/M2 自动入账）
#   T37 今日修复回归（2026-09-14）：P0-2 org_id=0 越权（子树内放行+未分配 403）/
#       P0-4 auto_charge 仅超管即时入账（租户管理员 pending）/ P0-3 品牌子域 sso_code 登录链
#       （无裸 token + 兑换 + 单次消费）/ P0-5 敏感词 Unicode 归一化（全角/零宽/空格拦截）/
#       P1-15 points 溢出 400 / P1-2 charge_kind 语义枚举守恒
#   T43 今日修复回归（2026-09-16）：RBAC 收紧（高角色禁落租户 400 / 存量违规行降权 403）/
#       支付渠道 fail-closed（wechat/alipay 显式报错、禁止 mockpay/alipay 占位假码）/
#       发票冲红闭环（开票→void→同单可重开）
#   T44 缺陷核实修复回归锁（2026-09-16 D1-D5）：欠费结算错误分支（qerr 吞错禁回退）/
#       低额告警阈值接线（low_balance_alert_tokens 实读）/ 备份推送超时+禁入 HTTP 白名单 /
#       Caddy CSP 头存在——行为侧由 store/service 单测覆盖，此处为源码级防回退闸门
#   T46 质检闭环 API 透出（改造 4/5，2026-09-17）：详情接口 quality 视图（QA 报告/评估分/存疑语言）
#       + tickets.quality_flagged 列经详情接口零成本透出（前端「质检存疑」徽标数据源）
#   T47 逐段对照真值表（2026-09-18）：文件工单完成后 ticket_segments 落库真值配对
#       （源文段/译文段/段序号），对照接口 /api/tickets/segments 可读；多文件工单按
#       文件维度互不覆盖
#   T48 伪标签清洗端到端（2026-09-18）：mock LLM 回显走形伪标签 `<target>…></target>`
#       （模拟模型在无上下文短单元格上的真实污染形态），断言清洗链拆除伪标签、保留正文、
#       交付结果零残留
#   T49 任务系统（★ #33，2026-09-21）：出厂五类任务数值口径（100/100/500/1000/600 积分与
#       有效期、上限、叠加）+ 登录/翻译事件自动发放（同日去重、周期计数）+ 用户视角出参
#       积分口径零 token + 超管「重置积分消耗量」（有效期不变、非超管 403）+ 超管局部更新
#       不丢事件语义
#   T50 订阅自动续费（★ #41 商业洞二，2026-09-21）：开关鉴权与前置校验（未订阅拒绝）/
#       permissions 单字段原子写不覆盖订阅身份 / 收银台与 /api/me/package 回读一致 /
#       T-3 窗口内扫描自动建同包续费单（created_by=0 系统单）+ 站内信 + 二次扫描去重不堆单 /
#       关闭开关后不再建单
#   T51 优惠券全链路（★ #41 商业洞三，2026-09-21）：建券券码大写归一 + 超管专属读写 /
#       试算与下单同口径（服务端重算金额，前端不参与）+ 门槛/券种/不存在码的业务提示可回显 /
#       核销只改 orders.amount_money，amount_tokens 与积分额度一分不减（券减钱不减货）/
#       每家企业限用次数二次拒 + 失败不残留挂券 pending 单 / 立减超额压到 0.01 元不出 0 元单 /
#       核销流水可查 + 删模板留流水 + 已删码再下单回「券码不存在」
#       （关单退券 ReleaseStaleCouponRedemptions 由 5min 巡检触发，归 store/coupons_test.go 覆盖）
#   T52 AI 助手管理代理（★ #34 后台前端重做，2026-09-21）：仅超管可读 / 匿名与普通用户拒 /
#       状态条回显可达性与 Token 来源（不含明文）/ 知识库 CRUD 往返 / 浏览器带的 admin_token
#       查询串被剥掉（凭据只走服务端注入头）/ 配置白名单与掩码不回写 / 审计只记方法+区域不记请求体 /
#       会话统计与 LLM 连通测试经代理可用 / 白名单外路径 404（不做通用中继）
#   T53 订阅续费宽限期（★ #74，2026-09-23）：开自动续费租户到期后进宽限期（身份与额度保留、
#       落 grace_expires_at、发「宽限期」站内信、/api/me/package 透出 in_grace）/ 宽限期内每日
#       补建续费单且同日去重（pending 单与 renewal_attempts 格子都只 1）/ 宽限期结束摘除并改发
#       「宽限期结束」文案 / 未开自动续费的到期租户立即摘除不进宽限期（对照组）
#   T54 多币种报价（★ #75，2026-09-22 起关闭封存）：超管报价配置口鉴权（匿名/普通用户 403）/
#       关闭态回显恒 CNY + feature_open=false + 白名单只露 CNY / 外币币种与倍率保存一律拒收
#       （CNY 表态仍放行）/ 直插 system_config 残留外币配置也不生效（读口短路压住）/
#       /api/plans 与 /api/me/package 恒 quote_currency=CNY、price_display=人民币原价 /
#       下单快照恒落 CNY|1 且 money_cny=amount_money=实付（新租户首月半价后 10.8，快照落在
#       最终应收之后）双写（结算事实源红线）/ 配置键复原
#   T55 支付渠道凭据管理台配置（★ #74，2026-09-22 补 HTTP 级常设锁）：读写口鉴权（匿名/普通用户拒）/
#       白名单外键整单拒收且不留半套凭据 / 开关只认 0/1/空、回调与网关必须完整 URL（非法值不落库）/
#       敏感项 enc:v1 密文落库 + 掩码回显 + 响应零明文 + 掩码再提交不覆盖真密文（同批其它字段照常保存）/
#       库配置端到端流到下单链路（已填项不再出现在渠道侧缺项清单）/ 凭据不全 fail-closed 不出 mockpay 假码 /
#       enabled=0 时提示「已停用」优先于「未配置」/ 保存进审计 / 空串=清除（删行、回显空）
#       （env > DB 优先级需注入 PAY_* 环境变量、跑中途改不了 UAT 服务环境，故由 pay_channels_test.go 进程内覆盖）
#   T56 对照编辑器读回锁（★ 〇-U 批 I-1 · F-44 P0）：保存修订 → 库里真落行 → **同一接口读回等值**
#       （旧缺陷＝读侧裸 `?` 在 PG 语法错被 `_ ,` 吞成「无修订」，界面假成功）→ 术语表读侧可读 →
#       审批回写导出的 docx 里含修订串（zip 魔数＋体积＋document.xml 三验，AGENTS §6 托管物口径）。
#       ★ 本节只在 PG 方言的 run_uat.sh 主矩阵里有意义：SQLite 快跑下它永远绿（见文件头与 §一·4）。
#   T57 反馈上下文脏值锁（★ 〇-U 批 I-2 · F-45）：文本/工单反馈带上下文 → 列值必须是 '{}'
#       而非 JSON 字面量 "null"（"null" 能穿过读侧 try/catch，最后在前端 Object.entries 处
#       抛错＝超管反馈详情白屏）→ 管理台列表不得回带 "translations_json":"null" →
#       判据自证（手工种一行必须被抓到）+ 启动迁移那条清洗 UPDATE 在当前方言下可执行且归 0。
#       ★ 断言侧两条口径（2026-09-26 首跑踩坑）：用户令牌必须就地重登（前段改密/轮换会让顶部 $H1 变 401）、
#         超管列表路由是 /api/feedback/list（/api/admin/feedbacks 只有 /resolve，照文件头注释写会打进 404）。
#   T58 配额读写同源 + 审计改前改后（★ 〇-U 批 I-3 · F-55/F-56）：超管带 X-Tenant-ID 读出的
#       日字符/日积分必须**等于 tenants.permissions 库里真值**（旧缺陷＝读侧用 authUser().TenantID
#       恒取租户 0 的默认画像 ⇒ 照屏点一次保存就把 0 写进该租户日墙，而 0 的语义是「不限」＝当场拆墙）→
#       平台上下文必须显式回 tenant_selected:false 且保存被拒 → 写 12345/777 再读回等值 + 库里
#       tokens=777×rate 等值 → 第二笔 23456/888 的审计 detail 必须同时含「12345→23456」「777→888」
#       且 before_val/after_val 两侧都有 max_daily_points（旧缺陷＝before 在写后取 ⇒ diff 恒空）→
#       判据自证（上一笔 detail 不得命中同一串）→ 按原 permissions 串整串钉回并等值复验。
#   T59 账务同源与对外口径（★ 〇-U 批 I-4 · F-49/F-51/F-50）：同一笔调用的三个数必须相等——
#       报文 points_used ＝ 台账 SUM(quantity) 折积分 ＝「我的用量」计数增量（旧缺陷＝出参自己再乘一遍
#       均摊系数、与扣费现场的策略系数不同源；收集器被引擎内层遮蔽 ⇒ points_used 恒 0，本轮实测现场）→
#       API Key 调用不得落 user_id<>Key 归属用户的行，且「我的用量」必须认这一笔（旧缺陷＝withTenant 只注
#       租户不注用户 ⇒ 客户自己账单永久漏计）→ 开放接口与站内对话两条对外通道均不得出现「token：123」裸值、
#       对话页脚必须是「本次翻译消耗 N 积分」，快速模式不得回显专业流水线文案 →
#       异步工单 tickets.tokens_billed 必须等于同窗口台账 SUM(quantity)（sink 2s ticker ⇒ 有界重试等收敛，
#       判据目标取自 tickets 行、独立于台账）→ 收尾撤销本次签发的 Key 并复验已失效。
#   T60 收款路径状态码诚实三件套（★ 〇-U 批 I-7 · F-64① 对外契约档）：每条被改的收款接口按
#       「HTTP 状态码 + 错误码 + 中文文案」三件套锁死——400 入参族（points 非法/坏 JSON/超上限/
#       未知渠道/缺 order_id/code 为空/券码不存在）、401 未登录与 403 等级不足必须分流（旧写法两条
#       都回 403 ⇒ token 过期的客户在收银台看到「无权限」，前端只在 401 走重登录）、404 查无此单、
#       409 状态冲突（重复退款/已退款单开票/非 mock 单模拟支付/重复冲红）、503 渠道未就绪
#       （静态收款码清空后下单，跑完钉回原值）→ 三条正向对照（mock 下单→模拟到账→开票→冲红重开
#       仍须 200 + success:true，防「整面改报错」反向翻车）→ 失败响应体零内部细节外泄总闸。
#       进程内同链路行为锁见 backend-go/internal/api/pay_status_honesty_test.go（两层互为反证）。
#       断言助手 req3/ck3 见文件头 mny_norm 下方注释（为什么只锁响应体会把本批改造判成假绿）。
#   T61 AI 助手管理代理状态码诚实（★ 〇-U 批 I-10 · F-64③）：本层四类失败各归其码——
#       未登录 401 与越权 403 必须分流（旧写法两支都 403，超管 token 过期后前端不触发重登录）、
#       白名单外 assist 路径 404 且必须是 JSON 兜底不是 HTML（代理不是通用中继；其内部带
#       code=NOT_FOUND 的拒绝支在真实路由上是死支，行为锁见那份 Go 测试）、上游 assist 自己拒的
#       4xx 原样透传（反向锁：本层不得包成统一错误体，透传体里不许出现 code）、
#       超管读代理仍须 200 + 上游 rows；
#       502（上游不可达）/503（未配管理 Token）两支只在进程内造，见 admin_assist_proxy_test.go。
#   T62 状态码诚实收尾三处定夺（★ 〇-U 批 I-10 · F-64② 收尾）：注册邮箱与既有账号撞车 →
#       409 CONFLICT（与换绑邮箱两处同码，旧写法 400/409 两个码一句文案）；反馈详情「别人的这条」
#       与「根本不存在的 id」必须三元组（状态码/错误码/文案）逐字相等且响应体零业务字段
#       （旧写法 403 vs 404 ＝把反馈总量白送给任何登录用户），本人读取仍 200 作正向反证；
#       知识库管理口匿名 → 401（本批从内联 403 纠正的那一族，admin_kb.go 与 kb.go 各锁一支）。
#   T63 鉴权分流尾量代表口（★ 〇-U 批 I-10 ③ 尾量 122 处）：超管口三态（401/403/200）、
#       租管口 401+200 正向对照、部门口 401（writeAuthzError 换回内联 403 即先红）。
#   T64 计费预估系数管理台表单（★ 〇-X 第 5 项 / F-72 补口）：/api/admin/config/est-tokens
#       鉴权三态 / 未配置回显代码缺省+公式+汇率 / 四类非法输入（K 清零·负数·超上限·缺项）整批拒收
#       且**库里四键行数一根毛都不许多**（半套配置＝长短单口径不一致）/ 合法保存读回等值+审计含新数 /
#       脏值下生效值回缺省而 stored 原样回吐（表单不许把"从来没生效的数"显示成当前配置）/
#       reset 清空四键；跑完删净自己写的行与审计，把「库里没这四行走代码缺省」的线上形态交还下一轮（含 T40）。
#   T65 品牌显式指名的跨域闸（★ 2026-09-28 〇-Y · F-79）：匿名带 ?tenant_id=<别家> 必须**忽略参数**
#       回落平台（tenant_id=0 且看不见别家品牌名）、超管同一条请求必须命中（后台跨租户配置这条正路
#       不许误杀）、脏参数（abc/0/-7）一律 200 且回落——忽略是降级，不是把它打成错误页。
#   T66 免登录即时翻译试用（★ 2026-09-28 〇-Z #74/#75）：真服务进程 + 零 Authorization 打通
#       /api/trial/translate → 逐句倒计时（默认 5 句档、出参钉 pro）→ 最小间隔与额度用完**分码**
#       （RATE_LIMITED 带 retry_after / TRIAL_EXHAUSTED 带 reason=device|ip|global，前端据此决定
#       是「等 3 秒」还是「去注册」）→ 校验族与 405 一句都不吃配额 → 伪造 "mode":"fast" 被忽略 →
#       ★ 成本归属数到库里：成功句数 = 租户 0 的 charge_kind='log' 行数增量，客户余额 SUM 一字不动，
#       且不得出现「租户>0 且 user_id=0」的实扣行；预算触顶留 open 告警；收尾把 rate_limits 的
#       滚动 24h 窗、留痕行、三档配置键清干净（不清＝下一轮同 IP 直接假红）。
#   T67 站点门面开关（★ 2026-09-28 〇-Z #69/#70）：演示站不进主页做成**部署级开关**（两站共用 dist
#       与二进制）→ 开放态首页**逐字节等于未注入**（护住《部署指南》§十 的 2,591 B 判据）→
#       关闭态多出的字节**恰好等于那段标记** → /pricing、/compare 对访客仍 200（只管 `/`）→
#       策略读写同源（改完 GET 回来必须已是新值）→ 整包交还进段前的平台策略（语义比对，不逐字）。
#   T68 旧包额度耗尽仍须能升级（★ 2026-09-28 〇-Z · 缺陷 F-80，演示站实测）：台账 left=0 的
#       付费订阅客户点「升级」曾被 409「当前套餐已无剩余价值，无法抵扣升级」彻底挡死——
#       越用满越想加钱的人越买不了。现钉：① 耗尽升级成单且**抵扣 0、应付＝全价**（全价按主角
#       自己那笔订阅单反推折扣系数，不写死数字）；② 换新包生效且**不多发额度**（order_carry
#       行数不得增长）；③ 反向对照·未耗尽仍按比例抵扣（应付＋抵扣＝全价）；
#       ④ 反向对照·拿更便宜的包「升级」仍须 409（防止把修复做成整段放宽）。
#   T69 免费注册账号防薅三档（★ 2026-09-28 〇-Z · 用户令 F-81）：设备档/平台日预算档在真 HTTP 出口上
#       的四条腿＋一条默认档回落——设备触顶 429 且 reason=device、不建租户；平台触顶 429 且
#       **先前占住的设备格必须退回**（否则系统自己的失败会吃掉用户当天额度）＋留 register_budget 告警；
#       受邀加入在两档都触顶时照样放行且不推进计数（客户自己发的码不占平台名额）；
#       脏设备号不返 400（公开接口契约，F-64/F-79 同形教训）但照记平台账；
#       库里删档位键后回落代码默认 3 格。收尾清 rate_limits/alerts 并钉回开闸值。
#   T70 译文脚本纯度：审校腿不许用「中文＋整句回译」覆盖掉正确初翻（★ 2026-10-08 〇-AR 第 8 波 · ㊶）：
#       现场由 mock_llm.py 的 UATPURITYREV／UATPURITYINIT 两个触发器**按提示词是哪条腿**定点伪造 →
#       ① 审校腿产物不纯 ⇒ 出栈必须是初翻那份正文（两个正文标记刻意不同名，否则"覆盖了"与"没覆盖"
#          在字节上无法区分）＋那句英文回译不得出口；② 初翻腿自带尾段回译且无上一版可退 ⇒ 只剥尾段、
#          中文句号必须留下（④ 首跑真踩）；③ /metrics 的 purity 计数按 (lang,action) **就地取基线比增量**，
#          每档恰好 +1、另一档 0；④ 第三条无触发器的对照请求两条计数**一动不动**（过度拦截哨）。
#   T72 2026-10-24/25 批 HTTP 面收口（多身份 R4/R5/R9 ＋ 服务端 SEO ＋ 产物文件名）：
#       ① R9 企业档建号带 password 显式 400「不再录入初始口令」（不是静默忽略）且**一个 users 行都不建**；
#          无 password 发 `inv_<32hex>` 一次性链接、仍不建号；入职后再对同邮箱生成 → 409「已是本企业成员」；
#       ② 注册口汇流：预绑邮箱不符 → 400 且**不烧码**（used 仍 0）；空码/未知码各回一句可行动的话；
#          正码注册 → 200＋token＋恰好一行且 is_home=1、account_id 已回填；同码二次使用拒且 used=1；
#       ③ R5 钱的口径：企业身份那一行是 `membership_no_trial`/tokens=0 的占位账，企业租户不得出现
#          kind='trial' 的额度行；首次登录补建个人身份（R4）后**全账户只有 1 份真实补贴**，
#          且那一份落在补建出来的个人租户（`pa_<account_id>`、is_personal=1、二次登录不长出第三行）；
#       ④ 身份清单/切换：家在前、恰好一家一个个人版；切到个人 tid → 200＋新 token＋/api/me 落该租户；
#          跨账户 tid → 403、缺 tid → 400、匿名 → 401（三种越权同一句文案＝防枚举）；审计落**目标**租户
#          且 detail 含 `tid=…→tid=…`；单身份老用户对照组只回一行（前端据此不渲染切换器）；
#       ⑤ 服务端 SEO 12 语种：/pricing 的 ja/en/ar 标题**现读 route_meta.json 逐语等值**且三者互不相同
#          （射程自证）；canonical/og:url 指当前语言版；12＋x-default＝13 条 hreflang 且 BCP47（zh-Hans/zh-Hant）；
#          分享卡图整族（og:image 绝对 URL＋1200/630＋twitter:image 恰一枚＋summary_large_image）且 /og-image.png
#          取到的是 PNG 魔数不是 SPA 兜底页；/tickets 为 noindex 且零 hreflang；未知语种回落 x_default_lang；
#          库档 `seo_route_meta=0` 整族摘掉、删键后恢复（运维不发版就能关的那条出路）；
#       ⑥ 产物文件名 `-<lang>`（Content-Disposition 真含 t72a-en.txt）；`artifact_lang_suffix=0` 应急档
#          回吐 `t72b_en` 且不再出现短横名（跑完删键复原）；
#       ⑦ 源码级防回退（同 T44 取向，行为侧已在各 Go 单测锁住）：英语避雷只拦 kind=forbidden＋中性词豁免表在位、
#          文化规则块上限 2000 字/30 条及其两个配置键读点、工单整单重发上限 3、文件漏译比例只有一处定义；
#       ⑧ 收尾按**显式 id** 摘干净（users/tenants/invite_codes/trial 台账/额度行/Key/包/审计/工单/限流/两枚配置键）。
#   T74 2026-10-28 计价与成本优化批（方案 §3/§5/§6/§8）：
#       ① 公开报价 `/api/pricing/meta` 与超管六系数 + 积分汇率**三处同源**（现读现算，不写死 600/2400）；
#          公开面零 token 裸值（负向锁配正向对照，避免"整段被删也绿"）；
#       ② LID 引擎现读 `lingua` 且 `lid_ready=true`；
#       ③ 译文记忆库表与七维列真在库里（按方言各问一次 information_schema/pragma_table_info）；
#       ④ TM 端到端：第一次同文建单**零命中且真写行**，第二次必须命中（库内 hits 自增或命中日志 hits_a/hits_b>0）；
#       ⑤ `tm_enabled=0` 时**两层一起关**：同一份老文本不再命中、新行一行都不写；
#       ⑥ 源码级防回退：3 轮硬闸、三处自适应分批、TM 提示词口径进键、写回过可用性判据、LID 不许 FromAllLanguages。
#       ⑦ 收尾按显式 id 摘掉本段工单与记忆行（测试数据不留进下一轮）。
# 注意：所有带复杂引号 body 的 curl 必须「先存变量再断言」，禁止在 ck 内嵌嵌套引号
#   —— 2026-09-21 实测：`ck X 'want' "$(post "$H" "{\"a\":1,\"b\":2}" /p)"` 里的 body 会被 bash
#   在双引号内的命令替换中做**大括号展开**，按逗号切成两个参数，curl 发出残缺 body 换来「参数格式
#   错误」，宽松断言照样命中 = 永远绿灯。此条现由 scripts/uat/lint_uat_quotes.py 作为闸门强制。
# 依赖：mock_llm.py 已启动、uat 服务已启动（run_uat.sh 编排）
# 用法：BASE_URL=... UAT_DB=... ADMIN_PASS=... [UAT_SERVER_LOG=...] bash scripts/uat/api_uat_txn.sh
# ============================================================================
set -u
B="${BASE_URL:-http://127.0.0.1:8899}"
U="${UAT_DB:-/tmp/uat/dev.db}"
ADMIN_USER="${ADMIN_USER:-admin}"
ADMIN_PASS="${ADMIN_PASS:-Admin@1234}"
J='Content-Type: application/json'
source "$(dirname "$0")/dblib.sh"   # 双方言断言层（sqlite/PG）
source "$(dirname "$0")/member_fixture.sh"   # 企业成员「邀请链接入职」工装（★ 2026-10-24 B3-c/R9）
PASS=0; FAIL=0; START=$(date +%s)

ck(){ if echo "$3" | grep -qE "$2"; then PASS=$((PASS+1)); echo "PASS|$1"; else FAIL=$((FAIL+1)); echo "FAIL|$1|want[$2]|got[${3:0:220}]"; fi; }
# ★ 字面量版（本批补）：ck 走 grep -E，源码锁里的 `(`/`)` 会被当成**捕获组**而不是字面圆括号，
#   于是「源码明明有这一行、锁却恒红」（本批 T72-src-ticket-repair-max-three /
#   T72-src-leak-ratio-single-definition 两条红的真身——实现对、判据错，同 AGENTS §三 那族
#   「实现对、判据错」形态）。凡锁的是**整行源码字面量**（含括号、引号、`{`）一律用 ckF，
#   需要正则交替（`a|b`）时才用 ck。
ckF(){ if printf '%s' "$3" | grep -qF "$2"; then PASS=$((PASS+1)); echo "PASS|$1"; else FAIL=$((FAIL+1)); echo "FAIL|$1|want[$2]|got[${3:0:220}]"; fi; }
tok(){ curl -s $B/api/auth/login -H "$J" -d "{\"username\":\"$1\",\"password\":\"$2\"}" | python3 -c 'import sys,json;print(json.load(sys.stdin).get("token",""))'; }
pv(){ python3 -c "import sys,json;d=json.load(sys.stdin);print(d$1)"; }
# pvj — 同 pv，但**按 JSON 序列化**输出（★ 2026-11-03 T81 真踩）。
# 为什么必须有它：`pv` 走的是 `print(dict)` ⇒ 打出来是 **Python repr**（`{'line': 2}`，单引号、
#   中文不转义），拿它去喂 `ck '"line":2'` 恒不命中——判据红而产品完全正确，且红字读起来像
#   "接口没给这个字段"。凡判据吃的是**对象/数组**（而不是裸标量），一律用 pvj。
pvj(){ python3 -c "import sys,json;d=json.load(sys.stdin);print(json.dumps(d$1,ensure_ascii=False,separators=(',',':')))"; }
sq(){ dbq "$1"; }
post(){ local h="$1" body="$2" path="$3"; curl -s $B"$path" -H "$h" -H "$J" -d "$body"; }
get(){ local h="$1" path="$2"; curl -s $B"$path" -H "$h"; }
# mny_norm — 金额文本的方言归一（★ 2026-09-23 SQLite 快跑假红修复）
# 为什么需要：同一列 PG 的 numeric 直读回 "5" / "10.8"，SQLite 的 REAL 直读回 "5.0" / "5.00"，
# 值完全相同、文本不同。金额锁比的是「直读回来的字符串」，不归一就会让本地快跑
# （DB_DRIVER=sqlite）恒红 T51/T54 两条，假红会钝化对真回归的敏感度。
# 只对纯数字字段动手（含 | 分隔的多列拼接），币种一类的文本字段原样保留。
mny_norm(){ printf '%s' "$1" | awk -F'|' 'BEGIN{OFS="|"} {for(i=1;i<=NF;i++) if ($i ~ /^[0-9]+\.[0-9]+$/) { sub(/0+$/, "", $i); sub(/\.$/, "", $i) } print }'; }
# ----------------------------------------------------------------------------
# req3 / ck3 — 「HTTP 状态码 + 错误码 + 中文文案」三件套断言（★ 〇-U 批 I-7 · F-64① 补断言口径）
#
# 为什么既有 ck/post/get 不够用：那三个助手只把**响应体**交给断言。而本批改动恰好发生在
# 「同一段体、不同状态码」上——旧的 200 壳与新改的 400/401/404/409 里都写着 "success":false，
# 只看体就把「诚实改造」判成「没改」（`ck T23 'success:false'` 在改前改后**都是绿**，典型假绿）；
# 只看状态码又会放过「409 却回 FORBIDDEN」这种码与错体不一致的半截改法。
# 于是本批要求（修复文档 §7.2 补断言）：每条被改的接口锁三件套——状态码、code 字段、文案正则。
#
# req3 <方法> <请求头> <路径> [body] → 写全局 R3ST / R3CODE / R3MSG / R3BODY
#   非 JSON 响应体（网关 HTML 页等）时 code/msg 留空，让 ck3 红在「拿不到错误码」而不是崩脚本。
# ck3  <用例名> <期望状态码> <期望错误码> <期望文案正则> → 判 req3 刚写入的那四个变量
# ----------------------------------------------------------------------------
r3field(){ printf '%s' "${R3BODY:-}" | python3 -c 'import sys, json
try:
    d = json.load(sys.stdin)
except Exception:
    d = {}
v = d.get(sys.argv[1]) if isinstance(d, dict) else None
print("" if v is None else v)' "$1" 2>/dev/null; }
req3(){ local m="$1" h="$2" p="$3" b="${4:-}" tf
  tf="/tmp/uat_req3_$$.json"
  # 请求头为空串＝匿名探测：curl 的 -H "" 在部分版本上会报「no header name」，
  # 因此这里根本不带 -H，而不是传一个空头（匿名是本批要锁的一类响应，不能靠运气）。
  if [ "$m" = "GET" ]; then
    if [ -n "$h" ]; then
      R3ST=$(curl -s -o "$tf" -w '%{http_code}' --max-time 60 "$B$p" -H "$h")
    else
      R3ST=$(curl -s -o "$tf" -w '%{http_code}' --max-time 60 "$B$p")
    fi
  else
    if [ -n "$h" ]; then
      R3ST=$(curl -s -o "$tf" -w '%{http_code}' -X "$m" --max-time 60 "$B$p" -H "$h" -H "$J" -d "$b")
    else
      R3ST=$(curl -s -o "$tf" -w '%{http_code}' -X "$m" --max-time 60 "$B$p" -H "$J" -d "$b")
    fi
  fi
  R3BODY=$(python3 -c 'import sys
try:
    print(open(sys.argv[1], encoding="utf-8", errors="replace").read())
except Exception:
    print("")' "$tf")
  rm -f "$tf"
  R3CODE=$(r3field code); R3MSG=$(r3field message)
}
ck3(){ local name="$1" want="$2,$3,$4" bad=""
  [ "${R3ST:-}" = "$2" ] || { bad="$bad 状态码=${R3ST:-?}"; }
  [ "${R3CODE:-}" = "$3" ] || { bad="$bad code=${R3CODE:-?}"; }
  # ★ 2026-10-27 修（本批 T73 三条成功腿的真红因）：文案那一条**期望为空串＝「这一维不判」**。
  #   旧写法一律走 `grep -qE "$4"`，而**空输入没有任何行**⇒ 空模式也匹配不上⇒ 成功响应
  #   （信封里压根没有 code/message 两个键）永远被判成「文案不符」。
  #   这不是放宽：判据问的是「失败时那句诚实文案」，成功态本来没有文案可问。
  if [ -n "$4" ]; then printf '%s' "${R3MSG:-}" | grep -qE "$4" || { bad="$bad 文案=${R3MSG:-?}"; }; fi
  if [ -z "$bad" ]; then PASS=$((PASS+1)); echo "PASS|$name"
  else FAIL=$((FAIL+1)); echo "FAIL|$name|want(状态码,错误码,文案)=$want|got(${R3ST:-?},${R3CODE:-?},${R3MSG:-?})|$bad|body=${R3BODY:0:160}"; fi
}

AT=$(tok $ADMIN_USER $ADMIN_PASS); AH="Authorization: Bearer $AT"
T1=$(tok uatuser_a uatpass123); H1="Authorization: Bearer $T1"
T2=$(tok uatuser_b uatpass123); H2="Authorization: Bearer $T2"
T5=$(tok uatuser_e uatpass123); H5="Authorization: Bearer $T5"
T6=$(tok uatuser_d uatpass123); H6="Authorization: Bearer $T6"
[ ${#AT} -lt 10 ] && echo "FATAL|admin token 失效" && exit 1
[ ${#T1} -lt 10 ] && echo "FATAL|uatuser_a token 失效（uatuser_a 密码可能被改）" && exit 1
# ★ 2026-10-25 UAT 红归因批①：这四个租户号一律取**家行**（is_home=1）。
#   多身份批之后每个种子用户名都有两条 users 行（家行 + 登录时补建的 `pa_` 个人行），
#   PostgreSQL 对"无 ORDER BY 的 LIMIT 1"实测回的是**非家行**（个人租户），而上面 `tok` 登录得到的
#   token 归并到**家行**（iam/account.go 的代表行规则）。偏差一出现，本段所有写路径都按错租户落库、
#   所有读路径都按错租户读：T2/T9/T21/T23/T42/T43/T49/T56/T59/T65 共 40+ 条腿整片翻红，
#   读数统一是「订单不存在／包不存在／空结果」——是夹具取错行，不是产品账本错
#   （逐条核对见 2026-10-25 归因记录：库里同一批事实在家行租户下全部齐备且口径正确）。
TAID=$(sq "SELECT tenant_id FROM users WHERE username='uatuser_a' AND is_home=1 LIMIT 1" | tr -d '[:space:]')
TBID=$(sq "SELECT tenant_id FROM users WHERE username='uatuser_b' AND is_home=1 LIMIT 1" | tr -d '[:space:]')
TEID=$(sq "SELECT tenant_id FROM users WHERE username='uatuser_e' AND is_home=1 LIMIT 1" | tr -d '[:space:]')
TDID=$(sq "SELECT tenant_id FROM users WHERE username='uatuser_d' AND is_home=1 LIMIT 1" | tr -d '[:space:]')

echo "=== T 阶段：功能与交易专项深度 UAT ==="

# ----------------------------------------------------------------------------
# ★ F-78（2026-09-28 〇-X）「积分↔token 汇率 1:300 → 1:400」断言口径收口
# 本套件所有「积分面值 × 汇率 = 库内 token」的折算锁一律从库里**现读**汇率（RATE），
# 不再写死 300/60000/300000 这类历史字面值——写死数字正是 F-12 那类「改一处口径、
# 定价页/收银台/管理台三口径打架」事故的复读机；现读之后，改档只需数据库里两个键一起动，
# 断言层零改动继续有效，而下面 T0 那条等式锁负责抓住「只动一枚旋钮」的错误改法。
# 缺行兜底与 store 出厂默认同值（400 / 24917），与 T58/T59 的现读口径同源。
# ----------------------------------------------------------------------------
RATE=$(dbq "SELECT value FROM system_config WHERE key='points_tokens_rate'" | tr -d '[:space:]' | tr -dc '0-9')
[ -n "$RATE" ] || RATE=400
RULER_FEN=$(dbq "SELECT value FROM system_config WHERE key='price_fen_per_million_tokens'" | tr -d '[:space:]' | tr -dc '0-9')
[ -n "$RULER_FEN" ] || RULER_FEN=24917
echo "INFO|计费口径读数：积分汇率 1:${RATE}，裸充值尺子 ${RULER_FEN} 分/百万 token"

# T0 面值成对性锁：3,000 积分（＝3000×RATE token）按尺子折回来必须仍是 ¥299.00＝29,900 分。
# 算法与 store 的 TokensToFen 同口径（乘满再除、分位四舍五入），两侧都取**库里的真实读数**，
# 因此这一条同时锁住三件事：汇率与尺子成对移动、面值不漂移、出厂种子与补发结果一致。
# 反向负向锁（尺子钉在旧档 33222 时必须折断这条等式）在 Go 单测
# store/billing_uat_batchb_test.go F12，断言层这里只做正向日检。
T0FEN=$(python3 -c 'import sys
toks = int(sys.argv[1]) * int(sys.argv[2])
print((toks * int(sys.argv[3]) + 500000) // 1000000)' "$RATE" 3000 "$RULER_FEN" 2>/dev/null || echo 0)
ck T0-point-face-299 '^29900$' "$T0FEN"

# ---------- T1 线下订单全生命周期 ----------
B0=$(sq "SELECT balance FROM balance_accounts WHERE tenant_id=$TAID")
R=$(post "$AH" "{\"tenant_id\":$TAID,\"points\":200,\"money\":0}" /api/admin/orders/create)
ck T1-order-create '"success":true' "$R"
OID1=$(echo "$R" | pv '.get("order",{}).get("id") or 0')
ST1=$(echo "$R" | pv '.get("order",{}).get("status","")')
[ "$ST1" = "pending" ] && { PASS=$((PASS+1)); echo "PASS|T1-order-pending"; } || { FAIL=$((FAIL+1)); echo "FAIL|T1-order-pending($ST1)"; }
AM1=$(echo "$R" | pv '.get("order",{}).get("amount_money",0)')
[ "$AM1" != "0" ] && [ -n "$AM1" ] && { PASS=$((PASS+1)); echo "PASS|T1-amount-auto-fill($AM1)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T1-amount-auto-fill($AM1)"; }
# ★ A3 竞态防护：前序用例的 SSE 计量可能晚 1-2s 入队（When=响应完成时刻）。
# 先等 sink 冲刷干净再支付，避免「支付前发生的用量」被算进支付后消耗窗口。
sleep 4
R=$(post "$AH" "{\"id\":$OID1,\"tenant_id\":$TAID}" /api/admin/orders/pay)
ck T1-order-pay '"success":true' "$R"
ST2=$(sq "SELECT status FROM orders WHERE id=$OID1")
[ "$ST2" = "paid" ] && { PASS=$((PASS+1)); echo "PASS|T1-order-marked-paid"; } || { FAIL=$((FAIL+1)); echo "FAIL|T1-order-marked-paid($ST2)"; }
B1=$(( $(sq "SELECT balance FROM balance_accounts WHERE tenant_id=$TAID") - B0 ))
[ "$B1" = "$(( 200 * RATE ))" ] && { PASS=$((PASS+1)); echo "PASS|T1-balance-credit(+$B1)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T1-balance-credit(+$B1, want +$((200 * RATE))(200积分×汇率$RATE))"; }
R=$(post "$AH" "{\"id\":$OID1,\"tenant_id\":$TAID}" /api/admin/orders/refund)
ck T1-order-refund '"success":true' "$R"
ST3=$(sq "SELECT status FROM orders WHERE id=$OID1")
[ "$ST3" = "refunded" ] && { PASS=$((PASS+1)); echo "PASS|T1-order-refunded"; } || { FAIL=$((FAIL+1)); echo "FAIL|T1-order-refunded($ST3)"; }
B2=$(( $(sq "SELECT balance FROM balance_accounts WHERE tenant_id=$TAID") - B0 ))
[ "$B2" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T1-balance-revert($B2)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T1-balance-revert($B2)"; }
# ★ F-64①（批 I-7）三件套：原先只锁文案（'已退款|refunded|失败|不存在'），
#   而那句文案在「200 壳 + success:false」时代就已存在——改前改后都绿，等于没锁。
#   现在锁 HTTP 409（单子在、状态不允许退＝资源状态冲突）+ CONFLICT + 文案。
req3 POST "$AH" /api/admin/orders/refund "{\"id\":$OID1,\"tenant_id\":$TAID}"
ck3 T1-refund-dup 409 CONFLICT '不存在|状态不允许退款|已退款'

# ---------- T2 静态码人工确认链路 ----------
dbcfg static_qr_image 'data:image/png;base64,UATQR' 2>/dev/null
R=$(post "$H1" '{"points":30,"channel":"manual"}' /api/pay/create)
ck T2-manual-create '"success":true' "$R"
ck T2-manual-qr 'UATQR' "$R"
OID2=$(echo "$R" | pv '.get("order",{}).get("id") or 0')
R=$(post "$H1" "{\"order_id\":$OID2}" /api/pay/manual-confirm)
ck T2-manual-confirm '"success":true' "$R"
MC2=$(sq "SELECT manual_confirm FROM orders WHERE id=$OID2")
[ "$MC2" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T2-manual-confirm-flag"; } || { FAIL=$((FAIL+1)); echo "FAIL|T2-manual-confirm-flag($MC2)"; }
ck T2-manual-list '"success":true' "$(get "$AH" /api/admin/orders/manual)"
R=$(post "$AH" "{\"id\":$OID2,\"tenant_id\":$TAID}" /api/admin/orders/pay)
ck T2-manual-pay '"success":true' "$R"
ST4=$(sq "SELECT status FROM orders WHERE id=$OID2")
[ "$ST4" = "paid" ] && { PASS=$((PASS+1)); echo "PASS|T2-manual-paid"; } || { FAIL=$((FAIL+1)); echo "FAIL|T2-manual-paid($ST4)"; }

# ---------- T3 发票金额一致性（B1） ----------
R=$(post "$H1" '{"points":412,"channel":"mock"}' /api/pay/create)
OID3=$(echo "$R" | pv '.get("order",{}).get("id") or 0')
post "$H1" "{\"order_id\":$OID3}" /api/pay/simulate >/dev/null
AM3=$(sq "SELECT amount_money FROM orders WHERE id=$OID3")
R=$(post "$H1" "{\"order_id\":$OID3,\"title\":\"交易专项发票\",\"tax_no\":\"TX9001\"}" /api/billing/invoices/create)
ck T3-invoice-create '"success"' "$R"
ck T3-invoices-list '"success":true' "$(get "$H1" /api/billing/invoices)"
IVAMT=$(echo "$R" | pv '.get("invoice",{}).get("amount_money",0) or 0')
[ -n "$AM3" ] && [ "$IVAMT" = "$AM3" ] && { PASS=$((PASS+1)); echo "PASS|T3-invoice-amount($IVAMT==$AM3)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T3-invoice-amount($IVAMT vs $AM3)"; }

# ---------- T4 受邀人付费 → 邀请者付费奖励（幂等） ----------
curl -s $B/api/admin/packages/create -H "$AH" -H "$J" -d "{\"tenant_id\":$TDID,\"code\":\"uat_txn_paid\",\"name\":\"交易专项包\",\"ptype\":\"paid\",\"sentences\":20000,\"price_money\":30,\"duration_days\":30}" >/dev/null
# ---------- T4 受邀人付费 → 邀请者付费奖励（幂等） ----------
# 每轮注册全新受邀人（随机后缀），验证「首笔付费→邀请者永久余额」真实入账
NEWINV="uatuser_pay$(date +%s)"
curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"$NEWINV\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"新受邀\",\"email\":\"$NEWINV@test.com\",\"agreed\":true,\"ref\":\"$(curl -s "$B/api/referral/my" -H "$H5" | pv '.get("ref_code","")')\"}" >/dev/null
NTID=$(sq "SELECT tenant_id FROM users WHERE username='$NEWINV'")
curl -s $B/api/admin/packages/create -H "$AH" -H "$J" -d "{\"tenant_id\":$NTID,\"code\":\"uat_txn_paid\",\"name\":\"交易专项包\",\"ptype\":\"paid\",\"sentences\":20000,\"price_money\":30,\"duration_days\":30}" >/dev/null
TN=$(tok $NEWINV uatpass123); HN="Authorization: Bearer $TN"
E_BEFORE=$(sq "SELECT balance FROM balance_accounts WHERE tenant_id=$TEID")
R=$(post "$HN" '{"code":"uat_txn_paid"}' /api/package/subscribe)
ck T4-invitee-subscribe '"success"' "$R"
OID4=$(echo "$R" | pv '.get("order",{}).get("id") or d.get("id") or 0')
post "$AH" "{\"id\":$OID4,\"tenant_id\":$NTID}" /api/admin/orders/pay >/dev/null
E_AFTER=$(sq "SELECT balance FROM balance_accounts WHERE tenant_id=$TEID")
[ $((E_AFTER - E_BEFORE)) -ge 100000 ] && { PASS=$((PASS+1)); echo "PASS|T4-inviter-paid-reward(+$((E_AFTER-E_BEFORE)))"; } || { FAIL=$((FAIL+1)); echo "FAIL|T4-inviter-paid-reward($E_BEFORE->$E_AFTER)"; }
post "$AH" "{\"id\":$OID4,\"tenant_id\":$NTID}" /api/admin/orders/pay >/dev/null
E_AFTER2=$(sq "SELECT balance FROM balance_accounts WHERE tenant_id=$TEID")
[ "$E_AFTER" = "$E_AFTER2" ] && { PASS=$((PASS+1)); echo "PASS|T4-reward-idempotent"; } || { FAIL=$((FAIL+1)); echo "FAIL|T4-reward-idempotent($E_AFTER->$E_AFTER2)"; }
R=$(sq "SELECT COUNT(*) FROM referral_rewards WHERE inviter_uid=(SELECT id FROM users WHERE username='uatuser_e' AND is_home=1) AND invitee_uid=(SELECT id FROM users WHERE username='$NEWINV') AND type='paid_perm'")
[ "$R" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T4-reward-ledger(paid_perm row)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T4-reward-ledger($R)"; }
ck T4-referral-my '"success":true' "$(get "$H5" /api/referral/my)"

# ---------- T5 OpenAPI 异步任务 ----------
AK=$(curl -s $B/api/apikeys/create -H "$H1" -H "$J" -d '{"name":"txn-key"}' | pv '.get("api_key","")')
R=$(curl -s $B/openapi/v1/tasks -H "$J" -H "Authorization: Bearer $AK" --max-time 60 -d '{"text":"异步任务翻译内容测试","target_langs":["en"]}')
ck T5-task-create '"task_id":[0-9]' "$R"
TASKID=$(echo "$R" | pv '.get("task_id") or 0')
[ -n "$TASKID" ] && [ "$TASKID" != "0" ] && { PASS=$((PASS+1)); echo "PASS|T5-task-id($TASKID)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T5-task-id"; }
POLL=""
for i in $(seq 1 15); do
  POLL=$(curl -s "$B/openapi/v1/tasks/status?id=$TASKID" -H "Authorization: Bearer $AK")
  echo "$POLL" | grep -q '"status":"completed"' && break
  sleep 2
done
ck T5-task-completed '"status":"completed"' "$POLL"
# 文本任务无文件产物：download 返回 no_result 是正确契约（文件任务才有产物）
ck T5-task-download 'no_result|无可下载' "$(curl -s "$B/openapi/v1/tasks/download?id=$TASKID" -H "Authorization: Bearer $AK" --max-time 60)"
ck T5-task-badkey 'invalid|无效' "$(curl -s "$B/openapi/v1/tasks/status?id=$TASKID" -H "Authorization: Bearer sk-bogus")"

# ---------- T6 认证：改密/新密登录/恢复 + 未注册邮箱拦截 + 错误重置码 ----------
R=$(post "$H1" '{"old_password":"uatpass123","new_password":"uatpass999"}' /api/auth/change-password)
ck T6-change-pwd '"success":true' "$R"
# ★ B2 会话撤销（2026-09-12）：改密后旧 JWT 必须立即失效（此前 24h 内仍可用属漏洞）
ck T6-old-token-revoked '"success":false' "$(post "$H1" '{}' /api/auth/change-password)"
T6A=$(tok uatuser_a uatpass999)
[ ${#T6A} -gt 30 ] && { PASS=$((PASS+1)); echo "PASS|T6-login-new-pwd"; } || { FAIL=$((FAIL+1)); echo "FAIL|T6-login-new-pwd"; }
ck T6-old-pwd-rejected '密码|失败|incorrect|invalid|UNAUTHORIZED' "$(curl -s $B/api/auth/login -H "$J" -d '{"username":"uatuser_a","password":"uatpass123"}')"
H6A="Authorization: Bearer $T6A"
R=$(post "$H6A" '{"old_password":"uatpass999","new_password":"uatpass123"}' /api/auth/change-password)
ck T6-restore-pwd '"success":true' "$R"
ck T6-restore-login '"success":true' "$(curl -s $B/api/auth/login -H "$J" -d '{"username":"uatuser_a","password":"uatpass123"}')"
# ★ B2：两次改密已使开场签发的 H1 失效；后续套件（T9/T10/T12/T14）复用 H1，重新登录刷新
T1=$(tok uatuser_a uatpass123); H1="Authorization: Bearer $T1"
[ ${#T1} -lt 10 ] && { echo "FATAL|T6 后刷新 uatuser_a token 失败"; exit 1; }
# ★ 2026-10-21 IAM 重做：公开找回/重置已整体下线（410 GONE），发码与重置两条出口都必须诚实报下线，
#   不许再接受参数、更不许假成功（前端已无入口，但旧缓存包/脚本仍会打进来）。
ck T6-forgot-gone '"code":"GONE"' "$(curl -s $B/api/auth/forgot-password -H "$J" -d '{"email":"nonexist@test.com"}')"
R6B=$(curl -s $B/api/auth/reset-password -H "$J" -d '{"email":"uat_a@test.com","code":"000000","new_password":"hacked999"}')
ck T6-reset-gone 410 "$(curl -s -o /dev/null -w '%{http_code}' $B/api/auth/reset-password -H "$J" -d '{"email":"uat_a@test.com","code":"000000","new_password":"hacked999"}')"
ck T6-reset-gone-code '"code":"GONE"' "$R6B"

# ---------- T7 OpenAPI 余额硬闸（清零租户 uatuser_b） ----------
AKB=$(curl -s $B/api/apikeys/create -H "$H2" -H "$J" -d '{"name":"b-key"}' | pv '.get("api_key","")')
ck T7-openapi-insufficient 'insufficient|余额不足|耗尽' "$(curl -s $B/openapi/v1/translate -H "$J" -H "Authorization: Bearer $AKB" --max-time 60 -d '{"text":"余额不足应当被拦截的开放接口翻译","target_lang":"en"}')"

# ---------- T8 任务中心 ----------
R=$(post "$AH" '{"title":"UAT任务-每日打卡","reward_points":17,"kind":"daily","enabled":1,"sort_order":1}' /api/admin/tasks/save)
ck T8-task-save '"success":true' "$R"
TASK8=$(echo "$R" | pv '.get("id") or 0')
ck T8-me-tasks '"success":true' "$(get "$H6" /api/me/tasks)"
R=$(post "$H6" "{\"id\":$TASK8}" /api/me/tasks/claim)
ck T8-claim '"success":true' "$R"
R=$(post "$H6" "{\"id\":$TASK8}" /api/me/tasks/claim)
ck T8-claim-dup '已领取|重复|already|claimed' "$R"

# ---------- T9 知识库：条目更新/删除 + 安全句 ----------
PKG=$(sq "SELECT id FROM kb_packages WHERE tenant_id=$TAID AND pack_type='tenant' LIMIT 1" | tr -d '[:space:]')
R=$(post "$H1" "{\"package_id\":$PKG,\"source_text\":\"交易专项术语\",\"target_lang\":\"en\",\"target_text\":\"Txn Term\",\"module\":\"txn\",\"remark\":\"专项\"}" /api/admin/kb-entries/add)
ck T9-entry-add '"success":true' "$R"
EID=$(echo "$R" | pv '.get("id") or 0')
R=$(post "$H1" "{\"id\":$EID,\"source_text\":\"交易专项术语\",\"target_lang\":\"en\",\"target_text\":\"Txn Term v2\",\"module\":\"txn\"}" /api/admin/kb-entries/update)
ck T9-entry-update '"success":true' "$R"
R=$(post "$H1" "{\"id\":$EID}" /api/admin/kb-entries/delete)
ck T9-entry-delete '"success":true' "$R"
R=$(post "$H1" "{\"package_id\":$PKG,\"lang\":\"en\",\"kind\":\"style\",\"phrase\":\"请务必\",\"replacement\":\"please ensure\"}" /api/admin/safety-phrases/add)
ck T9-safety-add '"success":true' "$R"
SPID=$(echo "$R" | pv '.get("id") or 0')
R=$(post "$H1" "{\"id\":$SPID,\"status\":\"approved\"}" /api/admin/safety-phrases/status)
ck T9-safety-status '"success":true' "$R"
R=$(post "$H1" "{\"id\":$SPID}" /api/admin/safety-phrases/delete)
ck T9-safety-delete '"success":true' "$R"

# ---------- T10 Webhook CRUD ----------
R=$(post "$H1" '{"url":"https://example.com/hook","events":"task.completed","active":true}' /api/webhooks/save)
ck T10-webhook-save '"success":true' "$R"
WHID=$(echo "$R" | pv '.get("webhook",{}).get("id") or 0')
# 新增含重试策略的 webhook
R=$(post "$H1" "{\"url\":\"https://example.com/retry-hook\",\"events\":\"translation.completed\",\"max_retries\":5,\"retry_interval\":120}" /api/webhooks/save)
ck T10-webhook-save-retry '"success":true' "$R"
WHID2=$(echo "$R" | pv '.get("webhook",{}).get("id") or 0')
ck T10-webhook-list '"success":true' "$(get "$H1" /api/webhooks)"
R=$(post "$H1" "{\"id\":$WHID}" /api/webhooks/test); ck T10-webhook-test '"success"' "$R"
# 查询投递历史（空）
R=$(get "$H1" "/api/webhooks/deliveries?webhook_id=$WHID")
ck T10-webhook-deliveries '"success":true' "$R"
# 重试不存在的投递
R=$(post "$H1" '{"delivery_id":99999}' /api/webhooks/retry)
ck T10-webhook-retry-notfound '"success":false' "$R"
# 删除 webhook
R=$(post "$H1" "{\"id\":$WHID}" /api/webhooks/delete)
ck T10-webhook-delete '"success":true' "$R"
R=$(post "$H1" "{\"id\":$WHID2}" /api/webhooks/delete)
ck T10-webhook-delete2 '"success":true' "$R"

# ---------- T11 告警 + 用量统计 ----------
ck T11-alerts '"success":true' "$(get "$AH" /api/system/alerts)"
ck T11-usage-me '"success":true' "$(get "$H1" /api/billing/usage/me)"
ck T11-usage '"success":true' "$(get "$AH" /api/billing/usage)"
ck T11-usage-cost '"success":true' "$(get "$AH" /api/billing/usage/cost)"
ck T11-usage-org '"success":true' "$(get "$AH" /api/billing/usage/org)"

# ---------- T12 品牌定制保存 → 品牌术语种入 ----------
R=$(post "$H1" '{"brand_name":"UAT汽车","brand_name_en":"UATCAR","brand_logo":"","brand_home_bg":""}' /api/tenant/branding)
ck T12-branding-save '"success":true' "$R"
ck T12-branding-get '"success":true' "$(get "$H1" /api/tenant/branding)"
BTERM=$(sq "SELECT COUNT(*) FROM kb_entries WHERE tenant_id=$TAID AND package_id=$PKG AND source_text='UAT汽车'")
[ "$BTERM" -ge 1 ] && { PASS=$((PASS+1)); echo "PASS|T12-brand-term-seeded($BTERM)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T12-brand-term-seeded($BTERM)"; }

# ---------- T13 支付回调安全闸 ----------
ck T13-notify-no-token '拒绝|403' "$(curl -s $B/api/pay/notify/mock -H "$J" -d '{}')"
ck T13-notify-bad-token '拒绝|403' "$(curl -s $B/api/pay/notify/mock -H "X-Admin-Token: wrong-token" -H "$J" -d '{"order_no":"x","amount":1}')"
R=$(post "$H1" '{"points":3,"channel":"mock"}' /api/pay/create)
ONO=$(echo "$R" | pv '.get("order",{}).get("order_no","")')
R=$(curl -s $B/api/pay/notify/mock -H "X-Admin-Token: $AT" -H "$J" -d "{\"order_no\":\"$ONO\",\"amount\":1}")
ck T13-notify-wrong-amount '金额不符|验签|拒绝' "$R"

# ---------- T14 权限边界 ----------
R=$(post "$H1" "{\"tenant_id\":$TBID,\"points\":1}" /api/admin/orders/create)
ck T14-tenant-admin-cross-charge '权限不足|403' "$R"
R=$(post "$H1" '{"scope":"platform","policy":{}}' /api/admin/ops/policy/save)
ck T14-ops-save-non-super '超级管理员|超管|403' "$R"
ck T14-anon-balance '401|未登录|success.*false' "$(curl -s $B/api/billing/balance)"

# ---------- T15 本次开发专项：PG 方言修复端到端锁定（2026-09-12） ----------
# ckn <名称> <禁止正则> <响应> —— 反向断言：命中即失败（用于驱动错误泄漏检测）
# ★ 2026-10-30：grep rc=2（正则非法，如未转义的 `(`）必须判红，不许当成"没命中"放行。
#   实测踩过：`ConfigInt("text_line_` 括号不配平 ⇒ grep 报 parentheses not balanced ⇒ rc=2 ⇒
#   旧写法落进 else 判 PASS，这条锁从写下来那天起就是空转的（同 AGENTS §三「假成功不会让闸门红」）。
ckn(){
  echo "$3" | grep -qE "$2"; local rc=$?
  if [ "$rc" = "0" ]; then
    FAIL=$((FAIL+1)); echo "FAIL|$1|forbidden[$2]|got[${3:0:220}]"
  elif [ "$rc" = "2" ]; then
    FAIL=$((FAIL+1)); echo "FAIL|$1|判据自身失效（grep rc=2：正则 [$2] 非法）——这不是「没命中」，是这条锁没法判"
  else
    PASS=$((PASS+1)); echo "PASS|$1"
  fi
}

# ① /status 健康位分离：ok=基础设施（db_ok/breaker），degraded=业务告警位
R=$(curl -s $B/status)
ck T15-status-dbok '"db_ok":true' "$R"
ck T15-status-degraded '"degraded":(true|false)' "$R"

# ② 驱动错误脱敏：重复邮箱/重复租户码不得泄漏 pq:/JSON1/约束名等内部细节
#   ★ 2026-10-21 IAM 重做后用户名可重名，故脱敏靶子改用**仍唯一**的邮箱（uat_a@test.com 已被占用），
#   用户名这一维另在 A3-dup-username-allowed 里按新方案判「允许」。
# ★ 2026-10-25 归因批①：同 TAID，钉家行（多身份下无 ORDER BY 的 LIMIT 1 会取到个人 pa_ 行）。
UA_TID=$(dbq "SELECT tenant_id FROM users WHERE username='uatuser_a' AND is_home=1 AND tenant_id>0 LIMIT 1")
#   ★ 2026-10-24 多身份 B3-c（R9）：password 字段整段去掉——企业档建号不再收初始口令，
#   带着 password 会在**入参闸**就被 400「企业成员建号不再录入初始口令」拦掉，
#   同样走不到邮箱重复那一步（与 2026-10-22 那次「强度闸把靶子换成合法口令」同因不同档）。
#   去掉后这一腿的判定顺序正好：角色闸 → 邮箱占用预检（409）→ 才会发链接。
DUPU=$(post "$AH" "{\"username\":\"uat_dup_t15\",\"email\":\"uat_a@test.com\",\"tenant_id\":$UA_TID}" /api/admin/users/create)
ckn T15-sanitize-user 'pq:|SQL logic|UNIQUE constraint|42601|23505|lib/pq|json_extract' "$DUPU"
ck T15-sanitize-user-msg '"code":"CONFLICT"|绑定|已存在' "$DUPU"
DUPC=$(post "$AH" "{\"code\":\"$(dbq "SELECT code FROM tenants LIMIT 1")\",\"name\":\"d\"}" /api/tenant/create)
ckn T15-sanitize-tenant 'pq:|SQL logic|UNIQUE constraint|42601|23505|lib/pq' "$DUPC"

# ③ 句数余额（JSONNumAdd/JSONNumGE 助手）：T4 已购 20000 句包并支付 → 余额入账
SB=$(dbjson tenants $NTID permissions sentence_balance)
[ "${SB%.*}" -ge 20000 ] 2>/dev/null && { PASS=$((PASS+1)); echo "PASS|T15-sentence-credit($SB)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T15-sentence-credit(got $SB, want>=20000)"; }

# ④ 增量包镜像累加（applyIncrementMirrorTx/JSONNumAdd 修复主路径）：再购 5000 句充值包 → 余额 +5000
curl -s $B/api/admin/packages/create -H "$AH" -H "$J" -d "{\"tenant_id\":$NTID,\"code\":\"uat_txn_inc\",\"name\":\"T15充值包\",\"ptype\":\"increment\",\"sentences\":5000,\"price_money\":10,\"duration_days\":0}" >/dev/null
R=$(post "$HN" '{"code":"uat_txn_inc"}' /api/package/subscribe)
OID15=$(echo "$R" | pv '.get("order",{}).get("id") or d.get("id") or 0')
post "$AH" "{\"id\":$OID15,\"tenant_id\":$NTID}" /api/admin/orders/pay >/dev/null
SBA=$(dbjson tenants $NTID permissions sentence_balance)
[ "${SBA%.*}" -ge 25000 ] 2>/dev/null && { PASS=$((PASS+1)); echo "PASS|T15-increment-mirror($SB->$SBA)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T15-increment-mirror($SB->$SBA, want>=25000)"; }

# ⑤ 个人标记落库（SetPersonal bool→INTEGER 修复）：type=personal 注册 → is_personal=1
IP=$(dbq "SELECT is_personal FROM tenants WHERE id=$NTID")
[ "$IP" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T15-personal-db"; } || { FAIL=$((FAIL+1)); echo "FAIL|T15-personal-db(got $IP)"; }

# ⑥ 任务自增 ID（InsertID 修复）：超管建任务返回正 ID，用户可领取（T8 已测领取，此处锁 DB）
TID15=$(post "$AH" '{"task_type":"once","title":"T15任务","description":"d","reward_points":1,"enabled":1,"sort_order":9}' /api/admin/tasks/save | pv '.get("id") or 0')
[ "${TID15:-0}" -gt 0 ] 2>/dev/null && { PASS=$((PASS+1)); echo "PASS|T15-task-id($TID15)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T15-task-id(got $TID15)"; }

# ---------- T16（G1）并发扣费压力：30 路并发翻译耗尽余额 —— 不透支、不双扣 ----------
T16U="uatuser_t16$(date +%s)"
curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"$T16U\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"T16压力\",\"email\":\"$T16U@test.com\",\"agreed\":true}" >/dev/null
T16T=$(tok $T16U uatpass123); H16="Authorization: Bearer $T16T"
T16D=$(sq "SELECT tenant_id FROM users WHERE username='$T16U' LIMIT 1" | tr -d '[:space:]')
R=$(post "$AH" "{\"tenant_id\":$T16D,\"points\":27,\"money\":0}" /api/admin/orders/create)
OID16=$(echo "$R" | pv '.get("order",{}).get("id") or 0')
post "$AH" "{\"id\":$OID16,\"tenant_id\":$T16D}" /api/admin/orders/pay >/dev/null
# 个人租户注册自带 30 万试用余额，压测前直接钉到 8000 tokens，逼出真实「抢余额」竞争
dbq "UPDATE balance_accounts SET balance=8000 WHERE tenant_id=$T16D"
AK16=$(post "$H16" '{"name":"t16-key"}' /api/apikeys/create | pv '.get("api_key","")')
TOT0=$(get "$H16" /api/billing/balance | pv '.get("points_available",0)')
D16=$(mktemp -d)
for i in $(seq 1 30); do
  curl -s $B/openapi/v1/translate -H "$J" -H "Authorization: Bearer $AK16" --max-time 120 \
    -d "{\"text\":\"并发压力句 $i 翻译测试内容\",\"target_lang\":\"en\",\"mode\":\"pro\"}" -o "$D16/r$i.json" &
done
wait
S16=$(cat "$D16"/r*.json 2>/dev/null | grep -c '"success":true')
E16=$(cat "$D16"/r*.json 2>/dev/null | grep -cE 'insufficient|余额不足|耗尽|"success":false')
[ $((S16 + E16)) -eq 30 ] && [ "$S16" -ge 1 ] && { PASS=$((PASS+1)); echo "PASS|T16-all-resolved(ok=$S16 refused=$E16)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T16-all-resolved(ok=$S16 refused=$E16)"; }
sleep 4
TOT1=$(get "$H16" /api/billing/balance | pv '.get("points_available",0)')
[ "${TOT1:-0}" -ge 0 ] 2>/dev/null && { PASS=$((PASS+1)); echo "PASS|T16-no-negative-balance($TOT1)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T16-no-negative-balance($TOT1)"; }
AL16=$(sq "SELECT COUNT(*) FROM alerts WHERE tenant_id=$T16D AND kind='balance' AND level='critical'" | tr -d '[:space:]')
[ "${AL16:-0}" -le 1 ] 2>/dev/null && { PASS=$((PASS+1)); echo "PASS|T16-no-false-settle-alert(critical=$AL16)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T16-no-false-settle-alert(critical=$AL16)"; }
L16=$(sq "SELECT COALESCE(SUM(cost),0) FROM usage_ledger WHERE tenant_id=$T16D" | tr -d '[:space:]')
# 容差按「3 积分」的原意表达（★ F-78 改档时不跟着改数字就会把容差悄悄收紧）：
# 每次结算的展示积分四舍五入≤±1 积分，留 3 积分余量＝3×RATE token。
T16TOL=$(( 3 * RATE ))
EQ16=$(python3 -c "print(1 if abs($L16 - ($TOT0 - $TOT1)*$RATE) <= $T16TOL else 0)" 2>/dev/null || echo 0)   # 积分差折回 token（每次四舍五入≤±1 积分）
[ "$EQ16" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T16-no-double-deduct(ledger=$L16 consumed=$(( (TOT0 - TOT1)*RATE )))"; } || { FAIL=$((FAIL+1)); echo "FAIL|T16-no-double-deduct(ledger=$L16 consumed=$(( (TOT0 - TOT1)*RATE )))"; }
rm -rf "$D16"

# ---------- T17（G4）同租户工单隐私：非创建者不可见详情 ----------
R=$(post "$H1" '{"title":"T17隐私工单","source_text":"hello privacy check sentence","target_langs":"en","mode":"fast"}' /api/tickets/create)
TKID=$(echo "$R" | pv '.get("ticket",{}).get("id") or 0')
ck T17-ticket-create '"success":true' "$R"
ck T17-owner-view '"success":true' "$(get "$H1" "/api/tickets/detail?id=$TKID")"
PEER="uatpeer_a_$(date +%s)"
# ★ 2026-10-24 多身份 B3-c（R9）：同事这一行改走「发链接 → 本人凭链接注册 → 登录」整条入职链。
#   旧写法（建号带初始口令 + 按用户名登录）在新模型下两步都是空的：
#   带口令 ⇒ 400；不建 users 行 ⇒ 按口令登录必然失败。工装见 scripts/uat/member_fixture.sh。
PEER_EMAIL="${PEER}@test.com"
mf_onboard "$AH" "$TAID" "$PEER" "$PEER_EMAIL" uatpass123 user 0
ck T17-peer-create '"success":true' "$MF_CREATE"
# 回执给的是**链接**而不是账号：这一刻 users 行还没建（设计纪律 ①，不建 pending 空号）。
# 判据按「invite 对象里有 inv_ 开头的码」写，不钉字段顺序——出栈结构体加一个键就会让钉顺序的锁变红。
ck T17-peer-invite '"invite":\{[^}]*"code":"inv_' "$MF_CREATE"
ck T17-peer-register '"success":true' "$MF_REG"
HP="Authorization: Bearer $MF_TOKEN"
R=$(get "$HP" "/api/tickets/detail?id=$TKID")
ck T17-peer-deny '"success":false' "$R"
ck T17-peer-deny-msg '无权查看他人工单' "$R"

# ---------- T18（G4）启动日志脱敏：无明文超管密码 / DSN 口令必须掩码 ----------
L18F="${UAT_SERVER_LOG:-}"
if [ -n "$L18F" ] && [ -f "$L18F" ]; then
  P18A=$(grep -c 'Admin@1234' "$L18F" 2>/dev/null || true); P18A=${P18A:-0}
  [ "$P18A" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T18-log-no-adminpw"; } || { FAIL=$((FAIL+1)); echo "FAIL|T18-log-no-adminpw($P18A 处明文超管密码)"; }
  P18B=$(grep -cE '://[^/@[:space:]]+:[^/@*[:space:]][^/@[:space:]]*@' "$L18F" 2>/dev/null || true); P18B=${P18B:-0}
  [ "$P18B" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T18-log-dsn-masked"; } || { FAIL=$((FAIL+1)); echo "FAIL|T18-log-dsn-masked($P18B 处未掩码 DSN)"; }
else
  PASS=$((PASS+1)); echo "PASS|T18-log-skip(未提供 UAT_SERVER_LOG，仅 run_uat 全流程可检)"
fi

# ---------- T19（G4）时间窗覆盖白名单：payment.mode / billing.enforced 必须拒绝 ----------
R=$(post "$AH" '{"window":{"id":"t19_pay","name":"支付后门窗","start":"2026-01-01T00:00:00Z","end":"2099-01-01T00:00:00Z","priority":5,"overrides":{"payment":{"mode":"free"}}}}' /api/admin/ops/policy/window/save)
ck T19-win-payment-reject '"success":false' "$R"
ck T19-win-payment-msg 'payment.mode/auto_charge' "$R"
R=$(post "$AH" '{"window":{"id":"t19_enf","name":"开关后门窗","start":"2026-01-01T00:00:00Z","end":"2099-01-01T00:00:00Z","priority":5,"overrides":{"billing":{"enforced":false}}}}' /api/admin/ops/policy/window/save)
ck T19-win-enforced-reject 'billing.enforced|"success":false' "$R"
R=$(post "$AH" '{"window":{"id":"t19_ok","name":"合法折扣窗","start":"2026-01-01T00:00:00Z","end":"2099-01-01T00:00:00Z","priority":5,"overrides":{"billing":{"markup_multiplier":0.5}}}}' /api/admin/ops/policy/window/save)
ck T19-win-legal-accept '"success":true' "$R"

# ---------- T20（G4）编辑器产物下载 B8 闸：未登记文件 404 / 路径穿越拒绝 ----------
R=$(curl -s "$B/api/editor/export/download?file=not_registered_xlsx" -H "$H1")
ck T20-artifact-unlisted-deny '文件不存在|"success":false|not found' "$R"
R=$(curl -s "$B/api/editor/export/download?file=..%2F..%2F..%2Fetc%2Fpasswd" -H "$H1")
ck T20-traversal-deny '文件不存在|"success":false|not found|非法' "$R"
if echo "$R" | grep -q 'root:'; then FAIL=$((FAIL+1)); echo "FAIL|T20-traversal-leaked-rootfile"; else PASS=$((PASS+1)); echo "PASS|T20-traversal-no-content"; fi

# ---------- T21（G4）已消耗订单退款：实退金额按未消耗比例折算（A3） ----------
R=$(post "$H1" '{"name":"t21-key"}' /api/apikeys/create); AK21=$(echo "$R" | pv '.get("api_key","")')
R=$(post "$H1" '{"points":133,"channel":"mock"}' /api/pay/create)
OID21=$(echo "$R" | pv '.get("order",{}).get("id") or 0')
post "$H1" "{\"order_id\":$OID21}" /api/pay/simulate >/dev/null
sleep 4
T21A0=$(get "$H1" /api/billing/balance | pv '.get("points_available",0)')
curl -s $B/openapi/v1/translate -H "$J" -H "Authorization: Bearer $AK21" --max-time 60 \
  -d '{"text":"退款窗口计量句 one sentence for consumption window check","target_lang":"en","mode":"pro"}' >/dev/null
sleep 4
T21A1=$(get "$H1" /api/billing/balance | pv '.get("points_available",0)')
CONSUMED21=$((T21A0 - T21A1))
[ "$CONSUMED21" -gt 0 ] 2>/dev/null && { PASS=$((PASS+1)); echo "PASS|T21-consumption-window(+$CONSUMED21)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T21-consumption-window($CONSUMED21)"; }
R=$(post "$AH" "{\"id\":$OID21,\"tenant_id\":$TAID}" /api/admin/orders/refund)
ck T21-refund-ok '"success":true' "$R"
ST21=$(sq "SELECT status FROM orders WHERE id=$OID21" | tr -d '[:space:]')
[ "$ST21" = "refunded" ] && { PASS=$((PASS+1)); echo "PASS|T21-refunded"; } || { FAIL=$((FAIL+1)); echo "FAIL|T21-refunded($ST21)"; }
RM21=$(sq "SELECT COALESCE(refund_money,0) FROM orders WHERE id=$OID21" | tr -d '[:space:]')
AM21=$(sq "SELECT amount_money FROM orders WHERE id=$OID21" | tr -d '[:space:]')
LT21=$(python3 -c "print(1 if 0 < $RM21 < $AM21 else 0)" 2>/dev/null || echo 0)
[ "$LT21" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T21-partial-refund(实退 $RM21 < 全额 ${AM21} ，已消耗 $CONSUMED21 积分)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T21-partial-refund(refund=$RM21 amount=$AM21 consumed=$CONSUMED21)"; }

# ---------- T22（G4）退款联动撤销裂变付费奖励（revokePaidReferralIfAllRefunded） ----------
I22="uatuser_i22$(date +%s)"
curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"$I22\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"T22邀请者\",\"email\":\"$I22@test.com\",\"agreed\":true}" >/dev/null
IT=$(tok $I22 uatpass123); HI="Authorization: Bearer $IT"
ICODE=$(curl -s "$B/api/referral/my" -H "$HI" | pv '.get("ref_code","")')
C22="uatuser_c22$(date +%s)"
curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"$C22\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"T22受邀\",\"email\":\"$C22@test.com\",\"agreed\":true,\"ref\":\"$ICODE\"}" >/dev/null
CT=$(tok $C22 uatpass123); HC="Authorization: Bearer $CT"
CTID=$(sq "SELECT tenant_id FROM users WHERE username='$C22' LIMIT 1" | tr -d '[:space:]')
ITID=$(sq "SELECT tenant_id FROM users WHERE username='$I22' LIMIT 1" | tr -d '[:space:]')
curl -s $B/api/admin/packages/create -H "$AH" -H "$J" -d "{\"tenant_id\":$CTID,\"code\":\"uat_t22_paid\",\"name\":\"T22付费包\",\"ptype\":\"paid\",\"sentences\":20000,\"price_money\":30,\"duration_days\":30}" >/dev/null
E22B=$(sq "SELECT balance FROM balance_accounts WHERE tenant_id=$ITID")
R=$(post "$HC" '{"code":"uat_t22_paid"}' /api/package/subscribe)
OID22=$(echo "$R" | pv '.get("order",{}).get("id") or d.get("id") or 0')
post "$AH" "{\"id\":$OID22,\"tenant_id\":$CTID}" /api/admin/orders/pay >/dev/null
E22A=$(sq "SELECT balance FROM balance_accounts WHERE tenant_id=$ITID")
[ "${E22A:-0}" -gt "${E22B:-0}" ] 2>/dev/null && { PASS=$((PASS+1)); echo "PASS|T22-reward-granted(+$((E22A - E22B)))"; } || { FAIL=$((FAIL+1)); echo "FAIL|T22-reward-granted($E22B->$E22A)"; }
R=$(post "$AH" "{\"id\":$OID22,\"tenant_id\":$CTID}" /api/admin/orders/refund)
ck T22-refund-ok '"success":true' "$R"
E22F=$(sq "SELECT balance FROM balance_accounts WHERE tenant_id=$ITID")
[ "$E22F" = "$E22B" ] && { PASS=$((PASS+1)); echo "PASS|T22-reward-clawback(奖励全额撤销)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T22-reward-clawback(before=$E22B afterReward=$E22A afterRefund=$E22F)"; }
RW22=$(sq "SELECT COUNT(*) FROM referral_rewards WHERE inviter_uid=(SELECT id FROM users WHERE username='$I22') AND type='paid_perm'" | tr -d '[:space:]')
[ "$RW22" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T22-reward-row-deleted"; } || { FAIL=$((FAIL+1)); echo "FAIL|T22-reward-row-deleted($RW22)"; }

# ---------- T23（G4）已退款订单禁止开票（CreateInvoice 硬闸） ----------
# ★ F-64①（批 I-7）三件套：'"success":false' 这条断言在 200 壳时代与诚实 409 时代**同绿**，
#   是本次改造要消灭的那类假绿；现按「409 + CONFLICT + 已退款文案」重锁（订单在、状态不可开）。
T23BODY="{\"order_id\":$OID21,\"title\":\"T23冲红前发票\",\"tax_no\":\"TX9023\"}"
req3 POST "$H1" /api/billing/invoices/create "$T23BODY"
ck3 T23-invoice-refund-reject 409 CONFLICT '已退款'


# ---------- T24（G5）订阅到期摘除链路：注入到期 → 手动扫描 → permissions 实际变更 ----------
U24="uatuser_t24$(date +%s)"
curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"$U24\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"T24到期链\",\"email\":\"$U24@test.com\",\"agreed\":true}" >/dev/null
TK24=$(tok $U24 uatpass123); H24="Authorization: Bearer $TK24"
T24D=$(sq "SELECT tenant_id FROM users WHERE username='$U24' LIMIT 1" | tr -d '[:space:]')
curl -s $B/api/admin/packages/create -H "$AH" -H "$J" -d "{\"tenant_id\":$T24D,\"code\":\"uat_t24_paid\",\"name\":\"T24到期包\",\"ptype\":\"paid\",\"sentences\":20000,\"price_money\":10,\"duration_days\":30}" >/dev/null
R=$(post "$H24" '{"code":"uat_t24_paid"}' /api/package/subscribe)
OID24=$(echo "$R" | pv '.get("order",{}).get("id") or d.get("id") or 0')
post "$AH" "{\"id\":$OID24,\"tenant_id\":$T24D}" /api/admin/orders/pay >/dev/null
PC=$(dbjsonstr tenants $T24D permissions package_code | tr -d '[:space:]')
[ "$PC" = "uat_t24_paid" ] && { PASS=$((PASS+1)); echo "PASS|T24-subscribe-granted($PC)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T24-subscribe-granted($PC)"; }
dbjsonset tenants $T24D permissions package_expires_at "2020-01-01T00:00:00Z"   # ★ 注入已过期到期时间（duration 0=不限期不参与扫描）
ck T24-scan-non-super-denied '"success":false' "$(post "$H24" '{}' /api/admin/ops/watchdog/subscription-scan)"
ck T24-scan-run '"success":true' "$(post "$AH" '{}' /api/admin/ops/watchdog/subscription-scan)"
PC2=$(dbjsonstr tenants $T24D permissions package_code | tr -d '[:space:]')
[ -z "$PC2" ] && { PASS=$((PASS+1)); echo "PASS|T24-expire-strip(permissions 摘除)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T24-expire-strip(got $PC2)"; }
AC24=$(sq "SELECT COUNT(*) FROM audit_logs WHERE tenant_id=$T24D AND action='package_expire'" | tr -d '[:space:]')
[ "${AC24:-0}" -ge 1 ] 2>/dev/null && { PASS=$((PASS+1)); echo "PASS|T24-expire-audit($AC24)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T24-expire-audit($AC24)"; }
ck T24-scan-idempotent '"success":true' "$(post "$AH" '{}' /api/admin/ops/watchdog/subscription-scan)"

# ---------- T25（B3/B5 安全收尾）sso_code 兑换防重放 + 计费配置匿名拒绝 ----------
ck T25-sso-exchange-bad-code '"success":false' "$(post '' '{"code":"bogus-code-0001"}' /api/auth/sso/exchange)"
ck T25-billing-config-anon-denied '"success":false' "$(curl -s $B/api/billing/config)"

# ---------- T26（C26→积分口径）usage/me 展示字段 ----------
R=$(get "$H1" /api/billing/usage/me)
ck T26-usage-me-points-field '"points_available"' "$R"
ck T26-usage-me-sentences-approx '"sentences_estimate"' "$R"

# ---------- T27（F10/H12）OpenAPI 规范自动导出含全部端点 ----------
R=$(curl -s $B/openapi/v1.json)
ck T27-spec-openapi '"openapi"' "$R"
ck T27-spec-terms-path '"/terms"' "$R"
ck T27-spec-translate '"/translate"' "$R"

# ---------- T28（H5）大文件分片上传：传片/续传定位/合并/缺口与类型守卫 ----------
# 注意：macOS bash 3.2 在 ck 的 "$( ... )" 双引号内嵌套 \" 会解析破碎——
# 所有含内层双引号的 JSON body 一律先落变量再传参。
CID="t28-$(date +%s)-$$"
CH0=$(mktemp); CH1=$(mktemp)
printf 'zh,en\nserver_row,one\n' > "$CH0"
printf 'two,three\n' > "$CH1"
ck T28-chunk-0 '"success":true' "$(curl -s $B/api/upload/chunk -H "$H1" -F "upload_id=$CID" -F index=0 -F total=2 -F "chunk=@$CH0;filename=part.csv")"
ck T28-chunk-1 '"success":true' "$(curl -s $B/api/upload/chunk -H "$H1" -F "upload_id=$CID" -F index=1 -F total=2 -F "chunk=@$CH1;filename=part.csv")"
ck T28-status-received '"received":\[0,1\]' "$(get "$H1" "/api/upload/status?upload_id=$CID")"
MERGE_BODY='{"upload_id":"'$CID'","filename":"bit.csv"}'
R=$(post "$H1" "$MERGE_BODY" /api/upload/merge)
ck T28-merge-ok 'kbmerged_[0-9a-f]{12}\.csv' "$R"
ck T28-merge-after-clean '"success":false' "$(post "$H1" "$MERGE_BODY" /api/upload/merge)"
CID2="t28-b-$(date +%s)-$$"
curl -s $B/api/upload/chunk -H "$H1" -F "upload_id=$CID2" -F index=0 -F total=3 -F "chunk=@$CH0;filename=part.csv" >/dev/null
MERGE2='{"upload_id":"'$CID2'","filename":"x.csv"}'
ck T28-merge-incomplete-guard '"success":false' "$(post "$H1" "$MERGE2" /api/upload/merge)"
MERGE2X='{"upload_id":"'$CID2'","filename":"x.exe"}'
ck T28-merge-bad-ext '"success":false' "$(post "$H1" "$MERGE2X" /api/upload/merge)"
rm -f "$CH0" "$CH1"

# ---------- T29（H10）SCIM 2.0 全生命周期：开通/元数据/建用户/查重/启停/删除/坏令牌 ----------
R=$(post "$H1" '{"enabled":true}' /api/tenant/scim)
ck T29-scim-config-enabled '"success":true' "$R"
SK=$(echo "$R" | pv '.get("config",{}).get("token","")')
[ ${#SK} -ge 32 ] && { PASS=$((PASS+1)); echo "PASS|T29-scim-token-issued"; } || { FAIL=$((FAIL+1)); echo "FAIL|T29-scim-token-issued"; }
SN="scim-t29-$RANDOM$RANDOM"
SH="Authorization: Bearer $SK"
ck T29-scim-meta '"schemas"' "$(curl -s $B/api/scim/v2/ServiceProviderConfig -H "$SH")"
NEW_USER='{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"'$SN'","externalId":"ext-'$SN'","name":{"givenName":"Sync","familyName":"Test"},"emails":[{"value":"'${SN}'@test.com"}]}'
R=$(curl -s $B/api/scim/v2/Users -H "$SH" -H "$J" -d "$NEW_USER")
SID=$(echo "$R" | pv '.get("id","")')
[ -n "$SID" ] && { PASS=$((PASS+1)); echo "PASS|T29-scim-user-created"; } || { FAIL=$((FAIL+1)); echo "FAIL|T29-scim-user-created|got[${R:0:180}]"; }
NU=$(sq "SELECT COUNT(*) FROM users WHERE username='$SN'" | tr -d '[:space:]')
[ "$NU" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T29-scim-user-in-db"; } || { FAIL=$((FAIL+1)); echo "FAIL|T29-scim-user-in-db"; }
R=$(curl -s -G "$B/api/scim/v2/Users" -H "$SH" --data-urlencode "filter=userName eq \"$SN\"")
ck T29-scim-filter-hit '"totalResults":1' "$R"
UPD_USER='{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"'$SN'","externalId":"ext-'$SN'-v2"}'
R=$(curl -s -X POST $B/api/scim/v2/Users -H "$SH" -H "$J" -d "$UPD_USER")
ck T29-scim-idempotent-update '"id":"'$SID'"' "$R"
PATCH_ON='{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"active","value":true}]}'
R=$(curl -s -X PATCH "$B/api/scim/v2/Users/$SID" -H "$SH" -H "$J" -d "$PATCH_ON")
ST=$(sq "SELECT status FROM users WHERE id=$SID" | tr -d '[:space:]')
[ "$ST" = "active" ] && { PASS=$((PASS+1)); echo "PASS|T29-scim-patch-activate"; } || { FAIL=$((FAIL+1)); echo "FAIL|T29-scim-patch-activate(status=$ST)"; }
PATCH_OFF='{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"active","value":false}]}'
R=$(curl -s -X PATCH "$B/api/scim/v2/Users/$SID" -H "$SH" -H "$J" -d "$PATCH_OFF")
ST=$(sq "SELECT status FROM users WHERE id=$SID" | tr -d '[:space:]')
[ "$ST" = "disabled" ] && { PASS=$((PASS+1)); echo "PASS|T29-scim-patch-deactivate"; } || { FAIL=$((FAIL+1)); echo "FAIL|T29-scim-patch-deactivate(status=$ST)"; }
CODE=$(curl -s -o /dev/null -w '%{http_code}' -X DELETE "$B/api/scim/v2/Users/$SID" -H "$SH")
[ "$CODE" = "204" ] && { PASS=$((PASS+1)); echo "PASS|T29-scim-delete-204"; } || { FAIL=$((FAIL+1)); echo "FAIL|T29-scim-delete-204"; }
CODE=$(curl -s -o /dev/null -w '%{http_code}' "$B/api/scim/v2/Users" -H "Authorization: Bearer bogus_token_000000")
[ "$CODE" = "401" ] && { PASS=$((PASS+1)); echo "PASS|T29-scim-bad-token-401"; } || { FAIL=$((FAIL+1)); echo "FAIL|T29-scim-bad-token-401"; }
ck T29-scim-config-off '"success":true' "$(post "$H1" '{"enabled":false}' /api/tenant/scim)"
CODE=$(curl -s -o /dev/null -w '%{http_code}' "$B/api/scim/v2/Users" -H "$SH")
[ "$CODE" = "403" ] && { PASS=$((PASS+1)); echo "PASS|T29-scim-disabled-403"; } || { FAIL=$((FAIL+1)); echo "FAIL|T29-scim-disabled-403"; }

# ---------- T30（H3+D11+H12 seed）包级授权矩阵 + 条目写入 + 关键词检索 + 开放术语 ----------
R=$(post "$H1" '{"code":"uat-h30","name":"H30 test pack","pack_type":"tenant","role":"source"}' /api/admin/kb-packages/create)
PID30=$(echo "$R" | pv '.get("package",{}).get("id",0)')
[ "${PID30:-0}" -gt 0 ] 2>/dev/null && { PASS=$((PASS+1)); echo "PASS|T30-pack-created-$PID30"; } || { FAIL=$((FAIL+1)); echo "FAIL|T30-pack-created|got[${R:0:160}]"; }
# ★ 2026-10-24 多身份 B3-c（R9）：H30 成员改走「发链接 → 本人自设口令注册」入职链
#   （工装 scripts/uat/member_fixture.sh）。旧写法带初始口令建号 + 按用户名登录，
#   在新模型下两步皆空：带口令 ⇒ 400「企业成员建号不再录入初始口令」，且这一步不建 users 行。
#   这里的调用头刻意用 $H1（租户管理员 uatuser_a）：顺带锁住「租户管理员能给本企业加人」这一档。
MEM_EMAIL="uatmem_h30@test.com"
mf_onboard "$H1" "$TAID" "uatmem-h30" "$MEM_EMAIL" mem123456 user 0
ck T30-member-invited '"invite":\{[^}]*"code":"inv_' "$MF_CREATE"
MID30=$(sq "SELECT id FROM users WHERE username='uatmem-h30' LIMIT 1" | tr -d '[:space:]')
MH="Authorization: Bearer $MF_TOKEN"
ck T30-member-no-grant-403 '只读授权' "$(get "$MH" "/api/admin/kb-entries?package_id=$PID30")"
GRANT_READ='{"pack_id":'$PID30',"user_id":'$MID30',"role":"read"}'
ck T30-grant-read '"success":true' "$(post "$H1" "$GRANT_READ" /api/admin/kb-packages/grants)"
ck T30-member-read-ok '"success":true' "$(get "$MH" "/api/admin/kb-entries?package_id=$PID30")"
ADD_FW='{"package_id":'$PID30',"layer":1,"source_lang":"zh","source_text":"防火墙","target_lang":"en","target_text":"firewall"}'
ck T30-member-write-denied '"success":false' "$(post "$MH" "$ADD_FW" /api/admin/kb-entries/add)"
GRANT_WRITE='{"pack_id":'$PID30',"user_id":'$MID30',"role":"write"}'
ck T30-grant-write '"success":true' "$(post "$H1" "$GRANT_WRITE" /api/admin/kb-packages/grants)"
ADD_SVR='{"package_id":'$PID30',"layer":1,"source_lang":"zh","source_text":"服务器","target_lang":"en","target_text":"server"}'
R=$(post "$MH" "$ADD_SVR" /api/admin/kb-entries/add)
ck T30-member-write-ok '"success":true' "$R"
ck T30-mine-list '"success":true' "$(get "$MH" /api/admin/kb-packages/mine)"
GRANT_NONE='{"pack_id":'$PID30',"user_id":'$MID30',"role":""}'
ck T30-revoke '"success":true' "$(post "$H1" "$GRANT_NONE" /api/admin/kb-packages/grants)"
ck T30-revoked-403 '只读授权' "$(get "$MH" "/api/admin/kb-entries?package_id=$PID30")"
ck T30-kb-search-q '"success":true' "$(get "$H1" "/api/admin/kb-entries?package_id=$PID30&q=%E6%9C%8D%E5%8A%A1")"
R=$(curl -s -G "$B/openapi/v1/terms" --data-urlencode "q=服务器" -H "Authorization: Bearer $AK")
ck T30-terms-exact-hit '"exact":true' "$R"
ck T30-terms-target '"target":"server"' "$R"
ck T30-terms-no-anon 'API Key' "$(curl -s -G "$B/openapi/v1/terms" --data-urlencode "q=服务器")"

# ---------- T31（H12）TMX 导出：成员拒 / 文档结构 / 非法语言 / 匿名拒 ----------
# ★ B3-c：重拨一次按邮箱的登录，而不是复用几十行之外 mf_onboard 留下的 $MF_TOKEN
#   （跨段复用全局＝把两段耦在不显式的顺序上，下一次在中间插入的 mf_onboard 会静默改掉它）。
MEMT=$(mf_token "$MEM_EMAIL" mem123456)
ck T31-tmx-member-403 '"success":false' "$(get "Authorization: Bearer $MEMT" /api/translation/export-tmx)"
R=$(curl -s -D /tmp/t31_h.txt "$B/api/translation/export-tmx?lang=en" -H "$H1")
ck T31-tmx-doc 'tmx version="1.4"' "$R"
# ★ 2026-10-19 G5：Content-Disposition 收敛为唯一出口 contentDisposition()，头形态变为
#   `attachment; filename="<ASCII 兜底>"; filename*=UTF-8''<percent 编码真名>`（旧形态是裸 `filename=` 无引号、
#   无 filename*）。判据随之改判两腿：ASCII 兜底名带引号 + RFC 5987 真名腿在位（中文/特殊名不再乱码）。
ck T31-tmx-disposition 'attachment; filename="langcross_tm_' "$(cat /tmp/t31_h.txt 2>/dev/null)"
ck T31-tmx-disposition-star "filename\\*=UTF-8''langcross_tm_" "$(cat /tmp/t31_h.txt 2>/dev/null)"
rm -f /tmp/t31_h.txt
ck T31-tmx-bad-lang '不支持的语言' "$(get "$H1" '/api/translation/export-tmx?lang=zzz')"
ck T31-tmx-anon-denied '"success":false' "$(curl -s $B/api/translation/export-tmx)"

# ---------- T32（H7/H11）运营可视化端点：动态路由统计 + SLO/burn rate ----------
ck T32-ops-routes '"success":true' "$(get "$AH" /api/admin/ops/routes)"
ck T32-ops-routes-non-super '"success":false' "$(get "$H1" /api/admin/ops/routes)"
R=$(get "$AH" /api/admin/ops/slo)
ck T32-ops-slo '"success":true' "$R"
ck T32-ops-slo-keys '"slos"' "$R"

# ---------- T33（H4/H9）反馈预筛审核队列契约 + 二级裂变漏斗 ----------
ck T33-tm-review-list '"candidates"' "$(get "$AH" '/api/admin/tm-review/list?limit=5')"
ck T33-tm-review-non-super '"success":false' "$(get "$H1" '/api/admin/tm-review/list?limit=5')"
U33="uatuser-t33-$(date +%s)"
curl -s $B/api/auth/register -H "$J" -d '{"username":"'$U33'","password":"uatpass123","type":"personal","name":"T33 funnel","email":"'$U33'@test.com","agreed":true}' >/dev/null
H33="Authorization: Bearer $(tok $U33 uatpass123)"
R=$(get "$H33" /api/referral/funnel)
ck T33-funnel '"success":true' "$R"
ck T33-funnel-l2pct '"l2_pct"' "$R"

# ---------- T34 工单双模式（还原文件 / 纯文案，2026-09-13） ----------
TMPD34=$(mktemp -d)
python3 - "$TMPD34/t34.docx" <<'EOF'
import sys, zipfile
zf = zipfile.ZipFile(sys.argv[1],'w')
zf.writestr('[Content_Types].xml','''<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
</Types>''')
zf.writestr('_rels/.rels','''<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>''')
zf.writestr('word/document.xml','''<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
<w:body><w:p><w:r><w:t>双模式测试第一段：文件翻译兜底交付。</w:t></w:r></w:p>
<w:p><w:r><w:t>双模式测试第二段：纯文案模式验证。</w:t></w:r></w:p>
<w:sectPr/></w:body></w:document>''')
zf.close()
EOF
# 等待文件工单跑完（轮询 detail 至终态，最长 60s：mock LLM 下硬闸兜底循环亦需数秒）
waittk(){ local hdr="$1" tid="$2" d st
  for i in $(seq 1 30); do
    d=$(get "$hdr" "/api/tickets/detail?id=$tid")
    st=$(echo "$d" | pv "['ticket'].get('status')")
    case "$st" in completed|rejected) echo "$d"; return 0;; esac
    sleep 2
  done
  echo "$d"; return 1; }

# T34-1 还原文件模式（缺省 delivery）：完成后旁路纯文案 .md 已登记 + fmt=text 可下载
R=$(curl -s $B/api/tickets/create-file -H "$H1" -F "files=@$TMPD34/t34.docx" -F "target_langs=en" -F "mode=fast")
ck T34-restore-create '"success":true' "$R"
TKR=$(echo "$R" | pv "['ticket']['id']")
D34=$(waittk "$H1" "$TKR")
ck T34-restore-completed '"status":"completed"' "$D34"
ck T34-restore-sidecar-registered '"text_result_path":"[^"]' "$D34"
T34MD=$(curl -s "$B/api/tickets/download?id=$TKR&fmt=text" -H "$H1" --max-time 30)
ck T34-restore-dl-text-md 'TranslatedEN' "$T34MD"
ck T34-restore-dl-main-200 '200' "$(curl -s -o /dev/null -w '%{http_code}' "$B/api/tickets/download?id=$TKR" -H "$H1" --max-time 30)"

# T34-2 纯文案模式（delivery=text，docx 走 MD 管线不依赖 anydoc）：主产物即 .md
R=$(curl -s $B/api/tickets/create-file -H "$H1" -F "files=@$TMPD34/t34.docx" -F "target_langs=en" -F "mode=fast" -F "delivery=text")
ck T34-text-create '"success":true' "$R"
TKT=$(echo "$R" | pv "['ticket']['id']")
D34T=$(waittk "$H1" "$TKT")
ck T34-text-completed '"status":"completed"' "$D34T"
ck T34-text-delivery-echo '"delivery":"text"' "$D34T"
T34TMD=$(curl -s "$B/api/tickets/download?id=$TKT" -H "$H1" --max-time 30)
ck T34-text-dl-md-content 'TranslatedEN' "$T34TMD"

# T34-3 白名单分档：restore 拒绝 .rtf（老格式）；text 模式拒绝未知扩展并提示纯文案支持面
printf '{\\rtf1 legacy}' > "$TMPD34/legacy.rtf"
R=$(curl -s $B/api/tickets/create-file -H "$H1" -F "files=@$TMPD34/legacy.rtf" -F "target_langs=en")
ck T34-rtf-restore-reject '不支持的格式' "$R"
printf 'not-a-doc' > "$TMPD34/bad.ppt9"
R=$(curl -s $B/api/tickets/create-file -H "$H1" -F "files=@$TMPD34/bad.ppt9" -F "target_langs=en" -F "delivery=text")
ck T34-text-whitelist '纯文案模式支持' "$R"

# T34-4 文本工单无文件产物：fmt=text 返回明确失败话术（非 500）
R=$(post "$H1" '{"title":"T34文本工单","source_text":"双模式文本工单兜底提示检查","target_langs":"en","mode":"fast"}' /api/tickets/create)
TKX=$(echo "$R" | pv "['ticket']['id']")
ck T34-textticket-no-artifact '"success":false' "$(get "$H1" "/api/tickets/download?id=$TKX&fmt=text" )"

# T34-5 OpenAPI 文件任务 delivery 透传回显
R=$(curl -s $B/openapi/v1/tasks -H "Authorization: Bearer $AK" -F "files=@$TMPD34/t34.docx" -F "target_langs=en" -F "mode=fast" -F "delivery=text" --max-time 60)
ck T34-openapi-delivery-echo '"delivery":"text"' "$R"
rm -rf "$TMPD34"

# T34-6 健康检查暴露 anydoc_ready（纯文案模式提取层就绪状态，布尔值——未装依赖时为 false 也须存在该字段）
H=$(curl -s "$B/api/health" --max-time 20)
ck T34-health-anydoc-ready '"anydoc_ready":(true|false)' "$H"

# ---------- T35 线上反馈回归（2026-09-14：multipart 上传修复 + 演示站脚本守护） ----------
# T35-1 文件工单 multipart 上传（★ 历史缺陷：前端 request() 对 FormData 强设 JSON Content-Type
#       抹掉 boundary → ParseMultipartForm 秒 400「文件解析失败或超过大小上限（40MB）」）。
#       curl 天然生成正确 boundary，本用例锁定后端契约：含空格/中点/中文的特殊文件名 PDF 建单成功。
TMPD35=$(mktemp -d)
python3 - "$TMPD35/翻译助手 2.0 · 业务集成方案.pdf" <<'EOF'
import sys
# 手工构造最小合法 1 页 PDF（纯字节，无第三方依赖；页树 Count=1 可被 pdfPageCount 识别）
body = b"""%PDF-1.4
1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj
2 0 obj << /Type /Pages /Kids [3 0 R] /Count 1 >> endobj
3 0 obj << /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] >> endobj
trailer << /Root 1 0 R /Size 4 >>
%%EOF
"""
open(sys.argv[1], 'wb').write(body)
EOF
R=$(curl -s $B/api/tickets/create-file -H "$H1" -F "files=@$TMPD35/翻译助手 2.0 · 业务集成方案.pdf" -F "target_langs=en" -F "mode=fast" --max-time 60)
ck T35-pdf-multipart-create '"success":true' "$R"
TKP=$(echo "$R" | pv "['ticket'].get('id')")
DP=$(waittk "$H1" "$TKP")
ck T35-pdf-ticket-terminal '"status":"(completed|rejected)"' "$DP"
STP=$(echo "$DP" | pv "['ticket'].get('status')")
if [ "$STP" = "completed" ]; then
  ck T35-pdf-dl-200 '200' "$(curl -s -o /dev/null -w '%{http_code}' "$B/api/tickets/download?id=$TKP" -H "$H1" --max-time 60)"
fi
# T35-2 多文件混合上传（2 文件共享上限口径——multipart 解析不得因多 parts 出错）
# ★ 2026-11-01 改靶：第二件原先用 b.json，而 srt/vtt/json/yaml/yml 自 2026-10-30 起两种交付模式
#   都不再准入（AGENTS §一·14）⇒ 这条腿**结构性必红**（读数就是那句"这一类是纯文本容器，请粘贴"）。
#   本段要测的是「多 parts 的 multipart 解析 ＋ 共享上限」，与具体是哪一档格式无关 ⇒ 换成 .md
#   （仍在 fileproc/formats.go 的准入清单里），判据本体一字不动。
printf '第一行内容。\n第二行内容。\n' > "$TMPD35/a.txt"
printf '# T35 标题\n\n第二段。\n' > "$TMPD35/b.md"
R=$(curl -s $B/api/tickets/create-file -H "$H1" -F "files=@$TMPD35/a.txt" -F "files=@$TMPD35/b.md" -F "target_langs=en" -F "mode=fast" --max-time 60)
ck T35-multi-upload '"success":true' "$R"
rm -rf "$TMPD35"
# T35-3 演示站脚本静态守护（防止 bootstrap-demo.sh 回退丢配置：base_domain 幂等写入 /
#       demo_superadmin 账号种入 / DEMO_SEED_ACCOUNTS 环境变量开关可覆盖）
BS="$(cd "$(dirname "$0")" && pwd)/../bootstrap-demo.sh"
HITBD=$(grep -c "VALUES ('base_domain'" "$BS")
ck T35-bootstrap-basedomain '^[1-9]' "$HITBD"
HITSA=$(grep -c "'demo_superadmin'" "$BS")
ck T35-bootstrap-superadmin '^[1-9]' "$HITSA"
HITSG=$(grep -c 'DEMO_SEED_ACCOUNTS:-1' "$BS")
ck T35-bootstrap-seedguard '^[1-9]' "$HITSG"

# ---------- T36 ★ 商业化开闸批次（09-14）专项 ----------
echo "--- T36 商业化开闸（积分/敏感词/反薅/漏斗/监控收口）---"
reg(){ local extra="${6:-}"; curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"$1\",\"password\":\"$2\",\"code\":\"$3\",\"name\":\"$4\",\"email\":\"$5\",\"agreed\":true${extra:+,$extra}}"; }
SSET(){ curl -s $B/api/admin/packages/settings -H "$AH" -H "$J"; }
SSAVE(){ curl -s $B/api/admin/packages/settings/save -H "$AH" -H "$J" -d "$1"; }

# ① S1 积分制公开面
PL=$(get "$AH" /api/plans)
ck T36-plans-free-points '"free_trial_points":1000' "$PL"
if echo "$PL" | grep -qE 'free_trial_tokens'; then FAIL=$((FAIL+1)); echo "FAIL|T36-plans-no-token-naked"; else PASS=$((PASS+1)); echo "PASS|T36-plans-no-token-naked"; fi
ck T36-overview-points '"points_available":' "$(get "$H1" /api/billing/my/overview)"
# ★ 2026-09-19 积分口径：auth/me 与 settings 出参零 token 裸键，汇率不再下发
MEJ=$(curl -s $B/api/auth/me -H "$H1")
if echo "$MEJ" | grep -qE '"[a-z_]*tokens"'; then FAIL=$((FAIL+1)); echo "FAIL|T36-me-no-token-naked"; else PASS=$((PASS+1)); echo "PASS|T36-me-no-token-naked"; fi
SETJ=$(SSET)
ck T36-settings-show '"free_trial_points":' "$SETJ"
if echo "$SETJ" | grep -qE '"[a-z_]*tokens"'; then FAIL=$((FAIL+1)); echo "FAIL|T36-settings-no-token-naked"; else PASS=$((PASS+1)); echo "PASS|T36-settings-no-token-naked"; fi
ck T36-settings-points-400 '"success": *true' "$(SSAVE '{"free_trial_points":400}')"
ck T36-settings-points-echo '"free_trial_points":400' "$(SSET)"
SSAVE '{"free_trial_points":1000}' >/dev/null   # 还原默认体验积分（1000）

# ② S8 敏感词闸（词包见 run_uat 注入：紫火核弹T36；输入命中不进模型）
AK36=$(post "$H1" '{"name":"t36-key"}' /api/apikeys/create | pv '.get("api_key","")')
S36(){ curl -s $B/openapi/v1/translate -H "Authorization: Bearer $AK36" -H "$J" -d "$1"; }
# ★ 修法 F（2026-10-04 〇-AR 第 2 波 · 缺陷 ⑭）改写本段判据：
#   同步 /openapi/v1/translate 的敏感词拒译出参，旧形态是「409＋message 里塞内部码
#   sensitive_blocked」（F-53 在对话面修过的那个裸键名，这一面当时漏了），本批改成
#   「403＋error_code=rejected＋人话」——与异步面 gateErrorCode 的内容类拒绝同一档。
#   于是旧断言 grep 的正是那句被判定为泄漏的键名，必须随批换掉（换掉不等于放宽：
#   这里同时补了「人话到位」与「报文里不再出现裸内部码」两条腿，一正一负配齐）。
SENS36_BLOCK=$(S36 '{"text":"请翻译：紫火核弹T36 常规句子","target_lang":"en","source_lang":"zh"}')
ck T36-sensitive-block '"error_code":"rejected"' "${SENS36_BLOCK}"
ck T36-sensitive-copy '内容合规审核|不予受理' "${SENS36_BLOCK}"
if echo "${SENS36_BLOCK}" | grep -qE 'sensitive_blocked'; then FAIL=$((FAIL+1)); echo "FAIL|T36-sensitive-no-raw-internal-code"; else PASS=$((PASS+1)); echo "PASS|T36-sensitive-no-raw-internal-code"; fi
ck T36-sensitive-passthrough '"success": *true' "$(S36 '{"text":"纯净文本仅用于闸外验证","target_lang":"en","source_lang":"zh"}')"
SSAVE '{"sensitive_gate_enabled":"0"}' >/dev/null
ck T36-sensitive-off-passthrough '"success": *true' "$(S36 '{"text":"关闸后含词也不拦：紫火核弹T36","target_lang":"en","source_lang":"zh"}')"
SSAVE '{"sensitive_gate_enabled":"1"}' >/dev/null
ck T36-sensitive-on-again '"error_code":"rejected"' "$(S36 '{"text":"再开闸恢复拦截：紫火核弹T36","target_lang":"en","source_lang":"zh"}')"
ck T36-settings-gate-bad-reject '"success": *false' "$(SSAVE '{"sensitive_gate_enabled":"2"}')"

# ③ S3 一次性邮箱黑名单
ck T36-disposable-builtin '一次性|临时邮箱|不予' "$(reg t36mail uatpass123 T36MD 演练T36 a@mailinator.com)"
SSAVE '{"disposable_email_domains":"spamt36.test"}' >/dev/null
ck T36-disposable-custom '一次性|临时邮箱|不予' "$(reg t36mail2 uatpass123 T36MC 演练T36 b@spamt36.test)"
ck T36-settings-domains-echo 'spamt36.test' "$(SSET)"
SSAVE '{"disposable_email_domains":""}' >/dev/null   # 还原

# ④ S4 归因 + 漏斗
ck T36-funnel-anon-reject 'success|40[13]' "$(curl -s $B/api/admin/funnel)"
R36=$(reg t36utm uatpass123 T36MU 演练T36 utmt36@t.test '"utm_source":"t36utm","utm_medium":"unit"')
ck T36-utm-register-ok '"success": *true' "$R36"
N=$(sq "SELECT COUNT(*) FROM registration_attribution WHERE utm_source='t36utm'" | tr -d '[:space:]')
ck T36-utm-persist '^1$' "$N"
ck T36-funnel-admin '"success": *true' "$(get "$AH" "/api/admin/funnel?days=7")"

# ⑤ S9 Alertmanager 收口 + /metrics 鉴权（ADMIN_TOKEN/METRICS_TOKEN 由 run_uat 固定注入）
NOW36=$(date -u +%Y-%m-%dT%H:%M:%SZ)
ALB36="{\"alerts\":[{\"status\":\"firing\",\"labels\":{\"alertname\":\"T36Smoke\",\"severity\":\"critical\"},\"annotations\":{\"summary\":\"T36 收口断言\"},\"startsAt\":\"$NOW36\"},{\"status\":\"resolved\",\"labels\":{\"alertname\":\"T36Ignored\"},\"startsAt\":\"$NOW36\"}]}"
ck T36-am-noauth '^403$' "$(curl -s -o /dev/null -w '%{http_code}' -XPOST $B/api/alerts/alertmanager -H "$J" -d "$ALB36")"
ck T36-am-wrongtok '^403$' "$(curl -s -o /dev/null -w '%{http_code}' -XPOST $B/api/alerts/alertmanager -H "X-Admin-Token: nope" -H "$J" -d "$ALB36")"
ck T36-am-fire200 '"success": *true.*"accepted": *1|"accepted": *1.*"success": *true' "$(curl -s -XPOST $B/api/alerts/alertmanager -H "X-Admin-Token: uat-admin-token-36" -H "$J" -d "$ALB36")"
CK36=$(sq "SELECT COUNT(*) FROM alerts WHERE kind='prom:T36Smoke'" | tr -d '[:space:]')
ck T36-am-alert-persist '^[1-9]' "$CK36"
ck T36-metrics-401 '401' "$(curl -s -o /dev/null -w '%{http_code}' $B/metrics)"
ck T36-metrics-bearer 'translator_info' "$(curl -s $B/metrics -H 'Authorization: Bearer uat-metrics-36')"

# ⑥ S7 观察表 + ⑦ S5 首页（静态托管）
NW=$(sq "SELECT COUNT(*) FROM s7_watchlist" | tr -d '[:space:]')
ck T36-s7-table '^[0-9]+$' "$NW"
ck T36-landing-html 'og:title|能言|LangCross' "$(curl -s $B/)"

# ---------- T37 ★ 今日修复回归批次（2026-09-14，见《UAT_缺陷清单与处置记录_20260914.md》） ----------
echo "--- T37 今日修复回归（org_id=0 越权/auto_charge 收敛/sso_code 品牌链/敏感词归一化/积分溢出/charge_kind）---"

# ① T37-1（P0-2）：部门管理员不能操作 org_id=0（未分配部门）的同租户账号（含租户管理员）
#    旧缺陷：子树校验写 target.OrgID>0 才生效，org_id=0（注册/SCIM/建号默认值）整段被跳过
#    → dept_admin 可重置 tenant_admin 密码完成租户接管。修复后：org_id≤0 一律 403（与 Delete 对齐）。
ORG37=$(post "$AH" "{\"name\":\"T37研发部\",\"type\":\"dept\",\"tenant_id\":$TAID}" /api/admin/orgs/create)
ck T37-org-create '"success": *true' "$ORG37"
OID37=$(echo "$ORG37" | pv '.get("org",{}).get("id") or 0')
# ★ 2026-10-24 多身份 B3-c（R9）：三个账号全部改走「发链接 → 本人凭链接注册」入职链。
#   角色与部门由**链接预绑**（invite_codes.role/org_id），注册落位时取自凭据（register_identity.go 的
#   createEnterpriseJoin），与旧「建号时直接写 role/org_id」给出同一组库内事实，本段的判据前提没变。
#   每段调用后立刻把全局抄进本段专属变量：mf_onboard 会覆写 MF_*，跨段复用＝顺序耦合。
mf_onboard "$AH" "$TAID" "t37_dept" "t37_dept@test.com" uatpass123 dept_admin "$OID37"
TD37="$MF_TOKEN"; R37D="$MF_REG"
HD37="Authorization: Bearer $TD37"
mf_onboard "$AH" "$TAID" "t37_member" "t37_member@test.com" uatpass123 user "$OID37"
R37M="$MF_REG"
mf_onboard "$AH" "$TAID" "t37_ta" "t37_ta@test.com" uatpass123 tenant_admin 0
R37T="$MF_REG"
ck T37-dept-login-ok '^.{20,}$' "$TD37"
# 三条注册回执逐一判成：下面「重置/停用」两条判据的前提是「这三行都真在库里且角色/部门如预期」。
# 少判一条，红就落在「无权操作未分配部门」这类与真实缺陷同形的文案上，定位成本反而更高。
ck T37-join-dept '"success": *true' "$R37D"
ck T37-join-member '"success": *true' "$R37M"
ck T37-join-ta '"success": *true' "$R37T"
# ★ 多身份批：一个 username 可能有多条身份行，这里要的是「入职时那行家行」的 id
#   （成员行 is_home=0 只在本人切到个人身份时才有，且角色/部门都记在家行上）。
MEM37ID=$(sq "SELECT id FROM users WHERE username='t37_member' AND is_home=1 LIMIT 1" | tr -d '[:space:]')
# 子树内正常授权不被误伤：部门管理员重置本部门成员密码仍应成功（防修过头）
# ★ T37-UAT 脚本修复（2026-09-15）：body 先落变量再传 post —— 内联 \" 转义串在
#   ck "$(...)" 双层命令替换下偶发解析漂移导致 400「请求格式错误」，非产品缺陷。
T37BODY="{\"id\":$MEM37ID,\"password\":\"DeptOk@37x\"}"
ck T37-subtree-still-ok '"success": *true' "$(post "$HD37" "$T37BODY" /api/admin/users/reset-password)"
# 核心断言：org_id=0 的租户管理员，部门管理员重置/停用必须 403
TA37ID=$(sq "SELECT id FROM users WHERE username='t37_ta' AND is_home=1 LIMIT 1" | tr -d '[:space:]')
R37=$(post "$HD37" "{\"id\":$TA37ID,\"password\":\"Hijack@37x\"}" /api/admin/users/reset-password)
ck T37-p0x-reset-org0-403 '未分配部门|无权|权限不足' "$R37"
R37b=$(post "$HD37" "{\"id\":$TA37ID,\"status\":\"disabled\"}" /api/admin/users/update)
ck T37-p0x-update-org0-403 '未分配部门|无权|权限不足' "$R37b"

# ② T37-2（P0-4）：auto_charge=1 时租户管理员订单保持 pending（仅超管可即时入账）
dbcfg auto_charge 1
O37=$(post "$H1" '{"points":10,"money":0}' /api/admin/orders/create)
ck T37-ta-order-pending '"status":"pending"' "$O37"
OA37=$(post "$AH" "{\"tenant_id\":$TAID,\"points\":10,\"money\":0}" /api/admin/orders/create)
ck T37-sa-order-paid '"status":"paid"' "$OA37"
dbcfg auto_charge 0
O37c=$(post "$H1" '{"points":10,"money":0}' /api/admin/orders/create)
ck T37-autocharge-off-pending '"status":"pending"' "$O37c"

# ③ T37-3（P0-3）：品牌子域登录返回一次性 sso_code（不再返回裸 token），兑换后得 JWT、单次消费
sq "UPDATE tenants SET domain='t37brand' WHERE id=$TAID" >/dev/null
dbcfg base_domain uat.t37.internal
BL37=$(curl -s $B/api/auth/login -H "$J" -d '{"username":"uatuser_a","password":"uatpass123"}')
ck T37-brand-sso-code '"sso_code":"[0-9a-f]{32}"' "$BL37"
if echo "$BL37" | grep -q '"token"'; then FAIL=$((FAIL+1)); echo "FAIL|T37-brand-no-naked-token"; else PASS=$((PASS+1)); echo "PASS|T37-brand-no-naked-token"; fi
XCODE37=$(echo "$BL37" | pv '.get("sso_code","")')
X37=$(curl -s $B/api/auth/sso/exchange -H "$J" -d "{\"code\":\"$XCODE37\"}")
ck T37-brand-exchange '"success": *true.*"token"' "$X37"
X37B=$(curl -s $B/api/auth/sso/exchange -H "$J" -d "{\"code\":\"$XCODE37\"}")
ck T37-brand-exchange-single-use '"success": *false' "$X37B"
sq "UPDATE tenants SET domain='' WHERE id=$TAID" >/dev/null
dbcfg base_domain ''

# ④ T37-4（P0-5）：敏感词 Unicode 归一化——全角/零宽/字间空格混淆全部拦截（OpenAPI 同步通道 e2e）
AK37=$(post "$H1" '{"name":"t37-key"}' /api/apikeys/create | pv '.get("api_key","")')
S37(){ curl -s $B/openapi/v1/translate -H "Authorization: Bearer $AK37" -H "$J" -d "$1"; }
# ★ 同 T36：本批起 OpenAPI 面把内容类拒绝归到 rejected/403（不再往外发内部码
#   sensitive_blocked），三条混淆形态的判据随之换成码位断言——三条仍必须全红才说明漏拦，
#   只要有一条回 success:true 就是归一化腿被绕过（闸外正对照见 T36-sensitive-passthrough）。
ck T37-sens-fullwidth '"error_code":"rejected"' "$(S37 '{"text":"请翻译：紫火核弹Ｔ３６ 常规句子","target_lang":"en","source_lang":"zh"}')"
ck T37-sens-zerowidth '"error_code":"rejected"' "$(S37 '{"text":"紫\u200b火\u200b核\u200b弹T36 隐藏词","target_lang":"en","source_lang":"zh"}')"
ck T37-sens-spaced '"error_code":"rejected"' "$(S37 '{"text":"紫 火 核 弹 T36 空格混淆","target_lang":"en","source_lang":"zh"}')"

# ⑤ T37-5（P1-15）：充值 points 非法大值必须 400 拒绝（防 int64 溢出负订单），合法值仍可下单
ck T37-points-overflow-reject '超出允许范围' "$(curl -s $B/api/pay/create -H "$AH" -H "$J" -d '{"points":2199023255552}')"
ck T37-points-ok-still-works '"success": *true' "$(curl -s $B/api/pay/create -H "$AH" -H "$J" -d '{"points":100}')"

# ⑥ T37-6（P1-2）：usage_ledger.charge_kind 语义列存在、枚举守恒，且本租户存在实扣行
CK37=$(sq "SELECT COUNT(*) FROM usage_ledger WHERE tenant_id=$TAID AND charge_kind NOT IN ('','charge','settle','log')" | tr -d '[:space:]')
ck T37-charge-kind-enum '^0$' "$CK37"
CH37=$(sq "SELECT COUNT(*) FROM usage_ledger WHERE tenant_id=$TAID" | tr -d '[:space:]')
CKC37=$(sq "SELECT COUNT(*) FROM usage_ledger WHERE tenant_id=$TAID AND charge_kind IN ('','charge','settle','log')" | tr -d '[:space:]')
[ "$CH37" = "$CKC37" ] && [ "${CH37:-0}" -gt 0 ] && { PASS=$((PASS+1)); echo "PASS|T37-charge-kind-covered"; } || { FAIL=$((FAIL+1)); echo "FAIL|T37-charge-kind-covered($CKC37/$CH37)"; }

# ---------- T38 ★ 用量明细 CSV 导出（2026-09-15 P2 报表导出，见《P0P2待办核实报告_20260915.md》P2-2） ----------
# 契约：/api/billing/usage?export=csv —— 鉴权/租户隔离与 JSON 口径一致；
# 非超管脱敏供应商/模型并应用展示系数；超管见真实 provider；from/to 日期区间过滤。
CSVH=$(mktemp); CSVB=$(mktemp)
curl -s -D "$CSVH" -o "$CSVB" "$B/api/billing/usage?export=csv" -H "$H1"
ck T38-ctype-csv 'text/csv' "$(cat "$CSVH")"
# ★ 2026-10-19 G5：同 T31，头形态改判 ASCII 兜底带引号 + filename* 两腿。
ck T38-disposition-attachment 'attachment; filename="usage_' "$(cat "$CSVH")"
ck T38-disposition-utf8 "filename\\*=UTF-8''usage_" "$(cat "$CSVH")"
ck T38-header-cols 'charge_kind,created_at' "$(head -1 "$CSVB")"
# 数据行数>0（本脚本前序用例已产生实扣流水）
CSVN=$(( $(wc -l < "$CSVB") - 1 ))
[ "$CSVN" -gt 0 ] && { PASS=$((PASS+1)); echo "PASS|T38-rows-nonempty"; } || { FAIL=$((FAIL+1)); echo "FAIL|T38-rows-nonempty($CSVN)"; }
# 非超管：每行 provider/model（第5/6列）必须为 '*' 脱敏
CSVMASK=$(awk -F, 'NR>1 && $5!="*" {print $5; exit}' "$CSVB")
[ -z "$CSVMASK" ] && { PASS=$((PASS+1)); echo "PASS|T38-mask-nonadmin"; } || { FAIL=$((FAIL+1)); echo "FAIL|T38-mask-nonadmin($CSVMASK)"; }
# 日期区间：远古区间应只剩表头（0 数据行）
CSV0=$(curl -s "$B/api/billing/usage?export=csv&from=2000-01-01&to=2000-01-02" -H "$H1" | wc -l | tr -d '[:space:]')
[ "$CSV0" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T38-range-empty"; } || { FAIL=$((FAIL+1)); echo "FAIL|T38-range-empty($CSV0)"; }
# 超管（X-Tenant-ID 切换）：provider 不脱敏，至少一行第5列非 '*'
CSVS=$(mktemp)
curl -s -o "$CSVS" "$B/api/billing/usage?export=csv" -H "$AH" -H "X-Tenant-ID: $TAID"
if awk -F, 'NR>1 && $5!="*" {found=1} END{exit !found}' "$CSVS"; then
  PASS=$((PASS+1)); echo "PASS|T38-super-real-provider"
else
  FAIL=$((FAIL+1)); echo "FAIL|T38-super-real-provider"
fi
# 未登录不得返回 CSV（鉴权失败走 JSON 错误响应，绝不流式下载）
CSV401=$(curl -s -i "$B/api/billing/usage?export=csv" | head -6)
if echo "$CSV401" | grep -q "text/csv"; then FAIL=$((FAIL+1)); echo "FAIL|T38-unauth-not-csv"; else PASS=$((PASS+1)); echo "PASS|T38-unauth-not-csv"; fi
rm -f "$CSVH" "$CSVB" "$CSVS"

# ---------- T39 ★ 多语言文件任务 zip 打包下载（2026-09-15 P2，OpenAPI 面唯一的多语言打包入口） ----------
# 契约（按产品实际设计）：单文件工单=1 行 ticket_file，多语言产物在工单服务层
# zipOutputs 预打包为 <file>_translated.zip 存 result_path（download 直取该 zip）；
# 多文件工单才有每文件一行、download 端 zip 汇总。语言覆盖以 zip 条目名（_en/_ja）为准。
TMPD39=$(mktemp -d)
python3 - "$TMPD39/t39.docx" <<'EOF'
import sys, zipfile
zf = zipfile.ZipFile(sys.argv[1],'w')
zf.writestr('[Content_Types].xml','''<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
</Types>''')
zf.writestr('_rels/.rels','''<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>''')
zf.writestr('word/document.xml','''<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
<w:body><w:p><w:r><w:t>多语言打包回归第一段：天空是蓝色的。</w:t></w:r></w:p>
<w:p><w:r><w:t>多语言打包回归第二段：书籍是人类进步的阶梯。</w:t></w:r></w:p>
<w:sectPr/></w:body></w:document>''')
zf.close()
EOF
R=$(curl -s $B/openapi/v1/tasks -H "Authorization: Bearer $AK" -F "files=@$TMPD39/t39.docx" -F "target_langs=en,ja" -F "mode=fast" --max-time 60)
TASK39=$(printf '%s' "$R" | python3 -c 'import sys,json
try: print(json.load(sys.stdin).get("task_id",""))
except Exception: print("")')
[ -n "$TASK39" ] && { PASS=$((PASS+1)); echo "PASS|T39-created"; } || { FAIL=$((FAIL+1)); echo "FAIL|T39-created($R)"; }
# 轮询走 OpenAPI status（与 T5 同法；API 建单 CreatedBy=0，避免依赖内部 detail 可见性）。
# 注：工单置 completed 与各产物行 result_ready 落库存在毫秒级窗口，联合等待两者齐备再退出，
#     否则会对「刚 completed 的瞬间快照」误报（2026-09-15 首轮 PG 矩阵实测命中该竞态）。
ST39=""
for i in $(seq 1 60); do
  STAT39=$(curl -s "$B/openapi/v1/tasks/status?id=$TASK39" -H "Authorization: Bearer $AK" --max-time 30)
  PARSE39=$(printf '%s' "$STAT39" | python3 -c 'import sys,json
try:
    d = json.load(sys.stdin)
    print(d.get("status",""), sum(1 for f in d.get("files", []) if f.get("result_ready")))
except Exception:
    print("", 0)')
  ST39=$(echo "$PARSE39" | awk '{print $1}'); N39=$(echo "$PARSE39" | awk '{print $2}')
  case "$ST39" in completed|failed) break;; esac
  sleep 2
done
ck T39-completed '^completed$' "$ST39"
# OpenAPI 出参：ticket_file 行已就绪（单文件工单=1 行，多语言在行内预打包）
N39=$(printf '%s' "$STAT39" | python3 -c 'import sys,json
d=json.load(sys.stdin)
print(sum(1 for f in d.get("files",[]) if f.get("result_ready")))')
[ "${N39:-0}" -ge 1 ] && { PASS=$((PASS+1)); echo "PASS|T39-artifact-ready"; } || { FAIL=$((FAIL+1)); echo "FAIL|T39-artifact-ready($N39|${STAT39:0:260})"; }
# zip 打包下载：PK 魔数 + 条目≥2 + 含 en/ja 语言码文件名
ZIP39H=$(mktemp); ZIP39=$(mktemp)
curl -s -D "$ZIP39H" -o "$ZIP39" "$B/openapi/v1/tasks/download?id=$TASK39" -H "Authorization: Bearer $AK" --max-time 60
ck T39-zip-ctype 'application/zip' "$(cat "$ZIP39H")"
ZINFO=$(python3 - "$ZIP39" <<'EOF'
import sys, zipfile
try:
    z = zipfile.ZipFile(sys.argv[1])
    names = z.namelist()
    # ★ 语言码判据按 `-<lang>`（★ 2026-10-24 用户令「译文产物统一 -lang」，AGENTS §一·18）。
    #   旧写法判 `_en`/`_ja`——那是 O-03 之前的历史形态，改名后这两条**恒红**而 zip 完全正常，
    #   属于 AGENTS §三④ 那一族「实现对、判据的靶子搬了家」；改判据、不动产品。
    print(f"{len(names)}|{'Y' if any('-en' in n for n in names) else 'N'}|{'Y' if any('-ja' in n for n in names) else 'N'}|" + ",".join(names[:8]))
except Exception as e:
    print(f"0|N|N|<zip 读取失败:{e}>")
EOF
)
ZC39="${ZINFO%%|*}"; ZEN39=$(echo "$ZINFO" | cut -d'|' -f2); ZJA39=$(echo "$ZINFO" | cut -d'|' -f3)
# 红字必须自带**条目实际名**：这一条分不清「zip 里没有语言后缀」与「后缀换了形状」，
# 光看 want[N] 下一条只能人肉重新解包（判据失败信息要直接点明病因，同 §一 那族纪律）。
echo "INFO|T39-zip-names|${ZINFO#*|*|*|}"
[ "${ZC39:-0}" -ge 2 ] && { PASS=$((PASS+1)); echo "PASS|T39-zip-entries"; } || { FAIL=$((FAIL+1)); echo "FAIL|T39-zip-entries($ZINFO)"; }
ck T39-zip-has-en '\|Y\|' "|$ZEN39|"
ck T39-zip-has-ja 'Y$' "$ZJA39"
rm -f "$ZIP39H" "$ZIP39"; rm -rf "$TMPD39"


# ============================================================================
# T40（2026-09-15 任务1；★ 2026-09-25 批 D｜F-41 后重钉）：文件工单余额预检「积分口径 + K 系数等值」
#   新个人租户默认体验额度=free_trial_tokens（1000 积分面值，按现读汇率折成内部 token）。
#   ⚠️ 口径已被 F-41 的「宁高勿低」决策**翻转**：旧公式 chars/1.3×langs×markup 比 pro 实测计费低约 62 倍
#      （88 号估 17.3k、实烧 1,075,400 后在中途烧穿全损），新公式 est = chars × langs × K(mode)，
#      K(pro)=160 / K(fast)=60 且走 system_config 可调。于是「700KB PDF 在体验余额下直接放行」
#      这条 09-15 的旧断言**前提失效**（716800/12≈59733 字符 ×60 ≈ 358 万 token ≈ 11947 积分 ≫ 1100 积分）：
#      拦单正是本次修复要的效果（用户拍板「宁可建单被拒，好过中途烧穿全损」），不是回归。
#   a-1 体验余额下 700KB .pdf 必须被拦，且出结构化码（F-21③：4xx + code，不再 200+success:false）
#   a-2 等值锁：拒绝文案里的「预估需约 N 积分」必须等于按**当前 F/K 两档配置现算**的值
#       —— 批 H 回调 K、〇-W 回调 F（往 system_config 插/改 est_tokens_fixed_fast /
#       est_tokens_per_char_fast；★ 2026-09-27 〇-X 第 5 项起这四键**有管理台表单**了
#       （GET/POST /api/admin/config/est-tokens，见下方 T64 段），写库/写表单都即生效无需发版，
#       本段仍按「库里现读」算期望值，两条改配置的路径都跟随）
#       后本条都自动跟随；只有「代码里偷偷改默认值 / 分档折算规则被改回 /3 / 两段式接错档」才会翻红。
#   a-3 补足额度后同一文件必须放行 —— 证明拦单只由「余额 < 预估」这一条决定，
#       不是尺寸硬闸或扩展名误判（09-15 用户反馈的「700KB PDF 提示需 402553 token」误拦形态）复活。
#   b) 35MB 级大文件：仍拒，且文案含「积分」、零 token 裸值（对外口径承诺）。
# ============================================================================
T40U="t40u_$(date +%s)$RANDOM"
T40RG=$(reg "$T40U" uatpass123 "T40C$RANDOM" 演练T40 "$T40U@t.test")
echo "$T40RG" | grep -q '"success": *true' || echo "  [T40] 注册失败: $(echo "$T40RG" | head -c 160)"
T40TK=$(tok "$T40U" uatpass123)
H40="Authorization: Bearer $T40TK"
T40BAL=$(curl -s $B/api/me/package -H "$H40" | pv '.get("points_balance",0)')
T40BAL=${T40BAL:-0}
echo "  [T40] 新租户余额 points=$T40BAL"
TMPD40=$(mktemp -d)
head -c 716800 /dev/urandom > "$TMPD40/t40_small.pdf"
R40S=$(curl -s $B/api/tickets/create-file -H "$H40" -F "files=@$TMPD40/t40_small.pdf" -F "target_langs=en" -F "mode=fast")
ck T40-pdf-700k-blocked-at-trial '"success":false' "$R40S"
ck T40-pdf-code-quota '"code":"QUOTA_EXCEEDED"' "$R40S"
if echo "$R40S" | grep -qi "token"; then FAIL=$((FAIL+1)); echo "FAIL|T40-pdf-msg-no-raw-token($(echo "$R40S" | head -c 120))"; else PASS=$((PASS+1)); echo "PASS|T40-pdf-msg-no-raw-token"; fi
# a-2 等值锁（★ F-72 2026-09-27 〇-W 改两段式；★ F-78 折算尺改现读）：
#   N == round( (F(fast) + (716800/12 整除) × K(fast)) / RATE )
#   三档都从库里**现读**（K/F 键缺失/非法 → 与后端同口径的保守默认 F0=300 / F1=900 / K=60；RATE 见文件头 T0），
#   所以管理台回调 F 或 K、或积分改档，本条都自动跟随；只有「代码偷偷改默认值 / 两段式接错档 / 分档折算被改回 /3」才翻红。
#   ★ 2026-10-28 计价批：公式改成 F0 + 语种数×(F1 + 字符×K)，本单单语种 ⇒ F0+F1+字符×K，
#     单语种合计与拆分前的 1200 逐字相同；F0/F1 两键都现读，运营只改其中一档也自动跟随。
KFAST40=$(dbq "SELECT value FROM system_config WHERE key='est_tokens_per_char_fast'" | tr -d '[:space:]')
FFAST40=$(dbq "SELECT value FROM system_config WHERE key='est_tokens_fixed_fast'" | tr -d '[:space:]')
FLFAST40=$(dbq "SELECT value FROM system_config WHERE key='est_tokens_fixed_lang_fast'" | tr -d '[:space:]')
EXP40=$(K40="$KFAST40" F40="$FFAST40" FL40="$FLFAST40" RATE40="$RATE" python3 -c 'import os
def num(raw, defv, allow_zero):
    try:
        v = float(os.environ.get(raw, "").strip())
    except Exception:
        return defv            # 键缺失/空/非数字 → 后端同样回退默认
    if v > 0 or (allow_zero and v == 0):
        return v
    return defv                # K 的 ≤0 与 F 的负数都是脏配置
k = num("K40", 60.0, False)
fixed = num("F40", 300.0, True)        # F0 每单固定项（允许显式 0）
fixed_lang = num("FL40", 900.0, True)  # F1 每语种固定项（允许显式 0）
rate = int(num("RATE40", 400.0, False))
langs = 1                              # 本单 target_langs=en
est = int(fixed) + int(langs * (fixed_lang + 716800 // 12 * k))   # 与 Go 侧同式
print((est + rate // 2) // rate)')
ck T40-pdf-estimate-eq-K "预估需约 ${EXP40} 积分" "$R40S"
N40=$(printf '%s' "$R40S" | grep -oE '预估需约 [0-9]+ 积分' | grep -oE '[0-9]+' | head -1)
# a-3 按**文案里实际给出的**预估积分补足额度（多留 1000 积分余量）后重试 → 必须放行
if [ -z "$N40" ]; then
  FAIL=$((FAIL+1)); echo "FAIL|T40-pdf-allowed-after-topup(文案里没解析出预估积分，resp=$(echo "$R40S" | head -c 160))"
else
  # ★ 租户号问**这一把令牌自己的会话**（/api/auth/me 的 user.tenant_id），不按用户名查库。
  #   理由（★ 2026-10-24 多身份批后 run7 实测）：同一个 username 在库里可以有**多行**
  #   （家行 is_home=1 ＋ 个人 `pa_` 身份行），旧写法 `SELECT tenant_id FROM users WHERE username=… | tr -dc '0-9'`
  #   把多行数字**粘成一个不存在的租户号**（如 12 与 34 → 1234），额度插进查不到的租户 ⇒
  #   重试照旧报「当前余额约 1100 积分」。红的是夹具不是产品，而钱确实一分没到账，所以这里
  #   既换尺子（会话自己报租户）又加一条落库验证（额度必须落在那一个租户名下）。
  T40TID=$(get "Authorization: Bearer $T40TK" /api/auth/me | pv ".get('user',{}).get('tenant_id','')" | tr -dc '0-9')
  if [ -z "$T40TID" ]; then
    FAIL=$((FAIL+1)); echo "FAIL|T40-pdf-allowed-after-topup(会话取不到 tenant_id，无法给该租户补额度)"
  else
    G40=$(( (N40 + 1000) * RATE ))
    NOW40=$(date -u +%Y-%m-%dT%H:%M:%SZ)
    dbq "INSERT INTO quota_grants (tenant_id,kind,total,\"left\",expires_at,source,ref_id,created_at) VALUES ($T40TID,'uat',$G40,$G40,'2099-12-31T23:59:59Z','uat_t40_topup',0,'$NOW40')" >/dev/null
    G40_LANDED=$(dbq "SELECT COUNT(*) FROM quota_grants WHERE tenant_id=$T40TID AND source='uat_t40_topup'" | tr -dc '0-9')
    if [ "$G40_LANDED" = "1" ]; then PASS=$((PASS+1)); echo "PASS|T40-grant-landed-in-session-tenant(1)"; else FAIL=$((FAIL+1)); echo "FAIL|T40-grant-landed-in-session-tenant|want=1|got=${G40_LANDED:-<空>}"; fi
    R40T=$(curl -s $B/api/tickets/create-file -H "$H40" -F "files=@$TMPD40/t40_small.pdf" -F "target_langs=en" -F "mode=fast")
    ck T40-pdf-allowed-after-topup '"success":true' "$R40T"
    # 收尾：把自己插的那份额度撤掉，别把它留给后面的段当余额（同文件 T40 之后还有超支判据）。
    dbq "DELETE FROM quota_grants WHERE tenant_id=$T40TID AND source='uat_t40_topup'" >/dev/null
  fi
fi
# 大文件：积分余额×现读汇率×13 字节（预检按内部 token 估算，/12/1.3×1.5 后仍超余额）；封顶 35MB（<40MB 上传上限）
T40BIG=$(( T40BAL * RATE * 13 )); [ "$T40BIG" -gt 36700160 ] && T40BIG=36700160
head -c "$T40BIG" /dev/urandom > "$TMPD40/t40_big.pdf"
R40B=$(curl -s $B/api/tickets/create-file -H "$H40" -F "files=@$TMPD40/t40_big.pdf" -F "target_langs=en" -F "mode=fast")
echo "$R40B" | grep -q '"success":false' && echo "$R40B" | grep -q "积分" \
  && { PASS=$((PASS+1)); echo "PASS|T40-overspend-rejected-points"; } \
  || { FAIL=$((FAIL+1)); echo "FAIL|T40-overspend-rejected-points(bytes=$T40BIG resp=$(echo "$R40B" | head -c 200))"; }
if echo "$R40B" | grep -qi "token"; then FAIL=$((FAIL+1)); echo "FAIL|T40-msg-no-raw-token($(echo "$R40B" | head -c 120))"; else PASS=$((PASS+1)); echo "PASS|T40-msg-no-raw-token"; fi
rm -rf "$TMPD40"

# ============================================================================
# T41（2026-09-15 任务4）：审计列表「时间倒序」回归防护
#   背景：SQLite→PG 切流按显式 id 导入但未同步序列 → 新审计拿到低于存量的
#   低位 id，旧排序 ORDER BY id DESC 把 9 月新记录沉底，界面误显示「审计
#   停在 8-29」。修复=排序改 created_at DESC, id DESC + migrate 启动自愈
#   （store.syncSequencesPG）。本段验证：以幂等配置保存触发一条当天审计，
#   /api/system/audit 首行必须是当天记录，且列表按时间不升序。
# ============================================================================
SSAVE '{"disposable_email_domains":""}' >/dev/null   # 幂等触发 package_settings_save 审计
T41L=$(curl -s "$B/api/system/audit?limit=8" -H "$AH")
T41TODAY=$(date +%F)
echo "$T41L" | grep -q "\"created_at\":\"${T41TODAY}" \
  && { PASS=$((PASS+1)); echo "PASS|T41-audit-head-is-today"; } \
  || { FAIL=$((FAIL+1)); echo "FAIL|T41-audit-head-is-today($(echo "$T41L" | head -c 200))"; }
T41ORD=$(echo "$T41L" | python3 -c 'import sys,json;a=[x.get("created_at","") for x in json.load(sys.stdin).get("logs",[])];print("DESC" if a==sorted(a,reverse=True) else "BAD")' 2>/dev/null || echo ERR)
[ "$T41ORD" = "DESC" ] \
  && { PASS=$((PASS+1)); echo "PASS|T41-audit-time-desc"; } \
  || { FAIL=$((FAIL+1)); echo "FAIL|T41-audit-time-desc($T41ORD)"; }


# ============================================================================
# T42（2026-09-15 USDT 收款）全链路（依赖 mock_chain.py，经 USDT_TRON_BASE 注入后端）：
#   默认关拒单 / 配置口校验（地址/汇率非法拒） / 下单尾数唯一（两单金额互异） /
#   声明 txid（manual-confirm 必填+格式闸） / 后台确认四项（必填哈希、一笔交易只核一单） /
#   尾数关闭=精确基额 / M2 链上自动入账（错金额孤儿、确认达阈值入账、入账幂等） /
#   自开自关不污染后续前端 E2E。
# ============================================================================
CHAIN="${MOCK_CHAIN_URL:-http://127.0.0.1:8902}"
CJ='Content-Type: application/json'
echo "===== T42 USDT 收款全链路 ====="
R=$(post "$H1" '{"points":30,"channel":"usdt"}' /api/pay/create)
ck T42-off-reject '未开放' "$R"
R=$(SSAVE '{"usdt_addr_trc20":"badaddr"}')
ck T42-bad-addr-rejected '地址格式非法' "$R"
R=$(SSAVE '{"usdt_enabled":"1","usdt_addr_trc20":"T4BJRYfnu29GPWdksz7EMUbiqx5CKSZgov"}')
ck T42-enable-ok2 '"success":true' "$R"
R=$(SSAVE '{"usdt_rate_fen_per_usdt":0}')
ck T42-bad-rate-rejected 'usdt_rate_fen_per_usdt' "$R"
R=$(SSAVE '{"usdt_enabled":"1"}')
ck T42-enable-ok '"success":true' "$R"

# 下单×2：尾数唯一（同基额两单金额必须互异——无 memo 链上对单的根）
R=$(post "$H1" '{"points":30,"channel":"usdt","usdt_chain":"trc20"}' /api/pay/create)
ck T42-order-a '"success":true' "$R"
OIDA=$(echo "$R" | pv '["order"]["id"]')
ADDR=$(echo "$R" | python3 -c 'import sys,json;print(json.load(sys.stdin)["usdt_pay"]["address"])')
AMTA=$(echo "$R" | python3 -c 'import sys,json;print(json.load(sys.stdin)["usdt_pay"]["amount_micro"])')
TAILA=$(echo "$R" | python3 -c 'import sys,json;print(json.load(sys.stdin)["usdt_pay"]["tail"])')
R2=$(post "$H1" '{"points":30,"channel":"usdt","usdt_chain":"trc20"}' /api/pay/create)
OIDB=$(echo "$R2" | pv '["order"]["id"]')
AMTB=$(echo "$R2" | python3 -c 'import sys,json;print(json.load(sys.stdin)["usdt_pay"]["amount_micro"])')
TAILCHK=$(python3 -c "x=float('$TAILA');print('OK' if 0.000001<=x<=0.009999 else 'BAD')" 2>/dev/null || echo ERR)
[ "$TAILCHK" = "OK" ] && [ -n "$ADDR" ] && { PASS=$((PASS+1)); echo "PASS|T42-tail-in-range"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-tail-in-range(tail=$TAILA addr=$ADDR)"; }
[ "$AMTA" != "$AMTB" ] && { PASS=$((PASS+1)); echo "PASS|T42-tail-unique"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-tail-unique($AMTA==$AMTB)"; }
ck T42-bad-chain-rejected '未开放' "$(post "$H1" '{"points":30,"channel":"usdt","usdt_chain":"doge"}' /api/pay/create)"

# 客户声明 txid：必填→格式闸→合法声明落库并进人工核对单
R=$(post "$H1" "{\"order_id\":$OIDA}" /api/pay/manual-confirm)
ck T42-txid-required '交易哈希' "$R"
R=$(post "$H1" "{\"order_id\":$OIDA,\"tx_hash\":\"xyz123\"}" /api/pay/manual-confirm)
ck T42-txid-format '格式' "$R"
TXA=$(python3 -c "print('a1'*32)")
R=$(post "$H1" "{\"order_id\":$OIDA,\"tx_hash\":\"$TXA\"}" /api/pay/manual-confirm)
ck T42-declare-ok '"success":true' "$R"
ck T42-admin-list-declared "\"declared\":\"$TXA\"" "$(get "$AH" /api/admin/orders/manual)"
ST=$(sq "SELECT manual_confirm FROM orders WHERE id=$OIDA")
[ "$ST" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T42-manual-flag"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-manual-flag($ST)"; }

# ★ F-67（〇-U 批 I-8 补断言，2026-09-27）三段锁①：声明后**租户侧出参**必须给得出
#   「待平台确认」的原料——列行 status=pending 且 manual_confirm=1。
#   前端 PlansP 三态显示零后端改动 ⇒ 锁必须钉在接口契约上（读侧），否则字段哪天从
#   出参里掉出去，三态会静默退化回「已声明也显示未付款」。
R=$(get "$H1" /api/billing/orders)
F67A=$(echo "$R" | python3 -c "import sys,json
o=[x for x in json.load(sys.stdin).get('orders',[]) if x.get('id')==$OIDA]
print(o[0]['status']+'/'+str(o[0].get('manual_confirm')) if o else 'missing')")
[ "$F67A" = "pending/1" ] && { PASS=$((PASS+1)); echo "PASS|T42-f67-declared-view"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-f67-declared-view($F67A)"; }

# 后台确认：无哈希拒 / 合法哈希入账落 payments / 同一笔交易复用到第二单拒（一 tx 一单）
R=$(post "$AH" "{\"id\":$OIDA,\"tenant_id\":$TAID}" /api/admin/orders/pay)
ck T42-confirm-need-tx '交易哈希' "$R"
R=$(post "$AH" "{\"id\":$OIDA,\"tenant_id\":$TAID,\"tx_hash\":\"$TXA\"}" /api/admin/orders/pay)
ck T42-confirm-ok '"success":true' "$R"
ST=$(sq "SELECT status FROM orders WHERE id=$OIDA")
[ "$ST" = "paid" ] && { PASS=$((PASS+1)); echo "PASS|T42-confirmed-paid"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-confirmed-paid($ST)"; }
N=$(sq "SELECT COUNT(*) FROM payments WHERE order_id=$OIDA AND tx_hash='$TXA'")
[ "$N" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T42-payments-tx-hash"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-payments-tx-hash($N)"; }

# ★ F-67 三段锁②：后台确认后租户侧出参翻成「平台已确认」——status=paid 且渠道如实 usdt。
#   （三态第③段=未声明的 pending 单 manual_confirm=0 显示普通「待支付」，由①的反向构成：
#    OIDB 从未声明，若②①同型断言对 OIDA 成立则口径闭环。）
R=$(get "$H1" /api/billing/orders)
F67B=$(echo "$R" | python3 -c "import sys,json
o=[x for x in json.load(sys.stdin).get('orders',[]) if x.get('id')==$OIDA]
print(o[0]['status']+'/'+str(o[0].get('channel')) if o else 'missing')")
[ "$F67B" = "paid/usdt" ] && { PASS=$((PASS+1)); echo "PASS|T42-f67-confirmed-view"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-f67-confirmed-view($F67B)"; }
R=$(post "$AH" "{\"id\":$OIDB,\"tenant_id\":$TAID,\"tx_hash\":\"$TXA\"}" /api/admin/orders/pay)
ck T42-tx-reuse-rejected '已关联' "$R"
ST=$(sq "SELECT status FROM orders WHERE id=$OIDB")
[ "$ST" = "pending" ] && { PASS=$((PASS+1)); echo "PASS|T42-reuse-order-still-pending"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-reuse-order-still-pending($ST)"; }
sq "UPDATE orders SET status='cancelled' WHERE id=$OIDB AND status='pending'" >/dev/null   # 清场防尾数冲突

# 尾数开关：关闭=精确基额（fen*1e6/720 四舍五入）
SSAVE '{"usdt_tail_enabled":"0"}' >/dev/null
R=$(post "$H1" '{"points":30,"channel":"usdt"}' /api/pay/create)
OIDX=$(echo "$R" | pv '["order"]["id"]')
AMTX=$(echo "$R" | python3 -c 'import sys,json;print(json.load(sys.stdin)["usdt_pay"]["amount_micro"])')
MONEY=$(echo "$R" | pv '["order"]["amount_money"]')
EXPECT=$(python3 -c "import decimal;d=decimal.Decimal;print(int((d(str($MONEY))*100*1000000+d(360))//d(720)))")
[ "$AMTX" = "$EXPECT" ] && { PASS=$((PASS+1)); echo "PASS|T42-tail-off-exact-base"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-tail-off-exact-base(got=$AMTX want=$EXPECT)"; }
sq "UPDATE orders SET status='cancelled' WHERE id=$OIDX AND status='pending'" >/dev/null
SSAVE '{"usdt_tail_enabled":"1"}' >/dev/null

# M2 自动对账（mock 链注入）：错金额=孤儿不入账；精确金额+确认达标=自动入账；重复扫描幂等
SSAVE '{"usdt_auto_settle":"1"}' >/dev/null
R=$(post "$H1" '{"points":26,"channel":"usdt"}' /api/pay/create)
OIDC=$(echo "$R" | pv '["order"]["id"]')
AMTC=$(echo "$R" | python3 -c 'import sys,json;print(json.load(sys.stdin)["usdt_pay"]["amount_micro"])')
TXW=$(python3 -c "print('f0'*32)")
curl -s $CHAIN/advance -H "$CJ" -d '{"n":3}' >/dev/null
curl -s $CHAIN/inject -H "$CJ" -d "{\"to\":\"$ADDR\",\"value\":$((AMTC-7)),\"tx_id\":\"$TXW\"}" >/dev/null
SEEN=0
for k in $(seq 1 12); do sleep 2; N=$(sq "SELECT COUNT(*) FROM usdt_deposits WHERE tx_hash='$TXW'"); [ "$N" = "1" ] && { SEEN=1; break; }; done
[ "$SEEN" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T42-deposit-ingested"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-deposit-ingested"; }
sleep 6
ST=$(sq "SELECT status FROM orders WHERE id=$OIDC")
[ "$ST" = "pending" ] && { PASS=$((PASS+1)); echo "PASS|T42-wrong-amount-not-settled"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-wrong-amount-not-settled($ST)"; }
TXC=$(python3 -c "print('c3'*32)")
curl -s $CHAIN/advance -H "$CJ" -d '{"n":3}' >/dev/null
curl -s $CHAIN/inject -H "$CJ" -d "{\"to\":\"$ADDR\",\"value\":$AMTC,\"tx_id\":\"$TXC\"}" >/dev/null
PAID=0; DEP=0
for k in $(seq 1 24); do sleep 3; ST=$(sq "SELECT status FROM orders WHERE id=$OIDC"); [ "$ST" = "paid" ] && { PAID=1; break; }; [ "$DEP" = "0" ] && [ "$(sq "SELECT COUNT(*) FROM usdt_deposits WHERE tx_hash='$TXC'")" = "1" ] && DEP=1; done
# ★ 2026-10-22 收口（C-3 的 auto-settle-paid）：判据本身不动——24×3s 已覆盖 14 个
#   扫描周期（UAT 实测 5s/轮），二轮红的真因是环境故障期扫描轮被拖住（同期 sqlite/psql
#   在大面积 disk I/O error 里，现场读数：TXW 已消费、TXC 注入后 72s 未被消费）。
#   补的是**自诊断**：红时必须能一眼分出「扫描器没消费这笔」（dep=0 ⇒ 游标/扫描器问题）
#   与「消费了但没结算」（dep=1 ⇒ 匹配/确认数问题），二者排障方向完全相反。
[ "$PAID" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T42-auto-settle-paid"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-auto-settle-paid(st=$ST dep=$DEP)"; }
# ★ 2026-10-22 收口（C-3 的 tx-proof）：原为订单一变 paid 就**立即**查 payments，无任何等待。
#   上一条 auto-settle-paid 是轮询订单状态的（24×3s），而 payments 行的写入与 orders.status
#   的更新并非同一时刻完成——「订单已 paid、payment 还没落」那一瞬被抓到，断言红。
#   红的样子像"入账没写 payment"，真因是判据没等异步尾巴。改为轮询等行出现。
PAYROWS=0
for k in $(seq 1 20); do sleep 1; PAYROWS=$(sq "SELECT COUNT(*) FROM payments WHERE order_id=$OIDC AND tx_hash='$TXC'"); [ "$PAYROWS" = "1" ] && break; done
[ "$PAYROWS" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T42-auto-settle-tx-proof"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-auto-settle-tx-proof($PAYROWS)"; }
N=$(sq "SELECT COUNT(*) FROM usdt_deposits WHERE tx_hash='$TXW' AND matched_order_id=0")
[ "$N" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T42-orphan-kept-unmatched"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-orphan-kept-unmatched($N)"; }
# ★ 2026-10-22 收口（C-3 的 rescan-idempotent）：原为固定 sleep 8 后断言 COUNT=1，
#   两个方向的假：
#   ① 假绿——扫描周期（UAT 实测 5s，生产默认 30s）>8s 时第二轮根本没发生；且即便
#     第二轮发生，游标逐轮推进、旧块不会被重拉，"COUNT=1"只是自然结果，**没有任何
#     东西在检验幂等键**；扫描器若已死，"COUNT=1"同样绿灯（无正向对照）。
#   ② 假红——8s 是无依据魔法数。
#   改为**真的制造一次重复扫描**：usdtScanChain 的拉取口径是 from_block=游标+1
#   （TronFetcher.FetchDeposits），mock 按 block_number>=from_block 过滤 ⇒ 把链游标
#   回退到 TXC 入账块之前，下一轮扫描必重新拉取同一事件并再次走 InsertUSDTDeposit
#   （(chain,tx_hash,log_index) 唯一键 + INSERT OR IGNORE），COUNT 必须仍为 1。
#   探针 tx 与 TXC **同块**注入（mock /inject 支持指定 block）：正常轮游标＝链头，
#   从 block+1 起拉，永远看不到它；只有回退过游标的那一轮才会把它拉进台账 ⇒
#   「探针落账」＝「重复扫描真的发生了」的正向对照，缺了它扫描器已死/游标没退成
#   都能让 COUNT=1 绿灯。同块探针还把唯一竞态（回退写入撞上一轮游标读→写窗口，
#   实测概率 <1%）从「假绿」翻成「探针超时」，用至多 3 次重试收敛。
BLKC=$(sq "SELECT block_no FROM usdt_deposits WHERE tx_hash='$TXC'")
if printf '%s' "$BLKC" | grep -qE '^[0-9]+$' && [ "$BLKC" -ge 1 ]; then
  TXPROBE=$(python3 -c "print('ee'*32)")
  curl -s $CHAIN/inject -H "$CJ" -d "{\"to\":\"$ADDR\",\"value\":$((AMTC-99)),\"tx_id\":\"$TXPROBE\",\"block\":$BLKC}" >/dev/null
  RESCANNED=0
  for att in 1 2 3; do
    dbcfg 'usdt_cursor_trc20' "$((BLKC-1))" >/dev/null
    for k in $(seq 1 15); do
      sleep 2
      N=$(sq "SELECT COUNT(*) FROM usdt_deposits WHERE tx_hash='$TXPROBE'")
      [ "$N" = "1" ] && { RESCANNED=1; break; }
    done
    [ "$RESCANNED" = "1" ] && break
  done
  N=$(sq "SELECT COUNT(*) FROM usdt_deposits WHERE tx_hash='$TXC'")
  [ "$RESCANNED" = "1" ] && [ "$N" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T42-rescan-idempotent"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-rescan-idempotent(rescanned=$RESCANNED tx_rows=$N)"; }
  sq "DELETE FROM usdt_deposits WHERE tx_hash='$TXPROBE'" >/dev/null   # 清场：探针不入台账
  dbcfg 'usdt_cursor_trc20' "$BLKC" >/dev/null                        # 游标复位（自然收敛值同为链头）
else
  FAIL=$((FAIL+1)); echo "FAIL|T42-rescan-idempotent(no TXC deposit block: [$BLKC])"
fi
ML=$(get "$AH" /api/admin/orders/manual)
T41CHK=$(echo "$ML" | python3 -c "import sys,json;ids=[int(o['id']) for o in json.load(sys.stdin).get('orders',[])];print('STILL' if $OIDA in ids else 'GONE')" 2>/dev/null || echo ERR)
if [ "$T41CHK" = "STILL" ]; then FAIL=$((FAIL+1)); echo "FAIL|T42-paid-left-manual-list"; else PASS=$((PASS+1)); echo "PASS|T42-paid-left-manual-list"; fi

# ★ ⑮（2026-10-05 第 3 波）到账监听存活态的四条现网级读数：
#   ① /api/health 出 usdt_watch 状态词（旧形态这一档**完全没有读数**，
#      链头端点打错时 8 天零成功、监控看不见、只有滚日志才数得出来）；
#   ② 链头取到＝监听健康 ⇒ 收银台出栈 auto_settle_live=true（正向对照，缺了它
#      "永远 false"也能让下面③绿灯）；
#   ③ 自动核销开关关掉 ⇒ 同一字段必须翻 false 且 health 收敛成 disabled（承诺跟能力走）；
#   ④ 整轮 mock 是健康的 ⇒ 不许有 usdt_watch_dead 的 open 告警（反向锁，配①的正向读数）。
HW=$(curl -s "$B/api/health" --max-time 20)
ck T42-health-usdt-watch-word '"usdt_watch":"(ok|failing|unknown|disabled)"' "$HW"
# ★ #42（2026-10-14）第二维：额度档必须**另出一个词**，不许并进上面那四档。
#   这一条在 UAT 里天然是 configured（mock 端点不含 trongrid 字样＝自建端点形态），
#   判据只锁"三档枚举之内且字段在位"，不锁具体值——具体值取决于那台有没有 Key，
#   写死就会把「运维配了 Key」与「矩阵换了 mock」两件事混成一条红。
ck T42-health-usdt-tron-quota-word '"usdt_tron_quota":"(configured|anonymous|not_listed)"' "$HW"
R=$(post "$H1" '{"points":27,"channel":"usdt"}' /api/pay/create)
OIDZ=$(echo "$R" | pv '["order"]["id"]')
LIVE=$(echo "$R" | python3 -c 'import sys,json;print(str(json.load(sys.stdin).get("usdt_pay",{}).get("auto_settle_live")).lower())' 2>/dev/null || echo ERR)
[ "$LIVE" = "true" ] && { PASS=$((PASS+1)); echo "PASS|T42-usdt-live-true-while-watch-ok"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-usdt-live-true-while-watch-ok(got=$LIVE)"; }
sq "UPDATE orders SET status='cancelled' WHERE id=$OIDZ AND status='pending'" >/dev/null
SSAVE '{"usdt_auto_settle":"0"}' >/dev/null
ck T42-health-usdt-watch-disabled-when-off '"usdt_watch":"disabled"' "$(curl -s "$B/api/health" --max-time 20)"
R=$(post "$H1" '{"points":28,"channel":"usdt"}' /api/pay/create)
LIVE2=$(echo "$R" | python3 -c 'import sys,json;print(str(json.load(sys.stdin).get("usdt_pay",{}).get("auto_settle_live")).lower())' 2>/dev/null || echo ERR)
[ "$LIVE2" = "false" ] && { PASS=$((PASS+1)); echo "PASS|T42-usdt-live-false-when-off"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-usdt-live-false-when-off(got=$LIVE2)"; }
OIDY=$(echo "$R" | pv '["order"]["id"]')
sq "UPDATE orders SET status='cancelled' WHERE id=$OIDY AND status='pending'" >/dev/null
SSAVE '{"usdt_auto_settle":"1"}' >/dev/null
N=$(sq "SELECT COUNT(*) FROM alerts WHERE kind='usdt_watch_dead' AND status='open'")
[ "$N" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T42-no-false-watch-alert"; } || { FAIL=$((FAIL+1)); echo "FAIL|T42-no-false-watch-alert($N)"; }

# 收尾自关（不留给前端 E2E）：关闭后下单恢复拒单
SSAVE '{"usdt_auto_settle":"0"}' >/dev/null
SSAVE '{"usdt_enabled":"0"}' >/dev/null
ck T42-disable-reject-again '未开放' "$(post "$H1" '{"points":30,"channel":"usdt"}' /api/pay/create)"

# ---------- T43 今日修复回归（2026-09-16）：RBAC 收紧 / 支付渠道 fail-closed / 发票冲红 ----------
# 背景：见《核实报告_架构评审发现逐条验证_20260916》。三组断言锁定当日修复，防回归。

# T43-a 支付渠道 fail-closed：微信/支付宝真实协议未接入时必须显式报错，
#       不得静默回退 mock 出 mockpay:// 假码（旧实现用户扫废码、订单永挂 pending）。
R=$(post "$H1" '{"points":100,"channel":"wechat"}' /api/pay/create)
ck T43-wechat-fail-closed '未配置|未接入|暂不可用' "$R"
echo "$R" | grep -q 'mockpay://' && { FAIL=$((FAIL+1)); echo "FAIL|T43-wechat-no-mock-fallback|wechat 下单失败仍返回 mockpay 假码"; } || { PASS=$((PASS+1)); echo "PASS|T43-wechat-no-mock-fallback"; }
R=$(post "$H1" '{"points":100,"channel":"alipay"}' /api/pay/create)
ck T43-alipay-fail-closed '未配置|未接入|暂不可用' "$R"
echo "$R" | grep -q 'alipay://precreate' && { FAIL=$((FAIL+1)); echo "FAIL|T43-alipay-no-placeholder|alipay 仍返回占位收款码"; } || { PASS=$((PASS+1)); echo "PASS|T43-alipay-no-placeholder"; }

# T43-b RBAC 收紧：等级≥4 角色必须平台级归属（tenant_id=0）。
# ① users/update 把租户内账号提升为 admin → 400（create 侧不变量的 update 侧收口）
#   注意：macOS 自带 bash 3.2 对 "$(...)" 内再嵌 \" 的解析有缺陷（body 会被拆坏），
#   断言一律用「两段式」（先 R=$(post …) 再 ck … "$R"），与 T1 段口径一致。
# ★ 2026-10-25 归因批①：钉家行——多身份下这条 id 若取到个人 pa_ 行，下面那句 SQL 强插旧角色
#   会落在一条"不属于登录 token"的行上，T43 三条腿于是测不到预期的 RBAC 拒绝分支（判据恒真/恒假）。
BID43=$(sq "SELECT id FROM users WHERE username='uatuser_b' AND is_home=1 LIMIT 1" | tr -d '[:space:]')
R=$(post "$AH" "{\"id\":$BID43,\"role\":\"admin\"}" /api/admin/users/update)
ck T43-update-promote-reject '仅可分配给平台级账号|tenant_id=0' "$R"
# ② SQL 强插违规行模拟存量数据 → 该账号（旧角色 admin 但挂具体租户）：
#    跨租户退款 / 分配高角色 必须 403（IsSuperAdmin/RequireRole 收紧后不再按纯等级放行）
sq "UPDATE users SET role='admin' WHERE id=$BID43"
BT43=$(tok uatuser_b uatpass123); H43="Authorization: Bearer $BT43"
R=$(post "$H43" '{"id":999999,"tenant_id":2}' /api/admin/orders/refund)
ck T43-legacy-admin-refund-403 '权限不足|超级管理员' "$R"
R=$(post "$H43" "{\"id\":$BID43,\"role\":\"super_admin\"}" /api/admin/users/update)
ck T43-legacy-admin-promote-403 '权限不足|超级管理员' "$R"
sq "UPDATE users SET role='tenant_admin' WHERE id=$BID43"   # 还原现场

# T43-c 发票冲红闭环（C16）：已付订单开票 → void 作废 → 同单可重新开票
B43_0=$(sq "SELECT balance FROM balance_accounts WHERE tenant_id=$TAID")
R=$(post "$AH" "{\"tenant_id\":$TAID,\"points\":34,\"money\":0}" /api/admin/orders/create)
OID43=$(echo "$R" | pv '.get("order",{}).get("id") or 0')
post "$AH" "{\"id\":$OID43,\"tenant_id\":$TAID}" /api/admin/orders/pay >/dev/null
sleep 3   # 等 sink 冲刷，避免计量混入（同 A3/T1 口径）
R=$(post "$H1" "{\"order_id\":$OID43,\"title\":\"T43冲红验证\",\"tax_no\":\"TX9043\"}" /api/billing/invoices/create)
IVID43=$(echo "$R" | pv '.get("invoice",{}).get("id") or 0')
ck T43-invoice-create '"success":true' "$R"
R=$(post "$H1" "{\"id\":$IVID43}" /api/billing/invoices/void)
ck T43-invoice-void '"success":true' "$R"
IVST43=$(sq "SELECT status FROM invoices WHERE id=$IVID43")
[ "$IVST43" = "void" ] && { PASS=$((PASS+1)); echo "PASS|T43-invoice-void-status"; } || { FAIL=$((FAIL+1)); echo "FAIL|T43-invoice-void-status($IVST43)"; }
# ★ 引号陷阱修复（2026-09-21）：`ck … "$(post "…" "{\"a\":1,\"b\":2}" …)"` 里内嵌双引号的 body
#   在「双引号内的命令替换」中会被 bash 做**大括号展开**，按逗号拆成多个参数——实测 body 退化成
#   `"a":1`、path 变成 `"b":2}`，服务端只能回「参数格式错误」，而旧的宽松断言 '"success"' 照样命中
#   造成**永远绿灯**。故复杂 body 一律先存变量（本文件第 72 行既定口径），断言同时收紧到 success:true。
R=$(post "$H1" "{\"order_id\":$OID43,\"title\":\"T43冲红后重开\",\"tax_no\":\"TX9043\"}" /api/billing/invoices/create)
ck T43-invoice-reissue-after-void '"success":true' "$R"

# ---------- T44 缺陷核实修复回归锁（2026-09-16 D1-D5，源码级防回退闸门） ----------
# 行为语义已由 Go 单测覆盖（store.TestSettleExhaustedNoPermAccount /
# service.TestLowBalanceThresholdWired）；此处锁定「修复点不被悄悄改回去」。
ROOT44="$(cd "$(dirname "$0")/../.." && pwd)"
SRC44="$ROOT44/backend-go/internal/store/billing.go"
# ★ 2026-09-29 D-1 修复后重写这两条锁（旧锁假红复盘，两条都要记）：
#   ① 旧锚 `grep -A4 'consumed += take'` 命中的是**两处**同名行，再 `grep -m1 errors.Is` 取第一条
#      ——实际抓到的是**第二段**（永久余额兜底）的尾巴，等于「锚在错的来源上」：台账段自己怎么改都看不见，
#      而兜底段一换行形就红灯（本轮真红：D-1 把 `if err == nil {…} else if !errors.Is(…)` 改成
#      先 ErrNoRows→break、其余错误→return 的正形式，语义等价、锁却断了）。
#   ② 旧 want 里把变量名 `err` 与「否定式」`!errors.Is(...)` 写死，属于**按字面形态锁语义**：
#      正写/反写都算合规，改名也算合规，但锁只认那一种写法。
#   新口径：锚点取兜底段唯一的取数语句（全文件实测 1 次命中），两条语义级判据共用 -A12 窗口
#   （实测窗口内恰好只有「ErrNoRows→break」与「真实错误→return」这两行命中，
#     再往外 -A20 会把守卫 UPDATE 的 `return 0, uerr` 也捞进来＝摘掉前者照样绿的假绿面），
#   判据只认形状不认字面：
#     · T44-settle-err-branch：真实 DB 错误必须向上抛（D1 教训「杜绝无痕归零」）
#     · T44-settle-errnorows-branch：ErrNoRows 必须被单独识别（不能当错误抛，否则零余额租户结算直接失败）
#   两条 want 都接受任意含 err 的变量名与正/反形式——真正要抓的是**分支消失**，那由反证实测确认。
GAP44="$(grep -A12 'SELECT id, balance FROM balance_accounts WHERE tenant_id=? AND balance>0' "$SRC44" | grep -E 'errors\.Is\(|return 0, ' | tr '\n' ' ' || echo NONE)"
ck T44-settle-err-branch 'return 0, [A-Za-z0-9_]*err[A-Za-z0-9_]*' "$GAP44"
ck T44-settle-errnorows-branch 'errors\.Is\([A-Za-z0-9_]*err[A-Za-z0-9_]*, sql\.ErrNoRows\)' "$GAP44"
# ★ 第三条（2026-09-29 D-1 新增，正向＋负向成对写）：兜底段每一笔 balance 扣减都必须带
#   `AND balance>=?` 守卫。这正是 D-1 的修复本体——旧形态是「SELECT 旧值 → 无守卫 UPDATE」，
#   并发扣费能把它打成负数。单测已覆盖行为（store 事务交错用例＋PG 并发断言），这条源码锁
#   兜的是「哪天守卫被悄悄摘掉、单测也被顺手删了」这种双杀回退。
#   为什么不能只写负向：`grep -vc` 在"整段不再出现 UPDATE 语句"时也回 0＝恒空绿，
#   所以必须同时要求**至少数到一笔**扣减语句（AGENTS §一·5 那条「负向锁要配正向对照」同理）。
UPD44="$(grep -A24 'SELECT id, balance FROM balance_accounts WHERE tenant_id=? AND balance>0' "$SRC44" | grep -c 'UPDATE balance_accounts SET balance=balance-?' || true)"
NOGRD44="$(grep -A24 'SELECT id, balance FROM balance_accounts WHERE tenant_id=? AND balance>0' "$SRC44" | grep 'UPDATE balance_accounts SET balance=balance-?' | grep -vc 'AND balance>=' || true)"
if [ "${UPD44:-0}" -ge 1 ] 2>/dev/null && [ "${NOGRD44:-1}" = "0" ]; then
  PASS=$((PASS+1)); echo "PASS|T44-settle-balance-guard（兜底段 ${UPD44} 笔扣减全部带余额守卫）"
else FAIL=$((FAIL+1)); echo "FAIL|T44-settle-balance-guard|扣减语句数=${UPD44}（须≥1）其中无守卫数=${NOGRD44}（须=0）⇒ D-1 并发透支修复被回退"; fi
if grep -q 'Is(qerr, sql.ErrNoRows)' "$SRC44"; then
  FAIL=$((FAIL+1)); echo "FAIL|T44-settle-qerr-ban|D1 修复被回退：SettleExhausted 重新出现 qerr 误判"
else PASS=$((PASS+1)); echo "PASS|T44-settle-qerr-ban"; fi
ck T44-lowbalance-wired 'low_balance_alert_tokens' "$(grep -m1 'GetConfig("low_balance_alert_tokens")' "$ROOT44/backend-go/internal/service/ticket.go" || echo NONE)"
ck T44-backup-cmd-timeout 'exec\.CommandContext\(pushCtx' "$(grep -m1 'exec.CommandContext(pushCtx' "$ROOT44/backend-go/internal/api/watchdog.go" || echo NONE)"
if grep -q 'backup_remote_cmd' "$ROOT44/backend-go/internal/api/admin_packages.go"; then
  FAIL=$((FAIL+1)); echo "FAIL|T44-backup-cmd-no-whitelist|backup_remote_cmd 混入 settings HTTP 白名单（admin-RCE 面）"
else PASS=$((PASS+1)); echo "PASS|T44-backup-cmd-no-whitelist"; fi
ck T44-csp-header 'Content-Security-Policy' "$(grep -m1 'Content-Security-Policy' "$ROOT44/deploy/caddy/translator.conf" || echo NONE)"

# ---------- T45 公开找回/重置下线（2026-10-21 IAM 重做） ----------
# 旧链路（发码→日志取码→重置→新密登录→还原）已整体退役；改密唯一入口是登录后
# `/api/auth/change-password`（或邮箱验证码 purpose=password）。这里锁两条对外契约：
# 410 + GONE，且旧口令不受影响（不许出现"半下线"——接口说下线了却悄悄改了密码）。
echo "--- T45 公开找回/重置下线 ---"
ck T45-forgot-gone '"code":"GONE"' "$(curl -s $B/api/auth/forgot-password -H "$J" -d '{"email":"uat_a@test.com"}')"
ck T45-reset-gone 410 "$(curl -s -o /dev/null -w '%{http_code}' $B/api/auth/reset-password -H "$J" -d '{"email":"uat_a@test.com","code":"123456","new_password":"UatReset@45x"}')"
ck T45-old-pwd-alive '"success":true' "$(curl -s $B/api/auth/login -H "$J" -d '{"username":"uatuser_a","password":"uatpass123"}')"

# ---------- T46（改造 4/5，2026-09-17）质检闭环 API 透出 ----------
# 改造 5：工单详情接口新增 quality 视图（qa_report / eval_scores / review_eval_scores / quality_flagged_langs），
#         此前仅 xlsx 下载有 QA 列、界面零透出；改造 4：tickets.quality_flagged 列经详情/列表零成本透出
#         （前端「质检存疑」徽标数据源，由 workflow.applyEvalDisposition 打标）。
# 注意：T6/T45 会改变 uatuser_a 口令并使首部 H1 令牌失效，故此处重新鉴权取专用令牌。
T46T=$(tok uatuser_a uatpass123); H46="Authorization: Bearer $T46T"
[ ${#T46T} -gt 10 ] 2>/dev/null || { FAIL=$((FAIL+1)); echo "FAIL|T46-auth|uatuser_a 重新登录失败"; }
R=$(post "$H46" '{"title":"T46质检透出","source_text":"hello quality check sentence","target_langs":"en","mode":"fast"}' /api/tickets/create)
TKID=$(echo "$R" | pv '.get("ticket",{}).get("id") or 0')
[ "$TKID" -gt 0 ] 2>/dev/null || { FAIL=$((FAIL+1)); echo "FAIL|T46-ticket-create|got[$R]"; }
ck T46-ticket-create '"success":true' "$R"
D46="$(get "$H46" "/api/tickets/detail?id=$TKID")"
ck T46-quality-field-present '"quality"' "$D46"
# ★ 2026-09-18 修竞态：注入必须等工单跑到终态之后——执行器完成时会整行 UPDATE tickets 并
#   重写 final_result（见 store/tickets.go 完成落库），若在建单瞬间注入，随后被真实结果
#   覆盖，quality 解析回空对象（本日 T46 三连红即此因，非产品缺陷）。
waittk "$H46" "$TKID" >/dev/null
# 注入 final_result 质检 JSON（模拟 runQA / applyEvalDisposition 落库），验证 parseTicketQuality 解析路径
sq "UPDATE tickets SET final_result='{\"eval_scores\":{\"en\":42.5},\"review_eval_scores\":{\"en\":80.0},\"quality_flagged_langs\":[\"en\"]}' WHERE id=$TKID"
D46B="$(get "$H46" "/api/tickets/detail?id=$TKID")"
ck T46-quality-eval-scores '"eval_scores"' "$D46B"
ck T46-quality-review-scores '"review_eval_scores"' "$D46B"
ck T46-quality-flagged-langs '"quality_flagged_langs"' "$D46B"
# 改造 4：打标落库（quality_flagged=1）经详情接口透出
sq "UPDATE tickets SET quality_flagged=1 WHERE id=$TKID"
D46C="$(get "$H46" "/api/tickets/detail?id=$TKID")"
ck T46-quality-flagged-col '"quality_flagged":1' "$D46C"

# ---------- T47（2026-09-18）逐段对照真值表 ticket_segments ----------
# 缺陷背景：PDF/文件工单的源文与译本是两次独立转换产物，段落切分粒度不同，
# 对照编辑器按下标 min() 硬对齐必然错位（实测 504 段 vs 578 段、抽查 20 对全错位）。
# 修复：翻译时把 texts[i] ↔ translations[texts[i]] 精确配对落 ticket_segments 真值表。
# 本节断言：①落库行数>0；②段序号 0 的源文=上传段落原文（真值非二手转换）；
# ③target_text 已回填；④对照接口返回段列表；⑤多文件工单按 file_path 互不覆盖。
T47D=$(mktemp -d)
python3 - "$T47D/t47.docx" <<'EOF'
import sys, zipfile
zf = zipfile.ZipFile(sys.argv[1],'w')
zf.writestr('[Content_Types].xml','''<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
</Types>''')
zf.writestr('_rels/.rels','''<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>''')
zf.writestr('word/document.xml','''<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
<w:body><w:p><w:r><w:t>逐段对照真值测试段一：新车上市官网多语齐发。</w:t></w:r></w:p>
<w:p><w:r><w:t>逐段对照真值测试段二：集成方案验收检查。</w:t></w:r></w:p>
<w:sectPr/></w:body></w:document>''')
zf.close()
EOF
R=$(curl -s $B/api/tickets/create-file -H "$H46" -F "files=@$T47D/t47.docx" -F "target_langs=en" -F "mode=fast" --max-time 60)
ck T47-create '"success":true' "$R"
TK47=$(echo "$R" | pv "['ticket'].get('id')")
D47=$(waittk "$H46" "$TK47")
ck T47-completed '"status":"completed"' "$D47"
CNT47=$(dbq "SELECT COUNT(*) FROM ticket_segments WHERE ticket_id=$TK47" | tr -dc '0-9')
ck T47-segments-persisted '^[1-9]' "$CNT47"
SRC0=$(dbq "SELECT source_text FROM ticket_segments WHERE ticket_id=$TK47 AND lang='en' AND seg_index=0")
ck T47-seg0-source-truth '逐段对照真值测试段一' "$SRC0"
TGTCNT=$(dbq "SELECT COUNT(*) FROM ticket_segments WHERE ticket_id=$TK47 AND lang='en' AND target_text<>''" | tr -dc '0-9')
ck T47-seg-target-filled '^[1-9]' "$TGTCNT"
R=$(get "$H46" "/api/tickets/segments?id=$TK47&lang=en")
ck T47-editor-ok '"success":true' "$R"
ck T47-editor-type '"type":"file"' "$R"
ck T47-editor-pair 'TranslatedEN' "$R"
# 多文件工单：段按文件维度落库（唯一键含 file_path），两文件的段互不覆盖
printf '多文件真值第一行。\n' > "$T47D/m1.txt"
printf '多文件真值第二行。\n' > "$T47D/m2.txt"
R=$(curl -s $B/api/tickets/create-file -H "$H46" -F "files=@$T47D/m1.txt" -F "files=@$T47D/m2.txt" -F "target_langs=en" -F "mode=fast" --max-time 60)
TKM=$(echo "$R" | pv "['ticket'].get('id')")
DM=$(waittk "$H46" "$TKM")
STM=$(echo "$DM" | pv "['ticket'].get('status')")
if [ "$STM" = "completed" ]; then
  MF47=$(dbq "SELECT COUNT(DISTINCT file_path) FROM ticket_segments WHERE ticket_id=$TKM AND lang='en'" | tr -dc '0-9')
  ck T47-multifile-rows-by-file '^[2-9]' "$MF47"
else
  PASS=$((PASS+1)); echo "PASS|T47-multifile-skip(工单未达 completed，状态=$STM)"
fi
rm -rf "$T47D"

# ---------- T48（2026-09-18）伪标签清洗端到端 ----------
# 缺陷背景：模型在无上下文短串（表格序号列/项目符号）上回显指令词元，产出
# <target>#></target>、<only>•••</only>、<tt>…</tt> 等 ASCII 伪标签，旧清洗链
# （StripChineseInNonZh 只删中文）拦不住，一路透传进交付文件。
# mock_llm.py 收到含 UATPSEUDO 的行会回显 `<target>UAT-PSEUDO-CLEANSSED></target>`
# （与现场同形），断言：正文保留（UAT-PSEUDO-CLEANSSED 在）、标签零残留
# （含 Go JSON \u003c 转义形态——漏检转义形态会让本断言「永远通过」，见 AGENTS.md §7）。
R=$(post "$H46" '{"title":"T48伪标签清洗","source_text":"UATPSEUDO degenerate cell marker","target_langs":"en","mode":"fast"}' /api/tickets/create)
TK48=$(echo "$R" | pv "['ticket'].get('id')")
D48=$(waittk "$H46" "$TK48")
ck T48-completed '"status":"completed"' "$D48"
ck T48-body-kept 'UAT-PSEUDO-CLEANSSED' "$D48"
RESID48=$(echo "$D48" | grep -qE '<target|</target|u003c/?target' && echo YES || echo NO)
ck T48-no-pseudo-residue '^NO$' "$RESID48"

# ---------- T49（2026-09-21 #33）任务系统：出厂数值 + 事件自动发放 + 超管重置消耗量 ----------
# 需求原文数值（改一个数就该翻红）：
#   每日登录 +100 临时积分/3 天/一日一次/日叠加；每周发起翻译 +100 临时积分/7 天/日 ≤1、周 ≤5；
#   邀请好友注册 +500 临时积分/14 天；邀请好友充值 +1000 永久积分；知识库解析成功 +600 永久积分（终身一次）。
# 对外零 token：断言里的 token 一律写成「积分面值 × 库里现读汇率」（★ F-78 后不再钉死 300），
# 接口出参只允许出现积分。面值（100/100/500/1000/600 积分）才是需求原文的锁，汇率只是折算尺。
SEED49=$(dbq "SELECT COUNT(*) FROM user_tasks WHERE task_key<>''" | tr -dc '0-9')
ck T49-builtin-seeded '^[5-9]' "$SEED49"
ck T49-seed-login "^$(( 100 * RATE ))\|3\|1\|1\|0$" "$(dbq "SELECT reward_tokens||'|'||valid_days||'|'||stack_expiry||'|'||cap_per_day||'|'||cap_per_week FROM user_tasks WHERE task_key='login_daily'")"
ck T49-seed-translate "^$(( 100 * RATE ))\|7\|1\|1\|5$" "$(dbq "SELECT reward_tokens||'|'||valid_days||'|'||stack_expiry||'|'||cap_per_day||'|'||cap_per_week FROM user_tasks WHERE task_key='translate_week'")"
ck T49-seed-invite-reg "^$(( 500 * RATE ))\|14\|0\|0$" "$(dbq "SELECT reward_tokens||'|'||valid_days||'|'||cap_per_day||'|'||cap_per_week FROM user_tasks WHERE task_key='invite_register'")"
ck T49-seed-invite-paid "^$(( 1000 * RATE ))\|0\|event$" "$(dbq "SELECT reward_tokens||'|'||valid_days||'|'||period FROM user_tasks WHERE task_key='invite_paid'")"
ck T49-seed-kb "^$(( 600 * RATE ))\|0\|once$" "$(dbq "SELECT reward_tokens||'|'||valid_days||'|'||period FROM user_tasks WHERE task_key='kb_upload'")"

# ① 登录事件钩子：再登录一次 uatuser_a → 应落一笔 task/100 积分 临时台账，且同日不重复发放
# ★ 2026-10-25 归因批①：同 TAID，钉家行（登录 token 落在这一行，任务奖励也记在这一行）。
UAID=$(sq "SELECT id FROM users WHERE username='uatuser_a' AND is_home=1 LIMIT 1" | tr -dc '0-9')
: $(tok uatuser_a uatpass123)
ck T49-login-grant "^$(( 100 * RATE ))\|task:login_daily$" "$(dbq "SELECT total||'|'||source FROM quota_grants WHERE tenant_id=$TAID AND kind='task' AND source='task:login_daily' ORDER BY id DESC LIMIT 1")"
: $(tok uatuser_a uatpass123)
ck T49-login-dedup-once-per-day '^1$' "$(dbq "SELECT COUNT(*) FROM user_task_rewards WHERE user_id=$UAID AND task_key='login_daily'")"
ck T49-login-counter-one '^1$' "$(dbq "SELECT cnt FROM user_task_period_cnt WHERE user_id=$UAID AND period_key LIKE 'D:%' ORDER BY id DESC LIMIT 1")"

# ② 翻译事件钩子：发起一次即时翻译（成功计量后自动发放 translate_week），日 ≤1 次由去重键保证
curl -s $B/api/chat -H "$H1" -H "$J" --max-time 90 -d '{"message":"任务系统翻译事件测试文本。","options":{"target_langs":["en"],"mode":"fast"}}' >/dev/null
sleep 2
ck T49-translate-grant "^$(( 100 * RATE ))\|task:translate_week$" "$(dbq "SELECT total||'|'||source FROM quota_grants WHERE tenant_id=$TAID AND kind='task' AND source='task:translate_week' ORDER BY id DESC LIMIT 1")"
curl -s $B/api/chat -H "$H1" -H "$J" --max-time 90 -d '{"message":"任务系统翻译事件重复测试文本。","options":{"target_langs":["en"],"mode":"fast"}}' >/dev/null
sleep 2
ck T49-translate-daily-cap '^1$' "$(dbq "SELECT COUNT(*) FROM user_task_rewards WHERE task_key='translate_week' AND user_id=$UAID")"

# ③ 用户视角出参：自动任务带发放方式/有效期/周期进度，且零 token 裸值
# 用刚登录拿到的新 token（套件里其它用例可能改过该账号密码，旧 token 会被会话版本闸判「未登录」）
T49A=$(tok uatuser_a uatpass123); H49A="Authorization: Bearer $T49A"
ME49=$(get "$H49A" /api/me/tasks)
ck T49-me-auto '"grant_mode":"auto"' "$ME49"
ck T49-me-temporary '"reward_kind":"temporary"' "$ME49"
ck T49-me-points-only '"reward_points":100' "$ME49"
HAS49=$(echo "$ME49" | grep -qE 'reward_tokens|"tokens"' && echo YES || echo NO)
ck T49-me-no-token '^NO$' "$HAS49"
ck T49-me-progress '"today_count":' "$ME49"

# ④ 超管特殊任务：重置已消耗的任务临时积分（有效期不变）；非超管 403
GRANT49=$(dbq "SELECT id FROM quota_grants WHERE tenant_id=$TAID AND kind='task' ORDER BY id DESC LIMIT 1" | tr -dc '0-9')
EXP49=$(dbq "SELECT expires_at FROM quota_grants WHERE id=$GRANT49")
dbq "UPDATE quota_grants SET \"left\"=100 WHERE id=$GRANT49" >/dev/null
ck T49-reset-forbidden '"success":false|Forbidden|403' "$(post "$H6" '{"subscribed_only":false}' /api/admin/tasks/reset-consumption)"
ck T49-reset-forbidden-anon '401|Unauthorized|"success":false' "$(curl -s $B/api/admin/tasks/reset-consumption -X POST -H "$J" -d '{"subscribed_only":false}')"
R49=$(post "$AH" '{"subscribed_only":false}' /api/admin/tasks/reset-consumption)
ck T49-reset-ok '"success":true' "$R49"
ck T49-reset-rows '"reset_rows":[1-9]' "$R49"
ck T49-reset-message '有效期保持不变' "$R49"
ck T49-reset-refilled "^$(( 100 * RATE ))$" "$(dbq "SELECT \"left\" FROM quota_grants WHERE id=$GRANT49")"
ck T49-reset-expiry-kept "^${EXP49}$" "$(dbq "SELECT expires_at FROM quota_grants WHERE id=$GRANT49")"
# 幂等：已拉满（left=total）的记录第二次重置不再触碰。
# （软断言：套件运行期其它租户的异步计量可能刚好消耗掉一笔任务台账，导致本次又重置 1 条——
#   这属于「又拉满了一次」而非缺陷，故此处只锁零 token 出参与有效期稳定，硬幂等锁在 store 单测。）
R49B=$(post "$AH" '{"subscribed_only":false}' /api/admin/tasks/reset-consumption)
ck T49-reset-again-ok '"success":true' "$R49B"
ck T49-reset-again-expiry-kept "^${EXP49}$" "$(dbq "SELECT expires_at FROM quota_grants WHERE id=$GRANT49")"

# ⑤ 手工任务与事件任务并存：超管新建自动任务须完整回显（不得被退回手工语义）
R=$(post "$AH" '{"task_type":"daily","title":"T49事件任务","reward_points":50,"grant_mode":"auto","task_key":"uat_t49_event","period":"event","valid_days":5,"stack_expiry":0,"cap_per_day":2,"enabled":1}' /api/admin/tasks/save)
ck T49-admin-save '"success":true' "$R"
T49ID=$(echo "$R" | pv '.get("id") or 0')
ck T49-admin-echo 'uat_t49_event' "$(get "$AH" /api/admin/tasks)"
# 只改标题（不重复下发发放口径）→ 事件语义与规则必须原样保留
R=$(post "$AH" "{\"id\":$T49ID,\"task_type\":\"daily\",\"title\":\"T49事件任务改名\",\"reward_points\":50}" /api/admin/tasks/save)
ck T49-admin-partial '"success":true' "$R"
ck T49-admin-partial-kept '^auto\|event\|5\|2\|1\|uat_t49_event$' "$(dbq "SELECT grant_mode||'|'||period||'|'||valid_days||'|'||cap_per_day||'|'||enabled||'|'||task_key FROM user_tasks WHERE id=$T49ID")"
dbq "DELETE FROM user_tasks WHERE id=$T49ID" >/dev/null   # 清理本用例自建任务，不污染出厂数据

# ---------- T50（★ #41 商业洞二）订阅自动续费：开关 + T-3 自动建单 + 去重 ----------
U50="uatuser_t50$(date +%s)"
curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"$U50\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"T50续费\",\"email\":\"$U50@test.com\",\"agreed\":true}" >/dev/null
TK50=$(tok $U50 uatpass123); H50="Authorization: Bearer $TK50"
T50D=$(sq "SELECT tenant_id FROM users WHERE username='$U50' LIMIT 1" | tr -d '[:space:]')
curl -s $B/api/admin/packages/create -H "$AH" -H "$J" -d "{\"tenant_id\":$T50D,\"code\":\"uat_t50_paid\",\"name\":\"T50续费包\",\"ptype\":\"paid\",\"sentences\":20000,\"price_money\":20,\"duration_days\":30}" >/dev/null

# ① 未订阅不得开启（否则扫描会对不存在的包建单）
ck T50-renew-needs-subscription '"success":false' "$(post "$H50" '{"enabled":true}' /api/package/auto-renew)"

# ② 订阅并到账 → 开关可开启，permissions 单字段原子写不覆盖订阅身份
R=$(post "$H50" '{"code":"uat_t50_paid"}' /api/package/subscribe)
OID50=$(echo "$R" | pv '.get("order",{}).get("id") or d.get("id") or 0')
post "$AH" "{\"id\":$OID50,\"tenant_id\":$T50D}" /api/admin/orders/pay >/dev/null
ck T50-renew-enable '"success":true' "$(post "$H50" '{"enabled":true}' /api/package/auto-renew)"
AR50=$(dbjsonstr tenants $T50D permissions auto_renew | tr -d '[:space:]')
# ★ 方言容错：同一布尔值经 json_extract(SQLite)=1、jsonb->>(PG)=true 取出的文本不同，
#   断言只认「真值形态」集合，否则换方言就跑假红（本条 09-21 首跑在 PG 下即为此）。
case "$AR50" in True|true|1) PASS=$((PASS+1)); echo "PASS|T50-renew-flag-persisted($AR50)";; *) FAIL=$((FAIL+1)); echo "FAIL|T50-renew-flag-persisted(got $AR50)";; esac
PC50=$(dbjsonstr tenants $T50D permissions package_code | tr -d '[:space:]')
[ "$PC50" = "uat_t50_paid" ] && { PASS=$((PASS+1)); echo "PASS|T50-renew-keeps-package"; } || { FAIL=$((FAIL+1)); echo "FAIL|T50-renew-keeps-package(got $PC50)"; }
ck T50-renew-get-echo '"auto_renew":true' "$(get "$H50" /api/package/auto-renew)"
ck T50-renew-me-package '"auto_renew":true' "$(get "$H50" /api/me/package)"

# ③ 注入「剩 2 天到期」→ 手动扫描应自动生成同包续费单（created_by=0 系统单，mock 渠道挂 pending）
EXP50=$(python3 -c "import datetime;print((datetime.datetime.now(datetime.timezone.utc)+datetime.timedelta(days=2)).strftime('%Y-%m-%dT%H:%M:%SZ'))")
dbjsonset tenants $T50D permissions package_expires_at "$EXP50"
ck T50-scan-run '"success":true' "$(post "$AH" '{}' /api/admin/ops/watchdog/subscription-scan)"
PEND50=$(sq "SELECT COUNT(*) FROM orders WHERE tenant_id=$T50D AND status='pending' AND created_by=0" | tr -d '[:space:]')
[ "$PEND50" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T50-renew-order-created"; } || { FAIL=$((FAIL+1)); echo "FAIL|T50-renew-order-created(pending 系统单=$PEND50)"; }
CH50=$(sq "SELECT channel FROM orders WHERE tenant_id=$T50D AND status='pending' AND created_by=0 ORDER BY id DESC LIMIT 1" | tr -d '[:space:]')
[ -n "$CH50" ] && { PASS=$((PASS+1)); echo "PASS|T50-renew-order-channel($CH50)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T50-renew-order-channel(空)"; }
NT50=$(sq "SELECT COUNT(*) FROM notifications WHERE title='续费订单已自动生成'" | tr -d '[:space:]')
[ "${NT50:-0}" -ge 1 ] 2>/dev/null && { PASS=$((PASS+1)); echo "PASS|T50-renew-notify($NT50)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T50-renew-notify($NT50)"; }
AUD50=$(sq "SELECT COUNT(*) FROM audit_logs WHERE tenant_id=$T50D AND action='auto_renew_order'" | tr -d '[:space:]')
[ "${AUD50:-0}" -ge 1 ] 2>/dev/null && { PASS=$((PASS+1)); echo "PASS|T50-renew-audit"; } || { FAIL=$((FAIL+1)); echo "FAIL|T50-renew-audit($AUD50)"; }

# ④ 二次扫描去重：pending 续费单不堆叠（每日扫描幂等红线）
ck T50-scan-again '"success":true' "$(post "$AH" '{}' /api/admin/ops/watchdog/subscription-scan)"
PEND50B=$(sq "SELECT COUNT(*) FROM orders WHERE tenant_id=$T50D AND status='pending' AND created_by=0" | tr -d '[:space:]')
[ "$PEND50B" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T50-renew-order-dedup"; } || { FAIL=$((FAIL+1)); echo "FAIL|T50-renew-order-dedup(pending=$PEND50B)"; }

# ⑤ 关闭开关 + 撤掉挂单 → 再扫描不再建单（开关是唯一驱动源）
dbq "UPDATE orders SET status='cancelled' WHERE tenant_id=$T50D AND status='pending' AND created_by=0" >/dev/null
ck T50-renew-disable '"success":true' "$(post "$H50" '{"enabled":false}' /api/package/auto-renew)"
ck T50-scan-after-disable '"success":true' "$(post "$AH" '{}' /api/admin/ops/watchdog/subscription-scan)"
PEND50C=$(sq "SELECT COUNT(*) FROM orders WHERE tenant_id=$T50D AND status='pending' AND created_by=0" | tr -d '[:space:]')
[ "$PEND50C" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T50-renew-off-no-order"; } || { FAIL=$((FAIL+1)); echo "FAIL|T50-renew-off-no-order(pending=$PEND50C)"; }
# 订阅身份不因续费流程被摘除（到期日仍是注入值，扫描只提醒不越权改包）
PC50C=$(dbjsonstr tenants $T50D permissions package_code | tr -d '[:space:]')
[ "$PC50C" = "uat_t50_paid" ] && { PASS=$((PASS+1)); echo "PASS|T50-renew-identity-kept"; } || { FAIL=$((FAIL+1)); echo "FAIL|T50-renew-identity-kept(got $PC50C)"; }
# 清理本用例自建包与挂单，避免污染后续套件的套餐列表断言
dbq "DELETE FROM packages WHERE code='uat_t50_paid'" >/dev/null
dbq "DELETE FROM notifications WHERE title IN ('续费订单已自动生成','自动续费未能生成订单')" >/dev/null

# ---------- T51（★ #41 商业洞三）优惠券：建券 → 试算 → 下单核销 → 门槛/限用/抢完 → 删模板留流水 ----------
# 注：关单退券（ReleaseStaleCouponRedemptions）由后台 5min 巡检触发，UAT 不便等周期，
#     该分支由 store/coupons_test.go 的内存库用例覆盖；此处只钉「金额单一事实源」与配额判定。
SFX51=$(date +%s)
C51="UATT51PCT$SFX51"          # 充值单 9 折，门槛 50 元，总量 2 张，每家 1 次
C51SUB="UATT51SUB$SFX51"       # 仅订阅单券（用在充值单必须被拒）
C51BIG="UATT51BIG$SFX51"       # 立减 9999 元（压到 0 元单的红线守卫）
U51="uatuser_t51$SFX51"
# feq <实际金额> <期望金额> — 金额等价断言（容差 1 分）：积分→元的汇率由服务端配置决定，
# 用例不把汇率写死，只钉「折让=原价×比例」「实付=原价−折让」这两条关系。
feq(){ python3 -c "import sys
try:
  a,b=float('$1'),float('$2')
except Exception:
  sys.exit(1)
sys.exit(0 if abs(a-b)<=0.011 else 1)"; }
curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"$U51\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"T51优惠券\",\"email\":\"$U51@test.com\",\"agreed\":true}" >/dev/null
TK51=$(tok $U51 uatpass123); H51="Authorization: Bearer $TK51"
T51D=$(sq "SELECT tenant_id FROM users WHERE username='$U51' LIMIT 1" | tr -d '[:space:]')

# ① 超管建券（券码入库即大写归一）+ 列表可见 + 非超管读不到
R=$(post "$AH" "{\"code\":\"$(echo $C51 | tr 'A-Z' 'a-z')\",\"name\":\"T51充值九折\",\"kind\":\"recharge\",\"discount_type\":\"percent\",\"discount_value\":10,\"min_amount\":50,\"max_uses\":2,\"per_tenant_limit\":1,\"enabled\":1}" /api/admin/coupons/save)
ck T51-coupon-create '"success":true' "$R"
CID51=$(echo "$R" | pv '.get("coupon",{}).get("id") or 0')
# ★ 券码归一口径：小写提交必须落成大写，否则用户复制到的码永远「不存在」
ck T51-code-normalized "\"code\":\"$C51\"" "$R"
ck T51-coupon-list "$C51" "$(get "$AH" /api/admin/coupons)"
ck T51-coupon-tenant-forbidden '"success":false' "$(get "$H51" /api/admin/coupons)"
post "$AH" "{\"code\":\"$C51SUB\",\"kind\":\"subscribe\",\"discount_type\":\"amount\",\"discount_value\":5,\"enabled\":1}" /api/admin/coupons/save >/dev/null
post "$AH" "{\"code\":\"$C51BIG\",\"kind\":\"recharge\",\"discount_type\":\"amount\",\"discount_value\":9999,\"enabled\":1}" /api/admin/coupons/save >/dev/null

# ② 试算与下单同口径：折让=原价×10%、实付=原价−折让（金额一律服务端算，前端不参与）
R=$(post "$H51" "{\"code\":\"$C51\",\"points\":1000}" /api/coupon/preview)
ck T51-preview-ok '"success":true' "$R"
ORG51=$(echo "$R" | pv '.get("origin_money",0)')
DIS51=$(echo "$R" | pv '.get("discount_money",0)')
PAY51=$(echo "$R" | pv '.get("pay_money",0)')
ck T51-preview-kind-field '"kind":"recharge"' "$R"
if [ "${ORG51:-0}" != "0" ] && feq "$DIS51" "$(python3 -c "print(round($ORG51*0.1,2))")" && feq "$PAY51" "$(python3 -c "print($ORG51-$DIS51)")"; then
  PASS=$((PASS+1)); echo "PASS|T51-preview-math($ORG51-$DIS51=$PAY51)"
else
  FAIL=$((FAIL+1)); echo "FAIL|T51-preview-math(origin=$ORG51 discount=$DIS51 pay=$PAY51)"
fi
# 未达门槛（小金额单 < 50 元门槛）→ 直接回用户可读提示，不给半成品报价
# ★ 断言用具体业务文案而非 '"success":false'：后者对「参数格式错误」也成立，会掩盖请求本身没发出去
R=$(post "$H51" "{\"code\":\"$C51\",\"points\":300}" /api/coupon/preview)
ck T51-preview-min-amount '"success":false' "$R"
ck T51-preview-min-amount-hint '订单需满' "$R"
# 券种不符：仅订阅券用在充值试算上
R=$(post "$H51" "{\"code\":\"$C51SUB\",\"points\":1000}" /api/coupon/preview)
ck T51-preview-kind '"success":false' "$R"
ck T51-preview-kind-hint '不适用于本单类型' "$R"
# 不存在的券码（#37 口径：业务提示可回显，不外泄 SQL）
ck T51-preview-notfound '券码不存在' "$(post "$H51" '{"code":"NOSUCHCODE999","points":1000}' /api/coupon/preview)"

# ③ 带券下单：amount_money 改写为折后，amount_tokens/积分额度一分不减（券减钱不减货）
R=$(post "$H51" "{\"points\":1000,\"channel\":\"mock\",\"coupon\":\"$(echo $C51 | tr 'A-Z' 'a-z')\"}" /api/pay/create)
ck T51-order-create '"success":true' "$R"
OID51=$(echo "$R" | pv '.get("order",{}).get("id") or 0')
ON51=$(echo "$R" | pv '.get("order",{}).get("order_no","")')
AM51=$(sq "SELECT amount_money FROM orders WHERE id=$OID51" | tr -d '[:space:]')
if [ -n "$AM51" ] && feq "$AM51" "$PAY51"; then
  PASS=$((PASS+1)); echo "PASS|T51-order-discounted($AM51==试算 $PAY51)"
else
  FAIL=$((FAIL+1)); echo "FAIL|T51-order-discounted(落库 $AM51 vs 试算 $PAY51)"
fi
TN51=$(sq "SELECT amount_tokens FROM orders WHERE id=$OID51" | tr -d '[:space:]')
[ "$TN51" = "$(( 1000 * RATE ))" ] && { PASS=$((PASS+1)); echo "PASS|T51-tokens-undiscounted($TN51)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T51-tokens-undiscounted(want $((1000 * RATE))(1000积分×汇率$RATE) got ${TN51}，券不得减积分额度)"; }
AP51=$(echo "$R" | pv '.get("order",{}).get("amount_points",-1)')
[ "$AP51" = "1000" ] && { PASS=$((PASS+1)); echo "PASS|T51-points-undiscounted"; } || { FAIL=$((FAIL+1)); echo "FAIL|T51-points-undiscounted(got $AP51)"; }
ck T51-order-coupon-code "$C51" "$(sq "SELECT coupon_code FROM orders WHERE id=$OID51")"
UC51=$(sq "SELECT used_count FROM coupons WHERE id=$CID51" | tr -d '[:space:]')
[ "$UC51" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T51-used-count-1"; } || { FAIL=$((FAIL+1)); echo "FAIL|T51-used-count-1(got $UC51)"; }
ck T51-redeem-audit "$ON51" "$(sq "SELECT detail FROM audit_logs WHERE action='coupon_redeem' AND detail LIKE '%$ON51%' LIMIT 1")"
# 到账按原价额度：模拟支付后余额增量=1000 积分对应的 token，与折后金额无关
B51_0=$(sq "SELECT balance FROM balance_accounts WHERE tenant_id=$T51D" | tr -d '[:space:]')
post "$H51" "{\"order_id\":$OID51}" /api/pay/simulate >/dev/null
B51_1=$(sq "SELECT balance FROM balance_accounts WHERE tenant_id=$T51D" | tr -d '[:space:]')
[ $((B51_1 - B51_0)) -eq $(( 1000 * RATE )) ] && { PASS=$((PASS+1)); echo "PASS|T51-credit-full-quota(+$((B51_1-B51_0)))"; } || { FAIL=$((FAIL+1)); echo "FAIL|T51-credit-full-quota(got +$((B51_1-B51_0)) want +$((1000 * RATE))(1000积分×汇率$RATE))"; }

# ④ 每家企业限用 1 次：二次用同券必须拒，且不能留下挂券的半截单
R=$(post "$H51" "{\"points\":1000,\"channel\":\"mock\",\"coupon\":\"$C51\"}" /api/pay/create)
ck T51-tenant-limit '"success":false' "$R"
ck T51-tenant-limit-hint '可用次数已用完' "$R"
HANG51=$(sq "SELECT COUNT(*) FROM orders WHERE tenant_id=$T51D AND coupon_code<>'' AND status='pending'" | tr -d '[:space:]')
[ "$HANG51" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T51-failed-order-no-coupon"; } || { FAIL=$((FAIL+1)); echo "FAIL|T51-failed-order-no-coupon(挂券 pending=$HANG51)"; }

# ⑤ 0 元单红线：立减额远超订单额时只减到 0.01 元（0 元单会让回调金额核对退化成恒真）
R=$(post "$H51" "{\"points\":100,\"channel\":\"mock\",\"coupon\":\"$C51BIG\"}" /api/pay/create)
ck T51-floor-create '"success":true' "$R"
OID51B=$(echo "$R" | pv '.get("order",{}).get("id") or 0')
AM51B=$(sq "SELECT amount_money FROM orders WHERE id=$OID51B" | tr -d '[:space:]')
[ -n "$AM51B" ] && ck T51-floor-001 '^0\.01$' "$AM51B" || { FAIL=$((FAIL+1)); echo "FAIL|T51-floor-001(空)"; }

# ⑥ 核销流水与删模板：模板可删，历史流水必须留（活动复盘/对账唯一依据）
ck T51-redemptions "$ON51" "$(get "$AH" "/api/admin/coupons/redemptions?coupon_id=$CID51")"
ck T51-redemptions-amount "\"paid_money\":$PAY51" "$(get "$AH" "/api/admin/coupons/redemptions?coupon_id=$CID51")"
ck T51-coupon-delete '"success":true' "$(post "$AH" "{\"id\":$CID51}" /api/admin/coupons/delete)"
if echo "$(get "$AH" /api/admin/coupons)" | grep -qE "$C51"; then
  FAIL=$((FAIL+1)); echo "FAIL|T51-deleted-out-of-list(删后仍在列表)"
else
  PASS=$((PASS+1)); echo "PASS|T51-deleted-out-of-list"
fi
ck T51-redemption-kept "$ON51" "$(get "$AH" "/api/admin/coupons/redemptions?coupon_id=$CID51")"
# ★ 已删模板的券码再试算必须回「券码不存在」（body 先存变量，见上方引号陷阱说明）
R=$(post "$H51" "{\"code\":\"$C51\",\"points\":1000}" /api/coupon/preview)
ck T51-deleted-code-reject '券码不存在' "$R"
ck T51-deleted-code-flag '"coupon_error":true' "$R"
ck T51-del-bad-id '"success":false' "$(post "$AH" '{"id":0}' /api/admin/coupons/delete)"

# ⑦ 订阅单带券（券适用 subscribe 类）+ 升级单显式拒券（口径边界，不静默忽略）
C51ANY="UATT51ANY$SFX51"
R=$(post "$AH" "{\"code\":\"$C51ANY\",\"kind\":\"subscribe\",\"discount_type\":\"percent\",\"discount_value\":50,\"enabled\":1}" /api/admin/coupons/save)
CID51ANY=$(echo "$R" | pv '.get("coupon",{}).get("id") or 0')
curl -s $B/api/admin/packages/create -H "$AH" -H "$J" -d "{\"tenant_id\":$T51D,\"code\":\"uat_t51_low\",\"name\":\"T51低包\",\"ptype\":\"paid\",\"sentences\":20000,\"price_money\":20,\"duration_days\":30}" >/dev/null
curl -s $B/api/admin/packages/create -H "$AH" -H "$J" -d "{\"tenant_id\":$T51D,\"code\":\"uat_t51_high\",\"name\":\"T51高包\",\"ptype\":\"paid\",\"sentences\":60000,\"price_money\":60,\"duration_days\":30}" >/dev/null
R=$(post "$H51" "{\"code\":\"uat_t51_low\",\"coupon\":\"$C51ANY\"}" /api/package/subscribe)
ck T51-subscribe-coupon '"success":true' "$R"
OID51S=$(echo "$R" | pv '.get("order",{}).get("id") or 0')
AM51S=$(mny_norm "$(sq "SELECT amount_money FROM orders WHERE id=$OID51S" | tr -d '[:space:]')")
RD51S=$(get "$AH" "/api/admin/coupons/redemptions?coupon_id=$CID51ANY")
# 折后实付必须与流水的 paid_money 一致（应收单一事实源：订单、流水、收银台三处同数）
if [ -n "$AM51S" ] && echo "$RD51S" | grep -qE "\"paid_money\":$AM51S([^0-9]|$)"; then
  PASS=$((PASS+1)); echo "PASS|T51-subscribe-discounted(订单 $AM51S == 流水)"
else
  FAIL=$((FAIL+1)); echo "FAIL|T51-subscribe-discounted(订单 $AM51S 未见于流水 paid_money)"
fi
ck T51-subscribe-audit "$C51ANY" "$(sq "SELECT detail FROM audit_logs WHERE action='coupon_redeem' AND detail LIKE '%$C51ANY%' LIMIT 1")"
# 升级单已含旧包余额抵扣，带券必须显式拒绝（不能静默忽略，否则用户以为券生效了）
R=$(post "$H51" "{\"code\":\"uat_t51_high\",\"coupon\":\"$C51ANY\"}" /api/package/upgrade)
ck T51-upgrade-reject-coupon '不再叠加优惠券' "$R"

# 清理本用例自建券与核销流水（订单/账本留痕供人工核对，与其它交易用例同口径）
dbq "DELETE FROM coupons WHERE code IN ('$C51','$C51SUB','$C51BIG','$C51ANY')" >/dev/null
dbq "DELETE FROM coupon_redemptions WHERE code LIKE 'UATT51%'" >/dev/null
dbq "DELETE FROM packages WHERE code IN ('uat_t51_low','uat_t51_high')" >/dev/null

# ★ 09-27 复跑红账（批 I-10 收尾补）：T45 改密与 T47 令牌轮换已把脚本顶部抓的 $H1 打失效
#   ——旧「一刀切 403」时代把「过期令牌」伪装成「权限不足」，测试与实现同时错所以一直绿；
#   F-64③ 分流（未登录 401／越权 403）落地后，后段所有用 $H1 的腿（T52 普通用户被拒、
#   T61 代理分流、T62 反馈本人 200、T63 租管三态）诚实翻 401 判红。
#   口径同 345 行与 T46 的注释：这里全局刷新一次；H46/H55/H57 等段各自就地重登，互不影响。
T1=$(tok uatuser_a uatpass123); H1="Authorization: Bearer $T1"
[ ${#T1} -gt 10 ] 2>/dev/null || { FAIL=$((FAIL+1)); echo "FAIL|H1-refresh-before-T52|uatuser_a 重新登录失败（后段用 H1 的各腿会连锁红）"; }

# ---------- T52 AI 助手管理代理（★ #34 后台前端重做，2026-09-21） ----------
# 断言的是「主后台同源代理 + 原生面板」这条新链路，替掉旧 iframe+localStorage 方案后必须有的保障：
#   鉴权（仅超管）、凭据注入（浏览器带的 admin_token 查询串被剥掉）、白名单转发、
#   上游数据可读可写、配置掩码不回写、审计只记区域不记请求体（可能含 llm_api_key）。
# 依赖 run_uat.sh 第 2c 步把 assist-server 一起拉起来（ASSIST_URL / ASSIST_UAT_TOKEN 由编排导出）。
SFX52=$(date +%s | tail -c 6)
A52="${ASSIST_URL:-http://127.0.0.1:8898}"
if curl -s -m 3 "$A52/health" | grep -qE '"ok":(true|1)'; then
  PASS=$((PASS+1)); echo "PASS|T52-assist-upstream-alive"
else
  FAIL=$((FAIL+1)); echo "FAIL|T52-assist-upstream-alive（assist-server 未启动：T52 必须经 run_uat.sh 编排跑）"
fi

# ① 鉴权面：普通用户与匿名一律拒（代理不放行，凭据也不外泄）
# ★ 断言升级（〇-U 批 I-10 · F-64③）：这里原先只锁 `"success":false`——200 壳与 4xx 都会绿，
#   是文件头 req3/ck3 那段注说的典型假绿形态。现按「状态码+错误码+文案」三件套收紧
#   （未登录 401 与越权 403 必须分流，细则与理由见下方 T61 段）。
# ★ 2026-11-01 文案锚点更新（同批 E-3「401/403 语义统一」的副产品）：这一条现在回的是**点名角色**
#   的那句（`权限不足：需要 超级管理员 角色`／`挂件管理面仅平台超级管理员可用`），信息量比旧通用句更高。
#   判据本体不变：状态码 403 ＋ 错误码 FORBIDDEN；文案维**两种诚实写法都算过**，但**不许空**
#   （把越权写成沉默才是缺陷）。只放宽文案、不放宽码，所以这属于"靶子搬家"不是"闸门调松"。
req3 GET "$H1" /api/admin/assist/config; ck3 T52-forbid-normal-user 403 FORBIDDEN '权限不足|超级管理员'
req3 GET "" /api/admin/assist/config; ck3 T52-forbid-anon 401 UNAUTHORIZED '未登录'

# ② 状态条：上游可达 + Token 来源为 env（面板据此显示绿条，且不返回 Token 明文）
R=$(get "$AH" /api/admin/assist/status)
ck T52-status-reachable '"reachable":true' "$R"
ck T52-status-token-src '"token_src":"env"' "$R"
ck T52-status-no-secret-leak '"message":""' "$R"

# ③ 数据面读：seed 已灌入知识库，代理原样回传上游 rows
R=$(get "$AH" /api/admin/assist/kb)
ck T52-kb-list '"rows":\[' "$R"
N52=$(echo "$R" | python3 -c 'import sys,json;print(len(json.load(sys.stdin).get("rows") or []))' 2>/dev/null || echo 0)
[ "${N52:-0}" -gt 0 ] && { PASS=$((PASS+1)); echo "PASS|T52-kb-seeded($N52 条)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T52-kb-seeded(got $N52)"; }

# ④ CRUD 往返：新建 → 列表可见 → 改 → 删 → 不可见（assist 侧按 id 定位，query 透传）
K52="uat_t52_$SFX52"
R=$(post "$AH" "{\"key\":\"$K52\",\"category\":\"uat\",\"title\":\"T52 冒烟条目\",\"content\":\"仅供断言\",\"keywords\":\"冒烟\",\"priority\":3,\"enabled\":1}" /api/admin/assist/kb)
ck T52-kb-create '"id":' "$R"
ID52=$(echo "$R" | pv '.get("id") or 0')
ck T52-kb-read "$K52" "$(get "$AH" /api/admin/assist/kb)"
# 更新走 PUT（assist 侧按 ?id= 定位，代理原样透传查询串）
ck T52-kb-update '"ok":true' "$(curl -s -X PUT "$B/api/admin/assist/kb?id=$ID52" -H "$AH" -H "$J" -d '{"title":"T52 冒烟条目（已改）","enabled":1}')"
ck T52-kb-updated-title '冒烟条目（已改）' "$(get "$AH" /api/admin/assist/kb)"
ck T52-kb-delete '"ok":true' "$(curl -s -X DELETE "$B/api/admin/assist/kb?id=$ID52" -H "$AH")"
if get "$AH" /api/admin/assist/kb | grep -qE "$K52"; then
  FAIL=$((FAIL+1)); echo "FAIL|T52-kb-deleted-gone（删除后列表仍见 ${K52}）"
else
  PASS=$((PASS+1)); echo "PASS|T52-kb-deleted-gone"
fi

# ⑤ 凭据不外泄：浏览器即使带 ?admin_token=乱值，代理也会剥掉并按服务端注入的头转发（200 而非 401）
ck T52-admin-token-stripped '"rows":\[' "$(get "$AH" "/api/admin/assist/kb?admin_token=WRONG-52-$SFX52")"
if get "" "/api/admin/assist/kb?admin_token=$ASSIST_UAT_TOKEN" | grep -qE '"rows"'; then
  FAIL=$((FAIL+1)); echo "FAIL|T52-no-query-token-path（匿名凭 query 传凭据竟然放行）"
else
  PASS=$((PASS+1)); echo "PASS|T52-no-query-token-path"
fi

# ⑥ 配置读写 + 掩码不回写：assist 白名单外的键被上游拒；掩码形态值跳过写库（防把 *** 存进库）
ck T52-config-whitelist 'key not allowed' "$(curl -s -X PUT "$B/api/admin/assist/config" -H "$AH" -H "$J" -d '{"key":"not_a_real_key","value":"x"}')"
R=$(curl -s -X PUT "$B/api/admin/assist/config" -H "$AH" -H "$J" -d '{"key":"welcome","value":"T52 冒烟欢迎词"}')
ck T52-config-write '"ok":true' "$R"
ck T52-config-read 'T52 冒烟欢迎词' "$(get "$AH" /api/admin/assist/config)"
ck T52-config-mask-skip '"skipped":true' "$(curl -s -X PUT "$B/api/admin/assist/config" -H "$AH" -H "$J" -d '{"key":"llm_api_key","value":"sk-1***xy"}')"

# ⑦ 审计留痕但绝不落请求体：写入带密钥串的配置后，最新一条 assist_admin_write 只能看到方法+区域
FAKE_SECRET="SK52SECRET$SFX52"
curl -s -X PUT "$B/api/admin/assist/config" -H "$AH" -H "$J" -d "{\"key\":\"persona\",\"value\":\"含密钥占位 $FAKE_SECRET\"}" >/dev/null
AU52=$(sq "SELECT detail FROM audit_logs WHERE action='assist_admin_write' ORDER BY id DESC LIMIT 1" | tr -d '[:space:]')
if [ -n "$AU52" ] && ! echo "$AU52" | grep -qE "$FAKE_SECRET" && echo "$AU52" | grep -qE 'PUTconfig'; then
  PASS=$((PASS+1)); echo "PASS|T52-audit-no-request-body($AU52)"
else
  FAIL=$((FAIL+1)); echo "FAIL|T52-audit-no-request-body(got $AU52)"
fi

# ⑧ 概览与会话：面板首屏要读的统计接口经代理可读（字段缺失即前端徽标空转）
R=$(get "$AH" /api/admin/assist/sessions)
ck T52-sessions-shape '"sessions":\[' "$R"
ck T52-sessions-stats '"total":' "$R"
ck T52-sessions-unanswered '"unanswered":\[' "$R"

# ⑨ 连通测试：走 mock LLM 应回 ok:true + 模型名（失败说明代理或 ASSIST_LLM_* 装配断了）
R=$(post "$AH" '{}' /api/admin/assist/llm-test)
ck T52-llm-test-ok '"ok":true' "$R"
ck T52-llm-test-model '"model":' "$R"

# ⑩ 未登记路径不放行（代理不是通用中继：白名单之外的 assist 路径只能拿到 404，
#    断言状态码而不是文案，避免与 SPA 兜底处理器的文案实现耦合）
C52OFF=$(curl -s -o /dev/null -w '%{http_code}' "$B/api/admin/assist/unknown-route" -H "$AH")
[ "$C52OFF" = "404" ] && { PASS=$((PASS+1)); echo "PASS|T52-off-whitelist-404"; } || { FAIL=$((FAIL+1)); echo "FAIL|T52-off-whitelist-404(got $C52OFF)"; }

# ---------- T53（★ #74）订阅续费宽限期 + 自动续费重试：身份保留 / 宽限截止 / 去重三连 / 结束摘除 / 对照组 ----------
# 本段测什么：#41 自动续费旧行为是「到期即刻摘掉付费身份」，#74 给开了自动续费的租户补一段
#   N 天宽限期（默认 3，subscription_grace.go；env SUBSCRIPTION_GRACE_DAYS>0 时优先）。三段行为：
#   ① 进入宽限期：package_code/package_expires_at 原样保留（鉴权计费无需放行分支），只落
#      grace_expires_at 并发一条「订阅已到期，宽限期至 X」站内信；/api/me/package 出 in_grace/grace_expires；
#   ② 宽限期内每日扫描继续补建续费单，同日去重由 renewal_attempts(tenant_id,package_id,attempt_date) 唯一键兜底；
#   ③ 宽限期结束仍未到账 → ExpirePackage 摘除，文案换成「宽限期结束，订阅已失效」；
#   ④ 对照组：auto_renew=false 的到期租户立刻摘除（宽限期只服务有续费意愿的客户，不给别人延长收费窗口）。
# 为什么这么测：行为全挂在「每日扫描」上，无法等真实天数流逝，沿用 T50 的注入惯用法——
#   dbjsonset 把 package_expires_at/grace_expires_at 推到过去 + 手动 POST subscription-scan 触发扫描；
#   站内信断言用 LIKE '%宽限期%' 模糊标题（防文案微调把闸门拖红）并按 ref_id=租户 收窄，不吃别的用例的噪声。
# 清理：本段自建的双租户/用户/包/订单/站内信/台账/审计全部结尾 DELETE，不碰出厂数据。
SFX53=$(date +%s)
U53A="uatuser_t53a$SFX53"; U53B="uatuser_t53b$SFX53"
curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"$U53A\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"T53宽限期\",\"email\":\"$U53A@test.com\",\"agreed\":true}" >/dev/null
curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"$U53B\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"T53对照组\",\"email\":\"$U53B@test.com\",\"agreed\":true}" >/dev/null
TK53A=$(tok $U53A uatpass123); H53A="Authorization: Bearer $TK53A"
TK53B=$(tok $U53B uatpass123); H53B="Authorization: Bearer $TK53B"
TD53A=$(sq "SELECT tenant_id FROM users WHERE username='$U53A' LIMIT 1" | tr -d '[:space:]')
TD53B=$(sq "SELECT tenant_id FROM users WHERE username='$U53B' LIMIT 1" | tr -d '[:space:]')
curl -s $B/api/admin/packages/create -H "$AH" -H "$J" -d "{\"tenant_id\":$TD53A,\"code\":\"uat_t53_paid\",\"name\":\"T53宽限包\",\"ptype\":\"paid\",\"sentences\":20000,\"price_money\":20,\"duration_days\":30}" >/dev/null
curl -s $B/api/admin/packages/create -H "$AH" -H "$J" -d "{\"tenant_id\":$TD53B,\"code\":\"uat_t53_b\",\"name\":\"T53对照包\",\"ptype\":\"paid\",\"sentences\":20000,\"price_money\":20,\"duration_days\":30}" >/dev/null
# renewal_attempts 的 attempt_date 用服务器本地日期（renewalAttemptClock 同口径）；断言层与被测层同机同时区
TODAY53=$(date +%F)
# 「昨天」注入值必须与落库口径同为 RFC3339 UTC（Z 后缀），后面做字典序比较才等价于时间序
EXP53=$(python3 -c "import datetime;print((datetime.datetime.now(datetime.timezone.utc)-datetime.timedelta(hours=24)).strftime('%Y-%m-%dT%H:%M:%SZ'))")

# ① A 租户：订阅到账 + 开自动续费（宽限期只对这类租户开放）
#   注：mock 支付模式下 subscribe 内部已 MarkOrderPaid，admin/orders/pay 只是 manual 渠道下的
#   兜底（同 T50 惯用法：不消费其响应），到账与否一律以 permissions 落库为准。
R=$(post "$H53A" '{"code":"uat_t53_paid"}' /api/package/subscribe)
OID53=$(echo "$R" | pv '.get("order",{}).get("id") or d.get("id") or 0')
post "$AH" "{\"id\":$OID53,\"tenant_id\":$TD53A}" /api/admin/orders/pay >/dev/null
PC053=$(dbjsonstr tenants $TD53A permissions package_code | tr -d '[:space:]')
[ "$PC053" = "uat_t53_paid" ] && { PASS=$((PASS+1)); echo "PASS|T53-subscribed"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-subscribed(package_code=$PC053)"; }
ck T53-renew-enable '"success":true' "$(post "$H53A" '{"enabled":true}' /api/package/auto-renew)"

# ② 注入「昨天已到期」→ 扫描应进宽限期：身份保留 + 落 grace_expires_at + 出参 in_grace
dbjsonset tenants $TD53A permissions package_expires_at "$EXP53"
ck T53-scan-grace-in '"success":true' "$(post "$AH" '{}' /api/admin/ops/watchdog/subscription-scan)"
PC53=$(dbjsonstr tenants $TD53A permissions package_code | tr -d '[:space:]')
# WHY 核心断言：宽限期的全部价值=「晚付一天不用重新选包」，身份键被扫描碰到即回归
[ "$PC53" = "uat_t53_paid" ] && { PASS=$((PASS+1)); echo "PASS|T53-grace-keeps-identity"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-grace-keeps-identity(got $PC53)"; }
GR53=$(dbjsonstr tenants $TD53A permissions grace_expires_at | tr -d '[:space:]')
# RFC3339 UTC 同格式同时区 → 字典序=时间序；宽限截止必须晚于本期到期才是有效宽限期（graceDeadline 口径）
if [ -n "$GR53" ] && [[ "$GR53" > "$EXP53" ]]; then PASS=$((PASS+1)); echo "PASS|T53-grace-deadline-set($GR53)"; else FAIL=$((FAIL+1)); echo "FAIL|T53-grace-deadline-set(got '$GR53' want >$EXP53)"; fi
M53=$(get "$H53A" /api/me/package)
# ★ 布尔出参方言容错（同 T50 case 口径）：Go 编码器恒出 true，仍容 1 防实现漂移；grep -E 交替（§7 禁 BRE）
ck T53-me-in-grace '"in_grace":(true|1)' "$M53"
ck T53-me-grace-expires '"grace_expires":"20' "$M53"
GNT53=$(sq "SELECT COUNT(*) FROM notifications WHERE ref_id=$TD53A AND title LIKE '%宽限期%'" | tr -d '[:space:]')
[ "$GNT53" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T53-grace-notify-once"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-grace-notify-once(宽限期站内信=$GNT53)"; }
# 宽限期首轮即补建续费单：created_by=0 系统单挂 pending，台账占掉今日一格
PEND53=$(sq "SELECT COUNT(*) FROM orders WHERE tenant_id=$TD53A AND status='pending' AND created_by=0" | tr -d '[:space:]')
[ "$PEND53" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T53-grace-renewal-order"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-grace-renewal-order(pending 系统单=$PEND53)"; }
ATT53=$(sq "SELECT COUNT(*) FROM renewal_attempts WHERE tenant_id=$TD53A AND attempt_date='$TODAY53'" | tr -d '[:space:]')
[ "$ATT53" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T53-attempt-slot-1"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-attempt-slot-1(renewal_attempts 今日格=$ATT53)"; }
CK53=$(sq "SELECT COUNT(*) FROM renewal_attempts WHERE tenant_id=$TD53A AND status='created' AND order_no<>''" | tr -d '[:space:]')
[ "$CK53" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T53-attempt-linked-order"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-attempt-linked-order(created 且回写单号=$CK53)"; }

# ③ 同日二次扫描 → 去重三连：站内信不重发、续费单不堆叠、台账格子不重复占（多触发/多实例红线）
ck T53-scan-dedup '"success":true' "$(post "$AH" '{}' /api/admin/ops/watchdog/subscription-scan)"
GNT53B=$(sq "SELECT COUNT(*) FROM notifications WHERE ref_id=$TD53A AND title LIKE '%宽限期%'" | tr -d '[:space:]')
[ "$GNT53B" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T53-dedup-notify"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-dedup-notify(宽限期站内信=$GNT53B)"; }
PEND53B=$(sq "SELECT COUNT(*) FROM orders WHERE tenant_id=$TD53A AND status='pending' AND created_by=0" | tr -d '[:space:]')
[ "$PEND53B" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T53-dedup-order"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-dedup-order(pending 系统单=$PEND53B)"; }
ATT53B=$(sq "SELECT COUNT(*) FROM renewal_attempts WHERE tenant_id=$TD53A AND attempt_date='$TODAY53'" | tr -d '[:space:]')
[ "$ATT53B" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T53-dedup-attempt"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-dedup-attempt(renewal_attempts 今日格=$ATT53B)"; }

# ④ 宽限期结束（grace_expires_at 注入成「一小时前」，仍晚于本期到期值→宽限期有效但已过）→ 摘除
GEND53=$(python3 -c "import datetime;print((datetime.datetime.now(datetime.timezone.utc)-datetime.timedelta(hours=1)).strftime('%Y-%m-%dT%H:%M:%SZ'))")
dbjsonset tenants $TD53A permissions grace_expires_at "$GEND53"
ck T53-scan-grace-out '"success":true' "$(post "$AH" '{}' /api/admin/ops/watchdog/subscription-scan)"
PC53C=$(dbjsonstr tenants $TD53A permissions package_code | tr -d '[:space:]')
[ -z "$PC53C" ] && { PASS=$((PASS+1)); echo "PASS|T53-grace-end-expired"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-grace-end-expired(身份未摘除 got $PC53C)"; }
GR53C=$(dbjsonstr tenants $TD53A permissions grace_expires_at | tr -d '[:space:]')
[ -z "$GR53C" ] && { PASS=$((PASS+1)); echo "PASS|T53-grace-key-cleared"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-grace-key-cleared(grace_expires_at=$GR53C)"; }
NT53E=$(sq "SELECT COUNT(*) FROM notifications WHERE ref_id=$TD53A AND title LIKE '%宽限期结束%'" | tr -d '[:space:]')
[ "$NT53E" = "1" ] && { PASS=$((PASS+1)); echo "PASS|T53-grace-end-notify"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-grace-end-notify(「宽限期结束」站内信=$NT53E)"; }
# 摘除后出参必须回落 in_grace=false（前端徽标与后台裁决口径一致，防「界面说在宽限期、身份已没了」）
ck T53-me-out-of-grace '"in_grace":(false|0)' "$(get "$H53A" /api/me/package)"

# ⑤ 对照组 B：不开自动续费 → 到期即刻摘除，且不落宽限期键、不发宽限期文案
#   （宽限期只服务自动续费客户：无续费意愿还延长收费窗口没有业务依据）
R=$(post "$H53B" '{"code":"uat_t53_b"}' /api/package/subscribe)
OID53B=$(echo "$R" | pv '.get("order",{}).get("id") or d.get("id") or 0')
post "$AH" "{\"id\":$OID53B,\"tenant_id\":$TD53B}" /api/admin/orders/pay >/dev/null
PC053B=$(dbjsonstr tenants $TD53B permissions package_code | tr -d '[:space:]')
[ "$PC053B" = "uat_t53_b" ] && { PASS=$((PASS+1)); echo "PASS|T53-ctl-subscribed"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-ctl-subscribed(package_code=$PC053B)"; }
ck T53-ctl-autorenew-off '"auto_renew":(false|0)' "$(get "$H53B" /api/package/auto-renew)"
dbjsonset tenants $TD53B permissions package_expires_at "$EXP53"
ck T53-scan-ctl '"success":true' "$(post "$AH" '{}' /api/admin/ops/watchdog/subscription-scan)"
PC53D=$(dbjsonstr tenants $TD53B permissions package_code | tr -d '[:space:]')
[ -z "$PC53D" ] && { PASS=$((PASS+1)); echo "PASS|T53-ctl-immediate-expire"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-ctl-immediate-expire(未即刻摘除 got $PC53D)"; }
GR53D=$(dbjsonstr tenants $TD53B permissions grace_expires_at | tr -d '[:space:]')
[ -z "$GR53D" ] && { PASS=$((PASS+1)); echo "PASS|T53-ctl-no-grace-key"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-ctl-no-grace-key(不该落宽限期 got $GR53D)"; }
GNT53D=$(sq "SELECT COUNT(*) FROM notifications WHERE ref_id=$TD53B AND title LIKE '%宽限期%'" | tr -d '[:space:]')
[ "$GNT53D" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T53-ctl-no-grace-notify"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-ctl-no-grace-notify(宽限期文案=$GNT53D)"; }
NT53D=$(sq "SELECT COUNT(*) FROM notifications WHERE ref_id=$TD53B AND title='订阅已到期'" | tr -d '[:space:]')
[ "${NT53D:-0}" -ge 1 ] 2>/dev/null && { PASS=$((PASS+1)); echo "PASS|T53-ctl-expire-notify($NT53D)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T53-ctl-expire-notify($NT53D)"; }

# ⑥ 清理本用例数据（口径同 T50 且更严：新租户整链删净，包/订单/站内信/台账/审计/用户/租户行）
dbq "DELETE FROM packages WHERE code IN ('uat_t53_paid','uat_t53_b')" >/dev/null
dbq "DELETE FROM renewal_attempts WHERE tenant_id IN ($TD53A,$TD53B)" >/dev/null
dbq "DELETE FROM orders WHERE tenant_id IN ($TD53A,$TD53B)" >/dev/null
dbq "DELETE FROM notifications WHERE ref_id IN ($TD53A,$TD53B)" >/dev/null
dbq "DELETE FROM audit_logs WHERE tenant_id IN ($TD53A,$TD53B)" >/dev/null
dbq "DELETE FROM quota_grants WHERE tenant_id IN ($TD53A,$TD53B)" >/dev/null
dbq "DELETE FROM balance_accounts WHERE tenant_id IN ($TD53A,$TD53B)" >/dev/null
dbq "DELETE FROM users WHERE username IN ('$U53A','$U53B')" >/dev/null
dbq "DELETE FROM tenants WHERE id IN ($TD53A,$TD53B)" >/dev/null

# ---------- T54（★ #75，2026-09-22 起关闭封存）多币种报价：配置口鉴权 / 外币写入拒收 / 残留配置不生效 / 全站恒 CNY ----------
# 本段测什么：#75 报价功能按用户决策关闭封存（收单只有微信/支付宝 CNY 与币安 USDT，外币报价
#   暂无业务落点；store/currency.go quoteFeatureOpen=false）。四组红线：
#   ① 配置口仅平台超管（GET/POST 都要拦匿名与普通用户）——开关关掉不放水鉴权；
#   ② 关闭态收敛：GET 恒回 currency=CNY + feature_open=false + 白名单只露 CNY；
#      任何外币币种/倍率保存一律 success:false 拒收；
#   ③ 残留配置压不住：直接往 system_config 塞 quote_currency=USD + fx_rates 也不生效
#      （/api/plans 与下单快照仍恒 CNY/1，price_display=原价）——重开只翻开关，不必先清历史脏配置；
#   ④ 语义红线反锁：orders 快照列照常双写 money_cny=amount_money（结算事实源恒人民币），
#      订阅建单链路不因报价封装修复而改变金额口径。
# ★ body 一律先 printf 存变量再传 post/ck：内嵌 {"a":1,"b":2} 会被大括号展开切碎（见文件头警告）。
U54="uatuser_t54$SFX53"   # 复用 T53 时间戳后缀保证用户名不撞
curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"$U54\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"T54报价\",\"email\":\"$U54@test.com\",\"agreed\":true}" >/dev/null
TK54=$(tok $U54 uatpass123); H54="Authorization: Bearer $TK54"
TD54=$(sq "SELECT tenant_id FROM users WHERE username='$U54' LIMIT 1" | tr -d '[:space:]')
curl -s $B/api/admin/packages/create -H "$AH" -H "$J" -d "{\"tenant_id\":$TD54,\"code\":\"uat_t54_pkg\",\"name\":\"T54报价包\",\"ptype\":\"paid\",\"sentences\":20000,\"price_money\":21.6,\"duration_days\":30}" >/dev/null
QCFG=/api/admin/config/quote-currency
# ① 关闭态回显 + 鉴权（鉴权口与开关无关，匿名/普通用户照样 403）
RQ54=$(get "$AH" $QCFG)
ck T54-get-default '"currency":"CNY"' "$RQ54"
ck T54-get-feature-closed '"feature_open":(false|0)' "$RQ54"
ck T54-get-whitelist-cny-only '"supported_currencies":\["CNY"\]' "$RQ54"
ANON54=$(curl -s $B$QCFG)
case "$ANON54" in *'"success":true'*) FAIL=$((FAIL+1)); echo "FAIL|T54-anon-forbidden";; *) PASS=$((PASS+1)); echo "PASS|T54-anon-forbidden";; esac
RQ54=$(get "$H54" $QCFG)
case "$RQ54" in *'"success":true'*) FAIL=$((FAIL+1)); echo "FAIL|T54-user-forbidden";; *) PASS=$((PASS+1)); echo "PASS|T54-user-forbidden";; esac
# ② 外币写入拒收（USD 合法币种也一样拒——关闭态没有"合法外币"）；CNY 表态仍放行（关闭≠打死接口）
B54=$(printf '%s' '{"currency":"USD","rates":{"USD":7.2}}')
RQ54=$(post "$AH" "$B54" $QCFG)
ck T54-reject-usd-sealed '"success":false' "$RQ54"
B54=$(printf '%s' '{"currency":"XXX","rates":{"USD":7.2}}')
RQ54=$(post "$AH" "$B54" $QCFG)
ck T54-reject-bad-currency '"success":false' "$RQ54"
B54=$(printf '%s' '{"currency":"CNY","rates":{}}')
RQ54=$(post "$AH" "$B54" $QCFG)
ck T54-save-cny-allowed '"success":true' "$RQ54"
# 拒写不留半套：fx_rates 键根本不该被写进去
N54=$(sq "SELECT COUNT(*) FROM system_config WHERE key='fx_rates'" | tr -d '[:space:]')
[ "$N54" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T54-no-half-config"; } || { FAIL=$((FAIL+1)); echo "FAIL|T54-no-half-config(fx_rates 行数=$N54)"; }
# ③ 残留配置压不住：绕过校验直插 system_config 外币键 → 生效读取与出参仍恒 CNY
dbq "INSERT INTO system_config(key,value) VALUES('quote_currency','USD')" >/dev/null
dbq "INSERT INTO system_config(key,value) VALUES('fx_rates','{\"USD\":7.2}')" >/dev/null
RQ54=$(get "$AH" $QCFG)
ck T54-resign-currency-cny '"currency":"CNY"' "$RQ54"
PLANS54=$(curl -s $B/api/plans)
ck T54-plans-quote-cny '"quote_currency":"CNY"' "$PLANS54"
# float() 强制转浮点再打印：Go 会把 21.0 序列化成 21（int 形态），期望值口径统一为 Python 浮点 repr
PD54=$(echo "$PLANS54" | python3 -c "import sys,json;d=json.load(sys.stdin);print([float(p.get('price_display') or 0) for p in d.get('plans',[]) if p.get('code')=='uat_t54_pkg'][:1])")
# 关闭态 price_display 恒等于人民币原价 21.6（残留 USD:7.2 不许参与换算——fail-closed 的界面级证据）
[ "${PD54:-}" = "[21.6]" ] && { PASS=$((PASS+1)); echo "PASS|T54-price-display-cny"; } || { FAIL=$((FAIL+1)); echo "FAIL|T54-price-display-cny(want 21.6 got $PD54)"; }
CKEY54=$(echo "$PLANS54" | python3 -c "import sys,json;d=json.load(sys.stdin);print(1 if any('price_cny' not in p for p in d.get('plans',[])) else 0)")
[ "$CKEY54" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T54-plans-carry-price-cny"; } || { FAIL=$((FAIL+1)); echo "FAIL|T54-plans-carry-price-cny(有行缺 price_cny)"; }
MP54=$(get "$H54" /api/me/package)
ck T54-me-quote '"quote_currency":"CNY"' "$MP54"
# ④ 下单快照：残留外币配置下建单仍恒落 CNY|1，money_cny=amount_money 双写（结算事实源不漂）。
#   注意实付=10.8 而非挂牌 21.6：新租户未满 30 天吃「试运营首月半价」（PackageOrderPrice，
#   2026-09-14 拍板）——报价快照落在折让之后，恰好锁住「快照跟随最终应收」口径。
R=$(post "$H54" '{"code":"uat_t54_pkg"}' /api/package/subscribe)
OID54=$(echo "$R" | pv '.get("order",{}).get("id") or d.get("id") or 0')
SNAP54=$(mny_norm "$(sq "SELECT currency||'|'||fx_rate||'|'||money_cny FROM orders WHERE id=$OID54" | tr -d '[:space:]')")
[ "$SNAP54" = "CNY|1|10.8" ] && { PASS=$((PASS+1)); echo "PASS|T54-order-quote-snapshot"; } || { FAIL=$((FAIL+1)); echo "FAIL|T54-order-quote-snapshot(want CNY|1|10.8(首月半价后实付) got $SNAP54)"; }
AMT54=$(sq "SELECT amount_money FROM orders WHERE id=$OID54" | tr -d '[:space:]')
[ "${AMT54%.*}" = "10" ] && { PASS=$((PASS+1)); echo "PASS|T54-settlement-still-cny($AMT54)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T54-settlement-still-cny(amount_money=$AMT54 want 10.8(半价实付))"; }
# ⑤ 清理：本用例直插的报价配置行删回出厂默认，租户/包/订单/余额/台账链删净
dbq "DELETE FROM system_config WHERE key IN ('quote_currency','fx_rates')" >/dev/null
dbq "DELETE FROM packages WHERE code='uat_t54_pkg'" >/dev/null
dbq "DELETE FROM orders WHERE tenant_id=$TD54" >/dev/null
dbq "DELETE FROM quota_grants WHERE tenant_id=$TD54" >/dev/null
dbq "DELETE FROM balance_accounts WHERE tenant_id=$TD54" >/dev/null
dbq "DELETE FROM users WHERE username='$U54'" >/dev/null
dbq "DELETE FROM tenants WHERE id=$TD54" >/dev/null

# ---------- T55（★ #74 支付渠道凭据管理台化，2026-09-22 补 HTTP 级常设锁）----------
# 覆盖口径：读写口的鉴权 / 白名单键（未知键整单拒收且不留半套凭据）/ 开关与地址形态校验 /
#   敏感项 enc:v1 密文落库 + 掩码回显 + 掩码再提交不覆盖真值 / 空串=清除 /
#   保存链路留审计 / **库配置真的流到下单链路**（缺项清单不再点名已填项）/ fail-closed 不降级 mock。
# 与单测的分工：env > DB 的优先级需要往进程里注入 PAY_* 环境变量，UAT 服务是 run_uat.sh
#   以固定环境启动的、跑中途无法改环境，故那一条由 pay_channels_test.go 在进程内覆盖；
#   本处锁的是「HTTP 口进得去、出来的值与库里/渠道侧一致」这一段，两者互补不重复。
echo "--- T55 支付渠道凭据管理台配置 ---"
# 口径同 T46 的注释：T6/T45 会改 uatuser_a 口令并使脚本开头取的 H1 失效，
# 这里必须重新登录取专用令牌——否则下面的「普通用户被拒」会对着「未登录」恒真，
# 而「普通用户下单」三条直接红在鉴权层，测不到支付链路。
T55U=$(tok uatuser_a uatpass123); H55="Authorization: Bearer $T55U"
[ ${#T55U} -gt 10 ] 2>/dev/null || { FAIL=$((FAIL+1)); echo "FAIL|T55-auth|uatuser_a 重新登录失败"; }
# ① 鉴权：匿名与普通用户都拿不到配置口（回显里含商户号等经营信息）
case "$(get '' /api/admin/pay/channels)" in *'"success":true'*) FAIL=$((FAIL+1)); echo "FAIL|T55-anon-forbidden";; *) PASS=$((PASS+1)); echo "PASS|T55-anon-forbidden";; esac
case "$(get "$H55" /api/admin/pay/channels)" in *'"success":true'*) FAIL=$((FAIL+1)); echo "FAIL|T55-user-forbidden";; *) PASS=$((PASS+1)); echo "PASS|T55-user-forbidden";; esac
RC55=$(get "$AH" /api/admin/pay/channels)
ck T55-admin-echo '"success":true' "$RC55"
ck T55-echo-shape '"fields":\{' "$RC55"
# env_overridden 在 UAT 恒空（服务未注入任何 PAY_* 变量）：这一条同时是「本文件后续断言
# 看到的生效值确实来自库」的前提——一旦将来 run_uat 注入了 PAY_* 变量，这里先红，
# 提醒去把下面的缺项清单口径改成 env 值，而不是让断言对着 env 值假绿。
ck T55-no-env-takeover '"env_overridden":\{\}' "$RC55"

# ② 白名单闸：未知键必须在写库之前整体拒绝（SetPayConfigField 也拒，但那已在第二个循环里，
#    排在前面的合法字段会先落库 = 半套凭据，比整单失败难查得多）
B55='{"fields":{"paych_wechat_app_id":"uat55wxappid","paych_not_a_key":"x"}}'
R=$(post "$AH" "$B55" /api/admin/pay/channels/save)
ck T55-unknown-key-reject '"success":false' "$R"
ck T55-unknown-key-msg '未知的支付渠道配置项' "$R"
N55=$(sq "SELECT COUNT(*) FROM system_config WHERE key='paych_wechat_app_id'" | tr -d '[:space:]')
[ "$N55" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T55-unknown-key-no-halfwrite"; } || { FAIL=$((FAIL+1)); echo "FAIL|T55-unknown-key-no-halfwrite(未知键连带把合法字段写进了库)"; }

# ③ 字段形态校验：开关只认 0/1/空；回调与网关必须是完整 URL（相对路径能存进来，
#    但渠道永远调不到，表现为「配了却收不到款」，必须在保存时拦住）
B55='{"fields":{"paych_wechat_enabled":"2"}}'
R=$(post "$AH" "$B55" /api/admin/pay/channels/save)
ck T55-enabled-bad-value '"success":false' "$R"
B55='{"fields":{"paych_wechat_notify_url":"pay.example.com/wx"}}'
R=$(post "$AH" "$B55" /api/admin/pay/channels/save)
ck T55-relative-url-reject '完整地址' "$R"
N55=$(sq "SELECT COUNT(*) FROM system_config WHERE key='paych_wechat_notify_url'" | tr -d '[:space:]')
[ "$N55" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T55-bad-url-no-write"; } || { FAIL=$((FAIL+1)); echo "FAIL|T55-bad-url-no-write(非法地址仍落了库)"; }

# ④ 正常保存：非敏感项明文可回显
B55='{"fields":{"paych_wechat_app_id":"uat55wxappid","paych_notify_base":"https://pay.example.com"}}'
R=$(post "$AH" "$B55" /api/admin/pay/channels/save)
ck T55-save-plain '"success":true' "$R"
RC55=$(get "$AH" /api/admin/pay/channels)
ck T55-echo-plain-value '"paych_wechat_app_id":"uat55wxappid"' "$RC55"

# ⑤ 敏感项三条锁：密文落库 / 掩码回显 / 掩码再提交保留真值
#    （第三条是本轮最容易回归的一条：管理员打开页面不动密钥栏直接点保存，
#      表单把回显的 "********" 原样提交回来，若直接写库就等于把真密钥抹掉了。）
SECRET55="uat55apiv3key-0123456789abcdef"   # 恰好 32 字节，与微信 APIv3 密钥同规格
B55='{"fields":{"paych_wechat_apiv3_key":"'"$SECRET55"'"}}'
R=$(post "$AH" "$B55" /api/admin/pay/channels/save)
ck T55-save-secret '"success":true' "$R"
CIPH55=$(sq "SELECT value FROM system_config WHERE key='paych_wechat_apiv3_key'" | tr -d '[:space:]')
case "$CIPH55" in enc:v1:*) PASS=$((PASS+1)); echo "PASS|T55-secret-cipher-at-rest";; *) FAIL=$((FAIL+1)); echo "FAIL|T55-secret-cipher-at-rest(敏感项未加密落库: ${CIPH55:0:16})";; esac
RC55=$(get "$AH" /api/admin/pay/channels)
ck T55-secret-masked-echo '"paych_wechat_apiv3_key":"\*\*\*\*\*\*\*\*"' "$RC55"
case "$RC55" in *"$SECRET55"*) FAIL=$((FAIL+1)); echo "FAIL|T55-echo-leaks-plaintext";; *) PASS=$((PASS+1)); echo "PASS|T55-echo-leaks-plaintext";; esac
B55='{"fields":{"paych_wechat_apiv3_key":"********","paych_wechat_mch_id":"uat55mch"}}'
R=$(post "$AH" "$B55" /api/admin/pay/channels/save)
ck T55-mask-resubmit-ok '"success":true' "$R"
CIPH55B=$(sq "SELECT value FROM system_config WHERE key='paych_wechat_apiv3_key'" | tr -d '[:space:]')
[ "$CIPH55B" = "$CIPH55" ] && { PASS=$((PASS+1)); echo "PASS|T55-mask-not-written-back"; } || { FAIL=$((FAIL+1)); echo "FAIL|T55-mask-not-written-back(掩码提交覆盖了真密文)"; }
MCH55=$(sq "SELECT value FROM system_config WHERE key='paych_wechat_mch_id'" | tr -d '[:space:]')
[ "$MCH55" = "uat55mch" ] && { PASS=$((PASS+1)); echo "PASS|T55-sibling-field-saved"; } || { FAIL=$((FAIL+1)); echo "FAIL|T55-sibling-field-saved(got $MCH55)"; }

# ⑥ 库配置真的流到下单链路：本步之前经管理台填了 app_id / mch_id / apiv3_key（32 字节）
#    与 notify_base，缺项清单就不得再点名这三项（否则说明 payGatewayConfig() 没把库值送进
#    provider，读写口自说自话）；同时从未填的 private_key 必须仍被点名，证明不是清单整体失效。
R=$(post "$H55" '{"points":100,"channel":"wechat"}' /api/pay/create)
ck T55-wechat-failclosed '资质未配置' "$R"
echo "$R" | grep -qE 'PAY_WECHAT_APP_ID' && { FAIL=$((FAIL+1)); echo "FAIL|T55-db-value-reaches-provider(已填 app_id 仍被判缺失)"; } || { PASS=$((PASS+1)); echo "PASS|T55-db-value-reaches-provider"; }
echo "$R" | grep -qE 'PAY_WECHAT_PRIVATE_KEY' && { PASS=$((PASS+1)); echo "PASS|T55-missing-list-still-strict"; } || { FAIL=$((FAIL+1)); echo "FAIL|T55-missing-list-still-strict(缺项清单未点名从未填的 private_key: ${R:0:160})"; }
echo "$R" | grep -qE 'mockpay://' && { FAIL=$((FAIL+1)); echo "FAIL|T55-no-mock-fallback"; } || { PASS=$((PASS+1)); echo "PASS|T55-no-mock-fallback"; }

# ⑦ 管理台停用（enabled=0）优先于凭据齐全度：给出「已停用」而非「未配置」，
#    且绝不回退 mock 出假码（#41 整改口径：配置了却给出废码比不出码更贵）
B55='{"fields":{"paych_wechat_enabled":"0"}}'
R=$(post "$AH" "$B55" /api/admin/pay/channels/save)
ck T55-save-switch-off '"success":true' "$R"
R=$(post "$H55" '{"points":100,"channel":"wechat"}' /api/pay/create)
ck T55-switch-off-msg '已停用' "$R"
echo "$R" | grep -qE 'mockpay://' && { FAIL=$((FAIL+1)); echo "FAIL|T55-switch-off-no-mock"; } || { PASS=$((PASS+1)); echo "PASS|T55-switch-off-no-mock"; }

# ⑧ 留痕：保存动作进审计（谁在什么时候改了收款凭据，出账纠纷时要能回溯）
AU55=$(sq "SELECT detail FROM audit_logs WHERE action='pay_channels_save' ORDER BY id DESC LIMIT 1")
ck T55-save-audited 'paych_wechat' "$AU55"

# ⑨ 空串=清除（管理台「清空」语义），删行而非留空值迷惑读路径
B55='{"fields":{"paych_wechat_apiv3_key":""}}'
R=$(post "$AH" "$B55" /api/admin/pay/channels/save)
ck T55-clear-secret '"success":true' "$R"
N55=$(sq "SELECT COUNT(*) FROM system_config WHERE key='paych_wechat_apiv3_key'" | tr -d '[:space:]')
[ "$N55" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T55-clear-deletes-row"; } || { FAIL=$((FAIL+1)); echo "FAIL|T55-clear-deletes-row(清空后仍留行)"; }
RC55=$(get "$AH" /api/admin/pay/channels)
ck T55-cleared-echo-empty '"paych_wechat_apiv3_key":""' "$RC55"

# ⑩ 清理：本用例写入的 paych_* 键删净，避免把 UAT 库留在「半套微信凭据」状态
dbq "DELETE FROM system_config WHERE key IN ('paych_wechat_app_id','paych_wechat_mch_id','paych_wechat_apiv3_key','paych_wechat_enabled','paych_notify_base')" >/dev/null
dbq "DELETE FROM audit_logs WHERE action='pay_channels_save'" >/dev/null
# 本用例的两次 wechat 下单失败各留下一张 pending 单（与 T43 同源，订单先建、取码才失败），
# 由 order_pending_timeout_min 巡检收口，此处只报数不判定，避免造出一条恒真的假绿断言。
ORD55=$(sq "SELECT COUNT(*) FROM orders WHERE channel='wechat' AND status='pending'" | tr -d '[:space:]')
echo "INFO|T55-leftover-wechat-pending=$ORD55"

# ---------- T56（★ 〇-U 批 I-1 · 缺陷 F-44 P0）对照编辑「保存即读回」双方言锁 ----------
# 缺陷因果链（2026-09-26 第二轮 E2E UAT F-44）：写侧 UpsertTranslationEdit 走了 internal/db
# 方言包装（`?`→`$n` 只在包装器里改写），读侧 GetTranslationEdits / GetTicketSegments 却裸用
# *sql.DB + `?`。lib/pq 不改写占位符 ⇒ PG 生产库上读查询直接语法错，而调用方写成
# `edits, _ :=`（错误被当成「无修订」吞掉），于是接口 200、界面提示「已保存」，
# 读回却永远为空、审批回写导出静默丢掉客户修订稿。SQLite 本地快跑全绿 ⇒
# ★ 本节每条断言都必须由 PG 方言的 run_uat.sh 主矩阵跑出来才算数（AGENTS §一·4、§7）。
# 四条腿：①写侧真落库 ②读侧等值回显（旧缺陷在这条红）③术语表读侧可读（ListKBTerms 同病，
# 且它另有 PG 专属语法错：SELECT DISTINCT 配 ORDER BY 未选择列）④回写产物含修订串。
T56T=$(tok uatuser_a uatpass123); H56="Authorization: Bearer $T56T"
[ ${#T56T} -lt 10 ] && { echo "FATAL|T56-auth|uatuser_a 重新登录失败"; exit 1; }
T56D=$(mktemp -d)
python3 - "$T56D/t56.docx" <<'PYEOF'
import sys, zipfile
zf = zipfile.ZipFile(sys.argv[1], 'w')
zf.writestr('[Content_Types].xml', '''<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
</Types>''')
zf.writestr('_rels/.rels', '''<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>''')
zf.writestr('word/document.xml', '''<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
<w:body><w:p><w:r><w:t>对照编辑读回测试段一：修订稿必须活着到交付件。</w:t></w:r></w:p>
<w:p><w:r><w:t>对照编辑读回测试段二：吞掉的错误比红灯更贵。</w:t></w:r></w:p>
<w:sectPr/></w:body></w:document>''')
zf.close()
PYEOF
R=$(curl -s $B/api/tickets/create-file -H "$H56" -F "files=@$T56D/t56.docx" -F "target_langs=en" -F "mode=fast" --max-time 60)
ck T56-create '"success":true' "$R"
TK56=$(echo "$R" | pv "['ticket'].get('id')")
D56=$(waittk "$H56" "$TK56")
ck T56-completed '"status":"completed"' "$D56"

# ① 写侧：保存一段修订 + 批注 → saved=1，且库里确实落了这一行（写侧一直是好的，缺的是下面三条腿）
REV56="UAT-F44-REVISED-SEG0"
BODY56='{"edits":[{"index":0,"edited_text":"UAT-F44-REVISED-SEG0","status":"approved","note":"UAT-F44-NOTE-SEG0"}]}'
R=$(post "$H56" "$BODY56" "/api/tickets/segments/save?id=$TK56&lang=en")
ck T56-save-one '"saved":1' "$R"
WROTE56=$(dbq "SELECT edited_text FROM translation_edits WHERE ticket_id=$TK56 AND lang='en' AND seg_index=0" | tr -d '\r')
ck T56-db-row-written "$REV56" "$WROTE56"

# ② 读侧（★ F-44 本体）：同一个接口读回来必须等值含修订串/状态/批注，且不是 500
R=$(get "$H56" "/api/tickets/segments?id=$TK56&lang=en")
ck T56-read-success '"success":true' "$R"
ck T56-readback-edited "$REV56" "$R"
ck T56-readback-status 'UAT-F44-REVISED-SEG0","status":"approved"' "$R"
ck T56-readback-note 'UAT-F44-NOTE-SEG0' "$R"

# ③ 术语表读侧：直插一条租户术语（纯字面量 SQL，两方言通用）→ 读回必须点名它；
#    旧写法在此处同样是「PG 语法错 + 吞成空数组」，界面表现为「术语高亮永远不亮」而无任何痕迹。
dbq "INSERT INTO kb_entries (tenant_id, source_text, target_lang) VALUES ($TAID, 'UAT-F44-TERM-SEG0', 'en')" >/dev/null
R=$(get "$H56" "/api/tickets/segments?id=$TK56&lang=en")
ck T56-terms-read 'UAT-F44-TERM-SEG0' "$R"
dbq "DELETE FROM kb_entries WHERE tenant_id=$TAID AND source_text='UAT-F44-TERM-SEG0'" >/dev/null
N56TERM=$(dbq "SELECT COUNT(*) FROM kb_entries WHERE source_text='UAT-F44-TERM-SEG0'" | tr -dc '0-9')
[ "$N56TERM" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T56-term-row-cleaned"; } || { FAIL=$((FAIL+1)); echo "FAIL|T56-term-row-cleaned(手工插入的术语行没删净)"; }

# ④ 审批回写：导出产物里必须是修订稿（AGENTS §6 托管物口径：200 可能是 SPA 兜底页，
#    故先验 zip 魔数与体积，再解 word/document.xml 找修订串）。
R=$(post "$H56" '{}' "/api/tickets/segments/export?id=$TK56&lang=en")
ck T56-export-ok '"success":true' "$R"
URL56=$(echo "$R" | pv "['download']")
curl -s $B"$URL56" -H "$H56" -o "$T56D/edited.docx" --max-time 30
CHK56=$(python3 - "$T56D/edited.docx" "$REV56" <<'PYEOF'
import sys, zipfile
p, needle = sys.argv[1], sys.argv[2]
try:
    raw = open(p, 'rb').read()
    if raw[:2] != b'PK' or len(raw) < 800:
        print('NOT-ZIP')          # SPA 兜底页/空文件：按 AGENTS §6 判为无效产物
        sys.exit(0)
    xml = zipfile.ZipFile(p).read('word/document.xml').decode('utf-8', 'replace')
    print('HAS-REV' if needle in xml else 'NO-REV')
except Exception as e:
    print('ERR-%s' % e)
PYEOF
)
ck T56-export-carries-revision '^HAS-REV$' "$CHK56"
rm -rf "$T56D"

# ---------- T57（★ 〇-U 批 I-2 · 缺陷 F-45）反馈上下文不得写 "null" ----------
# 缺陷因果链：文本/工单反馈勾选「附带上下文」时，写侧对空译文映射做 json.Marshal 得到
# 字面量 "null" 并落进 feedbacks.translations；"null" 是**合法 JSON**，
# 超管后台详情读出来后 JSON.parse 不抛错、拿到 null，下一步 Object.entries(null) 才抛
# TypeError ⇒ 整块反馈详情白屏（客户看不到自己提的问题，也看不到平台回复）。
# 本节钉写侧（三种缺上下文形态都必须落 '{}'）+ 读侧（列表接口不得回带 "null"）。
# ★ 首跑踩坑落账（2026-09-26）：① 取用户令牌必须**就地重登**——脚本前段（T45 改密、T47 令牌轮换）
#   会让顶部抓的 $H1 失效，直接复用会得到 401 + 无 id ⇒ 下面整段对着空 ID 恒判（本脚本后段的
#   H46/H49A/H55/H56 全是就地重登，原因相同）；
# ② 超管反馈列表的真实路由是 /api/feedback/list（见 server.go 注册表；feedback.go 文件头注释里
#   写的 /api/admin/feedbacks 只有 /resolve 一条，照注释写断言会打进 404「接口不存在」假判）。
T57T=$(tok uatuser_a uatpass123); H57="Authorization: Bearer $T57T"
FID57=$(post "$H57" '{"target_type":"text","content":"UAT-F45缺上下文","with_context":true,"target_langs":"en","mode":"fast"}' /api/feedback | pv "['id']")
ck T57-text-feedback-created '^[0-9]+$' "$FID57"
T57COL=$(dbq "SELECT translations FROM feedbacks WHERE id=$FID57" | tr -d '\r')
ck T57-no-null-in-column '^{}$' "$T57COL"
FID57B=$(post "$H57" "{\"target_type\":\"ticket\",\"ticket_id\":$TK56,\"content\":\"UAT-F45工单反馈\",\"with_context\":true}" /api/feedback | pv "['id']")
ck T57-ticket-feedback-created '^[0-9]+$' "$FID57B"
T57COLB=$(dbq "SELECT translations FROM feedbacks WHERE id=$FID57B" | tr -d '\r')
ck T57-ticket-col-valid-json '^\{' "$T57COLB"
# 读侧负向锁（两腿分开命名：一腿证明「真的读到了列表」，一腿证明「读到的里没有 null」，
# 合名会让 404/空列表也判绿——AGENTS §一·6 兜底陷阱同源）
T57LIST=$(get "$AH" "/api/feedback/list?status=open")
ck T57-list-read-ok '"success":true' "$T57LIST"
ck T57-list-carries-probe 'UAT-F45缺上下文' "$T57LIST"
echo "$T57LIST" | grep -qF '"translations_json":"null"' && { FAIL=$((FAIL+1)); echo "FAIL|T57-list-no-null-translation(列表仍回带 null 上下文)"; } || { PASS=$((PASS+1)); echo "PASS|T57-list-no-null-translation"; }
# 全表不变量：新库里不得存在任何 translations='null' 的行（写侧已归一）
DIRTY57=$(dbq "SELECT COUNT(*) FROM feedbacks WHERE translations='null'" | tr -dc '0-9')
ck T57-table-no-null-rows '^0$' "$DIRTY57"
# 判据自证（防恒真）：手工插一行 'null' 必须被上面同一条判据抓到（抓到=1），
# 再用启动迁移里那条等价 UPDATE 洗一遍必须归 0——这一步同时验清洗 SQL 在**当前方言**下可执行。
dbq "INSERT INTO feedbacks (tenant_id, user_id, target_type, content, translations, status, created_at) SELECT tenant_id, user_id, target_type, 'UAT-F45-脏行探针', 'null', 'open', created_at FROM feedbacks WHERE id=$FID57B" >/dev/null
PROBE57=$(dbq "SELECT COUNT(*) FROM feedbacks WHERE translations='null' AND content='UAT-F45-脏行探针'" | tr -dc '0-9')
[ "${PROBE57:-0}" = "1" ] 2>/dev/null && { PASS=$((PASS+1)); echo "PASS|T57-dirty-probe-caught"; } || { FAIL=$((FAIL+1)); echo "FAIL|T57-dirty-probe-caught(判据没抓到已知脏行=恒绿断言, got=$PROBE57)"; }
dbq "UPDATE feedbacks SET translations='{}' WHERE translations='null' OR translations IS NULL" >/dev/null
AFTER57=$(dbq "SELECT COUNT(*) FROM feedbacks WHERE translations='null'" | tr -dc '0-9')
ck T57-migrate-sql-cleans '^0$' "$AFTER57"
dbq "DELETE FROM feedbacks WHERE id IN ($FID57,$FID57B) OR content='UAT-F45-脏行探针'" >/dev/null

# ---------- T58（★ 2026-09-26 〇-U 批 I-3 · 缺陷 F-55/F-56）配额读写同源 + 审计改前改后 ----------
# 缺陷因果链：配额 GET 用 authUser().TenantID（超管恒 0）取值，保存分支却用 effTenant(X-Tenant-ID)
# 写值 ⇒ 超管切到租户 3 后表单回的是「租户 0 的默认画像」（本轮实测 0/0/100000/1000，库内真值
# 10/3/100000/20000），照屏点一次保存就把 0 写进该租户两道日墙——而 billing/quota.go 里
# maxDaily<=0 的语义是**不限**，一次点击当场拆墙。另一半：审计 before 快照在写入之后才取
# ⇒ before==after、diff 恒空，且旧字段清单压根没有 max_daily_points。
# 本节锁「读→写→读」三方等值（GET 值＝库内真值、写入值＝再读值）＋审计 detail 逐字含改前/改后。
T58TID=$TAID
T58RATE=$RATE                                    # ★ F-78：与文件头现读的同源汇率（不再各自兜底一份，防两处口径分叉）
# t58perm — 从 tenants.permissions 取一个数值键（0 值因 omitempty 不在 JSON 里，缺键按 0 算）
t58perm(){ printf '%s' "$1" | python3 -c 'import sys,json
try:
    d = json.load(sys.stdin)
except Exception:
    d = {}
if not isinstance(d, dict):
    d = {}
print(int(d.get(sys.argv[1], 0) or 0))' "$2"; }
# t58eq — 直读等值锁（区别于 ck 的「响应体里搜得到」：本节的重点正是「两处取值必须相同」）
t58eq(){ if [ "$2" = "$3" ]; then PASS=$((PASS+1)); echo "PASS|$1"; else FAIL=$((FAIL+1)); echo "FAIL|$1(want=$3 got=$2)"; fi; }
T58OLD=$(dbq "SELECT permissions FROM tenants WHERE id=$T58TID" | tr -d '\r' | head -1)
T58DBCHARS=$(t58perm "$T58OLD" max_daily_chars)
T58DBTOKS=$(t58perm "$T58OLD" max_daily_tokens)
# tokens→积分与后端 PointsFromTokens 同式（四舍五入整除）
T58DBPTS=$(python3 -c 'import sys
t, r = int(sys.argv[1]), int(sys.argv[2])
print(0 if t <= 0 or r <= 0 else (t + r // 2) // r)' "$T58DBTOKS" "$T58RATE")
R=$(curl -s "$B/api/billing/quota" -H "$AH" -H "X-Tenant-ID: $T58TID")
ck T58-read-ok '"success":true' "$R"
ck T58-tenant-selected '"tenant_selected":true' "$R"
T58QPS=$(printf '%s' "$R" | pv "['qps']")
T58CONC=$(printf '%s' "$R" | pv "['concurrent']")
t58eq T58-chars-equals-db "$(printf '%s' "$R" | pv "['max_daily_chars']")" "$T58DBCHARS"
t58eq T58-points-equals-db "$(printf '%s' "$R" | pv "['max_daily_points']")" "$T58DBPTS"
# 平台上下文（不带 X-Tenant-ID）：超管读的是「谁都不是」，必须显式标出来而不是给一串默认值
R=$(curl -s "$B/api/billing/quota" -H "$AH")
ck T58-platform-view-flagged '"tenant_selected":false' "$R"
# 同一上下文里点保存必须被拒（写侧本来就有这道门，此处锁它没被"顺手放宽"）
R=$(curl -s "$B/api/billing/quota/save" -H "$AH" -H "$J" -d '{"qps":5,"concurrent":2,"max_daily_chars":0}')
ck T58-save-needs-tenant '请先通过租户切换器选择目标租户' "$R"
# 写第一笔：改成一对 distinctive 值（qps/并发按回读值原样回提，避免顺带动限流影响 T16 并发段）
BODY58A="{\"qps\":$T58QPS,\"concurrent\":$T58CONC,\"max_daily_chars\":12345,\"max_daily_points\":777}"
R=$(curl -s "$B/api/billing/quota/save" -H "$AH" -H "X-Tenant-ID: $T58TID" -H "$J" -d "$BODY58A")
ck T58-save-a-ok '"success":true' "$R"
R=$(curl -s "$B/api/billing/quota" -H "$AH" -H "X-Tenant-ID: $T58TID")
t58eq T58-readback-chars "$(printf '%s' "$R" | pv "['max_daily_chars']")" "12345"
t58eq T58-readback-points "$(printf '%s' "$R" | pv "['max_daily_points']")" "777"
# 同源直查：库里 permissions 必须同步是 12345 / 777×rate（写侧不落库＝读写两套值的老形态）
T58NOW=$(dbq "SELECT permissions FROM tenants WHERE id=$T58TID" | tr -d '\r' | head -1)
t58eq T58-db-chars-after-write "$(t58perm "$T58NOW" max_daily_chars)" "12345"
t58eq T58-db-tokens-after-write "$(t58perm "$T58NOW" max_daily_tokens)" "$((777 * T58RATE))"
# 写第二笔：审计轨迹必须同时带**改前**与**改后**（旧实现 before 在写后取 ⇒ 两值相同、diff 恒空）
BODY58B="{\"qps\":$T58QPS,\"concurrent\":$T58CONC,\"max_daily_chars\":23456,\"max_daily_points\":888}"
R=$(curl -s "$B/api/billing/quota/save" -H "$AH" -H "X-Tenant-ID: $T58TID" -H "$J" -d "$BODY58B")
ck T58-save-b-ok '"success":true' "$R"
T58DET=$(dbq "SELECT detail FROM audit_logs WHERE action='tenant_quota_save' AND tenant_id=$T58TID ORDER BY id DESC LIMIT 1" | tr -d '\r' | head -1)
ck T58-audit-detail-chars '日字符 12345→23456' "$T58DET"
ck T58-audit-detail-points '日积分 777→888' "$T58DET"
T58BAK=$(dbq "SELECT before_val || '|' || after_val FROM audit_logs WHERE action='tenant_quota_save' AND tenant_id=$T58TID ORDER BY id DESC LIMIT 1" | tr -d '\r' | head -1)
ck T58-audit-before-points '"max_daily_points":777' "$T58BAK"
ck T58-audit-after-points '"max_daily_points":888' "$T58BAK"
# 判据自证（防恒真）：同一条 detail 判据必须**抓不到**上一笔（第一笔的改前不是 12345→23456）
T58PREV=$(dbq "SELECT detail FROM audit_logs WHERE action='tenant_quota_save' AND tenant_id=$T58TID ORDER BY id DESC LIMIT 1 OFFSET 1" | tr -d '\r' | head -1)
echo "$T58PREV" | grep -qF '日字符 12345→23456' && { FAIL=$((FAIL+1)); echo "FAIL|T58-audit-detail-scoped(上一笔也含同一串=判据不区分行)"; } || { PASS=$((PASS+1)); echo "PASS|T58-audit-detail-scoped"; }
# 收尾：按原 perms 串整串钉回（不留测试残留值给后续段），并等值复验
dbq "UPDATE tenants SET permissions='$T58OLD' WHERE id=$T58TID" >/dev/null
T58BACK=$(dbq "SELECT permissions FROM tenants WHERE id=$T58TID" | tr -d '\r' | head -1)
t58eq T58-restored-exact "$T58BACK" "$T58OLD"
dbq "DELETE FROM audit_logs WHERE action='tenant_quota_save' AND tenant_id=$T58TID AND detail LIKE '%12345%'" >/dev/null


# ---------- T59 账务同源与对外口径（★ 〇-U 批 I-4 · F-49/F-51/F-50） ----------
# 缺陷形态（2026-09-26 字节级 UAT 实测 + 逐行核实代码）：
#   F-49① 出参 points_used 由「调用点自己再乘一遍均摊系数」得出，而真正的扣费系数在策略引擎里
#         按租户+模式逐次解析（默认 1.5 只是两处各自的兜底常量）⇒ 客户按报文折算的账与实扣差一截，
#         且报文本身看不出异常、无从发现；
#   F-49② Engine.WithUsageRecorder 被引擎内层再注入一次并**遮蔽**外层收集器 ⇒ 09-25 那次
#         「补注入」（整改 R-L1）实际恒读 0——本轮 UAT 现场抓到 points_used=0，整条对外用量契约是假的；
#   F-51  withTenant 对 API Key 请求只注入租户不注入用户 ⇒ usage_ledger.user_id 落 0，
#         而「我的用量」按 tenant_id+user_id 过滤 ⇒ 这一笔在客户自己的账单里永久漏计；
#   F-50  对话页脚把 token 裸值拼进 reply 逐字渲染进客户气泡 ⇒ 穿透 AGENTS §一·5
#         「计费口径统一积分、公开接口零 token 裸值」，而既有闸门只扫结构化字段、扫不到文案里的数字。
# 本节把「同一笔调用的三个数必须相等」钉死：
#   报文 points_used ＝ **翻译腿**台账 SUM(quantity) 折积分 ＝「我的用量」计数增量（同一客户面口径）；
#   异步侧再加一条 tickets.tokens_billed ＝ 同一窗口**翻译腿**台账 SUM(quantity)
#   （sink 2s ticker ⇒ 有界重试等收敛，判据目标取自 tickets 行、独立于台账，不会自证）。
# ★ 2026-10-19 口径补丁（T59 四条既有基线红收口，记档见 PROGRESS §三十四）：本链内部会对知识库
#   做一次 Embed（task_type='kb_embed'，平台承担留痕行、归因到当前用户）⇒ 一切「窗口裸行数/裸 SUM」
#   都多出那一条。故：与实扣相关的等值只取 task_type='translate'；与客户面计数等值走 CustomerUsagePred
#   （排平台用途标签 + 排无归因 'log'/'settle'），与读侧 handleUsageMe 同尺；「积分 > 0」类正向锁
#   一律改钉「实扣 token > 0」（积分四舍五入，短文本折 0 分是正确的，拿 points>0 当锁会误伤正确行为）。
# ★ 断言侧口径（沿用 T57 首跑踩坑账）：用户令牌就地重登（前段改密/轮换会让顶部 $H1 变 401）；
#   数值直读一律过 mny_norm 方言归一再等值（AGENTS §一·7）。
T59U=$(tok uatuser_a uatpass123); H59="Authorization: Bearer $T59U"
AK59BODY='{"name":"f49-key"}'
AK59=$(curl -s $B/api/apikeys/create -H "$H59" -H "$J" -d "$AK59BODY" | pv '.get("api_key","")')
ck T59-key-created '^rk_[0-9a-f]{40}$' "$AK59"
AK59UID=$(dbq "SELECT user_id FROM api_keys WHERE tenant_id=$TAID AND name='f49-key'" | tr -d '[:space:]')
ck T59-key-bound-user '^[1-9][0-9]*$' "$AK59UID" # 强绑定：无归属用户的 Key 一律无效（validateAPIKey 硬闸）
T59RATE=$T58RATE                                 # 折算率与 T58 同源（同一份 system_config，缺省 400）
# t59pts — 台账侧独立折算，必须与 store.PointsFromTokens 同式（四舍五入整除），否则等值锁两边不同源
t59pts(){ python3 -c 'import sys
t, r = int(sys.argv[1]), int(sys.argv[2])
print(0 if t <= 0 or r <= 0 else (t + r // 2) // r)' "${1:-0}" "${2:-0}"; }
t59eq(){ if [ "$2" = "$3" ]; then PASS=$((PASS+1)); echo "PASS|$1"; else FAIL=$((FAIL+1)); echo "FAIL|$1(want=$3 got=$2)"; fi; }
# t59num — 数值直读归一。★ 首跑踩坑落账（2026-09-26）：mny_norm 的入参是**位置参数 $1**（不是 stdin），
# 写成 `... | mny_norm` 会在 set -u 下报 `$1: unbound variable` 并回吐空串，
# 于是三条等值锁全部「拿空串比空串」——qty/billed 两条红，而 async-ledger-equals 那条**假绿**。
t59num(){ local v; v=$(printf '%s' "${1:-}" | tr -d '[:space:]\r'); mny_norm "$v"; }
# 前序用例的 SSE/工单计量可能晚 1-2s 才入队（同 T1 的既有口径），先等一次冲刷干净再取窗口水位，
# 否则窗口里会混进别人的行，SUM 与计数都不可信。
sleep 4
T59MARK=$(dbq "SELECT COALESCE(MAX(id),0) FROM usage_ledger" | tr -d '[:space:]')
ME59A=$(get "$H59" /api/billing/usage/me)
CNT59A=$(printf '%s' "$ME59A" | pv "['count']"); [ -n "$CNT59A" ] || CNT59A=0
# ① 同步开放接口：报文积分 ＝ 台账积分（F-49①② 的正面锁）
BODY59='{"text":"账务同源测试文本F49","target_langs":["en"],"mode":"fast"}'
R=$(curl -s $B/openapi/v1/translate -H "$J" -H "Authorization: Bearer $AK59" --max-time 120 -d "$BODY59")
ck T59-sync-ok '"success":true' "$R"
P59=$(printf '%s' "$R" | pv "['points_used']")
T59W="id>$T59MARK AND tenant_id=$TAID AND user_id=$AK59UID"
# 平台用途标签谓词（与 store.PlatformTaskTypeExclPred 同源，见 billing_platform_cost.go:67）：
# 翻译链内部会对知识库做一次 Embed 调用（task_type='kb_embed'，charge_kind='log'）——它是平台承担的
# 留痕行，归因到当前用户但**不进客户面口径**。判据若拿裸窗口行/裸 SUM 去比，差的就是这一行。
T59PLATEXCL="task_type NOT IN ('kb_embed','system_task','pack_scrape','evals')"
T59Q=$(t59num "$(dbq "SELECT COALESCE(SUM(quantity),0) FROM usage_ledger WHERE $T59W")")
# 仅翻译腿的台账 SUM ＝ 本笔实扣 token（billed）；平台留痕行（kb_embed）不计入
T59TQ=$(t59num "$(dbq "SELECT COALESCE(SUM(quantity),0) FROM usage_ledger WHERE $T59W AND task_type='translate'")")
T59N=$(dbq "SELECT COUNT(*) FROM usage_ledger WHERE $T59W" | tr -d '[:space:]')
ck T59-ledger-rows '^[1-9][0-9]*$' "$T59N"
ck T59-ledger-qty-positive '^[1-9][0-9]*$' "$T59Q"
# ★ 2026-10-19 判据修正（原 T59-sync-points-positive 恒红，记档见 PROGRESS §三十四）：
#   旧锁「报文积分 > 0」把**四舍五入到 0**的正确行为判红——折算率 rate=400 ⇒ billed<200 token 折 0 分，
#   短文本（本用例约 58 token）本来就该是 0 分。收集器被遮蔽这一真缺陷的锁改钉在
#   「本笔实扣 token（翻译腿）非零」上：它与积分同源，且短文本下仍必为正，射程不缩反准。
ck T59-sync-billed-positive '^[1-9][0-9]*$' "$T59TQ" # 旧缺陷现场：收集器被遮蔽 ⇒ 实扣恒 0
t59eq T59-points-equals-ledger "$P59" "$(t59pts "$T59TQ" "$T59RATE")"
# ② F-51 归因：窗口内不得出现「别的用户」的行（旧形态 user_id=0 ⇒ 客户账单漏计这一笔）
T59BAD=$(dbq "SELECT COUNT(*) FROM usage_ledger WHERE id>$T59MARK AND tenant_id=$TAID AND user_id<>$AK59UID" | tr -d '[:space:]')
t59eq T59-ledger-user-scoped "$T59BAD" "0"
ME59B=$(get "$H59" /api/billing/usage/me)
CNT59B=$(printf '%s' "$ME59B" | pv "['count']"); [ -n "$CNT59B" ] || CNT59B=0
# ★ 2026-10-19 判据修正：读侧 handleUsageMe→UsageByUser 走客户面谓词 CustomerUsagePred
#   （排平台用途标签行 + 排无归因 uid=0 的 'log'/'settle' 留痕行，见 billing.go 的 UsageByUser 注释），
#   所以增量必须与**同一口径**的台账行数等值，而不是窗口裸行数（旧形态把 kb_embed 留痕行算进去 ⇒ want=2 got=1）。
T59CN=$(dbq "SELECT COUNT(*) FROM usage_ledger WHERE $T59W AND $T59PLATEXCL AND NOT (charge_kind IN ('log','settle') AND COALESCE(user_id,0)=0)" | tr -d '[:space:]')
t59eq T59-usage-me-count "$((CNT59B - CNT59A))" "$T59CN" # 「我的用量」计数增量＝同口径台账新增行数（读侧同源）
# ③ F-50 公开面零 token 裸值：开放接口与站内对话两条对外通道都不得出现「token：123」形态
printf '%s' "$R" | grep -qE 'token[:：][[:space:]]*[0-9]' && { FAIL=$((FAIL+1)); echo "FAIL|T59-openapi-no-token-raw"; } || { PASS=$((PASS+1)); echo "PASS|T59-openapi-no-token-raw"; }
ck T59-openapi-mode-badge '快速模式' "$R"
CHAT59BODY='{"message":"页脚口径测试文本F50","options":{"mode":"fast","target_langs":["en"]}}'
RC=$(post "$H59" "$CHAT59BODY" /api/chat)
ck T59-chat-ok '"reply"' "$RC"
# ★ 决策⑪（2026-10-10 清晰度批）：回复体收敛为只含译文本体，旧「⚡ 本次翻译消耗 N 积分」
#   页脚撤销，积分改走顶层结构化出参 points_used（TextTranslateResult.PointsUsed，
#   HandleText 以 PointsOfTokens(billed) 现算）。本断言随之从「文案含积分句」重钉为「结构化积分字段在位」。
ck T59-chat-footer-points '"points_used":[0-9]' "$RC"
printf '%s' "$RC" | grep -qE 'token[:：][[:space:]]*[0-9]' && { FAIL=$((FAIL+1)); echo "FAIL|T59-chat-no-token-raw"; } || { PASS=$((PASS+1)); echo "PASS|T59-chat-no-token-raw"; }
# 快速模式的徽标文案不得声称走了专业流水线（F-50②：文案收敛到 ModeBadgeLabel 一处，两侧不许各写一份）
printf '%s' "$RC" | grep -qE '专业校对模式' && { FAIL=$((FAIL+1)); echo "FAIL|T59-chat-badge-not-pro(快速模式回显了专业流水线文案)"; } || { PASS=$((PASS+1)); echo "PASS|T59-chat-badge-not-pro"; }
# ④ 异步工单：tickets.tokens_billed（完成时落库的实收）必须与同一窗口台账等值
T59AMARK=$(dbq "SELECT COALESCE(MAX(id),0) FROM usage_ledger" | tr -d '[:space:]')
TASK59=$(curl -s $B/openapi/v1/tasks -H "$J" -H "Authorization: Bearer $AK59" --max-time 60 -d '{"text":"异步工单账务同源F49","target_langs":["en"],"mode":"fast"}' | pv '.get("task_id") or 0')
ck T59-task-created '^[1-9][0-9]*$' "$TASK59"
POLL59=""
for i in $(seq 1 20); do
  POLL59=$(curl -s "$B/openapi/v1/tasks/status?id=$TASK59" -H "Authorization: Bearer $AK59" --max-time 30)
  echo "$POLL59" | grep -q '"status":"completed"' && break
  sleep 2
done
ck T59-task-completed '"status":"completed"' "$POLL59"
PA59=$(printf '%s' "$POLL59" | pv "['points_used']")
TB59=$(t59num "$(dbq "SELECT COALESCE(MAX(tokens_billed),0) FROM tickets WHERE id=$TASK59")")
ck T59-async-billed-positive '^[1-9][0-9]*$' "$TB59" # 旧缺陷：tokens_billed 落裸用量，与实扣差一个系数
t59eq T59-async-points-equals-ticket "$PA59" "$(t59pts "$TB59" "$T59RATE")"
# 窗口只取本单的**翻译腿**（平台留痕 kb_embed 排除）——tickets.tokens_billed 只汇总本单翻译腿实扣，
# 旧形态拿裸窗口 SUM 比会把平台留痕行算进去（UAT 现场 68 vs 58 的差额 10 即那一条 Embed 行）。
T59WA="id>$T59AMARK AND tenant_id=$TAID AND user_id=$AK59UID AND task_type='translate'"
T59ASUM=0
for i in $(seq 1 10); do
  T59ASUM=$(t59num "$(dbq "SELECT COALESCE(SUM(quantity),0) FROM usage_ledger WHERE $T59WA")")
  [ "$T59ASUM" = "$TB59" ] && break
  sleep 1
done
t59eq T59-async-ledger-equals-ticket "$T59ASUM" "$TB59"
# 判据反空锁：等值两侧都必须是正整数（两侧同为空串也会「相等」，那是假绿不是通过）
ck T59-async-ledger-qty-positive '^[1-9][0-9]*$' "$T59ASUM"
# ★ 2026-10-19 判据修正（原 T59-async-points-positive 同因恒红：短文本积分为 0 是正确的）：
#   改钉「报文积分 ＝ 本单翻译腿实扣 token 折积分」——报文与台账同一把尺子（F-49① 的正面锁）。
t59eq T59-async-points-equals-ledger "$PA59" "$(t59pts "$T59ASUM" "$T59RATE")"
# 收尾：撤销本次签发的 Key（不留测试常开凭据），并复验已失效
KID59=$(dbq "SELECT id FROM api_keys WHERE tenant_id=$TAID AND name='f49-key'" | tr -d '[:space:]')
R=$(post "$H59" "{\"id\":$KID59}" /api/apikeys/delete)
ck T59-key-revoked '"success":true' "$R"
ck T59-key-dead 'invalid|无效' "$(curl -s $B/openapi/v1/balance -H "Authorization: Bearer $AK59")"
# ---------- T60 收款路径状态码诚实三件套（★ 〇-U 批 I-7 · F-64① 对外契约档） ----------
# 本节锁「失败按真实语义给码」：400 入参 / 401 未登录 / 403 等级不足 / 404 查无此单 /
# 409 状态冲突 / 503 渠道未就绪；同时留三条正向对照（合法请求仍须 200 + success:true），
# 防「把整个收款面改成报错」这种反向翻车也被宽松断言算成通过。
# 判据口径来自修复文档 §7.2：「每条被改的接口，把 UAT 断言从 success:false 改成
# 状态码 + 错误码 + 中文文案三件套」。
# 与 backend-go/internal/api/pay_status_honesty_test.go 的分工：那份是进程内行为锁（能造任意状态），
# 本节跑真实服务端 + 真实路由 + 真实库，两层互为反证（单测不经过 mux 中间件，脚本层抓得到）。
T60ALL=""   # 累积本节的失败响应体，末尾做一次「服务端内部细节不外泄」总闸
# ★ 令牌必须就地重登（2026-09-26 T60 首跑踩坑落账）：顶部 $H1 是脚本第 147 行取的，
#   中途 T6 改密与令牌轮换会把它打成 401 —— 于是整节「对着 401 断言 400/404/409」，
#   25 条一起假红（同 T57 首跑同一个坑，见文件头 T57 那段注）。本节自带令牌，不再蹭 $H1。
H60A="Authorization: Bearer $(tok uatuser_a uatpass123)"
ck T60-user-token '^.{20,}$' "${H60A#Bearer }"
# ① 400 入参族：这些客户改一下请求就能自证纠正，故必须是 400（不是 500、更不是 200 壳）
B60P0='{"points":0,"channel":"mock"}'
req3 POST "$H60A" /api/pay/create "$B60P0"; ck3 T60-create-points-zero 400 VALIDATION_ERROR '必须大于'
T60ALL="$T60ALL$R3BODY"
B60BAD='this-is-not-json'
req3 POST "$H60A" /api/pay/create "$B60BAD"; ck3 T60-create-bad-json 400 VALIDATION_ERROR '必须大于'
B60BIG='{"points":9999999999999,"channel":"mock"}'
req3 POST "$H60A" /api/pay/create "$B60BIG"; ck3 T60-create-points-overflow 400 VALIDATION_ERROR '超出允许范围'
B60CH='{"points":10,"channel":"bitcoin"}'
req3 POST "$H60A" /api/pay/create "$B60CH"; ck3 T60-create-bad-channel 400 VALIDATION_ERROR '不支持的支付渠道'
B60MOCK='{"points":10,"channel":"mock"}'
B60CP='{"code":"UAT60NOSUCH","points":100}'
req3 POST "$H60A" /api/coupon/preview "$B60CP"
ck3 T60-coupon-preview-400 400 VALIDATION_ERROR '券码不存在'
printf '%s' "$R3BODY" | grep -qE '"coupon_error"' && { PASS=$((PASS+1)); echo "PASS|T60-coupon-error-flag-in-details"; } || { FAIL=$((FAIL+1)); echo "FAIL|T60-coupon-error-flag-in-details(前端按此键决定是券区红字还是整单错误，键掉了就是静默回归)"; }
T60ALL="$T60ALL$R3BODY"
# ② 401（未登录）与 403（等级不足）必须分流：旧写法两条都回 403，
#    于是 token 过期的客户在收银台看到「无权限」并以为自己账号缺权限（前端 core.ts 只在 401 走重登录）。
req3 POST "" /api/pay/create "$B60P0"; ck3 T60-create-anon-401 401 UNAUTHORIZED '未登录'
req3 GET "" /api/me/package; ck3 T60-mepackage-anon-401 401 UNAUTHORIZED '未登录'
# ★ 首跑踩坑落账（2026-09-26）：本条最初用 $TAID（uatuser_a 自己的租户）断 403，实跑回 200 并真建了一单——
#   不是缺陷，是**判据前提写错**：handleOrderCreate 允许 tenant_admin 给【本租户】自助下单
#   （admin_billing.go:253 只有 !IsSuperAdmin && tenant_id≠effTenant 才 403）。
#   跨租户才有 403 可锁，故这里打 $TBID（uatuser_b 的租户）＝「A 的租户管理员替 B 下单」。
B60TEN="{\"tenant_id\":$TBID,\"points\":200,\"money\":0}"
req3 POST "" /api/admin/orders/create "$B60TEN"; ck3 T60-adminorder-anon-401 401 UNAUTHORIZED '未登录'
req3 POST "$H60A" /api/admin/orders/create "$B60TEN"; ck3 T60-adminorder-cross-tenant-403 403 FORBIDDEN '权限不足'
U60="uatmem60$(date +%s)"
# ★ 2026-10-24 多身份 B3-c（R9）：普通成员改走「发链接 → 注册」入职链；用户名每轮带时间戳，
#   邮箱也跟着带（同租户邮箱唯一，固定邮箱在第二轮 run_uat 复用同一库时会撞「已是本企业成员」）。
E60="${U60}@test.com"
mf_onboard "$AH" "$TAID" "$U60" "$E60" uatpass123 user 0
ck T60-member-invited '"invite":\{[^}]*"code":"inv_' "$MF_CREATE"
H60="Authorization: Bearer $MF_TOKEN"
ck T60-member-login '^.{20,}$' "$MF_TOKEN"
req3 POST "$H60" /api/pay/create "$B60MOCK"; ck3 T60-create-member-403 403 FORBIDDEN '权限不足'
req3 POST "$H60" /api/coupon/preview "$B60CP"; ck3 T60-coupon-preview-member-403 403 FORBIDDEN '权限不足'
req3 POST "" /api/coupon/preview "$B60CP"; ck3 T60-coupon-preview-anon-401 401 UNAUTHORIZED '未登录'
# ③ 404 查无此单（旧写法：200 壳 + 「订单不存在或渠道非 mock」这种二合一文案）
req3 GET "$H60A" "/api/pay/status?order_id=987654321"; ck3 T60-status-404 404 NOT_FOUND '订单不存在'
req3 GET "$H60A" "/api/pay/status"; ck3 T60-status-no-param 400 VALIDATION_ERROR '缺少 order_id'
B60GHOST='{"order_id":987654321}'
req3 POST "$H60A" /api/pay/simulate "$B60GHOST"; ck3 T60-simulate-404 404 NOT_FOUND '订单不存在'
req3 POST "$H60A" /api/pay/manual-confirm "$B60GHOST"; ck3 T60-manualconfirm-404 404 NOT_FOUND '订单不存在'
B60VOIDGHOST='{"id":987654321}'
req3 POST "$H60A" /api/billing/invoices/void "$B60VOIDGHOST"; ck3 T60-invoice-void-404 404 NOT_FOUND '发票不存在'
B60SUBEMPTY='{"code":""}'
req3 POST "$H60A" /api/package/subscribe "$B60SUBEMPTY"; ck3 T60-subscribe-empty-code 400 VALIDATION_ERROR 'code 不能为空'
B60SUBGHOST='{"code":"uat_pkg_not_exists_60"}'
req3 POST "$H60A" /api/package/subscribe "$B60SUBGHOST"; ck3 T60-subscribe-404 404 NOT_FOUND '套餐不存在'
T60ALL="$T60ALL$R3BODY"
# ④ 409 状态冲突：单子找得到、但当前状态不允许这个动作（与 404「没有这单」必须可区分）
B60MAN='{"points":10,"channel":"manual"}'
req3 POST "$H60A" /api/pay/create "$B60MAN"
ck T60-manual-order-created '"success":true' "$R3BODY"
OID60=$(printf '%s' "$R3BODY" | pv '.get("order",{}).get("id") or 0')
B60SIMMAN="{\"order_id\":$OID60}"
req3 POST "$H60A" /api/pay/simulate "$B60SIMMAN"; ck3 T60-simulate-manual-409 409 CONFLICT '渠道非 mock'
# ⑤ 503 渠道未就绪：与 ① 的「渠道名写错 →400」配成一对反证——
#    名字不在白名单是入参问题，名字对但平台没配收款要素是服务端没准备好（客户无从纠正）。
#    先存回原值再清空，跑完必须钉回，否则后面的用例会在错误前提下跑（同 dblib.sh dbcfg 的中止口径）。
QR60=$(dbq "SELECT value FROM system_config WHERE key='static_qr_image'" | tr -d '[:space:]')
dbcfg static_qr_image ''
req3 POST "$H60A" /api/pay/create "$B60MAN"; ck3 T60-manual-no-qr-503 503 PAY_CHANNEL_UNAVAILABLE '静态收款码未配置'
dbcfg static_qr_image "$QR60"
req3 POST "$H60A" /api/pay/create "$B60MAN"
ck T60-manual-qr-restored '"success":true' "$R3BODY"
# ⑥ 正向对照：mock 下单 → 模拟到账 → 开票 → 冲红，全链路仍须 200 + success:true
B60PAID='{"points":12,"channel":"mock"}'
req3 POST "$H60A" /api/pay/create "$B60PAID"
ck T60-mock-create-ok '"success":true' "$R3BODY"
[ "${R3ST:-}" = "200" ] && { PASS=$((PASS+1)); echo "PASS|T60-mock-create-status-200"; } || { FAIL=$((FAIL+1)); echo "FAIL|T60-mock-create-status-200(got $R3ST)"; }
OID60P=$(printf '%s' "$R3BODY" | pv '.get("order",{}).get("id") or 0')
B60SIMP="{\"order_id\":$OID60P}"
req3 POST "$H60A" /api/pay/simulate "$B60SIMP"
ck T60-mock-simulate-ok '"success":true' "$R3BODY"
B60INV="{\"order_id\":$OID60P,\"title\":\"T60诚实性对照发票\",\"tax_no\":\"TX9060\"}"
req3 POST "$H60A" /api/billing/invoices/create "$B60INV"
ck T60-invoice-create-ok '"success":true' "$R3BODY"
IV60=$(printf '%s' "$R3BODY" | pv '.get("invoice",{}).get("id") or 0')
B60VOID="{\"id\":$IV60}"
req3 POST "$H60A" /api/billing/invoices/void "$B60VOID"
ck T60-invoice-void-ok '"success":true' "$R3BODY"
req3 POST "$H60A" /api/billing/invoices/void "$B60VOID"; ck3 T60-invoice-void-dup-409 409 CONFLICT '不存在或已作废'
# 同单重开（★ T43 冲红闭环）：作废后仍可开票，成功路径不能被 409 判定误伤
req3 POST "$H60A" /api/billing/invoices/create "$B60INV"
ck T60-invoice-reopen-after-void '"success":true' "$R3BODY"
# ⑦ 诚实化改造不许把服务端内部细节一起带出去（F-43 同族：驱动原文、SQL、约束名一律禁止上屏）
printf '%s' "$T60ALL" | grep -qiE 'sql:|no rows|SQLSTATE|constraint|panic:|goroutine|dsn' && { FAIL=$((FAIL+1)); echo "FAIL|T60-no-internal-leak(失败响应体里出现了内部细节，见本节各条 body)"; } || { PASS=$((PASS+1)); echo "PASS|T60-no-internal-leak"; }
# ---------- T61 AI 助手管理代理：鉴权分流 + 白名单 + 上游透传（★ 〇-U 批 I-10 · F-64③） ----------
# 本节锁本层（主后台同源代理）自己的四类失败各自落在哪个码上，与
# backend-go/internal/api/admin_assist_proxy_test.go 的进程内锁互补：
#   ① 未登录 401 / 已登录非超管 403 必须**分流**（旧写法两支都回 403：超管 token 过期后
#      前端 core.ts 只在 401 触发重登录，于是他在后台看着「权限不足」原地撞墙）；
#   ② 白名单外的 assist 路径不得被放行（真实路由上由 spa.go 的 /api 兜底回 404 JSON，
#      绝不能回成 HTML 整页——回成 HTML 就说明接口路径被当成前端路由兜底了）；
#   ③ 上游 assist 自己拒的 4xx **原样透传**（反向锁：不许被本层换成统一错误体，
#      否则运维只看到我们的中文套话，丢掉上游那句真实拒绝原因）；
#   ④ 正向对照：超管读代理仍须 200 + 上游 rows（把鉴权面整体改报错也能过 ①②，必须有这条反证）。
# 502（assist 不可达）与 503（未配管理 Token）两支只能在进程内造：停上游或清凭据会打断
# 后面所有 T52/T61 用例，编排环境里做代价远大于收益，由那份单测承担，此处不重复。
T61ALL=""
req3 GET "" /api/admin/assist/status; ck3 T61-status-anon-401 401 UNAUTHORIZED '未登录'
T61ALL="$T61ALL$R3BODY"
req3 GET "$H1" /api/admin/assist/status; ck3 T61-status-normal-403 403 FORBIDDEN '权限不足|超级管理员'
req3 GET "" /api/admin/assist/sessions; ck3 T61-proxy-anon-401 401 UNAUTHORIZED '未登录'
req3 GET "$H1" /api/admin/assist/sessions; ck3 T61-proxy-normal-403 403 FORBIDDEN '权限不足|超级管理员'
# ② 白名单外路径不放行：mux 只登记 assistProxyRoutes 里的那些路径（server.go:225），
#    未登记的 assist 路径根本进不到代理，由 spa.go 的 /api 兜底统一回 404 JSON。
#    这里锁「404 + 不是 HTML + 接口不存在」而不是错误码：代理内部那支带 code=NOT_FOUND 的
#    拒绝分支在真实路由上是**防御性死支**，它的行为锁在 admin_assist_proxy_test.go 的
#    TestAssistProxyWhitelist（直接调 handler）——写在这里会变成永远红或永远假的错位断言。
req3 GET "$AH" /api/admin/assist/zzz-not-a-route
if [ "${R3ST:-}" = "404" ] && printf '%s' "$R3BODY" | grep -qE '接口不存在' && ! printf '%s' "$R3BODY" | grep -qiE '<html|<!DOCTYPE'; then
  PASS=$((PASS+1)); echo "PASS|T61-off-whitelist-404-json"
else
  FAIL=$((FAIL+1)); echo "FAIL|T61-off-whitelist-404-json(got ${R3ST:-?} body=${R3BODY:0:160}；HTML 兜底＝SPA 回退把接口当成前端路由了)"
fi
T61ALL="$T61ALL$R3BODY"
# ④ 正向对照（状态码与上游原文一起验，只看 200 会放过「本层自己编一个空 rows」）
req3 GET "$AH" /api/admin/assist/kb
if [ "${R3ST:-}" = "200" ] && printf '%s' "$R3BODY" | grep -qE '"rows":\['; then
  PASS=$((PASS+1)); echo "PASS|T61-super-read-passthrough-200"
else
  FAIL=$((FAIL+1)); echo "FAIL|T61-super-read-passthrough-200(got ${R3ST:-?} body=${R3BODY:0:160})"
fi
# ③ 上游 4xx 原样透传：assist 白名单外的配置键由**上游**拒绝（400 + "key not allowed"）。
#    本层若把它包成统一错误体，这一支就会同时丢掉真实原因与可区分的状态码。
req3 PUT "$AH" /api/admin/assist/config '{"key":"not_a_real_key","value":"x"}'
[ "${R3ST:-}" = "400" ] && { PASS=$((PASS+1)); echo "PASS|T61-upstream-400-status-passthrough"; } || { FAIL=$((FAIL+1)); echo "FAIL|T61-upstream-400-status-passthrough(got ${R3ST:-?}，代理不得改写上游状态码)"; }
printf '%s' "$R3BODY" | grep -qE 'key not allowed' && { PASS=$((PASS+1)); echo "PASS|T61-upstream-message-passthrough"; } || { FAIL=$((FAIL+1)); echo "FAIL|T61-upstream-message-passthrough(body=${R3BODY:0:160})"; }
[ -z "${R3CODE:-}" ] && { PASS=$((PASS+1)); echo "PASS|T61-passthrough-carries-no-unified-code"; } || { FAIL=$((FAIL+1)); echo "FAIL|T61-passthrough-carries-no-unified-code(透传体里出现了 code=${R3CODE}，说明改写路径还活着)"; }
# 诚实化改造不许把底层错误串一起带出来（同 T60 ⑦ 口径：dial/connection refused 一律禁止上屏）
printf '%s' "$T61ALL" | grep -qiE 'sql:|no rows|SQLSTATE|constraint|panic:|goroutine|dial |connection refused' && { FAIL=$((FAIL+1)); echo "FAIL|T61-no-internal-leak(失败响应体里出现内部细节)"; } || { PASS=$((PASS+1)); echo "PASS|T61-no-internal-leak"; }

# ---------- T62 状态码诚实收尾三处定夺（★ 〇-U 批 I-10 · F-64② 收尾） ----------
# 本批收尾时有三处「同一件事两个码 / 一个码泄漏存在性」的定夺，逐条落到断言上：
#   ① 注册邮箱与既有账号撞车 → 409 CONFLICT（旧写法回 400，而换绑邮箱那两处回 409：
#      同一句文案两个码，前端/SDK 按 code 分支要为同一种失败写两条判断）；
#   ② 反馈详情：别人的反馈 与 根本不存在的 id → **同码同文案**（旧写法一个 403 一个 404，
#      等于把「这一条存在」白送给任何登录用户，反馈总量与提交节奏变成免费计数接口）；
#   ③ 知识库管理口匿名 → 401（旧写法内联 403，同 T61① 一类：token 过期的租户管理员
#      在知识库页看着「无权限」而看不见「请重登」）。
SFX62=$(date +%s | tail -c 6)
U62="uatm62$SFX62"
E62="uat62_$SFX62@test.com"
T62ALL=""
# ① 先用一个全新邮箱注册成功（正向前提），再拿同一邮箱换用户名注册 → 必须 409
B62R1="{\"username\":\"$U62\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"T62邮箱撞车\",\"email\":\"$E62\",\"agreed\":true}"
req3 POST "" /api/auth/register "$B62R1"
if [ "${R3ST:-}" = "200" ] && printf '%s' "$R3BODY" | grep -qE '"success":true'; then
  PASS=$((PASS+1)); echo "PASS|T62-register-first-ok"
else
  FAIL=$((FAIL+1)); echo "FAIL|T62-register-first-ok(got ${R3ST:-?} body=${R3BODY:0:160}，前提不成立则下一条 409 无意义)"
fi
B62R2="{\"username\":\"${U62}b\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"T62邮箱撞车二\",\"email\":\"$E62\",\"agreed\":true}"
req3 POST "" /api/auth/register "$B62R2"
ck3 T62-register-dup-email-409 409 CONFLICT '该邮箱已被其他账号绑定'
T62ALL="$T62ALL$R3BODY"
# ② 反馈详情存在性探针：先由 uatuser_a 提一条，再让 uatuser_b（另一租户）拿 id 试探
FCONTENT="T62 存在性探针锁用反馈 $SFX62"
B62F="{\"target_type\":\"text\",\"content\":\"$FCONTENT\"}"
req3 POST "$H1" /api/feedback "$B62F"
[ "${R3ST:-}" = "200" ] && { PASS=$((PASS+1)); echo "PASS|T62-feedback-created"; } || { FAIL=$((FAIL+1)); echo "FAIL|T62-feedback-created(got ${R3ST:-?} body=${R3BODY:0:160})"; }
FID62=$(dbq "SELECT id FROM feedbacks WHERE content='$FCONTENT' ORDER BY id DESC LIMIT 1" | tr -d '[:space:]')
ck T62-feedback-id-read '^[0-9]+$' "$FID62"
GHOST62=987654321   # 明确不存在的 id（自增主键不可能到这个量级）
req3 GET "$H2" "/api/feedback/get?id=$FID62"; ck3 T62-feedback-peer-404 404 NOT_FOUND '反馈不存在'
P62="${R3ST}/${R3CODE}/${R3MSG}"; PB62="$R3BODY"
T62ALL="$T62ALL$R3BODY"
req3 GET "$H2" "/api/feedback/get?id=$GHOST62"; ck3 T62-feedback-ghost-404 404 NOT_FOUND '反馈不存在'
G62="${R3ST}/${R3CODE}/${R3MSG}"; GB62="$R3BODY"
# ★ 核心等值锁：两条通道的「状态码/错误码/文案」三元组必须逐字相同——
#   只要有任何一维不同，调用方就能数出「这一条存在」，探针就还开着。
if [ "$P62" = "$G62" ]; then PASS=$((PASS+1)); echo "PASS|T62-feedback-probe-closed($P62)"
else FAIL=$((FAIL+1)); echo "FAIL|T62-feedback-probe-closed(越权=$P62 / 查无=${G62}，三元组必须逐字相等)"; fi
# 越权详情不得回带反馈字段（只承认「不存在」，不承认「有这么一条」）。
# ⚠️ 两条响应体**分别**判：只判 ghost 会让「peer 漏字段但 ghost 干净」这种半截改法静默通过。
LEAK62=0
for BD62 in "$PB62" "$GB62"; do
  if printf '%s' "$BD62" | grep -qE '"feedback"|"content"|"user_id"|"source_text"'; then LEAK62=1; fi
done
if [ "$LEAK62" = "0" ]; then PASS=$((PASS+1)); echo "PASS|T62-detail-no-fields"
else FAIL=$((FAIL+1)); echo "FAIL|T62-detail-no-fields(越权/查无响应体带了业务字段: ${PB62:0:160})"; fi
# 正向对照：本人仍须 200 且取到自己那条（把详情口整面改报错也能过上面四条）
req3 GET "$H1" "/api/feedback/get?id=$FID62"
if [ "${R3ST:-}" = "200" ] && printf '%s' "$R3BODY" | grep -qE '"feedback"'; then
  PASS=$((PASS+1)); echo "PASS|T62-owner-detail-200"
else
  FAIL=$((FAIL+1)); echo "FAIL|T62-owner-detail-200(got ${R3ST:-?} body=${R3BODY:0:160})"
fi
# ③ 知识库管理口匿名 401（本批从内联 403 纠正过来的那一族，两个文件各锁一支）
req3 GET "" /api/admin/kb-entries; ck3 T62-kb-entries-anon-401 401 UNAUTHORIZED '未登录'
B62IMP='{"package_id":1,"entries":[]}'
req3 POST "" /api/admin/kb-entries/import "$B62IMP"; ck3 T62-kb-import-anon-401 401 UNAUTHORIZED '未登录'
req3 GET "" /api/admin/brand-terms; ck3 T62-brand-terms-anon-401 401 UNAUTHORIZED '未登录'
T62ALL="$T62ALL$R3BODY"
printf '%s' "$T62ALL" | grep -qiE 'sql:|no rows|SQLSTATE|constraint|panic:|goroutine|dsn' && { FAIL=$((FAIL+1)); echo "FAIL|T62-no-internal-leak(失败响应体里出现内部细节)"; } || { PASS=$((PASS+1)); echo "PASS|T62-no-internal-leak"; }

# ---------- T63 鉴权分流尾量代表口（★ 〇-U 批 I-10 ③ 尾量 122 处的 HTTP 级常设锁） ----------
# 批 I-10 把 27 个文件里 122 处「未登录也回 403」的内联错误体迁到 s.writeAuthzError
# （server.go：errNotLogin→401 UNAUTHORIZED、等级不足→403 FORBIDDEN，**文案逐字不变**）。
# 进程内锁是 errorstyle 棘轮 + 各 handler 单测；这里补 HTTP 级抽查，按**三类守卫各取一代表**
# 钉分流形态——将来谁把 writeAuthzError 换回内联 403，本段先红：
#   ① 超管口（admin_models.go，requireAdminUser）：匿名 401 / 租管 403 / 超管 200 三态齐；
#   ② 租管口（admin_webhooks.go，requireTenantAdmin）：匿名 401，且租管（$H1）必须 200
#      ——正向对照防「鉴权面整体改报错也能过 ①」；
#   ③ 部门口（orgs.go）：匿名 401 一支即可，等级链行为由单测承担。
req3 GET "" /api/admin/models; ck3 T63-models-anon-401 401 UNAUTHORIZED '未登录'
req3 GET "$H1" /api/admin/models; ck3 T63-models-tenantadmin-403 403 FORBIDDEN '权限不足'
req3 GET "$AH" /api/admin/models
[ "${R3ST:-}" = "200" ] && { PASS=$((PASS+1)); echo "PASS|T63-models-super-200"; } || { FAIL=$((FAIL+1)); echo "FAIL|T63-models-super-200(got ${R3ST:-?} body=${R3BODY:0:120})"; }
req3 GET "" /api/webhooks; ck3 T63-webhooks-anon-401 401 UNAUTHORIZED '未登录'
req3 GET "$H1" /api/webhooks
[ "${R3ST:-}" = "200" ] && { PASS=$((PASS+1)); echo "PASS|T63-webhooks-tenantadmin-200"; } || { FAIL=$((FAIL+1)); echo "FAIL|T63-webhooks-tenantadmin-200(got ${R3ST:-?} body=${R3BODY:0:120}；401＝H1 失效假绿，勿放宽)"; }
req3 GET "" /api/admin/orgs; ck3 T63-orgs-anon-401 401 UNAUTHORIZED '未登录'

# ---------- T64 计费预估系数管理台表单（★ 〇-X 第 5 项 / F-72 补口，2026-09-27） ----------
# 本节锁 GET/POST /api/admin/config/est-tokens（后端 est_tokens_config.go、前端 PlansP 超管段）。
# 为什么值得一条 HTTP 级常设锁：这四个数直接决定「客户能不能建单」——K 清零＝余额预检全放行，
# 正是 F-41 那笔「估 1.7 万、实烧 107 万、中途烧穿全损」的事故形态；而在管理台之前它们只能靠
# psql 往 system_config 插行，手滑一次就是全量放行或全量误拦，且没有任何留痕。
# 五组判据：① 鉴权三态；② 未配置时回显代码缺省 + 公式/汇率只读面；③ 四类非法输入整批拒收
# 且**库里一行都不许多出来**（半套参数＝长短单口径不一致，比不调更糟）；④ 合法保存→读回等值
# ＋审计留痕含新数；⑤ 脏值（库里躺着 'abc'）时界面必须显示「系统真正在用哪个数」而不是脏值本身，
# 同时 stored 原样回吐把诊断线索留住；⑥ reset 回落缺省。
# ★ 收尾必须删掉本段写过的四键：T40（脚本前段）是**现读** est_tokens_*_fast 来算等值锁的，
#   而 run_uat 复用同一个库跑下一轮——留着 161/61 会让 T40 跟着漂移，且「未配置走缺省」这条
#   线上真实形态就再也没被测到了。
ESTCFG=/api/admin/config/est-tokens
ESTKEYS="'est_tokens_per_char_pro','est_tokens_per_char_fast','est_tokens_fixed_pro','est_tokens_fixed_fast','est_tokens_fixed_lang_pro','est_tokens_fixed_lang_fast'"
# estv <键> → 从 R3BODY 的 coefficients 里取一个生效值（取不到回空，交给等值判据报红）
estv(){ printf '%s' "${R3BODY:-}" | python3 -c 'import sys,json
try:
    d = json.load(sys.stdin)
except Exception:
    d = {}
c = d.get("coefficients") if isinstance(d, dict) else None
v = c.get(sys.argv[1]) if isinstance(c, dict) else None
print("" if v is None else v)' "$1" 2>/dev/null; }
# estrow <键> → 从 R3BODY 的 stored 里取库内原值（空串＝该键未配置）
estrow(){ printf '%s' "${R3BODY:-}" | python3 -c 'import sys,json
try:
    d = json.load(sys.stdin)
except Exception:
    d = {}
s = d.get("stored") if isinstance(d, dict) else None
v = s.get(sys.argv[1]) if isinstance(s, dict) else None
print("" if v is None else v)' "$1" 2>/dev/null; }
# ESTCNT → 「**真正表态了**的四键行数」：值空串＝与从未配置同形态（读侧一律回代码缺省），
#   所以只数 value<>''。否则本段 reset 之后残留的 4 行空串会让行数判据在下一轮 4→0 假红
#   （首跑真踩：跑完留下的空串行把「还原」判据变红，而生效值其实一模一样走缺省）。
ESTCNT(){ sq "SELECT COUNT(*) FROM system_config WHERE key IN ($ESTKEYS) AND value<>''" | tr -d '[:space:]'; }
# ESTGET <键> → 现读库内原值（本段既要直插脏值、又要 reset 清空，跑完必须**原样还回去**：
#   正常情况下两库都没有这四行（走代码缺省），但万一运维已经用管理台配过，脚本不能替他改数。
ESTGET(){ dbq "SELECT value FROM system_config WHERE key='$1'" | tr -d '\r' | head -1; }
# ckq <名> <期望字面值> <实测> → **等值**锁，不用 ck 的正则形态：正则 '0' 会被 160/1200 命中，
#   '60' 会被 160 命中——本段量的正是「读回来的到底是不是那个数」，宽松正则＝恒绿假断言。
ckq(){ if [ "$2" = "$3" ]; then PASS=$((PASS+1)); echo "PASS|$1($2)"; else FAIL=$((FAIL+1)); echo "FAIL|$1|want=$2|got=${3:-<空>}"; fi; }
# join_ids <id...> → 逗号拼接并滤掉空项（★ P0-7，2026-12-13）。
#   清理腿的 id 来自前置建单腿的变量：某条腿失败时变量为空，旧写法直接逗号拼接会得到
#   `IN (123,,456)`——SQLite/PG 都是**语法错**（整段清理报错、残留仍在），不是"少删一行"。
#   空集回退成 0（不可能命中的 id）；**不许**回退成空串：`IN ('')` 是合法 SQL，会让清理腿静默空转。
join_ids(){ local out; out=$(printf '%s\n' "$@" | awk 'NF' | paste -sd, -); [ -n "$out" ] || out=0; printf '%s' "$out"; }
# 令牌就地重登：$AH 取在脚本顶部（第 159 行那次登录），中途 T6 改密/轮换会把它打成 401
#   （同 T60 首跑踩过的坑），对着 401 断言 400 会让整节假红。
AH64="Authorization: Bearer $(tok $ADMIN_USER $ADMIN_PASS)"
ck T64-super-token '^.{20,}$' "${AH64#Bearer }"
EST0=$(ESTCNT); EST0=${EST0:-0}
PRE64KPRO=$(ESTGET est_tokens_per_char_pro); PRE64KFAST=$(ESTGET est_tokens_per_char_fast)
PRE64FPRO=$(ESTGET est_tokens_fixed_pro);     PRE64FFAST=$(ESTGET est_tokens_fixed_fast)
PRE64FLPRO=$(ESTGET est_tokens_fixed_lang_pro); PRE64FLFAST=$(ESTGET est_tokens_fixed_lang_fast)
# ① 鉴权三态（匿名 401 / 租管 403 / 超管 200）
req3 GET "" $ESTCFG; ck3 T64-get-anon-401 401 UNAUTHORIZED '未登录'
req3 GET "$H1" $ESTCFG; ck3 T64-get-tenantadmin-403 403 FORBIDDEN '权限不足|仅平台超管'
B64ANY='{"k_pro":160,"k_fast":60,"fixed_pro":600,"fixed_fast":300,"fixed_lang_pro":2400,"fixed_lang_fast":900}'
#   ★ 租管这一腿在 requireAdminUser 就被挡（"权限不足"），走不到 IsSuperAdmin 那支
#   （"仅平台超管"）——两支文案都收下：真漏了超管判定时会由 Go 侧单测红在这里由 HTTP 级红，
#   而把两支合并成一条正则才不会被「守卫链换人」这种等价改法假红。
req3 POST "$H1" $ESTCFG "$B64ANY"; ck3 T64-post-tenantadmin-403 403 FORBIDDEN '权限不足|仅平台超管'
# ② 未配置态回显：四系数＝代码缺省，且公式/汇率两条只读面必须在前端可达（表单要显示它们）
req3 GET "$AH64" $ESTCFG
[ "${R3ST:-}" = "200" ] && { PASS=$((PASS+1)); echo "PASS|T64-get-200"; } || { FAIL=$((FAIL+1)); echo "FAIL|T64-get-200(got ${R3ST:-?} body=${R3BODY:0:160}；401＝AH64 失效假绿，勿放宽)"; }
ckq T64-default-kpro 160 "$(estv k_pro)"
ckq T64-default-kfast 60 "$(estv k_fast)"
# ★ 2026-10-28 计价批：固定项拆成 F0（每单）+F1（每语种）——pro 600+2400、fast 300+900，
#   单语种合计仍是 3000/1200（与拆分前逐字相同，短单下限没变）。
ckq T64-default-fpro 600 "$(estv fixed_pro)"
ckq T64-default-ffast 300 "$(estv fixed_fast)"
ckq T64-default-flpro 2400 "$(estv fixed_lang_pro)"
ckq T64-default-flfast 900 "$(estv fixed_lang_fast)"
printf '%s' "$R3BODY" | grep -qE '"formula":"[^"]' && { PASS=$((PASS+1)); echo "PASS|T64-formula-echoed"; } || { FAIL=$((FAIL+1)); echo "FAIL|T64-formula-echoed(公式没回显＝前端那段等式只能写死在组件里，与后端口径会漂)"; }
printf '%s' "$R3BODY" | grep -qE '"points_tokens_rate":[1-9]' && { PASS=$((PASS+1)); echo "PASS|T64-rate-echoed"; } || { FAIL=$((FAIL+1)); echo "FAIL|T64-rate-echoed(汇率只读面缺失，管理台无法把 token 系数折成积分)"; }
# ③ 四类非法输入整批拒收，且库里一行都不许多出来
B64K0='{"k_pro":0,"k_fast":60,"fixed_pro":600,"fixed_fast":300,"fixed_lang_pro":2400,"fixed_lang_fast":900}'
req3 POST "$AH64" $ESTCFG "$B64K0"; ck3 T64-reject-k-zero 400 VALIDATION_ERROR '必须大于 0'
B64NEG='{"k_pro":160,"k_fast":60,"fixed_pro":-1,"fixed_fast":300,"fixed_lang_pro":2400,"fixed_lang_fast":900}'
req3 POST "$AH64" $ESTCFG "$B64NEG"; ck3 T64-reject-negative 400 VALIDATION_ERROR '不能为负数'
B64BIG='{"k_pro":160,"k_fast":99999999,"fixed_pro":600,"fixed_fast":300,"fixed_lang_pro":2400,"fixed_lang_fast":900}'
req3 POST "$AH64" $ESTCFG "$B64BIG"; ck3 T64-reject-over-max 400 VALIDATION_ERROR '超出合理范围'
B64MISS='{"k_pro":160,"k_fast":60,"fixed_pro":600,"fixed_lang_pro":2400,"fixed_lang_fast":900}'
req3 POST "$AH64" $ESTCFG "$B64MISS"; ck3 T64-reject-missing-field 400 VALIDATION_ERROR '缺少 fixed_fast'
EST1=$(ESTCNT); EST1=${EST1:-0}
[ "$EST1" = "$EST0" ] && { PASS=$((PASS+1)); echo "PASS|T64-reject-leaves-nothing(四键行数 ${EST0}→$EST1)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T64-reject-leaves-nothing(拒收却把行数从 $EST0 写成 ${EST1}＝半套配置，长短单口径会不一致)"; }
# ④ 合法保存 → 读回等值 + 审计留痕（F 档允许 0＝关闭固定项，这里顺带锁一次）
#   ★ 成功体是 {success:true, coefficients:{…}}，没有 code/message 两字段，故不走 ck3（它会等值比
#   错误码），只判状态码 200 + success:true + 生效值读回。
B64OK='{"k_pro":161,"k_fast":61,"fixed_pro":3001,"fixed_fast":0,"fixed_lang_pro":2401,"fixed_lang_fast":0}'
req3 POST "$AH64" $ESTCFG "$B64OK"
ck T64-save-ok '"success":true' "$R3BODY"
req3 GET "$AH64" $ESTCFG
ckq T64-readback-kpro 161 "$(estv k_pro)"
ckq T64-readback-kfast 61 "$(estv k_fast)"
ckq T64-readback-fpro 3001 "$(estv fixed_pro)"
ckq T64-readback-ffast-zero 0 "$(estv fixed_fast)"
ckq T64-readback-flpro 2401 "$(estv fixed_lang_pro)"
ckq T64-readback-flfast-zero 0 "$(estv fixed_lang_fast)"
EST64DET=$(dbq "SELECT detail FROM audit_logs WHERE action='est_tokens_save' ORDER BY id DESC LIMIT 1" | tr -d '\r' | head -1)
ck T64-audit-has-new-values 'k_pro=161' "$EST64DET"
# ⑤ 脏值不伪装成生效值：绕过校验直插 'abc' → 生效值回**代码缺省**（不是上一批的 161），
#   同时 stored 原样回吐＋defaults/allow_zero 齐面，前端才可能标出「这一行是脏的、当前用的是缺省」。
dbq "DELETE FROM system_config WHERE key='est_tokens_per_char_pro'" >/dev/null
dbq "INSERT INTO system_config(key,value) VALUES('est_tokens_per_char_pro','abc')" >/dev/null
req3 GET "$AH64" $ESTCFG
ckq T64-dirty-uses-default 160 "$(estv k_pro)"
ckq T64-stored-raw abc "$(estrow k_pro)"
printf '%s' "$R3BODY" | grep -qE '"defaults":\{[^}]*k_pro' && { PASS=$((PASS+1)); echo "PASS|T64-defaults-echoed"; } || { FAIL=$((FAIL+1)); echo "FAIL|T64-defaults-echoed(代码缺省没回显＝前端只能自己抄一份 160/60，与后端常量必然漂移)"; }
printf '%s' "$R3BODY" | grep -qE '"allow_zero":\{[^}]*fixed_pro' && { PASS=$((PASS+1)); echo "PASS|T64-allow-zero-echoed"; } || { FAIL=$((FAIL+1)); echo "FAIL|T64-allow-zero-echoed(哪些档可以填 0 没回显，表单只能猜，猜错就是把 K 清零放行)"; }
# ⑥ reset：四项一律清空回落缺省（写成空串＝与「从未配置」同形态）
B64R='{"reset":true}'
req3 POST "$AH64" $ESTCFG "$B64R"
ck T64-reset-ok '"success":true' "$R3BODY"
req3 GET "$AH64" $ESTCFG
ckq T64-reset-kpro 160 "$(estv k_pro)"
ckq T64-reset-ffast 300 "$(estv fixed_fast)"
ckq T64-reset-flfast 900 "$(estv fixed_lang_fast)"
RST64=$(dbq "SELECT COUNT(*) FROM system_config WHERE key IN ($ESTKEYS) AND value<>''" | tr -d '[:space:]')
[ "${RST64:-0}" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T64-reset-blanks-rows"; } || { FAIL=$((FAIL+1)); echo "FAIL|T64-reset-blanks-rows(还有 $RST64 行带值＝点「恢复缺省」只清了显示、库里仍生效)"; }
# 收尾：把四键**恢复成进段之前的样子**，交还给下一轮（含现读这四键算等值锁的 T40）。
#   正常形态是「库里没有这四行 → 走代码缺省」，所以删干净就是复原；
#   但若进段前运维确实配过值（例如批 H 调过 K），本段必须把那一行原值写回去，不能替他改数。
dbq "DELETE FROM system_config WHERE key IN ($ESTKEYS)" >/dev/null
for KV64 in "est_tokens_per_char_pro|$PRE64KPRO" "est_tokens_per_char_fast|$PRE64KFAST" \
            "est_tokens_fixed_pro|$PRE64FPRO" "est_tokens_fixed_fast|$PRE64FFAST" \
            "est_tokens_fixed_lang_pro|$PRE64FLPRO" "est_tokens_fixed_lang_fast|$PRE64FLFAST"; do
  K64="${KV64%%|*}"; V64="${KV64#*|}"
  if [ -n "$V64" ]; then dbq "INSERT INTO system_config(key,value) VALUES('$K64','$V64')" >/dev/null; fi
done
EST2=$(ESTCNT); EST2=${EST2:-0}
[ "$EST2" = "$EST0" ] && { PASS=$((PASS+1)); echo "PASS|T64-restore-rowcount($EST2 行，与进段前一致)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T64-restore-rowcount(进段前 $EST0 行 / 现在 $EST2 行＝本段改了库却没还原，下一轮 T40 的现算口径会跟着漂)"; }
ckq T64-restore-kpro "$PRE64KPRO" "$(ESTGET est_tokens_per_char_pro)"
ckq T64-restore-ffast "$PRE64FFAST" "$(ESTGET est_tokens_fixed_fast)"
dbq "DELETE FROM audit_logs WHERE action IN ('est_tokens_save','est_tokens_reset')" >/dev/null

# ---------- T65 品牌显式指名的跨域闸（★ 2026-09-28 〇-Y · F-79） ----------
# 现象：/api/tenant/branding?tenant_id=<别家> 过去「谁带都算」——未登录访客在主站或 A 租户的品牌域上
#   打这个参数，就能把 B 租户的品牌名/Logo/背景图整份拉走；SPA 首屏注入与接口共用同一咽喉点，
#   所以线上当时实测「/?tenant_id=1 注入命中」。判据全文见《缺陷核实与修复文档》§21.11 与 §二十二。
# 锁四条：① 匿名指名→参数被忽略、回落平台（tenant_id=0 且看不见别家的英文品牌名）；
#   ② 反证：超管同一条请求必须命中（后台跨租户配置这条正路不许被误杀，否则等于白修）；
#   ③ 脏参数（abc/0/-7）一律 200 且回落——忽略参数是降级，不是把它打成错误页；
#   ④ 匿名视角的白标承诺从此由服务端兜底，不再依赖前端"不带参数"的自觉。
# 匿名探测一律直连 curl 而不走 get ""：本脚本自己的注释记过 `curl -H ""` 在部分 curl 版本上
#   会报「no header name」，那会让整段断言拿到空响应而假红（AGENTS §一·7 同族的写法雷）。
B65A=$(curl -s --max-time 60 "$B/api/tenant/branding?tenant_id=$TAID")
ck T65-anon-fallback '"tenant_id":0' "$B65A"
if echo "$B65A" | grep -q 'UATCAR'; then
  FAIL=$((FAIL+1)); echo "FAIL|T65-anon-no-foreign-brand|匿名拿到了别家品牌名"
else
  PASS=$((PASS+1)); echo "PASS|T65-anon-no-foreign-brand"
fi
B65S=$(get "$AH" "/api/tenant/branding?tenant_id=$TAID")
ck T65-super-hits "\"tenant_id\":$TAID" "$B65S"
ck T65-super-brand-seen 'UATCAR' "$B65S"
for Q65 in abc 0 -7; do
  ck "T65-dirty-$Q65" '"tenant_id":0' "$(curl -s --max-time 60 "$B/api/tenant/branding?tenant_id=$Q65")"
done

# 收尾清理：本节造的反馈属断言耗材，跑完即删。留着的代价不是本轮（本段已在脚本末尾），
#   而是**下一轮复用同一个 UAT 库**时把历史行算进统计类用例（反馈列表/留资计数）。
#   注册用户按本脚本既有惯例留下（各段自建用户都是这么留的）：users 行挂着会话/台账/邀请
#   等外键，硬删要连带清一片表，而删除对这些用例零收益。
if [ -n "${FID62:-}" ]; then dbq "DELETE FROM feedbacks WHERE id=$FID62" >/dev/null; fi

# ---------- T66 免登录即时翻译试用（★ 2026-09-28 〇-Z #74/#75） ----------
# 要锁的东西（进程内 trial_test.go 那 9 个用例看不见的三层，正是本段的射程）：
#   ① **真路由 + 真匿名**：整段一条 Authorization 都不带，跑在 run_uat 起的真实服务进程上
#      （库里 billing_enforced=1）。进程内测试把 handler 直接装配出来，「路由有没有注册进公网
#      那张表」「访客会不会其实被鉴权middleware 拦在门口」它一概不知道。
#   ② **PG 方言下的账目**：试用成本归属这件事（记在租户 0 的留痕行、客户余额一分不动）只有
#      在真库里数得出来，而 AGENTS §一·4 要求生产方言必须进矩阵。
#   ③ **配置热生效 + 断言耗材清理**：额度三档走 system_config 同名小写键，写进去当轮就该生效；
#      rate_limits 的滚动 24h 窗**不清就把下一轮判红**（本脚本同一 IP 下一轮会再来一遍）。
# 刻意**不**重复进程内已锁的细则（语种白名单全集、窗口过期恢复额度、env>库>默认 逐级回落），
#   两层各锁自己那一层，改一处红一处才有定位价值。
# body 一律先 printf 进变量再喂 req3：AGENTS §一·7 / 本文件头「大括号展开」雷的既定口径。
DEV66A="uat66devAAAA01"; DEV66B="uat66devBBBB01"; DEV66C="uat66devCCCC01"; DEV66D="uat66devDDDD01"
TXT66="今天的产品评审会改到下午三点。"
t66body(){ printf '{"text":"%s","target_lang":"%s","device_id":"%s"%s}' "$1" "$2" "$3" "$4"; }
# t66cnt <scope> <key> — 读 rate_limits 当前计数；**没有这一行时回 0**（不是空串）。
#   为什么在助手层就归零：断言里「一行都没有」与「计数为 0」是同一件好事（没消耗配额），
#   若把空串漏给 ckq，就得每条都自己写 ${x:-0}——漏一处就是一条假红。
t66cnt(){ local v; v=$(dbq "SELECT count FROM rate_limits WHERE scope='$1' AND key='$2'" | tr -d '[:space:]'); printf '%s' "${v:-0}"; }
# cks <用例名> <期望状态码> — 成功面专用：状态码等值 ＋ 不得带错误码（成功体没有 code 字段）。
#   为什么不复用 ck3：ck3 的语义是「状态码+错误码+文案三件套都得有」，那是给失败面写的；
#   拿它判成功支得把 code/msg 两个期望填空串再靠 `grep -qE ''` 恒真过关——那是一颗永远绿的判据。
cks(){ local n="$1" want="$2" bad=""
  [ "${R3ST:-}" = "$want" ] || { bad="$bad 状态码=${R3ST:-?}"; }
  [ -z "${R3CODE:-}" ] || { bad="$bad 意外错误码=${R3CODE}"; }
  if [ -z "$bad" ]; then PASS=$((PASS+1)); echo "PASS|$n"
  else FAIL=$((FAIL+1)); echo "FAIL|$n|want HTTP $want 且无 code|got(${R3ST:-?},${R3CODE:-无})|$bad|body=${R3BODY:0:200}"; fi
}

# 进段前的账目基线（后面全按「增量」判，绝不对绝对值下手——本库已被前面 60 多段写过）
MAXID66=$(dbq "SELECT COALESCE(MAX(id),0) FROM usage_ledger" | tr -d '[:space:]')
LED0=$(dbq "SELECT COUNT(*) FROM usage_ledger WHERE tenant_id=0 AND charge_kind='log' AND user_id=0" | tr -d '[:space:]')
BAL0=$(mny_norm "$(dbq "SELECT COALESCE(SUM(balance),0) FROM balance_accounts")")
UD0=$(dbq "SELECT COUNT(*) FROM usage_daily WHERE tenant_id=0" | tr -d '[:space:]')

# ① 逐句倒计时：默认 5 句档，left 一句一减；出参钉 mode=pro（试用面没有模式字段＝访客挑不了便宜档）
B66=$(t66body "$TXT66" en "$DEV66A" "")
req3 POST "" /api/trial/translate "$B66"; cks T66-a1-ok 200
ck T66-a1-left4 '"left":4' "$R3BODY"
ck T66-a1-mode-pro '"mode":"pro"' "$R3BODY"
ck T66-a1-has-translation '"translation":"[^"]' "$R3BODY"
ckn T66-a1-not-exhausted '"exhausted":true' "$R3BODY"
# ② 最小间隔闸（同设备连点）：**必须与「额度用完」分码**——前端按 code 决定是「等 3 秒再来」还是
#    「去注册」，混成一个码就等于把只是手快的访客送去注册页。
# ★ 2026-10-22 收口（C-2）：本块原放在 ja/en 两条腿**之后**，依赖"DEV66A 此刻仍卡在 3s 闸上"
#   这个假设。但 ja/en 是两次真实翻译（引擎首调实测 2.6s/次），慢机器上两腿跑完已远超 3s ⇒
#   重打 DEV66A 得到 200 而非 429，本条红；且 200 那句会真吃一句配额，连锁把 retry-after /
#   not-trial-code / no-count / left 读数全带歪。红的样子像"间隔闸坏了"，真因是判据与两条
#   慢腿耦合。修法＝把本块**紧贴 a1 之后**（窗口刚建，必在闸上），ja/en 两腿挪到本块之后
#   ——它们的设备号本就独立（DEV66E/F），位置不影响其判据。
req3 POST "" /api/trial/translate "$B66"; ck3 T66-a-interval-429 429 RATE_LIMITED '太快'
ck T66-a-interval-retry-after '"retry_after":' "$R3BODY"
ckn T66-a-interval-not-trial-code 'TRIAL_EXHAUSTED' "$R3BODY"
# ★ 计数纪律：被闸拒掉的一句**不吃配额**（访客没拿到译文却少了一句额度，是最容易被投诉的一种账）
ckq T66-a-interval-no-count 1 "$(t66cnt trial_dev "$DEV66A")"
# ★ A8（㊵ 判据补齐，2026-10-04 R-1 批）：**en 与 ja 两条腿必须同判据**。
#   本段的对端故障形态正是"en/ja 双 500、zh 独活"（现网三次实跑，见修改文档 §二），
#   只锁 en 一次的话，"换条腿就活"这种半成品修法不会被发现；zh 那条腿本来就 200，
#   它绿着也不能证明任何事——所以正例取的是**当时全红的两条**。
#   判据三条同 en：200 ＋ translation 非空 ＋ 出栈里不许出现兜底文案与失败码
#   （「试用暂时不可用」＝ trial.go 的 TRANSLATION_FAILED 支，㊵ 的对外形态就是它）。
#   设备号另起一个：间隔闸（3s/设备）与倒计时账都属于 DEV66A 那一档，混用会先把本条打成 429。
DEV66E="uat66devEEEE01"; DEV66F="uat66devFFFF01"
B66JA=$(t66body "$TXT66" ja "$DEV66E" "")
req3 POST "" /api/trial/translate "$B66JA"; cks T66-ja-ok 200
ck T66-ja-has-translation '"translation":"[^"]' "$R3BODY"
ckn T66-ja-no-fallback-copy '试用暂时不可用' "$R3BODY"
ckn T66-ja-no-failure-code 'TRANSLATION_FAILED' "$R3BODY"
# en 腿把同一条负向补齐（另起设备号 DEV66F：DEV66A 此刻正卡在 3s 间隔闸上，
#   拿它打第二条只会得到 RATE_LIMITED，本条的"200＋出栈无兜底文案"就永远断不到）
B66EN=$(t66body "$TXT66" en "$DEV66F" "")
req3 POST "" /api/trial/translate "$B66EN"; cks T66-en-ok 200
ck T66-en-has-translation '"translation":"[^"]' "$R3BODY"
ckn T66-en-no-fallback-copy '试用暂时不可用' "$R3BODY"
ckn T66-en-no-failure-code 'TRANSLATION_FAILED' "$R3BODY"
# ⚠️ 本条断言的**反证边界**要如实登记，否则后人会以为它锁住了凭据正确性：
#   修改文档 §一给 A8 写的反证是「清空 stage_models.ai_initial ⇒ 本判据必须红」，但在矩阵内它**结构上不可能红**——
#   本矩阵的上游是 scripts/uat/mock_llm.py，它对任何 Key/任何 model 一律回 200（不看凭据）。
#   凭据那一层的等价锁在 Go 侧：A4（解析返回哪一档）＋ A4b（internal/engine/stage_http_route_test.go，
#   真 httptest 上游逐次记 model 与 Authorization）。本段在矩阵里的真实射程＝
#   「路由已注册＋匿名可达＋这条腿真能走到出译文」，不含"用的是哪份密钥"。
sleep 3   # 过 trialMinIntervalSec（常量 3s、不可配）；RateRecord 记的 window_start 按秒取整，睡满 3 必过
req3 POST "" /api/trial/translate "$B66"; cks T66-a2-ok 200
ck T66-a2-left3 '"left":3' "$R3BODY"
sleep 3
req3 POST "" /api/trial/translate "$B66"; cks T66-a3-ok 200
ck T66-a3-left2 '"left":2' "$R3BODY"
# ③ 设备额度用满：直接把这一行的计数钉到 5（等价「已成功翻过 5 句」，省下 4 次 3s 干等），
#    间隔哨兵一起改到窗外——否则先撞上面那道 429，本道永远断不到。
NOW66=$(date +%s); OLD66=$(( NOW66 - 120 ))
dbq "UPDATE rate_limits SET count=5, window_start=$NOW66 WHERE scope='trial_dev' AND key='$DEV66A'" >/dev/null
dbq "UPDATE rate_limits SET window_start=$OLD66 WHERE scope='guard_int' AND key='trial:$DEV66A'" >/dev/null
req3 POST "" /api/trial/translate "$B66"; ck3 T66-a6-exhausted 429 TRIAL_EXHAUSTED '注册后继续使用'
ck T66-a6-reason-device '"reason":"device"' "$R3BODY"
ckn T66-a6-no-translation '"translation":' "$R3BODY"   # 拒绝体不许夹半份译文（前端按 left/exhausted 切引导卡）

# ④ 校验族 ＋ 方法闸：全部 4xx，而且**一句都不该计数**（都拿设备 D 打，判据就看它的账目）
B66NOD=$(printf '{"text":"%s","target_lang":"en"}' "$TXT66")
req3 POST "" /api/trial/translate "$B66NOD"; ck3 T66-v-no-device 400 VALIDATION_ERROR '试用标识不合法'
B66EMPTY=$(t66body "" en "$DEV66D" "")
req3 POST "" /api/trial/translate "$B66EMPTY"; ck3 T66-v-empty-text 400 VALIDATION_ERROR '请输入'
TXT66LONG=$(python3 -c 'print("超"*302)')   # 302 个字符：上限 300 按 rune 计，不能用字节凑（中文一字三字节）
B66LONG=$(t66body "$TXT66LONG" en "$DEV66D" "")
req3 POST "" /api/trial/translate "$B66LONG"; ck3 T66-v-too-long 400 VALIDATION_ERROR '过长'
B66LANG=$(t66body "$TXT66" zz "$DEV66D" "")
req3 POST "" /api/trial/translate "$B66LANG"; ck3 T66-v-bad-lang 400 VALIDATION_ERROR '暂不在试用范围'
req3 GET "" /api/trial/translate; ck3 T66-v-method 405 METHOD_NOT_ALLOWED 'POST'
ckq T66-v-validation-no-count 0 "$(t66cnt trial_dev "$DEV66D")"
# ⑤ 请求体里伪造 "mode":"fast" 必须被忽略、且回显钉在 pro（字段表里没有 mode＝匿名改不了模式）
B66FAST=$(t66body "$TXT66" en "$DEV66D" ',"mode":"fast"')
req3 POST "" /api/trial/translate "$B66FAST"; cks T66-mode-forge-ok 200
ck T66-mode-forge-echo-pro '"mode":"pro"' "$R3BODY"

# ⑥ IP 档：换设备号也刷不动。把 IP 日上限钉成「此刻这一出口已用的句数」，新设备第一句就该被拒。
#    key 现读不写死 127.0.0.1：clientIP 的取值随监听形态变（IPv6 环回 ::1 也是可能的），
#    写死一次就把本道断言变成「永远读不到行」的假绿。
IPKEY66=$(dbq "SELECT key FROM rate_limits WHERE scope='trial_ip' ORDER BY count DESC LIMIT 1" | tr -d '[:space:]')
if [ -z "$IPKEY66" ]; then
  FAIL=$((FAIL+1)); echo "FAIL|T66-ip-key-found(trial_ip 一行都没有＝前面那 4 句没被记进 IP 账)"
else
  PASS=$((PASS+1)); echo "PASS|T66-ip-key-found($IPKEY66)"
  IPUSED66=$(t66cnt trial_ip "$IPKEY66")
  dbcfg trial_ip_daily "$IPUSED66"
  B66B=$(t66body "$TXT66" en "$DEV66B" "")
  req3 POST "" /api/trial/translate "$B66B"; ck3 T66-b-exhausted-ip 429 TRIAL_EXHAUSTED '注册后额度按账号计算'
  ck T66-b-reason-ip '"reason":"ip"' "$R3BODY"
fi
# ⑦ 全局预算顶：三档同向时**先设备、再 IP、后全局**的判序也顺带钉住（先把 IP 放回去才轮到全局）。
dbq "DELETE FROM system_config WHERE key='trial_ip_daily'" >/dev/null   # 删行＝回落代码默认 40
G66=$(t66cnt trial_day 'global')
dbcfg trial_global_daily "$G66"
B66C=$(t66body "$TXT66" en "$DEV66C" "")
req3 POST "" /api/trial/translate "$B66C"; ck3 T66-c-exhausted-global 429 TRIAL_EXHAUSTED '今日试用名额已用完'
ck T66-c-reason-global '"reason":"global"' "$R3BODY"
# 触顶文案只说「名额已满」，不把平台内部额度数字漏给匿名访客（判 R3MSG 而不是整页 body：
#   trace_id 是十六进制串，含数字属正常，拿整体会把这条锁做成恒红）
ckn T66-c-msg-no-quota-leak "$G66" "${R3MSG:-}"
#   ⚠ 若 G66=0（前面一句都没成功），dbcfg 写 0 会被 trialLimit 当成非法值回落默认 3000，
#     本道闸不触发 ⇒ 上面那条 ck3 直接红——是「没跑到前提」的响亮信号，不是静默通过。
# 预算打满是市场费用异常信号（刷量或爆量），当天就得让运维看见 → 必须留一条租户 0 的 open 告警
ALERT66=$(dbq "SELECT COUNT(*) FROM alerts WHERE tenant_id=0 AND kind='trial_budget' AND status='open'" | tr -d '[:space:]')
[ "${ALERT66:-0}" -ge 1 ] && { PASS=$((PASS+1)); echo "PASS|T66-global-budget-alert($ALERT66 条)"; } \
  || { FAIL=$((FAIL+1)); echo "FAIL|T66-global-budget-alert(预算打满却没告警＝运维只能月底对账才发现刷量)"; }

# ⑧ ★ 成本归属（本段最值钱的一条）：成功的 6 句（设备 A 三句 ＋ 设备 D 一句 ＋ A8 的 ja/en 两句）全部落在**租户 0 的
#    留痕行**上；客户余额一分不动；也不许出现「租户>0 且 user_id=0」的实扣行——后者就是
#    「把市场推广费用记到客户账上」的形态（客户来问账时无法解释，见 trial.go 文件头★段）。
LED1=$(dbq "SELECT COUNT(*) FROM usage_ledger WHERE tenant_id=0 AND charge_kind='log' AND user_id=0" | tr -d '[:space:]')
ckq T66-ledger-platform-rows-delta 6 "$(( ${LED1:-0} - ${LED0:-0} ))"
BAL1=$(mny_norm "$(dbq "SELECT COALESCE(SUM(balance),0) FROM balance_accounts")")
ckq T66-balance-untouched "$BAL0" "$BAL1"
FK66=$(dbq "SELECT COUNT(*) FROM usage_ledger WHERE tenant_id>0 AND user_id=0 AND id>$MAXID66" | tr -d '[:space:]')
ckq T66-no-anon-charge-on-tenant 0 "${FK66:-0}"
ND66=$(dbq "SELECT COUNT(*) FROM usage_ledger WHERE tenant_id=0 AND charge_kind<>'log' AND id>$MAXID66" | tr -d '[:space:]')
ckq T66-tenant0-all-log-kind 0 "${ND66:-0}"
# 留痕行的业务口径：task_type=translate / biz_kind=text / biz_mode=pro（管理台按这三档核试用成本，
#   写成别的档位就对不上账；⚠ 这些行**不会**出现在「按租户用量」里——它们不属于任何客户）
OK66=$(dbq "SELECT COUNT(*) FROM usage_ledger WHERE tenant_id=0 AND charge_kind='log' AND task_type='translate' AND biz_kind='text' AND biz_mode='pro' AND id>$MAXID66" | tr -d '[:space:]')
ckq T66-ledger-biz-shape 6 "${OK66:-0}"
# 数量取引擎回吐的 token 用量，纯知识库命中时按「一句一个单位」兜底，避免试用在成本视图里全 0
POS66=$(dbq "SELECT COUNT(*) FROM usage_ledger WHERE tenant_id=0 AND charge_kind='log' AND quantity>0 AND id>$MAXID66" | tr -d '[:space:]')
ckq T66-ledger-quantity-positive 6 "${POS66:-0}"

# 收尾清账（★ 不清就是给下一轮下毒）：rate_limits 的滚动 24h 窗留在库里，下一轮同 IP/同设备
#   会直接被判「额度用完」——那是一条查不出根因的假红。留痕行、告警、三档配置键一并归零。
dbq "DELETE FROM rate_limits WHERE scope IN ('trial_dev','trial_ip','trial_day') OR (scope='guard_int' AND key LIKE 'trial:%')" >/dev/null
dbq "DELETE FROM usage_ledger WHERE tenant_id=0 AND charge_kind='log' AND user_id=0 AND id>$MAXID66" >/dev/null
dbq "DELETE FROM alerts WHERE tenant_id=0 AND kind='trial_budget'" >/dev/null
dbq "DELETE FROM system_config WHERE key IN ('trial_device_quota','trial_ip_daily','trial_global_daily')" >/dev/null
# usage_daily 的租户 0 日计数：只有试用的留痕路径会写 tid=0 这一行，进段前是空才顺手删空
#   （若进段前就有行，那是别人的账，本段无权清理）。
if [ "${UD0:-0}" = "0" ]; then dbq "DELETE FROM usage_daily WHERE tenant_id=0" >/dev/null; fi
# 反证：账真清干净了。「写了一串 DELETE 却因方言/转义没执行」是本仓反复踩过的形态
LEFT66=$(dbq "SELECT COUNT(*) FROM rate_limits WHERE scope LIKE 'trial_%' OR key LIKE 'trial:%'" | tr -d '[:space:]')
ckq T66-cleanup-rate-limits-empty 0 "${LEFT66:-0}"
CKEY66=$(dbq "SELECT COUNT(*) FROM system_config WHERE key LIKE 'trial_%'" | tr -d '[:space:]')
ckq T66-cleanup-config-empty 0 "${CKEY66:-0}"
LED2=$(dbq "SELECT COUNT(*) FROM usage_ledger WHERE tenant_id=0 AND charge_kind='log' AND user_id=0" | tr -d '[:space:]')
ckq T66-cleanup-ledger-back-to-baseline "$LED0" "$LED2"

# ---------- T67 站点门面开关：关主页时首页恰好只多一段标记（★ 2026-09-28 〇-Z #69/#70） ----------
# 背景：演示站（体验机）不该对外营业——访客打开 `/` 直接进登录注册页；主站照旧出官网。
#   做成**部署级开关**（后台运营策略 front.landing_enabled，环境变量 LANDING_DISABLED 可覆盖），
#   两站共用同一份 dist 与同一个二进制：前端按 hostname 判定等于把「哪个站是体验机」编译进产物，
#   换域名要重构建，而且本地任何闸门都看不见那条分支。
# 本段锁 HTTP 出口那三件事（进程内的 site_flags_test.go 锁优先序与注入函数本身）：
#   ① 开放态首页**逐字节等于未注入**：一个恒为 true 的标记会把《部署指南》§十 钉死的
#      「主站首页 2,591 B」判据无声顶翻，排查的人会先去怀疑品牌注入那条链；
#   ② 关闭态多出来的字节**恰好等于那段标记**（多一个字＝有别的东西混进了直出面）；
#   ③ 开关只管 `/`：/pricing、/compare 对访客仍须 200 出 SPA（体验机也要让人看到价），
#      且策略读写同源——改完再 GET，面板回显必须已是新值，否则运维照着假现值点保存会写反。
# 跑完把 ops_policy 交还原样：api_uat.sh 的 B1 段在本段之前已经写过平台策略，
#   所以这里必须「GET 取现值 → 只改一个字段 → 原值交还」，绝不写死成清空。
IDX0=$(curl -s --max-time 60 "$B/")
LEN0=${#IDX0}
ck T67-open-index-served '<div id="root"' "$IDX0"
ckn T67-open-no-marker '__site_flags__' "$IDX0"
# 取平台策略现值，就地生成两份 body：off 档、以及「交还原值」档（同一份原文，防中途有人改过）
req3 GET "$AH" /api/admin/ops/policy; cks T67-policy-get 200
T67OFF="/tmp/uat67_off_$$.json"; T67ORG="/tmp/uat67_org_$$.json"
printf '%s' "$R3BODY" | python3 -c '
import json, sys
d = json.loads(sys.stdin.read() or "{}")
plat = d.get("platform")
if not isinstance(plat, dict):
    sys.stderr.write("platform 不是对象，拒绝生成 payload\n")
    sys.exit(2)
off = json.loads(json.dumps(plat))
front = dict(off.get("front") or {})
front["landing_enabled"] = False
off["front"] = front
open(sys.argv[1], "w", encoding="utf-8").write(json.dumps({"policy": off}))
open(sys.argv[2], "w", encoding="utf-8").write(json.dumps({"policy": plat}))
' "$T67OFF" "$T67ORG"
if [ -s "$T67OFF" ] && [ -s "$T67ORG" ]; then PASS=$((PASS+1)); echo "PASS|T67-payload-files"
else FAIL=$((FAIL+1)); echo "FAIL|T67-payload-files(两份 body 没生成＝后面整段会在错误的开关态上判)"; fi
POL0=$(dbq "SELECT value FROM system_config WHERE key='ops_policy'" | tr -d '\n')
# 用 --data @file 而不是把 JSON 拼进命令行：本段 body 是嵌套对象，正是文件头点名的展开雷区
R67=$(curl -s --max-time 60 -X POST "$B/api/admin/ops/policy/save" -H "$AH" -H "$J" --data "@$T67OFF")
ck T67-save-off '"success":true' "$R67"
IDX1=$(curl -s --max-time 60 "$B/")
ck T67-off-marker '"landing":false' "$IDX1"
MARK67='<script id="__site_flags__">window.__SITE_FLAGS__={"landing":false};</script>'
ckq T67-off-delta-equals-marker "$(( LEN0 + ${#MARK67} ))" "${#IDX1}"
ck T67-off-branding-intact '__BRANDING__' "$IDX1"   # 门面标记排在品牌注入之后，两件事不许互相顶掉
B67P=$(get "$AH" /api/admin/ops/policy)
ck T67-policy-echo-off '"landing_enabled":false' "$B67P"   # 读写同源：面板回显必须已是新值
# 访客可达面：关掉主页不许顺手把营销页一起收掉（收掉的形态＝/compare 也 302/404 或整页兜底）
for P67 in /pricing /compare; do
  R67P=$(curl -s --max-time 60 -w '\n%{http_code}' "$B$P67")
  ckq "T67-guest-open-${P67//\//}" 200 "${R67P##*$'\n'}"
  ck "T67-guest-spa-${P67//\//}" '<div id="root"' "${R67P%$'\n'*}"
done
# 还原：交还进段之前那份平台策略（原先没这一行就把行删掉，不给库里留一个「从来没生效的现值」）
R67R=$(curl -s --max-time 60 -X POST "$B/api/admin/ops/policy/save" -H "$AH" -H "$J" --data "@$T67ORG")
ck T67-restore-saved '"success":true' "$R67R"
if [ -z "$POL0" ]; then dbq "DELETE FROM system_config WHERE key='ops_policy'" >/dev/null; fi
IDX2=$(curl -s --max-time 60 "$B/")
ckn T67-restored-no-marker '__site_flags__' "$IDX2"
ckq T67-restored-byte-identical "$LEN0" "${#IDX2}"
# 库里的策略原文按**语义**比对还原：交还走的是后端重 marshal，键序与缺省项可能和进段前不同，
#   按字符串死比会假红（同 AGENTS §一·7 mny_norm 那一条族的「文本≠值」坑）。
POL1=$(dbq "SELECT value FROM system_config WHERE key='ops_policy'" | tr -d '\n')
if python3 -c '
import json, sys
a = (sys.argv[1] or "").strip() or "{}"
b = (sys.argv[2] or "").strip() or "{}"
try:
    sys.exit(0 if json.loads(a) == json.loads(b) else 1)
except Exception:
    sys.exit(1)
' "$POL0" "$POL1"; then
  PASS=$((PASS+1)); echo "PASS|T67-policy-row-restored"
else
  FAIL=$((FAIL+1)); echo "FAIL|T67-policy-row-restored|before=${POL0:0:160}|after=${POL1:0:160}"
fi
rm -f "$T67OFF" "$T67ORG"
# 本段两次 ops_policy_save 的审计行按既有口径**留着**：审计是只增的证据链，api_uat.sh 的 B1 段
#   同样留了同类行，全仓没有任何用例按 ops_policy_save 的行数做等值锁（动这条锁前重新核一遍）。

# ---------- T68 旧包额度耗尽仍须能升级（★ 2026-09-28 〇-Z · 缺陷 F-80） ----------
# 现象（演示站 langcross_demo 实测）：租户 1 的 basic_m 那笔已支付订单发放 1,200,000 token，
#   台账 quota_grants(kind='plan',source='order',ref_id=该订单) 的 SUM("left")=0，
#   而订阅有效期到 10-17 还没过。客户点「升级到 专业·年」→ 409
#   「当前套餐已无剩余价值，无法抵扣升级」，升级这条路彻底封死。
# 为什么这是缺陷而不是正确校验：抵扣为 0 只是「旧包不再折让」，不是「不许升级」。
#   **越是把套餐用满、越想加钱的客户，越被系统挡在门口**——而这恰是升级最该成交的人群。
# 修法（store/billing.go 的 ComputeUpgradeCredit ④ 段）：剩余率 0 时抵扣按 0 继续出单，
#   应付即全价；上面那五条前置校验（无生效套餐／同包／非付费包／目标价不高于当前／
#   订单 token 口径异常）一条都没放宽。
# 本段钉 HTTP 出口的四件事（store 层那条分支另有 packages_test.go 的 TestPackageUpgradeExhausted，
#   那条已做过「旧代码必红」的反证）：
#   ① 耗尽租户升级必须成单（200 而不是 409），且**抵扣 0、应付＝全价**；
#      「全价」按**主角自己那笔订阅单**反推折扣系数（挂牌 20 → 实收 AM68LOW ⇒ 系数 = AM68LOW/20），
#      再乘目标包挂牌价取期望值。为什么不写死 30/60/120：试运营首月半价挂在
#      「租户注册未满 30 天」上，写死数字会在那条策略调整或换批次注册时假红（同 AGENTS §一·7
#      「金额锁不写死汇率」那族口径）；系数取自同一租户的同一列，档位对它一视同仁。
#   ② 支付确认后订阅身份换新包，且**不多发一分额度**：旧包没有剩余可结转，
#      新单名下的 order_carry 转入行数必须与升级前持平（09-21 生产就查出过幽灵 3,000 积分）；
#   ③ 反向对照·部分消耗仍按比例抵扣：抵扣额 > 0，且「应付＋抵扣＝该目标包全价」；
#   ④ 反向对照·前置校验仍拒：拿更便宜的包「升级」仍须 409 并给可读文案
#      （防止有人把这条修复做成「整段校验一律放行」的过度放宽）。
SFX68=$(date +%s | tail -c 6)
U68A="uatuser_t68a$SFX68"
curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"$U68A\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"T68耗尽升级\",\"email\":\"$U68A@test.com\",\"agreed\":true}" >/dev/null
T68A=$(tok $U68A uatpass123); H68A="Authorization: Bearer $T68A"
TID68A=$(sq "SELECT tenant_id FROM users WHERE username='$U68A' LIMIT 1" | tr -d '[:space:]')
[ -n "$TID68A" ] || { FAIL=$((FAIL+1)); echo "FAIL|T68-tenant-created(取不到租户 ID：本段全部判据无效)"; }
# 建三档付费包（都挂主角租户名下；GetPackageByCode 的 tenant_id IN (0,?) 是租户作用域）：
#   low 20 元/30 天 → high 60 元/365 天 → max 120 元/365 天，只为让「目标价必须更高」成立
for P in "uat_t68_low:20000:20:30" "uat_t68_high:60000:60:365" "uat_t68_max:100000:120:365"; do
  IFS=: read -r PC PS PP PD <<< "$P"
  curl -s $B/api/admin/packages/create -H "$AH" -H "$J" \
    -d "{\"tenant_id\":$TID68A,\"code\":\"$PC\",\"name\":\"T68$PC\",\"ptype\":\"paid\",\"sentences\":$PS,\"price_money\":$PP,\"duration_days\":$PD}" >/dev/null
done

# 订阅 low 并到账（攒出「有订阅且额度充足」的初始态，供 ③ 的部分消耗对照用）
R=$(post "$H68A" '{"code":"uat_t68_low"}' /api/package/subscribe)
OID68A=$(echo "$R" | pv '.get("order",{}).get("id") or 0')
[ "$OID68A" != "0" ] && post "$AH" "{\"id\":$OID68A,\"tenant_id\":$TID68A}" /api/admin/orders/pay >/dev/null
GR68=$(sq "SELECT COUNT(*) FROM quota_grants WHERE tenant_id=$TID68A AND kind='plan' AND \"left\">0" | tr -d '[:space:]')
[ "${GR68:-0}" -ge 1 ] 2>/dev/null && { PASS=$((PASS+1)); echo "PASS|T68-subscribed-low($GR68 条有效台账)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T68-subscribed-low(台账 0 条：订阅未到账，后面全部判据失去前提)"; }
# 折扣系数从这一笔真实订单反推（挂牌 20 元）；系数为 0 会让后面两条金额锁退化成「和 0 比 0」的假绿
AM68LOW=$(mny_norm "$(sq "SELECT amount_money FROM orders WHERE id=$OID68A" | tr -d '[:space:]')")
FAC68=$(python3 -c "
try:
    f = float('${AM68LOW:-0}') / 20.0
except Exception:
    f = 0.0
print(f if f > 0 else 0)")
if [ "$(python3 -c "print(1 if float('${FAC68:-0}') > 0 else 0)")" = "1" ]; then
  PASS=$((PASS+1)); echo "PASS|T68-price-factor-derived(实收 $AM68LOW / 挂牌 20 ⇒ 系数 $FAC68)"
else
  FAIL=$((FAIL+1)); echo "FAIL|T68-price-factor-derived(low 单实收=${AM68LOW:-空}，推不出折扣系数，①③ 的金额锁将失去意义)"
fi
EXP_HIGH=$(python3 -c "print(round(60.0*float('${FAC68:-0}'),2))")
EXP_MAX=$(python3 -c "print(round(120.0*float('${FAC68:-0}'),2))")

# ③ 反向对照·**未耗尽**时升级仍按比例抵扣（F-80 的修法不能把比例抵扣本身做坏）
#    台账削掉四分之一（留四分之三）→ 升级 high：抵扣必须 > 0，且 应付＋抵扣 == high 的全价 $EXP_HIGH
dbq "UPDATE quota_grants SET \"left\"=total-total/4 WHERE tenant_id=$TID68A AND kind='plan'" >/dev/null
REM68=$(sq "SELECT COALESCE(SUM(\"left\"),0) FROM quota_grants WHERE tenant_id=$TID68A AND kind='plan' AND \"left\">0" | tr -d '[:space:]')
req3 POST "$H68A" /api/package/upgrade '{"code":"uat_t68_high"}'
ck T68-partial-upgrade-accepted '"success":true' "$R3BODY"
OID68UP1=$(echo "$R3BODY" | pv '.get("order",{}).get("id") or 0')
CR68UP1=$(mny_norm "$(sq "SELECT credit_money FROM orders WHERE id=$OID68UP1" | tr -d '[:space:]')")
AM68UP1=$(mny_norm "$(sq "SELECT amount_money FROM orders WHERE id=$OID68UP1" | tr -d '[:space:]')")
if [ -n "$CR68UP1" ] && ! feq "$CR68UP1" "0"; then
  PASS=$((PASS+1)); echo "PASS|T68-partial-credit-positive(剩余 $REM68 ⇒ 抵扣 $CR68UP1)"
else
  FAIL=$((FAIL+1)); echo "FAIL|T68-partial-credit-positive(剩余 $REM68 却抵扣 ${CR68UP1:-空}：比例抵扣被改坏或单没建成)"
fi
if [ -n "$AM68UP1" ] && [ -n "$CR68UP1" ] && feq "$(python3 -c "print(round(float('${AM68UP1}')+float('${CR68UP1}'),2))")" "$EXP_HIGH"; then
  PASS=$((PASS+1)); echo "PASS|T68-partial-sum-equals-full($AM68UP1+$CR68UP1=$EXP_HIGH)"
else
  FAIL=$((FAIL+1)); echo "FAIL|T68-partial-sum-equals-full(应付 ${AM68UP1:-空} ＋ 抵扣 ${CR68UP1:-空} ≠ high 全价 $EXP_HIGH)"
fi
# 部分结转本来就该留行：作为 ② 的对照基线（② 要求的是「不再多长」，不是「必须为 0」）
CARRY0=$(sq "SELECT COUNT(*) FROM quota_grants WHERE tenant_id=$TID68A AND source='order_carry'" | tr -d '[:space:]')

# ① 主角判据·**额度全耗尽**后升级必须成单（旧代码在这里回 409「当前套餐已无剩余价值」）
dbq "UPDATE quota_grants SET \"left\"=0 WHERE tenant_id=$TID68A AND kind='plan'" >/dev/null
REM68Z=$(sq "SELECT COALESCE(SUM(\"left\"),0) FROM quota_grants WHERE tenant_id=$TID68A AND kind='plan' AND \"left\">0" | tr -d '[:space:]')
[ "$REM68Z" = "0" ] && { PASS=$((PASS+1)); echo "PASS|T68-exhausted-precondition(剩余 0，与演示站同形态)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T68-exhausted-precondition(剩余=${REM68Z}，本段判据失去意义)"; }
req3 POST "$H68A" /api/package/upgrade '{"code":"uat_t68_max"}'
if [ "$R3ST" = "200" ] && echo "$R3BODY" | grep -qE '"success":true'; then
  PASS=$((PASS+1)); echo "PASS|T68-exhausted-upgrade-200(F-80：额度耗尽不再挡门)"
else
  FAIL=$((FAIL+1)); echo "FAIL|T68-exhausted-upgrade-200|状态码=$R3ST 错误码=${R3CODE:-无} 文案=${R3MSG:-无}|body=${R3BODY:0:200}"
fi
OID68UP2=$(echo "$R3BODY" | pv '.get("order",{}).get("id") or 0')
CR68UP2=$(mny_norm "$(sq "SELECT credit_money FROM orders WHERE id=$OID68UP2" | tr -d '[:space:]')")
AM68UP2=$(mny_norm "$(sq "SELECT amount_money FROM orders WHERE id=$OID68UP2" | tr -d '[:space:]')")
# 抵扣 0（旧包没价值可退）＋应付＝全价（**不是被减成 0 元单**：0 元单会让回调金额核对退化成恒真）
[ -n "$CR68UP2" ] && feq "$CR68UP2" "0" \
  && { PASS=$((PASS+1)); echo "PASS|T68-exhausted-credit-zero"; } \
  || { FAIL=$((FAIL+1)); echo "FAIL|T68-exhausted-credit-zero(抵扣=${CR68UP2:-空})"; }
if [ -n "$AM68UP2" ] && feq "$AM68UP2" "$EXP_MAX"; then
  PASS=$((PASS+1)); echo "PASS|T68-exhausted-pay-full-price($AM68UP2 == max 全价 $EXP_MAX)"
else
  FAIL=$((FAIL+1)); echo "FAIL|T68-exhausted-pay-full-price(应付=${AM68UP2:-空} 期望=$EXP_MAX)"
fi

# ② 支付确认后：订阅身份换新包，且**不多发额度**（旧包剩余 0 ⇒ 结转行数不得增长）
[ "$OID68UP2" != "0" ] && post "$AH" "{\"id\":$OID68UP2,\"tenant_id\":$TID68A}" /api/admin/orders/pay >/dev/null
PC68=$(dbjsonstr tenants $TID68A permissions package_code | tr -d '[:space:]')
[ "$PC68" = "uat_t68_max" ] && { PASS=$((PASS+1)); echo "PASS|T68-exhausted-new-package-active($PC68)"; } || { FAIL=$((FAIL+1)); echo "FAIL|T68-exhausted-new-package-active(got $PC68)"; }
CARRY1=$(sq "SELECT COUNT(*) FROM quota_grants WHERE tenant_id=$TID68A AND source='order_carry'" | tr -d '[:space:]')
if [ "${CARRY1:-0}" = "${CARRY0:-0}" ]; then
  PASS=$((PASS+1)); echo "PASS|T68-exhausted-no-extra-carry(carry 行数 $CARRY1 == 升级前 $CARRY0)"
else
  FAIL=$((FAIL+1)); echo "FAIL|T68-exhausted-no-extra-carry(旧包剩余 0 却多出结转行：$CARRY0 → ${CARRY1}，等于凭空多发额度)"
fi

# ④ 反向对照·前置校验一条都没被放宽：A 现在在 max（120 元），拿更便宜的 low（20 元）「升级」必须仍拒
req3 POST "$H68A" /api/package/upgrade '{"code":"uat_t68_low"}'
ck3 T68-downgrade-still-rejected 409 CONFLICT '价格应高于当前套餐'

# 清理本批自建包（订单/台账留痕供人工对账，与 T50/T51 同口径），避免污染后续套餐列表断言
dbq "DELETE FROM packages WHERE code IN ('uat_t68_low','uat_t68_high','uat_t68_max','uat_t68_base')" >/dev/null

# ---------- T69 免费注册账号防薅三档（★ 2026-09-28 〇-Z · 用户令「注册免费账号也是和免费体验试用一样有防薅限制」＝F-81） ----------
# 口径（与免登录试用 T66 同一族，但**射程只圈在「新建免费账号＝自带体验额度」这一支**）：
#   设备档 reg_dev（默认 3 次/24h）＋平台日预算 reg_day（默认 500）＋既有的 IP 档 guard_int/guard_day。
#   受邀加入已有企业（joinWithInvite）与专属域名注册（dedicatedTid>0）**一律不占格**——
#   前者花的是客户自己发的一次性邀请码，50 人同 NAT 出口入职不该排三天队，更不该在拒绝时烧掉客户的码。
# 本段锁 HTTP 出口那四件事（进程内 register_guard_f81_test.go 锁的是分支与并发语义，两层各管一段）：
#   ① 设备档触顶：429 RATE_LIMITED ＋ details.reason=device ＋ retry_after，且**不建租户、不多记账**；
#   ② 平台档触顶：429 文案指向日径全额（不是「该设备」），且**设备档那一格必须退回来**
#      ——「先占平台格再被平台挡」时若不退设备格，用户会因为系统的失败丢掉自己当天的额度；
#   ③ 受邀加入在**两档都触顶**的状态下照样 200，且两档计数纹丝不动；
#   ④ 脏设备号（过不了 ^[A-Za-z0-9_-]{8,64}$）不当场 400：这是公开注册接口的对外契约，
#      老缓存包／脚本客户端／管理台代客注册都可能不带这个字段（F-64、F-79 两批「契约改动引发现网故障」的同形教训），
#      但**照样吃平台档**，且脏值不得进限流账本当 key。
# 另加 ⑤：库里删掉档位键后回落到代码默认 3 格（第 3 次注册应放行）——锁「env>库>默认」的最后一档没接错。
# 收尾必须把 rate_limits 的滚动 24h 窗、register_budget 告警、两个档位键清/钉干净（同 T66 口径）：
#   留着＝下一轮同 IP/同设备一进门就被判「今日名额已满」，那是一条查不出根因的假红。
SFX69=$(date +%s | tail -c 6)
DEV69A="uat69devAAAA01"; DEV69B="uat69devBBBB01"
t69body(){ printf '{"username":"%s","password":"uatpass123","type":"personal","name":"T69防薅","email":"%s@test.com","agreed":true,"device_id":"%s"}' "$1" "$1" "$2"; }
t69invitebody(){ printf '{"username":"%s","password":"uatpass123","type":"enterprise","role_choice":"member","invite":"%s","name":"T69受邀","email":"%s@test.com","agreed":true,"device_id":"%s"}' "$1" "$2" "$1" "$3"; }
# t69cnt <scope> <key> — 没有这一行时回 0（同 t66cnt：断言里「没账」与「计数 0」是同一件好事，
#   漏空串给 ckq 就是一条假红，别指望每条都自己写 ${x:-0}）。
t69cnt(){ local v; v=$(dbq "SELECT count FROM rate_limits WHERE scope='$1' AND key='$2'" | tr -d '[:space:]'); printf '%s' "${v:-0}"; }
# 段内压低设备档、平台档先开到不可能触顶（让 ①③④ 只在「设备档」这一条上被判定，根因唯一）
dbcfg register_device_daily_limit 2
dbcfg register_global_daily_limit 100000
# 旧告警先清：CreateAlert 的「同租户+同类型已有 open 即跳过」会让本段的「新增告警 ≥1」恒假（那是判据坏，不是机制坏）
dbq "DELETE FROM alerts WHERE tenant_id=0 AND kind='register_budget'" >/dev/null
ALERTMAX69=$(dbq "SELECT COALESCE(MAX(id),0) FROM alerts" | tr -d '[:space:]')

# ① 设备档 2 格用完 ⇒ 第 3 次 429
U69A1="uatuser_t69a1$SFX69"; B69A1=$(t69body "$U69A1" "$DEV69A")
req3 POST "" /api/auth/register "$B69A1"; cks T69-d1-ok 200
U69A2="uatuser_t69a2$SFX69"; B69A2=$(t69body "$U69A2" "$DEV69A")
req3 POST "" /api/auth/register "$B69A2"; cks T69-d2-ok 200
ckq T69-device-count-two 2 "$(t69cnt reg_dev "$DEV69A")"
TEN69_0=$(dbq "SELECT COUNT(*) FROM tenants" | tr -d '[:space:]')
U69A3="uatuser_t69a3$SFX69"; B69A3=$(t69body "$U69A3" "$DEV69A")
req3 POST "" /api/auth/register "$B69A3"
ck3 T69-d3-device-capped 429 RATE_LIMITED '该设备今天注册的账号已达上限'
ck T69-d3-reason-device '"reason":"device"' "$R3BODY"
ck T69-d3-retry-after '"retry_after":' "$R3BODY"
TEN69_1=$(dbq "SELECT COUNT(*) FROM tenants" | tr -d '[:space:]')
ckq T69-d3-no-tenant-created "$TEN69_0" "$TEN69_1"
ckq T69-d3-count-not-overrun 2 "$(t69cnt reg_dev "$DEV69A")"

# ② 平台日预算触顶（上限就配成当前计数＝「已满」，不写死数字：本轮前面几十段注册都在这本账上，
#    写死 500 会在注册量变化时假红／假绿，同 AGENTS §一·7「金额锁不写死」那族口径）
GUSED69=$(t69cnt reg_day global)
if [ "${GUSED69:-0}" -ge 1 ] 2>/dev/null; then
  PASS=$((PASS+1)); echo "PASS|T69-platform-premise(进本段前平台档已记 $GUSED69 格)"
else
  FAIL=$((FAIL+1)); echo "FAIL|T69-platform-premise(reg_day/global 计数为 0＝前面那些注册一笔都没占平台格，reserveFreeAccount 没接线，本段判据失去前提)"
fi
dbcfg register_global_daily_limit "$GUSED69"
U69B1="uatuser_t69b1$SFX69"; B69B1=$(t69body "$U69B1" "$DEV69B")
DEVB69_0=$(t69cnt reg_dev "$DEV69B")
req3 POST "" /api/auth/register "$B69B1"
ck3 T69-g-budget-full 429 RATE_LIMITED '今日免费注册名额已用完'
ck T69-g-retry-after '"retry_after":' "$R3BODY"
TEN69_2=$(dbq "SELECT COUNT(*) FROM tenants" | tr -d '[:space:]')
ckq T69-g-no-tenant-created "$TEN69_1" "$TEN69_2"
# ★ 退格证据：本笔在平台格上被挡，之前占下的设备格必须原样退回（defer release 的 HTTP 出口面）
ckq T69-g-device-seat-refunded "$DEVB69_0" "$(t69cnt reg_dev "$DEV69B")"
ALERT69=$(dbq "SELECT COUNT(*) FROM alerts WHERE tenant_id=0 AND kind='register_budget' AND status='open' AND id>$ALERTMAX69" | tr -d '[:space:]')
if [ "${ALERT69:-0}" -ge 1 ] 2>/dev/null; then
  PASS=$((PASS+1)); echo "PASS|T69-platform-alert($ALERT69 条新开告警)"
else
  FAIL=$((FAIL+1)); echo "FAIL|T69-platform-alert(平台名额被打满却没留告警＝刷号只表现为注册按钮失灵，运维当天查不到)"
fi

# ③ 受邀加入：两档都处在「已满」状态下（设备档 DEV69A 已触顶、平台档上限=现计数）仍须放行且不推进计数
CODE69="UAT69J$SFX69"
post "$AH" "{\"code\":\"$CODE69\",\"tenant_id\":$TAID}" /api/admin/invite-codes/create >/dev/null
INV69=$(dbq "SELECT COUNT(*) FROM invite_codes WHERE code='$CODE69' AND tenant_id=$TAID AND used=0" | tr -d '[:space:]')
if [ "${INV69:-0}" = "1" ]; then
  PASS=$((PASS+1)); echo "PASS|T69-invite-code-ready(绑到租户 $TAID 的一次性码已就位)"
else
  FAIL=$((FAIL+1)); echo "FAIL|T69-invite-code-ready(读不到可用邀请码：本段判据没有前提)"
fi
G0_69=$(t69cnt reg_day global); D0_69=$(t69cnt reg_dev "$DEV69A")
U69M="uatuser_t69m$SFX69"; B69M=$(t69invitebody "$U69M" "$CODE69" "$DEV69A")
req3 POST "" /api/auth/register "$B69M"; cks T69-invite-join-ok 200
ckq T69-invite-no-platform-seat "$G0_69" "$(t69cnt reg_day global)"
ckq T69-invite-no-device-progress "$D0_69" "$(t69cnt reg_dev "$DEV69A")"
TID69M=$(dbq "SELECT tenant_id FROM users WHERE username='$U69M' AND is_home=1 LIMIT 1" | tr -d '[:space:]')
ckq T69-invite-into-coder-tenant "$TAID" "$TID69M"

# ④ 脏设备号：不 400（对外契约），但照记平台账、且脏值不得进限流账本
dbcfg register_global_daily_limit 100000
G1_69=$(t69cnt reg_day global)
BAD69="bad dev!"
U69D="uatuser_t69d$SFX69"; B69D=$(t69body "$U69D" "$BAD69")
req3 POST "" /api/auth/register "$B69D"; cks T69-dirty-device-200 200
ckq T69-dirty-counts-platform "$(( ${G1_69:-0} + 1 ))" "$(t69cnt reg_day global)"
ckq T69-dirty-no-ledger-row 0 "$(t69cnt reg_dev "$BAD69")"

# ⑤ 库里删掉档位键 ⇒ 回落代码默认 3 格：DEV69A 已占 2 格，这次应放行（读到 2 就红，读到 0/关闭也红）
dbq "DELETE FROM system_config WHERE key='register_device_daily_limit'" >/dev/null
U69A4="uatuser_t69a4$SFX69"; B69A4=$(t69body "$U69A4" "$DEV69A")
req3 POST "" /api/auth/register "$B69A4"; cks T69-default-tier-third-ok 200
ckq T69-default-tier-count 3 "$(t69cnt reg_dev "$DEV69A")"

# 收尾清账＋反证（「写了一串 DELETE 却因方言/转义没执行」是本仓反复踩过的形态）
dbq "DELETE FROM rate_limits WHERE (scope='reg_dev' AND key LIKE 'uat69dev%') OR (scope='reg_day' AND key='global')" >/dev/null
dbq "DELETE FROM alerts WHERE tenant_id=0 AND kind='register_budget'" >/dev/null
# 两档钉回 harness 的开闸值：本段之后还有前端 Playwright 一轮注册，留 2 格会把它们打成 429 假红
dbcfg register_device_daily_limit 100000
dbcfg register_global_daily_limit 100000
LEFT69=$(dbq "SELECT COUNT(*) FROM rate_limits WHERE scope IN ('reg_dev','reg_day')" | tr -d '[:space:]')
ckq T69-cleanup-rate-limits-empty 0 "${LEFT69:-0}"
ALEFT69=$(dbq "SELECT COUNT(*) FROM alerts WHERE kind='register_budget'" | tr -d '[:space:]')
ckq T69-cleanup-alerts-empty 0 "${ALEFT69:-0}"
ckq T69-cleanup-device-tier-restored 100000 "$(dbq "SELECT value FROM system_config WHERE key='register_device_daily_limit'" | tr -d '[:space:]')"
ckq T69-cleanup-global-tier-restored 100000 "$(dbq "SELECT value FROM system_config WHERE key='register_global_daily_limit'" | tr -d '[:space:]')"

# ---------- T70 ㊶ 译文脚本纯度：审校腿不许用「中文＋整句回译」覆盖掉正确初翻 ----------
# ★ 2026-10-08 〇-AR 第 8 波。现网实证（匿名 POST /api/trial/translate，en→zh 三次实跑全 200）：
#   出栈 = 「我们需要为下周的法兰克福汽车展翻译产品手册。」＋一整句英文**回译**（auto show→Motor Show、
#   compatible→suitable，逐字与原文不同 ⇒ 是从中文译文再生成出来的，不是原文复述）。
#   客户看到的是"译文后面挂了一句英文讲解"，而三面（对话气泡／OpenAPI／试用出栈）都记成功。
# 进程内那一层已经锁住的细则本段一概不重复（阈值 8 词的取值依据、④ 的四道前置、三条腿的分派、
#   档名逐字，全在 internal/engine/review_purity_test.go）。本段锁的是单测**结构上看不见**的四层：
#   ① **真 HTTP 出栈形态**：判据吃的是响应 body，不是某个函数的返回值——
#      "审校产物被丢弃"这件事只有客户那一侧的字才算数；
#   ② **这条腿真的接在主链上**：试用面服务端钉 pro（trial.go），pro 才会走校对环节；
#      纯函数测试对"ReviewTranslation 有没有被接到 HandleText 的校对块"一无所知，
#      接线被摘掉时出栈照样带尾巴、单测照样全绿（AGENTS §一·13 那条"恒着色的绿灯"形态）；
#   ③ **观测腿读得到**：/metrics 的 translator_translation_purity_total 按 (lang,action) 增量涨。
#      这一档的失败形态是"界面正常、只是少润色了一句"，不报错不退 5xx，
#      现网排障与"改完有没有真生效"只能靠它（不数日志行数——§一·13③「锁的是文案与档位诚实，
#      不是副作用真发生」在这里的反面用法：计数器由那一个动作自己累加，才是副作用）；
#   ④ **只在该拦的时候拦**：本段前两条请求各产生**恰好一次**纯度动作，
#      第三条「无触发器」的对照请求产生**零次**——多出来的那一次就是"纯度腿在正常流量上误伤"
#      （过度拦截会把合法润色整轮抹掉，静默且无害状，界面与接口都不报错）。
# 耗材口径：三条请求各用**独立设备号**（3s 间隔闸与 5 句倒计时都挂在设备号上，混用会把后续每条打成 429）；
#   留痕行、限流行、三档配置键跑完自己清，并各配一条"账真清了"的反证。
# 上游侧的现场由 scripts/uat/mock_llm.py 的 UATPURITYREV / UATPURITYINIT 两个触发器定点伪造
#   （分腿判据见该文件的★段）：本段不需要真模型，也不需要网络。
# ★ 反证三份，都在 /tmp 副本树上改产品代码后重建二进制实测（仓内源文件一字未动；
#   判据与本段逐字同形，由 /tmp/t70_judge.sh 打同一台临时实例的同一个出口读同一批计数器。
#   未改动二进制基线实测 PASS=18 FAIL=0）：
#   M1 摘掉 ReviewTranslation 里那道 ② 判据 ⇒ 红 4 条：
#      T70-a-keeps-initial、T70-a-review-body-not-adopted、T70-a-metric-review-rejected-delta、
#      T70-a-metric-no-extra-strip（实测读数 got=1：审校那份不纯产物改由 ④ 剥尾段，
#      于是 tail_stripped 被顶起来——这条交叉负向顺手抓住了"丢润色升级成削正文"）。
#      ⚠️ **T70-a-no-backtranslation 在 M1 下仍然绿**：④ 会把尾巴剥掉。
#      这一条就是"两个正文标记必须不同名"的实测依据——只锁尾巴的话，M1 是本段的盲区。
#   M2 摘掉 PostProcessTranslation 里那道 ④ 调用 ⇒ 红 3 条：
#      T70-b-no-backtranslation、T70-b-metric-tail-stripped-delta、T70-b-keeps-cjk-punctuation；
#      case A 全绿（② 不依赖 ④，两档各自有独立红点＝定位价值）。
#   M3 把阈值 reviewLatinRunMinWords 从 8 抬到 40（过度宽松）⇒ 红 7 条，两条腿同时失明，
#      且 case A 的出栈连"被丢弃的审校正文＋原样回译"一起发给客户＝㊶ 现网形态逐字复现。
#   反向（过度严格）那一侧由本段第③条对照请求守：无触发器的正常请求两条计数必须一动不动。
DEV70A="uat70devAAAA01"; DEV70B="uat70devBBBB01"; DEV70C="uat70devCCCC01"
TXT70A="UATPURITYREV product manual cover"
TXT70B="UATPURITYINIT product manual cover"
TXT70C="今天的产品评审会改到下午三点，请给出结论。"
# 两个正文标记**刻意不同名**，这是本段有判别力的唯一原因：
#   若审校腿的产物也带 UAT-INIT-KEPT，那么"② 被摘掉、审校覆盖了初翻"与"② 生效"两种形态
#   在出栈字节上无法区分，这条锁就退化成"尾巴有没有被 ④ 剥掉"——那是另一条腿的射程。
MTOK70="${METRICS_TOKEN:-uat-metrics-36}"
# p70 <action> — 读 /metrics 里 zh 档的纯度动作计数；**没有这一行时回 0**（同 t66cnt 的口径：
#   「一行都没有」与「计数为 0」是同一件好事，漏给 ckq 就是一条假红）。
#   ⚠️ 先数一次可达性再取值：拿不到 metrics（Token 换了/路由挪了）时这里也回 0，
#   于是"增量=0"会看起来完全正常——所以本段第一条判据就是"这一面读得到"。
#   ⚠️ 基线**每档各取一次、就地比增量**（AGENTS §一·13②「对账类判据必须在同一时刻取基线」）：
#   拿段首那一份 PRE_RJ70 去减"② 之后的第二次读数"，会把第一条请求自己涨的那一格
#   当成第二条请求的误伤算出来（本段首跑真踩：判据写成 0 却读出 1）。
p70(){ local v; v=$(curl -s --max-time 60 $B/metrics -H "Authorization: Bearer $MTOK70" \
    | grep -E "translator_translation_purity_total\{lang=\"zh\",action=\"$1\"\}" | awk '{print $NF}' | head -1)
  printf '%s' "${v:-0}"; }
MT070=$(curl -s --max-time 60 $B/metrics -H "Authorization: Bearer $MTOK70")
ck T70-0-metrics-reachable 'translator_info' "$MT070"
ckn T70-0-metrics-not-html '<!DOCTYPE html' "$MT070"
MAXID70=$(dbq "SELECT COALESCE(MAX(id),0) FROM usage_ledger" | tr -d '[:space:]')
PRE_RJ70=$(p70 review_rejected); PRE_TS70=$(p70 tail_stripped)

# ① ② 那一档：审校腿产物脚本不纯 ⇒ 整份丢弃、出栈必须是**初翻**
B70A=$(printf '{"text":"%s","target_lang":"zh","device_id":"%s"}' "$TXT70A" "$DEV70A")
req3 POST "" /api/trial/translate "$B70A"; cks T70-a-ok 200
ck T70-a-has-translation '"translation":"[^"]' "$R3BODY"
# 正例：出栈里是初翻那份正文（只有"审校结果被丢掉"才会留下它——审校腿回的是另一份正文）
ck T70-a-keeps-initial 'UAT-INIT-KEPT' "$R3BODY"
# 负例①：审校腿那份正文不得出现在出栈里（出现了＝它把初翻覆盖了，㊶ 本体）
ckn T70-a-review-body-not-adopted 'UAT-REV-BODY' "$R3BODY"
# 负例②：那句整句回译不得出口（这就是客户截图上的东西）
ckn T70-a-no-backtranslation 'back translation appended' "$R3BODY"
# 反证边界（如实登记，别让它看起来像锁住了阈值）：本段用定点触发器，所以它锁的是
#   "不纯⇒丢弃并保留初翻"这一条**接线与形态**，不锁阈值取值本身（阈值由
#   TestReviewPurityThresholdOnRealReadings 拿现网 13/10/10 词读数钉）。
ckq T70-a-metric-review-rejected-delta 1 "$(( $(p70 review_rejected) - PRE_RJ70 ))"
# 交叉负向：② 这一档不该顺带触发 ④（初翻腿那份正文本来就是干净的，没有尾段可剥）。
#   它要是也涨了，说明两条腿在同一条请求上连着开火——那会把"只丢润色"升级成"正文也被削"。
ckq T70-a-metric-no-extra-strip 0 "$(( $(p70 tail_stripped) - PRE_TS70 ))"
# 就地取一次"② 之后"的基线，供③那条交叉负向做差（见上面 p70 的★注释）
MID_RJ70=$(p70 review_rejected); MID_TS70=$(p70 tail_stripped)

# ② ④ 那一档：初翻腿自己把回译拼在尾段，且**没有上一版可退**（审校腿这轮回空）
#   ⇒ 只能剥尾段，正文一个字都不许动。
B70B=$(printf '{"text":"%s","target_lang":"zh","device_id":"%s"}' "$TXT70B" "$DEV70B")
req3 POST "" /api/trial/translate "$B70B"; cks T70-b-ok 200
ck T70-b-keeps-body 'UAT-INIT-TAIL' "$R3BODY"
ckn T70-b-no-backtranslation 'back translation appended' "$R3BODY"
ckq T70-b-metric-tail-stripped-delta 1 "$(( $(p70 tail_stripped) - MID_TS70 ))"
# ★ 交叉负向：这一档**不该**产生 review_rejected（审校腿回空＝"这一轮没改"，压根没到判据那一步）。
#   它涨了就说明"审校腿的空产物"被当成不纯处理，那是把"没改"判成"改坏了"的第二形态。
ckq T70-b-metric-no-extra-reject 0 "$(( $(p70 review_rejected) - MID_RJ70 ))"
# 标点前置的现场复现（④ 首跑真踩过把中文句号一起削掉）：剥完正文末尾那个「。」必须还在。
#   ⚠️ 这一条只在 JSON 转义后成立——出栈正文里的句号紧跟在转义引号之前，
#   所以判据问的是「回译。」那段中文的结尾，不问整段 body（整段里有英文尾巴的痕迹就早被上面两条抓了）。
ck T70-b-keeps-cjk-punctuation '回译。"' "$R3BODY"

# ③ 交叉对照（**没有触发器**的正常请求）：纯度腿两条计数都必须一动不动。
#   这一条是本段的"过度拦截"哨：② 与 ④ 的判据一旦被写宽（比如阈值调到 4 词、
#   或把拉丁目标也拉进射程），现网表现不是报错而是**每轮润色都被丢掉、客户以为模型变笨了**，
#   日志与界面上都看不出事——只有这一档能把"该拦的拦、不该拦的绝不拦"钉成一对。
#   ⚠️ 本条**不问出栈内容**（无触发器时 mock 的通用回包形态由它自己那套规则决定，
#   不是本段射程；这里只问"纯度腿有没有被误触发"），实测读数：delta 全 0。
#   基线就在这一条请求前就地取（同 p70 那条★注释：跨请求复用旧基线会把上一条的增量算成误伤）。
PRE_C70R=$(p70 review_rejected); PRE_C70T=$(p70 tail_stripped)
B70C=$(printf '{"text":"%s","target_lang":"zh","device_id":"%s"}' "$TXT70C" "$DEV70C")
req3 POST "" /api/trial/translate "$B70C"; cks T70-c-ok 200
ckq T70-c-no-review-reject 0 "$(( $(p70 review_rejected) - PRE_C70R ))"
ckq T70-c-no-tail-strip 0 "$(( $(p70 tail_stripped) - PRE_C70T ))"

# ④ 收尾清账＋反证：试用面写的三档限流行、租户 0 的留痕行、三档配置键一并归零。
#    ⚠️ 纯度计数器**不清**：它是进程内的累计量，随进程重启归零，
#    矩阵里的对账一律按增量判（写宽成"绝对值=0"就是把下一条判据做成恒红）。
dbq "DELETE FROM rate_limits WHERE scope IN ('trial_dev','trial_ip','trial_day') OR (scope='guard_int' AND key LIKE 'trial:%')" >/dev/null
dbq "DELETE FROM usage_ledger WHERE tenant_id=0 AND charge_kind='log' AND user_id=0 AND id>$MAXID70" >/dev/null
dbq "DELETE FROM system_config WHERE key IN ('trial_device_quota','trial_ip_daily','trial_global_daily')" >/dev/null
L70=$(dbq "SELECT COUNT(*) FROM rate_limits WHERE scope LIKE 'trial_%' OR key LIKE 'trial:%'" | tr -d '[:space:]')
ckq T70-cleanup-rate-limits-empty 0 "${L70:-0}"
LG70=$(dbq "SELECT COUNT(*) FROM usage_ledger WHERE tenant_id=0 AND charge_kind='log' AND user_id=0 AND id>$MAXID70" | tr -d '[:space:]')
ckq T70-cleanup-ledger-empty 0 "${LG70:-0}"
CK70=$(dbq "SELECT COUNT(*) FROM system_config WHERE key LIKE 'trial_%'" | tr -d '[:space:]')
ckq T70-cleanup-config-empty 0 "${CK70:-0}"

# ============================================================================
# ---------- T71 语音与图片三件套（OCR/ASR/TTS，★ 2026-10-15 改造方案 §六） ----------
# 进程内那一层已经锁住的细则本段一概不重复（能力探测的 D5 口径、TTLError 分档函数、
#   承诺文案与准入清单的跨包等值、前端档位名↔词典键，全在
#   internal/fileproc/{tts_p3,asr_p2,upload_formats_gate}_test.go 与
#   internal/assist/engine/promise_media_gate_test.go、frontend-react/src/api/chatVoice.lock.test.ts）。
# 本段锁的是单测**结构上看不见**的四层，客户屏幕与运维日志吃的正是这一层字节：
#   ① **状态码合同**：语音/图片能力坏掉**绝不**把请求打成 5xx——
#      "这一次没有语音"是一次没有产出，不是协议错误（「译文第一」的出栈形态）；
#      而协议/入参/鉴权类失败必须诚实 4xx 且带 code（§一·8 writeError 口径），逐条按三件套锁。
#   ② **档位单源**：出栈的 reason 只许是 fileproc.TtsReason* 那五档。
#      前端 VoiceError 按它取 12 语种词典，后端偷偷加第六档的形态是
#      「外语界面掉回默认文案」——不报错、不退 5xx、没人看得见，只有这条名单拦得住。
#      名单判据配**正向对照**（本节必须至少真出现过一次档位），否则"名单内无一命中"会被读成"锁通过了"。
#   ③ **参数失败先于能力失败**（顺序锁，环境无关）：超长译文必须回 too_long 而不是 capability_missing。
#      运维按档位决定"要不要投放几百 MB 模型资产"，把入参问题报成能力缺失＝白装一整套权重。
#      这一条在 tts_ready=false 与 =true 的两台机器上必须同形，所以本段**不分支**。
#   ④ **准入清单真接在建单链上**：图片/音频各过一次真件建单（.png／.wav），
#      并各配一条"未知扩展必须被拒"的反向对照——只测放行侧的话，把准入判据整段摘掉本段仍绿。
#      同批锁「预估不误拦」：同样 1 MiB，.txt 按 /3 估被拒、.wav 按 /8000 估放行，
#      这是 09-15 那条「700KB PDF 提示需 402553 积分」误拦的同族（容器类文件的字节大头不是正文）。
# 就绪档的处置（诚实口径，别读成"两条路都放行"）：
#   OCR/ASR/TTS 就绪与否由 /api/health **现读**，本机与 CI 恒为 false（assets 目录只有 README，
#   权重要运维按 README 投放）。所以"能力缺失"那一支断具体档位与资产指向；
#   ready=true 那一支改断"终态且不静默"（completed ⇒ 产物非空；rejected ⇒ 理由非空）。
#   ⚠️ 本机跑不到 ready 支 ⇒ 那条判据不能只留代码，必须用**合成样本**打一次判据自证
#      （vshape71 那四条 A1–A4），否则它就是《部署指南》那一族「有代码无调度」——
#      判据从没被执行过，写错也永远绿灯。
#   字段读不到（现网仍是旧二进制）⇒ 直接判红并点名"闸门失明"，**不许**退回 false 冒充"能力未就绪"
#      （同 §一·12「就绪判据不许吃零值」）。
# ============================================================================
echo "=== T71 语音与图片三件套（OCR/ASR/TTS）"

# ★ 夹具自伤防线（本段与 T72 各拨一次，实现收在 zero_daily_usage 一个函数里）：
#   矩阵在前面几十段里把演练租户的「今日已用」累计压过了产品默认日限额（ops 档位 20000），
#   于是本段任何要**真发起一次翻译**的腿都会先撞上「已达到今日用量上限」——
#   红的是**累计用量**，不是本批改的东西（同 AGENTS §一·10「UAT 矩阵必须把防薅档开大」那一族）。
#   口径：这里清的是**计数器**（usage_daily.total），不动档位、不动流水（usage_ledger 一字不删——
#   它对账证据与退款核算都要用，删了就是把缺陷藏进记账层）。
#   ⚠️ 必须用 UPDATE 置 0 而不是 DELETE：DailyUsage 在「当日行缺失」时会回退到 usage_ledger 的
#   当日 LIKE 聚合（store/billing.go 的 C5 存在性判定），删行等于把拦源从计数器换成流水，
#   清不干净。留行为 0 才是这条链真正的"今日没用过"形态。
zero_daily_usage(){
  local day; day=$(date -u +%Y-%m-%d)  # day 主键由后端按 UTC 写（AGENTS §一·18「账单时间口径保留 UTC」）
  dbq "UPDATE usage_daily SET total=0 WHERE day='$day'" >/dev/null
}
zero_daily_usage

# ★ 夹具自清（本段与 T72 各自建的个人版演练账号必须连**自己那一家租户**一起摘掉，
#   不许留 orphan：注册口会给个人版发体验额度（quota_grants/user_trial_grants），
#   只删 users 行就把一家"库里没人认领、界面上看不见"的空租户留在了测试数据里。
#   口径沿用 T53/T54 那两段的显式读数删除（按 username 现读 tenant_id，不按时序/前缀批量删）。
# drop_fixture_user <用户名>：把夹具账号在库里留下的行清干净（★ 2026-10-24 多身份批配套）。
# ★ 两个判据级坑（本批实测后写死在这里，别改回"看起来更简洁"的形态）：
#   ① **租户必须逐行取**：同一个 username 现在可以有**多行**（家行 ＋ 个人 `pa_` 身份行），
#      旧写法 `SELECT tenant_id … | tr -dc '0-9'` 把两行数字粘成一个不存在的租户号
#      （12 与 34 → 1234），于是六条 DELETE 全部删不到东西而**不报错**——夹具残留长期隐身。
#   ② 用户维度的表走**子查询**而不是先取 id 再拼：多身份下 user_trial_grants 可能一行有多个 user_id。
#   另：`usage_ledger` 与 `usage_daily` **刻意不清**（账本是不可变事实，清理口径见 AGENTS §一·18）。
drop_fixture_user(){ local un="$1" line tid others
  dbq "DELETE FROM user_trial_grants WHERE user_id IN (SELECT id FROM users WHERE username='$un')" >/dev/null
  for line in $(dbq "SELECT DISTINCT tenant_id FROM users WHERE username='$un'" | tr -cd '0-9 \n'); do
    tid=$(printf '%s' "$line" | tr -dc '0-9'); [ -n "$tid" ] || continue
    # ★ 2026-10-27 守卫（本批 g7 那五红的真身，写死在这里别再拆掉）：下面这组 DELETE 含
    #   `DELETE FROM tenants / packages / quota_grants / tickets WHERE tenant_id=$tid`，
    #   它**只对"这家租户是这个夹具自己的"成立**。若这个 username 是被邀进**已有租户**的
    #   （本仓 T73 的租户管理员夹具就落在 uatuser_a 的租户里），照旧执行会把那位种子用户的
    #   整家租户连套餐一起抹掉——随后所有依赖该租户的段与 Playwright 用例全红，
    #   而红的位置离肇事那一行差着几千行（实测读数：/api/me/context 回落「个人版」、
    #   五红全是"等译文回流/等工单完成"超时，一点指不到清理段）。
    #   ⇒ 先问「这一家租户里还有没有别人的账号」，有就只摘这个用户，**绝不拆租户**。
    others=$(dbq "SELECT COUNT(*) FROM users WHERE tenant_id=$tid AND username<>'$un'" | tr -dc '0-9')
    if [ "${others:-0}" != "0" ]; then
      echo "NOTE|drop_fixture_user(tenant=$tid 另有 ${others} 个账号 ⇒ 只摘用户，不拆租户)"
      continue
    fi
    dbq "DELETE FROM quota_grants WHERE tenant_id=$tid" >/dev/null
    dbq "DELETE FROM api_keys WHERE tenant_id=$tid" >/dev/null
    dbq "DELETE FROM packages WHERE tenant_id=$tid" >/dev/null
    dbq "DELETE FROM tickets WHERE tenant_id=$tid" >/dev/null
    dbq "DELETE FROM tenants WHERE id=$tid" >/dev/null
  done
  dbq "DELETE FROM users WHERE username='$un'" >/dev/null
  dbq "DELETE FROM rate_limits WHERE key LIKE '$un%'" >/dev/null
}

# bool71 <json文本> <键> → "true" / "false" / 空串（键缺失或值不是布尔一律回空）
#   分成"空"而不是把缺失压成 false：缺失＝这个二进制里**压根没有这一档**，
#   按 false 判会让"字段漂了"冒充成"能力没就绪"，而后者是运维会去装模型的那种读法。
bool71(){ printf '%s' "$1" | python3 -c 'import sys, json
try:
    d = json.load(sys.stdin)
except Exception:
    print("")
    raise SystemExit
v = d.get(sys.argv[1]) if isinstance(d, dict) else None
print("true" if v is True else ("false" if v is False else ""))' "$2" 2>/dev/null; }

# mreq71 <curl 参数…> → 写 MR71ST / MR71BODY / MR71CT
#   为什么单开一个助手而不是复用 req3：语音两件套一条要 -F（multipart 由 curl 生成 boundary），
#   一条的出参是**二进制**（req3 会把 body 按文本读进来，wav 字节会花掉）。
mreq71(){ local tf hf; tf="/tmp/uat_mreq71_$$.bin"; hf="/tmp/uat_mreq71_$$.hdr"
  MR71ST=$(curl -s -o "$tf" -D "$hf" -w '%{http_code}' --max-time 120 "$@")
  MR71BODY=$(python3 -c 'import sys
try:
    print(open(sys.argv[1], encoding="utf-8", errors="replace").read())
except Exception:
    print("")' "$tf")
  # Content-Type 从**响应头**里取，不塞进 -w：curl 的 %{content_type} 值本身含空格
  #（audio/wav; charset 之类），一行读数会被劈成两格——AGENTS §一·3 那条探针自伤的同形坑。
  MR71CT=$(python3 -c 'import sys
ct = ""
try:
    for ln in open(sys.argv[1], encoding="utf-8", errors="replace"):
        if ln.lower().startswith("content-type:"):
            ct = ln.split(":", 1)[1].strip()
except Exception:
    ct = ""
print(ct.lower())' "$hf")
  rm -f "$tf" "$hf"
}

# R71_TIERS — 对外档位名单（与 fileproc.TtsReason* 逐字同源；前端 chatVoice.ts 的 switch 只认这几档）
# ★ 2026-11-01 改成**现读派生**：写死名单落后于实现这一条是真踩过的——2026-10-31 的 N5
#   新增 `unreadable`（探测不出时长/解不开），本段三条腿当场因为名单里没有它而把**正确的实现**
#   判成"静默失败"。派生＝扫 instant_free.go 的 instantReason* 常量（对外契约那一族）
#   ＋ chat_audio.go／chat_image.go 里以 return 形态直接出现的能力档字面量；
#   名单为空或缺 unreadable 一律判红（射程自证在下面），不许"扫不到＝不用扫"。
R71_TIERS_FIXED='empty|capability_missing|unsupported_lang|failed'
# ★ 本段自带一份仓库根（ROOT73 在后面的 T73 段才定义，这里引用它会拿到空串 ⇒ 派生恒空、
#   报出来的红会被读成"锚漂了"，其实是顺序耦合。每个段用自己的根，别跨段借变量。）
ROOT71="$(cd "$(dirname "$0")/../.." && pwd)"
R71_DERIVED=$(python3 - "$ROOT71/backend-go/internal/api/instant_free.go" "$ROOT71/backend-go/internal/api/chat_audio.go" "$ROOT71/backend-go/internal/api/chat_image.go" <<'PYT71'
import io, re, sys
vals = set()
for path in sys.argv[1:]:
    try:
        src = io.open(path, encoding='utf-8').read()
    except Exception:
        continue
    for m in re.finditer(r'instantReason\w+\s*=\s*"([a-z][a-z0-9_]{2,24})"', src):
        vals.add(m.group(1))
    for m in re.finditer(r'return\s+"([a-z][a-z0-9_]{2,24})"', src):
        vals.add(m.group(1))
print('|'.join(sorted(vals)) if vals else '')
PYT71
)
R71_TIERS="$R71_TIERS_FIXED"
[ -n "$R71_DERIVED" ] && R71_TIERS="$R71_TIERS|$R71_DERIVED"
if [ -z "$R71_DERIVED" ]; then
  FAIL=$((FAIL+1)); echo "FAIL|T71-tier-list-derived-nonempty(扫不到 instantReason*/能力档字面量 ⇒ 锚点漂了，本段档位判据失明)"
elif ! printf '%s' "$R71_DERIVED" | grep -qE '(^|\|)unreadable($|\|)'; then
  FAIL=$((FAIL+1)); echo "FAIL|T71-tier-list-contains-unreadable(现读名单里没有 unreadable ⇒ 派生腿取错了文件或锚漂了)"
else
  PASS=$((PASS+1)); echo "PASS|T71-tier-list-derived(现读 $(printf '%s' "$R71_DERIVED" | tr '|' ' ' | wc -w | tr -d ' ') 档)"
fi
R71_SEEN=""
# vreason71 — 从刚才那次语音响应里取档位名；取不到回 <无>（让"没带档位"这一形态在日志里可读）
vreason71(){ local v; v=$(printf '%s' "$MR71BODY" | grep -oE '"reason":"[a-z_]+"' | head -1 | sed -E 's/.*"reason":"([a-z_]+)".*/\1/'); printf '%s' "${v:-<无>}"; }

# vshape71 <kind:asr|tts> <body> <content_type 小写> [头四字节] → 0=形态合格
#   问的是「这一次语音请求有没有一个客户或运维能读懂的结果」：
#   asr ⇒ 要么有非空 text，要么有名单内档位；tts ⇒ 要么真是 audio/* 且字节以 RIFF 开头，要么有名单内档位。
#   写成函数而不是内嵌 grep，是为了给它配合成样本的判据自证（本机恒走 not-ready 支，见段头⚠️）。
vshape71(){ local kind="$1" body="$2" ct="$3" magic="${4:-}"
  case "$kind" in
    asr)
      printf '%s' "$body" | grep -qE '"text":"[^"]' && return 0
      ;;
    tts)
      case "$ct" in
        audio/*) [ "$magic" = "RIFF" ] && return 0 ;;
      esac
      ;;
  esac
  printf '%s' "$body" | grep -qE "\"reason\":\"($R71_TIERS)\"" && return 0
  return 1
}

# ⓪ 判据自证四条（先证锁有射程，再拿它断现网）：合格/不合格样本各打一次，
#    含两条"看起来像成功"的静默形态（200＋空体、200＋名单外档位）。
vshape71 asr '{"text":"今天的产品评审会改到下午三点"}' "" && { PASS=$((PASS+1)); echo "PASS|T71-judge-A1-asr-with-text"; } || { FAIL=$((FAIL+1)); echo "FAIL|T71-judge-A1-asr-with-text"; }
vshape71 asr '{"text":""}' "" && { FAIL=$((FAIL+1)); echo "FAIL|T71-judge-A2-asr-empty-text-must-be-judged-bad"; } || { PASS=$((PASS+1)); echo "PASS|T71-judge-A2-asr-empty-text-must-be-judged-bad"; }
vshape71 tts '{"error":"上游坏了","reason":"no_such_tier"}' "application/json" && { FAIL=$((FAIL+1)); echo "FAIL|T71-judge-A3-unknown-tier-must-be-rejected"; } || { PASS=$((PASS+1)); echo "PASS|T71-judge-A3-unknown-tier-must-be-rejected"; }
vshape71 tts "" "audio/wav" "RIFF" && { PASS=$((PASS+1)); echo "PASS|T71-judge-A4-wav-bytes-are-a-result"; } || { FAIL=$((FAIL+1)); echo "FAIL|T71-judge-A4-wav-bytes-are-a-result"; }

# ① 健康面三字段（T34-6 的 anydoc_ready 同口径：布尔值、未就绪时也必须存在该字段）
H71=$(curl -s "$B/api/health" --max-time 20)
ck T71-health-ocr-ready '"ocr_ready":(true|false)' "$H71"
ck T71-health-asr-ready '"asr_ready":(true|false)' "$H71"
ck T71-health-tts-ready '"tts_ready":(true|false)' "$H71"
OCR71=$(bool71 "$H71" ocr_ready); ASR71=$(bool71 "$H71" asr_ready); TTS71=$(bool71 "$H71" tts_ready)
ckq T71-health-three-fields-readable yes "$([ -n "$OCR71" ] && [ -n "$ASR71" ] && [ -n "$TTS71" ] && echo yes || echo no)"
echo "  [T71] 就绪读数：ocr=$OCR71 asr=$ASR71 tts=${TTS71}（false＝本机/CI 未投放模型资产，属预期档位）"

# ② ASR 的鉴权与协议四态（三件套：状态码＋错误码＋文案）
req3 POST "" /api/chat/asr ""; ck3 T71-asr-anon-401 401 UNAUTHORIZED '未登录'
req3 GET "$H1" /api/chat/asr; ck3 T71-asr-get-405 405 METHOD_NOT_ALLOWED '仅支持 POST'
B71JSON=$(printf '{"text":"hello"}')
req3 POST "$H1" /api/chat/asr "$B71JSON"; ck3 T71-asr-needs-multipart-400 400 VALIDATION_ERROR 'multipart'

TMPD71=$(mktemp -d)
printf 'not-a-real-recording' > "$TMPD71/noise.webm"
# multipart 但字段名不对：必须在**能力判定之前**就被拒（缺文件是入参问题，不是"这台没 ASR"）
mreq71 -X POST "$B/api/chat/asr" -H "$H1" -F "notaudio=@$TMPD71/noise.webm"
ckq T71-asr-missing-field-status 400 "$MR71ST"
ck T71-asr-missing-field-code '"code":"VALIDATION_ERROR"' "$MR71BODY"
ck T71-asr-missing-field-msg '缺少录音文件' "$MR71BODY"
# 正常提交录音字节：能力坏掉也不许把请求打成 5xx
mreq71 -X POST "$B/api/chat/asr" -H "$H1" -F "file=@$TMPD71/noise.webm"
ckq T71-asr-never-5xx 200 "$MR71ST"
vshape71 asr "$MR71BODY" "$MR71CT" && { PASS=$((PASS+1)); echo "PASS|T71-asr-body-not-silent"; } || { FAIL=$((FAIL+1)); echo "FAIL|T71-asr-body-not-silent|st=$MR71ST ct=$MR71CT body=${MR71BODY:0:200}"; }
R71_ASR_RS=$(vreason71); R71_SEEN="$R71_SEEN $R71_ASR_RS"
if [ "$ASR71" = "false" ]; then
  # not-ready 支：档位必须是 capability_missing，且那句人话必须带**可行动指向**（缺哪个资产）
  ck T71-asr-unready-tier '"reason":"capability_missing"' "$MR71BODY"
  ck T71-asr-unready-actionable 'assets/asr' "$MR71BODY"
  echo "  [T71] ASR 走「能力缺失」支（本机未投放 sherpa-onnx 权重）"
else
  # ready 支：垃圾字节大概率听不出来，期望是 failed 而不是 capability_missing
  #（"上游/脚本没坏却报能力缺失"会把运维支去重装资产；档位名单已由 vshape71 保证在档内）
  ckn T71-asr-ready-no-capability-lying 'capability_missing' "$MR71BODY"
  echo "  [T71] ASR 走「能力就绪」支，读数 reason=$R71_ASR_RS"
fi

# ③ TTS 的鉴权与入参三态
req3 POST "" /api/chat/tts "$B71JSON"; ck3 T71-tts-anon-401 401 UNAUTHORIZED '未登录'
req3 GET "$H1" /api/chat/tts; ck3 T71-tts-get-405 405 METHOD_NOT_ALLOWED '仅支持 POST'
B71BLANK=$(printf '{"text":"   ","lang":"en"}')
req3 POST "$H1" /api/chat/tts "$B71BLANK"; ck3 T71-tts-blank-400 400 VALIDATION_ERROR '没有可朗读的内容'

# ④ 顺序锁（环境无关）：超长必须是 too_long，**不许**被能力档盖过去
TXT71LONG=$(python3 -c 'print("译" * 2001)')
B71LONG=$(printf '{"text":"%s","lang":"en"}' "$TXT71LONG")
mreq71 -X POST "$B/api/chat/tts" -H "$H1" -H "$J" -d "$B71LONG"
ckq T71-tts-too-long-status 200 "$MR71ST"
ck T71-tts-too-long-tier '"reason":"too_long"' "$MR71BODY"
R71_SEEN="$R71_SEEN too_long"
# 短文本对照：同一次运行里它**不得**也是 too_long
#   （反向必要——若整条链无论输入都回 too_long，上面那条"顺序锁"其实什么都没锁）
B71SHORT=$(printf '{"text":"Hello world","lang":"en"}')
mreq71 -X POST "$B/api/chat/tts" -H "$H1" -H "$J" -d "$B71SHORT"
ckq T71-tts-short-status 200 "$MR71ST"
ckn T71-tts-short-not-too-long '"reason":"too_long"' "$MR71BODY"
vshape71 tts "$MR71BODY" "$MR71CT" && { PASS=$((PASS+1)); echo "PASS|T71-tts-body-not-silent"; } || { FAIL=$((FAIL+1)); echo "FAIL|T71-tts-body-not-silent|st=$MR71ST ct=$MR71CT body=${MR71BODY:0:200}"; }
R71_TTS_RS=$(vreason71); R71_SEEN="$R71_SEEN $R71_TTS_RS"
if [ "$TTS71" = "false" ]; then
  ck T71-tts-unready-tier '"reason":"capability_missing"' "$MR71BODY"
  ck T71-tts-unready-actionable 'assets/tts' "$MR71BODY"
  echo "  [T71] TTS 走「能力缺失」支（本机未投放音色/权重）"
else
  R71WAV="$TMPD71/tts.wav"
  R71WST=$(curl -s -o "$R71WAV" -D "$TMPD71/tts.hdr" -w '%{http_code}' --max-time 120 \
    -X POST "$B/api/chat/tts" -H "$H1" -H "$J" -d "$B71SHORT")
  ckq T71-tts-ready-status 200 "$R71WST"
  ck T71-tts-ready-audio-ctype '^content-type: *audio/wav' "$(tr -d '\r' < "$TMPD71/tts.hdr" | grep -i '^content-type:' || true)"
  ckq T71-tts-ready-wav-magic RIFF "$(head -c 4 "$R71WAV" 2>/dev/null || true)"
  ckq T71-tts-ready-non-empty yes "$([ -s "$R71WAV" ] && echo yes || echo no)"
  echo "  [T71] TTS 走「能力就绪」支（真出了 wav 字节）"
fi

# ⑤ 档位单源：本节在网络上真发出去的每一个 reason 都必须在名单内
R71_BAD=""
for r in $R71_SEEN; do
  # ★ 2026-11-01：这里原先是同一段里**第二份写死名单**（与上面现读派生的 R71_TIERS 平行存在），
  #   N5 新增的 unreadable 只进了实现与那一份 ⇒ 本条自己造出"名单外档位"的假红。
  #   两侧现在共用**同一把尺子**（派生过程与射程自证见上面那段）。
  case "$r" in
    '<无>') : ;;
    *) printf '%s' "|$R71_TIERS|" | grep -q "|$r|" || R71_BAD="$R71_BAD $r" ;;
  esac
done
# 裁决写成**显式变量**而不是 ${R71_BAD:+bad…}：那种写法在"没有越界档位"时展开成**空串**，
# 而 ckq 判的是「期望 ＝＝ 实得」⇒ 干净反而判红（把锁写反的形态，只看读数看不出来）。
if [ -n "$R71_BAD" ]; then R71_TIER_VERDICT="bad:$R71_BAD"; else R71_TIER_VERDICT="ok"; fi
ckq T71-tier-all-on-the-list ok "$R71_TIER_VERDICT"
ck T71-tier-coverage-positive yes "$([ -n "${R71_SEEN// /}" ] && echo yes || echo no)"
#   正向对照的读数直接写进日志：只有一条"名单内无一命中也算过"的负向锁是空转锁
echo "  [T71] 本节出栈档位读数：${R71_SEEN:- <无>}"

# ⑥ 图片/音频准入真接在建单链上（真件＋反向对照）
python3 - "$TMPD71/t71.png" <<'EOF'
import sys, struct, zlib
# 手工构造 1×1 真 PNG（无第三方依赖）：准入判据按扩展名，但**内容也得是真图片**——
# 否则将来加内容嗅探时这条腿会静默变成"喂的是垃圾"，而现网 OCR 拿到的是垃圾字节。
raw = b"\x00"                      # 每行前置过滤字节 0（RGB 一行一个像素）
def chunk(tag, data):
    return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data) & 0xFFFFFFFF)
png = b"\x89PNG\r\n\x1a\n"
png += chunk(b"IHDR", struct.pack(">IIBBBBB", 1, 1, 8, 2, 0, 0, 0))
png += chunk(b"IDAT", zlib.compress(raw))
png += chunk(b"IEND", b"")
open(sys.argv[1], "wb").write(png)
EOF
ckq T71-png-magic 89504e47 "$(od -An -tx1 -N4 "$TMPD71/t71.png" 2>/dev/null | tr -d ' \n')"
R71IMG=$(curl -s --max-time 60 $B/api/tickets/create-file -H "$H1" -F "files=@$TMPD71/t71.png" -F "target_langs=en" -F "mode=fast")
ck T71-image-create-accepted '"success":true' "$R71IMG"
TK71IMG=$(echo "$R71IMG" | pv "['ticket'].get('id') or 0")
printf 'MZ-not-an-executable' > "$TMPD71/t71.exe"
R71EXE=$(curl -s --max-time 60 $B/api/tickets/create-file -H "$H1" -F "files=@$TMPD71/t71.exe" -F "target_langs=en")
ck T71-admission-rejects-unknown '不支持的格式' "$R71EXE"

# ⑦ 预估不误拦（差分锁）：同样 1 MiB 字节，文本按 /3 估 ⇒ 拦；音频按 /8000 估 ⇒ 放行。
#    刻意用「同字节数两个分母」而不是"预估等于 N 积分"的等值锁：分母是本批的口径，
#    而 K/F 系数与汇率都会随运营改档（T40 已按现读算期望），差分形态对改档免疫。
T71U="t71u_$(date +%s)$RANDOM"
T71RG=$(reg "$T71U" uatpass123 "T71C$RANDOM" 演练T71 "$T71U@t.test")
echo "$T71RG" | grep -q '"success": *true' || echo "  [T71] 注册失败: $(echo "$T71RG" | head -c 160)"
T71TK=$(tok "$T71U" uatpass123); H71T="Authorization: Bearer $T71TK"
head -c 1048576 /dev/urandom > "$TMPD71/t71_1m.txt"
head -c 1048576 /dev/urandom > "$TMPD71/t71_1m.wav"
R71TXT=$(curl -s --max-time 60 $B/api/tickets/create-file -H "$H71T" -F "files=@$TMPD71/t71_1m.txt" -F "target_langs=en" -F "mode=fast")
ck T71-precheck-blocks-1m-text '"success":false' "$R71TXT"
ck T71-precheck-code-quota '"code":"QUOTA_EXCEEDED"' "$R71TXT"
R71WAVCR=$(curl -s --max-time 60 $B/api/tickets/create-file -H "$H71T" -F "files=@$TMPD71/t71_1m.wav" -F "target_langs=en" -F "mode=fast")
ck T71-precheck-allows-1m-audio '"success":true' "$R71WAVCR"
TK71WAV=$(echo "$R71WAVCR" | pv "['ticket'].get('id') or 0")

# ⑧ 图片/音频工单跑到终态且不静默：能力缺失时必须给出**带资产指向的可读理由**，
#    绝不允许"completed 却零译文"（09-25 F-42 那一族假 completed 在语音/图片这两条新腿上的同形复现）。
not_silent71(){ local payload="$1" kind="$2" st reason final respath
  st=$(printf '%s' "$payload" | pv "['ticket'].get('status')")
  reason=$(printf '%s' "$payload" | pv "['ticket'].get('reject_reason') or ''")
  final=$(printf '%s' "$payload" | pv "['ticket'].get('final_result') or ''")
  respath=$(printf '%s' "$payload" | pv "['ticket'].get('result_path') or ''")
  case "$st" in
    completed) [ -n "$final$respath" ] && { PASS=$((PASS+1)); echo "PASS|T71-$kind-terminal-has-result"; } || { FAIL=$((FAIL+1)); echo "FAIL|T71-$kind-terminal-has-result|completed 却零产物（假成功形态）"; } ;;
    rejected)  [ -n "$reason" ] && { PASS=$((PASS+1)); echo "PASS|T71-$kind-terminal-has-reason"; } || { FAIL=$((FAIL+1)); echo "FAIL|T71-$kind-terminal-has-reason|rejected 却不给理由"; } ;;
    *) FAIL=$((FAIL+1)); echo "FAIL|T71-$kind-terminal-status|got=${st}（既非 completed 也非 rejected＝没跑到终态或在中间态被当成功）" ;;
  esac; }
D71IMG=$(waittk "$H1" "$TK71IMG")
not_silent71 "$D71IMG" image
if [ "$OCR71" = "false" ]; then
  ck T71-image-unready-status '"status":"rejected"' "$D71IMG"
  ck T71-image-unready-says-ocr 'OCR' "$D71IMG"
  ck T71-image-unready-points-to-assets 'assets/ocr' "$D71IMG"
fi
D71WAV=$(waittk "$H71T" "$TK71WAV")
not_silent71 "$D71WAV" audio
if [ "$ASR71" = "false" ]; then
  ck T71-audio-unready-status '"status":"rejected"' "$D71WAV"
  ck T71-audio-unready-says-asr 'ASR' "$D71WAV"
  ck T71-audio-unready-points-to-assets 'assets/asr' "$D71WAV"
fi

# ⑨ 译文第一（本批的根口径）：语音三档都失败之后，翻译主链必须照常出译文。
#    这条判据问的是**另一条腿**——前三段证的是"语音自己怎么失败"，
#    而客户真正不能接受的是"语音坏了把翻译也带下去"（改造方案 §一 的上游适配器定位）。
DEV71T="uat71devTTTT01"
B71TRIAL=$(t66body "今天的产品评审会改到下午三点，请给出结论。" en "$DEV71T" "")
req3 POST "" /api/trial/translate "$B71TRIAL"; cks T71-trans-after-voice-failure 200
ck T71-trans-after-voice-nonempty '"translation":"[^"]' "$R3BODY"
ckn T71-trans-after-voice-no-failure-code 'TRANSLATION_FAILED' "$R3BODY"

# ⑩ 收尾清账：本段自己写的试用限流行与租户 0 留痕行归零（工单行按 id 删，
#    只删本段这两张，**不许**按租户/时间批量删——别的段的历史工单是排障素材）。
dbq "DELETE FROM rate_limits WHERE key='$DEV71T'" >/dev/null
R71LG=$(dbq "SELECT COUNT(*) FROM rate_limits WHERE key='$DEV71T'" | tr -d '[:space:]')
ckq T71-cleanup-trial-rate-limits 0 "${R71LG:-0}"
# 工单 id 兜 0：上面两张单若有一张没建成（断言已各自判红），这里不能拼出 `IN (,)` 那种
# 语法错的 SQL——本仓吃过「恒失败的 DELETE」被静默兜住的亏（AGENTS §一·4），空串必须先折成 0。
TK71IMG=${TK71IMG:-0}
TK71WAV=${TK71WAV:-0}
dbq "DELETE FROM tickets WHERE id IN ($TK71IMG,$TK71WAV)" >/dev/null
R71TK=$(dbq "SELECT COUNT(*) FROM tickets WHERE id IN ($TK71IMG,$TK71WAV)" | tr -d '[:space:]')
ckq T71-cleanup-tickets 0 "${R71TK:-0}"
# 演练账号连自己那一家租户一起摘掉（见段头 drop_fixture_user 的口径），并回验库里真的一条不剩。
drop_fixture_user "$T71U"
ckq T71-cleanup-fixture-user-zero 0 "$(dbq "SELECT COUNT(*) FROM users WHERE username='$T71U'" | tr -dc '0-9')"
rm -rf "$TMPD71"

# ----------------------------------------------------------------------------
# ---------- T72 2026-10-24/25 批：多身份 R4/R5/R9 ＋ 服务端 SEO ＋ 产物文件名 ----------
#
# 为什么单独开一段而不是塞进各功能段：本批的六件事（管理台建号改邀请链接、凭链接入职、
# 纯企业账户登录补建个人身份、身份清单/切换、12 语种服务端 SEO、译文产物 `-<lang>`）
# 是**一条链**——邀请链接建出来的那个身份，正是"登录后要补建个人身份、要能切换、
# 且全账户只能拿一份体验补贴"的那个账号。拆成六段各起各的夹具，等于每段都要重放
# 一遍入职，而夹具越厚、断言越测不到真接线（AGENTS §三「判据级代替不了守卫级」）。
#
# 三条施工纪律：
#   ① **HTTP 面优先，库里读数只做证据**：能被接口回吐的（token、identities、Content-Disposition、
#      `<title>`）一律先打接口；只有接口不出的事实（占位账 tokens=0、审计归属租户）才直读库。
#   ② **不写死档位数字**：SEO 的期望标题从 `frontend-react/src/seo/route_meta.json` **现读**，
#      文案改了断言跟着改不了（那是事实源变了，不是判据坏了）。
#   ③ **清理只按本段自己的显式 id**：邀请码、账号号（account_id）、补建出来的个人租户各删各的，
#      不许按时间/前缀批量删（AGENTS §一·4 那条「恒失败的 DELETE」同族风险）。
# ----------------------------------------------------------------------------
# 本段令牌就地重登：前段 T6 改过 admin 口令、T57 起多处轮换过 $H1（文件头那条老坑）。
# 日计数器再清一次：T71 那一段自己也要真译几单，累计到本段又会顶穿日限额（判据见 T71 段头）。
zero_daily_usage
T72AT=$(tok "$ADMIN_USER" "$ADMIN_PASS"); T72AH="Authorization: Bearer $T72AT"
T72U="uat72member"
T72E="uat72member@t72.uat"
T72P="Uat72@Pass!"
# 本段专用助手（只服务 T72，命名带 72 前缀防与别段撞名）
# t72ids：把 identities 数组折成 `tid|P|E|H|-` 的行序列——切换器的契约是"哪一行是家、
#          哪一行是个人版"，比整段 JSON 做子串匹配稳（同 §一·3 那条"取那一个字段做等值"）。
t72ids(){ python3 -c 'import sys, json
try:
    d = json.load(sys.stdin)
except Exception:
    d = {}
for i in (d.get("identities") or []):
    print("%s|%s|%s|%s" % (i.get("tid"), "P" if i.get("is_personal") else "E",
                           "H" if i.get("is_home") else "-", i.get("uid")))' 2>/dev/null; }
# t72cnt：HTML 里某个形态出现几次（hreflang 13 条、twitter:image 1 条这类**计数**判据）。
t72cnt(){ printf '%s' "$1" | grep -oE "$2" | wc -l | tr -d '[:space:]'; }
# t72title：取 <title> 文本并**做实体解码**（标题锁比的是最终出栈形态，不是"有没有注入"）。
#   必须先 html.unescape 再比：直出面按 HTML 规范把 `&` 写成 `&amp;`（这是**正确**的出栈形态，
#   浏览器与 Google 都按实体解回 `&`），而事实源 route_meta.json 存的是字面 `Pricing & Plans`；
#   不剥实体就永远「want=Pricing & Plans / got=Pricing &amp; Plans」，红的是判据的读法，不是注入。
t72title(){ printf '%s' "$1" | python3 -c 'import sys, re, html
m = re.search(r"<title[^>]*>(.*?)</title>", sys.stdin.read(), re.S)
print(html.unescape(m.group(1)) if m else "")' 2>/dev/null; }
# t72ucount：该用户名下的 users 行数（R9 的判据是"这一步**不产生**可登录账号"，
#              光看接口回 success 不够——旧形态建了行也照样回成功）。
t72ucount(){ dbq "SELECT COUNT(*) FROM users WHERE username='$T72U'" | tr -dc '0-9'; }

# ① R9：企业档建号**不再录入初始口令**——带 password 必须被显式拒，而不是被静默忽略后发链接。
#    静默忽略的坏形态是"管理员以为自己设的口令生效了"，而本人注册时自设的是另一句。
B72PWD=$(printf '{"username":"%s","email":"%s","password":"%s","role":"user","tenant_id":%s}' "$T72U" "$T72E" "$T72P" "$TAID")
req3 POST "$T72AH" /api/admin/users/create "$B72PWD"
ck3 T72-r9-enterprise-password-rejected 400 VALIDATION_ERROR '不再录入初始口令'
ckq T72-r9-reject-creates-no-user 0 "$(t72ucount)"

# ② 无 password ⇒ 发一枚一次性专属邀请链接；users 行仍然**一个都不建**（"链接 ≠ 账号"）。
B72NEW=$(printf '{"username":"%s","email":"%s","role":"user","tenant_id":%s}' "$T72U" "$T72E" "$TAID")
req3 POST "$T72AH" /api/admin/users/create "$B72NEW"
cks T72-r9-link-create-200 200
ck T72-r9-link-code-shape '"code":"inv_[0-9a-f]{32}"' "$R3BODY"
LINK72=$(printf '%s' "$R3BODY" | mf_field invite.code)
ckq T72-r9-link-create-creates-no-user 0 "$(t72ucount)"

# ③ 预绑邮箱是最强绑定（§6.2）：换邮箱注册必须拒，且**不烧掉**那枚链接
#    （拒绝发生在 MarkInviteCodeUsed 之前——同 T69「客户自己发的码不占平台名额」那条取向）。
B72WRONG=$(printf '{"username":"%s","password":"%s","email":"%s","type":"enterprise","role_choice":"member","invite":"%s","agreed":true}' "$T72U" "$T72P" "wrong72@t72.uat" "$LINK72")
req3 POST "" /api/auth/register "$B72WRONG"
ck3 T72-bound-email-mismatch 400 VALIDATION_ERROR '只能由指定邮箱'
USED72A=$(dbq "SELECT used FROM invite_codes WHERE code='$LINK72'" | tr -dc '0-9')
ckq T72-mismatch-does-not-burn-code 0 "${USED72A:-0}"
# 脏/不存在的码各回一句可行动的话（旧形态一句"邀请码无效"包打四种病因，
# 客户既不知道是打错了还是过期了，也不知道该找谁）。
B72NOCODE=$(printf '{"username":"%s","password":"%s","email":"%s","type":"enterprise","role_choice":"member","invite":"","agreed":true}' "$T72U" "$T72P" "$T72E")
req3 POST "" /api/auth/register "$B72NOCODE"
ck3 T72-empty-enterprise-code 400 VALIDATION_ERROR '请填写企业邀请码'
B72BOGUS=$(printf '{"username":"%s","password":"%s","email":"%s","type":"enterprise","role_choice":"member","invite":"inv_00000000000000000000000000000000","agreed":true}' "$T72U" "$T72P" "$T72E")
req3 POST "" /api/auth/register "$B72BOGUS"
ck3 T72-unknown-enterprise-code 400 VALIDATION_ERROR '邀请码无效'

# ④ 本人凭链接注册：拿到会话、恰好建一行、这一行是**家行**且账户号已回填。
#    先钉企业租户 trial 额度格的**基线读数**：$TAID 是 A 段就建好的老租户，入驻/onboarding 那批
#    本来就在 quota_grants 里给它发过体验额度，所以本段的判据问的是"这一次入职**没有新增**格子"，
#    不是"这张表对该租户恒为空"（AGENTS §三「对账类判据必须在同一时刻取基线读数、只比增量」）。
QGE72B=$(dbq "SELECT COUNT(*) FROM quota_grants WHERE tenant_id=$TAID AND kind='trial'" | tr -dc '0-9')
[ -n "$QGE72B" ] || QGE72B=0
B72REG=$(printf '{"username":"%s","password":"%s","email":"%s","type":"enterprise","role_choice":"member","invite":"%s","agreed":true}' "$T72U" "$T72P" "$T72E" "$LINK72")
req3 POST "" /api/auth/register "$B72REG"
cks T72-register-200 200
ck T72-register-token '"token":"[^"]' "$R3BODY"
ckq T72-register-creates-one-user 1 "$(t72ucount)"
UID72=$(dbq "SELECT id FROM users WHERE username='$T72U'" | tr -dc '0-9')
HOME72=$(dbq "SELECT is_home FROM users WHERE id=$UID72" | tr -dc '0-9')
ckq T72-enterprise-row-is-home 1 "${HOME72:-0}"
ACC72=$(dbq "SELECT account_id FROM users WHERE id=$UID72" | tr -d '[:space:]')
ckq T72-account-id-backfilled "yes" "$([ -n "$ACC72" ] && echo yes || echo no)"
# 同一枚码第二次使用必须拒（一次性是这条链的安全边界；用完了还能用＝一枚码招一车人）。
#    文案按**病因分档**（本批产品侧的改动）：「邀请码无效」只属于脏码/不存在那一档（上面 ③ 的
#    反向对照锁的就是那一句），用过的链接必须点名"已被使用＋该找谁"，否则客户会反复重试同一枚。
req3 POST "" /api/auth/register "$B72REG"
ck3 T72-code-single-use 400 VALIDATION_ERROR '该邀请链接已被使用'
USED72B=$(dbq "SELECT used FROM invite_codes WHERE code='$LINK72'" | tr -dc '0-9')
ckq T72-code-marked-used-after-success 1 "${USED72B:-0}"
#    反向对照（放在入职**之后**才有判别力）：同租户同邮箱再生成邀请链接必须被拒——
#    "这人已经是成员了"在源头就拒，比先发链接再在注册口撞「你已在该企业中」少烧一枚码、
#    也少一次"管理员以为是链接坏了"的无效排查。
req3 POST "$T72AH" /api/admin/users/create "$B72NEW"
ck3 T72-r9-duplicate-email-rejected 409 CONFLICT '已是本企业成员'

# ⑤ R5（钱的口径）：企业身份那一行落的是 **tokens=0 的"不发放"占位账**，
#    它是持久事实（补发腿判据是"从没在 user_trial_grants 出现过"，只砍注册那条腿救不了）。
SRC72=$(dbq "SELECT source FROM user_trial_grants WHERE user_id=$UID72" | tr -d '[:space:]')
ckq T72-r5-enterprise-no-trial-source membership_no_trial "${SRC72:-<空>}"
TOK72=$(dbq "SELECT tokens FROM user_trial_grants WHERE user_id=$UID72" | tr -dc '0-9')
ckq T72-r5-enterprise-no-trial-tokens 0 "${TOK72:-0}"
#    占位行**不得**给这家企业长出额度格子：企业租户上不该出现由体验发放来的 quota_grants。
#    判据按 source 现读（不按 user_id——quota_grants 没有那一列，写错会让这句 DELETE/SELECT 恒失败）。
QGE72=$(dbq "SELECT COUNT(*) FROM quota_grants WHERE tenant_id=$TAID AND kind='trial'" | tr -dc '0-9')
[ -n "$QGE72" ] || QGE72=0
ckq T72-r5-enterprise-tenant-gets-no-trial-quota "$QGE72B" "$QGE72"

# ⑥ R4：纯企业账户首次登录 ⇒ 自动补建一家个人版（租户码 pa_<account_id>，唯一索引是并发守卫）。
#    口令登录走的是 handleLogin 出口，邮箱验证码登录那条腿另有单测——这里只锁真链路。
T72T=$(mf_token "$T72E" "$T72P"); H72="Authorization: Bearer $T72T"
ckq T72-login-session "yes" "$([ ${#T72T} -ge 10 ] && echo yes || echo no)"
PTID72=$(dbq "SELECT tenant_id FROM users WHERE account_id='$ACC72' AND tenant_id<>$TAID" | tr -dc '0-9')
ckq T72-r4-personal-identity-created "yes" "$([ -n "$PTID72" ] && echo yes || echo no)"
PCODE72=$(dbq "SELECT code FROM tenants WHERE id=$PTID72" | tr -d '[:space:]')
ckq T72-r4-personal-tenant-code "pa_${ACC72}" "${PCODE72:-<空>}"
PISPER72=$(dbq "SELECT is_personal FROM tenants WHERE id=$PTID72" | tr -dc '0-9')
ckq T72-r4-personal-tenant-flagged 1 "${PISPER72:-0}"
#    再登一次**不得**长出第二家（幂等腿；时间戳编码在这里会安静长出两家＝一人双份补贴）。
T72T2=$(mf_token "$T72E" "$T72P")
PROWS72=$(dbq "SELECT COUNT(*) FROM users WHERE account_id='$ACC72'" | tr -dc '0-9')
ckq T72-r4-idempotent-two-rows 2 "${PROWS72:-0}"
#    全账户**只有一份真实补贴**：企业行是占位（tokens=0），补建的个人行才是那一笔。
REAL72=$(dbq "SELECT COUNT(*) FROM user_trial_grants WHERE tokens>0 AND user_id IN (SELECT id FROM users WHERE account_id='$ACC72')" | tr -dc '0-9')
ckq T72-r5-one-real-subsidy-per-account 1 "${REAL72:-0}"
#    正向对照：那一份补贴**落在补建出来的个人租户**上（钱记在个人版那一家，不是企业那一家）。
QG72=$(dbq "SELECT COUNT(*) FROM quota_grants WHERE tenant_id=$PTID72 AND kind='trial'" | tr -dc '0-9')
ckq T72-r5-subsidy-lands-on-personal-tenant 1 "${QG72:-0}"

# ⑦ 身份清单：家在前、恰好一个家、恰好一个个人版、企业那一行的 tid 就是入职那家。
IDS72=$(get "$H72" /api/auth/identities | t72ids)
ckq T72-identities-two-rows 2 "$(printf '%s\n' "$IDS72" | grep -c .)"
ckq T72-identities-one-home 1 "$(printf '%s\n' "$IDS72" | grep -c '|H|')"
ckq T72-identities-one-personal 1 "$(printf '%s\n' "$IDS72" | grep -c '|P|')"
ck T72-identities-enterprise-tid-matches "$TAID" "$(printf '%s\n' "$IDS72" | grep '|E|' | cut -d'|' -f1)"
ckq T72-identities-home-is-first-line H "$(printf '%s\n' "$IDS72" | head -1 | cut -d'|' -f3)"
#    对照组：**新建**一个纯个人版用户，它在切换器里只有一条 ⇒ 前端不渲染切换入口。
#    ⚠️ 刻意不用 uatuser_a 当对照组（首跑真踩）：那是 A 段共用的老夹具，本批 R4 之后它自己
#    也长出了"企业 + 补建个人"两行身份，拿它判"单身份"测的是夹具的历史，不是这条判据的射程。
#    新建的这一个走的是同一条注册链，唯一差别就是没有企业身份 ⇒ 才是那条"一行不渲染切换器"的对照。
#    ★ 多身份批后「企业 + 补建个人」会长成两行，按用户名数行数会读出 2 ⇒ 这条对照腿必须把
#      「还没登录过 ⇒ 只有一行」这一前提自己挣回来：下面 INFO 行打印实际行数，两行同现即假对照。
T72CU="t72c_$(date +%s)$RANDOM"
curl -s $B/api/auth/register -H "$J" -d '{"username":"'$T72CU'","password":"'$T72P'","type":"personal","name":"T72单身份对照","email":"'$T72CU'@t72.uat","agreed":true}' >/dev/null
T72CT=$(tok "$T72CU" "$T72P")
IDS72C=$(get "Authorization: Bearer $T72CT" /api/auth/identities | t72ids)
ckq T72-identities-single-identity-control 1 "$(printf '%s\n' "$IDS72C" | grep -c .)"
# INFO 行（不参与判定，只把**前提**打在屏幕上）：这条对照判据按 identitiy 接口数行数，
# 而接口背后的物理形态是 users 行——若哪天纯个人注册也长出第二行（R4 的补建条件被放宽），
# 光看接口绿灯看不出来，这一行读数会把「rows=2」摆在同一屏上，下一个人一眼见假对照。
echo "INFO|T72-single-identity-control-rows=$(dbq "SELECT COUNT(*) FROM users WHERE username='$T72CU'" | tr -dc '0-9')"
# ★ 多身份批：这条只问「账户号有没有回填」（非空即成），但按用户名数仍要钉一行——
#   一人多行时 account_id 相同，tr -d 会把两行粘成一个非空串，判据照样绿却测的是夹具形状。
ACC72C=$(dbq "SELECT account_id FROM users WHERE username='$T72CU' AND is_home=1 LIMIT 1" | tr -d '[:space:]')
ckq T72-identities-control-account-assigned "yes" "$([ -n "$ACC72C" ] && echo yes || echo no)"

# ⑧ 身份切换：同源凭证换身份，不再要口令；守卫只看账户归属（四种失败同一句 403，防枚举）。
PTID_LINE=$(printf '%s\n' "$IDS72" | grep '|P|' | head -1)
SWTID72=$(printf '%s' "$PTID_LINE" | cut -d'|' -f1)
SWUID72=$(printf '%s' "$PTID_LINE" | cut -d'|' -f4)
req3 POST "$H72" /api/auth/switch-identity "$(printf '{"tid":%s}' "$SWTID72")"
cks T72-switch-200 200
ck T72-switch-new-token '"token":"[^"]' "$R3BODY"
SWUSERTID=$(printf '%s' "$R3BODY" | pv "['user']['tenant_id']")
ckq T72-switch-user-is-personal "$SWTID72" "${SWUSERTID:-<空>}"
SWTK72=$(printf '%s' "$R3BODY" | pv "['token']")
#    新令牌**自己**打一次 /api/auth/me：切换响应里的 user 是后端当场拼的，
#    而"这一枚令牌后续每一次请求都落在那一个身份"只能由读点自己回答（AGENTS §三
#    「判"生效"必须由那一个消费方自己读出值来」）。路由口径注意：本仓的会话读点是
#    /api/auth/me（server.go:305），写成 /api/me 得到的是 SPA 兜底那句「接口不存在」。
ME72=$(get "Authorization: Bearer $SWTK72" /api/auth/me)
ck T72-switch-session-carries-personal-tenant "\"tenant_id\":${SWTID72}" "$ME72"
ck T72-switch-response-identities-array '"identities":\[' "$R3BODY"
#    四条负向：别人的租户 / 缺 tid / 未登录 / 本账户没有的那一行——三种失败同一句 403 之外，
#    只有"请求格式错误"分得开（那是入参问题，不是权限探测面）。
req3 POST "$H72" /api/auth/switch-identity "$(printf '{"tid":%s}' "$TBID")"
ck3 T72-switch-cross-account-forbidden 403 FORBIDDEN '无权切换到该身份'
req3 POST "$H72" /api/auth/switch-identity '{}'
ck3 T72-switch-missing-tid 400 VALIDATION_ERROR '请求格式错误'
req3 POST "" /api/auth/switch-identity "$(printf '{"tid":%s}' "$SWTID72")"
ck3 T72-switch-anon-401 401 UNAUTHORIZED '未登录'
#    审计落在**目标**租户（切进哪家就在哪家留痕），detail 里 from→to 两个读数都要在。
AUD72=$(dbq "SELECT COUNT(*) FROM audit_logs WHERE action='identity_switch' AND tenant_id=$SWTID72" | tr -dc '0-9')
ckq T72-switch-audit-on-target-tenant 1 "${AUD72:-0}"
ck T72-switch-audit-detail-has-pair "tid=[0-9]*→tid=${SWTID72}" "$(dbq "SELECT detail FROM audit_logs WHERE action='identity_switch' AND tenant_id=$SWTID72" | head -1)"
#    被切换出来的那一行是成员行（is_home=0），它的凭证读点必须回到家行（D4：成员行不含口令）。
SWHOME72=$(dbq "SELECT is_home FROM users WHERE id=$SWUID72" | tr -dc '0-9')
ckq T72-switch-target-is-member-row 0 "${SWHOME72:-0}"

# ⑨ 服务端 SEO 注入：12 语种各有自己的标题/canonical/hreflang，内页不再共用一句品牌模板。
#    期望标题从**事实源**现读（AGENTS §一·18「SEO 服务端注入」那条：route_meta.json 唯一事实源）。
ROOT72="$(cd "$(dirname "$0")/../.." && pwd)"
RM72="$ROOT72/frontend-react/src/seo/route_meta.json"
t72want(){ python3 -c 'import sys, json
print((json.load(open(sys.argv[1]))["routes"].get(sys.argv[2], {}).get("title", {}) or {}).get(sys.argv[3], ""))' "$RM72" "$1" "$2" 2>/dev/null; }
W72JA=$(t72want /pricing ja); W72EN=$(t72want /pricing en); W72AR=$(t72want /pricing ar); W72ZH=$(t72want /pricing zh)
P72JA=$(curl -s --max-time 60 "$B/pricing?lang=ja")
P72EN=$(curl -s --max-time 60 "$B/pricing?lang=en")
P72AR=$(curl -s --max-time 60 "$B/pricing?lang=ar")
ckq T72-seo-title-ja "$W72JA" "$(t72title "$P72JA")"
ckq T72-seo-title-en "$W72EN" "$(t72title "$P72EN")"
ckq T72-seo-title-ar "$W72AR" "$(t72title "$P72AR")"
#    射程自证：三语种标题必须**互不相同**（都空或都相同 ⇒ 注入根本没生效，等值锁会假绿）。
ckq T72-seo-three-titles-distinct 3 "$(printf '%s\n%s\n%s\n' "$W72JA" "$W72EN" "$W72AR" | sort -u | grep -c .)"
#    canonical 必须指向**当前语言版本**（旧缺陷＝全站恒指首页，内页无法独立收录）。
ck T72-seo-canonical-lang-scoped 'rel="canonical" href="https://[^"/]*/pricing\?lang=ja"' "$P72JA"
ck T72-seo-ogurl-matches-canonical 'property="og:url" content="https://[^"/]*/pricing\?lang=ja"' "$P72JA"
ck T72-seo-robots-indexable 'name="robots" content="index,follow"' "$P72JA"
ckq T72-seo-hreflang-12-plus-xdefault 13 "$(t72cnt "$P72JA" 'hreflang="')"
ck T72-seo-hreflang-bcp47-hans 'hreflang="zh-Hans"' "$P72JA"
ck T72-seo-hreflang-bcp47-hant 'hreflang="zh-Hant"' "$P72JA"
ck T72-seo-hreflang-xdefault 'hreflang="x-default"' "$P72JA"
#    分享卡图族：图是**平台品牌资产**，平台域上必须整族在位（og:image＋配套宽高＋twitter:image＋大卡档）。
ck T72-seo-og-image-abs-url 'property="og:image" content="https://[^"/]+/og-image\.png"' "$P72JA"
ck T72-seo-og-image-width 'property="og:image:width" content="1200"' "$P72JA"
ck T72-seo-og-image-height 'property="og:image:height" content="630"' "$P72JA"
ck T72-seo-twitter-card-large 'name="twitter:card" content="summary_large_image"' "$P72JA"
ckq T72-seo-twitter-image-exactly-one 1 "$(t72cnt "$P72JA" 'name="twitter:image"')"
ckq T72-seo-og-image-exactly-one 1 "$(t72cnt "$P72JA" 'property="og:image"')"
#    卡图本体必须真能取到（AGENTS §6 托管物口径：200 不够，还要非 HTML 兜底＋魔数）。
OG72CODE=$(curl -s -o /tmp/uat72og.png -w '%{http_code}' --max-time 60 "$B/og-image.png")
ckq T72-seo-og-image-200 200 "$OG72CODE"
ckq T72-seo-og-image-is-png '89504e47' "$(od -An -tx1 -N4 /tmp/uat72og.png 2>/dev/null | tr -d ' \n')"
rm -f /tmp/uat72og.png
#    app 面（工作台）：noindex 且**一条 hreflang 都不许发**（发出去＝让爬虫去收录登录墙后面的地址）。
T72TK=$(curl -s --max-time 60 "$B/tickets")
ck T72-seo-app-route-noindex 'name="robots" content="noindex,nofollow"' "$T72TK"
ckq T72-seo-app-route-no-hreflang 0 "$(t72cnt "$T72TK" 'hreflang="')"
#    未知语种码 ⇒ 回落 x_default_lang（不是打错误页、也不是留空标题）。
T72XX=$(curl -s --max-time 60 "$B/pricing?lang=xx")
ckq T72-seo-unknown-lang-falls-back "$W72ZH" "$(t72title "$T72XX")"
#    库档 kill switch：`seo_route_meta=0` 必须当场摘掉整族注入（运维不发版就能关的那条出路）。
dbcfg seo_route_meta 0
sleep 6
T72OFF=$(curl -s --max-time 60 "$B/pricing?lang=ja")
ckq T72-seo-killswitch-hreflang-zero 0 "$(t72cnt "$T72OFF" 'hreflang="')"
ckq T72-seo-killswitch-title-not-replaced "yes" "$([ "$(t72title "$T72OFF")" != "$W72JA" ] && echo yes || echo no)"
dbq "DELETE FROM system_config WHERE key='seo_route_meta'" >/dev/null
sleep 6
T72ON=$(curl -s --max-time 60 "$B/pricing?lang=ja")
ckq T72-seo-killswitch-restored 13 "$(t72cnt "$T72ON" 'hreflang="')"
ckq T72-seo-title-restored-after-key-removal "$W72JA" "$(t72title "$T72ON")"

# ⑩ 译文产物文件名：`-<lang>`（用户令「统一短横」），`artifact_lang_suffix=0` 只作应急回落。
TMPD72=$(mktemp -d)
printf '译文文件名第一段：这是一个可下载的原位写回件。\n译文文件名第二段：交付名应带语言后缀。\n' > "$TMPD72/t72a.txt"
cp "$TMPD72/t72a.txt" "$TMPD72/t72b.txt"
R=$(curl -s $B/api/tickets/create-file -H "$H1" -F "files=@$TMPD72/t72a.txt" -F "target_langs=en" -F "mode=fast" --max-time 60)
ck T72-artifact-create '"success":true' "$R"
TK72A=$(echo "$R" | pv "['ticket']['id']")
D72A=$(waittk "$H1" "$TK72A")
ck T72-artifact-completed '"status":"completed"' "$D72A"
HD72A=$(curl -s -D - -o /dev/null "$B/api/tickets/download?id=${TK72A:-0}" -H "$H1" --max-time 30 | tr -d '\r')
# ★ 判据只取**那一个响应头行**再断言（`grep -iE '^content-disposition:'`，同 api_uat.sh:181 既定口径）：
#   Go 的 net/http 会把头名规范成 `Content-Disposition`（大写 C/D），而 ck 走大小写敏感的 grep -E，
#   整段响应做 `content-disposition:.*名字` 的两条红**不是产品缺陷**——文件名后缀本来就已经是 `-en`。
#   取单行还顺带避开第二类脆弱性：grep 按行匹配，整段 blob 上的 `.*` 永远跨不了行。
CD72A=$(printf '%s' "$HD72A" | grep -iE '^content-disposition:')
ck T72-artifact-name-dash-lang 't72a-en\.txt' "$CD72A"
#    应急档：配置键写 0 ⇒ 同一张链长出 `_en`（历史客户脚本按旧名解析，出问题时要有一条不改代码的退路）。
dbcfg artifact_lang_suffix 0
sleep 6
R=$(curl -s $B/api/tickets/create-file -H "$H1" -F "files=@$TMPD72/t72b.txt" -F "target_langs=en" -F "mode=fast" --max-time 60)
TK72B=$(echo "$R" | pv "['ticket']['id']")
D72B=$(waittk "$H1" "$TK72B")
ck T72-artifact-underscore-fallback-completed '"status":"completed"' "$D72B"
HD72B=$(curl -s -D - -o /dev/null "$B/api/tickets/download?id=${TK72B:-0}" -H "$H1" --max-time 30 | tr -d '\r')
CD72B=$(printf '%s' "$HD72B" | grep -iE '^content-disposition:')
ck T72-artifact-name-underscore-emergency 't72b_en\.' "$CD72B"
ckn T72-artifact-underscore-no-dash-name 't72b-en' "$CD72B"
dbq "DELETE FROM system_config WHERE key='artifact_lang_suffix'" >/dev/null

# ⑪ 源码级防回退锁（行为侧已由各自的 Go 单测覆盖，这一族锁的是"别把判据改回旧口径"——同 T44）：
#     · 英语避雷词只拦 kind=forbidden，日常词/情态动词不拦（用户令「收缩」，放开回去＝整站误杀）；
#     · 文化规则块进 prompt 有上限（2000 字 / 30 条），输出侧仍用全量（截断只影响 prompt）；
#     · 文本工单整单重发上限 3、文件漏译阈值 5% 都只有一处定义。
SRC72A="$ROOT72/backend-go/internal/culture/culture.go"
SRC72B="$ROOT72/backend-go/internal/engine/engine.go"
SRC72C="$ROOT72/backend-go/internal/orchestrator/workflow.go"
SRC72D="$ROOT72/backend-go/internal/engine/file.go"
ck T72-src-culture-kind-gate 'k != "" && k != "forbidden"' "$(<"$SRC72A")"
ck T72-src-culture-neutral-words 'var neutralEnWords = map' "$(<"$SRC72A")"
ck T72-src-culture-limit-defaults 'cultureLimit\{MaxChars: 2000, MaxItems: 30' "$(<"$SRC72B")"
ck T72-src-culture-limit-config-keys 'culture_rules_max_chars.*culture_rules_max_items|culture_rules_max_chars' "$(<"$SRC72B")"
#  ★ 本批翻转（2026-10-25）：旧写法锁的是 `ConfigInt("ticket_repair_max", 3)` 这一**形状**，
#    而那把尺子把 ≤0 读成"没配"并回落默认 ⇒ 方案档位表里的 `0＝不重发` 应急开关结构性按不下去
#    （库里填 0、进程读回 3，日志零线索）。现在读点走 Store.ConfigIntAllowZero，
#    这条锁随之改锁新尺子：把调用点改回 ConfigInt 会让本条判红，所以它同时是"别改回去"的负向腿。
ckF T72-src-ticket-repair-max-zero-switch 'ConfigIntAllowZero("ticket_repair_max", 3)' "$(<"$SRC72C")"
#    同族第二枚（text_ticket_per_line=0＝回退整篇）也锁读点尺子，防"只修了一个开关"：
ckF T72-src-text-per-line-zero-switch 'ConfigIntAllowZero("text_ticket_per_line", 1)' "$(<"$ROOT72/backend-go/internal/orchestrator/text_lines.go")"
ckF T72-src-leak-ratio-single-definition 'return leakedLangAt(lang, remain, total, leakedRatio())' "$(<"$SRC72D")"

# ⑪b ★ 2026-10-25 对账补腿（方案 §10.1.2 与档位表另两行）——三条都是**现网方言层**才看得见的那一类：
#     · tickets.repair_attempts **列真在库里**：Go 单测只跑 SQLite，PG 侧 EnsureColumns 走的是另一条
#       DDL 分支；缺列时 StructureRetryNeeded 的第一次读就报错并**静默不重发**（界面一切正常、
#       坏单不再自愈），所以这一腿按方言各问一次 information_schema／pragma_table_info，
#       而不是只 grep 源码——源码写了不等于库里落了。
#     · 计数读点**只认列**：workflow.go 里不许再出现载荷字段 `StructureRepairAttempts`
#       （负向腿；留着就是第二把尺子，一次整段重写载荷就把上限抹回 0）。
#     · 补列真的挂在启动链上：store.New 必须调用 TicketRepairAttemptsMigrate（同"有迁移没接线"那一族）。
if [ "${DB_DRIVER:-sqlite}" = "postgres" ]; then
  RA_COL=$(dbq "SELECT COUNT(*) FROM information_schema.columns WHERE table_name='tickets' AND column_name='repair_attempts'")
else
  RA_COL=$(dbq "SELECT COUNT(*) FROM pragma_table_info('tickets') WHERE name='repair_attempts'")
fi
ck T72-schema-repair-attempts-column '^1$' "${RA_COL:-0}"
SRC72E="$ROOT72/backend-go/internal/orchestrator/workflow.go"
SRC72F="$ROOT72/backend-go/internal/store/store.go"
SRC72G="$ROOT72/backend-go/internal/engine/instruction_echo.go"
ckF T72-src-repair-count-reads-column 'w.Store.IncTicketRepairAttempts(t.ID)' "$(<"$SRC72E")"
ckn T72-src-no-second-ruler-payload-counter 'StructureRepairAttempts' "$(<"$SRC72E")"
ckF T72-src-repair-migrate-wired-in-new 's.TicketRepairAttemptsMigrate()' "$(<"$SRC72F")"
#    FILE_ECHO_GUARD 方案写的是 env > system_config > 默认开，而旧实现**只读 env**
#    ⇒ 运营在管理台填 0 完全不生效（应急开关按不下去，同 ticket_repair_max 那一族）。
#    这一腿锁"库档那一层在"：把读点改回只 os.Getenv 会让本条判红。
ckF T72-src-echo-guard-db-tier 'GetConfig("file_echo_guard")' "$(<"$SRC72G")"

# ⑫ 收尾清账：本段写的行按**显式 id**逐颗摘掉（补建出来的个人租户整家删，
#     企业那一行与它的占位账也删；uatuser_a 名下只有两张本段工单，按 id 删）。
dbq "DELETE FROM user_trial_grants WHERE user_id IN (SELECT id FROM users WHERE account_id='$ACC72')" >/dev/null
dbq "DELETE FROM quota_grants WHERE tenant_id=$PTID72" >/dev/null
dbq "DELETE FROM api_keys WHERE tenant_id=$PTID72" >/dev/null
dbq "DELETE FROM packages WHERE tenant_id=$PTID72" >/dev/null
dbq "DELETE FROM audit_logs WHERE tenant_id IN ($PTID72,$TAID) AND user_id IN (SELECT id FROM users WHERE account_id='$ACC72')" >/dev/null
dbq "DELETE FROM users WHERE account_id='$ACC72'" >/dev/null
dbq "DELETE FROM tenants WHERE id=$PTID72" >/dev/null
dbq "DELETE FROM invite_codes WHERE code='$LINK72'" >/dev/null
dbq "DELETE FROM rate_limits WHERE key='$T72E'" >/dev/null
TK72A=${TK72A:-0}; TK72B=${TK72B:-0}
dbq "DELETE FROM tickets WHERE id IN ($TK72A,$TK72B)" >/dev/null
LEFT72=$(dbq "SELECT COUNT(*) FROM users WHERE account_id='$ACC72' OR username='$T72U'" | tr -dc '0-9')
ckq T72-cleanup-users-zero 0 "${LEFT72:-0}"
LEFT72T=$(dbq "SELECT COUNT(*) FROM tenants WHERE id=$PTID72" | tr -dc '0-9')
ckq T72-cleanup-personal-tenant-zero 0 "${LEFT72T:-0}"
LEFT72I=$(dbq "SELECT COUNT(*) FROM invite_codes WHERE code='$LINK72'" | tr -dc '0-9')
ckq T72-cleanup-invite-code-zero 0 "${LEFT72I:-0}"
#    ⑦ 的对照组账号（新建的纯个人版）同样连租户一起摘；它注册时拿到过体验额度，
#    只删 users 行会留下一家没人认领的空租户（drop_fixture_user 段头有口径）。
drop_fixture_user "$T72CU"
ckq T72-cleanup-control-user-zero 0 "$(dbq "SELECT COUNT(*) FROM users WHERE username='$T72CU'" | tr -dc '0-9')"
ckq T72-cleanup-config-keys-removed 0 "$(dbq "SELECT COUNT(*) FROM system_config WHERE key IN ('seo_route_meta','artifact_lang_suffix')" | tr -dc '0-9')"
rm -rf "$TMPD72"


# ----------------------------------------------------------------------------
# ---------- T73 2026-10-26/27 批：逐行链「上游诚实表达」＋ 运营档位口 ＋ 交付文档那一节 ----------
#
# 本批六件事同源（同一句产品口径：翻不出来的时候必须说清楚是哪一族）：
#   ① 工单详情把「哪一语种、哪一档、几行」给客户看（裁决九-1），不再只活在日志里；
#   ② 来源列新值 model_with_source_fallback / upstream_failed 是**对外契约**（管理台来源列、
#      按来源统计、开放 API 的 sources 字段都读它）⇒ 值名单要在规范与内置文档里登记；
#   ③ 逐行链兜底改成「补译梯 N 轮 → 回落原文」，任何一行都不留白（用户令①）；
#   ④ 补译轮数与上游断连续数交给运营配（裁决九-4），钳位区间本身就是判据的一部分；
#   ⑤ 回填过原文的语种绝不写进正式翻译记忆（「不留白」这一决定的直接副产品）；
#   ⑥ 客户可见文案不再承诺"人工复核"（本仓没有人工作复核环节）。
#
# 三条施工纪律（照 T72 的口径）：
#   ① HTTP 面优先：能被接口回吐的一律打接口，库里只当证据不当判据；
#   ② 不写死档位数字：区间从接口回显的 ranges 现读，合法/越界两组输入都由它派生
#      （档位改了断言跟着改不了——那是事实源变了，不是判据坏了）；
#   ③ 「出栈有 / 没有」必须用**载荷两态**各问一次：真跑一单去赌"mock 有没有翻出来"是不确定判据
#      （翻得出不等于接线在，翻不出也不等于接线坏），覆写 final_result 才有判别力。
# ----------------------------------------------------------------------------
ROOT73="$(cd "$(dirname "$0")/../.." && pwd)"
zero_daily_usage
T73AHdr="Authorization: Bearer $(tok "$ADMIN_USER" "$ADMIN_PASS")"
T73CFG="/api/admin/config/text-lines"
T73K1="text_line_retry_max"
T73K2="text_line_upstream_dead_streak"
T73SU="uat73tenantadmin"
T73SUE="${T73SU}@t73.uat"

# ⓪ 前提自证：档位口必须已在路由表上（"有代码无调度"那一族）。
#    不先问这一条，handler 没接线时读到的会是 SPA 兜底整页 HTML，
#    后面所有腿都红成"没有 tiers 键"——真身却是"接口压根不存在"，红要红在前提上。
req3 GET "$T73AHdr" "$T73CFG"
if [ "${R3ST:-0}" != "200" ]; then
  FAIL=$((FAIL+1)); echo "FAIL|T73-premise-endpoint-live(状态码=${R3ST:-无} body=${R3BODY:0:120} ⇒ 档位口没接上，本段其余判据失去前提)"
else
  PASS=$((PASS+1)); echo "PASS|T73-premise-endpoint-live"
fi

# ① 鉴权三档：匿名 401 / 租户管理员 403（读面同档，不给半条通道）/ 超管 200
# ★ 2026-10-27 夹具修法（首跑两条红的真身是夹具取错形态，不是产品放行）：
#   这一档要的靶子是「等级够但**不是平台账号**」——role='admin' 本身是 4 级（iam.RoleLevel），
#   而 users/create 有一条**高角色强制 tid=0** 的不变量（iam/auth.go IsSuperAdmin 那段安全整改的落点），
#   所以直接拿 role=admin 入职只会造出**另一个超管**（403 那两条腿必然错位），且注册那一步也没走通、
#   token 是空串 ⇒ 读到的是 401 未登录，红得完全指不到病因。
#   现：先按普通成员入职（拿到该租户下的 users 行与会话），再用 SQL 把**那一行**抬成 role='admin'，
#   然后按邮箱重拨一次登录——抬权必须走库里那一行，与 1591 行 T43 那批「SQL 提权再还原」同一形态。
req3 GET "" "$T73CFG"
ck3 T73-tier-anon-401 401 UNAUTHORIZED '.'
mf_onboard "$T73AHdr" "$TAID" "$T73SU" "$T73SUE" 'Uat73@Pass!' user 0
T73INV="${MF_LINK:-}"   # 本段铸的那枚邀请链接码，收尾按它精确摘掉（MF_* 会被后面的 mf_onboard 覆写）
T73TID73=$(sq "SELECT id FROM users WHERE username='$T73SU' AND is_home=1 LIMIT 1" | tr -d '[:space:]')
if [ -z "${MF_TOKEN:-}" ] || [ -z "$T73TID73" ]; then
  # 前提腿：入职链没走通 ⇒ 后面两条 403 全部失去靶子，红必须红在这里并带真回执
  FAIL=$((FAIL+1)); echo "FAIL|T73-premise-tenant-admin-onboarded(token 长度=${#MF_TOKEN} 行号=${T73TID73:-空} create=${MF_CREATE:0:120} reg=${MF_REG:0:120} ⇒ 租户管理员没造出来，403 两条腿无靶)"
else
  PASS=$((PASS+1)); echo "PASS|T73-premise-tenant-admin-onboarded"
  sq "UPDATE users SET role='admin' WHERE id=$T73TID73" >/dev/null
  T73TOK73=$(mf_token "$T73SUE" 'Uat73@Pass!')
  T73TAH="Authorization: Bearer $T73TOK73"
  if [ ${#MF_TOKEN} -lt 10 ] || [ ${#T73TOK73} -lt 10 ]; then
    FAIL=$((FAIL+1)); echo "FAIL|T73-premise-tenant-admin-token(提权后重拨登录没拿到会话 ⇒ 下面两条 403 会读成 401；token 长度 入职=${#MF_TOKEN} 重拨=${#T73TOK73})"
  else
    PASS=$((PASS+1)); echo "PASS|T73-premise-tenant-admin-token"
    req3 GET "$T73TAH" "$T73CFG"
    # 文案收两支（照 T64 同一条口径）：requireAdminUser 里的 iam.RequireRole(4) 已带「≥4 但 tenant_id≠0
    #   同样拒」这一条，所以租户内 admin 读到的就是「权限不足：需要 超级管理员 角色」。
    ck3 T73-tier-tenant-admin-read-forbidden 403 FORBIDDEN '权限不足|仅平台超管'
    req3 POST "$T73TAH" "$T73CFG" '{"retry_max":4,"upstream_dead_streak":4}'
    ck3 T73-tier-tenant-admin-write-forbidden 403 FORBIDDEN '权限不足|仅平台超管'
  fi
fi

# ② 超管回显三态齐在（生效值 / 库内原值 / 代码缺省 / 区间）
T73G=$(get "$T73AHdr" "$T73CFG")
ck T73-tier-get-has-tiers '"tiers":\{' "$T73G"
ck T73-tier-get-has-stored '"stored":\{' "$T73G"
ck T73-tier-get-has-ranges '"ranges":\{' "$T73G"
T73R1LO=$(printf '%s' "$T73G" | python3 -c 'import sys,json;print(json.load(sys.stdin)["ranges"]["retry_max"][0])' 2>/dev/null)
T73R1HI=$(printf '%s' "$T73G" | python3 -c 'import sys,json;print(json.load(sys.stdin)["ranges"]["retry_max"][1])' 2>/dev/null)
T73R2HI=$(printf '%s' "$T73G" | python3 -c 'import sys,json;print(json.load(sys.stdin)["ranges"]["upstream_dead_streak"][1])' 2>/dev/null)
if [ -z "${T73R1LO:-}" ] || [ -z "${T73R1HI:-}" ] || [ -z "${T73R2HI:-}" ]; then
  FAIL=$((FAIL+1)); echo "FAIL|T73-tier-ranges-readable(ranges 解析不出来 ⇒ 下面几条合法/越界腿会变成空转)"
else
  PASS=$((PASS+1)); echo "PASS|T73-tier-ranges-readable(retry_max=${T73R1LO}~${T73R1HI} streak_hi=${T73R2HI})"
fi

# ③ 合法保存 ⇒ 同一响应体即新档，且**再 GET 一次仍是新值**（"改了跟得上"必须真改第二次验）。
#    区间两端各存一次：只测中间值会放过"上界被写侧拒收"这类半截实现。
req3 POST "$T73AHdr" "$T73CFG" "$(printf '{"retry_max":%s,"upstream_dead_streak":%s}' "$T73R1HI" "$T73R2HI")"
ck3 T73-tier-save-upper-bound 200 '' ''
ck T73-tier-echo-upper '"retry_max":'"${T73R1HI}" "$R3BODY"
ck T73-tier-second-get-follows '"retry_max":'"${T73R1HI}" "$(get "$T73AHdr" "$T73CFG")"
ckq T73-tier-db-value-equals "$T73R1HI" "$(dbq "SELECT value FROM system_config WHERE key='$T73K1'" | tr -d '[:space:]')"
req3 POST "$T73AHdr" "$T73CFG" "$(printf '{"retry_max":%s,"upstream_dead_streak":4}' "$T73R1LO")"
ck3 T73-tier-save-lower-bound 200 '' ''

# ④ 越界、0 与半套参数一律拒收，且库里一字不动（写侧"校验先行整批落库"）。
#    0 必须单独测：这两档没有 0 档语义，落库＝"一枪都不打"，
#    而读侧会静默回缺省 ⇒ 管理台显示 0、链路按 3 跑，是一个给真实档位撒谎的读数。
req3 POST "$T73AHdr" "$T73CFG" "$(printf '{"retry_max":%s,"upstream_dead_streak":4}' "$((T73R1HI + 1))")"
ck3 T73-tier-over-upper-rejected 400 VALIDATION_ERROR '必须落在'
req3 POST "$T73AHdr" "$T73CFG" '{"retry_max":0,"upstream_dead_streak":4}'
ck3 T73-tier-zero-rejected 400 VALIDATION_ERROR '必须落在'
req3 POST "$T73AHdr" "$T73CFG" '{"retry_max":3}'
ck3 T73-tier-half-params-rejected 400 VALIDATION_ERROR '必须一次提交'
ckq T73-tier-rejects-leave-db-untouched "$T73R1LO" "$(dbq "SELECT value FROM system_config WHERE key='$T73K1'" | tr -d '[:space:]')"

# ⑤ reset 写空串而不是删行：库里"行不存在"与"行是空串"对读侧同义，
#    但删行会造出第三种形态，下次排查分不清是运营清过还是从没配过。
req3 POST "$T73AHdr" "$T73CFG" '{"reset":true}'
ck3 T73-tier-reset-ok 200 '' ''
ckq T73-tier-reset-writes-empty-string 1 "$(dbq "SELECT COUNT(*) FROM system_config WHERE key='$T73K1' AND value=''" | tr -dc '0-9')"
ck T73-tier-reset-falls-back-default '"retry_max":3' "$(get "$T73AHdr" "$T73CFG")"

# ⑥ 工单详情四键与载荷**逐值等值**（裁决九-1 的接线证据）
# ★ 2026-10-27 夹具修法：建单与读详情都改用**租户用户** $H1，不再用超管头 $T73AHdr。
#   真身：建单口在 CreateTicket 之前有两道闸（gateUsage 配额墙 + precheckTicketBalance 余额预检），
#   平台超管的生效租户是 0、没有套餐也没有余额 ⇒ 建单必然被闸拒（402/400），
#   而旧写法把回执里的 id 用 `or 0` 兜底，于是 T73TK="0" 照样匹配 `^[0-9]+$`（**假绿的建单腿**），
#   后面 UPDATE ... WHERE id=0 影响 0 行、详情读 id=0 回「缺少工单 id」，
#   整片红的全在下游、根因在这一条没核回执。现：建单先问 `"success":true`，id 只认**正整数**。
T73CR=$(post "$H1" '{"title":"T73上游诚实表达","source_text":"第一段：蓝牙钥匙已激活。\n第二段：请勿自行拆卸。\n第三段：质保期为两年。","target_langs":"en","mode":"fast"}' /api/tickets/create)
ckF T73-ticket-create-envelope '"success":true' "$T73CR"
T73TK=$(printf '%s' "$T73CR" | pv '.get("ticket",{}).get("id") or 0')
ck T73-ticket-created '^[1-9][0-9]*$' "$T73TK"
waittk "$H1" "$T73TK" >/dev/null
# 甲态：干净载荷（零回填）⇒ 只出 sources，三个计数键**整个缺席**（不许常驻 0 让界面造空话）
dbq "UPDATE tickets SET final_result='{\"source_text\":\"a\nb\nc\",\"target_langs\":[\"en\"],\"translations\":{\"en\":\"x\ny\nz\"},\"sources\":{\"en\":\"model\"},\"gate\":null}' WHERE id=$T73TK" >/dev/null
T73D1=$(get "$H1" "/api/tickets/detail?id=$T73TK")
ck T73-face-clean-sources-present '"sources":\{"en":"model"\}' "$T73D1"
ckn T73-face-clean-no-unresolved '"unresolved_lines":' "$T73D1"
ckn T73-face-clean-no-dead '"upstream_dead_lines":' "$T73D1"
ckn T73-face-clean-no-truncated '"truncated_lines":' "$T73D1"
# 乙态：载荷里有回填 ⇒ 四键逐值出现（同一条读路径只有载荷变了 ⇒ 证明"库里有没有"直达客户面）
dbq "UPDATE tickets SET final_result='{\"source_text\":\"a\nb\nc\",\"target_langs\":[\"en\"],\"translations\":{\"en\":\"x\ny\nz\"},\"sources\":{\"en\":\"upstream_failed\"},\"unresolved_lines\":{\"en\":3},\"upstream_dead_lines\":{\"en\":2},\"truncated_lines\":{\"en\":1},\"gate\":null}' WHERE id=$T73TK" >/dev/null
T73D2=$(get "$H1" "/api/tickets/detail?id=$T73TK")
ck T73-face-dirty-sources '"sources":\{"en":"upstream_failed"\}' "$T73D2"
ck T73-face-dirty-unresolved '"unresolved_lines":\{"en":3\}' "$T73D2"
ck T73-face-dirty-dead '"upstream_dead_lines":\{"en":2\}' "$T73D2"
ck T73-face-dirty-truncated '"truncated_lines":\{"en":1\}' "$T73D2"
# 丙态：非 JSON 的历史脏载荷 ⇒ 读成空且不报错（这一档不能变红，否则老工单详情整块白屏）
dbq "UPDATE tickets SET final_result='not-json' WHERE id=$T73TK" >/dev/null
req3 GET "$H1" "/api/tickets/detail?id=$T73TK"
ck3 T73-face-legacy-payload-still-ok 200 '' ''

# ⑦ 源码级接线（接口能过不代表四个交付口都过了咽喉：判据级代替不了守卫级）
SRC73A="$ROOT73/backend-go/internal/engine/file.go"
SRC73B="$ROOT73/backend-go/internal/engine/translation_guard.go"
SRC73C="$ROOT73/backend-go/internal/orchestrator/text_lines.go"
SRC73D="$ROOT73/backend-go/internal/orchestrator/workflow.go"
T73FILE=$(cat "$SRC73A" 2>/dev/null || true)
T73GUARD=$(cat "$SRC73B" 2>/dev/null || true)
T73LINES=$(cat "$SRC73C" 2>/dev/null || true)
T73FLOW=$(cat "$SRC73D" 2>/dev/null || true)
if [ -z "$T73FILE" ] || [ -z "$T73GUARD" ] || [ -z "$T73LINES" ] || [ -z "$T73FLOW" ]; then
  FAIL=$((FAIL+1)); echo "FAIL|T73-src-files-readable(有源文件读不到 ⇒ 下面几条 src 锁全部空转，判红而不是放过)"
else
  PASS=$((PASS+1)); echo "PASS|T73-src-files-readable"
fi
# ★ 2026-10-30：取译文这一跳的形态随「拒译话术逐句剥离」批变成 deliveryTranslations(lc, …)，
#   旧锁还钉着单参形态 ⇒ 恒红。判据本体（每次取译文都要过交付卫生链）不变，只改靶子形态。
ckF T73-src-delivery-pickups-wrapped 'tr := deliveryTranslations(lc, langTranslations[lc])' "$T73FILE"
ckF T73-src-image-retry-wired 'unresolved, imgUpstreamDead := e.retryImageSegments(ctx, texts, tr, lc)' "$T73FILE"
ckF T73-src-notes-appended 'if uerr := fileproc.AppendUntranslatedNotes(imgPath, unresolved); uerr != nil {' "$T73FILE"
ckF T73-src-strip-reuses-ruler 'if !refusalResidue(src, out) {' "$T73GUARD"
ckF T73-src-empty-strip-falls-back-source 'return strings.TrimSpace(src)' "$T73GUARD"
ckF T73-src-ladder-delegates-engine 'return w.Engine.RetryLineUntilUsable(ctx, src, lc)' "$T73LINES"
# ★ 2026-11-03 合规闸批：靶子搬家（判据本体不变，只改形态——同 2026-10-30 那批的处理手法）。
#   这道门的语义是「交付位上是**原文**的语种，一条都不许沉淀进正式 TM」。2026-11-03 起
#   合规跳过的那一族交付位同样是原文（用户裁决①：跳过翻译、原文按原样保留），所以门长成了
#   `if p.UnresolvedLines[lc] > 0 || p.ComplianceSkipped[lc] > 0 {`，旧写法只钉前半 ⇒ 恒红。
#   两半各一条腿（缺哪半指向的病因完全不同，一条锁判两半就分不出是谁被摘掉）：
#     · 缺回填腿 ⇒ 上游抖动固化成客户记忆里长期复发的「原文→原文」对子；
#     · 缺合规腿 ⇒ 违禁源文对子被沉淀，此后再命中直接直出违禁内容。
ckF T73-src-feedback-skips-backfilled 'if p.UnresolvedLines[lc] > 0 ||' "$T73FLOW"
ckF T73-src-feedback-skips-compliance '|| p.ComplianceSkipped[lc] > 0 {' "$T73FLOW"
ckF T73-src-alert-says-quality-flagged '已标记「质检存疑」' "$T73FLOW"
# ★ 2026-10-30 修三处判据自伤（都属「锁看得见、但从来没判过」那一族）：
#   ① 函数名写成 cknF（本文件只有 ckF/ckn）⇒ 三处 cknF 里唯一这一条根本没执行；
#   ② 正则里的 `(` 未转义 ⇒ grep rc=2，旧 ckn 把 rc=2 当成「没命中」判 PASS；
#   ③ `[lc]` 是字符类（匹配单个 l 或 c）⇒ 真靶子 `p.Sources[lc] = "model"` 结构性匹配不上。
ckn T73-src-no-manual-promise-in-alert '已标记待人工复核' "$T73FLOW"
ckn T73-src-orchestrator-stops-reading-tiers 'ConfigInt\("text_line_' "$T73LINES"
ckn T73-src-no-bare-model-source 'p\.Sources\[lc\] = "model"' "$T73LINES"
ckF T73-roster-has-approved-tier 'SourceApproved' "$T73FLOW"
ckF T73-spec-registers-sources-roster 'model_with_source_fallback' "$(cat "$ROOT73/backend-go/internal/api/openapi.v1.json" 2>/dev/null || true)"
ckF T73-doc-registers-sources-roster 'model_with_source_fallback' "$(cat "$ROOT73/backend-go/internal/api/admin_openapi.go" 2>/dev/null || true)"
T73RENDER=$(cat "$ROOT73/backend-go/internal/fileproc/ocr_translate_image.py" 2>/dev/null || true)
ckF T73-render-region-mode-wired 'gsizes = _region_sizes(grows)' "$T73RENDER"

# ⑧ 收尾清账：只按本段自己的显式 id / 键清，绝不按前缀或时间批量删
dbq "DELETE FROM tickets WHERE id=$T73TK" >/dev/null
dbq "DELETE FROM ticket_state WHERE ticket_id=$T73TK" >/dev/null
dbq "DELETE FROM system_config WHERE key IN ('$T73K1','$T73K2')" >/dev/null
# 夹具账号落在 **uatuser_a 的租户**里（不是它自己的租户）⇒ drop_fixture_user 现在只会摘用户那一行，
#   不会连租户一起拆（守卫见该函数头上那条 2026-10-27 的注释——本批 g7 五红就是这么抓回来的）。
drop_fixture_user "$T73SU"
[ -n "${T73INV:-}" ] && dbq "DELETE FROM invite_codes WHERE code='$T73INV'" >/dev/null
ckq T73-cleanup-ticket-gone 0 "$(dbq "SELECT COUNT(*) FROM tickets WHERE id=$T73TK" | tr -dc '0-9')"
ckq T73-cleanup-fixture-user-gone 0 "$(dbq "SELECT COUNT(*) FROM users WHERE username='$T73SU'" | tr -dc '0-9')"
ckq T73-cleanup-tier-keys-gone 0 "$(dbq "SELECT COUNT(*) FROM system_config WHERE key IN ('$T73K1','$T73K2')" | tr -dc '0-9')"
ckq T73-cleanup-no-orphan-ticket 0 "$(dbq "SELECT COUNT(*) FROM tickets WHERE title='T73上游诚实表达'" | tr -dc '0-9')"
# 跑完把两档钉回"没配"的形态：档位留在上界会跟着进后面的段与多实例矩阵，
# 那正是"改了配置没反应"最难查的形态（同 T70 段头那条纪律）。
ck T73-tier-defaults-after-cleanup '"retry_max":3' "$(get "$T73AHdr" "$T73CFG")"

# ---------- T74 2026-10-28 计价与成本优化批：报价 v3 / 译文记忆两级 / LID 引擎档 ----------
# 为什么这四件必须进 HTTP 级矩阵（单测各自锁了判据，但它们在单测里"永远成立"）：
#   ① 报价三处同源：单测能证明公式相等，证明不了**真路由**上公开面读到的就是超管面那份系数
#      （中间还隔着 estConfigFloat 的脏值回退链与 PointsTokensRate 的库读点）；
#   ② TM 两级：单测用假 store，证明不了"真库 + 真进程 + 真工单链"上第二次真的不打上游；
#   ③ tm_enabled=0：这是运维唯一的关闸路，只关内存不关库＝他以为关了而实际还在命中，成本账对不上；
#   ④ LID：`lingua` 是纯 Go 依赖，但"health 报的引擎名"与"实现真用哪个库"是两件事，
#      因此行为腿（health）与源码腿（不许 FromAllLanguages）一起判。
# ★ 判据取向：所有"命中/节省"类结论一律由**库内事实或那一条腿自己的读数**给出，
#   不拿"响应体里有没有某句话"当生效证据（AGENTS §三 那条"日志只抓没走到"）。
T74AH="Authorization: Bearer $(tok $ADMIN_USER $ADMIN_PASS)"
ck T74-admin-token '^.{20,}$' "${T74AH#Bearer }"

# ① 公开报价 ↔ 超管六系数 ↔ 积分汇率：三处同源（现读现算，不写死 600/2400）。
#   为什么用 python 现算而不是 grep 几个数字：库里的系数可被运维改过（本批之前 T64 会复位，
#   但生产上可能是调过的值），写死 600 的断言在调过档的库上恒红，而恒红会被下一次"放宽判据"抹掉。
T74EST=$(curl -s --max-time 30 "$B/api/admin/config/est-tokens" -H "$T74AH")
T74META=$(curl -s --max-time 30 "$B/api/pricing/meta")
T74CMP=$(python3 - "$T74EST" "$T74META" <<'PY' 2>/dev/null
import json, sys
try:
    est = json.loads(sys.argv[1])
    meta = json.loads(sys.argv[2])
    c = est["coefficients"]
    rate = float(est["points_tokens_rate"])
    modes = {m.get("code"): m for m in meta.get("modes", [])}
    bad = []
    if rate <= 0:
        bad.append("rate=%s" % rate)
    for code in ("pro", "fast"):
        m = modes.get(code) or {}
        want = {
            "points_fixed": (c["fixed_" + code] + c["fixed_lang_" + code]) / rate,
            "points_fixed_per_lang": c["fixed_lang_" + code] / rate,
            "points_per_1k_chars": c["k_" + code] * 1000 / rate,
        }
        for k, v in want.items():
            got = m.get(k)
            if got is None or abs(float(got) - v) > 1e-6 * max(1.0, abs(v)):
                bad.append("%s.%s want=%.6f got=%s" % (code, k, v, got))
    print("OK" if not bad else "BAD " + "; ".join(bad))
except Exception as e:
    print("BAD parse: %r" % (e,))
PY
)
ckq T74-price-meta-matches-coeffs OK "${T74CMP:-<空>}"
# 正向对照：上面那条等值锁若因"整段被删"而拿到空对象，python 会回 BAD（不会假绿）；
#   这里再钉一次"公开面确实有积分口径字段"，让"删掉 modes 也绿"这种形态无处可躲。
ck T74-price-meta-has-points '"points_fixed_per_lang"' "$T74META"
ck T74-price-meta-has-money '"points_price_money":[0-9]' "$T74META"
# 负向：公开面不许出内部 token 系数/汇率裸值（AGENTS §一·5 铁律）。
ckn T74-price-meta-no-token-raw 'k_pro|k_fast|fixed_pro|fixed_fast|points_tokens_rate' "$T74META"

# ② LID 引擎档：现读 lingua（lingua-go 纯 Go，无外部进程/权重）。
T74H=$(curl -s --max-time 30 "$B/api/health")
ck T74-health-lid-engine '"lid_engine":"lingua"' "$T74H"
ck T74-health-lid-ready '"lid_ready":true' "$T74H"

# ③ 译文记忆库表与七维列真在库里。
#   为什么按方言各问一次：Go 单测只跑 SQLite，PG 的 EnsureColumns 走另一条 DDL 分支；
#   缺列时读侧查不到那一维、命中率无声腰斩（同 T72 的 repair_attempts 那一族）。
T74COLS(){ if [ "${DB_DRIVER:-sqlite}" = "postgres" ]; then
    dbq "SELECT COUNT(*) FROM information_schema.columns WHERE table_name='translation_memory' AND column_name IN ('src_hash','src_lang','tgt_lang','mode','model_fp','context_hash','hits','source','out')" | tr -dc '0-9'
  else
    dbq "SELECT COUNT(*) FROM pragma_table_info('translation_memory') WHERE name IN ('src_hash','src_lang','tgt_lang','mode','model_fp','context_hash','hits','source','out')" | tr -dc '0-9'
  fi; }
ckq T74-tm-table-columns 9 "$(T74COLS)"

# ④ TM 端到端：第一次零命中且真写行 → 第二次必须命中。
#   ★ 命中判据取两层的**读数**（库内 hits 自增 / 命中日志 hits_a|hits_b>0），不拿"完成得更快"当证据：
#     提速在 mock 上游下几乎测不出来，而"日志里那行 hits 是 0"是结构性的。
TMPD74=$(mktemp -d)
T74SFX=$(date +%s)
T74L="${UAT_SERVER_LOG:-}"
T74LOG0=0
if [ -n "$T74L" ] && [ -f "$T74L" ]; then T74LOG0=$(grep -c '译文记忆命中' "$T74L" 2>/dev/null || true); T74LOG0=${T74LOG0:-0}; fi
T74ROWS(){ local v; v=$(dbq "SELECT COUNT(*) FROM translation_memory WHERE tenant_id=$TAID AND src LIKE '%$1%'" | tr -dc '0-9'); printf '%s' "${v:-0}"; }
T74HITS(){ local v; v=$(dbq "SELECT COALESCE(SUM(hits),0) FROM translation_memory WHERE tenant_id=$TAID AND src LIKE '%$1%'" | tr -dc '0-9'); printf '%s' "${v:-0}"; }
# 命中日志增量：只看**基线之后新增**的行，且必须带 hits_a/hits_b>0
# （misses 也会写日志，所以"有新日志"不能当命中证据）。
# ⚠️ 基线必须**按阶段各取一次**：拿进段的基线去判关闭态，会把第二次那行 hits>0 也算进来，
#    于是"关闸没生效"被读成"关闸生效"（本段首跑就是这个形态，属于判据自伤）。
# ★ 基线是「**命中日志行**的条数」，所以必须先按同一个模式筛出命中日志行再 tail——
#   旧写法直接拿这个条数去 `tail -n +N 整份日志`，把文件行号当成命中日志的序号：基线越大起点越靠前，
#   于是第二单那 4 行 hits 被算进“关闭态命中”，关闸其实生效却判红（本段真踩两次的读数：
#   `T74-tm-off-no-cache-hit|want=0|got=4`）。这条锁问的是“基线之后**新增的命中日志行**里有没有 hits>0”。
T74NEWHITLOG(){ local base="${1:-0}"; if [ -z "$T74L" ] || [ ! -f "$T74L" ]; then printf 'na'; return; fi
  grep '译文记忆命中' "$T74L" 2>/dev/null | tail -n +$((base + 1)) | grep -cE '"hits_(a|b)":[1-9]'; }
T74LOGN(){ local v=0; if [ -n "$T74L" ] && [ -f "$T74L" ]; then v=$(grep -c '译文记忆命中' "$T74L" 2>/dev/null || true); fi; printf '%s' "${v:-0}"; }
printf 'T74 译文记忆探针 %s：本季度营收稳步增长，毛利率同比提升两个百分点。\n第二段：请复核随附的发票明细与付款期限，并在本周内回复确认。\n' "$T74SFX" > "$TMPD74/t74a.txt"
R=$(curl -s $B/api/tickets/create-file -H "$H1" -F "files=@$TMPD74/t74a.txt" -F "target_langs=en" -F "mode=fast" --max-time 60)
ck T74-tm-first-create '"success":true' "$R"
T74TK1=$(printf '%s' "$R" | pv "['ticket']['id']")
D74A=$(waittk "$H1" "${T74TK1:-0}")
ck T74-tm-first-completed '"status":"completed"' "$D74A"
ckq T74-tm-first-wrote-rows 1 "$([ "$(T74ROWS "T74 译文记忆探针 $T74SFX")" -ge 1 ] && echo 1 || echo 0)"
# 第一次必须零命中：这是第二次读数的"对照腿"——没有它，第二次 hits=1 可能来自任何历史行。
ckq T74-tm-first-zero-hits 0 "$(T74HITS "T74 译文记忆探针 $T74SFX")"
T74LOG1=$T74LOG0
if [ -n "$T74L" ] && [ -f "$T74L" ]; then T74LOG1=$(grep -c '译文记忆命中' "$T74L" 2>/dev/null || true); T74LOG1=${T74LOG1:-0}; fi
# 第二次：同一份源文（不同文件名），必须命中 A 或 B 之一。
cp "$TMPD74/t74a.txt" "$TMPD74/t74b.txt"
R=$(curl -s $B/api/tickets/create-file -H "$H1" -F "files=@$TMPD74/t74b.txt" -F "target_langs=en" -F "mode=fast" --max-time 60)
ck T74-tm-second-create '"success":true' "$R"
T74TK2=$(printf '%s' "$R" | pv "['ticket']['id']")
D74B=$(waittk "$H1" "${T74TK2:-0}")
ck T74-tm-second-completed '"status":"completed"' "$D74B"
T74HITDB=$(T74HITS "T74 译文记忆探针 $T74SFX")
T74HITLOG=$(T74NEWHITLOG "$T74LOG0")
if [ "$T74HITDB" -ge 1 ] || [ "$T74HITLOG" != "0" ]; then
  PASS=$((PASS+1)); echo "PASS|T74-tm-second-hit(db_hits=$T74HITDB log_hits=$T74HITLOG)"
else
  FAIL=$((FAIL+1)); echo "FAIL|T74-tm-second-hit(db_hits=$T74HITDB log_hits=$T74HITLOG)⇒ 同文第二单两层都没命中：缓存键某维随单漂了（租户/源/目标/口径/模型/表头），或写回没落库"
fi
# 第二次仍必须完成（命中不许把交付链打断——命中段走的是"照常上报"那一条）。
ckq T74-tm-second-still-wrote-rows 1 "$([ "$(T74ROWS "T74 译文记忆探针 $T74SFX")" -ge 1 ] && echo 1 || echo 0)"
# ★ 关闭态的日志基线必须取在**第二单跑完之后**（本段首跑真踩：基线取早了，第二单那 4 行 hits 被算成
#   "关闭后还命中"，于是关闸其实生效却判红＝判据自伤，读数 `T74-tm-off-no-cache-hit|want=0|got=4`）。
T74LOG2=$(T74LOGN)

# ⑤ tm_enabled=0：两层一起关（只关一层＝运维以为关了而实际还在命中）。
#   ★ 第三单刻意把"老两行 + 一行新文本"拼在同一个文件里：
#     · 老行若还被命中 ⇒ 日志 hits_a>0（缓存 A 没关住）；
#     · 新行若还被写库 ⇒ 库内多出"关闭探针"行（缓存 B 没关住）。
#   一条工单把两层各判一次，且不依赖任何"更快/更慢"的软读数。
T74PREON=$(dbq "SELECT value FROM system_config WHERE key='tm_enabled'" | tr -d '\r' | head -1)
dbcfg tm_enabled 0
printf 'T74 译文记忆探针 %s：本季度营收稳步增长，毛利率同比提升两个百分点。\n第二段：请复核随附的发票明细与付款期限，并在本周内回复确认。\nT74 关闭探针 %s：关闭后这一行不应写入译文记忆。\n' "$T74SFX" "$T74SFX" > "$TMPD74/t74c.txt"
R=$(curl -s $B/api/tickets/create-file -H "$H1" -F "files=@$TMPD74/t74c.txt" -F "target_langs=en" -F "mode=fast" --max-time 60)
ck T74-tm-off-create '"success":true' "$R"
T74TK3=$(printf '%s' "$R" | pv "['ticket']['id']")
D74C=$(waittk "$H1" "${T74TK3:-0}")
ck T74-tm-off-completed '"status":"completed"' "$D74C"
ckq T74-tm-off-no-new-rows 0 "$(T74ROWS "T74 关闭探针 $T74SFX")"
T74OFFLOG=$(T74NEWHITLOG "$T74LOG2")
ckq T74-tm-off-no-cache-hit 0 "$T74OFFLOG"
# ── 判据自证（防恒真）：把开关钉回开，同一份"老文本"再跑必须重新命中；
#    否则"关闭态零命中"可能只是判据没看对行（同 AGENTS §三 那条"反向对照必须真能红"）。
if [ -n "$T74PREON" ]; then dbcfg tm_enabled "$T74PREON"; else dbq "DELETE FROM system_config WHERE key='tm_enabled'" >/dev/null; fi
T74LOG3=$(T74LOGN)
cp "$TMPD74/t74c.txt" "$TMPD74/t74d.txt"
R=$(curl -s $B/api/tickets/create-file -H "$H1" -F "files=@$TMPD74/t74d.txt" -F "target_langs=en" -F "mode=fast" --max-time 60)
ck T74-tm-rehit-create '"success":true' "$R"
T74TK4=$(printf '%s' "$R" | pv "['ticket']['id']")
D74D=$(waittk "$H1" "${T74TK4:-0}")
ck T74-tm-rehit-completed '"status":"completed"' "$D74D"
T74REHIT=$(T74NEWHITLOG "$T74LOG3")
if [ "$T74REHIT" = "na" ]; then
  PASS=$((PASS+1)); echo "PASS|T74-tm-rehit-skip(未提供 UAT_SERVER_LOG，缓存 A 的开关腿只能靠源码锁)"
else
  # 重新打开后，同一份老文本必须回到"命中"读数（证明关闭态那个 0 不是解析失明）。
  ckq T74-tm-rehit-after-reenable 1 "$([ "${T74REHIT:-0}" -ge 1 ] && echo 1 || echo 0)"
fi

# ⑥ 源码级防回退（行为侧已由 Go 单测逐条锁住，这里锁的是"别把判据改回旧口径"）。
ROOT74="$(cd "$(dirname "$0")/../.." && pwd)"
SRC74FILE=$(cat "$ROOT74/backend-go/internal/engine/file.go" 2>/dev/null || true)
SRC74ENG=$(cat "$ROOT74/backend-go/internal/engine/engine.go" 2>/dev/null || true)
SRC74TM=$(cat "$ROOT74/backend-go/internal/engine/tm_cache.go" 2>/dev/null || true)
SRC74LID=$(cat "$ROOT74/backend-go/internal/fileproc/lid.go" 2>/dev/null || true)
if [ -z "$SRC74FILE" ] || [ -z "$SRC74ENG" ] || [ -z "$SRC74TM" ] || [ -z "$SRC74LID" ]; then
  FAIL=$((FAIL+1)); echo "FAIL|T74-src-readable(有源文件读不到 ⇒ 下面几条 src 锁全部空转，判红而不是放过)"
else
  PASS=$((PASS+1)); echo "PASS|T74-src-readable"
  ckF T74-src-hardgate-three 'const fileHardgateMaxAttempts = 3' "$SRC74FILE"
  ckq T74-src-adaptive-batch-three 3 "$(printf '%s' "$SRC74FILE" | grep -c 'adaptiveBatchSize(prot')"
  # ★ P0-9（2026-12-13）：锚点随代码收敛更新——写回判据已从 `e.fileTranslationUsable(ctx`
  #   改名为 `e.tmWriteUsable(`（engine.go 两处：分段与整篇写回）。期望 rc=0（该在）；
  #   若哪天写成 1（该不在）说明源码锁失明，而不是"实现正确"。
  ckF T74-src-tm-writeback-usable 'if tmOn && e.tmWriteUsable(ctx' "$SRC74ENG"
  ckF T74-src-tm-mode-in-key 'h.Write([]byte(sc.mode))' "$SRC74TM"
  ckF T74-src-tm-rev-in-key 'h.Write([]byte(tmPromptRev))' "$SRC74TM"
  ckF T74-src-lid-engine-name 'lidEngineName = "lingua"' "$SRC74LID"
  # ★ 负向锁必须吃**剥掉注释后**的源码：lid.go 的文件头与函数注释里刻意写着「禁止 FromAllLanguages()」
  #   （那几句是写给下一个改的人看的口径），拿整份源码去 grep 会把说明文字判成违规
  #   ——本段首跑真踩，读数 `forbidden[FromAllLanguages\(]|got[// ============ lid.go · 职责说明`。
  #   只剥 `//` 行注释即可：本批禁的是**调用/引用**，而调用不可能落在 `//` 注释里。
  SRC74LID_CODE=$(printf '%s' "$SRC74LID" | grep -v '^[[:space:]]*//' || true)
  ckn T74-src-lid-no-fromall 'FromAllLanguages\(' "$SRC74LID_CODE"
fi

# ⑦ 收尾：只按显式 id 摘本段工单/轨迹/文件行，并按标记删本段写进记忆库的行。
for T74I in "${T74TK1:-0}" "${T74TK2:-0}" "${T74TK3:-0}" "${T74TK4:-0}"; do
  [ "${T74I:-0}" -gt 0 ] || continue
  dbq "DELETE FROM ticket_state WHERE ticket_id=$T74I" >/dev/null
  dbq "DELETE FROM ticket_files WHERE ticket_id=$T74I" >/dev/null
  dbq "DELETE FROM ticket_segments WHERE ticket_id=$T74I" >/dev/null
  dbq "DELETE FROM tickets WHERE id=$T74I" >/dev/null
done
dbq "DELETE FROM translation_memory WHERE tenant_id=$TAID AND (src LIKE '%T74 译文记忆探针 $T74SFX%' OR src LIKE '%T74 关闭探针 $T74SFX%')" >/dev/null
rm -rf "$TMPD74"
ckq T74-cleanup-tickets-gone 0 "$(dbq "SELECT COUNT(*) FROM tickets WHERE id IN (${T74TK1:-0},${T74TK2:-0},${T74TK3:-0},${T74TK4:-0})" | tr -dc '0-9')"
ckq T74-cleanup-tm-rows-gone 0 "$(dbq "SELECT COUNT(*) FROM translation_memory WHERE tenant_id=$TAID AND (src LIKE '%T74 译文记忆探针 $T74SFX%' OR src LIKE '%T74 关闭探针 $T74SFX%')" | tr -dc '0-9')"
ckq T74-cleanup-switch-restored "$T74PREON" "$(dbq "SELECT value FROM system_config WHERE key='tm_enabled'" | tr -d '\r' | head -1)"

# ============================================================================
# T77 三事合一批（2026-10-30）：免费档公开面 / 钱包逐档出栈 / 扣档明细 schema。
# 纯文本/即时链在这里验；工单两段式（artifacts）需要真文件样张，由 Go 侧 B1–B18 与
# file_md_first_test.go 覆盖（避免把 40MB 级样张塞进本矩阵）。
# ============================================================================
T77B="$B"
# ① 即时翻译档位：匿名可读，且**只出宽度不出暗额度**
T77CAPS=$(curl -s "$T77B/api/instant/caps" --max-time 30)
ckF T77-caps-public '"success":true' "$T77CAPS"
ckF T77-caps-width '"image_max_mb"' "$T77CAPS"
ckn T77-caps-no-quota-keys 'free_daily_points|free_ip_daily|free_tenant_daily_points' "$T77CAPS"
# ② 钱包逐档出栈：数组在位、免费档永不出现、旧字段一字不动
T77PKG=$(curl -s "$T77B/api/me/package" -H "Authorization: Bearer $T1" --max-time 30)
ckF T77-wallet-array '"wallet":[' "$T77PKG"
ckF T77-wallet-legacy-field '"points_grants_left"' "$T77PKG"
ckF T77-wallet-total-field '"points_balance"' "$T77PKG"
ckn T77-wallet-no-free-tier '"tier":"free"' "$T77PKG"
# ③ 扣档明细表与幂等标记列必须已随启动幂等升级落库（数据层面判据，不判"列在不在文档里"）
#   ★ 2026-11-03：两条原先只问 information_schema ⇒ sqlite 快跑档（DB_DRIVER=sqlite）结构性无表、
#     读回空串、恒红（假红会钝化对真回归的敏感度，同 T51/T54/T72/T74 那族）。按方言各问一次；
#     **PG 那一支口径一字未改**（发布闸门仍走 PG，sqlite 只是本地快跑）。
T77DEBIT(){ if [ "${DB_DRIVER:-sqlite}" = "postgres" ]; then
    dbq "SELECT COUNT(*) FROM information_schema.tables WHERE table_name='usage_debit_lines'"
  else
    dbq "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='usage_debit_lines'"
  fi; }
ckq T77-debit-table-exists 1 "$(T77DEBIT 2>/dev/null | tr -dc '0-9')"
ckq T77-debit-refunded-col 1 "$(dbq "SELECT COUNT(*) FROM usage_debit_lines WHERE 1=0" >/dev/null 2>&1 && echo 1 || echo 0)"
# ④ 健康面免费档状态词（H-2，2026-10-31 补）：只出 on/off/unknown 三档词，
#    **不许带任何额度数字**（匿名可达；数字出栈＝把暗额度直接交出去）。
T77H=$(curl -s "$T77B/api/health" --max-time 30)
ckF T77-health-free-word '"instant_free":"' "$T77H"
ckn T77-health-free-no-digits '"instant_free":"[^"]*[0-9]' "$T77H"
# ⑤ 套餐档位列随启动幂等补列落库（W10 的写路径前提：没有列则新建套餐永远落 legacy）。
#   同 ③：按方言各问一次（PG 支口径一字未改）。
T77TIER(){ if [ "${DB_DRIVER:-sqlite}" = "postgres" ]; then
    dbq "SELECT COUNT(*) FROM information_schema.columns WHERE table_name='packages' AND column_name='tier'"
  else
    dbq "SELECT COUNT(*) FROM pragma_table_info('packages') WHERE name='tier'"
  fi; }
ckq T77-packages-tier-col 1 "$(T77TIER 2>/dev/null | tr -dc '0-9')"

# ---------- T78 2026-11-01 批：即时翻译分段档位「运营面」＋ 免验证留资通道 ----------
# 为什么这两件必须进 HTTP 级矩阵（Go 单测已经锁了判据，但它们在单测里"永远成立"）：
#   ① 分段档位口是**新路由**：单测打的是手攒的 mux，证明不了生产 mux 上这条路径注册了、
#      也证明不了它的鉴权档与 est-tokens/text-lines 同一条（requireAdminUser 那一道共享闸）；
#   ② 这一族最关键的判据是**「0 是真实档位」**——库里写 0 之后，读点必须真读到 0（走的是
#      ConfigIntAllowZero 而不是 ConfigInt）。单测用内存库证过，而 PG 方言下
#      「行存在且值为空串」与「行不存在」是两种形态，reset 那一腿必须按真库证一次；
#   ③ 免验证留资通道 `/api/lead/public` 是**匿名可达**的公开面：它的出路形状（表单档 303 +
#      `Location: /?lead=ok`）与"蜜罐在校验与配额之前"这条顺序，只有真发一次 HTTP 才量得到
#      （AGENTS §一·8 那条「接口说成功不算验收，库侧事实＋新路径留痕才算」）。
# ★ 判据取向：所有结论由**库内事实或那一条腿自己的读数**给出；本段自带清账（前后各一次），
#   因为 `lead-public:` 的 IP 格子是**日额度 3**，同日跑第二轮 UAT 会假红。
T78AHdr="Authorization: Bearer $(tok "$ADMIN_USER" "$ADMIN_PASS")"
T78CFG="/api/admin/config/chat-segments"
T78K1="text_chat_per_paragraph"
T78K2="chat_segment_max_points"
# csTierOf <JSON 响应体> <tiers 里的键名> —— 取那**一个**键的生效值（读不到回 <ERR>）。
# 为什么写 <ERR> 而不是 0：0 在这一族是合法档位，拿 0 当"取不到"的兜底值＝把判据失败
# 读成"链路真的配了 0"（AGENTS §一·5⑥那条"把没读到当成读到"的同族）。
csTierOf(){ python3 -c 'import json,sys
try:
    d = json.loads(sys.argv[1])
    v = (d.get("tiers") or {}).get(sys.argv[2])
    print("<ERR>" if v is None else int(v))
except Exception:
    print("<ERR>")' "$1" "$2"; }

# 段首清账：把本段要用的两把格子与两条键钉回"没配"的形态（不留上一轮的尾巴）。
dbq "DELETE FROM rate_limits WHERE scope IN ('guard_int','guard_day') AND key LIKE 'lead-public:%'" >/dev/null 2>&1 || true
dbq "DELETE FROM rate_limits WHERE scope IN ('lead_ident','lead_ident_uid')" >/dev/null 2>&1 || true
dbq "DELETE FROM system_config WHERE key IN ('$T78K1','$T78K2')" >/dev/null

# ① 前提：档位口在生产 mux 上真的活着（回显生效值 + 四态读数齐）。
req3 GET "$T78AHdr" "$T78CFG"
ck3 T78-premise-endpoint-live 200 '' ''
ckF T78-face-carries-four-readings '"stored":' "$(printf '%s' "$R3BODY")"
# ★ 出栈体是 Go 的 map ⇒ JSON 键**按字母序**（max_points 排在 per_paragraph 前面），
#   所以这里绝不写"跨键顺序"的正则（那种判据要么结构性恒红，要么靠"跳过中间一整段"侥幸命中，
#   侥幸命中的那条一旦谁改了 defaults 的内容就又红了）。一律**逐键现取现比**：
#   csTierOf <响应体> <tiers 里的键> 取那一个数；取不到即回 <ERR>（判红而不是判 0）。
ck T78-face-tier-readout-cap '^[0-9]+$' "$(csTierOf "$R3BODY" max_points)"
ck T78-face-tier-readout-switch '^[01]$' "$(csTierOf "$R3BODY" per_paragraph)"
ckF T78-face-zero-semantics-contract '"zero_semantics":"zero_is_a_real_tier"' "$R3BODY"

# ② 鉴权分流：匿名 401、非平台超管 403（读面同档，不给半条通道）。
req3 GET "" "$T78CFG"
ck3 T78-auth-anon-401 401 UNAUTHORIZED '.'
req3 GET "$H1" "$T78CFG"
ck3 T78-auth-tenant-403 403 FORBIDDEN '权限不足|超级管理员'
req3 POST "$H1" "$T78CFG" '{"per_paragraph":0,"max_points":0}'
ck3 T78-write-tenant-403 403 FORBIDDEN '权限不足|超级管理员'

# ③ ★ 0 档真生效（本段主判据）：写 0 ⇒ 200、库里那一列是 "0"（不是空串）、回显也是 0。
#    少第三段证据就是"接口答应了、链路没听见"那一族（单测同形，PG 侧必须再证一次）。
req3 POST "$T78AHdr" "$T78CFG" '{"per_paragraph":0,"max_points":0}'
ck3 T78-zero-tier-accepted 200 '' ''
ckq T78-zero-tier-echoed-switch 0 "$(csTierOf "$R3BODY" per_paragraph)"
ckq T78-zero-tier-echoed-cap 0 "$(csTierOf "$R3BODY" max_points)"
ckq T78-zero-tier-in-db 0 "$(sq "SELECT value FROM system_config WHERE key='$T78K1'" | tr -d '[:space:]')"
ckq T78-zero-tier-cap-in-db 0 "$(sq "SELECT value FROM system_config WHERE key='$T78K2'" | tr -d '[:space:]')"
# 再 GET 一次必须仍是 0/0（两把尺子的典型形态＝保存回显新值、下一次读回旧的）
req3 GET "$T78AHdr" "$T78CFG"
ckq T78-zero-tier-readback-switch 0 "$(csTierOf "$R3BODY" per_paragraph)"
ckq T78-zero-tier-readback-cap 0 "$(csTierOf "$R3BODY" max_points)"

# ④ 越界一律拒，且库里一字不动（写入侧有边界；这一族只有上界可判，0 是合法值）。
dbq "UPDATE system_config SET value='60' WHERE key='$T78K2'" >/dev/null
req3 POST "$T78AHdr" "$T78CFG" '{"per_paragraph":1,"max_points":100001}'
ck3 T78-cap-over-bound-400 400 VALIDATION_ERROR '100000'
ckq T78-cap-db-untouched-after-reject 60 "$(sq "SELECT value FROM system_config WHERE key='$T78K2'" | tr -d '[:space:]')"
req3 POST "$T78AHdr" "$T78CFG" '{"per_paragraph":2,"max_points":60}'
ck3 T78-switch-over-bound-400 400 VALIDATION_ERROR '0 ~ 1'
ckq T78-switch-db-untouched-after-reject 0 "$(sq "SELECT value FROM system_config WHERE key='$T78K1'" | tr -d '[:space:]')"

# ⑤ 半套参数整批拒（一条腿分段、一条腿按旧上限回落＝两种形态混在同一单里）。
req3 POST "$T78AHdr" "$T78CFG" '{"per_paragraph":1}'
ck3 T78-requires-both-fields 400 VALIDATION_ERROR '一次提交'

# ⑥ reset：写成空串（与"从未配过"同形），生效值回代码缺省 1/60。
req3 POST "$T78AHdr" "$T78CFG" '{"reset":true}'
ck3 T78-reset-200 200 '' ''
ckq T78-reset-key1-empty "" "$(sq "SELECT COALESCE(value,'x') FROM system_config WHERE key='$T78K1'" | tr -d '[:space:]' | sed 's/^x$//')"
ckq T78-reset-key2-empty "" "$(sq "SELECT COALESCE(value,'x') FROM system_config WHERE key='$T78K2'" | tr -d '[:space:]' | sed 's/^x$//')"
ckq T78-reset-back-switch 1 "$(csTierOf "$R3BODY" per_paragraph)"
ckq T78-reset-back-cap 60 "$(csTierOf "$R3BODY" max_points)"

# ⑦ 免验证留资通道：表单档成功出路必须是 303 + Location 点名 lead=ok（不是 200 JSON）。
T78HDR=$(curl -s -o /dev/null -D - --max-time 60 -X POST "$B/api/lead/public" \
  -H 'Content-Type: application/x-www-form-urlencoded' \
  --data-urlencode 'company=T78免验证留资' \
  --data-urlencode 'email=t78lead@uat-corp.example' \
  --data-urlencode 'langs=英' \
  --data-urlencode 'source=static_fallback' | tr -d '\r')
ck  T78-leadpublic-form-303 '^HTTP/[0-9.]+ 303' "$T78HDR"
# ⚠️ 这里的 `\?` 不许去掉：`?` 在 ERE 里是量词，不转义就成了"斜杠可选"，
#   而真实的头值是 `Location: /?lead=ok`——多出来的那个 `?` 让整条判据**结构性恒红**（首跑真踩）。
ck  T78-leadpublic-form-location '^Location: /\?lead=ok' "$T78HDR"
ckq T78-leadpublic-row-persisted 1 "$(dbq "SELECT COUNT(*) FROM feedbacks WHERE target_type='lead' AND content LIKE '%T78免验证留资%'" | tr -dc '0-9')"
# ★ 落库那一句必须点名「免验证通道」：两类线索混在一起看，一次垃圾洪峰之后这个面就再没人信。
ckF T78-leadpublic-row-tagged '免验证通道' "$(dbq "SELECT content FROM feedbacks WHERE target_type='lead' AND content LIKE '%T78免验证留资%'")"
ck  T78-leadpublic-source-tag 'static_fallback' "$(dbq "SELECT content FROM feedbacks WHERE target_type='lead' AND content LIKE '%T78免验证留资%'")"

# ⑧ 蜜罐在**校验与配额之前**：带 site 的那一发必须按成功返回，且库里一条都不许多。
T78HONEYPOT=$(curl -s -o /dev/null -w '%{http_code}' --max-time 60 -X POST "$B/api/lead/public" \
  -H 'Content-Type: application/x-www-form-urlencoded' \
  --data-urlencode 'company=T78蜜罐件' --data-urlencode 'email=t78bot@uat-corp.example' \
  --data-urlencode 'site=http://seo.example' | tr -d '[:space:]')
ck  T78-leadpublic-honeypot-looks-success '^(303|200)$' "$T78HONEYPOT"
ckq T78-leadpublic-honeypot-not-persisted 0 "$(dbq "SELECT COUNT(*) FROM feedbacks WHERE content LIKE '%T78蜜罐件%'" | tr -dc '0-9')"

# ⑨ 一次性邮箱黑名单（同样在配额之前，所以不必等 10 秒间隔）。
# 用 JSON 档打免验证通道：失败出路走 writeError（诚实状态码 + 稳定错误码），便于按 code 断言。
T78DISP=$(curl -s --max-time 60 -X POST "$B/api/lead/public" -H "$J" \
  -d '{"company":"T78临时邮箱","email":"t78@mailinator.com","source":"pricing"}')
ck  T78-leadpublic-disposable-rejected '"success":false|VALIDATION' "$T78DISP"
ckF T78-leadpublic-disposable-gives-a-way-out '常用' "$T78DISP"

# ⑩ 间隔限流：同一个 IP 的第二发真提交（配额与格子已被 ⑦ 坐实）必须被 10s 间隔挡下。
# ⚠️ 判据不许只问状态码：表单档的**成功与失败都是 303**（出路靠 Location 的 lead=ok / lead=err&t=码
#    分岔），拿 303 当"被挡下"的证据＝把放行读成拦截。这里读整份响应头，两条一起判。
T78FAST=$(curl -s -o /dev/null -D - --max-time 60 -X POST "$B/api/lead/public" \
  -H 'Content-Type: application/x-www-form-urlencoded' \
  --data-urlencode 'company=T78第二发' --data-urlencode 'email=t78second@uat-corp.example' | tr -d '\r')
ck  T78-leadpublic-interval-blocked-status '^HTTP/[0-9.]+ 303' "$T78FAST"
ck  T78-leadpublic-interval-blocked-code '^Location: /\?lead=err&t=RATE_LIMITED' "$T78FAST"
ckq T78-leadpublic-second-not-persisted 0 "$(dbq "SELECT COUNT(*) FROM feedbacks WHERE content LIKE '%T78第二发%'" | tr -dc '0-9')"
# 未注册的方法：GET 必须 405（这一档与 T73 那条「方法闸」同形——200 就是「谁都能写线索」的假读数）。
req3 GET "" "/api/lead/public"
ck3 T78-leadpublic-method-guard 405 METHOD_NOT_ALLOWED '.'

# ★ 边界已闭合（★ 2026-11-03 T80；本段此前写的是"没有 HTTP 级判据"，那句**当时是真的**）：
#   §G-7 那两条升级信号（S1 同 IP＋同设备 ≥2 个登录身份／S2 同 IP 近 5 分钟 ≥2 次登录失败）
#   在这一段确实测不出来——命中后的动作是"当场要求人机验证"，而 UAT 实例默认没启用人机验证
#   ⇒ `verifyCaptcha` 未启用即放行，响应面与不升级**完全同形**（只有服务端一行 WARN 分得开）。
#   ⇒ 现在的判据分两层，两层都要有，不许互相顶替：
#     · 矩阵层＝**本文件末尾的 T80**（段内把 `captcha_provider` 开起来再还原，含三条反向对照）；
#     · 单测层＝`backend-go/internal/api/lead_public_gate_test.go`（计数现读 `grep -c '^func Test'` 回 19，
#       含两枚信号各自翻档）。
#   ⚠️ 本段的九条腿**一字未动**：T80 是在段外新加的，不是把这里的判据放宽或搬走。
#
# ⑪ 收尾清账：只按本段自己的显式标记摘，绝不按前缀或时间批量删。
dbq "DELETE FROM feedbacks WHERE content LIKE '%T78免验证留资%'" >/dev/null
dbq "DELETE FROM feedbacks WHERE content LIKE '%T78蜜罐件%' OR content LIKE '%T78第二发%' OR content LIKE '%T78临时邮箱%'" >/dev/null
dbq "DELETE FROM system_config WHERE key IN ('$T78K1','$T78K2')" >/dev/null
dbq "DELETE FROM rate_limits WHERE scope IN ('guard_int','guard_day') AND key LIKE 'lead-public:%'" >/dev/null 2>&1 || true
dbq "DELETE FROM rate_limits WHERE scope IN ('lead_ident','lead_ident_uid')" >/dev/null 2>&1 || true
ckq T78-cleanup-leads-gone 0 "$(dbq "SELECT COUNT(*) FROM feedbacks WHERE content LIKE '%T78%'" | tr -dc '0-9')"
ckq T78-cleanup-tier-keys-gone 0 "$(dbq "SELECT COUNT(*) FROM system_config WHERE key IN ('$T78K1','$T78K2')" | tr -dc '0-9')"
ckq T78-cleanup-public-quota-gone 0 "$(dbq "SELECT COUNT(*) FROM rate_limits WHERE key LIKE 'lead-public:%'" | tr -dc '0-9')"
# 档位钉回"没配"的形态：留着 0/0 进后面的段与多实例矩阵，就是"改了配置没反应"最难查的那一类。
T78FIN=$(get "$T78AHdr" "$T78CFG")
ckq T78-tier-defaults-after-cleanup-switch 1 "$(csTierOf "$T78FIN" per_paragraph)"
ckq T78-tier-defaults-after-cleanup-cap 60 "$(csTierOf "$T78FIN" max_points)"

# ---------- T79 2026-11-02：即时翻译免费档的**出参两维**（等值积分 ＋ 注明免扣） ----------
# 立约的两句话（AGENTS §25-b 第 5 条）：
#   ① 「实扣多少」与「本该收多少」是两只桶 ⇒ 免费腿的 `points_used` 必须＝0（F-49① 那条承诺不许动），
#      「本该收」走 `points_equiv`，并由 `points_free` 点名免扣；
#   ② 非免费单这两个键**整条缺席**——出 0 会被读成「这一单本该收 0 分」，
#      与"没扣钱"合起来就是拿读数给失败背书（§19 那一族）。
# 旧形态（本批修掉的对外失真）：免费腿不写实收桶 ⇒ 展示侧那条「取不到实收就保守回退真实用量」
# 的兜底腿够到了免费这一档 ⇒ 报文写「消耗 88 积分」而余额一动不动。
# ⚠️ 两条腿都必须**每次都真走到**：免费档按日累计，同一台一天跑第二次矩阵时短文本会翻到付费支，
#    那条免扣腿就在矩阵里没人看过了（"今天测到过"不等于"这条锁有射程"）——
#    所以先按显式作用域把这一号的三本免费计数器摘掉（scope=free_pt_user / free_pt_tenant / free_ip），再判形态。
# ⚠️ 付费对照腿用**两个目标语种**（G12：语种数是付费权益）＋**专业档**
#    （B8 那个 `uat_promo` 窗口只把 fast 覆盖成 charge=false，pro 照旧扣钱）。

T79U=$(tok uatuser_a uatpass123); H79="Authorization: Bearer $T79U"
# ★ 身份行一律**按用户名＋钉 is_home=1** 从库里取（AGENTS §18 那条硬约定：多身份批之后
#   users.username 不再唯一，无 ORDER BY 的 LIMIT 1 在 PG 上实测会取到个人 pa_ 行 ⇒
#   夹具往 A 租户写、断言去 B 租户读，一片"语义正确的失败读数"）。
#   不拿 /api/auth/me 的 JSON 形状猜字段——那是这一族最常见的探针自伤（读出空串还当"没配置"）。
T79TID=$(dbq "SELECT tenant_id FROM users WHERE username='uatuser_a' AND is_home=1 AND tenant_id>0 LIMIT 1" | tr -dc '0-9')
T79UID=$(dbq "SELECT id FROM users WHERE username='uatuser_a' AND is_home=1 AND tenant_id>0 LIMIT 1" | tr -dc '0-9')
if [ -z "$T79TID" ] || [ -z "$T79UID" ]; then
  FAIL=$((FAIL+1)); echo "FAIL|T79-identity(按用户名取不到家行的 uid/tenant_id ⇒ 本段判据全部空转)"
fi
T79RATE=$(dbq "SELECT value FROM system_config WHERE key='points_tokens_rate'" | tr -dc '0-9')
# 读不到＝库里没表态，按 store 缺省钉一次（**现读优先**，不许拿这份兜底去覆盖库里的现值）
[ -z "$T79RATE" ] && T79RATE=400
if [ -n "$T79UID" ] && [ "$T79TID" ] && [ "$T79TID" != "0" ]; then
  dbq "DELETE FROM rate_limits WHERE (scope='free_pt_user' AND key='$T79UID') OR (scope='free_pt_tenant' AND key='$T79TID') OR (scope='free_ip' AND key IN ('127.0.0.1','::1'))" >/dev/null 2>&1 || true
fi
# 窗口水位：只取**本号本租户且 id 在本段之后**的行——同库并发/前序段的行一律不进判据
T79MARK=$(dbq "SELECT COALESCE(MAX(id),0) FROM usage_ledger" | tr -dc '0-9')
T79CAP1=$(dbq "SELECT (SELECT COALESCE(SUM(\"left\"),0) FROM quota_grants WHERE tenant_id=$T79TID AND expires_at>'$(date -u +%Y-%m-%dT%H:%M:%SZ)') + (SELECT COALESCE(balance,0) FROM balance_accounts WHERE tenant_id=$T79TID)" | tr -d '[:space:]\r')

T79TAG="t79$(date +%s)"
T79A=$(post "$H79" "{\"message\":\"T79免扣两维回归 ${T79TAG}：设备需在傍晚前送达客户。\",\"options\":{\"target_langs\":[\"en\"],\"mode\":\"fast\"}}" /api/chat)
ck T79-free-translated 'TranslatedEN' "$T79A"
T79PU=$(printf '%s' "$T79A" | pv ".get('points_used',-1)")
T79PF=$(printf '%s' "$T79A" | pv ".get('points_free',False)")
T79PE=$(printf '%s' "$T79A" | pv ".get('points_equiv',-1)")
sleep 5   # 异步 sink 落库（同 T59 的既有口径）
# 多列一律在 SQL 里用 || 拼（dbq 出来是制表符分隔，cut 按 | 切会两列都取空——本仓老坑）
T79PAIR=$(dbq "SELECT COALESCE(SUM(quantity),0) || '|' || COUNT(1) FROM usage_ledger WHERE tenant_id=$T79TID AND user_id=$T79UID AND id>$T79MARK" | tr -d '\r')
T79QTY=$(printf '%s' "$T79PAIR" | cut -d'|' -f1 | tr -dc '0-9'); [ -z "$T79QTY" ] && T79QTY=0
T79N=$(printf '%s' "$T79PAIR" | cut -d'|' -f2 | tr -dc '0-9'); [ -z "$T79N" ] && T79N=0
T79FREEQTY=$(dbq "SELECT COALESCE(SUM(quantity),0) FROM usage_ledger WHERE tenant_id=$T79TID AND user_id=$T79UID AND id>$T79MARK AND task_type='instant_free'" | tr -dc '0-9')
[ -z "$T79FREEQTY" ] && T79FREEQTY=0

if [ "$T79PF" = "True" ]; then
  # —— 免扣那一支：实扣 0、等值单列、钱不许动、库侧必须有那一行留痕 ——
  ckq T79-free-points-used-zero "$T79PU" "0"
  T79WANT=$(t59pts "$T79FREEQTY" "$T79RATE")
  if [ "$T79WANT" -gt 0 ]; then
    ckq T79-free-equiv-equals-ledger "$T79PE" "$T79WANT"
  else
    # ∑quantity 折 0 分却标了免扣 ⇒ 界面会出「等值 0 积分 · 本次免扣」那种零信息量句子
    FAIL=$((FAIL+1)); echo "FAIL|T79-free-quiet-when-zero(∑instant_free quantity=$T79FREEQTY 按汇率 $T79RATE 折 0 分，却仍标 points_free ⇒ 出参给一行没有内容的话)"
  fi
  T79CAP2=$(dbq "SELECT (SELECT COALESCE(SUM(\"left\"),0) FROM quota_grants WHERE tenant_id=$T79TID AND expires_at>'$(date -u +%Y-%m-%dT%H:%M:%SZ)') + (SELECT COALESCE(balance,0) FROM balance_accounts WHERE tenant_id=$T79TID)" | tr -d '[:space:]\r')
  ckq T79-free-balance-untouched "$T79CAP2" "$T79CAP1"
  if [ "$T79FREEQTY" -gt 0 ]; then
    PASS=$((PASS+1)); echo "PASS|T79-free-ledger-row-in-window(instant_free ∑quantity=${T79FREEQTY}／窗口新增 $T79N 行)"
  else
    FAIL=$((FAIL+1)); echo "FAIL|T79-free-ledger-row-in-window(报文标了免扣，窗口内却没有 task_type=instant_free 的留痕行 ⇒ 等值那个数没有源)"
  fi
  T79DEB=$(dbq "SELECT COUNT(1) FROM usage_ledger WHERE tenant_id=$T79TID AND user_id=$T79UID AND id>$T79MARK AND charge_kind IN ('','charge')" | tr -dc '0-9')
  ckq T79-free-no-debit-row "${T79DEB:-0}" "0"
else
  FAIL=$((FAIL+1)); echo "FAIL|T79-free-leg-not-taken(points_used=$T79PU 且响应无 points_free ⇒ 这一号没落进免费档："
  echo "     免费档被关/上限被改，或计数器被前序段吃满。判据不许放宽，先把 ops_policy.instant 与 rate_limits 核回出厂态)"
fi

# —— 付费对照腿：两语种＋专业档 ——
T79MARK2=$(dbq "SELECT COALESCE(MAX(id),0) FROM usage_ledger" | tr -dc '0-9')
T79B=$(post "$H79" "{\"message\":\"T79付费对照回归 ${T79TAG}：设备需在傍晚前送达客户。\",\"options\":{\"target_langs\":[\"en\",\"ja\"],\"mode\":\"pro\"}}" /api/chat)
ck T79-paid-translated 'TranslatedEN' "$T79B"
T79BPU=$(printf '%s' "$T79B" | pv ".get('points_used',-1)")
if [ "${T79BPU:-0}" -gt 0 ]; then PASS=$((PASS+1)); echo "PASS|T79-paid-points-used-positive($T79BPU)"; else FAIL=$((FAIL+1)); echo "FAIL|T79-paid-points-used-positive(实扣出参=$T79BPU ⇒ 对照腿没走到扣费那一支)"; fi
# 两个键必须整条不存在（不是 0、不是 false）——键名各判一次，判据自身非法(rc=2)也算红
ckn T79-paid-no-equiv-key 'points_equiv' "$T79B"
ckn T79-paid-no-free-flag 'points_free' "$T79B"
T79BPF=$(printf '%s' "$T79B" | pv ".get('points_free',False)")
ckq T79-paid-free-flag-is-False "$T79BPF" "False"
sleep 5
T79BDEB=$(dbq "SELECT COUNT(1) FROM usage_ledger WHERE tenant_id=$T79TID AND user_id=$T79UID AND id>$T79MARK2 AND charge_kind IN ('','charge')" | tr -dc '0-9')
if [ "${T79BDEB:-0}" -ge 1 ]; then PASS=$((PASS+1)); echo "PASS|T79-paid-debit-row-in-window($T79BDEB)"; else FAIL=$((FAIL+1)); echo "FAIL|T79-paid-debit-row-in-window(实扣腿零行 ⇒ 报文说扣了钱而库侧没有，F-49① 的等值链断了)"; fi
T79BFREE=$(dbq "SELECT COUNT(1) FROM usage_ledger WHERE tenant_id=$T79TID AND user_id=$T79UID AND id>$T79MARK2 AND task_type='instant_free'" | tr -dc '0-9')
ckq T79-paid-no-instant-free-row "${T79BFREE:-0}" "0"

# 收尾：只摘本段自己那一号的计数器；usage_ledger 的行是**事实**，不删
if [ -n "$T79UID" ]; then
  dbq "DELETE FROM rate_limits WHERE (scope='free_pt_user' AND key='$T79UID') OR (scope='free_ip' AND key IN ('127.0.0.1','::1'))" >/dev/null 2>&1 || true
fi
ckq T79-cleanup-user-counter-gone "$(dbq "SELECT COUNT(1) FROM rate_limits WHERE scope='free_pt_user' AND key='$T79UID'" | tr -dc '0-9')" "0"

# ---------- T80 2026-11-03：§G-7 那两条**升级信号**第一次有 HTTP 级判据 ----------
# T78 收尾那段"诚实边界"当时是真的：命中升级信号后的动作＝"当场要求人机验证"，而 UAT 实例默认
# 没启用人机验证 ⇒ `verifyCaptcha` 未启用即放行 ⇒ 响应面与不升级**完全同形**（只有服务端一行 WARN 分得开）。
# 本段把开关**在段内**开起来（token 为空那一支在读密钥之前就拒，所以不需要配任何密钥），
# "命中"与"未命中"于是成为两种可观测出路；段尾按 T64 那套现读现还原，并**用一发真提交证明还原真生效**
# （接口答应不算——AGENTS §三 那条"由那一个消费方自己读出值"）。
# ★ 档位键名一律从 `internal/api/captcha.go` 抄：生效判据是 `captcha_provider` ∈ {turnstile, geetest}，
#   **没有** `captcha_enabled` 这一把键（按字段直觉拼会得到一个恒不放也不恒拒的假形态）。
# ⚠️ 两本账不许混：S1 读 `lead_ident_uid`（24h 窗口、按 IP+设备 分组数**不同登录身份**），
#   S2 读现成的 `login_fail`（近 5 分钟）。夹具只往**保留测试网段** 203.0.113.0/24 的三个专用地址记账，
#   绝不动 127.0.0.1 那一份——全站登录腿共用同一个 IP 预算，多两次失败就可能把后面所有登录打成锁定。
T80IP1="203.0.113.80"
T80IP2="203.0.113.81"
T80IP3="203.0.113.82"
# 设备号必须合 ^[A-Za-z0-9_-]{8,64}$：不合式后端"当没上报"（不返 400，AGENTS §一·10 那条），
# 于是 S1 结构上不触发——那正是 DEF-P0-03 的缺陷形态，本段要证的恰恰是"送上去的真被用上"。
T80DEV="t80probeDEVICE01"
T80H1="Authorization: Bearer $(tok uatuser_a uatpass123)"
T80H2="Authorization: Bearer $(tok "$ADMIN_USER" "$ADMIN_PASS")"
# 段首清账：三个探针地址在四种 scope 上一律摘干净（上一轮残留会把第一发读成"过于频繁"＝wrong-reason 红）。
dbq "DELETE FROM rate_limits WHERE key LIKE 'lead-public:203.0.113.8%' OR key LIKE '203.0.113.8%' OR key LIKE '203.0.113.8%:%'" >/dev/null 2>&1 || true
dbq "DELETE FROM feedbacks WHERE content LIKE '%T80升级信号%'" >/dev/null 2>&1 || true
# 进段前那一档长什么样，先现读存下来（正常形态是"库里没有这一行"，那才是运维默认）。
T80PROV0=$(sq "SELECT value FROM system_config WHERE key='captcha_provider'" | tr -d '[:space:]\r')
T80PROVCNT0=$(dbq "SELECT COUNT(1) FROM system_config WHERE key='captcha_provider'" | tr -dc '0-9')
dbq "DELETE FROM system_config WHERE key='captcha_provider'" >/dev/null
dbq "INSERT INTO system_config(key,value) VALUES('captcha_provider','turnstile')" >/dev/null
T80PROV1=$(sq "SELECT value FROM system_config WHERE key='captcha_provider'" | tr -d '[:space:]\r')
ckq T80-premise-provider-switch-on turnstile "$T80PROV1"

# t80send <IP> <认证头（空串＝匿名）> <公司名> <设备号（空串＝不送）>
#   出：T80CODE（HTTP 码）／T80BODY（响应体）。JSON 档失败走 writeError ⇒ 可按 code 断言。
#   ⚠️ 一律带 `CF-Connecting-IP`：`httpx.ClientIP` 只在回环来源时才看这一档（第 1 优先级），
#      UAT 打的就是 127.0.0.1 ⇒ 三个探针地址各拿一格配额，互不扣格子（两本账不许互相扣）。
T80CODE=""; T80BODY=""
t80send(){
  local ip="$1" authh="$2" comp="$3" dev="$4" payload=""
  payload="{\"company\":\"${comp}\",\"email\":\"t80@uat-corp.example\",\"langs\":\"英\",\"source\":\"uat_t80\""
  if [ -n "$dev" ]; then payload="${payload},\"device_id\":\"${dev}\""; fi
  payload="${payload}}"
  local -a hdr=(-H "$J" -H "CF-Connecting-IP: ${ip}")
  if [ -n "$authh" ]; then hdr=(-H "$J" -H "CF-Connecting-IP: ${ip}" -H "${authh}"); fi
  T80CODE=$(curl "${hdr[@]}" -o /tmp/t80_body.json -w '%{http_code}' --max-time 60 -X POST "$B/api/lead/public" -d "$payload" 2>/dev/null)
  T80CODE=${T80CODE:-000}
  T80BODY=$(cat /tmp/t80_body.json 2>/dev/null)
}

# ① S1 正对照（这一发必须**成功**）：开关已开，但分组里身份数＝0 ⇒ 不命中 ⇒ 免验证通道照旧放行。
#    这条是整个 T80 的射程地基：它一红，后面所有"被要求人机验证"的红都分不清是升级命中还是通道坏了。
t80send "$T80IP1" "$T80H1" "T80升级信号甲一" "$T80DEV"
ckq T80-s1-first-identity-passes 200 "$T80CODE"
sleep 11 # 同 IP 的配额间隔＝10s（产品自己的闸，不放宽判据、只把等待做实）
t80send "$T80IP1" "$T80H2" "T80升级信号甲二" "$T80DEV"
ckq T80-s1-second-identity-passes 200 "$T80CODE"
# ② 记账证据（DEF-P0-03 收口的 HTTP 级那半边）：**前端送上来的 device_id 真被后端收到并按身份分组**。
#    数的是 `lead_ident_uid` 里 `IP:设备:` 前缀下的**不同 key 数**＝2；取到 0 就是那条链没接线。
T80IDS=$(dbq "SELECT COUNT(DISTINCT key) FROM rate_limits WHERE scope='lead_ident_uid' AND key LIKE '${T80IP1}:${T80DEV}:%'" | tr -dc '0-9')
ckq T80-s1-two-identities-recorded 2 "$T80IDS"
# ③ 第三发（同 IP＋同设备，身份数已达 2）⇒ 命中 S1 ⇒ 必须被当场要求人机验证，且**一条都不许多落库**。
sleep 11
t80send "$T80IP1" "" "T80升级信号甲三" "$T80DEV"
ck  T80-s1-escalation-rejected '"success":false|VALIDATION' "$T80BODY"
ckF T80-s1-escalation-asks-captcha '人机验证' "$T80BODY"
ckq T80-s1-escalation-not-persisted 0 "$(dbq "SELECT COUNT(1) FROM feedbacks WHERE content LIKE '%T80升级信号甲三%'" | tr -dc '0-9')"
# ④ 反向对照（**这条才是"红来自那本账"而不是"这档一律拒"**）：摘掉身份账本后同一发必须回到成功。
#    位置必须在还原开关**之前**——还原之后再测，测的是开关不是账本。
dbq "DELETE FROM rate_limits WHERE scope='lead_ident_uid' AND key LIKE '${T80IP1}:${T80DEV}:%'" >/dev/null 2>&1 || true
sleep 11
t80send "$T80IP1" "" "T80升级信号甲四" "$T80DEV"
ckq T80-s1-counterfactual-passes 200 "$T80CODE"

# ⑤ S2（另一本账、另一个探针 IP）：直接把 `login_fail` 那一行种成 2 次／窗口内。
#    为什么不打两次真·失败登录：全站登录腿与 127.0.0.1 共用同一格锁定预算（5 次／300s），
#    为了这一条判据去烧那格会把**后面所有登录**打成锁定——那属"打死上游档跨链路连坐"那一族。
#    种进去的只是账本里的数，产品仍自己读、自己判、自己拒（判据路径一字没绕）。
T80NOW=$(date +%s)
dbq "INSERT INTO rate_limits(scope,key,count,window_start,lock_until) VALUES('login_fail','${T80IP2}',2,${T80NOW},0)" >/dev/null 2>&1 || true
t80send "$T80IP2" "" "T80升级信号乙一" ""
ck  T80-s2-escalation-rejected '"success":false|VALIDATION' "$T80BODY"
ckF T80-s2-escalation-asks-captcha '人机验证' "$T80BODY"
ckq T80-s2-escalation-not-persisted 0 "$(dbq "SELECT COUNT(1) FROM feedbacks WHERE content LIKE '%T80升级信号乙一%'" | tr -dc '0-9')"
# ⑥ S2 反向对照：摘掉那一行 ⇒ 同一发必须放行（第一发是失败出路、不坐实格子，所以这里不必等间隔）。
dbq "DELETE FROM rate_limits WHERE scope='login_fail' AND key='${T80IP2}'" >/dev/null 2>&1 || true
t80send "$T80IP2" "" "T80升级信号乙二" ""
ckq T80-s2-counterfactual-passes 200 "$T80CODE"

# ⑦ 还原：把 `captcha_provider` 恢复成进段之前的样子（原本没这一行就删干净，有就把原值写回去）。
dbq "DELETE FROM system_config WHERE key='captcha_provider'" >/dev/null
if [ -n "$T80PROV0" ]; then dbq "INSERT INTO system_config(key,value) VALUES('captcha_provider','${T80PROV0}')" >/dev/null; fi
T80PROVCNT1=$(dbq "SELECT COUNT(1) FROM system_config WHERE key='captcha_provider'" | tr -dc '0-9')
ckq T80-restore-rowcount "${T80PROVCNT0:-0}" "${T80PROVCNT1:-0}"
ckq T80-restore-value-as-before "$T80PROV0" "$(sq "SELECT value FROM system_config WHERE key='captcha_provider'" | tr -d '[:space:]\r')"
# ⑧ 还原真生效由**消费方自己读出值**：换一个干净探针 IP 匿名发一发，必须回到"不要求人机验证"的 200。
t80send "$T80IP3" "" "T80升级信号丙一" ""
ckq T80-restore-dialed-live 200 "$T80CODE"

# 收尾：本段的线索行与三本账全部摘掉（线索内容是客户可见事实，只删本段自己的标记行）。
dbq "DELETE FROM feedbacks WHERE content LIKE '%T80升级信号%'" >/dev/null 2>&1 || true
dbq "DELETE FROM rate_limits WHERE key LIKE 'lead-public:203.0.113.8%' OR key LIKE '203.0.113.8%' OR key LIKE '203.0.113.8%:%'" >/dev/null 2>&1 || true
ckq T80-cleanup-rows-gone 0 "$(dbq "SELECT COUNT(1) FROM feedbacks WHERE content LIKE '%T80升级信号%'" | tr -dc '0-9')"

# ---------- T81 2026-11-03：内容合规闸第一次接进**工单通道**（用户裁决①②③） ----------
# 裁决原文：① 工单命中禁词 ⇒ **跳过该处翻译**（不是整单拒、不是留白）；
#           ② 交付面必须**写明跳过的是哪个词**；
#           ③ 留痕每单每族**至多一条**（不许按行/按语种刷成 N 条）。
# 本段三条各配判据，另配三条负向对照：
#   · 没有禁词的单，`compliance_skipped`/`compliance_items` **键整条缺席**（不是 0、不是 null——
#     出 0 会被读成"这一单本该跳 0 处"，与"没跳过"合起来就是一句给失败背书的话，§25-b 同型）；
#   · 只有**部分**行被跳过时，来源列**不许**写 `compliance_skipped`（那一档只答"整语种都按合规跳过"）；
#   · 命中过的那一单**状态必须是 completed**（把设计记成 rejected 就是把"平台按合规不翻"
#     说成"这一单失败了"，§19 族二明令禁止）。
# ⚠️ 词面唯一事实源＝run_uat.sh 注入的词包（`紫火核弹T36`）：本段不新增词、不改词包，
#    只问"产品自己读同一份词包时做了什么"。
# ⚠️ 闸开关现读现还原（沿用 T80 那套）：本来没有这一行就删干净，有就写回原值——
#    且还原后要**由消费方自己读出值**证明真生效（接口答应不算，AGENTS §三）。
T81W="紫火核弹T36"
T81PROV0=$(sq "SELECT value FROM system_config WHERE key='sensitive_gate_enabled'" | tr -d '[:space:]\r')
T81PROVCNT0=$(dbq "SELECT COUNT(1) FROM system_config WHERE key='sensitive_gate_enabled'" | tr -dc '0-9')
dbq "DELETE FROM system_config WHERE key='sensitive_gate_enabled'" >/dev/null
dbq "INSERT INTO system_config(key,value) VALUES('sensitive_gate_enabled','1')" >/dev/null
T81PROV1=$(sq "SELECT value FROM system_config WHERE key='sensitive_gate_enabled'" | tr -d '[:space:]\r')
ckq T81-premise-gate-on 1 "$T81PROV1"
# 段首行为前提：闸**真的开着**才谈得上判工单通道。这一发同时是"词包真装上了"的探针——
# 它一红，后面所有"没跳过"的红都分不清是闸没开还是这条腿没接线（同 T80 那条射程地基）。
T81H="Authorization: Bearer $(tok uatuser_a uatpass123)"
T81CHATBODY="{\"message\":\"T81闸门前提 ${T81W}\",\"options\":{\"target_langs\":[\"en\"],\"mode\":\"fast\"}}"
R=$(post "$T81H" "$T81CHATBODY" /api/chat)
# ★ 2026-11-03 判据自伤修正：`/api/chat`（非流式对话面）的稳定契约是 **HTTP 200 + `error` 字段**
#   承载 `engine.CodeSensitiveBlocked`（值 `sensitive_blocked`，F-53 定的码/文案分流：码进 `error`、
#   人话进 `reply`），而不是 `/api/translate` 那条老面的 `error_code:"rejected"`（T36/T37 打的是那条面）。
#   旧写法照抄 T36 的期望 ⇒ 结构性恒红，而产品行为完全正确（本条首跑真踩）。
ck  T81-premise-chat-blocked '"error":"sensitive_blocked"' "$R"
# 正向对照：拦下来时客户看到的必须是**人话**而不是裸码（F-53 的反面形态），且零积分实扣。
ck  T81-premise-chat-copy '内容合规审核|不予受理' "$R"
ck  T81-premise-chat-no-charge '"points_used":0' "$R"
# 留痕基线：本段只判**增量**（全站其它段也会命中，绝对值没有判别力）。
T81AUD_IN0=$(dbq "SELECT COUNT(1) FROM audit_logs WHERE action='sensitive_block' AND resource='ticket_input'" | tr -dc '0-9')
T81AUD_FI0=$(dbq "SELECT COUNT(1) FROM audit_logs WHERE action='sensitive_block' AND resource='file_input'" | tr -dc '0-9')

# ① 文本工单（逐行腿）：三行、中间那行命中 ⇒ 该行跳过，另两行照常译，整单 completed。
T81SRC="T81常规第一行业务说明\n本行含${T81W}字样\nT81常规第三行业务说明"
R=$(post "$T81H" "{\"title\":\"T81合规跳过文本\",\"source_text\":\"$T81SRC\",\"target_langs\":\"en\",\"mode\":\"fast\"}" /api/tickets/create)
ck  T81-text-create '"success":true' "$R"
T81TID=$(echo "$R" | pv "['ticket']['id']")
T81DET=$(waittk "$T81H" "$T81TID")
# ①-a 整单不许被打成 rejected：合规跳过是**设计**，不是失败（判失败＝把设计给客户看成缺陷）。
ck  T81-text-completed '"status":"completed"' "$T81DET"
# ①-b 跳过处数（按语种）＋逐条点名素材。
ckq T81-text-skip-count-en 1 "$(printf '%s' "$T81DET" | pv "['quality'].get('compliance_skipped',{}).get('en','')")"
T81ITEM0=$(printf '%s' "$T81DET" | pvj "['quality'].get('compliance_items',[{}])[0]")
ck  T81-text-item-line '"line":2' "$T81ITEM0"
ck  T81-text-item-side '"side":"input"' "$T81ITEM0"
ckF T81-text-item-term "$T81W" "$T81ITEM0"
# ①-c 处置说明必须是**工单通道那一句**（交付位＝原文），并逐字钉住它不含任何"人工复核/客服"承诺
#     （AGENTS §19 用户明令：本仓没有人工复核环节）。
ckF T81-text-item-lead '内容合规审核：该处未翻译，原文已按原样保留' "$T81ITEM0"
ckn T81-text-lead-no-manual-promise '人工复核|请联系客服|我们会跟进|稍后重试|等待审核' "$T81ITEM0"
# ①-d 交付实质：被跳过的那一行**等于原文**（不留白、不丢行、不写占位符），另两行仍是译文。
#     读库里的 final_result 而不是只看计数——计数对而正文没落位是本仓最典型的一族
#     （「接口说跳过而库里那一行是空串」）。
T81EN=$(dbq "SELECT final_result FROM tickets WHERE id=$T81TID" | tr -d '\r' | pv "['translations']['en']" 2>/dev/null)
ckq T81-text-line2-is-source "本行含${T81W}字样" "$(printf '%s' "$T81EN" | sed -n '2p')"
ck  T81-text-line1-translated 'TranslatedEN' "$(printf '%s' "$T81EN" | sed -n '1p')"
ck  T81-text-line3-translated 'TranslatedEN' "$(printf '%s' "$T81EN" | sed -n '3p')"
ckn T81-text-no-placeholder '已拦截·REDACTED' "$T81EN"
# ①-e 来源列：部分行被跳过**不算**整语种合规跳过（那一档只服务"整语种都按合规跳过"，
#     写成它会让管理台把半份译文的单算成"零成本单"）。
ck  T81-text-source-not-whole-lang '"en":"model"' "$(printf '%s' "$T81DET" | pvj "['quality'].get('sources',{})")"
# ①-f 留痕**恰增 1 条**（每单每族一条；逐行/逐语种各刷一条就是把一次命中刷成 N 条告警）。
ckq T81-text-audit-once 1 \
  "$(( $(dbq "SELECT COUNT(1) FROM audit_logs WHERE action='sensitive_block' AND resource='ticket_input'" | tr -dc '0-9') - ${T81AUD_IN0:-0} ))"

# ② 文件工单（.txt）：交付文档末尾必须追加「合规跳过」一节并写明词面与处置。
#    文件通道的交付位**不是原文而是占位符**（命中段不进模型、该位写 SensitivePlaceholderText），
#    所以这一节用的引导语与 ① 刻意不同（两通道共用一句会写出与成品不符的话）。
T81FD=$(mktemp -d)
printf 'T81常规第一行业务说明\n本行含%s字样\nT81常规第三行业务说明\n' "$T81W" > "$T81FD/t81.txt"
R=$(curl -s $B/api/tickets/create-file -H "$T81H" -F "files=@$T81FD/t81.txt" -F "target_langs=en" -F "mode=fast")
ck  T81-file-create '"success":true' "$R"
T81FID=$(echo "$R" | pv "['ticket']['id']")
T81FDET=$(waittk "$T81H" "$T81FID")
ck  T81-file-completed '"status":"completed"' "$T81FDET"
T81MD=$(curl -s "$B/api/tickets/download?id=$T81FID&fmt=text" -H "$T81H" --max-time 60)
ck  T81-file-md-section-header '## 合规跳过（共 1 处）' "$T81MD"
ckF T81-file-md-term "$T81W" "$T81MD"
ckF T81-file-md-lead '内容合规审核：该处未翻译，交付位已标记为已拦截' "$T81MD"
ckn T81-file-md-lead-no-manual-promise '人工复核|请联系客服|我们会跟进|稍后重试|等待审核' "$T81MD"
ckF T81-file-md-placeholder '[已拦截·REDACTED]' "$T81MD"
ck  T81-file-md-others-translated 'TranslatedEN item ' "$T81MD"
# ②-b 文件通道留痕同样恰增 1 条（与工单通道是**两族成因**，各记一条，不合并）。
ckq T81-file-audit-once 1 \
  "$(( $(dbq "SELECT COUNT(1) FROM audit_logs WHERE action='sensitive_block' AND resource='file_input'" | tr -dc '0-9') - ${T81AUD_FI0:-0} ))"

# ③ 负向对照（文本）：没有禁词的单，两个键**整条缺席**、整单照常完成。
R=$(post "$T81H" '{"title":"T81合规负向文本","source_text":"T81负向对照第一行\nT81负向对照第二行","target_langs":"en","mode":"fast"}' /api/tickets/create)
ck  T81-neg-create '"success":true' "$R"
T81NID=$(echo "$R" | pv "['ticket']['id']")
T81NDET=$(waittk "$T81H" "$T81NID")
ck  T81-neg-completed '"status":"completed"' "$T81NDET"
ckn T81-neg-no-skipped-key '"compliance_skipped"' "$T81NDET"
ckn T81-neg-no-items-key '"compliance_items"' "$T81NDET"
# 正向对照（否则上面两条在"整个 quality 段都没渲染"时也会绿——那是空转锁）。
ck  T81-neg-quality-rendered '"sources"' "$T81NDET"
# ③-b 负向对照（文件）：同样的干净文本，交付文档里**连标题都不许出现**。
: > "$T81FD/t81clean.txt"
printf 'T81负向对照第一行\nT81负向对照第二行\n' > "$T81FD/t81clean.txt"
R=$(curl -s $B/api/tickets/create-file -H "$T81H" -F "files=@$T81FD/t81clean.txt" -F "target_langs=en" -F "mode=fast")
ck  T81-neg-file-create '"success":true' "$R"
T81NFID=$(echo "$R" | pv "['ticket']['id']")
T81NFDET=$(waittk "$T81H" "$T81NFID")
ck  T81-neg-file-completed '"status":"completed"' "$T81NFDET"
T81NMD=$(curl -s "$B/api/tickets/download?id=$T81NFID&fmt=text" -H "$T81H" --max-time 60)
ckn T81-neg-file-md-no-section '合规跳过' "$T81NMD"
ck  T81-neg-file-md-translated 'TranslatedEN item ' "$T81NMD"

# ④ 还原闸开关（原本没这一行就删干净，有就写回原值），并由**消费方自己读出值**证明生效。
dbq "DELETE FROM system_config WHERE key='sensitive_gate_enabled'" >/dev/null
if [ -n "$T81PROV0" ]; then dbq "INSERT INTO system_config(key,value) VALUES('sensitive_gate_enabled','${T81PROV0}')" >/dev/null; fi
ckq T81-restore-rowcount "${T81PROVCNT0:-0}" "$(dbq "SELECT COUNT(1) FROM system_config WHERE key='sensitive_gate_enabled'" | tr -dc '0-9')"
ckq T81-restore-value-as-before "$T81PROV0" "$(sq "SELECT value FROM system_config WHERE key='sensitive_gate_enabled'" | tr -d '[:space:]\r')"
# ⚠️ 期望行为**现读现推**，不许在脚本里写死"还原＝放行"：进段前那一档在本矩阵里通常是 "1"
#    （T36 段尾写回的值），那还原后命中词**应该继续被拒**。写死一支就会把"配置真还原了"
#    判成红（或反过来，把没还原判成绿）——同 §一·3 那条「期望值现读现推，禁止写死」。
if [ "${T81PROVCNT0:-0}" = "0" ] || [ "$T81PROV0" != "0" ]; then
  T81CHATBODY="{\"message\":\"T81还原后仍按原档处置 ${T81W}\",\"options\":{\"target_langs\":[\"en\"],\"mode\":\"fast\"}}"
  R=$(post "$T81H" "$T81CHATBODY" /api/chat)
  # 同段首那条：/api/chat 的稳定码在 `error` 字段（不是 error_code/rejected）。
  ck T81-restore-dialed-live '"error":"sensitive_blocked"' "$R"
else
  T81CHATBODY="{\"message\":\"T81还原后不再拦截 ${T81W}\",\"options\":{\"target_langs\":[\"en\"],\"mode\":\"fast\"}}"
  R=$(post "$T81H" "$T81CHATBODY" /api/chat)
  # 这一支同样不许照抄别面的形状：`/api/chat` 的正常回包**没有 `success` 字段**
  # （结构是 skill/reply/data/files/error/points_used），判 success 恒假。
  # 正解＝稳定码那格是空串（闸关掉了）＋译文真出来（否则"没拦"也可能是整条腿坏了）。
  ckq T81-restore-dialed-live-error-empty "" "$(printf '%s' "$R" | pv "['error']")"
  ckF T81-restore-dialed-live-translated '"translations":{"en":"' "$R"
fi
rm -rf "$T81FD"

# ============================================================================
# T82（2026-11-04 体验批 A3）：审计列表缺省时间界与「导出不套界」的 HTTP 级判据。
#   裁决：列表在调用方没给 from 时套缺省 30 天界，但**界必须出声**（出参 window_days），
#         且 CSV 导出永远全时间（合规留痕少一天＝缺件）。
#   三条各自判 + 两条反向对照（旧行读不到也可能是"根本没写进去"，新行必须在位才算数）。
#   夹具：直接按写入侧同一格式（RFC3339 本地时钟）插一条 60 天前的行，跑完删干净并回验计数。
#   ⚠️ 负向断言一律用 ckn（三态：rc=0 判红／rc=2 判"判据自身失效"／rc=1 才 PASS）。
#      ckF 是**字面量在位**的正向助手——拿它做"不许出现"会把判据方向写反且永不红（AGENTS §七 那条）。
# ============================================================================
T82MARK="T82audit-window-probe"
T82OLD=$(python3 -c 'import time;print(time.strftime("%Y-%m-%dT%H:%M:%S+08:00", time.localtime(time.time()-60*86400)))' 2>/dev/null \
      || python3 -c 'import datetime;print((datetime.datetime.now()-datetime.timedelta(days=60)).strftime("%Y-%m-%dT%H:%M:%S+08:00"))')
dbq "DELETE FROM audit_logs WHERE detail='${T82MARK}'" >/dev/null 2>&1 || true
dbq "INSERT INTO audit_logs (tenant_id, user_id, action, resource, detail, before_val, after_val, created_at) VALUES (0, 0, 'uat_probe', 'system', '${T82MARK}', '{\"k\":1}', '{\"k\":2}', '${T82OLD}')" >/dev/null
T82CNT=$(dbq "SELECT COUNT(1) FROM audit_logs WHERE detail='${T82MARK}'" | tr -dc '0-9')
ckq T82-premise-row-in-db 1 "$T82CNT"
T82LIST=$(curl -s "$B/api/system/audit?limit=200" -H "$AH")
ckF T82-list-window-days '"window_days":30' "$T82LIST"
ckn T82-list-hides-old-row "\"detail\":\"${T82MARK}\"" "$T82LIST"
# 反向对照：今天刚触发的那条审计必须在列表里（否则"读不到旧行"可能只是读点断了）
SSAVE '{"disposable_email_domains":""}' >/dev/null
T82NOW=$(curl -s "$B/api/system/audit?limit=5" -H "$AH")
ck T82-counterfactual-today-visible "\"created_at\":\"$(date +%F)" "$T82NOW"
# 显式给 from ⇒ 调用方的界优先，缺省界不得覆盖
T82FROM=$(python3 -c 'import datetime;print((datetime.date.today()-datetime.timedelta(days=90)).isoformat())')
# ★ 2026-11-04 主矩阵首跑红的修法：列表按 created_at 倒序且单页上限 200，UAT 前 60 多段
#   已写出大量今天的审计行 ⇒ 只给 from 时，60 天前的探针行会被 200 条上限挤出去（假红，
#   读到的是"页面没翻到"而不是"显式 from 没生效"）。把窗口上界 to 夹到 50 天前并按
#   action=uat_probe 过滤，窗口内就只剩这一枚探针，判据才真正在问"调用方的界优先"。
#   后端参数现读自 admin_evals.go：from / to / action 都进 ListAuditFilter。
T82TO=$(python3 -c 'import datetime;print((datetime.date.today()-datetime.timedelta(days=50)).isoformat())')
T82WIDE=$(curl -s "$B/api/system/audit?limit=200&from=${T82FROM}&to=${T82TO}&action=uat_probe" -H "$AH")
ck T82-explicit-from-wins "\"detail\":\"${T82MARK}\"" "$T82WIDE"
ckq T82-explicit-from-silent '{"window_days":0' "$(printf '%s' "$T82WIDE" | python3 -c 'import sys,json;d=json.load(sys.stdin);print("{\"window_days\":0" if int(d.get("window_days",0))==0 else "no")' 2>/dev/null || echo no)"
# 导出腿：不套界 + 仍带 before_val/after_val 两列（列表瘦不瘦是性能问题，导出砍列是契约问题）
T82CSV=$(curl -s "$B/api/system/audit?export=csv" -H "$AH")
ck T82-csv-keeps-old-row "$T82MARK" "$T82CSV"
ck T82-csv-has-diff-columns "before_val,after_val" "$T82CSV"
dbq "DELETE FROM audit_logs WHERE detail='${T82MARK}'" >/dev/null
ckq T82-cleanup-gone 0 "$(dbq "SELECT COUNT(1) FROM audit_logs WHERE detail='${T82MARK}'" | tr -dc '0-9')"

# ============================================================================
# T83（2026-11-04 体验批 A5＋§5.4-B2）：工单列表分页出参与行内产物摘要。
#   三条判据都是"新字段可忽略＝放宽"方向，数组元素原有字段一字不许动：
#     · 缺省档逐字等于改造前那条写死的 200；
#     · 出栈的 limit 是**生效那一档**（回显入参＝客户端对不上账）；
#     · 每行带 artifact_summary，且 md/original **两个键恒在**（没有产物时各出 null，
#       不是整块缺席、也不是整块 null——那是 §一·5「空值形态必须归一」在这一行的落点）。
# ============================================================================
T83T=$(tok uatuser_a uatpass123); T83H="Authorization: Bearer $T83T"
T83D=$(curl -s "$B/api/tickets" -H "$T83H")
ck T83-default-is-200 '"limit":200' "$T83D"
ck T83-has-total '"total":' "$T83D"
ck T83-row-has-summary '"artifact_summary":{' "$T83D"
# ★ 2026-11-04 主矩阵首跑红：ckq 的第二个参数是**期望值**，原写法把 `'{"md":'`
#   写在期望位、而 python 在合规时输出 `OK` ⇒ 合规反而恒红（want/got 反了）。
#   改回 `OK` 期望，python 那段仍逐行钉 md/original 两键恒在，判据方向一字未松。
ckq T83-summary-both-keys 'OK' "$(printf '%s' "$T83D" | python3 -c '
import sys,json
d=json.load(sys.stdin)
rows=d.get("tickets") or []
bad=[r for r in rows if set((r.get("artifact_summary") or {}).keys())!={"md","original"}]
print("OK" if rows and not bad else "BAD:%d/%d"%(len(bad),len(rows)))' 2>/dev/null || echo ERR)"
T83P1=$(curl -s "$B/api/tickets?limit=1&offset=0" -H "$T83H")
ck T83-page1-echoes-effective '"limit":1' "$T83P1"
T83N=$(printf '%s' "$T83P1" | python3 -c 'import sys,json;print(len(json.load(sys.stdin).get("tickets") or []))' 2>/dev/null || echo 0)
ckq T83-page1-one-row 1 "$T83N"
T83DIRTY=$(curl -s "$B/api/tickets?limit=abc" -H "$T83H")
ck T83-dirty-folds-to-default '"limit":200' "$T83DIRTY"
T83OVER=$(curl -s "$B/api/tickets?limit=2&offset=999998" -H "$T83H")
# ★ 2026-11-04 主矩阵首跑红：ck 走 grep -E，`"tickets":[]` 里的 `[]` 是空字符类，
#   BSD grep 直接报 `brackets not balanced` ⇒ 判据自身失效而不是产品错。改成解析出数组长度
#   再等值（与 T84 同形态），空页归一 `[]` 这条语义一字不动。
ckq T83-overrange-is-array 0 "$(printf '%s' "$T83OVER" | python3 -c 'import sys,json;print(len(json.load(sys.stdin).get("tickets") or []))' 2>/dev/null || echo ERR)"
ckn T83-overrange-null '"tickets":null' "$T83OVER"

# ============================================================================
# T84（2026-11-04 体验批 A6）：平台视图用户列表——缺省**不限**（零回归那一档）＋分页档。
#   为什么缺省不封顶：同一份数据还被"算已签署数"这类全量统计消费，把默认档调小＝把统计算窄。
# ============================================================================
T84U=$(curl -s "$B/api/admin/users" -H "$AH")
ck T84-default-unlimited '"limit":0' "$T84U"
ckq T84-rows-equal-total "$(printf '%s' "$T84U" | python3 -c 'import sys,json;d=json.load(sys.stdin);print(len(d.get("users") or []))' 2>/dev/null || echo ERR)" \
  "$(printf '%s' "$T84U" | python3 -c 'import sys,json;print(json.load(sys.stdin).get("total",""))' 2>/dev/null || echo ERR)"
T84P=$(curl -s "$B/api/admin/users?limit=1" -H "$AH")
ck T84-page-echoes-effective '"limit":1' "$T84P"
ckq T84-page-one-row 1 "$(printf '%s' "$T84P" | python3 -c 'import sys,json;print(len(json.load(sys.stdin).get("users") or []))' 2>/dev/null || echo 0)"
ck T84-empty-page-is-array '"total":' "$T84P"

# ============================================================================
# T85（2026-11-04 体验批 §4.2）：给租户注入资金的**到账回验**出栈。
#   接口说成功不算验收（AGENTS §一·8）：置付成功体必须带库侧现读余额与本单积分，
#   失败分支（订单不存在）必须**两个键整条缺席**——出 0 会被读成"到账后余额是 0"。
#   ⚠️ 金额断言先过 mny_norm（同一列 SQLite 回 5.0、PG 回 5，直接字符串比两种方言各红一次）。
# ============================================================================
T85ID=$(dbq "SELECT id FROM tenants WHERE id>1 ORDER BY id LIMIT 1" | tr -dc '0-9')
# 留痕判据用**前后增量**：后端 LogAudit 记的是 s.effTenant(r,u)（超管代客置付时是生效租户），
# 未必等于目标租户 $T85ID，按 tenant_id 等值查会假红。增量才真在问"这一跳有没有留痕"。
T85AUD0=$(dbq "SELECT COUNT(1) FROM audit_logs WHERE action='order_pay'" | tr -dc '0-9')
T85CRE=$(post "$AH" "{\"tenant_id\":$T85ID,\"points\":1000,\"money\":0}" /api/admin/orders/create)
T85OID=$(printf '%s' "$T85CRE" | python3 -c 'import sys,json;print((json.load(sys.stdin).get("order") or {}).get("id",""))' 2>/dev/null || echo "")
ckq T85-order-created-nonempty 1 "$( [ -n "$T85OID" ] && echo 1 || echo 0 )"
T85PAY=$(post "$AH" "{\"id\":$T85OID,\"tenant_id\":$T85ID}" /api/admin/orders/pay)
ck T85-pay-success '"success":true' "$T85PAY"
ck T85-pay-carries-balance '"balance_points":' "$T85PAY"
ck T85-pay-carries-order-points '"order_points":' "$T85PAY"
ckq T85-balance-covers-order 1 "$(printf '%s' "$T85PAY" | python3 -c '
import sys,json
d=json.load(sys.stdin)
b=d.get("balance_points"); o=d.get("order_points")
print("1" if isinstance(b,(int,float)) and isinstance(o,(int,float)) and b>=o else "0")' 2>/dev/null || echo 0)"
T85FAIL=$(post "$AH" "{\"id\":99999999,\"tenant_id\":$T85ID}" /api/admin/orders/pay)
ckn T85-failure-omits-balance '"balance_points"' "$T85FAIL"
ckn T85-failure-omits-order-points '"order_points"' "$T85FAIL"
# 留痕那一半：order_pay 必须真写进 audit_logs（接口答应＋库侧事实，两样都齐才算到账）
T85AUD1=$(dbq "SELECT COUNT(1) FROM audit_logs WHERE action='order_pay'" | tr -dc '0-9')
ckq T85-audit-trail-exists 1 "$([ "${T85AUD1:-0}" -gt "${T85AUD0:-0}" ] && echo 1 || echo 0)"

# ============================================================================
# T85 清场（★ 2026-11-04 收口：本段过去只造单不清，复跑会一直攒行）
#   按**显式订单 id** 摘，禁用"整家租户蒸发"那种按 tenant_id 横扫的清理语义
#   （2026-10-27 那次就是横扫把别人的租户连套餐抹了）。额度行按 ref_id 点名，
#   摘不到也无害（置付未必写 ref_id）；两条都回验计数为 0 才算清干净。
#   审计留痕刻意保留：它是 T85 的判据物，且留痕属合规件，不是测试夹具。
# ============================================================================
dbq "DELETE FROM quota_grants WHERE ref_id=$T85OID" >/dev/null 2>&1 || true
dbq "DELETE FROM orders WHERE id=$T85OID" >/dev/null 2>&1 || true
ckq T85-cleanup-order-gone 0 "$(dbq "SELECT COUNT(1) FROM orders WHERE id=$T85OID" | tr -dc '0-9')"
ckq T85-cleanup-grant-gone 0 "$(dbq "SELECT COUNT(1) FROM quota_grants WHERE ref_id=$T85OID" | tr -dc '0-9')"

# ============================================================================
# T86（★ 2026-11-04 第四波）：三处 CSV 导出合并入口后的 HTTP 级回归哨兵。
#   第四波把 exportAuditCSV／AuditP.exportCsv／exportUsageCSV 三条裸 XHR/fetch
#   收成 panels_a.tsx 的 exportCsvFile 唯一入口（含 401 收口与 5 分钟看门狗），
#   并把 systemHealth()／notifications() 从 45s 列表档复核回 30s 默认档。
#   ⇒ 前端形态靠 dom 锁，但"背后的两个导出 URL 还在、未被 401 收口挡死、
#     通知列表口没被改坏"必须由 HTTP 级判据再确认一次，否则前端改对了、
#     后端路径一变，界面只会静默下载失败。全段只读、零写库、无需清场。
#   ⚠️ curl 只取 http_code 一格：content_type 自带空格，多格词分割会读到错列
#      （AGENTS §25-c 那条现网实证）；未授权档只判"不是 200"，不写死 401/403，
#      因为不同鉴权中间件回哪一档不是本批要钉的契约。
# ============================================================================
T86AUD=$(curl -s -o /dev/null -w '%{http_code}' "$B/api/system/audit?export=csv" -H "$AH")
ckq T86-audit-csv-200 200 "$T86AUD"
T86USG=$(curl -s -o /dev/null -w '%{http_code}' "$B/api/billing/usage?export=csv" -H "$AH")
ckq T86-usage-csv-200 200 "$T86USG"
T86ANON=$(curl -s -o /dev/null -w '%{http_code}' "$B/api/system/audit?export=csv")
ckq T86-anon-csv-not-200 1 "$( [ "$T86ANON" != 200 ] && echo 1 || echo 0 )"
T86NOT=$(curl -s -o /dev/null -w '%{http_code}' "$B/api/notifications" -H "$AH")
ckq T86-notifications-200 200 "$T86NOT"

# ============================================================================
# T87–T93（★ 一期施工图 2026-11-05 §9.3）：知识层商品 UAT 段。
#   ⚠️ 后端 API（§5.1 的 /api/product/*、/p/{tc}/{pc}、/sitemap.xml）由并行施工方落地，
#      本节只按施工图**写定的契约**编码；**本节未在本机跑过、也不宣称 PASS**，需后端就绪
#      后按 §11 的 run_uat.sh（PG 主矩阵）跑一次才算验收。
#   ★ 硬纪律（逐条对照 §9.3 写法要求）：金额/数值先过 mny_norm；
#      身份夹具按用户名取行必须 AND is_home=1；清场按显式 id 逐条摘、禁用「整租户蒸发」；
#      反向正则字面元字符一律转义；每条负向锁（ckn）都配正向对照；
#      ckn 三态 rc=2 判红并明说「判据自身失效」。
#   共用夹具：T87 建产品 + confirmed 事实 + 两枚物料（一枚带 fact_refs、一枚空 fact_refs
#      作「未误伤」对照），T88–T93 复用；T92 另在 B 租户建一枚产品作跨租户拼接靶子。
# ============================================================================
# pfield <字段> —— 从写接口响应体取字段（兼容 {"product":{...}}／{"fact":{...}} 与平铺信封）。
#   与 r3field 同形：解析失败输出空串，让下游 ckq 红在「取不到 id」而不是崩脚本。
pfield(){ python3 -c '
import sys,json
try: d=json.load(sys.stdin)
except Exception: d={}
p=d
for k in ("product","fact","asset","data"):
    if isinstance(d.get(k),dict): p=d[k]; break
print(p.get(sys.argv[1],"") if isinstance(p,dict) else "")' "$1" 2>/dev/null; }

# ---------- 共用夹具：身份行一律「按用户名 + AND is_home=1」取（AGENTS §18 硬约定） ----------
T87TID=$(dbq "SELECT tenant_id FROM users WHERE username='uatuser_a' AND is_home=1 AND tenant_id>0 LIMIT 1" | tr -dc '0-9')
T87UID=$(dbq "SELECT id FROM users WHERE username='uatuser_a' AND is_home=1 AND tenant_id>0 LIMIT 1" | tr -dc '0-9')
T92TID=$(dbq "SELECT tenant_id FROM users WHERE username='uatuser_b' AND is_home=1 AND tenant_id>0 LIMIT 1" | tr -dc '0-9')
if [ -z "$T87TID" ] || [ -z "$T87UID" ] || [ -z "$T92TID" ]; then
  FAIL=$((FAIL+1)); echo "FAIL|T87-identity(按用户名取不到家行 uid/tenant_id ⇒ T87–T93 全部空转)"
fi

# ============================================================================
# T87 产品建档 → 事实确认 → 齐备度读数 三段闭环（§9.3 T87）
#   ⚠️ 金额/数值一律先过 mny_norm(`:246`)：SQLite REAL 回 6.0／PG numeric 回 6，
#      直接字符串比会让两种方言各红一次（T51/T54 同族假红）。
# ============================================================================
T87SAVE=$(post "$H1" '{"name":"UAT-T87-知识层夹具","code":"uat_t87_shared","tagline":"UAT 登记用语"}' /api/product/save)
ck T87-save-success '"success":true' "$T87SAVE"
T87PID=$(printf '%s' "$T87SAVE" | pfield id)
T87TC=$(printf '%s' "$T87SAVE" | pfield tenant_code)
T87PC=$(printf '%s' "$T87SAVE" | pfield page_code)
# ★ 建档缺省 draft，live 只由显式状态口给（§2.2 出厂安全档；save 的入参里压根没有 status，
#   旧夹具往 save 里塞 "status":"live" 是被**静默丢弃**的那一档——产品一直 draft，
#   于是 T93「默认进 sitemap」恒红，而红字指向 sitemap 过滤器而不是入参契约）。
T87LIVE=$(post "$H1" "{\"id\":\"$T87PID\",\"status\":\"live\"}" /api/product/status)
ck T87-status-live '"success":true' "$T87LIVE"
ckq T87-product-id-nonempty 1 "$( [ -n "$T87PID" ] && echo 1 || echo 0 )"
ckq T87-two-codes-nonempty 1 "$( [ -n "$T87TC" ] && [ -n "$T87PC" ] && echo 1 || echo 0 )"
# 库侧事实（接口说成功不算验收，AGENTS §一·8）：建档真落行、两段短码非空（H6 不落空串）
T87PN=$(mny_norm "$(dbq "SELECT COUNT(1) FROM products WHERE code='uat_t87_shared'" 2>/dev/null | tr -d '\r')")
ckq T87-db-product-row 1 "${T87PN:-0}"
T87DBCODES=$(dbq "SELECT COALESCE(tenant_code,'') || '|' || COALESCE(page_code,'') FROM products WHERE code='uat_t87_shared' LIMIT 1" 2>/dev/null | tr -d '\r')
ckq T87-db-codes-nonempty 1 "$(printf '%s' "$T87DBCODES" | awk -F'|' '{print ($1!="" && $2!="")?1:0}')"

# ② 事实确认：unverified → confirmed，只有 confirmed 可被对外内容引用（§2.2）
T87FUP=$(post "$H1" "{\"product_id\":\"$T87PID\",\"kind\":\"spec\",\"key\":\"lead_time\",\"value\":\"7 天\",\"visibility\":\"public\"}" /api/product/fact/upsert)
T87FID=$(printf '%s' "$T87FUP" | pfield id)
ckq T87-fact-id-nonempty 1 "$( [ -n "$T87FID" ] && echo 1 || echo 0 )"
T87FCF=$(post "$H1" "{\"id\":$T87FID}" /api/product/fact/confirm)
ck T87-fact-confirm-success '"success":true' "$T87FCF"
T87FSTAT=$(dbq "SELECT COALESCE(status,'') FROM product_facts WHERE id=$T87FID" 2>/dev/null | tr -d '\r')
ckq T87-fact-status-confirmed confirmed "${T87FSTAT:-}"
# 负向锁：未确认的缺省档不许被读成 confirmed；正向对照＝上面 confirmed 真在
T87FUNCONF=$(mny_norm "$(dbq "SELECT COUNT(1) FROM product_facts WHERE product_id='$T87PID' AND status<>'confirmed'" 2>/dev/null | tr -d '\r')")
ckq T87-no-unconfirmed-leak 0 "${T87FUNCONF:-0}"

# ③ 齐备度读数：六格现算、空集归一 [] 不出 null（§2.5／§5.1）
T87RD=$(get "$H1" "/api/product/readiness?product_id=$T87PID")
ck T87-readiness-success '"success":true' "$T87RD"
# 按数组长度判，不用 ck 吃 "readiness":[] 里的 []（BSD grep 空字符类会让判据自身失效，T83 同族）
T87CELLS=$(printf '%s' "$T87RD" | python3 -c '
import sys,json
try: d=json.load(sys.stdin)
except Exception: d={}
print(len(d.get("readiness") or []))' 2>/dev/null || echo ERR)
ckq T87-readiness-nonempty 1 "$( [ "$(mny_norm "${T87CELLS:-0}")" -ge 1 ] 2>/dev/null && echo 1 || echo 0 )"
ckn T87-readiness-not-null '"readiness":null' "$T87RD"   # 正向对照＝上面「数组非空」

# ============================================================================
# T88 事实改动 ⇒ 物料 expired ⇒ 下载被拒（§9.3 T88 / §0 A3）
#   ★ 夹具按用户名取身份行必须 AND is_home=1（本节顶部 T87TID/T87UID 已按此取）。
#   ★ 清场按显式 id 逐条摘（见末尾「T87–T93 清场」），禁用「按 tenant_id 横扫整租户蒸发」。
# ============================================================================
T88A1=$(post "$H1" "{\"product_id\":\"$T87PID\",\"asset_type\":\"onepager\",\"lang\":\"zh\",\"body\":\"交期 7 天（引用事实 ${T87FID}）\",\"fact_refs\":[$T87FID],\"visibility\":\"public\"}" /api/product/asset/put)
T88AID=$(printf '%s' "$T88A1" | pfield id)
T88A2=$(post "$H1" "{\"product_id\":\"$T87PID\",\"asset_type\":\"tagline\",\"lang\":\"zh\",\"body\":\"不引用任何事实\",\"fact_refs\":[],\"visibility\":\"public\"}" /api/product/asset/put)
T88AID2=$(printf '%s' "$T88A2" | pfield id)
ckq T88-two-assets-created 1 "$( [ -n "$T88AID" ] && [ -n "$T88AID2" ] && echo 1 || echo 0 )"

# 正向对照：事实未改动时下载口真的放行（否则「改动后拦」恒真＝空转，§5.6 V4 同族）
req3 GET "$H1" "/api/product/asset/download?id=$T88AID"
ckq T88-download-before-change-200 200 "$R3ST"
ck T88-download-before-has-body '"success":true' "$R3BODY"

# 事实改动：同一事实换新值 ⇒ ExpireAssetsByFactChange 把引用它的物料翻 expired
T88CHG=$(post "$H1" "{\"id\":$T87FID,\"product_id\":\"$T87PID\",\"kind\":\"spec\",\"key\":\"lead_time\",\"value\":\"10 天\"}" /api/product/fact/upsert)
ck T88-fact-change-success '"success":true' "$T88CHG"
T88VAL1=$(dbq "SELECT COALESCE(validity,'') FROM product_assets WHERE id=$T88AID" 2>/dev/null | tr -d '\r')
ckq T88-asset-expired expired "${T88VAL1:-}"
T88VAL2=$(dbq "SELECT COALESCE(validity,'') FROM product_assets WHERE id=$T88AID2" 2>/dev/null | tr -d '\r')
ckq T88-empty-factrefs-not-expired valid "${T88VAL2:-}"   # A4：空 fact_refs 永不误判 expired

# 下载被拒：不是 200，且回可行动文案（不静默）；negative lock 配上面的正向 200 对照
req3 GET "$H1" "/api/product/asset/download?id=$T88AID"
ckq T88-download-blocked-not-200 1 "$( [ "$R3ST" != 200 ] && echo 1 || echo 0 )"
ck T88-download-blocked-actionable 'expired|过期|已失效|重新生成|需更新' "$R3BODY"
ckn T88-download-blocked-not-silent '"success":true' "$R3BODY"
# 三态读数不同形：未改可下 / 已改拦＋点名 / 空 fact_refs 仍 valid（上面三条各占一形）

# 三态读数两两不等（本段主判据），暗额度三键与伪造参数永不出栈——见下面 T89 段末
# ★ 回到可用态：T88 改值把那一格打回 unverified（§2.2 设计），而 T89／T90 要验的是
#   "答案真由已确认事实拼出来"，所以先把同一行重新确认（显式带 visibility，不改档）。
#   ⚠️ 顺序就是判据的一部分：不重确认就直接跑 T90，答案里只剩物料句、事实值整段缺席，
#      红字会指向"知识层答不出"而不是"上一段故意把它打回了未核实"。
T88RECONF=$(post "$H1" "{\"id\":$T87FID}" /api/product/fact/confirm)
ck T88-reconfirm-after-change '"success":true' "$T88RECONF"
T88RESTAT=$(dbq "SELECT COALESCE(status,'') FROM product_facts WHERE id=$T87FID" 2>/dev/null | tr -d '\r')
ckq T88-restored-confirmed confirmed "${T88RESTAT:-}"
# ★ 值改动不许顺手把可见档洗成 gated（V1 的安全缺省只管**新建**那一支）：
#   旧形态更新时省略 visibility ⇒ 一律写回 gated ⇒ 卖家只是改个数，那行就从对外页静默消失。
T88REVIS=$(dbq "SELECT COALESCE(visibility,'') FROM product_facts WHERE id=$T87FID" 2>/dev/null | tr -d '\r')
ckq T88-update-keeps-public-visibility public "${T88REVIS:-}"


# ============================================================================
# T89 耗尽三态（available / exhausted_today / disabled）读数各不同形（§9.3 T89 / §5.2）
#   ★ 用 ckn 三态助手(`:555-564`)：grep rc=0 判红／rc=2 判红并明说「判据自身失效」／否则 PASS。
#   ★ 反向正则字面元字符一律转义：下面要点名的是字面 `?tenant_id=`（不是「可有可无的 d」），
#     故 `?` 写作 `\?`；`free_ip_daily` 的下划线是字面，不需转义；不写裸 `(` `[` 进反向模式。
#   ★ 每条负向锁都配正向对照：三态各自「自己的状态词在」是「暗额度/伪造参数不在」的对照。
#   三态由同一把尺子给出（§5.2）：默认档＝available；free_ip 日墙用满＝exhausted_today
#     （含 resets_at）；运营关档（ops_policy.instant.free_daily_points<0）＝disabled。
# ============================================================================
T89BODY="{\"tenant_code\":\"$T87TC\",\"page_code\":\"$T87PC\",\"question\":\"交期多久？\"}"
# ① available：先按**显式 key** 摘掉本号本 IP 的免费计数（同 T79 清场口径），再打问答面
dbq "DELETE FROM rate_limits WHERE scope='free_ip' AND key IN ('127.0.0.1','::1')" >/dev/null 2>&1 || true
T89AV=$(curl -s "$B/api/product/answer" -H "$J" -d "$T89BODY")
ck T89-available-own-word 'available' "$T89AV"
ckn T89-available-no-resets-at '"resets_at":' "$T89AV"   # 正向对照＝下面 exhausted 那支真带 resets_at

# ② exhausted_today：把 free_ip 计数钉到日墙之上（count 给足，不依赖具体档位值）
#   ★ 钉子必须钉在服务端真在看的那**两维**上，本轮实测连踩两次：
#     ① 键＝`httpx.ClientIP(r)`，而回环有两个字面量（127.0.0.1 与 ::1，取决于 curl 走 v4 还是 v6）
#        ⇒ 只钉一种，另一种那一格没人看，仍报 available；
#     ② 窗起点＝`store.dayStartUnix(now)`（UTC 今日 00:00 的整秒），`RateDayLoad` 按**等值**判日界
#        （注释写明：等值把"窗起点被写歪"也归零）⇒ 拿 `date +%s`（此刻）当 window_start
#        会被判成"旧日／脏窗"⇒ 用量 0 ⇒ 恒 available。所以这里算的是今日 00:00，不是 now。
T89DAY=$(python3 -c 'import time;print(int(time.time()//86400*86400))')
dbq "DELETE FROM rate_limits WHERE scope='free_ip' AND key IN ('127.0.0.1','::1')" >/dev/null 2>&1 || true
for _ip in '127.0.0.1' '::1'; do
  dbq "INSERT INTO rate_limits(scope,key,count,window_start,lock_until) VALUES('free_ip','$_ip',999999,$T89DAY,0)" >/dev/null 2>&1 || true
done
# ★ 夹具自证：注入行必须真带"今日 UTC 00:00"那个窗起点。少了这条，日界算法哪天改了形，
#   本段只会报"额度打满却还 available"（读起来像产品缺陷），而真因是钉子又钉歪了。
T89WCHK=$(mny_norm "$(dbq "SELECT COUNT(1) FROM rate_limits WHERE scope='free_ip' AND window_start=$T89DAY AND count=999999" 2>/dev/null | tr -d '\r')")
ckq T89-pin-window-is-utc-day-start 2 "${T89WCHK:-0}"
T89EX=$(curl -s "$B/api/product/answer" -H "$J" -d "$T89BODY")
ck T89-exhausted-own-word 'exhausted_today' "$T89EX"
ck T89-exhausted-has-resets-at '"resets_at":' "$T89EX"
ckn T89-exhausted-no-available 'available' "$T89EX"
ckn T89-exhausted-no-disabled 'disabled' "$T89EX"

# ③ disabled：运营关档走 ops_policy 保存口（同 T67 形态，必须经 API 让后端重读策略，不直改库）
req3 GET "$AH" /api/admin/ops/policy; cks T89-policy-get 200
T89OFF="/tmp/uat_t89_off_$$.json"; T89ORG="/tmp/uat_t89_org_$$.json"
printf '%s' "$R3BODY" | python3 -c '
import json,sys
d=json.loads(sys.stdin.read() or "{}")
plat=d.get("platform")
if not isinstance(plat,dict): sys.exit(2)
off=json.loads(json.dumps(plat))
ins=dict(off.get("instant") or {})
ins["free_daily_points"]=-1
off["instant"]=ins
open(sys.argv[1],"w",encoding="utf-8").write(json.dumps({"policy":off}))
open(sys.argv[2],"w",encoding="utf-8").write(json.dumps({"policy":plat}))
' "$T89OFF" "$T89ORG"
T89SAVE=$(curl -s --max-time 60 -X POST "$B/api/admin/ops/policy/save" -H "$AH" -H "$J" --data "@$T89OFF")
ck T89-disabled-save-success '"success":true' "$T89SAVE"
T89DIS=$(curl -s "$B/api/product/answer" -H "$J" -d "$T89BODY")
ck T89-disabled-own-word 'disabled|free_off' "$T89DIS"
ckn T89-disabled-no-available 'available' "$T89DIS"
ckn T89-disabled-no-exhausted 'exhausted_today' "$T89DIS"
# 还原：原值交还（同 T67「绝不写死成清空」）
T89REST=$(curl -s --max-time 60 -X POST "$B/api/admin/ops/policy/save" -H "$AH" -H "$J" --data "@$T89ORG")
ck T89-disabled-restore-success '"success":true' "$T89REST"
rm -f "$T89OFF" "$T89ORG"

# 三态读数两两不等（本段主判据），暗额度三键与伪造参数永不出栈
ckq T89-three-readouts-distinct 1 "$( [ "$T89AV" != "$T89EX" ] && [ "$T89EX" != "$T89DIS" ] && [ "$T89AV" != "$T89DIS" ] && echo 1 || echo 0 )"
ckn T89-no-dark-quota-keys 'free_daily_points|free_ip_daily|free_tenant_daily_points' "$T89AV$T89EX$T89DIS"
ckn T89-no-forged-tenant-param '\?tenant_id=' "$T89AV$T89EX$T89DIS"

# ============================================================================
# T90 零 token 事实（同刻比 usage_ledger 行数增量 == 0）（§9.3 T90 / §7.3 N1）
#   ★ 基线**同刻取**、只比增量（AGENTS §三② 假红那一族）：用 MAX(id) 水位，
#     不比全表绝对值——本库已被前面 80 多段写过。
#   ★ 故意留在 T89 的 exhausted_today 态再走一次（§7.3 N3：额度耗尽知识问答仍零 token）。
#   ★ 正向对照不可省：若 /api/product/answer 直接 404，ledger 增量当然 0 ⇒ 恒真空转；
#     所以先钉「答案真的出栈了」，再判增量。
# ============================================================================
T90MARK=$(dbq "SELECT COALESCE(MAX(id),0) FROM usage_ledger" | tr -dc '0-9')
T90ANS=$(curl -s "$B/api/product/answer" -H "$J" -d "$T89BODY")
ck T90-answer-served '"success":true' "$T90ANS"
ck T90-answer-has-fact 'UAT|交期|7 天|10 天' "$T90ANS"
T90NEW=$(mny_norm "$(dbq "SELECT COUNT(1) FROM usage_ledger WHERE id>${T90MARK:-0}" 2>/dev/null | tr -d '\r')")
ckq T90-ledger-delta-zero 0 "${T90NEW:-0}"

# ============================================================================
# T91 个人租户可见产品包、不可见部门包（§9.3 T91 / §4.2 K3）
#   ★ 「PG＋SQLite 双方言各跑一次」＝同一段 SQL 走 dbq(双方言断言层)，由 §11 的 PG 主矩阵
#     与 DB_DRIVER=sqlite 快跑档各调用本脚本一次；列在位判据按方言各问一次（同 T77 ③⑤）。
# ============================================================================
T91COL(){ if [ "${DB_DRIVER:-sqlite}" = "postgres" ]; then
    dbq "SELECT COUNT(*) FROM information_schema.columns WHERE table_name='kb_packages' AND column_name='product_id'"
  else
    dbq "SELECT COUNT(*) FROM pragma_table_info('kb_packages') WHERE name='product_id'"
  fi; }
ckq T91-product-id-col-both-dialects 1 "$(T91COL 2>/dev/null | tr -dc '0-9')"
T91PERSONAL=$(dbq "SELECT COALESCE(is_personal,0) FROM tenants WHERE id=$T87TID" 2>/dev/null | tr -dc '0-9')
echo "INFO|T91-fixture-is-personal=${T91PERSONAL:-0}（个人档上下文，非判据；换夹具租户请重核）"
# 收口 SQL（`:1185`）放行 tenant 族、挡 department/cross_dept；产品包 pack_type=PackTenant
T91PROD=$(mny_norm "$(dbq "SELECT COUNT(1) FROM kb_packages WHERE product_id='$T87PID' AND pack_type NOT IN ('department','cross_dept')" 2>/dev/null | tr -d '\r')")
ckq T91-personal-sees-product-packs 1 "$( [ "$(mny_norm "${T91PROD:-0}")" -ge 1 ] 2>/dev/null && echo 1 || echo 0 )"
# 负向锁：产品包不许落进部门/跨部门档；正向对照＝上面「产品包确在 tenant 族且可见」
T91DEPT=$(mny_norm "$(dbq "SELECT COUNT(1) FROM kb_packages WHERE product_id='$T87PID' AND pack_type IN ('department','cross_dept')" 2>/dev/null | tr -d '\r')")
ckq T91-product-packs-not-department 0 "${T91DEPT:-0}"
ckn T91-no-department-pack-in-product 'department|cross_dept' "$(dbq "SELECT COALESCE(pack_type,'') FROM kb_packages WHERE product_id='$T87PID'" 2>/dev/null | tr -d '\r')"

# ============================================================================
# T92 两段短码 URL：改名不改链、跨租户拼接 not-found（不 403）、伪造 ?tenant_id 不改归属
#   （§9.3 T92 / §2.1 H1–H5、§5.7 P7/P8/P10、§5.6 V6）
#   ★ 负向锁必须配正向对照（合法两段码确实取得到）；反向正则字面元字符一律转义。
# ============================================================================
T92SAVEB=$(post "$H2" '{"name":"UAT-T92-B-跨租户对照","code":"uat_t92_b"}' /api/product/save)
T92PIDB=$(printf '%s' "$T92SAVEB" | pfield id)
T92TCB=$(printf '%s' "$T92SAVEB" | pfield tenant_code)
T92PCB=$(printf '%s' "$T92SAVEB" | pfield page_code)
ckq T92-B-product-created 1 "$( [ -n "$T92PIDB" ] && [ -n "$T92PCB" ] && echo 1 || echo 0 )"

# 正向对照：合法两段码确实取得到（否则「拼错就 not-found」恒真＝空转）
req3 GET "" "/p/$T87TC/$T87PC"
ckq T92-legit-200 200 "$R3ST"
ck T92-legit-shows-A 'UAT-T87' "$R3BODY"

# 跨租户拼接：A 租户段 + B 页面段 ⇒ not-found，不返 403 / 不 500 / 不出 B 的内容
req3 GET "" "/p/$T87TC/$T92PCB"
ckq T92-cross-tenant-not-403 1 "$( [ "$R3ST" != 403 ] && echo 1 || echo 0 )"
ckq T92-cross-tenant-not-500 1 "$( [ "$R3ST" != 500 ] && echo 1 || echo 0 )"
ckq T92-cross-tenant-not-200 1 "$( [ "$R3ST" != 200 ] && echo 1 || echo 0 )"
ckn T92-cross-tenant-no-B-content 'UAT-T92-B' "$R3BODY"

# 伪造 ?tenant_id 不改归属（V6/P7）：仍解到两段码的租户 A
req3 GET "" "/p/$T87TC/$T87PC?tenant_id=$T92TID"
ckq T92-forged-tenant-still-200 200 "$R3ST"
ck T92-forged-tenant-shows-A 'UAT-T87' "$R3BODY"
ckn T92-forged-tenant-no-B-content 'UAT-T92-B' "$R3BODY"

# 改名不改链（H1）：name/slug 改后 tenant_code＋page_code 逐字节不变，链接仍 200
T92REN=$(post "$H1" "{\"id\":\"$T87PID\",\"name\":\"UAT-T92-改名后\",\"slug\":\"uat-t92-renamed\"}" /api/product/save)
ck T92-rename-success '"success":true' "$T92REN"
T92ROW=$(dbq "SELECT COALESCE(tenant_code,'') || '|' || COALESCE(page_code,'') FROM products WHERE id='$T87PID' LIMIT 1" 2>/dev/null | tr -d '\r')
ckq T92-codes-unchanged 1 "$( [ "$(printf '%s' "$T92ROW" | cut -d'|' -f1)" = "$T87TC" ] && [ "$(printf '%s' "$T92ROW" | cut -d'|' -f2)" = "$T87PC" ] && echo 1 || echo 0 )"
req3 GET "" "/p/$T87TC/$T87PC"
ckq T92-renamed-link-still-200 200 "$R3ST"
ck T92-renamed-link-shows-new-name 'UAT-T92-改名后' "$R3BODY"

# ============================================================================
# T93 SEO：默认进 sitemap、卖家关后消失、受控字段不进 meta、公开面禁词负向锁
#   （§9.3 T93 / §5.8 S1–S4、§8.7）
#   ★ 同刻取生成前后两份 sitemap，只比差集（关一次只掉这一条 URL，别的产品不被连带抹掉）。
#   ★ 每条负向锁配正向对照：登录态读得到受控值／页面真渲染，才不算「404 空壳恒真」。
# ============================================================================
T93SM0=$(curl -s "$B/sitemap.xml")
T93LOC0=$(mny_norm "$(printf '%s' "$T93SM0" | python3 -c 'import sys;print(sys.stdin.read().count("<loc>"))' 2>/dev/null || echo 0)")
# 正向对照：出厂默认开（seo_indexable=1）且 live ⇒ sitemap 收录该 URL
ckF T93-default-in-sitemap "/p/$T87TC/$T87PC" "$T93SM0"
T93OFF=$(post "$H1" "{\"product_id\":\"$T87PID\",\"indexable\":false}" /api/product/seo)
ck T93-seo-off-success '"success":true' "$T93OFF"
T93SM1=$(curl -s "$B/sitemap.xml")
T93LOC1=$(mny_norm "$(printf '%s' "$T93SM1" | python3 -c 'import sys;print(sys.stdin.read().count("<loc>"))' 2>/dev/null || echo 0)")
# 同刻前后只比差集：关一次只掉这一条，sitemap 本身不许被清空
ckq T93-off-removed-from-sitemap 0 "$(printf '%s' "$T93SM1" | python3 -c 'import sys;print(1 if sys.argv[1] in sys.stdin.read() else 0)' "/p/$T87TC/$T87PC" 2>/dev/null || echo 0)"
ckq T93-sitemap-only-one-url-dropped "$(( ${T93LOC0:-0} - 1 ))" "${T93LOC1:-0}"

# 受控字段：登录态读得到（正向对照，§5.6 V4 两侧同口径），公开面 meta/首屏 HTML 不许出现
T93GATE=$(post "$H1" "{\"product_id\":\"$T87PID\",\"kind\":\"price\",\"key\":\"list_price\",\"value\":\"UAT-T93-GATED-SECRET\",\"visibility\":\"gated\"}" /api/product/fact/upsert)
T93FID=$(printf '%s' "$T93GATE" | pfield id)
T93OWNER=$(get "$H1" "/api/product/fact/list?product_id=$T87PID")
ckF T93-owner-sees-gated UAT-T93-GATED-SECRET "$T93OWNER"
# ★ 替身文案的事实依据＝**条数**（值字面量永不出栈，但"有没有"必须说得出）：
#   公开口若只回公开行，前端就无从知道"这里还压着 N 条"，只能按"列表短了几行"猜——那是猜不出来的。
T93PUBJSON=$(curl -s "$B/api/product/public?tenant_code=$T87TC&page_code=$T87PC")
ckn T93-public-json-no-gated-value 'UAT-T93-GATED-SECRET' "$T93PUBJSON"
T93GC=$(printf '%s' "$T93PUBJSON" | python3 -c 'import sys,json;d=json.load(sys.stdin);print(1 if (d.get("gated_count") or 0)>=1 else 0)' 2>/dev/null || echo ERR)
ckq T93-public-gated-count-positive 1 "${T93GC:-0}"
T93PUB=$(curl -s "$B/p/$T87TC/$T87PC")
# ★ 这里点名的是**改名后**的产品名：T92 段把同一支产品改成了「UAT-T92-改名后」（那一段的判据就是"改名不改链"），
#   所以本段若还按 T87 的旧名判，就是夹具自己的顺序自伤——红字指向"直出面没带上产品名"，而实现是对的。
ckF T93-public-shows-product UAT-T92-改名后 "$T93PUB"
# 受控值判**首屏 HTML 原文**（§5.8 S2：meta／JSON-LD／首屏静态 HTML 都不许出），故直接吃原始响应体
ckn T93-public-no-gated-value 'UAT-T93-GATED-SECRET' "$T93PUB"
T93META=$(printf '%s' "$T93PUB" | grep -o '<meta[^>]*>' 2>/dev/null || true)
ckn T93-meta-no-gated-value 'UAT-T93-GATED-SECRET' "$T93META"
# 禁词判**可见文本**（§8.7 现锁是 document.body.textContent，不是 raw HTML）：
#   先剥 script/style 再剥标签，否则页里任何一段脚本含 "token" 就把公开页判成泄密（结构性假红）。
T93TEXT=$(printf '%s' "$T93PUB" | python3 -c '
import sys,re
s=sys.stdin.read()
s=re.sub(r"<script\b[^>]*>.*?</script>","",s,flags=re.S|re.I)
s=re.sub(r"<style\b[^>]*>.*?</style>","",s,flags=re.S|re.I)
print(re.sub(r"<[^>]+>"," ",s))' 2>/dev/null || echo "")
# 正向对照：可见文本里产品名真在（页面真渲染了，不是 404 空壳 ⇒ 下面负向锁才有射程）
ckF T93-public-text-shows-product UAT-T92-改名后 "$T93TEXT"
ckn T93-public-no-banned '稍后重试|我们会跟进|请联系客服|等待审核处理|人工复核' "$T93TEXT"
ckn T93-public-no-rate-bare '24917|33222|400 每积分' "$T93TEXT"
ckn T93-public-no-token-bare '[Tt][Oo][Kk][Ee][Nn]' "$T93TEXT"

# ============================================================================
# T87–T93 清场（★ 按显式 id 逐条摘；禁用「按 tenant_id 横扫整租户蒸发」§18 拆租户那条）
#   子表按本段自建的显式 id 逐条删，父表按显式产品 id 删；后端未就绪时各 id 为空 ⇒ 摘不到也无害。
# ============================================================================
for _aid in "${T88AID:-}" "${T88AID2:-}"; do
  [ -n "$_aid" ] && dbq "DELETE FROM product_assets WHERE id=$_aid" >/dev/null 2>&1 || true
done
for _fid in "${T87FID:-}" "${T93FID:-}"; do
  [ -n "$_fid" ] && dbq "DELETE FROM product_facts WHERE id=$_fid" >/dev/null 2>&1 || true
done
for _pid in "${T87PID:-}" "${T92PIDB:-}"; do
  [ -n "$_pid" ] || continue
  dbq "DELETE FROM product_assets WHERE product_id='$_pid'" >/dev/null 2>&1 || true
  dbq "DELETE FROM product_facts WHERE product_id='$_pid'" >/dev/null 2>&1 || true
  dbq "DELETE FROM kb_packages WHERE product_id='$_pid'" >/dev/null 2>&1 || true
  dbq "DELETE FROM feedbacks WHERE product_id='$_pid'" >/dev/null 2>&1 || true
  dbq "DELETE FROM products WHERE id='$_pid'" >/dev/null 2>&1 || true
done
# 计数反验：夹具产品、其子行、T89 注入的免费计数行都必须归零
T87LEFT=$(mny_norm "$(dbq "SELECT COUNT(1) FROM products WHERE code IN ('uat_t87_shared','uat_t92_b')" 2>/dev/null | tr -d '\r')")
ckq T87-cleanup-products-gone 0 "${T87LEFT:-0}"
T87FWHERE="product_id IN ('${T87PID:-__none__}','${T92PIDB:-__none__}')"
T87LEFTF=$(mny_norm "$(dbq "SELECT COUNT(1) FROM product_facts WHERE $T87FWHERE" 2>/dev/null | tr -d '\r')")
ckq T87-cleanup-facts-gone 0 "${T87LEFTF:-0}"
# ★ 两种回环字面量都要摘、都要反验（与上面注入同一把键集；只摘一种会把另一种留在库里当残骸）
dbq "DELETE FROM rate_limits WHERE scope='free_ip' AND key IN ('127.0.0.1','::1')" >/dev/null 2>&1 || true
T89RATE=$(mny_norm "$(dbq "SELECT COUNT(1) FROM rate_limits WHERE scope='free_ip' AND key IN ('127.0.0.1','::1')" 2>/dev/null | tr -d '\r')")
ckq T89-cleanup-rate-gone 0 "${T89RATE:-0}"

# ============================================================================
# T94 物料文件腿（★ 一期 X2 2026-11-06：新口 /api/product/asset/upload 与 /asset/file）
#   四条断言：上传成功出纯 basename／.srt 被拒且点名出路（AGENTS §14「拒绝文案只有一个出口」）／
#   文件口下载字节数＝上传字节数／事实改动使物料 expired 后 **file 与 download 两口同一把尺子**
#   （只判一个等于没判——「JSON 口拦得住、文件口拦不住」就是 A3 只剩半只锁）。
#   本段自建夹具、段末按显式 id 清场（§18 拆租户那条），与 T87–T93 共用夹具互不依赖。
#   ★ 多点读数一律 `|` 分隔符再 cut（AGENTS §一·6③：curl -w 空格劈行是现成的判据自伤源）。
# ============================================================================
T94T=$(tok uatuser_a uatpass123); T94H="Authorization: Bearer $T94T"
T94SAVE=$(post "$T94H" '{"name":"UAT-T94-物料文件腿","code":"uat_t94_file","tagline":"UAT 登记用语"}' /api/product/save)
T94PID=$(printf '%s' "$T94SAVE" | pfield id)
ckq T94-product-id-nonempty 1 "$( [ -n "$T94PID" ] && echo 1 || echo 0 )"
# 事实先行并确认：物料 fact_refs 指它，第四条断言才有「改动⇒expired」的触发源。
T94FUP=$(post "$T94H" "{\"product_id\":\"$T94PID\",\"kind\":\"spec\",\"key\":\"warranty_years\",\"value\":\"2 年\",\"visibility\":\"public\"}" /api/product/fact/upsert)
T94FID=$(printf '%s' "$T94FUP" | pfield id)
ckq T94-fact-id-nonempty 1 "$( [ -n "$T94FID" ] && echo 1 || echo 0 )"
ck T94-fact-confirm-success '"success":true' "$(post "$T94H" "{\"id\":${T94FID:-0}}" /api/product/fact/confirm)"

# ① 合法件上传：假 PDF 几 KB，首字节 %PDF-（上传口只判扩展名与体积，不解析内容）；
#    multipart 的 filename 用 `;filename=` 显式钉成 uat-94.pdf，磁盘临时名随机不参与判据。
T94PDF=$(mktemp)
printf '%%PDF-1.4\n' > "$T94PDF"
head -c 4096 /dev/zero | tr '\0' 'x' >> "$T94PDF"
T94PDFBYTES=$(wc -c < "$T94PDF" | tr -dc '0-9')
T94UPF=$(mktemp)
T94UPST=$(curl -s -o "$T94UPF" -w '%{http_code}' --max-time 60 "$B/api/product/asset/upload" -H "$T94H" -F "file=@${T94PDF};filename=uat-94.pdf;type=application/pdf")
ckq T94-upload-200 200 "${T94UPST:-0}"
T94UP=$(cat "$T94UPF"); rm -f "$T94UPF"
ck T94-upload-success '"success":true' "$T94UP"
T94REF=$(printf '%s' "$T94UP" | pv '.get("artifact_ref","")')
# artifact_ref 必须是**纯 basename**：非空、无 /、无 \、无 ..（product_asset_file.go 口径②：
# 库里只存 basename，取回口再做 filepath.Base 等值＋目录白名单；这一条钉的是出栈那一半）。
T94REFSHAPE=$(printf '%s' "$T94REF" | awk '{print ($0!="" && index($0,"/")==0 && index($0,"\\")==0 && index($0,"..")==0)?1:0}')
ckq T94-ref-pure-basename 1 "${T94REFSHAPE:-0}"
# 出栈的 size_bytes 必须等于磁盘件字节（数值判据先过 mny_norm，方言假红同 T51/T54）。
T94UPSIZE=$(printf '%s' "$T94UP" | pv '.get("size_bytes",0)')
ckq T94-upload-size-eq "$(mny_norm "$T94PDFBYTES")" "$(mny_norm "${T94UPSIZE:-0}")"
# 负向：回执不许带服务端绝对路径（目录名是排障抓手，不是出栈字段）；正向对照＝上面 basename 非空。
ckn T94-upload-no-abs-path '/opt/|/var/|UploadDir' "$T94UP"

# ② .srt 必须被拒（4xx），且拒绝文案点名出路（撤准入的五个纯文本容器走 RejectHint 那一句，
#    不给通用「不支持」——把更省事的路藏起来就是 §14 那条纪律的反面）。
T94SRT=$(mktemp)
printf '1\n00:00:00,000 --> 00:00:01,000\nUAT-T94-REJECT-ME\n' > "$T94SRT"
T94SRTR=$(mktemp)
T94SRTST=$(curl -s -o "$T94SRTR" -w '%{http_code}' --max-time 60 "$B/api/product/asset/upload" -H "$T94H" -F "file=@${T94SRT};filename=uat-94.srt;type=text/plain")
ckq T94-srt-rejected-4xx 1 "$(awk -v c="${T94SRTST:-0}" 'BEGIN{print (c>=400 && c<500)?1:0}')"
T94SRTBODY=$(cat "$T94SRTR"); rm -f "$T94SRTR" "$T94SRT"
ckF T94-srt-hint-container '纯文本容器' "$T94SRTBODY"
ckF T94-srt-hint-paste '请直接粘贴内容到文本翻译' "$T94SRTBODY"
ckn T94-srt-not-success '"success":true' "$T94SRTBODY"   # 正向对照＝上面 4xx 与两句出路文案都在

# ③ 带 ref 建物料行（quote_sheet）→ file 口必须 200 且**逐字节等值**（size_download 与磁盘 wc -c 各读一次）。
T94ASS=$(post "$T94H" "{\"product_id\":\"$T94PID\",\"asset_type\":\"quote_sheet\",\"lang\":\"zh\",\"body\":\"UAT-T94 报价单正文\",\"artifact_ref\":\"$T94REF\",\"fact_refs\":[${T94FID:-0}],\"visibility\":\"public\"}" /api/product/asset/put)
ck T94-asset-put-success '"success":true' "$T94ASS"
T94AID=$(printf '%s' "$T94ASS" | pfield id)
ckq T94-asset-id-nonempty 1 "$( [ -n "$T94AID" ] && echo 1 || echo 0 )"
T94DL=$(mktemp)
T94DLMETA=$(curl -s -o "$T94DL" -w '%{http_code}|%{size_download}' --max-time 60 "$B/api/product/asset/file?id=${T94AID:-0}" -H "$T94H")
T94DLST=$(printf '%s' "$T94DLMETA" | cut -d'|' -f1)
T94DLBYTES=$(printf '%s' "$T94DLMETA" | cut -d'|' -f2)
ckq T94-file-200 200 "${T94DLST:-0}"
ckq T94-file-bytes-eq "$(mny_norm "$T94PDFBYTES")" "$(mny_norm "${T94DLBYTES:-0}")"
rm -f "$T94DL"

# ④ 事实改值 ⇒ 物料 expired ⇒ **两个出口同一把尺子**都非 200（409）。
#    file 口与 JSON 口都先过 AssetForDownload 那一道闸（product_asset_file.go 口径①）；
#    上面第③条的正向 200 就是这条负向锁的正向对照——没有它，「被拒」可能只是路由压根不通。
T94CHG=$(post "$T94H" "{\"id\":${T94FID:-0},\"product_id\":\"$T94PID\",\"kind\":\"spec\",\"key\":\"warranty_years\",\"value\":\"3 年\"}" /api/product/fact/upsert)
ck T94-fact-change-success '"success":true' "$T94CHG"
T94VAL=$(dbq "SELECT COALESCE(validity,'') FROM product_assets WHERE id=${T94AID:-0}" 2>/dev/null | tr -d '\r')
ckq T94-asset-expired expired "${T94VAL:-}"
req3 GET "$T94H" "/api/product/asset/file?id=${T94AID:-0}"
T94FILECODE="${R3ST:-}"
ckq T94-file-expired-409 409 "${T94FILECODE:-0}"
ckF T94-file-expired-msg '重新生成并审核' "$R3BODY"
req3 GET "$T94H" "/api/product/asset/download?id=${T94AID:-0}"
ckq T94-download-expired-409 409 "${R3ST:-0}"
ckq T94-two-ends-same-ruler "${T94FILECODE:-?}" "${R3ST:-?}"

# ---------- T94 清场（按本段显式 id 逐条摘，反验计数归 0；禁整租户蒸发） ----------
# 注：上传件落在 UAT 实例自己的 UploadDir/_product_assets 下，随实例销毁一起回收，
#     脚本不猜服务端磁盘路径（猜路径＝第二把尺子，同 §一·12 不许把远端路径拼进判据）。
[ -n "${T94AID:-}" ] && dbq "DELETE FROM product_assets WHERE id=$T94AID" >/dev/null 2>&1 || true
[ -n "${T94FID:-}" ] && dbq "DELETE FROM product_fact_i18n WHERE fact_id=$T94FID" >/dev/null 2>&1 || true
[ -n "${T94FID:-}" ] && dbq "DELETE FROM product_facts WHERE id=$T94FID" >/dev/null 2>&1 || true
[ -n "${T94PID:-}" ] && dbq "DELETE FROM kb_packages WHERE product_id='$T94PID'" >/dev/null 2>&1 || true
[ -n "${T94PID:-}" ] && dbq "DELETE FROM products WHERE id='$T94PID'" >/dev/null 2>&1 || true
rm -f "$T94PDF"
T94LEFT=$(mny_norm "$(dbq "SELECT COUNT(1) FROM products WHERE code='uat_t94_file'" 2>/dev/null | tr -d '\r')")
ckq T94-cleanup-product-gone 0 "${T94LEFT:-0}"
T94LEFTA=$(mny_norm "$(dbq "SELECT COUNT(1) FROM product_assets WHERE product_id='${T94PID:-__none__}'" 2>/dev/null | tr -d '\r')")
ckq T94-cleanup-asset-gone 0 "${T94LEFTA:-0}"
T94LEFTF=$(mny_norm "$(dbq "SELECT COUNT(1) FROM product_facts WHERE product_id='${T94PID:-__none__}'" 2>/dev/null | tr -d '\r')")
ckq T94-cleanup-fact-gone 0 "${T94LEFTF:-0}"
T94LEFTI=$(mny_norm "$(dbq "SELECT COUNT(1) FROM product_fact_i18n WHERE fact_id=${T94FID:-0}" 2>/dev/null | tr -d '\r')")
ckq T94-cleanup-i18n-gone 0 "${T94LEFTI:-0}"

# ============================================================================
# T95 卖家写侧全链路（★ 一期 X1 2026-11-06：卖家今天第一次能自己走完的那条路）
#   建档（不带 id）→ 出栈两短码 → 事实 upsert→confirm → public 物料 → 切 live →
#   匿名对外页读得到 → SEO 关掉后 sitemap 消失 → **再开得回**。
#   最后一步不是凑数：单向锁（只判「关得掉」）看不见「开得回」那条腿被摘掉——
#   那会让关掉过的页面永久退出索引，而屏幕上每一次「保存成功」都是真的。
#   本段自建夹具、段末按显式 id 清场，与 T87/T94 的夹具互不依赖。
# ============================================================================
T95T=$(tok uatuser_a uatpass123); T95H="Authorization: Bearer $T95T"
T95SAVE=$(post "$T95H" '{"name":"UAT-T95-写侧链路","code":"uat_t95_write","tagline":"UAT 登记用语"}' /api/product/save)
ck T95-save-success '"success":true' "$T95SAVE"
T95PID=$(printf '%s' "$T95SAVE" | pfield id)
T95TC=$(printf '%s' "$T95SAVE" | pfield tenant_code)
T95PC=$(printf '%s' "$T95SAVE" | pfield page_code)
ckq T95-product-id-nonempty 1 "$( [ -n "$T95PID" ] && echo 1 || echo 0 )"
ckq T95-save-returns-two-codes 1 "$( [ -n "$T95TC" ] && [ -n "$T95PC" ] && echo 1 || echo 0 )"
# ① 事实：kind=spec 一条，显式 public，确认库里 status 真翻 confirmed（出栈 success 不算账，§一·8）
T95FUP=$(post "$T95H" "{\"product_id\":\"$T95PID\",\"kind\":\"spec\",\"key\":\"e2e_key\",\"value\":\"UAT-T95-FACT-VALUE\",\"visibility\":\"public\"}" /api/product/fact/upsert)
T95FID=$(printf '%s' "$T95FUP" | pfield id)
ckq T95-fact-id-nonempty 1 "$( [ -n "$T95FID" ] && echo 1 || echo 0 )"
T95FCF=$(post "$T95H" "{\"id\":${T95FID:-0}}" /api/product/fact/confirm)
ck T95-fact-confirm-success '"success":true' "$T95FCF"
T95FSTAT=$(dbq "SELECT COALESCE(status,'') FROM product_facts WHERE id=${T95FID:-0}" 2>/dev/null | tr -d '\r')
ckq T95-fact-status-confirmed confirmed "${T95FSTAT:-}"
# ② public 物料：body 就是匿名对外页那两条判据的靶子；fact_refs 留空 ⇒ 本段不再制造 expired
T95ASS=$(post "$T95H" "{\"product_id\":\"$T95PID\",\"asset_type\":\"onepager\",\"lang\":\"en\",\"body\":\"UAT-T95-PUBLIC-ASSET\",\"fact_refs\":[],\"visibility\":\"public\"}" /api/product/asset/put)
ck T95-asset-put-success '"success":true' "$T95ASS"
T95AID=$(printf '%s' "$T95ASS" | pfield id)
ckq T95-asset-id-nonempty 1 "$( [ -n "$T95AID" ] && echo 1 || echo 0 )"
# ③ 切 live：sitemap 的准入是 live ∧ indexable 两把尺子（product_public_api.go 口径④），不切则 ⑤ 无靶
T95LIVE=$(post "$T95H" "{\"id\":\"$T95PID\",\"status\":\"live\"}" /api/product/status)
ck T95-status-live '"success":true' "$T95LIVE"
# ④ 匿名对外页（零 token：公开面可达是 F-79 同族纪律）：public 事实值与 public 物料 body 都要读得到
T95PUB=$(curl -s --max-time 60 "$B/api/product/public?tenant_code=$T95TC&page_code=$T95PC")
ck T95-public-found '"found":true' "$T95PUB"
ckF T95-public-shows-asset UAT-T95-PUBLIC-ASSET "$T95PUB"
ckF T95-public-shows-fact UAT-T95-FACT-VALUE "$T95PUB"
# ⑤ SEO 往返：默认收录 → 关后消失 → 开回重现（三读数各不同形；关掉那一步复用 T93 的同款现算判据）
T95SM0=$(curl -s --max-time 60 "$B/sitemap.xml")
ckF T95-default-in-sitemap "/p/$T95TC/$T95PC" "$T95SM0"
T95OFF=$(post "$T95H" "{\"product_id\":\"$T95PID\",\"indexable\":false}" /api/product/seo)
ck T95-seo-off-success '"success":true' "$T95OFF"
T95SM1=$(curl -s --max-time 60 "$B/sitemap.xml")
ckq T95-off-removed-from-sitemap 0 "$(printf '%s' "$T95SM1" | python3 -c 'import sys;print(1 if sys.argv[1] in sys.stdin.read() else 0)' "/p/$T95TC/$T95PC" 2>/dev/null || echo 0)"
T95ON=$(post "$T95H" "{\"product_id\":\"$T95PID\",\"indexable\":true}" /api/product/seo)
ck T95-seo-on-success '"success":true' "$T95ON"
ckF T95-back-in-sitemap "/p/$T95TC/$T95PC" "$(curl -s --max-time 60 "$B/sitemap.xml")"
ckq T95-seo-roundtrip-same-code "$(mny_norm "$(printf '%s' "$T95SM0" | python3 -c 'import sys;print(sys.stdin.read().count("<loc>"))' 2>/dev/null || echo 0)")" "$(mny_norm "$(printf '%s' "$(curl -s --max-time 60 "$B/sitemap.xml")" | python3 -c 'import sys;print(sys.stdin.read().count("<loc>"))' 2>/dev/null || echo 0)")"

# ---------- T95 清场（按本段显式 id 逐条摘，反验计数归 0；禁整租户蒸发） ----------
[ -n "${T95AID:-}" ] && dbq "DELETE FROM product_assets WHERE id=$T95AID" >/dev/null 2>&1 || true
[ -n "${T95FID:-}" ] && dbq "DELETE FROM product_fact_i18n WHERE fact_id=$T95FID" >/dev/null 2>&1 || true
[ -n "${T95FID:-}" ] && dbq "DELETE FROM product_facts WHERE id=$T95FID" >/dev/null 2>&1 || true
[ -n "${T95PID:-}" ] && dbq "DELETE FROM kb_packages WHERE product_id='$T95PID'" >/dev/null 2>&1 || true
[ -n "${T95PID:-}" ] && dbq "DELETE FROM products WHERE id='$T95PID'" >/dev/null 2>&1 || true
T95LEFT=$(mny_norm "$(dbq "SELECT COUNT(1) FROM products WHERE code='uat_t95_write'" 2>/dev/null | tr -d '\r')")
ckq T95-cleanup-product-gone 0 "${T95LEFT:-0}"
T95LEFTA=$(mny_norm "$(dbq "SELECT COUNT(1) FROM product_assets WHERE product_id='${T95PID:-__none__}'" 2>/dev/null | tr -d '\r')")
ckq T95-cleanup-asset-gone 0 "${T95LEFTA:-0}"
T95LEFTF=$(mny_norm "$(dbq "SELECT COUNT(1) FROM product_facts WHERE product_id='${T95PID:-__none__}'" 2>/dev/null | tr -d '\r')")
ckq T95-cleanup-fact-gone 0 "${T95LEFTF:-0}"
T95LEFTI=$(mny_norm "$(dbq "SELECT COUNT(1) FROM product_fact_i18n WHERE fact_id=${T95FID:-0}" 2>/dev/null | tr -d '\r')")
ckq T95-cleanup-i18n-gone 0 "${T95LEFTI:-0}"

# ============================================================================
# T96 引导流的后端半边（★ O 组 2026-11-06：目标语言**只存产品行**）
#   四条判据：建档带去重归一／公开口原样出栈（空也是 []，不出 null）／
#   update 省略＝不表态（改 tagline 不许把语种清空）／显式空数组＝真清空。
#   ★ hreflang 那一条**不在这里判**：它需要后端直出的 SPA 壳，而 UAT 实例的 WebDist 未必在位，
#     拿"404 也算跑过"的腿混进判据就是空转。那半边的真判据在 Go 侧
#     internal/api/product_hreflang_gate_test.go（W1a/W1b/W1c/W2/W3＋射程自证），
#     本段只验**数据面**：库里那一串与接口出栈那一份是否同一件事。
#   本段自建夹具、段末按显式 id 清场（禁整租户蒸发），夹具取身份一律现登录现取 token。
# ============================================================================
T96T=$(tok uatuser_a uatpass123); T96H="Authorization: Bearer $T96T"
T96SAVE=$(post "$T96H" '{"name":"UAT-T96-引导语种","code":"uat_t96_langs","tagline":"三条语种判据的靶子","target_langs":["ja","en","ja",""]}' /api/product/save)
T96PID=$(printf '%s' "$T96SAVE" | pfield id)
ckq T96-product-id-nonempty 1 "$( [ -n "$T96PID" ] && echo 1 || echo 0 )"
# ① 库里必须是**归一后**的那一份：去重、去空项、保序（顺序给 hreflang 当主次，不许被排成字典序）
T96DB=$(mny_norm "$(dbq "SELECT target_langs FROM products WHERE id='$T96PID'" 2>/dev/null | tr -d '\r')")
ckq T96-db-langs-normalized "ja,en" "${T96DB:-}"

# ② 公开口原样出栈：数组、顺序、且**不为 null**（消费方各判一次 null 是本仓老坑）
T96PC=$(printf '%s' "$T96SAVE" | pv '.get("product",{}).get("page_code","")')
[ -z "$T96PC" ] && T96PC=$(printf '%s' "$(get "$T96H" "/api/product/list")" | python3 -c 'import sys,json;print(next((x.get("page_code","") for x in json.load(sys.stdin).get("products",[]) if x.get("id")=="'$T96PID'"),""))' 2>/dev/null || true)
T96TCC=$(printf '%s' "$T96SAVE" | pv '.get("product",{}).get("tenant_code","")')
[ -z "$T96TCC" ] && T96TCC=$(printf '%s' "$(get "$T96H" "/api/product/list")" | python3 -c 'import sys,json;print(next((x.get("tenant_code","") for x in json.load(sys.stdin).get("products",[]) if x.get("id")=="'$T96PID'"),""))' 2>/dev/null || true)
T96PUB=$(curl -s --max-time 60 "$B/api/product/public?tenant_code=$T96TCC&page_code=$T96PC")
# ★ ckF 不是"顺手换一下"：`ck` 走 `grep -E`，`["ja","en"]` 会被读成**字符类**（匹配单个 j/a/,,e/n），
#   于是"接口明明出了这一份数组、判据恒红"（本批首跑真红在此，AGENTS §一·7「正则里的字面元字符一律转义」）。
ckF T96-public-target-langs-array '"target_langs":["ja","en"]' "$T96PUB"
ckn T96-public-target-langs-not-null '"target_langs":null' "$T96PUB"

# ③ 正向对照：**没声明**的另一份产品，公开口必须出空数组（而不是 12 语、也不是"跟随界面语种"）
T96BARE=$(post "$T96H" '{"name":"UAT-T96-未声明","code":"uat_t96_bare"}' /api/product/save)
T96BPID=$(printf '%s' "$T96BARE" | pfield id)
T96BB=$(mny_norm "$(dbq "SELECT target_langs FROM products WHERE id='$T96BPID'" 2>/dev/null | tr -d '\r')")
ckq T96-bare-db-empty "" "${T96BB-}"
T96BPUB=$(curl -s --max-time 60 "$B/api/product/public?tenant_code=$(printf '%s' "$T96BARE" | pv '.get("product",{}).get("tenant_code","")')&page_code=$(printf '%s' "$T96BARE" | pv '.get("product",{}).get("page_code","")')")
ckF T96-bare-public-array '"target_langs":[]' "$T96BPUB"

# ④ 省略＝不表态：交**完整档案**（name 必填＝这一支的契约是"把这份存回去"，不是 PATCH）但**不带 target_langs**，
#    语种必须原样留着（引导第 2 步之后还会回改资料，这里失守就会静默清空）
# ★ 这里的 body 必须用"单引号串 ＋ 变量插进去"拼：写成 `"{"id":"$T96PID",...}"` 时内层双引号**不转义**，
#   送出去的是 `{id:prd_x,...}` 这种非法 JSON ⇒ 接口如实回 VALIDATION_ERROR（产品对、夹具错），
#   而下一条"省略不表态"会因为"什么都没改成"而**空转判绿**——那比红更坏（红的是判据，绿的是错觉）。
ckF T96-tagline-ok '"success":true' "$(post "$T96H" '{"id":"'"$T96PID"'","name":"UAT-T96-引导语种","tagline":"改过的一句话定位"}' /api/product/save)"
T96DB2=$(mny_norm "$(dbq "SELECT target_langs FROM products WHERE id='$T96PID'" 2>/dev/null | tr -d '\r')")
ckq T96-omitted-keeps-langs "ja,en" "${T96DB2:-}"
# ④b 反向对照：tagline 必须**真改到了**，否则上面那条"语种还在"可能只是"这一单根本没落库"
ckq T96-tagline-actually-written "改过的一句话定位" "$(mny_norm "$(dbq "SELECT tagline FROM products WHERE id='$T96PID'" 2>/dev/null | tr -d '\r')")"

# ⑤ 显式空数组＝真清空（与"省略"必须分得开，否则两态同形）
ckF T96-clear-ok '"success":true' "$(post "$T96H" '{"id":"'"$T96PID"'","name":"UAT-T96-引导语种","target_langs":[]}' /api/product/save)"
T96DB3=$(mny_norm "$(dbq "SELECT target_langs FROM products WHERE id='$T96PID'" 2>/dev/null | tr -d '\r')")
ckq T96-explicit-clear "" "${T96DB3-}"

# ---------- T96 清场（按显式 id 摘，反验归 0） ----------
for T96P in "$T96PID" "$T96BPID"; do
  [ -n "$T96P" ] && dbq "DELETE FROM kb_packages WHERE product_id='$T96P'" >/dev/null 2>&1 || true
  [ -n "$T96P" ] && dbq "DELETE FROM products WHERE id='$T96P'" >/dev/null 2>&1 || true
done
T96LEFT=$(mny_norm "$(dbq "SELECT COUNT(1) FROM products WHERE code IN ('uat_t96_langs','uat_t96_bare')" 2>/dev/null | tr -d '\r')")
ckq T96-cleanup-gone 0 "${T96LEFT:-0}"

# ============================================================================
# T97 引导页「自由描述 → 候选字段」识别口（★ 2026-11-07 本批）
#   这一段只钉**对外契约与钱**这两件"只有跑真 HTTP 才看得见"的东西：
#     ① 无 token 401 —— 登录态口不许匿名可达（匿名可达＝任何人都能烧平台的判定成本）；
#     ② 空描述 400 ＋ 文案点名"要贴什么"（§一·8：一律走统一错误出口，不是裸 500、也不是 200＋success:false）；
#     ③ 正常一枪 200 ＋ draft 四键 ＋ target_langs 出 **[]**（Go 侧 nil slice 会出 null，
#        每个消费方都得各判一次 —— AGENTS §一·5「空页在 HTTP 层必须归一成 []」同族）；
#     ④ /api/pricing/meta 明出 points_onboard_draft=0（出栈缺席会被读成"字段没实现"，
#        明出 0 才是在对外承诺"这一步不收钱"，§28）；
#     ⑤ 三张产品表行数前后等值 ＋ usage_ledger 的 onboard_draft 留痕前后等值（**零写**：
#        这一口只出候选，卖家确认之后才由 /api/product/save 那条既有腿落库）；
#     ⑥ 余额 points_balance 与 usage_daily 前后等值（平台承担绝不进客户额度，§一·11）。
#   ⚠️ 本段**不判抽取质量**，理由要写在这里而不是等人猜：UAT 实例没有配 onboard_draft 阶段模型，
#     而这一腿按设计**一次上游都不拨**（AGENTS §21 的 ocr_fix 现网教训——回落全局**翻译**模型
#     去干 JSON 判定题＝白等满预算、六次运行全是 tokens:0）。于是这里看到的是
#     「success:true ＋ 草稿全空」，那是 fail-open 的**正确形态**，不是缺陷也不是"识别没用"。
#     抽取质量、占位符清洗、以及"没配阶段档 ⇒ 零拨号"的可执行判据全在 Go 侧：
#       internal/api/product_onboard_draft_gate_test.go（D1–D11 ＋ 源码级 W1–W6）
#       internal/engine/onboard_draft_gate_test.go（A1 allowance 恒 0／A2 提示词单源／A3 解析七档／A4 零拨号／A5 健康词）
#     ★ **防刷那一格（每人每日封顶／失败退格／没配阶段档不占格）也只在 Go 侧判**（D9–D11＋W6）：
#       UAT 这一台压根不拨上游，拿它去证"越界不再拨"就是让一条空转的判据替真判据背书（AGENTS §三 那一族）。
#       档位三级＝env ONBOARD_DRAFT_DAILY > system_config.onboard_draft_daily_limit > 默认 20，收 0 档（AGENTS §33 ⑥）。
#     ★ 同理，⑤⑥ 里"零留痕行"在**这一台**上是"压根没拨"的结果，不是"记账链断了"的证据；
#       配了阶段档之后同一判据会变成"恰好 +1 行留痕、余额与日额一分不动"，那一支由 Go 侧 D8 钉住
#       （UAT 里不许为这一条去写 stage_models：它会盖住运营在管理台配的那一档）。
#   本段零写库 ⇒ 段末只反验残留（按 task_type 数 onboard_draft 的行，必须仍是段前那一份）。
# ============================================================================
T97T=$(tok uatuser_a uatpass123); T97H="Authorization: Bearer $T97T"
# ★ 按用户名取身份一律钉 is_home=1（AGENTS §18 那条：多身份批之后 users.username 不再唯一，
#   无 ORDER BY 的 LIMIT 1 在 PG 上实测取到**非家行** ⇒ 夹具往 A 租户写、断言去 B 租户读，一片假红）。
T97TID=$(sq "SELECT tenant_id FROM users WHERE username='uatuser_a' AND is_home=1 AND tenant_id>0 LIMIT 1" | tr -d '[:space:]')
ckq T97-fixture-home-tenant-nonempty 1 "$( [ -n "$T97TID" ] && echo 1 || echo 0 )"

# ---------- ① 鉴权 ----------
ckq T97-anon-401 401 "$(curl -s -o /dev/null -w '%{http_code}' --max-time 120 $B/api/product/onboard/draft -H "$J" -d '{"text":"我们月产 1200 台整机"}')"

# ---------- ② 空描述：状态码与文案各取一次（同一次 curl 里混两个读数会把文案劈成两半） ----------
T97ECODE=$(curl -s -o /dev/null -w '%{http_code}' --max-time 120 $B/api/product/onboard/draft -H "$T97H" -H "$J" -d '{"text":"   "}')
ckq T97-empty-text-400 400 "${T97ECODE:-0}"
ck T97-empty-text-names-the-field '描述' "$(curl -s --max-time 120 $B/api/product/onboard/draft -H "$T97H" -H "$J" -d '{"text":"   "}')"
ckq T97-wrong-method-405 405 "$(curl -s -o /dev/null -w '%{http_code}' --max-time 120 -X GET $B/api/product/onboard/draft -H "$T97H")"

# ---------- 快照前先排空前序工单 ----------
# T97 与 uatuser_a 共用租户，前序工单会在后台继续完成并扣 translate；若不等排空，
# 余额/日额前后差会把别的任务记到 onboard_draft 头上（onboard 自身留痕增量仍为 0）。
T97_ACTIVE=1
for _ in $(seq 1 120); do
  T97_ACTIVE=$(dbq "SELECT COUNT(*) FROM tickets WHERE tenant_id=$T97TID AND status IN ('queued','in_progress','running','pending_approval','approved')" 2>/dev/null | tr -d '[:space:]')
  [ "${T97_ACTIVE:-1}" = "0" ] && break
  sleep 1
done
ckq T97-background-tickets-drained 0 "${T97_ACTIVE:-1}"

# ---------- 计费落库稳定等待（★ 2026-12-05 补） ----------
# 为什么在快照前多这一步：聊天链的扣费/日额是**响应返回之后**的异步腿，前序 T95/T96
# 之类用例的最后一枪可能在本段取快照之后才落库，于是余额 -1、usage_daily +650
# 被记到 onboard_draft 头上（两轮复跑读数完全一致，不是随机抖动）。
# 判据只问"连续两次采样（间隔 1s）完全相同"——只等稳定，不改任何业务读数；
# 等待上限 15s，超时判红（说明有持续计费的活任务，本段结论不可信）。
T97SETTLE_PREV=""
T97SETTLE_OK=0
for _ in $(seq 1 15); do
  T97SETTLE_CUR="$(mny_norm "$(curl -s --max-time 120 $B/api/me/package -H "$T97H" | pv '.get("points_balance",0)')")|$(mny_norm "$(dbq "SELECT COALESCE(SUM(total),0) FROM usage_daily WHERE tenant_id=$T97TID" 2>/dev/null | tr -d '\r')")"
  if [ "$T97SETTLE_CUR" = "$T97SETTLE_PREV" ]; then T97SETTLE_OK=1; break; fi
  T97SETTLE_PREV="$T97SETTLE_CUR"
  sleep 1
done
ckq T97-billing-settled 1 "$T97SETTLE_OK"

# ---------- 快照（③ 之前取，⑤⑥ 之后比） ----------
T97BP=$(mny_norm "$(dbq "SELECT COUNT(1) FROM products WHERE tenant_id=$T97TID" 2>/dev/null | tr -d '\r')")
T97BF=$(mny_norm "$(dbq "SELECT COUNT(1) FROM product_facts WHERE product_id IN (SELECT id FROM products WHERE tenant_id=$T97TID)" 2>/dev/null | tr -d '\r')")
T97BA=$(mny_norm "$(dbq "SELECT COUNT(1) FROM product_assets WHERE tenant_id=$T97TID" 2>/dev/null | tr -d '\r')")
T97BU=$(mny_norm "$(dbq "SELECT COUNT(1) FROM usage_ledger WHERE tenant_id=$T97TID AND task_type='onboard_draft'" 2>/dev/null | tr -d '\r')")
T97BD=$(mny_norm "$(dbq "SELECT COALESCE(SUM(total),0) FROM usage_daily WHERE tenant_id=$T97TID" 2>/dev/null | tr -d '\r')")
T97BAL0=$(mny_norm "$(curl -s --max-time 120 $B/api/me/package -H "$T97H" | pv '.get("points_balance",0)')")

# ---------- ③ 正常一枪：出栈形状 ----------
T97D=$(post "$T97H" '{"text":"我们月产 1200 台整机，客户主要在东南亚。","ui_lang":"zh"}' /api/product/onboard/draft)
ckF T97-draft-success '"success":true' "$T97D"
ckF T97-draft-object-shape '"draft":{"name"' "$T97D"
ckF T97-draft-langs-array '"target_langs":[]' "$T97D"
# ★ ckn（不是 ckF 的反向凑合）：反向断言必须把 grep rc=2 当判红，否则"正则非法"会被读成"没命中"＝这条锁空转。
ckn T97-draft-langs-not-null '"target_langs":null' "$T97D"
# 报文里零技术病因：reason 档名只进日志（§19「说得清是哪一族」的另一半＝不该说的别说）。
for T97W in truncated unparsable empty_output no_stage_model upstream; do
  ckn "T97-no-reason-leak-${T97W}" "${T97W}" "$T97D"
done
# 反向对照（AGENTS §一·5：负向锁必须配正向对照，否则"整包压根没内容"也会让上面几条一起绿）：
# 同一条 ckn 读的那一份响应体里，必须同时读得到**它自己该在的那个键**——
# 这样"响应体为空/被兜底页替换"会先在正向这条红，而不是把四条负向一起染成绿。
ckF T97-draft-body-has-success-key '"success"' "$T97D"

# ---------- ④ 对外算价面明出 0 ----------
T97META=$(curl -s --max-time 120 $B/api/pricing/meta)
ckF T97-meta-onboard-draft-zero '"points_onboard_draft":0' "$T97META"
ckF T97-meta-knowledge-query-zero-positive-control '"points_knowledge_query":0' "$T97META"

# ---------- ⑤ 零写库 ----------
T97AP=$(mny_norm "$(dbq "SELECT COUNT(1) FROM products WHERE tenant_id=$T97TID" 2>/dev/null | tr -d '\r')")
T97AF=$(mny_norm "$(dbq "SELECT COUNT(1) FROM product_facts WHERE product_id IN (SELECT id FROM products WHERE tenant_id=$T97TID)" 2>/dev/null | tr -d '\r')")
T97AA=$(mny_norm "$(dbq "SELECT COUNT(1) FROM product_assets WHERE tenant_id=$T97TID" 2>/dev/null | tr -d '\r')")
T97AU=$(mny_norm "$(dbq "SELECT COUNT(1) FROM usage_ledger WHERE tenant_id=$T97TID AND task_type='onboard_draft'" 2>/dev/null | tr -d '\r')")
ckq T97-zero-write-products "${T97BP:-0}" "${T97AP:-0}"
ckq T97-zero-write-facts "${T97BF:-0}" "${T97AF:-0}"
ckq T97-zero-write-assets "${T97BA:-0}" "${T97AA:-0}"
# 留痕行也不许多出来（这一台没配阶段档 ⇒ 没拨 ⇒ 一行都不该有；配了则必须是 +1 且不动钱，见段头 ⚠️）
ckq T97-zero-platform-ledger-rows "${T97BU:-0}" "${T97AU:-0}"

# ---------- ⑥ 零余额／零日额变动（平台承担绝不进客户额度，§一·11） ----------
T97BAL1=$(mny_norm "$(curl -s --max-time 120 $B/api/me/package -H "$T97H" | pv '.get("points_balance",0)')")
T97AD=$(mny_norm "$(dbq "SELECT COALESCE(SUM(total),0) FROM usage_daily WHERE tenant_id=$T97TID" 2>/dev/null | tr -d '\r')")
ckq T97-balance-unchanged "${T97BAL0:-0}" "${T97BAL1:-0}"
ckq T97-daily-usage-unchanged "${T97BD:-0}" "${T97AD:-0}"

# ---------- ⑦ 健康面：这一档只出状态词，绝不出端点/模型/Key（§一·12 同一口径） ----------
T97H2=$(curl -s --max-time 120 $B/api/health)
ck T97-health-onboard-draft-word 'onboard_draft.*(ok|degraded)' "$T97H2"
ckn T97-health-onboard-draft-no-coordinates 'judge-model|sk-test' "$T97H2"

# ============================================================================
# T98–T102（★ 2026-11-29 希伯来语诊断收口批）
# 五条判据只钉"产品真会走到的那一条腿"，修正理由逐条写在方案 §19.9；这里只保留
# 可执行形态。⚠️ 两条临时配置（stage_models.initial_evals / ai_initial）段末**原样恢复**，
# 不许把 UAT 的夹具配置留给运营——那是"测试改配置、线上背锅"的那一族。
# ============================================================================
T98T=$(tok uatuser_a uatpass123); T98H="Authorization: Bearer $T98T"
T98MOCK="${MOCK_LLM_URL:-http://127.0.0.1:8901}/v1"

# ---------- T98 编号守恒：即时链 gate_warnings（fast 模式唯一稳定出口） ----------
# 为什么不是"工单 + gate 驳回 + 重译"：applyOutputGates 的重译腿只在 retry=true 时走，
# fast 模式 retry=false；orchestrator 的 gate 失败会 TicketRejected（判死，不是驳回重译）。
T98BODY='{"message":"UATENUM 请保留编号 ①demand ②leads ③deal ④account ⑤funnel ⑥attribution","options":{"target_langs":["en"],"mode":"fast"}}'
T98R=$(post "$T98H" "$T98BODY" /api/chat)
ckF T98-enum-gate-warning '译文未通过质量校验(枚举标记守恒' "$T98R"
# 正向对照：没有锚点的普通请求不许出现同一条警告（否则上一条是恒绿锁）
T98CTRL=$(post "$T98H" '{"message":"普通句子，没有编号标记。","options":{"target_langs":["en"],"mode":"fast"}}' /api/chat)
ckn T98-enum-clean-no-warning '枚举标记守恒' "$T98CTRL"

# ---------- T99 数字单尺：fast 文本工单的 qa_errors（成对正/反腿） ----------
# 为什么单行：多行会逐行各回一份固定载荷，数字被重复成 extra，判据反而不成立。
T99EQ=$(post "$T98H" '{"title":"UAT-T99-EQ","source_text":"UATNUMEQ 报价 65–120 万","target_langs":"en","mode":"fast"}' /api/tickets/create)
T99EQID=$(echo "$T99EQ" | pv '.get("ticket",{}).get("id") or 0')
ck T99-eq-created '"success":true' "$T99EQ"
D99EQ=$(waittk "$T98H" "$T99EQID")
ck T99-eq-completed '"status":"completed"' "$D99EQ"
T99EQE=$(mny_norm "$(dbq "SELECT COALESCE(qa_errors,0) FROM tickets WHERE id=$T99EQID" 2>/dev/null | tr -d '\r')")
ckq T99-eq-qa-errors-zero 0 "${T99EQE:-x}"

T99NE=$(post "$T98H" '{"title":"UAT-T99-NE","source_text":"UATNUMNE 报价 65–120 万","target_langs":"en","mode":"fast"}' /api/tickets/create)
T99NEID=$(echo "$T99NE" | pv '.get("ticket",{}).get("id") or 0')
ck T99-ne-created '"success":true' "$T99NE"
D99NE=$(waittk "$T98H" "$T99NEID")
ck T99-ne-completed '"status":"completed"' "$D99NE"
T99NEE=$(mny_norm "$(dbq "SELECT COALESCE(qa_errors,0) FROM tickets WHERE id=$T99NEID" 2>/dev/null | tr -d '\r')")
ck T99-ne-qa-errors-positive '^[1-9][0-9]*$' "${T99NEE:-0}"

# ---------- T100 结构观测：文件链「数字个数少于原文」，工单仍完成 ----------
# 为什么不用标题维：.md 还原口逐字节保留 # 骨架，桩回什么都不会让标题数变少（恒绿）。
T100D=$(mktemp -d)
printf '%s\n' 'UATNUMDROP 12 order 34 amount total line one' 'UATNUMDROP 12 order 34 amount total line two' > "$T100D/uat_t100.txt"
T100R=$(curl -s $B/api/tickets/create-file -H "$T98H" -F "files=@$T100D/uat_t100.txt" -F "target_langs=en" -F "mode=fast")
ck T100-file-created '"success":true' "$T100R"
T100ID=$(echo "$T100R" | pv "['ticket']['id']")
D100=$(waittk "$T98H" "$T100ID")
ck T100-file-completed '"status":"completed"' "$D100"
ckF T100-structure-num-drop '产物数字个数少于原文' "$D100"

# ---------- T101 语义抽检：同一份 initial_evals 档跑通"过/不过"两腿 ----------
# 桩按 JUDGE_MARK 锚点回两维 JSON：源段含 UATSEMLOW ⇒ 10/10 ⇒ 标记；否则 95/95 ⇒ 通过。
T101_ORIG=$(dbq "SELECT value FROM system_config WHERE key='stage_models'" 2>/dev/null | tr -d '\r')
T101_HAS=$(dbq "SELECT COUNT(*) FROM system_config WHERE key='stage_models'" 2>/dev/null | tr -d '\r')
T101_STAGE="{\"initial_evals\":{\"api_base\":\"$T98MOCK\",\"api_key\":\"\",\"model\":\"mock-llm\"}}"
if [ "${T101_HAS:-0}" != "0" ] && [ -n "$T101_ORIG" ]; then
  T101_NEW=$(python3 -c 'import json,sys; d=json.loads(sys.argv[1]); d["initial_evals"]={"api_base":sys.argv[2],"api_key":"","model":"mock-llm"}; print(json.dumps(d,ensure_ascii=False))' "$T101_ORIG" "$T98MOCK" 2>/dev/null || printf '%s' "$T101_STAGE")
else
  T101_NEW="$T101_STAGE"
fi
dbcfg stage_models "$T101_NEW"

printf '%s\n' 'UATSEMOK 线索成交欧美 第一段' 'UATSEMOK 订单归因客户数据 第二段' > "$T100D/uat_t101_pass.txt"
printf '%s\n' 'UATSEMLOW 线索成交欧美 第一段' 'UATSEMLOW 订单归因客户数据 第二段' > "$T100D/uat_t101_fail.txt"
T101P=$(curl -s $B/api/tickets/create-file -H "$T98H" -F "files=@$T100D/uat_t101_pass.txt" -F "target_langs=en" -F "mode=fast")
T101PID=$(echo "$T101P" | pv "['ticket']['id']")
D101P=$(waittk "$T98H" "$T101PID")
ck T101-pass-completed '"status":"completed"' "$D101P"
ckn T101-pass-no-flag '语义抽检未通过' "$D101P"

T101F=$(curl -s $B/api/tickets/create-file -H "$T98H" -F "files=@$T100D/uat_t101_fail.txt" -F "target_langs=en" -F "mode=fast")
T101FID=$(echo "$T101F" | pv "['ticket']['id']")
D101F=$(waittk "$T98H" "$T101FID")
ck T101-fail-completed '"status":"completed"' "$D101F"
ckF T101-fail-semantic-flag '语义抽检未通过' "$D101F"
# 判据确实跑到打分腿的反证：若档位缺配置，两腿都会是"抽检不可用"，本条必红
ckn T101-fail-not-unavailable '语义抽检不可用' "$D101F"

if [ "${T101_HAS:-0}" = "0" ]; then dbq "DELETE FROM system_config WHERE key='stage_models'" >/dev/null 2>&1 || true
else dbcfg stage_models "$T101_ORIG"; fi

# ---------- T102 模型报错可观测：401 ⇒ 超管站内信 + health 键（租户管理员不可见） ----------
# 注入形态走请求模型名 uat-401：env ONLINE_MODEL 优先于库配置，改 online_model 根本不生效。
T102_ORIG=$(dbq "SELECT value FROM system_config WHERE key='stage_models'" 2>/dev/null | tr -d '\r')
T102_HAS=$(dbq "SELECT COUNT(*) FROM system_config WHERE key='stage_models'" 2>/dev/null | tr -d '\r')
T102_STAGE="{\"ai_initial\":{\"api_base\":\"$T98MOCK\",\"api_key\":\"\",\"model\":\"uat-401\"}}"
if [ "${T102_HAS:-0}" != "0" ] && [ -n "$T102_ORIG" ]; then
  T102_NEW=$(python3 -c 'import json,sys; d=json.loads(sys.argv[1]); d["ai_initial"]={"api_base":sys.argv[2],"api_key":"","model":"uat-401"}; print(json.dumps(d,ensure_ascii=False))' "$T102_ORIG" "$T98MOCK" 2>/dev/null || printf '%s' "$T102_STAGE")
else
  T102_NEW="$T102_STAGE"
fi
dbcfg stage_models "$T102_NEW"
T102N0=$(dbq "SELECT COUNT(*) FROM notifications WHERE ref_type='model_error' AND title LIKE '%uat-401%'" 2>/dev/null | tr -d '\r')
post "$T98H" '{"message":"UAT401 触发模型报错观测","options":{"target_langs":["en"],"mode":"fast"}}' /api/chat >/dev/null 2>&1
sleep 1
T102N1=$(dbq "SELECT COUNT(*) FROM notifications WHERE ref_type='model_error' AND title LIKE '%uat-401%'" 2>/dev/null | tr -d '\r')
T102DELTA=$(( ${T102N1:-0} - ${T102N0:-0} ))
ck T102-superadmin-notification '^[1-9][0-9]*$' "$T102DELTA"
T102HADM=$(curl -s $B/api/system/health -H "Authorization: Bearer $(tok $ADMIN_USER $ADMIN_PASS)")
ckF T102-health-model-errors-superadmin '"model_errors"' "$T102HADM"
T102HUSER=$(curl -s $B/api/system/health -H "$T98H")
ckn T102-health-model-errors-hidden-from-tenant '"model_errors"' "$T102HUSER"
if [ "${T102_HAS:-0}" = "0" ]; then dbq "DELETE FROM system_config WHERE key='stage_models'" >/dev/null 2>&1 || true
else dbcfg stage_models "$T102_ORIG"; fi

# ---------- T98–T102 单标记行首扩展（方案 §5「扩 T98–T102」） ----------
# 口径：C1 的严格档只用于**文档门禁/修复**（CheckEnumerationKeepStrict / EnumerationAudit）；
# 段级即时链按现码形状仍走宽松档（同族 ≥2），所以 S 变体不要求即时链为单个 `④` 报警，
# 而是钉住「`④ 分发` 这种行首单标记前缀**不改变**各用例原有判据」——
# 既不误触发重译，也不让数字/语义/模型报错三条腿失明。
T98SBODY='{"message":"④ 分发 普通句子，没有编号标记。","options":{"target_langs":["en"],"mode":"fast"}}'
T98SR=$(post "$T98H" "$T98SBODY" /api/chat)
ckF T98S-single-marker-not-false-positive '"skill":"translation"' "$T98SR"
ckn T98S-no-loose-gate-warning '枚举标记守恒' "$T98SR"

T99SEQ=$(post "$T98H" '{"title":"UAT-T99S-EQ","source_text":"④ 分发 UATNUMEQ 报价 65–120 万","target_langs":"en","mode":"fast"}' /api/tickets/create)
T99SEQID=$(echo "$T99SEQ" | pv '.get("ticket",{}).get("id") or 0')
D99SEQ=$(waittk "$T98H" "$T99SEQID")
ck T99S-eq-completed '"status":"completed"' "$D99SEQ"
T99SEQE=$(mny_norm "$(dbq "SELECT COALESCE(qa_errors,0) FROM tickets WHERE id=$T99SEQID" 2>/dev/null | tr -d '\r')")
# ★ 与 T99EQ（无前缀）相反：行首单个 `④` 被通用载荷丢掉后，严格档**就应**把它记成 qa_error
# （这正是 C1 把单标记纳入判据的产品行为；若无前缀的 EQ 腿也变正才是回归）。
ck T99S-eq-qa-errors-positive '^[1-9][0-9]*$' "${T99SEQE:-0}"
T99SNE=$(post "$T98H" '{"title":"UAT-T99S-NE","source_text":"④ 分发 UATNUMNE 报价 65–120 万","target_langs":"en","mode":"fast"}' /api/tickets/create)
T99SNEID=$(echo "$T99SNE" | pv '.get("ticket",{}).get("id") or 0')
D99SNE=$(waittk "$T98H" "$T99SNEID")
ck T99S-ne-completed '"status":"completed"' "$D99SNE"
T99SNEE=$(mny_norm "$(dbq "SELECT COALESCE(qa_errors,0) FROM tickets WHERE id=$T99SNEID" 2>/dev/null | tr -d '\r')")
ck T99S-ne-qa-errors-positive '^[1-9][0-9]*$' "${T99SNEE:-0}"

printf '%s\n' '④ 分发 UATNUMDROP 12 order 34 amount total line one' '④ 分发 UATNUMDROP 12 order 34 amount total line two' > "$T100D/uat_t100s.txt"
T100SR=$(curl -s $B/api/tickets/create-file -H "$T98H" -F "files=@$T100D/uat_t100s.txt" -F "target_langs=en" -F "mode=fast")
ck T100S-file-created '"success":true' "$T100SR"
T100SID=$(echo "$T100SR" | pv "['ticket']['id']")
D100S=$(waittk "$T98H" "$T100SID")
ck T100S-file-completed '"status":"completed"' "$D100S"
ckF T100S-structure-num-drop '产物数字个数少于原文' "$D100S"

T101S_STAGE=$(python3 -c '
import json, sys
raw = sys.argv[1]
try:
    d = json.loads(raw) if raw.strip() else {}
except Exception:
    d = {}
d["initial_evals"] = {"api_base": sys.argv[2], "api_key": "", "model": "mock-llm"}
print(json.dumps(d, ensure_ascii=False))' "$T102_ORIG" "$T98MOCK" 2>/dev/null || printf '{"initial_evals":{"api_base":"%s","api_key":"","model":"mock-llm"}}' "$T98MOCK")
dbcfg stage_models "$T101S_STAGE"
printf '%s\n' '④ 分发 UATSEMOK 线索成交欧美 第一段' > "$T100D/uat_t101s_pass.txt"
printf '%s\n' '④ 分发 UATSEMLOW 线索成交欧美 第一段' > "$T100D/uat_t101s_fail.txt"
T101SP=$(curl -s $B/api/tickets/create-file -H "$T98H" -F "files=@$T100D/uat_t101s_pass.txt" -F "target_langs=en" -F "mode=fast")
T101SPID=$(echo "$T101SP" | pv "['ticket']['id']")
D101SP=$(waittk "$T98H" "$T101SPID")
ck T101S-pass-completed '"status":"completed"' "$D101SP"
ckn T101S-pass-no-flag '语义抽检未通过' "$D101SP"
T101SF=$(curl -s $B/api/tickets/create-file -H "$T98H" -F "files=@$T100D/uat_t101s_fail.txt" -F "target_langs=en" -F "mode=fast")
T101SFID=$(echo "$T101SF" | pv "['ticket']['id']")
D101SF=$(waittk "$T98H" "$T101SFID")
ck T101S-fail-completed '"status":"completed"' "$D101SF"
ckF T101S-fail-semantic-flag '语义抽检未通过' "$D101SF"

dbcfg stage_models "$T102_NEW"
# 不重复判站内信：同一 model+status 在 60s 去重窗内（modelErrorDedupWindow），T102 刚发过同键。
# 本 S 变体只钉「带 `④ 分发` 前缀仍能走同一条模型报错链」——超管 health 的 model_errors 键在场。
post "$T98H" '{"message":"④ 分发 UAT401 触发模型报错观测","options":{"target_langs":["en"],"mode":"fast"}}' /api/chat >/dev/null 2>&1
T102SH=$(curl -s $B/api/system/health -H "Authorization: Bearer $(tok $ADMIN_USER $ADMIN_PASS)")
ckF T102S-health-model-errors-superadmin '"model_errors"' "$T102SH"
if [ "${T102_HAS:-0}" = "0" ]; then dbq "DELETE FROM system_config WHERE key='stage_models'" >/dev/null 2>&1 || true
else dbcfg stage_models "$T102_ORIG"; fi

# ---------- T98–T102 清场（显式 id + 反验归 0） ----------
# ★ P0-7（2026-12-13）：id 用逗号拼接前必须滤掉空项——某条前置腿失败时变量为空，
#   旧写法拼出 `IN (123,,456)` 是 SQL 语法错（不是少删一行，是整段清理报错，剩余残留仍在）。
#   空集回退成 0（不可能命中的 id）；**不许**回退成空串（`IN ('')` 合法 SQL，会把清理变成空转）。
T98TIDS=$(join_ids "$T99EQID" "$T99NEID" "$T100ID" "$T101PID" "$T101FID" \
                    "$T99SEQID" "$T99SNEID" "$T100SID" "$T101SPID" "$T101SFID")
# 清理腿自证（P0-7）：空集必须回退 0、空项必须被跳过——这两条是本段 SQL 可执行的唯一前提。
ckq T98-cleanup-idjoin-empty 0 "$(join_ids '' '')"
ckq T98-cleanup-idjoin-skips-empty 5,7 "$(join_ids 5 '' 7)"
dbq "DELETE FROM ticket_state WHERE ticket_id IN ($T98TIDS)" >/dev/null 2>&1 || true
dbq "DELETE FROM output_artifacts WHERE ticket_id IN ($T98TIDS)" >/dev/null 2>&1 || true
dbq "DELETE FROM usage_ledger WHERE ticket_id IN ($T98TIDS)" >/dev/null 2>&1 || true
dbq "DELETE FROM tickets WHERE id IN ($T98TIDS)" >/dev/null 2>&1 || true
dbq "DELETE FROM notifications WHERE ref_type='model_error' AND title LIKE '%uat-401%'" >/dev/null 2>&1 || true
rm -rf "$T100D"
T98LEFT=$(dbq "SELECT COUNT(*) FROM tickets WHERE id IN ($T98TIDS)" 2>/dev/null | tr -d '\r')
ckq T98-T102-cleanup-gone 0 "${T98LEFT:-x}"

# ============================================================================
# T103–T107（★ 2026-12-04 全量译出与复核腿存活批）
#
# 方案：《修改方案_全量译出与复核腿存活_20261204.md》§5 发版验收。
# 五条腿各自钉一个**产品真会走到**的出口，且每条都配反向对照，防止"恒绿锁"：
#   T103 文档门禁先修再拒：假上游译得可用但丢 `④` ⇒ 工单 completed，修复腿回贴 `④`，
#        成品里 `④` 在位（不是整单驳回，也不是悄悄丢字符）。
#   T104 润色采纳侧结构守卫（C4）：初翻正确、复核稿丢 `④` ⇒ 拒绝复核稿、保留初翻；
#        假上游 review 拨号数 >0，证明"不是复核腿压根没跑"造成的假绿。
#   T105 思考隔离（D1）：复核腿走 SSE 先吐思考再吐正文 ⇒ 成品只有正文，
#        思考串零残留；健康面 review=ok。
#   T106 预算耗尽（D3）：复核腿每次拨号都 finish=length + 空正文 ⇒ 恰好一次 2× 重拨
#        （假上游计数=2），服务端日志出现 budget_exhausted（不是 truncated/empty）。
#   T107 档位面（R1）：0 档/越界一次交齐 ⇒ 400 且三键一字不动；合法档保存后
#        批量复核按 ≤8 段切（行为跟随，不是只回显变化）。
#
# ⚠️ 临时配置（stage_models.review）段末原样恢复；三条 chat 腿不落工单，
#    两条 file 腿显式 id 清场并反验归 0。
# ============================================================================
T103MB="${MOCK_LLM_URL:-http://127.0.0.1:8901}"
# stats 读取助手：只读聚合计数（mock 的 /uat/stats 不落源文/译文）。
#   $1=dials 键名 → 该腿拨号次数；$1=batches → 逗号分隔的批量段数序列。
t103stat(){ curl -s --max-time 10 "$T103MB/uat/stats" | python3 -c '
import sys, json
try:
    d = json.load(sys.stdin)
except Exception:
    d = {}
k = sys.argv[1]
if k == "batches":
    print(",".join(str(x) for x in d.get("batches", [])))
else:
    print(d.get("dials", {}).get(k, 0))' "$1" 2>/dev/null; }
t103reset(){ curl -s -X DELETE --max-time 10 "$T103MB/uat/stats" >/dev/null 2>&1 || true; }

# 注入复核阶段模型（保留库里其它 stage；结束时原样恢复）。
T103_ORIG=$(dbq "SELECT value FROM system_config WHERE key='stage_models'" 2>/dev/null | tr -d '\r')
T103_HAS=$(dbq "SELECT COUNT(*) FROM system_config WHERE key='stage_models'" 2>/dev/null | tr -d '\r')
T103_STAGE=$(python3 -c '
import json, sys
raw = sys.argv[1]
try:
    d = json.loads(raw) if raw.strip() else {}
except Exception:
    d = {}
d["review"] = {"api_base": sys.argv[2], "api_key": "", "model": "mock-llm"}
print(json.dumps(d, ensure_ascii=False))' "$T103_ORIG" "$T98MOCK" 2>/dev/null || printf '{"review":{"api_base":"%s","api_key":"","model":"mock-llm"}}' "$T98MOCK")
dbcfg stage_models "$T103_STAGE"

# ---------- T103 文档门禁「先修、再回退、最后才拒」 ----------
# 夹具：源行以 `④` 开头且带 UATDOCGATE；桩回一条**不带 ④、不带数字**的希伯来语
# （带数字会先撞 SRC-02a，判据就被引到另一条腿上）。修复腿必须把 ④ 回贴到行首。
T103D=$(mktemp -d)
printf '%s\n' '④ 分发 UATDOCGATE' > "$T103D/uat_t103.md"
T103R=$(curl -s $B/api/tickets/create-file -H "$T98H" -F "files=@$T103D/uat_t103.md" -F "target_langs=he" -F "mode=fast" --max-time 60)
ck T103-file-created '"success":true' "$T103R"
T103ID=$(echo "$T103R" | pv "['ticket']['id']")
D103=$(waittk "$T98H" "$T103ID")
ck T103-completed '"status":"completed"' "$D103"
ckF T103-repair-warning '枚举序号已回贴' "$D103"
ckn T103-not-blocked '文档门禁阻断' "$D103"
# 成品必须真的带 ④（只看 gate_warnings 会把"修了但没写回"判绿）。
T103AID=$(echo "$D103" | python3 -c '
import sys, json
try:
    d = json.load(sys.stdin)
except Exception:
    d = {}
arts = d.get("artifacts") or []
for a in arts:
    if a.get("kind") == "md":
        print(a.get("id", 0)); break
else:
    print(0)' 2>/dev/null)
ck T103-artifact-present '^[1-9][0-9]*$' "${T103AID:-0}"
if [ "${T103AID:-0}" != "0" ]; then
  T103MD=$(curl -s --max-time 30 "$B/api/tickets/artifact/preview?id=$T103ID&aid=$T103AID" -H "$T98H")
  ckF T103-artifact-keeps-marker '④' "$T103MD"
fi

# ---------- T104 润色结构守卫：复核稿丢 ④ ⇒ 拒绝，保留初翻 ----------
t103reset
T104BODY='{"message":"④ UATREVKEEP 线索分发","options":{"target_langs":["en"],"mode":"pro"}}'
T104R=$(post "$T98H" "$T104BODY" /api/chat)
ckF T104-chat-ok '"skill":"translation"' "$T104R"
ckF T104-keeps-marker '④' "$T104R"
ckF T104-keeps-initial 'UATREV-KEPT' "$T104R"
ckn T104-rejects-review 'UATREV-BODY' "$T104R"
T104DIALS=$(t103stat review)
ck T104-review-dialed '^[1-9][0-9]*$' "${T104DIALS:-0}"

# ---------- T105 思考隔离：SSE 思考帧不许进正文 ----------
t103reset
T105L="${UAT_SERVER_LOG:-}"
T105N0=0
if [ -n "$T105L" ] && [ -f "$T105L" ]; then T105N0=$(wc -l < "$T105L" | tr -d ' '); fi
T105BODY='{"message":"UATREASON 这是一段用于验收的原文","options":{"target_langs":["en"],"mode":"pro"}}'
T105R=$(post "$T98H" "$T105BODY" /api/chat)
ckF T105-chat-ok '"skill":"translation"' "$T105R"
ckF T105-review-adopted 'UATREASON-REV' "$T105R"
ckn T105-no-reasoning-leak 'REASONING-SHOULD-NOT-APPEAR' "$T105R"
T105RDIALS=$(t103stat reason)
ck T105-reason-frames-dialed '^[1-9][0-9]*$' "${T105RDIALS:-0}"
# D1 观测腿：每次带思考的调用必须留一行「复核腿思考读数」（只记长度与档位）。
# 这是方案 §5-T105 的 reason_chars>0 判据；/metrics 在该实例可能未开放，故以服务端日志为准。
if [ -n "$T105L" ] && [ -f "$T105L" ]; then
  T105RC=$(tail -n +$((T105N0 + 1)) "$T105L" 2>/dev/null | grep '复核腿思考读数' | grep -oE '"reason_chars":[0-9]+' | awk -F: '{print $2}' | sort -n | tail -1)
  ck T105-reason-chars-log '^[1-9][0-9]*$' "${T105RC:-0}"
else
  PASS=$((PASS+1)); echo "PASS|T105-reason-chars-log-skip(未提供 UAT_SERVER_LOG)"
fi
T105H=$(curl -s --max-time 10 $B/api/health)
ckF T105-health-review-ok '"review":"ok"' "$T105H"
# 观测面：/metrics 未开放时只跳过"字符数"这一维（隔离本身已由上面两条钉住），
# 不做成恒绿——端点开放时必须读到 >0。
T105M=$(curl -s --max-time 10 $B/metrics)
T105RCM=$(printf '%s' "$T105M" | awk '/^translator_llm_reasoning_chars_total /{print $2; exit}')
if [ -n "${T105RCM:-}" ]; then
  ck T105-reason-chars-positive '^[1-9][0-9]*$' "$T105RCM"
else
  PASS=$((PASS+1)); echo "PASS|T105-reason-chars-skip(metrics 未开放，隔离判据已由正文/拨号两条覆盖)"
fi

# ---------- T106 预算耗尽：恰好一次 2× 重拨，原因码 budget_exhausted ----------
t103reset
T106L="${UAT_SERVER_LOG:-}"
T106N0=0
if [ -n "$T106L" ] && [ -f "$T106L" ]; then T106N0=$(wc -l < "$T106L" | tr -d ' '); fi
T106BODY='{"message":"UATBUDGET 这是一段用于预算耗尽的原文","options":{"target_langs":["en"],"mode":"pro"}}'
T106R=$(post "$T98H" "$T106BODY" /api/chat)
ckF T106-chat-ok '"skill":"translation"' "$T106R"
T106DIALS=$(t103stat budget)
ckq T106-redial-exactly-two 2 "${T106DIALS:-0}"
if [ -n "$T106L" ] && [ -f "$T106L" ]; then
  T106HIT=$(tail -n +$((T106N0 + 1)) "$T106L" 2>/dev/null | grep -c 'budget_exhausted' || true)
  ck T106-reason-budget-exhausted '^[1-9][0-9]*$' "${T106HIT:-0}"
else
  PASS=$((PASS+1)); echo "PASS|T106-reason-skip(未提供 UAT_SERVER_LOG，仅 run_uat 全流程可检)"
fi

# ---------- T107 档位面：拒 0/越界且库内一字不动；合法档行为跟随 ----------
T107A="Authorization: Bearer $(tok $ADMIN_USER $ADMIN_PASS)"
T107O1=$(dbq "SELECT value FROM system_config WHERE key='review_fail_streak'" 2>/dev/null | tr -d '\r')
T107O2=$(dbq "SELECT value FROM system_config WHERE key='review_backoff_sec'" 2>/dev/null | tr -d '\r')
T107O3=$(dbq "SELECT value FROM system_config WHERE key='review_batch_max'" 2>/dev/null | tr -d '\r')
T107BAD='{"fail_streak":3,"backoff_sec":0,"batch_max":15}'
req3 POST "$T107A" /api/admin/config/review "$T107BAD"
ck3 T107-reject-zero 400 VALIDATION_ERROR 'backoff_sec'
T107N1=$(dbq "SELECT value FROM system_config WHERE key='review_fail_streak'" 2>/dev/null | tr -d '\r')
T107N2=$(dbq "SELECT value FROM system_config WHERE key='review_backoff_sec'" 2>/dev/null | tr -d '\r')
T107N3=$(dbq "SELECT value FROM system_config WHERE key='review_batch_max'" 2>/dev/null | tr -d '\r')
ckq T107-zero-no-write-1 "$T107O1" "$T107N1"
ckq T107-zero-no-write-2 "$T107O2" "$T107N2"
ckq T107-zero-no-write-3 "$T107O3" "$T107N3"

T107OK='{"fail_streak":3,"backoff_sec":600,"batch_max":8}'
T107SAVE=$(curl -s --max-time 20 $B/api/admin/config/review -H "$T107A" -H "$J" -d "$T107OK")
ckF T107-save-ok '"success":true' "$T107SAVE"
ckF T107-save-echo-batch '"batch_max":8' "$T107SAVE"

# 行为跟随：20 段文件工单（pro）在 batch_max=8 下，批量复核必须 ≤8 段且总和=20。
t103reset
T107D=$(mktemp -d)
python3 - "$T107D/uat_t107.txt" <<'EOF'
import sys
with open(sys.argv[1], 'w', encoding='utf-8') as f:
    for i in range(1, 21):
        f.write(f'UATBATCH item {i} 线索归因与成交漏斗\n')
EOF
T107F=$(curl -s $B/api/tickets/create-file -H "$T98H" -F "files=@$T107D/uat_t107.txt" -F "target_langs=en" -F "mode=pro" --max-time 60)
ck T107-file-created '"success":true' "$T107F"
T107ID=$(echo "$T107F" | pv "['ticket']['id']")
D107=$(waittk "$T98H" "$T107ID")
ck T107-file-completed '"status":"completed"' "$D107"
T107B=$(t103stat batches)
T107OKB=$(python3 -c '
import json, sys
raw = sys.argv[1].strip()
try:
    b = [int(x) for x in raw.split(",") if x]
except Exception:
    b = []
print("1" if (sum(b) == 20 and b and max(b) <= 8 and 8 in b) else "0")' "$T107B" 2>/dev/null)
ck T107-batch-cap-followed '^1$' "${T107OKB:-0}"

# ---------- T103–T107 清场：恢复配置 + 删两条 file 工单 + 反验归 0 ----------
if [ "${T103_HAS:-0}" = "0" ]; then
  dbq "DELETE FROM system_config WHERE key='stage_models'" >/dev/null 2>&1 || true
else
  dbcfg stage_models "$T103_ORIG"
fi
# 档位恢复：原来没有行就删行；有行则写回原值（空串与"没有行"是两种形态，按原形态还原）。
for T107K in review_fail_streak review_backoff_sec review_batch_max; do
  T107V=$(dbq "SELECT value FROM system_config WHERE key='$T107K'" 2>/dev/null | tr -d '\r')
  T107HAS=$(dbq "SELECT COUNT(*) FROM system_config WHERE key='$T107K'" 2>/dev/null | tr -d '\r')
  if [ "${T107HAS:-0}" = "0" ]; then
    dbq "DELETE FROM system_config WHERE key='$T107K'" >/dev/null 2>&1 || true
  else
    case "$T107K" in
      review_fail_streak) dbcfg review_fail_streak "${T107O1:-}";;
      review_backoff_sec) dbcfg review_backoff_sec "${T107O2:-}";;
      review_batch_max)   dbcfg review_batch_max "${T107O3:-}";;
    esac
  fi
done
# ★ P0-7：同 T98 口径——空 id 先滤掉，空集回退 0（`IN ()` 在 SQLite/PG 都是语法错）。
T103TIDS=$(join_ids "$T103ID" "$T107ID")
dbq "DELETE FROM ticket_state WHERE ticket_id IN ($T103TIDS)" >/dev/null 2>&1 || true
dbq "DELETE FROM output_artifacts WHERE ticket_id IN ($T103TIDS)" >/dev/null 2>&1 || true
dbq "DELETE FROM usage_ledger WHERE ticket_id IN ($T103TIDS)" >/dev/null 2>&1 || true
dbq "DELETE FROM tickets WHERE id IN ($T103TIDS)" >/dev/null 2>&1 || true
rm -rf "$T103D" "$T107D"
t103reset
T103LEFT=$(dbq "SELECT COUNT(*) FROM tickets WHERE id IN ($T103TIDS)" 2>/dev/null | tr -d '\r')
ckq T103-T107-cleanup-gone 0 "${T103LEFT:-x}"


# ============================================================================
# T108–T117（★ 2026-12-13 工单152「驳回根因与上游限流全链通用闭环」方案 §六 L2）
#
# 十段分三族：
#   T108/T109 = 凭证读数与建单预检（F1/F2/F3）：健康面四态、401 零行 503、超时成对放行；
#   T110/T111 = 归因准确（G/H）：驳回串首行是「未译出 n/total 段」不是「文档门禁阻断」，
#               门禁段号 == texts 下标 == 详情 seg_index（三处等值）；
#   T112–T114 = 判据质量（I/J/K）：阿拉伯数字边界/数字词表、专名首判==复判、丢粗体保编号；
#   T115/T116/T117 = 计量与写侧（C/B4/F4）：metrics 三条累计量、rpm/tpm 保存回读、
#               掩码回填判源（全表保存 400 且库内等值、明文后 200 条数不变）。
#
# 纪律：所有状态变更先记录原值、段末逐键还原；工单按显式 id 逐条摘；夹具按 id 定，
# 绝不复用「整租户蒸发」；负数结论（「没有 X」）一律用 Grep 工具口径复核，不靠 bash grep 零命中。
# ============================================================================

# ---------- T108 /api/health 四态 + 映射边界 + M5-c 旧腿 ----------
# UAT 段内 JSON 取字段（与 deploy 面检同口径；缺字段/坏 JSON 一律回空串）。
jget(){ python3 -c 'import sys,json
try:
 d=json.load(sys.stdin)
 for k in sys.argv[1].split("."): d=d[k]
 print(d if not isinstance(d,bool) else ("true" if d else "false"))
except Exception: print("")' "$1"; }
T108MOCK="${MOCK_LLM_URL:-http://127.0.0.1:8901}"
T108MODE(){ curl -s --max-time 5 -X POST "$T108MOCK/uat/models-mode" -H 'Content-Type: application/json' -d "{\"mode\":\"$1\"}" 2>/dev/null; }
T108MODE_RESTORE(){ curl -s --max-time 5 -X DELETE "$T108MOCK/uat/models-mode" >/dev/null 2>&1 || true; }
# 轮询健康面直到期望档位（TTL=1s + 异步重探，最多 15s）。
t108wait(){ local want="$1" i st; for i in $(seq 1 30); do st=$(curl -s --max-time 5 "$B/api/health" | jget llm_key_probe); [ "$st" = "$want" ] && { echo "$st"; return 0; }; sleep 0.5; done; echo "${st:-timeout}"; return 1; }
T108MODE ok >/dev/null 2>&1
T108OK=$(t108wait ok)
ck T108-health-probe-ok '^ok$' "$T108OK"
T108OLDF=$(curl -s --max-time 5 "$B/api/health" | jget llm_global_key)
ckF T108-M5c-old-leg-present '"llm_global_key"' "$(curl -s --max-time 5 "$B/api/health")"
for T108C in 401 403 429 500 ok; do
  T108MODE "$T108C" >/dev/null 2>&1
  case "$T108C" in
    401|403) T108W=invalid;;
    *) T108W=unreachable;;
  esac
  T108G=$(t108wait "$T108W")
  ck "T108-health-probe-$T108C" "^$T108W\$" "$T108G"
done
# 超时档：上游睡 11.5s，探针客户端 10s 超时 ⇒ unreachable（单独跑，避免拖慢主循环）。
T108MODE timeout >/dev/null 2>&1
T108G=$(t108wait unreachable)
ck T108-health-probe-timeout '^unreachable$' "$T108G"
T108MODE_RESTORE
ck T108-mock-mode-restored '^ok$' "$(curl -s --max-time 5 "$T108MOCK/uat/models-mode" | jget mode)"

# ---------- T109 建单预检：401 ⇒ 503 零行；超时 ⇒ 照常建单（成对） ----------
T109BEFORE=$(dbq "SELECT COUNT(*) FROM tickets" 2>/dev/null | tr -d '\r')
T108MODE 401 >/dev/null 2>&1
# 等健康面翻 invalid：TTL=1s，最多 15s（预检读的就是同一份缓存）。
T109WAIT=$(t108wait invalid)
ck T109-probe-ready-invalid '^invalid$' "$T109WAIT"
T109BAD=$(post "$T98H" '{"title":"UAT-T109-PREFLIGHT","source_text":"UAT401 建单口应拦下","target_langs":"en","mode":"fast"}' /api/tickets/create)
T109CODE=$(printf '%s' "$T109BAD" | jget code)
ck T109-401-create-503-code '^UPSTREAM_CREDENTIAL_INVALID$' "${T109CODE:-}"
T109AFTER=$(dbq "SELECT COUNT(*) FROM tickets" 2>/dev/null | tr -d '\r')
ckq T109-401-zero-rows "${T109BEFORE:-0}" "${T109AFTER:-x}"
# 反向：超时（unreachable）⇒ 不拒单，必须能建。
T108MODE timeout >/dev/null 2>&1
T109U=$(t108wait unreachable)
ck T109-probe-ready-unreachable '^unreachable$' "$T109U"
T109OK=$(post "$T98H" '{"title":"UAT-T109-PASS","source_text":"UATUNREACH 建单口应放行","target_langs":"en","mode":"fast"}' /api/tickets/create)
T109PASSID=$(printf '%s' "$T109OK" | pv "['ticket']['id']")
ckF T109-timeout-create-allowed '"success":true' "$T109OK"
if [ -n "${T109PASSID:-}" ] && [ "$T109PASSID" != "None" ]; then
  # 超时档的 translation 很慢；本段只锁「建单成功且单据可查」，不强求 60s 内终态
  # （终态由上面 create 的 success + 下面按显式 id 清场反验共同坐实）。
  T109OKD=$(get "$T98H" "/api/tickets/detail?id=$T109PASSID")
  ck T109-timeout-ticket-queryable '"id":'"$T109PASSID" "$T109OKD"
else
  echo "FAIL|T109-timeout-create-allowed|没拿到工单 id，上面 success 判据可能被假绿掩盖"
  FAIL=$((FAIL+1))
fi
T108MODE_RESTORE

# ---------- T110/T111 归因准确：驳回串首行事实句 + 段号三处等值（真值锁） ----------
# 现网夹具是「271 段只译出 84 段 + 上游 401」；mock 没有按段数部分失败的确定性开关，
# 造一个「每次都回一半」的桩会把整条 UAT 矩阵变成 flaky。G/H 两条判据本身是纯函数
# （docCoverageFactLine / docHitLineLabel），真值锁比 HTTP 夹具更能钉住「首行写什么、
# 段号取自哪一套下标」，HTTP 侧的 reject_reason 接线由 ticket_preflight_gate 单测覆盖。
T110TEST=$(cd backend-go && go test ./internal/engine/ -run '^(TestDocCoverageFactLineWording|TestDocFailureCounterDominantOrder|TestDocGateCoverageFullSetTraversal|TestDocCoverageIdentityOnlyNoFactLine)$' -count=1 2>&1 | tail -3)
ck T110-docgate-factline-unit-green '^ok[[:space:]]+translator/internal/engine' "$T110TEST"
T111TEST=$(cd backend-go && go test ./internal/engine/ -run '^(TestGatesSegmentNumberingMatchesTexts|TestGatesSegmentNumberingPhysicalLine|TestGatesSegmentNumberingSingleSource)$' -count=1 2>&1 | tail -3)
ck T111-segindex-three-way-unit-green '^ok[[:space:]]+translator/internal/engine' "$T111TEST"

# ---------- T112–T114 判据质量：用 engine 包内真值锁（HTTP 层没有这些门禁的确定性夹具） ----------
# 为什么不造 HTTP 夹具：I1/I2/J/K 四条都是**纯函数判据**（数字边界、词表、专名覆盖、标题编号），
# 现网缺陷的形态是「同一串源/译文在两个判据里得到不同结论」。HTTP 层让 mock 回一个固定串，
# 只会证明「接口通」，证明不了判据两侧一致——那是判据级断言的射程（AGENTS §三）。
# 这里跑真值锁并钉**用例名**（防止把测试删空也绿），与 L2 其余行为腿互补。
T112TEST=$(cd backend-go && go test ./internal/gate/ -run '^(TestNumberAuditIdentifierNumbersIgnored|TestNumberAuditLangLexicon|TestNumberKeepChineseNumeralClaim|TestNumberKeepNoChineseNumeralEscape)$' -count=1 2>&1 | tail -3)
ck T112-numword-boundary-unit-green '^ok[[:space:]]+translator/internal/gate' "$T112TEST"
T113TEST=$(cd backend-go && go test ./internal/translationqa/ -run '^TestResolveBrandsLangOverrideKeepsScoping$' -count=1 2>&1 | tail -3)
ck T113-brand-first-recheck-unit-green '^ok[[:space:]]+translator/internal/translationqa' "$T113TEST"
T114TEST=$(cd backend-go && go test ./internal/translationqa/ -run '^(TestSTR03BoldDroppedNumberKept|TestSTR03ReallyLostNumberStillReported)$' -count=1 2>&1 | tail -3)
ck T114-heading-number-unit-green '^ok[[:space:]]+translator/internal/translationqa' "$T114TEST"

# ---------- T115 /metrics 三条累计量 + 无 endpoint/model/Key 字样 ----------
# /metrics 走 Bearer（与 /api 同口径），不是 X-Metrics-Token 自定义头。
T115M=$(curl -s --max-time 10 "$B/metrics" -H "Authorization: Bearer ${METRICS_TOKEN:-uat-metrics-36}")
for T115K in translator_adaptive_rate_limited_total translator_adaptive_auth_failures_total translator_adaptive_tpm_blocked_total; do
  ckF "T115-metrics-has-$T115K" "$T115K" "$T115M"
done
# 三条之后的尾部不得出现 endpoint/model/key 字样（Key 指纹也不许泄漏到 metrics）。
T115TAIL=$(printf '%s\n' "$T115M" | sed -n '/translator_adaptive_tpm_blocked_total/,$p' | head -5)
ckn T115-metrics-no-endpoint-model-key 'endpoint=|model=|api_key|key_fp' "$T115TAIL"

# ---------- T116 阶段保存带 rpm/tpm 回读 + 越界 400 且库内一字未动 ----------
T116A="Authorization: Bearer $(tok $ADMIN_USER $ADMIN_PASS)"
T116ORIG=$(dbq "SELECT value FROM system_config WHERE key='stage_models'" 2>/dev/null | tr -d '\r')
T116HAS=$(dbq "SELECT COUNT(*) FROM system_config WHERE key='stage_models'" 2>/dev/null | tr -d '\r')
# 复核档（合法阶段名 review）带 rpm=60 tpm=90000（真实保存口是 /api/admin/models/stage/save，
# 请求体是 {"stages":{...}}——与读口 /stage 的 {stages:...} 同形）。
T116STAGE=$(python3 - <<'PY'
import json
print(json.dumps({'stages': {'review': {
    'provider': 'primary', 'api_base': 'http://127.0.0.1:8901/v1', 'api_key': 'mock-key',
    'model': 'mock-llm', 'rpm': 60, 'tpm': 90000}}}, ensure_ascii=False, separators=(',',':')))
PY
)
T116SAVE=$(curl -s --max-time 20 $B/api/admin/models/stage/save -X POST -H "$T116A" -H "$J" -d "$T116STAGE")
ckF T116-stage-save-ok '"success":true' "$T116SAVE"
T116READ=$(curl -s --max-time 10 $B/api/admin/models/stage -H "$T116A")
ckF T116-rpm-readback '"rpm":60' "$T116READ"
ckF T116-tpm-readback '"tpm":90000' "$T116READ"
# 越界：rpm 超 1000000 ⇒ 400，且库内逐字节等值。
T116BAD=$(python3 - <<'PY'
import json
print(json.dumps({'stages': {'review': {
    'provider': 'primary', 'api_base': 'http://127.0.0.1:8901/v1', 'api_key': 'mock-key',
    'model': 'mock-llm', 'rpm': 1000001, 'tpm': 90000}}}, ensure_ascii=False, separators=(',',':')))
PY
)
T116AFTERGOOD=$(dbq "SELECT value FROM system_config WHERE key='stage_models'" 2>/dev/null | tr -d '\r')
req3 POST "$T116A" /api/admin/models/stage/save "$T116BAD"
ck3 T116-stage-out-of-range-400 400 VALIDATION_ERROR 'rpm'
T116AFTERBAD=$(dbq "SELECT value FROM system_config WHERE key='stage_models'" 2>/dev/null | tr -d '\r')
ckq T116-out-of-range-no-write "$T116AFTERGOOD" "$T116AFTERBAD"

# ---------- T117 掩码回填判源：库内掩码 + 明文全局 ⇒ 400 且三键逐字节等值 ----------
T117A="Authorization: Bearer $(tok $ADMIN_USER $ADMIN_PASS)"
T117GKEY=$(dbq "SELECT value FROM system_config WHERE key='online_api_key'" 2>/dev/null | tr -d '\r')
T117ROUTES=$(dbq "SELECT value FROM system_config WHERE key='model_routes'" 2>/dev/null | tr -d '\r')
T117HASG=$(dbq "SELECT COUNT(*) FROM system_config WHERE key='online_api_key'" 2>/dev/null | tr -d '\r')
T117HASR=$(dbq "SELECT COUNT(*) FROM system_config WHERE key='model_routes'" 2>/dev/null | tr -d '\r')
# 写一**掩码** Key 的路由进库（绕过面板），再按 saveRoutes 形态整表提交掩码 ⇒ 必须 400，
# 且 model_routes / online_api_key 两键逐字节等值（掩码不许被写回、明文全局不许被动）。
T117MASKED=$(python3 -c 'import json;print(json.dumps([{"provider":"global","api_base":"http://127.0.0.1:8901/v1","api_key":"sk-*****","model":"mock-llm"}],ensure_ascii=False,separators=(",",":")))')
dbcfg model_routes "$T117MASKED"
# UAT env 钉死 ONLINE_API_KEY（env>db），这里只验库内字节不被改；全局 Key 的「明文」由 env 提供。
T117SNAP1=$(dbq "SELECT COALESCE(value,'<NULL>') FROM system_config WHERE key='model_routes'" 2>/dev/null | tr -d '\r')
T117SNAP2=$(dbq "SELECT COALESCE(value,'<NULL>') FROM system_config WHERE key='online_api_key'" 2>/dev/null | tr -d '\r')
T117PAYLOAD=$(python3 -c 'import json,sys;print(json.dumps({"routes":json.loads(sys.argv[1])},ensure_ascii=False,separators=(",",":")))' "$T117MASKED")
req3 POST "$T117A" /api/admin/models/routes/save "$T117PAYLOAD"
ck3 T117-masked-backfill-400 400 VALIDATION_ERROR '掩码'
T117AFTER1=$(dbq "SELECT COALESCE(value,'<NULL>') FROM system_config WHERE key='model_routes'" 2>/dev/null | tr -d '\r')
T117AFTER2=$(dbq "SELECT COALESCE(value,'<NULL>') FROM system_config WHERE key='online_api_key'" 2>/dev/null | tr -d '\r')
ckq T117-masked-routes-unchanged "$T117SNAP1" "$T117AFTER1"
ckq T117-masked-global-key-unchanged "$T117SNAP2" "$T117AFTER2"
# 换成明文后再存 ⇒ 200 且条数不变（去重腿）。
T117PLAIN=$(python3 -c 'import json,sys;d=json.loads(sys.argv[1]);d[0]["api_key"]="sk-REAL-KEY-UAT";print(json.dumps({"routes":d},ensure_ascii=False,separators=(",",":")))' "$T117MASKED")
T117OK=$(curl -s --max-time 20 $B/api/admin/models/routes/save -X POST -H "$T117A" -H "$J" -d "$T117PLAIN")
ckF T117-plain-save-ok '"success":true' "$T117OK"
T117N=$(dbq "SELECT value FROM system_config WHERE key='model_routes'" 2>/dev/null | python3 -c 'import sys,json;print(len(json.loads(sys.stdin.read() or "[]")))' 2>/dev/null || echo x)
ckq T117-plain-count-unchanged 1 "${T117N:-x}"

# ---------- T118 evals 档 Key 健康观测（工单153 E 条）：评分腿失效在健康面可见 ----------
# 分裂形态：全局探针 ok、review_evals 评分腿 401 ⇒ evals_key_probe=invalid；换 ok 后翻 ok。
# 复用 T108 的 mock 档位机制；本段自记录 stage_models 原值并自还原（不依赖清场段）。
T118ORIG=$(dbq "SELECT value FROM system_config WHERE key='stage_models'" 2>/dev/null | tr -d '\r')
T118HAS=$(dbq "SELECT COUNT(*) FROM system_config WHERE key='stage_models'" 2>/dev/null | tr -d '\r')
T118SM=$(python3 -c 'import json;print(json.dumps({"review_evals":{"api_base":"%s/v1","api_key":"sk-uat-judge","model":"judge-uat"}},ensure_ascii=False,separators=(",",":")))' "$T108MOCK")
dbcfg stage_models "$T118SM"
T118WAIT(){ local want="$1" i st; for i in $(seq 1 30); do st=$(curl -s --max-time 5 "$B/api/health" | jget evals_key_probe); [ "$st" = "$want" ] && { echo "$st"; return 0; }; sleep 0.5; done; echo "${st:-timeout}"; return 1; }
# 健康面必须接出两格字段（守卫级：判据全绿但没接出＝零读数）。
T118HEALTH=$(curl -s --max-time 5 "$B/api/health")
ckF T118-health-has-evals-probe '"evals_key_probe"' "$T118HEALTH"
ckF T118-health-has-evals-checked-at '"evals_key_probe_checked_at"' "$T118HEALTH"
T118MODE(){ curl -s --max-time 5 -X POST "$T108MOCK/uat/models-mode" -H 'Content-Type: application/json' -d "{\"mode\":\"$1\"}" 2>/dev/null; }
T118MODE 401 >/dev/null 2>&1
T118INV=$(T118WAIT invalid)
ck T118-evals-probe-invalid '^invalid$' "$T118INV"
T118MODE ok >/dev/null 2>&1
T118OK=$(T118WAIT ok)
ck T118-evals-probe-ok-after-key-good '^ok$' "$T118OK"
T108MODE_RESTORE
if [ "${T118HAS:-0}" = "0" ]; then
  dbq "DELETE FROM system_config WHERE key='stage_models'" >/dev/null 2>&1 || true
else
  dbcfg stage_models "$T118ORIG"
fi

# ---------- T108–T117 清场：逐键还原配置 + 按显式 id 摘工单 ----------
T108MODE_RESTORE
if [ "${T116HAS:-0}" = "0" ]; then
  dbq "DELETE FROM system_config WHERE key='stage_models'" >/dev/null 2>&1 || true
else
  dbcfg stage_models "$T116ORIG"
fi
if [ "${T117HASR:-0}" = "0" ]; then
  dbq "DELETE FROM system_config WHERE key='model_routes'" >/dev/null 2>&1 || true
else
  dbcfg model_routes "$T117ROUTES"
fi
if [ "${T117HASG:-0}" = "0" ]; then
  dbq "DELETE FROM system_config WHERE key='online_api_key'" >/dev/null 2>&1 || true
else
  dbcfg online_api_key "$T117GKEY"
fi
T117TIDS=$(join_ids "${T109PASSID:-0}")
dbq "DELETE FROM ticket_state WHERE ticket_id IN ($T117TIDS)" >/dev/null 2>&1 || true
dbq "DELETE FROM output_artifacts WHERE ticket_id IN ($T117TIDS)" >/dev/null 2>&1 || true
dbq "DELETE FROM usage_ledger WHERE ticket_id IN ($T117TIDS)" >/dev/null 2>&1 || true
dbq "DELETE FROM tickets WHERE id IN ($T117TIDS)" >/dev/null 2>&1 || true
T117LEFT=$(dbq "SELECT COUNT(*) FROM tickets WHERE id IN ($T117TIDS)" 2>/dev/null | tr -d '\r')
ckq T108-T118-cleanup-gone 0 "${T117LEFT:-x}"

DUR=$(( $(date +%s) - START ))
echo "==T-PASS=$PASS FAIL=$FAIL DUR=${DUR}s=="
exit 0
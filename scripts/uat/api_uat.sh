#!/usr/bin/env bash
# ============================================================================
# scripts/uat/api_uat.sh — 后端全链路 UAT 断言套件（API 层，含前端所调全部后端面）
# 覆盖：健康/公开接口 / 认证注册 / 防刷协议 / 模型路由 / 估价 / 翻译扣费 / 余额硬闸
#       充值支付(下单-模拟-幂等-发票) / 邀请裂变 / 知识库 / OpenAPI / 权限租户隔离
#       套餐订阅 / 通知反馈 / 文件翻译(docx)
# 依赖：mock_llm.py 已启动、uat 服务已启动且为全新库（run_uat.sh 负责编排）
# 环境变量：
#   BASE_URL    服务地址（默认 http://127.0.0.1:8899）
#   UAT_DB      SQLite 库路径（默认 /tmp/uat/dev.db）
#   ADMIN_USER  超管用户名（默认 admin）
#   ADMIN_PASS  超管密码（默认 Admin@1234）
# ============================================================================
# 只 set -u、刻意不 set -e：本套件是「跑完全部断言再汇总」，任何一步中断都会吞掉后面的覆盖面，
# 失败以 FAIL 计数体现在 PASS=/FAIL= 汇总行里，交给 run_uat.sh 判总闸。
set -u
B="${BASE_URL:-http://127.0.0.1:8899}"
U="${UAT_DB:-/tmp/uat/dev.db}"
ADMIN_USER="${ADMIN_USER:-admin}"
ADMIN_PASS="${ADMIN_PASS:-Admin@1234}"
J='Content-Type: application/json'
source "$(dirname "$0")/dblib.sh"   # 双方言断言层（sqlite/PG）
source "$(dirname "$0")/member_fixture.sh"   # 企业成员「邀请链接入职」工装（★ 2026-10-24 B3-c/R9）
# 落库类断言一律走 dbq/dbjson，禁止在本文件直写 sqlite3 / psql：
# 直写等于把 PG 方言永久排除在 UAT 之外（is_personal bool、JSON1 缺失这类专属缺陷会全部漏检）。
# 计数只累加不中断（见上）；报告每行一个 PASS|名称 / FAIL|名称|期望，供 run_uat.sh 抓取汇总。
# 惯例：纯准备类调用（建包、存策略、造受邀号）一律 >/dev/null 且不开断言名额——
# 它们是否正确由后面的行为断言反证，准备步骤失败时行为断言必红，不必为其重复计一条。
PASS=0; FAIL=0; START=$(date +%s)

# ck <名称> <期望正则> <实际文本> — 套件唯一的断言入口，命中即 PASS。
# ★ 必须 grep -qE（ERE），禁止写成 BRE 的 'a\|b'：`\|` 是 GNU 扩展，BSD grep 与精简容器里
#   自带的 grep 会把它当字面量、静默返回 0 命中——于是「或」类期望值永远判失败（或反过来
#   恒判通过），闸门失效却不报错，是全仓最难发现的一类 bug（见 AGENTS.md 第七节）。
# 第三参截断到 220 字符再打印：整页 HTML / zip 字节进报告会刷屏，够定位即可。
ck(){ if echo "$3" | grep -qE "$2"; then PASS=$((PASS+1)); echo "PASS|$1"; else FAIL=$((FAIL+1)); echo "FAIL|$1|want[$2]|got[${3:0:220}]"; fi; }
# ckn <名称> <禁止正则> <实际文本> — 反向断言入口，**三态**（与 api_uat_txn.sh 的同一口径，2026-10-30 补齐）：
#   rc=0 命中＝判红；rc=2＝正则本身非法＝**判据自身失效**，同样判红并点名（旧写法把它和 rc=1 混成一档，
#   屏幕上只剩"这一条本来就没有"，这正是 AGENTS §一·7 记的那类永不报错的闸门失效）；rc=1 才 PASS。
ckn(){ echo "$3" | grep -qE "$2"; local rc=$?
  if [ "$rc" = "0" ]; then
    FAIL=$((FAIL+1)); echo "FAIL|$1|forbidden[$2]|got[${3:0:220}]"
  elif [ "$rc" = "2" ]; then
    FAIL=$((FAIL+1)); echo "FAIL|$1|判据自身失效（grep rc=2：正则 [$2] 非法）——这不是「没命中」，是这条锁没法判"
  else
    PASS=$((PASS+1)); echo "PASS|$1"
  fi
}
# reg — 走公开注册接口建号（带 agreed:true，协议是硬闸；extra 供追加 ref/job_role 等字段）
# tok — 登录取 token；整条套件只认这一个取 token 的口径
# pv  — 从 stdin 的 JSON 里按 python 表达式取值（后端返回形态多包一层，比 grep 提字段可靠）
reg(){ local extra="${6:-}"; curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"$1\",\"password\":\"$2\",\"code\":\"$3\",\"name\":\"$4\",\"email\":\"$5\",\"agreed\":true${extra:+,$extra}}"; }
tok(){ curl -s $B/api/auth/login -H "$J" -d "{\"username\":\"$1\",\"password\":\"$2\"}" | python3 -c 'import sys,json;print(json.load(sys.stdin).get("token",""))'; }
pv(){ python3 -c "import sys,json;d=json.load(sys.stdin);print(d$1)"; }
# sess_tid <完整 Authorization 头值> — 取「这一会话真正记账的租户号」。
# ★ 2026-10-24 多身份批（B1/B2）之后，一个 username 可以对应**多条 users 行**（家行／受邀成员行／
#   登录后自动补建的个人租户行 pa_<account_id>，见 api/auth_identity.go personalTenantCode），
#   于是 `SELECT tenant_id FROM users WHERE username=…` 会回吐多行，两种收法各自有一种坏：
#   · 带 `tr -dc '0-9'` 的点把两个租户号**粘成一个库里不存在的号** ⇒ 落库类夹具写进鬼租户，
#     行为断言恒红却完全看不出原因（api_uat_txn.sh 的 T40 就是这个形态）；
#   · 不带 tr 的点把多行直接拼进下一句 SQL ⇒ PG 侧退 `Parse error … near "3": syntax error`，
#     读数变空（run7 的 A7 段实证：Q1/Q2 皆空 ⇒ 净消耗 0）。
#   `LIMIT 1` **不是修法**：没有 ORDER BY 时取到哪一行取决于存储顺序，今天对明天错。
#   计量/落库类断言问的都是「这一会话扣的谁的钱」⇒ 唯一尺子＝会话自己 /api/auth/me 的 tenant_id。
sess_tid(){ curl -s "$B/api/auth/me" -H "$1" | pv ".get('user',{}).get('tenant_id','')" | tr -dc '0-9'; }

echo "=== A 阶段：公开接口 / 认证 / 计费 / 翻译 / 交易 ==="
# ---------- A1 健康与公开接口 ----------
# 这一组全部匿名可访：它们是注册页/落地页的数据源，一旦需要登录就把首屏整条链路打死，
# 所以放在套件最前面当「服务起没起、公开面漏没漏鉴权」的地基断言。
ck A1-status '"ok":true' "$(curl -s $B/status)"
ck A1-plans '"success":true' "$(curl -s $B/api/plans)"
# ---------- A1p ★ 〇-X #55：公开算价元数据 /api/pricing/meta ----------
# 官网「比价与算价」页（/compare）的唯一点数来源，匿名可达（访客不必登录也要能算账），
# 三条判据各管一类事故：
#   ① 出参必须是**积分口径**（unit=points + 两档系数键）——口径漂回 token 就是违反 AGENTS §一·5；
#   ② 反向锁：响应体不得出现 token 裸值与内部配置键名（K/F 系数、汇率、尺子字面值）；
#   ③ 等式锁：每积分单价 × 3,000 必须≈套餐面值 299 元——汇率与尺子是**一对联动量**（F-78），
#      只动一头这条就先红，而它红意味着官网公示的价与套餐面值脱钩（F-12 的复发形态）。
PM=$(curl -s $B/api/pricing/meta)
ck A1p-success '"success":true' "$PM"
ck A1p-unit '"unit":"points"' "$PM"
ck A1p-coef '"points_per_1k_chars"' "$PM"
ck A1p-modes '"code":"fast".*"code":"pro"|"code":"pro".*"code":"fast"' "$PM"
# 反向锁（命中即红）：公开页出 token 裸值/内部键名 = 口径外露
if echo "$PM" | grep -qiE 'token|est_tokens_per_char|est_tokens_fixed|points_tokens_rate|price_fen'; then
  FAIL=$((FAIL+1)); echo "FAIL|A1p-no-token-raw|算价元数据出参含 token 裸值或内部配置键名"
else PASS=$((PASS+1)); echo "PASS|A1p-no-token-raw"; fi
# 面值等式：points_price_money × 3000 ≈ 299（±1 元容差＝六位小数归一后的浮点尾巴）
if echo "$PM" | python3 -c 'import sys,json;d=json.load(sys.stdin);p=float(d["points_price_money"]);raise SystemExit(0 if abs(p*3000-299)<=1 else 1)' 2>/dev/null; then
  PASS=$((PASS+1)); echo "PASS|A1p-face-value-299"
else FAIL=$((FAIL+1)); echo "FAIL|A1p-face-value-299|每积分单价与 3,000 积分/¥299 面值脱钩（汇率与尺子必须成对调）|got[${PM:0:220}]"; fi
# 只读口：写方法必须诚实报错（405），不许静默接受
ck A1p-method-405 'METHOD_NOT_ALLOWED|"success":false' "$(curl -s -X POST $B/api/pricing/meta -H "$J" -d '{}')"
# ---------- A1q ★ #42 探针拆分（P2 技术债：存活/就绪语义必须分开）----------
# /livez 恒 200：依赖故障时重启进程救不回来，反而把可降级自愈的实例反复杀掉；
# /readyz 真探依赖：库不可达必须 503 并点名失败方，否则上游摘不掉这个实例（扣费会各副本各算）。
ck A1q-livez '"status":"ok"' "$(curl -s $B/livez)"
ck A1q-readyz '"status":"ready"' "$(curl -s $B/readyz)"
# 就绪判定只回粗粒度状态词：探针匿名可达，DB 报错原文（主机/端口/文件路径）不得外泄
# 下面几处「反向断言」都写成 if grep … 而不用 ck：ck 的语义是「命中即绿」，
# 反锁要的正是「命中即红」，只能手工累加 PASS/FAIL（交替一律 grep -E，理由见文件头 ck 注释）。
READYZ_BODY=$(curl -s $B/readyz)
if echo "$READYZ_BODY" | grep -qE 'postgres://|127\.0\.0\.1:5432|no such file|dial tcp'; then
  FAIL=$((FAIL+1)); echo "FAIL|A1q-readyz-no-topology-leak|readyz 出参含内网拓扑原文"
else PASS=$((PASS+1)); echo "PASS|A1q-readyz-no-topology-leak"; fi
# 反向断言：/readyz 不能是永远 200 的假探针（停掉依赖后必须能翻红）——
# 这里用「store 字段真实存在且取值为词」证明它确实做了判定，而不是硬编码 status。
ck A1q-readyz-probes-store '"store":"(ok|unreachable|not_initialized)"' "$READYZ_BODY"
# ★ P2-6（2026-09-18）/pricing 归一断言：Go 服务端渲染版已删除，直连应回退 SPA 壳（含 id="root"）；
#   并反向断言旧内嵌页（<title>定价 - 能言</title> 直出 HTML）不再出现，防止双实现回归。
PRICING_HTML=$(curl -s $B/pricing)
ck A1-pricing-spa-shell 'id="root"' "$PRICING_HTML"
if echo "$PRICING_HTML" | grep -qE '定价 - 能言'; then FAIL=$((FAIL+1)); echo "FAIL|A1-pricing-go-page-gone|Go版pricing未清除"; else PASS=$((PASS+1)); echo "PASS|A1-pricing-go-page-gone"; fi
ck A1-register-config '"success":true' "$(curl -s $B/api/auth/register-config)"
ck A1-langs 'kb_langs' "$(curl -s $B/api/translation/langs)"

# ---------- A1b 销售留资（★ P1-3：匿名 POST /api/lead，落 feedbacks lead 通道） ----------
# 先清本 IP 的留资限流窗口：rate_limits 持久化跨运行，重跑套件时不能被上一轮的 5s 间隔卡住
dbq "DELETE FROM rate_limits WHERE scope LIKE 'guard_%' AND key LIKE 'lead:%'" >/dev/null 2>&1
dbq "DELETE FROM feedbacks WHERE target_type='lead' AND content LIKE '%UATLead%'" >/dev/null 2>&1
ck A1b-lead-method '仅支持 POST' "$(curl -s $B/api/lead)"
ck A1b-lead-ok '"success":true' "$(curl -s $B/api/lead -H "$J" -d '{"company":"UATLead公司","email":"Sales@UAT-Lead.com","langs":"English,日本語","message":"请提供企业报价","source":"pricing"}')"
# 落库口径：公司原样、邮箱小写归一、来源走白名单（pricing 保留）——三处任一不符即断言红
ck A1b-lead-db '^1$' "$(dbq "SELECT COUNT(*) FROM feedbacks WHERE target_type='lead' AND content LIKE '%UATLead公司%' AND content LIKE '%sales@uat-lead.com%' AND content LIKE '%来源：pricing%'")"
ck A1b-lead-bademail '有效的联系邮箱' "$(curl -s $B/api/lead -H "$J" -d '{"company":"UATLead公司","email":"not-an-email"}')"
ck A1b-lead-nocompany '公司/团队名称' "$(curl -s $B/api/lead -H "$J" -d '{"company":"   ","email":"a@b.co"}')"
# 蜜罐命中：假成功但不落库（给 bot 成功信号、不给运营留垃圾）
ck A1b-lead-honeypot-fake '"success":true' "$(curl -s $B/api/lead -H "$J" -d '{"company":"Bot公司","email":"bot@spam.xyz","site":"http://seo-spam"}')"
ck A1b-lead-honeypot-nodb '^0$' "$(dbq "SELECT COUNT(*) FROM feedbacks WHERE target_type='lead' AND content LIKE '%Bot公司%'")"
# 同 IP 二次有效提交：5s 最小间隔限流（校验失败的请求不计数，故此处必是上一条触发）
# ★ 2026-10-22 收口（C-1，两轮打磨）：这里原样依赖「与上一条成功提交相隔 <5s」，而它们中间夹着
#   A1b-lead-db / honeypot-nodb 两条 psql 查询。冷启动时单条 dbq 实测 2.5s 以上，一旦叠加就跨过
#   5s 窗口，于是第二次提交**不**触发限流、断言红——红的样子像"限流坏了"，真因是判据与慢查询耦合。
#   第一版修法（seed 紧邻触发）只治了"触发"这一头：seed 自己也可能撞窗——本段唯一计数的提交是
#   A1b-lead-ok（蜜罐/校验失败都在限流器之前返回、不计数），温 psql 下两条 dbq 只花 ~1s，
#   seed 落在 :99 的 5s 窗口内 ⇒ seed 自己先被限流（实测红过这条）。
#   定版修法：**绝对时长兜底 + 相邻触发**。sleep 5 保证 seed 与 :99 相隔必 ≥5s（秒级粒度，
#   elapsed>=5 即放行），seed 成功即开新窗口；紧随的 trigger 与 seed 之间只隔一次 curl（~10ms），
#   必在闸上。两头都不再看中间查询的快慢。
sleep 5   # 过 A1b-lead-ok 打开的 5s 窗口，seed 才可能成功（判据不替环境的快慢背书）
#   多出的 seed 落库由段首的 `DELETE ... LIKE '%UATLead%'` 兜住，且其公司名不含"UATLead公司"、
#   不会污染 A1b-lead-db 的计数判据。
ck A1b-lead-ratelimit-seed '"success":true' "$(curl -s $B/api/lead -H "$J" -d '{"company":"UATLead限流种子","email":"seed@uat-lead.com","source":"pricing"}')"
ck A1b-lead-ratelimit '提交过于频繁' "$(curl -s $B/api/lead -H "$J" -d '{"company":"UATLead公司2","email":"x2@y.co"}')"

# ---------- A1m ★ F-69（2026-09-26 批 I-8）12 语种《产品手册》PDF 公开下载面 ----------
# 缺陷因果链：批H 把 12 份语种手册铺到了服务端 manual_pdf_dir，但 server.go 只注册了
# /docs/terms|sla|privacy，**全仓没有 /docs/manual 路由**；spa.go 的 "/" 兜底对未知路径回
# **200 + 整页 index.html**（线上实测 2,591 B 壳）。于是客户点手册链接拿到一个状态码很绿的
# HTML 空壳——正是 AGENTS §一·6「托管物只判 200 是无效断言」在服务端一侧的形态。
# 改法与闸门分工（三条各管一段，别互相替代）：
#   · internal/api/docs_manual.go       —— 处理方本身（语种码过白名单＝兼路径穿越闸门、
#     复用 loadManualPDF 的 语种→en→zh 回落链、出门前验 %PDF 魔数）；
#   · docs_manual_test.go               —— CI 级：12 语种逐码 + 回落披露 + 负向形态 +
#     **真 routes() 接线**（抓「注册点被删」，那是 F-69 的成因）；
#   · 本段 A1m                          —— 真服务真 mux：判据四件套（200 + application/pdf
#     + %PDF 魔数 + 非 HTML 壳）+ 回落链如实披露 + 三条负向 + 穿越不泄漏；
#   · deploy/smoke_manual_pdf.sh        —— 线上铺库后的**真文件**探针，含体积下限与 %%EOF 尾。
# ⚠️ 本段用 200B 出头的合成 PDF，故**不锁体积下限**（在 UAT 里锁 20KB 等于锁夹具文件大小，
#    与线上铺库正确性无关，只会造出长期红灯）；体积判据留在上面那份冒烟脚本里。
MDIR=$(mktemp -d)
# 夹具命名按**URL 码**（zh-hant.pdf 而非 zh_hant.pdf），对齐交付包 LangCross-User-Guide-zh-hant.pdf
# 那一套连字符口径；下划线码由 loadManualPDF 的连字符变体那一腿命中，两种写法都被覆盖。
# 正文里埋 LC-MANUAL-<码> 标记：唯一作用是让「请求 ja 实际拿到 zh」这类静默回落**看得见**
# （F-64 同族教训：状态码诚实、内容说谎）。
for L in zh zh-hant en ru fr ar es pt de ja ko th; do
  printf '%%PDF-1.4\n%% LC-MANUAL-%s\n1 0 obj<<>>endobj\ntrailer<</Root 1 0 R>>\n%%%%EOF\n' "$L" >"$MDIR/$L.pdf"
done
dbcfg manual_pdf_dir "$MDIR"
# 每语种一行判据，五态各自累加到 $why，最后交给 ck（ck 只认「ok」）。
# 用 printf 到变量而不是直写文件判绿：任何一态取不到值都要落进 got 里，
# 否则「curl 没连上服务」会被反向 grep 判成「不是 HTML」而假绿。
for L in zh zh-hant en ru fr ar es pt de ja ko th; do
  MB="$MDIR/out-$L.bin"
  META=$(curl -s -o "$MB" -w '%{http_code}|%{content_type}|%{size_download}' "$B/docs/manual/$L.pdf")
  MST=${META%%|*}
  MCT=$(printf '%s' "$META" | cut -d'|' -f2)
  MSZ=$(printf '%s' "$META" | cut -d'|' -f3)
  why=""
  [ "$MST" = "200" ] || why="$why status=$MST"
  case "$MCT" in application/pdf*) ;; *) why="$why ct=$MCT";; esac
  head -c 5 "$MB" 2>/dev/null | grep -q '%PDF-' || why="$why no-%PDF-magic"
  if head -c 4096 "$MB" 2>/dev/null | grep -qiE '<!doctype[[:space:]]+html|<html'; then why="$why html-shell"; fi
  grep -qa "LC-MANUAL-$L" "$MB" 2>/dev/null || why="$why wrong-lang-file"
  [ -s "$MB" ] || why="$why empty-body"
  ck A1m-manual-pdf-$L '^ok$' "ok$why"
  rm -f "$MB"
done
# 回落链披露：抽掉 th.pdf 后请求 th，必须拿到 en.pdf 的**字节**，且响应头文件名不得假装是 th.pdf。
# 这一条锁的是「回落可以，但必须说实话」——客户拿到英文手册不稀奇，稀罕的是下载名写着 th.pdf。
mv "$MDIR/th.pdf" "$MDIR/th.pdf.bak"
THH=$(curl -s -D - -o "$MDIR/th.bin" "$B/docs/manual/th.pdf" | tr -d '\r')
THV=$(python3 - "$MDIR/th.bin" <<'PY'
import sys
try:
    d = open(sys.argv[1], 'rb').read()
except OSError:
    print("no-body")       # 体都没落地（服务没答/连接失败）：判红并留可读原因，别让 traceback 刷屏
    sys.exit(0)
print("en-bytes" if b"LC-MANUAL-en" in d and b"LC-MANUAL-th" not in d else "not-en")
PY
)
THF=$(printf '%s' "$THH" | grep -iE '^content-disposition:' | tr -d '\r')
if [ "$THV" = "en-bytes" ] && printf '%s' "$THF" | grep -q 'en.pdf' && ! printf '%s' "$THF" | grep -q 'th\.pdf'; then
  PASS=$((PASS+1)); echo "PASS|A1m-manual-fallback-discloses-en"
else
  FAIL=$((FAIL+1)); echo "FAIL|A1m-manual-fallback-discloses-en|want[回落 en 且下载名=en.pdf]|got[$THV | ${THF:0:160}]"
fi
mv "$MDIR/th.pdf.bak" "$MDIR/th.pdf"; rm -f "$MDIR/th.bin"
# 负向①：白名单外语种码 → 400 校验错（**绝不**静默回落到中文，那是 F-64 的复发形态）
ck A1m-manual-badlang '"success":false' "$(curl -s $B/docs/manual/xx.pdf)"
ck A1m-manual-badlang-code '不支持的手册语种|手册语种' "$(curl -s $B/docs/manual/xx.pdf)"
# 负向②：目录索引 → 404 且必须是 JSON 错误体，不是 200 的 SPA 整页壳（壳里有 window.__BRANDING__）
IDX=$(curl -s -o "$MDIR/idx.bin" -w '%{http_code}|%{content_type}' "$B/docs/manual/")
if [ "${IDX%%|*}" = "404" ] && ! printf '%s' "$IDX" | grep -q 'text/html' && ! grep -qa '__BRANDING__' "$MDIR/idx.bin" 2>/dev/null; then
  PASS=$((PASS+1)); echo "PASS|A1m-manual-index-404-not-spa"
else
  FAIL=$((FAIL+1)); echo "FAIL|A1m-manual-index-404-not-spa|want[404 且非 HTML 壳]|got[$IDX | $(head -c 120 "$MDIR/idx.bin" 2>/dev/null)]"
fi
# 负向③：未铺库 → 如实 404「尚未上传」，而不是漏给兜底变 200 HTML。
# 判据要读 %PDF 魔数：只判 404 会漏掉「配置清空但旧单文件链顶上」这种半绿——
# 本地工作目录若恰好有 manual.pdf 就会命中该链，这里因此同时拒绝 PDF 魔数。
dbcfg manual_pdf_dir ""
NOMAN=$(curl -s -o "$MDIR/no.bin" -w '%{http_code}' "$B/docs/manual/de.pdf")
if { [ "$NOMAN" = "404" ] || [ "$NOMAN" = "500" ]; } && ! head -c 5 "$MDIR/no.bin" 2>/dev/null | grep -q '%PDF-'; then
  PASS=$((PASS+1)); echo "PASS|A1m-manual-not-configured-no-pdf($NOMAN)"
else
  FAIL=$((FAIL+1)); echo "FAIL|A1m-manual-not-configured-no-pdf|want[404/500 且非 PDF 字节]|got[$NOMAN | $(head -c 120 "$MDIR/no.bin" 2>/dev/null)]"
fi
# 收尾：目录键复位 + 清场，不给后面的断言留「手册已铺库」的假前提
dbcfg manual_pdf_dir "" >/dev/null 2>&1
rm -rf "$MDIR"

# ---------- A2 管理员登录 ----------
# 长度 >30 而不是解析 JWT：套件后面所有超管接口都要这个头，只要拿到「像样的 token」即可，
# 去 jwt 库验签会把断言绑死在签名算法上，收益不抵维护成本。
AT=$(tok $ADMIN_USER $ADMIN_PASS)
[ ${#AT} -gt 30 ] && { PASS=$((PASS+1)); echo "PASS|A2-admin-login(${#AT}b)"; } || { FAIL=$((FAIL+1)); echo "FAIL|A2-admin-login|AT=[$AT]"; }
AH="Authorization: Bearer $AT"
# /me 要能看出管理员身份：前端后台入口（roleLevelSafe(user.role)）与 e2e 的超管用例都按这个
# 字段判权，登录返回里掉了 role 就等于整条后台链路对前端不可达。
ck A2-admin-me 'admin|super' "$(curl -s $B/api/auth/me -H "$AH")"

# ---------- A3 注册 / 重名 / 错误密码 / 协议 ----------
ck A3-register-A '"success":true' "$(reg uatuser_a uatpass123 uatcorpA UAT公司A uat_a@test.com)"
T1=$(tok uatuser_a uatpass123); H1="Authorization: Bearer $T1"
ck A3-register-B '"success":true' "$(reg uatuser_b uatpass123 uatcorpB UAT公司B uat_b@test.com)"
T2=$(tok uatuser_b uatpass123); H2="Authorization: Bearer $T2"
# 唯一性分两条测：注册接口这条带重复的「用户名 + 租户码」，期望词把两种拦截形态都兜住
# （租户创建失败 / UNIQUE / 已存在）；用户名这条按 2026-10-21 新方案**必须允许同租户重名**
# （用户名不再是登录标识），故用一对专用名字走完整入职链，最后按库里那两行数判。
# 租户码重复这一腿走公开注册（不带邀请码 ⇒ 进「新建租户」分支撞 tenants.code）。
ck A3-dup-tenantcode '租户创建失败|UNIQUE|已存在' "$(reg uatuser_a uatpass123 uatcorpA 重复 uat_dup@test.com)"
# A3-dup-username（★ 2026-10-21 新方案：用户名不再是登录标识，同租户**允许**重名）
# ★ 2026-10-24 多身份 B3-c（R9）两处改动，理由不同但都必须跟着改，否则整段判据失效：
#   ① 载荷去掉 password：企业档建号不再收初始口令（带着它 400 在闸门，两次「成功」都拿不到）。
#   ② 光看两次 create 都回 success **已经不是这条判据**——R9 之后这一步一个 users 行都不建，
#      「success 两次」在"根本没插入"和"插入了两行同名"之间完全同形（本仓反复踩的假绿族）。
#      所以工装把两段走全（发链接 → 本人注册），最后**按库数行**：两行同名且都归这个租户才算「允许重名」。
# AID 现查自库：租户 id 取决于建号顺序，写死会在种子数据变化后打到错的租户上（那就成了插新号）。
# ★ 同批修正一处工装自伤：旧写法取的是 users.id 当 tenant_id 用（注释说的是租户 id、SQL 选的是主键），
#   多身份下同用户名还可能命中多行 ⇒ 一律改按 tenant_id 取，并限定 tenant_id>0。
# ★ 2026-10-25 UAT 红归因批①：**必须再钉 is_home=1**。多身份批之后同一个用户名有两条行
#   （家行 + 登录时补建的个人 `pa_` 行），PostgreSQL 对"无 ORDER BY 的 LIMIT 1"实测回的是**非家行**
#   （个人租户），而登录 token 归并到**家行**（iam/account.go 的代表行规则）——
#   夹具于是往 A 租户写、断言去 B 租户读，整段链"实现全对、读数全错"（2026-10-25 主矩阵 55 条红同此根因）。
AID=$(dbq "SELECT tenant_id FROM users WHERE username='uatuser_a' AND is_home=1 AND tenant_id>0 LIMIT 1" | tr -d '[:space:]')
mf_onboard "$AH" "$AID" "uat_dup_name" "uat_dup_name1@test.com" uatpass123 user 0
ck A3-dup-username-first '"success": *true' "$MF_REG"
mf_onboard "$AH" "$AID" "uat_dup_name" "uat_dup_name2@test.com" uatpass123 user 0
ck A3-dup-username-allowed '"success": *true' "$MF_REG"
DUPROWS=$(dbq "SELECT COUNT(*) FROM users WHERE username='uat_dup_name' AND tenant_id=$AID" | tr -d '[:space:]')
[ "$DUPROWS" = "2" ] && { PASS=$((PASS+1)); echo "PASS|A3-dup-username-two-rows($DUPROWS)"; } || { FAIL=$((FAIL+1)); echo "FAIL|A3-dup-username-two-rows(got $DUPROWS, want 2 —— 同租户重名必须真落库两行)"; }
ck A3-bad-login '密码|失败|incorrect|invalid|UNAUTHORIZED' "$(curl -s $B/api/auth/login -H "$J" -d '{"username":"uatuser_a","password":"wrongpass"}')"
ck A3-no-agree '同意|协议' "$(curl -s $B/api/auth/register -H "$J" -d '{"username":"uatuser_x","password":"uatpass123","code":"uatcorpD","name":"X","email":"uat_x@test.com"}')"

# ---------- A3lang 后端语言识别（★ 2026-09-24 〇-S #12） ----------
# 语种判定与 JSON 提示改写的实现口径在 internal/i18n + lang_middleware.go，
# 本段是「真实接口面」级闸门：withLang 接线被挪位、词条键被改坏，这里都会红。
# 刻意避开登录端点——失败计数限流（5 次/5 分钟）会把后面整条套件的 tok() 连带锁死；
# lead 校验失败不计提交限流、404 兜底无状态，是两条零副作用的探针。
# 无头请求必须保持中文：这是本套件全部存量断言的兼容红线（翻成英文则全线连坐）。
LEAD_BAD='{"company":"   ","email":"a@b.co"}'
ck A3lang-zh-default '"请填写公司/团队名称"' "$(curl -s $B/api/lead -H "$J" -d "$LEAD_BAD")"
ck A3lang-en '"Company/team name is required"' "$(curl -s $B/api/lead -H "$J" -H 'X-App-Lang: en' -d "$LEAD_BAD")"
ck A3lang-ja-to-en 'Company/team name is required' "$(curl -s $B/api/lead -H "$J" -H 'X-App-Lang: ja' -d "$LEAD_BAD")"
ck A3lang-zhhant-stays-zh '"请填写公司/团队名称"' "$(curl -s $B/api/lead -H "$J" -H 'X-App-Lang: zh_hant' -d "$LEAD_BAD")"
# ③ 类内联 error 键（spa 404 兜底写法）同样随语种改写；英文码值不在词条表必须原样
ck A3lang-error-field-en '"error":"API endpoint not found"' "$(curl -s -H 'X-App-Lang: en' $B/api/uat-lang-probe-missing)"
ck A3lang-error-field-zh '"error":"接口不存在"' "$(curl -s $B/api/uat-lang-probe-missing)"

# ---------- A3p 职业角色（2026-09-19：job_role 绑用户不绑企业 + persona 角色包） ----------
# ① 出厂字典：PersonaMigrate 种入 8 角色，公开接口与注册配置必须能读到（注册下拉数据源）
ck A3p-personas-public '"success":true' "$(curl -s $B/api/register/personas)"
ck A3p-personas-seeded 'sales' "$(curl -s $B/api/register/personas)"
ck A3p-config-personas '"personas"' "$(curl -s $B/api/auth/register-config)"
# ② 个人注册带 job_role=sales → 落库 users.job_role，/api/auth/me 回读（个人分支同样生效）
ck A3p-register-role '"success":true' "$(curl -s $B/api/auth/register -H "$J" -d '{"username":"uatuser_rp","password":"uatpass123","type":"personal","name":"角色测试","email":"uat_rp@test.com","agreed":true,"job_role":"sales"}')"
ck A3p-role-db 'sales' "$(dbq "SELECT job_role FROM users WHERE username='uatuser_rp' LIMIT 1")"
RP_T=$(tok uatuser_rp uatpass123); RP_H="Authorization: Bearer $RP_T"
ck A3p-role-me '"job_role":"sales"' "$(curl -s $B/api/auth/me -H "$RP_H")"
# ③ 转岗：本人可改（POST /api/me/job-role）；未知角色拒绝——后端按启用中 persona 字典校验
ck A3p-switch-role '"success":true' "$(curl -s $B/api/me/job-role -H "$RP_H" -H "$J" -d '{"job_role":"pm"}')"
ck A3p-switch-db 'pm' "$(dbq "SELECT job_role FROM users WHERE username='uatuser_rp' LIMIT 1")"
ck A3p-bad-role-reject '不存在|已停用' "$(curl -s $B/api/me/job-role -H "$RP_H" -H "$J" -d '{"job_role":"no_such_role"}')"
# ④ 注册带非法角色：静默忽略（建号成功、角色不落库），不阻断注册主链路
ck A3p-bad-reg-role-ignored '"success":true' "$(curl -s $B/api/auth/register -H "$J" -d '{"username":"uatuser_rq","password":"uatpass123","type":"personal","name":"忽略测试","email":"uat_rq@test.com","agreed":true,"job_role":"no_such_role"}')"
RJ=$(dbq "SELECT COALESCE(job_role,'') FROM users WHERE username='uatuser_rq' LIMIT 1" | tr -d '[:space:]')
[ "$RJ" != "no_such_role" ] && { PASS=$((PASS+1)); echo "PASS|A3p-bad-reg-role-empty"; } || { FAIL=$((FAIL+1)); echo "FAIL|A3p-bad-reg-role-empty|got[$RJ]"; }

# ---------- A3L ★ F-17（2026-09-25 批E）注册界面语种落库 users.preferred_lang ----------
# 邮件语种跟随的前置地基：注册载荷 app_lang 优先、X-App-Lang 头兜底，12 码白名单外
# 一律落空串（=中文链路，与 job_role「非法值静默忽略不阻断注册」同口径）。
# 三条都过 dbq 直读库判等值：接口回 success 不代表语种真的存下来了。
ck A3L-register-lang-en '"success":true' "$(curl -s $B/api/auth/register -H "$J" -d '{"username":"uatuser_len","password":"uatpass123","type":"personal","name":"语种EN","email":"uat_len@test.com","agreed":true,"app_lang":"en"}')"
PL_EN=$(dbq "SELECT COALESCE(preferred_lang,'') FROM users WHERE username='uatuser_len' LIMIT 1" | tr -d '[:space:]')
[ "$PL_EN" = "en" ] && { PASS=$((PASS+1)); echo "PASS|A3L-lang-payload(en)"; } || { FAIL=$((FAIL+1)); echo "FAIL|A3L-lang-payload(want=en|got=$PL_EN)"; }
# 头兜底：载荷不带 app_lang，只有 X-App-Lang: ja 头 → 同样落 ja（前端 authHeaders 恒带此头）
ck A3L-register-lang-hdr '"success":true' "$(curl -s $B/api/auth/register -H "$J" -H 'X-App-Lang: ja' -d '{"username":"uatuser_lja","password":"uatpass123","type":"personal","name":"语种JA","email":"uat_lja@test.com","agreed":true}')"
PL_JA=$(dbq "SELECT COALESCE(preferred_lang,'') FROM users WHERE username='uatuser_lja' LIMIT 1" | tr -d '[:space:]')
[ "$PL_JA" = "ja" ] && { PASS=$((PASS+1)); echo "PASS|A3L-lang-header(ja)"; } || { FAIL=$((FAIL+1)); echo "FAIL|A3L-lang-header(want=ja|got=$PL_JA)"; }
# 白名单外语种（zz）：建号必须照常成功，且语种落空串——脏值不得入库变成永久错语种
ck A3L-register-lang-bad '"success":true' "$(curl -s $B/api/auth/register -H "$J" -d '{"username":"uatuser_lzz","password":"uatpass123","type":"personal","name":"语种ZZ","email":"uat_lzz@test.com","agreed":true,"app_lang":"zz"}')"
PL_ZZ=$(dbq "SELECT COALESCE(preferred_lang,'') FROM users WHERE username='uatuser_lzz' LIMIT 1" | tr -d '[:space:]')
[ -z "$PL_ZZ" ] && { PASS=$((PASS+1)); echo "PASS|A3L-lang-invalid-empty"; } || { FAIL=$((FAIL+1)); echo "FAIL|A3L-lang-invalid-empty|got=$PL_ZZ"; }

# ---------- A4 注册赠送余额 ----------
BAL1=$(curl -s "$B/api/billing/balance" -H "$H1")
ck A4-balance-shape 'points_available' "$BAL1"
echo "INFO|balance-userA|$BAL1"

# ---------- A5 模型路由指向 mock LLM ----------
# 本条是整套件的前置：不指向 mock_llm，后面所有翻译/扣费断言都会打到真实供应商。
# embed_* 一并指过去：知识库检索类接口在没有嵌入端点时是另一条失败路径，容易误判成产品缺陷。
MS=$(curl -s $B/api/admin/models/save -H "$AH" -H "$J" -d "{\"api_base\":\"${MOCK_LLM_URL:-http://127.0.0.1:8901}/v1\",\"api_key\":\"sk-mock-uat\",\"model\":\"mock-mt\",\"embed_api_base\":\"${MOCK_LLM_URL:-http://127.0.0.1:8901}/v1\",\"embed_api_key\":\"sk-mock-embed\"}")
ck A5-models-save '"success":true' "$MS"
ck A5-models-set '"set":true' "$(curl -s $B/api/admin/models -H "$AH")"
MG=$(curl -s $B/api/admin/models -H "$AH")
# ★ 密钥掩码回显（工程约定第三节）：管理台读模型配置时 api_key 必须以 **** 形式回显，
#   真密钥出现在这里就是「GET 接口泄明文」级缺陷，比翻译挂掉更严重，所以单独开一条锁。
#   期望值写成 {4} 而不是完整掩码串：掩码长度随实现变（前 4 后 4 等），只有「含 ****」不变。
echo "$MG" | grep -qE '\*\*\*\*' && { PASS=$((PASS+1)); echo "PASS|A5-mask"; } || { FAIL=$((FAIL+1)); echo "FAIL|A5-mask|$MG"; }

# ---------- A6 估价 ----------
# ★ 2026-10-13 用户令⑦（#31）「预估的积分也不准」：这一段的判据从「信封有没有 success」
# 扩成「读数合不合法＋量级对不对＋句数还进不进成本」。
# 旧形态只 ck '"success":true' 一条，属于 §一·3 点名的**假成功判据**——
# 现网截图那条输入（180 个拉丁字符、单语种、专业档）横幅出 30~75 积分、实收 1 积分，
# 而当时的 A6 是**绿的**：接口返回得一切正常，只是数算错了，信封判据看不见金额。
# 公式本体已由 backend-go/internal/engine/costmodel_test.go 钉住，A 段这几条钉的是
# 「接口有没有把那份公式接到出参上」（改接线不改公式时，单测那边不会红，只有这里会红）。
ck A6-estimate '"success":true' "$(curl -s $B/api/translation/estimate -H "$H1" -H "$J" -d '{"text":"早上好，欢迎使用翻译助手平台进行文本翻译测试。","target_langs":["en"],"mode":"fast"}')"
# A6-TXT：含 "e.g." 与 "600912.SH" 的那条真实输入——旧公式把这两个点各当一句，
# 一段话数成 8 句，再乘「每句 500 token × 2 轮」，于是 12,000 token 起步（30 积分）。
# 这条文本就是本段的靶子，别换成"干净的句子"（换了判据射程会归零，锁还在但抓不到东西）。
A6_TXT='Root cause visible in the log: the ledger is keyed by req.Code (suffixed, e.g. 600912.SH), my test read the bare code. Fix the test keys to use the same withSuffix derivation'
A6_LONG=$(python3 -c "print('$A6_TXT'*40)")
A6J=$(curl -s $B/api/translation/estimate -H "$H1" -H "$J" -d "{\"text\":\"$A6_TXT\",\"target_langs\":[\"en\"],\"mode\":\"pro\",\"ui_lang\":\"zh\"}")
# A6① 读数合法性：points_min ≥1 且 max ≥ min（恒零报文与"没算"在报文上同形＝F-49 那一族）
A6R=$(echo "$A6J" | python3 -c 'import sys,json
d=json.load(sys.stdin)
a,b=int(d.get("points_min",0)),int(d.get("points_max",0))
print("OK" if a>=1 and b>=a else "BAD")' 2>/dev/null || echo ERR)
echo "$A6R" | grep -qE '^OK$' && { PASS=$((PASS+1)); echo "PASS|A6-points-nonzero"; } || { FAIL=$((FAIL+1)); echo "FAIL|A6-points-nonzero|got=${A6J:0:220}"; }
# A6② 量级红线：截图那条必须落在**两位数以内**的积分档（旧公式在这里出 30~75，实收 1）。
# ★ 2026-12-04 复核腿存活批 D2：pro 档校对腿输出预算下限从 2048 提到 1024 token 档后，
#   预估侧按同一组常量（reviewOutFloorTokens）计入校对成本 ⇒ 本条读数由个位数升到 15。
#   阈值随「与实扣同尺」上调到 20：仍然把旧公式的 30~75 挡在外面，且不再把
#   「预估如实反映校对预算」误判成回归（反向对照 A6③ 仍要求长文显著抬高）。
A6R=$(echo "$A6J" | python3 -c 'import sys,json
d=json.load(sys.stdin)
print("OK" if int(d.get("points_max",999))<=20 else "BAD")' 2>/dev/null || echo ERR)
echo "$A6R" | grep -qE '^OK$' && { PASS=$((PASS+1)); echo "PASS|A6-points-magnitude"; } || { FAIL=$((FAIL+1)); echo "FAIL|A6-points-magnitude|want<=20 got=${A6J:0:220}"; }
# A6③ 射程对照（② 的反向那一半）：源文 ×40 之后读数必须显著抬高。
# 没有这一条，② 可能只是"接口恒回 1 积分"的空转锁——负向腿恒零命中必须配一枚正向对照。
A6JL=$(curl -s $B/api/translation/estimate -H "$H1" -H "$J" -d "{\"text\":\"$A6_LONG\",\"target_langs\":[\"en\"],\"mode\":\"pro\",\"ui_lang\":\"zh\"}")
A6R=$(A6_SHORT="$A6J" A6_LONGR="$A6JL" python3 -c 'import json,os
s=int(json.loads(os.environ["A6_SHORT"]).get("points_min",0))
l=int(json.loads(os.environ["A6_LONGR"]).get("points_min",0))
print("OK" if l>3*s and s>=1 else "BAD")' 2>/dev/null || echo ERR)
echo "$A6R" | grep -qE '^OK$' && { PASS=$((PASS+1)); echo "PASS|A6-long-text-scales"; } || { FAIL=$((FAIL+1)); echo "FAIL|A6-long-text-scales|short=${A6J:0:120}|long=${A6JL:0:120}"; }
# A6④ 结构红线：语种数进成本、句数不进成本。
# 单语 vs 四语（同一份文本）：积分必须涨到 ≥3 倍（取整后不严格 4 倍），
# 而出参 sentences 读数**一字不变**——它是展示读数，一旦回到成本公式里就是本批缺陷复活。
A6J4=$(curl -s $B/api/translation/estimate -H "$H1" -H "$J" -d "{\"text\":\"$A6_TXT\",\"target_langs\":[\"en\",\"en\",\"en\",\"en\"],\"mode\":\"pro\",\"ui_lang\":\"zh\"}")
A6R=$(A6_ONE="$A6J" A6_FOUR="$A6J4" python3 -c 'import json,os
a=json.loads(os.environ["A6_ONE"]); b=json.loads(os.environ["A6_FOUR"])
pa,pb=int(a.get("points_min",0)),int(b.get("points_min",0))
sa,sb=int(a.get("sentences",0)),int(b.get("sentences",0))
print("OK" if pb>=3*pa and pa>=1 and sa==sb and sa>=1 else "BAD")' 2>/dev/null || echo ERR)
echo "$A6R" | grep -qE '^OK$' && { PASS=$((PASS+1)); echo "PASS|A6-langs-cost-sentences-readout"; } || { FAIL=$((FAIL+1)); echo "FAIL|A6-langs-cost-sentences-readout|one=${A6J:0:120}|four=${A6J4:0:120}"; }
# A6⑤ 文件形态（只有段数）：不许估成零消耗
A6JS=$(curl -s $B/api/translation/estimate -H "$H1" -H "$J" -d '{"segment_count":12,"target_langs":["en"],"mode":"fast"}')
A6R=$(echo "$A6JS" | python3 -c 'import sys,json
d=json.load(sys.stdin)
print("OK" if d.get("success") and int(d.get("points_min",0))>=1 else "BAD")' 2>/dev/null || echo ERR)
echo "$A6R" | grep -qE '^OK$' && { PASS=$((PASS+1)); echo "PASS|A6-segment-form-nonzero"; } || { FAIL=$((FAIL+1)); echo "FAIL|A6-segment-form-nonzero|got=${A6JS:0:220}"; }
echo "INFO|A6-estimate|$A6J"

# ---------- A6b ★ 即时翻译 SSE 的分段能力与 delta 洁净（2026-11-01 DEF-P1-04/05 发版判据） ----------
# 这条腿测的是**流式那一侧**，四件事都必须同时成立（历史病症：气泡里流进 <t> 标签、
# 段落被压成一坨、pro 档"读到的"与"成品"是两份东西）：
#   ① 有 delta 帧（没有就一切"看起来对"＝空转，所以先钉射程再钉内容，AGENTS §一·6 同口径）；
#   ② 任一 delta 帧**不含**契约标签 <t / </t；
#   ③ delta 拼接里**必须有正文**（只有段间分隔符＝流式腿空转——本轮第一次跑出来的正是这一形态）；
#   ③b done 非空且带上游正文（`TranslatedEN`）；
#   ④ fast 与 pro 各跑一次都要满足以上三条（pro 档流式吐的是审校稿，不是"没输出"）。
# ⚠️ 本条刻意**不**断言"pro 的 delta 必须与 fast 不同"——上游是模型，两档同词是合法结果；
#    "初翻被静默"由 engine 侧 text_paragraph_gate_test.go 用确定性假上游钉（那里才分得开）。
# ★★ 也刻意**不**在 HTTP 级钉"delta 拼接 === done"与"空行段数必须等于 3"，两条理由都要写出来：
#   1) delta 与最终腿是**两条管线**（AGENTS §25 第一条）：delta 只过"契约提取＋伪标签拆除"两层，
#      术语替换／去中文／尾段截断／审校改写**只在最终腿** ⇒ 上游回显形态下两侧可以合法不相等，
#      把它写成等值锁就是一条恒红的锁（施工方案 §B2-3.1 末尾"闸门改写单列"同族）。
#   2) "三段进三段出"要的是**上游按段作答**这一行为；UAT 的桩按"把提示词逐行回显"作答，
#      它对段落结构的忠实度不是产品的性质 ⇒ 拿它当判据＝替上游形态背书。
#      结构等值由 engine 侧那把确定性假上游钉（用例 1/4/8：段数==3、段间 \n\n、两级分隔符都在）。
#   ⇒ 那本段证的是什么？证的是**流式那条腿真被走到、且不把契约标签投给客户**——这在本仓是第一次：
#      桩原先只回 JSON，而客户端（llm.Client.StreamChat）一见 Content-Type 不是 text/event-stream
#      就判"端点不支持流式"并**透明回退非流式** ⇒ delta 帧在整条 UAT 矩阵里从来没有出现过，
#      交付一切正常、死着的正是流式腿（AGENTS §一·12"有自动降级的链路，能交付不算验收"）。
A6B_SRC='第一段：甲乙丙丁戊己。\n\n第二段：庚辛壬癸子丑寅卯。\n\n第三段：辰巳午未申酉戌亥。'
for A6B_MODE in fast pro; do
  A6B_BODY=$(curl -sN --max-time 120 $B/api/chat/stream -H "$H1" -H "$J" \
    -d "{\"message\":\"$A6B_SRC\",\"options\":{\"target_langs\":[\"en\"],\"mode\":\"$A6B_MODE\",\"lang\":\"zh\"}}")
  A6B_R=$(A6B_MODEV="$A6B_MODE" A6B_BODYV="$A6B_BODY" python3 -c '
import json,os,re,sys
mode=os.environ["A6B_MODEV"]
deltas=[];done_reply=""
for line in os.environ["A6B_BODYV"].split("\n"):
    if not line.startswith("data:"): continue
    payload=line[5:].strip()
    if not payload or payload=="[DONE]": continue
    try: fr=json.loads(payload)
    except Exception: continue
    if fr.get("type")=="delta": deltas.append(str(fr.get("text","")))
    if fr.get("type")=="done": done_reply=str((fr.get("result") or {}).get("reply") or "")
if not deltas: sys.exit("NO-DELTA(射程失效：一条 delta 都没有 ⇒ 流式腿根本没被走到，本段其余判据失去前提)")
joined="".join(deltas)
if not joined.strip(): sys.exit("EMPTY-DELTA(有 %d 帧却没有一个字是正文：只剩段间分隔符＝流式腿空转)" % len(deltas))
if any(re.search(r"</?\s*t\b", d, re.I) for d in deltas): sys.exit("LEAK-TAG(delta 里出现契约标签)")
if not done_reply.strip(): sys.exit("EMPTY-DONE")
if "TranslatedEN" not in done_reply: sys.exit("NO-PAYLOAD(done 里没有上游正文 ⇒ 整条链其实没翻)")
print("OK")
' 2>&1 | tail -1)
  if [ "$A6B_R" = "OK" ]; then PASS=$((PASS+1)); echo "PASS|A6b-stream-paragraphs-$A6B_MODE"; else FAIL=$((FAIL+1)); echo "FAIL|A6b-stream-paragraphs-$A6B_MODE|got=${A6B_R:0:160}"; fi
done

# ---------- A6c ★ 分段维进没进预估（2026-11-01 DEF-P1-05 B2-2；与 A6b 成对，缺一半等于没验） ----------
# A6b 证的是"开着分段时长文真按段交付"；这一条证的是**同一份输入下报价跟着形态走**。
# 由来（施工方案 §B2-2 那条★★）：分段＝固定指令开销 × 段数，成本真的更高；
# 如果执行按分段跑、横幅仍按整篇报，客户按预估备的钱**不够花**——
# 那是 §一·5④ 那一族「两把尺子」最坏的形态（不是报错，是账单对不上横幅）。
# 三条判据取向：
#   ① 开关开 vs 关 ⇒ 同一份 3 段源文的读数必须**不等**（开的那一档更高）；
#   ② 上限压到 1 积分 ⇒ 判定必须回落整篇，读数必须**等于"关"那一档**
#      （回落是成本保护：不报错、不加钱、照常交付——写成都报错就是把保护做成故障）；
#   ③ 全部钉回"没配"之后读数必须回到 ① 的那一档（证明这条维是**可逆的运行期档位**，不是构建期常量）。
# ⚠️ 判据一律用"两档读数之间的等值/大小关系"，不写死任何积分数：系数与汇率都是运维可改的现值，
#    写死数字的锁在调过档的库上恒红，而恒红最后总是被人"放宽一点"抹掉（本仓反复踩的那一族）。
# ⚠️ 这三条都要求 UAT 实例带 `SYSTEM_CONFIG_CACHE_TTL_SEC=0`（run_uat／multi_instance 都已注入）：
#    否则 dbcfg 是库外进程写、进程内 5s 缓存不失效，"翻档没反应"会被读成产品缺陷。
A6C_ARGS="{\"text\":\"$A6B_SRC\",\"target_langs\":[\"en\"],\"mode\":\"pro\",\"ui_lang\":\"zh\"}"
a6cEst(){ curl -s --max-time 60 $B/api/translation/estimate -H "$H1" -H "$J" -d "$A6C_ARGS"; }
a6cMax(){ python3 -c 'import sys,json
try: print(int(json.load(sys.stdin).get("points_max",-1)))
except Exception: print(-1)'; }
dbcfg text_chat_per_paragraph 1 >/dev/null
A6C_ON=$(a6cMax <<<"$(a6cEst)")
dbcfg text_chat_per_paragraph 0 >/dev/null
A6C_OFF=$(a6cMax <<<"$(a6cEst)")
ck A6c-estimate-carries-segmentation-dim '^[0-9]+$' "$A6C_ON"
ck A6c-estimate-off-is-number '^[0-9]+$' "$A6C_OFF"
A6C_CMP=$(A6C_ONV="$A6C_ON" A6C_OFFV="$A6C_OFF" python3 -c 'import os,sys
on=int(os.environ["A6C_ONV"]); off=int(os.environ["A6C_OFFV"])
if on<0 or off<0: sys.exit("PARSE-FAIL(预估读数取不到，本条无判据)")
sys.exit("OK" if on>off else "EQUAL(开关翻档后预估一字不变 ⇒ 分段维没进预估)")' 2>&1 | tail -1)
[ "$A6C_CMP" = "OK" ] && { PASS=$((PASS+1)); echo "PASS|A6c-seg-dim-in-estimate(on=$A6C_ON off=$A6C_OFF)"; } \
  || { FAIL=$((FAIL+1)); echo "FAIL|A6c-seg-dim-in-estimate|got=$A6C_CMP(on=$A6C_ON off=$A6C_OFF)"; }
# ② 上限压成 1 积分 ⇒ 分段预估超上限 ⇒ 本次按整篇估（读数必须与"关"那一档相等，且零报错）。
dbcfg text_chat_per_paragraph 1 >/dev/null
dbcfg chat_segment_max_points 1 >/dev/null
A6C_EST=$(a6cEst)
A6C_FALLBACK=$(a6cMax <<<"$A6C_EST")
ck A6c-points-cap-fallback-no-error '"success":true' "$A6C_EST"
A6C_EQ=$(A6C_FB="$A6C_FALLBACK" A6C_OFFV="$A6C_OFF" python3 -c 'import os,sys
fb=int(os.environ["A6C_FB"]); off=int(os.environ["A6C_OFFV"])
sys.exit("OK" if fb==off else "NEQ(回落档报价=%s 整篇档=%s ⇒ 回落与预估不是同一把尺子)"%(fb,off))' 2>&1 | tail -1)
[ "$A6C_EQ" = "OK" ] && { PASS=$((PASS+1)); echo "PASS|A6c-cap-fallback-quotes-whole-text($A6C_FALLBACK)"; } \
  || { FAIL=$((FAIL+1)); echo "FAIL|A6c-cap-fallback-quotes-whole-text|got=$A6C_EQ"; }
# ③ 两把键都钉回"没配"⇒ 回到默认开的那一档（可逆性；留着 0/1 进后面的段就是"改了配置没反应"最难查的形态）。
dbcfg text_chat_per_paragraph "" >/dev/null
dbcfg chat_segment_max_points "" >/dev/null
A6C_BACK=$(a6cMax <<<"$(a6cEst)")
A6C_RE=$(A6C_BACKV="$A6C_BACK" A6C_ONV="$A6C_ON" python3 -c 'import os,sys
b=int(os.environ["A6C_BACKV"]); on=int(os.environ["A6C_ONV"])
sys.exit("OK" if b==on else "NEQ(清空后=%s 默认开=%s ⇒ 库里「没表态」与「显式开」不同形)"%(b,on))' 2>&1 | tail -1)
[ "$A6C_RE" = "OK" ] && { PASS=$((PASS+1)); echo "PASS|A6c-keys-reset-restores-default($A6C_BACK)"; } \
  || { FAIL=$((FAIL+1)); echo "FAIL|A6c-keys-reset-restores-default|got=$A6C_RE"; }

# ---------- A7 聊天翻译 + 计量入账（usage_ledger 行增） ----------
# ★ 2026-09-21（#33 任务系统）：口径改为「净消耗」= 窗口前容量 + 窗口内新发放 − 窗口后容量。
# 原因有二：① 任务临时积分（有效期 3/7 天）到期早于体验台账，按「先到期先消耗」必然先被扣，
#         只看 trial 台账会把「消耗发生在任务台账上」误判成没扣费；
#       ② 本次 /api/chat 同时触发「每周发起翻译 +100 积分」自动发放，纯容量差值会被这笔
#         增量吃掉甚至翻正（实测 330000→359693）。任务发放台账的 total 单调不减，
#         用它补回增量即可还原真实消耗量（扣费本体仍由 B 阶段流水对账锁死）。
TID7=$(sess_tid "$H1")
# 取不到会话租户＝这条锁的尺子丢了，当场点名判红（绝不带着空号去拼 SQL，那只会得到一个语法错）
if [ -z "$TID7" ]; then FAIL=$((FAIL+1)); echo "FAIL|A7-metering(/api/auth/me 取不到 tenant_id，净消耗无法核对)"; fi
cap7(){ NOW7=$(date -u +%Y-%m-%dT%H:%M:%SZ); dbq "SELECT (SELECT COALESCE(SUM(\"left\"),0) FROM quota_grants WHERE tenant_id=$TID7 AND expires_at>'$NOW7') + (SELECT COALESCE(balance,0) FROM balance_accounts WHERE tenant_id=$TID7)"; }
gtot7(){ dbq "SELECT COALESCE(SUM(total),0) FROM quota_grants WHERE tenant_id=$TID7 AND kind='task'"; }
if [ -n "$TID7" ]; then Q1=$(cap7); G1=$(gtot7); L17=$(dbq "SELECT COUNT(*) FROM usage_ledger WHERE tenant_id=$TID7" | tr -dc '0-9'); fi
CH=$(curl -s $B/api/chat -H "$H1" -H "$J" --max-time 90 -d '{"message":"早上好，欢迎使用翻译助手平台。","options":{"target_langs":["en"]}}')
ck A7-chat-ok 'TranslatedEN' "$CH"
sleep 5
# ★ 2026-11-01 改成**两分支判据**。旧写法只认"净消耗>0"，而即时翻译自 2026-10-30 起有**免费档**：
#   走免费支时余额**物理上就是不动**（留痕行照写、不扣分）。于是这条锁在两种现场下给同一个读数——
#   「这一单免扣」与「扣费链路整个断了」分不开，而后者被前者掩护着可以红零次、坏一年
#   （AGENTS §三 那条"读数要分得开"／§一·11 那条"三把尺子"同族）。
#   现在＝净消耗>0（付费支）**或** 本段窗口内 usage_ledger 真新增过行（免费/策略免扣支的库侧事实）；
#   两支都不是才判红。走的是哪一支写进 PASS 读数，跑完一眼看得见这台机器/这个档的路径。
lg7(){ dbq "SELECT COUNT(*) FROM usage_ledger WHERE tenant_id=$TID7" | tr -dc '0-9'; }
if [ -n "$TID7" ]; then
Q2=$(cap7); G2=$(gtot7); L2=$(lg7)
NET7=$(( Q1 + G2 - G1 - Q2 ))
DL7=$(( ${L2:-0} - ${L17:-0} ))
if [ "$NET7" -gt 0 ]; then
  PASS=$((PASS+1)); echo "PASS|A7-metering(付费支·净消耗$NET7|$Q1->$Q2 发放+$((G2-G1)) 流水+$DL7)"
elif [ "$DL7" -gt 0 ]; then
  PASS=$((PASS+1)); echo "PASS|A7-metering(免扣支·净消耗0 但窗口内新增 $DL7 条流水留痕行)"
else
  FAIL=$((FAIL+1)); echo "FAIL|A7-metering(净消耗$NET7 且流水零新增 ⇒ 扣费与留痕两件事都没发生，这才是真断了|$Q1->$Q2 发放+$((G2-G1)))"
fi
fi
ck A7-usage-me '"success":true' "$(curl -s "$B/api/billing/usage/me" -H "$H1")"

# ---------- A7s ★ 即时翻译 SSE 收尾必须已落库（2026-09-22 E2E TF2 抓到的缺陷锁） ----------
# 为什么单独一条：/api/chat（非流式）响应前会 billing.Flush()，但界面走的是
#   /api/chat/stream —— 该路径曾全程不冲刷，计量留在内存缓冲等 2s ticker 落库，
#   而前端在收到 done 帧后只刷新一次余额条，于是稳定读到旧值（用户表现为
#   「翻译完余额/今日已耗不动，再操作一次才跳」，E2E TF2 直接翻红）。
# 断言口径：done 帧之后**不 sleep**、立刻读 /api/me/package 的 points_used_today 必须已增加
#   —— 一旦把 Flush 挪回 handler 末尾（done 帧之后），这里就会重新变红。
#   用「今日已耗」而非「余额」判定：发起翻译会同步发放每周任务积分，余额可能被补成正增量。
# ★ 2026-10-01 〇-AF 补丁三：同一条腿把 points_used_month 一起钉住（两处读数同源同一次请求，
#   不再多打一趟）。加这一腿的理由是**当天真踩**：这两个数在收银台/订阅页同屏出现，
#   而它们的边界曾在 api 层内联自算了一份「本地时区渲染的本月起点」——账上 created_at 是 UTC 文本，
#   `created_at>=?` 按字典序比，于是每月 1 号本地 00:00–08:00 那八个小时**两个数同时读 0**
#   （旧形态下「今日」这条腿更是直接吃月边界，等于把本月累计报成"今天用的"）。
#   只钉「今日」的话，月那条腿退化回本地渲染就扫不到；两腿一起钉才等于「显示尺子＝拦截尺子」。
sleep 2
USED1=$(curl -s $B/api/me/package -H "$H1" | pv '.get("points_used_today", -1)')
MON1=$(curl -s $B/api/me/package -H "$H1" | pv '.get("points_used_month", -1)')
SS=$(curl -s -N $B/api/chat/stream -H "$H1" -H "$J" --max-time 90 \
  -d "{\"message\":\"A7s 流式计量落库回归断言 $$-${RANDOM}-${RANDOM}，设备需在傍晚前送达。\",\"skill\":\"translation\",\"options\":{\"target_langs\":[\"en\"]}}")
ck A7s-stream-done '"type":"done"' "$SS"
USED2=$(curl -s $B/api/me/package -H "$H1" | pv '.get("points_used_today", -1)')
MON2=$(curl -s $B/api/me/package -H "$H1" | pv '.get("points_used_month", -1)')
[ -n "$USED1" ] && [ -n "$USED2" ] && [ "$USED2" -gt "$USED1" ] \
  && [ -n "$MON1" ] && [ -n "$MON2" ] && [ "$MON2" -gt "$MON1" ] \
  && { PASS=$((PASS+1)); echo "PASS|A7s-stream-metering-sync(今日已耗 $USED1->${USED2}｜本月已耗 $MON1->$MON2)"; } \
  || { FAIL=$((FAIL+1)); echo "FAIL|A7s-stream-metering-sync(今日已耗 ${USED1}->${USED2}｜本月已耗 ${MON1}->${MON2}，done 帧后计量未即时可见或月度读数被日历边界判空)"; }

# ---------- A7t ★ F-29 后端半（2026-09-25 批D）超长对话文本必须在 SSE 头前拒 ----------
# 缺陷形态：上万字符的文本直接喂对话管线，LLM 上下游 90s+ 不返回，前端挂着流干等、
#   积分照扣。修复口径：handleChatStream 在写 sseHeaders **之前**按 []rune 判
#   chat_max_chars（运营策略键，默认 5000），超限走 writeError → 400 JSON
#   code=chat_text_too_long、文案引导改用翻译工单。
# 「头前拒」必须用 Content-Type 判：一旦先发过 SSE 头，错误体就只可能混在 text/event-stream
#   帧里——那种形态下浏览器根本不会按 JSON 处理，前端拿不到稳定错误码。
LT_MSG=$(python3 -c 'print("测"*6000)')
LT_CODE=$(curl -s -o /tmp/uat_lt_body.json -w '%{http_code}' $B/api/chat/stream -H "$H1" -H "$J" --max-time 30 \
  -d "{\"message\":\"$LT_MSG\",\"skill\":\"translation\",\"options\":{\"target_langs\":[\"en\"]}}")
[ "$LT_CODE" = "400" ] && { PASS=$((PASS+1)); echo "PASS|A7t-too-long-400"; } || { FAIL=$((FAIL+1)); echo "FAIL|A7t-too-long-400(want=400|got=$LT_CODE)"; }
ck A7t-too-long-code '"code":"chat_text_too_long"' "$(cat /tmp/uat_lt_body.json)"
ck A7t-too-long-msg '工单' "$(cat /tmp/uat_lt_body.json)"
LT_CT=$(curl -s -o /dev/null -D - $B/api/chat/stream -H "$H1" -H "$J" --max-time 30 \
  -d "{\"message\":\"$LT_MSG\",\"skill\":\"translation\",\"options\":{\"target_langs\":[\"en\"]}}" | grep -i '^content-type:' || true)
echo "$LT_CT" | grep -qiE 'application/json' \
  && { PASS=$((PASS+1)); echo "PASS|A7t-too-long-not-sse"; } \
  || { FAIL=$((FAIL+1)); echo "FAIL|A7t-too-long-not-sse|got[$LT_CT]（拒绝必须先于 SSE 头，见批D纪律）"; }
rm -f /tmp/uat_lt_body.json
# 反向对照：限内文本（<5000 字符）必须照常走 SSE 出 done 帧——否则上面三条是「全拒」假绿
CH_OK=$(curl -s -N $B/api/chat/stream -H "$H1" -H "$J" --max-time 90 \
  -d '{"message":"限内文本对照断言，设备需在傍晚前送达。","skill":"translation","options":{"target_langs":["en"]}}')
ck A7t-within-limit-done '"type":"done"' "$CH_OK"

# ---------- A8 余额不足硬闸（清零 userB 双台账，billing_enforced=1） ----------
# 两张台账都要清零：容量判定走的是「quota_grants 未过期余额 + balance_accounts 合计」，
# 只清一张仍会被另一张放过，硬闸就测不到了（这条正是历史上最常见的假绿成因）。
# 用 userB 而不是 userA：A 还要留给后面的扣费/支付断言，这里必须找个「陪葬」租户。
BID=$(sess_tid "$H2")
if [ -n "$BID" ]; then
  dbq "UPDATE balance_accounts SET balance=0 WHERE tenant_id=$BID; UPDATE quota_grants SET \"left\"=0 WHERE tenant_id=$BID;"
else
  FAIL=$((FAIL+1)); echo "FAIL|A8-zero-tenant(/api/auth/me 取不到 uatuser_b 的 tenant_id，硬闸夹具无从清零)"
fi
CH2=$(curl -s $B/api/chat -H "$H2" -H "$J" --max-time 30 -d '{"message":"这是一条余额不足应当被拦截的翻译请求文本内容","options":{"target_langs":["en"]}}')
ck A8-insufficient-block '耗尽|不足|insufficient' "$CH2"
echo "INFO|A8-reply|${CH2:0:200}"

# ---------- A9 支付链路：下单→模拟支付→幂等→发票 ----------
# 顺序即业务不变量：下单拿 id → 模拟回调 → 查单 → 再拿这个 id 开票，四步共用同一个 OID。
# 金额取 3333 这种非整档值：整千数额在按档/取整实现里容易「巧合对得上」，掩盖换算偏差。
ORD=$(curl -s $B/api/pay/create -H "$H1" -H "$J" -d '{"points":3333,"channel":"mock"}')
ck A9-pay-create '"success":true' "$ORD"
OID=$(echo "$ORD" | pv '.get("order_id") or d.get("order",{}).get("id") or 0')
echo "INFO|order-id|$OID"
SIM_PAYLOAD="{\"order_id\":$OID}"
ck A9-pay-simulate '"success":true' "$(curl -s $B/api/pay/simulate -H "$H1" -H "$J" -d "$SIM_PAYLOAD")"
ck A9-pay-status-paid 'paid|success' "$(curl -s "$B/api/pay/status?order_id=$OID" -H "$H1")"
# 幂等锁：同一订单第二次 simulate 后，余额必须与第一次**完全相等**（不是「不再增加」）。
# 回调重复投递是支付侧最常见事故，只看增量会把「二次全额到账」漏成绿。
TIDA9=$(sess_tid "$H1")
# ★ 2026-10-24 多身份批：这里原来是 `tenant_id=(SELECT tenant_id FROM users WHERE username='uatuser_a')`，
#   一人多行后 PG 侧会直接报「more than one row returned by a subquery」，于是 G1/G2 双双为空——
#   而「空 == 空」在旧判据下是**绿灯**（假成功钝化闸门，见 AGENTS §三）。故读数改取会话自身租户，
#   并加 `[ -n "$G1" ]` 这条正锁：读不到余额行就是没测到，不许当成幂等成立。
G1=$(dbq "SELECT balance FROM balance_accounts WHERE tenant_id=$TIDA9")
curl -s $B/api/pay/simulate -H "$H1" -H "$J" -d "{\"order_id\":$OID}" >/dev/null
G2=$(dbq "SELECT balance FROM balance_accounts WHERE tenant_id=$TIDA9")
[ -n "$G1" ] && [ "$G1" = "$G2" ] && { PASS=$((PASS+1)); echo "PASS|A9-pay-idempotent($G1==$G2)"; } || { FAIL=$((FAIL+1)); echo "FAIL|A9-pay-idempotent($G1->$G2)"; }
ck A9-orders-list '"success":true' "$(curl -s "$B/api/billing/orders" -H "$H1")"
INV_PAYLOAD="{\"order_id\":$OID,\"title\":\"UAT测试发票\",\"tax_no\":\"TAX123456\"}"
ck A9-invoice '"success"' "$(curl -s $B/api/billing/invoices/create -H "$H1" -H "$J" -d "$INV_PAYLOAD")"

# ---------- A10 邀请裂变（个人注册 + ref 码） ----------
REF=$(curl -s "$B/api/referral/my" -H "$H1")
ck A10-referral-my '"success":true' "$REF"
CODE=$(echo "$REF" | pv '.get("ref_code","")')
echo "INFO|ref-code|$CODE"
# 重试 3 次、每次退避 2s：注册接口按 IP 有最小间隔限流（A1b 段同一套 guard），
# 套件跑到这里往往还在窗口内。成功即 break，最终判定交给下面那条 ck——
# 循环只吸收节流抖动，真失败（ref 码校验不过）会跑满 3 次然后照旧 FAIL，不会被掩盖。
for i in 1 2 3; do
  R3=$(curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"uatuser_c\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"C受邀\",\"email\":\"uat_c2@test.com\",\"agreed\":true,\"ref\":\"$CODE\"}")
  echo "$R3" | grep -q '"success":true' && break
  sleep 2
done
ck A10-reg-invite '"success":true' "$R3"
RE2=$(curl -s "$B/api/referral/my" -H "$H1")
ck A10-referral-ok '"success":true' "$RE2"
echo "INFO|ref-after|$RE2"

# ---------- A11 知识库：企业包 + 条目 + 检索 ----------
# 建包 → 加条目 → 查统计是链式的：PKGID 取自上一步响应并留 `or 0` 兜底，
# 取不到就带着 id=0 去加条目、A11-kb-add 当场红，报告把失败停在真正断掉的那一步。
KBP=$(curl -s $B/api/admin/kb-packages/create -H "$H1" -H "$J" -d '{"code":"uat_kb_pkg","name":"UAT企业知识包","pack_type":"tenant"}')
ck A11-kb-package-create '"success":true' "$KBP"
PKGID=$(echo "$KBP" | pv '.get("package",{}).get("id") or d.get("data",{}).get("id") or 0')
KB=$(curl -s $B/api/admin/kb-entries/add -H "$H1" -H "$J" -d "{\"package_id\":$PKGID,\"source_text\":\"登录\",\"target_lang\":\"en\",\"target_text\":\"Log In\",\"module\":\"uat\",\"remark\":\"UAT术语\"}")
ck A11-kb-add '"success":true' "$KB"
ck A11-kb-stats '"success":true' "$(curl -s "$B/api/translation/kb-stats" -H "$H1")"
# ★ P0-2（2026-09-18）反向断言：匿名不得读租户 KB 统计（旧实现落默认租户 1 泄漏）
C=$(curl -s -o /dev/null -w '%{http_code}' "$B/api/translation/kb-stats")
ck A11-kb-stats-anon-401 '^401$' "$C"

# ---------- A12 OpenAPI：密钥 + 同步翻译 + 错误密钥 ----------
# 这一段走的是对外开放面（Bearer <api_key>，不是会话 token），前端接第三方客户时就靠它，
# 鉴权口径与会话体系完全独立，所以必须单独成组断言。
AK=$(curl -s $B/api/apikeys/create -H "$H1" -H "$J" -d '{"name":"uat-key"}')
ck A12-apikey-create '"success":true' "$AK"
# KEY 明文只在创建响应里返回这一次（后端 note 亦声明「仅显示一次」），后续任何读接口都拿不到，
# 所以必须当场抓进变量、供本段三条开放接口断言复用。
KEY=$(echo "$AK" | pv '.get("api_key","")')
OT=$(curl -s $B/openapi/v1/translate -H "$J" -H "Authorization: Bearer $KEY" --max-time 90 -d '{"text":"开放接口同步翻译测试","target_lang":"en"}')
ck A12-openapi-translate '"success":true' "$OT"
echo "INFO|openapi-translate|$OT"
ck A12-openapi-balance '"success":true' "$(curl -s "$B/openapi/v1/balance" -H "Authorization: Bearer $KEY")"
# 错误密钥这条是安全锁：伪造 key 必须被拒且给出可辨识的失败原因（invalid/无效），
# 不能退化成 200 + 空结果——那会把鉴权失效伪装成「翻译没内容」。
ck A12-openapi-badkey 'invalid|无效' "$(curl -s $B/openapi/v1/translate -H "$J" -H "Authorization: Bearer sk-bogus-key" -d '{"text":"x","target_lang":"en"}')"
# 规格文档只取前 400 字节：整份 openapi.json 体积大且会随接口增删而变，
# 这里要锁的是「对外文档端点活着且是 OpenAPI 格式」，不是文档内容。
ck A12-openapi-spec '"openapi"' "$(curl -s $B/openapi/v1.json | head -c 400)"

# ---------- A13 权限与租户隔离 ----------
# 本组两条 python 判定用的是「集合级不变量」：返回的每一行 tenant_id 都必须与首行一致。
# 用 grep 做不到（只能证明某处出现过本租户），也就漏掉了「混进别租户那一行」这种真实事故形态。
UADM=$(curl -s "$B/api/admin/users" -H "$H1")
echo "$UADM" | python3 -c 'import sys,json;d=json.load(sys.stdin);us=d.get("users",[]);print("OK" if us and all(u.get("tenant_id")==us[0].get("tenant_id") for u in us) else "BAD")' | grep -q '^OK' && { PASS=$((PASS+1)); echo "PASS|A13-users-scoped"; } || { FAIL=$((FAIL+1)); echo "FAIL|A13-users-scoped|$UADM"; }
# 无 token 必须被挡（401/未登录）：与 A1 那组「匿名必须可读」配成一对，
# 两边同时绿才说明鉴权边界落在正确的位置上，而不是整体放开或整体锁死。
ck A13-no-token-401 'success.*false|401|未登录' "$(curl -s $B/api/billing/balance)"
# 跨租户读单：用 B 的会话去查 A 的订单。期望词同时允许 403/404/「不存在」/「无权」——
# 具体回哪种不是契约，只要不是「200 且拿到别人的单」；钉死单一状态码会把方言级实现差异当回归。
ck A13-cross-tenant-order 'success":false|404|不存在|无权' "$(curl -s "$B/api/pay/status?order_id=$OID" -H "$H2")"
AUD=$(curl -s "$B/api/system/audit" -H "$H1")
echo "$AUD" | python3 -c 'import sys,json;d=json.load(sys.stdin);ls=d.get("logs",[]);print("OK" if ls and all(l.get("tenant_id")==ls[0].get("tenant_id") for l in ls) else "BAD")' | grep -q '^OK' && { PASS=$((PASS+1)); echo "PASS|A13-audit-scoped"; } || { FAIL=$((FAIL+1)); echo "FAIL|A13-audit-scoped|$AUD"; }

# ---------- A14 套餐订阅（包绑定用户A租户，mock 即付即到账） ----------
TAID=$(sess_tid "$H1")
curl -s $B/api/admin/packages/create -H "$AH" -H "$J" -d "{\"tenant_id\":$TAID,\"code\":\"uat_paid_100k\",\"name\":\"UAT包月10万句\",\"ptype\":\"paid\",\"sentences\":100000,\"price_money\":99,\"duration_days\":30}" >/dev/null
SUB=$(curl -s $B/api/package/subscribe -H "$H1" -H "$J" -d '{"code":"uat_paid_100k"}')
ck A14-subscribe '"success"' "$SUB"
echo "INFO|subscribe|$SUB"
ck A14-me-package '"success":true' "$(curl -s "$B/api/me/package" -H "$H1")"

# ---------- A15 通知 / 反馈 ----------
# ★★ 2026-10-12 跨境链路瓶颈批③：`/api/notifications` 从"一次吐 100 条"改成"默认 20 条＋offset 翻页"。
#   旧的那一条 `ck A15-notifications '"success":true'` 属于 §三「假成功不会让闸门红，只会让闸门钝」
#   点名的形态——**只看信封**：这一版把响应里加了 limit／offset／has_more 三个新字段、把默认档改成 20，
#   而那条断言一个字都没动就能继续绿；换句话说它对本次改动**零射程**。所以这一段整块重写成
#   十二条正向/负向锁（外加探针行的造与删），编号 1)~8) 见下。
#
#   前置纪律（三条，缺一条下面的判据就是空转）：
#   ① **必须先造够一页的量**：uatuser_a 平时一条通知都没有，"默认 20 条""第二页换了窗口"
#      "has_more=true" 在空列表上全部无法判别（正例拿不到、负例恒真）。这里造 25 条**带明确标记**的探针行，
#      比默认档 20 多，才让"截断"这件事真的发生。
#   ② 造行走 `dbq`（双方言）而不是调产品接口——工单完成链太重，且那会把别的缺陷扯进来。
#   ③ 探针行**用完即删**（按 title 前缀精确删，不带 LIMIT：§一·4 那条 DELETE…LIMIT 在 SQLite 驱动直接语法错），
#      并且只删自己造的标记行，绝不动 demo_% 受保护账号与其他批次留下的工单/日扫通知。
#   ⚠️ 排序判据问的是 **id 单调**而不是 created_at：`ListNotifications` 的 ORDER BY 就是 id DESC，
#      25 条在同一秒灌进去时 created_at 完全相同，拿时间戳判顺序会随机翻红（本套件栽过一次同类）。
#   ★ 2026-10-25 归因批①：UID_A 必须取**家行**（is_home=1）。多身份批之后 uatuser_a 有两条行，
#     PG 对无 ORDER BY 的 LIMIT 1 回的是个人 `pa_` 行，而 token 归并到家行 ⇒ 探针行灌给 A、断言读 B，
#     四条 A15 腿恒红（has_more=false 其实是"这一页本来就没数据"的正确答案）。
UID_A=$(dbq "SELECT id FROM users WHERE username='uatuser_a' AND is_home=1 LIMIT 1")
NOTIF_PROBE_MARK="UAT分页探针"
for i in $(seq 1 25); do
  dbq "INSERT INTO notifications (user_id,title,body,ref_type,ref_id,read_at,created_at) VALUES ($UID_A,'${NOTIF_PROBE_MARK}$i','占位正文','uat_probe',0,'','2026-10-12T00:00:00Z')" >/dev/null
done
NOTIF_TOTAL=$(dbq "SELECT COUNT(*) FROM notifications WHERE user_id=$UID_A")
N1=$(curl -s "$B/api/notifications" -H "$H1")
ck A15-notifications '"success":true' "$N1"
# 1) 新契约三字段必须**同时**在位（缺一个就是老响应形态，前端翻页拿不到游标）。
#    ⚠️ 三条分开判、不写成一条 `limit.*offset.*has_more` 的顺序正则：writeJSON 对 map 序列化时
#    **键按字典序**出（has_more→limit→notifications→offset→success），按"代码里写的顺序"拼正则
#    会在结构完全正确的响应上恒红（本批写这段时真踩过一次，判据是错的、产品是对的）。
ck A15-notif-has-more-key '"has_more":' "$N1"
ck A15-notif-limit-key '"limit":' "$N1"
ck A15-notif-offset-key '"offset":' "$N1"
# 2) 默认档＝20（不是 100 也不是 0）；这一条是本次改动的本体
DEF_LEN=$(echo "$N1" | python3 -c 'import sys,json;print(len(json.load(sys.stdin).get("notifications") or []))' 2>/dev/null || echo ERR)
ck A15-notif-default-20 '^20$' "$DEF_LEN"
echo "INFO|A15-notif-default-20|got=$DEF_LEN total_in_db=$NOTIF_TOTAL"
# 3) 还有下一页（探针行 25 条 > 一页 20 条；库里有历史行时也成立）
ck A15-notif-has-more-true '"has_more":true' "$N1"
# 4) 脏参收口：limit=1000 必须**折回 100**，而不是照收 1000、也不是报错
NCLAMP=$(curl -s "$B/api/notifications?limit=1000" -H "$H1")
ck A15-notif-clamp-100 '"limit":100[,}]' "$NCLAMP"
#    ↑ 上一条是正向锁；这一条是配套的**负向锁**（不许原样回显 1000）。ck 只能判"该出现"，
#      "不许出现"必须走 if/then 手工计分，否则写成 ck 就是一条**恒红**的假判据（本批写完自查抓到）。
#      两条配套才叫"钳制真的发生了"，而不是"响应里恰好没有 1000"。
if echo "$NCLAMP" | grep -qE '"limit":1000'; then
  FAIL=$((FAIL+1)); echo "FAIL|A15-notif-clamp-not-1000|limit=1000 原样回显 ⇒ 单页上限没钳，一次能把整张表拉进一个响应"
else
  PASS=$((PASS+1)); echo "PASS|A15-notif-clamp-not-1000"
fi
# 5) 翻页真的换了窗口：第一页首条 id ≠ 第二页首条 id，且第二页条数＝总数-20。
#    页间判据要拿**读数**比，不能拿正则比 JSON（id 是数据算出来的，写不出锚点），
#    所以沿用本套件 A13-audit-scoped 同一形态：python 出值 → shell 做等值 → 自己计 PASS/FAIL。
P1ID=$(echo "$N1" | python3 -c 'import sys,json;l=json.load(sys.stdin).get("notifications") or [];print(l[0]["id"] if l else "NONE")' 2>/dev/null || echo ERR)
P2=$(curl -s "$B/api/notifications?limit=20&offset=20" -H "$H1")
P2ID=$(echo "$P2" | python3 -c 'import sys,json;l=json.load(sys.stdin).get("notifications") or [];print(l[0]["id"] if l else "NONE")' 2>/dev/null || echo ERR)
P2_LEN=$(echo "$P2" | python3 -c 'import sys,json;print(len(json.load(sys.stdin).get("notifications") or []))' 2>/dev/null || echo ERR)
if echo "$P1ID" | grep -qE '^[0-9]+$' && echo "$P2ID" | grep -qE '^[0-9]+$' && [ "$P1ID" != "$P2ID" ] && [ "$P2_LEN" = "$((NOTIF_TOTAL-20))" ]; then
  PASS=$((PASS+1)); echo "PASS|A15-notif-page2-shifts"
else
  FAIL=$((FAIL+1)); echo "FAIL|A15-notif-page2-shifts|want[两页首条 id 不同 且 第二页条数=$((NOTIF_TOTAL-20))]|got[p1=$P1ID p2=$P2ID p2_len=$P2_LEN total=$NOTIF_TOTAL]"
fi
# 6) 越界 offset＝空**数组**＋has_more=false（不是 null、不是 500：脏参数不许打成错误页）。
#    键序是字典序、两键不相邻，所以拆开各判一次（同 1) 那条纪律）。
#    "出 [] 不出 null"在 Go 侧另有专项单测（api/notifications_page_test.go 的
#    TestNotificationsPageEmptyPageIsArray——那边必须直读原始响应体，因为反序列化后 null 与 [] 同形、判据失去射程）。
OV=$(curl -s "$B/api/notifications?offset=99999" -H "$H1")
ck A15-notif-overflow-empty '"notifications":\[\]' "$OV"
ck A15-notif-overflow-no-more '"has_more":false' "$OV"
if echo "$OV" | grep -qE '"notifications":null'; then
  FAIL=$((FAIL+1)); echo "FAIL|A15-notif-overflow-not-null|空页出 null ⇒ 非 JS 客户端解引用即崩（列表键的对外契约是数组）"
else
  PASS=$((PASS+1)); echo "PASS|A15-notif-overflow-not-null"
fi
# 7) 顺序判据：第一页 id 必须严格递减（ORDER BY id DESC 的对外契约；乱序＝offset 拼错/索引改动）
ORDER=$(echo "$N1" | python3 -c 'import sys,json;l=[x["id"] for x in (json.load(sys.stdin).get("notifications") or [])];print("OK" if l==sorted(l,reverse=True) and len(l)>1 else "BAD")' 2>/dev/null || echo BAD)
ck A15-notif-order-desc '^OK$' "$ORDER"
# 8) 老键名兼容：notifications 这个键**不许改名**（前端 listMyNotifications 与老客户端都吃它）
ck A15-notif-legacy-key '"notifications":' "$N1"
# —— 清探针行（放最后；只按本轮打的标记删，不碰任何其他批次留下的站内信）——
dbq "DELETE FROM notifications WHERE user_id=$UID_A AND title LIKE '${NOTIF_PROBE_MARK}%'" >/dev/null
AFTER=$(dbq "SELECT COUNT(*) FROM notifications WHERE user_id=$UID_A")
# ★★ 这一条 2026-10-12 首跑即红，红在**判据自己写反**（不是清理没跑）：
#   旧形态 `ck A15-notif-probe-cleaned "^$AFTER$" "$NOTIF_TOTAL"` 把"删完之后"当正则、把"删之前"当被检值，
#   于是它实际在问「删之前的 25 是不是等于 0」——**结构性必红**（AFTER 当时恰为 0，清理是好的）。
#   现在拆成两条各问一件事，两条都有判别力：
#   ① 标记行必须清零（探针自己有没有留残骸——留了就是往测试库注脏，下一轮 25→50 级联翻红）；
#   ② 非标记行一行不许少（DELETE 的 WHERE 被写宽了会在这儿现形，而不是等下一批人发现通知没了）。
DELETED=$(dbq "SELECT COUNT(*) FROM notifications WHERE user_id=$UID_A AND title LIKE '${NOTIF_PROBE_MARK}%'")
ck A15-notif-probe-cleaned '^0$' "$DELETED"
LEFT_EXPECT=$((NOTIF_TOTAL-25))
if [ "$AFTER" = "$LEFT_EXPECT" ]; then
  PASS=$((PASS+1)); echo "PASS|A15-notif-other-rows-untouched"
else
  FAIL=$((FAIL+1)); echo "FAIL|A15-notif-other-rows-untouched|want[删完剩 $LEFT_EXPECT 条（本轮插了 25 条标记行）]|got[before=$NOTIF_TOTAL after=$AFTER]"
fi
echo "INFO|A15-notif-probe-cleaned|before=$NOTIF_TOTAL after=$AFTER mark_left=$DELETED"
# —— 反证口径（本段判据有没有射程，改动时手工验一次，不随套件跑）——
#   R-A 把 store 的 NotificationPageDefault 从 20 改回 100 ⇒ 2) 红（长度不是 20）且 3) 红（25 条一页装完，has_more=false）；
#   R-B 把 NotificationPageMax 从 100 抬到 1000 ⇒ 4) 两条一起红（正向取不到 100、负向抓到 1000）；
#   R-C 把 api 层响应里的 has_more 字段抹掉 ⇒ 1) 与 6) 红；
#   R-D 把 ORDER BY id DESC 改成 ASC ⇒ 7) 红（25 条探针行足够让它不是"单元素恒有序"的假绿——
#        这条就是 §三 那条"单句靶子会被 fail-soft 掩护"的同族：**靶子必须多元素**）。
#   R-E 把 api 层 `if list == nil` 那步空页收敛摘掉 ⇒ 6) 的正向锁（[]）与负向锁（不许 null）一起红；
#        这一条是**本批产品侧的改动**（分页让"空页"从罕见形态变成常规尾页，Go 的 nil 切片刻出来是
#        `"notifications":null`，非 JS 客户端解引用即崩），不只是测试判据。
#   R-F 把清理那条 DELETE 的 `AND title LIKE '标记%'` 条件抹掉（＝整用户清空）⇒ ①`…-probe-cleaned` **仍然绿**
#        （表都空了，标记行当然为 0），只有 ②`…-other-rows-untouched` 红 ⇒ 这两条腿射程不同，
#        缺第二条就等于"探针顺手把别人的通知也删了"没人看见（本段首跑红过的那条正是被写反的 ①，
#        修好后必须让"删多了"这一族有独立的抓法，不能靠同一条断言同时管两件事）。
ck A15-feedback '"success":true' "$(curl -s $B/api/feedback -H "$H1" -H "$J" -d '{"content":"UAT反馈：界面很赞","contact":"uat@a.com"}')"
ck A15-feedback-list-admin '"success":true' "$(curl -s "$B/api/feedback/list" -H "$AH")"

# ---------- A16 文件翻译（docx 原格式回写交付） ----------
# docx 用 python 现场拼最小包（三份必需部件：Content_Types / _rels / word/document.xml）：
# 不在仓库里塞二进制夹具，套件自解释、跨机器可复跑，也不会被 git-lfs/换行符改动破坏。
TMPD=$(mktemp -d)
python3 - "$TMPD/hello.docx" <<'EOF'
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
<w:body><w:p><w:r><w:t>今天天气晴朗，适合外出散步。</w:t></w:r></w:p>
<w:p><w:r><w:t>智能翻译助手的文件翻译功能非常强大。</w:t></w:r></w:p>
<w:sectPr/></w:body></w:document>''')
zf.close()
EOF
FT=$(curl -s $B/api/translate -H "$H1" -F "file=@$TMPD/hello.docx" -F "target_langs=en" --max-time 120)
ck A16-file-translate '文件翻译完成|points_used' "$FT"
echo "INFO|file-result|${FT:0:260}"
# ---------- A16b/A16c ★ #65（2026-09-22 两步同做）：交付名清理 + 产物按上传件分目录 ----------
# A16b 交付文件名（对外可见的那一段）不得含内部落盘标记：15 位以上时间戳曾被当成文件名主干
#      一路带进 zip 条目与下载名（`1790..._e2e_m1_en.txt`）。断言只看 basename，不看目录成分
#      ——目录那一层**故意**保留落盘名（它才是「每上传件独享子目录」的唯一性来源）。
# A16c 产物必须落在 translated/<落盘名>/ 之下（父目录名不得就是 translated），否则同名原件
#      会跨工单/跨租户互相覆盖产物，output_artifacts 按 path 反查归属也会命中错行。
# 下面写成 if/elif/else 手工累加而不用 ck：本条有三态（没产物 / 名字脏 / 名字干净），
# 而 ck 只有「命中即绿」一态——最要紧的「A16 压根没产出 files」必须单独报出来，
# 否则空输入会被反向 grep 判成「干净」而假绿（这是反向断言最容易踩的坑）。
# 匹配内部时间戳用 grep -qE '[0-9]{15}'（ERE 量词），理由见文件头 ck 注释。
FILE_NAMES=$(printf '%s' "$FT" | python3 -c 'import sys,json,os;print("\n".join(os.path.basename(f) for f in (json.load(sys.stdin).get("files") or [])))' 2>/dev/null)
if [ -z "$FILE_NAMES" ]; then
  FAIL=$((FAIL+1)); echo "FAIL|A16b-deliverable-name-clean|结果里没有 files 列表（A16 未产出产物？）"
elif printf '%s' "$FILE_NAMES" | grep -qE '[0-9]{15}'; then
  FAIL=$((FAIL+1)); echo "FAIL|A16b-deliverable-name-clean|交付名含内部时间戳标记: $(printf '%s' "$FILE_NAMES" | tr '\n' ' ')"
else
  PASS=$((PASS+1)); echo "PASS|A16b-deliverable-name-clean($(printf '%s' "$FILE_NAMES" | tr '\n' ' '))"
fi
# 判据由 python 侧折算成一个词（subdir=ok / subdir=bad），ck 只认 ok；
# 顺带的好处是：JSON 形态再变、解析抛错，输出为空同样判红，不会退化成假绿。
ck A16c-artifact-per-upload-dir 'subdir=ok' "$(printf '%s' "$FT" | python3 -c '
import sys,json,os
ps=[p for p in (json.load(sys.stdin).get("files") or []) if p]
print("subdir=ok" if ps and all(os.path.basename(os.path.dirname(p))!="translated" for p in ps) else "subdir=bad")' 2>/dev/null)"
# ---------- A16d ★ 2026-10-30 三事合一批 C4/C11：撤出的五类纯文本容器「拒收＋给出路」 ----------
# 三条各管一件事，缺一条就是把一类真实缺陷放过去：
#   ① 出路句必须出现——只回「不支持」会把更快的路（直接粘贴到文本翻译）藏起来；
#   ② 状态码必须是 4xx——判据自伤（空指针/未走分支）会把它打成 500，客户看到"服务坏了"；
#   ③ 响应体必须是 `{"error":...}` 那一族而不是产物信封——建了单还回 files 就是**假成功**
#      （§三 那条「假成功不会让闸门红，只会让闸门钝」：撤了准入却仍出货＝钱扣了、格式没换）。
# 判据靶子用 `.srt`（这一族最常被拿来问的）；其余四档由单测 L2/L8 全量逐条判，不在这里重复打网络。
printf '1\n00:00:01,000 --> 00:00:02,000\nHello world\n' > "$TMPD/sub.srt"
SRT_RESP=$(curl -s -w '\nHTTP=%{http_code}' $B/api/translate -H "$H1" -F "file=@$TMPD/sub.srt" -F "target_langs=en" --max-time 60)
ck A16d-srt-gives-exit '请直接粘贴内容到文本翻译' "$SRT_RESP"
ck A16d-srt-4xx-not-500 'HTTP=4[0-9][0-9]' "$SRT_RESP"
ck A16d-srt-error-shape '"error":' "$SRT_RESP"
ckn A16d-srt-not-shipped '"files":' "$SRT_RESP"
rm -rf "$TMPD"

# ★ P0-8（2026-12-13）：A 段结束后捕获并**复位**计数器——B 段旧写法直接把累计值当自身读数，
#   于是 `B-PASS=170` 含 A 的 152、A 段的 FAIL 也被 B 继承（报告里「B 段自身 0 红」是假的）。
A_PASS=$PASS; A_FAIL=$FAIL
PASS=0; FAIL=0
echo "==A-PASS=$A_PASS FAIL=$A_FAIL=="

# ============================================================================
# B 阶段：运营策略引擎（计费因子流程引擎配置）+ P1/P2 回归（2026-09-05）
# 覆盖：ops policy 读取/保存、fast 免费、limit_chars 闸门、平台包订阅(P2)、
#       套餐月度重置、邀请奖励因子、企业成员邀请加入(P1)、推广时间窗覆盖
# ============================================================================
echo "=== B 阶段：运营策略引擎 / P1 / P2 回归 ==="
# 显式重查一次 TAID（A14 也查过同名变量）：B 段每条都按租户维度落库断言，
# 取值口径集中在段首，不靠上一段残留的变量往下传——中途增删 A 段用例不会悄悄改变 B 段的租户。
TAID=$(sess_tid "$H1")

# ---------- B1 运营策略读取/保存（平台级，超管） ----------
ck B1-ops-policy-get '"success":true' "$(curl -s $B/api/admin/ops/policy -H "$AH")"
# 这里的三档设置是为后面 B2/B3/B5/B6 预埋的夹具，不是产品默认值：
#   fast.charge=false → B2 的「免费仍计量不扣费」；fast.limit_chars=10 → B3 用短文本就能撞闸；
#   monthly_reset_limit=1 → B5 的「第二次重置必须被上限拦」；invite.reward_tokens=900000 → B6 的入账因子。
# 改动本段等于改后面四条锁的判据，务必一起复核。
# heredoc 用带引号的 <<'JSON'：策略串里一旦出现 $ 或反引号，非引号版会被 shell 展开，
# 送出去的就是残缺 JSON——红的是本段的「保存失败」，看不出策略本身有没有问题。
OPS_PAYLOAD=$(cat <<'JSON'
{"scope":"platform","policy":{"billing":{"mode_rules":{"fast":{"enabled":true,"charge":false,"limit_chars":10},"pro":{"enabled":true,"charge":true,"limit_chars":0}}},"package":{"monthly_reset_enabled":true,"monthly_reset_limit":1},"invite":{"enabled":true,"reward_tokens":900000}}}
JSON
)
ck B1-ops-policy-save '"success":true' "$(curl -s $B/api/admin/ops/policy/save -H "$AH" -H "$J" -d "$OPS_PAYLOAD")"

# ---------- B2 fast 免费（charge=false）：翻译成功、台账 biz_mode=fast、双桶余额不变 ----------
# 三条缺一不可：只查余额不变会把「压根没翻译成功」当成免费通过；
# 所以必须同时钉「结果回来了（TranslatedEN 是 mock 的固定出参）」+「台账按 fast 记了一行」。
B2B1=$(curl -s "$B/api/billing/balance" -H "$H1" | pv '.get("points_available") or 0')
CHF=$(curl -s $B/api/chat -H "$H1" -H "$J" --max-time 90 -d '{"message":"测试文本。","options":{"target_langs":["en"],"mode":"fast"}}')
ck B2-fast-chat-free 'TranslatedEN' "$CHF"
B2B2=$(curl -s "$B/api/billing/balance" -H "$H1" | pv '.get("points_available") or 0')
[ -n "$B2B1" ] && [ "$B2B1" = "$B2B2" ] && { PASS=$((PASS+1)); echo "PASS|B2-free-no-deduct($B2B1==$B2B2)"; } || { FAIL=$((FAIL+1)); echo "FAIL|B2-free-no-deduct($B2B1->$B2B2)"; }
B2LED=$(dbq "SELECT COUNT(*) FROM usage_ledger WHERE tenant_id=$TAID AND biz_mode='fast'")
[ "$B2LED" -ge 1 ] && { PASS=$((PASS+1)); echo "PASS|B2-fast-ledger(biz_mode=fast rows=$B2LED)"; } || { FAIL=$((FAIL+1)); echo "FAIL|B2-fast-ledger|rows=$B2LED"; }
# 对照腿：同一时刻 pro 仍要正常翻译成功。缺这条就分不清「fast 免费生效」与「整套计费都掉了」。
CHP=$(curl -s $B/api/chat -H "$H1" -H "$J" --max-time 90 -d '{"message":"专业模式扣费测试。","options":{"target_langs":["en"],"mode":"pro"}}')
ck B2-pro-still-charge 'TranslatedEN' "$CHP"

# ---------- B3 fast.limit_chars 闸门：超长被拒（MODE_LIMIT_CHARS），pro 不受限 ----------
# 10 个字符这个门槛来自 B1 刚存进去的策略，不是产品默认值 ⇒ B1/B3 顺序强耦合，
# 文本长度也刻意压在 10 以上、几十以内：再长会先去撞别的输入上限，测不到这条闸门。
LONG="这是一段远远超过十个字符的快速模式超长测试文本内容"
CHF2=$(curl -s $B/api/chat -H "$H1" -H "$J" --max-time 30 -d "{\"message\":\"$LONG\",\"options\":{\"target_langs\":[\"en\"],\"mode\":\"fast\"}}")
ck B3-fast-limit-block '输入上限' "$CHF2"
CHP2=$(curl -s $B/api/chat -H "$H1" -H "$J" --max-time 90 -d "{\"message\":\"$LONG\",\"options\":{\"target_langs\":[\"en\"],\"mode\":\"pro\"}}")
ck B3-pro-unlimited 'TranslatedEN' "$CHP2"

# ---------- B4 P2 回归：平台包（tenant_id=0）可被任意租户订阅 ----------
# tenant_id=0 是「平台自营包」的哨兵值；回归点是别的租户（这里用 B）也能订。
# 旧缺陷是把租户过滤一律套上，导致平台包谁都订不到。
# 刻意复用 B（A8 刚被清零的那个小租户）：这里要的是「与 A 无关的另一个租户」，
# 顺带排掉「靠 A 段那笔充值才订得上」的巧合解释。
curl -s $B/api/admin/packages/create -H "$AH" -H "$J" -d '{"tenant_id":0,"code":"uat_plat_pkg","name":"UAT平台套餐","ptype":"paid","sentences":50000,"price_money":50,"duration_days":30}' >/dev/null
SUB2=$(curl -s $B/api/package/subscribe -H "$H2" -H "$J" -d '{"code":"uat_plat_pkg"}')
ck B4-platform-subscribe '"success"' "$SUB2"
echo "INFO|B4-platform-subscribe|$SUB2"

# ---------- B5 套餐月度重置：扣减→重置恢复→二次重置被上限拦截 ----------
# 重置没有可观测的「自动触发」时点，所以先把 grant 手工扣薄（-50000 且只动 >50000 的行，
# 保证仍有余额可减、也不会把别的 kind 带进来），再调管理端重置接口模拟「跨月」。
dbq "UPDATE quota_grants SET \"left\"=\"left\"-50000 WHERE tenant_id=$TAID AND kind='plan' AND \"left\">50000"
RST=$(curl -s $B/api/admin/billing/package/reset -H "$H1" -H "$J" -d '{}')
ck B5-reset-ok '"success":true' "$RST"
echo "INFO|B5-reset|$RST"
# 第二次必须被拒：上限就来自 B1 的 monthly_reset_limit=1。少这条反向锁，
# 「随时可重置」这种能把套餐刷爆的实现照样全绿。
RST2=$(curl -s $B/api/admin/billing/package/reset -H "$H1" -H "$J" -d '{}')
ck B5-reset-limit '上限|已达' "$RST2"

# ---------- B6 邀请奖励因子：invite.reward_tokens=900000 按新值入账 ----------
# 先造邀请人 E（个人号，企业号没有裂变入口）→ 取其 ref 码 → 造受邀人 D → 比对 E 的 trial 台账合计。
# 判据是「增量 ≥900000」而不是「恰好等于」：注册本身还会发新手体验额度，增量里必然叠加。
curl -s $B/api/auth/register -H "$J" -d '{"username":"uatuser_e","password":"uatpass123","type":"personal","name":"E邀请人","email":"uat_e@test.com","agreed":true}' >/dev/null
TE=$(tok uatuser_e uatpass123); HE="Authorization: Bearer $TE"
ECODE=$(curl -s "$B/api/referral/my" -H "$HE" | pv '.get("ref_code","")')
ETID=$(sess_tid "$HE")
E1=$(dbq "SELECT COALESCE(SUM(\"left\"),0) FROM quota_grants WHERE tenant_id=$ETID AND kind='trial'")
curl -s $B/api/auth/register -H "$J" -d "{\"username\":\"uatuser_d\",\"password\":\"uatpass123\",\"type\":\"personal\",\"name\":\"D受邀\",\"email\":\"uat_d@test.com\",\"agreed\":true,\"ref\":\"$ECODE\"}" >/dev/null
E2=$(dbq "SELECT COALESCE(SUM(\"left\"),0) FROM quota_grants WHERE tenant_id=$ETID AND kind='trial'")
[ -n "$E1" ] && [ -n "$E2" ] && [ $((E2 - E1)) -ge 900000 ] && { PASS=$((PASS+1)); echo "PASS|B6-invite-factor(+$((E2-E1)))"; } || { FAIL=$((FAIL+1)); echo "FAIL|B6-invite-factor($E1->$E2)"; }

# ---------- B7 P1 回归：企业成员凭有效邀请码加入既有租户（role=user） ----------
# 三条落库断言（进了哪个租户 / 落成什么角色 / 码有没有被消费）都在库侧核，不看接口脸色：
# 「返回 success 但其实建了个新租户」或「成员落成 admin」这类缺陷只有查库才看得见。
curl -s $B/api/admin/invite-codes/create -H "$H1" -H "$J" -d '{"code":"JOINUAT001"}' >/dev/null
RF=$(curl -s $B/api/auth/register -H "$J" -d '{"username":"uatuser_f","password":"uatpass123","type":"enterprise","role_choice":"member","invite":"JOINUAT001","name":"F加入","email":"uat_f@test.com","agreed":true}')
ck B7-invite-join '"success":true' "$RF"
# 三个取值都过一遍 tr -d '[:space:]'：dbq 的输出末尾带换行（PG 侧还可能有回车），
# 不剥干净的话下面的字符串比较恒不等，红得完全看不出原因。
# ★ 多身份批：这里刻意**不**换成 sess_tid——这一条锁问的就是「受邀注册那行 users 落进了哪个租户」
#   （落库形态断言，不看接口脸色，见上面注释），而 f 是刚注册的号、只有一行家行；
#   加 `is_home=1 LIMIT 1` 只是把「一人多行时取哪一行」钉成确定答案，不改变判据语义。
FTID=$(dbq "SELECT tenant_id FROM users WHERE username='uatuser_f' AND is_home=1 LIMIT 1" | tr -d '[:space:]')
FROLE=$(dbq "SELECT role FROM users WHERE username='uatuser_f' AND is_home=1" | tr -d '[:space:]')
FUSED=$(dbq "SELECT used FROM invite_codes WHERE code='JOINUAT001'" | tr -d '[:space:]')
[ "$FTID" = "$TAID" ] && { PASS=$((PASS+1)); echo "PASS|B7-joined-tenant($FTID==$TAID)"; } || { FAIL=$((FAIL+1)); echo "FAIL|B7-joined-tenant(f=$FTID a=$TAID)"; }
[ "$FROLE" = "user" ] && { PASS=$((PASS+1)); echo "PASS|B7-joined-role(user)"; } || { FAIL=$((FAIL+1)); echo "FAIL|B7-joined-role($FROLE)"; }
[ "$FUSED" = "1" ] && { PASS=$((PASS+1)); echo "PASS|B7-invite-marked-used"; } || { FAIL=$((FAIL+1)); echo "FAIL|B7-invite-marked-used($FUSED)"; }

# ---------- B8 运营时间窗：base fast 收费 + 窗口覆盖 fast 免费 → 窗口生效 ----------
# 先把 base 策略翻回「fast 收费」（覆盖 B1 设的免费），再压一个覆盖窗口把 fast 改回免费：
# 只有「base 收费 + 窗口免费」这个反向组合，才能证明余额不变是窗口带来的，而不是策略还没生效。
WPAYLOAD=$(cat <<'JSON'
{"scope":"platform","policy":{"billing":{"mode_rules":{"fast":{"enabled":true,"charge":true,"limit_chars":0},"pro":{"enabled":true,"charge":true,"limit_chars":0}}}}}
JSON
)
curl -s $B/api/admin/ops/policy/save -H "$AH" -H "$J" -d "$WPAYLOAD" >/dev/null
# 窗口取「Asia/Shanghai 的昨天 00:00 ~ 明天 23:59」，而不是写死日期：
# ① 跑套件的时刻必然落在窗内，任何时候都不会因跨零点/跨月而假绿；
# ② 窗口时刻按 ops/policy 的默认时区（Asia/Shanghai）判定，测试取同区日期才能对上；
#    在 UTC 机器上取本地日期会在午夜前后差一天，表现为「窗口没命中」的假红。
TODAY=$(python3 -c 'from datetime import datetime,timedelta;from zoneinfo import ZoneInfo;n=datetime.now(ZoneInfo("Asia/Shanghai"));print((n-timedelta(days=1)).strftime("%Y-%m-%d"),(n+timedelta(days=1)).strftime("%Y-%m-%d"))')
WS=$(echo "$TODAY" | cut -d' ' -f1); WE=$(echo "$TODAY" | cut -d' ' -f2)
WINDOW_PAYLOAD=$(printf '{"window":{"id":"uat_promo","name":"UAT推广期","start":"%s 00:00","end":"%s 23:59","priority":10,"overrides":{"billing":{"mode_rules":{"fast":{"charge":false}}}}}}' "$WS" "$WE")
curl -s $B/api/admin/ops/policy/window/save -H "$AH" -H "$J" -d "$WINDOW_PAYLOAD" >/dev/null
# 窗口的 overrides 只写 {"charge":false} 一项（不带 enabled / limit_chars）：
# 万一实现把缺省字段当成「关掉/清零」，紧接着那条 fast 翻译就拿不到 TranslatedEN，本段先红——
# 「窗口只做局部覆盖、其余沿用 base」正是这里要钉住的语义。
B8B1=$(curl -s "$B/api/billing/balance" -H "$H1" | pv '.get("points_available") or 0')
CHF3=$(curl -s $B/api/chat -H "$H1" -H "$J" --max-time 90 -d '{"message":"窗口覆盖测试。","options":{"target_langs":["en"],"mode":"fast"}}')
ck B8-window-fast-free 'TranslatedEN' "$CHF3"
B8B2=$(curl -s "$B/api/billing/balance" -H "$H1" | pv '.get("points_available") or 0')
[ -n "$B8B1" ] && [ "$B8B1" = "$B8B2" ] && { PASS=$((PASS+1)); echo "PASS|B8-window-override-no-deduct($B8B1==$B8B2)"; } || { FAIL=$((FAIL+1)); echo "FAIL|B8-window-override($B8B1->$B8B2)"; }

echo "==B-PASS=$PASS FAIL=$FAIL=="
echo "==TOTAL-PASS=$((A_PASS + PASS)) FAIL=$((A_FAIL + FAIL))=="

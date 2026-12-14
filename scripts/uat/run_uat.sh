#!/usr/bin/env bash
# ============================================================================
# scripts/uat/run_uat.sh — 一键自动化 UAT（后端全链路 + 前端像素级 + 前端↔后端联调）
# 流程：
#   1. 构建 Go 后端二进制
#   2. 启动 mock LLM（OpenAI 兼容，回译文/向量）
#   3. 以全新临时库启动后端（固定超管密码 + 关闭 watchdog 自杀探活）
#   4. 放宽注册防刷 + 开启强制计费 + mock 支付（system_config 直写，等价控制台配置）
#   4b. 构建并启动 assist-server（AI 助手独立服务，T52 代理链路用同源上游）
#   4c. 日额度墙抬高到不可达档（★ P0-6 路线 A：只抬墙、不动计数器），§6.96 原样交还
#   5. 运行后端 API 全链路断言（api_uat.sh）
#   6. 运行前端像素级 UAT（pixel_uat.spec.ts，Playwright 截图）
#   7. 输出汇总与耗时
# 用法：bash scripts/uat/run_uat.sh
#   PG 主矩阵（默认，发布闸门）：bash scripts/uat/run_uat.sh
#   SQLite 本地快跑：    DB_DRIVER=sqlite bash scripts/uat/run_uat.sh
# 环境变量：UAT_PORT（默认8899）、MOCK_LLM_PORT（默认8901）、ASSIST_PORT（默认8898）、KEEP（=1 不清理环境）
#           DB_DRIVER/DB_DSN/UAT_DB —— 断言层 dblib.sh 据此路由（生产方言必须进矩阵）
# ============================================================================
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1

UAT_PORT="${UAT_PORT:-8899}"
MOCK_LLM_PORT="${MOCK_LLM_PORT:-8901}"
MOCK_CHAIN_PORT="${MOCK_CHAIN_PORT:-8902}"
BASE_URL="http://127.0.0.1:${UAT_PORT}"
WORK=$(mktemp -d)
ADMIN_INIT_PASSWORD=Admin@1234
DB_DRIVER="${DB_DRIVER:-postgres}"   # ★ 批次7：发布闸门主矩阵=PG；本地快跑显式 DB_DRIVER=sqlite

log(){ echo "[run_uat] $*"; }
T0=$(date +%s)

# ---------- 0-. 端口占位前置闸门（★ 2026-09-26 批 I 收尾踩坑后新增） ----------
# 现象：本机 14:26 上一轮遗留下的 mock_chain 仍占着 :8902，本轮自己的 mock 起不来
#       （mockchain.log 里 OSError: Address already in use），但就绪探针 curl 链头端点
#       拨到的是**外来实例**⇒ 照样绿；于是断言跑在被陈旧状态污染的 mock 上
#       （T42 的固定 tx_id 'c3'*32 与上一轮同名交易相撞，正确金额那笔被唯一键拒收，
#        订单恒 pending、payments 无凭证 ⇒ 两条 T42 红）。这类红**不是回归**，
#       但比回归更难查；而"探针绿了却对着别人的服务测"本身就是闸门失效。
# 处置：四个端口任一被占即**开局即红**并点名占位方（不静默换端口、不复用外来实例）。
ensure_port_free(){
  local p="$1" name="$2" own=""
  own="$(lsof -nP -iTCP:"$p" -sTCP:LISTEN -t 2>/dev/null | tr '\n' ' ' || true)"
  if [ -n "$own" ]; then
    printf '[run_uat] ❌ %s 端口 %s 已被进程占用（pid=%s）\n' "$name" "$p" "$own"
    lsof -nP -iTCP:"$p" -sTCP:LISTEN 2>/dev/null | sed 's/^/[run_uat]      | /'
    printf '[run_uat]    ⇒ 请先按 pid 清掉遗留实例再跑（禁止换端口绕过：断言与探针都会指错服务方）\n'
    exit 1
  fi
}
ensure_port_free "$UAT_PORT"        "后端"
ensure_port_free "$MOCK_LLM_PORT"   "mock LLM"
ensure_port_free "$MOCK_CHAIN_PORT" "mock chain"
ensure_port_free "${ASSIST_PORT:-8898}" "assist-server"
# mock chain 状态新鲜度自证：初始 tip 必须仍是 1_000_000 且无历史转入。
# （ensure_port_free 已挡住"外来实例"，这一条兜住同一实现被以其他端口提前喂过数据的场景；
#   在下面的 2b 就绪后执行，见该处 MOCK_CHAIN_FRESH 断言。）

# ---------- 0. 方言矩阵：PG 时重建专用测试库 ----------
# ★ 引号闸门前置（2026-09-21）：断言脚本里「双引号内嵌命令替换 + {\"a\":1,\"b\":2}」会被 bash 做
#   大括号展开，把 curl 的 body 截断 → 断言对着「参数格式错误」恒判，闸门静默失真。
#   这类失效不报错、只在长期跑绿后突然翻红，故放在建库/构建之前，几毫秒拦住。
python3 scripts/uat/lint_uat_quotes.py scripts/uat || { echo "UAT 引号闸门未通过，中止"; exit 1; }

if [ "$DB_DRIVER" = "postgres" ]; then
  UAT_PG_DB="${UAT_PG_DB:-translator_uat}"
  PG_ADMIN="${PG_ADMIN_DSN:-postgres://${USER}@127.0.0.1:5432/postgres?sslmode=disable}"
  log "重建 PG 测试库 $UAT_PG_DB ..."
  psql "$PG_ADMIN" -q -c "DROP DATABASE IF EXISTS $UAT_PG_DB WITH (FORCE)" || true
  psql "$PG_ADMIN" -q -c "CREATE DATABASE $UAT_PG_DB" || { echo "PG 建库失败（检查 PG_ADMIN_DSN）"; exit 1; }
  # pgvector：KB 语义检索依赖（生产库同款前置；扩展是库级对象，须在新库内建）
  psql "postgres://${USER}@127.0.0.1:5432/$UAT_PG_DB?sslmode=disable" -q -c "CREATE EXTENSION IF NOT EXISTS vector" \
    || { echo "pgvector 扩展创建失败（brew install pgvector 或检查 shared_preload_libraries）"; exit 1; }
  export DB_DRIVER
  export DB_DSN="${DB_DSN:-postgres://${USER}@127.0.0.1:5432/$UAT_PG_DB?sslmode=disable}"
fi

# ---------- 1. 构建 ----------
log "构建后端..."
(cd backend-go && go build -o "$WORK/uat-server" ./cmd/server) || { echo "构建失败"; exit 1; }

# ---------- 1.4 fileproc 依赖解释器自动发现（★ 2026-09-29 收尾批新增） ----------
# 背景（本轮真踩）：fileproc 的 PDF 字形保护用例（pdf_overlay_fontguard_test.go）必须有**真
# pymupdf** 才跑得动，且它刻意 `t.Fatal` 而不是静默跳过——"PyMuPDF 认不认这个字体"除了真去
# 构造 Font 没有第二条路，静默跳过＝绿灯无效。CI 的 backend job 在 go test 之前 pip install，
# 本机则装在独立 venv（~/.venvs/langcross-fileproc）。两者都没命中时，fileproc 的 findPython()
# 会**静默回落**到 PATH 里的系统 python3（没有 pymupdf）⇒ 用例红 ⇒ 整条 PG 主矩阵在 1.5 预检段
# 就中止，后面 API／交易专项／前端 E2E 三段一行都没跑。这种红**不是回归**，却把发布闸门变成
# 「看运气」，故在此自动发现：指到就导出，指不到就原样交给用例自己报错——
# ⚠️ 不放宽断言、不跳过用例、不把 env 写死成本机路径（换机器即假绿），真缺口照常红灯。
if [ -z "${FILEPROC_PYTHON_BIN:-}" ]; then
  for _fp_cand in "$HOME/.venvs/langcross-fileproc/bin/python3" "/opt/translator/.venv/bin/python3"; do
    if [ -x "$_fp_cand" ] && "$_fp_cand" -c 'import pymupdf' >/dev/null 2>&1; then
      export FILEPROC_PYTHON_BIN="$_fp_cand"
      log "fileproc 依赖解释器已指到 ${_fp_cand}（实测含 pymupdf，供 PDF 原版式用例实跑）"
      break
    fi
  done
fi

# ---------- 1.5 ★ G3：竞态检测全量单测（UAT_SKIP_RACE=1 可跳过，本地快速回归用） ----------
if [ "${UAT_SKIP_RACE:-0}" = "1" ]; then
  log "跳过 go test -race（UAT_SKIP_RACE=1）"
else
  log "竞态检测 go test -race ./internal/...（数分钟）..."
  # ★ -timeout 30m（2026-09-19）：store 包高负载下单跑实测 952s，默认 10m/包会假超时；
  #   失败文案同步改中性（旧文案把任何非零退出——含超时——都报成"数据竞争"，误导定位）
  # ★ -timeout 60m（2026-10-11 慢 SQL 批）：internal/api 包在 -race 并发整轮下实测 2294s
  #   （38 分钟），30m 预算把"跑到一半"打成 panic: test timed out——预检 1801s 那次的挂点
  #   TestEstTokensFixedDefaults 只跑了 6 秒，纯墙钟不足而非断言回归（同一包在 40m 预算的
  #   全量跑里 ok）。与 09-19 抬 store 到 30m 同一条修法：加预算、不改判据职责。
  # ★ 预检方言钉死 sqlite（2026-09-20）：单测族一律内存 SQLite（各测试已自钉方言，如
  #   langs_zh/admin_models_cache/h5_chunk），但 PG 模式上方导出的 DB_DRIVER/DB_DSN 仍会
  #   经 config.Default() 副作用泄漏方言——历史上两次造成整包 api 假红。预检职责=竞态
  #   检测（sqlite 语义即可），PG 方言覆盖由后置 UAT 矩阵（连真 PG 库）承担，不在此处。
  (cd backend-go && env DB_DRIVER=sqlite DB_DSN= go test -race -count=1 -timeout 60m ./internal/...) \
    || { echo "❌ 竞态检测未通过（数据竞争或测试失败/超时，见上方 go test 输出），中止 UAT"; exit 1; }
  log "竞态检测通过"
fi
# ★ P1-1 闸门补防（2026-09-15）：dist「存在即跳过」会让 E2E 对着旧包跑（曾实测 dist 比 HEAD 源码旧
#   44 分钟而无人察觉）。改为新鲜度判定：src 下任何 .ts/.tsx 比 dist/index.html 新即重建（vite build ~10s）。
NEED_BUILD=0
[ -f frontend-react/dist/index.html ] || NEED_BUILD=1
if [ "$NEED_BUILD" = "0" ] && [ -n "$(find frontend-react/src frontend-react/e2e -newer frontend-react/dist/index.html \( -name '*.ts' -o -name '*.tsx' \) -print -quit)" ]; then
  log "检测到前端源码比 dist 新，重建 dist..."
  NEED_BUILD=1
fi
if [ "$NEED_BUILD" = "1" ]; then
  (cd frontend-react && npm run build) || { echo "前端构建失败"; exit 1; }
fi

# ---------- 2. mock LLM ----------
log "启动 mock LLM :${MOCK_LLM_PORT}..."
nohup python3 scripts/uat/mock_llm.py "$MOCK_LLM_PORT" > "$WORK/mockllm.log" 2>&1 < /dev/null &
MOCK_PID=$!
OK=0
for i in $(seq 1 10); do
  sleep 1
  if curl -s -m 2 "http://127.0.0.1:${MOCK_LLM_PORT}/v1/chat/completions" -H 'Content-Type: application/json' -d '{"messages":[{"content":"hi"}]}' >/dev/null 2>&1; then OK=1; break; fi
done
[ "${OK:-0}" = "1" ] || { echo "mock LLM 启动失败"; exit 1; }
log "mock LLM 就绪（${i}s）"

# ---------- 2b. mock chain（USDT 收款对账，T42 依赖） ----------
log "启动 mock chain :${MOCK_CHAIN_PORT}..."
nohup python3 scripts/uat/mock_chain.py "$MOCK_CHAIN_PORT" > "$WORK/mockchain.log" 2>&1 < /dev/null &
CHAIN_PID=$!
OK=0
# ★ 就绪探针打 mock **自有控制口** /state，不打链头路径：链端点形态归产品侧
#   （payment/usdt.go 的 tronHeadURL）与单测断言；探针若打链端点，会把「mock 没起来」
#   和「mock 起了但链路径变了」混成同一条红，等于替上游形态背书＝判据射程错位（⑮ 同族）。
for i in $(seq 1 10); do
  sleep 1
  if curl -s -m 2 "http://127.0.0.1:${MOCK_CHAIN_PORT}/state" >/dev/null 2>&1; then OK=1; break; fi
done
[ "${OK:-0}" = "1" ] || { echo "mock chain 启动失败"; exit 1; }
# ★ 新鲜度复核（与上面 ensure_port_free 同族，双保险）：就绪探针只证明"有人应答"，
#   不证明"应答的是本轮刚起的实例"。这里直接读 /state：初始尖 1_000_000 且转入表为空
#   才算真身（外来实例要么已被上一轮 advance/inject 过，要么带着一堆同名 tx）。
FRESH="$(curl -s -m 3 "http://127.0.0.1:${MOCK_CHAIN_PORT}/state" 2>/dev/null || true)"
if ! printf '%s' "$FRESH" | python3 -c '
import json,sys
try: s=json.loads(sys.stdin.read() or "{}")
except Exception: sys.exit(1)
sys.exit(0 if s.get("tip")==1_000_000 and len(s.get("transfers",[]))==0 else 1)
' 2>/dev/null; then
  printf '[run_uat] ❌ mock chain 状态不是"全新实例"（tip 应为 1000000、transfers 应为空），实际：%s\n' "$FRESH"
  printf '[run_uat]    ⇒ 端口 %s 上极可能是上一轮遗留的 mock（脏状态会让 T42 的固定 tx_id 相撞而假红）\n' "$MOCK_CHAIN_PORT"
  kill $CHAIN_PID $MOCK_PID 2>/dev/null
  exit 1
fi
log "mock chain 就绪（${i}s，已确认为全新实例）"

# ---------- 2c. assist-server（AI 助手独立服务，T52 代理链路依赖） ----------
# ★ #34（2026-09-21）：主后台 /api/admin/assist/* 是「同源反代到 assist 管理面」，
#   没有真实上游就只能测到 fail-closed 分支，代理的转发/凭据注入/审计脱敏都测不出来。
#   故 UAT 矩阵把 assist-server 一起拉起来（独立 SQLite，与业务库文件隔离），
#   并把 ASSIST_BASE_URL / ASSIST_ADMIN_TOKEN 同值喂给主服务，模拟生产同源部署。
ASSIST_PORT="${ASSIST_PORT:-8898}"
ASSIST_TOKEN="uat-assist-token-34"
ASSIST_PROFILE_KEY="uat-assist-profile-key-34"
log "构建并启动 assist-server :${ASSIST_PORT}..."
(cd backend-go && go build -o "$WORK/assist-server" ./cmd/assist-server) || { echo "assist-server 构建失败"; exit 1; }
ASSIST_ADDR="127.0.0.1:${ASSIST_PORT}" ASSIST_DB="$WORK/assist.db" ASSIST_ADMIN_TOKEN="$ASSIST_TOKEN" ASSIST_PROFILE_KEY="$ASSIST_PROFILE_KEY" \
  ASSIST_LLM_BASE_URL="http://127.0.0.1:${MOCK_LLM_PORT}/v1" ASSIST_LLM_API_KEY=mock-key ASSIST_LLM_MODEL=mock-llm \
  nohup "$WORK/assist-server" > "$WORK/assist.log" 2>&1 < /dev/null &
ASSIST_PID=$!
OK=0
for i in $(seq 1 15); do
  sleep 1
  if curl -s -m 2 "http://127.0.0.1:${ASSIST_PORT}/health" | grep -q '"ok":true'; then OK=1; break; fi
done
[ "${OK:-0}" = "1" ] || { echo "assist-server 启动失败"; tail -10 "$WORK/assist.log"; kill $ASSIST_PID $MOCK_PID $CHAIN_PID 2>/dev/null; exit 1; }
log "assist-server 就绪（${i}s）"
# 产品对外页接待链路：主服务签事实头，assist 侧也要开事实注入消费档。
sqlite3 "$WORK/assist.db" "INSERT INTO configs(key,value) VALUES('sales_facts_injection_enabled','1'),('sales_claim_guard_enabled','1') ON CONFLICT(key) DO UPDATE SET value='excluded.value';" \
  || { echo "assist 事实注入配置写入失败"; exit 1; }

# ---------- 3. 后端（全新库 + 探活自指向 + 固定超管密码；方言随 DB_DRIVER） ----------
log "启动后端 :${UAT_PORT}（方言 ${DB_DRIVER}）..."
rm -f "$WORK/dev.db"*
# ★ T36（09-14 商业化批次）：固定 ADMIN_TOKEN（S9 收口鉴权断言）与 METRICS_TOKEN（/metrics 401/Bearer），
# 并布 S8 测试词包（SENSITIVE_WORDS_FILE 覆盖默认路径，热加载生效）。
# ★ 2026-09-22（全量 UAT 报告 P0-4）：USER_DATA_DIR 钉到 $WORK——上传目录由它派生（config.go
#   c.UploadDir = UserDataDir/_uploads），不钉则分片上传（T28）写进本机真实应用数据目录，
#   既污染生产数据又随沙箱权限时红时绿（EPERM 假红），钝化对真回归的敏感度。
printf "# UAT T36 测试词包\n紫火核弹T36\n" > "$WORK/sensitive_words.txt"
# ★ 本地接待引擎不喂 ASSIST_LLM_*，刻意走主服务 online→llmsource 动态快照；
#   独立 assist-server 仍喂显式 env，供旧代理/管理面回归。两条路径都必须能答出产品事实。
# ★ 2026-10-11（慢 SQL 批 P2⑤）：SYSTEM_CONFIG_CACHE_TTL_SEC=0 —— 矩阵的档位/配置注入走
#   dblib.sh 的 dbcfg（psql/sqlite3 **外部裸写**，绕开服务端 SetConfig 写穿），TTL 缓存档下
#   外部裸写要 ≤5 秒才在 GetConfig 现形；多条断言（T64 脏值回落缺省、T66/T69 防薅压格子、
#   T60/A1m 删 paych 判未配置）契约都是「写完下一个请求即读到」。0 档＝该 knob 设计里预留的
#   「显式每次都现查」排障/测试档（与防薅档在矩阵开大同一手法：夹具钉死鲜度档，本轮实测 25 条
#   级联假红即由默认 5s 窗造成）。缓存行为本身由 systemconfig_cache_test.go 五射程单测＋-race
#   承担，不靠矩阵；**生产不配这个 env**，默认 5s 档才是线上形态。
ADMIN_INIT_PASSWORD=$ADMIN_INIT_PASSWORD SELFCHECK_URL="${BASE_URL}/status" \
  ADMIN_TOKEN=uat-admin-token-36 METRICS_TOKEN=uat-metrics-36 \
  SENSITIVE_WORDS_FILE="$WORK/sensitive_words.txt" \
  MAIL_NOOP_PRINT_BODY=1 \
  USDT_TRON_BASE="http://127.0.0.1:${MOCK_CHAIN_PORT}" USDT_SCAN_INTERVAL_SEC=5 \
  ASSIST_BASE_URL="http://127.0.0.1:${ASSIST_PORT}" ASSIST_ADMIN_TOKEN="$ASSIST_TOKEN" ASSIST_PROFILE_KEY="$ASSIST_PROFILE_KEY" \
  ASSIST_DB="$WORK/assist.db" \
  ONLINE_API_BASE="http://127.0.0.1:${MOCK_LLM_PORT}/v1" ONLINE_API_KEY=mock-key ONLINE_MODEL=mock-llm \
  LLM_CONFIG_RELOAD_TTL_SEC=0 \
  LLM_KEY_PROBE_TTL_SEC=1 \
  ADAPTIVE_RATE_LIMIT=0 \
  USER_DATA_DIR="$WORK/udata" \
  SYSTEM_CONFIG_CACHE_TTL_SEC=0 \
  nohup "$WORK/uat-server" -addr "127.0.0.1:${UAT_PORT}" -frontend frontend-react/dist -kbdb "$WORK/dev.db" \
  > "$WORK/server.log" 2>&1 < /dev/null &
SERVER_PID=$!
OK=0
for i in $(seq 1 20); do
  sleep 1
  if curl -s -m 2 "${BASE_URL}/status" | grep -q '"ok":true'; then OK=1; break; fi
done
[ "${OK:-0}" = "1" ] || { echo "后端启动失败"; tail -5 "$WORK/server.log"; kill $SERVER_PID $MOCK_PID $ASSIST_PID 2>/dev/null; exit 1; }
log "后端就绪（${i}s）"

# ---------- 4. 测试配置（幂等写 system_config，等价超管控制台；双方言经 dbcfg） ----------
log "写入测试配置（防刷放宽/强制计费/mock支付）..."
source scripts/uat/dblib.sh
export UAT_DB="$WORK/dev.db"
dbcfg register_ip_min_interval_sec 0
dbcfg register_ip_daily_limit 1000
# ★ F-81（2026-09-28）：注册新增设备档／平台日预算档后，整轮矩阵要注册上百个免费账号，
#   两档按默认值（3 次/24h、500/天）会在中途把后面的注册段全打成 429 假红。
#   这里一次性开大，T69 段内自己压低并跑完钉回（同上面 IP 档的处理口径）。
dbcfg register_device_daily_limit 100000
dbcfg register_global_daily_limit 100000
dbcfg billing_enforced 1
dbcfg pay_mode mock
# 产品 /p/ 接待链路的 signed sales facts 注入（夹具专开，生产仍按后台灰度）。
dbcfg sales_facts_injection_enabled 1
dbcfg sales_claim_guard_enabled 1
# ★ T42 USDT：默认开启收款（trc20 单链，地址占位 base58 合规），对账器 2s 轮询；tx 唯一/尾数依赖后端逻辑本身
dbcfg usdt_enabled 0   # T42 自开自关（避免影响后续前端 E2E 收银台用例）
dbcfg usdt_chains trc20
dbcfg usdt_rate_fen_per_usdt 720
dbcfg usdt_addr_trc20 T4BJRYfnu29GPWdksz7EMUbiqx5CKSZgov
dbcfg usdt_confirmations_trc20 1

# ---------- 4c. 日额度墙抬高（★ 2026-12-13 P0-6：用户拍板的路线 A） ----------
# 为什么必须在这里做：本矩阵里有多段"大用量"腿（重建索引、批量翻译、语音/图片演练）会真的把
#   演练租户的「今日已用」累计压过产品默认日限额（20000），后面的段一律先撞
#   「已达到今日用量上限」——红的是**累计前提**，不是那几段要测的东西（同 AGENTS §一·10
#   「UAT 矩阵必须把防薅档开大」那一族）。处置有两路：清 usage_daily 计数器 / 抬高额度墙；
#   用户拍板路线 A＝**抬墙、不动计数器**（计数器是账本证据，且某些段就在断言它）。
# ★ 抬到 100000000 而**绝不能抬成 0**：billing/quota 的 CheckDailyQuota 把 maxDaily<=0 读成
#   「不限」——那是另一种语义（等于把墙拆掉，矩阵里再也测不到越界档），与本条"抬高"不是一件事。
# ★ 两只桶都要抬，缺一只仍会被另一只拦住：
#   ① ops_policy.limits.default_max_daily_tokens —— 新注册租户继承的平台默认；
#   ② tenants.permissions.max_daily_tokens      —— 存量租户各自的行级覆盖。
#   写②必须用**数值 JSON**：dbjsonset 把值当字符串写（"100000000"），而 tenants.permissions 的
#   Perms 反序列化对字符串型数值会失败 ⇒ 读回零值 ⇒ 反而变成"不限"，整体静默走样。
# ★ 时序：§5 才会注册 uatuser_a/uatuser_b（继承①），且 §5 内就有大用量段 ⇒ 抬墙必须排在 §5 之前；
#   而此刻库里只有 tenant.go 种下的 rox 租户（permissions='{}'），②的循环会把它一起抬上去。
# ★ 交还：快照原值（ops_policy **行是否存在** ＋ 每个租户的 permissions 原串）落 $WORK，
#   在 §7 汇总/退出判定**之前**无条件还原，并挂 EXIT trap 兜住中途 exit 的路径——
#   否则下一次跑在同一份库上会看到被抬高的墙，读起来像"产品额度配置被人改过"。
DAILY_WALL_CEILING=100000000
DW_OPS_ROWS=$(dbq "SELECT COUNT(1) FROM system_config WHERE key='ops_policy'" | tr -d '[:space:]') \
  || { echo "FATAL|P0-6 读取 ops_policy 存在性失败（快照取不到就不许改库）"; exit 1; }
DW_OPS_OLD=""
if [ "${DW_OPS_ROWS:-0}" != "0" ]; then
  # 原样保存（含空串形态）：空串行存在与"行不存在"是两种状态，还原时必须各回各位。
  DW_OPS_OLD=$(dbq "SELECT value FROM system_config WHERE key='ops_policy'") \
    || { echo "FATAL|P0-6 读取 ops_policy 原值失败（快照取不到就不许改库）"; exit 1; }
fi
DW_TENANTS_BAK="$WORK/daily_wall_tenant_perms.bak"
: > "$DW_TENANTS_BAK"
DW_DONE=0
restore_daily_walls(){
  [ "${DW_DONE:-0}" = "1" ] && return 0
  DW_DONE=1
  if [ "${DW_OPS_ROWS:-0}" = "0" ]; then
    dbq "DELETE FROM system_config WHERE key='ops_policy'" >/dev/null 2>&1 || true
  else
    local sql_old=${DW_OPS_OLD//\'/\'\'}
    dbcfg ops_policy "$sql_old" >/dev/null 2>&1 || true
  fi
  local rid rperms sql_r
  while IFS=$'\t' read -r rid rperms; do
    [ -n "${rid}" ] || continue
    sql_r=${rperms//\'/\'\'}
    dbq "UPDATE tenants SET permissions='$sql_r' WHERE id=$rid" >/dev/null 2>&1 || true
  done < "$DW_TENANTS_BAK"
}
trap restore_daily_walls EXIT
if [ "${DW_OPS_ROWS:-0}" = "0" ]; then
  DW_OPS_NEW=$(python3 -c 'import json,sys
print(json.dumps({"limits":{"default_max_daily_tokens":int(sys.argv[1])}},separators=(",",":")))' "$DAILY_WALL_CEILING") \
    || { echo "FATAL|P0-6 生成 ops_policy 默认档失败"; exit 1; }
else
  DW_OPS_NEW=$(printf '%s' "$DW_OPS_OLD" | python3 -c 'import json,sys
ceil=int(sys.argv[1])
raw=sys.stdin.read().strip()
if not raw:
    d={}
else:
    try:
        d=json.loads(raw)
    except Exception as e:
        sys.stderr.write("ops_policy 现值不是合法 JSON，拒绝改写（%s）\n"%e); sys.exit(2)
if not isinstance(d,dict):
    sys.stderr.write("ops_policy 现值不是 JSON 对象，拒绝改写\n"); sys.exit(2)
lim=d.get("limits")
if not isinstance(lim,dict):
    lim={}
lim["default_max_daily_tokens"]=ceil
d["limits"]=lim
sys.stdout.write(json.dumps(d,ensure_ascii=False,separators=(",",":")))' "$DAILY_WALL_CEILING") \
    || { echo "FATAL|P0-6 ops_policy 抬高失败（现值非法，未写入任何字节）"; exit 1; }
fi
DW_OPS_SQL=${DW_OPS_NEW//\'/\'\'}
dbcfg ops_policy "$DW_OPS_SQL"
DW_TIDS=$(dbq "SELECT id FROM tenants ORDER BY id" | tr '\n' ' ') \
  || { echo "FATAL|P0-6 读取租户清单失败（快照取不到就不许改库）"; exit 1; }
for DW_TID in $DW_TIDS; do
  DW_P0=$(dbq "SELECT COALESCE(permissions,'') FROM tenants WHERE id=$DW_TID") \
    || { echo "FATAL|P0-6 读取租户 $DW_TID 的 permissions 失败（快照取不到就不许改库）"; exit 1; }
  printf '%s\t%s\n' "$DW_TID" "$DW_P0" >> "$DW_TENANTS_BAK"
  DW_P1=$(printf '%s' "$DW_P0" | python3 -c 'import json,sys
ceil=int(sys.argv[1]); tid=sys.argv[2]
raw=sys.stdin.read().strip()
if not raw:
    d={}
else:
    try:
        d=json.loads(raw)
    except Exception as e:
        sys.stderr.write("tenants.permissions 现值不是合法 JSON（id=%s），拒绝改写（%s）\n"%(tid,e)); sys.exit(2)
if not isinstance(d,dict):
    sys.stderr.write("tenants.permissions 现值不是 JSON 对象（id=%s），拒绝改写\n"%tid); sys.exit(2)
d["max_daily_tokens"]=ceil
sys.stdout.write(json.dumps(d,ensure_ascii=False,separators=(",",":")))' "$DAILY_WALL_CEILING" "$DW_TID") \
    || { echo "FATAL|P0-6 租户 $DW_TID 的 permissions 抬高失败（现值非法，未写入任何字节）"; exit 1; }
  DW_P1_SQL=${DW_P1//\'/\'\'}
  dbq "UPDATE tenants SET permissions='$DW_P1_SQL' WHERE id=$DW_TID" >/dev/null \
    || { echo "FATAL|P0-6 租户 $DW_TID 的 permissions 写入失败"; exit 1; }
done
log "日额度墙已抬到 ${DAILY_WALL_CEILING}（路线 A：只抬墙不清计数器；快照在 ${DW_TENANTS_BAK}，跑完自动交还）"

# ---------- 5. 后端 API 全链路（A/B 主链路 + T 交易专项，双方言断言层） ----------
log "===== 后端 API 全链路 UAT ====="
export BASE_URL UAT_DB="$WORK/dev.db" UAT_SERVER_LOG="$WORK/server.log" ADMIN_PASS=$ADMIN_INIT_PASSWORD MOCK_LLM_URL="http://127.0.0.1:${MOCK_LLM_PORT}" MOCK_CHAIN_URL="http://127.0.0.1:${MOCK_CHAIN_PORT}" ASSIST_URL="http://127.0.0.1:${ASSIST_PORT}" ASSIST_UAT_TOKEN="$ASSIST_TOKEN"
bash scripts/uat/api_uat.sh | tee "$WORK/api_uat.log"
API_TAIL=$(tail -1 "$WORK/api_uat.log")
API_PASS=$(echo "$API_TAIL" | grep -oE 'PASS=[0-9]+' | cut -d= -f2)
API_FAIL=$(echo "$API_TAIL" | grep -oE 'FAIL=[0-9]+' | cut -d= -f2)

log "===== 后端交易/功能专项 UAT（api_uat_txn）====="
bash scripts/uat/api_uat_txn.sh | tee "$WORK/api_uat_txn.log"
TXN_TAIL=$(grep -oE 'T-PASS=[0-9]+ FAIL=[0-9]+' "$WORK/api_uat_txn.log" | tail -1)
TXN_PASS=$(echo "$TXN_TAIL" | grep -oE 'PASS=[0-9]+' | cut -d= -f2)
TXN_FAIL=$(echo "$TXN_TAIL" | grep -oE 'FAIL=[0-9]+' | cut -d= -f2)

# 产品 R3 刻意清掉 assist DB 的 LLM 四键，验证本地引擎走主服务 online→llmsource 动态快照；
# 独立 assist-server 的 T52 回归已在上游跑完，之后不再依赖这份配置。
sqlite3 "$WORK/assist.db" "UPDATE configs SET value='' WHERE key IN ('llm_base_url','llm_api_key','llm_model','llm_model_backup');" \
  || { echo "assist LLM 配置清空失败"; exit 1; }

# ---------- 5.9 产品对外页 e2e 夹具（★ 2026-11-06 补：三条 PRODUCT_* 判据此前恒 skip＝有代码无调度） ----------
# 为什么必须在这里建：`e2e/product_public.spec.ts` 与 `product_shelf.spec.ts` 的两段短码是后端
# crypto/rand 签发的不可枚举值（猜一个号正是这套设计要堵的口子），只能由夹具现建现取；
# T 套件（api_uat_txn）的夹具在它自己段末已按显式 id 清干净，交不到 Playwright 手里。
# 夹具失败**不静默放行**：PROD_FIXTURE_OK=0 时抬进第 7 段的闸门判定（"没测到"不等于"通过"）。
PROD_FIXTURE_OK=0
JSON_CT='Content-Type: application/json'
PROD_ID=""
PROD_F_PUB=""
PROD_F_GATE=""
PROD2_ID=""
PROD2_F_PUB=""
E2E_TOK=$(curl -s -m 10 "$BASE_URL/api/auth/login" -H "$JSON_CT" \
  -d '{"username":"uatuser_a","password":"uatpass123"}' | python3 -c 'import sys,json;print(json.load(sys.stdin).get("token",""))' 2>/dev/null || true)
if [ -n "$E2E_TOK" ]; then
  PJ=$(curl -s -m 10 -X POST "$BASE_URL/api/product/save" -H "Authorization: Bearer $E2E_TOK" -H "$JSON_CT" \
    -d '{"name":"UAT-E2E-对外页","code":"uat_e2e_public","tagline":"E2E 夹具产品"}')
  PROD_ID=$(printf '%s' "$PJ" | python3 -c 'import sys,json;d=json.load(sys.stdin);print(((d.get("product") or {}).get("id")) or d.get("id") or "")' 2>/dev/null || true)
  PC=$(printf '%s' "$PJ" | python3 -c 'import sys,json;d=json.load(sys.stdin);print((d.get("product") or {}).get("page_code",""))' 2>/dev/null || true)
  TC=$(printf '%s' "$PJ" | python3 -c 'import sys,json;d=json.load(sys.stdin);print((d.get("product") or {}).get("tenant_code",""))' 2>/dev/null || true)
  # live 由显式状态口给（save 的入参里没有 status；建档缺省 draft 是设计）
  curl -s -m 10 -X POST "$BASE_URL/api/product/status" -H "Authorization: Bearer $E2E_TOK" -H "$JSON_CT" \
    -d "{\"id\":\"$PROD_ID\",\"status\":\"live\"}" >/dev/null
  FPUB=$(curl -s -m 10 -X POST "$BASE_URL/api/product/fact/upsert" -H "Authorization: Bearer $E2E_TOK" -H "$JSON_CT" \
    -d "{\"product_id\":\"$PROD_ID\",\"kind\":\"spec\",\"key\":\"lead_time\",\"value\":\"E2E公开交期 9 天\",\"visibility\":\"public\"}")
  FPIG=$(printf '%s' "$FPUB" | python3 -c 'import sys,json;print(json.load(sys.stdin).get("id",""))' 2>/dev/null || true)
  FCONF=$(curl -s -m 10 -X POST "$BASE_URL/api/product/fact/confirm" -H "Authorization: Bearer $E2E_TOK" -H "$JSON_CT" \
    -d "{\"id\":$FPIG}")
  FCONF_OK=$(printf '%s' "$FCONF" | python3 -c 'import sys,json;print("1" if json.load(sys.stdin).get("success") else "0")' 2>/dev/null || true)
  I18N_COUNT=$(dbq "SELECT COUNT(*) FROM product_fact_i18n WHERE fact_id=$FPIG" | tr -dc '0-9')
  ZH_I18N_COUNT=$(dbq "SELECT COUNT(*) FROM product_fact_i18n WHERE fact_id=$FPIG AND lang='zh' AND source_hash IS NOT NULL AND value <> ''" | tr -dc '0-9')
  FACT_ELIGIBLE=$(dbq "SELECT COUNT(*) FROM product_facts WHERE id=$FPIG AND status='confirmed' AND visibility='public' AND locked=0" | tr -dc '0-9')
  FACT_VALUE=$(dbq "SELECT value FROM product_facts WHERE id=$FPIG")
  ZH_HASH=$(dbq "SELECT source_hash FROM product_fact_i18n WHERE fact_id=$FPIG AND lang='zh'")
  HASH_OK=$(python3 -c 'import hashlib,sys;print("1" if hashlib.sha256(sys.argv[1].encode()).hexdigest()==sys.argv[2] else "0")' "$FACT_VALUE" "$ZH_HASH")
  if [ "$FCONF_OK" != "1" ] || [ "${I18N_COUNT:-0}" -lt 12 ] || [ "${ZH_I18N_COUNT:-0}" -ne 1 ] || [ "${FACT_ELIGIBLE:-0}" -ne 1 ] || [ "$HASH_OK" != "1" ]; then
    log "⚠️ 产品事实确认/译文夹具失败（success=${FCONF_OK:-0} i18n=${I18N_COUNT:-0} zh=${ZH_I18N_COUNT:-0} eligible=${FACT_ELIGIBLE:-0} hash=${HASH_OK:-0}）⇒ R3 不许跳过"
    PROD_FIXTURE_OK=0
  else
    PROD_FIXTURE_OK=1
  fi
  FGATE=$(curl -s -m 10 -X POST "$BASE_URL/api/product/fact/upsert" -H "Authorization: Bearer $E2E_TOK" -H "$JSON_CT" \
    -d "{\"product_id\":\"$PROD_ID\",\"kind\":\"price\",\"key\":\"list_price\",\"value\":\"E2E受控价 7111\",\"visibility\":\"gated\"}")
  PROD_F_PUB=$FPIG
  PROD_F_GATE=$(printf '%s' "$FGATE" | python3 -c 'import sys,json;print(json.load(sys.stdin).get("id",""))' 2>/dev/null || true)
  GATE_OK=$(printf '%s' "$FGATE" | python3 -c 'import sys,json;print("1" if json.load(sys.stdin).get("success") else "0")' 2>/dev/null || true)
  GATE_ELIGIBLE=$(dbq "SELECT COUNT(*) FROM product_facts WHERE id=$PROD_F_GATE AND visibility='gated' AND value='E2E受控价 7111'" | tr -dc '0-9')
  if [ "$GATE_OK" != "1" ] || [ "${GATE_ELIGIBLE:-0}" -ne "1" ]; then
    log "⚠️ 受控事实夹具未真实落库（success=${GATE_OK:-0} rows=${GATE_ELIGIBLE:-0}）⇒ R3 负向对照不许当通过"
    PROD_FIXTURE_OK=0
  fi

  # 第二产品公开事实：R3 的负向串必须来自另一产品，不能拿同一产品的受控价冒充跨产品隔离。
  P2J=$(curl -s -m 10 -X POST "$BASE_URL/api/product/save" -H "Authorization: Bearer $E2E_TOK" -H "$JSON_CT" \
    -d '{"name":"UAT-E2E-另一产品","code":"uat_e2e_other","tagline":"E2E 第二产品"}')
  PROD2_ID=$(printf '%s' "$P2J" | python3 -c 'import sys,json;d=json.load(sys.stdin);print(((d.get("product") or {}).get("id")) or d.get("id") or "")' 2>/dev/null || true)
  P2TC=$(printf '%s' "$P2J" | python3 -c 'import sys,json;d=json.load(sys.stdin);print((d.get("product") or {}).get("tenant_code",""))' 2>/dev/null || true)
  P2PC=$(printf '%s' "$P2J" | python3 -c 'import sys,json;d=json.load(sys.stdin);print((d.get("product") or {}).get("page_code",""))' 2>/dev/null || true)
  P2STATUS=$(curl -s -m 10 -X POST "$BASE_URL/api/product/status" -H "Authorization: Bearer $E2E_TOK" -H "$JSON_CT" \
    -d "{\"id\":\"$PROD2_ID\",\"status\":\"live\"}")
  P2STATUS_OK=$(printf '%s' "$P2STATUS" | python3 -c 'import sys,json;print("1" if json.load(sys.stdin).get("success") else "0")' 2>/dev/null || true)
  P2PUB=$(curl -s -m 10 -X POST "$BASE_URL/api/product/fact/upsert" -H "Authorization: Bearer $E2E_TOK" -H "$JSON_CT" \
    -d "{\"product_id\":\"$PROD2_ID\",\"kind\":\"spec\",\"key\":\"lead_time\",\"value\":\"E2E另一产品交期 99 天\",\"visibility\":\"public\"}")
  PROD2_F_PUB=$(printf '%s' "$P2PUB" | python3 -c 'import sys,json;print(json.load(sys.stdin).get("id",""))' 2>/dev/null || true)
  P2CONF=$(curl -s -m 10 -X POST "$BASE_URL/api/product/fact/confirm" -H "Authorization: Bearer $E2E_TOK" -H "$JSON_CT" \
    -d "{\"id\":$PROD2_F_PUB}")
  P2CONF_OK=$(printf '%s' "$P2CONF" | python3 -c 'import sys,json;print("1" if json.load(sys.stdin).get("success") else "0")' 2>/dev/null || true)
  P2_I18N=$(dbq "SELECT COUNT(*) FROM product_fact_i18n WHERE fact_id=$PROD2_F_PUB" | tr -dc '0-9')
  P2_ZH_COUNT=$(dbq "SELECT COUNT(*) FROM product_fact_i18n WHERE fact_id=$PROD2_F_PUB AND lang='zh' AND source_hash IS NOT NULL AND value<>''" | tr -dc '0-9')
  P2_EN_COUNT=$(dbq "SELECT COUNT(*) FROM product_fact_i18n WHERE fact_id=$PROD2_F_PUB AND lang='en' AND source_hash IS NOT NULL AND value<>''" | tr -dc '0-9')
  P2_VALUE=$(dbq "SELECT value FROM product_facts WHERE id=$PROD2_F_PUB")
  P2_ZH_HASH=$(dbq "SELECT source_hash FROM product_fact_i18n WHERE fact_id=$PROD2_F_PUB AND lang='zh'")
  P2_HASH_OK=$(python3 -c 'import hashlib,sys;print("1" if hashlib.sha256(sys.argv[1].encode()).hexdigest()==sys.argv[2] else "0")' "$P2_VALUE" "$P2_ZH_HASH")
  P2_ELIGIBLE=$(dbq "SELECT COUNT(*) FROM product_facts WHERE id=$PROD2_F_PUB AND status='confirmed' AND visibility='public' AND locked=0 AND value='E2E另一产品交期 99 天'" | tr -dc '0-9')
  P2_LIVE=$(dbq "SELECT COUNT(*) FROM products WHERE id='$PROD2_ID' AND status='live'" | tr -dc '0-9')
  P2FACE=$(curl -s -m 10 "$BASE_URL/api/product/public?tenant_code=$P2TC&page_code=$P2PC")
  P2FACE_OK=$(printf '%s' "$P2FACE" | python3 -c 'import sys,json; s=sys.stdin.read(); d=json.loads(s); print("1" if d.get("found") and "E2E另一产品交期 99 天" in s else "0")' 2>/dev/null || true)
  if [ "$P2STATUS_OK" != "1" ] || [ "${P2_LIVE:-0}" -ne 1 ] || [ "$P2FACE_OK" != "1" ] || [ "$P2CONF_OK" != "1" ] || [ "${P2_I18N:-0}" -lt 12 ] || [ "${P2_ZH_COUNT:-0}" -ne 1 ] || [ "${P2_EN_COUNT:-0}" -ne 1 ] || [ "$P2_HASH_OK" != "1" ] || [ "${P2_ELIGIBLE:-0}" -ne 1 ]; then
    log "⚠️ 第二产品事实夹具失败（live=${P2STATUS_OK:-0}/${P2_LIVE:-0} public=${P2FACE_OK:-0} confirm=${P2CONF_OK:-0} i18n=${P2_I18N:-0} zh=${P2_ZH_COUNT:-0} en=${P2_EN_COUNT:-0} hash=${P2_HASH_OK:-0} eligible=${P2_ELIGIBLE:-0}）⇒ R3 跨产品负向对照不许当通过"
    PROD_FIXTURE_OK=0
  fi
  if [ "$PROD_FIXTURE_OK" = "1" ] && [ -n "$PROD_ID" ] && [ -n "$TC" ] && [ -n "$PC" ]; then
    export PRODUCT_ID="$PROD_ID" PRODUCT_TENANT_CODE="$TC" PRODUCT_PAGE_CODE="$PC"
    export PRODUCT_PUBLIC_VALUE='E2E公开交期 9 天' PRODUCT_GATED_VALUE='E2E受控价 7111'
    export PRODUCT_OTHER_VALUE='E2E另一产品交期 99 天'
    # 登录态 storageState：token 存 sessionStorage（core.ts 的持久化口径），origins 必须等于 BASE_URL
    PROD_STATE="$WORK/prod-auth-state.json"
    python3 -c '
import json, sys
tok, origin, path = sys.argv[1], sys.argv[2], sys.argv[3]
open(path, "w", encoding="utf-8").write(json.dumps({
    "cookies": [],
    "origins": [{"origin": origin, "localStorage": [], "sessionStorage": [{"name": "auth_token", "value": tok}]}],
}))' "$E2E_TOK" "$BASE_URL" "$PROD_STATE"
    export PRODUCT_AUTH_STATE="$PROD_STATE"
    # ★ 登录态那条正向对照用 `request.get` 打接口：APIRequestContext **只带 cookie，不带 sessionStorage**，
    #   所以 storageState 对它完全无效（实测 401「链路没通」）。浏览器侧的判据靠 storageState，
    #   接口侧的判据必须显式带这台夹具自己的 token——两个消费者各有各的凭证通道，不许互相冒充。
    export PRODUCT_TOKEN="$E2E_TOK"
    # 货架那条用例按另一个变量名取同一份 storageState（两个 spec 各点各自的名字，便于单独复跑时只给一个）
    export PRODUCT_SHELF_AUTH_STATE="$PROD_STATE"
    PROD_FIXTURE_OK=1
    log "产品 e2e 夹具就绪：product=${PROD_ID} 短码=${TC}/${PC}（受控值只经 env 交判据，不进日志正文之外的任何地方）"
  else
    log "⚠️ 产品 e2e 夹具不完整（身份/短码/事实译文至少一项失败）⇒ 三条 PRODUCT_* 判据不许当通过"
  fi
else
  log "⚠️ uatuser_a 登录失败 ⇒ 产品 e2e 夹具没建，三条 PRODUCT_* 判据将整段跳过，本项计入闸门"
fi

# ---------- 6. 前端像素级 UAT ----------
log "===== 前端 E2E UAT（像素级 + 运行时健康 + 冒烟）====="
mkdir -p frontend-react/artifacts
# PW_TARGET 可定向单 spec（缺陷迭代提速；缺省 e2e/ 全量）
# ★ P2（2026-09-16）：①PWTEST_CHILD_PROCESS_TIMEOUT 把 worker teardown 挂起强杀从
#   默认 300s 降到 60s——曾实测高负载下偶发「worker did not exit」拖红闸门 10 分钟；
#   ②首轮失败自动 --last-failed 复跑一轮，区分「真回归」（复跑仍红）与「环境 flaky」
#   （复跑转绿→WARN 不拦截），消除发布闸门随机误红。
# ★ 2026-10-22：PW_OUTPUT_DIR 必须指到 $WORK 下**每次唯一**的目录。
#   病因：Playwright 启动时会清理 outputDir 里的上一次残留，而默认 ./test-results
#   多轮 UAT 后累积到 5190 项 / 91MB，清理动作本身触发体积闸 ⇒ Playwright 起不来，
#   报出来是 "exit=1" 的**假失败**（没有任何一条用例红）。2026-10-22 就这么栽过一次：
#   后端两套件全绿，只有 E2E 报 exit=1，差点被当成前端回归。
#   指到唯一目录后既不累积、也不需要清理；不设时 playwright.config.ts 保持 ./test-results，
#   不影响开发者本地跑（本地没有这层体积闸）。
PW_OUT_DIR="$WORK/pw-results-$(date +%s)-$$"
# ★ 2026-11-03 补一条观测腿：跳过**必须点名**。旧形态只报"1 skipped"，
#   把"这条测不了（探针没到／配额间隔挡着）"与"根本没这条用例"读成同一件事
#   ——AGENTS §三 那条「没测到不等于通过」在 E2E 层的同款盲区：
#   本轮就出现过"102 passed / 1 skipped"却没人说得出被跳的是哪一条。
#   json 报告落进本次唯一目录（不设 PLAYWRIGHT_JSON_OUTPUT_NAME 时 json reporter 会把报告打到 stdout，
#   那会污染 pixel_uat.log 的行解析——所以这里必须设）。
PW_JSON="$WORK/pw_results.json"
(cd frontend-react && PW_OUTPUT_DIR="$PW_OUT_DIR" PWTEST_CHILD_PROCESS_TIMEOUT=60000 PLAYWRIGHT_JSON_OUTPUT_NAME="$PW_JSON" BASE_URL="$BASE_URL" API_URL="$BASE_URL" npx playwright test "${PW_TARGET:-e2e/}" --reporter=line,json) | tee "$WORK/pixel_uat.log"
# ★ P1-1 闸门补防（2026-09-15）：Playwright 失败必须进退出码——旧实现只 tee 日志不采码，
#   「发布闸门」对前端 E2E 不设防（HEAD 曾带 2 条红用例合入并被声明全绿）。
PW_EXIT=${PIPESTATUS[0]}
PW_FAIL=0
if [ "${PW_EXIT:-1}" -ne 0 ]; then
  log "首轮 E2E 非零（exit=${PW_EXIT}），复跑失败用例甄别 flaky..."
  # 复跑沿用同一个 PW_OUTPUT_DIR：--last-failed 只会往里追加本次重试的产物，不读历史目录
  # ⚠️ 这里**刻意不再收 json**：--last-failed 的报告只含被重试的那几条，覆写 PW_JSON 会把
  #    首轮报告里的"跳过名单"整段抹掉——那正是本腿要防的"没测到读成没这条"。点名一律取首轮那份。
  (cd frontend-react && PW_OUTPUT_DIR="$PW_OUT_DIR" PWTEST_CHILD_PROCESS_TIMEOUT=60000 BASE_URL="$BASE_URL" API_URL="$BASE_URL" npx playwright test --last-failed --reporter=line) | tee "$WORK/pixel_uat_retry.log"
  PW_RETRY_EXIT=${PIPESTATUS[0]}
  if [ "${PW_RETRY_EXIT:-1}" -eq 0 ]; then
    log "⚠️ 复跑全绿：首轮为环境 flaky（非代码回归），闸门放行并留痕 pixel_uat_retry.log"
  else
    PW_FAIL=1
    echo "❌ 前端 E2E 复跑仍失败（exit=${PW_RETRY_EXIT}），发布闸门拦截"
  fi
fi
[ "$PW_FAIL" = "1" ] && echo "❌ 前端 E2E 失败（exit=${PW_EXIT}），发布闸门拦截"
case "${PW_TARGET:-e2e/}" in
  e2e/|*product_reception*)
    if ! grep -Eq 'assist.engine LLM 配置热加载生效.*"source":"main:(env|db|route)"' "$WORK/server.log"; then
      PW_FAIL=1
      echo "❌ 本地 assist 未走主服务 llmsource 动态快照（缺 main:env/db/route 热加载日志）"
    fi
    if [ "${PROD_FIXTURE_OK:-0}" = "1" ]; then
      dbcfg online_model mock-llm-2
      (cd frontend-react && PW_OUTPUT_DIR="$PW_OUT_DIR" PWTEST_CHILD_PROCESS_TIMEOUT=60000 BASE_URL="$BASE_URL" API_URL="$BASE_URL" PRODUCT_EXPECT_MODEL=mock-llm-2 npx playwright test e2e/product_reception.spec.ts --grep 'R3 /p/' --reporter=line) | tee "$WORK/pixel_uat_reload.log"
      PW_RELOAD_EXIT=${PIPESTATUS[0]}
      dbcfg online_model mock-llm
      if [ "${PW_RELOAD_EXIT:-1}" -ne 0 ] || ! grep -q '"model":"mock-llm-2"' "$WORK/server.log"; then
        PW_FAIL=1
        echo "❌ 本地 assist 未跟随主服务模型热更新（R3 二跑或 mock-llm-2 日志缺失）"
      fi
    fi
    ;;
esac

# ---------- 6.9 产品 e2e 夹具清场（★ 按显式 id 逐条摘；绝不"按 tenant_id 横扫整租户蒸发"） ----------
if [ -n "$PROD_ID" ] || [ -n "$PROD2_ID" ]; then
  fixture_cleanup() {
    if ! dbq "$1" >/dev/null 2>&1; then
      PW_FAIL=1
      echo "❌ 产品 e2e 夹具清理失败：$1"
    fi
  }
  fixture_count() {
    local v
    v=$(dbq "$1" 2>/dev/null | tr -d '\r')
    case "$v" in
      ''|*[!0-9]*) echo "❌ 产品 e2e 夹具残留计数失败：$1" >&2; echo E ;;
      *) echo "$v" ;;
    esac
  }
  for _fid in "${PROD_F_PUB:-}" "${PROD_F_GATE:-}" "${PROD2_F_PUB:-}"; do
    [ -n "$_fid" ] || continue
    fixture_cleanup "DELETE FROM product_fact_i18n WHERE fact_id=$_fid"
    fixture_cleanup "DELETE FROM product_facts WHERE id=$_fid"
  done
  for _pid in "${PROD_ID:-}" "${PROD2_ID:-}"; do
    [ -n "$_pid" ] || continue
    fixture_cleanup "DELETE FROM product_assets WHERE product_id='$_pid'"
    fixture_cleanup "DELETE FROM product_facts WHERE product_id='$_pid'"
    fixture_cleanup "DELETE FROM kb_packages WHERE product_id='$_pid'"
    fixture_cleanup "DELETE FROM feedbacks WHERE product_id='$_pid'"
    fixture_cleanup "DELETE FROM products WHERE id='$_pid'"
  done
  PROD_IDS="'${PROD_ID:-}','${PROD2_ID:-}'"
  FACT_IDS="${PROD_F_PUB:-0},${PROD_F_GATE:-0},${PROD2_F_PUB:-0}"
  LEFT_PRODUCTS=$(fixture_count "SELECT COUNT(1) FROM products WHERE id IN ($PROD_IDS)")
  LEFT_FACTS=$(fixture_count "SELECT COUNT(1) FROM product_facts WHERE product_id IN ($PROD_IDS)")
  LEFT_ASSETS=$(fixture_count "SELECT COUNT(1) FROM product_assets WHERE product_id IN ($PROD_IDS)")
  LEFT_PACKAGES=$(fixture_count "SELECT COUNT(1) FROM kb_packages WHERE product_id IN ($PROD_IDS)")
  LEFT_FEEDBACKS=$(fixture_count "SELECT COUNT(1) FROM feedbacks WHERE product_id IN ($PROD_IDS)")
  LEFT_I18N=$(fixture_count "SELECT COUNT(1) FROM product_fact_i18n WHERE fact_id IN ($FACT_IDS)")
  case "$LEFT_PRODUCTS$LEFT_FACTS$LEFT_ASSETS$LEFT_PACKAGES$LEFT_FEEDBACKS$LEFT_I18N" in
    *E*) PW_FAIL=1; CLEAN_LEFT=1 ;;
    *) CLEAN_LEFT=$(( LEFT_PRODUCTS + LEFT_FACTS + LEFT_ASSETS + LEFT_PACKAGES + LEFT_FEEDBACKS + LEFT_I18N )) ;;
  esac
  log "产品 e2e 夹具清场：六类残留合计=${CLEAN_LEFT}（产品=${LEFT_PRODUCTS:-0} 事实=${LEFT_FACTS:-0} 物料=${LEFT_ASSETS:-0} 包=${LEFT_PACKAGES:-0} 反馈=${LEFT_FEEDBACKS:-0} 译文=${LEFT_I18N:-0}）"
  if [ "$CLEAN_LEFT" -ne 0 ]; then
    PW_FAIL=1
    echo "❌ 产品 e2e 夹具没摘干净（六类残留合计=${CLEAN_LEFT}），发布闸门拦截"
  fi
fi

# 跳过点名（★ 2026-11-03 新腿）：从本次 json 报告里把 status=skipped 的用例与它自己的理由摘出来。
# 判"跳过"不算闸门失败（可达探针挡着就是设计，硬跑只会造出假红），但**必须能被点名**——
# 否则"这一条今天没测到"这件事只存在于改代码的人脑子里。
PW_SKIP_LIST=""
if [ -f "$PW_JSON" ]; then
  PW_SKIP_LIST=$(python3 - "$PW_JSON" <<'PY'
import json, sys


def walk(suites, file_name=''):
    """递归 Playwright 的 suites 树，回 (文件, 标题, 理由) 三元的跳过项。"""
    out = []
    for s in suites or []:
        fn = s.get('file') or file_name
        for sp in s.get('specs') or []:
            for t in sp.get('tests') or []:
                for r in t.get('results') or []:
                    if r.get('status') == 'skipped':
                        ann = t.get('annotations') or []
                        why = next((a.get('description') or '' for a in ann
                                    if a.get('type') == 'skip'), '')
                        out.append((fn, sp.get('title') or '', why[:150]))
        out += walk(s.get('suites'), fn)
    return out


try:
    d = json.load(open(sys.argv[1]))
except Exception as exc:                      # 报告读不到＝点名腿失明，明说而不是回空串
    print('<解析失败:%s>' % exc)
    raise SystemExit(0)
rows = walk(d.get('suites'))
print('; '.join('%s › %s%s' % (f, t, (' ⇒ ' + w if w else '')) for f, t, w in rows))
PY
)
fi
PW_SKIP_CNT=0
if [ -n "$PW_SKIP_LIST" ]; then
  PW_SKIP_CNT=$(printf '%s' "$PW_SKIP_LIST" | tr ';' '\n' | grep -cE '.' || true)
  log "⏳ 前端 E2E 跳过 ${PW_SKIP_CNT} 条（点名＋各自理由）：${PW_SKIP_LIST}"
fi

# ---------- 6.95 四期收口批判据自证（★ 2026-11-15：今天新接的五条腿不许只在部署后才被测到） ----------
# 只跑 --selftest：主 UAT 起的是本地 mock 后端，没有独立知识服务 :8791，
# 真跑 T3 会把「本地没有这个依赖」误判成产品缺陷。现网 T1–T7 由部署后单独跑完整脚本。
CLOSEOUT_FAIL=0
CLOSEOUT_OUT=$(bash scripts/uat/four_phase_closeout_uat.sh --selftest 2>&1)
if printf '%s' "$CLOSEOUT_OUT" | grep -q 'FOUR_PHASE_UAT_SELFTEST_ALL_OK=1'; then
  log "四期收口判据自证：6/6 绿（health assist 段／契约 v2／正反反证）"
else
  log "四期收口判据自证 FAIL：$(printf '%s' "$CLOSEOUT_OUT" | tail -3 | tr '\n' ' ')"
  CLOSEOUT_FAIL=1
fi

# ---------- 6.96 交还日额度墙（★ P0-6 路线 A 的还原腿） ----------
# 显式在这里调一次（EXIT trap 只是兜中途退出的路径）：§7 的汇总/退出判定之前库必须已回原样，
# 这样即便断言有红，留下的也只会是"夹具没清干净"，不会是一份被抬高档位的租户配置。
restore_daily_walls

# ---------- 7. 汇总 ----------
DUR=$(( $(date +%s) - T0 ))
log "=============================="
log "方言：${DB_DRIVER}"
log "后端 API UAT（A/B 主链路）：PASS=${API_PASS:-0} FAIL=${API_FAIL:-0}"
log "后端交易专项 UAT（T 套件）：PASS=${TXN_PASS:-0} FAIL=${TXN_FAIL:-0}"
log "前端 E2E UAT：exit=${PW_EXIT:-?}（FAIL=${PW_FAIL:-1}，跳过=${PW_SKIP_CNT:-?}）；明细见 pixel_uat.log（截图：frontend-react/artifacts/）"
log "产品对外页 e2e 夹具：$([ "$PROD_FIXTURE_OK" = "1" ] && echo '就绪（三条 PRODUCT_* 判据真跑）' || echo '未就绪（那三条今天没测到 ⇒ 计入闸门，不等于通过）')"
log "四期收口判据自证：CLOSEOUT_FAIL=${CLOSEOUT_FAIL:-?}（0＝判据自证全绿；现网 T1–T7 另跑 four_phase_closeout_uat.sh）"
# ★ 夹具未就绪＝那三条判据整段跳过。"跳过"在这条链上不是中性读数：
#   它是本批专门要堵的"有代码无调度"（AGENTS §三 第二层），所以抬进闸门而不是只留一行 WARN。
[ "${PROD_FIXTURE_OK:-0}" != "1" ] && PW_FAIL=1
log "日志目录：$WORK"
log "=============================="
[ "${KEEP:-0}" != "1" ] && { kill $SERVER_PID $MOCK_PID $CHAIN_PID $ASSIST_PID 2>/dev/null || true; }
[ "${API_FAIL:-1}${TXN_FAIL:-1}${PW_FAIL:-1}${CLOSEOUT_FAIL:-1}" = "0000" ] || exit 1
exit 0

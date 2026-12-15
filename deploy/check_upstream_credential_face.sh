#!/usr/bin/env bash
# ============================================================================
# deploy/check_upstream_credential_face.sh — 上游凭证可用性「面」只读探针
#   （工单152 方案 §六 L3，2026-12-14）
#
# 为什么必须有它：Key 死了两天而 /api/health 一直 ok，是 12-13 事故的直接形态。
# F1/F2 让健康面多出 `llm_key_probe` 四态与 `llm_key_probe_checked_at`，本脚本把
# 这两格变成**发版后两站各跑一次**的判据；它只读，不改库、不碰服务、不解密任何凭据。
#
# 三条判据（一条都不能少）：
#   D1   `/api/health` 有 `llm_key_probe` ∈ {ok,invalid,unreachable,unknown}，
#        且 `llm_key_probe_checked_at` 距今 ≤ TTL+60s——**探针自己过期也算红**
#        （两天前的 ok 与没探过同形）。
#   D1b  库侧粗判：该 Key 为空/占位却报 ok ⇒ 红（读数与事实相反）；
#        反之库内非空而 invalid 属**合法事实**，不判红（那就是要暴露的形态）。
#        ⚠️ 不直连用快照 Key 打 /models 做等值：Key 在库里是 enc:v1 密文，
#        shell 解密等于把密钥吐到探针面（AGENTS §一·16 禁）。那条等值只在
#        UAT/临时实例做（T108），现网只认「字段+新鲜度+与库侧粗判不矛盾」。
#   D2   `/metrics` 的 `translator_adaptive_domains > 0`——必须在跑过一单真实
#        翻译后读（空闲进程 Domains=0 正常）；读不到该行按"没测到"退 2，不判绿。
#   D4   `/api/health` 有 `evals_key_probe` ∈ 同款四态，且 `evals_key_probe_checked_at`
#        新鲜（TTL+60s）——工单153：全局探针 ok 而 review_evals 评分腿 401 的分裂
#        必须在这格看见。字段缺失（EVALS_KEY_PROBE=0 关档或旧二进制）按 SKIP 退 2，
#        不判绿；只探全局的 D1 永远替代不了这一格。
#
#   D3（人工换 Key 后单独跑）：`--expect-probe=ok|invalid` 比对全局档位，
#        `--expect-evals-probe=ok|invalid` 比对评分腿档位。
#        换 Key 后等待 ≤ TTL，档位应从 invalid 翻 ok；翻不动就是换错了 Key。
#
# 退出码：0 全绿；1 有红灯；2 有 N 项没测到（不判绿，也不当作通过）。
# 用法：
#   bash deploy/check_upstream_credential_face.sh [BASE_URL]
#   bash deploy/check_upstream_credential_face.sh [BASE_URL] --expect-probe=ok
#   bash deploy/check_upstream_credential_face.sh [BASE_URL] --expect-evals-probe=ok
#   bash deploy/check_upstream_credential_face.sh --selftest
# 环境覆盖：CURL_MAX_TIME / LLM_KEY_PROBE_TTL_SEC / EVALS_KEY_PROBE_TTL_SEC /
#   SQLITE_DB / TRANSLATOR_DSN / PG_DSN（D1b 的库侧粗判，二者都不存在则 D1b 按"没测到"处理）。
# ============================================================================
set -uo pipefail

BASE="${1:-${UPSTREAM_FACE_BASE:-http://127.0.0.1:8789}}"
EXPECT=""
EXPECT_EVALS=""
SELFTEST=0
for a in "$@"; do
  case "$a" in
    --expect-probe=*) EXPECT="${a#--expect-probe=}" ;;
    --expect-evals-probe=*) EXPECT_EVALS="${a#--expect-evals-probe=}" ;;
    --selftest) SELFTEST=1 ;;
    http://*|https://*) BASE="$a" ;;
  esac
done
CURL_MAX_TIME="${CURL_MAX_TIME:-10}"
TTL="${LLM_KEY_PROBE_TTL_SEC:-300}"
EVALS_TTL="${EVALS_KEY_PROBE_TTL_SEC:-300}"
FAIL=0
SKIP=0

say() { echo "$1"; }
ok()  { say "OK|$1"; }
bad() { FAIL=$((FAIL+1)); say "BAD|$1"; }
skip(){ SKIP=$((SKIP+1)); say "SKIP|$1"; }

jget() {
  python3 -c 'import sys,json
try:
 d=json.load(sys.stdin)
 for k in sys.argv[1].split("."):
  d=d[k]
 print(d if not isinstance(d,bool) else ("true" if d else "false"))
except Exception: print("")' "$1"
}

body=""
code=""
face_curl() {
  local url="$1"; shift
  local tmp
  tmp=$(mktemp) || { code="000"; body=""; return 1; }
  code=$(curl -sS -o "$tmp" -w '%{http_code}' --max-time "$CURL_MAX_TIME" "$@" "$url" 2>/dev/null) || code="000"
  body=$(cat "$tmp" 2>/dev/null)
  rm -f "$tmp"
  [ -n "$code" ] || code="000"
}

# run_checks <base>：一次完整面检，输出 OK/BAD/SKIP 行 + RESULT 行（供 selftest 捕获）。
run_checks() {
  local base="$1"
  FAIL=0; SKIP=0
  # D4 必须在 /metrics 覆盖 body 之前从同一次 health 响应里取走，不能事后重拨。
  local probe="" checked="" evals_probe="" evals_checked=""

  # ---------- D1 字段与新鲜度 ----------
  face_curl "$base/api/health"
  if [ "$code" != "200" ]; then
    bad "D1 /api/health HTTP ${code}（不是 200）：主站不可用，探针无从谈起"
  else
    probe=$(printf '%s' "$body" | jget llm_key_probe)
    checked=$(printf '%s' "$body" | jget llm_key_probe_checked_at)
    evals_probe=$(printf '%s' "$body" | jget evals_key_probe)
    evals_checked=$(printf '%s' "$body" | jget evals_key_probe_checked_at)
  fi
  case "$probe" in
    ok|invalid|unreachable|unknown) ok "D1 llm_key_probe=$probe" ;;
    *) bad "D1 llm_key_probe 缺字段或非法档位（得 ${probe:-空}）：四态契约未接出" ;;
  esac
  if [ -z "${checked:-}" ] || [ "${checked}" = "0" ]; then
    bad "D1 llm_key_probe_checked_at=${checked:-缺字段}（0=从未探过）：健康面在说一个没探过的状态"
  else
    local now
    now=$(date +%s)
    local age=$(( now - checked ))
    local ceiling=$(( TTL + 60 ))
    if [ "$age" -le "$ceiling" ] && [ "$age" -ge -60 ]; then
      ok "D1 探针新鲜度 ${age}s ≤ ${ceiling}s"
    else
      bad "D1 探针已过期：checked_at=${checked}（${age}s 前，上限 ${ceiling}s）——陈旧的 ok 与没探过同形"
    fi
  fi

  # ---------- D1b 与库侧粗判一致（只读、不解密） ----------
  local dbval="hasdb=0"
  if [ -n "${SQLITE_DB:-}" ] && command -v sqlite3 >/dev/null 2>&1 && [ -f "${SQLITE_DB}" ]; then
    dbval=$(sqlite3 "${SQLITE_DB}" "SELECT COALESCE(value,'') FROM system_config WHERE key='online_api_key';" 2>/dev/null || echo "")
    dbval="hasdb=1;$dbval"
  elif [ -n "${TRANSLATOR_DSN:-}" ] && command -v psql >/dev/null 2>&1; then
    dbval=$(psql "$TRANSLATOR_DSN" -tAc "SELECT COALESCE(value,'') FROM system_config WHERE key='online_api_key';" 2>/dev/null || echo "")
    dbval="hasdb=1;$dbval"
  fi
  case "$dbval" in
    hasdb=1*)
      local raw="${dbval#hasdb=1;}"
      if { [ -z "$raw" ] || printf '%s' "$raw" | grep -q '\*\{3,\}'; } && [ "$probe" = "ok" ]; then
        bad "D1b 库内该 Key 为空/占位却报 ok：读数与事实相反（该查 llmsource 的 from 档位）"
      else
        ok "D1b 库侧粗判与探针档位不矛盾（库内非空+invalid 属合法事实）"
      fi
      ;;
    *) skip "D1b 无可读的库连接（SQLITE_DB/TRANSLATOR_DSN 未配），库侧粗判没测到" ;;
  esac

  # ---------- D2 域真建起来了 ----------
  face_curl "$base/metrics" -H "Authorization: Bearer ${METRICS_TOKEN:-uat-metrics-36}"
  if [ "$code" != "200" ]; then
    skip "D2 /metrics HTTP ${code}（令牌不足或路由未开），域计数没测到"
  else
    local domains
    domains=$(printf '%s\n' "$body" | awk '/^translator_adaptive_domains[[:space:]]/ {print $2; exit}')
    if [ -z "$domains" ]; then
      skip "D2 /metrics 无 translator_adaptive_domains 行，没测到（不许判绿）"
    elif [ "$domains" -gt 0 ] 2>/dev/null; then
      ok "D2 translator_adaptive_domains=$domains > 0（本进程跑过真实翻译）"
    else
      bad "D2 translator_adaptive_domains=0：跑过真实翻译后域仍为 0，AIMD 没建域"
    fi
  fi

  # ---------- D4 evals 评分腿 Key 健康面（工单153，关档 SKIP 不判绿） ----------
  if [ -z "$evals_probe" ]; then
    skip "D4 health 无 evals_key_probe（EVALS_KEY_PROBE=0 或旧二进制）：评分腿 Key 没测到"
  else
    case "$evals_probe" in
      ok|invalid|unreachable|unknown) ok "D4 evals_key_probe=$evals_probe" ;;
      *) bad "D4 evals_key_probe 非法档位（得 ${evals_probe}）：四态契约未接出" ;;
    esac
    if [ -z "$evals_checked" ] || [ "$evals_checked" = "0" ]; then
      bad "D4 evals_key_probe_checked_at=${evals_checked:-缺字段}（0=从未探过）"
    else
      local enow=$(( $(date +%s) - evals_checked ))
      local eceiling=$(( EVALS_TTL + 60 ))
      if [ "$enow" -le "$eceiling" ] && [ "$enow" -ge -60 ]; then
        ok "D4 evals 探针新鲜度 ${enow}s ≤ ${eceiling}s"
      else
        bad "D4 evals 探针已过期：checked_at=${evals_checked}（${enow}s 前，上限 ${eceiling}s）"
      fi
    fi
  fi

  # ---------- D3 换 Key 后翻档（可选，人工动作后单独跑） ----------
  if [ -n "$EXPECT_EVALS" ]; then
    case "$EXPECT_EVALS" in
      ok|invalid|unreachable|unknown)
        if [ "$evals_probe" = "$EXPECT_EVALS" ]; then
          ok "D3b evals 档位=$EXPECT_EVALS 与换 Key 后的期望一致"
        else
          bad "D3b 换 review_evals 的 Key 后期望 ${EXPECT_EVALS}，实得 ${evals_probe:-空}：换的不是评分腿在读的那把 Key"
        fi
        ;;
      *) bad "D3b --expect-evals-probe 非法值 ${EXPECT_EVALS}（只允许 ok/invalid/unreachable/unknown）" ;;
    esac
  fi
  if [ -n "$EXPECT" ]; then
    case "$EXPECT" in
      ok|invalid|unreachable|unknown)
        if [ "$probe" = "$EXPECT" ]; then
          ok "D3 探针档位=$EXPECT 与换 Key 后的期望一致"
        else
          bad "D3 换 Key 后期望 ${EXPECT}，实得 ${probe:-空}：换的不是正在被读的那把 Key（查 llmsource from 档位）"
        fi
        ;;
      *) bad "D3 --expect-probe 非法值 ${EXPECT}（只允许 ok/invalid/unreachable/unknown）" ;;
    esac
  fi

  echo "RESULT FAIL=$FAIL SKIP=$SKIP"
}

# ------------------------------------------------------------------ selftest
# 假主站三态（200/401/超时在 /api/health 上以字段形态模拟），验证判据不是空转：
#   good：字段齐、新鲜、域>0 ⇒ FAIL=0 SKIP>=0
#   stale：checked_at 很旧 ⇒ 必须 BAD（D1 新鲜度）
#   badword：probe=unknown ⇒ 必须 BAD（档位非法那支：unknown 在 D1 是合法四态，
#           这里改喂 "garbage" 才能验负向）
#   omit：不给 metrics ⇒ SKIP>0（D2 没测到不判绿）
run_selftest() {
  command -v python3 >/dev/null 2>&1 || { echo "BAD selftest 缺 python3"; echo "UPSTREAM_FACE_SELFTEST_ALL_OK=0"; return 2; }
  local tmp script pid port
  tmp=$(mktemp -d)
  port=$(python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1]);s.close()')
  script="$tmp/stub.py"
  cat >"$script" <<'PY'
import json, os, sys
from http.server import BaseHTTPRequestHandler, HTTPServer
MODE = sys.argv[2]
class H(BaseHTTPRequestHandler):
    def do_GET(self):
        now = __import__('time').time()
        if self.path.startswith('/api/health'):
            if MODE == 'stale':
                checked = int(now) - 7200
                probe = 'ok'
            elif MODE == 'badword':
                checked = int(now)
                probe = 'garbage'
            else:
                checked = int(now)
                probe = 'ok'
            d = {'llm_key_probe': probe, 'llm_key_probe_checked_at': checked}
            if MODE != 'evals-omit':
                d['evals_key_probe'] = probe
                d['evals_key_probe_checked_at'] = checked
            b = json.dumps(d).encode()
            self.send_response(200)
            self.send_header('Content-Type','application/json')
            self.end_headers(); self.wfile.write(b); return
        if self.path.startswith('/metrics'):
            if MODE == 'omit':
                self.send_response(404); self.end_headers(); return
            b = b'# HELP translator_adaptive_domains x\ntranslator_adaptive_domains 3\n'
            self.send_response(200); self.end_headers(); self.wfile.write(b); return
        self.send_response(404); self.end_headers()
    def log_message(self,*a): pass
HTTPServer(('127.0.0.1', int(sys.argv[1])), H).serve_forever()
PY
  local all=1
  for mode in good stale badword omit; do
    python3 "$script" "$port" "$mode" >/dev/null 2>&1 &
    pid=$!
    local ready=0 i
    for i in $(seq 1 20); do
      if curl -s -m 1 "http://127.0.0.1:$port/api/health" >/dev/null 2>&1; then ready=1; break; fi
      sleep 0.1
    done
    if [ "$ready" != "1" ]; then
      echo "BAD selftest $mode 假主站没起来"; all=0
    else
      local out result
      out=$(run_checks "http://127.0.0.1:$port")
      result=$(printf '%s\n' "$out" | tail -1)
      case "$mode:$result" in
        good:*'FAIL=0'*) echo "OK  selftest good：零红项";;
        stale:*'FAIL='[1-9]*) echo "OK  selftest stale：新鲜度判据抓到陈旧读数";;
        badword:*'FAIL='[1-9]*) echo "OK  selftest badword：非法档位判据抓到";;
        omit:*'SKIP='[1-9]*) echo "OK  selftest omit：域计数没测到按 SKIP 判";;
        *) echo "BAD selftest $mode 判据不如期：$result"; all=0;;
      esac
    fi
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  done
  rm -rf "$tmp"
  echo "UPSTREAM_FACE_SELFTEST_ALL_OK=$all"
  [ "$all" = 1 ]
}

if [ "$SELFTEST" = 1 ]; then
  run_selftest
  exit $?
fi

# run_checks 的最后一行是 RESULT；只跑一次，输出全部保留给读验收的人。
out=$(run_checks "$BASE")
printf '%s\n' "$out"
summary=$(printf '%s\n' "$out" | tail -1)
fail_n=$(printf '%s' "$summary" | sed -n 's/.*FAIL=\([0-9]*\).*/\1/p')
skip_n=$(printf '%s' "$summary" | sed -n 's/.*SKIP=\([0-9]*\).*/\1/p')
say "SUMMARY|$summary"
if [ "${fail_n:-0}" -gt 0 ]; then exit 1; fi
if [ "${skip_n:-0}" -gt 0 ]; then exit 2; fi
exit 0

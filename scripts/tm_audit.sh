#!/usr/bin/env bash
# ============ tm_audit.sh · 职责说明 ============
# 生产/演示库译文记忆的**只读**数字等价审计入口（★ 2026-12-07）。
#
# 判据 = translationqa.NumberPairUsable（与文档门禁及写库判据同源），
# 由 cmd/tm_audit CLI 执行；本脚本只负责导出 CSV 并转交。
#
# 用途：①清库后复扫；②长 job 终态后防回流（模型是否又把坏译法写回库）。
# 不进自动回归脚本（那是 go test 的领地，main 包没有测试）。
#
# 用法：
#   bash scripts/tm_audit.sh postgres 'postgres://user:pass@host/db?sslmode=disable'
#   bash scripts/tm_audit.sh sqlite /path/to/langcross.db
# 退出码：0 全库 BAD=0；1 有 BAD；2 参数/工具错。
set -uo pipefail

DIALECT="${1:-}"
DSN="${2:-}"
case "$DIALECT" in
  postgres|pg) CLI="psql" ;;
  sqlite)      CLI="sqlite3" ;;
  *) echo "ABORT:方言必须是 postgres|sqlite（收到 '$DIALECT'）" >&2; exit 2 ;;
esac
[ -n "$DSN" ] || { echo "ABORT:缺少 DSN" >&2; exit 2; }
command -v "$CLI" >/dev/null 2>&1 || { echo "ABORT:$CLI 不在 PATH" >&2; exit 2; }

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TMP="$(mktemp "${TMPDIR:-/tmp}/tm_audit.XXXXXX.csv")"
trap 'rm -f "$TMP"' EXIT

# 导出列序固定：id,tgt_lang,src,out,...（CLI 只依赖前 4 列）
if [ "$DIALECT" = "postgres" ] || [ "$DIALECT" = "pg" ]; then
  "$CLI" "$DSN" -v ON_ERROR_STOP=1 -q -c \
    "\copy (SELECT id,tgt_lang,src,out FROM translation_memory ORDER BY id) TO '$TMP' WITH (FORMAT csv, HEADER true)" >/dev/null || exit 2
else
  "$CLI" -header -csv "$DSN" \
    "SELECT id,tgt_lang,src,out FROM translation_memory ORDER BY id" > "$TMP" || exit 2
fi

cd "$REPO/backend-go" || exit 2
go run ./cmd/tm_audit "$TMP"

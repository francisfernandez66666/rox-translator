#!/usr/bin/env bash
# ============ tm_purge.sh · 职责说明 ============
# 译文记忆（translation_memory）人工清库的**唯一合法入口**（★ 2026-12-07）。
#
# 为什么必须有这个脚本：清库只 DELETE 库表不够——进程内 LRU（缓存 A）无 TTL，
# 不 bump tm_epoch 的话，各实例仍会命中旧译文，清洗完全空转（工单 138 实证：
# job119/job120 都是 hits_a=268 / hits_b=0 / misses=0）。
#
# 顺序铁律：**先 bump epoch，再 DELETE**。反了的话，某实例在 DELETE 与 bump 之间
# 读到新库（无该段）却仍是旧指纹，会把空结果回填进 A 层＝另一种污染。
#
# epoch 必须 UPSERT：演示库现读 system_config 里没有 tm_epoch 行，纯 UPDATE 影响
# 0 行会静默失败（★ 第四轮复核抓出的致命项）。
#
# 双方言（AGENTS §一·4）：PG 用 ON CONFLICT；SQLite 用同语义的 INSERT OR REPLACE
# 读现值再 +1，避免直接覆盖成 1。
#
# 用法：
#   bash scripts/tm_purge.sh postgres 'postgres://user:pass@host/db?sslmode=disable' [tgt_lang|all] [row_id]
#   bash scripts/tm_purge.sh sqlite /path/to/langcross.db [tgt_lang|all] [row_id]
# 第四参 row_id（可选，32 位十六进制）＝**定点清一行**（如某条与 FID-05 对照表冲突的历史
# 译文）。它和整语种清库走完全同一条路：先 UPSERT bump epoch，再 DELETE；裸 DELETE 仍只许
# 出现在本脚本。先备份该行再执行——这里没有 undo。
# 退出码：0 成功；2 参数/方言错；3 SQL 失败。
set -uo pipefail

DIALECT="${1:-}"
DSN="${2:-}"
LANG="${3:-all}"
ROW_ID="${4:-}"
if [ -n "$ROW_ID" ]; then
  if [ "${#ROW_ID}" -ne 32 ]; then
    echo "ABORT:row_id 必须是 32 位十六进制（实得 ${#ROW_ID} 位）" >&2; exit 2
  fi
  case "$ROW_ID" in
    *[!0-9a-fA-F]*) echo "ABORT:row_id 含非十六进制字符" >&2; exit 2 ;;
  esac
fi

case "$DIALECT" in
  postgres|pg) CLI="psql";;
  sqlite)      CLI="sqlite3";;
  *) echo "ABORT:方言必须是 postgres|sqlite（收到 '$DIALECT'）" >&2; exit 2;;
esac
[ -n "$DSN" ] || { echo "ABORT:缺少 DSN" >&2; exit 2; }
command -v "$CLI" >/dev/null 2>&1 || { echo "ABORT:$CLI 不在 PATH" >&2; exit 2; }

bump_epoch() {
  # ★ 2026-12-09 现网复验：必须用**旧值** system_config.value +1；写成 EXCLUDED.value
  #   只是把新插入的 '1' 加一，第二次清库 epoch 恒停 2 ⇒ A 层缓存完全不失效（静默空转）。
  if [ "$DIALECT" = "postgres" ] || [ "$DIALECT" = "pg" ]; then
    "$CLI" "$DSN" -v ON_ERROR_STOP=1 -q -c "
      INSERT INTO system_config(key, value) VALUES('tm_epoch','1')
      ON CONFLICT(key) DO UPDATE SET value = CAST(COALESCE(NULLIF(system_config.value,''),'0') AS BIGINT)+1
    " >/dev/null
  else
    # SQLite：key 是 TEXT PRIMARY KEY，用 INSERT ... ON CONFLICT 同语义（3.24+ 支持）。
    "$CLI" "$DSN" "
      INSERT INTO system_config(key, value) VALUES('tm_epoch','1')
      ON CONFLICT(key) DO UPDATE SET value = CAST(COALESCE(NULLIF(system_config.value,''),'0') AS INTEGER)+1;
    " >/dev/null
  fi
}

purge_rows() {
  if [ -n "$ROW_ID" ]; then
    # 定点清一行：id 是 hex 主键，已在上游做过 32 位 hex 校验，不接任何外部字符串。
    WHERE=" WHERE id='$ROW_ID'"
    if [ "$LANG" != "all" ]; then
      WHERE="$WHERE AND tgt_lang='$LANG'"
    fi
  elif [ "$LANG" = "bad_newline" ]; then
    # ★ 2026-12-10 批量清历史债（用户拍板）：段级译文含换行的行全部清掉。
    # 判据与 engine.tmWriteUsable 的「含 \r\n 一律拒写」同源——旧写回无判据时代
    # 留下的串台/多行产物（工单 147 形态），命中即污染。tgt_lang 不受 LANG 限制。
    if [ "$DIALECT" = "postgres" ] || [ "$DIALECT" = "pg" ]; then
      WHERE=" WHERE strpos(out, chr(10)) > 0 OR strpos(out, chr(13)) > 0"
    else
      WHERE=" WHERE instr(out, char(10)) > 0 OR instr(out, char(13)) > 0"
    fi
  elif [ "$LANG" = "all" ]; then
    WHERE=""
  else
    WHERE=" WHERE tgt_lang='$LANG'"
  fi
  if [ "$DIALECT" = "postgres" ] || [ "$DIALECT" = "pg" ]; then
    "$CLI" "$DSN" -v ON_ERROR_STOP=1 -q -c "DELETE FROM translation_memory$WHERE" >/dev/null
  else
    "$CLI" "$DSN" "DELETE FROM translation_memory$WHERE;" >/dev/null
  fi
}

echo "tm_purge: dialect=$DIALECT lang=$LANG —— bump epoch first"
bump_epoch || { echo "ABORT:bump epoch 失败，未删任何记忆" >&2; exit 3; }
echo "tm_purge: epoch bumped, deleting rows"
purge_rows || { echo "ABORT:DELETE 失败（epoch 已 bump，各实例会清缓存）" >&2; exit 3; }
echo "TM_PURGE_OK=1"

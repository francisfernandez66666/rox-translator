#!/usr/bin/env bash
# ============================================================================
# scripts/seed_he_terms_20261129.sh — 希伯来语锁定术语投放（2026-11-29 批 S6）
#
# 事实源：backend-go/internal/engine/testdata/he_terms_20261129.tsv
#         （与 backend-go/internal/gate/hebrew_terms.go 的 HebrewTermRules() 逐条等值，
#           由 internal/engine/he_terms_data_gate_test.go 机械锁住；改一侧不同步即红）
#
# 做什么：把 TSV 的 17 条 zh→he 锁定译法写进**企业包**（默认 tid=1 / pkg=1 / module=brand /
#         layer=1），并按 Store.SaveEntry 的同一语义双写 tm_segments（priority=1、host=tid、
#         zh_hash=md5(源词)）。kb_entries 走「不存在则插、存在则改正」两段式：
#         只插不改的写法会让历史上已经写错的 target_text 永久留在库里（KB 硬闸照旧喂错译）。
#
# 用法（在部署机上跑，或 ssh 过去跑）：
#   bash scripts/seed_he_terms_20261129.sh                    # 默认干跑：只打印计划与库内现状
#   DB_DSN='postgres://...' bash scripts/seed_he_terms_20261129.sh --apply
#   bash scripts/seed_he_terms_20261129.sh --apply --tenant 1 --package 1
#
# 口径：
#   · 默认**不写库**；只有显式 --apply 才动库（与 assist_kb_sync.py 的干跑纪律一致）。
#   · 只写 zh→he 一个方向；不删、不改其它租户/包/语种的行（撤除口径见文件尾注释）。
#   · 仅支持 PostgreSQL（生产方言）。sqlite 下 md5() 不存在，跳过 tm_segments 会让
#     「硬闸生效、检索层没生效」变成静默半套——所以这里直接拒绝，不做"半套也跑"。
#   · 幂等：重复跑不产生第二行（kb_entries 唯一键 + tm_segments 三元唯一键）。
# ============================================================================
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TSV="${TSV:-$ROOT/backend-go/internal/engine/testdata/he_terms_20261129.tsv}"

TENANT_ID="${TENANT_ID:-1}"
PACKAGE_ID="${PACKAGE_ID:-1}"
MODULE="${MODULE:-brand}"
APPLY=0

while [ $# -gt 0 ]; do
  case "$1" in
    --apply)   APPLY=1; shift ;;
    --tenant)  TENANT_ID="${2:?--tenant 需要数值}"; shift 2 ;;
    --package) PACKAGE_ID="${2:?--package 需要数值}"; shift 2 ;;
    -h|--help)
      sed -n '2,30p' "${BASH_SOURCE[0]}"; exit 0 ;;
    *) echo "未知参数：${1}（支持 --apply/--tenant/--package）" >&2; exit 2 ;;
  esac
done

[ -f "$TSV" ] || { echo "FATAL|读不到事实源 ${TSV}" >&2; exit 2; }

# 解析 TSV：跳过 # 注释与空行；列数必须恰好 2（多一个 TAB 会让译法被截断而脚本照样写库）。
PAIRS=()
while IFS= read -r line || [ -n "$line" ]; do
  line="${line%$'\r'}"
  case "$line" in ''|'#'*) continue ;; esac
  src="${line%%$'\t'*}"
  dst="${line#*$'\t'}"
  if [ "$src" = "$line" ] || [ -z "$src" ] || [ -z "$dst" ]; then
    echo "FATAL|TSV 行列数不是 2：${line}" >&2; exit 2
  fi
  PAIRS+=("${src}"$'\t'"${dst}")
done < "$TSV"

N="${#PAIRS[@]}"
if [ "$N" -lt 16 ]; then
  echo "FATAL|事实源只有 ${N} 条（少于 DOCX 表 1 的 16 条，闸门已失明）" >&2; exit 2
fi
echo "PLAN|terms=${N} tenant=${TENANT_ID} package=${PACKAGE_ID} module=${MODULE} apply=${APPLY}"

if [ "$APPLY" != "1" ]; then
  echo "DRY|不写库。前 3 条预览："
  for i in 0 1 2; do
    [ "$i" -lt "$N" ] || break
    printf 'DRY|  %s\n' "${PAIRS[$i]}"
  done
  echo "DRY|确认无误后加 --apply 才写库。"
  exit 0
fi

if [ "${DB_DRIVER:-postgres}" != "postgres" ]; then
  echo "FATAL|本脚本只支持 PostgreSQL（生产方言）；sqlite 下没有 md5()，跳过 tm_segments 会变成静默半套" >&2
  exit 2
fi
: "${DB_DSN:?--apply 需要 DB_DSN（psql 连接串）}"

TS="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
SQL="$(mktemp "${TMPDIR:-/tmp}/he_terms_XXXXXX.sql")"
trap 'rm -f "$SQL"' EXIT

{
  echo '\set ON_ERROR_STOP on'
  echo 'BEGIN;'
  for pair in "${PAIRS[@]}"; do
    src="${pair%%$'\t'*}"
    dst="${pair#*$'\t'}"
    # 美元引用（$he$…$he$）避免 " 与 ' 的转义：数据里出现 ASCII 引号（אירופה וארה"ב）时
    # 单引号拼串必须自己转义，漏一处就是语法错或写坏值。
    cat <<SQL
INSERT INTO kb_entries (tenant_id,package_id,layer,source_lang,source_text,target_lang,target_text,module,created_at,updated_at)
SELECT ${TENANT_ID},${PACKAGE_ID},1,'zh',\$he\$${src}\$he\$,'he',\$he\$${dst}\$he\$,'${MODULE}',\$he\$${TS}\$he\$,\$he\$${TS}\$he\$
WHERE NOT EXISTS (SELECT 1 FROM kb_entries WHERE tenant_id=${TENANT_ID} AND package_id=${PACKAGE_ID} AND source_lang='zh' AND source_text=\$he\$${src}\$he\$ AND target_lang='he');
UPDATE kb_entries SET target_text=\$he\$${dst}\$he\$, module='${MODULE}', layer=1, updated_at=\$he\$${TS}\$he\$
WHERE tenant_id=${TENANT_ID} AND package_id=${PACKAGE_ID} AND source_lang='zh' AND source_text=\$he\$${src}\$he\$ AND target_lang='he';
INSERT INTO tm_segments (zh_hash, zh, tenant_id, priority, pack_id, he, module, updated_at)
VALUES (md5(\$he\$${src}\$he\$), \$he\$${src}\$he\$, ${TENANT_ID}, 1, ${PACKAGE_ID}, \$he\$${dst}\$he\$, '${MODULE}', \$he\$${TS}\$he\$)
ON CONFLICT(zh_hash, tenant_id, pack_id) DO UPDATE SET he=EXCLUDED.he, priority=EXCLUDED.priority, module=EXCLUDED.module, updated_at=EXCLUDED.updated_at;
SQL
  done
  echo 'COMMIT;'
} > "$SQL"

psql "$DB_DSN" -q -f "$SQL"

# 逐条回验：必须恰好 1 行、且 target_text 与事实源逐字等值。
# 只数 count(*)=17 会把"17 行里有一条还是旧译法"判成成功（少一条/错一条都算没投放）。
BAD=0
for pair in "${PAIRS[@]}"; do
  src="${pair%%$'\t'*}"
  dst="${pair#*$'\t'}"
  got="$(psql "$DB_DSN" -q -Atc "SELECT count(*) FROM kb_entries WHERE tenant_id=${TENANT_ID} AND package_id=${PACKAGE_ID} AND source_lang='zh' AND source_text=\$he\$${src}\$he\$ AND target_lang='he' AND target_text=\$he\$${dst}\$he\$")"
  if [ "$got" != "1" ]; then
    echo "BAD|${src} → ${dst} 回验 count=${got}（应为 1）" >&2
    BAD=$((BAD + 1))
  fi
done
if [ "$BAD" -ne 0 ]; then
  echo "HE_TERMS_FAIL|${BAD} 条回验不通过（库侧与事实源不一致）" >&2
  exit 1
fi

TMN="$(psql "$DB_DSN" -q -Atc "SELECT count(*) FROM tm_segments WHERE tenant_id=${TENANT_ID} AND pack_id=${PACKAGE_ID} AND module='${MODULE}' AND he IS NOT NULL AND he <> ''")"
echo "HE_TERMS_OK=${N}|tm_rows=${TMN}"
echo "NOTE|撤除口径（需用户明令才执行）：DELETE FROM kb_entries WHERE tenant_id=${TENANT_ID} AND package_id=${PACKAGE_ID} AND module='${MODULE}' AND target_lang='he' AND source_lang='zh' AND source_text IN (...17 词...); 并同步清 tm_segments 对应行。"

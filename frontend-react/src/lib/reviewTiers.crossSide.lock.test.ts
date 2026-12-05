// ============================================================================
// src/lib/reviewTiers.crossSide.lock.test.ts — 复核腿三档区间的**前后端跨侧等值**静态锁
// （★ 2026-12-04「全量译出与复核腿存活」批 D6／R1；node 环境，理由见下）
//
// 这条锁问的只有一件事：`src/lib/reviewTiers.ts` 里那份区间（1~10 / 1~3600 / 5~20）与
// `backend-go/internal/api/review_config.go` 的 `reviewCfgFields` 的 lo/hi 是否**逐字相等**。
//
// 为什么值得单独一道机械锁：区间在这条链上是**判据**而不是文案。
//   前端拿它做保存前的预拦，后端拿它做写入侧拒收，读侧另有 engine 的钳位。三份迟早漂；漂了的表现两侧都"看起来对"——
//   前端 1~9、后端 1~10 ⇒ 运营填 10 被前端拦下，以为产品不支持；
//   前端 1~10、后端 1~20 ⇒ 填 15 被后端 400，读到一句天书。两边都以为是对方错了，而没有第三条腿会红。
//
// 三条判据取向（本仓对闸门的一贯要求）：
//   ① 读不到源文件 / 解析不到 3 行 ⇒ 判红（锚点漂了与"两侧完全一致"在计数上长得一样，前者更坏）；
//   ② 反证走真变异：把同一把判据函数喂一份改成 1~9 的前端区间副本，必须在**那一条**上报不等；
//   ③ 只变异一条（两条一起变就退化成"整体相不相等"）。
//
// ⚠️ node 环境：要用 `readFileSync` 读源文件；jsdom 下 `import.meta.url` 不是 `file:`。
//   一律用 **cwd 相对路径**（vitest 的 cwd 就是 frontend-react）。
//
// 运行：npx vitest run src/lib/reviewTiers.crossSide.lock.test.ts
// ============================================================================
// @vitest-environment node
import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import {
  REVIEW_TIER_FIELDS,
  REVIEW_TIER_RANGES,
  REVIEW_TIER_CONFIG_KEYS,
  REVIEW_TIER_DEFAULTS,
  type ReviewTierField,
} from './reviewTiers'

// BACKEND_FILE 是 cwd 相对路径：vitest 根＝frontend-react，故 ../backend-go 就是同级后端。
const BACKEND_FILE = '../backend-go/internal/api/review_config.go'

// BackendRow 后端白名单里一条档位声明解析出来的四件事：json 字段名／配置键／代码缺省／写入侧区间。
interface BackendRow { field: string; key: string; def: number; lo: number; hi: number }

// readBackend 解析 reviewCfgFields 的逐条声明。
// 形状（现役，改动它必须同步这里）：{"fail_streak", "review_fail_streak", 3, 1, 10},
// 列序＝ jsonField, 配置键, def, lo, hi —— 与后端 reviewCfgField 结构体字段序一致。
function readBackend(): BackendRow[] {
  let src: string
  try {
    src = readFileSync(BACKEND_FILE, 'utf8')
  } catch (e) {
    throw new Error(`读不到后端档位源文件 ${BACKEND_FILE}：${(e as Error).message}（锚漂了 ⇒ 本条锁失明，判红）`)
  }
  const rows: BackendRow[] = []
  for (const line of src.split('\n')) {
    const m = line.match(/\{"([a-z_]+)",\s*"([a-z_]+)",\s*(\d+),\s*(\d+),\s*(\d+)\},/)
    if (m && m[2].startsWith('review_')) {
      rows.push({ field: m[1], key: m[2], def: Number(m[3]), lo: Number(m[4]), hi: Number(m[5]) })
    }
  }
  if (rows.length !== REVIEW_TIER_FIELDS.length) {
    throw new Error(
      `后端 reviewCfgFields 解析到 ${rows.length} 条档位（前端有 ${REVIEW_TIER_FIELDS.length} 条）`
      + `⇒ 锚漂了或两侧数量已不等，本条锁失明，判红（读不到不等于一致）`,
    )
  }
  return rows
}

// diffRanges 是**唯一**的比对判据函数：反证与正证必须共用它。
function diffRanges(
  backend: BackendRow[],
  ranges: Record<ReviewTierField, [number, number]>,
  configKeys: Record<ReviewTierField, string>,
  defaults: Record<ReviewTierField, number>,
): string[] {
  const out: string[] = []
  for (const b of backend) {
    const k = b.field as ReviewTierField
    const front = ranges[k]
    if (!front) { out.push(`前端区间表里没有档位 ${b.field} ⇒ 两侧不同源`); continue }
    if (front[0] !== b.lo || front[1] !== b.hi) {
      out.push(`档位 ${b.field}：前端 ${front[0]}~${front[1]} ≠ 后端 ${b.lo}~${b.hi}`)
    }
    if (configKeys[k] !== b.key) out.push(`档位 ${b.field}：前端配置键 ${configKeys[k]} ≠ 后端 ${b.key}`)
    if (defaults[k] !== b.def) out.push(`档位 ${b.field}：前端缺省 ${defaults[k]} ≠ 后端 ${b.def}`)
  }
  return out
}

describe('复核腿三档区间：前后端跨侧等值（2026-12-04 D6）', () => {
  const backend = readBackend()

  it('X1 前端 REVIEW_TIER_RANGES 逐字等于后端 reviewCfgFields 的 lo/hi（含配置键与缺省）', () => {
    const diffs = diffRanges(backend, REVIEW_TIER_RANGES, REVIEW_TIER_CONFIG_KEYS, REVIEW_TIER_DEFAULTS)
    expect(diffs, '前后端复核档位判据已漂开：\n' + diffs.join('\n')).toEqual([])
  })

  it('X2 区间与缺省绝对值钉死（两侧同时改错时 X1 仍绿，这一条抓的是"改成另一对"）', () => {
    expect(REVIEW_TIER_RANGES).toEqual({ fail_streak: [1, 10], backoff_sec: [1, 3600], batch_max: [5, 20] })
    expect(REVIEW_TIER_DEFAULTS).toEqual({ fail_streak: 3, backoff_sec: 300, batch_max: 15 })
  })

  it('X3 反证（射程自证）：把**其中一条**前端区间改成 1~9，同一把判据必须在**那一条**上报不等', () => {
    const mutated: Record<ReviewTierField, [number, number]> = { ...REVIEW_TIER_RANGES, fail_streak: [1, 9] }
    const diffs = diffRanges(backend, mutated, REVIEW_TIER_CONFIG_KEYS, REVIEW_TIER_DEFAULTS)
    expect(diffs.length, '把 fail_streak 改成 1~9 竟判等 ⇒ X1 的比对是摆设').toBeGreaterThan(0)
    expect(diffs.join('\n')).toContain('fail_streak')
    // 逐条对照：另一档没动，不等读数里不许出现它们（证明比较是逐条做的）
    expect(diffs.some((d) => d.includes('backoff_sec') || d.includes('batch_max')),
      '未改动的档位也被判不等 ⇒ 比对取错了行').toBe(false)
    // 反向对照：喂真实区间必须零差
    expect(diffRanges(backend, REVIEW_TIER_RANGES, REVIEW_TIER_CONFIG_KEYS, REVIEW_TIER_DEFAULTS)).toEqual([])
  })

  it('X4 前端字段清单与后端声明顺序等值（顺序＝表单展示顺序，也是"三项一次交齐"的判据来源）', () => {
    expect(backend.map((b) => b.field)).toEqual([...REVIEW_TIER_FIELDS])
  })

  it('X5 这三档**没有 0 档语义**：两侧下界都必须 ≥1（0＝立刻重试/永不再试两种含义打架）', () => {
    for (const b of backend) {
      expect(b.lo, `后端档位 ${b.field} 下界成了 ${b.lo} ⇒ 0 档被放开，这条链的语义就反了`).toBeGreaterThanOrEqual(1)
    }
    for (const k of REVIEW_TIER_FIELDS) {
      expect(REVIEW_TIER_RANGES[k][0]).toBeGreaterThanOrEqual(1)
    }
  })
})

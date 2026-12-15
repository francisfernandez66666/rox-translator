// ============================================================================
// src/lib/stageQuotaTiers.crossSide.lock.test.ts — 阶段档配额（rpm/tpm）的
// **前后端跨侧等值锁** ＋ 「回填→保存不丢字段」行为锁（★ 2026-12-14 工单152 B2/B4）。
//
// 钉住的历史缺陷（现网形态，方案 §B）：
//   `stage_models` 里 rpm/tpm 全为空；就算运营想办法写进库，`ModelsP.tsx` 的
//   `loadStages` / `saveStages` 对候选行是**手写字段白名单逐条重建**，打开面板按一次
//   保存就把这两个字段静默抹掉。于是复核腿只能吃 `adaptiveReviewDefaultRPM=50`
//   的兜底配额、在 429 之前从不限速——两条链都"看起来正常"，没有第三条腿会红。
//
// 这条锁问四件事（缺一条就是摆设）：
//   ① 后端 `config.StageModel` 与 `config.StageCandidate` 的 json tag 都必须含 `rpm`/`tpm`
//      （后端结构体是落库/出栈的唯一形状；改名或删字段，前端怎么传都存不进去）；
//   ② 前端 `ModelsP.tsx` 里**每一处**候选行重建（`map(... => ({ provider: … })`）都必须
//      同时带上 `rpm:`/`tpm:`；一处漏写就是又一次"打开面板→保存→配额消失"；
//   ③ 主档回填行与保存载荷行也必须带这两个键（主档优先于候选生效，见 B3）；
//   ④ **行为腿**：用 `rpm:60, tpm:90000` 的候选回填→点保存，断言上送体仍带这两个键。
//      静态形状锁只能证明"源码里写了"，行为腿才证明"真的送到接口了"（AGENTS §三
//      「判据级断言代替不了守卫级」）。
//
// 判据取向（本仓对闸门的一贯要求）：
//   · 读不到源文件 / 解析不到两处结构体 / 候选重建少于 2 处 ⇒ **判红**，不当成"没问题"。
//     锚点漂了与"两侧完全一致"在 grep 计数上长得一模一样，前者更坏。
//   · 负向扫描先剥整行注释：说明注释里会写出旧缺陷的形状（本文件自己就在描述它），
//     不剥注释就是"注释冒充实现"，会把一段记录读成一处缺陷。
//
// ⚠️ 本文件放 jsdom 环境跑行为腿；静态腿用 `process.cwd()` 相对路径读源文件，
//   刻意不用 `import.meta.url`（jsdom 下它不是 `file:`，与其余静态锁同坑）。
//
// 运行：npx vitest run src/lib/stageQuotaTiers.crossSide.lock.test.ts
// ============================================================================
// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { readFileSync } from 'node:fs'
import { render, screen, cleanup, fireEvent, waitFor } from '@testing-library/react'
// 本文件是 `.ts`（跨侧锁统一命名），不能写 JSX ⇒ 用 createElement 渲染面板。
import { createElement } from 'react'

// 三个源文件都是 **cwd 相对**路径（vitest 根目录＝frontend-react）。
const CONFIG_FILE = '../backend-go/internal/config/config.go'
const ADMIN_MODELS_FILE = '../backend-go/internal/api/admin_models.go'
const PANEL_FILE = 'src/components/admin/ModelsP.tsx'

// readSource 统一读源文件：读不到即抛（判红而不是跳过——
// "读不到"与"两侧一致"在计数上同形，跳过等于给闸门失明发绿灯）。
function readSource(p: string, what: string): string {
  try {
    return readFileSync(p, 'utf8')
  } catch (e) {
    throw new Error(`读不到${what}源文件 ${p}：${(e as Error).message}（锚漂了 ⇒ 本条锁失明，判红）`)
  }
}

// stripLineComments 剥整行 `//` 注释（只剥整行，不碰行尾字符串里的 `//`——
// URL 字面量 `https://` 与正则都会被行尾剥离切坏，本仓其它锁踩过同一坑）。
function stripLineComments(src: string): string {
  return src
    .split('\n')
    .filter((l) => !l.trim().startsWith('//'))
    .join('\n')
}

// structJSONTags 解析 `type <name> struct { … }` 块里声明的 json tag 集合。
// 解析不到结构体本身即抛——那说明后端把这个类型改名/搬走了，判据要人重接，不许静默空集。
function structJSONTags(src: string, name: string): Set<string> {
  const m = src.match(new RegExp(`type\\s+${name}\\s+struct\\s*\\{([\\s\\S]*?)\\n\\}`))
  if (!m) throw new Error(`后端找不到 type ${name} struct ⇒ 锚漂了、本条锁失明，判红`)
  const out = new Set<string>()
  for (const tag of m[1].matchAll(/json:"([^",]+)/g)) out.add(tag[1])
  return out
}

// candidateRebuilds 取出所有「候选行逐字段重建」块（形状：`map((x: Any) => ({ … }))`）。
// 只认这一种形状是有意的：白名单重建正是本缺陷的载体；直接透传（`rest.candidates`）
// 不经过逐字段列举，不存在"漏一个键"的形态。
function candidateRebuilds(src: string): string[] {
  const code = stripLineComments(src)
  const out: string[] = []
  const re = /map\(\((x|c):\s*Any\)\s*=>\s*\(\{([\s\S]*?)\}\)\)/g
  for (const m of code.matchAll(re)) out.push(m[2])
  return out
}

describe('阶段档配额 rpm/tpm：后端结构体 ⇔ 前端面板 跨侧等值（B2/B4）', () => {
  it('X1 后端两个阶段结构体的 json tag 都含 rpm/tpm（落库与出栈的唯一形状）', () => {
    const src = readSource(CONFIG_FILE, '后端阶段模型')
    for (const name of ['StageModel', 'StageCandidate']) {
      const tags = structJSONTags(src, name)
      expect(tags.has('rpm'), `${name} 的 json tag 里没有 rpm ⇒ 前端传了也存不进/读不回`).toBe(true)
      expect(tags.has('tpm'), `${name} 的 json tag 里没有 tpm ⇒ 前端传了也存不进/读不回`).toBe(true)
    }
  })

  it('X2 前端每一处候选行重建都必须带 rpm/tpm（负向：漏一处＝一次"保存即抹掉"）', () => {
    const src = readSource(PANEL_FILE, '模型面板')
    const rebuilds = candidateRebuilds(src)
    // 射程自证：回填（loadStages）与保存（saveStages）两处重建必须在位。
    // 少于 2 处说明解析锚漂了（或有人把候选行改成了别的形状），此时空数组会让下面全绿＝锁失明。
    expect(rebuilds.length, '候选行重建解析到 ' + rebuilds.length + ' 处（应 ≥2）⇒ 锚漂了，本条锁失明，判红')
      .toBeGreaterThanOrEqual(2)
    const missing = rebuilds
      .map((body, i) => ({ body, i }))
      .filter(({ body }) => /provider\s*:/.test(body) && (!/\brpm\s*:/.test(body) || !/\btpm\s*:/.test(body)))
    expect(missing.map((m) => `第 ${m.i + 1} 处：${m.body.replace(/\s+/g, ' ').slice(0, 80)}…`),
      '候选行重建缺少 rpm/tpm ⇒ 打开面板按保存就会把库里的配额抹掉（现网缺陷的最小形态）').toEqual([])
  })

  it('X3 主档回填与保存载荷都必须带 rpm/tpm（B3：主档优先于候选生效）', () => {
    const code = stripLineComments(readSource(PANEL_FILE, '模型面板'))
    // 回填：nf[c.key] = { … rpm: num(s.rpm ?? 0), tpm: num(s.tpm ?? 0), … }
    expect(code, '主档回填行没有 rpm/tpm ⇒ 打开面板显示 0，再保存就把库里的值写成 0')
      .toMatch(/nf\[c\.key\]\s*=\s*\{[^}]*rpm:\s*num\(s\.rpm[^}]*tpm:\s*num\(s\.tpm/)
    // 保存：payload[c.key] = { … rpm: quotaNum(rest.rpm), tpm: quotaNum(rest.tpm), … }
    // 2026-12-14：改走 quotaNum（空串/脏值/负数折回 0＝未声明），不再裸 Number——
    // 否则库里存过的负数脏值会被原样送回后端、整批 400。
    expect(code, '主档保存载荷没有 rpm/tpm ⇒ 运营在卡面填的配额送不到后端')
      .toMatch(/payload\[c\.key\]\s*=\s*\{[^}]*rpm:\s*quotaNum\(rest\.rpm\)[^}]*tpm:\s*quotaNum\(rest\.tpm\)/)
  })

  it('X4 0 是真实档位（未声明），前端输入框不得把下限抬到 1（B4：0 非脏值）', () => {
    const code = stripLineComments(readSource(PANEL_FILE, '模型面板'))
    // 主档与候选的 rpm/tpm 输入都带 min={0}；只要有一个写成 min={1}，
    // "未声明"这一档就从运营手里被拿走了（而读数上完全看不出来）。
    const rpmInputs = Array.from(code.matchAll(/type="number"[^>]*min=\{(\d+)\}[^>]*value=\{quotaVal\([^)]*rpm/g))
    const tpmInputs = Array.from(code.matchAll(/type="number"[^>]*min=\{(\d+)\}[^>]*value=\{quotaVal\([^)]*tpm/g))
    expect(rpmInputs.length, 'rpm 数字输入解析不到（主档 + 候选各一）⇒ 锚漂了，本条锁失明，判红').toBeGreaterThanOrEqual(2)
    expect(tpmInputs.length, 'tpm 数字输入解析不到（主档 + 候选各一）⇒ 锚漂了，本条锁失明，判红').toBeGreaterThanOrEqual(2)
    for (const inp of [...rpmInputs, ...tpmInputs]) {
      expect(Number(inp[1]), 'rpm/tpm 输入框下限不是 0 ⇒ "未声明"这一档在界面上按不下去').toBe(0)
    }
    // ★ 2026-12-14 用户令：rpm/tpm 是**选填**。显示值必须走 quotaVal（0 显示空串），
    // 写成 num(...) 会让每格都摆着 0、看起来必须填一个数；占位文案必须点明"留空=未声明"。
    const optionalInputs = Array.from(code.matchAll(/value=\{quotaVal\([^)]*?(?:rpm|tpm)/g))
    expect(optionalInputs.length, 'rpm/tpm 输入没走 quotaVal（0 应显示空串＝选填）⇒ 判据/实现失配，判红')
      .toBeGreaterThanOrEqual(4)
    expect(code, 'rpm/tpm 输入缺少「留空=未声明」占位提示（quotaPlaceholder）').toMatch(/quotaPlaceholder/)
  })

  it('X5 写侧校验边界与方案一致（0–100000 / 0–10000000，越界整批不收）', () => {
    const code = stripLineComments(readSource(ADMIN_MODELS_FILE, '阶段保存校验'))
    // 两侧边界必须同一个数：前端输入没有 max（原生 max 只拦表单提交，不拦 JS 赋值），
    // 真正的判据在后端。这里只钉"上界没被顺手改小"，0 下限由 `< 0` 统一拒负。
    expect(code, '主档 rpm 上界不再是 100000 ⇒ 与方案 B4 的边界漂开')
      .toMatch(/sm\.RPM\s*<\s*0\s*\|\|\s*sm\.RPM\s*>\s*100000/)
    expect(code, '主档 tpm 上界不再是 10000000 ⇒ 与方案 B4 的边界漂开')
      .toMatch(/sm\.TPM\s*<\s*0\s*\|\|\s*sm\.TPM\s*>\s*10000000/)
  })
})

// ---------------------------------------------------------------------------
// 行为腿：回填 → 保存，上送体必须仍带 rpm/tpm。
// 这是现网缺陷（打开面板按一次保存就抹掉）的最小复现；静态锁只证明源码写了键，
// 这里证明它们真的经过了 state → payload 这条路。
// ---------------------------------------------------------------------------
const mocks = vi.hoisted(() => ({
  stageModels: vi.fn(),
  stageModelsSave: vi.fn(),
}))

// 只替换阶段这组的两个接口（整模块打空会波及无关导出，照 MailTplP 的先例）。
vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    stageModels: mocks.stageModels,
    stageModelsSave: mocks.stageModelsSave,
  }
})

vi.mock('@/lib/toastBus', () => ({
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
  toastWarn: vi.fn(),
}))

vi.mock('@/stores/admin', () => ({
  useAdmin: () => ({ isSuper: true, activeTenantId: 0, myLevel: 4, tenants: [], switchTenant: () => {} }),
  useAdminStore: { getState: () => ({ gotoPanel: () => {} }), setState: () => {} },
}))

// ModelsP 是具名导出（其余面板多为 default）——按实际导出形态引入。
import { ModelsP } from '@/components/admin/ModelsP'

describe('阶段档配额 rpm/tpm：回填→保存不丢字段（现网缺陷最小复现）', () => {
  beforeEach(() => {
    mocks.stageModels.mockResolvedValue({
      success: true,
      stages: {
        // 只给 review 一张卡配数据（其它卡空着＝未配置，不影响本判据）
        review: {
          provider: 'primary', api_base: 'https://p.example/v1', model: 'model-p', weight: 10,
          rpm: 60, tpm: 90000,
          candidates: [
            {
              provider: 'backup', api_base: 'https://b.example/v1', api_key: 'sk-****',
              model: 'model-b', weight: 5, rpm: 60, tpm: 90000,
            },
          ],
        },
      },
    })
    mocks.stageModelsSave.mockResolvedValue({ success: true })
  })
  afterEach(() => { cleanup(); vi.clearAllMocks() })

  it('B1 候选与主档的 rpm/tpm 原样进入保存载荷（不许被白名单抹掉）', async () => {
    render(createElement(ModelsP))
    // 等阶段配置回填完成：面板出现「保存分阶段模型」按钮且 review 卡的主模型名已就位。
    const saveBtn = await screen.findByText('保存分阶段模型')
    await waitFor(() => expect(document.querySelector('input[value="model-p"]')).toBeTruthy())

    fireEvent.click(saveBtn)
    await waitFor(() => expect(mocks.stageModelsSave).toHaveBeenCalled())

    const payload = mocks.stageModelsSave.mock.calls[0][0] as Record<string, any>
    expect(payload.review, '保存载荷里没有 review 阶段 ⇒ 回填/保存键名漂了').toBeTruthy()
    // 主档：60 / 90000（B3：主档才是本档口径）
    expect(payload.review.rpm, '主档 rpm 在保存载荷里丢了 ⇒ 运营填的配额不生效').toBe(60)
    expect(payload.review.tpm, '主档 tpm 在保存载荷里丢了 ⇒ 运营填的配额不生效').toBe(90000)
    // 候选：同值（B2：候选行也要能声明真实配额）
    const c = payload.review.candidates?.[0]
    expect(c, '保存载荷里没有候选行 ⇒ 回填没进 state').toBeTruthy()
    expect(c.rpm, '候选 rpm 在保存载荷里丢了 ⇒ 一次"打开→保存"就把库里的值抹成 0').toBe(60)
    expect(c.tpm, '候选 tpm 在保存载荷里丢了 ⇒ 一次"打开→保存"就把库里的值抹成 0').toBe(90000)
    // 负向：这两个键不能以 undefined/字符串形态出栈（Number 化是方案 B2 的硬要求）
    expect(typeof c.rpm).toBe('number')
    expect(typeof c.tpm).toBe('number')
  })

  it('B2 空候选（旧配置没有 rpm/tpm 字段）仍按 0 上送，不崩、不丢整行', async () => {
    mocks.stageModels.mockResolvedValue({
      success: true,
      stages: {
        review: {
          provider: 'primary', api_base: 'https://p.example/v1', model: 'model-p',
          candidates: [{ provider: 'backup', api_base: 'https://b.example/v1', api_key: 'sk-****', model: 'model-b' }],
        },
      },
    })
    render(createElement(ModelsP))
    const saveBtn = await screen.findByText('保存分阶段模型')
    await waitFor(() => expect(document.querySelector('input[value="model-p"]')).toBeTruthy())
    fireEvent.click(saveBtn)
    await waitFor(() => expect(mocks.stageModelsSave).toHaveBeenCalled())

    const payload = mocks.stageModelsSave.mock.calls[0][0] as Record<string, any>
    // 向后兼容：缺字段 ⇒ 0（=未声明），不是 undefined、更不是整行消失。
    expect(payload.review.rpm).toBe(0)
    expect(payload.review.tpm).toBe(0)
    expect(payload.review.candidates?.[0]?.rpm).toBe(0)
    expect(payload.review.candidates?.[0]?.tpm).toBe(0)
  })

  it('B3 选填：未声明档显示空串，填了再清空 ⇒ 保存上送 0（用户令 2026-12-14）', async () => {
    mocks.stageModels.mockResolvedValue({
      success: true,
      stages: {
        review: { provider: 'primary', api_base: 'https://p.example/v1', model: 'model-p' },
      },
    })
    render(createElement(ModelsP))
    const saveBtn = await screen.findByText('保存分阶段模型')
    await waitFor(() => expect(document.querySelector('input[value="model-p"]')).toBeTruthy())

    // 未声明（缺字段/0）⇒ 输入框显示空串而不是 0，否则"选填"在界面上不成立。
    const rpm = screen.getByTestId('stage-review-rpm') as HTMLInputElement
    const tpm = screen.getByTestId('stage-review-tpm') as HTMLInputElement
    expect(rpm.value, '未声明档的 rpm 输入显示 0 ⇒ 用户会以为必须填').toBe('')
    expect(tpm.value, '未声明档的 tpm 输入显示 0 ⇒ 用户会以为必须填').toBe('')

    // 填了又清空（改主意）：空串必须折回 0，且不把 NaN/'' 送进接口。
    fireEvent.change(rpm, { target: { value: '60' } })
    expect(rpm.value).toBe('60')
    fireEvent.change(rpm, { target: { value: '' } })
    expect(rpm.value).toBe('')

    fireEvent.click(saveBtn)
    await waitFor(() => expect(mocks.stageModelsSave).toHaveBeenCalled())
    const payload = mocks.stageModelsSave.mock.calls[0][0] as Record<string, any>
    expect(payload.review.rpm).toBe(0)
    expect(payload.review.tpm).toBe(0)
  })
})

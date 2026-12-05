// ============================================================================
// components/admin/PlansP.review.dom.test.tsx — 复核腿三档的运营表单（★ 2026-12-04 D6）
//
// 为什么有这张锁：这三档（review_fail_streak / review_backoff_sec / review_batch_max）改的是
// **所有租户每一单**的复核腿存活形态（多久放弃、冷却多久、一批多少段）。本次缺陷的现场
// 就是复核腿在现网整轮零产出（超时/限流）而没有任何运营面能调——写死在代码里＝调档必须发版。
// 放开配又必须防四类事故：
//  ① 半套参数（只改一条）⇒ 一条链新档、另两条链旧档；
//  ② 0 档语义并不存在（0 同时表示"立刻重试"与"永不再试"），必须当场拦住而不是落库；
//  ③ 界面回显的必须是**读侧钳位后的生效值**——把库里那个脏字面量塞进输入框，
//     管理员原样点保存就等于把"系统从没在用过的数"钉成正式配置（本仓反复踩的读写不同源）。
//  ④ 保存复核档位不许顺手触发逐行/分段那两族的写入（三族各写各的账）。
//
// 另外一条跨侧等值（区间 1~10 / 1~3600 / 5~20 必须与后端 reviewCfgFields 的 lo/hi 逐字相等）
// **不在本文件**：它读后端 Go 源文件，归 `src/lib/reviewTiers.crossSide.lock.test.ts`（node 环境）。
//
// 运行：npx vitest run src/components/admin/PlansP.review.dom.test.tsx
// ============================================================================
// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, cleanup, fireEvent } from '@testing-library/react'
import { PlansP } from './PlansP'
import { DialogHost } from '@/components/uiDialogs'
import { ApiError } from '@/api'
// 期望文案一律现读词典（改文案即改期望，不写死字面量）
import { zh as billingZh } from '@/i18n/panels/billing'
import { baseZh } from '@/i18n/dicts.zh'
// 区间与字段名的前端出处（界面预拦用的就是这一份，本文件不另抄数字）
import { REVIEW_TIER_RANGES, REVIEW_TIER_FIELDS } from '@/lib/reviewTiers'

// S = 可控回显：cfg 注入 GET 桩的返回体；saves 采集保存调用（判"弹窗未决时零请求"）
const S = vi.hoisted(() => ({
  saves: [] as Array<Record<string, unknown>>,
  getOk: true,
  getFail: '' as '' | '403',
  cfg: {} as Record<string, unknown>,
}))

// 构造复核腿三档缺省夹具（代码缺省态：3／300／15，库里没表态）。
function tierCfg() {
  return {
    success: true,
    tiers: { fail_streak: 3, backoff_sec: 300, batch_max: 15 },
    stored: { review_fail_streak: '', review_backoff_sec: '', review_batch_max: '' },
    defaults: { fail_streak: 3, backoff_sec: 300, batch_max: 15 },
    ranges: { ...REVIEW_TIER_RANGES },
  }
}

vi.mock('@/api', () => ({
  adminScrapeBacktranslate: vi.fn(async () => ({ success: true, model: '', stored: '', default: '', allowed: [] })),

  billingQuota: vi.fn(async () => ({ success: true, qps: 10, concurrent: 3, max_daily_chars: 0, max_daily_points: 0, tenant_selected: true, unlimited: {} })),
  billingQuotaSave: vi.fn(async () => ({ success: true })),
  billingOrders: vi.fn(async () => ({ success: true, orders: [] })),
  billingInvoices: vi.fn(async () => ({ success: true, invoices: [] })),
  billingInvoiceCreate: vi.fn(async () => ({ success: true })),
  billingInvoiceVoid: vi.fn(async () => ({ success: true })),
  adminOrderRefund: vi.fn(async () => ({ success: true })),
  adminOrderPay: vi.fn(async () => ({ success: true })),
  payCreate: vi.fn(async () => ({ success: true })),
  payStatus: vi.fn(async () => ({ success: true })),
  paySimulate: vi.fn(async () => ({ success: true })),
  payManualConfirm: vi.fn(async () => ({ success: true })),
  manualConfirmOrders: vi.fn(async () => ({ success: true, orders: [] })),
  plans: vi.fn(async () => ({ success: true, plans: [] })),
  myPackage: vi.fn(async () => ({ success: true })),
  packageSubscribe: vi.fn(async () => ({ success: true })),
  packageUpgrade: vi.fn(async () => ({ success: true })),
  autoRenewSet: vi.fn(async () => ({ success: true })),
  couponPreview: vi.fn(async () => ({ success: true })),
  adminPackages: vi.fn(async () => ({ success: true, packages: [] })),
  adminPackageCreate: vi.fn(async () => ({ success: true })),
  adminPackageUpdate: vi.fn(async () => ({ success: true })),
  adminPackageDelete: vi.fn(async () => ({ success: true })),
  adminPackageSettings: vi.fn(async () => ({ success: true, free_trial_points: 1000, usdt_enabled: '0', pay_mode: 'static_qr' })),
  adminPackageSettingsSave: vi.fn(async () => ({ success: true })),
  adminQRUpload: vi.fn(async () => ({ success: true })),
  adminPayChannels: vi.fn(async () => ({ success: true, fields: {}, env_overridden: {} })),
  adminPayChannelsSave: vi.fn(async () => ({ success: true })),
  PAY_CH_FIELDS: [],
  adminQuoteCurrency: vi.fn(async () => ({ success: true, currency: 'CNY', rates: { CNY: 1 }, supported_currencies: ['CNY'], env_overridden: {} })),
  adminQuoteCurrencySave: vi.fn(async () => ({ success: true })),
  EST_TOKEN_FIELDS: ['k_pro', 'k_fast', 'fixed_pro', 'fixed_fast'],
  adminEstTokens: vi.fn(async () => ({ success: true, coefficients: {}, stored: {}, defaults: {} })),
  adminEstTokensSave: vi.fn(async () => ({ success: true })),
  // 上面三族与本文件无关，但缺导出会让整块面板在渲染期撞 undefined 调用（夹具必须补齐全部导出）。
  adminTextLineTiers: vi.fn(async () => ({ success: true, tiers: { retry_max: 3, upstream_dead_streak: 3 }, stored: { text_line_retry_max: '', text_line_upstream_dead_streak: '' }, defaults: { retry_max: 3, upstream_dead_streak: 3 }, ranges: { retry_max: [1, 5], upstream_dead_streak: [2, 10] } })),
  adminTextLineTiersSave: vi.fn(async () => ({ success: true })),
  adminChatSegTiers: vi.fn(async () => ({ success: true, tiers: { per_paragraph: 1, max_points: 60 }, stored: { text_chat_per_paragraph: '', chat_segment_max_points: '' }, defaults: { per_paragraph: 1, max_points: 60 }, ranges: { per_paragraph: [0, 1], max_points: [0, 100000] } })),
  adminChatSegTiersSave: vi.fn(async () => ({ success: true })),
  // ---- 本文件主测对象：三档的读与写 ----
  adminReviewTiers: vi.fn(async () => {
    if (S.getFail === '403') {
      // 后端读面对非平台超管回 403（bizResp 会把 403 照抛以触发重登录），这里造同一形态
      throw new ApiError('无权限访问该配置', 403)
    }
    return S.getOk ? S.cfg : { success: false, message: '读取失败' }
  }),
  adminReviewTiersSave: vi.fn(async (data: Record<string, unknown>) => {
    S.saves.push(data)
    return { success: true, ...(S.cfg as Record<string, unknown>) }
  }),
  adminGrowthFunnel: vi.fn(async () => ({ success: true, rows: [] })),
  request: vi.fn(async () => ({ success: true })),
  authHeaders: vi.fn(() => ({})),
  handleUnauthorized: vi.fn(),
  // 与真实 core.ts 同构造签名（message, status）——guardRead 按 status 分派 401/其余
  ApiError: class extends Error {
    status?: number
    constructor(message: string, status?: number) {
      super(message)
      this.name = 'ApiError'
      this.status = status
    }
  },
  API_BASE: '',
}))

// 提示总线收成可断言的清单：「拦下了」既要证明没发请求，也要证明给出了该给的那句话。
const T = vi.hoisted(() => ({ warn: [] as string[], error: [] as string[], ok: [] as string[] }))
vi.mock('@/lib/toastBus', () => ({
  toastSuccess: vi.fn((m: string) => { T.ok.push(m) }),
  toastWarn: vi.fn((m: string) => { T.warn.push(m) }),
  toastError: vi.fn((m: string) => { T.error.push(m) }),
}))

vi.mock('@/stores/admin', () => ({
  useAdmin: () => ({ isSuper: true, activeTenantId: 3 }),
  useAdminStore: { getState: () => ({ gotoPanel: () => {} }), setState: () => {} },
}))

// box 取档位区块根节点：标题 span → 按钮行 → 区块容器（与 esttokens 同一取法）
function box(): HTMLElement {
  const title = (Array.from(document.querySelectorAll('span')) as HTMLElement[])
    .find((s) => (s.textContent ?? '').trim() === billingZh['billing.rvSection'])
  if (!title) throw new Error('未渲染复核腿档位区块（PlansP 结构变了？锁需随迁）')
  return title.parentElement!.parentElement!
}
// 三个输入框按 REVIEW_TIER_FIELDS 声明序渲染，故下标即键序
function input(i: number): HTMLInputElement {
  const ins = Array.from(box().querySelectorAll('input')) as HTMLInputElement[]
  if (ins.length !== REVIEW_TIER_FIELDS.length) {
    throw new Error(`档位区块应有 ${REVIEW_TIER_FIELDS.length} 个输入框，实得 ${ins.length}`)
  }
  return ins[i]
}
// 按可见文案定位面板按钮。
function btn(label: string): HTMLButtonElement {
  const b = (Array.from(box().querySelectorAll('button')) as HTMLButtonElement[])
    .find((x) => (x.textContent ?? '').trim() === label)
  if (!b) throw new Error(`档位区块未找到按钮「${label}」`)
  return b
}
// 按 i18n 键定位确认弹窗按钮。
function dialogBtn(key: 'common.ok' | 'common.cancel'): HTMLButtonElement | undefined {
  return ((Array.from(document.querySelectorAll('button')) as HTMLButtonElement[])
    .filter((b) => (b.textContent ?? '').trim() === baseZh[key])).pop()
}

// 挂载面板并等待异步回显完成。
async function mount() {
  render(<><PlansP /><DialogHost /></>)
  await vi.waitFor(() => expect(input(0).value).toBe('3'))
}

beforeEach(() => {
  cleanup()
  S.saves.length = 0
  S.getOk = true
  S.getFail = ''
  T.warn.length = 0
  T.error.length = 0
  T.ok.length = 0
  S.cfg = tierCfg()
})

describe('PlansP · 复核腿三档（2026-12-04 D6）', () => {
  it('R1 回显生效值；库里没表态时标注「走代码缺省」', async () => {
    await mount()
    expect([input(0).value, input(1).value, input(2).value]).toEqual(['3', '300', '15'])
    const txt = box().textContent ?? ''
    expect(txt).toContain(billingZh['billing.estDefault'].replace('{v}', '3'))
    expect(txt).toContain(billingZh['billing.rvHint'])
  })

  it('R2 越界与 0 一律当场拦下且零请求（假拦截判红）', async () => {
    await mount()
    // fail_streak：0（低于下界）／11（高于上界）；backoff_sec：0／3601；batch_max：0／21
    const bads: Array<[number, string]> = [[0, '0'], [0, '11'], [1, '0'], [1, '3601'], [2, '0'], [2, '21']]
    for (const [i, v] of bads) {
      fireEvent.change(input(i), { target: { value: v } })
      fireEvent.click(btn(baseZh['common.save']))
      await new Promise((r) => setTimeout(r, 30))
      expect(S.saves.length, `填 ${v} 到第 ${i} 档却发出了请求`).toBe(0)
    }
    // 正向对照：拦下必须出声（只数请求次数的话，"什么都不做"也算拦下）
    expect(T.warn, '越界输入被拦下却没给任何提示').toContain(billingZh['billing.rvNeedAll'])
  })

  it('R3 非整数（3.5）也拦下——这三档都是"次数/秒数/段数"，小数没有意义', async () => {
    await mount()
    fireEvent.change(input(1), { target: { value: '300.5' } })
    fireEvent.click(btn(baseZh['common.save']))
    await new Promise((r) => setTimeout(r, 30))
    expect(S.saves.length).toBe(0)
  })

  it('R4 区间两端各能存进去，且载荷三键一次交齐（端点现算，本文件不抄第二份区间数字）', async () => {
    const [loA, hiA] = REVIEW_TIER_RANGES.fail_streak
    const [loB, hiB] = REVIEW_TIER_RANGES.backoff_sec
    const [loC, hiC] = REVIEW_TIER_RANGES.batch_max
    for (const [a, b, c] of [[loA, loB, loC], [hiA, hiB, hiC]] as Array<[number, number, number]>) {
      S.saves.length = 0
      await mount()
      fireEvent.change(input(0), { target: { value: String(a) } })
      fireEvent.change(input(1), { target: { value: String(b) } })
      fireEvent.change(input(2), { target: { value: String(c) } })
      fireEvent.click(btn(baseZh['common.save']))
      await vi.waitFor(() => expect(S.saves.length).toBe(1))
      expect(S.saves[0]).toEqual({ fail_streak: a, backoff_sec: b, batch_max: c })
      cleanup()
    }
  })

  it('R5 库里是脏值：输入框填生效值、给脏值提示，保存发出的是生效值而非脏串', async () => {
    S.cfg = {
      success: true,
      tiers: { fail_streak: 10, backoff_sec: 300, batch_max: 15 },
      stored: { review_fail_streak: '99', review_backoff_sec: '', review_batch_max: '' },
      defaults: { fail_streak: 3, backoff_sec: 300, batch_max: 15 },
      ranges: { ...REVIEW_TIER_RANGES },
    }
    render(<><PlansP /><DialogHost /></>)
    await vi.waitFor(() => expect(input(0).value).toBe('10'))
    expect(box().textContent ?? '').toContain('99') // 脏值提示把库内原值点名出来
    fireEvent.click(btn(baseZh['common.save']))
    await vi.waitFor(() => expect(S.saves.length).toBe(1))
    expect(S.saves[0]).toEqual({ fail_streak: 10, backoff_sec: 300, batch_max: 15 })
  })

  it('R6 GET 失败：输入框禁用且点保存零调用（防拿空表单覆盖线上三档）', async () => {
    S.getOk = false
    render(<><PlansP /><DialogHost /></>)
    await new Promise((r) => setTimeout(r, 80))
    expect([input(0).disabled, input(1).disabled, input(2).disabled]).toEqual([true, true, true])
    fireEvent.click(btn(baseZh['common.save']))
    await new Promise((r) => setTimeout(r, 30))
    expect(S.saves.length).toBe(0)
  })

  it('R7 恢复缺省：先二次确认；取消零调用，确认只发 {reset:true}', async () => {
    await mount()
    fireEvent.click(btn(billingZh['billing.estReset']))
    await vi.waitFor(() => expect(dialogBtn('common.ok')).toBeTruthy())
    fireEvent.click(dialogBtn('common.cancel')!)
    await new Promise((r) => setTimeout(r, 30))
    expect(S.saves.length, '取消确认却发出了请求').toBe(0)
    fireEvent.click(btn(billingZh['billing.estReset']))
    await vi.waitFor(() => expect(dialogBtn('common.ok')).toBeTruthy())
    fireEvent.click(dialogBtn('common.ok')!)
    await vi.waitFor(() => expect(S.saves.length).toBe(1))
    expect(S.saves[0]).toEqual({ reset: true })
  })

  it('R8 403（非平台超管读到越权）：走 toast、界面不白屏、三档禁用且零写入', async () => {
    S.getFail = '403'
    render(<><PlansP /><DialogHost /></>)
    await new Promise((r) => setTimeout(r, 80))
    // box() 取不到节点会直接抛 ⇒ 这一句本身就是"没白屏"的判据
    expect(box()).toBeTruthy()
    expect([input(0).disabled, input(1).disabled, input(2).disabled]).toEqual([true, true, true])
    expect(T.error.length, '403 却没弹任何提示').toBeGreaterThan(0)
    expect(T.error.join('|')).toContain('无权限访问该配置')
    fireEvent.click(btn(baseZh['common.save']))
    await new Promise((r) => setTimeout(r, 30))
    expect(S.saves.length, '回显都失败还发出了写请求').toBe(0)
  })

  it('R9 三族各写各的账：保存复核档位不会顺手写逐行/分段那两族', async () => {
    await mount()
    fireEvent.click(btn(baseZh['common.save']))
    await vi.waitFor(() => expect(S.saves.length).toBe(1))
    // S.saves 只由 adminReviewTiersSave 采集；tl/cs 的保存桩是独立 vi.fn()，
    // 这里再断言载荷形状是三键（不含 retry_max/per_paragraph），防将来串到别族。
    const keys = Object.keys(S.saves[0]).sort()
    expect(keys).toEqual(['backoff_sec', 'batch_max', 'fail_streak'])
  })
})

// ============================================================================
// components/admin/PlansP.esttokens.dom.test.tsx — 计费预估系数表单（★ 〇-X 第 5 项 / F-72 补口）
//
// 为什么有这张锁：这六个数（est_tokens_per_char_pro|fast、est_tokens_fixed_pro|fast
// 与 est_tokens_fixed_lang_pro|fast——★ 2026-10-28 计价批把固定项拆成「每单 F0」+「每语种 F1」）
// 直接决定「客户点建单时余额够不够」——调小＝放行更多单（真烧穿），调大＝更多单被误拦。
// 在它进管理台之前只能 psql 改 system_config，手滑一次没有第二个人知道。
// 表单必须做到三件事，本文件逐件钉死：
//  ① 回显的是**生效值**而不是库里的原样字符串（脏值直塞输入框＝把系统从没在用过的数正式写成配置）；
//  ② 客户端先把与服务端同口径的门挡住（K 必须 >0、六项必须齐、不许负数），
//     脏输入**不得发出请求**——「弹窗照弹/提示照出、请求照发」的假拦截判为红；
//  ③ 恢复缺省是批量清空动作，必须二次确认，取消即零调用。
//
// 运行：npx vitest run src/components/admin/PlansP.esttokens.dom.test.tsx
// ============================================================================
// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, cleanup, fireEvent } from '@testing-library/react'
import { PlansP } from './PlansP'
import { DialogHost } from '@/components/uiDialogs'
// 期望文案一律现读词典（改文案即改期望，不写死字面量）
import { zh as billingZh } from '@/i18n/panels/billing'
import { baseZh } from '@/i18n/dicts.zh'

// S = 可控回显：estCfg 由用例注入 GET 桩的返回体（生效值/库内原值/缺省三态）；
// saves 采集保存调用，用来判「未决弹窗时零请求」这类假拦截。
const S = vi.hoisted(() => ({
  saves: [] as Array<Record<string, unknown>>,
  getOk: true,
  cfg: {} as Record<string, unknown>,
}))

// 构造预估系数缺省夹具。
function defaultCfg() {
  return {
    success: true,
    coefficients: { k_pro: 160, k_fast: 60, fixed_pro: 600, fixed_fast: 300, fixed_lang_pro: 2400, fixed_lang_fast: 900 },
    stored: { k_pro: '', k_fast: '', fixed_pro: '', fixed_fast: '', fixed_lang_pro: '', fixed_lang_fast: '' },
    defaults: { k_pro: 160, k_fast: 60, fixed_pro: 600, fixed_fast: 300, fixed_lang_pro: 2400, fixed_lang_fast: 900 },
    formula: 'est_tokens = F0(mode) + langs × (F1(mode) + chars × K(mode))',
    points_tokens_rate: 400,
  }
}

vi.mock('@/api', () => ({
  adminScrapeBacktranslate: vi.fn(async () => ({ success: true, model: '', stored: '', default: '', allowed: [] })),

  // ★ 2026-10-26 裁决九-4：PlansP 新挂的逐行翻译档位口。本仓夹具按枚举 mock 接口层，
  // 新增面必须同步补——漏一处的表现不是「这条用例跳过」，而是整块超管面板渲染当场崩（本批真踩）。
  // ★ 2026-11-01 DEF-P1-05 B2：分段两档的运营配置口（PlansP 现在会读它）。
  //   桩给的是**代码缺省态**（开分段／上限 60／库里没表态）——这些文件测的不是这张卡，
  //   但缺这两个导出会让整块面板在渲染期撞 undefined 调用（AGENTS 那条「夹具必须补齐全部导出」）。
  adminChatSegTiers: vi.fn(async () => ({ success: true, tiers: { per_paragraph: 1, max_points: 60 }, stored: { text_chat_per_paragraph: '', chat_segment_max_points: '' }, defaults: { per_paragraph: 1, max_points: 60 }, ranges: { per_paragraph: [0, 1], max_points: [0, 100000] } })),
  adminChatSegTiersSave: vi.fn(async () => ({ success: true })),
  // ★ 2026-12-04 D6：复核腿三档的运营配置口（PlansP 现在会读它）。
  //   桩给代码缺省态（连续 3 轮进冷却／冷却 300 秒／单批 15 段／库里没表态）。
  adminReviewTiers: vi.fn(async () => ({ success: true, tiers: { fail_streak: 3, backoff_sec: 300, batch_max: 15 }, stored: { review_fail_streak: '', review_backoff_sec: '', review_batch_max: '' }, defaults: { fail_streak: 3, backoff_sec: 300, batch_max: 15 }, ranges: { fail_streak: [1, 10], backoff_sec: [1, 3600], batch_max: [5, 20] } })),
  adminReviewTiersSave: vi.fn(async () => ({ success: true })),
  adminTextLineTiers: vi.fn(async () => ({"success": true, "tiers": {"retry_max": 3, "upstream_dead_streak": 3}, "stored": {}, "defaults": {"retry_max": 3, "upstream_dead_streak": 3}, "ranges": {"retry_max": [1, 5], "upstream_dead_streak": [2, 10]}})),
  adminTextLineTiersSave: vi.fn(async () => ({"success": true, "tiers": {"retry_max": 3, "upstream_dead_streak": 3}, "stored": {}, "defaults": {"retry_max": 3, "upstream_dead_streak": 3}, "ranges": {"retry_max": [1, 5], "upstream_dead_streak": [2, 10]}})),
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
  // ---- 预估系数三件套（本文件主测对象）----
  EST_TOKEN_FIELDS: ['k_pro', 'k_fast', 'fixed_pro', 'fixed_fast', 'fixed_lang_pro', 'fixed_lang_fast'],
  adminEstTokens: vi.fn(async () => (S.getOk ? S.cfg : { success: false, message: '读取失败' })),
  adminEstTokensSave: vi.fn(async (data: Record<string, unknown>) => { S.saves.push(data); return { success: true, ...S.cfg } }),
  adminGrowthFunnel: vi.fn(async () => ({ success: true, rows: [] })),
  request: vi.fn(async () => ({ success: true })),
  authHeaders: vi.fn(() => ({})),
  handleUnauthorized: vi.fn(),
  ApiError: class extends Error {},
  API_BASE: '',
}))

vi.mock('@/stores/admin', () => ({
  useAdmin: () => ({ isSuper: true, activeTenantId: 3 }),
  useAdminStore: { getState: () => ({ gotoPanel: () => {} }), setState: () => {} },
}))

// estBox 取预估区块根节点：标题 span → 所在按钮行 → 区块容器。
function estBox(): HTMLElement {
  const title = (Array.from(document.querySelectorAll('span')) as HTMLElement[])
    .find((s) => (s.textContent ?? '').trim() === billingZh['billing.estSection'])
  if (!title) throw new Error('未渲染预估系数区块（PlansP 结构变了？锁需随迁）')
  return title.parentElement!.parentElement!
}
// 六个输入框按 EST_TOKEN_FIELDS 声明序渲染，故下标即键序
// （0=k_pro 1=k_fast 2=fixed_pro 3=fixed_fast 4=fixed_lang_pro 5=fixed_lang_fast）
function estInput(i: number): HTMLInputElement {
  const ins = Array.from(estBox().querySelectorAll('input')) as HTMLInputElement[]
  if (ins.length !== 6) throw new Error(`预估区块应有 6 个输入框，实得 ${ins.length}`)
  return ins[i]
}
// 定位预估系数面板按钮。
function estButton(label: string): HTMLButtonElement {
  const btn = (Array.from(estBox().querySelectorAll('button')) as HTMLButtonElement[])
    .find((b) => (b.textContent ?? '').trim() === label)
  if (!btn) throw new Error(`预估区块未找到按钮「${label}」`)
  return btn
}
// 按 i18n 键定位确认弹窗按钮。
function dialogButton(key: 'common.ok' | 'common.cancel'): HTMLButtonElement | undefined {
  return ((Array.from(document.querySelectorAll('button')) as HTMLButtonElement[])
    .filter((b) => (b.textContent ?? '').trim() === baseZh[key])).pop()
}

// 挂载面板并等待异步回显完成。
async function mount() {
  render(<><PlansP /><DialogHost /></>)
  await vi.waitFor(() => expect(estInput(0).value).toBe('160'))
}

beforeEach(() => {
  cleanup()
  S.saves.length = 0
  S.getOk = true
  S.cfg = defaultCfg()
})

describe('PlansP · 计费预估系数表单（〇-X #51 / F-72 补口）', () => {
  it('① 回显生效值 + 库里未配置时标注「走代码缺省」', async () => {
    await mount()
    expect([estInput(0).value, estInput(1).value, estInput(2).value, estInput(3).value,
      estInput(4).value, estInput(5).value]).toEqual(['160', '60', '600', '300', '2400', '900'])
    const txt = estBox().textContent ?? ''
    expect(txt).toContain(billingZh['billing.estDefault'].replace('{v}', '160'))
    expect(txt).toContain('est_tokens = F0(mode)') // 公式随接口回显放出，界面上不另写一份
    // 单语种固定合计仍与拆分前一致（600+2400=3000 / 300+900=1200），页面上两行各有标注：
    expect(txt).toContain(billingZh['billing.estFixedLangPro'])
  })

  it('② K 填 0：客户端拦住且保存接口零调用（假拦截判红）', async () => {
    await mount()
    fireEvent.change(estInput(0), { target: { value: '0' } })
    fireEvent.click(estButton(baseZh['common.save']))
    await new Promise((r) => setTimeout(r, 50))
    expect(S.saves.length, 'K=0 不得发出保存请求').toBe(0)
  })

  it('③ 六项合法改动：恰好 1 次保存且六项一次交齐', async () => {
    await mount()
    fireEvent.change(estInput(0), { target: { value: '150' } })
    fireEvent.change(estInput(2), { target: { value: '0' } }) // 固定项 0 合法（退回纯线性）
    fireEvent.click(estButton(baseZh['common.save']))
    await vi.waitFor(() => expect(S.saves.length).toBe(1))
    // 后端六项硬校验：少发 fixed_lang_* 会被整批拒，故提交体必须六键齐全
    expect(S.saves[0]).toEqual({
      k_pro: 150, k_fast: 60, fixed_pro: 0, fixed_fast: 300,
      fixed_lang_pro: 2400, fixed_lang_fast: 900,
    })
  })

  it('④ 库里是脏值：输入框填生效值、给脏值提示，保存发出的是生效值而非脏串', async () => {
    S.cfg = {
      ...defaultCfg(),
      stored: { k_pro: 'abc', k_fast: '', fixed_pro: '600', fixed_fast: '300', fixed_lang_pro: '2400', fixed_lang_fast: '900' },
    }
    await mount()
    expect(estInput(0).value, '脏值不得直塞输入框').toBe('160')
    expect(estBox().textContent ?? '').toContain(
      billingZh['billing.estDirty'].replace('{v}', 'abc').replace('{d}', '160'))
    fireEvent.click(estButton(baseZh['common.save']))
    await vi.waitFor(() => expect(S.saves.length).toBe(1))
    expect(S.saves[0]).toEqual({
      k_pro: 160, k_fast: 60, fixed_pro: 600, fixed_fast: 300,
      fixed_lang_pro: 2400, fixed_lang_fast: 900,
    })
  })

  it('⑤ 恢复缺省：先二次确认，取消零调用、确认只发 {reset:true}', async () => {
    await mount()
    fireEvent.click(estButton(billingZh['billing.estReset']))
    await vi.waitFor(() => expect(document.body.textContent).toContain(billingZh['billing.estConfirmReset']))
    fireEvent.click(dialogButton('common.cancel')!)
    await new Promise((r) => setTimeout(r, 50))
    expect(S.saves.length, '取消后不得清空线上配置').toBe(0)
    fireEvent.click(estButton(billingZh['billing.estReset']))
    await vi.waitFor(() => expect(document.body.textContent).toContain(billingZh['billing.estConfirmReset']))
    fireEvent.click(dialogButton('common.ok')!)
    await vi.waitFor(() => expect(S.saves.length).toBe(1))
    expect(S.saves[0]).toEqual({ reset: true })
  })

  it('⑥ GET 失败：输入框禁用且点保存零调用（防拿空表单覆盖线上六键）', async () => {
    S.getOk = false
    render(<><PlansP /><DialogHost /></>)
    await vi.waitFor(() => {
      const t = (Array.from(document.querySelectorAll('span')) as HTMLElement[])
        .find((s) => (s.textContent ?? '').trim() === billingZh['billing.estSection'])
      expect(t).toBeTruthy()
    })
    const ins = Array.from(estBox().querySelectorAll('input')) as HTMLInputElement[]
    expect(ins.length).toBe(6)
    expect(ins.every((i) => i.disabled), '回显失败时六个输入框必须禁用').toBe(true)
    fireEvent.click(estButton(baseZh['common.save']))
    await new Promise((r) => setTimeout(r, 50))
    expect(S.saves.length).toBe(0)
  })
})

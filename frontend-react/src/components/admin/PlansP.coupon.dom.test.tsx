// ============================================================================
// PlansP.coupon.dom.test.tsx — 收银台优惠券交互测试（★ #41 商业洞三，2026-09-21）
// 钉死三条「前端一旦自作主张就会白拿折扣」的口径：
//   ① 未填券码时试算按钮禁用，试算永远由服务端按下单同一算法回价（前端不自算）；
//   ② 券码提交前转大写，与后端 NormalizeCouponCode 同口径；
//   ③ 建单成功后券码与试算一并清空——同一张限量券不能被一次双击核销两遍。
// 运行：npx vitest run src/components/admin/PlansP.coupon.dom.test.tsx
// ============================================================================
// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, cleanup, fireEvent } from '@testing-library/react'
import { PlansP } from './PlansP'

// 三个被 mock 的接口函数（券预览/下单/订阅），hoisted 供 vi.mock 工厂闭包引用
const mocks = vi.hoisted(() => ({
  couponPreview: vi.fn(),
  payCreate: vi.fn(),
  packageSubscribe: vi.fn(),
}))

// '@/api' 全量 mock：只提供租户视角收银台会用到的接口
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
    // ★ 2026-09-27（〇-X 第 5 项 / F-72 补口）预估系数三件套：PlansP 超管分支会读它，
    //   缺导出即 Vitest 抛「No export is defined on the mock」，整文件红。
    EST_TOKEN_FIELDS: ['k_pro', 'k_fast', 'fixed_pro', 'fixed_fast'],
    adminEstTokens: vi.fn(async () => ({
      success: true,
      coefficients: { k_pro: 160, k_fast: 60, fixed_pro: 3000, fixed_fast: 1200 },
      stored: {}, defaults: { k_pro: 160, k_fast: 60, fixed_pro: 3000, fixed_fast: 1200 },
      formula: 'est_tokens = F(mode) + chars x langs x K(mode)', points_tokens_rate: 400,
    })),
    adminEstTokensSave: vi.fn(async () => ({ success: true })),
  billingQuota: vi.fn(async () => ({ success: true, qps: 10, concurrent: 3, max_daily_chars: 0 })),
  billingQuotaSave: vi.fn(async () => ({ success: true })),
  billingOrders: vi.fn(async () => ({ success: true, orders: [] })),
  billingInvoices: vi.fn(async () => ({ success: true, invoices: [] })),
  billingInvoiceCreate: vi.fn(async () => ({ success: true })),
  billingInvoiceVoid: vi.fn(async () => ({ success: true })),
  adminOrderRefund: vi.fn(async () => ({ success: true })),
  payCreate: mocks.payCreate,
  payStatus: vi.fn(async () => ({ success: true, order: { order_no: 'T1-CPO', status: 'pending' } })),
  paySimulate: vi.fn(async () => ({ success: true })),
  payManualConfirm: vi.fn(async () => ({ success: true })),
  manualConfirmOrders: vi.fn(async () => ({ success: true, orders: [] })),
  plans: vi.fn(async () => ({ success: true, plans: [] })),
  myPackage: vi.fn(async () => ({
    success: true, points_balance: 1000, points_grants_left: 0, points_permanent_balance: 0,
    points_used_month: 0, package_code: 'pro', auto_renew: 0, balance_sentences_approx: 100,
  })),
  packageSubscribe: mocks.packageSubscribe,
  packageUpgrade: vi.fn(async () => ({ success: true })),
  autoRenewSet: vi.fn(async () => ({ success: true })),
  couponPreview: mocks.couponPreview,
  adminPackages: vi.fn(async () => ({ success: true, packages: [] })),
  adminPackageCreate: vi.fn(async () => ({ success: true })),
  adminPackageUpdate: vi.fn(async () => ({ success: true })),
  adminPackageDelete: vi.fn(async () => ({ success: true })),
  adminPackageSettings: vi.fn(async () => ({ success: true, free_trial_points: 1000, usdt_enabled: '0' })),
  adminPackageSettingsSave: vi.fn(async () => ({ success: true })),
  adminQRUpload: vi.fn(async () => ({ success: true })),
  // ★ 2026-09-22：PlansP 顶部具名导入需存在（本用例是租户视角，不会真的调用）
  adminPayChannels: vi.fn(async () => ({ success: true, fields: {}, env_overridden: {} })),
  adminPayChannelsSave: vi.fn(async () => ({ success: true })),
  PAY_CH_FIELDS: ['paych_notify_base', 'paych_wechat_enabled', 'paych_wechat_app_id', 'paych_alipay_enabled'],
  request: vi.fn(async () => ({ success: true })),
  authHeaders: vi.fn(() => ({})),
  API_BASE: '',
}))

// 租户视角（isSuper=false）才渲染「套餐订阅 / 充值」两块
vi.mock('@/stores/admin', () => ({
  useAdmin: () => ({ isSuper: false }),
  useAdminStore: { getState: () => ({ gotoPanel: () => {} }), setState: () => {} },
}))

beforeEach(() => {
  cleanup()
  vi.clearAllMocks()
  mocks.couponPreview.mockResolvedValue({ success: true, kind: 'recharge', origin_money: 100, discount_money: 10, pay_money: 90 })
  mocks.payCreate.mockResolvedValue({ success: true, order: { id: 5, order_no: 'T5-CPO', status: 'pending', channel: 'mock', amount_points: 1000, amount_money: 90 } })
  mocks.packageSubscribe.mockResolvedValue({ success: true, order: { id: 6, order_no: 'T6-CPO', status: 'pending', channel: 'mock' } })
})

describe('收银台 · 优惠券试算与下单（#41）', () => {
  it('未填券码不能试算；填了小写券码后按大写 + 当前积数请服务端回价', async () => {
    render(<PlansP />)
    await vi.waitFor(() => { expect(screen.getByText('试算优惠')).toBeTruthy() })
    const btn = screen.getByText('试算优惠')
    expect((btn as HTMLButtonElement).disabled).toBe(true)

    const codeInput = screen.getByLabelText('优惠券码') as HTMLInputElement
    fireEvent.change(codeInput, { target: { value: 'newyear2026' } })
    expect(codeInput.value).toBe('NEWYEAR2026')
    expect((screen.getByText('试算优惠') as HTMLButtonElement).disabled).toBe(false)

    fireEvent.click(screen.getByText('试算优惠'))
    await vi.waitFor(() => { expect(mocks.couponPreview).toHaveBeenCalledWith({ code: 'NEWYEAR2026', points: 3000 }) })
    // 折让与实付都取服务端数字，前端只做展示（插值会把文本切成多节点，故整体比对 textContent）
    await vi.waitFor(() => {
      expect(document.body.textContent).toContain('本单可优惠 10.00 元，实付 90.00 元')
    })
  })

  it('带券下单：coupon 随 payCreate 提交，建单成功后券码与试算一并清空（防重复核销）', async () => {
    render(<PlansP />)
    await vi.waitFor(() => { expect(screen.getByText('试算优惠')).toBeTruthy() })
    fireEvent.change(screen.getByLabelText('优惠券码'), { target: { value: 'NEWYEAR2026' } })
    fireEvent.click(screen.getByText('去支付'))
    await vi.waitFor(() => { expect(mocks.payCreate).toHaveBeenCalledWith({ points: 3000, channel: '', coupon: 'NEWYEAR2026' }) })
    // 收款台已弹出，券码输入框回到空、试算行消失
    await vi.waitFor(() => {
      expect((screen.getByLabelText('优惠券码') as HTMLInputElement).value).toBe('')
      expect(screen.queryByText(/本单可优惠/)).toBeNull()
    })
  })

  it('试算失败（券不适用）只提示、不留半成品报价', async () => {
    mocks.couponPreview.mockResolvedValue({ success: false, message: '该券仅适用于订阅订单' })
    render(<PlansP />)
    await vi.waitFor(() => { expect(screen.getByText('试算优惠')).toBeTruthy() })
    fireEvent.change(screen.getByLabelText('优惠券码'), { target: { value: 'ONLYSUB' } })
    fireEvent.click(screen.getByText('试算优惠'))
    await vi.waitFor(() => { expect(mocks.couponPreview).toHaveBeenCalled() })
    expect(screen.queryByText(/本单可优惠/)).toBeNull()
  })
})

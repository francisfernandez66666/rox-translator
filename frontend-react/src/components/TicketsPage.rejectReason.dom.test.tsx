// ============================================================================
// TicketsPage.rejectReason.dom.test.tsx — 详情面「诚实拒绝原因」行为锁（★ F-04，2026-12-13）
//
// 四条腿（形态照 TicketsPage.compliance.dom.test.tsx）：
//   R1 `reject_reason` 非空 ⇒ 块渲染，且屏幕文字 = `tpl('tk.rejectReasonTitle', {reason})` **逐字相等**
//      （前端只渲染接口原文，不做二次解释：AGENTS §一·5「两处面是同一句话」的手法）；
//   R2 `reject_reason` 为空串（Go 侧 omitempty 形态）⇒ **整块不渲染**——
//      不许退化成「未交付原因：」这种半截空态话（把"没给原因"伪装成"给了一个原因"）；
//   R3 completed 正常单（无该键）⇒ 整块不渲染，详情面一字不动（老单/健康单零回归）；
//   R4 语种切换 ⇒ 走 12 语种词典（en 出英文整句），**不是**把中文原文硬拼在模板前面。
// 说明：本块是**条件渲染**（读不到键即不进 DOM），jsdom 判"在不在 DOM"即判"显不显示"。
// ============================================================================
// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, cleanup, fireEvent, waitFor } from '@testing-library/react'
import { setLang, t, tpl } from '@/i18n'
import TicketsPage from './TicketsPage'

// 详情接口的 vi.hoisted 桩：把 ticket 详情做成可控返回值，验拒绝原因块渲染。
const mocks = vi.hoisted(() => ({ detail: {} as Record<string, unknown> }))

vi.mock('@/lib/toastBus', () => ({
  toastError: vi.fn(), toastSuccess: vi.fn(), toastWarn: vi.fn(), toast: vi.fn(), registerToastHandler: vi.fn(),
}))
vi.mock('@/api', () => {
  const ok = (extra: Record<string, unknown> = {}) => ({ success: true, ...extra })
  return {
    myTickets: vi.fn(async () => ok({ tickets: [{ id: 11, ticket_no: 'T-1', title: 't', status: 'rejected', target_langs: 'en', created_at: '2026-12-13T00:00:00Z' }] })),
    ticketDetail: vi.fn(async () => ok(mocks.detail)),
    ticketCreate: vi.fn(async () => ok()), ticketCreateFile: vi.fn(async () => ok()),
    ticketRun: vi.fn(async () => ok()), ticketDownload: vi.fn(async () => undefined),
    ticketDelete: vi.fn(async () => ok()), ticketCancel: vi.fn(async () => ok()),
    createFeedback: vi.fn(async () => ok()),
    getAuthToken: () => '', getActiveTenantId: () => 0,
  }
})
vi.mock('@/components/LangMultiSelect', () => ({
  default: () => <div data-stub="lang-multi" />, LangChips: () => <div data-stub="lang-chips" />,
}))
// 能力快照桩：全部 null＝fail-open 形态，本文件不测能力门（那是 mediaGate 测试的射程）
vi.mock('@/api/voiceCapability', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/voiceCapability')>()
  return { ...actual, useVoiceCapability: () => ({ tts: null, langs: null, asr: null, ocr: null }), probeVoiceCapability: () => Promise.resolve() }
})
vi.mock('@/components/ModeToggle', () => ({ default: () => <div data-stub="mode-toggle" /> }))
vi.mock('./WordSwap', () => ({ default: () => <div data-stub="word-swap" /> }))

// 一份"已驳回"工单夹具：带 reject_reason 与 target_langs，验证诚实拒绝文案可见。
const ticket = { id: 11, ticket_no: 'T-1', title: 't', status: 'rejected', target_langs: 'en', created_at: '2026-12-13T00:00:00Z' }

// 这一句当「客户看到的接口原文」用：后端 service 组出来的 reject_reason 就长这样。
// 判据是「渲染的是接口给的那一句」，不是「前端抄对了那一句」（同 §三「假成功不会让闸门红」那族）。
const REASON = '本单未产出任何可用交付物（模型未返回可用结果），请重新发起翻译'

// 打开详情气泡（详情钮＝该行最后一个 button；文案走 i18n，不按文案定位）
async function openDetail(no: string) {
  const cells = await screen.findAllByText(no)
  const row = cells[0].closest('tr') as HTMLElement
  const btns = [...row.querySelectorAll('button')]
  fireEvent.click(btns[btns.length - 1])
  await waitFor(() => expect(document.querySelector('[data-testid="tk-progress-dialog"]')).toBeTruthy())
}

beforeEach(() => { setLang('zh'); mocks.detail = { ticket, states: [], files: [] } })
afterEach(cleanup)

describe('工单详情面 · 诚实拒绝原因块（F-04）', () => {
  it('R1 有原因 ⇒ 块渲染且文字与接口原文逐字相等', async () => {
    mocks.detail = { ticket: { ...ticket, reject_reason: REASON }, states: [], files: [] }
    render(<TicketsPage />)
    await openDetail('T-1')
    const box = document.querySelector('[data-testid="tk-reject-reason"]') as HTMLElement
    expect(box, '拒绝原因块没渲染').toBeTruthy()
    // 期望值现读 tpl：文案改语种/改措辞时这条腿跟着走，不会钉死一份抄本
    expect((box.textContent || '').trim()).toBe(tpl('tk.rejectReasonTitle', { reason: REASON }))
    // 接口原文必须**整句**在屏（缺字就是被前端二次解释了）
    expect(box.textContent).toContain(REASON)
    // 零承诺（AGENTS §19：本仓无人工复核环节，拒绝原因也不许引导到「联系客服」）
    expect(box.textContent).not.toMatch(/人工复核|请联系客服|我们会跟进|等待审核|稍后重试/)
  })

  it('R2 空串 ⇒ 整块不渲染（不许出「未交付原因：」半截空态话）', async () => {
    mocks.detail = { ticket: { ...ticket, reject_reason: '' }, states: [], files: [] }
    render(<TicketsPage />)
    await openDetail('T-1')
    expect(document.querySelector('[data-testid="tk-reject-reason"]')).toBeNull()
    const dialog = document.querySelector('[data-testid="tk-progress-dialog"]') as HTMLElement
    // 模板前缀也一并消失（渲染空 reason 会留下一个悬空前缀，比不渲染更坏）
    expect(dialog.textContent).not.toContain(t('tk.rejectReasonTitle').split('{')[0].trim())
  })

  it('R3 completed 健康单（无该键）⇒ 整块不渲染，详情面零回归', async () => {
    mocks.detail = { ticket: { ...ticket, status: 'completed' }, states: [], files: [] }
    render(<TicketsPage />)
    await openDetail('T-1')
    expect(document.querySelector('[data-testid="tk-reject-reason"]')).toBeNull()
  })

  it('R4 切到 en ⇒ 出英文整句（走词典，不在中文模板上硬拼原文）', async () => {
    setLang('en')
    mocks.detail = { ticket: { ...ticket, reject_reason: REASON }, states: [], files: [] }
    render(<TicketsPage />)
    await openDetail('T-1')
    const box = document.querySelector('[data-testid="tk-reject-reason"]') as HTMLElement
    expect(box).toBeTruthy()
    expect((box.textContent || '').trim()).toBe(tpl('tk.rejectReasonTitle', { reason: REASON }))
    // 射程自证：英文词典真配了文案（不是 en 缺键回落 zh 的假绿）
    expect(t('tk.rejectReasonTitle')).toMatch(/Reason not delivered/)
    // 接口原文本身是中文，这一句必须原样在屏（前端不译客户可见的原因）
    expect(box.textContent).toContain(REASON)
  })
})

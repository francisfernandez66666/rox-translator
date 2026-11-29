// ============================================================================
// TicketsPage.usage.dom.test.tsx — 工单累计积分与阶段明细
// ============================================================================
// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, cleanup, fireEvent, waitFor } from '@testing-library/react'
import TicketsPage from './TicketsPage'

const mocks = vi.hoisted(() => ({
  tickets: [] as Array<Record<string, unknown>>,
  download: vi.fn(async () => undefined),
  toastError: vi.fn(),
  toast: vi.fn(),
}))

vi.mock('@/lib/toastBus', () => ({
  toastError: mocks.toastError,
  toastSuccess: vi.fn(),
  toastWarn: vi.fn(),
  toast: mocks.toast,
  registerToastHandler: vi.fn(),
}))

vi.mock('@/api', () => {
  const ok = (extra: Record<string, unknown> = {}) => ({ success: true, ...extra })
  return {
    myTickets: vi.fn(async () => ok({ tickets: mocks.tickets })),
    ticketDetail: vi.fn(async () => ok({ ticket: mocks.tickets[0], states: [], files: [] })),
    ticketCreate: vi.fn(async () => ok()),
    ticketCreateFile: vi.fn(async () => ok()),
    ticketRun: vi.fn(async () => ok()),
    ticketDownload: mocks.download,
    ticketDelete: vi.fn(async () => ok()),
    ticketCancel: vi.fn(async () => ok()),
  }
})

beforeEach(() => {
  mocks.tickets = []
  mocks.download.mockClear()
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
})
afterEach(cleanup)

const base = {
  id: 1, ticket_no: 'T-1', title: 't', status: 'completed', target_langs: 'en',
  created_at: '2026-11-27T00:00:00Z',
}

describe('工单积分消耗列', () => {
  it('显示账本累计值，点击后列出各阶段消耗', async () => {
    mocks.tickets = [{
      ...base, points_consumed: 42, usage_source: 'ledger',
      usage_stages: [
        { stage: 'ai_initial', status: 'success', points: 30 },
        { stage: 'evals_initial', status: 'success', points: 2 },
        { stage: 'review', status: 'success', points: 10 },
      ],
    }]
    render(<TicketsPage />)
    const cell = await screen.findByTestId('tk-row-points')
    expect(cell.textContent).toBe('42')
    fireEvent.click(cell)
    await waitFor(() => expect(document.querySelector('[data-testid="tk-usage-dialog"]')).toBeTruthy())
    expect(document.querySelector('[data-testid="tk-usage-total"]')?.textContent).toBe('42')
    const stages = [...document.querySelectorAll('[data-testid="tk-usage-stage"]')]
    expect(stages).toHaveLength(3)
    expect(stages.map((x) => x.textContent).join('|')).toContain('AI 初翻')
    expect(stages.map((x) => x.textContent).join('|')).toContain('质量评估')
    expect(stages.map((x) => x.textContent).join('|')).toContain('专业校对')
  })

  it('历史单回退旧汇总时明确标注无法拆分阶段', async () => {
    mocks.tickets = [{ ...base, points_consumed: 7, usage_source: 'legacy', usage_stages: [] }]
    render(<TicketsPage />)
    fireEvent.click(await screen.findByTestId('tk-row-points'))
    await waitFor(() => expect(document.querySelector('[data-testid="tk-usage-legacy"]')).toBeTruthy())
    expect(document.querySelectorAll('[data-testid="tk-usage-stage"]')).toHaveLength(0)
  })

  it('新单零消耗显示 0，不伪装成历史缺值', async () => {
    mocks.tickets = [{ ...base, points_consumed: 0, usage_source: 'ledger', usage_stages: [{ stage: 'qa', status: 'success', points: 0 }] }]
    render(<TicketsPage />)
    expect((await screen.findByTestId('tk-row-points')).textContent).toBe('0')
  })
})

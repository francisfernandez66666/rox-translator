// ============================================================================
// DocGateNoticeBlock.dom.test.tsx — 文档级门禁提示块的前端定向测试
// 2026-11-30 新增：确保后端新增的「文档门禁阻断/警告」文案在工单详情里单独露出，
// 而普通闸门告警不会误触发这个块。
// ============================================================================
// @vitest-environment jsdom
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import DocGateNoticeBlock from './DocGateNoticeBlock'

describe('DocGateNoticeBlock', () => {
  it('有文档门禁阻断文案 ⇒ 渲染阻断块并保留断言编号', () => {
    render(
      <DocGateNoticeBlock
        warnings={[
          '英语 普通告警',
          '希伯来语 文档门禁阻断 SRC-01@192：源文 761 被改写成 6.1',
        ]}
      />,
    )
    const block = screen.getByTestId('tk-doc-gate-notice')
    expect(block.textContent).toContain('文档门禁阻断')
    expect(block.textContent).toContain('SRC-01@192')
  })

  it('只有普通闸门告警 ⇒ 整块不渲染（零打扰）', () => {
    const { container } = render(<DocGateNoticeBlock warnings={['英语 未译段回落原文']} />)
    expect(container.querySelector('[data-testid="tk-doc-gate-notice"]')).toBeNull()
  })
})

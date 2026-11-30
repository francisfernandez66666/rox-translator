// ============================================================================
// components/DocGateNoticeBlock.tsx — 文档级门禁提示块
//
// 后端 2026-11-30 改造后，gate_warnings 里会出现两类新增文案：
//   - 「文档门禁阻断」：整篇 23 条断言里有 TRANS P0，交付被拦住；
//   - 「文档门禁警告」：TRANS P1 或人工抽检项，允许交付但需留痕。
// 普通闸门告警仍由原来的 tk-gate-warnings 计数展示，本组件只把文档级这两类单独挑出来，
// 让“系统拦住了什么”和“普通质检提示”不混在一起。组件只读 props，不发请求、不改数据。
// ============================================================================

import type { ReactNode } from 'react'

/** 组件入参：工单详情里的 gate_warnings 原文列表。 */
type DocGateNoticeBlockProps = {
  /** 后端返回的闸门告警；允许空数组与 undefined。 */
  warnings?: string[]
}

/** 从全部告警里筛出文档级门禁项；没有则返回空数组。 */
function docGateWarnings(warnings: string[]): string[] {
  return warnings.filter((w) => typeof w === 'string' && (w.includes('文档门禁阻断') || w.includes('文档门禁警告')))
}

/** 判断某一项是否是阻断级：文案里带「阻断」即按红色档展示。 */
function isBlock(w: string): boolean {
  return w.includes('文档门禁阻断')
}

/**
 * 渲染文档级门禁提示。
 * 没有命中时返回 null——不改变既有页面布局，零打扰。
 */
export default function DocGateNoticeBlock({ warnings }: DocGateNoticeBlockProps): ReactNode {
  const items = docGateWarnings(Array.isArray(warnings) ? warnings : [])
  if (items.length === 0) return null

  const blocked = items.some(isBlock)

  return (
    <div
      data-testid="tk-doc-gate-notice"
      style={{
        marginTop: 10,
        padding: '10px 12px',
        borderRadius: 6,
        background: blocked ? 'var(--lc-danger-10, #fdecea)' : 'var(--lc-warn-10, #fff7e6)',
        color: blocked ? 'var(--lc-danger, #c5221f)' : 'var(--lc-warn, #d29922)',
        fontSize: 13.5,
        lineHeight: 1.6,
      }}
    >
      {/* 标题行：只说“文档级门禁”，不重复普通闸门计数 */}
      <div style={{ fontWeight: 700 }}>
        {blocked ? '文档门禁阻断：本次交付未生成' : `文档门禁警告：${items.length} 项需留痕`}
      </div>
      {/* 明细逐条列出，保留后端的断言编号与行号，便于排障时直接定位 */}
      <ul style={{ margin: '6px 0 0', paddingLeft: 18 }}>
        {items.map((w, i) => (
          <li key={`${w}-${i}`}>{w}</li>
        ))}
      </ul>
    </div>
  )
}

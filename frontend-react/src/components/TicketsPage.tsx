// ============================================================================
// components/TicketsPage.tsx — 翻译工单页（Vue TicketsPage 等价实现）
// 能力：文本/多文件建单（fast/pro）、列表 Table、进度气泡（开气泡期间 3s 详情轮询 +
//       5s 列表轮询；排队/执行中显示 WordSwap 多语言换词动效）、取消/删除/下载（blob 带鉴权）、已完成工单反馈。
// 2026-09-22 全站还原 UI 真值：本文件字号回退 #35 的整体 +1px（11.5/12/13 档），
//       质检徽章由浅色主题遗留（#fdecea/#c5221f 等）改为交付包语义档（danger/warn 10% 底 + 真值前景）。
// ============================================================================
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import type { ReactNode, RefObject } from 'react'
import { Button, DataTable, Link, Switch } from '@/ui/langcross/src'
import { toast, toastSuccess, toastError } from '@/lib/toastBus'
import {
  myTickets, ticketCreate, ticketCreateFile, ticketRun, ticketDetail,
  ticketDownload, ticketArtifactDownload, ticketArtifactPreview, ticketDelete, ticketCancel, createFeedback,
} from '@/api'
import { runGuarded } from '@/lib/runGuarded'
import { confirmDialog } from '@/components/uiDialogs'
import type { Ticket, TicketResp, TicketQuality, QAReportIssue, TicketDeliverable, TicketArtifactItem } from '@/api/tickets'
import { DownloadError } from '@/api/tickets'
import { AUDIO_EXTS, IMAGE_EXTS, TRANSLATE_FILE_ACCEPT, TRANSLATE_FILE_EXTS, TEXT_DELIVERY_ACCEPT, TEXT_DELIVERY_ONLY_EXTS, validateTranslateFile } from '@/api/translate'
// ★ 2026-10-16 能力门批：图片/音频这两类素材**不是**纯文本链路，要先经服务端的识别能力
//   （图片 → OCR，音频 → ASR）。部署机没投放对应模型时这两个接口恒回 capability_missing，
//   而 accept 里照样列着那八个图片后缀与七个音频后缀 ⇒ 客户选完、建单、等一会儿才吃一句失败：
//   入口本身在承诺一件服务端做不到的事（同 ChatWindow 麦克风那条口径）。
import { useVoiceCapability } from '@/api/voiceCapability'
// ★ 2026-10-27 P2-01：档位与分钟数只认 lib/ticketEta 那一份事实源（禁止在本文件再写扩展名清单）
import { ticketWaitMinutes, ticketWaitTier } from '@/lib/ticketEta'
// ★ 2026-10-30（D-5）：即时翻译超限文件的「一次性交接」（工作台写入、本页读一次即删）
import { readInstantTicketHandoffOnce, fileFromHandoff } from '@/lib/instantTicketHandoff'
import LangMultiSelect, { LangChips } from './LangMultiSelect'
import ModeToggle from '@/components/ModeToggle'
import { t, tpl, useLang } from '@/i18n'
import { langLabel } from '@/lib/langNames'
// ★ 2026-10-26 追加裁决九-1/九-2：详情面「上游那一族」诚实块 + 来源档唯一取词点
import { ticketSourceLabel } from '@/lib/ticketSource'
import { Icon } from '@/ui/langcross/src'
// ★ 2026-09-22：进度气泡接入全站共享换词动效（唯一实现见 components/WordSwap.tsx）
import WordSwap from './WordSwap'
// ★ 2026-11-30：文档级 23 条断言的门禁结果单独成块，不与普通闸门计数混排。
import DocGateNoticeBlock from './DocGateNoticeBlock'
import { fmtDateTime } from '../lib/format'

// ============ 本文件职责中文说明 ============
// 翻译工单页面：建单、列表、进度、取消/删除/下载与反馈。
// ========================================

// 步骤 key → 用户友好名称（与 Vue 对齐）——用于进度气泡中展示每个阶段中文名
const STEP_KEYS: Record<string, string> = {
  kb_match: 'tk.stepKm', ai_initial: 'tk.stepAi', evals_initial: 'tk.stepEvalI',
  review: 'tk.stepReview', evals_review: 'tk.stepEvalR', semantic_gate: 'tk.stepEvalR', gate: 'tk.stepGate',
  culture_gate: 'tk.stepCulture', qa: 'tk.stepQa', file_extract: 'tk.stepExtract',
  file_translate: 'tk.stepTranslate', approval: 'tk.stepApproval', feedback: 'tk.stepFeedback',
  file_qa: 'tk.stepQa', file_writeback: 'tk.stepWriteback', writeback: 'tk.stepWriteback',
  domain_detect: 'tk.usageDomain', kb_embed: 'tk.usageEmbed', file_initial: 'tk.stepTranslate',
  file_review: 'tk.stepReview', file_repair: 'tk.usageRepair', file_context_retry: 'tk.usageContextRetry',
  ocr_fix: 'tk.usageOcrFix', writeback_name: 'tk.usageWritebackName', tts: 'tk.usageTts',
  file_dispatch: 'tk.usageDispatch',
  // ★ P0-5（2026-09-18）：工单模式旁路的审计留痕步骤，进度气泡需显示中文标签而非裸 key
  mode_override: 'tk.stepModeOverride',
}
// ★ F2：步骤名经 STEP_KEYS→词典取词（渲染期调用 t，随语言切换生效）
const stepName = (step: string): string => { const k = STEP_KEYS[step]; return k ? t(k) : step }

// 用量明细的阶段展示顺序：与后端各阶段口径一一对应，改动需同步后端。
const USAGE_STAGE_ORDER = [
  'kb_match', 'domain_detect', 'kb_embed', 'ai_initial', 'evals_initial', 'review', 'evals_review',
  'gate', 'culture_gate', 'semantic_gate', 'qa', 'file_extract', 'file_initial', 'file_review', 'file_repair',
  'file_context_retry', 'ocr_fix', 'file_dispatch', 'writeback_name', 'file_writeback', 'tts',
  'approval', 'feedback', 'mode_override',
]

// 步骤锚点阶梯（百分比）——各阶段完成/执行时对应的整体进度基准值
// 为什么需要这张表：detail.progress 不在 TicketResp 的类型里（取值处只能 as any），
// 有它就直接用，缺它就得按「哪些阶段已 success/skipped」取权重最大值兜底算一个百分比。
// 表里同时收录文本链路（upload/translate/proofread/writeback）与文件链路
// （file_extract/file_translate/file_qa/file_writeback）两套 step 命名，两条链路共用一段算法。
// 未在表内的 step 会被跳过（ticketProgress 的 `if (!w) continue`），
// 所以后端新增阶段时老前端的表现是「进度不前进」，而不是算成 0 或 100。
const STEP_WEIGHT: Record<string, number> = {
  upload: 20, file_extract: 20, extract: 20,
  translate: 40, file_translate: 40, init_translation: 40,
  proofread: 60, qa: 60, file_qa: 60, quality_check: 60,
  writeback: 80, file_writeback: 80, package: 80,
}

// 字节数格式化为 KB/MB，用于展示附件大小
const fmtKB = (bytes: number): string => {
  const kb = bytes / 1024
  return kb >= 1024 ? (kb / 1024).toFixed(1) + 'MB' : kb.toFixed(kb % 1 ? 1 : 0) + 'KB'
}

// ============ ★ 改造 4/5（2026-09-17）：质检透出 ============
// 背景：确定性质检（qa.Report）此前只落 xlsx 对照表「QA」列，界面零透出；评估分落 payload 后
// 即「死数据」。本次把两者透出到列表徽标 + 详情抽屉，让付费用户直接看见质检投入。

// 质检规则名 → 词典键（未知规则回退原始规则名，避免新增规则时丢展示）
const QA_RULE_KEYS: Record<string, string> = {
  empty: 'tk.qaRuleEmpty', same: 'tk.qaRuleSame', number: 'tk.qaRuleNumber',
  placeholder: 'tk.qaRulePlaceholder', length: 'tk.qaRuleLength', punctuation: 'tk.qaRulePunctuation',
}
// 渲染期取词（随语言切换生效）
const qaRuleLabel = (rule: string): string => { const k = QA_RULE_KEYS[rule]; return k ? t(k) : rule }

// 徽标基础样式（error 红 / warning 黄 / 存疑橙，均带浅底圆角）
// 底色与字色是写死的十六进制、不走 --lc-* 令牌：质检三色的语义（红=错、黄=提示、橙=存疑）固定，
// 不随主题变量漂移；暗底上靠浅底 + `${fg}33` 同色描边维持边界。QualityBlock 的 Pass 徽标是例外，
// 它取的是 --lc-text/#E7E9EA 一档，与「通过」这种中性结论对齐。
const badgeStyle = (bg: string, fg: string): React.CSSProperties => ({
  display: 'inline-flex', alignItems: 'center', gap: 3, background: bg, color: fg,
  border: `1.2px solid ${fg}33`, borderRadius: 10, padding: '1px 7px', fontSize: 13.5, whiteSpace: 'nowrap',
})

// QualityBadges 列表行质检徽标（★ 改造 5）：
//   qa_errors>0 → 红「N 项错误」；仅 warnings → 黄「N 项提示」；quality_flagged=1 → 橙「质检存疑」。
// 三者皆无返回 null，保持无质检工单行干净。
function QualityBadges({ row }: { row: Ticket }) {
  const errs = row.qa_errors || 0
  const warns = row.qa_warnings || 0
  const flagged = row.quality_flagged === 1
  if (!errs && !warns && !flagged) return null
  return (
    <span style={{ display: 'inline-flex', gap: 4, flexWrap: 'wrap' }}>
      {errs > 0 && (
        <span style={badgeStyle('rgba(229,72,77,0.10)', '#E5484D')} title={t('tk.qaErrorNote')}>
          ● {tpl('tk.qaErrors', { n: errs })}
        </span>
      )}
      {errs === 0 && warns > 0 && (
        <span style={badgeStyle('rgba(210,153,34,0.10)', '#D29922')}>● {tpl('tk.qaWarnings', { n: warns })}</span>
      )}
      {flagged && (
        <span style={badgeStyle('rgba(210,153,34,0.10)', '#D29922')} title={t('tk.qaFlaggedTip')}>
          <Icon n="alert" /> {t('tk.qaFlagged')}
        </span>
      )}
    </span>
  )
}

// QualityBlock 详情抽屉「质检报告」区块（★ 改造 5）：
//   Pass/Errors/Warnings 汇总行 + Issues 明细（语言/规则/级别/说明）+ 各语言评估分。
// 无任何质检数据（草稿/未跑到质检步骤）返回 null，不占位、不误导。
// ★ #23：lang 放宽到 12 语种代码（仅透传给 langLabel 决定语言名取中/英）
function QualityBlock({ q, lang, flagged }: { q?: TicketQuality; lang: string; flagged?: boolean }) {
  const scoreKeysAll = q ? Array.from(new Set([...Object.keys(q.eval_scores || {}), ...Object.keys(q.review_eval_scores || {})])) : []
  // 无 QA 报告、无评估分且未被列标记存疑 → 不渲染（草稿/未跑到质检步骤，不占位）
  if (!q?.qa_report && !scoreKeysAll.length && !flagged) return null
  const rep = q?.qa_report
  const evalScores = q?.eval_scores || {}
  const reviewScores = q?.review_eval_scores || {}
  const flaggedLangs = q?.quality_flagged_langs || []
  const scoreKeys = scoreKeysAll

  // 语言 → 「初翻 87.5 · 校对 90.2」；不达标语言加前缀
  const fmtScore = (lc: string): string => {
    const parts: string[] = []
    if (typeof evalScores[lc] === 'number') parts.push(`${t('tk.evalInitial')} ${evalScores[lc].toFixed(1)}`)
    if (typeof reviewScores[lc] === 'number') parts.push(`${t('tk.evalReview')} ${reviewScores[lc].toFixed(1)}`)
    return parts.join(' · ')
  }

  return (
    <div style={{ marginTop: 12, borderTop: '1px solid var(--npz-line)', paddingTop: 10 }}>
      <div style={{ fontSize: 15, fontWeight: 600, marginBottom: 6 }}>{t('tk.qaTitle')}</div>

      {rep && (
        <>
          <div style={{ fontSize: 14, display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
            <span style={badgeStyle(rep.pass ? 'rgba(231,233,234,0.10)' : 'rgba(229,72,77,0.10)', rep.pass ? '#E7E9EA' : '#E5484D')}>
              {rep.pass ? `${t('tk.qaPass')}` : `${t('tk.qaFail')}`}
            </span>
            <span style={{ color: 'var(--lc-text-2)' }}>{tpl('tk.qaSummary', { errors: rep.errors, warnings: rep.warnings })}</span>
          </div>
          {rep.errors > 0 && (
            <div style={{ fontSize: 13.5, color: 'var(--lc-danger)', marginTop: 6, lineHeight: 1.5 }}><Icon n="alert" /> {t('tk.qaErrorNote')}</div>
          )}
          {rep.issues && rep.issues.length > 0 ? (
            <div style={{ marginTop: 8, maxHeight: 180, overflowY: 'auto', border: '1.2px solid var(--npz-line)', borderRadius: 6 }}>
              {rep.issues.map((it: QAReportIssue, i: number) => (
                <div key={`${it.lang}-${it.rule}-${i}`}
                     style={{ display: 'flex', gap: 6, alignItems: 'flex-start', padding: '5px 8px', fontSize: 13.5, borderTop: i ? '1px solid var(--npz-line)' : 'none' }}>
                  <span style={badgeStyle('rgba(231,233,234,0.16)', 'var(--lc-text-2)')}>{langLabel(it.lang, lang)}</span>
                  <span style={badgeStyle('rgba(231,233,234,0.16)', 'var(--lc-text-2)')}>{qaRuleLabel(it.rule)}</span>
                  <span style={badgeStyle(it.level === 'error' ? 'rgba(229,72,77,0.10)' : 'rgba(210,153,34,0.10)', it.level === 'error' ? '#E5484D' : '#D29922')}>
                    {it.level === 'error' ? t('tk.qaLevelError') : t('tk.qaLevelWarning')}
                  </span>
                  <span style={{ flex: 1, color: 'var(--lc-text-2)', wordBreak: 'break-word' }}>{it.detail}</span>
                </div>
              ))}
            </div>
          ) : (
            <div style={{ fontSize: 13.5, color: '#E7E9EA', marginTop: 6 }}>{t('tk.qaNoIssues')}</div>
          )}
        </>
      )}

      {scoreKeys.length > 0 && (
        <div style={{ marginTop: 10 }}>
          <div style={{ fontSize: 14, color: 'var(--lc-text-2)', marginBottom: 4 }}>{t('tk.evalScores')}</div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
            {scoreKeys.map((lc) => (
              <div key={lc} style={{ fontSize: 13.5, display: 'flex', gap: 6, alignItems: 'center' }}>
                <span style={badgeStyle('rgba(231,233,234,0.16)', 'var(--lc-text-2)')}>
                  {langLabel(lc, lang)}
                </span>
                <span style={{ color: flaggedLangs.includes(lc) ? 'var(--lc-warn)' : 'var(--lc-text-2)' }}>{fmtScore(lc)}</span>
              </div>
            ))}
          </div>
        </div>
      )}

      {(flaggedLangs.length > 0 || flagged) && (
        <div style={{ fontSize: 13.5, color: 'var(--lc-warn, #D29922)', marginTop: 8, lineHeight: 1.5 }}><Icon n="alert" /> {t('tk.qaFlaggedTip')}</div>
      )}
    </div>
  )
}

// ============ ★ 2026-10-26 追加裁决九-1：详情面「上游那一族」诚实块 ============
// 背景：上游整条不通／个别行拿不回东西，过去只活在日志与来源列里，客户在工单详情上
//   看见的是"完成了"——那是把失败读数写成成功读数。现在这一面直接出栈、直接渲染：
//   哪一语种、哪一档、几行。
// 三条渲染纪律（AGENTS §一·19）：
//   ① **空值口径**：四个键（sources/unresolved_lines/upstream_dead_lines/truncated_lines）
//      没有回填时**整个不出现**（Go 侧 omitempty）⇒ 读不到＝这一单没有未译出行，
//      整块不渲染；**禁止**凭空渲染一句"0 行未译出"的空态话。
//   ② **三档各一句**（上游断／输出被截断／补译后仍无可用输出），混成一句"部分未译出"
//      是把归因藏起来——三档成因与补救动作不同，方案里明令禁止混写。
//   ③ **只报事实、零承诺**：本仓无人工复核环节，文案里不许出现"人工/复核/请稍后重试/
//      我们会跟进"之类（词典值即口径，代码侧不拼接任何承诺句）。
// 视觉零新增：复用质检区块同款标题/行内样式与 Icon n="alert"（tk-degraded 横幅那一档）。
function UpstreamNoticeBlock({ q, lang }: { q?: TicketQuality; lang: string }) {
  const unresolved = q?.unresolved_lines || {}
  const deadMap = q?.upstream_dead_lines || {}
  const truncMap = q?.truncated_lines || {}
  const sourcesMap = q?.sources || {}
  // 逐语种判据只看 unresolved_lines（总数档）：三档明细缺哪档就少报哪句，不虚报
  const upstreamLangs = Object.keys(unresolved).filter((lc) => (unresolved[lc] || 0) > 0)
  if (!(upstreamLangs.length > 0)) return null
  return (
    <div data-testid="tk-upstream" style={{ marginTop: 12, borderTop: '1px solid var(--npz-line)', paddingTop: 10 }}>
      <div style={{ fontSize: 15, fontWeight: 600, marginBottom: 6 }}>{t('tk.upstreamTitle')}</div>
      {upstreamLangs.map((lc) => {
        const total = unresolved[lc] || 0
        const dead = deadMap[lc] || 0
        const trunc = truncMap[lc] || 0
        // 补译多轮仍无可用输出＝总数里除去上游断与截断的余量（负数钳 0，读数诚实优先于凑数）
        const notUsable = Math.max(0, total - dead - trunc)
        const langName = langLabel(lc, lang)
        const src = sourcesMap[lc]
        return (
          <div key={lc} style={{ marginBottom: 4 }}>
            {src ? (
              <div style={{ fontSize: 13.5, color: 'var(--lc-text-2)', lineHeight: 1.5 }}>
                {langName} · {ticketSourceLabel(src)}
              </div>
            ) : null}
            {dead > 0 && (
              <div style={{ fontSize: 13.5, color: 'var(--lc-warn, #D29922)', lineHeight: 1.5 }}>
                <Icon n="alert" /> {tpl('tk.upstreamDead', { lang: langName, n: dead })}
              </div>
            )}
            {trunc > 0 && (
              <div style={{ fontSize: 13.5, color: 'var(--lc-warn, #D29922)', lineHeight: 1.5 }}>
                <Icon n="alert" /> {tpl('tk.upstreamTruncated', { lang: langName, n: trunc })}
              </div>
            )}
            {notUsable > 0 && (
              <div style={{ fontSize: 13.5, color: 'var(--lc-warn, #D29922)', lineHeight: 1.5 }}>
                <Icon n="alert" /> {tpl('tk.upstreamNotUsable', { lang: langName, n: notUsable })}
              </div>
            )}
          </div>
        )
      })}
    </div>
  )
}

// ============ ★ 2026-11-03 合规闸批：详情面「内容合规跳过」诚实块 ============
// 背景：工单通道接入内容合规闸之后，命中禁词的那**处**按用户裁决**跳过翻译**（不是整单拒、
//   不是留白），交付位＝原文。过去这件事只活在审计与日志里，客户在详情页看到的是"完成了"，
//   拿到文档才发现某一句没翻——那是把设计给客户看成缺陷（AGENTS §19 族二那条
//   「把不是缺陷的事给客户看」的反面：**该说的话一个字都不许省**）。
// 四条渲染纪律：
//   ① **空值口径与上游块同源**：两个键没跳过时整条不出现（Go 侧 omitempty）⇒ 整块不渲染，
//      **禁止**凭空造一句"0 处跳过"的空态话（那会让每张干净工单都长出一节噪音）；
//   ② **处置说明只渲染接口下发的 `lead`**，前端**一个字都不抄**：服务端 `.md` 尾节与这里
//      是同一句话的两个渲染面，措辞的真值住在 `engine.SensitiveSkippedLead`，
//      在 TS 里再写一份＝第二个事实源（§一·5 那条"两处面是同一句话"的裁决手法）。
//      负向锁：本文件不许出现那句中文（配正向对照＝`item.lead` 真被渲染出来）；
//   ③ **词面必须点名**（用户裁决②）：输入侧带 `terms` 就逐条列出来，输出侧刻意不回显
//      （`terms` 缺省），此时只报行号——不为凑格式去猜一个词出来；
//   ④ **只报事实、零承诺**：本仓无人工复核环节（§19 用户明令），措辞一律取词典真值。
// 视觉零新增：复用上游块同款标题/行内样式与 Icon n="alert"。
function ComplianceNoticeBlock({ q, lang }: { q?: TicketQuality; lang: string }) {
  const skippedMap = q?.compliance_skipped || {}
  const items = q?.compliance_items || []
  const langs = Object.keys(skippedMap).filter((lc) => (skippedMap[lc] || 0) > 0)
  // 两半任一非空即渲染：`compliance_skipped` 是计数真值，`compliance_items` 是逐条素材。
  // 只读计数会在"计数有而明细缺"的历史单上整块消失（那正是最该说清的一单）。
  if (!(langs.length > 0) && !(items.length > 0)) return null
  return (
    <div data-testid="tk-compliance" style={{ marginTop: 12, borderTop: '1px solid var(--npz-line)', paddingTop: 10 }}>
      <div style={{ fontSize: 15, fontWeight: 600, marginBottom: 6 }}>{t('tk.complianceTitle')}</div>
      {langs.map((lc) => (
        <div key={lc} style={{ fontSize: 13.5, color: 'var(--lc-text-2)', lineHeight: 1.5 }}>
          {tpl('tk.complianceLangFmt', { lang: langLabel(lc, lang), n: skippedMap[lc] || 0 })}
        </div>
      ))}
      {items.map((it, i) => (
        <div key={`${it.lang}-${it.line}-${it.side}-${i}`} data-testid="tk-compliance-item" style={{ marginTop: 4 }}>
          <div style={{ fontSize: 13.5, fontWeight: 600, color: 'var(--lc-text-1)' }}>
            {tpl('tk.complianceItemLine', { lang: langLabel(it.lang, lang), line: it.line })}
            {it.terms && it.terms.length > 0
              ? ' · ' + tpl('tk.complianceItemTerms', { terms: it.terms.join('、') })
              : ''}
          </div>
          {/* 处置说明＝接口原文（唯一事实源），前端不许改写、不许补承诺句 */}
          {it.lead ? (
            <div style={{ fontSize: 13.5, color: 'var(--lc-warn, #D29922)', lineHeight: 1.5 }}>
              <Icon n="alert" /> {it.lead}
            </div>
          ) : null}
        </div>
      ))}
    </div>
  )
}

// ============ ★ 任务 #43（2026-09-22）：自绘弹窗无障碍收口 ============
// 背景：全量 UAT §4.2 实测「a11y 仅剩 1 处真缺口」即本页两处 tk-overlay 自绘弹窗——
//   既没有 role/aria-modal（读屏不知道进入模态），也不能 Esc 关闭、Tab 会跑到弹窗背后的列表按钮上、
//   关闭后焦点掉回 document.body（键盘用户被迫从头 Tab 回来）。
// 为什么不直接薄委托 ui/langcross 的 Dialog：
//   ① 进度气泡是纯信息卡，Dialog 强制渲染「取消/确定」动作条且宽度固定 440，套进来就是行为变更；
//   ② 现成 Dialog/Drawer 只做到「Esc + 初始聚焦取消按钮」，**Tab 焦点圈定与关闭后焦点归还全仓无实现可复用**
//      （grep role="dialog" 命中 Dialog/Drawer/KbUploadDialog 三处，均无 trap）。
//   故此处按同一 aria 口径（role=dialog + aria-modal + aria-labelledby + Esc 走 onClose）
//   补齐缺失的三件事，并让本页两个弹窗共用同一个实现（TkDialog），不再各写一份。

// 弹窗内可聚焦元素：与浏览器 Tab 序列一致的元素集合（自绘弹窗里有原生 input/textarea）
const DIALOG_FOCUSABLE = 'a[href],button:not([disabled]),input:not([disabled]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"])'

// useDialogA11y：挂载时把焦点送进弹窗、Tab 圈定在弹窗内、Esc 关闭、卸载后焦点归还触发元素。
// 依赖数组只放 ref —— 弹窗开关由父级条件渲染控制（开=挂载、关=卸载），生命周期即模态生命周期，
// 不能随父级重渲染重绑监听（进度气泡每 3s 轮询刷新 detail，会不停摘挂 keydown）。
function useDialogA11y(panelRef: RefObject<HTMLElement>, onClose: () => void) {
  // onClose 用 ref 透传：避免闭包捕获首次渲染的回调（父级 state 变化后就是过期函数）
  const closeRef = useRef(onClose)
  closeRef.current = onClose

  useEffect(() => {
    const panel = panelRef.current
    if (!panel) return
    // 打开前的焦点元素：多为列表行内的「进度」/「反馈」链接，关闭后原路归还
    const opener = document.activeElement instanceof HTMLElement ? document.activeElement : null
    panel.focus()

    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') { e.stopPropagation(); closeRef.current(); return }
      if (e.key !== 'Tab') return
      const items = Array.from(panel.querySelectorAll<HTMLElement>(DIALOG_FOCUSABLE))
        .filter((el) => !el.hasAttribute('hidden') && el.getAttribute('aria-hidden') !== 'true')
      // 无可聚焦内容（纯信息气泡）：焦点留在面板自身，Tab 不外逃
      if (!items.length) { e.preventDefault(); panel.focus(); return }
      const first = items[0]
      const last = items[items.length - 1]
      const active = document.activeElement
      if (!panel.contains(active)) { e.preventDefault(); first.focus(); return } // 焦点被外部抢走，拉回弹窗
      if (e.shiftKey && (active === first || active === panel)) { e.preventDefault(); last.focus() }
      else if (!e.shiftKey && active === last) { e.preventDefault(); first.focus() }
    }
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('keydown', onKey)
      // 关闭后归还焦点：元素可能因列表刷新被卸载，此时不强塞（否则会 focus 到失效节点）
      if (opener && opener.isConnected) opener.focus()
    }
  }, [panelRef])
}

// TkDialog：本页自绘弹窗的唯一实现（进度气泡 / 工单反馈共用）
function TkDialog({ title, width, testid, onClose, children }: {
  title: ReactNode
  width?: number
  testid: string
  onClose: () => void
  children: ReactNode
}) {
  const panelRef = useRef<HTMLDivElement>(null)
  const titleId = useId() // aria-labelledby 指向标题节点，读屏进入弹窗即报出标题
  useDialogA11y(panelRef, onClose)
  return (
    <div className="tk-overlay" onMouseDown={(e) => { if (e.target === e.currentTarget) onClose() }}>
      <div ref={panelRef} className="tk-dialog" data-testid={testid} style={{ width }}
           role="dialog" aria-modal="true" aria-labelledby={titleId} tabIndex={-1}>
        <div className="tk-dialog__title" id={titleId}>{title}</div>
        {children}
      </div>
    </div>
  )
}

// 默认导出组件：翻译工单页，提供建单、工单列表、进度气泡与反馈（等价 Vue TicketsPage）
export default function TicketsPage() {
  const lang = useLang()
  // 质量模式与交付方式：初值从 localStorage 取，只在首次挂载读一次——之后以 state 为准，
  // onChange 里 setItem 写回；没有 storage 事件监听，所以跨标签页不同步（下次进入本页才生效）。
  // 注意 translate_mode 与聊天窗共用同一个键，但两页的缺省值不同：工单页缺省 fast，聊天窗缺省 pro。
  const [mode, setMode] = useState<'text' | 'file'>('text')
  const [qualityMode, setQualityMode] = useState<string>(localStorage.getItem('translate_mode') || 'fast')
  const [title, setTitle] = useState('')
  const [text, setText] = useState('')
  const [files, setFiles] = useState<File[]>([])
  const [langs, setLangs] = useState<string[]>(['en'])
  const [creating, setCreating] = useState(false)
  // 「媒介产物说明」横幅：图片/音频进翻译管线时，告诉客户系统要做什么、产物是什么格式。
  // ★ 2026-10-14 P1c 接线：后端已经分别为两类素材跑了 OCR（P1a）与 ASR 转写（P2），
  //   但**交付形态不是原格式**（★ 2026-10-30 口径：图片＝原位译后图＋译文 .md；
  //   音频＝同容器译后配音＋译文 .md 两件，字幕与原音频副本不再随包）。
  //   不说清楚，客户下载完会以为"翻错了/少了一页"。这类"交付即误会"比功能缺陷更难发现。
  const mediaHint = (() => {
    const exts = files.map((f) => '.' + (f.name.split('.').pop() || '').toLowerCase())
    const img: readonly string[] = IMAGE_EXTS
    const aud: readonly string[] = AUDIO_EXTS
    if (exts.some((e) => img.includes(e))) return { kind: 'image' as const, key: 'tk.mediaHintImage' }
    if (exts.some((e) => aud.includes(e))) return { kind: 'audio' as const, key: 'tk.mediaHintAudio' }
    return null
  })()
  // ★ 缩翻（任务7）：勾选后输入最长字符限制，提示模型精简输出
  const [condenseOn, setCondenseOn] = useState(false)
  const [condenseMax, setCondenseMax] = useState(200)
  // ★ 工单双模式（2026-09-13）：交付方式 restore 还原文件模式（默认）/ text 纯文案模式
  const [delivery, setDelivery] = useState<string>(localStorage.getItem('ticket_delivery') || 'restore')

  // ★ 2026-10-30（D-5）即时翻译「带文件跳工单」：工作台把超限文件写进一次性交接槽，
  //   这里挂载时**读一次就删**（lib/instantTicketHandoff.ts 的口径，读侧负责清键）。
  //   · 有内联数据 ⇒ 重建 File 直接进待上传清单，客户不用再选一遍；
  //   · 只有元数据（文件太大/存储不可用）⇒ 点名文件请客户重选，绝不拼一个 0 字节的假 File；
  //   · 任何情况下都以**建单页自己的校验**为准（不绕过 validateTranslateFile）。
  useEffect(() => {
    const h = readInstantTicketHandoffOnce()
    if (!h) return
    setMode('file')
    // 交接来的都是即时翻译收不下的媒体件（图片/录音）⇒ 必须是还原模式；
    // 若客户上次把交付方式存成了「纯文案」，沿用会把它判成不支持（纯文案只收文本格式）。
    setDelivery('restore')
    try { localStorage.setItem('ticket_delivery', 'restore') } catch { /* 存储满静默 */ }
    setTitle((cur) => cur || h.name.replace(/\.[^./\\]+$/, ''))
    const f = fileFromHandoff(h)
    if (!f) {
      toastError(tpl('tk.instantReselect', { name: h.name }))
      return
    }
    // 以建单页自己的校验为准（不绕过 validateTranslateFile）；走还原模式的格式集
    const reason = validateTranslateFile(f, false)
    if (reason) { toastError(reason); return }
    setFiles((prev) => [...prev, f])
    // 只跑一次：交接槽已经删掉，重跑也读不到东西；用空依赖避免交付方式切换时重复加文件。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // ★ 2026-10-16 能力门：服务端识别能力快照（探针全站一份，见 api/voiceCapability.ts）。
  //   null（探不到）⇒ 放行，与另两个消费点同档（fail-open：探针坏了不该摘产品入口）。
  const cap = useVoiceCapability()
  // 收门后的 accept：ocr=false 摘掉八个图片后缀、asr=false 摘掉七个音频后缀。
  //   ★ 与后端 fileproc 的准入是两件事：这里收的是"这台机器现在能不能处理"，
  //   后端那份清单管"这个格式受不受支持"（translateFormats.lock.test.ts 钉住的是那份**清单内容**，
  //   本处只是按能力过滤它，不新增/删除清单项）。
  const fileAccept = useMemo(() => {
    const drop = new Set<string>()
    if (cap.ocr === false) for (const e of IMAGE_EXTS) drop.add(e)
    if (cap.asr === false) for (const e of AUDIO_EXTS) drop.add(e)
    const base: readonly string[] = delivery === 'text'
      ? [...TRANSLATE_FILE_EXTS, ...TEXT_DELIVERY_ONLY_EXTS]
      : TRANSLATE_FILE_EXTS
    const kept = base.filter((e) => !drop.has(e))
    // 一个都不剩不可能（文本类永远在），保底回退到原常量：accept 为空串＝浏览器认为"任何文件都能选"
    return kept.length ? kept.join(',') : (delivery === 'text' ? TEXT_DELIVERY_ACCEPT : TRANSLATE_FILE_ACCEPT)
  }, [cap.ocr, cap.asr, delivery])

  const [tickets, setTickets] = useState<Ticket[]>([])
  // ★ 2026-11-04 体验批 A5：取数失败时不许只留上一轮数据或通用空表——
  //   这里存一句「为什么空」的原因，配合 data-testid="tk-list-load-error" 出声。
  const [loadError, setLoadError] = useState<string | null>(null)
  const [detail, setDetail] = useState<TicketResp | null>(null)
  const [usageTicket, setUsageTicket] = useState<Ticket | null>(null)
  const [downloadingId, setDownloadingId] = useState<number | null>(null)
  // ★ 2026-10-19 §五#2：下载字节进度（null＝不在下载）。total=0 表示服务端没给 Content-Length。
  const [dlProgress, setDlProgress] = useState<{ received: number; total: number } | null>(null)

  // 反馈弹窗目标（已完成工单）
  const [feedbackTarget, setFeedbackTarget] = useState<{ type: 'ticket'; ticket_id: number; mode: string } | null>(null)

  // 详情轮询定时器句柄（列表轮询改用 ref + 一次性 effect，不再持有句柄）
  const detailTimer = useRef<number | null>(null)

  // 目标语言逗号拼接串（空时回退 en），随建单请求提交
  // 回退项：LangChips 允许把已选语言删到 0 个，这里兜住，建单不至于带一个空目标语言串
  const langsJoined = langs.length ? langs.join(',') : 'en'

  // 列表是否已被档位封顶（★ A5：has_more 由后端按"本页打满生效档"给，前端不拿 total 自己算）
  const [listCapped, setListCapped] = useState<{ more: boolean; limit: number; total: number }>({ more: false, limit: 0, total: 0 })

  // 拉取我的工单列表
  // ★ 2026-11-04 体验批 A5：旧写法 `try { ... } catch { /* 忽略 */ }` 把失败吞成
  //   "一张没有提示的空列表"——工单页最常用的就是这一屏，用户分不清"我还没建单"与"后端没答上来"
  //   （后端 F-64② 已把失败改成 500，前端这半边必须接住，否则那条诚实化只到 HTTP 层为止）。
  //   现走 runGuarded：失败弹后端原文，成功才覆盖列表与封顶读数。
  const load = useCallback(async () => {
    const r = await runGuarded(() => myTickets(), {
      // ★ A5：runGuarded 默认那声 toast **不许吞**——onError 里原样复刻一次（同一句原文），
      //   同时把列表清空并落到「带原因的空态」；成功路径再清掉空态。
      onError: (msg) => {
        toastError(msg)
        setTickets([])
        setLoadError(msg)
      },
    })
    if (r?.success) {
      setTickets(r.tickets || [])
      setListCapped({ more: !!r.has_more, limit: Number(r.limit ?? 0), total: Number(r.total ?? 0) })
      setLoadError(null)
    } else if (r && !r.success) {
      // 业务失败信封（HTTP 200 + success:false）同样不许留上一轮数据
      setTickets([])
      setLoadError((r as { message?: string }).message || t('tk.edLoadFail'))
    }
  }, [])

  // ★ 保持最新 tickets 供定时器读取（不随 load 重建，避免 effect 循环触发高频请求）
  const ticketsRef = useRef(tickets)
  ticketsRef.current = tickets

  // 列表轮询：存在排队/进行中工单且页面可见时每 5s 刷新
  // 仅在页面可见且存在活跃工单时才刷新列表
  // 定时器只建一次（deps 是稳定的 load）：活跃与否改从 ticketsRef 现读，
  // 若把 tickets 放进 deps，每 5s 的 setTickets 都会重建 effect、把计时器清零重计，节奏永远对不齐。
  useEffect(() => {
    void load()
    const iv = window.setInterval(() => {
      if (document.hidden) return // 切到别的标签页就不刷，回来下一个 5s 周期自动续上（无需 visibilitychange 监听）
      if (ticketsRef.current.some((x) => ['queued', 'in_progress'].includes(x.status))) void load()
    }, 5000)
    return () => { window.clearInterval(iv) }
  }, [load])

  // 详情轮询：打开气泡期间每 3s 刷新；工单完成自动停止
  // ★ E6：轮询回调经 ref 读取当前工单 id——旧实现闭包捕获 startDetailPoll 创建时刻的
  //   detail（打开详情时往往还是 null），轮询永远空转不刷新。
  // detail 一变就把 id 推进 ref（进度气泡每 3s setDetail 一次，等于持续喂 id）
  const detailIdRef = useRef<number | null>(null)
  useEffect(() => { detailIdRef.current = detail?.ticket?.id ?? null }, [detail])
  const startDetailPoll = useCallback(() => {
    // 先停再起：同一时刻只留一个 3s 计时器（点开工单 A 再点 B 不会叠成两份轮询）
    // stopDetailPoll 是后文才声明的 const——这里引用它发生在渲染之后的调用时机，不受 TDZ 影响
    stopDetailPoll()
    detailTimer.current = window.setInterval(async () => {
      const id = detailIdRef.current
      if (!id || document.hidden) return // 页面切到后台就空转，不浪费请求（工单还在跑，回来继续）
      const r = await ticketDetail(id)
      // 不套 try/catch：单次请求异常就当这一轮没刷到，3s 后下一轮重试（详情是幂等读，无需退避）
      if (r.success) setDetail(r)
      const stt = r.ticket?.status
      // 离开 queued/in_progress 即停表：终态不会再变，留着定时器只会白打接口
      if (stt && !['queued', 'in_progress'].includes(stt)) stopDetailPoll()
    }, 3000)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []) // deps 为空 = 这个回调只造一次；要读的状态全走 ref，重建反而会丢掉正在跑的计时器

  // 停止详情轮询并清理定时器
  const stopDetailPoll = useCallback(() => {
    if (detailTimer.current) { window.clearInterval(detailTimer.current); detailTimer.current = null }
  }, [])

  useEffect(() => () => stopDetailPoll(), [stopDetailPoll])

  // 进度百分比：优先 detail.progress，否则按步骤锚点
  // 综合各阶段状态与文件回写进度计算整体百分比
  const ticketProgress = (): number | null => {
    if (!detail) return null // 没打开气泡时返回 null，让上层直接不渲染进度条（而不是画一根 0%）
    if (typeof (detail as any).progress === 'number') return (detail as any).progress
    const st = (detail.states as any[]) || [] // states 在类型里是 unknown[]，此处按 step/status 取用
    const fs = (detail as any).files || []
    const tk = (detail.ticket as any) || {}
    if (tk.status === 'completed') return 100
    // 起步值：排队 10%、执行中 5%——保证进度条一开始就不是空棍，视觉上先「动起来了」
    let pct = tk.status === 'queued' ? 10 : 5
    for (const x of st) {
      const w = STEP_WEIGHT[x.step]
      if (!w) continue
      // 只取最大权重：步骤不按顺序回报（或个别 skipped）时百分比也不会倒退
      if (x.status === 'success' || x.status === 'skipped') pct = Math.max(pct, w)
      // 进行中的步骤按权重减 10 当作当前进度（比上一完成步骤更靠前，最低 10%），体现「正在做」
      else if (x.status === 'running') pct = Math.max(pct, w - 10 > 10 ? w - 10 : w)
    }
    // 任一文件已有 result_path 或 error（即这一份已跑到终点，不论成败）就把进度抬到 80% 档：
    // 文件链路的 writeback 锚点也是 80，这里等价补一份兜底，防 states 缺记录时进度卡在个位数
    if (fs.some((f: any) => f.result_path || f.error)) pct = Math.max(pct, 80)
    return Math.min(100, Math.max(0, pct)) // 末尾夹一次，防权重表被改出越界值
  }

  // 当前正在执行的步骤名
  // 返回进度气泡标题处展示的当前/已完成步骤文案
  const currentStepLabel = (): string => {
    const st = (detail?.states as any[]) || []
    const running = st.find((x) => x.status === 'running')
    if (running) return stepName(running.step)
    const fs = (detail as any)?.files || []
    if (fs.length) {
      const done = fs.filter((f: any) => f.result_path || f.error).length
      return tpl('tk.filesDone', { done, total: fs.length })
    }
    return ''
  }

  // 状态中文标签（使用 tk.st* i18n）
  // 将工单状态键映射为界面中文展示
  const statusLabel = (s: string): string => {
    switch (s) {
      case 'queued': return t('tk.stQueued')
      case 'in_progress': return t('tk.stRunning')
      case 'pending_approval': return t('tk.stPending')
      case 'approved': return t('tk.stApproved')
      case 'rejected': return t('tk.stRejected')
      case 'completed': return t('tk.stCompleted')
      case 'cancelled': return t('tk.stCancelled')
      default: return s || '—'
    }
  }

  // 处理多文件选择：按名称+大小去重后并入已选列表
  function onFileSelect(e: React.ChangeEvent<HTMLInputElement>) {
    const list = Array.from(e.target.files || [])
    if (!list.length) return
    // 去重键用 name+size 而非 name（同名不同尺寸是两份文件），也与下面 chip 的 React key 同口径
    const exist = new Set(files.map((f) => f.name + f.size))
    const next = [...files]
    for (const f of list) {
      // ★ 2026-10-16 能力门：accept 只是选择框的过滤器（客户把筛选切到「所有文件」就能选进来），
      //   所以被禁用那一类必须在这里再拒一次——否则坏体验会挪到"建单后等一会儿才失败"。
      const ext = '.' + (f.name.split('.').pop() || '').toLowerCase()
      if (cap.ocr === false && (IMAGE_EXTS as readonly string[]).includes(ext)) { toastError(t('tk.mediaNoOcr')); continue }
      if (cap.asr === false && (AUDIO_EXTS as readonly string[]).includes(ext)) { toastError(t('tk.mediaNoAsr')); continue }
      // 逐个校验：不合规的弹一条 toast 后 continue（不清空整批，其余文件照收）；
      // 纯文案模式允许的格式集与还原模式不同，故把 delivery 传进去决定白名单
      const reason = validateTranslateFile(f, delivery === 'text')
      if (reason) { toastError(reason); continue }
      if (!exist.has(f.name + f.size)) { next.push(f); exist.add(f.name + f.size) }
    }
    setFiles(next)
    e.target.value = '' // 清空 input：否则再选同一份文件不会触发 change（列表看起来"点了没反应"）
  }
  // 按索引移除一个待上传文件
  function removeFileAt(i: number) { setFiles((prev) => prev.filter((_, idx) => idx !== i)) }

  // 创建工单：文本模式或文件模式二选一，调用对应建单接口后刷新列表
  async function create() {
    if (creating) return // 防重入：建单接口非幂等，双击会造出两张工单
    setCreating(true)
    try {
      let r: TicketResp
      // 缩翻未勾选或填了 0 → max_length 传 0（后端把 0 当「不限制」）
      const maxLength = condenseOn && condenseMax > 0 ? condenseMax : 0
      if (mode === 'text') {
        // 校验不通过直接 return，靠 finally 复位 creating——否则按钮会永久停在「提交中」置灰态
        if (!text.trim()) return
        r = await ticketCreate({
          // ★ ⑬（2026-10-10 批3 前端半）：建单不再伪造缺省标题——空标题就传空串（:454 文件模式
          //   早已是纯 trim 口径，两路对齐）；「看起来的工单名」由列表渲染层的显示兜底负责，
          //   数据库里存什么就是什么（后端半：工单号回填由后端代理负责，不在本仓）。
          title: title.trim(),
          source_text: text,
          target_langs: langsJoined,
          mode: qualityMode,
          max_length: maxLength,
        })
      } else {
        if (!files.length) return
        // 传浅拷贝而不是 state 里的数组本体：不把 React 持有的引用交出去，下游再怎么处理都不会影响 state
        r = await ticketCreateFile([...files], { title: title.trim(), target_langs: langsJoined, mode: qualityMode, max_length: maxLength, delivery })
      }
      if (!r.success) { toastError(r.message || t('tk.createFail')); setCreating(false); return }
      // 成功后只清输入，不清语言/模式/交付方式：连续建单时这些是高频重复项
      setTitle(''); setText(''); setFiles([])
      void load()
    } catch (e: any) {
      toastError(e?.message || t('tk.createFail'))
    } finally { setCreating(false) }
  }

  // 运行草稿态工单
    // ★ E10：网络/超时异常同样可见（旧实现仅业务失败提示，异常被 unhandled rejection 吞）
  async function run(row: Ticket) {
    const r = await runGuarded(() => ticketRun(row.id), { fallback: t('tk.runFail') })
    if (!r) return
    if (!r.success) { toastError(r.message || t('tk.runFail')); return }
    void load()
  }
  // 取消排队/进行中的工单（需确认；确认按钮置文案「确认取消」避免与弹窗取消同级歧义）
  async function cancelTicket(row: Ticket) {
    if (!(await confirmDialog({ body: tpl('tk.cancelConfirm', { no: row.ticket_no || row.id }), confirmText: t('tk.confirmCancelAction') }))) return
    const r = await runGuarded(() => ticketCancel(row.id), { fallback: t('tk.opFail') })
    if (!r) return
    if (!r.success) { toastError(r.message || t('tk.opFail')); return }
    void load()
  }
  // 删除已完成/已取消的工单（需确认）
  async function deleteTicket(row: Ticket) {
    if (!(await confirmDialog({ body: tpl('tk.deleteConfirm', { no: row.ticket_no }), confirmText: t('tk.confirmDeleteAction') }))) return
    const r = await runGuarded(() => ticketDelete(row.id), { fallback: t('tk.opFail') })
    if (!r) return
    if (!r.success) { toastError(r.message || t('tk.opFail')); return }
    void load()
  }
  // ★ 2026-10-19 §五#2：两种失败分开报——network（这一跳没走完，可重试）vs broken（真坏了）。
  function downloadErrMsg(e: any): string {
    // ★ 2026-10-19 §五#2：两种失败分开报——network（这一跳没走完，可重试）vs broken（真坏了）。
    //   键已进 12 语种词典（本批收尾补译），走 t/tpl 取词；别再退回带中文兜底的 textOr/tplOr
    //   （那样 parity F2 的中文字面量扫描会把这句当成漏译残渣）。
    if (e instanceof DownloadError && e.kind === 'network') {
      const kb = e.received ? Math.max(1, Math.round(e.received / 1024)) : 0
      return kb
        ? tpl('tk.downloadInterruptedAt', { n: kb })
        : t('tk.downloadInterrupted')
    }
    return e?.message || t('tk.downloadFail')
  }
  // 下载工单结果（带防重入标记）
  async function download(row: Ticket, fileId?: number) {
    if (downloadingId !== null) return
    // 全局单飞（不是按行标记）：同一时刻只允许一个下载在途，其余行的按钮保持原样不可点进第二单
    setDownloadingId(row.id)
    setDlProgress(null)
    try {
      await ticketDownload(row.id, { fileId, onProgress: (received, total) => setDlProgress({ received, total }) })
    } catch (e: any) { toastError(downloadErrMsg(e)) }
    finally { setDownloadingId(null); setDlProgress(null) } // finally：blob 失败也要解锁，否则整页下载按钮永久置灰
  }
  // ★ 工单双模式（2026-09-13）：仅下载译文纯文案（.md，不取还原产物）
  // 与 download 共用 downloadingId：两条下载路径互斥，不会同时拉两份 blob
  async function downloadText(row: Ticket) {
    if (downloadingId !== null) return
    setDownloadingId(row.id)
    setDlProgress(null)
    try {
      await ticketDownload(row.id, { fmt: 'text', onProgress: (received, total) => setDlProgress({ received, total }) })
    } catch (e: any) { toastError(downloadErrMsg(e)) }
    finally { setDownloadingId(null); setDlProgress(null) }
  }

  // ★ 2026-11-04 §5.2/§5.4-B2：行内取**单件产物**（原格式那一颗钮走这里，产物 id 来自列表的 artifact_summary）。
  // 与 download / downloadText 共用 downloadingId 那把全局单飞锁——三条下载路径互斥，
  // 不会同时拉两份 blob，也不会出现"整包还在流、行内单件又开一路"的并发下载。
  async function rowArtifactDl(row: Ticket, aid: number) {
    if (downloadingId !== null || !aid) return
    setDownloadingId(row.id)
    setDlProgress(null)
    try {
      await ticketArtifactDownload(row.id, aid)
    } catch (e: any) { toastError(downloadErrMsg(e)) }
    finally { setDownloadingId(null); setDlProgress(null) }
  }

  // 展开/收起步骤进度气泡
  // 点击行展开详情并启动轮询，再次点击或同一条已展开则收起
  async function toggleDetail(row: Ticket) {
    // 再点同一条＝收起：必须同时停表，否则关掉的弹窗还在后台每 3s 打详情接口
    if (detail && detail.ticket?.id === row.id) { setDetail(null); stopDetailPoll(); return }
    const r = await ticketDetail(row.id)
    // 拿到结果再开：detailIdRef 就地写入，不等 [detail] 那个 effect（否则首个 3s 周期读不到 id 空转）
    // 请求失败（r.success=false）时什么都不做——不弹窗、不起轮询，列表页保持干净
    // 已知取舍：这里不取消在途请求，快速连点两行时以「最后返回的那一个」为准（后写赢），
    //   轮询计时器不会叠加（startDetailPoll 先停再起），只是弹窗可能先闪一下另一条的详情。
    if (r.success) { setDetail(r); detailIdRef.current = r.ticket?.id ?? null; startDetailPoll() }
  }

  // 打开针对指定工单的反馈弹窗（携带工单 ID 与翻译模式）
  // 设置反馈目标为工单类型，触发反馈弹窗
  function openFeedback(tk: Ticket) {
    setFeedbackTarget({ type: 'ticket', ticket_id: tk.id, mode: (tk as any).mode || 'pro' })
  }

  // ★ 2026-10-21 UAT 收口 M1：模型拒译/未译段回落原文后，客户必须有一条可行动的出路。
  //   动作＝把原单参数回填到建单卡（文本单连原文一起回填，文件单提示重新选择原文件），
  //   不做"一键复跑同一单"：completed 重跑会重复计费，且旧单的产物/注记会被覆盖（见 handleTicketRun 的状态机口径）。
  function reinitiate(tk: Ticket) {
    setMode(tk.file_path ? 'file' : 'text')
    setTitle(tk.title || '')
    setQualityMode(tk.mode === 'pro' ? 'pro' : 'fast')
    setDelivery(tk.delivery === 'text' ? 'text' : 'restore')
    setLangs((tk.target_langs || 'en').split(',').map((x) => x.trim()).filter(Boolean))
    setFiles([])
    if (tk.file_path) {
      setText('')
      toast({ title: t('tk.reinitFileHint'), tone: 'warn' })
    } else {
      setText(tk.source_text || '')
    }
    setDetail(null)
    stopDetailPoll()
    window.setTimeout(() => document.getElementById('tk-create-card')?.scrollIntoView?.({ behavior: 'smooth', block: 'start' }), 0)
  }

  // 当前工单的整体进度百分比、当前步骤文案与状态列表（用于进度气泡展示）
  // 这三个都是「每次渲染现算」的派生值：detail 由 3s 轮询整体替换，没有可缓存的稳定引用，
  // 且计算量只到十来个步骤，不必 useMemo。
  const pct = ticketProgress()
  const stepLabel = currentStepLabel()
  const states = (detail?.states as any[]) || []
  // ★ 2026-10-19 G13：交付件清单（实际产物）——区别于 files（输入件）。字段名假设见 api/tickets.ts。
  const deliverables: TicketDeliverable[] = ((detail?.deliverables || detail?.outputs) as TicketDeliverable[] | undefined) || []
  // ★ 2026-10-30 组5（两段式交付）：按（文件 × 语种）分组的产物清单。
  //   新单（有 artifacts 行）走分组双按钮；历史单（无行）回落旧 deliverables 清单——**不猜、不回填**。
  const artifacts: TicketArtifactItem[] = ((detail?.artifacts as TicketArtifactItem[] | undefined) || [])
  const artifactGroups = (() => {
    const m = new Map<string, TicketArtifactItem[]>()
    for (const a of artifacts) {
      const k = `${a.file_id || 0}|${a.lang || ''}`
      const arr = m.get(k) || []
      arr.push(a)
      m.set(k, arr)
    }
    return Array.from(m.entries()).map(([k, items]) => {
      const [fidStr, lg] = k.split('|')
      return { key: k, fileId: Number(fidStr) || 0, lang: lg, items }
    })
  })()

  // ★ 2026-10-19 G2：退化交付语言（版式还原失败、以纯文案 .md 交付）——过去客户面只有站内信，详情面零露出。
  const degradedLangs: string[] = ((detail?.ticket?.degraded_langs) as string[] | undefined) || []
  // ★ M1：引擎闸门告警（未译段回落原文、结构保真等）过去只进站内信/库列；客户面按条数出声，
  //   原文是运维向中文，不直接铺到 12 语种界面（详情文案仍走词典）。
  const gateWarnings: string[] = ((detail?.ticket?.gate_warnings) as string[] | undefined) || []
  // ★ 2026-09-22：进度弹窗换词动效的演出条件——只有「排队/执行中」才演，
  //   完成/取消/失败等终态立即停（避免演完的动效误导成「还在干活」）。
  //   为什么这里用状态驱动、不用冷启动那套 useWordSwapGate 时长闸门：
  //   闸门解决的是「接口 200ms 就回来、动效只闪一下读不完」；而工单是否还在跑由 status 唯一决定，
  //   套闸门反而会逼着已经完成的工单再演满 3 拍（≈9s）才能关窗。挂载即演、卸载即停即可。
  const progressAnimating = ['queued', 'in_progress'].includes(String(detail?.ticket?.status || ''))

  // ★ 双模式（2026-09-13）：还原模式已完成文件工单若已有纯文案 .md 产物，
  //   进度气泡显示「仅下载译文文案」次级入口（纯文案模式主产物即 .md，不重复显示）
  const canDownloadTextArtifact = (() => {
    const tk = detail?.ticket
    if (!tk || !tk.file_path || tk.status !== 'completed') return false
    if ((tk.delivery || 'restore') === 'text') return false
    return !!(tk as any).text_result_path || (detail?.files || []).some((f: any) => !!f.text_result_path)
  })()

  return (
    <div style={{ maxWidth: 1100, margin: '0 auto', padding: '20px 24px', width: '100%', minWidth: 0 }}>
      <style>{CSS_TK}</style>
      {/* ★ 2026-10-15 用户令：页标题统一 20px/600（与即时翻译框头、对照编辑页同档）——
          此前靠 UA 默认 h2（24px 粗体），与聊天框头 15px 差一大截，同是「页标题」却两副面孔。 */}
      <h2 style={{ margin: '0 0 4px', fontSize: 20, fontWeight: 600 }}>{t('tk.entry')}</h2>
      <p style={{ fontSize: 14, color: 'var(--lc-text-3)', margin: '0 0 12px' }}>{t('tk.createHint')}</p>

      {/* ===== 创建工单 ===== */}
      <div id="tk-create-card" style={{ border: '1.2px solid var(--lc-border-card)', borderRadius: 8, padding: 16, marginBottom: 18 }}>
        {mediaHint && (
          <div style={{ background: 'rgba(210,153,34,0.10)', border: '1.2px solid rgba(210,153,34,0.32)', borderRadius: 8, padding: '8px 12px', marginBottom: 8, fontSize: 14 }}>
            <Icon n="alert" /> {t(mediaHint.key)}
          </div>
        )}
        <h3 style={{ margin: '0 0 10px' }}>{t('tk.createTitle')}</h3>

        <div style={{ display: 'flex', gap: 8, marginBottom: 10 }}>
          <Button variant={mode === 'text' ? 'primary' : 'secondary'} onClick={() => setMode('text')}>{t('tk.modeText')}</Button>
          <Button variant={mode === 'file' ? 'primary' : 'secondary'} onClick={() => setMode('file')}>{t('tk.modeFile')}</Button>
        </div>

        {/* ★ 工单双模式（2026-09-13）：文件工单交付方式——还原文件 / 纯文案 */}
        {mode === 'file' && (
          <div style={{ marginBottom: 10 }}>
            <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
              <span style={{ fontSize: 15, color: 'var(--lc-text-3)' }}>{t('tk.deliveryLabel')}</span>
              <Button size="sm" variant={delivery === 'restore' ? 'primary' : 'secondary'}
                onClick={() => { setDelivery('restore'); localStorage.setItem('ticket_delivery', 'restore') }}>
                {t('tk.deliveryRestore')}
              </Button>
              <Button size="sm" variant={delivery === 'text' ? 'primary' : 'secondary'}
                onClick={() => { setDelivery('text'); localStorage.setItem('ticket_delivery', 'text') }}>
                {t('tk.deliveryText')}
              </Button>
            </div>
            <div style={{ fontSize: 14, color: 'var(--lc-text-3)', marginTop: 4 }}>
              {delivery === 'text' ? t('tk.deliveryTextTip') : t('tk.deliveryRestoreTip')}
            </div>
          </div>
        )}

        {/* data-testid 供 e2e 锚定（★ 任务 #43）：标题/原文两个输入框是本页唯二的文本输入位，
            用 placeholder 当锚点会随 12 语种词典变化而翻红，故给稳定测试标识 */}
        <input className="lc-input" data-testid="tk-title" value={title} onChange={(e) => setTitle(e.target.value)} aria-label={t('tk.titlePlaceholder')} placeholder={t('tk.titlePlaceholder')} style={{ width: '100%', marginBottom: 8 }} />

        {mode === 'text' ? (
          <textarea className="lc-textarea" data-testid="tk-source" rows={4} value={text} onChange={(e) => setText(e.target.value)} aria-label={t('tk.textPlaceholder')} placeholder={t('tk.textPlaceholder')} style={{ width: '100%', minHeight: 110, maxHeight: 360, resize: 'vertical' }} />
        ) : (
          <>
              {/* 拖放区/文件片的面取面板面（= --lc-panel，★ 2026-10-10 新档 #14171C），框线一律走令牌 */}
              <div onClick={() => document.getElementById('tk-file-input')?.click()}
                style={{ border: '1.2px dashed var(--lc-border-input)', borderRadius: 8, padding: 34, textAlign: 'center', cursor: 'pointer', color: 'var(--lc-text-3)', background: 'var(--lc-panel)' }}>
                {/* accept 是本页「这台机器现在能收什么」的对外承诺（服务端缺 OCR/ASR 时摘掉那两类），
                    与后端白名单不是同一件事：后者管格式支不支持，由 translateFormats.lock.test.ts 钉住 */}
                <input id="tk-file-input" type="file" multiple hidden accept={fileAccept} onChange={onFileSelect} />
              <div>{delivery === 'text' ? t('tk.fileHintText') : t('tk.fileHint')}<br /><span style={{ fontSize: 14 }}>{t('tk.multiHint')}</span></div>
            </div>
              {files.length > 0 && (
                <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, marginTop: 8, alignItems: 'center' }}>
                  {files.map((f, idx) => (
                  <div key={f.name + f.size} style={{ display: 'inline-flex', alignItems: 'center', gap: 6, background: 'var(--lc-panel)', border: '1.2px solid var(--lc-border-card)', borderRadius: 8, padding: '3px 10px', fontSize: 14, maxWidth: 320 }}>
                    <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{f.name}</span>
                      <span style={{ color: 'var(--lc-text-3)', fontSize: 13.5 }}>{fmtKB(f.size)}</span>
                    <Link tone="danger" onClick={() => removeFileAt(idx)} aria-label={`${t('common.delete')}: ${f.name}`}><Icon n="close" /></Link>
                  </div>
                ))}
                <div style={{ width: '100%', fontSize: 14, color: 'var(--lc-text-3)' }}>
                  {tpl('tk.filesCount', { n: files.length })} · {(files.reduce((a, f) => a + f.size, 0) / 1024).toFixed(0)} KB
                </div>
              </div>
            )}
          </>
        )}

        {/* ★ 任务⑤（2026-09-15）：已选语言 chip 行（与聊天窗一致，选中结果唯一展示位） */}
        <div style={{ marginTop: 10 }}>
          <LangChips langs={langs} onRemove={setLangs} />
        </div>
        <div style={{ display: 'flex', alignItems: 'center', gap: 10, marginTop: 10, flexWrap: 'wrap' }}>
          <label style={{ fontSize: 15, color: 'var(--lc-text-2)', whiteSpace: 'nowrap' }}>{t('tk.langsLabel')}</label>
          {/* ★ 2026-11-02 收口 TD4（320 档横向溢出 21px 的真身）：这一格原来是 `minWidth: 300, flex: 1`
              ——min-width 是**顶到底**的：容器只剩 279 时它不缩，于是把 `.app-main` 撑出 341 的滚动宽，
              用户看到的是"整页能左右拖"（AGENTS §一·5「宽度不由视口决定的自适应件不许写死度量」同族）。
              修法＝把 300 从**地板**改成**基准**：`flex: '1 1 300px'` ＋ `minWidth: 0`
              ——宽容器里与改前逐字同形（basis 300 且可 grow），只有容器比 300 窄才收缩。
              ⚠️ 别改回 min-width：e2e `ticket_delivery.spec.ts` TD4 会按"越界后代"点名这里。 */}
          <div style={{ flex: '1 1 300px', minWidth: 0 }}>
            <LangMultiSelect value={langs} onChange={setLangs} />
          </div>
          <ModeToggle value={qualityMode as 'fast' | 'pro'} fastFirst
            onChange={(val) => { setQualityMode(val); localStorage.setItem('translate_mode', val) }} />
          {/* ★ 缩翻（任务7）：勾选并输入最长字符限制，提示模型精简输出。
              预留定宽槽位（72px）——勾选只显隐输入框、不改变行宽，避免模式切换/创建按钮位置跳动 */}
          <label style={{ fontSize: 15, color: 'var(--lc-text-2)', display: 'flex', alignItems: 'center', gap: 4, whiteSpace: 'nowrap' }}>
            <input type="checkbox" checked={condenseOn} onChange={(e) => setCondenseOn(e.target.checked)} /> {t('app.condense')}
          </label>
          <div style={{ width: 72, flexShrink: 0 }}>
            {condenseOn && (
              <input type="number" min={1} max={10000} value={condenseMax}
                onChange={(e) => setCondenseMax(parseInt(e.target.value) || 0)}
                style={{ width: '100%', boxSizing: 'border-box', height: 30, fontSize: 14, border: '1.2px solid var(--lc-border-card)', borderRadius: 6, padding: '0 6px' }}
                title={t('tk.condenseMaxTitle')} />
            )}
          </div>
          <Button variant="primary" disabled={creating} onClick={create} style={{ marginInlineStart: 'auto' }}>
            {creating ? t('tk.submitting') : t('tk.create')}
          </Button>
        </div>
      </div>

      {/* ===== 我的工单 ===== */}
      <div style={{ border: '1.2px solid var(--lc-border-card)', borderRadius: 8, padding: 16 }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 8 }}>
          <h3 style={{ margin: 0 }}>{t('tk.myTickets')}</h3>
          <Button size="sm" variant="secondary" onClick={load} aria-label={t('common.refresh')}><Icon n="refresh" /></Button>
        </div>
        {/* ★ A5（2026-11-04）封顶必须出声：档位是服务端给的（缺省 200），
            不说就等于把"还有更早的单"画成"这就是全部"（AGENTS「空态不许伪装成检查过」同族）。
            has_more 为假时这一行不出现——不给正常情况加噪音。 */}
        {listCapped.more && (
          <div data-testid="tk-list-capped" style={{ fontSize: 13, color: 'var(--lc-text-2)', marginBottom: 8 }}>
            {tpl('tk.listCapped', { limit: listCapped.limit, total: listCapped.total })}
          </div>
        )}
        {/* ★ A5（2026-11-04）取数失败不许伪装成「你还没有工单」：清空列表 + 一行原因空态。
            runGuarded 的 toast 仍在（load 的 onError 里复刻），这里只补界面那一半。 */}
        {loadError && (
          <div data-testid="tk-list-load-error" style={{ fontSize: 13, color: 'var(--lc-danger, #c5221f)', marginBottom: 8 }}>
            {tpl('tk.edLoadFailErr', { err: loadError })}
          </div>
        )}
        <DataTable<Ticket>
          className="tk-table" /* ★ 批3：S 档表格转卡片的钩子类（CSS_TK 的 @media 分支消费） */
          rowKey={(row) => String(row.id)}
          rows={tickets}
          columns={[
            { key: 'ticket_no', title: t('tk.colNo'), width: 170, mono: true,
              // ★ 工单号不隐藏：超长号在单元格内整串换行显示，悬停 title 也给全文
              render: (row) => <code data-testid="tk-ticket-no" title={row.ticket_no || String(row.id)}>{row.ticket_no || row.id}</code> },
            { key: 'title', title: t('users.colName'), width: 220,
              // ★ ⑬ 显示兜底：库里空标题（改造后允许）在列表里回落到 i18n 缺省名，列表不留白
              render: (row) => <TicketNameCell text={row.title || t('tk.defaultTitle')} /> },
            { key: 'status', title: t('users.colStatus'), width: 110,
              render: (row) => <span>{statusLabel(row.status)}</span> },
            // ★ 改造 5：质检徽标列（error/warning 计数 + 质检存疑），无质检数据不渲染
            { key: 'quality', title: t('tk.qaTitle'), width: 190,
              render: (row) => <QualityBadges row={row} /> },
            { key: 'target_langs', title: t('tk.colLangs'), width: 150,
              render: (row) => (
                <span>
                  {String(row.target_langs || '')
                    .split(',')
                    .map((c: string) => c.trim())
                    .filter(Boolean)
                    .map((c: string) => langLabel(c, lang))
                    .join('、')}
                </span>
              ) },
            { key: 'points_consumed', title: t('tk.colPoints'), width: 110,
              render: (row) => (
                <button type="button" className="tk-points-cell" data-testid="tk-row-points"
                  aria-label={`${t('tk.colPoints')} ${typeof row.points_consumed === 'number' ? row.points_consumed : '—'}`}
                  onClick={() => setUsageTicket(row)}>
                  {typeof row.points_consumed === 'number' ? row.points_consumed : '—'}
                </button>
              ) },
            { key: 'created_at', title: t('tk.colCreatedAt'), width: 160, // E16：本域键（旧借 users.colLastLogin）
              render: (row) => fmtTime(row.created_at) },
            { key: 'op', title: t('org.colActions'), width: 280,
              // 操作列按 status 条件渲染整组按钮（draft→运行、completed→下载/反馈、
              // queued|in_progress→取消），一律"该状态才露这个钮"；删除钮与详情钮则恒在、
              // 不受状态限制（2026-12-15 全状态可删，未完成态后端删前自动取消）。
              // 置灰态反而让人以为稍后能点，故条件渲染而非全渲染再置灰。
              render: (row) => (
                <div style={{ display: 'flex', gap: 4, alignItems: 'center', flexWrap: 'wrap' }}>
                  {row.status === 'draft' && (
                    <Link onClick={() => run(row)}>{t('tk.run')}</Link>
                  )}
                  {/* ★ 2026-11-04 §5.2 行内两颗下载钮（用户报的第 5 条：别把 md 藏在「进度」里）。
                      顺序即判据：**译文 md 在前、原格式在后**——md 是唯一"全链必产"的一件，
                      先看文字再看排版件是用户要的那个提醒。这条顺序由
                      TicketsPage.rowArtifacts.lock.test.ts 机械守，不靠 review 记着。
                      ⚠️ 这里**有意破一次**上面注释写的"该状态才露这个钮"纪律：
                      进行中态不是"没有这个功能"，而是"时机未到"——所以给**带原因的灰态**而不是缺席，
                      也不给一颗点了必回 409 的钮（服务端那道"未完成不给取产物"的 409 保留，用户已拍板完成态才可下）。 */}
                  {row.status === 'completed' && (
                    <span style={{ opacity: downloadingId === row.id ? 0.5 : undefined }}>
                      <Link data-testid="tk-row-dl-md" onClick={() => downloadText(row)}>
                        {downloadingId === row.id ? t('tk.submitting') : t('tk.downloadMdRow')}
                      </Link>
                    </span>
                  )}
                  {row.status === 'completed' && (
                    row.artifact_summary?.original?.id
                      ? (
                        <span style={{ opacity: downloadingId === row.id ? 0.5 : undefined }}>
                          <Link data-testid="tk-row-dl-original"
                            onClick={() => rowArtifactDl(row, Number(row.artifact_summary?.original?.id))}>
                            {t('tk.downloadOriginalRow')}
                          </Link>
                        </span>
                      ) : (
                        // 缺席必须点名："原格式没生成"与"这个界面没有这颗钮"要分得开
                        // （AGENTS §19「回落原文＋点名」的交付面版本）。不删钮、不静默留白。
                        <span data-testid="tk-row-original-missing" style={{ fontSize: 13, color: 'var(--lc-text-3)' }}>
                          {t('tk.originalRowMissing')}
                        </span>
                      )
                  )}
                  {['queued', 'in_progress'].includes(row.status) && (
                    // 灰态那一档**不含任何可点形状**（锁 L3 判这一条：灰态分支里不许出现 dl 调用）
                    <span data-testid="tk-row-dl-waiting" style={{ fontSize: 13, color: 'var(--lc-text-3)' }}>
                      {t('tk.mdAfterDone')}
                    </span>
                  )}
                  {row.status === 'completed' && (
                    <span style={{ opacity: downloadingId === row.id ? 0.5 : undefined }}>
                      <Link onClick={() => download(row)}>
                        {downloadingId === row.id ? t('tk.submitting') : t('tk.download')}
                      </Link>
                    </span>
                  )}
                  {downloadingId === row.id && (
                    // ★ 2026-10-19 §五#2：把"还在传"显出来（字节进度），别让人以为卡死。
                    <span data-testid="tk-dl-progress" style={{ fontSize: 13, color: 'var(--lc-text-3)' }}>
                      {dlProgress && dlProgress.received > 0
                        ? tpl('tk.downloadingAt', { n: Math.round(dlProgress.received / 1024) })
                        : t('tk.downloading')}
                    </span>
                  )}
                  {row.status === 'completed' && (
                    <Link onClick={() => openFeedback(row)}><Icon n="chat" /> {t('fb.entry')}</Link>
                  )}
                  {['queued', 'in_progress'].includes(row.status) && (
                    <Link onClick={() => cancelTicket(row)}>{t('tk.cancel')}</Link>
                  )}
                  {/* 全状态可删（2026-12-15）：已驳回 rejected、草稿 draft、审批中 pending_approval、
                      已批准 approved、失败等一切状态都露删除钮；未完成态（queued/in_progress）
                      后端删前会自动取消（CancelTicket + ticket_cancel 审计），用户点一次即删。
                      ★ 位置刻意放在「取消」之后、「详情」之前：progress_ws.dom 那批按「操作列
                      第一个按钮」定位（in_progress＝取消、completed＝下载），挪到取消之前会
                      改变第一个按钮语义、把那些用例搞坏。 */}
                  <Link tone="danger" data-testid="tk-row-delete" onClick={() => deleteTicket(row)}><Icon n="trash" /> {t('common.delete')}</Link>
                  <Link onClick={() => toggleDetail(row)}>{t('tk.detail')}</Link>
                </div>
              ) },
          ]}
          emptyText={t('tk.empty')}
        />
      </div>

      {/* 进度气泡（TkDialog 承载：role=dialog / aria-modal / Esc / 焦点进出见 useDialogA11y） */}
      {/* ★ 改造 5：宽度按是否有质检数据自适应——质检明细表需要更宽的可读区（380 → 620） */}
      {detail && (
      <TkDialog
        title={detail.ticket?.title || t('tk.progress')}
        width={detail.quality ? 620 : 380}
        testid="tk-progress-dialog"
        onClose={() => { setDetail(null); stopDetailPoll() }}
      >
        <div className="tk-dialog__body">
        {pct !== null && (
          <div style={{ display: 'flex', alignItems: 'center', gap: 10, margin: '10px 0 6px' }}>
            <div className="tk-progress" style={{ flex: 1 }}><div className="tk-progress__bar" style={{ width: `${pct}%` }} /></div>
            <span style={{ fontSize: 16, fontWeight: 700, color: 'var(--lc-text-1)', minWidth: 42 }}>{pct}%</span>
            {stepLabel && <span style={{ fontSize: 14, color: 'var(--lc-text-3)' }}>{stepLabel}</span>}
          </div>
        )}
        {/* ★ 2026-09-22 用户追加需求：执行进度也上全站同一份换词动效（WordSwap）——
            工单跑着的时候进度条下方循环演「机翻错词划掉→行业正译亮起」的 12 语种轮播，
            既是等待期的视觉填充，也是产品多语言能力的活演示；终态（完成/取消/失败）不再演出。
            闸门补拍（≥3 语种）只用于冷启动载入，这里跟着工单状态走，不做停留。
            不传 onBeat 也就没有 need 概念；.tk-prog-ws 是行内小档（字号见 styles/theme.css，
            本文件 CSS_TK 里不放 .ws-* 规则——动效样式唯一份在 theme.css，避免两处漂移）。
            外层 .tk-prog-ws-row 给 overflow:hidden：12 语种里长词（如 ベンチマーク）会撑破 380 窄弹窗。 */}
        {progressAnimating && (
          <div className="tk-prog-ws-row">
            <WordSwap className="tk-prog-ws" ariaLabel={t('tk.progress')} />
          </div>
        )}
        {/* ★ P2-01（2026-10-27）：进行中给一句"这类件通常约需几分钟"。
            现网实证一张海报 PNG 跑了 5 分 31 秒而界面只有「进度 30%」⇒ 访客分不清在跑还是卡死。
            只报上限、不报剩余（没有可靠速率读数，猜剩余＝承诺）；配色与同排 stepLabel 同档，零新视觉。 */}
        {progressAnimating && (
          <p style={{ margin: '0 0 8px', fontSize: 14, color: 'var(--lc-text-3)' }} data-testid="tk-eta">
            {tpl('tk.etaTypical', { n: ticketWaitMinutes(ticketWaitTier(String(detail?.ticket?.title || ''))) })}
          </p>
        )}
        {states.length > 0 ? (
          // 步骤明细：maxHeight 200 + 内部滚动，弹窗整体不超 .tk-dialog 的 86vh；
          // 单工单步骤十余条，直接全量渲染不做虚拟列表
          <div style={{ marginTop: 8, maxHeight: 200, overflowY: 'auto' }}>
            {states.map((st: any) => (
              // 类名 st-${st.status}（st-success / st-running …）是 Vue 版遗留，本仓无任何 CSS 定义；
              // 真正的配色全在下面的内联 style 三元里，改样式请动内联值而不是去找 .st-* 规则。
              <div key={st.id} className={`st-${st.status}`} style={{ display: 'flex', gap: 6, alignItems: 'center', fontSize: 14, padding: '3px 0' }}>
                <span style={{ flex: 1, color: 'var(--lc-text-2)' }}>{stepName(st.step)}</span>
                <span style={{ fontSize: 13, padding: '1px 6px', borderRadius: 4,
                  background: st.status === 'success' ? 'rgba(231,233,234,0.10)' : st.status === 'running' ? 'rgba(231,233,234,0.16)' : st.status === 'error' ? 'rgba(229,72,77,0.10)' : 'var(--lc-raised)',
                  color: st.status === 'success' ? 'var(--lc-text-1)' : st.status === 'running' ? 'var(--lc-text-2)' : st.status === 'error' ? 'var(--lc-danger)' : 'var(--lc-text-3)' }}>{st.status}</span>
                {st.error && <span style={{ color: 'var(--lc-danger)', fontSize: 13 }}><Icon n="alert" /> {st.error}</span>}
              </div>
            ))}
          </div>
        ) : (
          <p style={{ fontSize: 14, color: 'var(--lc-text-3)', margin: '8px 0 0' }}>{t('tk.noSteps')}</p>
        )}
        {/* ★ 2026-10-19 G13：交付件清单（实际产物）——过去详情面只显示 files（自己上传的输入件），
            于是"下载包里四件齐全、页面上只看得见一件"。可见性判据一律 isVisible()，禁用 count()（§一·5）。 */}
        {artifactGroups.length > 0 && detail?.ticket && (
          <TicketArtifacts
            ticketId={detail.ticket.id}
            status={String(detail.ticket.status || '')}
            groups={artifactGroups}
            files={(detail.files as { id: number; file_name: string }[] | undefined) || []}
            lang={lang}
            t={t}
          />
        )}
        {artifactGroups.length === 0 && deliverables.length > 0 && (
          <div data-testid="tk-deliverables" style={{ marginTop: 10 }}>
            <div style={{ fontSize: 15, fontWeight: 600, marginBottom: 6 }}>{t('tk.deliverablesTitle')}</div>
            <div style={{ maxHeight: 160, overflowY: 'auto' }}>
              {deliverables.map((d, i) => (
                <div key={`${d.name}-${i}`} style={{ display: 'flex', gap: 8, alignItems: 'center', fontSize: 14, padding: '3px 0' }}>
                  <Icon n="doc" />
                  {typeof d.file_id === 'number' ? (
                    <Link onClick={() => detail?.ticket && download(detail.ticket, d.file_id)}>
                      <span style={{ wordBreak: 'break-all' }}>{d.name}</span>
                    </Link>
                  ) : (
                    <span style={{ flex: 1, color: 'var(--lc-text-2)', wordBreak: 'break-all' }}>{d.name}</span>
                  )}
                  {d.lang ? <span style={{ fontSize: 13, color: 'var(--lc-text-3)' }}>{langLabel(d.lang, lang)}</span> : null}
                  {typeof d.size === 'number' && d.size > 0 ? (
                    <span style={{ fontSize: 13, color: 'var(--lc-text-3)' }}>{Math.max(1, Math.round(d.size / 1024))} KB</span>
                  ) : null}
                  {d.degraded ? (
                    <span style={{ fontSize: 13, padding: '1px 6px', borderRadius: 4, background: 'rgba(210,153,34,0.10)', color: '#D29922' }}>
                      {t('tk.degradedBadge')}
                    </span>
                  ) : null}
                </div>
              ))}
            </div>
          </div>
        )}
        {/* ★ 2026-10-19 G2：退化交付露出（客户面过去只有站内信，页面上仍是"已完成"） */}
        {degradedLangs.length > 0 && (
          <div data-testid="tk-degraded" style={{ marginTop: 10, fontSize: 13.5, color: 'var(--lc-warn, #D29922)', lineHeight: 1.5 }}>
            <Icon n="alert" /> {tpl('tk.degradedTip', { langs: degradedLangs.map((c) => langLabel(c, lang)).join('、') })}
          </div>
        )}
        {gateWarnings.length > 0 && (
          <div data-testid="tk-gate-warnings" style={{ marginTop: 10, fontSize: 13.5, color: 'var(--lc-warn, #D29922)', lineHeight: 1.5 }}>
            <Icon n="alert" /> {tpl('tk.gateWarningCount', { n: gateWarnings.length })}
          </div>
        )}
        {/* ★ F-04（2026-12-13）：诚实拒绝的原因必须让客户看见。
            旧形态数据早已随详情出栈（ticket.reject_reason），界面却没有位置渲染它——
            客户只看到「已驳回」三个字，不知道缺的是译文、还是写回失败。
            文案一律取接口原文：前端不做二次解释（「是哪一族」的诚实表达权在后端），
            只在非空时渲染（completed 正常单的界面一字不动）。 */}
        {String(detail?.ticket?.reject_reason || '') ? (
          <div
            data-testid="tk-reject-reason"
            style={{ marginTop: 10, fontSize: 13.5, color: 'var(--lc-danger, #F85149)', lineHeight: 1.5 }}
          >
            <Icon n="alert" /> {tpl('tk.rejectReasonTitle', { reason: String(detail?.ticket?.reject_reason || '') })}
          </div>
        ) : null}
        {/* ★ 2026-11-30：文档级门禁的阻断/警告单独露出，避免被普通闸门计数淹没 */}
        <DocGateNoticeBlock warnings={gateWarnings} />
        {/* ★ 2026-10-26 九-1：上游那一族的客户面诚实块（逐语种、三档各一句；读不到键＝整块不渲染） */}
        <UpstreamNoticeBlock q={detail?.quality} lang={lang} />
        {/* ★ 2026-11-03 合规闸批：命中禁词被跳过的那几处（处置说明取接口原文；读不到键＝整块不渲染） */}
        <ComplianceNoticeBlock q={detail?.quality} lang={lang} />
        {/* ★ 改造 5：详情抽屉「质检报告」区块（确定性 QA 汇总 + Issues 明细 + 各语言评估分） */}
        <QualityBlock q={detail?.quality} lang={lang} flagged={detail?.ticket?.quality_flagged === 1} />
        {/* ★ 工单双模式（2026-09-13）：还原模式已完成文件工单提供「仅下载译文文案(.md)」次级入口
            （版式不满意或对还原产物降级交付时直接取文案）；纯文案模式主产物即 .md，不重复显示 */}
        {canDownloadTextArtifact ? (
          <div style={{ marginTop: 10 }}>
            <Button size="sm" variant="secondary" onClick={() => detail && detail.ticket && downloadText(detail.ticket)}>
              <Icon n="doc" /> {t('tk.downloadMd')}
            </Button>
          </div>
        ) : null}
        {/* ★ M1：终态工单支持重新发起（回填原参数，不复跑旧单——旧单重跑会重复计费） */}
        {['completed', 'rejected', 'cancelled'].includes(String(detail?.ticket?.status || '')) ? (
          <div style={{ marginTop: 10 }}>
            <Button size="sm" variant="secondary" onClick={() => detail?.ticket && reinitiate(detail.ticket)}>
              <Icon n="refresh" /> {t('tk.reinitiate')}
            </Button>
          </div>
        ) : null}
        {/* ★ 2026-10-19 §五#2：详情面内发起的下载也显示字节进度（别让人以为卡死） */}
        {downloadingId !== null && (
          <div data-testid="tk-dl-progress" style={{ marginTop: 8, fontSize: 13, color: 'var(--lc-text-3)' }}>
            {dlProgress && dlProgress.received > 0
              ? tpl('tk.downloadingAt', { n: Math.round(dlProgress.received / 1024) })
              : t('tk.downloading')}
          </div>
        )}
        </div>
      </TkDialog>
      )}

      {usageTicket && (
        <TkDialog title={t('tk.colPoints')} width={420} testid="tk-usage-dialog" onClose={() => setUsageTicket(null)}>
          <div className="tk-dialog__body tk-usage-dialog">
            <div className="tk-usage-total">
              <span>{t('tk.colPoints')}</span>
              <strong data-testid="tk-usage-total">{typeof usageTicket.points_consumed === 'number' ? usageTicket.points_consumed : '—'}</strong>
            </div>
            {usageTicket.usage_source === 'legacy' && (
              <p data-testid="tk-usage-legacy" className="tk-usage-note">{t('tk.usageLegacy')}</p>
            )}
            <div className="tk-usage-stages">
              {(usageTicket.usage_stages || []).slice().sort((a, b) => {
                const ai = USAGE_STAGE_ORDER.indexOf(a.stage)
                const bi = USAGE_STAGE_ORDER.indexOf(b.stage)
                return (ai < 0 ? USAGE_STAGE_ORDER.length : ai) - (bi < 0 ? USAGE_STAGE_ORDER.length : bi)
              }).map((st) => (
                <div key={st.stage} className="tk-usage-stage" data-testid="tk-usage-stage">
                  <span>{stepName(st.stage)}</span><strong>{st.points}</strong>
                </div>
              ))}
            </div>
          </div>
        </TkDialog>
      )}

      {/* 用户反馈弹窗（已完成工单 → 平台） */}
      {feedbackTarget && (
        <TicketFeedbackModal
          target={feedbackTarget}
          onClose={() => setFeedbackTarget(null)}
          onSubmitted={() => { toastSuccess(t('fb.done')); setFeedbackTarget(null) }}
        />
      )}
    </div>
  )
}

// 工单反馈弹窗（等价 Vue FeedbackModal：target.type='ticket'）
// 已完成工单提交反馈到平台的独立弹窗
function TicketFeedbackModal({ target, onClose, onSubmitted }: {
  target: { type: 'ticket'; ticket_id: number; mode: string }
  onClose: () => void
  onSubmitted: () => void
}) {
  const [content, setContent] = useState('')
  const [withContext, setWithContext] = useState(true)
  const [submitting, setSubmitting] = useState(false)

  // 提交工单反馈：校验非空 → 调用接口 → 成功回调关闭弹窗
  async function submit() {
    if (!content.trim()) return
    setSubmitting(true)
    try {
      const r = await createFeedback({
        target_type: target.type,
        ticket_id: target.ticket_id,
        content: content.trim(),
        with_context: withContext,
        mode: target.mode,
      })
      if (!r.success) { toastError(r.message); return }
      onSubmitted()
    } catch (e: any) {
      toastError(e instanceof Error ? e.message : String(e))
    } finally { setSubmitting(false) }
  }

  return (
    <TkDialog title={t('fb.title')} width={520} testid="tk-feedback-dialog" onClose={onClose}>
        <div className="tk-dialog__body">
          <p style={{ fontSize: 14, color: 'var(--lc-text-3)', margin: '0 0 10px' }}>{t('fb.hint')}</p>
          <textarea className="lc-textarea" rows={4} maxLength={1000} value={content} onChange={(e) => setContent(e.target.value)} aria-label={t('fb.placeholder')} placeholder={t('fb.placeholder')} />
      <div style={{ marginTop: 10, display: 'flex', alignItems: 'center', gap: 8 }}>
            <Switch checked={withContext} onChange={(e) => setWithContext(e.target.checked)} />
            <span style={{ fontSize: 15, color: 'var(--lc-text-3)' }}>{t('fb.withContext')}</span>
          </div>
        </div>
        <div className="tk-dialog__actions">
          <Button variant="secondary" onClick={onClose}>{t('common.cancel')}</Button>
          <Button variant="primary" disabled={!content.trim() || submitting} onClick={submit}>
                  {submitting ? t('fb.submitting') : t('fb.submit')}
          </Button>
        </div>
    </TkDialog>
  )
}

// 超长工单名保留首尾、只省略中间，避免文件扩展名和工单尾部标识被截掉。
export function middleEllipsis(text: string, max = 48): string {
  const chars = Array.from(text)
  if (chars.length <= max) return text
  const keep = Math.max(1, max - 1)
  const left = Math.ceil(keep / 2)
  const right = Math.floor(keep / 2)
  return chars.slice(0, left).join('') + '…' + (right ? chars.slice(-right).join('') : '')
}

// 工单名单元格：默认两行展示，超长中间省略；Web 悬停看全文，移动端点击展开/收起。
export function TicketNameCell({ text }: { text: string }) {
  const [expanded, setExpanded] = useState(false)
  return (
    <button
      type="button"
      className={`tk-ticket-name${expanded ? ' is-expanded' : ''}`}
      title={text}
      aria-label={text}
      aria-expanded={expanded}
      data-testid="tk-ticket-name"
      onClick={() => setExpanded((v) => !v)}
    >
      {expanded ? text : middleEllipsis(text)}
    </button>
  )
}

// fmtTime 兼容引入（与 Vue components/admin/ui 等价）——将时间字符串格式化为本地字符串
// ⚠ 这是本文件自带的私有版本，与 @/lib/ui 的同名 fmtTime 不是一回事：
//   这里走 new Date(s).toLocaleString()（跟随浏览器语言与时区，异常时回退原串），
//   lib/ui 那份是 s.replace('T',' ').slice(0,19)（原样截断、缺值给「—」）。
//   所以本页表格/气泡里的时间是本地化的，铃铛与后台列表里的不是——改一处不会带动另一处。
function fmtTime(s: string): string {
  try { return fmtDateTime(s) } catch { return s }
}

// 页面级样式：tk- 前缀（防与组件库/其他页面类名重名）
// 这里是本页自绘弹窗的唯一样式源；换词动效的 .tk-prog-ws* 例外——它归 styles/theme.css 管，
// 与 .ws-* 主干放在一起，避免同一动效的字号散落在两个文件里。
const CSS_TK = `
/* 遮罩层：要盖过整页包括顶栏——.app-header 是 sticky + z-index:20（theme.css）且自成层叠上下文，
   所以铃铛浮层那个 60 只在顶栏内部比较，出不了这层；模态遮罩取 1200 稳在其上。
   onMouseDown 判 e.target===currentTarget 才关，点遮罩内任意子节点都不会误关 */
.tk-overlay{position:fixed;inset:0;background:rgba(0,0,0,.72);display:flex;align-items:center;justify-content:center;z-index:1200}
/* 面板自身滚动（max-height 86vh）+ 内部步骤区二次滚动是刻意的两层：
   标题与进度条留在原位不动，只有长内容区滚，质检明细展开时也不会把标题顶出视口 */
.tk-dialog{background:var(--lc-panel);border:1.2px solid var(--lc-border-card);border-radius:14px;box-shadow:var(--lc-panel-highlight),var(--lc-el-2);max-width:calc(100vw - 32px);max-height:86vh;overflow:auto}
/* 面板自身是 tabIndex=-1 的程序化焦点位（读屏在此朗读 aria-labelledby 标题），
   不是可交互控件：给它画焦点环只会糊一整圈边框，视觉噪声且与卡片描边混淆 */
.tk-dialog:focus{outline:none}
/* ★ 批2 六档字阶：弹窗标题＝区块标题 17/650（原 18/600 旧档作废） */
.tk-dialog__title{padding:18px 24px 0;font-size:17px;font-weight:650;color:var(--lc-text)}
.tk-dialog__body{padding:14px 24px 6px}
.tk-dialog__actions{display:flex;justify-content:flex-end;gap:10px;padding:12px 24px 20px}
.tk-progress{height:8px;border-radius:999px;background:var(--lc-inset);overflow:hidden}
/* transition .3s：轮询是 3s 一跳，补一段缓动让百分比看起来在平滑推进而不是硬跳 */
.tk-progress__bar{height:100%;background:var(--lc-text-1);border-radius:999px;transition:width .3s}

/* 工单表固定总宽，窄容器只在表格内部横向滚动；操作列粘在行尾（RTL 为左侧），名称列可换行。 */
.tk-table{overflow-x:auto}
.tk-table .lc-table{min-width:1280px;table-layout:fixed}
.tk-table .lc-table th:last-child,
.tk-table .lc-table td:last-child{position:sticky;inset-inline-end:0;width:280px;min-width:280px;max-width:280px;z-index:2;background:var(--lc-bg);box-shadow:-10px 0 14px -16px rgba(0,0,0,.95)}
[dir="rtl"] .tk-table .lc-table th:last-child,
[dir="rtl"] .tk-table .lc-table td:last-child{box-shadow:10px 0 14px -16px rgba(0,0,0,.95)}
.tk-table .lc-table th:last-child{background:var(--lc-raised);z-index:3}
.tk-table .lc-table td:last-child{height:auto;min-height:var(--lc-table-row-h);white-space:normal}
.tk-table .lc-table td:nth-child(2){overflow:visible;white-space:normal}
/* ★ 工单号不隐藏：通用 .lc-table td 的 ellipsis 只用于其他列；本列整串换行、不截尾 */
.tk-table .lc-table td:nth-child(1){overflow:visible;text-overflow:clip;white-space:normal;overflow-wrap:anywhere;word-break:break-word}
.tk-table .lc-table td:nth-child(1) code{overflow-wrap:anywhere;word-break:break-word}
.tk-ticket-name{display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:2;overflow:hidden;max-width:100%;padding:0;border:0;background:transparent;color:inherit;font:inherit;font-weight:600;line-height:1.35;text-align:start;white-space:normal;word-break:break-word;cursor:pointer}
.tk-ticket-name.is-expanded{display:block;overflow:visible;white-space:normal}
.tk-points-cell{border:0;padding:0;background:transparent;color:inherit;font:inherit;cursor:pointer;text-decoration:underline;text-underline-offset:3px}
.tk-usage-total{display:flex;align-items:center;justify-content:space-between;font-size:16px;margin-bottom:10px}
.tk-usage-total strong{font-size:22px}
.tk-usage-note{font-size:13px;color:var(--lc-text-3);line-height:1.5}
.tk-usage-stages{display:grid;gap:8px;margin-top:12px}
.tk-usage-stage{display:flex;align-items:center;justify-content:space-between;gap:16px;padding:8px 10px;border:1.2px solid var(--lc-border-card);border-radius:8px;background:var(--lc-raised);font-size:14px}
.tk-usage-stage strong{white-space:nowrap}

/* ★ 批3 表格转卡片（§6.2d，S 档 ≤640）：工单表不再横向滚动，改纵向记录卡——
   首屏三行：标题(15/600/text-1，可两行展示并点击展开)+状态徽标同排右对齐 / 工单号 / 日期+操作；
   质检、语种、积分消耗列随卡折叠展示；完整字段仍在「详情」弹窗（每卡恒有详情钮）。
   网格显式定 row/column：不依赖 DOM 顺序，空态行（td colSpan 内联 display:table-cell）
   落到 row2 也不破版。注入时机晚于 components.css，同特异度下覆盖其通用 .lc-table 卡片规则。 */
@media (max-width: 640px){
  .tk-table .lc-table{min-width:0;table-layout:auto}
  .tk-table .lc-table th:last-child,
  .tk-table .lc-table td:last-child{position:static;width:auto;min-width:0;max-width:none;box-shadow:none}
  .tk-table thead{display:none}
  .tk-table tbody{display:block}
  .tk-table tr{display:grid;grid-template-columns:1fr auto;gap:0 10px;padding:12px 14px;border-top:1px solid var(--lc-border-card)}
  .tk-table tr:first-child{border-top:0}
  .tk-table td{display:block;height:auto;padding:3px 0;border-top:0;white-space:normal;overflow:visible;text-align:start}
  /* 第2格=标题：保留两行/展开能力 + 六档字阶「记录名 15/600/text-1」；第3格=状态：同排右对齐 */
  .tk-table td:nth-child(2){grid-column:1;grid-row:1;min-width:0;overflow:visible;text-overflow:clip;white-space:normal;font-size:15px;font-weight:600;color:var(--lc-text)}
  .tk-table td:nth-child(3){grid-column:2;grid-row:1;justify-self:end;text-align:end;font-size:13px}
  /* 第1格=工单号：meta 档 */
  .tk-table td:nth-child(1){grid-column:1 / -1;grid-row:2;font-size:13px;color:var(--lc-text-3)}
  .tk-table td:nth-child(4){grid-column:1 / -1;grid-row:3}
  .tk-table td:nth-child(5){grid-column:1 / -1;grid-row:4;font-size:13px;color:var(--lc-text-3)}
  /* 第6格=积分消耗、第7格=创建时间：均为 meta 档，各占一行 */
  .tk-table td:nth-child(6){grid-column:1 / -1;grid-row:5;font-size:13px;color:var(--lc-text-3)}
  .tk-table td:nth-child(7){grid-column:1 / -1;grid-row:6;font-size:13px;color:var(--lc-text-3)}
  /* 第8格=操作列：行尾主行动作组，纵向铺开不换行挤压 */
  .tk-table td:nth-child(8){grid-column:1 / -1;grid-row:7;padding-top:6px}
  .tk-table td:nth-child(8) > div{flex-wrap:wrap;gap:6px 12px}
}
`

// ============ 两段式交付产物区（★ 2026-10-30 组5，B12） ============
// 用户口径：一次工单 = N 个按（文件 × 语种）分开的产物，**md 先到、原格式后到**；不再打 zip。
// 三条渲染口径（与后端 artifacts 语义一一对应）：
//   ① md 有行 ⇒ 可预览、可下载 md；original 没行且工单仍在跑 ⇒ 按钮禁用并写「生成中」——
//      不写"失败"（那是把进行中等价成坏了，用户会反复重提）；
//   ② 工单已终态仍无 original ⇒ 按钮禁用并给**具体原因**（该组 md 被标 degraded 时用"不可用"文案），
//      绝不是笼统一个"失败"；
//   ③ 历史单没有 artifacts 行 ⇒ 整块不渲染，由调用方回落旧 deliverables 清单（不猜、不回填）。
export function TicketArtifacts({
  ticketId, status, groups, files, lang, t,
}: {
  ticketId: number
  status: string
  groups: { key: string; fileId: number; lang: string; items: TicketArtifactItem[] }[]
  files: { id: number; file_name: string }[]
  lang: string
  t: (k: string, ...args: any[]) => string
}) {
  const running = status === 'queued' || status === 'in_progress'
  const nameOf = (fileId: number) => files.find((f) => f.id === fileId)?.file_name || ''
  return (
    <div data-testid="tk-artifacts" style={{ marginTop: 10 }}>
      <div style={{ fontSize: 15, fontWeight: 600, marginBottom: 6 }}>{t('tk.artifactsTitle')}</div>
      {groups.map((g) => (
        <ArtifactGroup key={g.key} ticketId={ticketId} group={g} fileName={nameOf(g.fileId)} running={running} lang={lang} t={t} />
      ))}
    </div>
  )
}

// ArtifactGroup 单个（文件 × 语种）分组的预览与两个下载按钮。
export function ArtifactGroup({
  ticketId, group, fileName, running, lang, t,
}: {
  ticketId: number
  group: { key: string; fileId: number; lang: string; items: TicketArtifactItem[] }
  fileName: string
  running: boolean
  lang: string
  t: (k: string, ...args: any[]) => string
}) {
  const [preview, setPreview] = useState<{ text: string; truncated: boolean } | null>(null)
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState(false)
  const md = group.items.find((i) => i.kind === 'md')
  const original = group.items.find((i) => i.kind === 'original')
  const openPreview = async () => {
    if (!md) return
    if (preview) { setPreview(null); return }
    setLoading(true)
    try {
      setPreview(await ticketArtifactPreview(ticketId, md.id))
    } catch (e: any) {
      toastError(String(e?.message || t('tk.artifactExpired')))
    } finally {
      setLoading(false)
    }
  }
  const dl = async (aid: number) => {
    setBusy(true)
    try { await ticketArtifactDownload(ticketId, aid) } catch (e: any) { toastError(String(e?.message || t('tk.artifactExpired'))) } finally { setBusy(false) }
  }
  return (
    // data-testid 供 e2e 数「分组数＝（文件 × 语种）数」：产物区里标题 div 与各分组都是直接子节点，
    // 没有稳定锚点时 e2e 只能按 DOM 顺序猜（多一个标题就整体错位，是"假绿"的温床）。
    <div data-testid="tk-artifact-group" style={{ borderTop: '1px solid var(--lc-border-card)', padding: '8px 0' }}>
      <div style={{ display: 'flex', gap: 8, alignItems: 'center', fontSize: 14, flexWrap: 'wrap' }}>
        <Icon n="doc" />
        <span style={{ color: 'var(--lc-text-2)', wordBreak: 'break-all' }}>{fileName || `#${group.fileId || '-'}`}</span>
        {group.lang ? <span style={{ fontSize: 13, color: 'var(--lc-text-3)' }}>{langLabel(group.lang, lang)}</span> : null}
        {md && (
          <Link onClick={() => void openPreview()}>{loading ? t('tk.previewLoading') : t('tk.preview')}</Link>
        )}
        {md && <Link onClick={() => !busy && void dl(md.id)}>{t('tk.downloadMd')}</Link>}
        {original ? (
          <Link onClick={() => !busy && void dl(original.id)}>{t('tk.downloadOriginal')}</Link>
        ) : (
          <span data-testid="tk-original-pending" style={{ fontSize: 13, color: 'var(--lc-text-3)' }}>
            {running ? t('tk.originalPending') : t('tk.originalUnavailable')}
          </span>
        )}
      </div>
      {preview && (
        <div style={{ marginTop: 6 }}>
          <pre data-testid="tk-preview" style={{ maxHeight: 260, overflow: 'auto', whiteSpace: 'pre-wrap', fontSize: 13.5, background: 'var(--lc-inset)', padding: 8, borderRadius: 8, margin: 0 }}>{preview.text}</pre>
          {preview.truncated ? <div style={{ fontSize: 13, color: 'var(--lc-text-3)', marginTop: 4 }}>{t('tk.previewTruncated')}</div> : null}
        </div>
      )}
    </div>
  )
}

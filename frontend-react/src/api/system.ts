// ============================================================================
// api/system.ts — 系统/看板/运维域接口
// 职责：系统健康、审计日志、监控告警、evals 评估记录
// ============================================================================

/**
 * api/system.ts · 职责说明
 * 封装系统运维相关的所有接口，包括：
 * - 系统健康检查：知识库、余额、流程、用量、模型等状态
 * - 审计日志：查看系统操作日志
 * - 监控告警：获取告警列表、解决告警
 * - 评估记录：查看 evals 评估结果
 */

// ★ F-64②（2026-09-26 批 I-10）：本文件所有接口统一经 core.ts 的 bizResp 接线——
//   HTTP 200 但业务体 success:false 会被如实降级为异常口径，调用方不再拿到「假成功」；
//   新增接口一律写 bizResp(() => request(...))，禁止直返裸 request。
import { bizResp, request, authHeaders, type AdminResp, LIST_TIMEOUT_MS } from './core'

/** 获取系统健康状态（知识库/余额/流程/用量/模型等）
 *  ★ 2026-11-04 §2.10：健康探针是轻量档，按方案走 request() 默认 30s，
 *    **不**套 LIST_TIMEOUT_MS(45s)（与 core.ts 该常量注释一致）；慢就是真有问题，抬档只是让用户多按一次刷新。 */
export async function systemHealth(): Promise<AdminResp> {
  return request('/api/system/health', { headers: authHeaders() })
}

/** 模型调用失败事件（S5，2026-11-29；仅平台超管可读）
 *  字段全部来自后端已脱敏的 llm.ErrorEvent——这里**不再拼接** endpoint / 请求体，
 *  拼一次就等于把一条导出通道装回来（见 internal/api/model_errors.go 文件头）。 */
export interface ModelErrorEvent {
  provider: string
  model: string
  kind: string
  status: number
  stage?: string
  detail: string
  at: string
  /** 去重窗口内累计命中次数（≥1）；>1 说明同一故障在 60s 内反复发生 */
  hits: number
}

/** 最近模型调用失败事件（新到旧，最多 50 条）。仅平台超管：租户管理员那一档后端回 403。 */
export async function systemModelErrors(): Promise<AdminResp> {
  return bizResp(() => request('/api/system/model-errors', { headers: authHeaders() }))
}

/** 审计日志筛选条件（★ 2026-11-04 体验批 A3：由前端本地筛改为服务端筛）
 *  为什么必须发出去：后端列表腿现在带**缺省 30 天界**，而面板原先不带任何参数、
 *  拿回 100 条再在浏览器里按日期 filter——加界之后那种写法会把「30 天前的记录」
 *  变成「筛不出来也没人说是为什么」。参数交给服务端判，界面才能如实说"这是近 30 天"。 */
export interface AuditFilter {
  action?: string
  resource?: string
  from?: string
  to?: string
  limit?: number
}

/** 获取审计日志列表 */
export async function systemAudit(f?: AuditFilter): Promise<AdminResp> {
  const parts: string[] = []
  if (f?.action) parts.push(`action=${encodeURIComponent(f.action)}`)
  if (f?.resource) parts.push(`resource=${encodeURIComponent(f.resource)}`)
  if (f?.from) parts.push(`from=${encodeURIComponent(f.from)}`)
  if (f?.to) parts.push(`to=${encodeURIComponent(f.to)}`)
  if (f?.limit && f.limit > 0) parts.push(`limit=${encodeURIComponent(String(f.limit))}`)
  const q = parts.length ? `?${parts.join('&')}` : ''
  return bizResp(() => request(`/api/system/audit${q}`, { headers: authHeaders(), timeoutMs: LIST_TIMEOUT_MS }))
}

// ==================== 监控告警 ====================

/** 获取告警列表（可按状态过滤） */
export async function systemAlerts(status?: string): Promise<AdminResp> {
  const q = status ? `?status=${status}` : ''
  return bizResp(() => request(`/api/system/alerts${q}`, { headers: authHeaders() }))
}

/** 解决指定告警 */
export async function alertResolve(id: number): Promise<AdminResp> {
  return bizResp(() => request('/api/system/alerts/resolve', { method: 'POST', headers: authHeaders(), body: JSON.stringify({ id }) }))
}

// ★ F9：对账视图（orders↔payments 勾稽，超管）
export interface ReconIssue { order_id: number; order_no: string; tenant_id: number; rule: string; detail: string; created_at: string }
// 触发全量余额对账（超管）
export async function adminReconcile(days: number): Promise<AdminResp> {
  return bizResp(() => request(`/api/admin/reconcile?days=${days}`, { headers: authHeaders() }))
}

// ★ F9：告警静音 / 解除静音（分钟数到点自动失效）
export async function alertSilence(tenantId: number, kind: string, minutes: number): Promise<AdminResp> {
  return bizResp(() => request('/api/system/alerts/silence', { method: 'POST', headers: authHeaders(), body: JSON.stringify({ tenant_id: tenantId, kind, minutes }) }))
}
// 解除告警静音（超管）
export async function alertUnsilence(tenantId: number, kind: string): Promise<AdminResp> {
  return bizResp(() => request('/api/system/alerts/unsilence', { method: 'POST', headers: authHeaders(), body: JSON.stringify({ tenant_id: tenantId, kind }) }))
}

/** 获取 evals 评估记录列表 */
export async function evalsList(): Promise<AdminResp> {
  return bizResp(() => request('/api/evals/list', { headers: authHeaders() }))
}
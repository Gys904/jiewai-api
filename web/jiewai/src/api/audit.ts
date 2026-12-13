import { request } from './client'

export type AuditScope = 'self' | 'admin'
export type AuditCategory = 'security' | 'operation'
export type AuditResult = 'success' | 'failed'

export interface AuditSnapshot extends Record<string, unknown> {
  amount?: string
  amount_delta?: string
  integer_value?: number
}

export interface AuditEntry {
  id: number
  created_time: number
  category: AuditCategory
  action: string
  actor_id: number
  actor: string
  target_type: string
  target_id: string
  result: AuditResult
  request_id: string
  method?: string
  route?: string
  before?: AuditSnapshot
  after?: AuditSnapshot
}

export interface AuditQuery {
  action?: string
  category?: AuditCategory
  result?: AuditResult
  actor?: string
  request_id?: string
  start_timestamp?: number
  end_timestamp?: number
}

export const AUDIT_PAGE_SIZE = 10

function isSnapshot(value: unknown): boolean {
  return value === undefined || (value !== null && typeof value === 'object' && !Array.isArray(value))
}

function isAuditEntry(row: AuditEntry | null | undefined): row is AuditEntry {
  return Number.isSafeInteger(row?.id)
    && Number.isSafeInteger(row?.created_time)
    && Number.isSafeInteger(row?.actor_id)
    && (row?.category === 'security' || row?.category === 'operation')
    && (row.result === 'success' || row.result === 'failed')
    && typeof row.action === 'string' && typeof row.actor === 'string'
    && typeof row.target_type === 'string' && typeof row.target_id === 'string'
    && typeof row.request_id === 'string'
    && (row.method === undefined || typeof row.method === 'string')
    && (row.route === undefined || typeof row.route === 'string')
    && isSnapshot(row.before) && isSnapshot(row.after)
}

/** 分页从 0 开始；本人接口由服务端限定为本人安全记录。 */
export async function listAudit(
  scope: AuditScope,
  page: number,
  { category, actor, ...query }: AuditQuery,
  signal: AbortSignal,
  pageSize?: number,
) {
  const rows = await request<AuditEntry[]>(scope === 'admin' ? '/api/admin/audit/' : '/api/audit/self', {
    query: { p: page, ...query, ...(scope === 'admin' && { category, actor }), page_size: pageSize },
    signal,
  })
  if (!Array.isArray(rows) || !rows.every((row) => isAuditEntry(row) && (scope === 'admin' || row.category === 'security'))) {
    throw new Error('服务器返回了无效的审计记录。')
  }
  return rows
}

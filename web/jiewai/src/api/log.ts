import type { LogEntry, LogOutcome, LogProtocol, QuotaLogEvent, TestLogEvent, TestLogSource } from '../types/api'
import { request } from './client'

export type LogScope = 'self' | 'admin'

export interface LogQuery {
  /** 0 表示当前分类中的全部类型。 */
  type: number
  category: 'call' | 'quota' | 'channel'
  /** Unix 秒，0 或不传表示不限。 */
  start_timestamp?: number
  end_timestamp?: number
  token_name?: string
  model_name?: string
  username?: string
  channel?: number
  request_id?: string
  protocol?: LogProtocol
  outcome?: LogOutcome
  event?: QuotaLogEvent | TestLogEvent
  source?: TestLogSource
}

function scopeQuery(scope: LogScope, { username, channel, ...query }: LogQuery) {
  return scope === 'admin' ? { ...query, username, channel } : query
}

/** 页码从 0 开始，按 id 倒序。 */
export const listLogs = (scope: LogScope, page: number, query: LogQuery, signal?: AbortSignal, pageSize?: number) =>
  request<LogEntry[] | null>(scope === 'admin' ? '/api/admin/log/' : '/api/log/self', {
    query: { p: page, ...scopeQuery(scope, query), page_size: pageSize },
    signal,
  })

/** 统计接口始终只加总消费日志的金额。 */
export const getLogStat = (scope: LogScope, query: LogQuery, signal?: AbortSignal) =>
  request<{ amount: string }>(scope === 'admin' ? '/api/admin/log/stat' : '/api/log/self/stat', {
    query: scopeQuery(scope, query),
    signal,
  })

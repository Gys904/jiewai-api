import type { DashboardRow } from '../types/api'
import { parseAmount } from './amount'

export const OTHER_KEY = '其他'

export interface DayPoint {
  date: string
  requests: number
  amount: bigint
  tokens: number
}

/** 从旧到新生成与后端统计一致的 UTC 日期。 */
export function lastDays(n = 7, now = new Date()): string[] {
  return Array.from({ length: n }, (_, index) => {
    const day = new Date(now)
    day.setUTCDate(day.getUTCDate() - (n - 1 - index))
    return day.toISOString().slice(0, 10)
  })
}

/** 按日汇总，缺失的日期补 0，保证折线图 7 个点齐全。 */
export function toDayPoints(rows: DashboardRow[], days: string[]): DayPoint[] {
  const map = new Map<string, DayPoint>(days.map((date) => [date, { date, requests: 0, amount: 0n, tokens: 0 }]))
  for (const r of rows) {
    const amount = parseAmount(r?.amount)
    if (amount === undefined) throw new Error('统计响应格式无效')
    const p = map.get(r.Day)
    if (!p) continue
    p.requests += r.RequestCount
    p.amount += amount
    p.tokens += r.PromptTokens + r.CompletionTokens
  }
  return days.map((d) => map.get(d)!)
}

export interface ModelSeries {
  /** 每行一天：{ date, [模型名]: tokens }。 */
  data: Array<Record<string, number | string>>
  /** 图例顺序：Tokens 总量从大到小，超出 maxModels 的并入“其他”。 */
  keys: string[]
}

export function toModelSeries(rows: DashboardRow[], days: string[], maxModels = 5): ModelSeries {
  const totals = new Map<string, number>()
  for (const r of rows) {
    totals.set(r.ModelName, (totals.get(r.ModelName) ?? 0) + r.PromptTokens + r.CompletionTokens)
  }
  const ranked = [...totals.entries()].sort((a, b) => b[1] - a[1]).map(([name]) => name)
  const top = ranked.slice(0, maxModels)
  const hasOther = ranked.length > maxModels
  const keys = hasOther ? [...top, OTHER_KEY] : top

  const data = days.map((date) => {
    const row: Record<string, number | string> = { date }
    for (const k of keys) row[k] = 0
    return row
  })
  const index = new Map(days.map((d, i) => [d, i]))
  for (const r of rows) {
    const i = index.get(r.Day)
    if (i === undefined) continue
    const key = top.includes(r.ModelName) ? r.ModelName : OTHER_KEY
    data[i][key] = (data[i][key] as number) + r.PromptTokens + r.CompletionTokens
  }
  return { data, keys }
}

/** 第 i 个系列的颜色变量，“其他”固定用灰。 */
export function seriesColor(key: string, index: number): string {
  return key === OTHER_KEY ? 'var(--chart-other)' : `var(--chart-${(index % 5) + 1})`
}

import type { LogEntry } from '../types/api'
import { request } from './client'

const OPTIONS_PATH = '/api/option/'
const MODEL_PRICES_PATH = `${OPTIONS_PATH}model_prices`

interface OptionEntry {
  key: string
  value: string
}

export interface ModelCachePrices {
  read_price?: number
  write_price?: number
  long_write_price?: number
}

interface ModelTokenRates {
  input_price?: number
  output_price?: number
  cache?: ModelCachePrices
}

export interface ModelTextRates extends ModelTokenRates {
  request_price?: number
}

export interface ModelContextPriceTier extends ModelTokenRates {
  min_input_tokens: number
  fast?: ModelTokenRates
}

export interface ModelTextPrices extends ModelTextRates {
  fast?: ModelTextRates
  context_tiers?: ModelContextPriceTier[]
}

export const MODEL_UNIT_PRICE_FIELDS = {
  image: 'image_price',
  speech: 'speech_price',
  transcription: 'transcription_price',
  translation: 'translation_price',
} as const

export type ModelUnitPriceType = keyof typeof MODEL_UNIT_PRICE_FIELDS
export type ModelUnitPriceField = (typeof MODEL_UNIT_PRICE_FIELDS)[ModelUnitPriceType]

export interface ModelPrice extends ModelTextPrices, Partial<Record<ModelUnitPriceField, number>> {
  model_name: string
  channel_type: number
  cache_type?: 'read' | 'openai' | 'claude'
  supports_request_price?: boolean
  supports_fast_price?: boolean
  supports_context_pricing?: boolean
  fast_enabled?: boolean
  default_price_type?: ModelUnitPriceType
  version?: string
}

export type ModelPriceUpdate =
  | { type: 'text'; prices: ModelTextPrices }
  | { type: ModelUnitPriceType; price: number }

export function normalizeCacheOverrides(cache?: ModelCachePrices): ModelCachePrices | undefined {
  const { read_price, write_price, long_write_price } = cache ?? {}
  if (read_price === undefined && write_price === undefined && long_write_price === undefined) return undefined
  return { read_price, write_price, long_write_price }
}

export function normalizeFastPrices(fast?: ModelTextRates): ModelTextRates | undefined {
  if (!fast) return undefined
  const { input_price, output_price, request_price } = fast
  const cache = normalizeCacheOverrides(fast.cache)
  if (input_price === undefined && output_price === undefined && request_price === undefined && !cache) return undefined
  return { input_price, output_price, request_price, cache }
}

function isSecretOption(key: string): boolean {
  // GetOptions in Go also returns TurnstileSecretKey, which ends in neither Token nor Secret.
  return /(?:Token|Secret(?:Key)?)$/i.test(key)
}

export async function getOptions(signal?: AbortSignal): Promise<Record<string, string>> {
  const entries = await request<OptionEntry[]>(OPTIONS_PATH, { signal })
  if (!Array.isArray(entries)) throw new Error('服务器返回了无效的设置列表。')
  return Object.fromEntries(entries
    .filter((entry) => typeof entry?.key === 'string' && typeof entry.value === 'string' && !isSecretOption(entry.key))
    .map(({ key, value }) => [key, value]))
}

export async function updateOption(key: string, value: string): Promise<void> {
  try {
    await request(OPTIONS_PATH, { method: 'PUT', body: { key, value } })
  } catch (error) {
    if (isSecretOption(key)) throw new Error('凭证更新失败，请重试。')
    throw error
  }
}

function isOptionalPrice(value: unknown): boolean {
  return value === undefined || (typeof value === 'number' && Number.isFinite(value) && value >= 0)
}

function isCachePrices(cache: ModelCachePrices): boolean {
  return cache !== null && typeof cache === 'object' && !Array.isArray(cache)
    && isOptionalPrice(cache.read_price)
    && isOptionalPrice(cache.write_price)
    && isOptionalPrice(cache.long_write_price)
}

function isFastPrices(fast: ModelTextRates): boolean {
  return fast !== null && typeof fast === 'object' && !Array.isArray(fast)
    && isOptionalPrice(fast.input_price)
    && isOptionalPrice(fast.output_price)
    && isOptionalPrice(fast.request_price)
    && (fast.cache === undefined || isCachePrices(fast.cache))
}

function isContextOverrides(rates: ModelTextRates): boolean {
  return isFastPrices(rates) && rates.request_price === undefined
}

function isContextTiers(tiers: unknown): tiers is ModelContextPriceTier[] {
  if (!Array.isArray(tiers)) return false
  let previousThreshold = 0
  for (const tier of tiers as ModelContextPriceTier[]) {
    if (!isContextOverrides(tier) || !Number.isSafeInteger(tier.min_input_tokens) || tier.min_input_tokens <= previousThreshold
      || (tier.fast !== undefined && !isContextOverrides(tier.fast))) return false
    previousThreshold = tier.min_input_tokens
  }
  return true
}

function isModelPrice(row: ModelPrice | null | undefined): row is ModelPrice {
  return typeof row?.model_name === 'string'
    && Number.isSafeInteger(row.channel_type)
    && isOptionalPrice(row.input_price)
    && isOptionalPrice(row.output_price)
    && (row.input_price === undefined) === (row.output_price === undefined)
    && isOptionalPrice(row.request_price)
    && (row.cache === undefined || (row.input_price !== undefined && row.request_price === undefined && isCachePrices(row.cache)))
    && (row.cache_type === undefined || row.cache_type === 'read' || row.cache_type === 'openai' || row.cache_type === 'claude')
    && (row.supports_request_price === undefined || typeof row.supports_request_price === 'boolean')
    && (row.supports_fast_price === undefined || typeof row.supports_fast_price === 'boolean')
    && (row.supports_context_pricing === undefined || typeof row.supports_context_pricing === 'boolean')
    && (row.fast_enabled === undefined || typeof row.fast_enabled === 'boolean')
    && (row.fast === undefined || isFastPrices(row.fast))
    && (row.context_tiers === undefined || (isContextTiers(row.context_tiers) && (row.context_tiers.length === 0 || row.input_price !== undefined)))
    && Object.values(MODEL_UNIT_PRICE_FIELDS).every((field) => isOptionalPrice(row[field]))
    && (row.default_price_type === undefined || (typeof row.default_price_type === 'string' && Object.hasOwn(MODEL_UNIT_PRICE_FIELDS, row.default_price_type)))
    && (row.version === undefined || typeof row.version === 'string')
}

export async function getModelPrices(signal?: AbortSignal): Promise<ModelPrice[]> {
  const rows = await request<ModelPrice[]>(MODEL_PRICES_PATH, { signal, query: { include_inactive: 1 } })
  if (!Array.isArray(rows) || !rows.every(isModelPrice)) throw new Error('服务器返回了无效的模型价格。')
  return rows
}

function sameCachePrices(left?: ModelCachePrices, right?: ModelCachePrices): boolean {
  return left?.read_price === right?.read_price && left?.write_price === right?.write_price
    && left?.long_write_price === right?.long_write_price
}

function sameTokenRates(left?: ModelTokenRates, right?: ModelTokenRates): boolean {
  return left?.input_price === right?.input_price && left?.output_price === right?.output_price
    && sameCachePrices(left?.cache, right?.cache)
}

export function sameContextTiers(left: ModelContextPriceTier[], right: ModelContextPriceTier[]): boolean {
  return left.length === right.length && left.every((tier, i) => (
    tier.min_input_tokens === right[i].min_input_tokens && sameTokenRates(tier, right[i])
      && sameTokenRates(tier.fast, right[i].fast)
  ))
}

function matchesPriceUpdate(saved: ModelPrice, update: ModelPriceUpdate): boolean {
  if (update.type !== 'text') return saved[MODEL_UNIT_PRICE_FIELDS[update.type]] === update.price
  const { input_price, output_price, request_price, fast, context_tiers } = update.prices
  const cache = request_price === undefined ? update.prices.cache : undefined
  return saved.request_price === request_price
    && (input_price === undefined || (saved.input_price === input_price && saved.output_price === output_price))
    && (saved.cache === undefined) === (cache === undefined) && sameCachePrices(saved.cache, cache)
    && saved.fast?.request_price === fast?.request_price && sameTokenRates(saved.fast, fast)
    // The server omits a cleared list in its canonical response.
    && (context_tiers === undefined || sameContextTiers(saved.context_tiers ?? [], context_tiers))
}

export async function updateModelPrice(
  { model_name, channel_type, version }: Pick<ModelPrice, 'model_name' | 'channel_type' | 'version'>,
  update: ModelPriceUpdate,
  channelId?: number,
): Promise<ModelPrice> {
  const body = { model_name, channel_type, expected_version: version ?? '', channel_id: channelId }
  if (update.type === 'text') {
    const { input_price, output_price, request_price, cache, fast, context_tiers } = update.prices
    if (context_tiers !== undefined && !isContextTiers(context_tiers)) throw new Error('上下文区间无效。')
    Object.assign(body, {
      input_price, output_price, request_price,
      cache: request_price === undefined ? cache : undefined,
      fast: normalizeFastPrices(fast),
      ...(context_tiers !== undefined && { context_tiers }),
    })
  } else {
    Object.assign(body, { [MODEL_UNIT_PRICE_FIELDS[update.type]]: update.price })
  }

  const saved = await request<ModelPrice>(MODEL_PRICES_PATH, { method: 'PUT', body })
  if (!isModelPrice(saved) || saved.model_name !== model_name || saved.channel_type !== channel_type || !matchesPriceUpdate(saved, update)) {
    throw new Error('服务器返回了无效的模型价格。')
  }
  return saved
}

const LOG_MAINTENANCE_PATH = '/api/log/'

export const LOG_CATEGORIES = ['call', 'quota', 'channel', 'security', 'operation'] as const
export const MAX_LOG_RETENTION_DAYS = 3650
export type LogCategory = (typeof LOG_CATEGORIES)[number]
export type LogRetention = Record<LogCategory, number>

/** 删除所选类别中严格早于指定 Unix 秒的日志，返回清理条数。 */
export async function deleteHistoryLogs(category: LogCategory, targetTimestamp: number): Promise<number> {
  if (!LOG_CATEGORIES.includes(category)) throw new Error('请选择日志类别。')
  if (!Number.isSafeInteger(targetTimestamp) || targetTimestamp <= 0) throw new Error('请选择有效的截止时间。')
  const count = await request<number>(LOG_MAINTENANCE_PATH, {
    method: 'DELETE',
    query: { category, target_timestamp: targetTimestamp },
  })
  if (!Number.isSafeInteger(count) || count < 0) throw new Error('服务器未返回有效的清理条数。')
  return count
}

function validateLogRetention(days: LogRetention): LogRetention {
  if (!days || !LOG_CATEGORIES.every((category) => (
    Number.isInteger(days[category]) && days[category] >= 0 && days[category] <= MAX_LOG_RETENTION_DAYS
  ))) {
    throw new Error('服务器返回了无效的日志保留设置。')
  }
  return days
}

export async function getLogRetention(signal: AbortSignal): Promise<LogRetention> {
  return validateLogRetention(await request<LogRetention>(`${LOG_MAINTENANCE_PATH}retention`, { signal }))
}

export async function saveLogRetention(days: LogRetention): Promise<LogRetention> {
  return validateLogRetention(await request<LogRetention>(`${LOG_MAINTENANCE_PATH}retention`, { method: 'PUT', body: days }))
}

export async function findRequestFailures(requestId: string, signal: AbortSignal): Promise<LogEntry[]> {
  if (!requestId || new TextEncoder().encode(requestId).length > 128) throw new Error('请输入有效的请求 ID')
  const rows = await request<LogEntry[]>(`${LOG_MAINTENANCE_PATH}runtime`, { query: { request_id: requestId }, signal })
  if (!Array.isArray(rows) || !rows.every((row) => (
    row?.request_id === requestId && Number.isSafeInteger(row.created_at)
      && (row.attempts === undefined || (Array.isArray(row.attempts) && row.attempts.every((attempt) => Boolean(attempt))))
  ))) {
    throw new Error('日志响应格式无效')
  }
  return rows
}

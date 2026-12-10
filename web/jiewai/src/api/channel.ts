import { getSelf } from './auth'
import { ApiError, request } from './client'

export const CHANNEL_STATUS = { enabled: 1, disabled: 2, autoDisabled: 3 } as const

export interface ChannelSummary {
  id: number
  type: number
  status: number
  name: string
  weight: number | null
  priority: number | null
  test_time: number
  response_time: number
  /** 上游供应商余额，仍以其原有数值和单位返回。 */
  balance: number
  balance_updated_time: number
  /** 本站累计消费金额。 */
  spent_amount: string
  models: string
  group: string
}

export interface ChannelDetail extends ChannelSummary {
  base_url: string | null
  other: string | null
  model_mapping: string | null
  config: string
}

export interface ChannelInput {
  type?: number
  name?: string
  key?: string
  base_url?: string
  other?: string
  models?: string
  group?: string
  model_mapping?: string
  config?: string
  priority?: number
  weight?: number
}

export type ChannelTestScope = 'all' | 'disabled'

const CHANNEL_PATH = '/api/channel'
const BASE_URL: string = import.meta.env.VITE_API_BASE ?? ''

function toSummary({ id, type, status, name, weight, priority, test_time, response_time, balance, balance_updated_time, spent_amount, models, group }: ChannelSummary): ChannelSummary {
  return { id, type, status, name, weight, priority, test_time, response_time, balance, balance_updated_time, spent_amount, models, group }
}

/** 页码从 0 开始，后端列表响应没有总数。 */
export async function listChannels(page: number, signal?: AbortSignal, pageSize?: number): Promise<ChannelSummary[]> {
  const rows = await request<ChannelSummary[] | null>(`${CHANNEL_PATH}/`, { query: { p: page, page_size: pageSize }, signal })
  return (rows ?? []).map(toSummary)
}

/** 后端按 ID 或名称前缀匹配，返回全部结果。 */
export async function searchChannels(keyword: string, signal?: AbortSignal): Promise<ChannelSummary[]> {
  const rows = await request<ChannelSummary[] | null>(`${CHANNEL_PATH}/search`, { query: { keyword }, signal })
  return (rows ?? []).map(toSummary)
}

export async function getChannel(id: number, signal?: AbortSignal): Promise<ChannelDetail> {
  const channel = await request<ChannelDetail>(`${CHANNEL_PATH}/${id}`, { signal })
  if (channel?.id !== id) throw new ApiError('无法加载渠道详情。')
  const { base_url, other, model_mapping, config } = channel
  return { ...toSummary(channel), base_url, other, model_mapping, config }
}

export const createChannel = (body: ChannelInput & { key: string }) =>
  request(`${CHANNEL_PATH}/`, { method: 'POST', body })

// PUT 的响应包含完整渠道（包括密钥），页面只需要成功状态。
export async function updateChannel(body: ChannelInput & { id: number }): Promise<void> {
  await request<unknown>(`${CHANNEL_PATH}/`, { method: 'PUT', body })
}

export const setChannelStatus = (id: number, status: typeof CHANNEL_STATUS.enabled | typeof CHANNEL_STATUS.disabled) =>
  updateChannel({ id, status } as ChannelInput & { id: number; status: number })

export const deleteChannel = (id: number) => request(`${CHANNEL_PATH}/${id}`, { method: 'DELETE' })
export const deleteDisabledChannels = () => request<number>(`${CHANNEL_PATH}/disabled`, { method: 'DELETE' })

type ChannelEnvelope = { success?: boolean; message?: string }

// 渠道批量测试和余额将结果写在响应的顶层。
async function readChannelResponse<T extends object>(path: string, signal?: AbortSignal): Promise<T & ChannelEnvelope> {
  const response = await fetch(BASE_URL + CHANNEL_PATH + path, { signal, cache: 'no-store' })
  const payload: (T & ChannelEnvelope) | null = await response.json().catch(() => null)
  if (response.status === 401 || (payload?.success === false && payload.message === '用户已被封禁')) {
    // 由共享请求客户端同步登录状态。
    void getSelf().catch(() => undefined)
  }
  if (!response.ok || !payload || typeof payload !== 'object') {
    throw new ApiError(payload?.message || `请求失败（HTTP ${response.status}）`, response.status)
  }
  return payload
}

export async function testChannels(scope: ChannelTestScope): Promise<void> {
  const result = await readChannelResponse(`/test?${new URLSearchParams({ scope })}`)
  if (!result.success) throw new ApiError(result.message || '无法启动渠道测试。')
}

export async function updateChannelBalance(id: number): Promise<number> {
  const result = await readChannelResponse<{ balance?: number }>(`/update_balance/${id}`)
  if (!result.success || typeof result.balance !== 'number') throw new ApiError(result.message || '无法刷新渠道余额。')
  return result.balance
}

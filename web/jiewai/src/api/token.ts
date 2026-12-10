import type { Token } from '../types/api'
import { request } from './client'

/** 创建和更新时后端只认这些字段，其余会被忽略。 */
export interface TokenInput {
  id?: number
  name: string
  expired_time: number
  remaining_amount?: string
  unlimited_quota?: boolean
  models: string | null
  subnet: string | null
}

export interface TokenOrder {
  column: 'name' | 'spent_amount' | 'remaining_amount' | 'expired_time' | 'status' | 'accessed_time' | 'created_time'
  direction: 'ascending' | 'descending'
}

/** 页码从 0 开始，列表响应不含总数。 */
export const listTokens = (page: number, order?: TokenOrder, signal?: AbortSignal, pageSize?: number) =>
  request<Token[] | null>('/api/token/', {
    query: { p: page, order: order?.column, direction: order?.direction, page_size: pageSize },
    signal,
  })

export const searchTokens = (keyword: string, order?: TokenOrder, signal?: AbortSignal) =>
  request<Token[] | null>('/api/token/search', {
    query: { keyword, order: order?.column ?? 'id', direction: order?.direction },
    signal,
  })

export const getToken = (id: number, signal?: AbortSignal) =>
  request<Token>(`/api/token/${id}`, { signal })

export const getAvailableModels = (signal?: AbortSignal) =>
  request<string[] | null>('/api/user/available_models', { signal })

export const createToken = (input: TokenInput) =>
  request<Token>('/api/token/', { method: 'POST', body: input })

export const updateToken = (input: TokenInput & { id: number }) =>
  request<Token>('/api/token/', { method: 'PUT', body: input })

/** 只改状态：后端在 status_only 存在时只更新 status。 */
export const setTokenStatus = (id: number, status: number) =>
  request<Token>('/api/token/', { method: 'PUT', query: { status_only: 'true' }, body: { id, status } })

export const deleteToken = (id: number) => request(`/api/token/${id}`, { method: 'DELETE' })

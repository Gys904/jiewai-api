import type { ApiResponse } from '../types/api'
import { ApiError, request } from './client'

export const REDEMPTION_ENABLED = 1
export const REDEMPTION_DISABLED = 2
export const REDEMPTION_USED = 3

export interface Redemption {
  id: number
  key: string
  status: number
  name: string
  amount: string
  created_time: number
  redeemed_time: number
}

interface RedemptionInput {
  name: string
  amount: string
}

export interface RedemptionBatch {
  codes: string[]
  error?: string
}

export const listRedemptions = (page: number, signal?: AbortSignal, pageSize?: number) =>
  request<Redemption[] | null>('/api/admin/redemption/', { query: { p: page, page_size: pageSize }, signal })

export const searchRedemptions = (keyword: string, signal?: AbortSignal) =>
  request<Redemption[] | null>('/api/admin/redemption/search', { query: { keyword }, signal })

export const getRedemption = (id: number, signal?: AbortSignal) =>
  request<Redemption>(`/api/admin/redemption/${id}`, { signal })

export async function createRedemptions({ name, amount, count }: RedemptionInput & { count: number }): Promise<RedemptionBatch> {
  // 批量生成可能写入一部分兑换码后失败。保留失败响应里的已生成兑换码。
  const response = await fetch(`${import.meta.env.VITE_API_BASE ?? ''}/api/admin/redemption/`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name, amount, count }),
  })
  const payload: ApiResponse<string[] | null> | undefined = await response.json().catch(() => undefined)
  if (!payload || typeof payload.success !== 'boolean') {
    throw new ApiError(`请求失败（HTTP ${response.status}）`, response.status)
  }

  const codes = payload.data ?? []
  if (!payload.success) {
    const message = payload.message || '生成兑换码失败。'
    if (codes.length > 0) return { codes, error: message }
    throw new ApiError(message, response.status)
  }
  if (codes.length === 0) throw new ApiError('服务器未返回生成的兑换码。', response.status)
  return { codes }
}

export const updateRedemption = (id: number, { name, amount }: RedemptionInput) =>
  request<Redemption>('/api/admin/redemption/', { method: 'PUT', body: { id, name, amount } })

export const setRedemptionStatus = (id: number, status: typeof REDEMPTION_ENABLED | typeof REDEMPTION_DISABLED) =>
  request<Redemption>('/api/admin/redemption/', { method: 'PUT', query: { status_only: true }, body: { id, status } })

export const deleteRedemption = (id: number) => request(`/api/admin/redemption/${id}`, { method: 'DELETE' })

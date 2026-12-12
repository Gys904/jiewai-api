import type { Token } from '../types/api'
import { request } from './client'

interface TokenInput {
  name: string
  expired_time: number
  remaining_amount?: string
  unlimited_quota?: boolean
  subnet: string | null
}

export type TokenModelAuthorization =
  | { model_scope: 'all'; models?: never; model_group_ids?: never; expected_models?: never }
  | { model_scope: 'groups'; model_group_ids: number[]; expected_models: string[]; models?: never }
  | { model_scope: 'models'; models: string; model_group_ids?: never; expected_models?: never }

/** Omit model fields on edit to preserve the stored whitelist. */
type UnchangedModelAuthorization = { [Field in keyof TokenModelAuthorization]?: never }

export interface TokenModelOptions {
  models: string[]
  groups: { id: number; name: string; model_names: string[] }[]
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

export async function getTokenModelOptions(signal?: AbortSignal): Promise<TokenModelOptions> {
  const options = await request<TokenModelOptions>('/api/token/model-options', { signal })
  if (!Array.isArray(options?.models) || !options.models.every((name) => typeof name === 'string')
    || !Array.isArray(options.groups) || !options.groups.every((group) => Number.isSafeInteger(group?.id)
      && typeof group.name === 'string' && Array.isArray(group.model_names)
      && group.model_names.every((name) => typeof name === 'string'))) {
    throw new Error('无法加载模型选项。')
  }
  return options
}

export const createToken = (input: TokenInput & TokenModelAuthorization) =>
  request<Token>('/api/token/', { method: 'POST', body: input })

export const updateToken = (input: TokenInput & { id: number } & (TokenModelAuthorization | UnchangedModelAuthorization)) =>
  request<Token>('/api/token/', { method: 'PUT', body: input })

/** 只改状态：后端在 status_only 存在时只更新 status。 */
export const setTokenStatus = (id: number, status: number) =>
  request<Token>('/api/token/', { method: 'PUT', query: { status_only: 'true' }, body: { id, status } })

export const deleteToken = (id: number) => request(`/api/token/${id}`, { method: 'DELETE' })

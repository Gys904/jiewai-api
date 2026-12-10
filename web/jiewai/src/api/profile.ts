import type { User } from '../types/api'
import { request } from './client'

export type ProfileChanges = Partial<Pick<User, 'username' | 'display_name'>>

export const updateProfile = (changes: ProfileChanges & { password?: string }) =>
  request('/api/user/self', { method: 'PUT', body: changes })

export const bindEmail = (email: string, code: string) =>
  request('/api/oauth/email/bind', { query: { email, code } })

export const bindWeChat = (code: string) =>
  request('/api/oauth/wechat/bind', { query: { code } })

export const getInviteCode = () => request<string>('/api/user/aff')

export interface SystemToken {
  id: string
  token: string
  created_time: number
}

const systemTokensPath = '/api/user/system_tokens'

function isSystemToken(value: unknown): value is SystemToken {
  if (!value || typeof value !== 'object') return false
  return 'id' in value && typeof value.id === 'string' && value.id.length > 0 &&
    'token' in value && typeof value.token === 'string' && value.token.length > 0 &&
    'created_time' in value && typeof value.created_time === 'number' &&
    Number.isSafeInteger(value.created_time) && value.created_time >= 0
}

export async function listSystemTokens(signal?: AbortSignal): Promise<SystemToken[]> {
  const data = await request<unknown>(systemTokensPath, { signal })
  if (!Array.isArray(data) || !data.every(isSystemToken)) throw new Error('站点返回的系统访问令牌列表无效。')
  return data
}

export async function createSystemToken(): Promise<SystemToken> {
  const data = await request<unknown>(systemTokensPath, { method: 'POST', body: {} })
  if (!isSystemToken(data)) throw new Error('站点尚未返回系统访问令牌。')
  return data
}

export const deleteSystemToken = (id: string) =>
  request(`${systemTokensPath}/${encodeURIComponent(id)}`, { method: 'DELETE' })

export const deleteSelf = () => request('/api/user/self', { method: 'DELETE' })

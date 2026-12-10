import type { ApiResponse, User } from '../types/api'
import { ApiError, request } from './client'

interface RegisterInput {
  username: string
  password: string
  email?: string
  verification_code?: string
  aff_code?: string
}

export type OAuthProvider = 'github' | 'lark'

export const sendEmailVerification = (email: string, turnstile?: string) =>
  request('/api/verification', { query: { email, turnstile } })

export const registerWithChallenge = (input: RegisterInput, turnstile?: string) =>
  request('/api/user/register', { method: 'POST', body: input, query: { turnstile } })

export const sendPasswordResetEmail = (email: string, turnstile?: string) =>
  request('/api/reset_password', { query: { email, turnstile } })

export const resetPassword = (email: string, token: string) =>
  request<string>('/api/user/reset', { method: 'POST', body: { email, token } })

export const loginWithWeChat = (code: string) =>
  request<User>('/api/oauth/wechat', { query: { code } })

const API_BASE: string = import.meta.env.VITE_API_BASE ?? ''

// 已登录时回调返回 message: 'bind'，没有 data。这里保留完整响应。
async function requestOAuth<T>(endpoint: 'state' | OAuthProvider, query?: URLSearchParams) {
  const url = `${API_BASE}/api/oauth/${endpoint}${query ? `?${query}` : ''}`
  const response = await fetch(url, {
    credentials: 'same-origin',
    cache: 'no-store',
    referrerPolicy: 'no-referrer',
  })
  const payload = (await response.json().catch(() => null)) as ApiResponse<T> | null
  if (!response.ok || !payload?.success) {
    throw new ApiError(payload?.message || `请求失败（HTTP ${response.status}）`, response.status)
  }
  return payload
}

export async function getOAuthState(): Promise<string> {
  const { data } = await requestOAuth<string>('state')
  if (typeof data !== 'string' || !data) throw new ApiError('无法创建授权会话，请重试')
  return data
}

export async function completeOAuth(provider: OAuthProvider, code: string, state: string) {
  const { message, data } = await requestOAuth<User>(provider, new URLSearchParams({ code, state }))
  if (message === 'bind') return 'bind'
  if (typeof data?.id !== 'number') throw new ApiError('授权响应无效，请重新发起授权')
  return 'login'
}

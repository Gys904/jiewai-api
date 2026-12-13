import type { ApiResponse, User } from '../types/api'
import { ApiError, request } from './client'

interface RegisterInput {
  username: string
  password: string
  email?: string
  verification_code?: string
  aff_code?: string
}

export type OAuthProvider = 'github' | 'google'
export type OAuthIntent = 'login' | 'bind'

function turnstileHeaders(token?: string) {
  return token ? { 'X-Turnstile-Token': token } : undefined
}

export function isTurnstileError(error: unknown) {
  return error instanceof ApiError && error.code === 'turnstile_error'
}

export const sendEmailVerification = (email: string, turnstile?: string) =>
  request('/api/verification', { query: { email }, headers: turnstileHeaders(turnstile) })

export const loginWithPassword = (username: string, password: string, turnstile?: string) =>
  request<User>('/api/user/login', { method: 'POST', body: { username, password }, headers: turnstileHeaders(turnstile) })

export const registerWithChallenge = (input: RegisterInput, turnstile?: string) =>
  request('/api/user/register', { method: 'POST', body: input, headers: turnstileHeaders(turnstile) })

export const sendPasswordResetEmail = (email: string, turnstile?: string) =>
  request('/api/reset_password', { query: { email }, headers: turnstileHeaders(turnstile) })

export const resetPassword = (email: string, token: string) =>
  request<string>('/api/user/reset', { method: 'POST', body: { email, token } })

// 绑定完成时返回 message: 'bind'，没有 data。这里保留完整响应。
async function requestOAuth<T>(endpoint: OAuthProvider | `${OAuthProvider}/start`, body: { intent: OAuthIntent } | { code: string; state: string }) {
  const response = await fetch(`/api/oauth/${endpoint}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'Accept-Language': document.documentElement.lang },
    body: JSON.stringify(body),
    mode: 'same-origin',
    credentials: 'same-origin',
    cache: 'no-store',
    redirect: 'error',
    // 保留浏览器生成的 Origin，但不让 Referer 带上回调参数。
    referrerPolicy: 'origin',
  })
  const payload = (await response.json().catch(() => null)) as ApiResponse<T> | null
  if (!response.ok || !payload?.success) {
    throw new ApiError(payload?.message || '请求失败', response.status, payload?.code)
  }
  return payload
}

export async function getOAuthAuthorizationUrl(provider: OAuthProvider, intent: OAuthIntent): Promise<URL> {
  const { data } = await requestOAuth<string>(`${provider}/start`, { intent })
  if (typeof data === 'string') {
    try {
      const url = new URL(data)
      if (url.protocol === 'https:' && !url.username && !url.password) return url
    } catch {
      // 无效地址按无效授权响应处理，不输出响应内容。
    }
  }
  throw new ApiError('授权响应无效，请重新发起授权')
}

export async function completeOAuth(provider: OAuthProvider, code: string, state: string) {
  const { message, data } = await requestOAuth<User>(provider, { code, state })
  if (message === 'bind') return 'bind'
  if (!data || !Number.isSafeInteger(data.id) || data.id <= 0) throw new ApiError('授权响应无效，请重新发起授权')
  return 'login'
}

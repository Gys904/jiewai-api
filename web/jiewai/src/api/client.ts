import type { ApiResponse } from '../types/api'

export class ApiError extends Error {
  status: number
  code?: string

  constructor(message: string, status = 200, code?: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
  }
}

const BASE_URL: string = import.meta.env.VITE_API_BASE ?? ''

/** 后端 authHelper 在会话失效时返回 HTTP 401；用户被封禁时返回 200 加这条消息，同时清掉会话。 */
const FORCED_LOGOUT_MESSAGES = ['用户已被封禁']

let onUnauthorized: (() => void) | null = null

/** 注册会话失效时的回调（由 AuthProvider 设置），传 null 取消。 */
export function setUnauthorizedHandler(handler: (() => void) | null): void {
  onUnauthorized = handler
}

type Query = Record<string, string | number | boolean | undefined>

interface RequestOptions {
  method?: 'GET' | 'POST' | 'PUT' | 'DELETE'
  query?: Query
  body?: unknown
  signal?: AbortSignal
  headers?: HeadersInit
}

function buildUrl(path: string, query?: Query): string {
  const params = new URLSearchParams()
  for (const [key, value] of Object.entries(query ?? {})) {
    if (value !== undefined) params.set(key, String(value))
  }
  const qs = params.toString()
  return BASE_URL + path + (qs ? `?${qs}` : '')
}

/**
 * 发请求并取出 data。success 为 false、响应不是 JSON 时抛 ApiError，
 * 调用方用 try/catch 处理，不会拿到 undefined。鉴权靠 session cookie，同源默认会带上。
 */
export async function request<T = undefined>(
  path: string,
  { method = 'GET', query, body, signal, headers: customHeaders }: RequestOptions = {},
): Promise<T> {
  const headers = new Headers(customHeaders)
  headers.set('Accept-Language', document.documentElement.lang)
  if (body !== undefined) headers.set('Content-Type', 'application/json')

  const res = await fetch(buildUrl(path, query), {
    method,
    signal,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  })

  let payload: ApiResponse<T> | undefined
  try {
    payload = await res.json()
  } catch {
    payload = undefined
  }

  if (!signal?.aborted && (
    res.status === 401 || (payload && !payload.success && FORCED_LOGOUT_MESSAGES.includes(payload.message))
  )) {
    onUnauthorized?.()
  }

  if (!payload) throw new ApiError(`请求失败（HTTP ${res.status}）`, res.status)
  if (!payload.success) throw new ApiError(payload.message || '请求失败', res.status, payload.code)
  return payload.data as T
}

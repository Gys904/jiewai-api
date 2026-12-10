import type { User } from '../types/api'
import { request } from './client'

export const login = (username: string, password: string) =>
  request<User>('/api/user/login', { method: 'POST', body: { username, password } })

export const logout = () => request('/api/user/logout')

export const getSelf = (signal?: AbortSignal) => request<User>('/api/user/self', { signal })

import type { User } from '../types/api'
import { request } from './client'

export const USER_ROLE_COMMON = 1
export const USER_STATUS_ENABLED = 1
export const USER_STATUS_DISABLED = 2
export const USER_STATUS_DELETED = 3

export interface AdminUser extends User {
  email: string
  github_id: string
  wechat_id: string
  lark_id: string
  oidc_id: string
  group: string
  balance: string
  spent_amount: string
  request_count: number
}

export interface AdminUserCreateInput {
  username: string
  password: string
  display_name: string
}

export interface AdminUserUpdateInput extends Partial<AdminUserCreateInput> {
  id: number
  group?: string
  balance?: string
}

export type AdminUserOrder = 'id' | 'balance' | 'spent_amount' | 'request_count'
export type AdminUserAction = 'promote' | 'demote' | 'enable' | 'disable' | 'delete'

export const listAdminUsers = (page: number, order: AdminUserOrder, signal?: AbortSignal, pageSize?: number) =>
  request<AdminUser[] | null>('/api/user/', {
    query: { p: page, order: order === 'id' ? undefined : order, page_size: pageSize },
    signal,
  })

export async function searchAdminUsers(keyword: string, signal?: AbortSignal) {
  const users = await request<AdminUser[] | null>('/api/user/search', { query: { keyword }, signal })
  // 搜索接口会返回软删除的账号，列表接口会排除这些账号。
  return (users ?? []).filter((user) => user.status !== USER_STATUS_DELETED)
}

export const getAdminUser = (id: number, signal?: AbortSignal) =>
  request<AdminUser>(`/api/user/${id}`, { signal })

export const createAdminUser = ({ username, password, display_name }: AdminUserCreateInput) =>
  request('/api/user/', { method: 'POST', body: { username, password, display_name } })

export const updateAdminUser = ({ id, username, password, display_name, group, balance }: AdminUserUpdateInput) =>
  request('/api/user/', { method: 'PUT', body: { id, username, password, display_name, group, balance } })

export const manageAdminUser = (username: string, action: AdminUserAction) =>
  request<Pick<AdminUser, 'role' | 'status'>>('/api/user/manage', { method: 'POST', body: { username, action } })

export const creditAdminUser = (userId: number, amount: string, remark: string) =>
  request('/api/topup', { method: 'POST', body: { user_id: userId, amount, remark } })

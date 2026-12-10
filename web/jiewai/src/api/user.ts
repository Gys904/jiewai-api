import type { DashboardRow } from '../types/api'
import { request } from './client'

export const getDashboard = (signal?: AbortSignal) =>
  request<DashboardRow[] | null>('/api/user/dashboard', { signal })

export const getHomePageContent = (signal?: AbortSignal) =>
  request<string>('/api/home_page_content', { signal })

/** 兑换码充值，返回十进制到账金额。 */
export const topUp = (key: string) =>
  request<string>('/api/user/topup', { method: 'POST', body: { key } })

import type { SiteStatus } from '../types/api'
import { request } from './client'

export const getStatus = (signal?: AbortSignal) => request<SiteStatus>('/api/status', { signal })

export const getNotice = (signal?: AbortSignal) => request<string>('/api/notice', { signal })

export const getAbout = (signal?: AbortSignal) => request<string>('/api/about', { signal })

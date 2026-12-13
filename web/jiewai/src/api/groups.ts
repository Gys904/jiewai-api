import { request } from './client'

export const listGroups = (signal?: AbortSignal) => request<string[] | null>('/api/admin/group/', { signal })

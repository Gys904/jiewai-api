import { createContext, useContext } from 'react'
import type { SiteStatus } from '../types/api'

export const DEFAULT_SITE_NAME = 'Jiewai API'

export interface StatusContextValue {
  status: SiteStatus | null
  loading: boolean
  error: string | null
  reload: () => Promise<void>
}

export const StatusContext = createContext<StatusContextValue | null>(null)

export function useStatus(): StatusContextValue {
  const ctx = useContext(StatusContext)
  if (!ctx) throw new Error('useStatus 必须在 StatusProvider 内使用')
  return ctx
}

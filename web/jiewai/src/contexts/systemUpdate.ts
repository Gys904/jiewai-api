import { createContext, useContext } from 'react'
import type { SystemRelease } from '../lib/systemUpdate'

export interface SystemUpdateContextValue {
  repository: string | null
  currentVersion?: string
  release: SystemRelease | null
  releaseUrl?: string
  checkedAt?: number
  checking: boolean
  hasUpdate: boolean
  isCurrent: boolean
  ignored: boolean
  checkNow: () => void
  setIgnored: (ignored: boolean) => void
}

export const SystemUpdateContext = createContext<SystemUpdateContextValue | null>(null)

export function useSystemUpdate() {
  const context = useContext(SystemUpdateContext)
  if (!context) throw new Error('useSystemUpdate 必须在 SystemUpdateProvider 内使用')
  return context
}

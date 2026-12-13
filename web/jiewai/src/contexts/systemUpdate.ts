import { createContext, useContext } from 'react'
import type { useSystemUpgrade } from '../hooks/useSystemUpgrade'
import type { SystemReleaseSummary } from '../lib/systemUpdate'

export interface SystemUpdateContextValue {
  repository: string | null
  currentVersion?: string
  release: SystemReleaseSummary['published']
  releaseStatus: SystemReleaseSummary['release_status']
  releaseUrl?: string
  checkedAt?: number
  checking: boolean
  checkDisabled: boolean
  upgrade?: ReturnType<typeof useSystemUpgrade>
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

import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { getStatus } from '../api/status'
import { getWebUrl } from '../lib/webUrl'
import type { SiteStatus } from '../types/api'
import { DEFAULT_SITE_NAME, StatusContext, type StatusContextValue } from './status'

export function StatusProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<SiteStatus | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)

  const reload = useCallback(async () => {
    try {
      const data = await getStatus()
      setStatus(data)
      setError(null)
      document.title = data.system_name || DEFAULT_SITE_NAME
      const icon = document.querySelector<HTMLLinkElement>('link[rel~="icon"]')
      if (icon) icon.href = getWebUrl(data.logo)?.href ?? '/favicon.svg'
    } catch (e) {
      setError(e instanceof Error ? e.message : '无法连接到服务器')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void reload()
  }, [reload])

  const value = useMemo<StatusContextValue>(
    () => ({ status, loading, error, reload }),
    [status, loading, error, reload],
  )

  return <StatusContext.Provider value={value}>{children}</StatusContext.Provider>
}

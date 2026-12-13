import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { toast } from '@heroui/react'
import { useMatch } from 'react-router'
import { SystemUpdateRequestError, requestSystemReleases } from '../api/systemUpgrade'
import { ROLE_ADMIN, ROLE_ROOT } from '../constants/roles'
import { useSystemUpgrade } from '../hooks/useSystemUpgrade'
import { normalizeUpdateRepository, type SystemReleaseSummary } from '../lib/systemUpdate'
import { i18n } from '../locales'
import { ADMIN_SETTING_PATH } from '../routes/consolePaths'
import { useAuth } from './auth'
import { useStatus } from './status'
import { SystemUpdateContext, type SystemUpdateContextValue } from './systemUpdate'

const checkInterval = 60 * 60 * 1000
const retryMessage = '检查更新失败，请稍后重试。'

function readStorage(key: string): string | null {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

function writeStorage(key: string, value: string | null) {
  try {
    if (value === null) localStorage.removeItem(key)
    else localStorage.setItem(key, value)
  } catch {
    // Keep the in-memory preference if storage is unavailable.
  }
}

export function SystemUpdateProvider({ children }: { children: ReactNode }) {
  const { user } = useAuth()
  const adminId = user && user.role >= ROLE_ADMIN ? user.id : undefined
  const rootId = user?.role === ROLE_ROOT ? user.id : undefined
  return (
    <SystemUpdateScope key={`${adminId}:${rootId}`} adminId={adminId} rootId={rootId}>
      {children}
    </SystemUpdateScope>
  )
}

function SystemUpdateScope({ adminId, rootId, children }: { adminId?: number; rootId?: number; children: ReactNode }) {
  const { status } = useStatus()
  const maintenance = useMatch(`${ADMIN_SETTING_PATH}/logs`)
  const rootPage = rootId !== undefined && Boolean(maintenance)
  const canReadReleases = adminId !== undefined && !rootPage
  const repository = adminId !== undefined ? normalizeUpdateRepository(status?.update_repository) : null
  const [notice, setNotice] = useState<{ summary?: SystemReleaseSummary; attemptedAt?: number; failed: boolean }>()
  const [preference, setPreference] = useState<{ key: string; ignored: boolean }>()
  const [pending, setPending] = useState(false)
  const [accessDenied, setAccessDenied] = useState(false)
  const request = useRef<AbortController | null>(null)

  const receiveSummary = useCallback((summary: SystemReleaseSummary | undefined, checked: boolean) => {
    // A local status read can return an unchecked/unavailable catalog after a
    // restart. Its status wins even when the last successful check was newer.
    setNotice((previous) => ({
      summary: summary ?? previous?.summary,
      attemptedAt: checked ? Date.now() : previous?.attemptedAt,
      failed: !summary,
    }))
  }, [])
  // On the Root maintenance page one check supplies both the job view and the
  // published summary for the reminder. Don't separately request /releases there.
  const upgrade = useSystemUpgrade(rootId, rootPage, receiveSummary)

  useEffect(() => () => {
    const controller = request.current
    request.current = null
    if (controller) {
      controller.abort()
      setPending(false)
    }
  }, [canReadReleases])

  const checkReleases = useCallback(async (manual: boolean) => {
    if (!canReadReleases || request.current) return
    if (!manual && document.visibilityState !== 'visible') return
    if (!navigator.onLine) {
      if (manual) toast.warning(i18n.t('当前已离线，暂时无法检查更新。'))
      return
    }
    const controller = new AbortController()
    request.current = controller
    setPending(true)
    const timeout = window.setTimeout(() => controller.abort(), 20_000)
    try {
      const { data, message } = await requestSystemReleases(controller.signal)
      if (request.current !== controller) return
      receiveSummary(data, true)
      setAccessDenied(false)
      if (manual && (message || data.release_status === 'unavailable')) toast.danger(i18n.t(message || retryMessage))
      else if (manual) toast.success(i18n.t('版本检查完成。'))
    } catch (error) {
      if (request.current !== controller) return
      receiveSummary(undefined, true)
      const denied = error instanceof SystemUpdateRequestError && error.authorizationLost
      if (denied) setAccessDenied(true)
      if (manual) toast.danger(i18n.t(denied ? '登录已过期，请重新登录'
        : controller.signal.aborted ? '检查更新超时，请稍后重试。' : retryMessage))
    } finally {
      window.clearTimeout(timeout)
      if (request.current === controller) {
        request.current = null
        setPending(false)
      }
    }
  }, [canReadReleases, receiveSummary])

  const attemptedAt = notice?.attemptedAt
  useEffect(() => {
    if (!canReadReleases || accessDenied) return
    let timer: number | undefined
    const schedule = () => {
      window.clearTimeout(timer)
      if (document.visibilityState !== 'visible' || !navigator.onLine) return
      const delay = attemptedAt === undefined ? 0 : Math.max(0, attemptedAt + checkInterval - Date.now())
      timer = window.setTimeout(() => void checkReleases(false), delay)
    }
    schedule()
    document.addEventListener('visibilitychange', schedule)
    window.addEventListener('online', schedule)
    return () => {
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', schedule)
      window.removeEventListener('online', schedule)
    }
  }, [canReadReleases, accessDenied, attemptedAt, checkReleases])

  const release = notice?.summary?.published ?? null
  const currentVersion = notice?.summary?.current_version || status?.version?.trim() || undefined
  const releaseStatus = notice?.failed ? 'unavailable' : notice?.summary?.release_status ?? 'unchecked'
  const preferenceKey = repository && adminId !== undefined && release
    ? `jiewai.update.ignore:${repository}:${adminId}:${release.tag}` : null
  const ignored = preferenceKey !== null && (preference?.key === preferenceKey
    ? preference.ignored : readStorage(preferenceKey) === '1')
  const value: SystemUpdateContextValue = {
    repository, currentVersion, release, releaseStatus, checkedAt: notice?.summary?.checked_at || undefined, ignored,
    checking: rootPage ? upgrade.checking : pending,
    checkDisabled: rootPage ? !upgrade.canCheck : !canReadReleases,
    upgrade: rootPage ? upgrade : undefined,
    releaseUrl: repository && release ? `https://github.com/${repository}/releases/tag/${encodeURIComponent(release.tag)}` : undefined,
    checkNow: rootPage ? upgrade.check : () => void checkReleases(true),
    setIgnored: (next) => {
      if (!preferenceKey) return
      setPreference({ key: preferenceKey, ignored: next })
      writeStorage(preferenceKey, next ? '1' : null)
    },
  }
  return <SystemUpdateContext.Provider value={value}>{children}</SystemUpdateContext.Provider>
}

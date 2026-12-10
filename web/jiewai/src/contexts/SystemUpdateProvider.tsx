import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { toast } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { ROLE_ADMIN } from '../constants/roles'
import { compareSystemVersions, fetchLatestSystemRelease, normalizeUpdateRepository, type SystemRelease } from '../lib/systemUpdate'
import { useAuth } from './auth'
import { useStatus } from './status'
import { SystemUpdateContext, type SystemUpdateContextValue } from './systemUpdate'

const checkInterval = 60 * 60 * 1000
const retryMessage = '检查更新失败，请稍后重试。'
const rateLimitMessage = 'GitHub 查询次数已达上限，请稍后重试。'

type UpdateSnapshot = { release: SystemRelease | null; checkedAt: number; attemptedAt: number }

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
    // Keep the in-memory result if storage is unavailable.
  }
}

function readSnapshot(key: string): UpdateSnapshot | undefined {
  try {
    const stored = readStorage(key)
    if (!stored) return undefined
    const snapshot = JSON.parse(stored) as UpdateSnapshot
    if (!Number.isFinite(snapshot.attemptedAt) || snapshot.attemptedAt > Date.now() || !Number.isFinite(snapshot.checkedAt)) return undefined
    const { release } = snapshot
    if (release !== null && (
      typeof release?.tag !== 'string' || compareSystemVersions(release.tag, release.tag) !== 0 ||
      typeof release.body !== 'string' || typeof release.prerelease !== 'boolean' || !Number.isFinite(release.publishedAt)
    )) return undefined
    return snapshot
  } catch {
    return undefined
  }
}

export function SystemUpdateProvider({ children }: { children: ReactNode }) {
  const { t } = useTranslation()
  const { user } = useAuth()
  const { status, reload } = useStatus()
  const adminId = user && user.role >= ROLE_ADMIN ? user.id : undefined
  const repository = status && adminId !== undefined
    ? normalizeUpdateRepository(status.update_repository)
    : null
  const cacheKey = repository ? `jiewai.update.snapshot:${repository}` : null
  const cached = useMemo(() => cacheKey ? readSnapshot(cacheKey) : undefined, [cacheKey])
  const [saved, setSaved] = useState<{ key: string; snapshot: UpdateSnapshot }>()
  const snapshot = saved?.key === cacheKey ? saved.snapshot : cached
  const scope = repository ? `${repository}:${adminId}` : null
  const [pendingCheck, setPendingCheck] = useState<{ scope: string; controller: AbortController }>()
  const checking = pendingCheck?.scope === scope
  const request = useRef<AbortController | null>(null)
  const [preference, setPreference] = useState<{ key: string; ignored: boolean }>()

  useEffect(() => () => {
    const pending = request.current
    request.current = null
    pending?.abort()
  }, [scope])

  const check = useCallback(async (manual: boolean) => {
    if (!scope || !repository || !cacheKey || request.current) return
    if (!manual && document.visibilityState !== 'visible') return
    if (!navigator.onLine) {
      if (manual) toast.warning(t('当前已离线，暂时无法检查更新。'))
      return
    }

    const controller = new AbortController()
    request.current = controller
    setPendingCheck({ scope, controller })
    void reload()
    let timedOut = false
    const timeout = window.setTimeout(() => {
      timedOut = true
      controller.abort()
    }, 10_000)
    const saveSnapshot = (next: UpdateSnapshot) => {
      setSaved({ key: cacheKey, snapshot: next })
      writeStorage(cacheKey, JSON.stringify(next))
    }
    try {
      const release = await fetchLatestSystemRelease(repository, controller.signal)
      if (request.current !== controller) return
      const now = Date.now()
      saveSnapshot({ release, checkedAt: now / 1000, attemptedAt: now })
      if (manual) toast.success(t('版本检查完成。'))
    } catch (error) {
      if (request.current !== controller) return
      saveSnapshot({ release: snapshot?.release ?? null, checkedAt: snapshot?.checkedAt ?? 0, attemptedAt: Date.now() })
      if (manual) {
        toast.danger(t(timedOut ? '检查更新超时，请稍后重试。'
          : error instanceof Error && error.message === rateLimitMessage ? rateLimitMessage : retryMessage))
      }
    } finally {
      window.clearTimeout(timeout)
      if (request.current === controller) request.current = null
      setPendingCheck((pending) => pending?.controller === controller ? undefined : pending)
    }
  }, [scope, repository, cacheKey, snapshot, reload, t])

  useEffect(() => {
    if (!repository) return
    let timer: number | undefined
    const schedule = () => {
      window.clearTimeout(timer)
      if (document.visibilityState !== 'visible' || !navigator.onLine) return
      const delay = (snapshot?.attemptedAt ?? 0) + checkInterval - Date.now()
      timer = window.setTimeout(() => void check(false), Math.max(0, delay))
    }
    schedule()
    document.addEventListener('visibilitychange', schedule)
    window.addEventListener('online', schedule)
    return () => {
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', schedule)
      window.removeEventListener('online', schedule)
    }
  }, [repository, snapshot, check])

  const release = snapshot?.release ?? null
  const currentVersion = status?.version?.trim() || undefined
  const comparison = compareSystemVersions(currentVersion, release?.tag)
  const preferenceKey = repository && adminId !== undefined && release
    ? `jiewai.update.ignore:${repository}:${adminId}:${release.tag}` : null
  const ignored = preferenceKey !== null && (preference?.key === preferenceKey
    ? preference.ignored : readStorage(preferenceKey) === '1')
  const value: SystemUpdateContextValue = {
    repository, currentVersion, release, checkedAt: snapshot?.checkedAt || undefined, checking, ignored,
    hasUpdate: comparison === -1,
    isCurrent: comparison === 0 || comparison === 1,
    releaseUrl: repository && release ? `https://github.com/${repository}/releases/tag/${encodeURIComponent(release.tag)}` : undefined,
    checkNow: () => void check(true),
    setIgnored: (next) => {
      if (!preferenceKey) return
      setPreference({ key: preferenceKey, ignored: next })
      writeStorage(preferenceKey, next ? '1' : null)
    },
  }

  return <SystemUpdateContext.Provider value={value}>{children}</SystemUpdateContext.Provider>
}

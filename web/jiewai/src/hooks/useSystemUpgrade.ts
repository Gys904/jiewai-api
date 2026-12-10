import { useCallback, useEffect, useRef, useState } from 'react'
import { toast } from '@heroui/react'
import { ApiError } from '../api/client'
import { requestSystemUpgrade, type SystemUpgradeData, type SystemUpgradeJob } from '../api/systemUpgrade'
import { useStatus } from '../contexts/status'
import { compareSystemVersions } from '../lib/systemUpdate'
import { i18n } from '../locales'

const buildVersion: string | undefined = import.meta.env.VITE_APP_VERSION?.trim()
const pollInterval = 3_000
const submissionWindow = 30_000
const stableTag = /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/
const discoveryError = '无法检查可安装版本，请稍后重试。'
const submissionError = '无法启动系统升级，请稍后重试。'
const inProgressMessage = '已有升级任务正在进行。'
const releaseChangedMessage = '当前发布的可安装版本已变化，请重新检查更新。'
const jobLabels = {
  downloading: '正在下载更新…',
  restarting: '正在重启服务…',
  verifying: '正在验证新版本…',
  succeeded: '系统升级成功。',
  failed: '系统升级失败。',
  rolled_back: '升级失败，已回滚。',
} satisfies Record<SystemUpgradeJob['status'], string>
const mismatchMessage = '当前运行版本与升级目标不一致。'

type UpgradeVersions = { from: string; target: string }
type TrackedUpgrade = UpgradeVersions & { pendingUntil?: number; previousJob?: string; reloaded?: boolean }
type Operation = { kind: 'check' | 'poll' } | { kind: 'start'; versions: UpgradeVersions; previousJob?: string }

function readTracking(key?: string): TrackedUpgrade | undefined {
  if (!key) return undefined
  try {
    const saved = sessionStorage.getItem(key)
    const tracking = saved ? JSON.parse(saved) as TrackedUpgrade : undefined
    if (typeof tracking?.from === 'string' && typeof tracking.target === 'string') return tracking
  } catch {
    // The server's job still restores progress if session storage is unavailable.
  }
}

function isBusy(job: SystemUpgradeJob) {
  return job.status === 'downloading' || job.status === 'restarting' || job.status === 'verifying'
}

function sameVersion(left: string, right: string) {
  return left.trim().replace(/^v/i, '') === right.trim().replace(/^v/i, '')
}

function jobKey(job: SystemUpgradeJob) {
  return JSON.stringify([job.from_version, job.target_version, job.status, job.updated_at])
}

function jobLabel(job: SystemUpgradeJob, current: string) {
  return job.status === 'succeeded' && !sameVersion(current, job.target_version) ? mismatchMessage : jobLabels[job.status]
}

function jobError(job: SystemUpgradeJob) {
  if ((job.status === 'failed' || job.status === 'rolled_back') && typeof job.error === 'string') return job.error
}

export function useSystemUpgrade(rootId?: number) {
  const storageKey = rootId === undefined ? undefined : `jiewai.upgrade.pending:${rootId}`
  const { reload } = useStatus()
  const [tracking, setTracking] = useState(() => readTracking(storageKey))
  const tracked = useRef(tracking)
  const [snapshot, setSnapshot] = useState<SystemUpgradeData>()
  const [available, setAvailable] = useState<string>()
  const [checkMessage, setCheckMessage] = useState<string>()
  const [reconnecting, setReconnecting] = useState(false)
  const [operation, setOperation] = useState<'check' | 'start'>()
  const inFlight = useRef<AbortController | null>(null)

  const remember = useCallback((next?: TrackedUpgrade) => {
    tracked.current = next
    setTracking(next)
    if (!storageKey) return false
    try {
      if (next) sessionStorage.setItem(storageKey, JSON.stringify(next))
      else sessionStorage.removeItem(storageKey)
      return true
    } catch {
      return false
    }
  }, [storageKey])

  const acceptStatus = useCallback((data: SystemUpgradeData) => {
    setSnapshot(data)
    setReconnecting(false)
    const { job, current_version } = data
    const previous = tracked.current
    if (job && isBusy(job)) {
      if (!previous || previous.pendingUntil || previous.from !== job.from_version || previous.target !== job.target_version) {
        remember({ from: job.from_version, target: job.target_version })
      }
      return
    }
    if (!previous) return

    // A POST that lost its response can still be accepted after a status read.
    const matches = job && sameVersion(job.from_version, previous.from) && sameVersion(job.target_version, previous.target) &&
      jobKey(job) !== previous.previousJob
    if (!matches && data.enabled && previous.pendingUntil && Date.now() < previous.pendingUntil) return
    if (!job || !matches) {
      remember()
      if (previous.pendingUntil) toast.danger(i18n.t(submissionError))
      return
    }
    if (job.status === 'succeeded' && sameVersion(current_version, job.target_version)) {
      // The refreshed bundle restores the completed job and shows the toast once.
      if (import.meta.env.PROD && buildVersion && !sameVersion(buildVersion, current_version) && !previous.reloaded &&
        remember({ ...previous, reloaded: true })) {
        window.location.reload()
        return
      }
      remember()
      toast.success(i18n.t('系统已升级至 {{version}}。', { version: job.target_version }))
      void reload()
      return
    }
    remember()
    if (job.status === 'succeeded') return
    const error = jobError(job)
    if (error === releaseChangedMessage || error === i18n.t(releaseChangedMessage)) setAvailable(undefined)
    toast.danger(i18n.t(jobLabels[job.status]), { description: error ? i18n.t(error) : undefined })
  }, [reload, remember])

  const run = useCallback(async (next: Operation) => {
    if (!storageKey || inFlight.current) return
    const controller = new AbortController()
    const { signal } = controller
    inFlight.current = controller
    if (next.kind !== 'poll') setOperation(next.kind)
    const timeout = window.setTimeout(() => controller.abort(), next.kind === 'poll' ? 8_000 : 25_000)
    const discover = next.kind === 'check' && !tracked.current
    if (next.kind === 'check') {
      setAvailable(undefined)
      setCheckMessage(undefined)
    }
    if (next.kind === 'start') {
      remember({ ...next.versions, previousJob: next.previousJob, pendingUntil: Date.now() + submissionWindow })
    }
    try {
      const { data } = await requestSystemUpgrade({ signal, version: next.kind === 'start' ? next.versions.target : undefined })
      if (inFlight.current !== controller) return
      acceptStatus(data)
      if (discover && data.enabled && !tracked.current) {
        const { data: release, message } = await requestSystemUpgrade({ check: true, signal })
        if (inFlight.current !== controller) return
        acceptStatus(release)
        if (message) setCheckMessage(message)
        else if (typeof release.available_version === 'string') setAvailable(release.available_version)
      }
    } catch (cause) {
      if (inFlight.current !== controller) return
      const error = cause instanceof ApiError ? cause : undefined
      const concurrent = next.kind === 'start' && error?.status === 409 &&
        (error.message === inProgressMessage || error.message === i18n.t(inProgressMessage))
      if (next.kind === 'start' && error?.message && error.status !== 401 && !concurrent) {
        remember()
        setAvailable(undefined)
        toast.danger(i18n.t(error.message))
      } else if (tracked.current) {
        if (concurrent) toast.warning(i18n.t(inProgressMessage))
        else setReconnecting(true)
      } else if (error?.status !== 404) {
        setCheckMessage(error?.message || discoveryError)
      }
    } finally {
      window.clearTimeout(timeout)
      if (inFlight.current === controller) {
        inFlight.current = null
        if (next.kind !== 'poll') setOperation(undefined)
      }
    }
  }, [acceptStatus, remember, storageKey])

  useEffect(() => {
    if (!storageKey) return
    const timer = window.setTimeout(() => void run({ kind: 'check' }), 0)
    return () => {
      window.clearTimeout(timer)
      const controller = inFlight.current
      inFlight.current = null
      controller?.abort()
    }
  }, [run, storageKey])

  const busy = Boolean(tracking)
  const submitting = operation === 'start'
  useEffect(() => {
    if (!busy || submitting) return
    let active = true
    let timer = window.setTimeout(async function poll() {
      await run({ kind: 'poll' })
      if (active) timer = window.setTimeout(poll, pollInterval)
    }, pollInterval)
    return () => {
      active = false
      window.clearTimeout(timer)
    }
  }, [busy, run, submitting])

  const enabled = snapshot?.enabled === true
  const currentVersion = snapshot?.current_version
  const job = snapshot?.job
  const newer = currentVersion === 'v0.0.0' ? available !== currentVersion : compareSystemVersions(currentVersion, available) === -1
  const targetVersion = enabled && available && stableTag.test(available) && newer ? available : undefined
  const checking = operation === 'check'
  let status = job ? jobLabel(job, currentVersion ?? '') : undefined
  if (tracking?.pendingUntil) status = '正在启动升级…'
  if (reconnecting || (busy && !status)) status = '正在重新连接服务…'

  return {
    busy, checking, enabled, submitting, checkMessage, currentVersion, targetVersion, status,
    versions: tracking ?? (job ? { from: job.from_version, target: job.target_version } : undefined),
    jobError: !busy && job ? jobError(job) : undefined,
    check: () => { if (!busy) void run({ kind: 'check' }) },
    start: () => {
      if (!targetVersion || !currentVersion || busy || checking || submitting) return
      void run({ kind: 'start', versions: { from: currentVersion, target: targetVersion }, previousJob: job ? jobKey(job) : undefined })
    },
  }
}

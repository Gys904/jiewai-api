import { useCallback, useEffect, useRef, useState } from 'react'
import { toast } from '@heroui/react'
import { requestSystemUpgrade, SystemUpdateRequestError } from '../api/systemUpgrade'
import { useStatus } from '../contexts/status'
import {
  beginUpgradeTracking, getCheckedUpgradeSelection, getUpgradeOutcome, getUpgradeReloadTracking, isActiveUpgradeJob,
  isRetryableUpgradeStatus, matchesUpgradeJob, readUpgradeTracking, writeUpgradeTracking,
  type SystemReleaseSummary, type SystemUpgradeData, type SystemUpgradeJob, type UpgradeSelection, type UpgradeTracking,
} from '../lib/systemUpdate'
import { i18n } from '../locales'

const buildVersion: string | undefined = import.meta.env.PROD ? import.meta.env.VITE_APP_VERSION?.trim() : undefined
const pollInterval = 3_000
const pollTimeout = 12 * 60_000
const pollRequestTimeout = 8_000
const requestTimeout = 25_000
const selectionChanged = '升级状态已变化，请重新检查后再确认。'
const stateUnavailable = '升级任务状态暂不可用，请稍后重新查询。'
const jobLabels = {
  downloading: '正在下载更新…',
  restarting: '正在重启服务…',
  verifying: '正在验证新版本…',
  succeeded: '系统升级成功。',
  failed: '系统升级失败。',
  rolled_back: '升级失败，已回滚。',
} satisfies Record<SystemUpgradeJob['status'], string>
const pauseMessages = {
  authorization: '无法继续读取升级状态，请使用超级管理员账号重新登录。',
  unconfirmed: '无法确认升级结果，请重新查询任务状态，不要重复提交。',
  timeout: '等待升级结果超时，请重新查询任务状态。',
  version_mismatch: '当前运行版本与升级目标不一致。',
}

type PauseReason = keyof typeof pauseMessages
type WaitReason = 'connection' | 'state'
type Request = { kind: 'check'; manual?: boolean } | { kind: 'status' } |
  { kind: 'start'; selection: UpgradeSelection } | { kind: 'poll'; id: string; timeout: number }

export function useSystemUpgrade(rootId: number | undefined, active: boolean, receiveSummary: (summary: SystemReleaseSummary | undefined, checked: boolean) => void) {
  const storageKey = rootId === undefined ? undefined : `jiewai.upgrade.job:${rootId}`
  const { reload } = useStatus()
  const [tracking, setTracking] = useState(() => storageKey ? readUpgradeTracking(storageKey) : undefined)
  const tracked = useRef(tracking)
  const inFlight = useRef<AbortController | null>(null)
  const [snapshot, setSnapshot] = useState<SystemUpgradeData>()
  const [selection, setSelection] = useState<UpgradeSelection>()
  const [checkMessage, setCheckMessage] = useState<string>()
  const [pollingId, setPollingId] = useState<string>()
  const [paused, setPaused] = useState<PauseReason>()
  const [waiting, setWaiting] = useState<WaitReason>()
  const [operation, setOperation] = useState<'check' | 'status' | 'start'>()

  const remember = useCallback((next?: UpgradeTracking) => {
    tracked.current = next
    setTracking(next)
  }, [])

  const pause = useCallback((reason: PauseReason) => {
    setPollingId(undefined)
    setPaused(reason)
    setWaiting(undefined)
    toast.warning(i18n.t(pauseMessages[reason]))
  }, [])

  const follow = useCallback((expected: UpgradeTracking, reason?: WaitReason) => {
    setPollingId(expected.request_id)
    setPaused(undefined)
    setWaiting(reason)
    return true
  }, [])

  const run = useCallback(async (next: Request) => {
    if (!active || !storageKey) return false
    if (inFlight.current) return next.kind === 'poll'
    let submission: UpgradeTracking | undefined
    if (next.kind === 'start') {
      if (tracked.current) return false
      submission = beginUpgradeTracking(storageKey, next.selection)
      if (!submission) {
        toast.danger(i18n.t('无法在此浏览器保存升级跟踪信息，未提交升级。'))
        return false
      }
      remember(submission)
    }
    const expected = tracked.current
    if ((next.kind === 'check' && expected) || (next.kind === 'status' && !expected) ||
      (next.kind === 'poll' && expected?.request_id !== next.id)) return false

    const controller = new AbortController()
    inFlight.current = controller
    const timeout = window.setTimeout(() => controller.abort(), next.kind === 'poll' ? next.timeout : requestTimeout)
    if (next.kind !== 'poll') {
      setOperation(next.kind)
      setSelection(undefined)
      setCheckMessage(undefined)
    }
    try {
      const { data, message } = await requestSystemUpgrade(submission
        ? { submission, signal: controller.signal }
        : { check: next.kind === 'check', signal: controller.signal })
      if (inFlight.current !== controller) return false
      // A 202 is only admission. Confirm the persisted outcome with local GET.
      if (submission) return follow(submission)

      setSnapshot(data)
      receiveSummary(data, next.kind === 'check')
      if (next.kind === 'check') {
        setPaused(undefined)
        setSelection(getCheckedUpgradeSelection(data))
        if (next.manual) {
          const detail = message || (data.unavailable_reason === 'state_unavailable' ? stateUnavailable
            : data.unavailable_reason === 'unavailable' ? '无法检查可安装版本，请稍后重试。'
              : data.release_status === 'unavailable' ? '检查更新失败，请稍后重试。' : '')
          if (detail) toast.danger(i18n.t(detail))
          else toast.success(i18n.t('版本检查完成。'))
        }
        return false
      }

      if (!expected) return false
      const outcome = getUpgradeOutcome(data, expected)
      if (outcome === 'unknown' || outcome === 'version_mismatch') {
        pause(outcome === 'unknown' ? 'unconfirmed' : outcome)
        return false
      }
      // The journal is also unavailable briefly during a healthy handoff.
      if (outcome === 'state_unavailable') return follow(expected, 'state')
      if (outcome === 'active') return follow(expected)

      setPollingId(undefined)
      setPaused(undefined)
      setWaiting(undefined)
      if (outcome === 'succeeded') {
        const marked = getUpgradeReloadTracking(data, expected, buildVersion)
        if (marked && writeUpgradeTracking(storageKey, marked)) {
          remember(marked)
          window.location.reload()
          return false
        }
        toast.success(i18n.t('系统已升级至 {{version}}。', { version: expected.version }))
      } else {
        toast.danger(i18n.t(jobLabels[outcome]), { description: data.job?.error ? i18n.t(data.job.error) : undefined })
      }
      writeUpgradeTracking(storageKey)
      remember()
      void reload()
      return false
    } catch (error) {
      if (inFlight.current !== controller) return false
      const failure = error instanceof SystemUpdateRequestError ? error : undefined
      if (next.kind === 'check') receiveSummary(undefined, true)
      if (failure?.authorizationLost) {
        pause('authorization')
      } else if (next.kind === 'start' && failure?.rejected) {
        // The server definitively rejected this selection; another check is required.
        writeUpgradeTracking(storageKey)
        remember()
        const detail = failure.message || (failure.status === 409 ? selectionChanged : '所选版本当前不可安装，请重新检查更新。')
        setCheckMessage(detail)
        toast.danger(i18n.t(detail))
      } else if (expected && (next.kind === 'start' || isRetryableUpgradeStatus(failure?.status))) {
        // A lost or unclear POST response starts status reads, never a second POST.
        return follow(expected, 'connection')
      } else if (expected) {
        pause('unconfirmed')
      } else {
        const detail = failure?.message || (controller.signal.aborted ? '检查更新超时，请稍后重试。' : '无法查询在线升级状态，请稍后重试。')
        setCheckMessage(detail)
        if (next.kind === 'check' && next.manual) toast.danger(i18n.t(detail))
      }
      return false
    } finally {
      window.clearTimeout(timeout)
      if (inFlight.current === controller) {
        inFlight.current = null
        if (next.kind !== 'poll') setOperation(undefined)
      }
    }
  }, [active, follow, pause, receiveSummary, reload, remember, storageKey])

  useEffect(() => {
    if (!active || !storageKey) return
    const timer = window.setTimeout(() => void run(tracked.current ? { kind: 'status' } : { kind: 'check' }), 0)
    return () => {
      window.clearTimeout(timer)
      const controller = inFlight.current
      inFlight.current = null
      controller?.abort()
      setSelection(undefined)
      setPollingId(undefined)
      setOperation(undefined)
      setWaiting(undefined)
    }
  }, [active, run, storageKey])

  useEffect(() => {
    const id = pollingId
    if (!active || !id) return
    let listening = true
    const deadline = Date.now() + pollTimeout
    let timer = window.setTimeout(async function poll() {
      if (!listening || tracked.current?.request_id !== id) return
      const remaining = deadline - Date.now()
      if (remaining <= 0) {
        pause('timeout')
        return
      }
      const again = await run({ kind: 'poll', id, timeout: Math.min(pollRequestTimeout, remaining) })
      if (listening && again) timer = window.setTimeout(poll, Math.max(0, Math.min(pollInterval, deadline - Date.now())))
    }, pollInterval)
    return () => {
      listening = false
      window.clearTimeout(timer)
    }
  }, [active, pause, pollingId, run])

  const job = snapshot?.job
  const checking = operation === 'check'
  const retrying = operation === 'status'
  const submitting = operation === 'start'
  const authorizationLost = paused === 'authorization'
  const canCheck = active && !tracking && !retrying && !submitting && !authorizationLost
  const canStart = canCheck && !checking && Boolean(selection)
  const ownedJob = tracking && matchesUpgradeJob(job, tracking) ? job : undefined
  const versions = tracking ? { from: ownedJob?.from_version, target: tracking.version }
    : job ? { from: job.from_version, target: job.target_version } : undefined

  let status: string | undefined
  if (submitting) status = '正在启动升级…'
  else if (retrying) status = '正在查询升级状态…'
  else if (paused) status = pauseMessages[paused]
  else if (waiting === 'state') status = '升级任务状态暂不可用，正在等待恢复…'
  else if (waiting === 'connection') status = '正在重新连接服务…'
  else if (tracking) status = ownedJob && isActiveUpgradeJob(ownedJob) ? jobLabels[ownedJob.status] : '正在查询升级状态…'
  else if (snapshot?.unavailable_reason !== 'state_unavailable' && isActiveUpgradeJob(job)) status = '已有升级任务正在进行。'

  return {
    checking, retrying, submitting, canCheck, canStart, authorizationLost, checkMessage, selection, status, versions,
    trackingId: tracking?.request_id,
    unavailableReason: snapshot?.unavailable_reason ?? (snapshot?.enabled === false ? 'unmanaged' : 'unchecked'),
    canRetryStatus: Boolean(tracking && paused && !authorizationLost && !operation),
    check: () => { if (canCheck && !checking) void run({ kind: 'check', manual: true }) },
    retryStatus: () => { if (tracking && paused && !authorizationLost && !operation) void run({ kind: 'status' }) },
    start: async (confirmed: UpgradeSelection) => {
      if (canStart && selection === confirmed) await run({ kind: 'start', selection: confirmed })
      else toast.warning(i18n.t(selectionChanged))
    },
    stopTracking: (id: string) => {
      if (!storageKey || tracked.current?.request_id !== id || submitting) return
      if (!writeUpgradeTracking(storageKey)) {
        toast.danger(i18n.t('无法清除此浏览器的升级跟踪信息。'))
        return
      }
      const controller = inFlight.current
      inFlight.current = null
      controller?.abort()
      remember()
      setSelection(undefined)
      setCheckMessage(undefined)
      setPollingId(undefined)
      setOperation(undefined)
      setWaiting(undefined)
      setPaused((reason) => reason === 'authorization' ? reason : undefined)
      toast.info(i18n.t('已停止跟踪。此操作不会取消升级任务。'))
    },
  }
}

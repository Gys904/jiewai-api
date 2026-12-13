export interface SystemRelease {
  tag: string
  body: string
  published_at: number
  prerelease: boolean
}

export const releaseStatuses = ['newer', 'current', 'unchecked', 'unavailable'] as const

export interface SystemReleaseSummary {
  current_version: string
  published: SystemRelease | null
  checked_at: number
  release_status: (typeof releaseStatuses)[number]
}

const upgradeStatuses = ['downloading', 'restarting', 'verifying', 'succeeded', 'failed', 'rolled_back'] as const

export interface SystemUpgradeJob {
  id: string
  from_version: string
  target_version: string
  status: (typeof upgradeStatuses)[number]
  error?: string
  updated_at: number
}

export interface SystemUpgradeData extends SystemReleaseSummary {
  enabled: boolean
  available_version?: string
  job?: SystemUpgradeJob | null
  unavailable_reason?: string
}

export interface UpgradeSelection {
  from: string
  target: string
  previousJobId: string
}

export interface SystemUpgradeSubmission {
  version: string
  request_id: string
  previous_job_id: string
}

export interface UpgradeTracking extends SystemUpgradeSubmission {
  reloaded?: boolean
}

export function validUpgradeJob(job: SystemUpgradeJob) {
  return typeof job.id === 'string' && job.id.length > 0 &&
    typeof job.from_version === 'string' && job.from_version.length > 0 &&
    typeof job.target_version === 'string' && job.target_version.length > 0 &&
    upgradeStatuses.includes(job.status) && Number.isFinite(job.updated_at) &&
    (job.error === undefined || typeof job.error === 'string')
}

export function isActiveUpgradeJob(job?: SystemUpgradeJob | null) {
  return job?.status === 'downloading' || job?.status === 'restarting' || job?.status === 'verifying'
}

export function matchesUpgradeJob(job: SystemUpgradeJob | null | undefined, expected: SystemUpgradeSubmission): job is SystemUpgradeJob {
  return !!job && job.id === expected.request_id && job.target_version === expected.version
}

export function getUpgradeOutcome(data: SystemUpgradeData, expected?: SystemUpgradeSubmission) {
  if (!expected) return 'unknown'
  // A last-known job can be included while the server cannot verify its state.
  if (data.unavailable_reason === 'state_unavailable') return 'state_unavailable'
  const { job, current_version } = data
  if (!matchesUpgradeJob(job, expected)) return 'unknown'
  if (job.status === 'succeeded') return current_version === expected.version ? 'succeeded' : 'version_mismatch'
  if (job.status === 'failed' || job.status === 'rolled_back') return job.status
  return isActiveUpgradeJob(job) ? 'active' : 'unknown'
}

// Only the explicitly checked install target counts. Published releases and
// historical terminal jobs are independent of this selection.
export function getCheckedUpgradeSelection(data: SystemUpgradeData): UpgradeSelection | undefined {
  if (data.enabled && data.current_version && data.available_version && !data.unavailable_reason && !isActiveUpgradeJob(data.job)) {
    return { from: data.current_version, target: data.available_version, previousJobId: data.job?.id ?? '' }
  }
}

export function isRetryableUpgradeStatus(status?: number) {
  // A disconnect, timeout, or unexpected response from a restarting service is not a job result.
  return status === undefined || (status >= 200 && status < 300) || status === 408 || status === 429 || status >= 500
}

export function readUpgradeTracking(key: string): UpgradeTracking | undefined {
  try {
    const saved = sessionStorage.getItem(key)
    if (!saved) return
    const tracking = JSON.parse(saved) as UpgradeTracking | null
    if (tracking && typeof tracking.request_id === 'string' && tracking.request_id.length === 32 && !/[^0-9a-f]/.test(tracking.request_id) &&
      typeof tracking.version === 'string' && tracking.version && typeof tracking.previous_job_id === 'string' &&
      (tracking.reloaded === undefined || typeof tracking.reloaded === 'boolean')) return tracking
  } catch {
    // A bad or unavailable local record must never make us adopt the server's latest job.
  }
}

export function writeUpgradeTracking(key: string, tracking?: UpgradeTracking) {
  try {
    if (tracking) sessionStorage.setItem(key, JSON.stringify(tracking))
    else sessionStorage.removeItem(key)
    return true
  } catch {
    return false
  }
}

export function beginUpgradeTracking(key: string, selection: UpgradeSelection): UpgradeTracking | undefined {
  try {
    const bytes = crypto.getRandomValues(new Uint8Array(16))
    const request_id = Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('')
    const tracking = { version: selection.target, request_id, previous_job_id: selection.previousJobId }
    if (writeUpgradeTracking(key, tracking)) return tracking
  } catch {
    // Do not submit an upgrade that this browser cannot identify after losing its response.
  }
}

export function getUpgradeReloadTracking(data: SystemUpgradeData, tracking: UpgradeTracking, frontendVersion?: string): UpgradeTracking | undefined {
  if (frontendVersion && frontendVersion !== data.current_version && !tracking.reloaded && getUpgradeOutcome(data, tracking) === 'succeeded') {
    return { ...tracking, reloaded: true }
  }
}

export function normalizeUpdateRepository(value: unknown): string | null {
  if (typeof value !== 'string') return null
  const repository = value.trim()
  if (!/^[a-z0-9-]+\/[a-z0-9_.-]+$/i.test(repository) || /\/\.{1,2}$/.test(repository)) return null
  return repository.toLowerCase()
}

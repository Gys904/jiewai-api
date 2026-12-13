import { matchesUpgradeJob, releaseStatuses, validUpgradeJob, type SystemReleaseSummary, type SystemUpgradeData, type SystemUpgradeSubmission } from '../lib/systemUpdate.ts'
import type { ApiResponse } from '../types/api'

export class SystemUpdateRequestError extends Error {
  readonly status: number
  readonly rejected: boolean

  constructor(message: string, status: number, rejected = false) {
    super(message)
    this.name = 'SystemUpdateRequestError'
    this.status = status
    this.rejected = rejected
  }

  get authorizationLost() {
    return this.status === 401 || this.status === 403
  }
}

const updatePath = '/api/admin/system/update'
const releasesPath = '/api/admin/system/releases'
const legacyDenials = ['无权进行此操作，权限不足', '用户已被封禁', '无权进行此操作，access token 无效']

type RequestOptions = { signal: AbortSignal } & (
  { check?: boolean; submission?: never } | { check?: never; submission: SystemUpgradeSubmission }
)

function validSummary(data?: SystemReleaseSummary): data is SystemReleaseSummary {
  if (typeof data?.current_version !== 'string' || !Number.isFinite(data.checked_at) || !releaseStatuses.includes(data.release_status)) return false
  const release = data.published
  return release === null || (!!release && typeof release.tag === 'string' && release.tag.length > 0 &&
    typeof release.body === 'string' && typeof release.prerelease === 'boolean' && Number.isFinite(release.published_at))
}

// Report access loss in the upgrade UI without invoking the shared 401 handler,
// which would unmount the job view during a restart.
async function requestUpdate<T>(path: string, { check, submission, signal }: RequestOptions) {
  const headers = new Headers({ 'Accept-Language': document.documentElement.lang, Accept: 'application/json' })
  let body: string | undefined
  if (submission) {
    headers.set('Content-Type', 'application/json')
    const { version, request_id, previous_job_id } = submission
    body = JSON.stringify({ version, request_id, previous_job_id })
  }
  const response = await fetch(`${path}${!submission && check ? '?check=1' : ''}`, {
    method: submission ? 'POST' : 'GET',
    body,
    mode: 'same-origin',
    credentials: 'same-origin',
    redirect: 'error',
    cache: 'no-store',
    headers,
    signal,
  })
  const payload = await response.json().catch(() => undefined) as ApiResponse<T> | undefined
  const expectedStatus = submission ? 202 : 200
  const message = typeof payload?.message === 'string' ? payload.message : ''
  if (response.status !== expectedStatus || payload?.success !== true) {
    const denied = response.status === 200 && payload?.success === false && legacyDenials.includes(message)
    const rejected = Boolean(submission) && payload?.success === false && (response.status === 400 || response.status === 409)
    throw new SystemUpdateRequestError(message, denied ? 403 : response.status, rejected)
  }
  return { data: payload.data, message, status: response.status }
}

export async function requestSystemUpgrade(options: RequestOptions) {
  const { data, message, status } = await requestUpdate<SystemUpgradeData>(updatePath, options)
  if (!validSummary(data) || typeof data.enabled !== 'boolean' ||
    (data.available_version !== undefined && typeof data.available_version !== 'string') ||
    (data.job != null && !validUpgradeJob(data.job)) ||
    (data.unavailable_reason !== undefined && typeof data.unavailable_reason !== 'string') ||
    (options.submission && !matchesUpgradeJob(data.job, options.submission))) {
    throw new SystemUpdateRequestError('', status)
  }
  return { data, message }
}

export async function requestSystemReleases(signal: AbortSignal) {
  const { data, message, status } = await requestUpdate<SystemReleaseSummary>(releasesPath, { check: true, signal })
  if (!validSummary(data)) throw new SystemUpdateRequestError('', status)
  const { current_version, published, checked_at, release_status } = data
  return { data: { current_version, published, checked_at, release_status }, message }
}

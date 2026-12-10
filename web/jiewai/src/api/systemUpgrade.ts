import type { ApiResponse } from '../types/api'
import { ApiError } from './client'

export type SystemUpgradeStatus = 'downloading' | 'restarting' | 'verifying' | 'succeeded' | 'failed' | 'rolled_back'

export interface SystemUpgradeJob {
  from_version: string
  target_version: string
  status: SystemUpgradeStatus
  error?: string
  updated_at: number
}

export interface SystemUpgradeData {
  enabled: boolean
  current_version: string
  available_version?: string
  job?: SystemUpgradeJob
}

const baseUrl: string = import.meta.env.VITE_API_BASE ?? ''
const path = '/api/system/update'
const statuses = new Set<SystemUpgradeStatus>(['downloading', 'restarting', 'verifying', 'succeeded', 'failed', 'rolled_back'])

function validJob(job: SystemUpgradeJob) {
  return typeof job.from_version === 'string' && typeof job.target_version === 'string' &&
    statuses.has(job.status) && Number.isFinite(job.updated_at)
}

// The restart can interrupt requests even while the session cookie remains valid.
// Keep this endpoint out of the shared client's global 401 logout handler.
export async function requestSystemUpgrade({ check, version, signal }: {
  check?: boolean
  version?: string
  signal: AbortSignal
}) {
  const headers = new Headers({ 'Accept-Language': document.documentElement.lang, Accept: 'application/json' })
  if (version !== undefined) headers.set('Content-Type', 'application/json')
  const response = await fetch(`${baseUrl}${path}${check ? '?check=1' : ''}`, {
    method: version === undefined ? 'GET' : 'POST',
    body: version === undefined ? undefined : JSON.stringify({ version }),
    cache: 'no-store',
    headers,
    signal,
  })
  const payload = await response.json().catch(() => undefined) as ApiResponse<SystemUpgradeData> | undefined
  const data = payload?.data
  if (!response.ok || payload?.success !== true || typeof data?.enabled !== 'boolean' ||
    typeof data.current_version !== 'string' || (data.job && !validJob(data.job)) ||
    (version !== undefined && (response.status !== 202 || !data.job))) {
    const message = payload?.success === false && typeof payload.message === 'string' ? payload.message : ''
    throw new ApiError(message, response.status)
  }
  return { data, message: typeof payload.message === 'string' ? payload.message : '' }
}

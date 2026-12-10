export interface SystemRelease {
  tag: string
  body: string
  publishedAt: number
  prerelease: boolean
}

const releaseStages = ['alpha', 'beta', 'rc', '', 'patch']

function versionParts(value?: string) {
  const tag = value?.trim()
  if (!tag || tag.length > 128) return null
  const parsed = /^v?(\d+(?:\.\d+){2,})(?:-(alpha|beta|rc|patch)(?:\.?([0-9]+))?(?:-i18nfix\.(\d+))?)?(?:\+[a-z0-9.-]+)?$/i.exec(tag)
  if (!parsed) return null
  const [, version, stage = '', sequence = '0', revision] = parsed
  if (revision && stage.toLowerCase() !== 'rc') return null
  const numbers = version.split('.').map((part) => BigInt(part))
  if (numbers.every((part) => part === 0n)) return null
  return { numbers, suffix: [BigInt(releaseStages.indexOf(stage.toLowerCase())), BigInt(sequence), BigInt(revision ?? '0')] }
}

export function compareSystemVersions(left?: string, right?: string) {
  const a = versionParts(left)
  const b = versionParts(right)
  if (!a || !b) return null

  for (const [first, second] of [[a.numbers, b.numbers], [a.suffix, b.suffix]]) {
    for (let index = 0; index < Math.max(first.length, second.length); index++) {
      const x = first[index] ?? 0n
      const y = second[index] ?? 0n
      if (x !== y) return x < y ? -1 : 1
    }
  }
  return 0
}

export function normalizeUpdateRepository(value: unknown): string | null {
  if (typeof value !== 'string') return null
  const repository = value.trim()
  if (!/^[a-z0-9-]+\/[a-z0-9_.-]+$/i.test(repository) || /\/\.{1,2}$/.test(repository)) return null
  return repository.toLowerCase()
}

export function selectLatestRelease(payload: unknown): SystemRelease | null {
  if (!Array.isArray(payload)) throw new Error('检查更新失败，请稍后重试。')
  let latest: SystemRelease | null = null
  let valid = payload.length === 0
  for (const item of payload) {
    if (!item || typeof item !== 'object') continue
    const { tag_name, draft, prerelease, published_at, body } = item
    if (typeof tag_name !== 'string' || typeof draft !== 'boolean' || typeof prerelease !== 'boolean') continue
    valid = true
    if (draft || !versionParts(tag_name)) continue
    if (latest && compareSystemVersions(tag_name, latest.tag) !== 1) continue
    const published = typeof published_at === 'string' ? Date.parse(published_at) : NaN
    latest = {
      tag: tag_name.trim(),
      body: typeof body === 'string' ? body : '',
      publishedAt: Number.isFinite(published) ? published / 1000 : 0,
      prerelease,
    }
  }
  if (!valid) throw new Error('检查更新失败，请稍后重试。')
  return latest
}

export async function fetchLatestSystemRelease(repository: string, signal: AbortSignal) {
  const response = await fetch(`https://api.github.com/repos/${repository}/releases?per_page=100`, {
    credentials: 'omit',
    referrerPolicy: 'no-referrer',
    headers: { Accept: 'application/vnd.github+json' },
    signal,
  })
  if (response.status === 403 || response.status === 429) throw new Error('GitHub 查询次数已达上限，请稍后重试。')
  if (!response.ok) throw new Error('检查更新失败，请稍后重试。')
  return selectLatestRelease(await response.json())
}

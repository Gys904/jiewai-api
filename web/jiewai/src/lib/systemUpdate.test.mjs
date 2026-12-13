import assert from 'node:assert/strict'
import test from 'node:test'
import { requestSystemReleases, requestSystemUpgrade } from '../api/systemUpgrade.ts'
import {
  beginUpgradeTracking, getCheckedUpgradeSelection, getUpgradeOutcome, getUpgradeReloadTracking, isRetryableUpgradeStatus,
  normalizeUpdateRepository, readUpgradeTracking, validUpgradeJob, writeUpgradeTracking,
} from './systemUpdate.ts'

const time = 1_796_083_200
const summary = {
  current_version: 'v1.0.2',
  published: { tag: 'v1.2.0-rc.1', prerelease: true, published_at: time, body: 'Changes' },
  checked_at: time,
  release_status: 'newer',
}
const previousJob = {
  id: 'b'.repeat(32), from_version: 'v1.0.0', target_version: 'v1.0.1', status: 'succeeded', updated_at: time - 60,
}
const submission = { version: 'v1.1.0', request_id: 'a'.repeat(32), previous_job_id: previousJob.id }
const downloading = {
  id: submission.request_id, from_version: summary.current_version, target_version: submission.version,
  status: 'downloading', error: '', updated_at: time,
}
const succeeded = { ...downloading, status: 'succeeded', updated_at: time + 1 }
const checked = { ...summary, enabled: true, available_version: submission.version, job: previousJob }
const storageKey = 'jiewai.upgrade.job:12'
const view = (job, current_version = summary.current_version) => ({ ...summary, enabled: true, current_version, job })
const json = (data, status = 200, message = '') => Response.json({ success: true, data, message }, { status })

function defineTestGlobal(t, name, value) {
  const original = Object.getOwnPropertyDescriptor(globalThis, name)
  Object.defineProperty(globalThis, name, { configurable: true, value })
  t.after(() => {
    if (original) Object.defineProperty(globalThis, name, original)
    else delete globalThis[name]
  })
}

function fakeSessionStorage(t) {
  const values = new Map()
  const storage = {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, value),
    removeItem: (key) => values.delete(key),
  }
  defineTestGlobal(t, 'sessionStorage', storage)
  return storage
}

function mockResponses(t, responses) {
  defineTestGlobal(t, 'document', { documentElement: { lang: 'en-US' } })
  return t.mock.method(globalThis, 'fetch', async () => {
    assert.ok(responses.length, 'unexpected network request')
    return responses.shift()
  })
}

test('a historical terminal job does not block a checked target and supplies its exact previous ID', () => {
  const selected = { from: summary.current_version, target: submission.version, previousJobId: previousJob.id }
  for (const status of ['succeeded', 'failed', 'rolled_back']) {
    assert.deepEqual(getCheckedUpgradeSelection({ ...checked, job: { ...previousJob, status } }), selected)
  }
  assert.deepEqual(getCheckedUpgradeSelection({ ...checked, job: null }), { ...selected, previousJobId: '' })
  assert.equal(getUpgradeOutcome(checked), 'unknown')
  assert.equal(getUpgradeOutcome(checked, submission), 'unknown')
  for (const status of ['downloading', 'restarting', 'verifying']) {
    assert.equal(getCheckedUpgradeSelection({ ...checked, job: { ...previousJob, status } }), undefined)
  }
})

test('uses only the server-checked installation target, never the published tag', () => {
  assert.equal(getCheckedUpgradeSelection(checked).target, 'v1.1.0')
  for (const changes of [{ available_version: undefined }, { enabled: false }, { available_version: '' },
    { unavailable_reason: 'unchecked' }, { unavailable_reason: 'state_unavailable' }, { unavailable_reason: 'unavailable' }]) {
    assert.equal(getCheckedUpgradeSelection({ ...checked, ...changes }), undefined)
  }
})

test('requires a persisted job ID and a known status', () => {
  assert.equal(validUpgradeJob(downloading), true)
  assert.equal(validUpgradeJob({ ...downloading, id: '' }), false)
  assert.equal(validUpgradeJob({ ...downloading, id: undefined }), false)
  assert.equal(validUpgradeJob({ ...downloading, status: 'unknown' }), false)
})

test('requires the same ID and target, exact running version, and verified terminal status', () => {
  assert.equal(getUpgradeOutcome(view({ ...succeeded, id: previousJob.id }, submission.version), submission), 'unknown')
  assert.equal(getUpgradeOutcome(view({ ...succeeded, target_version: previousJob.target_version }, previousJob.target_version), submission), 'unknown')
  assert.equal(getUpgradeOutcome(view(null, submission.version), submission), 'unknown')
  for (const status of ['downloading', 'restarting', 'verifying']) {
    assert.equal(getUpgradeOutcome(view({ ...downloading, status }, submission.version), submission), 'active')
  }
  assert.equal(getUpgradeOutcome(view(succeeded, submission.version)), 'unknown')
  assert.equal(getUpgradeOutcome(view(succeeded, submission.version), submission), 'succeeded')
  assert.equal(getUpgradeOutcome(view(succeeded), submission), 'version_mismatch')
  assert.equal(getUpgradeOutcome(view(succeeded, '1.1.0'), submission), 'version_mismatch')
  assert.equal(getUpgradeOutcome({ ...view(succeeded, submission.version), enabled: false, unavailable_reason: 'state_unavailable' }, submission), 'state_unavailable')
  for (const status of ['failed', 'rolled_back']) {
    assert.equal(getUpgradeOutcome(view({ ...succeeded, status }), submission), status)
  }
})

test('persists a Web Crypto ID, target, and previous job identity; invalid saved records cannot reattach', (t) => {
  const storage = fakeSessionStorage(t)
  t.mock.method(globalThis.crypto, 'getRandomValues', (bytes) => {
    assert.equal(bytes.length, 16)
    bytes.forEach((_, i) => { bytes[i] = i })
    return bytes
  })
  const tracking = beginUpgradeTracking(storageKey, getCheckedUpgradeSelection(checked))
  assert.deepEqual(tracking, { ...submission, request_id: '000102030405060708090a0b0c0d0e0f' })
  assert.deepEqual(readUpgradeTracking(storageKey), tracking)
  assert.equal(readUpgradeTracking('jiewai.upgrade.job:13'), undefined)
  for (const invalid of ['{', 'null', JSON.stringify({ id: tracking.request_id }),
    JSON.stringify({ ...tracking, request_id: `${tracking.request_id}\n` }),
    JSON.stringify({ ...tracking, request_id: tracking.request_id.toUpperCase() }),
    JSON.stringify({ ...tracking, version: '' }), JSON.stringify({ ...tracking, previous_job_id: null })]) {
    storage.setItem(storageKey, invalid)
    assert.equal(readUpgradeTracking(storageKey), undefined)
  }
})

test('fails closed when tracking cannot be saved or cryptographic randomness is unavailable', (t) => {
  const storage = fakeSessionStorage(t)
  const save = t.mock.method(storage, 'setItem', () => { throw new Error('Storage denied') })
  assert.equal(beginUpgradeTracking(storageKey, getCheckedUpgradeSelection(checked)), undefined)
  assert.equal(readUpgradeTracking(storageKey), undefined)
  save.mock.restore()
  t.mock.method(globalThis.crypto, 'getRandomValues', () => { throw new Error('No randomness') })
  assert.equal(beginUpgradeTracking(storageKey, getCheckedUpgradeSelection(checked)), undefined)
  assert.equal(readUpgradeTracking(storageKey), undefined)
})

test('marks a reload only once for an exact verified job with a different production frontend version', (t) => {
  fakeSessionStorage(t)
  const completed = view(succeeded, submission.version)
  assert.equal(getUpgradeReloadTracking(completed, submission), undefined)
  assert.equal(getUpgradeReloadTracking(completed, submission, submission.version), undefined)
  assert.equal(getUpgradeReloadTracking(view(succeeded), submission, 'v1.0.1'), undefined)
  assert.equal(getUpgradeReloadTracking(view(previousJob, submission.version), submission, summary.current_version), undefined)
  const marked = getUpgradeReloadTracking(completed, submission, summary.current_version)
  assert.deepEqual(marked, { ...submission, reloaded: true })
  assert.equal(writeUpgradeTracking(storageKey, marked), true)
  const restored = readUpgradeTracking(storageKey)
  assert.equal(getUpgradeOutcome(completed, restored), 'succeeded')
  assert.equal(getUpgradeReloadTracking(completed, restored, summary.current_version), undefined)
})

test('uses same-origin, non-redirecting discovery, submission, and local status requests', async (t) => {
  const unchecked = { current_version: 'build-local', published: null, checked_at: 0, release_status: 'unchecked' }
  const responses = [json(checked), json(view(downloading), 202), json(view(succeeded, submission.version)), json(unchecked)]
  const mockFetch = mockResponses(t, responses)
  const { signal } = new AbortController()
  assert.deepEqual((await requestSystemUpgrade({ check: true, signal })).data, checked)
  const started = await requestSystemUpgrade({ submission: { ...submission, reloaded: true }, signal })
  assert.equal(started.data.job.id, submission.request_id)
  assert.equal(getUpgradeOutcome((await requestSystemUpgrade({ signal })).data, submission), 'succeeded')
  assert.deepEqual((await requestSystemReleases(signal)).data, unchecked)
  assert.deepEqual(mockFetch.mock.calls.map(({ arguments: [url, options] }) => [url, options.method, options.body]), [
    ['/api/admin/system/update?check=1', 'GET', undefined],
    ['/api/admin/system/update', 'POST', JSON.stringify(submission)],
    ['/api/admin/system/update', 'GET', undefined],
    ['/api/admin/system/releases?check=1', 'GET', undefined],
  ])
  for (const { arguments: [, options] } of mockFetch.mock.calls) {
    assert.equal(options.mode, 'same-origin')
    assert.equal(options.credentials, 'same-origin')
    assert.equal(options.cache, 'no-store')
    assert.equal(options.redirect, 'error')
    assert.equal(options.signal, signal)
    assert.equal(options.headers.get('Accept-Language'), 'en-US')
    assert.equal(options.headers.get('Content-Type'), options.method === 'POST' ? 'application/json' : null)
  }
})

test('an interrupted POST can reconnect from storage without sending another POST or adopting a different job', async (t) => {
  fakeSessionStorage(t)
  defineTestGlobal(t, 'document', { documentElement: { lang: 'en-US' } })
  const tracking = beginUpgradeTracking(storageKey, getCheckedUpgradeSelection(checked))
  const matchingJob = { ...succeeded, id: tracking.request_id }
  const responses = [new Response('Restarting', { status: 503 }), json(view(null)), json(view(previousJob)),
    json(view({ ...matchingJob, id: previousJob.id }, tracking.version)),
    json({ ...view(matchingJob, tracking.version), enabled: false, unavailable_reason: 'state_unavailable' }),
    json(view(matchingJob, tracking.version))]
  const fetchMock = t.mock.method(globalThis, 'fetch', async (url, options) => {
    assert.equal(url, '/api/admin/system/update')
    if (options.method === 'POST') {
      assert.deepEqual(JSON.parse(options.body), readUpgradeTracking(storageKey))
      throw new TypeError('The acceptance response was lost')
    }
    assert.equal(options.method, 'GET')
    assert.ok(responses.length, 'unexpected status read')
    return responses.shift()
  })
  const { signal } = new AbortController()
  await assert.rejects(() => requestSystemUpgrade({ submission: tracking, signal }), TypeError)
  await assert.rejects(() => requestSystemUpgrade({ signal }), { status: 503 })
  for (const outcome of ['unknown', 'unknown', 'unknown', 'state_unavailable', 'succeeded']) {
    const { data } = await requestSystemUpgrade({ signal })
    const restored = readUpgradeTracking(storageKey)
    assert.deepEqual(restored, tracking)
    assert.equal(getUpgradeOutcome(data, restored), outcome)
  }
  assert.equal(writeUpgradeTracking(storageKey), true)
  assert.equal(readUpgradeTracking(storageKey), undefined)
  assert.equal(getUpgradeOutcome(view(matchingJob, tracking.version), readUpgradeTracking(storageKey)), 'unknown')
  assert.deepEqual(fetchMock.mock.calls.map(({ arguments: [, options] }) => options.method), ['POST', ...Array(6).fill('GET')])
})

test('does not accept a 202 with a missing job, different ID, or different target', async (t) => {
  mockResponses(t, [json(view(undefined), 202), json(view({ ...downloading, id: previousJob.id }), 202),
    json(view({ ...downloading, target_version: previousJob.target_version }), 202)])
  const { signal } = new AbortController()
  for (let i = 0; i < 3; i++) {
    await assert.rejects(() => requestSystemUpgrade({ submission, signal }), { status: 202, rejected: false })
  }
})

test('preserves the server release status, strips Root-only fields, and rejects missing summary fields', async (t) => {
  const unavailableSummary = { ...summary, release_status: 'unavailable' }
  mockResponses(t, [json({ ...checked, ...unavailableSummary }), ...[
    { release_status: 'bad' }, { published: undefined }, { checked_at: undefined }, { current_version: undefined },
  ].map((changes) => json({ ...checked, ...changes }))])
  const { signal } = new AbortController()
  assert.deepEqual((await requestSystemReleases(signal)).data, unavailableSummary)
  await assert.rejects(() => requestSystemReleases(signal), { status: 200 })
  for (let i = 0; i < 3; i++) await assert.rejects(() => requestSystemUpgrade({ signal }), { status: 200 })
})

test('separates API target rejection and genuine authorization loss from ambiguous failures', async (t) => {
  const rejected = (message, status) => Response.json({ success: false, message }, { status })
  const stale = '所选版本当前不可安装，请重新检查更新。'
  const conflict = '升级状态已变化，请重新检查后再确认。'
  const fetchMock = mockResponses(t, [
    rejected(stale, 400), rejected(conflict, 409), new Response('Proxy conflict', { status: 409 }),
    rejected('暂时无法查询升级状态。', 200), rejected('无权进行此操作，权限不足', 200),
    rejected('请先登录。', 401), rejected('需要超级管理员权限', 403), new Response('Preparing to restart', { status: 503 }),
  ])
  const { signal } = new AbortController()
  await assert.rejects(() => requestSystemUpgrade({ submission: { ...submission, previous_job_id: '' }, signal }),
    { status: 400, message: stale, rejected: true })
  assert.equal(JSON.parse(fetchMock.mock.calls[0].arguments[1].body).previous_job_id, '')
  await assert.rejects(() => requestSystemUpgrade({ submission, signal }), { status: 409, message: conflict, rejected: true })
  await assert.rejects(() => requestSystemUpgrade({ submission, signal }), { status: 409, rejected: false })
  for (const [status, authorizationLost] of [[200, false], [403, true], [401, true], [403, true], [503, false]]) {
    await assert.rejects(() => requestSystemUpgrade({ signal }), { status, authorizationLost })
  }
  for (const status of [undefined, 200, 408, 429, 502, 503, 504]) assert.equal(isRetryableUpgradeStatus(status), true)
  for (const status of [400, 401, 403, 404, 409]) assert.equal(isRetryableUpgradeStatus(status), false)
})

test('accepts repository slugs for release links and rejects paths or redirects', () => {
  assert.equal(normalizeUpdateRepository(' Owner/Jiewai '), 'owner/jiewai')
  for (const value of ['https://example.test/acme/jiewai', 'owner/..', 'owner/.', 'owner/repo?token=foo', 'owner/repo/extra']) {
    assert.equal(normalizeUpdateRepository(value), null)
  }
})

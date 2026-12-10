import assert from 'node:assert/strict'
import test from 'node:test'
import { compareSystemVersions, normalizeUpdateRepository, selectLatestRelease } from './systemUpdate.ts'

test('orders numeric versions, release stages, and stage revisions', () => {
  assert.equal(compareSystemVersions('v0.9.9', 'v0.10.0'), -1)
  assert.equal(compareSystemVersions('v1.3.0-rc.2', 'v1.3.0-rc.2-i18nfix.1'), -1)
  assert.equal(compareSystemVersions('v1.3.0-beta.9', 'v1.3.0-rc.1'), -1)
  assert.equal(compareSystemVersions('v1.3.0-rc.12', 'v1.3.0-rc.9'), 1)
  assert.equal(compareSystemVersions('v1.3.0-rc.12', 'v1.3.0'), -1)
  assert.equal(compareSystemVersions('v1.3.0', 'v1.3.0-patch.1'), -1)
  assert.equal(compareSystemVersions('1.3.0.0+local', 'v1.3.0+ci'), 0)
  assert.equal(compareSystemVersions('v0.0.0', 'v1.3.0'), null)
  assert.equal(compareSystemVersions('main', 'v1.3.0'), null)
})

test('uses the newest published release regardless of GitHub list order', () => {
  const latest = selectLatestRelease([
    { tag_name: 'v2.0.0', draft: true, prerelease: false },
    { tag_name: 'v1.0.0', draft: false, prerelease: false },
    { tag_name: 'v1.1.0-rc.2', draft: false, prerelease: true, body: 'Changes', published_at: '2026-12-01T00:00:00Z' },
    { tag_name: 'v1.1.0-rc.1', draft: false, prerelease: true },
  ])
  assert.deepEqual(latest, { tag: 'v1.1.0-rc.2', body: 'Changes', prerelease: true, publishedAt: 1796083200 })
  assert.equal(selectLatestRelease([]), null)
  assert.throws(() => selectLatestRelease([{ unexpected: true }]))
})

test('accepts repository slugs and rejects paths or redirects', () => {
  assert.equal(normalizeUpdateRepository(' Owner/Jiewai '), 'owner/jiewai')
  for (const value of ['https://example.test/acme/jiewai', 'owner/..', 'owner/.', 'owner/repo?token=foo', 'owner/repo/extra']) {
    assert.equal(normalizeUpdateRepository(value), null)
  }
})

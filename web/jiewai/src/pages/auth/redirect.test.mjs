import assert from 'node:assert/strict'
import test from 'node:test'
import { getLocalPath } from './redirect.ts'

test('preserves local OAuth return paths including search and hash', () => {
  const path = '/profile?section=account#bindings'
  assert.equal(getLocalPath(path), path)
})

test('rejects off-site and malformed OAuth return paths', () => {
  for (const path of [undefined, '', 'dashboard', 'https://elsewhere.example/', '//elsewhere.example/', '/\\elsewhere.example/', '/\t/elsewhere.example/']) {
    assert.equal(getLocalPath(path), undefined, JSON.stringify(path))
  }
})

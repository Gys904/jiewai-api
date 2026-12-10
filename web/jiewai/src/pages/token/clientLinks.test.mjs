import assert from 'node:assert/strict'
import test from 'node:test'
import { getTokenClientLinks } from './clientLinks.ts'

const origin = 'https://app.example.test:8443'
const apiKey = 'sk-fixture&+?='

function linksFor(chatLink, serverAddress) {
  const links = getTokenClientLinks(apiKey, origin, serverAddress, chatLink)
  return Object.fromEntries(links.map(({ name, url }) => [name, url && new URL(url)]))
}

function nextSettings(url) {
  return JSON.parse(new URLSearchParams(url.hash.slice('#/?'.length)).get('settings'))
}

function lobeSettings(url) {
  return JSON.parse(url.searchParams.get('settings')).keyVaults.openai
}

test('resolves root-relative and path-relative chat links against the app origin', () => {
  for (const chatLink of ['/chat?lang=en#client', 'chat?lang=en#client']) {
    const { NextChat, LobeChat } = linksFor(chatLink)
    assert.equal(NextChat.origin, origin)
    assert.equal(NextChat.pathname, '/chat/')
    assert.equal(NextChat.searchParams.get('lang'), 'en')
    assert.deepEqual(nextSettings(NextChat), { key: apiKey, url: origin })
    assert.equal(LobeChat.origin, origin)
    assert.equal(LobeChat.pathname, '/chat')
    assert.equal(LobeChat.searchParams.get('lang'), 'en')
    assert.equal(LobeChat.hash, '#client')
    assert.deepEqual(lobeSettings(LobeChat), { apiKey, baseURL: `${origin}/v1` })
  }
})

test('retains configured HTTP(S) clients and canonicalizes the API base', () => {
  const server = 'https://api.example.test/prefix/v1'
  const { NextChat, LobeChat, AMA, OpenCat } = linksFor('http://chat.example.test/ui?theme=dark', `${server}/?ignored=yes#fragment`)
  assert.equal(NextChat.origin, 'http://chat.example.test')
  assert.equal(NextChat.pathname, '/ui/')
  assert.deepEqual(nextSettings(NextChat), { key: apiKey, url: server })
  assert.equal(LobeChat.searchParams.get('theme'), 'dark')
  assert.deepEqual(lobeSettings(LobeChat), { apiKey, baseURL: server })
  assert.equal(AMA.protocol, 'ama:')
  assert.equal(AMA.searchParams.get('server'), server)
  assert.equal(AMA.searchParams.get('key'), apiKey)
  assert.equal(OpenCat.protocol, 'opencat:')
  assert.equal(OpenCat.searchParams.get('domain'), server)
  assert.equal(OpenCat.searchParams.get('token'), apiKey)
})

test('falls back when a chat link is absent, non-HTTP(S), malformed, or contains credentials', () => {
  const invalidLinks = [undefined, ' ', 'javascript:void(0)', 'https://[broken', 'https://user@chat.example.test/', '//:secret@chat.example.test/']
  for (const chatLink of invalidLinks) {
    const { NextChat, LobeChat } = linksFor(chatLink)
    assert.equal(NextChat.origin, 'https://app.nextchat.dev')
    assert.deepEqual(nextSettings(NextChat), { key: apiKey, url: origin })
    assert.equal(LobeChat, null)
  }
})

test('uses the app origin if the configured API base contains credentials', () => {
  const { NextChat, LobeChat } = linksFor('/chat', 'https://user:secret@api.example.test/v1')
  assert.deepEqual(nextSettings(NextChat), { key: apiKey, url: origin })
  assert.deepEqual(lobeSettings(LobeChat), { apiKey, baseURL: `${origin}/v1` })
})

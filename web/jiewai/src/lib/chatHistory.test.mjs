import assert from 'node:assert/strict'
import test from 'node:test'
import {
  buildChatMessages, chatByteLength, chatHistoryKey, MAX_CHAT_HISTORY_LENGTH, MAX_CHAT_MESSAGES,
  MAX_CHAT_REPLY_LENGTH, MAX_CHAT_REQUEST_BYTES, readChatHistory, writeChatHistory,
} from './chatHistory.ts'

const model = 'chat-model'
const turn = (prompt, reply, status = 'complete') => ({ model, prompt, reply, status })

function useStorage(t, storage) {
  const original = Object.getOwnPropertyDescriptor(globalThis, 'localStorage')
  Object.defineProperty(globalThis, 'localStorage', { configurable: true, ...storage })
  t.after(() => {
    if (original) Object.defineProperty(globalThis, 'localStorage', original)
    else delete globalThis.localStorage
  })
}

function fakeStorage(t) {
  const data = new Map()
  useStorage(t, { value: {
    getItem: (key) => data.get(key) ?? null,
    setItem: (key, value) => data.set(key, value),
    removeItem: (key) => data.delete(key),
  } })
  return data
}

test('reloads one transcript per account, including an interrupted turn, and clear removes only that account', (t) => {
  const storage = fakeStorage(t)
  const one = [turn('first account', 'reply'), turn('another message', 'partial output', 'interrupted')]
  const two = [turn('second account', 'separate')]
  assert.equal(writeChatHistory(1, one).saved, true)
  assert.equal(writeChatHistory(2, two).saved, true)
  assert.deepEqual(readChatHistory(1), one)
  assert.deepEqual(readChatHistory(2), two)
  assert.deepEqual(readChatHistory(3), [])
  assert.equal(writeChatHistory(1, []).saved, true)
  assert.equal(storage.has(chatHistoryKey(1)), false)
  assert.deepEqual(readChatHistory(1), [])
  assert.deepEqual(readChatHistory(2), two)
  assert.equal(writeChatHistory(0, one).saved, false)
  assert.equal(storage.size, 1)
})

test('keeps only transcript fields and rejects malformed or oversized stored content', (t) => {
  const storage = fakeStorage(t)
  const good = turn('hello', 'partial', 'interrupted')
  assert.equal(writeChatHistory(12, [{ ...good, draft: 'unsent', token: 'not stored' }]).saved, true)
  assert.deepEqual(JSON.parse(storage.get(chatHistoryKey(12))), [good])
  for (const raw of ['{', '{}', ' '.repeat(MAX_CHAT_HISTORY_LENGTH + 1), JSON.stringify([
    turn('whitespace reply', 'no state', 'streaming'), turn('oversized', 'a'.repeat(MAX_CHAT_REPLY_LENGTH + 1)), { role: 'system' },
  ])]) {
    storage.set(chatHistoryKey(12), raw)
    assert.deepEqual(readChatHistory(12), [])
  }
})

test('bounds stored history by number of turns and encoded JSON length, dropping the oldest first', (t) => {
  const storage = fakeStorage(t)
  const many = Array.from({ length: 45 }, (_, i) => turn(`question ${i}`, `reply ${i}`))
  const retained = writeChatHistory(9, many).history
  assert.deepEqual(retained, many.slice(-32))
  assert.deepEqual(readChatHistory(9), retained)
  const long = Array.from({ length: 32 }, (_, i) => turn(`question ${i}`, '"'.repeat(MAX_CHAT_REPLY_LENGTH)))
  const tail = writeChatHistory(9, long).history
  assert.ok(tail.length > 0 && tail.length < long.length)
  assert.deepEqual(tail, long.slice(-tail.length))
  assert.ok(storage.get(chatHistoryKey(9)).length <= MAX_CHAT_HISTORY_LENGTH)
})

test('unavailable browser storage does not prevent a bounded in-memory thread', (t) => {
  useStorage(t, { get() { throw new Error('Storage denied') } })
  const value = [turn('unsaved', 'reply')]
  assert.deepEqual(readChatHistory(122), [])
  assert.deepEqual(writeChatHistory(122, value), { history: value, saved: false })
  assert.equal(writeChatHistory(122, []).saved, false)
})

test('multi-turn requests include full valid pairs plus the new prompt, not partial or blank output', () => {
  const messages = buildChatMessages(model, '  keep newlines\n', [
    turn('first', 'answer'), turn('stopped', 'partial', 'interrupted'), turn('empty', '\t　'),
    turn('too long', '界'.repeat(5500)), turn('next', 'complete'),
  ])
  assert.deepEqual(messages, [
    { role: 'user', content: 'first' }, { role: 'assistant', content: 'answer' },
    { role: 'user', content: 'next' }, { role: 'assistant', content: 'complete' },
    { role: 'user', content: '  keep newlines\n' },
  ])
})

test('keeps the newest complete message pairs under the request count and escaped UTF-8 body limit', () => {
  const question = 'new question'
  const turns = Array.from({ length: 50 }, (_, i) => turn(`question ${i}`, 'short reply'))
  const small = buildChatMessages(model, question, turns)
  assert.equal(small.length, MAX_CHAT_MESSAGES - 1)
  assert.equal(small[0].content, 'question 19')
  assert.equal(small.at(-1).content, question)

  const large = turns.map(({ prompt }) => turn(`${prompt} ${'界'.repeat(1000)}`, '\\'.repeat(16 * 1024)))
  const fitted = buildChatMessages(model, question, large)
  const next = large[large.length - (fitted.length - 1) / 2 - 1]
  const unfitted = [{ role: 'user', content: next.prompt }, { role: 'assistant', content: next.reply }, ...fitted]
  assert.ok(chatByteLength(JSON.stringify({ model, messages: fitted })) <= MAX_CHAT_REQUEST_BYTES)
  assert.ok(chatByteLength(JSON.stringify({ model, messages: unfitted })) > MAX_CHAT_REQUEST_BYTES)
  assert.equal(fitted.at(-2).content, large.at(-1).reply)
  assert.equal(fitted.at(-1).content, question)
})

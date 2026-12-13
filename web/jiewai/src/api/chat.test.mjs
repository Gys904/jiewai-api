import assert from 'node:assert/strict'
import test from 'node:test'
import { fetchChatModels, readChatStream, streamChatCompletion } from './chat.ts'

const encoder = new TextEncoder()
const messages = [{ role: 'user', content: 'Hello' }]
const done = 'data: [DONE]\n\n'
const delta = (content) => `data: ${JSON.stringify({ choices: [{ delta: { content } }] })}\n\n`

function byteStream(chunks) {
  let index = 0
  return new ReadableStream({
    pull(stream) {
      if (index < chunks.length) {
        const next = chunks[index++]
        stream.enqueue(typeof next === 'string' ? encoder.encode(next) : next)
      } else stream.close()
    },
  })
}

function eventResponse(body) {
  return new Response(body, { headers: { 'content-type': 'text/event-stream; charset=utf-8' } })
}

function mockResponses(t, responses) {
  return t.mock.method(globalThis, 'fetch', async () => {
    assert.ok(responses.length, 'unexpected network request')
    return responses.shift()
  })
}

const modelResponse = (models) => Response.json({ success: true, data: models, message: '' })

test('chat sends only the relative cookie-authenticated requests and the two allowed body fields', async (t) => {
  const model = '模'.repeat(191)
  const fetchMock = mockResponses(t, [modelResponse([model, 'text-model', model]), eventResponse(delta('Hi') + done)])
  const { signal } = new AbortController()
  assert.deepEqual(await fetchChatModels(signal), [model, 'text-model'])
  const chunks = []
  await streamChatCompletion(model, [{ ...messages[0], source: 'local-only' }], signal, (text) => chunks.push(text))
  assert.deepEqual(chunks, ['Hi'])

  const requests = fetchMock.mock.calls.map(({ arguments: args }) => args)
  assert.deepEqual(requests.map(([url, init]) => [url, init.method]), [
    ['/api/chat/models', 'GET'], ['/api/chat/completions', 'POST'],
  ])
  assert.equal(requests[0][1].body, undefined)
  assert.deepEqual(JSON.parse(requests[1][1].body), { model, messages })
  for (const [, init] of requests) {
    assert.equal(init.mode, 'same-origin')
    assert.equal(init.credentials, 'same-origin')
    assert.equal(init.redirect, 'error')
    assert.equal(init.cache, 'no-store')
    assert.equal(init.referrerPolicy, 'origin')
    assert.equal(init.signal, signal)
    assert.equal(init.headers.get('Content-Type'), init.method === 'POST' ? 'application/json' : null)
    assert.equal(init.headers.get('Accept'), init.method === 'POST' ? 'text/event-stream' : 'application/json')
    for (const name of ['Origin', 'Cookie', 'Authorization', 'X-API-Key', 'X-Goog-Api-Key', 'Proxy-Authorization']) {
      assert.equal(init.headers.get(name), null)
    }
  }
})

test('model discovery distinguishes an empty list, invalid data, and a configuration failure', async (t) => {
  const guidance = '请联系站长在站点设置中配置有效的外部访问地址。'
  mockResponses(t, [modelResponse([]), modelResponse([{ id: 'not-an-alias' }]),
    Response.json({ success: false, message: guidance }, { status: 503 })])
  const { signal } = new AbortController()
  assert.deepEqual(await fetchChatModels(signal), [])
  await assert.rejects(fetchChatModels(signal), { name: 'ChatRequestError' })
  await assert.rejects(fetchChatModels(signal), { status: 503, message: guidance })
})

test('accepts byte-fragmented UTF-8, split CRLF, multi-line data, and role/usage frames', async () => {
  const chunks = []
  const wire = '\ufeff: keepalive\r\n\r\n' +
    'data: {"choices":[{"delta":{"role":"assistant"}}]}\r\r' +
    'data: {"choices":[\r\ndata: {"delta":{"content":"您好\u{1D11E}"}}]}\r\n\r\n' +
    delta('!') + 'data: {"choices":[],"usage":{"completion_tokens":2}}\n\n' +
    'data: {"choices":[{"delta":{"content":null},"finish_reason":"stop"}]}\n\n' + done
  const bytes = encoder.encode(wire)
  const body = byteStream(Array.from(bytes, (byte) => Uint8Array.of(byte)))
  await readChatStream(body, new AbortController().signal, (text) => chunks.push(text))
  assert.deepEqual(chunks, ['您好\u{1D11E}', '!'])
  assert.equal(body.locked, false)
})

test('EOF or a truncated terminal event does not mark a partial reply complete', async () => {
  for (const tail of ['', 'data: [DONE]\n', 'data: {"choices":']) {
    const chunks = []
    const body = byteStream([delta('part of the reply'), tail])
    await assert.rejects(readChatStream(body, new AbortController().signal, (text) => chunks.push(text)),
      { message: '聊天连接在回复完成前断开。' })
    assert.deepEqual(chunks, ['part of the reply'])
    assert.equal(body.locked, false)
  }
})

test('HTTP errors, JSON success:false, and HTTP 200 SSE errors preserve safe server messages', async (t) => {
  const fetchMock = mockResponses(t, [
    Response.json({ error: { message: '账号余额不足，无法发送。' } }, { status: 403 }),
    Response.json({ success: false, message: '当前账号已有一条回复正在生成。' }),
    eventResponse(delta('partial') + 'data: {"error":{"message":"服务中断"},"choices":[{"delta":{"content":"ignore"}}]}\n\n' + done),
  ])
  const chunks = []
  const send = () => streamChatCompletion('text-model', messages, new AbortController().signal, (text) => chunks.push(text))
  await assert.rejects(send(), { message: '账号余额不足，无法发送。', status: 403 })
  await assert.rejects(send(), { message: '当前账号已有一条回复正在生成。', status: 200 })
  await assert.rejects(send(), { message: '服务中断', status: 200 })
  assert.deepEqual(chunks, ['partial'])
  assert.equal(fetchMock.mock.callCount(), 3)
})

test('stopping a stalled response cancels its reader, keeps prior text, and never resends', async (t) => {
  let cancelled = false
  const body = new ReadableStream({
    start(stream) { stream.enqueue(encoder.encode(delta('partial'))) },
    cancel() { cancelled = true },
  })
  const fetchMock = mockResponses(t, [eventResponse(body)])
  const controller = new AbortController()
  const chunks = []
  const first = Promise.withResolvers()
  const reply = streamChatCompletion('text-model', messages, controller.signal, (text) => {
    chunks.push(text)
    first.resolve()
  })
  await first.promise
  controller.abort()
  await assert.rejects(reply, { name: 'AbortError' })
  assert.deepEqual(chunks, ['partial'])
  assert.equal(cancelled, true)
  assert.equal(body.locked, false)
  assert.equal(fetchMock.mock.callCount(), 1)
})

test('terminal data cancels unread chunks without waiting for the server to close the body', async () => {
  let cancelled = false
  const body = new ReadableStream({
    start(stream) { stream.enqueue(encoder.encode(delta('finished') + done + delta('ignore'))) },
    cancel() { cancelled = true },
  })
  const chunks = []
  await readChatStream(body, new AbortController().signal, (text) => chunks.push(text))
  assert.deepEqual(chunks, ['finished'])
  assert.equal(cancelled, true)
  assert.equal(body.locked, false)
})

test('invalid and oversized data fail with bounded input, events, and reply text', async () => {
  const largeComment = `:${'x'.repeat(120 * 1024)}\n`
  for (const wire of [
    ['data: ???\n\n'],
    [`data: ${'x'.repeat(129 * 1024)}`],
    Array.from({ length: 200 }, () => `data: ${'x'.repeat(700)}\n`),
    Array.from({ length: 36 }, () => largeComment),
    [delta('a'.repeat(40 * 1024)), delta('b'.repeat(30 * 1024)), done],
  ]) {
    const body = byteStream(wire)
    await assert.rejects(readChatStream(body, new AbortController().signal, () => {}), { name: 'ChatRequestError' })
    assert.equal(body.locked, false)
  }
})

test('an invalid request never reaches fetch', async (t) => {
  const fetchMock = mockResponses(t, [])
  const { signal } = new AbortController()
  for (const [model, invalidMessages] of [
    ['', messages], ['text-model', [{ role: 'assistant', content: 'hello' }]], ['text-model', [{ role: 'user', content: '　' }]],
    ['text-model', [{ role: 'user', content: '界'.repeat(5500) }]],
    ['text-model', Array.from({ length: 32 }, () => ({ role: 'user', content: '"'.repeat(16 * 1024) }))],
  ]) {
    await assert.rejects(streamChatCompletion(model, invalidMessages, signal, () => {}), { name: 'ChatRequestError' })
  }
  assert.equal(fetchMock.mock.callCount(), 0)
})

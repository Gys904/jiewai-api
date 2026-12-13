import {
  chatByteLength, MAX_CHAT_MESSAGES, MAX_CHAT_REPLY_LENGTH, MAX_CHAT_REQUEST_BYTES, validChatMessage, validChatModel,
  type ChatMessage,
} from '../lib/chatHistory.ts'

const modelsPath = '/api/chat/models'
const completionsPath = '/api/chat/completions'
const MAX_MODELS_BYTES = 1024 * 1024
const MAX_ERROR_BYTES = 16 * 1024
const MAX_STREAM_BYTES = 4 * 1024 * 1024
const MAX_EVENT_LENGTH = 128 * 1024
const oversizedStream = '聊天回复超过浏览器的大小限制。'

export class ChatRequestError extends Error {
  readonly status: number

  constructor(message: string, status = 200) {
    super(message)
    this.name = 'ChatRequestError'
    this.status = status
  }
}

function chatFetch(path: typeof modelsPath | typeof completionsPath, signal: AbortSignal, body?: string) {
  const headers = new Headers({ Accept: body === undefined ? 'application/json' : 'text/event-stream' })
  if (typeof document !== 'undefined') headers.set('Accept-Language', document.documentElement.lang)
  if (body !== undefined) headers.set('Content-Type', 'application/json')
  return fetch(path, {
    method: body === undefined ? 'GET' : 'POST', body, signal, headers,
    mode: 'same-origin', credentials: 'same-origin', redirect: 'error', cache: 'no-store',
    // Preserve the browser's real Origin on a same-origin POST, including on a no-referrer site.
    referrerPolicy: 'origin',
  })
}

function object(value: unknown): Record<string, unknown> | undefined {
  if (value && typeof value === 'object' && !Array.isArray(value)) return value as Record<string, unknown>
}

function errorMessage(payload?: Record<string, unknown>) {
  for (const value of [object(payload?.error)?.message, payload?.message, payload?.error]) {
    if (typeof value === 'string' && value.trim()) return value.trim().slice(0, 512)
  }
}

async function* decodeBody(body: ReadableStream<Uint8Array>, signal: AbortSignal, maxBytes: number) {
  const reader = body.getReader()
  const decoder = new TextDecoder('utf-8', { fatal: true })
  const cancel = () => { void reader.cancel().catch(() => {}) }
  signal.addEventListener('abort', cancel, { once: true })
  let bytes = 0
  let ended = false
  try {
    signal.throwIfAborted()
    while (true) {
      const { done, value } = await reader.read()
      signal.throwIfAborted()
      if (done) {
        ended = true
        const tail = decoder.decode()
        if (tail) yield tail
        return
      }
      bytes += value.byteLength
      if (bytes > maxBytes) throw new ChatRequestError(oversizedStream)
      const text = decoder.decode(value, { stream: true })
      if (text) yield text
    }
  } finally {
    signal.removeEventListener('abort', cancel)
    if (!ended) cancel()
    reader.releaseLock()
  }
}

async function readJson(response: Response, signal: AbortSignal, maxBytes: number) {
  if (!response.body) return undefined
  try {
    let text = ''
    for await (const chunk of decodeBody(response.body, signal, maxBytes)) text += chunk
    return object(JSON.parse(text))
  } catch {
    signal.throwIfAborted()
    return undefined
  }
}

export async function fetchChatModels(signal: AbortSignal): Promise<string[]> {
  const response = await chatFetch(modelsPath, signal)
  const payload = await readJson(response, signal, response.ok ? MAX_MODELS_BYTES : MAX_ERROR_BYTES)
  if (!response.ok || payload?.success !== true || !Array.isArray(payload.data) || !payload.data.every(validChatModel)) {
    throw new ChatRequestError(errorMessage(payload) ?? '无法读取可用的聊天模型。', response.status)
  }
  return [...new Set(payload.data as string[])]
}

export async function readChatStream(body: ReadableStream<Uint8Array>, signal: AbortSignal, onText: (delta: string) => void) {
  let line = ''
  let previousCR = false
  const data: string[] = []
  let dataLength = 0
  let replyLength = 0

  for await (let chunk of decodeBody(body, signal, MAX_STREAM_BYTES)) {
    const skipLF = previousCR && chunk.startsWith('\n')
    previousCR = chunk.endsWith('\r')
    if (skipLF) chunk = chunk.slice(1)
    let start = 0
    for (const { index, 0: delimiter } of chunk.matchAll(/\r\n|\r|\n/g)) {
      if (line.length + index - start > MAX_EVENT_LENGTH) throw new ChatRequestError(oversizedStream)
      line += chunk.slice(start, index)
      start = index + delimiter.length
      if (line === '' && data.length) {
        const frame = data.join('\n').trim()
        data.length = dataLength = 0
        if (!frame) continue
        signal.throwIfAborted()
        if (frame === '[DONE]') return

        let payload: Record<string, unknown> | undefined
        try { payload = object(JSON.parse(frame)) } catch { /* Handle invalid event below. */ }
        if (!payload) throw new ChatRequestError('聊天回复包含无法读取的数据。')
        if (payload.error != null || payload.success === false) {
          throw new ChatRequestError(errorMessage(payload) ?? '模型未能完成回复。')
        }
        const choice = Array.isArray(payload.choices) ? object(payload.choices[0]) : undefined
        const content = object(choice?.delta)?.content
        if (typeof content === 'string' && content) {
          replyLength += content.length
          if (replyLength > MAX_CHAT_REPLY_LENGTH) throw new ChatRequestError(oversizedStream)
          onText(content)
          signal.throwIfAborted()
        }
      } else if (line === 'data' || line.startsWith('data:')) {
        const value = line.slice(5).replace(/^ /, '')
        dataLength += value.length + 1
        if (dataLength > MAX_EVENT_LENGTH) throw new ChatRequestError(oversizedStream)
        data.push(value)
      }
      line = ''
    }
    if (line.length + chunk.length - start > MAX_EVENT_LENGTH) throw new ChatRequestError(oversizedStream)
    line += chunk.slice(start)
  }
  throw new ChatRequestError('聊天连接在回复完成前断开。')
}

export async function streamChatCompletion(
  model: string, messages: readonly ChatMessage[], signal: AbortSignal, onText: (delta: string) => void,
) {
  if (!validChatModel(model) || messages.length > MAX_CHAT_MESSAGES || messages.at(-1)?.role !== 'user' ||
    !messages.every(({ role, content }) => (role === 'user' || role === 'assistant') && validChatMessage(content))) {
    throw new ChatRequestError('聊天消息为空或不符合大小限制。')
  }
  const body = JSON.stringify({ model, messages: messages.map(({ role, content }) => ({ role, content })) })
  if (chatByteLength(body) > MAX_CHAT_REQUEST_BYTES) throw new ChatRequestError('聊天消息为空或不符合大小限制。')
  const response = await chatFetch(completionsPath, signal, body)
  const contentType = response.headers.get('Content-Type')?.split(';', 1)[0].trim().toLowerCase()
  if (!response.ok || contentType !== 'text/event-stream' || !response.body) {
    const payload = await readJson(response, signal, MAX_ERROR_BYTES)
    throw new ChatRequestError(errorMessage(payload) ?? '聊天服务未返回回复，请联系管理员。', response.status)
  }
  await readChatStream(response.body, signal, onText)
}

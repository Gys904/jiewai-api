export interface ChatMessage {
  role: 'user' | 'assistant'
  content: string
}

export interface ChatTurn {
  model: string
  prompt: string
  reply: string
  status: 'complete' | 'interrupted'
}

// Match the chat ingress limits. Requests also count JSON escaping and structure.
export const MAX_CHAT_MESSAGES = 64
export const MAX_CHAT_MESSAGE_BYTES = 16 * 1024
export const MAX_CHAT_REQUEST_BYTES = 256 * 1024
const MAX_CHAT_MODEL_RUNES = 191

export const MAX_CHAT_REPLY_LENGTH = 64 * 1024
export const MAX_CHAT_HISTORY_LENGTH = 512 * 1024
const MAX_CHAT_HISTORY_TURNS = MAX_CHAT_MESSAGES / 2
const encoder = new TextEncoder()

export function chatByteLength(text: string) {
  return encoder.encode(text).byteLength
}

export function validChatModel(value: unknown): value is string {
  return typeof value === 'string' && value.length > 0 && value.length <= 2 * MAX_CHAT_MODEL_RUNES &&
    !/^\p{White_Space}|\p{White_Space}$|[,\p{Cc}]/u.test(value) && [...value].length <= MAX_CHAT_MODEL_RUNES
}

export function validChatMessage(value: unknown): value is string {
  return typeof value === 'string' && value.length <= MAX_CHAT_MESSAGE_BYTES && /\P{White_Space}/u.test(value) &&
    chatByteLength(value) <= MAX_CHAT_MESSAGE_BYTES
}

export function buildChatMessages(model: string, prompt: string, turns: readonly ChatTurn[]): ChatMessage[] {
  const messages: ChatMessage[] = [{ role: 'user', content: prompt }]
  let bytes = chatByteLength(JSON.stringify({ model, messages }))
  for (let i = turns.length - 1; i >= 0 && messages.length + 2 <= MAX_CHAT_MESSAGES; i--) {
    const { prompt: previous, reply, status } = turns[i]
    if (status !== 'complete' || !validChatMessage(previous) || !validChatMessage(reply)) continue
    const pair: ChatMessage[] = [{ role: 'user', content: previous }, { role: 'assistant', content: reply }]
    // Adding `user,assistant,` costs one byte less than encoding `[user,assistant]`.
    const extra = chatByteLength(JSON.stringify(pair)) - 1
    if (bytes + extra > MAX_CHAT_REQUEST_BYTES) break
    bytes += extra
    messages.unshift(...pair)
  }
  return messages
}

export function chatHistoryKey(accountId: number) {
  if (!Number.isSafeInteger(accountId) || accountId <= 0) return undefined
  return `jiewai.chat.v1:${accountId}`
}

function boundedHistory(turns: readonly unknown[]): ChatTurn[] {
  const history: ChatTurn[] = []
  let size = 2 // JSON array brackets.
  for (let i = turns.length - 1; i >= Math.max(0, turns.length - MAX_CHAT_HISTORY_TURNS); i--) {
    const value = turns[i] as Partial<ChatTurn> | null | undefined
    if (!value || typeof value !== 'object') continue
    const { model, prompt, reply, status } = value
    if (!validChatModel(model) || !validChatMessage(prompt) || typeof reply !== 'string' || reply.length > MAX_CHAT_REPLY_LENGTH ||
      (status !== 'complete' && status !== 'interrupted')) continue
    const turn = { model, prompt, reply, status }
    size += JSON.stringify(turn).length + (history.length ? 1 : 0)
    if (size > MAX_CHAT_HISTORY_LENGTH) break
    history.push(turn)
  }
  return history.reverse()
}

export function readChatHistory(accountId: number): ChatTurn[] {
  try {
    const key = chatHistoryKey(accountId)
    const raw = key && localStorage.getItem(key)
    if (raw && raw.length <= MAX_CHAT_HISTORY_LENGTH) {
      const value: unknown = JSON.parse(raw)
      if (Array.isArray(value)) return boundedHistory(value)
    }
  } catch {
    // A blocked browser store or malformed entry cannot prevent chatting.
  }
  return []
}

export function writeChatHistory(accountId: number, turns: readonly ChatTurn[]) {
  const history = boundedHistory(turns)
  const key = chatHistoryKey(accountId)
  try {
    if (key) {
      if (history.length) localStorage.setItem(key, JSON.stringify(history))
      else localStorage.removeItem(key)
      return { history, saved: true }
    }
  } catch {
    // Keep the bounded in-memory transcript when browser storage is unavailable.
  }
  return { history, saved: false }
}

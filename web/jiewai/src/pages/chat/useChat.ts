import { toast } from '@heroui/react'
import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { ChatRequestError, fetchChatModels, streamChatCompletion } from '../../api/chat'
import { useAuth } from '../../contexts/auth'
import { buildChatMessages, readChatHistory, validChatMessage, writeChatHistory, type ChatTurn } from '../../lib/chatHistory'
import { i18n } from '../../locales'

const MODEL_WAIT_MS = 20_000
const REPLY_WAIT_MS = 130_000 // Allow the server's 120-second deadline to return its own error.

type ModelList = { state: 'loading' } | { state: 'ready'; models: string[] } | { state: 'error'; message: string }

function requestMessage(error: unknown, fallback: string) {
  if (!(error instanceof ChatRequestError)) return fallback
  return error.status === 401 ? '登录已过期，请重新登录' : error.message
}

export function useChatModels() {
  const { refresh } = useAuth()
  const [result, setResult] = useState<ModelList>({ state: 'loading' })
  const [attempt, setAttempt] = useState(0)

  useLayoutEffect(() => {
    let current = true
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      controller.abort(new ChatRequestError('获取聊天模型超时。'))
    }, MODEL_WAIT_MS)
    void fetchChatModels(controller.signal).then((models) => {
      if (current) setResult({ state: 'ready', models })
    }).catch((error: unknown) => {
      if (!current) return
      const message = requestMessage(error, '无法连接聊天服务，请检查网络或联系管理员。')
      setResult({ state: 'error', message })
      toast.danger(i18n.t(message))
      if (error instanceof ChatRequestError && error.status === 401) void refresh()
    }).finally(() => window.clearTimeout(timer))
    return () => {
      current = false
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [attempt, refresh])

  function reload() {
    setResult({ state: 'loading' })
    setAttempt((value) => value + 1)
  }

  return { result, reload }
}

interface ActiveTurn {
  controller: AbortController
  previous: ChatTurn[]
  turn: ChatTurn
  frame?: number
  timeout?: number
}

// The owning component is keyed by account ID. Each async callback must still match the
// current run; stopping or leaving invalidates it before aborting or saving the snapshot.
export function useChatThread(accountId: number) {
  const { refresh } = useAuth()
  const [turns, setTurns] = useState(() => readChatHistory(accountId))
  const [pending, setPending] = useState<ChatTurn | null>(null)
  const active = useRef<ActiveTurn | null>(null)
  const warnedAboutStorage = useRef(false)

  const warnStorage = useCallback(() => {
    if (warnedAboutStorage.current) return
    warnedAboutStorage.current = true
    toast.warning(i18n.t('浏览器无法保存聊天记录，刷新后可能无法恢复。'))
  }, [])

  const finish = useCallback((run: ActiveTurn, status: ChatTurn['status'], visible = true) => {
    if (active.current !== run) return false
    active.current = null
    if (run.frame !== undefined) window.cancelAnimationFrame(run.frame)
    window.clearTimeout(run.timeout)
    if (status === 'interrupted') run.controller.abort()
    const { history, saved } = writeChatHistory(accountId, [...run.previous, { ...run.turn, status }])
    if (visible) {
      setTurns(history)
      setPending(null)
      if (!saved) warnStorage()
    }
    return true
  }, [accountId, warnStorage])

  useLayoutEffect(() => {
    function onPageHide() {
      const run = active.current
      if (run) finish(run, 'interrupted')
    }
    window.addEventListener('pagehide', onPageHide)
    return () => {
      window.removeEventListener('pagehide', onPageHide)
      const run = active.current
      if (run) finish(run, 'interrupted', false)
    }
  }, [finish])

  function send(model: string, prompt: string) {
    if (active.current || !validChatMessage(prompt)) return false
    const messages = buildChatMessages(model, prompt, turns)
    // Persistent snapshots never mark a request in progress. A reload does not send a POST.
    const run: ActiveTurn = {
      controller: new AbortController(), previous: turns,
      turn: { model, prompt, reply: '', status: 'interrupted' },
    }
    active.current = run
    setPending({ ...run.turn })
    if (!writeChatHistory(accountId, [...turns, run.turn]).saved) warnStorage()
    run.timeout = window.setTimeout(() => {
      if (finish(run, 'interrupted')) toast.danger(i18n.t('等待聊天回复超时，未自动重发。'))
    }, REPLY_WAIT_MS)

    void streamChatCompletion(model, messages, run.controller.signal, (delta) => {
      if (active.current !== run) return
      run.turn.reply += delta
      if (run.frame === undefined) {
        run.frame = window.requestAnimationFrame(() => {
          run.frame = undefined
          if (active.current === run) setPending({ ...run.turn })
        })
      }
    }).then(() => finish(run, 'complete')).catch((error: unknown) => {
      if (!finish(run, 'interrupted')) return
      toast.danger(i18n.t(requestMessage(error, '聊天连接失败，未自动重发。')))
      if (error instanceof ChatRequestError && error.status === 401) void refresh()
    })
    return true
  }

  function stop() {
    const run = active.current
    if (run && finish(run, 'interrupted')) toast.info(i18n.t('已停止生成。'))
  }

  function clear() {
    if (active.current) return false
    const { saved } = writeChatHistory(accountId, [])
    if (!saved) {
      toast.danger(i18n.t('无法删除浏览器中的聊天记录，请检查浏览器存储设置。'))
      return false
    }
    setTurns([])
    toast.success(i18n.t('已清空聊天记录。'))
    return true
  }

  return { turns, pending, send, stop, clear }
}

import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import * as authApi from '../api/auth'
import { loginWithPassword } from '../api/authFlows'
import { setUnauthorizedHandler } from '../api/client'
import type { User } from '../types/api'
import { AuthContext, type AuthContextValue } from './auth'

export function AuthProvider({ children }: { children: ReactNode }) {
  const [session, setSession] = useState<{ user: User; complete: boolean } | null>(null)
  const [loading, setLoading] = useState(true)
  const [profileError, setProfileError] = useState<string | true | null>(null)
  const [refreshingProfile, setRefreshingProfile] = useState(false)
  const inFlight = useRef<{ controller: AbortController; promise: Promise<boolean> } | null>(null)

  const resetSession = useCallback((user?: User) => {
    inFlight.current?.controller.abort()
    inFlight.current = null
    setSession(user ? { user, complete: false } : null)
    setProfileError(null)
    setRefreshingProfile(false)
  }, [])

  const refresh = useCallback<AuthContextValue['refresh']>(({ afterWrite } = {}) => {
    const pending = inFlight.current
    if (pending && !afterWrite) return pending.promise
    // 写入完成后重新取数，因为旧请求可能读到写入前的状态。
    pending?.controller.abort()
    const controller = new AbortController()
    setRefreshingProfile(true)
    const promise = authApi.getSelf(controller.signal).then((user) => {
      if (controller.signal.aborted) return false
      if (!Number.isSafeInteger(user?.id) || user.id <= 0) throw new Error('无法读取当前账号的个人资料。')
      setSession({ user, complete: true })
      setProfileError(null)
      return true
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setProfileError((error instanceof Error && error.message) || true)
      return false
    }).finally(() => {
      if (inFlight.current?.controller === controller) {
        inFlight.current = null
        setRefreshingProfile(false)
      }
    })
    inFlight.current = { controller, promise }
    return promise
  }, [])

  // 任何请求遇到会话失效（401、被封禁）就清掉用户，RequireAuth 会据此跳到 /login。
  useEffect(() => {
    setUnauthorizedHandler(resetSession)
    return () => setUnauthorizedHandler(null)
  }, [resetSession])

  // 会话由后端 cookie 决定，启动时加载一次完整资料。
  useEffect(() => {
    let active = true
    void refresh().finally(() => { if (active) setLoading(false) })
    return () => { active = false }
  }, [refresh])

  const login = useCallback<AuthContextValue['login']>(async (username, password, turnstile) => {
    const user = await loginWithPassword(username, password, turnstile)
    resetSession(user)
    return user
  }, [resetSession])

  const logout = useCallback(async () => {
    try {
      await authApi.logout()
    } finally {
      resetSession()
    }
  }, [resetSession])

  const patchProfile = useCallback<AuthContextValue['patchProfile']>((userId, changes) => {
    setSession((current) => current?.user.id === userId
      ? { ...current, user: { ...current.user, ...changes } }
      : current)
  }, [])

  const value = useMemo<AuthContextValue>(() => ({
    user: session?.user ?? null,
    profile: session?.complete ? session.user : null,
    loading, profileError, refreshingProfile, login, logout, refresh, patchProfile,
  }), [session, loading, profileError, refreshingProfile, login, logout, refresh, patchProfile])

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>
}

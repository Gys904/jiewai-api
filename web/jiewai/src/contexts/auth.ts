import { createContext, useContext } from 'react'
import type { User } from '../types/api'

export interface AuthContextValue {
  /** null 表示未登录；loading 为 true 时尚未确定。 */
  user: User | null
  loading: boolean
  /** 登录响应只提供身份信息，完整资料由 /api/user/self 提供。 */
  profile: User | null
  profileError: string | true | null
  refreshingProfile: boolean
  login: (username: string, password: string, turnstile?: string) => Promise<User>
  logout: () => Promise<void>
  refresh: (options?: { afterWrite?: boolean }) => Promise<boolean>
  patchProfile: (userId: number, changes: Partial<Pick<User, 'username' | 'display_name' | 'email'>>) => void
}

export const AuthContext = createContext<AuthContextValue | null>(null)

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext)
  if (!ctx) throw new Error('useAuth 必须在 AuthProvider 内使用')
  return ctx
}

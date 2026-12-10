import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, Navigate } from 'react-router'
import { Card, toast } from '@heroui/react'
import { completeOAuth, type OAuthProvider } from '../../../api/authFlows'
import { ApiError } from '../../../api/client'
import { useAuth } from '../../../contexts/auth'
import { AuthLayout } from '../../../layouts/AuthLayout'
import { AuthMessage } from '../AuthMessage'
import { DEFAULT_LANDING, PERSONAL_SETTINGS, readOAuthReturnPath, storeOAuthReturnPath } from '../redirect'
import { useCallbackSearch } from '../useCallbackSearch'

type OAuthResult = Awaited<ReturnType<typeof completeOAuth>>

function OAuthCallback({ provider }: { provider: OAuthProvider }) {
  const { t } = useTranslation()
  const { user, loading, refresh } = useAuth()
  const { entrySearch, cleaning } = useCallbackSearch()
  const params = new URLSearchParams(entrySearch)
  const code = params.get('code')
  const state = params.get('state')
  const providerError = params.get('error')
  const [returnTo] = useState(readOAuthReturnPath)
  const [result, setResult] = useState<OAuthResult | null>(null)
  const [error, setError] = useState<string | null>(null)
  const exchange = useRef<Promise<OAuthResult> | null>(null)

  useEffect(() => storeOAuthReturnPath(), [])

  useEffect(() => {
    if (loading || cleaning || providerError || !code || !state) return
    // 授权码只能交换一次，StrictMode 再次运行 effect 时继续等待原请求。
    exchange.current ??= completeOAuth(provider, code, state).then(async (outcome) => {
      await refresh()
      if (outcome === 'bind') toast.success(t('第三方账号绑定成功。'))
      return outcome
    })
    let active = true
    void exchange.current.then((outcome) => {
      if (active) setResult(outcome)
    }).catch((err: unknown) => {
      if (!active) return
      if (err instanceof ApiError) {
        setError(err.status === 403 ? '授权会话无效或已过期，请重新发起授权' : err.message)
      } else {
        setError('无法完成授权，请重新发起授权')
      }
    })
    return () => { active = false }
  }, [cleaning, code, loading, provider, providerError, refresh, state, t])

  if (cleaning) return null
  if (result === 'bind') return <Navigate to={PERSONAL_SETTINGS} replace />
  if (result === 'login' && user) return <Navigate to={returnTo ?? DEFAULT_LANDING} replace />

  let feedback = error
  if (providerError) feedback = providerError === 'access_denied' ? '已取消授权，请重新发起授权' : '授权服务返回错误，请重试'
  else if (!code || !state) feedback = '授权回调缺少必要信息，请重新发起授权'
  else if (result === 'login') feedback = '无法读取登录状态，请返回登录页重试'

  return (
    <AuthLayout title={provider === 'github' ? t('GitHub 授权') : t('飞书授权')}>
      {feedback && (
        <Card>
          <Card.Content className='flex flex-col gap-4'>
            <AuthMessage>{t(feedback)}</AuthMessage>
            <Link
              to={user ? PERSONAL_SETTINGS : '/login'}
              state={!user && returnTo ? { from: { pathname: returnTo } } : undefined}
              replace
              className='self-center text-sm text-accent hover:underline'
            >
              {user ? t('返回个人资料') : t('返回登录')}
            </Link>
          </Card.Content>
        </Card>
      )}
    </AuthLayout>
  )
}

export function GitHubOAuthPage() {
  return <OAuthCallback provider='github' />
}

export function LarkOAuthPage() {
  return <OAuthCallback provider='lark' />
}

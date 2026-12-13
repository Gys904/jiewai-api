import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, Navigate } from 'react-router'
import { Card, toast } from '@heroui/react'
import { completeOAuth, type OAuthProvider } from '../../../api/authFlows'
import { ApiError } from '../../../api/client'
import { PendingButton } from '../../../components/common/PendingButton'
import { useAuth } from '../../../contexts/auth'
import { AuthLayout } from '../../../layouts/AuthLayout'
import { DEFAULT_LANDING, PERSONAL_SETTINGS, readOAuthReturnPath, storeOAuthReturnPath } from '../redirect'
import { useCallbackSearch } from '../useCallbackSearch'

type Completion = { outcome: Awaited<ReturnType<typeof completeOAuth>>; profileReady: boolean }
const PROFILE_UNAVAILABLE = '授权已完成，但无法读取最新的个人资料。'

function OAuthCallback({ provider }: { provider: OAuthProvider }) {
  const { t } = useTranslation()
  const { user, loading, refresh, refreshingProfile } = useAuth()
  const { entrySearch, cleaning } = useCallbackSearch()
  const params = new URLSearchParams(entrySearch)
  const code = params.get('code')
  const state = params.get('state')
  const providerError = params.get('error')
  const [returnTo] = useState(readOAuthReturnPath)
  const [completion, setCompletion] = useState<Completion | null>(null)
  const [error, setError] = useState<string | null>(null)
  const exchange = useRef<Promise<Completion> | null>(null)

  useEffect(() => storeOAuthReturnPath(), [])

  useEffect(() => {
    if (loading || cleaning || providerError !== null || !code || !state) return
    // 授权码只能交换一次，StrictMode 再次运行 effect 时继续等待原请求。
    exchange.current ??= completeOAuth(provider, code, state).then(async (outcome) => ({
      outcome,
      profileReady: await refresh({ afterWrite: true }),
    }))
    let active = true
    void exchange.current.then((result) => {
      if (active) setCompletion(result)
    }, (err: unknown) => {
      if (active) setError(err instanceof ApiError ? err.message : '无法完成授权，请重新发起授权')
    })
    return () => { active = false }
  }, [cleaning, code, loading, provider, providerError, refresh, state])

  const needsProfile = completion !== null && (!completion.profileReady || !user)
  let feedback = error
  if (providerError !== null) feedback = providerError === 'access_denied' ? '已取消授权，请重新发起授权' : '授权服务返回错误，请重试'
  else if (!code || !state) feedback = '授权回调缺少必要信息，请重新发起授权'
  else if (needsProfile) feedback = PROFILE_UNAVAILABLE

  const notice = feedback ?? (completion?.outcome === 'bind' ? '第三方账号绑定成功。' : null)
  const tone = needsProfile || providerError === 'access_denied' ? 'warning' : feedback ? 'danger' : 'success'
  const shownNotice = useRef<string | null>(null)
  useEffect(() => {
    if (cleaning || !notice || shownNotice.current === notice) return
    shownNotice.current = notice
    toast[tone](t(notice))
  }, [cleaning, notice, tone, t])

  async function retryProfile() {
    if (!completion || refreshingProfile) return
    if (await refresh({ afterWrite: true })) setCompletion({ ...completion, profileReady: true })
    else toast.warning(t(PROFILE_UNAVAILABLE))
  }

  if (cleaning) return null
  if (completion?.profileReady && user) {
    return <Navigate to={completion.outcome === 'bind' ? PERSONAL_SETTINGS : returnTo ?? DEFAULT_LANDING} replace />
  }

  return (
    <AuthLayout title={t(provider === 'github' ? 'GitHub 授权' : 'Google 授权')}>
      <Card>
        <Card.Content className='flex flex-col items-center gap-4'>
          <p className='text-sm text-muted' role='status'>{t(feedback ?? '正在完成授权…')}</p>
          {needsProfile && (
            <PendingButton size='sm' variant='outline' isPending={refreshingProfile} onPress={() => void retryProfile()}>
              {t('重新读取个人资料')}
            </PendingButton>
          )}
          {feedback && (
            <Link
              to={user ? PERSONAL_SETTINGS : '/login'}
              state={!user && returnTo ? { from: { pathname: returnTo } } : undefined}
              replace
              className='rounded-sm text-sm text-accent hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus'
            >
              {user ? t('返回个人资料') : t('返回登录')}
            </Link>
          )}
        </Card.Content>
      </Card>
    </AuthLayout>
  )
}

export function GitHubOAuthPage() {
  return <OAuthCallback provider='github' />
}

export function GoogleOAuthPage() {
  return <OAuthCallback provider='google' />
}

import { useState, type SyntheticEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, Navigate, useLocation, useSearchParams } from 'react-router'
import { Checkbox, Form, Input, Label, Separator, TextField, toast } from '@heroui/react'
import { Icon } from '@iconify/react/offline'
import { type OAuthProvider } from '../../../api/authFlows'
import { ApiError } from '../../../api/client'
import { PendingButton } from '../../../components/common/PendingButton'
import { useAuth } from '../../../contexts/auth'
import { useStatus } from '../../../contexts/status'
import { AuthLayout } from '../../../layouts/AuthLayout'
import { AuthMessage, AuthStatusMessage } from '../AuthMessage'
import { PasswordField } from '../PasswordField'
import { startOAuth } from '../oauth/startOAuth'
import { DEFAULT_LANDING, getLocalPath, PERSONAL_SETTINGS, storeOAuthReturnPath } from '../redirect'
import { feishuIcon, githubIcon } from './providerIcons'
import { WeChatLogin } from './WeChatLogin'

const REMEMBERED_ACCOUNT_KEY = 'jiewai.rememberedAccount'

function storeRememberedAccount(account?: string) {
  try {
    if (account) localStorage.setItem(REMEMBERED_ACCOUNT_KEY, account)
    else localStorage.removeItem(REMEMBERED_ACCOUNT_KEY)
  } catch {
    // 浏览器限制存储时仍可正常登录。
  }
}

export function LoginPage() {
  const { t } = useTranslation()
  const { user, loading, login } = useAuth()
  const { status } = useStatus()
  const location = useLocation()
  const [searchParams] = useSearchParams()
  const navigation = location.state as { from?: { pathname?: string; search?: string; hash?: string } } | null
  const previous = navigation?.from
  const from = previous?.pathname ? getLocalPath(`${previous.pathname}${previous.search ?? ''}${previous.hash ?? ''}`) : undefined
  const [username, setUsername] = useState(() => {
    try {
      return localStorage.getItem(REMEMBERED_ACCOUNT_KEY) ?? ''
    } catch {
      return ''
    }
  })
  const [rememberAccount, setRememberAccount] = useState(() => Boolean(username))
  const [password, setPassword] = useState('')
  const [pending, setPending] = useState<'password' | OAuthProvider | null>(null)
  const [changeDefaultPassword, setChangeDefaultPassword] = useState(false)

  if (user && pending !== 'password') {
    if (changeDefaultPassword) return <Navigate to={PERSONAL_SETTINGS} replace state={{ changeDefaultPassword: true }} />
    return <Navigate to={from ?? DEFAULT_LANDING} replace />
  }

  async function onSubmit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending || loading || !username || !password) return
    setPending('password')
    try {
      // Legacy usernames can contain whitespace, which is significant in the server's lookup.
      const account = await login(username, password)
      if (rememberAccount) storeRememberedAccount(username)
      setChangeDefaultPassword(account.username === 'root' && password === '123456')
    } catch (err) {
      toast.danger(t(err instanceof ApiError ? err.message : '登录失败，请稍后重试'))
    } finally {
      setPending(null)
    }
  }

  async function onStartOAuth(provider: OAuthProvider) {
    if (!status || pending || loading) return
    setPending(provider)
    storeOAuthReturnPath(from)
    try {
      await startOAuth(provider, status)
    } catch (err) {
      storeOAuthReturnPath()
      toast.danger(t(err instanceof Error ? err.message : '无法发起授权，请稍后重试'))
      setPending(null)
    }
  }

  const hasGitHub = Boolean(status?.github_oauth && status.github_client_id)
  const hasLark = Boolean(status?.lark_client_id)
  const hasWeChat = status?.wechat_login === true
  const busy = loading || pending !== null

  return (
    <AuthLayout title={t('欢迎回来')} description={t('登录后管理 API 密钥并查看用量。')} plain>
      <Form aria-label={t('登录')} className='flex flex-col gap-3' validationBehavior='native' onSubmit={onSubmit}>
        {searchParams.has('expired') && <AuthMessage status='warning'>{t('登录已过期，请重新登录')}</AuthMessage>}
        <TextField isRequired name='username' autoComplete='username' value={username} onChange={setUsername}>
          <Label>{t('用户名或邮箱')}</Label>
          <Input fullWidth className='min-h-11' placeholder={t('请输入用户名或邮箱')} autoCapitalize='none' spellCheck={false} />
        </TextField>
        <div className='flex flex-col gap-2'>
          <PasswordField
            name='password'
            autoComplete='current-password'
            label={t('密码')}
            placeholder={t('请输入密码')}
            value={password}
            onChange={setPassword}
          />
          <div className='flex flex-wrap items-center gap-x-3 gap-y-1'>
            <Checkbox
              isSelected={rememberAccount} isDisabled={pending === 'password'}
              onChange={(selected) => {
                setRememberAccount(selected)
                if (!selected) storeRememberedAccount()
              }}
            >
              <Checkbox.Content className='min-h-8 font-normal text-muted'>
                <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
                {t('记住账号')}
              </Checkbox.Content>
            </Checkbox>
            <Link to='/reset' className='ms-auto inline-flex min-h-8 items-center rounded-sm text-sm text-muted underline-offset-4 hover:text-foreground hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus'>
              {t('忘记密码？')}
            </Link>
          </div>
        </div>
        <PendingButton
          type='submit'
          variant='primary'
          fullWidth
          className='min-h-11 text-base font-normal'
          isPending={pending === 'password'}
          isDisabled={loading || (busy && pending !== 'password')}
        >
          {t('登录')}
        </PendingButton>
      </Form>

      {!status && <AuthStatusMessage />}
      {(hasGitHub || hasLark || hasWeChat) && (
        <section aria-labelledby='other-sign-in-title' className='flex flex-col gap-2'>
          <div className='flex items-center gap-3 pb-1 text-xs text-muted'>
            <Separator isDecorative className='min-w-0 flex-1' />
            <h2 id='other-sign-in-title' className='shrink-0 font-medium'>{t('其他登录方式')}</h2>
            <Separator isDecorative className='min-w-0 flex-1' />
          </div>
          <div className='auth-providers'>
            {hasGitHub && (
              <PendingButton
                variant='outline' aria-label={t('GitHub 登录')}
                isPending={pending === 'github'}
                isDisabled={loading || (busy && pending !== 'github')}
                onPress={() => void onStartOAuth('github')}
              >
                <Icon icon={githubIcon} aria-hidden className='size-4 shrink-0' />
                GitHub
              </PendingButton>
            )}
            {hasLark && (
              <PendingButton
                variant='outline' aria-label={t('飞书登录')}
                isPending={pending === 'lark'}
                isDisabled={loading || (busy && pending !== 'lark')}
                onPress={() => void onStartOAuth('lark')}
              >
                <Icon icon={feishuIcon} aria-hidden className='size-4 shrink-0' />
                {t('飞书')}
              </PendingButton>
            )}
            {hasWeChat && <WeChatLogin qrCode={status?.wechat_qrcode ?? ''} isDisabled={busy} />}
          </div>
        </section>
      )}
      <p className='text-center text-sm text-muted'>
        {t('没有账号？')}{' '}
        <Link to='/register' state={{ from: navigation?.from }} className='rounded-sm font-medium text-accent underline-offset-4 hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus'>
          {t('去注册')}
        </Link>
      </p>
    </AuthLayout>
  )
}

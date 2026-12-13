import { useRef, useState, type SyntheticEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { Button, Card, Form, Input, Label, TextField, toast } from '@heroui/react'
import { isTurnstileError, resetPassword, sendPasswordResetEmail } from '../../../api/authFlows'
import { ApiError } from '../../../api/client'
import { PendingButton } from '../../../components/common/PendingButton'
import { useStatus } from '../../../contexts/status'
import { AuthLayout } from '../../../layouts/AuthLayout'
import { AuthMessage, AuthStatusMessage } from '../AuthMessage'
import { TurnstileWidget } from '../TurnstileWidget'
import { useCallbackSearch } from '../useCallbackSearch'
import { useResendCountdown } from '../useResendCountdown'

export function PasswordResetPage() {
  const { t } = useTranslation()
  const { status, reload } = useStatus()
  const [email, setEmail] = useState('')
  const [pending, setPending] = useState(false)
  const [turnstileToken, setTurnstileToken] = useState<{ widgetKey: string; value: string } | null>(null)
  const [challengeAttempt, setChallengeAttempt] = useState(0)
  const resend = useResendCountdown()
  const needsChallenge = status?.turnstile_check === true
  const siteKey = status?.turnstile_site_key?.trim() ?? ''
  const widgetKey = `${siteKey}:${challengeAttempt}`
  const token = needsChallenge && turnstileToken?.widgetKey === widgetKey ? turnstileToken.value : undefined
  const challengeRequired = needsChallenge && !token

  async function onSubmit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!status || pending || resend.seconds || challengeRequired || !email.trim()) return
    setPending(true)
    try {
      await sendPasswordResetEmail(email.trim(), token)
      resend.start()
      toast.success(t('重置链接已发送，请查收邮件'))
    } catch (err) {
      toast.danger(t(err instanceof ApiError ? err.message : '发送重置邮件失败，请稍后重试'))
      if (isTurnstileError(err)) await reload()
    } finally {
      setTurnstileToken(null)
      setChallengeAttempt((value) => value + 1)
      setPending(false)
    }
  }

  return (
    <AuthLayout title={t('找回密码')}>
      <Card>
        <Card.Content>
          <Form className='flex flex-col gap-4' onSubmit={onSubmit}>
            <TextField isRequired name='email' type='email' autoComplete='email' value={email} onChange={setEmail}>
              <Label>{t('账号绑定的邮箱')}</Label>
              <Input fullWidth />
            </TextField>
            {!status ? <AuthStatusMessage /> : null}
            {needsChallenge && (
              <TurnstileWidget
                key={widgetKey}
                siteKey={siteKey}
                onTokenChange={(value) => setTurnstileToken(value ? { widgetKey, value } : null)}
              />
            )}
            <PendingButton type='submit' fullWidth isPending={pending} isDisabled={!status || Boolean(resend.seconds) || challengeRequired}>
              {!pending && resend.seconds ? t('{{seconds}} 秒后重发', { seconds: resend.seconds }) : t('发送重置邮件')}
            </PendingButton>
            <Link to='/login' className='self-center text-sm text-accent hover:underline'>{t('返回登录')}</Link>
          </Form>
        </Card.Content>
      </Card>
    </AuthLayout>
  )
}

export function PasswordResetConfirmPage() {
  const { t } = useTranslation()
  const { entrySearch, cleaning } = useCallbackSearch()
  // 后端邮件直接拼接邮箱地址，邮箱里的加号要按字面值保留。
  const params = new URLSearchParams(entrySearch.replaceAll('+', '%2B'))
  const email = params.get('email')
  const token = params.get('token')
  const passwordInput = useRef<HTMLInputElement>(null)
  const [password, setPassword] = useState<string | null>(null)
  const [pending, setPending] = useState(false)
  const [failure, setFailure] = useState<'request' | 'missingPassword' | null>(null)

  async function onSubmit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!email || !token || pending || password) return
    setPending(true)
    setFailure(null)
    try {
      const nextPassword = await resetPassword(email, token)
      if (typeof nextPassword !== 'string' || !nextPassword) {
        setFailure('missingPassword')
        return
      }
      setPassword(nextPassword)
      toast.success(t('密码已重置，请用新密码登录'))
    } catch (err) {
      setFailure('request')
      toast.danger(t(err instanceof ApiError ? err.message : '重置密码失败，请稍后重试'))
    } finally {
      setPending(false)
    }
  }

  async function copyPassword() {
    if (!password) return
    try {
      await navigator.clipboard.writeText(password)
      toast.success(t('已复制新密码'))
    } catch {
      passwordInput.current?.focus()
      passwordInput.current?.select()
      toast.danger(t('无法访问剪贴板，请手动复制新密码'))
    }
  }

  if (cleaning) return null

  const validLink = Boolean(email && token)

  return (
    <AuthLayout title={t('重置密码')}>
      <Card>
        <Card.Content className='flex flex-col gap-4'>
          {password ? (
            <>
              <TextField isReadOnly value={password}>
                <Label>{t('新密码')}</Label>
                <Input ref={passwordInput} fullWidth className='font-mono' autoComplete='off' />
              </TextField>
              <Button type='button' variant='outline' fullWidth onPress={() => void copyPassword()}>{t('复制新密码')}</Button>
            </>
          ) : validLink ? (
            <Form className='flex flex-col gap-4' onSubmit={onSubmit}>
              {failure === 'missingPassword' && <AuthMessage>{t('服务器未返回新密码，请重新申请重置链接')}</AuthMessage>}
              <TextField isReadOnly value={email ?? ''}>
                <Label>{t('账号邮箱')}</Label>
                <Input fullWidth />
              </TextField>
              <p className='text-sm text-muted'>{t('确认后系统会生成新密码，原密码随即失效。')}</p>
              <PendingButton type='submit' fullWidth isPending={pending}>{t('确认重置密码')}</PendingButton>
            </Form>
          ) : <AuthMessage>{t('重置链接不完整，请重新申请')}</AuthMessage>}
          <div className='flex flex-wrap justify-center gap-4 text-sm'>
            {(!validLink || failure !== null) ? <Link to='/reset' className='text-accent hover:underline'>{t('申请新的重置链接')}</Link> : null}
            <Link to='/login' className='text-accent hover:underline'>{t('返回登录')}</Link>
          </div>
        </Card.Content>
      </Card>
    </AuthLayout>
  )
}

import { useEffect, useRef, useState, type SyntheticEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, Navigate, useLocation, useNavigate, useSearchParams } from 'react-router'
import { Form, Input, Label, TextField, toast } from '@heroui/react'
import { isTurnstileError, registerWithChallenge, sendEmailVerification } from '../../../api/authFlows'
import { ApiError } from '../../../api/client'
import { PendingButton } from '../../../components/common/PendingButton'
import { useAuth } from '../../../contexts/auth'
import { useStatus } from '../../../contexts/status'
import { AuthLayout } from '../../../layouts/AuthLayout'
import { AuthMessage, AuthStatusMessage } from '../AuthMessage'
import { PasswordField } from '../PasswordField'
import { DEFAULT_LANDING } from '../redirect'
import { TurnstileWidget } from '../TurnstileWidget'
import { useResendCountdown } from '../useResendCountdown'

function savedReferralCode() {
  try {
    return localStorage.getItem('aff') || undefined
  } catch {
    return undefined
  }
}

export function RegisterPage() {
  const { t } = useTranslation()
  const { user } = useAuth()
  const { status, reload } = useStatus()
  const navigate = useNavigate()
  const location = useLocation()
  const [searchParams] = useSearchParams()
  const from = (location.state as { from?: { pathname?: string; search?: string; hash?: string } } | null)?.from
  const referralCode = searchParams.get('aff')?.trim()
  const emailInput = useRef<HTMLInputElement>(null)
  const [form, setForm] = useState({ username: '', password: '', confirm: '', email: '', code: '' })
  const [pending, setPending] = useState<'register' | 'email' | null>(null)
  const [validationError, setValidationError] = useState<string | null>(null)
  const [turnstileToken, setTurnstileToken] = useState<{ widgetKey: string; value: string } | null>(null)
  const [challengeAttempt, setChallengeAttempt] = useState(0)
  const resend = useResendCountdown()

  useEffect(() => {
    if (!referralCode) return
    try {
      localStorage.setItem('aff', referralCode)
    } catch {
      // 当前页面仍可直接使用链接中的邀请码。
    }
  }, [referralCode])

  if (user) return <Navigate to={DEFAULT_LANDING} replace />

  const needEmail = status?.email_verification === true
  const needsChallenge = status?.turnstile_check === true
  const siteKey = status?.turnstile_site_key?.trim() ?? ''
  const widgetKey = `${siteKey}:${challengeAttempt}`
  const token = needsChallenge && turnstileToken?.widgetKey === widgetKey ? turnstileToken.value : undefined
  const challengeRequired = needsChallenge && !token
  const loginState = from ? { from } : undefined
  const set = (key: keyof typeof form) => (value: string) => setForm((fields) => ({ ...fields, [key]: value }))

  function resetChallenge() {
    setTurnstileToken(null)
    setChallengeAttempt((value) => value + 1)
  }

  async function onSendCode() {
    if (!status || !needEmail || pending || resend.seconds || challengeRequired) return
    if (!form.email.trim() || !emailInput.current?.reportValidity()) return
    setPending('email')
    setValidationError(null)
    try {
      await sendEmailVerification(form.email.trim(), token)
      resend.start()
      toast.success(t('验证码已发送，请查收邮件'))
    } catch (err) {
      toast.danger(t(err instanceof ApiError ? err.message : '验证码发送失败，请稍后重试'))
      if (isTurnstileError(err)) await reload()
    } finally {
      resetChallenge()
      setPending(null)
    }
  }

  async function onSubmit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!status || pending || challengeRequired) return
    setValidationError(null)
    if (!form.username.trim()) {
      setValidationError('请输入用户名')
      return
    }
    if (form.password !== form.confirm) {
      setValidationError('两次输入的密码不一致')
      return
    }
    if (needEmail && !form.code.trim()) {
      setValidationError('请输入邮箱验证码')
      return
    }
    setPending('register')
    try {
      await registerWithChallenge({
        username: form.username.trim(),
        password: form.password,
        email: needEmail ? form.email.trim() : undefined,
        verification_code: needEmail ? form.code.trim() : undefined,
        aff_code: referralCode || savedReferralCode(),
      }, token)
      toast.success(t('注册成功，请登录'))
      void navigate('/login', { replace: true, state: loginState })
    } catch (err) {
      toast.danger(t(err instanceof ApiError ? err.message : '注册失败，请稍后重试'))
      if (isTurnstileError(err)) await reload()
    } finally {
      resetChallenge()
      setPending(null)
    }
  }

  return (
    <AuthLayout title={t('注册')} plain>
      <Form aria-label={t('注册')} className='@container flex flex-col gap-3' validationBehavior='native' onSubmit={onSubmit}>
        {validationError && <AuthMessage>{t(validationError)}</AuthMessage>}
        <TextField isRequired name='username' autoComplete='username' maxLength={12} value={form.username} onChange={set('username')}>
          <Label>{t('用户名')}</Label>
          <Input fullWidth className='min-h-11' placeholder={t('最多 12 个字符')} autoCapitalize='none' spellCheck={false} />
        </TextField>
        <PasswordField
          name='password'
          autoComplete='new-password'
          label={t('密码')}
          placeholder={t('8 到 20 个字符')}
          minLength={8}
          maxLength={20}
          value={form.password}
          onChange={set('password')}
        />
        <PasswordField
          name='confirm'
          autoComplete='new-password'
          label={t('确认密码')}
          placeholder={t('再次输入密码')}
          value={form.confirm}
          onChange={set('confirm')}
        />
        {needEmail && (
          <>
            <TextField isRequired name='email' type='email' autoComplete='email' value={form.email} onChange={set('email')}>
              <Label>{t('邮箱')}</Label>
              <Input ref={emailInput} fullWidth className='min-h-11' placeholder={t('用于接收验证码')} />
            </TextField>
            <div className='grid grid-cols-1 items-end gap-2 @xs:grid-cols-[minmax(0,1fr)_auto]'>
              <TextField isRequired name='code' autoComplete='one-time-code' className='min-w-0' value={form.code} onChange={set('code')}>
                <Label>{t('验证码')}</Label>
                <Input fullWidth className='min-h-11' placeholder={t('邮件中的验证码')} />
              </TextField>
              <PendingButton
                type='button'
                variant='outline'
                className='h-11 w-full @xs:h-14 @xs:w-auto'
                isPending={pending === 'email'}
                isDisabled={pending === 'register' || Boolean(resend.seconds) || !form.email.trim() || challengeRequired}
                onPress={() => void onSendCode()}
              >
                {pending !== 'email' && resend.seconds ? t('{{seconds}} 秒后重发', { seconds: resend.seconds }) : t('发送验证码')}
              </PendingButton>
            </div>
          </>
        )}
        {!status && <AuthStatusMessage />}
        {needsChallenge && (
          <TurnstileWidget
            key={widgetKey}
            siteKey={siteKey}
            onTokenChange={(value) => setTurnstileToken(value ? { widgetKey, value } : null)}
          />
        )}
        <PendingButton type='submit' variant='primary' fullWidth className='min-h-11' isPending={pending === 'register'} isDisabled={!status || pending === 'email' || challengeRequired}>
          {t('注册')}
        </PendingButton>
      </Form>
      <p className='text-center text-sm text-muted'>
        {t('已有账号？')}{' '}
        <Link to='/login' state={loginState} className='rounded-sm font-medium text-accent underline-offset-4 hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus'>
          {t('去登录')}
        </Link>
      </p>
    </AuthLayout>
  )
}

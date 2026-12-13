import { useEffect, useRef, useState, type SyntheticEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Form, Input, Label, Modal, TextField, toast } from '@heroui/react'
import { isTurnstileError, sendEmailVerification } from '../../../api/authFlows'
import { bindEmail } from '../../../api/profile'
import { PendingButton } from '../../../components/common/PendingButton'
import { useStatus } from '../../../contexts/status'
import type { SiteStatus } from '../../../types/api'
import { TurnstileWidget } from '../../auth/TurnstileWidget'
import { errorMessage, type PersonalActions } from './actions'
import { SettingsFeedback } from './SettingsFeedback'

interface BindingDialogProps {
  isBound: boolean
  actions: PersonalActions
}

const EMAIL_RETRY_SECONDS = 30

export function EmailBindingDialog({ isBound, actions, status, onBound }: BindingDialogProps & {
  status: SiteStatus | null
  onBound: (email: string) => void
}) {
  const { t } = useTranslation()
  const { reload } = useStatus()
  const [open, setOpen] = useState(false)
  const [email, setEmail] = useState('')
  const [code, setCode] = useState('')
  const [turnstileToken, setTurnstileToken] = useState<{ widgetKey: string; value: string } | null>(null)
  const [challengeAttempt, setChallengeAttempt] = useState(0)
  const [countdown, setCountdown] = useState(0)
  const [emailInvalid, setEmailInvalid] = useState(false)
  const emailInput = useRef<HTMLInputElement>(null)
  const sending = actions.pending === 'sendEmail'
  const binding = actions.pending === 'bindEmail'
  const busy = sending || binding
  const needsChallenge = status?.turnstile_check === true
  const siteKey = status?.turnstile_site_key?.trim() ?? ''
  const widgetKey = `${siteKey}:${challengeAttempt}`
  const token = needsChallenge && turnstileToken?.widgetKey === widgetKey ? turnstileToken.value : undefined
  const challengeRequired = needsChallenge && !token
  const address = email.trim()
  const title = isBound ? t('更换邮箱') : t('绑定邮箱')

  useEffect(() => {
    if (countdown === 0) return
    const timer = window.setTimeout(() => setCountdown((remaining) => remaining - 1), 1000)
    return () => window.clearTimeout(timer)
  }, [countdown])

  function resetChallenge() {
    setTurnstileToken(null)
    setChallengeAttempt((attempt) => attempt + 1)
  }

  function close() {
    setOpen(false)
    setEmail('')
    setCode('')
    resetChallenge()
    setEmailInvalid(false)
  }

  function changeOpen(next: boolean) {
    if (busy || (next && !status)) return
    if (next) setOpen(true)
    else close()
  }

  function validateEmail() {
    if (address && !emailInput.current?.validity.typeMismatch) return true
    setEmailInvalid(true)
    emailInput.current?.focus()
    return false
  }

  function sendCode() {
    if (!status || countdown || challengeRequired || !validateEmail()) return

    void actions.run('sendEmail', async () => {
      try {
        await sendEmailVerification(address, token)
        setCountdown(EMAIL_RETRY_SECONDS)
        setCode('')
        toast.success(t('验证码已发送，请查收邮件。'))
      } catch (err) {
        toast.danger(t(errorMessage(err, '无法发送验证码，请重试。')))
        if (isTurnstileError(err)) await reload()
      } finally {
        resetChallenge()
      }
    })
  }

  function submit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!status || !code.trim() || !validateEmail()) return

    void actions.run('bindEmail', async () => {
      try {
        await bindEmail(address, code.trim())
      } catch (err) {
        toast.danger(t(errorMessage(err, '无法绑定邮箱，请重试。')))
        return
      }
      onBound(address)
      close()
      toast.success(t('邮箱绑定成功。'))
    })
  }

  return (
    <Modal isOpen={open} onOpenChange={changeOpen}>
      <Button size='sm' variant='outline' isDisabled={!status || actions.pending !== null}>{title}</Button>
      <Modal.Backdrop isDismissable={!busy} isKeyboardDismissDisabled={busy}>
        <Modal.Container size='sm' scroll='inside'>
          <Modal.Dialog>
            <Modal.Header><Modal.Heading>{title}</Modal.Heading></Modal.Header>
            <Form className='flex min-h-0 flex-col' validationBehavior='aria' onSubmit={submit}>
              <Modal.Body className='flex flex-col gap-4'>
                <TextField
                  fullWidth isRequired isDisabled={busy} name='email' type='email' autoComplete='email'
                  value={email} onChange={(value) => {
                    if (value.trim() !== address) setCode('')
                    setEmail(value)
                    setEmailInvalid(false)
                  }}
                >
                  <Label>{t('新邮箱地址')}</Label>
                  <Input ref={emailInput} placeholder='name@example.com' />
                </TextField>
                {open && needsChallenge && (
                  <div className='max-w-full overflow-x-auto'>
                    <TurnstileWidget
                      key={widgetKey}
                      siteKey={siteKey}
                      onTokenChange={(value) => setTurnstileToken(value ? { widgetKey, value } : null)}
                    />
                  </div>
                )}
                <div className='flex flex-wrap items-end gap-2'>
                  <TextField
                    fullWidth isRequired isDisabled={busy} className='min-w-36 flex-1'
                    name='email-code' autoComplete='one-time-code' value={code} onChange={setCode}
                  >
                    <Label>{t('邮件验证码')}</Label>
                    <Input autoCapitalize='none' spellCheck={false} />
                  </TextField>
                  <PendingButton
                    type='button' variant='outline' isPending={sending}
                    isDisabled={binding || !address || countdown > 0 || (challengeRequired && !sending)}
                    onPress={sendCode}
                  >
                    {!sending && countdown > 0 ? t('{{seconds}} 秒后重发', { seconds: countdown }) : t('发送验证码')}
                  </PendingButton>
                </div>
                {emailInvalid && <SettingsFeedback feedback={{ status: 'danger', text: '请输入有效的邮箱地址。' }} />}
              </Modal.Body>
              <Modal.Footer className='shrink-0'>
                <Button slot='close' type='button' variant='tertiary' isDisabled={busy}>{t('取消')}</Button>
                <PendingButton type='submit' isDisabled={sending || !address || !code.trim()} isPending={binding}>
                  {t('确认绑定')}
                </PendingButton>
              </Modal.Footer>
            </Form>
          </Modal.Dialog>
        </Modal.Container>
      </Modal.Backdrop>
    </Modal>
  )
}

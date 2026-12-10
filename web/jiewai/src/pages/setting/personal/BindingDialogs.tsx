import { useEffect, useRef, useState, type SyntheticEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Description, Form, Input, Label, Modal, TextField, toast } from '@heroui/react'
import { sendEmailVerification } from '../../../api/authFlows'
import { bindEmail, bindWeChat } from '../../../api/profile'
import { PendingButton } from '../../../components/common/PendingButton'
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
  const [open, setOpen] = useState(false)
  const [email, setEmail] = useState('')
  const [code, setCode] = useState('')
  const [token, setToken] = useState<string | null>(null)
  const [challenge, setChallenge] = useState(0)
  const [countdown, setCountdown] = useState(0)
  const [emailInvalid, setEmailInvalid] = useState(false)
  const emailInput = useRef<HTMLInputElement>(null)
  const sending = actions.pending === 'sendEmail'
  const binding = actions.pending === 'bindEmail'
  const busy = sending || binding
  const needsChallenge = Boolean(status?.turnstile_check)
  const siteKey = status?.turnstile_site_key?.trim()
  const address = email.trim()
  const title = isBound ? t('更换邮箱') : t('绑定邮箱')

  useEffect(() => {
    if (countdown === 0) return
    const timer = window.setTimeout(() => setCountdown((remaining) => remaining - 1), 1000)
    return () => window.clearTimeout(timer)
  }, [countdown])

  function close() {
    setOpen(false)
    setEmail('')
    setCode('')
    setToken(null)
    setChallenge((attempt) => attempt + 1)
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
    if (!status || countdown || (needsChallenge && !token) || !validateEmail()) return

    void actions.run('sendEmail', async () => {
      try {
        await sendEmailVerification(address, needsChallenge ? token ?? undefined : undefined)
        setCountdown(EMAIL_RETRY_SECONDS)
        setCode('')
        toast.success(t('验证码已发送，请查收邮件。'))
      } catch (err) {
        toast.danger(t(errorMessage(err, '无法发送验证码，请重试。')))
      } finally {
        if (needsChallenge) {
          setToken(null)
          setChallenge((attempt) => attempt + 1)
        }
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
                {needsChallenge && (siteKey ? (
                  <div className='max-w-full overflow-x-auto'>
                    <TurnstileWidget key={challenge} siteKey={siteKey} onTokenChange={setToken} />
                  </div>
                ) : (
                  <SettingsFeedback feedback={{ status: 'danger', text: '站点尚未配置 Turnstile 站点密钥，无法发送验证码。' }} />
                ))}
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
                    isDisabled={binding || !address || countdown > 0 || (needsChallenge && !token && !sending)}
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

export function WeChatBindingDialog({ isBound, actions, qrCode, onBound }: BindingDialogProps & {
  qrCode: string
  onBound: () => Promise<void>
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [code, setCode] = useState('')
  const binding = actions.pending === 'wechat'
  const title = isBound ? t('更换微信') : t('绑定微信')

  function close() {
    setOpen(false)
    setCode('')
  }

  function changeOpen(next: boolean) {
    if (binding) return
    if (next) setOpen(true)
    else close()
  }

  function submit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!code.trim()) return

    void actions.run('wechat', async () => {
      try {
        await bindWeChat(code.trim())
      } catch (err) {
        toast.danger(t(errorMessage(err, '无法绑定微信，请重试。')))
        return
      }
      close()
      await onBound()
    })
  }

  return (
    <Modal isOpen={open} onOpenChange={changeOpen}>
      <Button size='sm' variant='outline' isDisabled={actions.pending !== null}>{title}</Button>
      <Modal.Backdrop isDismissable={!binding} isKeyboardDismissDisabled={binding}>
        <Modal.Container size='sm' scroll='inside'>
          <Modal.Dialog>
            <Modal.Header><Modal.Heading>{title}</Modal.Heading></Modal.Header>
            <Form className='flex min-h-0 flex-col' validationBehavior='aria' onSubmit={submit}>
              <Modal.Body className='flex flex-col gap-4'>
                {qrCode && (
                  <img src={qrCode} alt={t('微信公众号二维码')} className='mx-auto size-36 max-w-full rounded-xl object-contain' />
                )}
                <TextField
                  fullWidth isRequired isDisabled={binding} name='wechat-code' autoComplete='one-time-code'
                  value={code} onChange={setCode}
                >
                  <Label>{t('微信验证码')}</Label>
                  <Input autoCapitalize='none' spellCheck={false} />
                  <Description>
                    {qrCode ? t('使用微信扫码关注公众号，发送「验证码」获取验证码。') : t('向站点的微信公众号发送「验证码」获取验证码。')}
                  </Description>
                </TextField>
              </Modal.Body>
              <Modal.Footer className='shrink-0'>
                <Button slot='close' type='button' variant='tertiary' isDisabled={binding}>{t('取消')}</Button>
                <PendingButton type='submit' isDisabled={!code.trim()} isPending={binding}>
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

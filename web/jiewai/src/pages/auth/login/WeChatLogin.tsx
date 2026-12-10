import { useState, type SyntheticEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Form, Input, Label, Modal, TextField, toast } from '@heroui/react'
import { Icon } from '@iconify/react/offline'
import { loginWithWeChat } from '../../../api/authFlows'
import { ApiError } from '../../../api/client'
import { PendingButton } from '../../../components/common/PendingButton'
import { useAuth } from '../../../contexts/auth'
import { AuthMessage } from '../AuthMessage'
import { wechatIcon } from './providerIcons'

export function WeChatLogin({ qrCode, isDisabled }: { qrCode: string; isDisabled: boolean }) {
  const { t } = useTranslation()
  const { refresh } = useAuth()
  const [open, setOpen] = useState(false)
  const [code, setCode] = useState('')
  const [pending, setPending] = useState(false)
  const [verified, setVerified] = useState(false)

  function onOpenChange(next: boolean) {
    setOpen(next)
    if (!next) {
      setCode('')
      setVerified(false)
    }
  }

  async function onSubmit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending || !code.trim()) return
    setPending(true)
    setVerified(false)
    try {
      await loginWithWeChat(code.trim())
      await refresh()
      setCode('')
      setVerified(true)
    } catch (err) {
      toast.danger(t(err instanceof ApiError ? err.message : '无法登录，请稍后重试'))
    } finally {
      setPending(false)
    }
  }

  return (
    <>
      <Button variant='outline' aria-label={t('微信登录')} isDisabled={isDisabled} onPress={() => setOpen(true)}>
        <Icon icon={wechatIcon} aria-hidden className='size-4 shrink-0' />
        {t('微信')}
      </Button>
      <Modal.Backdrop isOpen={open} onOpenChange={onOpenChange} isDismissable={!pending} isKeyboardDismissDisabled={pending}>
        <Modal.Container size='sm'>
          <Modal.Dialog>
            <Modal.CloseTrigger aria-label={t('关闭微信登录')} isDisabled={pending} />
            <Modal.Header>
              <Modal.Heading>{t('微信扫码登录')}</Modal.Heading>
            </Modal.Header>
            <Modal.Body>
              <Form className='flex flex-col gap-4' onSubmit={onSubmit}>
                {qrCode ? <img src={qrCode} alt={t('微信公众号二维码')} referrerPolicy='no-referrer' className='mx-auto size-44 rounded-lg object-contain' /> : null}
                <p className='text-sm text-muted'>{t('微信扫码关注公众号，发送「验证码」获取登录验证码。验证码在三分钟内有效。')}</p>
                {!qrCode ? <AuthMessage status='warning'>{t('站点尚未配置微信公众号二维码')}</AuthMessage> : null}
                {verified ? <AuthMessage>{t('无法读取登录状态，请重新获取微信验证码后登录')}</AuthMessage> : null}
                <TextField isRequired name='wechat_code' autoComplete='one-time-code' value={code} onChange={setCode}>
                  <Label>{t('微信验证码')}</Label>
                  <Input fullWidth />
                </TextField>
                <PendingButton type='submit' fullWidth isPending={pending} isDisabled={!code.trim()}>{t('登录')}</PendingButton>
              </Form>
            </Modal.Body>
          </Modal.Dialog>
        </Modal.Container>
      </Modal.Backdrop>
    </>
  )
}

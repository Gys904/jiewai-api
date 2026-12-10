import type { ReactNode } from 'react'
import { Alert, AlertDialog, Button } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { PendingButton } from '../../components/common/PendingButton'

export function AdminNotice({ status, children }: {
  status: 'success' | 'danger' | 'warning'
  children: ReactNode
}) {
  return (
    <Alert status={status} role={status === 'success' ? 'status' : 'alert'}>
      <Alert.Indicator />
      <Alert.Content className='min-w-0'><Alert.Description className='wrap-anywhere'>{children}</Alert.Description></Alert.Content>
    </Alert>
  )
}

export function AdminConfirm({ title, description, action, danger, pending, error, onClose, onConfirm }: {
  title: string
  description: string
  action: string
  danger: boolean
  pending: boolean
  error?: string
  onClose: () => void
  onConfirm: () => void
}) {
  const { t } = useTranslation()
  return (
    <AlertDialog.Backdrop isOpen isKeyboardDismissDisabled={pending} onOpenChange={(open) => { if (!open) onClose() }}>
      <AlertDialog.Container size='sm'>
        <AlertDialog.Dialog>
          <AlertDialog.CloseTrigger aria-label={t('关闭确认窗口')} isDisabled={pending} />
          <AlertDialog.Header>
            <AlertDialog.Icon status={danger ? 'danger' : 'warning'} />
            <AlertDialog.Heading>{title}</AlertDialog.Heading>
          </AlertDialog.Header>
          <AlertDialog.Body>
            <p className='wrap-anywhere'>{description}</p>
            {error && <p role='alert' className='mt-2 wrap-anywhere text-sm text-danger'>{error}</p>}
          </AlertDialog.Body>
          <AlertDialog.Footer>
            <Button variant='tertiary' isDisabled={pending} onPress={onClose}>{t('取消')}</Button>
            <PendingButton variant={danger ? 'danger' : 'primary'} isPending={pending} onPress={onConfirm}>{action}</PendingButton>
          </AlertDialog.Footer>
        </AlertDialog.Dialog>
      </AlertDialog.Container>
    </AlertDialog.Backdrop>
  )
}

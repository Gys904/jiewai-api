import { useRef, useState, type SyntheticEvent } from 'react'
import { Button, Description, Dropdown, FieldError, Form, Input, Label, Modal, TextField, toast } from '@heroui/react'
import { Ellipsis } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useNavigate } from 'react-router'
import {
  creditAdminUser, manageAdminUser, USER_ROLE_COMMON, USER_STATUS_ENABLED,
  type AdminUser, type AdminUserAction,
} from '../../api/adminUsers'
import { PendingButton } from '../../components/common/PendingButton'
import { ROLE_ADMIN, ROLE_ROOT } from '../../constants/roles'
import { useStatus } from '../../contexts/status'
import { amountText, formatAmount, parseAmount } from '../../lib/amount'
import { ADMIN_USER_PATH } from '../../routes/consolePaths'
import { AdminConfirm } from './AdminControls'

export type UserAction = AdminUserAction | 'credit'
export type UserActionMessage = { key: string; username?: string; value?: string }

const ACTION_COPY = {
  promote: { label: '提升为管理员', confirm: '确定将用户「{{value}}」提升为管理员吗？', success: '已提升为管理员。' },
  demote: { label: '降为普通用户', confirm: '确定将用户「{{value}}」降为普通用户吗？', success: '已降为普通用户。' },
  disable: { label: '禁用', confirm: '确定禁用用户「{{value}}」吗？', success: '用户已禁用。' },
  enable: { label: '启用', confirm: '确定启用用户「{{value}}」吗？', success: '用户已启用。' },
  delete: { label: '删除', confirm: '确定删除用户「{{value}}」吗？', success: '用户已删除。' },
} as const

export function UserRowActions({ user, actorRole, isDisabled, onAction }: {
  user: AdminUser
  actorRole: number
  isDisabled: boolean
  onAction: (action: UserAction) => void
}) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  if (actorRole < ROLE_ADMIN) return null

  const canEdit = actorRole === ROLE_ROOT || actorRole > user.role
  const actions: UserAction[] = ['credit']
  if (canEdit && user.role !== ROLE_ROOT && user.username) {
    if (actorRole === ROLE_ROOT && user.role < ROLE_ADMIN) actions.push('promote')
    if (user.role !== USER_ROLE_COMMON) actions.push('demote')
    actions.push(user.status === USER_STATUS_ENABLED ? 'disable' : 'enable', 'delete')
  }

  return (
    <Dropdown>
      <Button isIconOnly size='sm' variant='tertiary' aria-label={t('管理用户 {{value}}', { value: user.username })} isDisabled={isDisabled}>
        <Ellipsis aria-hidden className='size-4' />
      </Button>
      <Dropdown.Popover placement='bottom end'>
        <Dropdown.Menu aria-label={t('用户 {{value}} 的操作', { value: user.username })}>
          {canEdit && (
            <Dropdown.Item id='edit' onAction={() => { void navigate(`${ADMIN_USER_PATH}/edit/${user.id}`, { state: { fromUserList: true } }) }}>
              <Label>{t('编辑')}</Label>
            </Dropdown.Item>
          )}
          {actions.map((action) => (
            <Dropdown.Item
              key={action}
              id={action}
              variant={action === 'delete' ? 'danger' : 'default'}
              onAction={() => onAction(action)}
            >
              <Label>{action === 'credit' ? t('充值') : t(ACTION_COPY[action].label)}</Label>
            </Dropdown.Item>
          ))}
        </Dropdown.Menu>
      </Dropdown.Popover>
    </Dropdown>
  )
}

export function UserActionDialog({ user, action, onClose, onDone }: {
  user: AdminUser
  action: UserAction
  onClose: () => void
  onDone: (message: UserActionMessage) => void
}) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const [amount, setAmount] = useState('')
  const [remark, setRemark] = useState('')
  const [pending, setPending] = useState(false)
  const inFlight = useRef(false)
  const atoms = parseAmount(amount)
  const amountError = atoms === undefined || atoms <= 0n ? t('请输入大于 0 的金额（最多 8 位小数）。') : null
  const unit = status?.display_currency

  const close = () => {
    if (!inFlight.current) onClose()
  }

  const execute = async (operation: () => Promise<unknown>, success: UserActionMessage) => {
    if (inFlight.current) return
    inFlight.current = true
    setPending(true)
    try {
      await operation()
      onDone(success)
    } catch (reason) {
      toast.danger(reason instanceof Error && reason.message ? reason.message : t('操作失败。'))
    } finally {
      inFlight.current = false
      setPending(false)
    }
  }

  if (action === 'credit') {
    const submit = (event: SyntheticEvent<HTMLFormElement>) => {
      event.preventDefault()
      if (!amountError && atoms !== undefined) {
        const value = amountText(atoms)
        void execute(() => creditAdminUser(user.id, value, remark), {
          key: '已为「{{username}}」充值 {{value}}', username: user.username, value: formatAmount(value, unit),
        })
      }
    }

    return (
      <Modal.Backdrop isOpen isDismissable={!pending} isKeyboardDismissDisabled={pending} onOpenChange={(open) => { if (!open) close() }}>
        <Modal.Container size='sm'>
          <Modal.Dialog>
            <Modal.CloseTrigger aria-label={t('关闭充值窗口')} isDisabled={pending} />
            <Form onSubmit={submit}>
              <Modal.Header><Modal.Heading>{t('为「{{value}}」充值', { value: user.username })}</Modal.Heading></Modal.Header>
              <Modal.Body className='flex flex-col gap-4'>
                <TextField isRequired isDisabled={pending} name='amount' value={amount} onChange={setAmount} validate={() => amountError}>
                  <Label>{unit ? t('{{label}}（{{unit}}）', { label: t('充值金额'), unit }) : t('充值金额')}</Label>
                  <Input fullWidth inputMode='decimal' />
                  <FieldError />
                </TextField>
                <TextField isDisabled={pending} name='remark' value={remark} onChange={setRemark}>
                  <Label>{t('备注')}</Label>
                  <Input fullWidth />
                  <Description>{t('可留空。备注会显示在充值日志中。')}</Description>
                </TextField>
              </Modal.Body>
              <Modal.Footer>
                <Button type='button' variant='tertiary' isDisabled={pending} onPress={close}>{t('取消')}</Button>
                <PendingButton type='submit' isPending={pending}>{t('确认充值')}</PendingButton>
              </Modal.Footer>
            </Form>
          </Modal.Dialog>
        </Modal.Container>
      </Modal.Backdrop>
    )
  }

  const copy = ACTION_COPY[action]
  return (
    <AdminConfirm
      title={t(copy.label)}
      description={t(copy.confirm, { value: user.username })}
      action={t('确认')}
      danger={action === 'delete'}
      pending={pending}
      onClose={close}
      onConfirm={() => void execute(() => manageAdminUser(user.username, action), { key: copy.success })}
    />
  )
}

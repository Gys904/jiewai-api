import { useEffect, useRef, useState, type ReactNode, type SyntheticEvent } from 'react'
import { Button, ComboBox, Description, FieldError, Form, Input, Label, ListBox, Modal, TextField, toast } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { useLocation, useNavigate, useOutletContext, useParams } from 'react-router'
import { createAdminUser, getAdminUser, updateAdminUser, USER_STATUS_DELETED, type AdminUser } from '../../api/adminUsers'
import { listGroups } from '../../api/groups'
import { PendingButton } from '../../components/common/PendingButton'
import { useStatus } from '../../contexts/status'
import { amountText, parseAmount } from '../../lib/amount'
import { ADMIN_USER_PATH } from '../../routes/consolePaths'
import { AdminNotice } from './AdminControls'
import { parseRecordId } from './adminFields'

const utf8 = new TextEncoder()

interface UserDraft {
  username: string
  displayName: string
  password: string
  group: string
  balance: string
}

function makeDraft(user?: AdminUser | null): UserDraft {
  return {
    username: user?.username ?? '',
    displayName: user?.display_name ?? '',
    password: '',
    group: user?.group ?? '',
    balance: user?.balance ?? '',
  }
}

function UserFormDialog({ title, children, pending = false, onClose }: {
  title: string
  children: ReactNode
  pending?: boolean
  onClose: () => void
}) {
  const { t } = useTranslation()
  return (
    <Modal.Backdrop isOpen isDismissable={!pending} isKeyboardDismissDisabled={pending} onOpenChange={(open) => { if (!open) onClose() }}>
      <Modal.Container size='lg' scroll='inside'>
        <Modal.Dialog>
          <Modal.CloseTrigger aria-label={t('关闭')} isDisabled={pending} />
          <Modal.Header className='shrink-0'><Modal.Heading>{title}</Modal.Heading></Modal.Header>
          {children}
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

function UserGroupField({ value, original, disabled, onChange }: {
  value: string
  original: string | null
  disabled: boolean
  onChange: (group: string) => void
}) {
  const { t, i18n } = useTranslation()
  const [groups, setGroups] = useState<string[] | null>()
  const hasOriginal = original !== null

  useEffect(() => {
    if (!hasOriginal) return
    const controller = new AbortController()
    listGroups(controller.signal).then((result) => {
      if (!controller.signal.aborted) setGroups(result ?? [])
    }).catch(() => {
      if (!controller.signal.aborted) setGroups(null)
    })
    return () => controller.abort()
  }, [hasOriginal])

  const options = [...new Set([...(groups ?? []), original ?? ''].filter(Boolean))].sort((a, b) => a.localeCompare(b, i18n.language))

  return (
    <ComboBox
      fullWidth
      name='group'
      allowsCustomValue
      allowsEmptyCollection
      isDisabled={disabled}
      inputValue={value}
      onInputChange={onChange}
      onChange={(group) => { if (typeof group === 'string') onChange(group) }}
      validate={({ inputValue }) => inputValue !== original && [...inputValue].length > 32 ? t('分组名称不能超过 32 个字符。') : null}
    >
      <Label>{t('分组')}</Label>
      <ComboBox.InputGroup>
        <Input placeholder={t('选择或输入分组')} autoComplete='off' />
        <ComboBox.Trigger aria-label={t('展开分组选项')} />
      </ComboBox.InputGroup>
      <Description>{groups === null ? t('分组列表加载失败，仍可手动输入。') : t('可选择已有分组或输入分组名称。')}{' '}{t('留空保留原分组。')}</Description>
      <FieldError />
      <ComboBox.Popover>
        <ListBox className='max-h-56' renderEmptyState={() => groups === undefined ? (
          <div aria-hidden className='min-h-9' />
        ) : <p className='p-2 text-sm text-muted'>{t('没有匹配的分组')}</p>}>
          {options.map((group) => (
            <ListBox.Item key={group} id={group} textValue={group}>
              {group}
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
        </ListBox>
      </ComboBox.Popover>
    </ComboBox>
  )
}

function UserEditor({ target, onClose }: { target: AdminUser | null | undefined; onClose: () => void }) {
  const { t } = useTranslation()
  const refreshUsers = useOutletContext<() => void>()
  const { status } = useStatus()
  const [savedUser, setSavedUser] = useState<AdminUser>()
  const [editedDraft, setDraft] = useState<UserDraft>()
  const [pending, setPending] = useState(false)
  const inFlight = useRef(false)
  const isCreate = target === undefined
  const isLoading = target === null
  const original = savedUser ?? target
  const draft = editedDraft ?? makeDraft(original)
  const disabled = isLoading || pending
  const { username, displayName, password, group, balance: balanceDraft } = draft
  const atoms = parseAmount(balanceDraft)
  const unit = status?.display_currency
  const usernameChanged = username !== original?.username
  const displayNameChanged = !!displayName && displayName !== original?.display_name
  const groupChanged = !!group && group !== original?.group
  const balanceChanged = !!original && balanceDraft.trim() !== '' && (atoms === undefined || atoms !== parseAmount(original.balance))
  const hasEdits = usernameChanged || displayNameChanged || !!password || groupChanged || balanceChanged

  const usernameError = isLoading ? null : !username ? t('请输入用户名。')
    : usernameChanged && [...username].length > 12 ? t('用户名不能超过 12 个字符。') : null
  const displayNameError = displayNameChanged && [...displayName].length > 20 ? t('显示名称不能超过 20 个字符。') : null
  const passwordLength = [...password].length
  const passwordError = !isCreate && !password ? null
    : passwordLength < 8 || passwordLength > 20 ? t('密码长度必须为 8 至 20 个字符。')
      : utf8.encode(password).length > 72 ? t('密码不能超过 72 个 UTF-8 字节。')
        : original && password === '$I_LOVE_U' ? t('此密码无法通过管理接口设置，请使用其他密码。') : null
  const groupError = groupChanged && [...group].length > 32
  const balanceError = balanceChanged && atoms === undefined ? t('请输入有效的金额（最多 8 位小数）。') : null

  const change = (field: keyof UserDraft, value: string) => {
    if (!isLoading) setDraft((current) => ({ ...(current ?? makeDraft(original)), [field]: value }))
  }

  const close = () => {
    if (!inFlight.current) onClose()
  }

  const submit = async (event: SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (isLoading || inFlight.current || !hasEdits || usernameError || displayNameError || passwordError || groupError || balanceError) return
    inFlight.current = true
    setPending(true)
    try {
      if (original) {
        // 只提交修改的字段，避免覆盖同时发生的余额扣减和其他资料变更。
        const balance = balanceChanged && atoms !== undefined ? amountText(atoms) : undefined
        await updateAdminUser({
          id: original.id,
          username: usernameChanged ? username : undefined,
          display_name: displayNameChanged ? displayName : undefined,
          password: password || undefined,
          group: groupChanged ? group : undefined,
          balance,
        })
        const saved = {
          ...original,
          username,
          display_name: displayName || original.display_name,
          group: group || original.group,
          balance: balance ?? original.balance,
        }
        setSavedUser(saved)
      } else {
        await createAdminUser({ username, display_name: displayName, password })
      }
      setDraft(undefined)
      toast.success(t(original ? '用户信息已保存。' : '用户已创建。'))
      refreshUsers()
    } catch (error) {
      toast.danger(error instanceof Error && error.message ? error.message : t('保存用户失败。'))
    } finally {
      inFlight.current = false
      setPending(false)
    }
  }

  const bindings = [
    { label: '邮箱', value: original?.email },
    { label: 'GitHub 账户', value: original?.github_id },
    { label: '微信账户', value: original?.wechat_id },
    ...(original?.lark_id ? [{ label: '飞书账户', value: original.lark_id }] : []),
    ...(original?.oidc_id ? [{ label: 'OIDC 账户', value: original.oidc_id }] : []),
  ]

  return (
    <UserFormDialog title={isCreate ? t('新建用户') : t('编辑用户')} pending={pending} onClose={close}>
      <Form aria-busy={isLoading} className='mt-2 flex min-h-0 flex-col' onSubmit={submit}>
        <Modal.Body className='flex flex-col gap-4'>
          <TextField isRequired isDisabled={disabled} name='username' value={username} onChange={(input) => change('username', input)} validate={() => usernameError}>
            <Label>{t('用户名')}</Label>
            <Input fullWidth autoComplete='off' />
            <FieldError />
          </TextField>
          <TextField isDisabled={disabled} name='display_name' value={displayName} onChange={(input) => change('displayName', input)} validate={() => displayNameError}>
            <Label>{t('显示名称')}</Label>
            <Input fullWidth autoComplete='off' />
            <Description>{isCreate ? t('留空时使用用户名。') : t('留空保留原显示名称。')}</Description>
            <FieldError />
          </TextField>
          <TextField isRequired={isCreate} isDisabled={disabled} name='password' type='password' value={password} onChange={(input) => change('password', input)} validate={() => passwordError}>
            <Label>{isCreate ? t('密码') : t('新密码')}</Label>
            <Input fullWidth autoComplete='new-password' />
            <Description>{isCreate ? t('8 至 20 个字符。') : t('留空保留原密码。新密码为 8 至 20 个字符。')}</Description>
            <FieldError />
          </TextField>
          {!isCreate && (
            <>
              <UserGroupField value={group} original={original ? original.group ?? '' : null} disabled={disabled} onChange={(input) => change('group', input)} />
              <TextField isDisabled={disabled} name='balance' value={balanceDraft} onChange={(input) => change('balance', input)} validate={() => balanceError}>
                <Label>{unit ? t('{{label}}（{{unit}}）', { label: t('余额'), unit }) : t('余额')}</Label>
                <Input fullWidth />
                <Description>{t('留空保留当前余额。')}</Description>
                <FieldError />
              </TextField>
              <dl className='grid grid-cols-1 gap-3 border-t border-border pt-4 text-sm text-foreground sm:grid-cols-3'>
                {bindings.map(({ label, value }) => (
                  <div key={label} className='min-w-0'>
                    <dt className='text-muted'>{t(label)}</dt>
                    <dd className='min-h-5 wrap-anywhere'>{isLoading ? undefined : value || t('未绑定')}</dd>
                  </div>
                ))}
              </dl>
            </>
          )}
        </Modal.Body>
        <Modal.Footer className='shrink-0'>
          <Button type='button' variant='tertiary' isDisabled={pending} onPress={close}>{t('关闭')}</Button>
          <PendingButton type='submit' isDisabled={!isCreate && (isLoading || !hasEdits)} isPending={pending}>{isCreate ? t('创建用户') : t('保存')}</PendingButton>
        </Modal.Footer>
      </Form>
    </UserFormDialog>
  )
}

function UserFormError({ message, onClose, onRetry }: { message: string; onClose: () => void; onRetry?: () => void }) {
  const { t } = useTranslation()
  return (
    <UserFormDialog title={t('编辑用户')} onClose={onClose}>
      <Modal.Body><AdminNotice status='danger'>{message}</AdminNotice></Modal.Body>
      <Modal.Footer className='shrink-0'>
        <Button variant='tertiary' onPress={onClose}>{t('关闭')}</Button>
        {onRetry && <Button variant='outline' onPress={onRetry}>{t('重试')}</Button>}
      </Modal.Footer>
    </UserFormDialog>
  )
}

function LoadUserEditor({ id, onClose }: { id: number; onClose: () => void }) {
  const { t } = useTranslation()
  const [target, setTarget] = useState<AdminUser>()
  const [failure, setFailure] = useState<{ deleted?: boolean; detail?: string }>()
  const [retry, setRetry] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    getAdminUser(id, controller.signal).then((user) => {
      if (controller.signal.aborted) return
      if (user?.id !== id) setFailure({})
      else if (user.status === USER_STATUS_DELETED) setFailure({ deleted: true })
      else setTarget(user)
    }).catch((reason: unknown) => {
      if (!controller.signal.aborted) setFailure({ detail: reason instanceof Error ? reason.message : undefined })
    })
    return () => controller.abort()
  }, [id, retry])

  if (!failure) return <UserEditor target={target ?? null} onClose={onClose} />

  return (
    <UserFormError
      message={failure.deleted ? t('该用户已删除。') : failure.detail || t('加载用户详情失败。')}
      onClose={onClose}
      onRetry={() => {
        setFailure(undefined)
        setRetry((attempt) => attempt + 1)
      }}
    />
  )
}

export function UserDialog() {
  const { t } = useTranslation()
  const { id } = useParams()
  const { state } = useLocation()
  const navigate = useNavigate()
  const close = () => {
    if (state?.fromUserList === true) void navigate(-1)
    else void navigate(ADMIN_USER_PATH, { replace: true })
  }

  if (id === undefined) return <UserEditor target={undefined} onClose={close} />
  const userId = parseRecordId(id)
  if (userId === undefined) return <UserFormError message={t('用户 ID 无效。')} onClose={close} />
  return <LoadUserEditor key={userId} id={userId} onClose={close} />
}

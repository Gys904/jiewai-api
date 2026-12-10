import { useEffect, useRef, useState, type SyntheticEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Card, Description, FieldError, Form, Input, Label, TextField, toast } from '@heroui/react'
import { updateProfile, type ProfileChanges } from '../../../api/profile'
import { PendingButton } from '../../../components/common/PendingButton'
import type { User } from '../../../types/api'
import { errorMessage, type PersonalActions } from './actions'
import { SettingsFeedback } from './SettingsFeedback'

const USERNAME_LIMIT = 12
const DISPLAY_NAME_LIMIT = 20
const PASSWORD_MIN = 8
const PASSWORD_MAX = 20
// UpdateSelf treats this exact value as a request to keep the current password.
const UNCHANGED_PASSWORD = '$I_LOVE_U'

export function ProfileCard({ profile, actions, onSaved }: {
  profile: User | null
  actions: PersonalActions
  onSaved: (changes: ProfileChanges) => Promise<void>
}) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState<ProfileChanges>({})
  const username = profile ? draft.username ?? profile.username : ''
  const displayName = profile ? draft.display_name ?? profile.display_name : ''
  const usernameEdited = profile !== null && username !== profile.username
  const displayNameEdited = profile !== null && displayName !== profile.display_name
  const nextUsername = usernameEdited ? username.trim() : username
  const nextDisplayName = displayNameEdited ? displayName.trim() : displayName
  const usernameError = usernameEdited && (!nextUsername || [...nextUsername].length > USERNAME_LIMIT)
    ? t('请输入 1 至 {{maximum}} 个字符。', { maximum: USERNAME_LIMIT }) : ''
  const displayNameError = displayNameEdited && (!nextDisplayName || [...nextDisplayName].length > DISPLAY_NAME_LIMIT)
    ? t('请输入 1 至 {{maximum}} 个字符。', { maximum: DISPLAY_NAME_LIMIT }) : ''
  const canSave = profile !== null && !usernameError && !displayNameError && (
    nextUsername !== profile.username || nextDisplayName !== profile.display_name
  )
  const saving = actions.pending === 'profile'
  const fieldsDisabled = !profile || saving

  function submit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!profile || !canSave) return
    const changes: ProfileChanges = {}
    if (nextUsername !== profile.username) changes.username = nextUsername
    if (nextDisplayName !== profile.display_name) changes.display_name = nextDisplayName

    void actions.run('profile', async () => {
      try {
        await updateProfile(changes)
      } catch (err) {
        toast.danger(t(errorMessage(err, '无法保存个人资料，请重试。')))
        return
      }
      await onSaved(changes)
      setDraft({})
      toast.success(t('个人资料已保存。'))
    })
  }

  return (
    <Card className='@container min-w-0 gap-4 self-stretch rounded-2xl border border-border sm:p-5'>
      <Card.Header className='gap-1'>
        <Card.Title className='text-base font-semibold'>{t('基本资料')}</Card.Title>
        <Card.Description>{t('设置登录时使用的用户名和对外显示的名称。')}</Card.Description>
      </Card.Header>
      <Card.Content>
        <Form className='flex flex-1 flex-col gap-4' validationBehavior='aria' onSubmit={submit}>
          <div className='grid gap-3 @md:grid-cols-2'>
            <TextField
              fullWidth isRequired isDisabled={fieldsDisabled} isInvalid={Boolean(usernameError)}
              name='username' value={username} autoComplete='username'
              onChange={(value) => setDraft((current) => ({ ...current, username: value }))}
            >
              <Label>{t('用户名')}</Label>
              <Input />
              <FieldError>{usernameError}</FieldError>
            </TextField>
            <TextField
              fullWidth isDisabled={fieldsDisabled} isInvalid={Boolean(displayNameError)}
              name='display_name' value={displayName} autoComplete='nickname'
              onChange={(value) => setDraft((current) => ({ ...current, display_name: value }))}
            >
              <Label>{t('显示名称')}</Label>
              <Input />
              <FieldError>{displayNameError}</FieldError>
            </TextField>
          </div>
          <Card.Footer className='mt-auto flex-wrap justify-end gap-2 border-t border-separator pt-3'>
            <Button
              type='button' size='sm' variant='tertiary'
              isDisabled={saving || !(usernameEdited || displayNameEdited)}
              onPress={() => setDraft({})}
            >
              {t('撤销更改')}
            </Button>
            <PendingButton type='submit' size='sm' isPending={saving} isDisabled={!canSave || (actions.pending !== null && !saving)}>
              {t('保存资料')}
            </PendingButton>
          </Card.Footer>
        </Form>
      </Card.Content>
    </Card>
  )
}

export function PasswordCard({ actions, requirePasswordChange, isDisabled }: {
  actions: PersonalActions
  requirePasswordChange: boolean
  isDisabled: boolean
}) {
  const { t } = useTranslation()
  const [password, setPassword] = useState('')
  const [confirmation, setConfirmation] = useState('')
  const [changed, setChanged] = useState(false)
  const passwordInput = useRef<HTMLInputElement>(null)
  const passwordLength = [...password].length
  let passwordError = ''
  if (password === UNCHANGED_PASSWORD) passwordError = t('此密码由系统保留，请使用其他密码。')
  else if (password && (passwordLength < PASSWORD_MIN || passwordLength > PASSWORD_MAX)) {
    passwordError = t('密码长度须为 {{minimum}} 至 {{maximum}} 个字符。', { minimum: PASSWORD_MIN, maximum: PASSWORD_MAX })
  }
  const confirmationError = confirmation && confirmation !== password ? t('两次输入的密码不一致。') : ''
  const canSave = !isDisabled && Boolean(password && confirmation) && !passwordError && !confirmationError
  const saving = actions.pending === 'password'
  const showWarning = requirePasswordChange && !changed

  useEffect(() => {
    if (showWarning && !isDisabled) passwordInput.current?.focus()
  }, [showWarning, isDisabled])

  function submit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!canSave) return

    void actions.run('password', async () => {
      try {
        await updateProfile({ password })
        setPassword('')
        setConfirmation('')
        setChanged(true)
        toast.success(t('密码已更新。'))
      } catch (err) {
        toast.danger(t(errorMessage(err, '无法更新密码，请重试。')))
      }
    })
  }

  return (
    <Card className='@container min-w-0 gap-4 self-stretch rounded-2xl border border-border sm:p-5'>
      <Card.Header className='gap-1'>
        <Card.Title className='text-base font-semibold'>{t('修改密码')}</Card.Title>
        <Card.Description>{t('新密码将用于下次登录。')}</Card.Description>
      </Card.Header>
      <Card.Content>
        <Form className='flex flex-1 flex-col gap-4' validationBehavior='aria' onSubmit={submit}>
          {showWarning && <SettingsFeedback feedback={{ status: 'warning', text: '当前账号仍在使用初始密码，请设置新密码。' }} />}
          <div className='grid gap-3 @md:grid-cols-2'>
            <TextField
              fullWidth isRequired isDisabled={isDisabled || saving} isInvalid={Boolean(passwordError)}
              name='new-password' type='password' autoComplete='new-password' value={password}
              onChange={setPassword}
            >
              <Label>{t('新密码')}</Label>
              <Input ref={passwordInput} />
              {passwordError ? <FieldError>{passwordError}</FieldError> : (
                <Description>{t('{{minimum}} 至 {{maximum}} 个字符。', { minimum: PASSWORD_MIN, maximum: PASSWORD_MAX })}</Description>
              )}
            </TextField>
            <TextField
              fullWidth isRequired isDisabled={isDisabled || saving} isInvalid={Boolean(confirmationError)}
              name='confirm-password' type='password' autoComplete='new-password' value={confirmation}
              onChange={setConfirmation}
            >
              <Label>{t('确认新密码')}</Label>
              <Input />
              <FieldError>{confirmationError}</FieldError>
            </TextField>
          </div>
          <Card.Footer className='mt-auto justify-end border-t border-separator pt-3'>
            <PendingButton type='submit' size='sm' isPending={saving} isDisabled={!canSave || (actions.pending !== null && !saving)}>
              {t('更新密码')}
            </PendingButton>
          </Card.Footer>
        </Form>
      </Card.Content>
    </Card>
  )
}

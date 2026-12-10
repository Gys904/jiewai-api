import { useId, useState, type SyntheticEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { AlertDialog, Button, Card, Description, Form, Input, Label, TextField, toast } from '@heroui/react'
import { useNavigate } from 'react-router'
import { deleteSelf } from '../../../api/profile'
import { PendingButton } from '../../../components/common/PendingButton'
import { useAuth } from '../../../contexts/auth'
import { errorMessage, type PersonalActions } from './actions'

const ROOT_ROLE = 100

export function DeleteAccountCard({ username, role, actions }: {
  username?: string
  role?: number
  actions: PersonalActions
}) {
  const { t } = useTranslation()
  const { logout } = useAuth()
  const navigate = useNavigate()
  const warningId = useId()
  const [open, setOpen] = useState(false)
  const [confirmation, setConfirmation] = useState('')
  const deleting = actions.pending === 'delete'
  const isRoot = role === ROOT_ROLE
  const canOpen = role !== undefined && !isRoot && Boolean(username)
  const canDelete = canOpen && confirmation === username

  function changeOpen(next: boolean) {
    if (deleting || (next && !canOpen)) return
    setOpen(next)
    if (!next) setConfirmation('')
  }

  function submit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!canDelete) return

    void actions.run('delete', async () => {
      try {
        await deleteSelf()
      } catch (err) {
        toast.danger(t(errorMessage(err, '无法删除账号，请重试。')))
        return
      }

      try {
        await logout()
      } catch {
        // AuthProvider clears the local user even if clearing the server cookie fails.
      }
      void navigate('/login', { replace: true })
    })
  }

  return (
    <Card className='min-w-0 gap-4 rounded-2xl border border-danger/25 sm:flex-row sm:items-center sm:justify-between sm:p-5'>
      <Card.Header className='min-w-0 flex-1 gap-1'>
        <Card.Title className='text-base font-semibold'>{t('删除账号')}</Card.Title>
        <Card.Description className='min-h-5'>
          {role !== undefined && (isRoot ? t('超级管理员账号无法自行删除。') : t('删除后将无法登录或使用此账号的令牌。'))}
        </Card.Description>
      </Card.Header>
      <Card.Footer className='shrink-0'>
        <AlertDialog isOpen={open} onOpenChange={changeOpen}>
          <Button size='sm' variant='danger-soft' isDisabled={!canOpen || actions.pending !== null}>
            {t('删除账号')}
          </Button>
          <AlertDialog.Backdrop isKeyboardDismissDisabled={deleting}>
            <AlertDialog.Container size='sm'>
              <AlertDialog.Dialog aria-describedby={warningId}>
                <AlertDialog.Header>
                  <AlertDialog.Icon status='danger' />
                  <AlertDialog.Heading>{t('确认删除账号')}</AlertDialog.Heading>
                </AlertDialog.Header>
                <Form className='flex min-h-0 flex-col' validationBehavior='aria' onSubmit={submit}>
                  <AlertDialog.Body className='flex flex-col gap-3'>
                    <p id={warningId}>{t('删除后将退出登录。此操作无法撤销。')}</p>
                    <TextField
                      fullWidth isRequired isDisabled={deleting}
                      name='confirm-username' autoComplete='off' value={confirmation} onChange={setConfirmation}
                    >
                      <Label>{t('输入用户名以确认')}</Label>
                      <Input autoCapitalize='none' spellCheck={false} />
                      <Description className='wrap-anywhere whitespace-pre-wrap'>{t('请输入 {{name}}。', { name: username })}</Description>
                    </TextField>
                  </AlertDialog.Body>
                  <AlertDialog.Footer className='shrink-0'>
                    <Button slot='close' type='button' variant='tertiary' isDisabled={deleting}>{t('取消')}</Button>
                    <PendingButton type='submit' variant='danger' isDisabled={!canDelete} isPending={deleting}>
                      {t('确认删除')}
                    </PendingButton>
                  </AlertDialog.Footer>
                </Form>
              </AlertDialog.Dialog>
            </AlertDialog.Container>
          </AlertDialog.Backdrop>
        </AlertDialog>
      </Card.Footer>
    </Card>
  )
}

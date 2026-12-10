import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { AlertDialog, Button, Card, toast } from '@heroui/react'
import { Copy, Eye, EyeOff, Plus, Trash2 } from 'lucide-react'
import { Link } from 'react-router'
import { createSystemToken, deleteSystemToken, getInviteCode, listSystemTokens, type SystemToken } from '../../../api/profile'
import { PendingButton } from '../../../components/common/PendingButton'
import { formatTime } from '../../../lib/format'
import { QUOTA_LOG_PATH } from '../../../routes/consolePaths'
import { errorMessage, type PersonalActions } from './actions'

function useCopyFeedback() {
  const { t } = useTranslation()

  async function copy(value: string, label: string, isMasked = false) {
    const name = t(label)
    try {
      await navigator.clipboard.writeText(value)
      toast.success(t('{{name}}已复制。', { name }))
    } catch {
      toast.danger(isMasked
        ? t('无法复制令牌，请显示后手动复制。')
        : t('无法复制{{name}}。请选中内容后手动复制。', { name }))
    }
  }

  return copy
}

function InviteValue({ label, value, onCopy }: { label: string; value?: string; onCopy: (value: string) => void }) {
  const { t } = useTranslation()
  return (
    <div className='min-w-0 rounded-xl bg-surface-secondary p-3'>
      <dt className='text-xs font-medium text-muted'>{label}</dt>
      <dd className='mt-1 flex items-center gap-2'>
        <code className='min-w-0 flex-1 wrap-anywhere text-sm select-all'>{value}</code>
        <Button aria-label={t('复制{{name}}', { name: label })} size='sm' variant='outline' className='shrink-0' isDisabled={!value} onPress={() => { if (value) onCopy(value) }}>
          <Copy aria-hidden className='size-3.5' />{t('复制')}
        </Button>
      </dd>
    </div>
  )
}

export function InviteCard({ inviteCode, profileReady, actions }: { inviteCode?: string; profileReady: boolean; actions: PersonalActions }) {
  const { t } = useTranslation()
  const [fetchedCode, setFetchedCode] = useState('')
  const code = fetchedCode || inviteCode
  const loading = actions.pending === 'invite'
  const copy = useCopyFeedback()
  const link = code && new URL('/register', window.location.origin)
  if (link) link.searchParams.set('aff', code)

  function loadCode() {
    if (!profileReady) return
    void actions.run('invite', async () => {
      try {
        const data = await getInviteCode()
        if (typeof data !== 'string' || !data) throw new Error('站点尚未返回邀请码。')
        setFetchedCode(data)
      } catch (err) {
        toast.danger(t(errorMessage(err, '无法获取邀请码，请重试。')))
      }
    })
  }

  return (
    <Card className='@container min-w-0 gap-4 rounded-2xl border border-border sm:p-5'>
      <Card.Header className='gap-1'>
        <Card.Title className='text-base font-semibold'>{t('邀请好友')}</Card.Title>
        <Card.Description>{t('分享邀请链接，或让好友注册时填写邀请码。')}</Card.Description>
      </Card.Header>
      <Card.Content className='gap-3'>
        {!profileReady || link ? (
          <dl className='grid gap-3 @lg:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]'>
            <InviteValue label={t('邀请码')} value={code} onCopy={(value) => void copy(value, '邀请码')} />
            <InviteValue label={t('邀请链接')} value={link ? link.href : undefined} onCopy={(value) => void copy(value, '邀请链接')} />
          </dl>
        ) : (
          <PendingButton
            className='self-start' size='sm' variant='outline' isPending={loading}
            isDisabled={actions.pending !== null && !loading} onPress={loadCode}
          >
            {t('获取邀请码')}
          </PendingButton>
        )}
      </Card.Content>
      <Card.Footer className='flex-wrap items-start justify-between gap-x-4 gap-y-2 border-t border-separator pt-3'>
        <p className='min-w-0 flex-1 basis-56 text-xs leading-5 text-muted'>
          {t('好友使用邀请码注册后，邀请双方可按站点设置获得奖励金额。赠送记录可在余额明细中查看。')}
        </p>
        <Link className='shrink-0 rounded-sm text-xs leading-5 font-medium text-foreground underline decoration-muted underline-offset-4 hover:decoration-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus' to={QUOTA_LOG_PATH}>
          {t('查看日志')}
        </Link>
      </Card.Footer>
    </Card>
  )
}

function maskSystemToken(token: string) {
  return `••••••••${token.length > 8 ? token.slice(-4) : ''}`
}

function SystemTokenRow({ item, canDelete, onDelete }: {
  item: SystemToken
  canDelete: boolean
  onDelete: () => void
}) {
  const { t } = useTranslation()
  const [visible, setVisible] = useState(false)
  const copy = useCopyFeedback()
  const visibilityLabel = t(visible ? '隐藏令牌' : '显示令牌')

  return (
    <li className='flex flex-wrap items-center justify-between gap-x-3 gap-y-2 px-3 py-2'>
      <div className='min-w-0 grow basis-28'>
        <code className='block wrap-anywhere text-sm whitespace-pre-wrap select-all'>
          {visible ? item.token : maskSystemToken(item.token)}
        </code>
        <p className='mt-0.5 text-xs text-muted'>
          {item.created_time === 0 ? t('旧版令牌') : t('创建于 {{time}}', { time: formatTime(item.created_time) })}
        </p>
      </div>
      <div className='flex max-w-full flex-wrap gap-1'>
        <Button
          size='sm' variant='ghost' isIconOnly aria-label={visibilityLabel}
          aria-expanded={visible} onPress={() => setVisible((current) => !current)}
        >
          {visible ? <EyeOff aria-hidden className='size-3.5' /> : <Eye aria-hidden className='size-3.5' />}
        </Button>
        <Button size='sm' variant='ghost' aria-label={t('复制令牌')} onPress={() => void copy(item.token, '访问令牌', !visible)}>
          <Copy aria-hidden className='size-3.5' />{t('复制')}
        </Button>
        <Button size='sm' variant='ghost' aria-label={t('删除令牌')} isDisabled={!canDelete} onPress={onDelete}>
          <Trash2 aria-hidden className='size-3.5' />{t('删除')}
        </Button>
      </div>
    </li>
  )
}

type SystemTokenList =
  | { status: 'loading' }
  | { status: 'error'; message: string }
  | { status: 'ready'; items: SystemToken[] }

export function SystemTokenCard({ actions, isDisabled }: { actions: PersonalActions; isDisabled: boolean }) {
  const { t } = useTranslation()
  const warningId = useId()
  const [list, setList] = useState<SystemTokenList>({ status: 'loading' })
  const [deleteTarget, setDeleteTarget] = useState<SystemToken>()
  const loading = !isDisabled && list.status === 'loading'
  const canMutate = !isDisabled && list.status === 'ready' && actions.pending === null
  const adding = actions.pending === 'addToken'
  const deleting = actions.pending === 'deleteToken'

  useEffect(() => {
    if (!loading) return
    const controller = new AbortController()
    listSystemTokens(controller.signal).then((items) => {
      if (!controller.signal.aborted) setList({ status: 'ready', items })
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) {
        setList({ status: 'error', message: errorMessage(error, '无法加载系统访问令牌，请重试。') })
      }
    })
    return () => controller.abort()
  }, [loading])

  function addToken() {
    if (!canMutate) return
    void actions.run('addToken', async () => {
      try {
        const item = await createSystemToken()
        setList((current) => current.status === 'ready' ? { ...current, items: [item, ...current.items] } : current)
      } catch (error) {
        toast.danger(t(errorMessage(error, '无法添加系统访问令牌，请重试。')))
      }
    })
  }

  function requestDelete(item: SystemToken) {
    if (!canMutate) return
    setDeleteTarget(item)
  }

  function confirmDelete() {
    if (!canMutate || !deleteTarget) return
    const { id } = deleteTarget
    void actions.run('deleteToken', async () => {
      try {
        await deleteSystemToken(id)
        setList((current) => current.status === 'ready'
          ? { ...current, items: current.items.filter((item) => item.id !== id) }
          : current)
        setDeleteTarget(undefined)
        toast.success(t('令牌已删除'))
      } catch (error) {
        toast.danger(t(errorMessage(error, '无法删除系统访问令牌，请重试。')))
      }
    })
  }

  return (
    <Card className='min-w-0 gap-4 rounded-2xl border border-border sm:p-5'>
      <Card.Header className='flex-row flex-wrap items-start justify-between gap-x-3 gap-y-2'>
        <div className='min-w-0 grow basis-40 space-y-1'>
          <Card.Title className='text-base font-semibold'>{t('系统访问令牌')}</Card.Title>
          <Card.Description>{t('用于调用系统管理接口。')}</Card.Description>
        </div>
        <PendingButton
          size='sm' variant='outline' isPending={adding} isDisabled={!canMutate && !adding} onPress={addToken}
          icon={<Plus aria-hidden className='size-4' />}
        >
          {t(adding ? '正在添加…' : '添加令牌')}
        </PendingButton>
      </Card.Header>
      <Card.Content className='gap-3'>
        {loading && <p role='status' className='text-sm text-muted'>{t('正在加载系统访问令牌…')}</p>}
        {!isDisabled && list.status === 'error' && (
          <div className='flex flex-wrap items-center gap-x-3 gap-y-2'>
            <p role='alert' className='min-w-0 wrap-anywhere text-sm text-danger'>{t(list.message)}</p>
            <Button size='sm' variant='outline' onPress={() => setList({ status: 'loading' })}>{t('重试')}</Button>
          </div>
        )}
        {!isDisabled && list.status === 'ready' && (
          list.items.length === 0 ? (
            <p role='status' className='text-sm text-muted'>{t('暂无系统访问令牌。')}</p>
          ) : (
            <ul role='list' className='divide-y divide-separator rounded-xl bg-surface-secondary'>
              {list.items.map((item) => (
                <SystemTokenRow key={item.id} item={item} canDelete={canMutate} onDelete={() => requestDelete(item)} />
              ))}
            </ul>
          )
        )}
      </Card.Content>
      <AlertDialog.Backdrop
        isOpen={!isDisabled && !!deleteTarget} isKeyboardDismissDisabled={deleting}
        onOpenChange={(open) => { if (!open && !deleting) setDeleteTarget(undefined) }}
      >
        <AlertDialog.Container size='sm'>
          <AlertDialog.Dialog aria-describedby={warningId}>
            <AlertDialog.Header>
              <AlertDialog.Icon status='danger' />
              <AlertDialog.Heading>{t('删除系统访问令牌？')}</AlertDialog.Heading>
            </AlertDialog.Header>
            <AlertDialog.Body>
              <div id={warningId} className='space-y-2'>
                {deleteTarget && <code className='block text-sm'>{maskSystemToken(deleteTarget.token)}</code>}
                <p>{t('删除后，使用此令牌的应用将无法再调用系统管理接口。')}</p>
              </div>
            </AlertDialog.Body>
            <AlertDialog.Footer>
              <Button slot='close' autoFocus variant='tertiary' isDisabled={deleting}>{t('取消')}</Button>
              <PendingButton variant='danger' isPending={deleting} isDisabled={!canMutate && !deleting} onPress={confirmDelete}>
                {t(deleting ? '正在删除…' : '确认删除')}
              </PendingButton>
            </AlertDialog.Footer>
          </AlertDialog.Dialog>
        </AlertDialog.Container>
      </AlertDialog.Backdrop>
    </Card>
  )
}

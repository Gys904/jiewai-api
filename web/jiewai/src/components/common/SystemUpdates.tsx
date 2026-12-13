import { useState } from 'react'
import { Button, Card, Modal } from '@heroui/react'
import { ArrowUpRight, CircleArrowUp, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../../contexts/auth'
import { useSystemUpdate } from '../../contexts/systemUpdate'
import { formatTime } from '../../lib/format'
import type { UpgradeSelection } from '../../lib/systemUpdate'
import { AdminConfirm } from '../../pages/user/AdminControls'
import { RichContent } from './RichContent'

type SystemUpdate = ReturnType<typeof useSystemUpdate>

function getUpdateStatus({ release, releaseStatus, ignored }: SystemUpdate) {
  switch (releaseStatus) {
    case 'newer': return ignored ? '已忽略此版本' : '新版本已发布'
    case 'current': return release ? '无需更新' : '暂无公开发布版本'
    case 'unavailable': return '暂时无法检查更新。'
    case 'unchecked': return '暂无检查结果'
  }
}

function getUnavailableMessage(reason: string) {
  switch (reason) {
    case 'current': return '没有比当前版本更新的正式版可在线安装。'
    case 'not_ready': return '较新的正式版尚未发布完整的在线升级包。'
    case 'incompatible': return '较新的版本与当前部署不兼容。请备份后手动更换镜像。'
    case 'unchecked': return '请先检查更新以确认可在线安装的版本。'
    case 'unmanaged': return '当前部署方式未启用在线升级。'
    case 'state_unavailable': return '无法读取或保存升级状态，暂时不能在线安装。'
    case 'unavailable': return '无法检查可安装版本，请稍后重试。'
    default: return '暂时无法检查更新。'
  }
}

function ReleaseVersion({ release }: { release: NonNullable<SystemUpdate['release']> }) {
  const { t } = useTranslation()
  return (
    <span className='inline-flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1'>
      <span className='min-w-0 wrap-anywhere font-medium tabular-nums'>{release.tag}</span>
      {release.prerelease && <span className='rounded-full bg-default px-2 py-0.5 text-xs text-default-foreground'>{t('预发布')}</span>}
    </span>
  )
}

function CheckUpdateButton({ update, again = false, outline = again }: {
  update: SystemUpdate
  again?: boolean
  outline?: boolean
}) {
  const { t } = useTranslation()
  const { checking, checkDisabled, checkNow } = update
  const label = again ? '再次检查' : '检查更新'
  return (
    <Button size='sm' variant={outline ? 'outline' : 'primary'} isDisabled={checkDisabled} isPending={checking} onPress={checkNow}>
      <RefreshCw aria-hidden className={`size-4${checking ? ' motion-safe:animate-spin' : ''}`} />
      {t(checking ? '正在检查更新…' : label)}
    </Button>
  )
}

function ReleaseDetailsModal({ update, open, onOpenChange }: {
  update: SystemUpdate
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const { repository, release, releaseUrl, releaseStatus, ignored, setIgnored } = update
  const linkLabel = t('GitHub 发布页面')

  return (
    <Modal.Backdrop isOpen={open} onOpenChange={onOpenChange}>
      <Modal.Container size='lg' scroll='inside'>
        <Modal.Dialog className='sm:max-w-2xl'>
          <Modal.CloseTrigger aria-label={t('关闭')} />
          <Modal.Header className='gap-1 pe-8'>
            <Modal.Heading>{t('发布说明')}</Modal.Heading>
            {release && (
              <div className='flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-sm'>
                <ReleaseVersion release={release} />
                {release.published_at > 0 && (
                  <span className='text-muted'>{t('发布于 {{time}}', { time: formatTime(release.published_at) })}</span>
                )}
              </div>
            )}
            <p className='text-sm text-muted'>{t(getUpdateStatus(update))}</p>
          </Modal.Header>
          <Modal.Body
            role='region' aria-label={t('发布说明')} tabIndex={0}
            className='rounded-sm text-foreground focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-focus'
          >
            {release?.body.trim() ? <RichContent content={release.body} /> : (
              <p className='text-muted'>{t('暂无发布说明。')}</p>
            )}
            {release && releaseStatus === 'newer' && (
              <p className='text-sm text-muted'>{t('如果需要手动升级容器部署，请先备份数据，再按原部署方式更换镜像。')}</p>
            )}
          </Modal.Body>
          <Modal.Footer className='border-t border-separator pt-3'>
            {release && releaseUrl && (
              <a
                href={releaseUrl} target='_blank' rel='noopener noreferrer'
                aria-label={t('在新标签页打开{{title}}', { title: linkLabel })}
                className='me-auto inline-flex min-h-9 items-center gap-1.5 rounded-sm text-sm underline decoration-muted underline-offset-4 hover:decoration-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus'
              >
                {linkLabel}<ArrowUpRight aria-hidden className='size-3.5 shrink-0' />
              </a>
            )}
            {repository && release && releaseStatus === 'newer' && (
              <Button size='sm' variant='ghost' onPress={() => setIgnored(!ignored)}>
                {t(ignored ? '恢复更新提醒' : '忽略此版本')}
              </Button>
            )}
            <CheckUpdateButton update={update} again />
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

export function SystemUpdateCard() {
  const { t } = useTranslation()
  const { logout } = useAuth()
  const update = useSystemUpdate()
  const [detailsOpen, setDetailsOpen] = useState(false)
  const [confirmation, setConfirmation] = useState<{ kind: 'start'; selection: UpgradeSelection } | { kind: 'stop'; id: string }>()
  const [signingOut, setSigningOut] = useState(false)
  const { currentVersion, release, checkedAt, upgrade } = update
  if (!upgrade) return null

  const { checking, retrying, submitting, selection, status, versions, trackingId, checkMessage, unavailableReason } = upgrade
  const deploymentUnavailable = unavailableReason === 'unmanaged' || unavailableReason === 'state_unavailable'
  const showReason = !selection && !trackingId && !checking && !upgrade.authorizationLost &&
    (!(status || checkMessage) || deploymentUnavailable)

  return (
    <Card className='@container min-w-0 gap-4 rounded-2xl border border-border sm:p-5'>
      <Card.Header className='gap-1'>
        <Card.Title className='text-base font-semibold'>{t('系统更新')}</Card.Title>
        {showReason && <Card.Description>{t(getUnavailableMessage(unavailableReason))}</Card.Description>}
      </Card.Header>
      <Card.Content>
        <dl className='grid grid-cols-2 gap-x-4 gap-y-3 text-sm @xl:grid-cols-4'>
          <div className='min-w-0 space-y-1'>
            <dt className='text-xs text-muted'>{t('当前版本')}</dt>
            <dd className='wrap-anywhere font-medium tabular-nums'>{currentVersion || '—'}</dd>
          </div>
          <div className='min-w-0 space-y-1'>
            <dt className='text-xs text-muted'>{t('最新发布版本')}</dt>
            <dd className='space-y-1'>
              {release ? <ReleaseVersion release={release} /> : '—'}
              <span className='block text-xs text-muted'>{t(getUpdateStatus(update))}</span>
            </dd>
          </div>
          <div className='min-w-0 space-y-1'>
            <dt className='text-xs text-muted'>{t('可在线安装版本')}</dt>
            <dd className='wrap-anywhere font-medium tabular-nums'>{selection?.target || '—'}</dd>
          </div>
          <div className='min-w-0 space-y-1'>
            <dt className='text-xs text-muted'>{t('上次成功检查')}</dt>
            <dd className='wrap-anywhere tabular-nums'>{checkedAt ? formatTime(checkedAt) : '—'}</dd>
          </div>
        </dl>
        <div role='status' aria-live='polite' aria-atomic='true' className='min-w-0 text-sm'>
          {(status || versions || checkMessage) && (
            <div className='mt-4 space-y-2'>
              {status && <p className='font-medium'>{t(status)}</p>}
              {versions && (
                <dl className='flex flex-wrap gap-x-4 gap-y-2 text-xs' aria-label={t(trackingId ? '正在跟踪的升级任务' : '最近的升级任务')}>
                  {versions.from && (
                    <div className='min-w-0'>
                      <dt className='text-muted'>{t('升级前版本')}</dt>
                      <dd className='wrap-anywhere font-medium tabular-nums'>{versions.from}</dd>
                    </div>
                  )}
                  <div className='min-w-0'>
                    <dt className='text-muted'>{t('目标版本')}</dt>
                    <dd className='wrap-anywhere font-medium tabular-nums'>{versions.target}</dd>
                  </div>
                </dl>
              )}
              {checkMessage && <p className='wrap-anywhere text-muted'>{t(checkMessage)}</p>}
            </div>
          )}
        </div>
      </Card.Content>
      <Card.Footer className='flex-wrap items-center justify-end gap-2 border-t border-separator pt-3'>
        {release && (
          <Button size='sm' variant='outline' aria-haspopup='dialog' aria-expanded={detailsOpen} onPress={() => setDetailsOpen(true)}>
            {t('查看发布说明')}
          </Button>
        )}
        {!upgrade.authorizationLost && <CheckUpdateButton update={update} outline={Boolean(selection || trackingId)} />}
        {upgrade.authorizationLost && (
          <Button size='sm' isPending={signingOut} onPress={() => {
            setSigningOut(true)
            // RequireAuth returns to the current page after the user signs in again.
            void logout().catch(() => undefined).finally(() => setSigningOut(false))
          }}>{t('重新登录')}</Button>
        )}
        {(upgrade.canRetryStatus || retrying) && (
          <Button size='sm' isPending={retrying} onPress={upgrade.retryStatus}>{t('重新查询升级状态')}</Button>
        )}
        {trackingId && !submitting && (
          <Button size='sm' variant='tertiary' aria-haspopup='dialog' aria-expanded={confirmation?.kind === 'stop'}
            onPress={() => setConfirmation({ kind: 'stop', id: trackingId })}
          >{t('停止跟踪')}</Button>
        )}
        {selection && (
          <Button
            size='sm' aria-haspopup='dialog' aria-expanded={confirmation?.kind === 'start'} isDisabled={!upgrade.canStart}
            onPress={() => setConfirmation({ kind: 'start', selection })}
          >
            <CircleArrowUp aria-hidden className='size-4 shrink-0' />
            <span className='wrap-anywhere'>{t('升级至 {{version}}', { version: selection.target })}</span>
          </Button>
        )}
      </Card.Footer>
      <ReleaseDetailsModal update={update} open={detailsOpen} onOpenChange={setDetailsOpen} />
      {confirmation?.kind === 'start' && (
        <AdminConfirm
          title={t('确认在线升级？')}
          description={t('将从 {{from}} 升级至 {{target}}。升级会自动重启服务，期间可能短暂中断。', {
            from: confirmation.selection.from, target: confirmation.selection.target,
          })}
          action={t('确认升级')}
          danger={false}
          pending={submitting}
          onClose={() => setConfirmation(undefined)}
          onConfirm={() => void upgrade.start(confirmation.selection).finally(() => setConfirmation(undefined))}
        />
      )}
      {confirmation?.kind === 'stop' && confirmation.id === trackingId && (
        <AdminConfirm
          title={t('停止跟踪此升级任务？')}
          description={t('这只会清除此浏览器的跟踪记录，不会取消服务端的升级任务。')}
          action={t('停止跟踪')}
          danger={false}
          pending={false}
          onClose={() => setConfirmation(undefined)}
          onConfirm={() => {
            upgrade.stopTracking(confirmation.id)
            setConfirmation(undefined)
          }}
        />
      )}
    </Card>
  )
}

export function SystemUpdateAction() {
  const { t } = useTranslation()
  const update = useSystemUpdate()
  const [detailsOpen, setDetailsOpen] = useState(false)
  const { repository, release, releaseStatus, ignored } = update
  const showAction = repository && release && releaseStatus === 'newer' && !ignored
  const label = t('新版本已发布')

  return (
    <>
      {showAction && (
        <Button
          size='sm' variant='secondary' className='shrink-0 px-2.5 sm:px-3'
          aria-label={label} aria-haspopup='dialog' aria-expanded={detailsOpen} onPress={() => setDetailsOpen(true)}
        >
          <CircleArrowUp aria-hidden className='size-4' />
          <span className='hidden sm:inline'>{label}</span>
        </Button>
      )}
      <ReleaseDetailsModal update={update} open={detailsOpen} onOpenChange={setDetailsOpen} />
    </>
  )
}

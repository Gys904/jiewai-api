import { useId, useState } from 'react'
import { Button, Card, Modal } from '@heroui/react'
import { ArrowUpRight, CircleArrowUp, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ROLE_ROOT } from '../../constants/roles'
import { useAuth } from '../../contexts/auth'
import { useSystemUpdate } from '../../contexts/systemUpdate'
import { useSystemUpgrade } from '../../hooks/useSystemUpgrade'
import { formatTime } from '../../lib/format'
import { RichContent } from './RichContent'

type SystemUpdate = ReturnType<typeof useSystemUpdate>

function getUpdateStatus({ repository, release, checkedAt, hasUpdate, isCurrent, ignored }: SystemUpdate) {
  if (!repository) return '暂时无法检查更新。'
  if (!release) return checkedAt ? '暂无公开发布版本' : '暂无检查结果'
  if (hasUpdate) return ignored ? '已忽略此版本' : '可更新'
  return isCurrent ? '无需更新' : '版本无法比较'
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

function CheckUpdateButton({ update, again = false, isDisabled = !update.repository, outline = again }: {
  update: SystemUpdate
  again?: boolean
  isDisabled?: boolean
  outline?: boolean
}) {
  const { t } = useTranslation()
  const { checking, checkNow } = update
  const label = again ? '再次检查' : '检查更新'
  return (
    <Button size='sm' variant={outline ? 'outline' : 'primary'} isDisabled={isDisabled} isPending={checking} onPress={checkNow}>
      <RefreshCw aria-hidden className={`size-4${checking ? ' motion-safe:animate-spin' : ''}`} />
      {t(checking ? '正在检查更新…' : label)}
    </Button>
  )
}

function ReleaseDetailsModal({ update, open, onOpenChange, checkDisabled }: {
  update: SystemUpdate
  open: boolean
  onOpenChange: (open: boolean) => void
  checkDisabled?: boolean
}) {
  const { t } = useTranslation()
  const { repository, releaseUrl, hasUpdate, ignored, setIgnored } = update
  const release = repository ? update.release : null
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
                {release.publishedAt > 0 && (
                  <span className='text-muted'>{t('发布于 {{time}}', { time: formatTime(release.publishedAt) })}</span>
                )}
              </div>
            )}
          </Modal.Header>
          <Modal.Body
            role='region' aria-label={t('发布说明')} tabIndex={0}
            className='rounded-sm text-foreground focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-focus'
          >
            {release?.body.trim() ? <RichContent content={release.body} /> : (
              <p className='text-muted'>{t(release ? '暂无发布说明。' : getUpdateStatus(update))}</p>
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
            {release && hasUpdate && (
              <Button size='sm' variant='ghost' onPress={() => setIgnored(!ignored)}>
                {t(ignored ? '恢复更新提醒' : '忽略此版本')}
              </Button>
            )}
            <CheckUpdateButton update={update} again isDisabled={checkDisabled} />
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

export function SystemUpdateCard() {
  const { user } = useAuth()
  const rootId = user?.role === ROLE_ROOT ? user.id : undefined
  return <SystemUpdateCardContent key={rootId} rootId={rootId} />
}

function SystemUpdateCardContent({ rootId }: { rootId?: number }) {
  const { t } = useTranslation()
  const update = useSystemUpdate()
  const upgrade = useSystemUpgrade(rootId)
  const [detailsOpen, setDetailsOpen] = useState(false)
  const restartMessageId = useId()
  const { repository, currentVersion, release, checkedAt } = update
  const { busy, checking, enabled, targetVersion, status, versions, jobError, checkMessage } = upgrade
  const summary = targetVersion ? '可更新' : getUpdateStatus(update)
  const showSummary = !status && Boolean(targetVersion || repository || !enabled)
  const checkDisabled = busy || (!repository && !enabled)
  const cardUpdate = {
    ...update,
    checking: update.checking || checking,
    checkNow: () => {
      if (busy) return
      if (repository) update.checkNow()
      upgrade.check()
    },
  }

  return (
    <Card className='@container min-w-0 gap-4 rounded-2xl border border-border sm:p-5'>
      <Card.Header className='gap-1'>
        <Card.Title className='text-base font-semibold'>{t('系统更新')}</Card.Title>
        {showSummary && <Card.Description className='wrap-anywhere'>{t(summary)}</Card.Description>}
      </Card.Header>
      <Card.Content>
        <dl className='grid grid-cols-2 gap-x-4 gap-y-3 text-sm @lg:grid-cols-3'>
          <div className='min-w-0 space-y-1'>
            <dt className='text-xs text-muted'>{t('当前版本')}</dt>
            <dd className='wrap-anywhere font-medium tabular-nums'>{upgrade.currentVersion || currentVersion || '—'}</dd>
          </div>
          <div className='min-w-0 space-y-1'>
            <dt className='text-xs text-muted'>{t('最新版本')}</dt>
            <dd>{repository && release ? <ReleaseVersion release={release} /> : (targetVersion || '—')}</dd>
          </div>
          <div className='col-span-full min-w-0 space-y-1 @lg:col-span-1'>
            <dt className='text-xs text-muted'>{t('上次成功检查')}</dt>
            <dd className='wrap-anywhere tabular-nums'>{repository && checkedAt ? formatTime(checkedAt) : '—'}</dd>
          </div>
        </dl>
        <div role='status' aria-live='polite' aria-atomic='true' className='min-w-0 text-sm'>
          {(status || versions || checkMessage) && (
            <div className='mt-4 space-y-2'>
              {status && <p className='font-medium'>{t(status)}</p>}
              {versions && (
                <dl className='flex flex-wrap gap-x-4 gap-y-2 text-xs'>
                  <div className='min-w-0'>
                    <dt className='text-muted'>{t('升级前版本')}</dt>
                    <dd className='wrap-anywhere font-medium tabular-nums'>{versions.from}</dd>
                  </div>
                  <div className='min-w-0'>
                    <dt className='text-muted'>{t('目标版本')}</dt>
                    <dd className='wrap-anywhere font-medium tabular-nums'>{versions.target}</dd>
                  </div>
                </dl>
              )}
              {jobError && <p className='wrap-anywhere text-muted'>{t(jobError)}</p>}
              {checkMessage && <p className='wrap-anywhere text-muted'>{t(checkMessage)}</p>}
            </div>
          )}
        </div>
      </Card.Content>
      <Card.Footer className='flex-wrap items-center justify-end gap-2 border-t border-separator pt-3'>
        {repository && release && (
          <Button size='sm' variant='outline' aria-haspopup='dialog' aria-expanded={detailsOpen} onPress={() => setDetailsOpen(true)}>
            {t('查看发布说明')}
          </Button>
        )}
        <CheckUpdateButton update={cardUpdate} isDisabled={checkDisabled} outline={Boolean(targetVersion)} />
        {targetVersion && (
          <div className='flex w-full min-w-0 flex-wrap items-center justify-end gap-x-3 gap-y-2 @lg:w-auto'>
            <p id={restartMessageId} className='text-xs text-muted'>{t('升级会自动重启服务，期间可能短暂中断。')}</p>
            <Button
              size='sm' aria-describedby={restartMessageId} isDisabled={!upgrade.submitting && (busy || checking)}
              isPending={upgrade.submitting} onPress={upgrade.start}
            >
              <CircleArrowUp aria-hidden className='size-4 shrink-0' />
              <span className='wrap-anywhere'>{t('升级至 {{version}}', { version: targetVersion })}</span>
            </Button>
          </div>
        )}
      </Card.Footer>
      <ReleaseDetailsModal update={cardUpdate} open={detailsOpen} onOpenChange={setDetailsOpen} checkDisabled={checkDisabled} />
    </Card>
  )
}

export function SystemUpdateAction() {
  const { t } = useTranslation()
  const update = useSystemUpdate()
  const [detailsOpen, setDetailsOpen] = useState(false)
  const { repository, release, hasUpdate, ignored } = update
  const showAction = repository && release && hasUpdate && !ignored
  const label = t('可更新')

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

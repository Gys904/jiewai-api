import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Card, toast } from '@heroui/react'
import { ExternalLink, GitFork, Mail, MessagesSquare, Workflow, type LucideIcon } from 'lucide-react'
import { PendingButton } from '../../../components/common/PendingButton'
import { useStatus } from '../../../contexts/status'
import type { User } from '../../../types/api'
import { startOAuth } from '../../auth/oauth/startOAuth'
import { errorMessage, type PersonalActions } from './actions'
import { EmailBindingDialog, WeChatBindingDialog } from './BindingDialogs'
import { SettingsFeedback } from './SettingsFeedback'

interface BindingCardProps {
  profile: User | null
  actions: PersonalActions
  onEmailBound: (email: string) => void
  refreshProfile: () => Promise<void>
}

function BindingRow({ title, icon: Icon, value, reserveAction, children }: {
  title: string
  icon: LucideIcon
  value: string | null | undefined
  reserveAction?: boolean
  children?: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <li className='grid grid-cols-[auto_minmax(0,1fr)] items-center gap-x-3 gap-y-2 py-3 first:pt-0 last:pb-0 @xs:grid-cols-[auto_minmax(0,1fr)_auto]'>
      <span className='grid size-9 place-items-center rounded-xl bg-surface-secondary text-muted'>
        <Icon aria-hidden className='size-4' />
      </span>
      <div className='min-w-0'>
        <p className='text-sm font-medium'>{title}</p>
        <p className='min-h-5 wrap-anywhere text-xs leading-5 text-muted'>
          {value !== null && (value || t('尚未绑定'))}
        </p>
      </div>
      {(children || reserveAction) && <div className='col-start-2 min-h-9 @xs:col-start-3 md:min-h-8'>{children}</div>}
    </li>
  )
}

export function BindingCard({ profile, actions, onEmailBound, refreshProfile }: BindingCardProps) {
  const { t } = useTranslation()
  const { status, error, reload } = useStatus()
  const [wechatRefreshFailed, setWeChatRefreshFailed] = useState(false)
  const [reloadingStatus, setReloadingStatus] = useState(false)
  const useWeChat = Boolean(status?.wechat_login)
  const useGithub = Boolean(status?.github_oauth && status.github_client_id?.trim())
  const useLark = Boolean(status?.lark_client_id?.trim())

  function bindOauth(provider: 'github' | 'lark') {
    if (!profile || !status) return
    void actions.run(provider, async () => {
      try {
        await startOAuth(provider, status)
      } catch (err) {
        toast.danger(t(errorMessage(err, '无法启动授权，请重试。')))
      }
    })
  }

  async function refreshWeChat() {
    try {
      await refreshProfile()
      setWeChatRefreshFailed(false)
      toast.success(t('微信绑定成功。'))
    } catch {
      setWeChatRefreshFailed(true)
    }
  }

  const wechatBound = Boolean(profile?.wechat_id || wechatRefreshFailed)

  return (
    <Card className='@container min-w-0 gap-4 rounded-2xl border border-border sm:p-5'>
      <Card.Header className='gap-1'>
        <Card.Title className='text-base font-semibold'>{t('账号绑定')}</Card.Title>
        <Card.Description>{t('绑定常用邮箱或站点支持的第三方账号。')}</Card.Description>
      </Card.Header>
      <Card.Content className='gap-3 border-t border-separator pt-3'>
        {wechatRefreshFailed && (
          <div className='flex flex-col items-start gap-2'>
            <SettingsFeedback feedback={{ status: 'warning', text: '微信绑定成功。暂时无法读取最新的绑定信息。' }} />
            <PendingButton
              size='sm' variant='outline' isPending={actions.pending === 'wechat'}
              isDisabled={actions.pending !== null && actions.pending !== 'wechat'}
              onPress={() => void actions.run('wechat', refreshWeChat)}
            >
              {t('刷新绑定信息')}
            </PendingButton>
          </div>
        )}
        {error && (
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <p role='status' className='text-sm text-muted'>{t('站点绑定配置加载失败。')}</p>
            <Button size='sm' variant='outline' isDisabled={reloadingStatus} onPress={async () => {
              setReloadingStatus(true)
              try {
                await reload()
              } finally {
                setReloadingStatus(false)
              }
            }}>
              {t('重新加载')}
            </Button>
          </div>
        )}
        <ul className='divide-y divide-separator'>
          <BindingRow title={t('邮箱')} icon={Mail} value={profile ? profile.email : null} reserveAction>
            {profile && <EmailBindingDialog isBound={Boolean(profile.email)} actions={actions} status={status} onBound={onEmailBound} />}
          </BindingRow>
          {(useWeChat || wechatBound) && (
            <BindingRow
              title={t('微信')} icon={MessagesSquare} reserveAction={useWeChat}
              value={wechatRefreshFailed ? t('已绑定') : profile ? profile.wechat_id : null}
            >
              {useWeChat && profile && <WeChatBindingDialog isBound={wechatBound} actions={actions} qrCode={status?.wechat_qrcode ?? ''} onBound={refreshWeChat} />}
            </BindingRow>
          )}
          {(useGithub || profile?.github_id) && (
            <BindingRow title='GitHub' icon={GitFork} value={profile ? profile.github_id : null} reserveAction={useGithub}>
              {useGithub && profile && (
                <PendingButton
                  size='sm' variant='outline' isPending={actions.pending === 'github'}
                  isDisabled={actions.pending !== null && actions.pending !== 'github'}
                  onPress={() => bindOauth('github')}
                >
                  {profile.github_id ? t('更换 GitHub') : t('绑定 GitHub')}
                  <ExternalLink aria-hidden className='size-3.5' />
                </PendingButton>
              )}
            </BindingRow>
          )}
          {(useLark || profile?.lark_id) && (
            <BindingRow title={t('飞书')} icon={Workflow} value={profile ? profile.lark_id : null} reserveAction={useLark}>
              {useLark && profile && (
                <PendingButton
                  size='sm' variant='outline' isPending={actions.pending === 'lark'}
                  isDisabled={actions.pending !== null && actions.pending !== 'lark'}
                  onPress={() => bindOauth('lark')}
                >
                  {profile.lark_id ? t('更换飞书') : t('绑定飞书')}
                  <ExternalLink aria-hidden className='size-3.5' />
                </PendingButton>
              )}
            </BindingRow>
          )}
        </ul>
      </Card.Content>
    </Card>
  )
}

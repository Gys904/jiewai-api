import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Button, Card, toast } from '@heroui/react'
import { Icon } from '@iconify/react/offline'
import { ExternalLink, Mail } from 'lucide-react'
import type { OAuthProvider } from '../../../api/authFlows'
import { PendingButton } from '../../../components/common/PendingButton'
import { useStatus } from '../../../contexts/status'
import type { User } from '../../../types/api'
import { githubIcon, googleIcon } from '../../auth/login/providerIcons'
import { startOAuth } from '../../auth/oauth/startOAuth'
import { errorMessage, type PersonalActions } from './actions'
import { EmailBindingDialog } from './BindingDialogs'

interface BindingCardProps {
  profile: User | null
  actions: PersonalActions
  onEmailBound: (email: string) => void
}

function BindingRow({ title, icon, value, reserveAction, children }: {
  title: string
  icon: ReactNode
  value: string | null | undefined
  reserveAction?: boolean
  children?: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <li className='grid grid-cols-[auto_minmax(0,1fr)] items-center gap-x-3 gap-y-2 py-3 first:pt-0 last:pb-0 @xs:grid-cols-[auto_minmax(0,1fr)_auto]'>
      <span className='grid size-9 place-items-center rounded-xl bg-surface-secondary text-muted'>
        {icon}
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

export function BindingCard({ profile, actions, onEmailBound }: BindingCardProps) {
  const { t } = useTranslation()
  const { status, error, reload } = useStatus()
  const [reloadingStatus, setReloadingStatus] = useState(false)
  const providers = [
    {
      id: 'github', name: 'GitHub', icon: githubIcon,
      ready: status?.github_oauth === true, bound: profile?.github_bound === true,
      bind: '绑定 GitHub', change: '更换 GitHub',
    },
    {
      id: 'google', name: 'Google', icon: googleIcon,
      ready: status?.google_oauth === true, bound: profile?.google_bound === true,
      bind: '绑定 Google', change: '更换 Google',
    },
  ] as const

  function bindOAuth(provider: OAuthProvider) {
    if (!profile) return
    void actions.run(provider, async () => {
      try {
        await startOAuth(provider, 'bind')
      } catch (err) {
        toast.danger(t(errorMessage(err, '无法启动授权，请重试。')))
      }
    })
  }

  return (
    <Card className='@container min-w-0 gap-4 rounded-2xl border border-border sm:p-5'>
      <Card.Header className='gap-1'>
        <Card.Title className='text-base font-semibold'>{t('账号绑定')}</Card.Title>
        <Card.Description>{t('绑定常用邮箱或站点支持的第三方账号。')}</Card.Description>
      </Card.Header>
      <Card.Content className='gap-3 border-t border-separator pt-3'>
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
          <BindingRow title={t('邮箱')} icon={<Mail aria-hidden className='size-4' />} value={profile ? profile.email : null} reserveAction>
            {profile && <EmailBindingDialog isBound={Boolean(profile.email)} actions={actions} status={status} onBound={onEmailBound} />}
          </BindingRow>
          {providers.filter(({ ready, bound }) => ready || bound).map(({ id, name, icon, ready, bound, bind, change }) => (
            <BindingRow
              key={id} title={name} icon={<Icon icon={icon} aria-hidden className='size-4' />}
              value={!profile ? null : bound ? t('已绑定') : undefined} reserveAction={ready}
            >
              {ready && profile && (
                <PendingButton
                  size='sm' variant='outline' isPending={actions.pending === id}
                  isDisabled={actions.pending !== null && actions.pending !== id}
                  onPress={() => bindOAuth(id)}
                >
                  {t(bound ? change : bind)}
                  <ExternalLink aria-hidden className='size-3.5' />
                </PendingButton>
              )}
            </BindingRow>
          ))}
        </ul>
      </Card.Content>
    </Card>
  )
}

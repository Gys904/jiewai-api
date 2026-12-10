import { Alert, Card, Chip } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { getAbout } from '../../api/status'
import { EmbeddedPage } from '../../components/common/EmbeddedPage'
import { RichContent } from '../../components/common/RichContent'
import { DEFAULT_SITE_NAME, useStatus } from '../../contexts/status'
import { useSiteContent } from '../../hooks/useSiteContent'
import { formatTime } from '../../lib/format'
import { getWebUrl } from '../../lib/webUrl'

function AboutSiteDetails() {
  const { t } = useTranslation()
  const { status, loading } = useStatus()
  const details = [
    { label: '系统名称', value: status?.system_name || DEFAULT_SITE_NAME },
    { label: '版本', value: status?.version || '—' },
    { label: '启动时间', value: status?.start_time ? formatTime(status.start_time) : '—' },
  ]
  const settings = [
    { label: '邮箱验证', enabled: status?.email_verification },
    { label: 'GitHub 登录', enabled: status ? Boolean(status.github_oauth && status.github_client_id) : undefined },
    { label: '飞书登录', enabled: status ? Boolean(status.lark_client_id) : undefined },
    { label: '微信登录', enabled: status?.wechat_login },
    { label: '人机验证', enabled: status?.turnstile_check },
  ]

  return (
    <div className='grid min-w-0 gap-4 @3xl:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]' aria-busy={loading}>
      <Card className='@container min-w-0 gap-3 rounded-2xl border border-border sm:p-6'>
        <Card.Header><h2 className='text-lg font-semibold'>{t('站点信息')}</h2></Card.Header>
        <Card.Content>
          <dl className='grid gap-2 @xs:grid-cols-2'>
            {details.map(({ label, value }) => (
              <div key={label} className='min-w-0 space-y-1 rounded-xl bg-surface-secondary px-3 py-2.5 last:col-span-full'>
                <dt className='text-xs text-muted'>{t(label)}</dt>
                <dd className='wrap-anywhere text-sm font-medium tabular-nums'>{value}</dd>
              </div>
            ))}
          </dl>
        </Card.Content>
      </Card>
      <Card className='@container min-w-0 gap-3 rounded-2xl border border-border sm:p-6'>
        <Card.Header><h2 className='text-lg font-semibold'>{t('登录与验证')}</h2></Card.Header>
        <Card.Content>
          <dl className='grid gap-2 text-sm @sm:grid-cols-2'>
            {settings.map(({ label, enabled }) => (
              <div key={label} className='flex min-h-11 flex-wrap items-center justify-between gap-2 rounded-xl bg-surface-secondary px-3 py-2'>
                <dt>{t(label)}</dt>
                <dd>{enabled === undefined ? '—' : (
                  <Chip size='sm' variant='soft' color={enabled ? 'success' : 'default'}>
                    {t(enabled ? '已启用' : '未启用')}
                  </Chip>
                )}</dd>
              </div>
            ))}
          </dl>
        </Card.Content>
      </Card>
    </div>
  )
}

export function AboutPage() {
  const { t } = useTranslation()
  const { content, error } = useSiteContent(getAbout)
  const text = content?.trim() || ''
  const url = /^https:\/\/\S+$/i.test(text) ? getWebUrl(text) : null
  const showDefault = content !== undefined && !text && !error

  return (
    <div className='@container flex min-w-0 flex-col gap-5 sm:gap-7'>
      <header className='flex min-w-0 flex-wrap items-end justify-between gap-5 rounded-3xl border border-border bg-surface px-5 py-7 sm:px-8 sm:py-10'>
        <div className='min-w-0'>
          <h1 className='text-[clamp(2rem,4.2vw,3.75rem)] leading-tight font-semibold tracking-tight'>{t('关于站点')}</h1>
          {showDefault && (
            <p className='mt-3 max-w-2xl text-base leading-relaxed text-muted sm:text-lg'>
              {t('{{name}} 提供兼容 OpenAI 格式的大模型网关与使用管理。', { name: DEFAULT_SITE_NAME })}
            </p>
          )}
        </div>
      </header>
      {error && (
        <Alert status='danger'>
          <Alert.Indicator />
          <Alert.Content><Alert.Description>{t(error)}</Alert.Description></Alert.Content>
        </Alert>
      )}
      {content === undefined && !error && <p role='status' className='text-sm text-muted'>{t('加载中…')}</p>}
      {url ? <EmbeddedPage url={url} title={t('站点介绍')} /> : text && (
        <Card className='min-w-0 rounded-2xl border border-border sm:p-6'>
          <Card.Content><RichContent content={text} /></Card.Content>
        </Card>
      )}
      <AboutSiteDetails />
    </div>
  )
}

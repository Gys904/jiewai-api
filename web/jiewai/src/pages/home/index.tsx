import { useState } from 'react'
import { Link } from 'react-router'
import { Alert, Button, Card, CloseButton, buttonVariants, toast } from '@heroui/react'
import { ArrowRight, Copy, KeyRound, ScrollText, Terminal, Wallet } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { getNotice } from '../../api/status'
import { getHomePageContent } from '../../api/user'
import { EmbeddedPage } from '../../components/common/EmbeddedPage'
import { RichContent } from '../../components/common/RichContent'
import { useStatus } from '../../contexts/status'
import { useSiteContent } from '../../hooks/useSiteContent'
import { getWebUrl } from '../../lib/webUrl'
import { TOPUP_PATH, USAGE_LOG_PATH } from '../../routes/consolePaths'
import { DEFAULT_LANDING } from '../auth/redirect'

const NOTICE_KEY = 'jiewai.dismissed_site_notice'
const QUICK_LINKS = [
  { to: '/token', title: 'API密钥', description: '创建和管理调用模型的密钥。', icon: KeyRound },
  { to: USAGE_LOG_PATH, title: '调用日志', description: '查看请求记录和额度消耗。', icon: ScrollText },
  { to: TOPUP_PATH, title: '充值中心', description: '查看账户额度和充值方式。', icon: Wallet },
]

function savedNotice() {
  try {
    return localStorage.getItem(NOTICE_KEY) ?? ''
  } catch {
    return ''
  }
}

function SiteNotice() {
  const { t } = useTranslation()
  const { content } = useSiteContent(getNotice)
  const [dismissed, setDismissed] = useState(savedNotice)
  if (!content?.trim() || content === dismissed) return null

  return (
    <Alert className='min-w-0 rounded-2xl border border-border bg-surface'>
      <Alert.Indicator />
      <Alert.Content className='min-w-0'>
        <Alert.Title>{t('站点公告')}</Alert.Title>
        <RichContent content={content} />
      </Alert.Content>
      <CloseButton aria-label={t('关闭公告')} onPress={() => {
        setDismissed(content)
        try {
          localStorage.setItem(NOTICE_KEY, content)
        } catch {
          // 浏览器关闭本地存储时，仍可关闭本次页面中的公告。
        }
      }} />
    </Alert>
  )
}

function HomeHero() {
  const { t } = useTranslation()
  const { status, loading } = useStatus()
  const server = getWebUrl(status?.server_address) ?? new URL(window.location.origin)
  server.search = ''
  server.hash = ''
  const address = server.href.replace(/\/+$/, '')

  return (
    <section
      aria-labelledby='home-hero-title'
      className='grid min-w-0 items-center gap-6 rounded-3xl border border-border bg-surface px-5 py-7 sm:gap-8 sm:p-9 @4xl:grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)] @4xl:gap-12 @4xl:p-12 @7xl:px-16 @7xl:py-16'
    >
      <div className='min-w-0'>
        <h1 id='home-hero-title' className='text-[clamp(2.25rem,5.1vw,5.25rem)] leading-[1.07] font-semibold tracking-tight text-balance'>
          <span className='block'>{t('一个 API，')}{' '}</span>
          <span className='block'>{t('接入多种模型')}</span>
        </h1>
        <p className='mt-4 max-w-lg text-base leading-relaxed text-pretty text-muted sm:mt-5 sm:text-lg'>
          {t('通过兼容 OpenAI 的接口调用大模型和管理使用额度。')}
        </p>
        <div className='mt-6 flex flex-wrap items-center gap-3 sm:mt-8'>
          <Link to={DEFAULT_LANDING} className={buttonVariants({ size: 'lg', variant: 'primary' })}>
            {t('进入控制台')}
            <ArrowRight aria-hidden className='size-4' />
          </Link>
          <Link to='/about' aria-label={t('关于站点')} className={buttonVariants({ size: 'lg', variant: 'outline' })}>
            {t('关于')}
          </Link>
        </div>
      </div>
      <Card className='min-w-0 gap-0 rounded-2xl border border-border bg-background p-0'>
        <Card.Header className='flex-row items-center gap-2.5 border-b border-separator px-4 py-3 sm:px-5 sm:py-4'>
          <Terminal aria-hidden className='size-4 shrink-0 text-muted' />
          <h2 className='text-sm font-semibold'>{t('API 接入示例')}</h2>
        </Card.Header>
        <Card.Content className='gap-4 p-4 sm:p-5'>
          <div className='flex min-w-0 flex-wrap items-center justify-between gap-x-3 gap-y-2'>
            <dl className='min-w-0 flex-1 basis-40 space-y-1'>
              <dt className='text-xs text-muted'>{t('外部访问地址')}</dt>
              <dd className='wrap-anywhere font-mono text-xs select-all sm:text-sm'>{loading ? '—' : address}</dd>
            </dl>
            <Button
              size='sm' variant='outline' isDisabled={loading}
              aria-label={t('复制{{name}}', { name: t('外部访问地址') })}
              onPress={async () => {
                try {
                  await navigator.clipboard.writeText(address)
                  toast.success(t('{{name}}已复制。', { name: t('外部访问地址') }))
                } catch {
                  toast.danger(t('无法复制{{name}}。请选中内容后手动复制。', { name: t('外部访问地址') }))
                }
              }}
            >
              <Copy aria-hidden className='size-3.5' />{t('复制')}
            </Button>
          </div>
          <pre className='rounded-xl border border-separator bg-surface-secondary px-3 py-3 text-xs leading-6 wrap-anywhere whitespace-pre-wrap sm:px-4 sm:text-sm'>
            <code><span className='font-semibold'>GET</span>{' /v1/models\n'}<span className='text-muted'>Authorization:</span>{' Bearer <API_KEY>'}</code>
          </pre>
        </Card.Content>
      </Card>
    </section>
  )
}

function HomeLinks() {
  const { t } = useTranslation()
  return (
    <section aria-labelledby='home-links-title' className='space-y-3'>
      <h2 id='home-links-title' className='text-lg font-semibold'>{t('快速入口')}</h2>
      <ul role='list' className='grid gap-3 @3xl:grid-cols-3'>
        {QUICK_LINKS.map(({ to, title, description, icon: Icon }) => (
          <li key={to} className='min-w-0'>
            <Link
              to={to}
              className='flex h-full min-w-0 items-center gap-3 rounded-2xl border border-border bg-surface p-4 transition-colors hover:bg-surface-secondary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus sm:gap-4 sm:p-5'
            >
              <span className='grid size-10 shrink-0 place-items-center rounded-xl bg-background text-foreground'>
                <Icon aria-hidden className='size-[18px]' />
              </span>
              <div className='min-w-0 flex-1'>
                <p className='font-semibold'>{t(title)}</p>
                <p className='mt-0.5 text-sm text-muted'>{t(description)}</p>
              </div>
              <ArrowRight aria-hidden className='size-4 shrink-0 text-muted' />
            </Link>
          </li>
        ))}
      </ul>
    </section>
  )
}

export function HomePage() {
  const { t } = useTranslation()
  const { content, error } = useSiteContent(getHomePageContent)
  const text = content?.trim() || ''
  const url = /^https:\/\/\S+$/i.test(text) ? getWebUrl(text) : null
  const title = t('首页')

  return (
    <div className='@container flex min-w-0 flex-col gap-6 sm:gap-8'>
      <SiteNotice />
      {error && <Alert status='danger'><Alert.Indicator /><Alert.Content><Alert.Description>{t(error)}</Alert.Description></Alert.Content></Alert>}
      {content === undefined && !error ? (
        <p role='status' className='text-sm text-muted'>{t('加载中…')}</p>
      ) : text ? (
        <section aria-labelledby='custom-home-title' className='min-w-0 space-y-4'>
          <h1 id='custom-home-title' className='text-3xl font-semibold tracking-tight'>{title}</h1>
          {url ? <EmbeddedPage url={url} title={title} /> : (
            <Card className='min-w-0 rounded-2xl border border-border sm:p-6'>
              <Card.Content><RichContent content={text} /></Card.Content>
            </Card>
          )}
        </section>
      ) : (
        <><HomeHero /><HomeLinks /></>
      )}
    </div>
  )
}

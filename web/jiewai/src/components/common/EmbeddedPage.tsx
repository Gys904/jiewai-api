import { ExternalLink } from 'lucide-react'
import { useTranslation } from 'react-i18next'

export function EmbeddedPage({ url, title }: { url: URL; title: string }) {
  const { t } = useTranslation()
  // 同源页面不能同时获得脚本执行和同源访问权限，否则会失去 sandbox 的隔离。
  const sandbox = url.origin === window.location.origin
    ? 'allow-scripts allow-forms allow-popups'
    : 'allow-scripts allow-forms allow-popups allow-same-origin allow-downloads'

  return (
    <div className='flex min-w-0 flex-col gap-3'>
      <a href={url.href} target='_blank' rel='noopener noreferrer' className='flex w-fit items-center gap-1.5 text-sm text-accent underline-offset-4 hover:underline'>
        {t('在新标签页打开{{title}}', { title })}<ExternalLink aria-hidden className='size-3.5' />
      </a>
      <iframe
        src={url.href}
        title={title}
        sandbox={sandbox}
        referrerPolicy='no-referrer'
        className='h-[75vh] min-h-96 w-full rounded-2xl border border-separator bg-surface'
      />
    </div>
  )
}

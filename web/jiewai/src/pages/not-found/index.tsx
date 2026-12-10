import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'

export function NotFoundPage() {
  const { t } = useTranslation()

  return (
    <main className='flex min-h-screen flex-col items-center justify-center gap-2 bg-background text-foreground'>
      <h1 className='text-4xl font-semibold'>404</h1>
      <p className='text-muted'>{t('页面不存在')}</p>
      <Link to='/' className='link underline underline-offset-4'>{t('返回首页')}</Link>
    </main>
  )
}

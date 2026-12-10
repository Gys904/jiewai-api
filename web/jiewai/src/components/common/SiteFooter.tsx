import { useTranslation } from 'react-i18next'
import { DEFAULT_SITE_NAME, useStatus } from '../../contexts/status'
import { RichContent } from './RichContent'

export function SiteFooter() {
  const { t } = useTranslation()
  const { status } = useStatus()
  return (
    <footer className='border-t border-separator px-5 py-4 text-center text-sm text-muted'>
      {status?.footer_html ? <RichContent content={status.footer_html} markdown={false} /> : (
        <>
          <span>{status?.system_name || DEFAULT_SITE_NAME}{status?.version ? ` ${status.version}` : ''}</span>
          {' · '}
          <span>{t('基于 JustSong 的工作')}</span>
          {' · '}
          <a href='https://opensource.org/licenses/mit-license.php' target='_blank' rel='noopener noreferrer' className='hover:text-foreground'>{t('MIT 许可证')}</a>
        </>
      )}
    </footer>
  )
}

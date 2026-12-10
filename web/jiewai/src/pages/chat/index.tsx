import { Alert } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { EmbeddedPage } from '../../components/common/EmbeddedPage'
import { useStatus } from '../../contexts/status'
import { getWebUrl } from '../../lib/webUrl'

export function ChatPage() {
  const { t } = useTranslation()
  const { status, loading, error } = useStatus()
  const url = getWebUrl(status?.chat_link)
  const title = t('聊天')

  return (
    <div className='flex flex-col gap-4'>
      <h1 className='text-xl font-semibold'>{title}</h1>
      {!loading && (url ? <EmbeddedPage url={url} title={title} /> : (
        <Alert status='warning'>
          <Alert.Indicator />
          <Alert.Content><Alert.Description>{t(error ?? '站点暂未配置聊天入口')}</Alert.Description></Alert.Content>
        </Alert>
      ))}
    </div>
  )
}

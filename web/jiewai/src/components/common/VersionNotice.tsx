import { useState } from 'react'
import { Alert, Button, CloseButton } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { useStatus } from '../../contexts/status'

const buildVersion: string | undefined = import.meta.env.VITE_APP_VERSION?.trim()

export function VersionNotice() {
  const { t } = useTranslation()
  const { status } = useStatus()
  const [dismissed, setDismissed] = useState<string>()
  const version = status?.version?.trim()

  if (!buildVersion || !version || version === buildVersion || version === 'v0.0.0' || version === dismissed) return null

  return (
    <div className='bg-background px-5 py-3 text-foreground'>
      <Alert status='accent' className='mx-auto max-w-7xl flex-wrap'>
        <Alert.Indicator />
        <Alert.Content>
          <Alert.Title>{t('页面与服务端版本不一致')}</Alert.Title>
        </Alert.Content>
        <Button size='sm' variant='outline' onPress={() => window.location.reload()}>{t('刷新页面')}</Button>
        <CloseButton aria-label={t('关闭版本提醒')} onPress={() => setDismissed(version)} />
      </Alert>
    </div>
  )
}

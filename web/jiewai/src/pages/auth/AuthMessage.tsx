import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Alert } from '@heroui/react'
import { PendingButton } from '../../components/common/PendingButton'
import { useStatus } from '../../contexts/status'

export function AuthMessage({ children, status = 'danger' }: { children: ReactNode; status?: 'danger' | 'success' | 'warning' }) {
  return (
    <Alert status={status} role={status === 'danger' ? 'alert' : 'status'}>
      <Alert.Indicator />
      <Alert.Content>
        <Alert.Description>{children}</Alert.Description>
      </Alert.Content>
    </Alert>
  )
}

export function AuthStatusMessage() {
  const { t } = useTranslation()
  const { loading, error, reload } = useStatus()
  const [retrying, setRetrying] = useState(false)

  if (loading && !retrying) return null

  return (
    <div className='flex flex-col gap-3'>
      {!retrying && <AuthMessage>{t(error || '无法加载站点配置')}</AuthMessage>}
      <PendingButton type='button' variant='outline' isPending={retrying} onPress={() => {
        setRetrying(true)
        void reload().finally(() => setRetrying(false))
      }}>
        {t('重新加载')}
      </PendingButton>
    </div>
  )
}

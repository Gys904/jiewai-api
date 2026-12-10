import { Alert } from '@heroui/react'
import { useTranslation } from 'react-i18next'

interface Feedback {
  status: 'danger' | 'warning'
  text: string
}

export function SettingsFeedback({ feedback }: { feedback: Feedback }) {
  const { t } = useTranslation()

  return (
    <Alert status={feedback.status} role={feedback.status === 'danger' ? 'alert' : 'status'}>
      <Alert.Indicator />
      <Alert.Content>
        <Alert.Description className='wrap-anywhere'>{t(feedback.text)}</Alert.Description>
      </Alert.Content>
    </Alert>
  )
}

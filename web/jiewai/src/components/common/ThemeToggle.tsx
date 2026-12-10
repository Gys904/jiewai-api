import { Button } from '@heroui/react'
import { Monitor, Moon, Sun } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useTheme } from '../../contexts/theme'

const MODES = {
  system: { label: '跟随系统', Icon: Monitor, next: 'light' },
  light: { label: '浅色', Icon: Sun, next: 'dark' },
  dark: { label: '深色', Icon: Moon, next: 'system' },
} as const

export function ThemeToggle() {
  const { t } = useTranslation()
  const { preference, setPreference } = useTheme()
  const { Icon, label, next } = MODES[preference]
  const hint = t('当前：{{current}}，点击切换到{{next}}', { current: t(label), next: t(MODES[next].label) })

  return (
    <span className='inline-flex shrink-0' title={hint}>
      <Button
        isIconOnly size='sm' variant='ghost'
        aria-label={hint}
        onPress={() => setPreference(next)}
      >
        <Icon aria-hidden className='size-4' />
      </Button>
    </span>
  )
}

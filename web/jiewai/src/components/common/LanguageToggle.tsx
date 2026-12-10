import { Button } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { changeLanguage } from '../../locales'

export function LanguageToggle() {
  const { t, i18n } = useTranslation()
  const isEnglish = i18n.language === 'en'

  return (
    <Button
      size='sm'
      variant='ghost'
      className='shrink-0'
      aria-label={isEnglish ? t('切换到简体中文') : 'Switch to English'}
      onPress={() => changeLanguage(isEnglish ? 'zh' : 'en')}
    >
      <span lang={isEnglish ? 'zh-CN' : 'en'}>{isEnglish ? '简体中文' : 'English'}</span>
    </Button>
  )
}

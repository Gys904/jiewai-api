import { I18nProvider, Toast } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { VersionNotice } from './components/common/VersionNotice'
import { ThemeContext, useThemeController } from './contexts/theme'
import { languageTag } from './locales'
import { AppRoutes } from './routes/AppRoutes'

function App() {
  const { i18n } = useTranslation()
  const theme = useThemeController()

  return (
    <ThemeContext.Provider value={theme}>
      <I18nProvider locale={languageTag(i18n.language)}>
        <VersionNotice />
        <AppRoutes />
        <Toast.Provider placement='top' className='wrap-anywhere' />
      </I18nProvider>
    </ThemeContext.Provider>
  )
}

export default App

import i18next from 'i18next'
import { initReactI18next } from 'react-i18next'

const STORAGE_KEY = 'jiewai.language'

export type Language = 'zh' | 'en'

function initialLanguage(): Language {
  try {
    const saved = localStorage.getItem(STORAGE_KEY)
    if (saved === 'en' || saved === 'zh') return saved
  } catch {
    // 页面仍可使用默认语言。
  }
  return 'zh'
}

const english = Object.assign({}, ...Object.values(import.meta.glob<Record<string, string>>('./en/*.json', {
  eager: true,
  import: 'default',
}))) as Record<string, string>

const language = initialLanguage()
export const i18n = i18next.createInstance()

void i18n.use(initReactI18next).init({
  lng: language,
  supportedLngs: ['zh', 'en'],
  fallbackLng: 'zh',
  keySeparator: false,
  nsSeparator: false,
  interpolation: { escapeValue: false },
  resources: { zh: { translation: {} }, en: { translation: english } },
})

export function languageTag(value = i18n.language ?? language) {
  return value === 'en' ? 'en-US' : 'zh-CN'
}

document.documentElement.lang = languageTag(language)
i18n.on('languageChanged', (value) => {
  document.documentElement.lang = languageTag(value)
})

export function changeLanguage(value: Language) {
  void i18n.changeLanguage(value)
  try {
    localStorage.setItem(STORAGE_KEY, value)
  } catch {
    // 浏览器限制存储时，本次页面内仍可切换。
  }
}

import { createContext, useCallback, useContext, useLayoutEffect, useMemo, useState, useSyncExternalStore } from 'react'

export type ColorScheme = 'dark' | 'light'
type ThemePreference = ColorScheme | 'system'

interface ThemeContextValue {
  preference: ThemePreference
  colorScheme: ColorScheme
  setPreference: (next: ThemePreference) => void
}

const STORAGE_KEY = 'jiewai.theme'
const SYSTEM_QUERY = '(prefers-color-scheme: dark)'

export const ThemeContext = createContext<ThemeContextValue | null>(null)

function readPreference(): ThemePreference {
  try {
    const stored = localStorage.getItem(STORAGE_KEY)
    if (stored === 'dark' || stored === 'light') return stored
  } catch {
    // 浏览器禁用存储时仍可在当前页面切换。
  }
  return 'system'
}

function subscribeToSystemTheme(onChange: () => void) {
  const query = window.matchMedia(SYSTEM_QUERY)
  query.addEventListener('change', onChange)
  return () => query.removeEventListener('change', onChange)
}

function getSystemTheme(): ColorScheme {
  return window.matchMedia(SYSTEM_QUERY).matches ? 'dark' : 'light'
}

export function useThemeController(): ThemeContextValue {
  const [preference, setTheme] = useState(readPreference)
  const systemTheme = useSyncExternalStore(subscribeToSystemTheme, getSystemTheme)
  const colorScheme = preference === 'system' ? systemTheme : preference

  useLayoutEffect(() => {
    const root = document.documentElement
    root.dataset.theme = colorScheme
    root.style.colorScheme = colorScheme
  }, [colorScheme])

  const setPreference = useCallback((next: ThemePreference) => {
    setTheme(next)
    try {
      if (next === 'system') localStorage.removeItem(STORAGE_KEY)
      else localStorage.setItem(STORAGE_KEY, next)
    } catch {
      // 仍保留本次选择。
    }
  }, [])

  return useMemo(() => ({ preference, colorScheme, setPreference }), [preference, colorScheme, setPreference])
}

export function useTheme() {
  const context = useContext(ThemeContext)
  if (!context) throw new Error('useTheme 必须在 ThemeContext 内使用')
  return context
}

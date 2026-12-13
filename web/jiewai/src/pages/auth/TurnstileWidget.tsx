import { useEffect, useEffectEvent, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { PendingButton } from '../../components/common/PendingButton'
import { useStatus } from '../../contexts/status'
import { useTheme, type ColorScheme } from '../../contexts/theme'

type TurnstileOptions = {
  sitekey: string
  theme: ColorScheme
  language: string
  size: 'compact' | 'flexible'
  'response-field': false
  'retry': 'never'
  callback: (token: string) => void
  'expired-callback': () => void
  'error-callback': () => void
  'timeout-callback': () => void
}

type TurnstileApi = {
  render: (element: HTMLElement, options: TurnstileOptions) => string
  remove: (widgetId: string) => void
}

let scriptRequest: Promise<TurnstileApi> | undefined

function loadTurnstile() {
  if (scriptRequest) return scriptRequest
  const host = window as Window & { turnstile?: TurnstileApi }
  if (host.turnstile) return Promise.resolve(host.turnstile)

  scriptRequest = new Promise<TurnstileApi>((resolve, reject) => {
    const script = document.createElement('script')
    script.src = 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit'
    script.async = true
    script.referrerPolicy = 'no-referrer'
    const timeout = window.setTimeout(() => finish(), 15000)

    function finish(api?: TurnstileApi) {
      window.clearTimeout(timeout)
      script.onload = null
      script.onerror = null
      if (api) {
        resolve(api)
      } else {
        script.remove()
        reject(new Error('无法加载人机验证'))
      }
    }

    script.onload = () => finish(host.turnstile)
    script.onerror = () => finish()
    document.head.append(script)
  }).catch((error: unknown) => {
    scriptRequest = undefined
    throw error
  })
  return scriptRequest
}

interface TurnstileWidgetProps {
  siteKey: string
  onTokenChange: (token: string | null) => void
}

export function TurnstileWidget({ siteKey, onTokenChange }: TurnstileWidgetProps) {
  const { t, i18n } = useTranslation()
  const { colorScheme } = useTheme()
  const { reload } = useStatus()
  const language = i18n.resolvedLanguage === 'en' ? 'en' : 'zh-CN'
  const container = useRef<HTMLDivElement>(null)
  const publishToken = useEffectEvent(onTokenChange)
  const [attempt, setAttempt] = useState(0)
  const [phase, setPhase] = useState<'loading' | 'ready' | 'error'>('loading')
  const [refreshing, setRefreshing] = useState(false)

  useEffect(() => {
    const element = container.current
    publishToken(null)
    if (!siteKey || !element || refreshing) return

    let active = true
    let widget: { api: TurnstileApi; id: string } | undefined
    function fail() {
      if (!active) return
      publishToken(null)
      setPhase('error')
    }

    void loadTurnstile().then((api) => {
      if (!active) return
      setPhase('ready')
      const id = api.render(element, {
        sitekey: siteKey,
        theme: colorScheme,
        language,
        size: element.clientWidth >= 300 ? 'flexible' : 'compact',
        'response-field': false,
        retry: 'never',
        callback: (token) => {
          if (!active) return
          publishToken(token)
          setPhase('ready')
        },
        'expired-callback': fail,
        'error-callback': fail,
        'timeout-callback': fail,
      })
      widget = { api, id }
    }).catch(fail)

    return () => {
      active = false
      publishToken(null)
      if (widget) widget.api.remove(widget.id)
    }
  }, [siteKey, language, colorScheme, attempt, refreshing])

  async function retry() {
    setRefreshing(true)
    setPhase('loading')
    try {
      await reload()
    } finally {
      setAttempt((value) => value + 1)
      setRefreshing(false)
    }
  }

  const retrying = refreshing || (Boolean(siteKey) && phase === 'loading' && attempt > 0)

  return (
    <div className='flex min-w-0 flex-col items-center gap-2'>
      {siteKey && <div ref={container} className='flex w-full justify-center' />}
      {!siteKey && <p className='text-sm text-danger' role='alert'>{t('站点尚未配置人机验证站点密钥')}</p>}
      {phase === 'error' && <p className='text-sm text-danger' role='alert'>{t('人机验证失败或已过期')}</p>}
      {(!siteKey || phase === 'error' || retrying) && (
        <PendingButton
          type='button'
          size='sm'
          variant='tertiary'
          isPending={retrying}
          onPress={() => void retry()}
        >
          {t('重新验证')}
        </PendingButton>
      )}
    </div>
  )
}

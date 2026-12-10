import { Suspense, useRef, useState, type SyntheticEvent } from 'react'
import { Button, Card, Form, Input, Label, TextField, toast } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { Link, matchPath, NavLink, Outlet, useLocation } from 'react-router'
import { topUp } from '../../api/user'
import { ROLE_ADMIN } from '../../constants/roles'
import { useAuth } from '../../contexts/auth'
import { useStatus } from '../../contexts/status'
import { formatAmount } from '../../lib/amount'
import { ADMIN_REDEMPTION_PATH, TOPUP_PATH } from '../../routes/consolePaths'

const CENTER_LINK = 'inline-flex min-h-9 items-center rounded-full px-3.5 py-1.5 text-sm font-medium text-muted transition-colors hover:bg-default/60 hover:text-foreground aria-[current=page]:bg-default aria-[current=page]:text-foreground'

export function TopUpLayout() {
  const { t } = useTranslation()
  const { user } = useAuth()
  const { pathname } = useLocation()

  return (
    <>
      {(user?.role ?? 0) >= ROLE_ADMIN && (
        <nav aria-label={t('充值中心')} className='flex flex-wrap gap-1'>
          <Link to={TOPUP_PATH} aria-current={matchPath(TOPUP_PATH, pathname) ? 'page' : undefined} className={CENTER_LINK}>{t('账户充值')}</Link>
          <NavLink to={ADMIN_REDEMPTION_PATH} className={CENTER_LINK}>{t('兑换码管理')}</NavLink>
        </nav>
      )}
      <Suspense fallback={null}>
        <Outlet />
      </Suspense>
    </>
  )
}

function getPurchaseUrl(link: string | undefined) {
  if (!link?.trim()) return null
  try {
    const url = new URL(link, window.location.href)
    return url.protocol === 'http:' || url.protocol === 'https:' ? url : null
  } catch {
    return null
  }
}

function createTransactionId() {
  if (typeof crypto.randomUUID === 'function') return crypto.randomUUID()

  // randomUUID 需要安全上下文，普通 HTTP 部署可用 getRandomValues 生成同格式的 UUID。
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 0x0f) | 0x40
  bytes[8] = (bytes[8] & 0x3f) | 0x80
  const hex = Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}

export function TopUpPage() {
  const { t } = useTranslation()
  const { user, profile, profileError, refreshingProfile, refresh } = useAuth()
  const { status, loading: statusLoading, error: statusError } = useStatus()
  const [code, setCode] = useState('')
  const [pending, setPending] = useState(false)
  const [pasting, setPasting] = useState(false)
  const submitting = useRef(false)

  const purchaseUrl = getPurchaseUrl(status?.top_up_link)
  const openPurchase = () => {
    if (!purchaseUrl || !user) return
    purchaseUrl.searchParams.set('username', user.username)
    purchaseUrl.searchParams.set('user_id', String(user.id))
    purchaseUrl.searchParams.set('transaction_id', createTransactionId())
    window.open(purchaseUrl.href, '_blank', 'noopener,noreferrer')
  }

  const pasteCode = async () => {
    setPasting(true)
    try {
      const text = (await navigator.clipboard.readText()).trim()
      if (text) setCode(text)
      else toast.danger(t('剪贴板没有可粘贴的内容'))
    } catch {
      toast.danger(t('无法访问剪贴板，请手动粘贴'))
    } finally {
      setPasting(false)
    }
  }

  const redeem = async (event: SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault()
    const key = code.trim()
    if (!key || submitting.current || pasting) return

    submitting.current = true
    setPending(true)
    try {
      const amount = await topUp(key)
      setCode('')
      toast.success(t('充值成功，到账 {{quota}}', { quota: formatAmount(amount, status?.display_currency) }))
      void refresh({ afterWrite: true })
    } catch (err) {
      toast.danger(t((err instanceof Error && err.message) || '兑换失败，请重试'))
    } finally {
      submitting.current = false
      setPending(false)
    }
  }

  return (
    <div className='grid grid-cols-1 gap-3 sm:grid-cols-2'>
      <Card className='min-w-0 gap-4 rounded-2xl p-4'>
        <Card.Header>
          <Card.Title>{t('获取兑换码')}</Card.Title>
        </Card.Header>
        <Card.Content className='flex flex-1 flex-col gap-2'>
          <dl className='flex flex-col gap-1' aria-live='polite'>
            <dt className='text-sm text-muted'>{t('当前余额')}</dt>
            <dd className='text-3xl font-semibold tabular-nums'>
              {profile?.balance === undefined ? '—' : formatAmount(profile.balance, status?.display_currency)}
            </dd>
          </dl>
          <p className='text-sm text-muted tabular-nums'>
            {t('已使用 {{quota}}', { quota: profile?.spent_amount === undefined ? '—' : formatAmount(profile.spent_amount, status?.display_currency) })}
          </p>
          {profileError && (
            <div className='flex flex-wrap items-center gap-2'>
              <p role='alert' className='text-sm text-danger'>{profileError === true ? t('无法获取余额') : profileError}</p>
              <Button size='sm' variant='outline' isPending={refreshingProfile} onPress={() => void refresh()}>{t('重试')}</Button>
            </div>
          )}
        </Card.Content>
        <Card.Footer className='flex flex-col items-stretch gap-2'>
          {!purchaseUrl && (
            <p className='min-h-5 text-sm text-muted'>
              {!statusLoading && (
                statusError ? t('无法读取站点充值配置') : status?.top_up_link?.trim() ? t('充值链接无效') : t('站点暂未配置充值链接')
              )}
            </p>
          )}
          <Button variant='outline' fullWidth isDisabled={!purchaseUrl || !user} onPress={openPurchase}>
            {t('立即获取兑换码')}
          </Button>
        </Card.Footer>
      </Card>

      <Card className='min-w-0 gap-4 rounded-2xl p-4'>
        <Card.Header>
          <Card.Title>{t('兑换码充值')}</Card.Title>
        </Card.Header>
        <Card.Content className='flex flex-1 flex-col'>
          <Form className='flex flex-1 flex-col gap-4' onSubmit={redeem}>
            <div className='flex items-end gap-2'>
              <TextField className='min-w-0 flex-1' isRequired isDisabled={pending || pasting} name='key' value={code} onChange={setCode}>
                <Label>{t('充值兑换码')}</Label>
                <Input
                  fullWidth
                  autoComplete='off'
                  spellCheck={false}
                  placeholder={t('请输入兑换码')}
                  onPaste={(event) => {
                    event.preventDefault()
                    setCode(event.clipboardData.getData('text/plain').trim())
                  }}
                />
              </TextField>
              <Button className='shrink-0' type='button' variant='outline' isDisabled={pending} isPending={pasting} onPress={() => void pasteCode()}>
                {t('粘贴')}
              </Button>
            </div>
            <Button className='mt-auto' type='submit' variant='primary' fullWidth isDisabled={!code.trim() || pasting} isPending={pending}>
              {t('立即兑换')}
            </Button>
          </Form>
        </Card.Content>
      </Card>
    </div>
  )
}

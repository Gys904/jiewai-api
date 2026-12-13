import { useEffect, useRef, useState, type SyntheticEvent } from 'react'
import type { TFunction } from 'i18next'
import { useTranslation } from 'react-i18next'
import { Button, Card, Description, FieldError, Form, Input, Label, ListBox, Radio, RadioGroup, Select, Switch, TextArea, TextField, toast } from '@heroui/react'
import { useNavigate } from 'react-router'
import { getOptions, updateOption } from '../../../api/options'
import { PendingButton } from '../../../components/common/PendingButton'
import { SystemUpdateCard } from '../../../components/common/SystemUpdates'
import { useStatus } from '../../../contexts/status'
import { amountText, parseAmount } from '../../../lib/amount'
import { getWebUrl } from '../../../lib/webUrl'
import { ADMIN_SETTING_PATH, SETTING_SECTIONS, type SettingSection } from '../../../routes/consolePaths'
import { AdminConfirm, AdminNotice } from '../../user/AdminControls'
import { LogMaintenance } from './LogMaintenance'
import { RatioGroup } from './RatioGroup'
import { adminSections, billingScopes, currencies, customCurrencyPrefix, type OptionCard, type OptionField } from './schema'

type LocalizedMessage = (t: TFunction) => string
type Options = Record<string, string>
type OptionUpdate = { field: OptionField; value: string }

const fieldColumns = {
  2: '@lg:grid-cols-2',
  3: '@lg:grid-cols-2 @4xl:grid-cols-3',
}

function normalize(field: OptionField, value: string): string | LocalizedMessage {
  const text = value.trim()
  switch (field.kind) {
    case 'content':
      return value
    case 'domains': {
      const domains = text.split(/[\s,]+/).filter(Boolean)
      if (domains.some((domain) => !/^[\p{L}\d.-]+$/u.test(domain))) {
        return (t) => t('请填写邮箱域名，例如 example.com。')
      }
      return [...new Set(domains)].join(',')
    }
    case 'amount': {
      const amount = parseAmount(text)
      if (amount === undefined || amount < 0n) return (t) => t('请输入大于或等于 0 的金额（最多 8 位小数）。')
      return amountText(amount)
    }
    case 'token-count': {
      const count = /^[+-]?\d+$/.test(text) ? BigInt(text) : undefined
      if (count === undefined || count < 0n || count > 9_223_372_036_854_775_807n) {
        return (t) => t('预扣 Token 缓冲量须为非负整数。')
      }
      return count.toString()
    }
    case 'integer':
    case 'decimal': {
      const number = Number(text)
      const integer = field.kind === 'integer'
      if (!text || !Number.isFinite(number) || (integer && (!/^\d+$/.test(text) || !Number.isSafeInteger(number)))) {
        return (t) => integer ? t('请输入有效整数。') : t('请输入有效数字。')
      }
      const minimum = field.minimum ?? 0
      if (number < minimum) return (t) => t('数值不能小于 {{minimum}}。', { minimum })
      const maximum = field.maximum
      if (maximum !== undefined && number > maximum) return (t) => t('数值不能大于 {{maximum}}。', { maximum })
      return String(number)
    }
    case 'url': {
      if (!text) return ''
      const absolute = /^https?:\/\//i.test(text)
      const relative = /^\/(?!\/)/.test(text) && !field.trimTrailingSlash
      if ((!absolute && !relative) || !getWebUrl(text)) return (t) => t('请输入有效的 HTTP 或 HTTPS 地址。')
      return field.trimTrailingSlash ? text.replace(/\/+$/, '') : text
    }
    case 'currency': {
      if (!text.startsWith(customCurrencyPrefix)) return text
      const unit = text.slice(customCurrencyPrefix.length).trim()
      if (!unit || /[\r\n]/.test(unit)) return (t) => t('请输入单行的自定义单位名称。')
      return `${customCurrencyPrefix}${unit}`
    }
    default:
      return text
  }
}

function SettingField({ field, value, unit, error, isDisabled, onChange }: {
  field: OptionField
  value: string
  unit?: string
  error?: string
  isDisabled: boolean
  onChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const fieldLabel = t(field.label)
  const label = field.kind === 'amount' && unit ? t('{{label}}（{{unit}}）', { label: fieldLabel, unit }) : fieldLabel
  const fieldClass = field.wide ? 'col-span-full min-w-0' : 'min-w-0'

  if (field.kind === 'switch') {
    return (
      <Switch
        className={`${fieldClass} rounded-xl bg-surface-secondary px-3 py-2`}
        isSelected={value === 'true'} isDisabled={isDisabled}
        onChange={(selected) => onChange(String(selected))}
      >
        <Switch.Content className='min-h-7 w-full justify-between'>
          <span className='min-w-0 wrap-anywhere'>{label}</span>
          <Switch.Control><Switch.Thumb /></Switch.Control>
        </Switch.Content>
        {field.description && <Description className='ps-0'>{t(field.description)}</Description>}
      </Switch>
    )
  }

  const description = field.description && <Description>{t(field.description)}</Description>
  if (field.kind === 'currency' || field.kind === 'billing-scope') {
    const choices = field.kind === 'currency' ? currencies : billingScopes
    const customCurrency = field.kind === 'currency' && value.startsWith(customCurrencyPrefix)
    const selected = customCurrency ? 'CUSTOM' : value
    return (
      <RadioGroup className={`${fieldClass} gap-2`} value={selected} isDisabled={isDisabled} onChange={(choice) => {
        if (choice !== selected) onChange(choice === 'CUSTOM' ? customCurrencyPrefix : choice)
      }}>
        <Label>{label}</Label>
        <div className='flex flex-wrap items-center gap-x-4 gap-y-2'>
          {choices.map((choice) => (
            <div key={choice.id} className='flex min-w-0 items-center gap-2'>
              <Radio className='mt-0 shrink-0' value={choice.id}>
                <Radio.Content>
                  <Radio.Control className='rounded-full'><Radio.Indicator className='before:rounded-full' /></Radio.Control>
                  {t(choice.label)}
                </Radio.Content>
              </Radio>
              {choice.id === 'CUSTOM' && (
                <TextField
                  className='w-36 min-w-0' name={field.key}
                  value={customCurrency ? value.slice(customCurrencyPrefix.length) : ''}
                  onChange={(unit) => onChange(`${customCurrencyPrefix}${unit}`)}
                  isDisabled={isDisabled || !customCurrency} isInvalid={customCurrency && Boolean(error)} isRequired={customCurrency}
                >
                  <Label className='sr-only'>{t('自定义单位名称')}</Label>
                  <Input fullWidth autoComplete='off' placeholder={t('例如积分')} />
                  {customCurrency && error && <FieldError>{error}</FieldError>}
                </TextField>
              )}
            </div>
          ))}
        </div>
        {description}
      </RadioGroup>
    )
  }

  const multiline = field.kind === 'content' || field.kind === 'domains'
  const inputMode = field.kind === 'integer' || field.kind === 'token-count' ? 'numeric'
    : field.kind === 'decimal' || field.kind === 'amount' ? 'decimal' : undefined
  const placeholder = field.kind === 'secret' ? t('留空保留当前凭证') : field.placeholder
  const rows = field.kind === 'domains' ? 3 : 5

  return (
    <TextField
      className={fieldClass} value={value} onChange={onChange} name={field.key}
      isDisabled={isDisabled} isInvalid={Boolean(error)} type={field.kind === 'secret' ? 'password' : 'text'}
    >
      <Label>{label}</Label>
      {multiline ? (
        <TextArea fullWidth rows={rows} spellCheck={false} placeholder={placeholder} />
      ) : (
        <Input fullWidth autoComplete={field.kind === 'secret' ? 'new-password' : 'off'} inputMode={inputMode} placeholder={placeholder} />
      )}
      {description}
      {error && <FieldError>{error}</FieldError>}
    </TextField>
  )
}

function SettingsCard({ card, options, active, onCommit }: {
  card: OptionCard
  options: Options | undefined
  active: boolean
  onCommit: (key: string, value: string) => void
}) {
  const { t } = useTranslation()
  const { status, error: statusError, reload } = useStatus()
  const [draft, setDraft] = useState<Options>({})
  const [validationError, setValidationError] = useState<{ key: string; message: LocalizedMessage }>()
  const [saveError, setSaveError] = useState<{ message: LocalizedMessage }>()
  const [confirmUpdates, setConfirmUpdates] = useState<OptionUpdate[]>()
  const [pending, setPending] = useState(false)
  const busy = useRef(false)

  function discardChanges() {
    setDraft({})
    setValidationError(undefined)
    setSaveError(undefined)
    setConfirmUpdates(undefined)
  }

  if (!active) {
    if (Object.keys(draft).length || validationError || saveError || confirmUpdates) discardChanges()
    return null
  }
  if (!options) return null

  const fields = card.groups.flatMap((group) => group.fields)
  const changed = fields.filter(({ key, defaultValue = '' }) => (
    draft[key] !== undefined && draft[key] !== (options[key] ?? defaultValue)
  ))
  const fieldsDisabled = pending || Boolean(confirmUpdates)
  const callbackUrl = card.callbackStatusKey && !statusError ? status?.[card.callbackStatusKey] : undefined

  function save(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!options || busy.current || confirmUpdates || !changed.length) return
    const form = event.currentTarget
    function markInvalid(key: string, message: LocalizedMessage) {
      setValidationError({ key, message })
      const control = form.elements.namedItem(key)
      if (control instanceof HTMLElement) control.focus()
    }
    const updates: OptionUpdate[] = []
    for (const field of changed) {
      const value = normalize(field, draft[field.key])
      if (typeof value !== 'string') {
        markInvalid(field.key, value)
        return
      }
      if (field.kind !== 'secret' || value !== '') updates.push({ field, value })
    }
    for (const { field, value } of updates) {
      const key = field.prerequisite
      if (!key || value !== 'true') continue
      const savedValue = updates.find(({ field: other }) => other.key === key)?.value ?? options[key]
      if (savedValue?.trim()) continue
      const prerequisite = fields.find((field) => field.key === key)
      markInvalid(key, (t) => t('请先填写{{field}}。', { field: t(prerequisite?.label ?? key) }))
      return
    }
    if (updates.some(({ field, value }) => field.key === 'PasswordLoginEnabled' && options[field.key] === 'true' && value === 'false')) {
      setValidationError(undefined)
      setConfirmUpdates(updates)
      return
    }
    void commit(updates)
  }

  async function commit(updates: OptionUpdate[]) {
    if (!options || busy.current) return
    busy.current = true
    setPending(true)
    setValidationError(undefined)
    setSaveError(undefined)
    let saved = 0
    let refreshStatus = false
    try {
      // 先关闭开关，再保存参数，最后启用依赖新参数的开关。
      const order = ({ field, value }: OptionUpdate) => field.kind === 'switch' ? (value === 'false' ? 0 : 2) : 1
      for (const { field, value } of updates.toSorted((a, b) => order(a) - order(b))) {
        try {
          await updateOption(field.key, value)
        } catch (error) {
          const reason = error instanceof Error ? error.message : '保存设置失败。'
          const message = (translate: TFunction) => {
            const detail = translate('{{field}}：{{reason}}', { field: translate(field.label), reason: translate(reason) })
            return saved ? translate('已保存 {{amount}} 项。其余设置未保存。{{reason}}', { amount: saved, reason: detail }) : detail
          }
          if (saved > 0) setSaveError({ message })
          toast.danger(message(t))
          return
        }
        if (field.kind !== 'secret') onCommit(field.key, value)
        setDraft((current) => {
          const next = { ...current }
          delete next[field.key]
          return next
        })
        if (field.refreshStatus) refreshStatus = true
        saved++
      }
      toast.success(saved ? t('已保存设置。') : t('没有需要保存的设置。'))
    } finally {
      if (refreshStatus) void reload()
      busy.current = false
      setPending(false)
      setConfirmUpdates(undefined)
    }
  }

  return (
    <Card className={`@container min-w-0 gap-4 rounded-2xl border border-border sm:p-5 ${card.fullWidth ? '@4xl:col-span-2' : ''}`}>
      <Card.Header className='flex-row flex-wrap items-start justify-between gap-x-4 gap-y-2'>
        <div className='min-w-0 flex-1 basis-36 space-y-1'>
          <Card.Title className='text-base font-semibold'>{t(card.title)}</Card.Title>
          {card.description && <Card.Description>{t(card.description)}</Card.Description>}
        </div>
        {card.link && (
          <a href={card.link.href} target='_blank' rel='noopener noreferrer' className='rounded-sm text-sm underline decoration-muted underline-offset-4 hover:decoration-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus'>
            {t(card.link.label)}
          </a>
        )}
      </Card.Header>
      <Form className='flex min-w-0 flex-1 flex-col gap-4' validationBehavior='aria' onSubmit={save}>
        <Card.Content className='min-w-0 gap-4'>
          {card.callbackStatusKey && (
            <div className='flex min-w-0 flex-wrap items-center gap-3 rounded-xl bg-surface-secondary px-3 py-2'>
              <div className='min-w-0 flex-1 basis-48'>
                <p className='text-xs font-medium text-muted'>{t('回调地址')}</p>
                {callbackUrl ? <code className='block wrap-anywhere text-sm select-all'>{callbackUrl}</code> : (
                  <p className='text-sm text-muted'>
                    {t(statusError ? '无法加载站点配置' : status ? '请先在「站点与内容」中保存有效的外部访问地址。' : '加载中…')}
                  </p>
                )}
              </div>
              {callbackUrl && (
                <Button size='sm' type='button' variant='outline' aria-label={t('复制{{name}}', { name: t('回调地址') })} onPress={async () => {
                  try {
                    await navigator.clipboard.writeText(callbackUrl)
                    toast.success(t('回调地址已复制。'))
                  } catch {
                    toast.danger(t('无法复制回调地址，请选中地址后手动复制。'))
                  }
                }}>{t('复制')}</Button>
              )}
            </div>
          )}
          <div className={`grid gap-5 ${card.splitGroups ? '@3xl:grid-cols-2' : ''}`}>
            {card.groups.map((group) => (
              <fieldset key={group.fields[0].key} className='min-w-0'>
                {group.title && <legend className='mb-2 text-sm font-semibold'>{t(group.title)}</legend>}
                <div className={`grid grid-cols-1 items-start gap-x-4 gap-y-3 ${group.columns ? fieldColumns[group.columns] : ''}`}>
                  {group.fields.map((field) => (
                    <SettingField
                      key={field.key} field={field} value={draft[field.key] ?? options[field.key] ?? field.defaultValue ?? ''}
                      unit={status?.display_currency}
                      error={validationError?.key === field.key ? validationError.message(t) : undefined}
                      isDisabled={fieldsDisabled}
                      onChange={(value) => {
                        setDraft((current) => ({ ...current, [field.key]: value }))
                        setValidationError(undefined)
                      }}
                    />
                  ))}
                </div>
              </fieldset>
            ))}
          </div>
          {saveError && <p className='wrap-anywhere text-sm text-danger'>{saveError.message(t)}</p>}
        </Card.Content>
        <Card.Footer className='flex-wrap justify-end gap-2 border-t border-separator pt-3'>
          <p role='status' className='me-auto min-w-0 wrap-anywhere text-xs text-muted empty:hidden'>
            {pending ? t('正在保存设置…') : changed.length > 0 ? t('{{count}} 项未保存', { count: changed.length }) : ''}
          </p>
          <Button size='sm' type='button' variant='tertiary' isDisabled={fieldsDisabled || !changed.length} onPress={discardChanges}>
            {t('放弃更改')}
          </Button>
          <PendingButton
            size='sm' type='submit' variant={changed.length ? 'primary' : 'outline'}
            isPending={pending} isDisabled={!changed.length || Boolean(confirmUpdates)}
          >{t(card.saveLabel ?? '保存设置')}</PendingButton>
        </Card.Footer>
      </Form>
      {confirmUpdates && (
        <AdminConfirm
          title={t('禁用密码登录？')}
          description={t('禁用密码登录后，未绑定其他登录方式的用户（包括管理员）将无法登录。')}
          action={t('确认禁用')}
          danger={false}
          pending={pending}
          onClose={() => { if (!busy.current) setConfirmUpdates(undefined) }}
          onConfirm={() => void commit(confirmUpdates)}
        />
      )}
    </Card>
  )
}

export function AdminSettings({ section }: { section: SettingSection }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [options, setOptions] = useState<Options>()
  const [error, setError] = useState<{ attempt: number; message: string }>()
  const [attempt, setAttempt] = useState(0)

  function commitOption(key: string, value: string) {
    setOptions((current) => current && { ...current, [key]: value })
  }

  useEffect(() => {
    const controller = new AbortController()
    getOptions(controller.signal).then((result) => {
      if (controller.signal.aborted) return
      setOptions(result)
      setError(undefined)
    }).catch((cause: unknown) => {
      if (controller.signal.aborted) return
      const message = cause instanceof Error && cause.message ? cause.message : '无法加载系统设置。'
      setError({ attempt, message })
    })
    return () => controller.abort()
  }, [attempt])

  return (
    <section aria-label={t('系统设置')} className='@container flex w-full min-w-0 flex-col gap-5'>
      <Select
        aria-label={t('系统设置')} className='w-full lg:hidden' value={section}
        onChange={(key) => { if (typeof key === 'string' && key !== section) void navigate(`${ADMIN_SETTING_PATH}/${key}`) }}
      >
        <Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger>
        <Select.Popover>
          <ListBox>
            {SETTING_SECTIONS.map(({ id, label }) => (
              <ListBox.Item key={id} id={id} textValue={t(label)}>{t(label)}<ListBox.ItemIndicator /></ListBox.Item>
            ))}
          </ListBox>
        </Select.Popover>
      </Select>
      {section === 'logs' && <SystemUpdateCard />}
      {error && (
        <div className='flex flex-wrap items-center gap-3'>
          <AdminNotice>{t(error.message)}</AdminNotice>
          <Button size='sm' variant='outline' isDisabled={error.attempt !== attempt} onPress={() => setAttempt((value) => value + 1)}>
            {t('重新加载')}
          </Button>
        </div>
      )}
      {!options && !error && <p role='status' className='text-sm text-muted'>{t('正在加载系统设置…')}</p>}
      {/* 仅当前页显示表单，已提交的请求可以继续完成。 */}
      {SETTING_SECTIONS.map(({ id }) => (
        <div key={id} className={section === id && (options || id === 'logs') ? 'grid grid-cols-1 gap-5 @4xl:grid-cols-2' : 'hidden'}>
          {adminSections[id].map((card) => (
            <SettingsCard key={card.id} card={card} options={options} active={section === id} onCommit={commitOption} />
          ))}
          {id === 'billing' && <RatioGroup options={options} active={section === id} onCommit={commitOption} />}
          {id === 'logs' && <LogMaintenance active={section === id} />}
        </div>
      ))}
    </section>
  )
}

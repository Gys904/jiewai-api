import { useEffect, useRef, useState, type SyntheticEvent } from 'react'
import { Button, Card, FieldError, Form, Input, Label, ListBox, Select, TextField, toast } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import {
  LOG_CATEGORIES, MAX_LOG_RETENTION_DAYS, deleteHistoryLogs, findRequestFailures, getLogRetention, saveLogRetention,
  type LogCategory, type LogRetention,
} from '../../../api/options'
import { DateTimePicker } from '../../../components/common/DateTimePicker'
import { PendingButton } from '../../../components/common/PendingButton'
import { SearchInput } from '../../../components/common/SearchFilters'
import { hasIncompleteDateTime } from '../../../lib/dateTime'
import { formatNumber, formatTime } from '../../../lib/format'
import { i18n } from '../../../locales'
import { LOG_CATEGORY_LABELS } from '../../../routes/consolePaths'
import type { LogEntry, LogOutcome } from '../../../types/api'
import { AdminConfirm } from '../../user/AdminControls'

function reportError(title: string, cause: unknown) {
  toast.danger(i18n.t(title), {
    description: cause instanceof Error && cause.message ? i18n.t(cause.message) : undefined,
  })
}

function LogRetentionCard({ active }: { active: boolean }) {
  const { t } = useTranslation()
  const [saved, setSaved] = useState<LogRetention>()
  const [draft, setDraft] = useState<Partial<Record<LogCategory, string>>>({})
  const [invalid, setInvalid] = useState<LogCategory>()
  const [attempt, setAttempt] = useState(0)
  const [loadFailed, setLoadFailed] = useState(false)
  const [pending, setPending] = useState(false)
  const saving = useRef(false)

  useEffect(() => {
    if (!active || saved) return
    const controller = new AbortController()
    getLogRetention(controller.signal).then((days) => {
      if (!controller.signal.aborted) setSaved(days)
    }).catch((cause: unknown) => {
      if (controller.signal.aborted) return
      setLoadFailed(true)
      reportError('无法加载日志保留设置。', cause)
    })
    return () => controller.abort()
  }, [active, attempt, saved])

  if (!active) {
    if (Object.keys(draft).length) setDraft({})
    if (invalid) setInvalid(undefined)
    if (loadFailed) setLoadFailed(false)
    return null
  }

  const changed = LOG_CATEGORIES.filter((category) => draft[category] !== undefined)
  const validationMessage = t('日志保留天数必须是 0 到 {{max}} 的整数。', { max: MAX_LOG_RETENTION_DAYS })

  function changeDays(category: LogCategory, value: string) {
    setDraft((current) => {
      const next = { ...current }
      if (value === String(saved?.[category])) delete next[category]
      else next[category] = value
      return next
    })
    if (category === invalid) setInvalid(undefined)
  }

  async function save(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!saved || saving.current || !changed.length) return
    const next = { ...saved }
    for (const category of changed) {
      const value = draft[category]?.trim() ?? ''
      const days = Number(value)
      if (!/^\d+$/.test(value) || !Number.isSafeInteger(days) || days > MAX_LOG_RETENTION_DAYS) {
        setInvalid(category)
        const field = event.currentTarget.elements.namedItem(category)
        if (field instanceof HTMLElement) field.focus()
        toast.warning(validationMessage)
        return
      }
      next[category] = days
    }

    saving.current = true
    setPending(true)
    setInvalid(undefined)
    try {
      setSaved(await saveLogRetention(next))
      setDraft({})
      toast.success(t('已保存日志保留设置。'))
    } catch (cause) {
      reportError('无法保存日志保留设置。', cause)
    } finally {
      saving.current = false
      setPending(false)
    }
  }

  return (
    <Card className='@container min-w-0 gap-4 rounded-2xl border border-border sm:p-5 @4xl:col-span-2'>
      <Card.Header className='gap-1'>
        <Card.Title className='text-base font-semibold'>{t('日志保留期限')}</Card.Title>
        <Card.Description>{t('各类别独立设置。0 天表示保留至手动清理。系统每小时清理超过保留天数的记录。')}</Card.Description>
      </Card.Header>
      {saved ? (
        <Form className='flex min-w-0 flex-col gap-4' validationBehavior='aria' onSubmit={(event) => void save(event)}>
          <Card.Content className='grid min-w-0 gap-x-4 gap-y-3 @lg:grid-cols-2 @4xl:grid-cols-3'>
            {LOG_CATEGORIES.map((category) => (
              <TextField key={category} className='min-w-0' name={category} isDisabled={pending} isInvalid={invalid === category}
                value={draft[category] ?? String(saved[category])} onChange={(value) => changeDays(category, value)}>
                <Label>{t('{{category}}保留天数', { category: t(LOG_CATEGORY_LABELS[category]) })}</Label>
                <Input fullWidth inputMode='numeric' autoComplete='off' />
                {invalid === category && <FieldError>{validationMessage}</FieldError>}
              </TextField>
            ))}
          </Card.Content>
          <Card.Footer className='flex-wrap justify-end gap-2 border-t border-separator pt-3'>
            <p role='status' className='me-auto min-w-0 wrap-anywhere text-xs text-muted empty:hidden'>
              {pending ? t('正在保存设置…') : changed.length > 0 ? t('{{count}} 项未保存', { count: changed.length }) : ''}
            </p>
            <Button type='button' size='sm' variant='tertiary' isDisabled={pending || !changed.length} onPress={() => {
              setDraft({})
              setInvalid(undefined)
            }}>{t('放弃更改')}</Button>
            <PendingButton type='submit' size='sm' variant={changed.length ? 'primary' : 'outline'} isPending={pending} isDisabled={!changed.length}>
              {t('保存保留期限')}
            </PendingButton>
          </Card.Footer>
        </Form>
      ) : (
        <Card.Content>
          {loadFailed ? (
            <Button size='sm' variant='outline' onPress={() => {
              setLoadFailed(false)
              setAttempt((value) => value + 1)
            }}>{t('重新加载')}</Button>
          ) : <p role='status' className='text-sm text-muted'>{t('加载中…')}</p>}
        </Card.Content>
      )}
    </Card>
  )
}

function LogCleanup({ active }: { active: boolean }) {
  const { t } = useTranslation()
  const [category, setCategory] = useState<LogCategory | null>(null)
  const [timestamp, setTimestamp] = useState<number | null>(null)
  const [confirmation, setConfirmation] = useState<{ category: LogCategory; timestamp: number }>()
  const [pending, setPending] = useState(false)
  const cutoffField = useRef<HTMLDivElement>(null)
  const cleaning = useRef(false)

  if (!active) {
    if (category !== null) setCategory(null)
    if (timestamp !== null) setTimestamp(null)
    if (confirmation) setConfirmation(undefined)
    return null
  }

  async function clean() {
    if (!confirmation || cleaning.current) return
    cleaning.current = true
    setPending(true)
    try {
      const deleted = await deleteHistoryLogs(confirmation.category, confirmation.timestamp)
      setConfirmation(undefined)
      setTimestamp(null)
      toast.success(t('已清理 {{amount}} 条日志。', { amount: formatNumber(deleted) }))
    } catch (cause) {
      reportError('清理失败，请重试。', cause)
    } finally {
      cleaning.current = false
      setPending(false)
    }
  }

  const fieldsDisabled = pending || Boolean(confirmation)
  return (
    <Card className='min-w-0 gap-4 rounded-2xl border border-danger/25 sm:p-5'>
      <Card.Header className='gap-1'>
        <Card.Title className='text-base font-semibold'>{t('清理历史日志')}</Card.Title>
        <Card.Description>{t('删除全站所选类别中严格早于截止时间的记录。')}</Card.Description>
      </Card.Header>
      <Card.Content className='gap-3'>
        <Select className='min-w-0' value={category} isDisabled={fieldsDisabled} placeholder={t('请选择日志类别。')}
          onChange={(value) => setCategory(LOG_CATEGORIES.find((key) => key === value) ?? null)}>
          <Label>{t('日志类别')}</Label>
          <Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger>
          <Select.Popover>
            <ListBox>
              {LOG_CATEGORIES.map((key) => (
                <ListBox.Item key={key} id={key} textValue={t(LOG_CATEGORY_LABELS[key])}>{t(LOG_CATEGORY_LABELS[key])}<ListBox.ItemIndicator /></ListBox.Item>
              ))}
            </ListBox>
          </Select.Popover>
        </Select>
        <DateTimePicker ref={cutoffField} name='cutoff' label={t('截止时间')} granularity='minute' value={timestamp}
          onChange={setTimestamp} isDisabled={fieldsDisabled} />
      </Card.Content>
      <Card.Footer className='justify-end border-t border-separator pt-3'>
        <Button size='sm' variant='danger-soft' isDisabled={fieldsDisabled || !category || timestamp === null} onPress={() => {
          if (!category || timestamp === null) return
          if (!Number.isSafeInteger(timestamp) || timestamp <= 0 || hasIncompleteDateTime(cutoffField.current)) {
            toast.warning(t('请选择有效的截止时间。'))
            return
          }
          setConfirmation({ category, timestamp })
        }}>{t('清理历史日志')}</Button>
      </Card.Footer>
      {confirmation && (
        <AdminConfirm title={t('清理历史日志')}
          description={t('确定删除全站 {{time}} 之前的「{{category}}」吗？此操作无法撤销。', {
            category: t(LOG_CATEGORY_LABELS[confirmation.category]), time: formatTime(confirmation.timestamp),
          })}
          action={t('确认清理')} danger pending={pending}
          onClose={() => { if (!cleaning.current) setConfirmation(undefined) }} onConfirm={() => void clean()} />
      )}
    </Card>
  )
}

const OUTCOME_LABELS: Record<LogOutcome, string> = {
  succeeded: '成功', failed: '失败', canceled: '已取消', incomplete: '未完成',
}

type Failure = Pick<LogEntry, 'outcome' | 'http_status' | 'error_code' | 'error_message'>

function FailureSummary({ failure }: { failure: Failure }) {
  const { t } = useTranslation()
  return (
    <div className='min-w-0 space-y-1'>
      <dl className='flex flex-wrap gap-x-3 gap-y-1 text-xs text-muted'>
        {failure.outcome && OUTCOME_LABELS[failure.outcome] && (
          <div className='flex gap-1'><dt>{t('执行状态')}</dt><dd className='text-foreground'>{t(OUTCOME_LABELS[failure.outcome])}</dd></div>
        )}
        {!!failure.http_status && (
          <div className='flex gap-1'><dt>{t('HTTP 状态码')}</dt><dd className='text-foreground tabular-nums'>{failure.http_status}</dd></div>
        )}
        {failure.error_code && (
          <div className='flex min-w-0 flex-wrap gap-1'><dt>{t('错误代码')}</dt><dd className='min-w-0 wrap-anywhere text-foreground'><code>{failure.error_code}</code></dd></div>
        )}
      </dl>
      {failure.error_message && <p className='wrap-anywhere whitespace-pre-wrap text-sm'>{failure.error_message}</p>}
    </div>
  )
}

function RequestFailureRow({ log }: { log: LogEntry }) {
  const { t } = useTranslation()
  const attempts = (log.attempts ?? []).map((attempt, index) => ({ attempt, number: index + 1 }))
    .filter(({ attempt }) => attempt.outcome !== 'succeeded')
  return (
    <li className='min-w-0 space-y-2 rounded-xl bg-surface-secondary p-3'>
      <div className='flex flex-wrap items-baseline gap-x-3 gap-y-1 text-sm'>
        <p className='font-medium tabular-nums'>{formatTime(log.created_at)}</p>
        {log.model_name && <p className='min-w-0 wrap-anywhere text-muted'>{log.model_name}</p>}
      </div>
      <FailureSummary failure={log} />
      {attempts.map(({ attempt, number }) => (
        <div key={number} className='space-y-1 border-t border-separator pt-2'>
          <div className='flex flex-wrap items-baseline gap-x-2 gap-y-1 text-xs'>
            <p className='font-medium'>{t('第 {{number}} 次尝试', { number })}</p>
            {(attempt.channel_name || attempt.channel_id > 0) && (
              <p className='min-w-0 wrap-anywhere text-muted'>{attempt.channel_name || `${t('渠道 ID')} ${attempt.channel_id}`}</p>
            )}
          </div>
          <FailureSummary failure={attempt} />
        </div>
      ))}
    </li>
  )
}

type Lookup = { id: string }
type LookupResult = { request: Lookup; rows: LogEntry[] } | { request: Lookup; failed: true }

function RequestErrors({ active }: { active: boolean }) {
  const { t } = useTranslation()
  const [text, setText] = useState('')
  const [lookup, setLookup] = useState<Lookup>()
  const [result, setResult] = useState<LookupResult>()
  const current = result?.request === lookup ? result : undefined
  const loading = Boolean(lookup && !current)

  useEffect(() => {
    if (!active || !lookup) return
    const controller = new AbortController()
    findRequestFailures(lookup.id, controller.signal).then((rows) => {
      if (!controller.signal.aborted) setResult({ request: lookup, rows })
    }).catch((cause: unknown) => {
      if (controller.signal.aborted) return
      setResult({ request: lookup, failed: true })
      reportError('无法查询请求错误。', cause)
    })
    return () => controller.abort()
  }, [active, lookup])

  function clearLookup() {
    setLookup(undefined)
    setResult(undefined)
  }

  if (!active) {
    if (text) setText('')
    if (lookup || result) clearLookup()
    return null
  }

  function lookupErrors(id: string) {
    if (!id || (loading && id === lookup?.id)) return
    setText(id)
    setLookup({ id })
  }

  return (
    <Card className='min-w-0 gap-4 rounded-2xl border border-border sm:p-5 @4xl:col-span-2'>
      <Card.Header className='gap-1'>
        <Card.Title className='text-base font-semibold'>{t('请求错误查询')}</Card.Title>
        <Card.Description>{t('按完整请求 ID 查看已保存的脱敏错误摘要，包括重试前的失败尝试。')}</Card.Description>
      </Card.Header>
      <Card.Content className='min-w-0 gap-3'>
        <div className='flex min-w-0 flex-col gap-1'>
          <span aria-hidden className='text-sm font-medium text-foreground'>{t('请求 ID')}</span>
          <SearchInput
            label={t('请求 ID')} placeholder={t('完整请求 ID')} value={text}
            onChange={setText} onSearch={lookupErrors} onClear={clearLookup}
          />
        </div>
        {lookup && (
          <div aria-busy={loading} className='min-w-0 space-y-2 border-t border-separator pt-3'>
            <div className='flex min-w-0 flex-wrap gap-x-2 gap-y-1 text-sm'>
              <span className='text-muted'>{t('请求 ID')}</span>
              <code className='min-w-0 wrap-anywhere select-all'>{lookup.id}</code>
            </div>
            {loading ? <p role='status' className='text-sm text-muted'>{t('加载中…')}</p>
              : current && 'failed' in current ? <p role='status' className='text-sm text-muted'>{t('请重新查询。')}</p>
                : current?.rows.length ? (
                  <ul className='min-w-0 space-y-2'>{current.rows.map((log, index) => <RequestFailureRow key={log.id || index} log={log} />)}</ul>
                ) : <p role='status' className='text-sm text-muted'>{t('未找到该请求的错误记录。')}</p>}
          </div>
        )}
      </Card.Content>
    </Card>
  )
}

export function LogMaintenance({ active }: { active: boolean }) {
  return (
    <>
      <LogCleanup active={active} />
      <LogRetentionCard active={active} />
      <RequestErrors active={active} />
    </>
  )
}

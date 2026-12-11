import { Fragment, useEffect, useMemo, useState, type ReactNode, type SyntheticEvent } from 'react'
import { Button, Chip, Modal, Tooltip, toast, type SortDescriptor } from '@heroui/react'
import type { TFunction } from 'i18next'
import { Copy, Eye } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { getLogStat, listLogs, type LogQuery, type LogScope } from '../../api/log'
import { DataTable as Table, DataTablePagination } from '../../components/common/DataTable'
import { DateTimeRangeFilter } from '../../components/common/DateTimePicker'
import { TableLoading } from '../../components/common/LoadingState'
import { FilterSelect, SearchFilterBar, SearchInput } from '../../components/common/SearchFilters'
import { TableEmptyState } from '../../components/common/TableEmptyState'
import { useAuth } from '../../contexts/auth'
import { useStatus } from '../../contexts/status'
import { compareAmounts, formatAmount, parseAmount } from '../../lib/amount'
import { hasIncompleteDateTime } from '../../lib/dateTime'
import { formatNumber, formatTime, formatTokenThousands } from '../../lib/format'
import { ADMIN_CHANNEL_PATH, ADMIN_USER_PATH, LOG_CATEGORY_LABELS } from '../../routes/consolePaths'
import type { LogAttempt, LogBilling, LogBillingContext, LogBillingPrices, LogEntry, LogOutcome, LogProtocol, QuotaLogEvent, TestLogEvent, TestLogSource } from '../../types/api'
import { getProvider } from '../channel/providers'

const DEFAULT_PAGE_SIZE = 10

type LogKind = 'usage' | 'quota' | 'test'

const LOG_TYPE_CONSUME = 2

const INITIAL_QUERIES: Record<LogKind, LogQuery> = {
  usage: { type: 0, category: 'call' },
  quota: { type: 0, category: 'quota' },
  test: { type: 5 },
}

type LogColor = 'default' | 'accent' | 'success' | 'warning' | 'danger'

type LogOption<Value> = { value: Value; label: string; color?: LogColor }

const PROTOCOLS: readonly LogOption<LogProtocol>[] = [
  { value: 'openai_chat', label: 'OpenAI Chat Completions' },
  { value: 'openai_responses', label: 'OpenAI Responses' },
  { value: 'anthropic_messages', label: 'Anthropic Messages' },
  { value: 'gemini', label: 'Gemini' },
  { value: 'openai_other', label: '其他 OpenAI 接口' },
  { value: 'proxy', label: '代理转发' },
]

const OUTCOMES: readonly LogOption<LogOutcome>[] = [
  { value: 'succeeded', label: '成功', color: 'success' },
  { value: 'failed', label: '失败', color: 'danger' },
  { value: 'canceled', label: '已取消' },
  { value: 'incomplete', label: '未完成', color: 'warning' },
]

const QUOTA_TYPES: readonly LogOption<number>[] = [
  { value: 1, label: '充值', color: 'success' },
  { value: 3, label: '管理员调整', color: 'warning' },
  { value: 4, label: '系统赠送' },
]

const QUOTA_EVENTS: readonly LogOption<QuotaLogEvent>[] = [
  { value: 'redemption', label: '兑换码入账', color: 'success' },
  { value: 'admin_topup', label: '管理员充值', color: 'success' },
  { value: 'admin_adjustment', label: '管理员调整', color: 'warning' },
  { value: 'signup_bonus', label: '注册奖励' },
  { value: 'invitee_bonus', label: '受邀用户奖励' },
  { value: 'inviter_bonus', label: '邀请人奖励' },
]

const QUOTA_FILTERS: readonly LogOption<number | QuotaLogEvent>[] = [
  { value: 1, label: '全部充值' },
  { value: 3, label: '全部管理员调整' },
  { value: 4, label: '全部系统赠送' },
  ...QUOTA_EVENTS,
]

const TEST_EVENTS: readonly LogOption<TestLogEvent>[] = [
  { value: 'channel_test', label: '渠道测试' },
  { value: 'channel_disabled', label: '渠道停用', color: 'warning' },
  { value: 'channel_enabled', label: '渠道启用', color: 'success' },
]

const TEST_SOURCES: readonly LogOption<TestLogSource>[] = [
  { value: 'manual', label: '手动' },
  { value: 'scheduled', label: '定时' },
  { value: 'automatic', label: '自动' },
]

const BILLING_STATUSES: readonly LogOption<LogBilling['status']>[] = [
  { value: 'settled', label: '已结算', color: 'success' },
  { value: 'refunded', label: '已退款', color: 'warning' },
  { value: 'failed', label: '结算失败', color: 'danger' },
  { value: 'none', label: '未计费' },
]

const BILLING_MODES = {
  tokens: '按 Token',
  request: '按次',
  ratio: '按倍率',
  images: '按图片张数',
  characters: '按字符数',
} satisfies Record<NonNullable<LogBilling['mode']>, string>

const QUANTITY_LABELS: Partial<Record<NonNullable<LogBilling['mode']>, string>> = {
  images: '图片张数',
  characters: '输入字符数',
  request: '请求次数',
}

const BILLING_PRICE_UNITS = {
  image: '{{unit}} / 张',
  million_characters: '{{unit}} / 百万字符',
  request: '{{unit}} / 次',
} satisfies Record<NonNullable<LogBillingPrices['unit']>, string>

const USAGE_SOURCES = {
  upstream: '上游报告',
  estimated: '估算',
} satisfies Record<NonNullable<LogBilling['usage_source']>, string>

type LogSearchName = 'request_id' | 'token_name' | 'model_name' | 'username' | 'channel'

type AdditionalLogSearch = Exclude<LogSearchName, 'request_id'>

const SEARCH_FIELDS: readonly { name: AdditionalLogSearch; label: string; placeholder: string }[] = [
  { name: 'token_name', label: '令牌名称', placeholder: '完整令牌名称' },
  { name: 'model_name', label: '模型名称', placeholder: '完整模型名称' },
  { name: 'channel', label: '渠道 ID', placeholder: '渠道 ID' },
  { name: 'username', label: '用户名', placeholder: '完整用户名' },
]

function showSearchField(name: AdditionalLogSearch, kind: LogKind, isAdmin: boolean) {
  switch (name) {
    case 'token_name': return kind === 'usage'
    case 'model_name': return kind !== 'quota'
    case 'username': return isAdmin && kind !== 'test'
    case 'channel': return isAdmin && kind !== 'quota'
  }
}

type LogField = 'created_at' | 'channel' | 'type' | 'model_name' | 'username' | 'token_name'
  | 'prompt_tokens' | 'completion_tokens' | 'amount' | 'elapsed_time' | 'content'

interface LogColumn {
  field: LogField
  label: string
  adminOnly?: boolean
}

const COLUMNS: Record<LogKind, readonly LogColumn[]> = {
  usage: [
    { field: 'created_at', label: '时间' },
    { field: 'username', label: '用户名', adminOnly: true },
    { field: 'channel', label: '渠道 ID', adminOnly: true },
    { field: 'model_name', label: '模型' },
    { field: 'token_name', label: '令牌名称' },
    { field: 'prompt_tokens', label: '输入 Token' },
    { field: 'completion_tokens', label: '输出 Token' },
    { field: 'amount', label: '费用' },
    { field: 'elapsed_time', label: '状态与耗时' },
  ],
  quota: [
    { field: 'created_at', label: '时间' },
    { field: 'username', label: '用户名', adminOnly: true },
    { field: 'type', label: '变动类型' },
    { field: 'amount', label: '金额变动' },
    { field: 'content', label: '说明' },
  ],
  test: [
    { field: 'created_at', label: '时间' },
    { field: 'channel', label: '渠道 ID' },
    { field: 'model_name', label: '模型' },
    { field: 'content', label: '测试结果' },
    { field: 'elapsed_time', label: '耗时' },
  ],
}

const TABLE_WIDTHS = {
  usage: { self: 'min-w-[800px]', admin: 'min-w-[1080px]' },
  quota: { self: 'min-w-[560px]', admin: 'min-w-[720px]' },
  test: { self: 'min-w-[680px]', admin: 'min-w-[680px]' },
}

const LOG_TITLES = { usage: '调用日志', quota: LOG_CATEGORY_LABELS.quota, test: '渠道测试' }

const EMPTY_STATES = {
  usage: { title: '暂无日志', description: '发起 API 调用后可在这里查看用量。' },
  quota: { title: '暂无余额记录', description: '充值、余额调整和系统赠送记录将在这里显示。' },
  test: { title: '暂无测试记录', description: '执行渠道测试后可在这里查看测试结果。' },
}

type ListError = { message: string } | { key: '日志响应格式无效' | '统计响应格式无效' | '请稍后重试' }

interface ListState {
  request: { query: LogQuery; page: number; pageSize: number }
  pages: LogEntry[][]
  error?: ListError
  lastPage?: number
}

type StatResult = { query: LogQuery } & ({ amount: string; error?: never } | { error: ListError; amount?: never })

function requestError(error: unknown): ListError {
  return error instanceof Error && error.message ? { message: error.message } : { key: '请稍后重试' }
}

function errorMessage(error: ListError, t: TFunction) {
  return 'message' in error ? error.message : t(error.key)
}

function RequestReference({ requestId, timestamp }: { requestId: string; timestamp?: number }) {
  const { t } = useTranslation()
  const [showRequestId, setShowRequestId] = useState(false)
  const isTimestamp = timestamp !== undefined
  const value = isTimestamp ? formatTime(timestamp) : requestId
  const copyLabel = isTimestamp ? t('复制请求 ID，{{timestamp}}', { timestamp: value }) : t('复制请求 ID')

  if (!requestId) return value || '—'

  const copyRequestId = async () => {
    try {
      await navigator.clipboard.writeText(requestId)
      setShowRequestId(false)
      toast.success(t('已复制请求 ID'))
    } catch {
      setShowRequestId(isTimestamp)
      toast.danger(t('复制失败，请手动复制'))
    }
  }

  return (
    <div className='flex min-w-0 flex-col items-start'>
      {isTimestamp ? (
        <Button aria-label={copyLabel} size='sm' variant='ghost' className='-ml-2 gap-1 px-2 tabular-nums' onPress={() => void copyRequestId()}>
          {value}
          <Copy aria-hidden className='size-3 text-muted' />
        </Button>
      ) : (
        <div className='flex w-full min-w-0 items-center gap-2'>
          <code className='min-w-0 flex-1 wrap-anywhere select-all'>{requestId}</code>
          <Button aria-label={copyLabel} isIconOnly size='sm' variant='ghost' className='shrink-0' onPress={() => void copyRequestId()}>
            <Copy aria-hidden className='size-4' />
          </Button>
        </div>
      )}
      {isTimestamp && showRequestId && (
        <code className='block max-w-48 text-xs wrap-anywhere whitespace-normal text-muted select-all'>{requestId}</code>
      )}
    </div>
  )
}

function optionLabel<Value extends string>(options: readonly LogOption<Value>[], value: Value, t: TFunction) {
  const label = options.find((option) => option.value === value)?.label
  return label ? t(label) : value
}

function optionChip<Value extends string | number>(options: readonly LogOption<Value>[], value: Value, t: TFunction) {
  const option = options.find((entry) => entry.value === value)
  return <Chip color={option?.color ?? 'default'} size='sm' variant='soft'><Chip.Label>{option ? t(option.label) : t('未知')}</Chip.Label></Chip>
}

function ChannelLink({ id, name }: { id: number; name?: string }) {
  return id > 0 ? (
    <Link className='text-accent underline-offset-4 hover:underline' to={`${ADMIN_CHANNEL_PATH}/edit/${id}`}>{name ? `${name} (#${id})` : id}</Link>
  ) : name || '—'
}

function callTokens(log: LogEntry, field: 'prompt_tokens' | 'completion_tokens') {
  const billing = log.billing
  if (billing) {
    const count = field === 'prompt_tokens' ? billing.input_tokens : billing.output_tokens
    // Some settlement records have no token measurement.
    return count === 0 && !billing.usage_source ? undefined : count
  }
  return log.type === LOG_TYPE_CONSUME ? log[field] : undefined
}

function callCharge(log: LogEntry) {
  if (log.billing?.status === 'failed') return undefined
  return log.billing?.settled_amount ?? (log.type === LOG_TYPE_CONSUME ? log.amount : undefined)
}

function logAmount(log: LogEntry, kind: LogKind) {
  return kind === 'usage' ? callCharge(log) : log.amount
}

function formatLogAmount(log: LogEntry, kind: LogKind, unit?: string): string {
  const amount = logAmount(log, kind)
  if (amount == null) return '—'
  const atoms = parseAmount(amount)
  if (atoms === undefined || (kind === 'quota' && atoms === 0n && !log.event)) return '—'
  const value = formatAmount(amount, unit)
  return kind === 'quota' && atoms > 0n ? `+${value}` : value
}

function logElapsed(log: LogEntry, kind: LogKind) {
  const measured = log.elapsed_time > 0 || (kind === 'test' ? log.event === 'channel_test' : !!log.outcome)
  return measured ? log.elapsed_time : undefined
}

function LogDuration({ elapsed }: { elapsed?: number }) {
  if (elapsed == null || elapsed < 0) return '—'
  const color = elapsed < 3000 ? 'success' : elapsed < 10000 ? 'warning' : 'danger'
  return <Chip color={color} size='sm' variant='soft'><Chip.Label>{formatNumber(elapsed)} ms</Chip.Label></Chip>
}

function displayedModel(log: LogEntry, isAdmin: boolean) {
  return isAdmin ? log.model_name || log.requested_model : log.requested_model || log.model_name
}

function logSortValue(log: LogEntry, field: Exclude<LogField, 'amount'>, kind: LogKind, isAdmin: boolean) {
  switch (field) {
    case 'model_name': return displayedModel(log, isAdmin)
    case 'type': return log.event || log.type
    case 'elapsed_time': return logElapsed(log, kind)
    case 'prompt_tokens':
    case 'completion_tokens': return callTokens(log, field)
    default: return log[field]
  }
}

function testContentFallback(log: LogEntry) {
  return log.event && log.outcome ? undefined : log.content
}

function logErrorText(message: string, t: TFunction) {
  const upstreamStatus = /^上游返回 HTTP (\d{3})$/.exec(message)
  return upstreamStatus ? t('上游返回 HTTP {{status}}', { status: upstreamStatus[1] }) : t(message)
}

function renderLogCell(log: LogEntry, field: LogField, kind: LogKind, unit: string | undefined, t: TFunction, isAdmin: boolean) {
  switch (field) {
    case 'created_at':
      return <RequestReference timestamp={log.created_at} requestId={log.request_id} />
    case 'content': {
      const isStructuredTest = kind === 'test' && (log.event || log.outcome || log.source)
      const content = kind === 'test' ? (log.error_message ? logErrorText(log.error_message, t) : testContentFallback(log)) : log.content
      return (
        <div className='flex flex-col gap-1'>
          {isStructuredTest && (
            <div className='flex flex-wrap items-center gap-1.5'>
              {log.event && optionChip(TEST_EVENTS, log.event, t)}
              {log.outcome && optionChip(OUTCOMES, log.outcome, t)}
              {log.source && <span className='text-xs text-muted'>{optionLabel(TEST_SOURCES, log.source, t)}</span>}
            </div>
          )}
          {content && <p className='line-clamp-2 wrap-anywhere whitespace-pre-wrap'>{content}</p>}
          {!content && !isStructuredTest && '—'}
        </div>
      )
    }
    case 'channel':
      return <ChannelLink id={log.channel} />
    case 'username':
      if (!log.username) return '—'
      return log.user_id > 0 ? (
        <Link className='text-accent underline-offset-4 hover:underline' to={`${ADMIN_USER_PATH}/edit/${log.user_id}`}>{log.username}</Link>
      ) : log.username
    case 'type':
      return log.event ? optionChip(QUOTA_EVENTS, log.event, t) : optionChip(QUOTA_TYPES, log.type, t)
    case 'model_name':
      return (
        <div className='max-w-64 wrap-anywhere whitespace-normal'>
          {displayedModel(log, isAdmin) || '—'}
          {log.protocol && <p className='text-xs text-muted'>{optionLabel(PROTOCOLS, log.protocol, t)}</p>}
        </div>
      )
    case 'amount':
      return formatLogAmount(log, kind, unit)
    case 'prompt_tokens':
    case 'completion_tokens': {
      const count = callTokens(log, field)
      return count != null ? formatNumber(count) : '—'
    }
    case 'elapsed_time':
      return (
        <div className='flex flex-wrap items-center gap-1.5'>
          {log.outcome && kind === 'usage' && optionChip(OUTCOMES, log.outcome, t)}
          <LogDuration elapsed={logElapsed(log, kind)} />
        </div>
      )
    default:
      return log[field] || '—'
  }
}

function DetailField({ label, children, wide }: { label: string; children: ReactNode; wide?: boolean }) {
  return (
    <div className={`min-w-0 ${wide ? 'col-span-full' : ''}`}>
      <dt className='text-xs font-medium text-muted'>{label}</dt>
      <dd className='mt-1 min-w-0 wrap-anywhere text-sm text-foreground tabular-nums'>{children}</dd>
    </div>
  )
}

const DETAIL_SECTION_CLASS = 'flex min-w-0 flex-col gap-3 border-t border-separator pt-4 first:border-t-0 first:pt-0'
const DETAIL_GRID_CLASS = 'grid min-w-0 grid-cols-1 gap-3 sm:grid-cols-2'

function DetailSection({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className={DETAIL_SECTION_CLASS}>
      <h3 className='text-sm font-semibold text-foreground'>{title}</h3>
      <dl className={DETAIL_GRID_CLASS}>{children}</dl>
    </section>
  )
}

function NumberDetailField({ label, value, format = formatNumber }: {
  label: string
  value?: number
  format?: (value: number) => string
}) {
  return value == null ? null : <DetailField label={label}>{format(value)}</DetailField>
}

function AmountDetailField({ label, value, unit }: { label: string; value?: string; unit?: string }) {
  return value == null ? null : <DetailField label={label}>{formatAmount(value, unit)}</DetailField>
}

function ResponseFields({ result, t }: {
  result: Pick<LogEntry, 'outcome' | 'http_status' | 'error_code' | 'error_message'>
  t: TFunction
}) {
  return (
    <>
      {result.outcome && <DetailField label={t('执行状态')}>{optionChip(OUTCOMES, result.outcome, t)}</DetailField>}
      {result.http_status ? <DetailField label={t('HTTP 状态码')}>{result.http_status}</DetailField> : null}
      {result.error_code && <DetailField label={t('错误代码')}><code>{result.error_code}</code></DetailField>}
      {result.error_message && <DetailField label={t('错误信息')} wide><p className='whitespace-pre-wrap'>{logErrorText(result.error_message, t)}</p></DetailField>}
    </>
  )
}

function CallUsageDetails({ log, t }: { log: LogEntry; t: TFunction }) {
  const billing = log.billing
  const input = callTokens(log, 'prompt_tokens')
  const output = callTokens(log, 'completion_tokens')
  const quantity = billing?.quantity
  const quantityLabel = billing?.mode ? QUANTITY_LABELS[billing.mode] : undefined
  const ttl = billing?.cache_long_write_ttl
  const longWriteLabel = ttl === '1h' ? t('缓存写入（1 小时）') : ttl === '12h' ? t('缓存写入（12 小时）')
    : ttl ? t('长时缓存写入（{{ttl}}）', { ttl }) : t('长时缓存写入')
  const shortWriteLabel = ttl === '1h' ? '缓存写入（5 分钟或未区分）'
    : ttl === '12h' ? '缓存写入（30 分钟或未区分）' : '缓存写入'
  if (input == null && output == null && quantity == null && !billing?.usage_source &&
      billing?.cache_read_tokens == null && billing?.cache_write_tokens == null && billing?.cache_long_write_tokens == null) return null

  return (
    <DetailSection title={t('用量明细')}>
      {billing?.usage_source && <DetailField label={t('用量来源')}>{t(USAGE_SOURCES[billing.usage_source] ?? billing.usage_source)}</DetailField>}
      <NumberDetailField label={t(quantityLabel ?? '计费用量')} value={quantity} />
      <NumberDetailField label={t('输入 Token')} value={input} />
      <NumberDetailField label={t('输出 Token')} value={output} />
      <NumberDetailField label={t('缓存读取 Token')} value={billing?.cache_read_tokens} />
      <NumberDetailField label={t(shortWriteLabel)} value={billing?.cache_write_tokens} />
      <NumberDetailField label={longWriteLabel} value={billing?.cache_long_write_tokens} />
    </DetailSection>
  )
}

const PRICE_FIELDS = [
  ['input_price', '输入价格'],
  ['output_price', '输出价格'],
  ['cache_read_price', '缓存读取价格'],
  ['cache_write_price', '缓存写入价格'],
  ['cache_long_write_price', '长时缓存写入价格'],
] as const

function contextTierLabel(context: LogBillingContext, t: TFunction) {
  const { min_input_tokens: min, max_input_tokens: max } = context
  const lower = formatTokenThousands(min)
  const range = max == null
    ? t('{{min}} k Token 或以上', { min: lower })
    : t('{{min}} 至不足 {{max}} k Token', { min: lower, max: formatTokenThousands(max) })
  return min === 0 ? t('基础档（{{range}}）', { range }) : range
}

function BillingPriceFields({ prices, t }: { prices: LogBillingPrices; t: TFunction }) {
  const amount = (price: number) => prices.currency ? `${price} ${prices.currency}` : String(price)
  const perMillion = (price: number) => t('{{unit}} / 百万 Tokens', { unit: amount(price) })
  const perRequest = (price: number) => t('{{unit}} / 次', { unit: amount(price) })
  const unitLabel = prices.unit && BILLING_PRICE_UNITS[prices.unit]
  const perUnit = (price: number) => unitLabel ? t(unitLabel, { unit: amount(price) }) : amount(price)
  const exact = (value: number) => String(value)

  return (
    <>
      {PRICE_FIELDS.map(([field, label]) => <NumberDetailField key={field} label={t(label)} value={prices[field]} format={perMillion} />)}
      <NumberDetailField label={t('按次价格')} value={prices.request_price} format={perRequest} />
      <NumberDetailField label={t('单价')} value={prices.unit_price} format={perUnit} />
      <NumberDetailField label={t('模型倍率')} value={prices.model_ratio} format={exact} />
      <NumberDetailField label={t('补全倍率')} value={prices.completion_ratio} format={exact} />
      <NumberDetailField label={t('分组倍率')} value={prices.group_ratio} format={exact} />
      {prices.version && <DetailField label={t('价格版本')} wide><code>{prices.version}</code></DetailField>}
    </>
  )
}

function CallBillingDetails({ log, unit, t }: { log: LogEntry; unit?: string; t: TFunction }) {
  const billing = log.billing
  if (!billing) {
    if (log.type !== LOG_TYPE_CONSUME) return null
    // 旧计费日志按模型、分组、补全的顺序记录倍率。
    const ratios = /^倍率：(-?\d+\.\d{2}) × (-?\d+\.\d{2})(?: × (-?\d+\.\d{2}))?$/.exec(log.content)
    return (
      <DetailSection title={t('计费详情')}>
        <DetailField label={t('本次扣费')} wide>{formatLogAmount(log, 'usage', unit)}</DetailField>
        {ratios ? (
          <>
            <DetailField label={t('模型倍率')}>{ratios[1]}</DetailField>
            <DetailField label={t('分组倍率')}>{ratios[2]}</DetailField>
            {ratios[3] !== undefined && <DetailField label={t('补全倍率')}>{ratios[3]}</DetailField>}
          </>
        ) : log.content && <DetailField label={t('计费说明')} wide><p className='whitespace-pre-wrap'>{log.content}</p></DetailField>}
      </DetailSection>
    )
  }

  const { context, prices } = billing
  const tier = (value: string) => value === 'standard' ? t('标准') : value === 'fast' ? t('Fast') : value
  return (
    <>
      <DetailSection title={t('计费详情')}>
        {billing.status && <DetailField label={t('计费状态')}>{optionChip(BILLING_STATUSES, billing.status, t)}</DetailField>}
        {billing.mode && <DetailField label={t('计费方式')}>{t(BILLING_MODES[billing.mode] ?? billing.mode)}</DetailField>}
        <AmountDetailField label={t('结算金额')} value={callCharge(log)} unit={unit} />
        <AmountDetailField label={t('预扣金额')} value={billing.reserved_amount} unit={unit} />
        <AmountDetailField label={t('补扣金额')} value={billing.additional_amount} unit={unit} />
        <AmountDetailField label={t('已退回金额')} value={billing.refunded_amount} unit={unit} />
        {billing.outbound_tier && <DetailField label={t('发送层级')}>{tier(billing.outbound_tier)}</DetailField>}
        {billing.upstream_tier && <DetailField label={t('上游层级')}>{tier(billing.upstream_tier)}</DetailField>}
        {billing.billed_tier && <DetailField label={t('结算层级')}>{tier(billing.billed_tier)}</DetailField>}
        {billing.note && <DetailField label={t('计费说明')} wide><p className='whitespace-pre-wrap'>{t(billing.note)}</p></DetailField>}
      </DetailSection>
      {(context || prices) && (
        <DetailSection title={t('计费价格快照')}>
          {context && (
            <>
              <DetailField label={t('选档输入总量')}>
                {formatTokenThousands(context.input_tokens)} k Token · {t(USAGE_SOURCES[context.source] ?? '未知')}
              </DetailField>
              <DetailField label={t('上下文计价档位')}>{contextTierLabel(context, t)}</DetailField>
            </>
          )}
          {prices && <BillingPriceFields prices={prices} t={t} />}
        </DetailSection>
      )}
    </>
  )
}

function AttemptTimeline({ attempts, unit, t }: { attempts: LogAttempt[]; unit?: string; t: TFunction }) {
  return (
    <section className={DETAIL_SECTION_CLASS}>
      <h3 className='text-sm font-semibold text-foreground'>{t('渠道尝试')}</h3>
      <ol className='ms-2 flex flex-col gap-4 border-s border-separator'>
        {attempts.map((attempt, index) => (
          <li key={`${index}-${attempt.channel_id}`} className='relative min-w-0 ps-4'>
            <span aria-hidden className='absolute start-0 top-1.5 size-2 -translate-x-1/2 rounded-full bg-accent rtl:translate-x-1/2' />
            <h4 className='mb-2 text-sm font-medium text-foreground'>{t('第 {{number}} 次尝试', { number: index + 1 })}</h4>
            <dl className={DETAIL_GRID_CLASS}>
              <DetailField label={t(attempt.channel_name ? '渠道名称' : '渠道 ID')}><ChannelLink id={attempt.channel_id} name={attempt.channel_name} /></DetailField>
              {attempt.channel_type != null && <DetailField label={t('渠道类型')}>{t(getProvider(attempt.channel_type).label, { value: attempt.channel_type })}</DetailField>}
              {attempt.model_name && <DetailField label={t('模型名称')}>{attempt.model_name}</DetailField>}
              <DetailField label={t('耗时')}><LogDuration elapsed={attempt.elapsed_time} /></DetailField>
              <AmountDetailField label={t('预扣金额')} value={attempt.reserved_amount} unit={unit} />
              <AmountDetailField label={t('已退回金额')} value={attempt.refunded_amount} unit={unit} />
              {attempt.refund_failed && <DetailField label={t('退款状态')}><Chip size='sm' variant='soft' color='danger'><Chip.Label>{t('退款失败')}</Chip.Label></Chip></DetailField>}
              <ResponseFields result={attempt} t={t} />
            </dl>
          </li>
        ))}
      </ol>
    </section>
  )
}

function LogDetailDialog({ log, kind, isAdmin, onClose }: { log: LogEntry; kind: LogKind; isAdmin: boolean; onClose: () => void }) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const unit = status?.display_currency
  const responseContent = kind === 'test' ? testContentFallback(log)
    : kind === 'usage' && log.type !== LOG_TYPE_CONSUME && !log.billing ? log.content : undefined
  const showResponseContent = responseContent && responseContent !== log.error_message

  return (
    <Modal.Backdrop isOpen onOpenChange={(open) => { if (!open) onClose() }}>
      <Modal.Container size='lg' scroll='inside'>
        <Modal.Dialog className='min-w-0 sm:max-w-2xl'>
          <Modal.CloseTrigger aria-label={t('关闭')} />
          <Modal.Header><Modal.Heading>{t('日志详情')}</Modal.Heading></Modal.Header>
          <Modal.Body className='flex min-w-0 flex-col gap-4'>
            <DetailSection title={t(kind === 'usage' ? '请求信息' : '记录信息')}>
              <DetailField label={t('时间')}>{formatTime(log.created_at)}</DetailField>
              {isAdmin && kind !== 'test' && <DetailField label={t('用户名')}>{renderLogCell(log, 'username', kind, unit, t, isAdmin)}</DetailField>}
              {kind !== 'quota' && log.requested_model && <DetailField label={t('请求模型')}>{log.requested_model}</DetailField>}
              {kind !== 'quota' && log.model_name && (isAdmin || !log.requested_model) && log.model_name !== log.requested_model && (
                <DetailField label={t(log.requested_model ? '实际模型' : '模型名称')}>{log.model_name}</DetailField>
              )}
              {log.protocol && <DetailField label={t('请求协议')}>{optionLabel(PROTOCOLS, log.protocol, t)}</DetailField>}
              {log.endpoint && <DetailField label={t('请求端点')}><code>{log.endpoint}</code></DetailField>}
              {kind === 'usage' && log.token_name && <DetailField label={t('令牌名称')}>{log.token_name}</DetailField>}
              {isAdmin && kind !== 'quota' && log.channel > 0 && <DetailField label={t('渠道 ID')}><ChannelLink id={log.channel} /></DetailField>}
              {isAdmin && log.group && <DetailField label={t('分组')}>{log.group}</DetailField>}
              {isAdmin && log.actor_id && <DetailField label={t('操作者 ID')}><Link className='text-accent hover:underline' to={`${ADMIN_USER_PATH}/edit/${log.actor_id}`}>{log.actor_id}</Link></DetailField>}
              {log.request_id && <DetailField label={t('请求 ID')} wide><RequestReference requestId={log.request_id} /></DetailField>}
            </DetailSection>
            {kind === 'usage' && (
              <>
                <DetailSection title={t('响应信息')}>
                  <ResponseFields result={log} t={t} />
                  <DetailField label={t('耗时')}><LogDuration elapsed={logElapsed(log, kind)} /></DetailField>
                  {(log.is_stream || log.type === LOG_TYPE_CONSUME) && <DetailField label={t('响应方式')}>{t(log.is_stream ? '流式响应' : '非流式响应')}</DetailField>}
                  {log.system_prompt_reset && <DetailField label={t('系统提示词')} wide><Chip size='sm' color='warning' variant='soft'><Chip.Label>{t('系统提示词已重置')}</Chip.Label></Chip></DetailField>}
                  {showResponseContent && <DetailField label={t('详细说明')} wide><p className='whitespace-pre-wrap'>{responseContent}</p></DetailField>}
                </DetailSection>
                <CallUsageDetails log={log} t={t} />
                <CallBillingDetails log={log} unit={unit} t={t} />
              </>
            )}
            {kind === 'quota' && (
              <DetailSection title={t('金额变动')}>
                <DetailField label={t('变动类型')}>{renderLogCell(log, 'type', kind, unit, t, isAdmin)}</DetailField>
                <DetailField label={t('金额变动')}>{formatLogAmount(log, kind, unit)}</DetailField>
                <AmountDetailField label={t('变动前余额')} value={log.amount_before} unit={unit} />
                <AmountDetailField label={t('变动后余额')} value={log.amount_after} unit={unit} />
                {log.reference && <DetailField label={t('关联记录')} wide><code>{log.reference}</code></DetailField>}
                {log.content && <DetailField label={t('详细说明')} wide><p className='whitespace-pre-wrap'>{log.content}</p></DetailField>}
              </DetailSection>
            )}
            {kind === 'test' && (
              <DetailSection title={t('测试结果')}>
                {log.event && <DetailField label={t('测试事件')}>{optionChip(TEST_EVENTS, log.event, t)}</DetailField>}
                {log.source && <DetailField label={t('测试来源')}>{optionLabel(TEST_SOURCES, log.source, t)}</DetailField>}
                <ResponseFields result={log} t={t} />
                <DetailField label={t('耗时')}><LogDuration elapsed={logElapsed(log, kind)} /></DetailField>
                {showResponseContent && <DetailField label={t('详细说明')} wide><p className='whitespace-pre-wrap'>{responseContent}</p></DetailField>}
              </DetailSection>
            )}
            {isAdmin && kind === 'usage' && !!log.attempts?.length && <AttemptTimeline attempts={log.attempts} unit={unit} t={t} />}
          </Modal.Body>
          <Modal.Footer><Button variant='tertiary' onPress={onClose}>{t('关闭')}</Button></Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

function identifyRows(rows: LogEntry[], page: number) {
  // Personal logs omit IDs. Identify rows by their position before sorting.
  return rows.map((log, index) => ({ log, key: `page-${page}-${index}-${log.id}` }))
}

function LogTable({ kind, scope, query, page, pageSize, pages, isLoading, hasError, footer }: {
  kind: LogKind
  scope: LogScope
  query: LogQuery
  page: number
  pageSize: number
  pages: LogEntry[][]
  isLoading: boolean
  hasError: boolean
  footer: ReactNode
}) {
  const { t, i18n } = useTranslation()
  const { status } = useStatus()
  const unit = status?.display_currency
  const [sort, setSort] = useState<SortDescriptor>()
  const [detail, setDetail] = useState<LogEntry>()
  const isAdmin = scope === 'admin'
  const { type, category: _category, ...filters } = query
  const hasFilters = type !== INITIAL_QUERIES[kind].type || Object.values(filters).some(Boolean)
  const columns = COLUMNS[kind].filter((column) => !column.adminOnly || isAdmin)
  const sortField = sort && columns.some(({ field }) => field === sort.column) ? sort.column as LogField : undefined
  const direction = sort?.direction === 'descending' ? -1 : 1
  const locale = i18n.language
  const sortedRows = useMemo(() => {
    if (!sortField) return undefined
    const collator = new Intl.Collator(locale, { numeric: true })
    return pages.flatMap(identifyRows).toSorted(({ log: a }, { log: b }) => {
      if (sortField === 'amount') return direction * compareAmounts(logAmount(a, kind) ?? '', logAmount(b, kind) ?? '')
      const first = logSortValue(a, sortField, kind, isAdmin)
      const second = logSortValue(b, sortField, kind, isAdmin)
      const order = typeof first === 'number' && typeof second === 'number' ? first - second : collator.compare(String(first ?? ''), String(second ?? ''))
      return direction * order
    })
  }, [pages, sortField, kind, isAdmin, direction, locale])

  const visibleRows = isLoading || hasError ? [] : sortedRows
    ? sortedRows.slice(page * pageSize, (page + 1) * pageSize)
    : identifyRows(pages[page] ?? [], page)

  return (
    <>
      {sortField && <p id='log-sort-scope' className='text-sm text-muted'>{t('仅对已加载的日志排序')}</p>}
      <Table aria-busy={isLoading}>
        <Table.ScrollContainer>
          <Table.Content
            aria-label={kind === 'test' ? t(LOG_TITLES.test) : `${t(LOG_TITLES[kind])} · ${t(isAdmin ? '全部用户日志' : '个人日志')}`}
            aria-describedby={sortField ? 'log-sort-scope' : undefined}
            className={TABLE_WIDTHS[kind][scope]}
            sortDescriptor={sortField ? sort : undefined} onSortChange={setSort}
          >
            <Table.Header>
              {columns.map(({ field, label }) => (
                <Table.Column key={field} id={field} isRowHeader={field === 'created_at'} allowsSorting={field !== 'content'} className='whitespace-nowrap'>
                  {field === 'content' ? t(label) : ({ sortDirection }) => (
                    <Table.SortableColumnHeader sortDirection={sortDirection}>{t(label)}</Table.SortableColumnHeader>
                  )}
                </Table.Column>
              ))}
              <Table.ActionColumn>{t('操作')}</Table.ActionColumn>
            </Table.Header>
            <Table.Body renderEmptyState={() => {
              if (isLoading) return <TableLoading label={t('加载中…')} />
              if (hasError) return <p role='status' className='p-4 text-sm text-muted'>{t('可刷新后重试')}</p>
              return <TableEmptyState title={t(hasFilters ? '没有符合条件的日志' : EMPTY_STATES[kind].title)} description={t(hasFilters ? '调整筛选条件后再查询。' : EMPTY_STATES[kind].description)} />
            }}>
              {visibleRows.map(({ log, key }) => (
                <Table.Row key={key} id={key}>
                  {columns.map(({ field }) => (
                    <Table.Cell key={field} className={field === 'content' ? 'w-full min-w-60' : 'whitespace-nowrap tabular-nums'}>
                      {renderLogCell(log, field, kind, unit, t, isAdmin)}
                    </Table.Cell>
                  ))}
                  <Table.ActionCell>
                    <Tooltip>
                      <Button type='button' size='sm' variant='ghost' isIconOnly aria-label={t('查看详情')} onPress={() => setDetail(log)}>
                        <Eye aria-hidden className='size-4' />
                      </Button>
                      <Tooltip.Content>{t('查看详情')}</Tooltip.Content>
                    </Tooltip>
                  </Table.ActionCell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
        {footer}
      </Table>
      {detail && <LogDetailDialog log={detail} kind={kind} isAdmin={isAdmin} onClose={() => setDetail(undefined)} />}
    </>
  )
}

function LogFilters({ kind, scope, query, onChange, onClear, onRefresh }: {
  kind: LogKind
  scope: LogScope
  query: LogQuery
  onChange: (patch: Partial<LogQuery>) => void
  onClear: () => void
  onRefresh: () => void
}) {
  const { t } = useTranslation()
  const [start, setStart] = useState<number | null>(null)
  const [end, setEnd] = useState<number | null>(null)
  const [resetVersion, setResetVersion] = useState(0)
  const fields = SEARCH_FIELDS.filter(({ name }) => showSearchField(name, kind, scope === 'admin'))
  const advancedCount = [
    ...fields.map(({ name }) => query[name]),
    ...(kind === 'test' ? [query.protocol, query.outcome] : []),
  ].filter(Boolean).length

  function changeTimeRange(nextStart: number | null, nextEnd: number | null) {
    setStart(nextStart)
    setEnd(nextEnd)
    if (nextStart !== null && nextEnd !== null && nextStart > nextEnd) {
      toast.danger(t('起始时间不能晚于结束时间。'))
      return
    }
    onChange({ start_timestamp: nextStart ?? undefined, end_timestamp: nextEnd ?? undefined })
  }

  function applyFilters(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (hasIncompleteDateTime(event.currentTarget)) {
      toast.danger(t('请输入有效的起始和结束时间。'))
      return
    }
    if (start !== null && end !== null && start > end) {
      toast.danger(t('起始时间不能晚于结束时间。'))
      return
    }
    const values = new FormData(event.currentTarget)
    const text = (name: LogSearchName) => String(values.get(name) ?? '').trim() || undefined
    const channelText = text('channel')
    const channel = channelText === undefined ? undefined : Number(channelText)
    if (channelText && (!/^\d+$/.test(channelText) || !Number.isSafeInteger(channel))) {
      toast.danger(t('渠道 ID 必须是非负整数。'))
      return
    }
    onChange({
      start_timestamp: start ?? undefined,
      end_timestamp: end ?? undefined,
      request_id: text('request_id'),
      token_name: text('token_name'),
      model_name: text('model_name'),
      username: text('username'),
      channel: channel || undefined,
    })
  }

  function clearFilters() {
    setStart(null)
    setEnd(null)
    setResetVersion((version) => version + 1)
    onClear()
  }

  function clearText(name: LogSearchName) {
    if (query[name] !== undefined) onChange({ [name]: undefined })
  }

  const localize = <Value,>(options: readonly LogOption<Value>[]) => options.map(({ value, label }) => ({ value, label: t(label) }))
  const requestFilters = (
    <>
      <FilterSelect label={t('请求协议')} allLabel={t('全部协议')} options={localize(PROTOCOLS)} value={query.protocol} onChange={(protocol) => onChange({ protocol })} />
      <FilterSelect label={t('执行状态')} allLabel={t('全部状态')} options={localize(OUTCOMES)} value={query.outcome} onChange={(outcome) => onChange({ outcome })} />
    </>
  )

  return (
    <SearchFilterBar
      label={t('日志筛选')}
      search={<SearchInput key={resetVersion} name='request_id' label={t('请求 ID')} inlineLabel placeholder={t('完整请求 ID')} onClear={() => clearText('request_id')} />}
      filters={kind === 'quota' ? (
        <FilterSelect
          label={t('变动类型')} allLabel={t('全部变动类型')} options={localize(QUOTA_FILTERS)}
          value={query.event as QuotaLogEvent | undefined ?? (query.type || undefined)}
          onChange={(value) => onChange({ type: typeof value === 'number' ? value : 0, event: typeof value === 'string' ? value : undefined })}
        />
      ) : kind === 'test' ? (
        <>
          <FilterSelect label={t('测试事件')} allLabel={t('全部测试事件')} options={localize(TEST_EVENTS)} value={query.event as TestLogEvent | undefined} onChange={(event) => onChange({ event })} />
          <FilterSelect label={t('测试来源')} allLabel={t('全部测试来源')} options={localize(TEST_SOURCES)} value={query.source} onChange={(source) => onChange({ source })} />
        </>
      ) : requestFilters}
      timeRange={<DateTimeRangeFilter key={resetVersion} start={start} end={end} onChange={changeTimeRange} />}
      advanced={fields.length > 0 && (
        <Fragment key={resetVersion}>
          {kind === 'test' && requestFilters}
          {fields.map(({ name, label, placeholder }) => (
            <SearchInput
              key={name} className='w-full @lg:w-56' name={name} label={t(label)} inlineLabel placeholder={t(placeholder)}
              inputMode={name === 'channel' ? 'numeric' : undefined} onClear={() => clearText(name)}
            />
          ))}
        </Fragment>
      )}
      advancedCount={advancedCount} onSubmit={applyFilters} onClear={clearFilters} onRefresh={onRefresh}
    />
  )
}

function LogView({ kind, scope }: { kind: LogKind; scope: LogScope }) {
  const { t } = useTranslation()
  const { status, loading: statusLoading } = useStatus()
  const [list, setList] = useState<ListState>({
    request: { query: INITIAL_QUERIES[kind], page: 0, pageSize: DEFAULT_PAGE_SIZE },
    pages: [],
  })
  const [showStat, setShowStat] = useState(false)
  const [stat, setStat] = useState<StatResult>()
  const { request, pages, error: listError, lastPage } = list
  const { query, page, pageSize } = request
  const isLoading = pages[page] === undefined && !listError
  const maxPage = lastPage ?? pages.length
  const currentStat = stat?.query === query ? stat : undefined

  useEffect(() => {
    if (!isLoading) return
    const controller = new AbortController()
    const { page, query, pageSize } = request
    listLogs(scope, page, query, controller.signal, pageSize).then((data) => {
      if (controller.signal.aborted) return
      const rows = data ?? []
      setList((current) => {
        if (current.request !== request) return current
        if (!Array.isArray(rows)) return { ...current, error: { key: '日志响应格式无效' } }
        // A full page can still be the last one. Return to the cached page when the next is empty.
        if (rows.length === 0 && page > 0) return { ...current, request: { ...request, page: page - 1 }, lastPage: page - 1 }
        const pages = [...current.pages]
        pages[page] = rows
        return { ...current, pages, lastPage: rows.length < pageSize ? page : current.lastPage }
      })
    }).catch((error: unknown) => {
      if (controller.signal.aborted) return
      setList((current) => current.request === request ? { ...current, error: requestError(error) } : current)
    })
    return () => controller.abort()
  }, [scope, request, isLoading])

  useEffect(() => {
    if (!showStat) return
    const controller = new AbortController()
    getLogStat(scope, query, controller.signal).then((data) => {
      if (controller.signal.aborted) return
      if (parseAmount(data?.amount) !== undefined) setStat({ query, amount: data.amount })
      else setStat({ query, error: { key: '统计响应格式无效' } })
    }).catch((error: unknown) => {
      if (controller.signal.aborted) return
      setStat({ query, error: requestError(error) })
    })
    return () => controller.abort()
  }, [scope, query, showStat])

  useEffect(() => {
    if (listError) toast.danger(t('日志加载失败'), { description: errorMessage(listError, t) })
  }, [listError, t])

  const statError = currentStat?.error
  useEffect(() => {
    if (statError) toast.danger(t('统计失败，{{error}}', { error: errorMessage(statError, t) }))
  }, [statError, t])

  const applyFilters = (patch: Partial<LogQuery>) => {
    setList((current) => ({
      request: { ...current.request, query: { ...current.request.query, ...patch }, page: 0 },
      pages: [],
    }))
  }
  const clearFilters = () => {
    setList((current) => ({
      request: { ...current.request, query: { ...INITIAL_QUERIES[kind] }, page: 0 },
      pages: [],
    }))
  }
  const goToPage = (nextPage: number) => {
    if (nextPage === page) return
    setList((current) => ({ ...current, request: { ...current.request, page: nextPage }, error: undefined }))
  }
  const changePageSize = (pageSize: number) => {
    setList((current) => {
      if (current.request.pageSize === pageSize) return current
      return { request: { ...current.request, page: 0, pageSize }, pages: [] }
    })
  }
  const refresh = () => {
    if (!listError) {
      applyFilters({})
      return
    }
    setList((current) => ({ ...current, error: undefined, request: { ...current.request, query: { ...current.request.query } } }))
  }

  return (
    <div className='flex min-w-0 max-w-full flex-col gap-4'>
      <LogFilters kind={kind} scope={scope} query={query} onChange={applyFilters} onRefresh={refresh} onClear={clearFilters} />

      {kind === 'usage' && (
        <div className='flex min-w-0 flex-wrap items-center gap-2 text-sm'>
          <span className='font-medium'>{t('总消耗金额')}</span>
          <span id='log-amount-stat' hidden={!showStat} className='min-w-16 wrap-anywhere tabular-nums' role='status'>
            {statusLoading || currentStat?.amount === undefined ? '—' : formatAmount(currentStat.amount, status?.display_currency)}
          </span>
          <Button variant='ghost' size='sm' aria-controls='log-amount-stat' aria-expanded={showStat} onPress={() => {
            setStat(undefined)
            setShowStat((visible) => !visible)
          }}>
            {showStat ? t('隐藏统计') : t('查看统计')}
          </Button>
        </div>
      )}

      <LogTable
        kind={kind} scope={scope} query={query} page={page} pageSize={pageSize} pages={pages} isLoading={isLoading} hasError={!!listError}
        footer={(
          <DataTablePagination
            label={t('日志分页')} page={page} maxPage={maxPage} lastPage={lastPage} pageSize={pageSize}
            isDisabled={isLoading} isNextDisabled={!!listError} onPageChange={goToPage} onPageSizeChange={changePageSize}
          />
        )}
      />
    </div>
  )
}

export function LogPage({ kind, scope }: { kind: LogKind; scope: LogScope }) {
  const { user } = useAuth()
  if (!user) return null
  return <LogView key={`${user.id}-${kind}-${scope}`} kind={kind} scope={scope} />
}

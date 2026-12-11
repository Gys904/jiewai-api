import { useEffect, useState, type ReactNode, type SyntheticEvent } from 'react'
import { Button, Chip, Modal, Tooltip, toast } from '@heroui/react'
import type { TFunction } from 'i18next'
import { Copy, Eye } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { AUDIT_PAGE_SIZE, listAudit, type AuditCategory, type AuditEntry, type AuditQuery, type AuditScope } from '../../api/audit'
import { LOG_CATEGORIES, MAX_LOG_RETENTION_DAYS, MODEL_UNIT_PRICE_FIELDS, type LogCategory } from '../../api/options'
import { DataTable as Table, DataTablePagination } from '../../components/common/DataTable'
import { DateTimeRangeFilter } from '../../components/common/DateTimePicker'
import { TableLoading } from '../../components/common/LoadingState'
import { FilterSelect, SearchFilterBar, SearchInput } from '../../components/common/SearchFilters'
import { TableEmptyState } from '../../components/common/TableEmptyState'
import { useAuth } from '../../contexts/auth'
import { useStatus } from '../../contexts/status'
import { formatAmount } from '../../lib/amount'
import { hasIncompleteDateTime } from '../../lib/dateTime'
import { formatTime } from '../../lib/format'
import { i18n } from '../../locales'
import { LOG_CATEGORY_LABELS } from '../../routes/consolePaths'

const TITLES = { self: '账号安全记录', admin: '管理审计' }
const SCOPE_DESCRIPTIONS = {
  self: '仅显示与本人账号相关的登录及凭证变更等安全记录。',
  admin: '查看你有权查看的账号安全事件和管理操作。',
}

const CATEGORY_FILTERS = [{ value: 'security', label: '安全事件' }, { value: 'operation', label: '管理操作记录' }] as const
const RESULT_FILTERS = [{ value: 'success', label: '成功' }, { value: 'failed', label: '失败' }] as const
const ACTION_LABELS: Record<AuditCategory, Readonly<Record<string, string>>> = {
  security: {
    password_login: '密码登录',
    github_login: 'GitHub 登录',
    oidc_login: 'OIDC 登录',
    lark_login: '飞书登录',
    wechat_login: '微信登录',
    logout: '退出登录',
    account_update: '更新账号资料',
    account_delete: '删除账号',
    password_change: '修改密码',
    password_reset: '重置密码',
    email_bind: '绑定邮箱',
    github_bind: '绑定 GitHub',
    oidc_bind: '绑定 OIDC',
    lark_bind: '绑定飞书',
    wechat_bind: '绑定微信',
    account_status_change: '变更账号状态',
    account_role_change: '变更账号角色',
    api_key_create: '创建 API 密钥',
    api_key_update: '更新 API 密钥',
    api_key_enable: '启用 API 密钥',
    api_key_disable: '禁用 API 密钥',
    api_key_revoke: '撤销 API 密钥',
    system_token_create: '创建系统访问令牌',
    system_token_rotate: '轮换系统访问令牌',
    system_token_revoke: '撤销系统访问令牌',
    system_token_use: '使用系统访问令牌',
  },
  operation: {
    user_create: '创建用户',
    user_update: '更新用户',
    user_delete: '删除用户',
    user_manage: '管理用户',
    user_enable: '启用用户',
    user_disable: '禁用用户',
    user_promote: '提升用户角色',
    user_demote: '降低用户角色',
    user_quota_topup: '为用户充值',
    channel_create: '创建渠道',
    channel_update: '更新渠道',
    channel_delete: '删除渠道',
    channel_delete_disabled: '删除停用渠道',
    channel_test: '渠道测试',
    channel_balance_refresh: '更新渠道余额',
    model_import: '导入模型',
    model_test: '测试模型',
    model_update: '更新模型',
    model_delete: '删除模型',
    model_group_create: '创建模型分组',
    model_group_update: '更新模型分组',
    model_group_delete: '删除模型分组',
    model_price_update: '更新模型价格',
    system_setting_update: '更新系统设置',
    system_update_start: '发起在线升级',
    group_ratio_update: '更新分组倍率',
    redemption_create: '创建兑换码',
    redemption_update: '更新兑换码',
    redemption_delete: '删除兑换码',
    redemption_redeem: '使用兑换码',
    log_retention_update: '更新日志保留期限',
    log_retention_cleanup: '自动清理到期日志',
    usage_logs_delete: '清理历史日志',
  },
}

const TARGET_LABELS = new Map([
  ['user', '账号'], ['api_key', 'API密钥'], ['system_token', '系统访问令牌'],
  ['channel', '渠道'], ['model_price', '模型价格'], ['system_setting', '系统设置'],
  ['group', '分组'], ['model_group', '模型分组'], ['redemption', '兑换码'],
  ['usage_log', '日志'], ['log_retention', '日志保留期限'],
  ['system_update', '在线升级'],
])

const SNAPSHOT_LABELS = {
  group: '分组', role: '角色', status: '状态', amount: '金额', amount_delta: '金额变动',
  channel_type: '渠道类型', allow_fast: '允许 Fast', priority: '优先级', weight: '权重', prices: '模型价格',
  expired_time: '过期时间', unlimited_quota: '无限额度', enabled: '是否启用', integer_value: '整数值',
  number_value: '数值', cutoff: '截止时间', count: '记录数',
}

const TOKEN_PRICE_KEYS = ['input_price', 'output_price']
const CACHE_PRICE_KEYS = ['read_price', 'write_price', 'long_write_price']
const PRICE_KEYS = new Set([
  ...TOKEN_PRICE_KEYS, ...CACHE_PRICE_KEYS, 'request_price',
  'cache_read_price', 'cache_write_price', 'cache_long_write_price', 'cache', 'fast',
  ...Object.values(MODEL_UNIT_PRICE_FIELDS),
])

function isSnapshotObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

function snapshotRateNumbers(value: Record<string, unknown>, keys: readonly string[]) {
  return Object.fromEntries(Object.entries(value).filter(([key, field]) => (
    keys.includes(key) && typeof field === 'number' && Number.isFinite(field) && field >= 0
  )))
}

function snapshotTierRates(value: Record<string, unknown>) {
  return {
    ...snapshotRateNumbers(value, TOKEN_PRICE_KEYS),
    cache: isSnapshotObject(value.cache) ? snapshotRateNumbers(value.cache, CACHE_PRICE_KEYS) : undefined,
  }
}

function snapshotContextTiers(value: unknown) {
  if (!Array.isArray(value)) return undefined
  return value.flatMap((tier: unknown) => {
    if (!isSnapshotObject(tier)) return []
    const { min_input_tokens: min, fast } = tier
    if (typeof min !== 'number' || !Number.isSafeInteger(min) || min < 0) return []
    return [{
      min_input_tokens: min,
      ...snapshotTierRates(tier),
      fast: isSnapshotObject(fast) ? snapshotTierRates(fast) : undefined,
    }]
  })
}

function snapshotPrices(value: Record<string, unknown>, includeContextTiers = true): Record<string, unknown> {
  const prices: Record<string, unknown> = {}
  for (const [name, field] of Object.entries(value)) {
    if (includeContextTiers && name === 'context_tiers') {
      prices[name] = snapshotContextTiers(field)
      continue
    }
    if (!PRICE_KEYS.has(name)) continue
    if (typeof field === 'number' && Number.isFinite(field)) prices[name] = field
    else if ((name === 'cache' || name === 'fast') && isSnapshotObject(field)) prices[name] = snapshotPrices(field, false)
  }
  return prices
}

function snapshotText(key: string, value: unknown, unit?: string): string | undefined {
  if (key === 'amount' || key === 'amount_delta') return typeof value === 'string' ? formatAmount(value, unit) : undefined
  if (typeof value === 'number' && Number.isFinite(value)) {
    if (key === 'expired_time' && value === -1) return i18n.t('永不过期')
    if (key === 'expired_time' || key === 'cutoff') return formatTime(value)
    return String(value)
  }
  if (typeof value === 'boolean') return i18n.t(value ? '是' : '否')
  if (typeof value === 'string' && key === 'group') return value || '—'
  if (key === 'prices' && isSnapshotObject(value)) return JSON.stringify(snapshotPrices(value), null, 2)
  return undefined
}

function retentionText(value: unknown, category: LogCategory): string | undefined {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return undefined
  const days = (value as Record<string, unknown>)[category]
  if (typeof days === 'number' && Number.isInteger(days) && days >= 0 && days <= MAX_LOG_RETENTION_DAYS) return String(days)
  return undefined
}

function actionLabel(entry: AuditEntry) {
  const labels = ACTION_LABELS[entry.category]
  return Object.hasOwn(labels, entry.action) ? labels[entry.action] : entry.action
}

function actorText(entry: AuditEntry) {
  return entry.actor || (entry.actor_id > 0 ? `#${entry.actor_id}` : '—')
}

function targetText(entry: AuditEntry, t: TFunction) {
  const type = t(TARGET_LABELS.get(entry.target_type) ?? (entry.target_type || '—'))
  const isLogCategory = entry.target_type === 'usage_log' || entry.target_type === 'log_retention'
  const category = isLogCategory ? LOG_CATEGORIES.find((value) => value === entry.target_id) : undefined
  const id = category ? t(LOG_CATEGORY_LABELS[category]) : entry.target_id
  return id ? `${type} · ${id}` : type
}

function AuditResultChip({ result }: { result: AuditEntry['result'] }) {
  const { t } = useTranslation()
  return <Chip color={result === 'success' ? 'success' : 'danger'} size='sm' variant='soft'>{t(result === 'success' ? '成功' : '失败')}</Chip>
}

function DetailField({ label, children, wide = false }: { label: string; children: ReactNode; wide?: boolean }) {
  return (
    <div className={wide ? 'col-span-full min-w-0' : 'min-w-0'}>
      <dt className='text-xs font-medium text-muted'>{label}</dt>
      <dd className='mt-1 min-w-0 wrap-anywhere text-sm text-foreground tabular-nums'>{children}</dd>
    </div>
  )
}

function AuditDetail({ entry, onClose }: { entry: AuditEntry; onClose: () => void }) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const unit = status?.display_currency
  const fields = [
    ...Object.entries(SNAPSHOT_LABELS).map(([key, label]) => ({
      key,
      label: t(label),
      before: snapshotText(key, entry.before?.[key], unit),
      after: snapshotText(key, entry.after?.[key], unit),
    })),
    ...LOG_CATEGORIES.map((category) => ({
      key: category,
      label: t('{{category}}保留天数', { category: t(LOG_CATEGORY_LABELS[category]) }),
      before: retentionText(entry.before?.retention_days, category),
      after: retentionText(entry.after?.retention_days, category),
    })),
  ].filter(({ before, after }) => before !== undefined || after !== undefined)

  async function copyRequestId() {
    try {
      await navigator.clipboard.writeText(entry.request_id)
      toast.success(t('已复制请求 ID'))
    } catch {
      toast.danger(t('复制失败，请手动复制'))
    }
  }

  return (
    <Modal.Backdrop isOpen onOpenChange={(open) => { if (!open) onClose() }}>
      <Modal.Container size='lg' scroll='inside'>
        <Modal.Dialog>
          <Modal.CloseTrigger aria-label={t('关闭')} />
          <Modal.Header><Modal.Heading>{t('审计详情')}</Modal.Heading></Modal.Header>
          <Modal.Body className='flex min-w-0 flex-col gap-4'>
            <dl className='grid grid-cols-1 gap-3 sm:grid-cols-2'>
              <DetailField label={t('时间')}>{formatTime(entry.created_time)}</DetailField>
              <DetailField label={t('日志类别')}>{t(entry.category === 'security' ? '安全事件' : '管理操作记录')}</DetailField>
              <DetailField label={t('审计动作')}>{t(actionLabel(entry))}</DetailField>
              <DetailField label={t('操作结果')}><AuditResultChip result={entry.result} /></DetailField>
              <DetailField label={t('操作人')}>{actorText(entry)}</DetailField>
              <DetailField label={t('操作目标')}>{targetText(entry, t)}</DetailField>
            </dl>
            <dl className='grid grid-cols-1 gap-3 border-t border-separator pt-4 sm:grid-cols-2'>
              <DetailField label={t('请求 ID')} wide>
                {entry.request_id ? (
                  <div className='flex min-w-0 items-center gap-2'>
                    <code className='min-w-0 wrap-anywhere select-all'>{entry.request_id}</code>
                    <Button size='sm' variant='ghost' isIconOnly aria-label={t('复制请求 ID')} className='shrink-0' onPress={() => void copyRequestId()}>
                      <Copy aria-hidden className='size-4' />
                    </Button>
                  </div>
                ) : '—'}
              </DetailField>
              {entry.method && <DetailField label={t('HTTP 方法')}><code>{entry.method}</code></DetailField>}
              {entry.route && <DetailField label={t('请求路径')}><code>{entry.route}</code></DetailField>}
            </dl>
            {fields.length > 0 && (
              <section className='min-w-0 space-y-3 border-t border-separator pt-4'>
                <h3 className='text-sm font-semibold'>{t('变更详情')}</h3>
                <ul className='space-y-2'>
                  {fields.map(({ key, label, before, after }) => (
                    <li key={key} className='min-w-0 rounded-xl bg-surface-secondary px-3 py-2'>
                      <p className='mb-2 text-sm font-medium'>{label}</p>
                      <dl className='grid grid-cols-2 gap-3'>
                        <DetailField label={t('变更前')}><code className='whitespace-pre-wrap'>{before ?? '—'}</code></DetailField>
                        <DetailField label={t('变更后')}><code className='whitespace-pre-wrap'>{after ?? '—'}</code></DetailField>
                      </dl>
                    </li>
                  ))}
                </ul>
              </section>
            )}
          </Modal.Body>
          <Modal.Footer><Button variant='tertiary' onPress={onClose}>{t('关闭')}</Button></Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

interface AuditList {
  request: { query: AuditQuery; page: number; pageSize: number }
  pages: AuditEntry[][]
  lastPage?: number
  error?: string
}

function AuditView({ scope }: { scope: AuditScope }) {
  const { t } = useTranslation()
  const isAdmin = scope === 'admin'
  const [list, setList] = useState<AuditList>({
    request: { query: {}, page: 0, pageSize: AUDIT_PAGE_SIZE },
    pages: [],
  })
  const [detail, setDetail] = useState<AuditEntry>()
  const [start, setStart] = useState<number | null>(null)
  const [end, setEnd] = useState<number | null>(null)
  const [resetVersion, setResetVersion] = useState(0)
  const { request, pages, lastPage, error: listError } = list
  const { query, page, pageSize } = request
  const rows = pages[page]
  const loading = !rows && !listError
  const hasFilters = Object.values(query).some((value) => value !== undefined)
  const category = isAdmin ? query.category : 'security'
  const actions = Object.entries(category ? ACTION_LABELS[category] : { ...ACTION_LABELS.security, ...ACTION_LABELS.operation })

  useEffect(() => {
    if (!loading) return
    const controller = new AbortController()
    const { page, query, pageSize } = request
    listAudit(scope, page, query, controller.signal, pageSize).then((data) => {
      if (controller.signal.aborted) return
      setList((current) => {
        if (current.request !== request) return current
        // A full page can be the last one. Keep the previous page if the next is empty.
        if (!data.length && page > 0) {
          return { ...current, request: { ...request, page: page - 1 }, lastPage: page - 1 }
        }
        const nextPages = [...current.pages]
        nextPages[page] = data
        return { ...current, pages: nextPages, lastPage: data.length < pageSize ? page : current.lastPage }
      })
    }).catch((error: unknown) => {
      if (controller.signal.aborted) return
      const message = (error instanceof Error && error.message) || '请稍后重试'
      setList((current) => current.request === request ? { ...current, error: message } : current)
    })
    return () => controller.abort()
  }, [loading, request, scope])

  useEffect(() => {
    if (listError) toast.danger(i18n.t('无法加载审计记录。'), { description: i18n.t(listError) })
  }, [listError])

  function apply(next: AuditQuery) {
    setDetail(undefined)
    setList((current) => ({ request: { ...current.request, query: next, page: 0 }, pages: [] }))
  }

  function changePageSize(pageSize: number) {
    setDetail(undefined)
    setList((current) => {
      if (current.request.pageSize === pageSize) return current
      return { request: { ...current.request, page: 0, pageSize }, pages: [] }
    })
  }

  function dateFilters(nextStart: number | null, nextEnd: number | null) {
    if ([nextStart, nextEnd].some((value) => value !== null && (!Number.isSafeInteger(value) || value <= 0))) {
      toast.warning(t('请输入有效的起始和结束时间。'))
      return undefined
    }
    if (nextStart !== null && nextEnd !== null && nextStart > nextEnd) {
      toast.warning(t('起始时间不能晚于结束时间。'))
      return undefined
    }
    return { start_timestamp: nextStart ?? undefined, end_timestamp: nextEnd ?? undefined }
  }

  function changeDates(nextStart: number | null, nextEnd: number | null) {
    setStart(nextStart)
    setEnd(nextEnd)
    const dates = dateFilters(nextStart, nextEnd)
    if (dates) apply({ ...query, ...dates })
  }

  function submitText(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (hasIncompleteDateTime(event.currentTarget)) {
      toast.warning(t('请输入有效的起始和结束时间。'))
      return
    }
    const dates = dateFilters(start, end)
    if (!dates) return
    const values = new FormData(event.currentTarget)
    const text = (field: 'actor' | 'request_id') => String(values.get(field) ?? '').trim() || undefined
    apply({ ...query, ...dates, actor: isAdmin ? text('actor') : undefined, request_id: text('request_id') })
  }

  function clearText(field: 'actor' | 'request_id') {
    if (query[field] !== undefined) apply({ ...query, [field]: undefined })
  }

  function clearFilters() {
    setStart(null)
    setEnd(null)
    setResetVersion((version) => version + 1)
    apply({})
  }

  function refresh() {
    if (listError) setList((current) => ({ ...current, error: undefined }))
    else apply({ ...query })
  }

  const title = t(TITLES[scope])
  return (
    <section aria-label={title} className='flex min-w-0 flex-col gap-4'>
      <SearchFilterBar
        label={t('日志筛选')}
        search={<SearchInput key={resetVersion} name='request_id' label={t('请求 ID')} inlineLabel placeholder={t('完整请求 ID')} onClear={() => clearText('request_id')} />}
        filters={(
          <>
            {isAdmin && (
              <FilterSelect
                label={t('日志类别')} allLabel={t('全部类别')} value={query.category}
                options={CATEGORY_FILTERS.map(({ value, label }) => ({ value, label: t(label) }))}
                onChange={(category) => {
                  const action = category && query.action && !Object.hasOwn(ACTION_LABELS[category], query.action) ? undefined : query.action
                  apply({ ...query, category, action })
                }}
              />
            )}
            <FilterSelect
              label={t('审计动作')} allLabel={t('全部动作')} value={query.action}
              options={actions.map(([value, label]) => ({ value, label: t(label) }))}
              onChange={(action) => apply({ ...query, action })}
            />
            <FilterSelect
              label={t('操作结果')} allLabel={t('全部结果')} value={query.result}
              options={RESULT_FILTERS.map(({ value, label }) => ({ value, label: t(label) }))}
              onChange={(result) => apply({ ...query, result })}
            />
          </>
        )}
        timeRange={<DateTimeRangeFilter key={resetVersion} start={start} end={end} onChange={changeDates} />}
        advanced={isAdmin && (
          <SearchInput
            key={resetVersion} className='w-full @lg:w-56' name='actor' label={t('操作人')} inlineLabel
            placeholder={t('完整用户名')} onClear={() => clearText('actor')}
          />
        )}
        advancedCount={query.actor ? 1 : 0}
        onSubmit={submitText} onClear={clearFilters} onRefresh={refresh}
      />
      <Table aria-busy={loading}>
        <Table.ScrollContainer>
          <Table.Content aria-label={title} className={isAdmin ? 'min-w-[840px]' : 'min-w-[720px]'}>
            <Table.Header>
              <Table.Column isRowHeader className='whitespace-nowrap'>{t('时间')}</Table.Column>
              {isAdmin && <Table.Column className='whitespace-nowrap'>{t('日志类别')}</Table.Column>}
              <Table.Column>{t('操作人')}</Table.Column>
              <Table.Column>{t('审计动作')}</Table.Column>
              <Table.Column>{t('操作目标')}</Table.Column>
              <Table.Column className='whitespace-nowrap'>{t('操作结果')}</Table.Column>
              <Table.ActionColumn>{t('操作')}</Table.ActionColumn>
            </Table.Header>
            <Table.Body renderEmptyState={() => {
              if (loading) return <TableLoading label={t('加载中…')} />
              if (listError) return <p role='status' className='sticky start-0 w-[100cqw] max-w-full p-4 text-sm text-muted'>{t('可刷新后重试')}</p>
              return <TableEmptyState title={t(hasFilters ? '没有符合条件的日志' : '暂无审计记录')} description={t(hasFilters ? '调整筛选条件后再查询。' : SCOPE_DESCRIPTIONS[scope])} />
            }}>
              {(rows ?? []).map((entry) => (
                <Table.Row key={entry.id} id={entry.id}>
                  <Table.Cell className='whitespace-nowrap tabular-nums'>{formatTime(entry.created_time)}</Table.Cell>
                  {isAdmin && <Table.Cell className='whitespace-nowrap'>{t(entry.category === 'security' ? '安全事件' : '管理操作记录')}</Table.Cell>}
                  <Table.Cell className='max-w-40 wrap-anywhere'>{actorText(entry)}</Table.Cell>
                  <Table.Cell className='max-w-44 wrap-anywhere'>{t(actionLabel(entry))}</Table.Cell>
                  <Table.Cell className='max-w-40 wrap-anywhere'>{targetText(entry, t)}</Table.Cell>
                  <Table.Cell><AuditResultChip result={entry.result} /></Table.Cell>
                  <Table.ActionCell>
                    <Tooltip>
                      <Button size='sm' variant='ghost' isIconOnly aria-label={t('查看详情')} onPress={() => setDetail(entry)}><Eye aria-hidden className='size-4' /></Button>
                      <Tooltip.Content>{t('查看详情')}</Tooltip.Content>
                    </Tooltip>
                  </Table.ActionCell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
        <DataTablePagination
          label={t('日志分页')} page={page} lastPage={lastPage} pageSize={pageSize}
          maxPage={listError ? page : lastPage ?? pages.length} isDisabled={loading} onPageChange={(nextPage) => {
            if (nextPage === page) return
            setDetail(undefined)
            setList((current) => ({ ...current, request: { ...current.request, page: nextPage }, error: undefined }))
          }}
          onPageSizeChange={changePageSize}
        />
      </Table>
      {detail && <AuditDetail entry={detail} onClose={() => setDetail(undefined)} />}
    </section>
  )
}

export function AuditPage({ scope }: { scope: AuditScope }) {
  const { user } = useAuth()
  return user ? <AuditView key={`${user.id}-${user.role}-${scope}`} scope={scope} /> : null
}

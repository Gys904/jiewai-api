import { useRef, useState } from 'react'
import { Button, Chip, Dropdown, Input, Label, toast, type SortDescriptor } from '@heroui/react'
import { Ellipsis, Plus, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Link, Outlet, useNavigate } from 'react-router'
import {
  CHANNEL_STATUS, deleteChannel, deleteDisabledChannels, listChannels, searchChannels, setChannelStatus,
  testChannels, updateChannel, updateChannelBalance, type ChannelSummary, type ChannelTestScope,
} from '../../api/channel'
import { DataTable as Table, DataTablePagination } from '../../components/common/DataTable'
import { TableLoading } from '../../components/common/LoadingState'
import { PendingButton } from '../../components/common/PendingButton'
import { SearchFilterBar, SearchInput } from '../../components/common/SearchFilters'
import { TableEmptyState } from '../../components/common/TableEmptyState'
import { formatNumber, formatTime } from '../../lib/format'
import { ADMIN_CHANNEL_PATH, ADMIN_MODEL_PATH } from '../../routes/consolePaths'
import { AdminConfirm, AdminNotice } from '../user/AdminControls'
import { useAdminList, type AdminListQuery } from '../user/useAdminList'
import { parseChannelInteger } from './channelForm'
import { getProvider, PROXY_CHANNEL } from './providers'

export { ChannelDrawer } from './ChannelEditPage'

const COLUMNS = [
  { id: 'id', label: 'ID' },
  { id: 'name', label: '名称' },
  { id: 'group', label: '用户分组' },
  { id: 'type', label: '类型' },
  { id: 'status', label: '状态' },
  { id: 'response_time', label: '响应时间' },
  { id: 'balance', label: '余额' },
  { id: 'priority', label: '优先级', detail: true },
  { id: 'weight', label: '权重', detail: true },
] as const

type ChannelColumn = (typeof COLUMNS)[number]['id']
type ChannelRank = 'priority' | 'weight'
type ChannelOperation =
  | { type: 'batch-test' | 'delete' | 'rank' }
  | { type: 'balance' | 'status'; channelId: number }
type Deletion = { channel?: ChannelSummary }

const STATUS = {
  [CHANNEL_STATUS.enabled]: { label: '已启用', color: 'success' },
  [CHANNEL_STATUS.disabled]: { label: '手动禁用', color: 'danger' },
  [CHANNEL_STATUS.autoDisabled]: { label: '自动禁用', color: 'warning' },
} as const

function loadChannels({ keyword, page, pageSize }: AdminListQuery<null>, signal: AbortSignal) {
  return keyword ? searchChannels(keyword, signal) : listChannels(page, signal, pageSize)
}

export function ChannelPage() {
  const { t, i18n } = useTranslation()
  const navigate = useNavigate()
  const list = useAdminList(loadChannels, null, '无法加载渠道。')
  const { keyword, page, pageSize, rows } = list
  const [detail, setDetail] = useState(false)
  const [sort, setSort] = useState<SortDescriptor>()
  const [operation, setOperation] = useState<ChannelOperation>()
  const pending = operation !== undefined
  const running = useRef(false)
  const [deletion, setDeletion] = useState<Deletion>()
  const busy = pending || !!deletion
  const columns = COLUMNS.filter((column) => detail || !('detail' in column))
  const sortColumn = columns.find(({ id }) => id === sort?.column)?.id
  const sortedRows = sort && sortColumn ? rows.toSorted((left, right) => {
    const a = left[sortColumn] ?? 0
    const b = right[sortColumn] ?? 0
    const cmp = typeof a === 'number' && typeof b === 'number' ? a - b : String(a).localeCompare(String(b), i18n.language, { numeric: true })
    return sort.direction === 'descending' ? -cmp : cmp
  }) : rows
  const visibleRows = keyword ? sortedRows.slice(page * pageSize, (page + 1) * pageSize) : sortedRows

  async function run(operation: ChannelOperation, action: () => Promise<string>, reload = true) {
    if (running.current) return
    running.current = true
    setOperation(operation)
    try {
      const message = await action()
      toast.success(t(message))
    } catch (error) {
      toast.danger(t('渠道操作失败，请重试。'), {
        description: error instanceof Error ? error.message : undefined,
      })
    } finally {
      if (reload) list.refresh()
      running.current = false
      setOperation(undefined)
    }
  }

  function startTests(scope: ChannelTestScope) {
    void run({ type: 'batch-test' }, async () => {
      await testChannels(scope)
      return '渠道测试已在后台启动。完成后可刷新列表查看结果。'
    }, false)
  }

  async function confirmDelete() {
    if (!deletion || running.current) return
    running.current = true
    setOperation({ type: 'delete' })
    try {
      const channel = deletion.channel
      if (channel) {
        await deleteChannel(channel.id)
        toast.success(t('已删除渠道。'))
      } else {
        const count = await deleteDisabledChannels()
        toast.success(t('已删除 {{value}} 个禁用渠道。', { value: count }))
      }
      setDeletion(undefined)
      list.refresh()
    } catch (error) {
      toast.danger(error instanceof Error && error.message ? error.message : t('删除渠道失败，请重试。'))
    } finally {
      running.current = false
      setOperation(undefined)
    }
  }

  function openDelete(channel?: ChannelSummary) {
    setDeletion({ channel })
  }

  function rankInput(row: ChannelSummary, field: ChannelRank) {
    const current = row[field] ?? 0
    const value = row.name || `#${row.id}`
    return (
      <Input
        key={`${row.id}-${field}-${current}`}
        aria-label={field === 'priority' ? t('{{value}} 的优先级', { value }) : t('{{value}} 的权重', { value })}
        className='w-24 tabular-nums'
        inputMode='numeric'
        defaultValue={String(current)}
        disabled={busy}
        onKeyDown={(event) => { if (event.key === 'Enter') event.currentTarget.blur() }}
        onBlur={(event) => {
          if (busy) return
          const input = event.currentTarget
          let parsed: number
          try {
            parsed = parseChannelInteger(t, input.value, field === 'priority' ? t('优先级') : t('权重'), field === 'weight')
          } catch (error) {
            input.value = String(current)
            toast.danger(t('数值无效'), { description: error instanceof Error ? error.message : undefined })
            return
          }
          input.value = String(current)
          if (parsed !== current) void run({ type: 'rank' }, async () => {
            await updateChannel({ id: row.id, [field]: parsed })
            return field === 'priority' ? '已更新优先级。' : '已更新权重。'
          })
        }}
      />
    )
  }

  function formatBalance(row: ChannelSummary) {
    const unit = getProvider(row.type).balance
    if (!unit) return t('不支持查询')
    if (!row.balance_updated_time && row.balance === 0) return t('查询余额')
    if (unit === 'quota') return formatNumber(row.balance)
    if (unit === 'usd') return `$${row.balance.toFixed(2)}`
    return `¥${(unit === 'cny-scaled' ? row.balance / 10000 : row.balance).toFixed(2)}`
  }

  function renderCell(row: ChannelSummary, column: ChannelColumn) {
    switch (column) {
      case 'name':
        return (
          <Link
            to={`${ADMIN_CHANNEL_PATH}/edit/${row.id}`} state={{ fromChannelList: true }} aria-haspopup='dialog'
            className='font-medium text-accent underline-offset-4 hover:underline'
          >
            {row.name || t('未命名')}
          </Link>
        )
      case 'group':
        return row.group || '—'
      case 'type':
        return t(getProvider(row.type).label, { value: row.type })
      case 'status': {
        const status = STATUS[row.status as keyof typeof STATUS] ?? { label: '未知', color: 'default' as const }
        return <Chip size='sm' color={status.color} variant='soft'><Chip.Label>{t(status.label)}</Chip.Label></Chip>
      }
      case 'response_time':
        if (!row.test_time) return t('未测试')
        return (
          <div className='flex flex-col'>
            <span>{row.response_time > 0 ? `${formatNumber(row.response_time)} ms` : t('测试失败')}</span>
            <span className='text-xs text-muted'>{formatTime(row.test_time)}</span>
          </div>
        )
      case 'balance':
        return getProvider(row.type).balance ? (
          <PendingButton
            size='sm'
            variant='ghost'
            className='-ml-2'
            aria-label={t('查询 {{value}} 的余额', { value: row.name || `#${row.id}` })}
            isDisabled={busy}
            isPending={operation?.type === 'balance' && operation.channelId === row.id}
            onPress={() => {
              void run({ type: 'balance', channelId: row.id }, async () => {
                await updateChannelBalance(row.id)
                return '渠道余额已刷新。'
              })
            }}
          >
            {formatBalance(row)}
          </PendingButton>
        ) : formatBalance(row)
      case 'priority':
      case 'weight':
        return rankInput(row, column)
      case 'id':
        return row.id
    }
  }

  return (
    <div className='flex min-w-0 flex-col gap-4'>
      <SearchFilterBar
        search={<SearchInput placeholder={t('搜索渠道 ID 或名称')} isDisabled={busy} onSearch={list.search} />}
        actions={(
          <>
            <PendingButton
              size='sm'
              variant='outline'
              icon={<RefreshCw aria-hidden className='size-4' />}
              isDisabled={busy || list.isLoading}
              isPending={list.loadingAction === 'refresh'}
              onPress={list.refresh}
            >
              {t('刷新')}
            </PendingButton>
            <Button size='sm' variant='outline' aria-pressed={detail} onPress={() => setDetail((current) => !current)}>
              {detail ? t('隐藏详情列') : t('显示详情列')}
            </Button>
            <Dropdown>
              <PendingButton size='sm' variant='outline' isDisabled={busy} isPending={operation?.type === 'batch-test'}>{t('批量操作')}</PendingButton>
              <Dropdown.Popover placement='bottom end'>
                <Dropdown.Menu aria-label={t('渠道批量操作')}>
                  <Dropdown.Item id='all' onAction={() => startTests('all')}><Label>{t('测试所有渠道')}</Label></Dropdown.Item>
                  <Dropdown.Item id='disabled' onAction={() => startTests('disabled')}><Label>{t('测试禁用渠道')}</Label></Dropdown.Item>
                  <Dropdown.Item id='delete' variant='danger' onAction={() => openDelete()}><Label>{t('删除禁用渠道')}</Label></Dropdown.Item>
                </Dropdown.Menu>
              </Dropdown.Popover>
            </Dropdown>
            <Button
              size='sm' aria-haspopup='dialog' isDisabled={busy}
              onPress={() => void navigate(`${ADMIN_CHANNEL_PATH}/add`, { state: { fromChannelList: true } })}
            >
              <Plus aria-hidden className='size-4' />{t('新建渠道')}
            </Button>
          </>
        )}
      />
      {list.error && <AdminNotice status='danger'>{list.error}</AdminNotice>}
      <Table aria-busy={list.isLoading || pending}>
        <Table.ScrollContainer>
          <Table.Content aria-label={t('渠道列表')} className={detail ? 'min-w-[1150px]' : 'min-w-[850px]'} sortDescriptor={sortColumn ? sort : undefined} onSortChange={setSort}>
            <Table.Header>
              {columns.map(({ id, label }) => (
                <Table.Column key={id} id={id} isRowHeader={id === 'name'} allowsSorting className='whitespace-nowrap'>
                  {({ sortDirection }) => <Table.SortableColumnHeader sortDirection={sortDirection}>{t(label)}</Table.SortableColumnHeader>}
                </Table.Column>
              ))}
              <Table.ActionColumn>{t('操作')}</Table.ActionColumn>
            </Table.Header>
            <Table.Body renderEmptyState={() => {
              if (list.isLoading) return <TableLoading label={t('正在加载渠道…')} />
              if (list.error) return <p role='status' className='p-4 text-sm text-muted'>{t('可刷新后重试')}</p>
              return (
                <TableEmptyState
                  title={t(keyword ? '没有匹配的渠道' : '暂无渠道')}
                  description={t(keyword ? '试试更换关键词或清除搜索。' : '添加渠道以连接模型服务。')}
                />
              )
            }}>
              {visibleRows.map((row) => {
                const enabled = row.status === CHANNEL_STATUS.enabled
                const name = row.name || `#${row.id}`
                return (
                  <Table.Row key={row.id} id={row.id}>
                    {columns.map(({ id }) => (
                      <Table.Cell key={id} className={id === 'name' || id === 'group' ? 'max-w-56 wrap-anywhere' : 'whitespace-nowrap tabular-nums'}>
                        {renderCell(row, id)}
                      </Table.Cell>
                    ))}
                    <Table.ActionCell>
                      <div className='flex items-center justify-center gap-1 whitespace-nowrap'>
                        {row.type !== PROXY_CHANNEL && (
                          <Link
                            to={`${ADMIN_MODEL_PATH}?channel_id=${row.id}`}
                            className='inline-flex min-h-8 items-center px-2 text-sm text-accent underline-offset-4 hover:underline'
                          >
                            {t('模型管理')}
                          </Link>
                        )}
                        <Dropdown>
                          <PendingButton
                            size='sm'
                            isIconOnly
                            variant='ghost'
                            aria-label={t('渠道操作 {{value}}', { value: name })}
                            icon={<Ellipsis aria-hidden className='size-4' />}
                            isDisabled={busy}
                            isPending={operation?.type === 'status' && operation.channelId === row.id}
                          />
                          <Dropdown.Popover placement='bottom end'>
                            <Dropdown.Menu aria-label={t('渠道操作')}>
                              <Dropdown.Item
                                id='edit'
                                onAction={() => void navigate(`${ADMIN_CHANNEL_PATH}/edit/${row.id}`, { state: { fromChannelList: true } })}
                              >
                                <Label>{t('编辑')}</Label>
                              </Dropdown.Item>
                              <Dropdown.Item id='status' onAction={() => {
                                void run({ type: 'status', channelId: row.id }, async () => {
                                  await setChannelStatus(row.id, enabled ? CHANNEL_STATUS.disabled : CHANNEL_STATUS.enabled)
                                  return enabled ? '渠道已禁用。' : '渠道已启用。'
                                })
                              }}><Label>{enabled ? t('禁用') : t('启用')}</Label></Dropdown.Item>
                              <Dropdown.Item id='delete' variant='danger' onAction={() => openDelete(row)}><Label>{t('删除')}</Label></Dropdown.Item>
                            </Dropdown.Menu>
                          </Dropdown.Popover>
                        </Dropdown>
                      </div>
                    </Table.ActionCell>
                  </Table.Row>
                )
              })}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
        <DataTablePagination
          label={t('渠道分页')}
          page={page}
          maxPage={list.maxPage}
          lastPage={list.lastPage}
          pageSize={pageSize}
          isDisabled={busy || list.isLoading}
          onPageChange={list.goToPage}
          onPageSizeChange={list.changePageSize}
        />
      </Table>
      {deletion && (
        <AdminConfirm
          title={deletion.channel ? t('删除渠道') : t('删除禁用渠道')}
          description={deletion.channel
            ? t('确定删除「{{value}}」吗？此操作无法撤销。', { value: deletion.channel.name || `#${deletion.channel.id}` })
            : t('将删除所有手动或自动禁用的渠道。此操作无法撤销。')}
          action={t('确认删除')}
          danger
          pending={pending}
          onClose={() => { if (!running.current) setDeletion(undefined) }}
          onConfirm={() => void confirmDelete()}
        />
      )}
      <Outlet context={list.refresh} />
    </div>
  )
}

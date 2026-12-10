import { useRef, useState } from 'react'
import { Button, Chip, Dropdown, Label, toast, type SortDescriptor } from '@heroui/react'
import { Ellipsis, Plus, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Outlet, useNavigate } from 'react-router'
import {
  deleteRedemption, getRedemption, listRedemptions, searchRedemptions, setRedemptionStatus,
  REDEMPTION_DISABLED, REDEMPTION_ENABLED, REDEMPTION_USED, type Redemption,
} from '../../api/redemption'
import { DataTable as Table, DataTablePagination } from '../../components/common/DataTable'
import { TableLoading } from '../../components/common/LoadingState'
import { PendingButton } from '../../components/common/PendingButton'
import { SearchFilterBar, SearchInput } from '../../components/common/SearchFilters'
import { TableEmptyState } from '../../components/common/TableEmptyState'
import { useStatus } from '../../contexts/status'
import { compareAmounts, formatAmount } from '../../lib/amount'
import { formatTime } from '../../lib/format'
import { ADMIN_REDEMPTION_PATH } from '../../routes/consolePaths'
import { AdminConfirm, AdminNotice } from '../user/AdminControls'
import { useAdminList, type AdminListQuery } from '../user/useAdminList'
import { RedemptionCodes } from './RedemptionCodes'

export { RedemptionDialog } from './RedemptionForm'

const STATES = {
  [REDEMPTION_ENABLED]: { label: '未使用', color: 'success' },
  [REDEMPTION_DISABLED]: { label: '已禁用', color: 'danger' },
  [REDEMPTION_USED]: { label: '已兑换', color: 'default' },
} as const

const UNKNOWN = { label: '未知', color: 'default' } as const
const COLUMNS = [
  { id: 'id', label: 'ID' },
  { id: 'name', label: '名称' },
  { id: 'status', label: '状态' },
  { id: 'amount', label: '金额' },
  { id: 'created_time', label: '创建时间' },
  { id: 'redeemed_time', label: '兑换时间' },
] as const

const ACTION_COPY = {
  enable: { label: '启用', title: '启用兑换码', description: '确定启用兑换码「{{value}}」吗？', confirm: '确认启用', success: '兑换码已启用。' },
  disable: { label: '禁用', title: '禁用兑换码', description: '确定禁用兑换码「{{value}}」吗？', confirm: '确认禁用兑换码', success: '兑换码已禁用。' },
  delete: { label: '删除', title: '删除兑换码', description: '确定删除兑换码「{{value}}」吗？', confirm: '确认删除', success: '兑换码已删除。' },
} as const

type Action = keyof typeof ACTION_COPY
type Column = typeof COLUMNS[number]['id']

function loadCodes({ keyword, page, pageSize }: AdminListQuery<'id'>, signal: AbortSignal) {
  return keyword ? searchRedemptions(keyword, signal) : listRedemptions(page, signal, pageSize)
}

function compareRows(a: Redemption, b: Redemption, column: Column, locale?: string) {
  if (column === 'amount') return compareAmounts(a.amount, b.amount)
  return column === 'name' ? a.name.localeCompare(b.name, locale, { numeric: true }) : a[column] - b[column]
}

function RedemptionActions({ redemption, disabled, onAction }: {
  redemption: Redemption
  disabled: boolean
  onAction: (action: Action) => void
}) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const { id, name, status } = redemption
  const toggle = status === REDEMPTION_ENABLED ? 'disable' : 'enable'
  const canToggle = status === REDEMPTION_ENABLED || status === REDEMPTION_DISABLED
  const value = name || `#${id}`

  return (
    <Dropdown>
      <Button isIconOnly size='sm' variant='ghost' aria-label={t('管理兑换码 {{value}}', { value })} isDisabled={disabled}>
        <Ellipsis aria-hidden className='size-4' />
      </Button>
      <Dropdown.Popover placement='bottom end'>
        <Dropdown.Menu aria-label={t('兑换码 {{value}} 的操作', { value })}>
          <Dropdown.Item
            id='edit'
            onAction={() => void navigate(`${ADMIN_REDEMPTION_PATH}/edit/${id}`, { state: { fromRedemptionList: true } })}
          >
            <Label>{t('编辑')}</Label>
          </Dropdown.Item>
          {canToggle && <Dropdown.Item id={toggle} onAction={() => onAction(toggle)}><Label>{t(ACTION_COPY[toggle].label)}</Label></Dropdown.Item>}
          <Dropdown.Item id='delete' variant='danger' onAction={() => onAction('delete')}><Label>{t('删除')}</Label></Dropdown.Item>
        </Dropdown.Menu>
      </Dropdown.Popover>
    </Dropdown>
  )
}

export function RedemptionPage() {
  const { t, i18n } = useTranslation()
  const navigate = useNavigate()
  const { status } = useStatus()
  const list = useAdminList<Redemption, 'id'>(loadCodes, 'id', '加载兑换码失败。')
  const [sort, setSort] = useState<SortDescriptor>()
  const [selection, setSelection] = useState<{ redemption: Redemption; action: Action }>()
  const [pending, setPending] = useState(false)
  const inFlight = useRef(false)
  const { keyword, page, pageSize } = list
  const sortedColumn = COLUMNS.find(({ id }) => id === sort?.column)?.id
  const sorted = sortedColumn ? list.rows.toSorted((a, b) => (
    compareRows(a, b, sortedColumn, i18n.language) * (sort?.direction === 'ascending' ? 1 : -1) || b.id - a.id
  )) : keyword ? list.rows.toSorted((a, b) => b.id - a.id) : list.rows
  const rows = keyword ? sorted.slice(page * pageSize, (page + 1) * pageSize) : sorted
  const selectionCopy = selection && ACTION_COPY[selection.action]

  const confirm = async () => {
    if (!selection || inFlight.current) return
    const { redemption, action } = selection
    inFlight.current = true
    setPending(true)
    try {
      if (action === 'delete') {
        await deleteRedemption(redemption.id)
      } else {
        const latest = await getRedemption(redemption.id)
        if (latest.status !== redemption.status) {
          list.refresh()
          toast.warning(t('兑换码状态已变化。请关闭窗口后查看最新状态。'))
          return
        }
        await setRedemptionStatus(redemption.id, action === 'enable' ? REDEMPTION_ENABLED : REDEMPTION_DISABLED)
      }
      setSelection(undefined)
      toast.success(t(ACTION_COPY[action].success))
      list.refresh()
    } catch (error) {
      toast.danger(error instanceof Error && error.message ? error.message : t('操作失败。'))
    } finally {
      inFlight.current = false
      setPending(false)
    }
  }

  return (
    <div className='flex flex-col gap-4'>
      <SearchFilterBar
        search={<SearchInput placeholder={t('搜索兑换码 ID 或名称')} onSearch={list.search} />}
        actions={(
          <>
            <PendingButton
              size='sm'
              variant='outline'
              icon={<RefreshCw aria-hidden className='size-4' />}
              isDisabled={list.isLoading}
              isPending={list.loadingAction === 'refresh'}
              onPress={list.refresh}
            >
              {t('刷新')}
            </PendingButton>
            <Button
              size='sm' aria-haspopup='dialog'
              onPress={() => void navigate(`${ADMIN_REDEMPTION_PATH}/add`, { state: { fromRedemptionList: true } })}
            >
              <Plus aria-hidden className='size-4' />
              {t('新建兑换码')}
            </Button>
          </>
        )}
      />

      {list.error && <AdminNotice status='danger'>{list.error}</AdminNotice>}

      <Table aria-busy={list.isLoading}>
        <Table.ScrollContainer>
          <Table.Content aria-label={t('兑换码列表')} className='min-w-[880px]' sortDescriptor={sort} onSortChange={setSort}>
            <Table.Header>
              {COLUMNS.map(({ id, label }) => (
                <Table.Column key={id} id={id} isRowHeader={id === 'name'} allowsSorting className='whitespace-nowrap'>
                  {({ sortDirection }) => <Table.SortableColumnHeader sortDirection={sortDirection}>{t(label)}</Table.SortableColumnHeader>}
                </Table.Column>
              ))}
              <Table.Column>{t('兑换码')}</Table.Column>
              <Table.ActionColumn>{t('操作')}</Table.ActionColumn>
            </Table.Header>
            <Table.Body renderEmptyState={() => {
              if (list.isLoading) return <TableLoading label={t('正在加载兑换码…')} />
              if (list.error) return <p role='status' className='p-4 text-sm text-muted'>{t('可刷新后重试')}</p>
              return (
                <TableEmptyState
                  title={t(keyword ? '没有匹配的兑换码' : '暂无兑换码')}
                  description={t(keyword ? '试试更换关键词或清除搜索。' : '生成兑换码后，用户可用它充值。')}
                />
              )
            }}>
              {rows.map((redemption) => {
                const state = STATES[redemption.status as keyof typeof STATES] ?? UNKNOWN
                return (
                  <Table.Row key={redemption.id} id={redemption.id}>
                    <Table.Cell className='tabular-nums'>{redemption.id}</Table.Cell>
                    <Table.Cell className='max-w-52 wrap-anywhere font-medium'>{redemption.name || t('未命名')}</Table.Cell>
                    <Table.Cell className='whitespace-nowrap'><Chip size='sm' color={state.color} variant='soft'>{t(state.label)}</Chip></Table.Cell>
                    <Table.Cell className='whitespace-nowrap tabular-nums'>{formatAmount(redemption.amount, status?.display_currency)}</Table.Cell>
                    <Table.Cell className='whitespace-nowrap tabular-nums'>{formatTime(redemption.created_time)}</Table.Cell>
                    <Table.Cell className='whitespace-nowrap tabular-nums'>{redemption.redeemed_time > 0 ? formatTime(redemption.redeemed_time) : t('尚未兑换')}</Table.Cell>
                    <Table.Cell>{redemption.key ? <RedemptionCodes codes={[redemption.key]} /> : '—'}</Table.Cell>
                    <Table.ActionCell>
                      <RedemptionActions redemption={redemption} disabled={!!selection} onAction={(action) => setSelection({ redemption, action })} />
                    </Table.ActionCell>
                  </Table.Row>
                )
              })}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
        <DataTablePagination
          label={t('兑换码分页')}
          page={page}
          maxPage={list.maxPage}
          lastPage={list.lastPage}
          pageSize={pageSize}
          isDisabled={list.isLoading || !!selection}
          onPageChange={list.goToPage}
          onPageSizeChange={list.changePageSize}
        />
      </Table>

      {selection && selectionCopy && (
        <AdminConfirm
          title={t(selectionCopy.title)}
          description={t(selectionCopy.description, { value: selection.redemption.name || `#${selection.redemption.id}` })}
          action={t(selectionCopy.confirm)}
          danger={selection.action === 'delete'}
          pending={pending}
          onClose={() => { if (!inFlight.current) setSelection(undefined) }}
          onConfirm={() => void confirm()}
        />
      )}
      <Outlet context={list.refresh} />
    </div>
  )
}

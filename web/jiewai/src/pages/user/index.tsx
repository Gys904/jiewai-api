import { Suspense, useState } from 'react'
import { Button, Chip, toast, type SortDescriptor } from '@heroui/react'
import { Plus, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Outlet, useNavigate } from 'react-router'
import {
  listAdminUsers, searchAdminUsers, USER_ROLE_COMMON, USER_STATUS_DISABLED, USER_STATUS_ENABLED,
  type AdminUser, type AdminUserOrder,
} from '../../api/adminUsers'
import { DataTable as Table, DataTablePagination } from '../../components/common/DataTable'
import { TableLoading } from '../../components/common/LoadingState'
import { PendingButton } from '../../components/common/PendingButton'
import { SearchFilterBar, SearchInput } from '../../components/common/SearchFilters'
import { TableEmptyState } from '../../components/common/TableEmptyState'
import { ROLE_ADMIN, ROLE_ROOT } from '../../constants/roles'
import { useAuth } from '../../contexts/auth'
import { useStatus } from '../../contexts/status'
import { compareAmounts, formatAmount } from '../../lib/amount'
import { formatNumber } from '../../lib/format'
import { ADMIN_USER_PATH } from '../../routes/consolePaths'
import { AdminNotice } from './AdminControls'
import { UserActionDialog, UserRowActions, type UserAction } from './UserActions'
import { useAdminList, type AdminListQuery } from './useAdminList'

const COLUMNS = [
  { id: 'id', label: 'ID' },
  { id: 'username', label: '用户名' },
  { id: 'group', label: '分组' },
  { id: 'balance', label: '余额' },
  { id: 'spent_amount', label: '已消费金额' },
  { id: 'request_count', label: '请求次数' },
  { id: 'role', label: '角色' },
  { id: 'status', label: '状态' },
] as const

const ROLES = {
  [USER_ROLE_COMMON]: { label: '普通用户', color: 'default' },
  [ROLE_ADMIN]: { label: '管理员', color: 'accent' },
  [ROLE_ROOT]: { label: '超级管理员', color: 'warning' },
} as const

const STATUSES = {
  [USER_STATUS_ENABLED]: { label: '已启用', color: 'success' },
  [USER_STATUS_DISABLED]: { label: '已禁用', color: 'danger' },
} as const

const UNKNOWN = { label: '未知', color: 'default' } as const

function loadUsers({ keyword, page, pageSize, order }: AdminListQuery<AdminUserOrder>, signal: AbortSignal) {
  return keyword ? searchAdminUsers(keyword, signal) : listAdminUsers(page, order, signal, pageSize)
}

export function UserPage() {
  const { t, i18n } = useTranslation()
  const { user } = useAuth()
  const { status } = useStatus()
  const navigate = useNavigate()
  const list = useAdminList<AdminUser, AdminUserOrder>(loadUsers, 'id', '加载用户失败。')
  const [selection, setSelection] = useState<{ user: AdminUser; action: UserAction }>()
  const [sort, setSort] = useState<SortDescriptor>()
  const { keyword, page, pageSize, rows } = list
  const sortColumn = COLUMNS.find(({ id }) => id === sort?.column)?.id
  const orderedRows = keyword ? rows.toSorted((left, right) => right.id - left.id) : rows
  const sortedRows = sort && sortColumn ? orderedRows.toSorted((left, right) => {
    const a = left[sortColumn]
    const b = right[sortColumn]
    const comparison = sortColumn === 'balance' || sortColumn === 'spent_amount' ? compareAmounts(left[sortColumn], right[sortColumn])
      : typeof a === 'number' && typeof b === 'number' ? a - b : String(a).localeCompare(String(b), i18n.language, { numeric: true })
    return sort.direction === 'descending' ? -comparison : comparison
  }) : orderedRows
  const visibleRows = keyword ? sortedRows.slice(page * pageSize, (page + 1) * pageSize) : sortedRows

  return (
    <div className='flex flex-col gap-4'>
      <SearchFilterBar
        search={<SearchInput placeholder={t('搜索用户 ID、用户名、显示名称或邮箱')} onSearch={list.search} />}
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
            <Button size='sm' onPress={() => { void navigate(`${ADMIN_USER_PATH}/add`, { state: { fromUserList: true } }) }}>
              <Plus aria-hidden className='size-4' />
              {t('新建用户')}
            </Button>
          </>
        )}
      />

      {list.error && <AdminNotice status='danger'>{list.error}</AdminNotice>}

      <Table aria-busy={list.isLoading}>
        <Table.ScrollContainer>
          <Table.Content aria-label={t('用户列表')} className='min-w-[880px]' sortDescriptor={sort} onSortChange={setSort}>
            <Table.Header>
              {COLUMNS.map(({ id, label }) => (
                <Table.Column key={id} id={id} isRowHeader={id === 'username'} allowsSorting className='whitespace-nowrap'>
                  {({ sortDirection }) => <Table.SortableColumnHeader sortDirection={sortDirection}>{t(label)}</Table.SortableColumnHeader>}
                </Table.Column>
              ))}
              <Table.ActionColumn>{t('操作')}</Table.ActionColumn>
            </Table.Header>
            <Table.Body renderEmptyState={() => {
              if (list.isLoading) return <TableLoading label={t('正在加载用户…')} />
              if (list.error) return <p role='status' className='p-4 text-sm text-muted'>{t('可刷新后重试')}</p>
              return (
                <TableEmptyState
                  title={t(keyword ? '没有匹配的用户' : '暂无用户')}
                  description={t(keyword ? '试试更换关键词或清除搜索。' : '用户注册或由管理员添加后会显示在这里。')}
                />
              )
            }}>
              {visibleRows.map((target) => {
                const role = ROLES[target.role as keyof typeof ROLES] ?? UNKNOWN
                const state = STATUSES[target.status as keyof typeof STATUSES] ?? UNKNOWN
                return (
                  <Table.Row key={target.id} id={target.id}>
                    <Table.Cell className='text-xs whitespace-nowrap text-muted tabular-nums'>{target.id}</Table.Cell>
                    <Table.Cell className='max-w-64 wrap-anywhere'>
                      <p className='leading-tight font-medium'>{target.username}</p>
                      {target.display_name && target.display_name !== target.username && (
                        <p className='text-xs leading-tight text-muted'>{target.display_name}</p>
                      )}
                    </Table.Cell>
                    <Table.Cell className='max-w-36 wrap-anywhere'>{target.group || '—'}</Table.Cell>
                    <Table.Cell className='whitespace-nowrap tabular-nums'>{formatAmount(target.balance, status?.display_currency)}</Table.Cell>
                    <Table.Cell className='whitespace-nowrap tabular-nums'>{formatAmount(target.spent_amount, status?.display_currency)}</Table.Cell>
                    <Table.Cell className='whitespace-nowrap tabular-nums'>{formatNumber(target.request_count)}</Table.Cell>
                    <Table.Cell className='whitespace-nowrap'><Chip size='sm' color={role.color} variant='soft'>{t(role.label)}</Chip></Table.Cell>
                    <Table.Cell className='whitespace-nowrap'><Chip size='sm' color={state.color} variant='soft'>{t(state.label)}</Chip></Table.Cell>
                    <Table.ActionCell>
                      <UserRowActions
                        user={target}
                        actorRole={user?.role ?? 0}
                        isDisabled={!!selection}
                        onAction={(action) => setSelection({ user: target, action })}
                      />
                    </Table.ActionCell>
                  </Table.Row>
                )
              })}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
        <DataTablePagination
          label={t('用户分页')} page={page} maxPage={list.maxPage} lastPage={list.lastPage} pageSize={pageSize}
          isDisabled={list.isLoading || !!selection} onPageChange={list.goToPage} onPageSizeChange={list.changePageSize}
        />
      </Table>

      {selection && (
        <UserActionDialog
          user={selection.user}
          action={selection.action}
          onClose={() => setSelection(undefined)}
          onDone={({ key, value, username }) => {
            setSelection(undefined)
            toast.success(t(key, { value, username }))
            list.refresh()
          }}
        />
      )}

      <Suspense fallback={null}>
        <Outlet context={list.refresh} />
      </Suspense>
    </div>
  )
}

import { Suspense, useEffect, useState } from 'react'
import {
  Alert, AlertDialog, Button, Input, Label, Modal, Switch, TextField, toast, type SortDescriptor,
} from '@heroui/react'
import { Copy, Plus, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Outlet, useLocation, useNavigate } from 'react-router'
import { deleteToken, listTokens, searchTokens, setTokenStatus, type TokenOrder } from '../../api/token'
import { DataTable as Table, DataTablePagination } from '../../components/common/DataTable'
import { TableLoading } from '../../components/common/LoadingState'
import { SearchFilterBar, SearchInput } from '../../components/common/SearchFilters'
import { TableEmptyState } from '../../components/common/TableEmptyState'
import { useStatus } from '../../contexts/status'
import { formatAmount } from '../../lib/amount'
import { formatTime } from '../../lib/format'
import type { Token } from '../../types/api'
import { TokenActions } from './TokenActions'
import type { TokenSaved } from './TokenDialog'

const DEFAULT_PAGE_SIZE = 10

const COLUMNS = [
  { id: 'name', label: '名称' },
  { id: 'key', label: 'API密钥' },
  { id: 'spent_amount', label: '用量' },
  { id: 'remaining_amount', label: '剩余额度' },
  { id: 'expired_time', label: '过期时间' },
  { id: 'status', label: '状态' },
  { id: 'accessed_time', label: '上次使用时间' },
  { id: 'created_time', label: '创建时间' },
] as const

interface TokenListState {
  request: { keyword: string; order?: TokenOrder; page: number; pageSize: number }
  action?: 'refresh'
  pages: Token[][]
  searchRows?: Token[]
  lastPage?: number
  error?: string | true
}

type Overlay =
  | { kind: 'delete'; token: Token }
  | { kind: 'copy'; client?: string; value: string }

function identifyRows(tokens: Token[], page: number) {
  return tokens.map((token, index) => ({ token, key: `${page}-${index}-${token.id}` }))
}

export function TokenPage() {
  const { t, i18n } = useTranslation()
  const navigate = useNavigate()
  const { pathname } = useLocation()
  const { status } = useStatus()
  const [searchVersion, setSearchVersion] = useState(0)
  const [list, setList] = useState<TokenListState>({
    request: { keyword: '', page: 0, pageSize: DEFAULT_PAGE_SIZE },
    pages: [],
  })
  const [overlay, setOverlay] = useState<Overlay | null>(null)
  const [pendingMutation, setPendingMutation] = useState<'status' | 'delete' | null>(null)

  const { request, action, pages, searchRows, error: listError, lastPage } = list
  const { keyword, order, page, pageSize } = request
  const isLoading = (keyword ? searchRows === undefined : pages[page] === undefined) && !listError
  const isRefreshing = isLoading && action === 'refresh'
  const isUpdating = pendingMutation !== null

  useEffect(() => {
    if (!isLoading) return
    const controller = new AbortController()
    const { keyword, order, page, pageSize } = request
    const result = keyword
      ? searchTokens(keyword, order, controller.signal)
      : listTokens(page, order, controller.signal, pageSize)

    result.then((data) => {
      if (controller.signal.aborted) return
      const tokens = data ?? []
      setList((current) => {
        if (current.request !== request) return current
        if (!Array.isArray(tokens)) return { ...current, error: true }
        if (keyword) return { ...current, searchRows: tokens }
        if (tokens.length === 0 && page > 0) {
          return { ...current, request: { ...request, page: page - 1 }, lastPage: page - 1 }
        }
        const pages = [...current.pages]
        pages[page] = tokens
        return { ...current, pages, lastPage: tokens.length < pageSize ? page : current.lastPage }
      })
    }).catch((err: unknown) => {
      if (controller.signal.aborted) return
      const error = (err instanceof Error && err.message) || true
      setList((current) => current.request === request ? { ...current, error } : current)
    })

    return () => controller.abort()
  }, [isLoading, request])

  const loadFirstPage = (nextKeyword: string, nextOrder?: TokenOrder, action?: TokenListState['action']) => {
    setList((current) => ({
      request: { ...current.request, keyword: nextKeyword, order: nextOrder, page: 0 },
      pages: [],
      action,
    }))
  }

  const changePageSize = (pageSize: number) => {
    setList((current) => {
      if (current.request.pageSize === pageSize) return current
      return { request: { ...current.request, page: 0, pageSize }, pages: [], searchRows: current.searchRows }
    })
  }

  const refresh = () => {
    if (listError) {
      setList((current) => ({ ...current, error: undefined, action: 'refresh' }))
    } else {
      loadFirstPage(keyword, order, 'refresh')
    }
  }

  const goToPage = (next: number) => {
    if (next === page) return
    setList((current) => ({ ...current, request: { ...current.request, page: next }, error: undefined, action: undefined }))
  }

  const changeSort = ({ column, direction }: SortDescriptor) => {
    if (isUpdating) return
    const sortColumn = COLUMNS.find(({ id }) => id === column)?.id
    if (!sortColumn || sortColumn === 'key') return
    loadFirstPage(keyword, { column: sortColumn, direction })
  }

  const changeStatus = async (token: Token, enabled: boolean) => {
    setPendingMutation('status')
    try {
      const updated = await setTokenStatus(token.id, enabled ? 1 : 2)
      if (order?.column === 'status') {
        loadFirstPage(keyword, order)
      } else {
        const updateRows = (tokens: Token[]) => tokens.map((row) => row.id === token.id ? updated : row)
        setList((current) => ({
          ...current,
          pages: current.pages.map(updateRows),
          searchRows: current.searchRows && updateRows(current.searchRows),
        }))
      }
      toast.success(t(enabled ? '令牌已启用' : '令牌已禁用'))
    } catch (err) {
      const message = err instanceof Error ? err.message : ''
      toast.danger(message && i18n.exists(message) ? t(message) : message || t('更新状态失败'))
    } finally {
      setPendingMutation(null)
    }
  }

  const confirmDelete = async () => {
    if (overlay?.kind !== 'delete' || isUpdating) return
    setPendingMutation('delete')
    try {
      await deleteToken(overlay.token.id)
      setOverlay(null)
      toast.success(t('令牌已删除'))
      loadFirstPage(keyword, order)
    } catch (err) {
      toast.danger((err instanceof Error && err.message) || t('删除令牌失败'))
    } finally {
      setPendingMutation(null)
    }
  }

  const copyValue = async (value: string, client?: string) => {
    try {
      await navigator.clipboard.writeText(value)
      setOverlay((current) => current?.kind === 'copy' ? null : current)
      toast.success(client ? t('已复制 {{name}} 导入链接', { name: client }) : t('已复制令牌密钥'))
    } catch {
      setOverlay({ kind: 'copy', value, client })
      toast.warning(t('自动复制失败，请选中内容手动复制。'))
    }
  }

  const offset = page * pageSize
  const rows = keyword ? searchRows?.slice(offset, offset + pageSize) : pages[page]
  const visibleRows = isLoading || listError ? [] : identifyRows(rows ?? [], page)
  const knownLastPage = keyword ? Math.max(0, Math.ceil((searchRows?.length ?? 0) / pageSize) - 1) : lastPage
  const total = keyword ? searchRows?.length : lastPage !== undefined && pages[lastPage]
    ? lastPage * pageSize + pages[lastPage].length : undefined
  const range = { start: offset + 1, end: offset + visibleRows.length }
  const maxPage = knownLastPage ?? pages.length
  const summary = total === 0 ? t('共 {{total}} 条', { total })
    : total === undefined ? t('第 {{start}}–{{end}} 条', range)
      : t('{{start}}–{{end}} / 共 {{total}} 条', { ...range, total })
  const isBusy = isLoading || isUpdating
  const copyLabel = overlay?.kind === 'copy' && overlay.client
    ? t('{{name}} 导入链接', { name: overlay.client }) : t('令牌密钥')

  return (
    <div className='flex flex-col gap-4'>
      <SearchFilterBar
        search={(
          <SearchInput
            key={searchVersion}
            placeholder={t('搜索令牌名称')}
            isDisabled={isUpdating}
            onSearch={(keyword) => loadFirstPage(keyword, order)}
          />
        )}
        actions={(
          <>
            <Button
              size='sm'
              variant='secondary'
              isDisabled={isBusy && !isRefreshing}
              isPending={isRefreshing}
              onPress={refresh}
            >
              <RefreshCw aria-hidden className='size-4' />
              {t('刷新')}
            </Button>
            <Button variant='primary' size='sm' isDisabled={isUpdating} onPress={() => void navigate('/token/add', { state: { fromTokenList: true } })}>
              <Plus aria-hidden className='size-4' />
              {t('新建令牌')}
            </Button>
          </>
        )}
      />

      {listError && (
        <Alert status='danger'>
          <Alert.Indicator />
          <Alert.Content><Alert.Description>{listError === true ? t('加载令牌失败') : listError}</Alert.Description></Alert.Content>
        </Alert>
      )}

      <Table aria-busy={isLoading}>
        <Table.ScrollContainer>
          <Table.Content
            aria-label={t('令牌列表')}
            className='min-w-[960px]'
            sortDescriptor={order}
            onSortChange={changeSort}
          >
            <Table.Header>
              {COLUMNS.map(({ id, label }) => (
                <Table.Column key={id} id={id} isRowHeader={id === 'name'} allowsSorting={id !== 'key'} className='whitespace-nowrap'>
                  {id === 'key' ? t(label) : ({ sortDirection }) => (
                    <Table.SortableColumnHeader sortDirection={sortDirection}>{t(label)}</Table.SortableColumnHeader>
                  )}
                </Table.Column>
              ))}
              <Table.ActionColumn>{t('操作')}</Table.ActionColumn>
            </Table.Header>
            <Table.Body renderEmptyState={() => {
              if (isLoading) return <TableLoading label={t('加载中…')} />
              if (listError) return <p role='status' className='p-4 text-sm text-muted'>{t('可刷新后重试')}</p>
              return (
                <TableEmptyState
                  title={t(keyword ? '没有匹配的令牌' : '还没有令牌')}
                  description={t(keyword ? '试试更换关键词或清除搜索。' : '新建令牌后，即可用它调用 API。')}
                />
              )
            }}>
              {visibleRows.map(({ token, key }) => {
                const name = token.name || t('未命名')
                const apiKey = token.key ? `sk-${token.key}` : ''
                const maskedKey = token.key?.length > 8 ? `sk-${token.key.slice(0, 4)}*****${token.key.slice(-4)}` : 'sk-*****'
                const enabled = token.status === 1
                return (
                  <Table.Row key={key} id={key}>
                    <Table.Cell className='whitespace-nowrap font-medium'>{name}</Table.Cell>
                    <Table.Cell className='whitespace-nowrap'>
                      <div className='flex items-center gap-1'>
                        <span className='font-mono text-xs text-muted'>{apiKey ? maskedKey : '—'}</span>
                        <Button isIconOnly size='sm' variant='ghost' aria-label={t('复制密钥')} isDisabled={!apiKey} onPress={() => void copyValue(apiKey)}>
                          <Copy aria-hidden className='size-4' />
                        </Button>
                      </div>
                    </Table.Cell>
                    <Table.Cell className='whitespace-nowrap tabular-nums'>{formatAmount(token.spent_amount, status?.display_currency)}</Table.Cell>
                    <Table.Cell className='whitespace-nowrap tabular-nums'>{token.unlimited_quota ? t('无限制') : formatAmount(token.remaining_amount, status?.display_currency)}</Table.Cell>
                    <Table.Cell className='whitespace-nowrap tabular-nums'>{token.expired_time === -1 ? t('永不过期') : formatTime(token.expired_time)}</Table.Cell>
                    <Table.Cell>
                      <div className='flex items-center gap-2 whitespace-nowrap'>
                        <Switch
                          aria-label={t('启用令牌 {{name}}', { name })}
                          isSelected={enabled}
                          isDisabled={isUpdating}
                          onChange={(selected) => void changeStatus(token, selected)}
                        >
                          <Switch.Content className='gap-2'>
                            <Switch.Control><Switch.Thumb /></Switch.Control>
                            <span aria-hidden>{t(enabled ? '启用' : '关闭', { context: 'switch' })}</span>
                          </Switch.Content>
                        </Switch>
                      </div>
                    </Table.Cell>
                    <Table.Cell className='whitespace-nowrap tabular-nums'>{formatTime(token.accessed_time)}</Table.Cell>
                    <Table.Cell className='whitespace-nowrap tabular-nums'>{formatTime(token.created_time)}</Table.Cell>
                    <Table.ActionCell>
                      <TokenActions
                        apiKey={apiKey}
                        isUpdating={isUpdating}
                        onCopy={(value, client) => void copyValue(value, client)}
                        onReveal={(value) => setOverlay({ kind: 'copy', value })}
                        onEdit={() => void navigate(`/token/edit/${token.id}`, { state: { fromTokenList: true } })}
                        onDelete={() => setOverlay({ kind: 'delete', token })}
                      />
                    </Table.ActionCell>
                  </Table.Row>
                )
              })}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
        <DataTablePagination
          label={t('令牌分页')}
          page={page}
          maxPage={maxPage}
          lastPage={knownLastPage}
          pageSize={pageSize}
          summary={isLoading || listError ? undefined : summary}
          isDisabled={isBusy}
          isNextDisabled={!!listError}
          onPageChange={goToPage}
          onPageSizeChange={changePageSize}
        />
      </Table>

      {overlay?.kind === 'delete' && (
        <AlertDialog.Backdrop isOpen onOpenChange={(open) => { if (!open && !isUpdating) setOverlay(null) }}>
          <AlertDialog.Container size='sm'>
            <AlertDialog.Dialog>
              {!isUpdating && <AlertDialog.CloseTrigger aria-label={t('关闭删除确认')} />}
              <AlertDialog.Header>
                <AlertDialog.Icon status='danger' />
                <AlertDialog.Heading>{t('删除令牌')}</AlertDialog.Heading>
              </AlertDialog.Header>
              <AlertDialog.Body>
                <p>{t('确定删除令牌「{{name}}」吗？使用该令牌的应用将无法再调用 API。', { name: overlay.token.name || t('未命名') })}</p>
              </AlertDialog.Body>
              <AlertDialog.Footer>
                <Button variant='tertiary' isDisabled={isUpdating} onPress={() => setOverlay(null)}>{t('取消')}</Button>
                <Button variant='danger' isPending={pendingMutation === 'delete'} onPress={() => void confirmDelete()}>{t('删除')}</Button>
              </AlertDialog.Footer>
            </AlertDialog.Dialog>
          </AlertDialog.Container>
        </AlertDialog.Backdrop>
      )}

      {overlay?.kind === 'copy' && (
        <Modal.Backdrop isOpen onOpenChange={(open) => { if (!open) setOverlay(null) }}>
          <Modal.Container size='sm'>
            <Modal.Dialog>
              <Modal.CloseTrigger aria-label={t('关闭密钥窗口')} />
              <Modal.Header><Modal.Heading>{copyLabel}</Modal.Heading></Modal.Header>
              <Modal.Body>
                <TextField isReadOnly value={overlay.value}>
                  <Label className='sr-only'>{copyLabel}</Label>
                  <Input fullWidth autoFocus autoComplete='off' onFocus={(event) => event.currentTarget.select()} />
                </TextField>
              </Modal.Body>
              <Modal.Footer>
                <Button variant='tertiary' onPress={() => setOverlay(null)}>{t('关闭')}</Button>
                <Button onPress={() => void copyValue(overlay.value, overlay.client)}>{t('复制')}</Button>
              </Modal.Footer>
            </Modal.Dialog>
          </Modal.Container>
        </Modal.Backdrop>
      )}

      <Suspense key={pathname} fallback={null}>
        <Outlet context={((editing) => {
          toast.success(t(editing ? '令牌已更新' : '令牌已创建'))
          if (editing) {
            loadFirstPage(keyword, order)
          } else {
            setSearchVersion((version) => version + 1)
            loadFirstPage('')
          }
        }) satisfies TokenSaved} />
      </Suspense>
    </div>
  )
}

import { useEffect, useId, useRef, useState, type SyntheticEvent } from 'react'
import { Button, Checkbox, Drawer, Form, Input, Label, ListBox, Select, toast } from '@heroui/react'
import { Download, Plus, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '../../api/client'
import { fetchManagedUpstreamModels, importManagedModels, type ManagedChannel, type ManagedModel, type ManagedModelInput } from '../../api/modelManagement'
import { DataTable as Table, DataTablePagination } from '../../components/common/DataTable'
import { PendingButton } from '../../components/common/PendingButton'
import { SearchInput } from '../../components/common/SearchFilters'
import { TableEmptyState } from '../../components/common/TableEmptyState'
import { ADMIN_PAGE_SIZE } from '../user/useAdminList'
import { invalidPublicNameCharacters, readManagedModelInput } from './modelForm'

const importLimit = 2000
const importBodyLimit = 512 * 1024

type ImportRow = {
  id: string
  upstream: string
  alias: string
  selected: boolean
  manual?: true
}
type ImportCandidate = ImportRow & { name: string; savedStatus?: 'added' | 'conflict' }

function ImportModelTable({ rows, count, disabled, fetching, onAdd, onChange }: {
  rows: ImportCandidate[]
  count: number
  disabled: boolean
  fetching: boolean
  onAdd: () => void
  onChange: (update: (rows: ImportRow[]) => ImportRow[]) => void
}) {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const [filter, setFilter] = useState<Set<string>>()
  const [page, setPage] = useState(0)
  const [pageSize, setPageSize] = useState(ADMIN_PAGE_SIZE)
  const matching = filter ? rows.filter(({ id }) => filter.has(id)) : rows
  const lastPage = Math.max(0, Math.ceil(matching.length / pageSize) - 1)
  const currentPage = Math.min(page, lastPage)
  const visible = matching.slice(currentPage * pageSize, (currentPage + 1) * pageSize)
  const selectable = visible.filter((row) => !row.savedStatus)
  const selectedOnPage = selectable.filter((row) => row.selected).length

  const applySearch = (value: string) => {
    const keyword = value.trim().toLowerCase()
    const matches = rows.filter(({ upstream, name }) => (
      upstream.toLowerCase().includes(keyword) || name.toLowerCase().includes(keyword)
    ))
    setSearch(value)
    // Keep an editable row on screen when its alias changes after a search.
    setFilter(keyword ? new Set(matches.map(({ id }) => id)) : undefined)
    setPage(0)
  }
  const updateRow = (id: string, patch: Partial<Pick<ImportRow, 'upstream' | 'alias' | 'selected'>>) => {
    onChange((current) => current.map((row) => row.id === id ? { ...row, ...patch } : row))
  }

  return (
    <div className='flex min-w-0 w-full flex-col gap-3'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        {rows.length > 0 && (
          <SearchInput
            placeholder={t('搜索上游模型或对外模型名')} className='w-full sm:w-68'
            value={search} onChange={setSearch} onSearch={applySearch} isDisabled={disabled}
          />
        )}
        <Button type='button' variant='outline' size='sm' isDisabled={disabled} onPress={() => {
          onAdd()
          applySearch('')
        }}>
          <Plus aria-hidden className='size-4' />{t('手动添加模型')}
        </Button>
      </div>
      {rows.length > 0 && (
        <div className='flex flex-wrap justify-between gap-x-3 gap-y-1 text-xs text-muted'>
          <p>{t('对外模型名留空时使用上游模型名。')}</p>
          <p>{t('已选择 {{value}} 个模型', { value: count })}</p>
        </div>
      )}
      <Table aria-busy={fetching}>
        <Table.ScrollContainer>
          <Table.Content aria-label={t('渠道模型列表')} className='table-fixed @max-md:block'>
            <Table.Header className='@max-md:block @max-md:[&_tr]:block'>
              <Table.Column className='w-10 px-2 @max-md:block @max-md:w-full'>
                <Checkbox
                  slot={null} aria-label={t('选择本页全部模型')} isDisabled={disabled || selectable.length === 0}
                  isSelected={selectable.length > 0 && selectedOnPage === selectable.length}
                  isIndeterminate={selectedOnPage > 0 && selectedOnPage < selectable.length}
                  onChange={(selected) => {
                    const ids = new Set(selectable.map(({ id }) => id))
                    onChange((current) => current.map((row) => ids.has(row.id) ? { ...row, selected } : row))
                  }}
                >
                  <Checkbox.Content>
                    <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
                    <span className='hidden @max-md:inline'>{t('选择本页全部模型')}</span>
                  </Checkbox.Content>
                </Checkbox>
              </Table.Column>
              <Table.Column isRowHeader className='px-2 @max-md:sr-only'>{t('上游模型')}</Table.Column>
              <Table.Column className='px-2 @max-md:sr-only'>{t('对外模型名')}</Table.Column>
              <Table.ActionColumn pinned={false} className='px-2 @max-md:sr-only @md:w-10'>
                <span className='sr-only'>{t('操作')}</span>
              </Table.ActionColumn>
            </Table.Header>
            <Table.Body className='@max-md:block @max-md:overflow-clip @max-md:rounded-lg' renderEmptyState={() => (
              <TableEmptyState
                title={t(filter ? '没有匹配的模型' : '暂无上游模型')}
                description={t(filter ? '试试更换关键词或清除搜索。' : '从上游获取模型列表，或手动添加模型。')}
              />
            )}>
              {visible.map((row) => (
                <Table.Row
                  key={row.id} id={row.id}
                  className='@max-md:grid @max-md:grid-cols-[auto_minmax(0,1fr)_auto] @max-md:items-start @max-md:border-b @max-md:border-separator @max-md:bg-surface @max-md:last:border-0 @max-md:[&_td]:border-0 @max-md:[&_td]:bg-transparent'
                >
                  <Table.Cell className='px-2 @max-md:row-span-2 @max-md:pt-4'>
                    <Checkbox
                      slot={null} aria-label={row.name ? t('选择模型 {{value}}', { value: row.name }) : t('选择模型')}
                      isSelected={row.selected && !row.savedStatus} isDisabled={disabled || Boolean(row.savedStatus)}
                      onChange={(selected) => updateRow(row.id, { selected })}
                    >
                      <Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content>
                    </Checkbox>
                  </Table.Cell>
                  <Table.Cell className='min-w-0 px-2 @max-md:col-start-2 @max-md:row-start-1 @max-md:pb-1'>
                    <span aria-hidden className='mb-1 hidden text-xs text-muted @max-md:block'>{t('上游模型')}</span>
                    {row.manual ? (
                      <Input
                        fullWidth aria-label={t('上游模型')} value={row.upstream} disabled={disabled} spellCheck={false}
                        autoComplete='off' placeholder={t('输入上游模型名')}
                        onChange={(event) => updateRow(row.id, { upstream: event.target.value })}
                      />
                    ) : (
                      <span className='block truncate' title={row.upstream}>{row.upstream}</span>
                    )}
                  </Table.Cell>
                  <Table.Cell className='min-w-0 px-2 @max-md:col-start-2 @max-md:row-start-2 @max-md:pt-1'>
                    <span aria-hidden className='mb-1 hidden text-xs text-muted @max-md:block'>{t('对外模型名')}</span>
                    <Input
                      fullWidth aria-label={t('对外模型名')} value={row.alias} disabled={disabled} spellCheck={false}
                      autoComplete='off' title={row.alias || row.upstream} placeholder={t('同上游模型名')}
                      aria-invalid={row.savedStatus === 'conflict' || invalidPublicNameCharacters.test(row.alias) || invalidPublicNameCharacters.test(row.name)}
                      onChange={(event) => updateRow(row.id, { alias: event.target.value })}
                    />
                    {row.savedStatus === 'added' && <p className='mt-1 text-xs text-muted'>{t('已添加')}</p>}
                    {row.savedStatus === 'conflict' && <p className='mt-1 text-xs text-danger'>{t('对外模型名已占用')}</p>}
                  </Table.Cell>
                  <Table.ActionCell pinned={false} className='px-1 @max-md:col-start-3 @max-md:row-start-1'>
                    {row.manual && (
                      <Button
                        type='button' size='sm' variant='ghost' isIconOnly isDisabled={disabled}
                        aria-label={row.upstream ? t('移除 {{value}}', { value: row.upstream }) : t('移除模型')}
                        onPress={() => {
                          onChange((current) => current.filter(({ id }) => id !== row.id))
                          setPage(currentPage)
                        }}
                      >
                        <Trash2 aria-hidden className='size-4' />
                      </Button>
                    )}
                  </Table.ActionCell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
        {matching.length > 0 && (
          <DataTablePagination
            label={t('渠道模型分页')} page={currentPage} maxPage={lastPage} lastPage={lastPage}
            pageSize={pageSize} isDisabled={disabled} onPageChange={setPage}
            onPageSizeChange={(size) => {
              setPageSize(size)
              setPage(0)
            }}
          />
        )}
      </Table>
    </div>
  )
}

export function ModelImportDrawer({ channels, models, initialChannelId, onClose, onSaved }: {
  channels: ManagedChannel[]
  models: ManagedModel[]
  initialChannelId?: number
  onClose: () => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const formId = useId()
  const [selectedChannelId, setSelectedChannelId] = useState(initialChannelId ?? null)
  const [drafts, setDrafts] = useState<Record<number, ImportRow[]>>({})
  const [fetching, setFetching] = useState(false)
  const [saving, setSaving] = useState(false)
  const fetchRequest = useRef<AbortController | null>(null)
  const manualRowCount = useRef(0)
  const channel = channels.find(({ id }) => id === selectedChannelId)
  const channelId = channel?.id
  const savedModels = new Map(models.filter(({ channel_id }) => channel_id === channelId).map(({ name, upstream }) => [name, upstream]))
  const rows: ImportCandidate[] = (channelId === undefined ? [] : drafts[channelId] ?? []).map((row) => {
    const upstream = row.upstream.trim()
    const name = row.alias.trim() || upstream
    const savedUpstream = savedModels.get(name)
    const savedStatus = savedUpstream === undefined ? undefined : savedUpstream === upstream ? 'added' : 'conflict'
    return { ...row, name, savedStatus }
  })
  const selected = rows.filter((row) => row.selected && !row.savedStatus)

  useEffect(() => () => fetchRequest.current?.abort(), [])

  const close = () => {
    fetchRequest.current?.abort()
    onClose()
  }

  const updateRows = (id: number, update: (rows: ImportRow[]) => ImportRow[]) => {
    setDrafts((current) => ({ ...current, [id]: update(current[id] ?? []) }))
  }

  const fetchUpstream = async () => {
    if (channelId === undefined || saving || fetchRequest.current) return
    const request = new AbortController()
    fetchRequest.current = request
    setFetching(true)
    try {
      const incoming = await fetchManagedUpstreamModels(channelId, request.signal)
      if (request.signal.aborted) return
      const upstreamIds = [...new Set(incoming)]
      updateRows(channelId, (current) => {
        const byId = new Map(current.map((row) => [row.id, row]))
        return [
          ...current.filter((row) => row.manual),
          ...upstreamIds.map((upstream) => {
            const id = `upstream:${upstream}`
            return byId.get(id) ?? { id, upstream, alias: '', selected: false }
          }),
        ]
      })
      if (upstreamIds.length) toast.success(t('已获取 {{value}} 个上游模型。', { value: upstreamIds.length }))
      else toast.info(t('上游未返回模型，可以手动添加。'))
    } catch (error) {
      if (!request.signal.aborted) {
        toast.danger(t(error instanceof Error && error.message ? error.message : '获取上游模型失败，请检查上游配置后重试。'))
      }
    } finally {
      if (fetchRequest.current === request) {
        fetchRequest.current = null
        if (!request.signal.aborted) setFetching(false)
      }
    }
  }

  const submit = async (event: SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (channelId === undefined || saving || fetching || selected.length === 0) return
    try {
      const batch = new Map<string, ManagedModelInput>()
      for (const row of selected) {
        const model = readManagedModelInput(t, row.upstream, row.alias)
        const previous = batch.get(model.name)
        if (previous && previous.upstream !== model.upstream) {
          throw new Error(t('对外模型名「{{value}}」重复。', { value: model.name }))
        }
        batch.set(model.name, model)
      }
      if (batch.size > importLimit) throw new Error(t('一次最多添加 {{value}} 个模型。', { value: importLimit }))
      const inputs = [...batch.values()]
      if (new TextEncoder().encode(JSON.stringify({ models: inputs })).byteLength > importBodyLimit) {
        throw new Error(t('所选模型数据过多，请分批添加。'))
      }
      setSaving(true)
      await importManagedModels(channelId, inputs)
    } catch (error) {
      toast.danger(t(error instanceof Error && error.message ? error.message : '添加模型失败，请重试。'))
      if (error instanceof ApiError && (error.status === 404 || error.status === 409)) onSaved()
      return
    } finally {
      setSaving(false)
    }
    toast.success(t('模型已添加。'))
    onSaved()
    close()
  }

  return (
    <Drawer.Backdrop isOpen isDismissable={!saving} isKeyboardDismissDisabled={saving} onOpenChange={(open) => { if (!open && !saving) close() }}>
      <Drawer.Content placement='right'>
        <Drawer.Dialog className='w-full max-w-2xl'>
          <Drawer.CloseTrigger aria-label={t('关闭')} isDisabled={saving} />
          <Drawer.Header className='shrink-0'>
            <Drawer.Heading>{t('导入模型')}</Drawer.Heading>
            <p className='mt-1 pe-6 text-sm text-muted'>{t('新添加的模型默认下线。超级管理员设置价格后，管理员可在模型列表上架。')}</p>
          </Drawer.Header>
          <Drawer.Body className='min-w-0'>
            <Form className='flex min-w-0 flex-col gap-4' id={formId} onSubmit={submit}>
              <div className='grid w-full min-w-0 gap-2 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-end'>
                <Select
                  fullWidth className='min-w-0' value={channelId ?? null} placeholder={t('请选择渠道')}
                  isDisabled={saving || channels.length === 0}
                  onChange={(value) => {
                    const nextId = typeof value === 'number' ? value : null
                    if (selectedChannelId === nextId) return
                    fetchRequest.current?.abort()
                    fetchRequest.current = null
                    setFetching(false)
                    setSelectedChannelId(nextId)
                  }}
                >
                  <Label>{t('渠道')}</Label>
                  <Select.Trigger>
                    <Select.Value className='min-w-0 truncate' />
                    <Select.Indicator />
                  </Select.Trigger>
                  <Select.Popover>
                    <ListBox>
                      {channels.map(({ id, name }) => (
                        <ListBox.Item key={id} id={id} textValue={`${name} (#${id})`}>
                          <span className='min-w-0 truncate' title={name}>{name}</span>
                          <span className='shrink-0 text-xs text-muted'>#{id}</span>
                          <ListBox.ItemIndicator />
                        </ListBox.Item>
                      ))}
                    </ListBox>
                  </Select.Popover>
                </Select>
                <PendingButton
                  type='button' variant='outline' icon={<Download aria-hidden className='size-4' />}
                  isPending={fetching} isDisabled={channelId === undefined || saving} onPress={fetchUpstream}
                >
                  {t('获取上游模型')}
                </PendingButton>
              </div>
              {channels.length === 0 && <p className='text-sm text-muted'>{t('请先创建渠道，再添加模型。')}</p>}
              {channelId !== undefined && (
                <ImportModelTable
                  key={channelId} rows={rows} count={selected.length} disabled={saving} fetching={fetching}
                  onChange={(update) => updateRows(channelId, update)}
                  onAdd={() => {
                    const id = `manual:${++manualRowCount.current}`
                    updateRows(channelId, (current) => [{ id, upstream: '', alias: '', selected: true, manual: true }, ...current])
                  }}
                />
              )}
            </Form>
          </Drawer.Body>
          <Drawer.Footer className='shrink-0'>
            <Button variant='tertiary' isDisabled={saving} onPress={close}>{t('取消')}</Button>
            <PendingButton type='submit' form={formId} isPending={saving} isDisabled={fetching || selected.length === 0}>
              {t('添加所选模型')}
            </PendingButton>
          </Drawer.Footer>
        </Drawer.Dialog>
      </Drawer.Content>
    </Drawer.Backdrop>
  )
}

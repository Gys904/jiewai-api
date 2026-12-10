import { useMemo, useRef, useState, type SyntheticEvent } from 'react'
import { Button, Card, FieldError, Form, Input, Label, Modal, TextField, Tooltip, toast } from '@heroui/react'
import { Pencil, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { updateOption } from '../../../api/options'
import { DataTable as Table, DataTablePagination } from '../../../components/common/DataTable'
import { PendingButton } from '../../../components/common/PendingButton'
import { SearchInput } from '../../../components/common/SearchFilters'
import { TableEmptyState } from '../../../components/common/TableEmptyState'
import { AdminConfirm, AdminNotice } from '../../user/AdminControls'
import { ADMIN_PAGE_SIZE } from '../../user/useAdminList'

const RATIO_KEY = 'GroupRatio'

type RatioRow = { name: string; value: number }
type RatioAction = { kind: 'edit'; row?: RatioRow } | { kind: 'delete'; name: string }

function readRatios(source: string | undefined) {
  let parsed: unknown
  try {
    parsed = JSON.parse(source ?? '{}')
  } catch {
    return undefined
  }
  const values = new Map<string, number>()
  if (parsed === null) return values
  if (typeof parsed !== 'object' || Array.isArray(parsed)) return undefined
  for (const [name, value] of Object.entries(parsed)) {
    // Go decodes null map entries as zero.
    const ratio = value === null ? 0 : value
    if (typeof ratio !== 'number' || !Number.isFinite(ratio)) return undefined
    values.set(name, ratio)
  }
  return values
}

function RatioDialog({ row, ratios, pending, onConfirm, onClose }: {
  row?: RatioRow
  ratios: ReadonlyMap<string, number>
  pending: boolean
  onConfirm: (name: string, value: number) => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  const [name, setName] = useState(row?.name ?? '')
  const [value, setValue] = useState(() => String(row?.value ?? ''))
  const [submitted, setSubmitted] = useState(false)
  const nameToSave = row?.name ?? name.trim()
  let nameError: string | undefined
  if (!row) {
    if (!nameToSave) nameError = t('请输入名称。')
    else if (ratios.has(nameToSave)) nameError = t('该名称已存在，请在列表中编辑。')
  }
  const text = value.trim()
  const ratio = Number(text)
  let ratioError: string | undefined
  if (!text) ratioError = t('请输入倍率。')
  else if (!/^(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$/i.test(text) || !Number.isFinite(ratio)) {
    ratioError = t('倍率值必须是大于或等于 0 的数字。')
  }

  function submit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending) return
    setSubmitted(true)
    if (nameError || ratioError) {
      const input = event.currentTarget.elements.namedItem(nameError ? 'name' : RATIO_KEY)
      if (input instanceof HTMLElement) input.focus()
      return
    }
    onConfirm(nameToSave, ratio)
  }

  return (
    <Modal.Backdrop isOpen isDismissable={!pending} isKeyboardDismissDisabled={pending} onOpenChange={(open) => { if (!open) onClose() }}>
      <Modal.Container size='md' scroll='inside'>
        <Modal.Dialog>
          <Modal.CloseTrigger aria-label={t('关闭')} isDisabled={pending} />
          <Modal.Header><Modal.Heading>{t(row ? '编辑倍率' : '添加分组倍率')}</Modal.Heading></Modal.Header>
          <Form className='mt-2 flex min-h-0 flex-col' validationBehavior='aria' onSubmit={submit}>
            <Modal.Body className='flex flex-col gap-4'>
              <TextField
                name='name' value={name} onChange={setName} isDisabled={pending}
                isReadOnly={Boolean(row)} isRequired={!row} isInvalid={submitted && Boolean(nameError)}
              >
                <Label>{t('分组名称')}</Label>
                <Input fullWidth autoComplete='off' autoFocus={!row} />
                {submitted && nameError && <FieldError>{nameError}</FieldError>}
              </TextField>
              <TextField
                name={RATIO_KEY} value={value} onChange={setValue} isRequired isDisabled={pending}
                isInvalid={submitted && Boolean(ratioError)}
              >
                <Label>{t('分组倍率')}</Label>
                <Input fullWidth inputMode='decimal' autoComplete='off' autoFocus={Boolean(row)} />
                {submitted && ratioError && <FieldError>{ratioError}</FieldError>}
              </TextField>
            </Modal.Body>
            <Modal.Footer className='shrink-0 flex-wrap gap-2'>
              <Button type='button' variant='tertiary' isDisabled={pending} onPress={onClose}>{t('取消')}</Button>
              <PendingButton type='submit' isPending={pending}>{t('确认')}</PendingButton>
            </Modal.Footer>
          </Form>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

export function RatioGroup({ options, active, onCommit }: {
  options: Record<string, string> | undefined
  active: boolean
  onCommit: (key: string, value: string) => void
}) {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const [keyword, setKeyword] = useState('')
  const [page, setPage] = useState(0)
  const [pageSize, setPageSize] = useState(ADMIN_PAGE_SIZE)
  const [action, setAction] = useState<RatioAction>()
  const [pending, setPending] = useState(false)
  const busy = useRef(false)
  const source = options?.[RATIO_KEY]
  const ratios = useMemo(() => readRatios(source), [source])

  if (!active) {
    if (action) setAction(undefined)
    if (search) setSearch('')
    if (keyword) setKeyword('')
    if (page) setPage(0)
    if (pageSize !== ADMIN_PAGE_SIZE) setPageSize(ADMIN_PAGE_SIZE)
    return null
  }
  if (!options) return null

  const title = t('分组倍率')
  const searchLabel = t('搜索分组名称')
  const matches = ratios ? [...ratios].filter(([name]) => name.toLowerCase().includes(keyword)).sort(([left], [right]) => left.localeCompare(right)) : []
  const lastPage = Math.max(0, Math.ceil(matches.length / pageSize) - 1)
  const currentPage = Math.min(page, lastPage)
  const visible = matches.slice(currentPage * pageSize, (currentPage + 1) * pageSize)

  function submitSearch(input: string) {
    const value = input.trim()
    setSearch(value)
    setKeyword(value.toLowerCase())
    setPage(0)
  }

  function closeAction() {
    if (!busy.current) setAction(undefined)
  }

  async function commit(name: string, value?: number) {
    if (!action || !ratios || busy.current) return
    if (ratios.get(name) === value) {
      setAction(undefined)
      return
    }
    const next = new Map(ratios)
    if (value === undefined) next.delete(name)
    else next.set(name, value)
    const savedValue = JSON.stringify(Object.fromEntries(next))

    busy.current = true
    setPending(true)
    try {
      await updateOption(RATIO_KEY, savedValue)
      onCommit(RATIO_KEY, savedValue)
    } catch (cause) {
      const reason = cause instanceof Error && cause.message ? t(cause.message) : t('保存设置失败。')
      toast.danger(t('{{field}}：{{reason}}', { field: title, reason }))
      return
    } finally {
      busy.current = false
      setPending(false)
    }

    if (action.kind === 'edit' && !action.row) submitSearch(name)
    setAction(undefined)
    toast.success(t(action.kind === 'delete' ? '倍率配置已删除。' : '已保存设置。'))
  }

  return (
    <Card className='min-w-0 gap-4 self-start rounded-2xl border border-border sm:p-5 @4xl:col-span-2'>
      <Card.Header className='flex-row flex-wrap items-center justify-between gap-2'>
        <Card.Title className='text-base font-semibold'>{title}</Card.Title>
        <Button type='button' size='sm' variant='outline' isDisabled={pending || !ratios} onPress={() => setAction({ kind: 'edit' })}>
          {t('添加分组倍率')}
        </Button>
      </Card.Header>
      <Card.Content className='min-w-0 gap-3'>
        {ratios ? (
          <>
            <SearchInput
              placeholder={searchLabel} value={search} isDisabled={pending}
              onChange={setSearch} onSearch={submitSearch}
            />
            <Table aria-busy={pending}>
              <Table.ScrollContainer>
                <Table.Content aria-label={title} className='table-fixed'>
                  <Table.Header>
                    <Table.Column isRowHeader className='px-2 @lg:px-4'>{t('分组名称')}</Table.Column>
                    <Table.Column id={RATIO_KEY} className='w-18 px-2 text-end @lg:w-28 @lg:px-4'>{title}</Table.Column>
                    <Table.ActionColumn pinned={false} className='w-22 px-2'>{t('操作')}</Table.ActionColumn>
                  </Table.Header>
                  <Table.Body renderEmptyState={() => (
                    <TableEmptyState
                      title={t(keyword ? '没有匹配的倍率' : '暂无倍率配置')}
                      description={t(keyword ? '试试更换关键词或清除搜索。' : '添加后会在这里显示。')}
                    />
                  )}>
                    {visible.map(([name, value]) => (
                      <Table.Row key={name} id={`ratio:${name}`}>
                        <Table.Cell className='wrap-anywhere px-2 font-medium @lg:px-4'>{name || '—'}</Table.Cell>
                        <Table.Cell className='wrap-anywhere px-2 text-end tabular-nums @lg:px-4'>{value}</Table.Cell>
                        <Table.ActionCell pinned={false} className='px-2'>
                          <div className='flex items-center justify-center gap-1'>
                            <Tooltip>
                              <Button
                                type='button' size='sm' variant='ghost' isIconOnly isDisabled={pending}
                                aria-label={t('编辑 {{name}}', { name })} onPress={() => setAction({ kind: 'edit', row: { name, value } })}
                              >
                                <Pencil aria-hidden className='size-4' />
                              </Button>
                              <Tooltip.Content>{t('编辑')}</Tooltip.Content>
                            </Tooltip>
                            <Tooltip>
                              <Button
                                type='button' size='sm' variant='ghost' isIconOnly className='text-danger' isDisabled={pending}
                                aria-label={t('删除 {{name}}', { name })} onPress={() => setAction({ kind: 'delete', name })}
                              >
                                <Trash2 aria-hidden className='size-4' />
                              </Button>
                              <Tooltip.Content>{t('删除')}</Tooltip.Content>
                            </Tooltip>
                          </div>
                        </Table.ActionCell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </Table.Content>
              </Table.ScrollContainer>
              {matches.length > 0 && (
                <DataTablePagination
                  label={title} page={currentPage} maxPage={lastPage} lastPage={lastPage}
                  pageSize={pageSize} isDisabled={pending} onPageChange={setPage}
                  onPageSizeChange={(size) => {
                    setPageSize(size)
                    setPage(0)
                  }}
                />
              )}
            </Table>
          </>
        ) : <AdminNotice status='danger'>{t('已保存的倍率配置无法读取。')}</AdminNotice>}
      </Card.Content>
      {action?.kind === 'edit' && ratios && (
        <RatioDialog row={action.row} ratios={ratios} pending={pending} onClose={closeAction} onConfirm={(name, value) => void commit(name, value)} />
      )}
      {action?.kind === 'delete' && (
        <AdminConfirm
          title={t('删除倍率配置？')}
          description={t('删除「{{name}}」的分组倍率后，该分组将按倍率 1 计费。', { name: action.name })}
          action={t('确认删除')} danger pending={pending}
          onClose={closeAction} onConfirm={() => void commit(action.name)}
        />
      )}
    </Card>
  )
}

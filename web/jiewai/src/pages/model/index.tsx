import { useEffect, useId, useRef, useState, type SyntheticEvent } from 'react'
import { Button, Chip, Description, Drawer, Dropdown, Form, Input, Label, Switch, Tabs, TextArea, TextField, toast } from '@heroui/react'
import { Ellipsis, Plus, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useLocation, useNavigate } from 'react-router'
import { CHANNEL_STATUS } from '../../api/channel'
import { ApiError } from '../../api/client'
import {
  deleteManagedModel, getModelManagement, testManagedModel, updateManagedModel,
  type ManagedChannel, type ManagedModel, type ManagedModelUpdate, type ModelCapabilities, type ReasoningEffort,
} from '../../api/modelManagement'
import { getModelPrices, updateModelPrice, type ModelPrice, type ModelPriceUpdate } from '../../api/options'
import { DataTable as Table, DataTablePagination } from '../../components/common/DataTable'
import { TableLoading } from '../../components/common/LoadingState'
import { PendingButton } from '../../components/common/PendingButton'
import { FilterSelect, SearchFilterBar, SearchInput } from '../../components/common/SearchFilters'
import { TableEmptyState } from '../../components/common/TableEmptyState'
import { ROLE_ROOT } from '../../constants/roles'
import { useAuth } from '../../contexts/auth'
import { useStatus } from '../../contexts/status'
import { getProvider } from '../channel/providers'
import { AdminConfirm } from '../user/AdminControls'
import { parseRecordId } from '../user/adminFields'
import { ADMIN_PAGE_SIZE } from '../user/useAdminList'
import { ModelCapabilityFields, type ModelCapabilityDraft } from './ModelCapabilityFields'
import { ModelGroupsDialog } from './ModelGroupsDialog'
import { ModelImportDrawer } from './ModelImportDrawer'
import { ModelPriceForm, ModelTokenPriceCells } from './ModelPricing'
import { readManagedModelInput } from './modelForm'

type Inventory = Awaited<ReturnType<typeof getModelManagement>>
type LoadResult<T> = { revision: number; data?: T }
type Dialog =
  | { kind: 'import' | 'groups' }
  | { kind: 'edit' | 'disable' | 'delete'; row: ManagedModel; channel: ManagedChannel }

function channelLabel({ id, name }: ManagedChannel) {
  return name ? `${name} · #${id}` : `#${id}`
}

function errorMessage(cause: unknown, fallback: string) {
  return cause instanceof Error && cause.message ? cause.message : fallback
}

type ModelChanges = Partial<Omit<ManagedModelUpdate, 'original_name' | 'expected_version'>>

function saveModel(row: ManagedModel, changes: ModelChanges) {
  return updateManagedModel(row.channel_id, {
    original_name: row.name, name: row.name, upstream: row.upstream, enabled: row.enabled,
    expected_version: row.version, ...changes,
  })
}

function translatableReasoning(reasoning: ModelCapabilityDraft['reasoning_efforts'], verified?: ReasoningEffort[]) {
  return Array.isArray(reasoning) ? verified?.filter((effort) => reasoning.includes(effort)) ?? [] : []
}

function capabilityDraftFor(row: ManagedModel): ModelCapabilityDraft {
  const capabilities = row.capabilities
  const reasoning = capabilities?.reasoning_efforts ?? null
  return {
    input_modalities: capabilities?.input_modalities ?? null,
    output_modalities: capabilities?.output_modalities ?? null,
    reasoning_efforts: reasoning?.length === 0 ? 'not-adjustable' : reasoning,
    // A stale opt-in is left alone unless the user changes capabilities.
    translate_chat_reasoning: capabilities?.translate_chat_reasoning === true
      && translatableReasoning(reasoning, row.chat_reasoning_levels).length > 0,
  }
}

function sameCapabilityValues(left: string[] | string | null, right: string[] | string | null) {
  return Array.isArray(left) && Array.isArray(right)
    ? left.length === right.length && left.every((value) => right.includes(value))
    : left === right
}

function capabilityUpdate(draft: ModelCapabilityDraft, saved: ModelCapabilityDraft): ModelCapabilities | null | undefined {
  const { input_modalities, output_modalities, reasoning_efforts, translate_chat_reasoning } = draft
  if (sameCapabilityValues(input_modalities, saved.input_modalities)
    && sameCapabilityValues(output_modalities, saved.output_modalities)
    && sameCapabilityValues(reasoning_efforts, saved.reasoning_efforts)
    && translate_chat_reasoning === saved.translate_chat_reasoning) return undefined
  if (input_modalities === null && output_modalities === null && reasoning_efforts === null && !translate_chat_reasoning) return null
  return { ...draft, reasoning_efforts: reasoning_efforts === 'not-adjustable' ? [] : reasoning_efforts }
}

function ModelSettingsForm({ formId, row, models, pending, onClose, onSave }: {
  formId: string
  row: ManagedModel
  models: ManagedModel[]
  pending: boolean
  onClose: () => void
  onSave: (input: ModelChanges) => void
}) {
  const { t } = useTranslation()
  const [alias, setAlias] = useState(row.name)
  const [upstream, setUpstream] = useState(row.upstream)
  const [allowFast, setAllowFast] = useState(row.allow_fast)
  const [systemPrompt, setSystemPrompt] = useState(row.system_prompt)
  const [capabilities, setCapabilities] = useState(() => capabilityDraftFor(row))
  const retargeting = upstream !== row.upstream && upstream.trim() !== row.upstream
  const translatableChatLevels = translatableReasoning(capabilities.reasoning_efforts, row.chat_reasoning_levels)

  function changeCapabilities(draft: ModelCapabilityDraft) {
    setCapabilities({
      ...draft,
      translate_chat_reasoning: draft.translate_chat_reasoning
        && translatableReasoning(draft.reasoning_efforts, row.chat_reasoning_levels).length > 0,
    })
  }

  function submit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending) return
    try {
      const input = readManagedModelInput(t, upstream, alias, row)
      const sameUpstream = input.upstream === row.upstream
      const fastChanged = row.supports_fast && allowFast !== row.allow_fast
      const promptChanged = systemPrompt !== row.system_prompt
      const reasoning = capabilities.reasoning_efforts
      if (sameUpstream && Array.isArray(reasoning) && reasoning.length === 0) {
        throw new Error(t('请至少选择一个推理档位。'))
      }
      // A retarget clears capabilities on the server; a rename alone retains them.
      const update = sameUpstream ? capabilityUpdate(capabilities, capabilityDraftFor(row)) : undefined
      if (input.name === row.name && sameUpstream && !fastChanged && !promptChanged && update === undefined) {
        onClose()
        return
      }
      if (input.name !== row.name && models.some((model) => model.channel_id === row.channel_id && model.name === input.name)) {
        throw new Error(t('对外模型名「{{value}}」重复。', { value: input.name }))
      }
      onSave({
        ...input,
        allow_fast: fastChanged ? allowFast : undefined,
        system_prompt: promptChanged ? systemPrompt : undefined,
        ...(update === undefined ? {} : { capabilities: update }),
      })
    } catch (cause) {
      toast.danger(errorMessage(cause, t('请求参数无效。')))
    }
  }

  return (
    <Form id={formId} className='flex min-w-0 flex-col gap-3' validationBehavior='aria' aria-busy={pending} onSubmit={submit}>
      <TextField name='upstream' value={upstream} onChange={setUpstream} isRequired isDisabled={pending}>
        <Label>{t('上游模型')}</Label>
        <Input fullWidth placeholder={t('输入上游模型名')} autoComplete='off' spellCheck={false} />
      </TextField>
      <TextField name='alias' value={alias} onChange={setAlias} isDisabled={pending}>
        <Label>{t('对外模型名')}</Label>
        <Input fullWidth placeholder={t('同上游模型名')} autoComplete='off' spellCheck={false} />
        <Description>{t('对外模型名留空时使用上游模型名。')}</Description>
      </TextField>
      {row.supports_fast && (
        <Switch isSelected={allowFast} onChange={setAllowFast} isDisabled={pending}>
          <Switch.Content className='gap-2'>
            <Switch.Control><Switch.Thumb /></Switch.Control>
            <Label>{t('允许 Fast')}</Label>
          </Switch.Content>
          <Description>{t('开启后转发客户端的 Fast 请求。Fast 单价留空时沿用标准价。')}</Description>
        </Switch>
      )}
      <TextField name='system_prompt' value={systemPrompt} onChange={setSystemPrompt} isDisabled={pending}>
        <Label>{t('系统提示词')}</Label>
        <TextArea fullWidth rows={4} />
        <Description>{t('填写后用于此模型的对话请求，留空保留客户端的系统提示词。')}</Description>
      </TextField>
      <ModelCapabilityFields
        value={capabilities} onChange={changeCapabilities} pending={pending} retargeting={retargeting}
        verifiedChatLevels={row.chat_reasoning_levels} translatableChatLevels={translatableChatLevels}
      />
    </Form>
  )
}

function ModelEditDrawer({ row, channel, models, pricing, pending, onClose, onSave }: {
  row: ManagedModel
  channel: ManagedChannel
  models: ManagedModel[]
  pricing?: {
    row?: ModelPrice
    loading: boolean
    unit: string
    onSave: (row: ModelPrice, update: ModelPriceUpdate) => void
  }
  pending: boolean
  onClose: () => void
  onSave: (input: ModelChanges) => void
}) {
  const { t } = useTranslation()
  const formId = useId()
  const [activeTab, setActiveTab] = useState<'model' | 'price'>('model')
  const tab = pricing ? activeTab : 'model'
  const savedPrice = pricing?.row
  const price = savedPrice && { ...savedPrice, fast_enabled: row.supports_fast && row.allow_fast && channel.status === CHANNEL_STATUS.enabled }
  const modelForm = (
    <ModelSettingsForm formId={`${formId}-model`} row={row} models={models} pending={pending} onClose={onClose} onSave={onSave} />
  )

  return (
    <Drawer.Backdrop isOpen isDismissable={!pending} isKeyboardDismissDisabled={pending} onOpenChange={(open) => { if (!open) onClose() }}>
      <Drawer.Content placement='right'>
        <Drawer.Dialog className='w-full max-w-2xl'>
          <Drawer.CloseTrigger aria-label={t('关闭')} isDisabled={pending} />
          <Drawer.Header className='shrink-0 gap-1'>
            <Drawer.Heading>{t('编辑模型')}</Drawer.Heading>
            <p className='wrap-anywhere pe-8 text-sm text-muted'>{row.name} · {channelLabel(channel)}</p>
          </Drawer.Header>
          <Drawer.Body className='min-w-0'>
            {pricing ? (
              <Tabs selectedKey={tab} onSelectionChange={(key) => setActiveTab(key === 'price' ? 'price' : 'model')}>
                <Tabs.ListContainer>
                  <Tabs.List aria-label={t('编辑模型')}>
                    <Tabs.Tab id='model' isDisabled={pending}>{t('模型设置')}<Tabs.Indicator /></Tabs.Tab>
                    <Tabs.Tab id='price' isDisabled={pending}>{t('模型价格')}<Tabs.Indicator /></Tabs.Tab>
                  </Tabs.List>
                </Tabs.ListContainer>
                <p className='mt-2 text-xs text-muted'>{t('切换版块会放弃未保存的修改。')}</p>
                <Tabs.Panel id='model' className='min-w-0 pt-4'>{tab === 'model' && modelForm}</Tabs.Panel>
                <Tabs.Panel id='price' className='min-w-0 pt-4'>
                  {tab === 'price' && (price ? (
                    <ModelPriceForm
                      formId={`${formId}-price`} row={price} unit={pricing.unit} pending={pending} onClose={onClose}
                      onSave={(update) => pricing.onSave(price, update)}
                    />
                  ) : (
                    <p role='status' className='text-sm text-muted'>{t(pricing.loading ? '正在加载模型价格…' : '无法加载模型价格。')}</p>
                  ))}
                </Tabs.Panel>
              </Tabs>
            ) : modelForm}
          </Drawer.Body>
          <Drawer.Footer className='shrink-0'>
            <Button type='button' variant='tertiary' isDisabled={pending} onPress={onClose}>{t('取消')}</Button>
            <PendingButton type='submit' form={`${formId}-${tab}`} isPending={pending} isDisabled={tab === 'price' && !price}>
              {t(tab === 'price' ? '保存价格' : '保存模型')}
            </PendingButton>
          </Drawer.Footer>
        </Drawer.Dialog>
      </Drawer.Content>
    </Drawer.Backdrop>
  )
}

export function ModelManagementPage() {
  const { t } = useTranslation()
  const { user } = useAuth()
  const { status } = useStatus()
  const location = useLocation()
  const navigate = useNavigate()
  const canManagePrices = (user?.role ?? 0) >= ROLE_ROOT
  const unit = status?.display_currency?.trim() || 'CNY'
  const [revision, setRevision] = useState(0)
  const [inventory, setInventory] = useState<LoadResult<Inventory>>()
  const [priceResult, setPriceResult] = useState<LoadResult<Map<string, ModelPrice>>>()
  const [keyword, setKeyword] = useState('')
  const [groupId, setGroupId] = useState<number>()
  const [page, setPage] = useState(0)
  const [pageSize, setPageSize] = useState(ADMIN_PAGE_SIZE)
  const [dialog, setDialog] = useState<Dialog>()
  const [pending, setPending] = useState(false)
  const inFlight = useRef(false)

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    getModelManagement(signal).then((data) => {
      if (!signal.aborted) setInventory({ revision, data })
    }).catch((cause: unknown) => {
      if (signal.aborted) return
      setInventory({ revision })
      toast.danger(t(errorMessage(cause, '无法加载模型列表。')))
    })
    return () => controller.abort()
  }, [revision, t])

  useEffect(() => {
    if (!canManagePrices) return
    const controller = new AbortController()
    const { signal } = controller
    getModelPrices(signal).then((rows) => {
      if (signal.aborted) return
      setPriceResult({ revision, data: new Map(rows.map((row) => [`${row.channel_type}:${row.model_name}`, row])) })
    }).catch((cause: unknown) => {
      if (signal.aborted) return
      setPriceResult({ revision })
      toast.danger(t(errorMessage(cause, '无法加载模型价格。')))
    })
    return () => controller.abort()
  }, [canManagePrices, revision, t])

  const { channels = [], models = [], groups = [] } = inventory?.data ?? {}
  const loading = inventory?.revision !== revision
  const busy = loading || pending || dialog !== undefined
  const params = new URLSearchParams(location.search)
  const requestedChannelId = parseRecordId(params.get('channel_id') ?? undefined)
  const selectedChannel = channels.find(({ id }) => id === requestedChannelId)
  const selectedGroup = groups.find(({ id }) => id === groupId)
  const groupModelNames = selectedGroup && new Set(selectedGroup.model_names)
  const channelsById = new Map(channels.map((channel) => [channel.id, channel]))
  const prices = canManagePrices && priceResult?.revision === revision ? priceResult.data : undefined
  const matching = models.filter((row) => (
    (!selectedChannel || row.channel_id === selectedChannel.id)
      && (!groupModelNames || groupModelNames.has(row.name))
      && (row.name.toLowerCase().includes(keyword) || row.upstream.toLowerCase().includes(keyword))
  ))
  const lastPage = Math.max(0, Math.ceil(matching.length / pageSize) - 1)
  const currentPage = Math.min(page, lastPage)
  const visible = matching.slice(currentPage * pageSize, (currentPage + 1) * pageSize)
  const filtered = Boolean(keyword || selectedChannel || selectedGroup)

  function refresh() {
    setRevision((current) => current + 1)
  }

  function closeAndRefresh() {
    setDialog(undefined)
    refresh()
  }

  function closeDialog() {
    if (!inFlight.current) setDialog(undefined)
  }

  function selectChannel(id: number | undefined) {
    if (id === undefined) params.delete('channel_id')
    else params.set('channel_id', String(id))
    const search = params.size ? `?${params}` : ''
    setPage(0)
    void navigate(`${location.pathname}${search}${location.hash}`, { replace: true, state: location.state })
  }

  async function run(action: () => Promise<unknown>, success: string, fallback = '模型操作失败，请重试。') {
    if (inFlight.current) return
    inFlight.current = true
    setPending(true)
    try {
      await action()
      closeAndRefresh()
      toast.success(t(success))
    } catch (cause) {
      if (cause instanceof ApiError && (cause.status === 404 || cause.status === 409)) closeAndRefresh()
      toast.danger(t(errorMessage(cause, fallback)))
    } finally {
      inFlight.current = false
      setPending(false)
    }
  }

  async function testModel(row: ManagedModel) {
    if (inFlight.current) return
    inFlight.current = true
    setPending(true)
    const notification = toast.info(t('正在测试模型 {{value}}…', { value: row.name }), { timeout: 0 })
    try {
      const result = await testManagedModel(row)
      if (result.success) {
        toast.success(t('模型测试成功。'), {
          description: (
            <div className='min-w-0 space-y-1'>
              <p className='wrap-anywhere'>{t('测试模型：{{value}}', { value: result.model_name })} · {t('耗时 {{value}} 毫秒', { value: result.elapsed_ms })}</p>
              {result.message && <p className='line-clamp-4 whitespace-pre-wrap wrap-anywhere'>{result.message.slice(0, 500)}</p>}
            </div>
          ),
        })
      } else {
        toast.danger(t('模型测试失败。'), { description: result.message ? t(result.message) : undefined })
      }
    } catch (cause) {
      toast.danger(t(errorMessage(cause, '模型测试失败。')))
    } finally {
      toast.close(notification)
      inFlight.current = false
      setPending(false)
    }
  }

  const confirmation = dialog?.kind === 'disable' || dialog?.kind === 'delete' ? dialog : undefined
  const deleting = confirmation?.kind === 'delete'

  return (
    <div className='flex min-w-0 flex-col gap-4'>
      <SearchFilterBar
        search={(
          <SearchInput label={t('模型')} inlineLabel placeholder={t('搜索上游模型或对外模型名')} isDisabled={busy} onSearch={(value) => {
            setKeyword(value.toLowerCase())
            setPage(0)
          }} />
        )}
        filters={(
          <>
            <FilterSelect
              label={t('来源渠道')} allLabel={t('全部渠道')} value={selectedChannel?.id} isDisabled={busy}
              options={channels.map((channel) => ({ value: channel.id, label: channelLabel(channel) }))} onChange={selectChannel}
            />
            <FilterSelect
              label={t('模型分组')} allLabel={t('全部模型分组')} value={selectedGroup?.id} isDisabled={busy}
              options={groups.map(({ id, name }) => ({ value: id, label: name }))}
              onChange={(id) => { setGroupId(id); setPage(0) }}
            />
          </>
        )}
        actions={(
          <>
            <PendingButton
              size='sm' variant='outline' icon={<RefreshCw aria-hidden className='size-4' />}
              isPending={loading && revision > 0} isDisabled={busy} onPress={refresh}
            >
              {t('刷新')}
            </PendingButton>
            <Button size='sm' variant='outline' aria-haspopup='dialog' isDisabled={busy || !inventory?.data} onPress={() => setDialog({ kind: 'groups' })}>
              {t('模型分组')}
            </Button>
            <Button size='sm' aria-haspopup='dialog' isDisabled={busy || channels.length === 0} onPress={() => setDialog({ kind: 'import' })}>
              <Plus aria-hidden className='size-4' />{t('导入模型')}
            </Button>
          </>
        )}
      />

      <Table aria-busy={loading || pending}>
        <Table.ScrollContainer>
          <Table.Content aria-label={t('模型管理')} className={`table-fixed ${canManagePrices ? 'min-w-[1360px]' : 'min-w-[880px]'}`}>
            <Table.Header>
              <Table.Column className='w-1/5' isRowHeader>{t('模型名称')}</Table.Column>
              <Table.Column className={canManagePrices ? 'w-32' : undefined}>{t('来源渠道')}</Table.Column>
              <Table.Column className={canManagePrices ? 'w-28' : undefined}>{t('模型分组')}</Table.Column>
              <Table.Column className={canManagePrices ? 'w-28' : undefined}>{t('状态')}</Table.Column>
              {canManagePrices && (
                <>
                  <Table.Column>{t('输入价格')}</Table.Column>
                  <Table.Column>{t('输出价格')}</Table.Column>
                  <Table.Column>{t('缓存读取')}</Table.Column>
                  <Table.Column>{t('缓存写入')}</Table.Column>
                </>
              )}
              <Table.Column className='w-28'>Fast</Table.Column>
              <Table.ActionColumn>{t('操作')}</Table.ActionColumn>
            </Table.Header>
            <Table.Body renderEmptyState={() => {
              if (loading) return <TableLoading label={t('正在加载模型列表…')} />
              if (!inventory?.data) return <p role='status' className='p-4 text-sm text-muted'>{t('可刷新后重试')}</p>
              return (
                <TableEmptyState
                  title={t(filtered ? '没有匹配的模型' : '暂无渠道模型')}
                  description={t(filtered ? '试试更换关键词或清除筛选。'
                    : channels.length === 0 ? '添加渠道以连接模型服务。' : '从上游获取模型列表，或手动添加模型。')}
                />
              )
            }}>
              {visible.map((row) => {
                const channel = channelsById.get(row.channel_id)
                if (!channel) return null
                const key = `${row.channel_id}:${row.name}`
                const rowGroups = groups.filter((group) => group.model_names.includes(row.name))
                const fastAllowed = row.supports_fast && row.allow_fast
                const price = prices?.get(`${channel.type}:${row.upstream}`)
                return (
                  <Table.Row key={key} id={key}>
                    <Table.Cell className='wrap-anywhere'>
                      <span className='block font-medium'>{row.name}</span>
                      {row.upstream !== row.name && (
                        <span className='block text-xs text-muted'>{t('上游模型：{{value}}', { value: row.upstream })}</span>
                      )}
                    </Table.Cell>
                    <Table.Cell className='wrap-anywhere'>
                      <span className='block font-medium'>{channel.name || `#${channel.id}`}</span>
                      <span className='block text-xs text-muted'>
                        {t(getProvider(channel.type).label, { value: channel.type })}{channel.name && ` · #${channel.id}`}
                      </span>
                    </Table.Cell>
                    <Table.Cell>
                      <div className='flex flex-wrap gap-1'>
                        {rowGroups.map((group) => (
                          <Chip key={group.id} size='sm' variant='soft' className='h-auto max-w-full'>
                            <Chip.Label className='whitespace-normal wrap-anywhere'>{group.name}</Chip.Label>
                          </Chip>
                        ))}
                        {rowGroups.length === 0 && <span className='text-xs text-muted'>{t('未分组')}</span>}
                      </div>
                    </Table.Cell>
                    <Table.Cell>
                      <Chip size='sm' variant='soft' color={row.enabled ? 'success' : 'default'}>
                        {t(row.enabled ? '已上架' : '未上架')}
                      </Chip>
                    </Table.Cell>
                    {canManagePrices && <ModelTokenPriceCells row={price} />}
                    <Table.Cell>
                      <Chip size='sm' variant='soft' color={fastAllowed ? 'success' : 'default'}>
                        {t(!row.supports_fast ? '不支持' : fastAllowed ? '已开启' : '未开启')}
                      </Chip>
                    </Table.Cell>
                    <Table.ActionCell>
                      <Dropdown>
                        <Button
                          size='sm' variant='ghost' isIconOnly isDisabled={busy}
                          aria-label={t('模型 {{value}} 的操作', { value: `${row.name} · ${channelLabel(channel)}` })}
                        >
                          <Ellipsis aria-hidden className='size-4' />
                        </Button>
                        <Dropdown.Popover placement='bottom end'>
                          <Dropdown.Menu aria-label={t('模型操作')}>
                            <Dropdown.Item id='edit' textValue={t('编辑模型')} onAction={() => setDialog({ kind: 'edit', row, channel })}>
                              <Label>{t('编辑模型')}</Label>
                            </Dropdown.Item>
                            <Dropdown.Item id='test' textValue={t('测试模型')} onAction={() => void testModel(row)}>
                              <Label>{t('测试模型')}</Label>
                            </Dropdown.Item>
                            {row.enabled ? (
                              <Dropdown.Item key='disable' id='disable' textValue={t('下架模型')} onAction={() => setDialog({ kind: 'disable', row, channel })}>
                                <Label>{t('下架模型')}</Label>
                              </Dropdown.Item>
                            ) : (
                              <Dropdown.Item key='publish' id='publish' textValue={t('上架模型')} isDisabled={!row.priced} onAction={() => {
                                if (row.priced) void run(() => saveModel(row, { enabled: true }), '模型已启用。')
                              }}>
                                <Label>{t('上架模型')}</Label>
                                {!row.priced && <Description>{t('定价后可上架')}</Description>}
                              </Dropdown.Item>
                            )}
                            <Dropdown.Item id='delete' textValue={t('删除模型')} variant='danger' onAction={() => setDialog({ kind: 'delete', row, channel })}>
                              <Label>{t('删除模型')}</Label>
                            </Dropdown.Item>
                          </Dropdown.Menu>
                        </Dropdown.Popover>
                      </Dropdown>
                    </Table.ActionCell>
                  </Table.Row>
                )
              })}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
        {matching.length > 0 && (
          <DataTablePagination
            label={t('模型分页')} page={currentPage} maxPage={lastPage} lastPage={lastPage}
            pageSize={pageSize} isDisabled={busy} onPageChange={setPage}
            onPageSizeChange={(size) => {
              setPageSize(size)
              setPage(0)
            }}
          />
        )}
      </Table>

      {dialog?.kind === 'import' && (
        <ModelImportDrawer channels={channels} models={models} initialChannelId={selectedChannel?.id} onClose={closeDialog} onSaved={refresh} />
      )}
      {dialog?.kind === 'groups' && <ModelGroupsDialog groups={groups} models={models} onClose={closeDialog} onSaved={refresh} />}
      {dialog?.kind === 'edit' && (
        <ModelEditDrawer
          row={dialog.row} channel={dialog.channel} models={models} pending={pending} onClose={closeDialog}
          onSave={(input) => void run(() => saveModel(dialog.row, input), '模型已更新。')}
          pricing={canManagePrices ? {
            row: prices?.get(`${dialog.channel.type}:${dialog.row.upstream}`),
            loading: priceResult?.revision !== revision,
            unit,
            onSave: (row, update) => void run(() => updateModelPrice(row, update, dialog.channel.id), '已保存设置。', '无法保存模型价格。'),
          } : undefined}
        />
      )}
      {confirmation && (
        <AdminConfirm
          title={t(deleting ? '删除模型' : '下架模型')}
          description={t(deleting ? '确定删除渠道「{{channel}}」的模型「{{model}}」吗？此操作无法撤销。'
            : '确定下架渠道「{{channel}}」的模型「{{model}}」吗？', {
            channel: channelLabel(confirmation.channel), model: confirmation.row.name,
          })}
          action={t(deleting ? '确认删除' : '确认下架')}
          danger={deleting} pending={pending} onClose={closeDialog}
          onConfirm={() => {
            const { row } = confirmation
            if (deleting) void run(() => deleteManagedModel(row.channel_id, row.name, row.version), '模型已删除。')
            else void run(() => saveModel(row, { enabled: false }), '模型已下架。')
          }}
        />
      )}
    </div>
  )
}

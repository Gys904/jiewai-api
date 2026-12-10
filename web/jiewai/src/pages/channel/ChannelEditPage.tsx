import { useEffect, useMemo, useRef, useState, type SyntheticEvent } from 'react'
import {
  Autocomplete, Button, Card, Checkbox, ComboBox, Description, Drawer, Form, Input, Label,
  ListBox, Select, Tag, TagGroup, TextArea, TextField, toast, useFilter,
} from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { Link, useLocation, useNavigate, useOutletContext, useParams } from 'react-router'
import { createChannel, getChannel, updateChannel, type ChannelDetail } from '../../api/channel'
import { listGroups } from '../../api/groups'
import { PendingButton } from '../../components/common/PendingButton'
import { SearchInput } from '../../components/common/SearchFilters'
import { ADMIN_CHANNEL_PATH, ADMIN_MODEL_PATH } from '../../routes/consolePaths'
import { parseRecordId } from '../user/adminFields'
import { buildChannelSubmission, createChannelDraft, readChannelConfig, type ChannelDraft } from './channelForm'
import { CHANNEL_PROTOCOLS, getProtocolProviders, getProvider, PROXY_CHANNEL } from './providers'

interface EditorFieldProps {
  label: string
  value: string
  onChange: (value: string) => void
  name: string
  placeholder?: string
  description?: string
  required?: boolean
  disabled?: boolean
  secret?: boolean
  rows?: number
  integer?: boolean
}

function EditorField({ label, value, onChange, name, placeholder, description, required, disabled, secret, rows, integer }: EditorFieldProps) {
  return (
    <TextField className='min-w-0' isDisabled={disabled} isRequired={required} name={name} value={value} onChange={onChange}>
      <Label>{label}</Label>
      {rows ? (
        <TextArea
          className={secret ? 'resize-y font-mono [-webkit-text-security:disc]' : 'resize-y font-mono'}
          fullWidth rows={rows} autoComplete={secret ? 'new-password' : 'off'} spellCheck={false} placeholder={placeholder}
        />
      ) : (
        <Input
          fullWidth type={secret ? 'password' : 'text'} inputMode={integer ? 'numeric' : undefined}
          autoComplete={secret ? 'new-password' : 'off'} spellCheck={false} placeholder={placeholder}
        />
      )}
      {description && <Description>{description}</Description>}
    </TextField>
  )
}

function ChannelGroupsField({ selected, catalog, isCatalogLoading, isDisabled, onChange }: {
  selected: string[]
  catalog: string[]
  isCatalogLoading: boolean
  isDisabled: boolean
  onChange: (names: string[]) => void
}) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const name = query.trim()
  const options = [...new Set([...catalog, ...selected])]
  const hasComma = name.includes(',')
  const canAdd = Boolean(name) && !hasComma && !options.includes(name)

  return (
    <ComboBox
      fullWidth className='min-w-0' allowsCustomValue allowsEmptyCollection
      selectionMode='multiple' value={selected} inputValue={query} isDisabled={isDisabled}
      onInputChange={setQuery}
      defaultFilter={(option, input) => option.toLowerCase().includes(input.trim().toLowerCase())}
      onChange={(keys) => {
        const next = keys.map(String)
        if (next.length === selected.length && next.every((value, index) => value === selected[index])) return
        onChange(next)
        setQuery('')
      }}
    >
      <Label>{t('用户分组')}</Label>
      <ComboBox.InputGroup>
        <Input placeholder={t('搜索或添加分组')} />
        <ComboBox.Trigger aria-label={t('展开分组选项')} />
      </ComboBox.InputGroup>
      {selected.length > 0 && (
        <ComboBox.Value>
          {() => (
            <TagGroup
              aria-label={t('已选分组')} size='sm' disabledKeys={isDisabled ? selected : undefined}
              onRemove={(keys) => onChange(selected.filter((value) => !keys.has(value)))}
            >
              <TagGroup.List>
                {selected.map((value) => (
                  <Tag key={value} id={value} textValue={value} className='max-w-full'>
                    <span className='min-w-0 wrap-anywhere'>{value}</span>
                    <Tag.RemoveButton aria-label={t('移除 {{value}}', { value })} />
                  </Tag>
                ))}
              </TagGroup.List>
            </TagGroup>
          )}
        </ComboBox.Value>
      )}
      <ComboBox.Popover>
        <ListBox selectionMode='multiple' className='max-h-60' renderEmptyState={() => {
          if (isCatalogLoading && !hasComma) return <div aria-hidden className='min-h-9' />
          return <p className='p-2 text-sm text-muted'>{hasComma ? t('分组名称不能包含逗号') : t('没有可选项')}</p>
        }}>
          {options.map((value) => (
            <ListBox.Item key={value} id={value} textValue={value}>
              <span className='min-w-0 wrap-anywhere'>{value}</span>
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
          {canAdd && (
            <ListBox.Item id={name} textValue={name}>
              <span className='min-w-0 wrap-anywhere'>{t('添加「{{value}}」', { value: name })}</span>
              <ListBox.ItemIndicator />
            </ListBox.Item>
          )}
        </ListBox>
      </ComboBox.Popover>
    </ComboBox>
  )
}

type ChannelLoad = { channel: ChannelDetail } | { error: string }

function ChannelEditor({ id, onClose }: { id?: string; onClose: () => void }) {
  const { t } = useTranslation()
  const { contains } = useFilter({ sensitivity: 'base' })
  const refreshChannels = useOutletContext<() => void>()
  const channelId = parseRecordId(id)
  const isEditing = id !== undefined
  const [result, setResult] = useState<ChannelLoad>()
  const [attempt, setAttempt] = useState(0)
  const channel = result && 'channel' in result ? result.channel : undefined
  const loadError = isEditing && channelId === undefined ? t('渠道 ID 无效。')
    : result && 'error' in result ? result.error || t('无法加载渠道详情。') : undefined
  const isLoading = channelId !== undefined && !result
  const canEdit = !isEditing || channel !== undefined
  const config = useMemo(() => readChannelConfig(channel?.config), [channel])
  const initial = useMemo(() => canEdit ? createChannelDraft(channel, config) : undefined, [canEdit, channel, config])
  const [editedDraft, setDraft] = useState<ChannelDraft>()
  const draft = editedDraft ?? initial
  const [groups, setGroups] = useState<string[]>()
  const [pending, setPending] = useState(false)
  const saving = useRef(false)
  const active = useRef(false)
  const disabled = isLoading || pending

  useEffect(() => {
    active.current = true
    return () => { active.current = false }
  }, [])

  useEffect(() => {
    if (channelId === undefined) return
    const controller = new AbortController()
    getChannel(channelId, controller.signal).then((channel) => {
      if (!controller.signal.aborted) setResult({ channel })
    }).catch((reason) => {
      if (!controller.signal.aborted) setResult({ error: reason instanceof Error ? reason.message : '' })
    })
    return () => controller.abort()
  }, [channelId, attempt])

  useEffect(() => {
    if (!loadError) return
    const notification = toast.danger(loadError, { timeout: 0 })
    return () => { toast.close(notification) }
  }, [loadError])

  useEffect(() => {
    if (!channel || !config.invalid) return
    const savedProvider = getProvider(channel.type)
    if (savedProvider.config || savedProvider.credentials) {
      toast.warning(t('现有配置格式无法读取。修改配置字段会替换这部分配置。'))
    }
  }, [channel, config.invalid, t])

  useEffect(() => {
    if (!canEdit) return
    const controller = new AbortController()
    const { signal } = controller
    listGroups(signal).then((names) => {
      if (!signal.aborted) setGroups((names ?? []).filter((name) => name.trim() && !name.includes(',')))
    }).catch(() => {
      if (signal.aborted) return
      setGroups([])
      toast.warning(t('分组列表加载失败，可以手动填写名称。'))
    })
    return () => controller.abort()
  }, [canEdit, t])

  const provider = draft?.type != null ? getProvider(draft.type) : undefined
  const originalProvider = channel && getProvider(channel.type)
  const protocolId = draft ? provider?.protocol ?? 'other' : undefined
  const protocol = CHANNEL_PROTOCOLS.find(({ id }) => id === protocolId)
  const providerOptions = protocol ? getProtocolProviders(protocol.id, channel?.type) : []
  const requiresProvider = protocol?.defaultType === null
  const showPreset = requiresProvider || providerOptions.length > 1
  const needsProvider = draft?.type === null
  const isProxy = draft?.type === PROXY_CHANNEL
  const isExistingType = !!channel && channel.type === draft?.type
  const currentCredentials = isExistingType ? t('留空保留现有凭据') : undefined
  const configField = provider?.config
  const baseField = provider?.baseUrl || { label: '代理地址', placeholder: 'https://api.example.com', description: '留空使用渠道类型的默认地址。' }
  const keyHint = provider?.keyHint ? t(provider.keyHint) : undefined

  const change = (patch: Partial<ChannelDraft>) => {
    if (initial) setDraft((current) => ({ ...(current ?? initial), ...patch }))
  }
  const changeType = (type: number | null) => {
    if (!draft || !initial || type === draft.type) return
    const nextProvider = type === null ? undefined : getProvider(type)
    const matchingInitial = type === initial.type
    change({
      type,
      baseUrl: matchingInitial ? initial.baseUrl : '',
      providerValue: matchingInitial ? initial.providerValue : nextProvider?.config?.defaultValue ?? '',
      region: matchingInitial ? initial.region : '',
      projectId: matchingInitial ? initial.projectId : '',
      key: '', accessKey: '', secretKey: '', adc: '', batch: false,
    })
  }
  const bind = (name: Exclude<keyof ChannelDraft, 'type' | 'groups' | 'batch'>) => ({
    name,
    value: draft?.[name] ?? '',
    onChange: (value: string) => change({ [name]: value }),
    disabled,
  })

  const submit = async (event: SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (!draft || !initial || saving.current) return
    let submission: ReturnType<typeof buildChannelSubmission>
    try {
      submission = buildChannelSubmission(t, draft, initial, config, channel)
    } catch (reason) {
      toast.danger(reason instanceof Error && reason.message ? reason.message : t('无法保存渠道，请重试。'))
      return
    }
    if (submission.mode === 'edit' && Object.keys(submission.input).length === 1) {
      onClose()
      return
    }

    saving.current = true
    setPending(true)
    try {
      if (submission.mode === 'add') {
        await createChannel(submission.input)
        const notification = toast.success(t('渠道已创建'), isProxy ? undefined : {
          description: (
            <Link to={ADMIN_MODEL_PATH} className='underline underline-offset-4' onClick={() => toast.close(notification)}>
              {t('模型管理')}
            </Link>
          ),
          timeout: 8000,
        })
      } else {
        await updateChannel(submission.input)
        toast.success(t('渠道已保存'))
      }
      refreshChannels()
      if (active.current) onClose()
    } catch (reason) {
      toast.danger(reason instanceof Error && reason.message ? reason.message : t('无法保存渠道，请重试。'))
    } finally {
      setPending(false)
      saving.current = false
    }
  }

  const close = () => { if (!saving.current) onClose() }
  const formId = 'channel-form'
  const form = (
    <Form id={formId} aria-busy={isLoading} className='flex min-w-0 flex-col gap-4' autoComplete='off' validationBehavior='aria' onSubmit={submit}>
      <Card className='min-w-0 gap-3 rounded-2xl p-4 sm:p-5'>
        <Card.Header><Card.Title>{t('基本信息')}</Card.Title></Card.Header>
        <Card.Content className='grid gap-4 sm:grid-cols-2'>
          <Select
            fullWidth className='min-w-0' value={protocolId ?? null}
            placeholder={isLoading ? '' : undefined} isDisabled={disabled}
            onChange={(value) => {
              const next = CHANNEL_PROTOCOLS.find(({ id }) => id === value)
              if (!next || next.id === protocolId) return
              const originalType = originalProvider && (originalProvider.protocol ?? 'other') === next.id
                ? originalProvider.id : undefined
              changeType(originalType ?? next.defaultType)
            }}
          >
            <Label>{t('上游协议')}</Label>
            <Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger>
            <Select.Popover>
              <ListBox>
                {CHANNEL_PROTOCOLS.map(({ id, label }) => (
                  <ListBox.Item key={id} id={id} textValue={t(label)}>
                    {t(label)}<ListBox.ItemIndicator />
                  </ListBox.Item>
                ))}
              </ListBox>
            </Select.Popover>
          </Select>
          {showPreset && (
            <Autocomplete
              fullWidth className='min-w-0' allowsEmptyCollection value={provider ? String(provider.id) : null}
              placeholder={t('选择服务商')} isDisabled={disabled} isRequired={requiresProvider}
              onChange={(value) => {
                const next = providerOptions.find(({ id }) => String(id) === value)
                if (next) changeType(next.id)
              }}
            >
              <Label>{t(requiresProvider ? '服务商' : '服务商预设（可选）')}</Label>
              <Autocomplete.Trigger><Autocomplete.Value /><Autocomplete.Indicator /></Autocomplete.Trigger>
              <Autocomplete.Popover>
                <Autocomplete.Filter filter={contains}>
                  <SearchInput autoFocus placeholder={t('搜索服务商')} variant='secondary' />
                  <ListBox className='max-h-60' renderEmptyState={() => <p className='p-2 text-sm text-muted'>{t('没有匹配的服务商')}</p>}>
                    {providerOptions.map(({ id, label, editOnly }) => {
                      const name = id === protocol?.defaultType ? t('不使用预设') : t(label, { value: id })
                      const text = editOnly ? t('{{value}}（旧版）', { value: name }) : name
                      return (
                        <ListBox.Item key={id} id={String(id)} textValue={text}>
                          {text}<ListBox.ItemIndicator />
                        </ListBox.Item>
                      )
                    })}
                  </ListBox>
                </Autocomplete.Filter>
              </Autocomplete.Popover>
              {provider?.tip && <Description>{t(provider.tip)}</Description>}
            </Autocomplete>
          )}
          <div className={showPreset ? 'min-w-0 sm:col-span-2' : 'min-w-0'}>
            <EditorField {...bind('name')} label={t('渠道名称')} required={!isLoading && (!channel || draft?.name !== initial?.name)} />
          </div>
          <div className='min-w-0 sm:col-span-2'>
            <ChannelGroupsField
              selected={draft?.groups ?? []} catalog={groups ?? []}
              isCatalogLoading={groups === undefined} isDisabled={disabled} onChange={(groups) => change({ groups })}
            />
            {isLoading && <div aria-hidden className='min-h-7' />}
          </div>
          <EditorField {...bind('priority')} label={t('优先级')} description={t('数值越高，路由时越优先使用。')} integer />
          <EditorField {...bind('weight')} label={t('权重')} description={t('请输入非负整数。')} integer />
        </Card.Content>
      </Card>

      {!needsProvider && <Card className='min-w-0 gap-3 rounded-2xl p-4 sm:p-5'>
        <Card.Header><Card.Title>{t('上游配置')}</Card.Title></Card.Header>
        <Card.Content className='grid gap-4 sm:grid-cols-2'>
          {isLoading && <div aria-hidden className='min-h-36 sm:col-span-2' />}
          {provider && provider.baseUrl !== false && (
            <div className='min-w-0 sm:col-span-2'>
              <EditorField
                {...bind('baseUrl')} label={t(baseField.label)} placeholder={baseField.placeholder}
                description={baseField.description ? t(baseField.description) : undefined}
                required={baseField.required && (!isExistingType || draft?.baseUrl !== initial?.baseUrl)}
              />
            </div>
          )}
          {configField && (
            <EditorField
              {...bind('providerValue')} label={t(configField.label)}
              placeholder={configField.placeholder ? t(configField.placeholder) : configField.defaultValue}
              description={configField.description ? t(configField.description) : undefined}
              required={configField.required && (!isExistingType || draft?.providerValue !== initial?.providerValue)}
            />
          )}
          {provider?.credentials && (
            <EditorField {...bind('region')} label={t('区域')} placeholder={provider.credentials === 'aws' ? 'us-west-2' : 'us-east5'} required={!isExistingType} />
          )}
          {provider?.credentials === 'aws' && (
            <>
              <EditorField {...bind('accessKey')} label='AWS Access Key ID' placeholder={currentCredentials} required={!isExistingType} secret />
              <EditorField {...bind('secretKey')} label='AWS Secret Access Key' placeholder={currentCredentials} required={!isExistingType} secret />
            </>
          )}
          {provider?.credentials === 'vertex' && (
            <>
              <EditorField {...bind('projectId')} label={t('Google Cloud 项目 ID')} required={!isExistingType} />
              <div className='min-w-0 sm:col-span-2'>
                <EditorField {...bind('adc')} label={t('Google Cloud 凭据 JSON')} placeholder={currentCredentials} required={!isExistingType} rows={4} secret />
              </div>
            </>
          )}
          {draft && provider && !provider.credentials && (
            <div className='flex min-w-0 flex-col gap-3 sm:col-span-2'>
              {!channel && (
                <Checkbox
                  isSelected={draft.batch} isDisabled={pending}
                  onChange={(batch) => change({ batch, key: batch ? draft.key : draft.key.split(/\r?\n/, 1)[0] })}
                >
                  <Checkbox.Content>
                    <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
                    {t('批量创建')}
                  </Checkbox.Content>
                </Checkbox>
              )}
              <EditorField
                {...bind('key')}
                label={draft.batch ? t('渠道密钥列表') : t('渠道密钥')}
                placeholder={isExistingType ? t('留空保留现有密钥') : undefined}
                description={draft.batch ? [t('每行输入一个密钥。每个密钥将创建一个同配置的渠道。'), keyHint].filter(Boolean).join(' ') : keyHint}
                required={!isExistingType} rows={draft.batch ? 5 : undefined} secret
              />
            </div>
          )}
        </Card.Content>
      </Card>}
    </Form>
  )

  return (
    <Drawer.Backdrop
      isOpen isDismissable={!pending} isKeyboardDismissDisabled={pending}
      onOpenChange={(open) => { if (!open) close() }}
    >
      <Drawer.Content placement='right'>
        <Drawer.Dialog className='w-full max-w-2xl'>
          <Drawer.CloseTrigger aria-label={t('关闭')} isDisabled={pending} />
          <Drawer.Header className='shrink-0'>
            <Drawer.Heading>{isEditing ? t('编辑渠道') : t('新建渠道')}</Drawer.Heading>
          </Drawer.Header>
          <Drawer.Body>{!loadError && form}</Drawer.Body>
          <Drawer.Footer className='shrink-0'>
            <Button type='button' variant='tertiary' isDisabled={pending} onPress={close}>{t('取消')}</Button>
            {loadError ? (
              channelId !== undefined && (
                <Button variant='outline' onPress={() => {
                  setResult(undefined)
                  setAttempt((previous) => previous + 1)
                }}>{t('重新加载')}</Button>
              )
            ) : (
              <PendingButton type='submit' form={formId} isDisabled={isLoading || needsProvider} isPending={pending}>
                {isEditing ? t('保存渠道') : t('创建渠道')}
              </PendingButton>
            )}
          </Drawer.Footer>
        </Drawer.Dialog>
      </Drawer.Content>
    </Drawer.Backdrop>
  )
}

export function ChannelDrawer() {
  const { id } = useParams()
  const { state } = useLocation()
  const navigate = useNavigate()
  const close = () => {
    if (state?.fromChannelList === true) void navigate(-1)
    else void navigate(ADMIN_CHANNEL_PATH, { replace: true })
  }

  return <ChannelEditor key={id ?? ''} id={id} onClose={close} />
}

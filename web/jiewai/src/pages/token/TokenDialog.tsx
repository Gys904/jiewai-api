import { useEffect, useMemo, useRef, useState, type SyntheticEvent } from 'react'
import {
  Alert,
  Button,
  ComboBox,
  Description,
  FieldError,
  Form,
  Input,
  Label,
  ListBox,
  Modal,
  Switch,
  Tag,
  TagGroup,
  TextField,
  toast,
} from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { Navigate, useLocation, useNavigate, useOutletContext, useParams } from 'react-router'
import { createToken, getAvailableModels, getToken, updateToken } from '../../api/token'
import { DateTimePicker } from '../../components/common/DateTimePicker'
import { useStatus } from '../../contexts/status'
import { amountText, parseAmount } from '../../lib/amount'
import { hasIncompleteDateTime } from '../../lib/dateTime'
import type { Token } from '../../types/api'

export type TokenSaved = (editing: boolean) => void

interface EditorProps {
  tokenId?: number
  onClose: () => void
  onSaved: () => void
}

const MAX_NAME_BYTES = 30
const NEVER_EXPIRES = -1
const utf8 = new TextEncoder()
const EXPIRY_SHORTCUTS = [
  { seconds: 0, label: '永不过期' },
  { seconds: 30 * 24 * 60 * 60, label: '30 天后' },
  { seconds: 24 * 60 * 60, label: '1 天后' },
  { seconds: 60 * 60, label: '1 小时后' },
  { seconds: 60, label: '1 分钟后' },
]

interface TokenDraft {
  original: Token | null
  name: string
  expiredTime: number
  remainingAmount: string
  unlimited: boolean
  models: string | null
  subnet: string
}

interface ModelCatalog {
  models: string[]
  failed?: boolean
}

function createDraft(token: Token | null): TokenDraft {
  return {
    original: token,
    name: token?.name ?? '',
    expiredTime: token?.expired_time ?? NEVER_EXPIRES,
    remainingAmount: token?.remaining_amount ?? '',
    unlimited: token?.unlimited_quota ?? false,
    models: token?.models ?? null,
    subnet: token?.subnet ?? '',
  }
}

function TokenModelPicker({ value, catalog, isDisabled, onChange }: {
  value: string | null | undefined
  catalog: ModelCatalog | null
  isDisabled: boolean
  onChange: (value: string | null) => void
}) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const selected = useMemo(() => [...new Set(value?.split(',').filter(Boolean))], [value])
  const options = useMemo(() => [...new Set([...(catalog?.models ?? []), ...selected])], [catalog, selected])
  const alias = query.trim()
  const hasInvalidAlias = alias.includes(',')
  const canAddAlias = alias !== '' && !hasInvalidAlias && !options.includes(alias)
  const catalogMessage = catalog?.failed ? t('可用模型加载失败，仍可手动添加别名。')
    : catalog?.models.length === 0 ? t('当前账号没有可选模型，仍可手动添加别名。') : ''

  return (
    <ComboBox
      allowsCustomValue
      allowsEmptyCollection
      fullWidth
      isDisabled={isDisabled}
      selectionMode='multiple'
      value={selected}
      inputValue={query}
      onInputChange={setQuery}
      defaultFilter={(model, input) => model.toLowerCase().includes(input.trim().toLowerCase())}
      onChange={(keys) => {
        const next = keys.map(String)
        if (next.length === selected.length && next.every((model, index) => model === selected[index])) return
        onChange(next.join(',') || null)
        setQuery('')
      }}
    >
      <Label>{t('可用模型')}</Label>
      <ComboBox.InputGroup>
        <Input placeholder={t('搜索模型或输入别名')} />
        <ComboBox.Trigger aria-label={t('展开模型选项')} />
      </ComboBox.InputGroup>
      {selected.length > 0 && (
        <ComboBox.Value>
          {() => (
            <TagGroup
              aria-label={t('已选模型')}
              size='sm'
              disabledKeys={isDisabled ? selected : undefined}
              onRemove={(keys) => onChange(selected.filter((model) => !keys.has(model)).join(',') || null)}
            >
              <TagGroup.List>
                {selected.map((model) => (
                  <Tag key={model} id={model} textValue={model} className='max-w-full'>
                    <span className='min-w-0 wrap-break-word'>{model}</span>
                  </Tag>
                ))}
              </TagGroup.List>
            </TagGroup>
          )}
        </ComboBox.Value>
      )}
      {value !== undefined && (
        <Description>{t('从列表选择模型或添加别名。无选择时使用账户可用的全部模型。')}</Description>
      )}
      {catalogMessage && <p role='status' className='text-xs text-muted'>{catalogMessage}</p>}
      <ComboBox.Popover>
        <ListBox selectionMode='multiple' className='max-h-56' renderEmptyState={() => {
          if (!catalog && !hasInvalidAlias) return null
          return <p className='p-2 text-sm text-muted'>{hasInvalidAlias ? t('模型别名不能包含逗号。') : t('没有匹配的模型')}</p>
        }}>
          {options.map((model) => (
            <ListBox.Item key={model} id={model} textValue={model}>
              <span className='min-w-0 wrap-break-word'>{model}</span>
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
          {canAddAlias && (
            <ListBox.Item id={alias} textValue={alias}>
              <span className='min-w-0 wrap-break-word'>{t('添加别名「{{name}}」', { name: alias })}</span>
              <ListBox.ItemIndicator />
            </ListBox.Item>
          )}
        </ListBox>
      </ComboBox.Popover>
    </ComboBox>
  )
}

export function TokenDialog() {
  const { id } = useParams()
  const navigate = useNavigate()
  const { state } = useLocation()
  const onSaved = useOutletContext<TokenSaved>()
  const tokenId = id === undefined ? undefined : Number(id)

  if (id !== undefined && (!/^\d+$/.test(id) || !Number.isSafeInteger(tokenId) || tokenId === 0)) {
    return <Navigate to='/token' replace />
  }

  const close = () => {
    if (state?.fromTokenList === true) void navigate(-1)
    else void navigate('/token', { replace: true })
  }

  return <TokenEditor key={id ?? 'new'} tokenId={tokenId} onClose={close} onSaved={() => {
    onSaved(tokenId !== undefined)
    close()
  }} />
}

function TokenEditor({ tokenId, onClose, onSaved }: EditorProps) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const isEditing = tokenId !== undefined
  const [draft, setDraft] = useState<TokenDraft | null>(() => isEditing ? null : createDraft(null))
  const [expiryVersion, setExpiryVersion] = useState(0)
  const [retry, setRetry] = useState(0)
  const [loadError, setLoadError] = useState<string | true | null>(null)
  const [catalog, setCatalog] = useState<ModelCatalog | null>(null)
  const [hasExpiryError, setHasExpiryError] = useState(false)
  const [pending, setPending] = useState(false)
  const saveInFlight = useRef(false)

  useEffect(() => {
    if (tokenId === undefined) return
    const controller = new AbortController()
    getToken(tokenId, controller.signal)
      .then((token) => {
        if (controller.signal.aborted) return
        if (!token || token.id !== tokenId) {
          setLoadError(true)
          return
        }
        setDraft(createDraft(token))
      })
      .catch((err: unknown) => {
        if (!controller.signal.aborted) setLoadError((err instanceof Error && err.message) || true)
      })
    return () => controller.abort()
  }, [tokenId, retry])

  useEffect(() => {
    const controller = new AbortController()
    getAvailableModels(controller.signal)
      .then((models) => {
        if (!controller.signal.aborted) setCatalog({ models: (models ?? []).filter((model) => model.trim() && !model.includes(',')) })
      })
      .catch(() => {
        if (!controller.signal.aborted) setCatalog({ models: [], failed: true })
      })
    return () => controller.abort()
  }, [])

  const updateDraft = (patch: Partial<Omit<TokenDraft, 'original'>>) => {
    setDraft((current) => current && { ...current, ...patch })
  }

  const setExpiryAfter = (seconds: number) => {
    const expiredTime = seconds === 0 ? NEVER_EXPIRES : Math.floor(Date.now() / 1000) + seconds
    updateDraft({ expiredTime })
    setExpiryVersion((version) => version + 1)
  }

  const trimmedName = draft?.name.trim() ?? ''
  const nameError = !isEditing && !trimmedName ? t('请输入令牌名称。')
    : utf8.encode(trimmedName).byteLength > MAX_NAME_BYTES ? t('令牌名称不能超过 {{maxBytes}} 个 UTF-8 字节。', { maxBytes: MAX_NAME_BYTES }) : null

  const unlimited = draft?.unlimited === true
  const atoms = parseAmount(draft?.remainingAmount ?? '')
  const originalAmount = draft?.original?.remaining_amount
  const unchangedAmount = originalAmount !== undefined && atoms !== undefined && atoms === parseAmount(originalAmount)
  const amountError = atoms === undefined || (atoms < 0n && !unchangedAmount)
    ? t('请输入大于或等于 0 的金额（最多 8 位小数）。') : null
  const amountLabel = t(isEditing ? '剩余额度' : '额度限制')
  const unit = status?.display_currency

  const close = () => {
    if (!saveInFlight.current) onClose()
  }

  const onSubmit = async (event: SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (!draft || saveInFlight.current || nameError || (!unlimited && amountError)) return
    if (!Number.isInteger(draft.expiredTime) || hasIncompleteDateTime(event.currentTarget)) {
      setHasExpiryError(true)
      return
    }
    const { original } = draft
    const input = {
      name: draft.name === original?.name && utf8.encode(draft.name).byteLength <= MAX_NAME_BYTES ? draft.name : trimmedName,
      expired_time: draft.expiredTime,
      // 不提交未修改的金额或限额模式，以免覆盖并发改动。
      remaining_amount: !unlimited && !unchangedAmount && atoms !== undefined ? amountText(atoms) : undefined,
      unlimited_quota: unlimited === original?.unlimited_quota ? undefined : unlimited,
      models: draft.models,
      subnet: original && draft.subnet === (original.subnet ?? '') ? original.subnet : draft.subnet.trim() || null,
    }
    saveInFlight.current = true
    setPending(true)
    setHasExpiryError(false)
    try {
      if (tokenId === undefined) await createToken(input)
      else await updateToken({ ...input, id: tokenId })
    } catch (err) {
      toast.danger((err instanceof Error && err.message) || t('保存失败。'))
      return
    } finally {
      saveInFlight.current = false
      setPending(false)
    }
    onSaved()
  }

  const isFormDisabled = !draft || pending
  const error = loadError === true ? t('无法加载令牌详情。') : loadError ?? (hasExpiryError ? t('请输入有效的过期时间。') : null)
  const title = isEditing ? t('编辑令牌') : t('新建令牌')

  return (
    <Modal.Backdrop isOpen isDismissable={!pending} isKeyboardDismissDisabled={pending} onOpenChange={(open) => !open && close()}>
      <Modal.Container size='lg'>
        <Modal.Dialog aria-label={title}>
          <Modal.CloseTrigger aria-label={t('关闭')} isDisabled={pending} />
          <Form className='flex min-h-0 flex-col' onSubmit={onSubmit}>
            <Modal.Header className='shrink-0'>
              <Modal.Heading>{title}</Modal.Heading>
            </Modal.Header>
            <Modal.Body>
              <div className='flex flex-col gap-4 py-2' aria-busy={!draft && !loadError}>
                {error && (
                  <Alert status='danger'>
                    <Alert.Indicator />
                    <Alert.Content>
                      <Alert.Description>{error}</Alert.Description>
                    </Alert.Content>
                  </Alert>
                )}
                {loadError && (
                  <Button type='button' variant='outline' size='sm' className='self-start' onPress={() => {
                    setLoadError(null)
                    setRetry((attempt) => attempt + 1)
                  }}>
                    {t('重新加载')}
                  </Button>
                )}
                {!loadError && (
                  <>
                    <TextField
                      isDisabled={isFormDisabled}
                      isRequired={!isEditing}
                      name='name'
                      value={draft?.name ?? ''}
                      onChange={(value) => updateDraft({ name: value })}
                      validate={() => nameError}
                    >
                      <Label>{t('名称')}</Label>
                      <Input fullWidth autoComplete='off' />
                      <Description>{t('最多 {{maxBytes}} 个 UTF-8 字节。', { maxBytes: MAX_NAME_BYTES })}</Description>
                      <FieldError />
                    </TextField>
                    <TokenModelPicker
                      value={draft?.models}
                      catalog={draft ? catalog : null}
                      isDisabled={isFormDisabled}
                      onChange={(models) => updateDraft({ models })}
                    />
                    <TextField isDisabled={isFormDisabled} name='subnet' value={draft?.subnet ?? ''} onChange={(subnet) => updateDraft({ subnet })}>
                      <Label>{t('允许的网段')}</Label>
                      <Input fullWidth placeholder={draft ? '192.168.0.0/24' : undefined} />
                      {draft && <Description>{t('多个 CIDR 网段用逗号分隔，留空时不限制。')}</Description>}
                    </TextField>
                    <div className='flex flex-col gap-2'>
                      <DateTimePicker
                        key={draft ? expiryVersion : 'pending'}
                        name='expiry'
                        label={t('过期时间')}
                        description={draft ? t('使用本地时间，留空表示永不过期。') : ''}
                        isDisabled={isFormDisabled}
                        value={draft && draft.expiredTime !== NEVER_EXPIRES ? draft.expiredTime : null}
                        onChange={(value) => updateDraft({ expiredTime: value ?? NEVER_EXPIRES })}
                      />
                      <div role='group' aria-label={t('过期时间快捷选项')} className='flex flex-wrap gap-2'>
                        {EXPIRY_SHORTCUTS.map(({ seconds, label }) => (
                          <Button key={seconds} type='button' size='sm' variant='outline' isDisabled={isFormDisabled} onPress={() => setExpiryAfter(seconds)}>
                            {t(label)}
                          </Button>
                        ))}
                      </div>
                    </div>
                    <Switch
                      className={draft ? undefined : 'invisible'}
                      isDisabled={isFormDisabled}
                      isSelected={unlimited}
                      onChange={(unlimited) => updateDraft({ unlimited })}
                    >
                      <Switch.Content>
                        <Switch.Control><Switch.Thumb /></Switch.Control>
                        <Label>{t('无限额度')}</Label>
                      </Switch.Content>
                      <Description>{t('开启无限额度后，实际消费仍受账户余额限制。')}</Description>
                    </Switch>
                    {!unlimited && (
                      <TextField
                        isDisabled={isFormDisabled}
                        isRequired={!!draft}
                        name='remaining_amount'
                        value={draft?.remainingAmount ?? ''}
                        onChange={(remainingAmount) => updateDraft({ remainingAmount })}
                        validate={() => amountError}
                      >
                        <Label>{unit ? t('{{label}}（{{unit}}）', { label: amountLabel, unit }) : amountLabel}</Label>
                        <Input fullWidth inputMode='decimal' />
                        <FieldError />
                      </TextField>
                    )}
                  </>
                )}
              </div>
            </Modal.Body>
            <Modal.Footer className='shrink-0'>
              <Button type='button' variant='tertiary' isDisabled={pending} onPress={close}>
                {t('取消')}
              </Button>
              <Button type='submit' variant='primary' isDisabled={!draft} isPending={pending}>
                {t('保存')}
              </Button>
            </Modal.Footer>
          </Form>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

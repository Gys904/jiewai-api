import { useEffect, useRef, useState, type SyntheticEvent } from 'react'
import { Button, Description, Disclosure, FieldError, Form, Input, Label, ListBox, Radio, RadioGroup, Select, Switch, TextField, toast } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import {
  MODEL_UNIT_PRICE_FIELDS, normalizeCacheOverrides, normalizeFastPrices, sameContextTiers,
  type ModelCachePrices, type ModelContextPriceTier, type ModelPrice, type ModelPriceUpdate, type ModelTextPrices,
  type ModelTextRates, type ModelUnitPriceField, type ModelUnitPriceType,
} from '../../api/options'
import { DataTable as Table } from '../../components/common/DataTable'
import { formatNumber, formatTokenThousands } from '../../lib/format'
import { getProvider } from '../channel/providers'

function parsePrice(value: string) {
  const decimal = /^(\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$/i.exec(value.trim())
  if (!decimal) return undefined
  const price = Number(decimal[0])
  if (!Number.isFinite(price)) return undefined
  // 过小但非零的价格不能被自动保存为 0。
  if (price === 0 && /[1-9]/.test(decimal[1])) return undefined
  return price
}

type PriceType = ModelPriceUpdate['type']
type PriceFieldName = 'input_price' | 'output_price' | 'request_price' | keyof ModelCachePrices | ModelUnitPriceField
type PriceTier = 'standard' | 'fast'
type PriceValues = Partial<Record<PriceFieldName, number>>
type PriceDraft = Partial<Record<PriceFieldName, string>>
type ContextTierDraft = {
  id: number
  minimum: string
  saved?: ModelContextPriceTier
  prices: Record<PriceTier, PriceDraft>
}

const invalidPriceMessage = '请输入大于或等于 0 的有效单价。'
const invalidThresholdMessage = '区间起始值须大于 0，最多 3 位小数，最大为 9007199254740.991 k Token。'
const duplicateThresholdMessage = '上下文区间的起始值不能重复。'

const editablePriceTypes = ['text', 'image', 'speech', 'transcription'] as const
const priceTypeLabels = {
  text: '文本',
  image: '图片生成',
  speech: '语音合成',
  transcription: '音频转写与翻译',
  translation: 'DeepL 翻译',
} satisfies Record<PriceType, string>
const unitPrices = {
  image: { unit: '{{unit}} / 张', description: '请求成功后按请求生成的张数计费。' },
  speech: { unit: '{{unit}} / 百万字符', description: '按合成语音的文本字符数计费。' },
  transcription: { unit: '{{unit}} / 次', description: '按成功的音频转写或翻译请求次数计费。' },
  translation: { unit: '{{unit}} / 百万输入字符', description: '按提交翻译的输入字符数计费。' },
} satisfies Record<ModelUnitPriceType, { unit: string; description: string }>

function initialPriceType(row: ModelPrice): PriceType {
  if (row.default_price_type === 'translation') return 'translation'
  const saved = editablePriceTypes.filter((type) => type === 'text'
    ? row.input_price !== undefined || row.request_price !== undefined
    : row[MODEL_UNIT_PRICE_FIELDS[type]] !== undefined)
  return saved.length === 1 ? saved[0] : row.default_price_type ?? 'text'
}

function priceValues({ input_price, output_price, request_price, cache }: ModelTextRates = {}): PriceValues {
  return { ...cache, input_price, output_price, request_price }
}

function cachePrices({ read_price, write_price, long_write_price }: PriceValues): ModelCachePrices {
  return { read_price, write_price, long_write_price }
}

type PriceField = {
  name: PriceFieldName
  label: string
  emptyHint?: string
}

function newContextTierDraft(id: number, saved?: ModelContextPriceTier): ContextTierDraft {
  return { id, minimum: saved ? formatTokenThousands(saved.min_input_tokens) : '', saved, prices: { standard: {}, fast: {} } }
}

function parseContextTier(draft: ContextTierDraft, fields: PriceField[], tiers: PriceTier[]) {
  const saved = { standard: priceValues(draft.saved), fast: priceValues(draft.saved?.fast) }
  // Start with the saved rates so hidden cache and Fast overrides survive edits.
  const parsed = { standard: { ...saved.standard }, fast: { ...saved.fast } }
  const invalid: Record<PriceTier, PriceFieldName[]> = { standard: [], fast: [] }
  for (const tier of tiers) {
    for (const { name } of fields) {
      const text = draft.prices[tier][name]
      if (text === undefined) continue
      const price = parsePrice(text)
      if (price === undefined && text.trim()) invalid[tier].push(name)
      parsed[tier][name] = price
    }
  }

  const minimum = /^(\d*)(?:\.(\d{0,3}))?$/.exec(draft.minimum.trim())
  // Shift the decimal in text so saved thresholds round-trip to the exact Token.
  const threshold = minimum ? Number(minimum[1] + (minimum[2] ?? '').padEnd(3, '0')) : 0
  const min_input_tokens = Number.isSafeInteger(threshold) ? threshold : 0
  const toOverrides = (rates: PriceValues) => ({
    input_price: rates.input_price,
    output_price: rates.output_price,
    cache: normalizeCacheOverrides(cachePrices(rates)),
  })
  const price: ModelContextPriceTier = {
    min_input_tokens,
    ...toOverrides(parsed.standard),
    fast: normalizeFastPrices(toOverrides(parsed.fast)),
  }
  return { draft, saved, price, invalid }
}

function focusPriceField(form: HTMLFormElement, name: string) {
  const field = form.elements.namedItem(name)
  if (field instanceof HTMLElement) field.focus()
}

const tokenPriceFields: PriceField[] = [
  { name: 'input_price', label: '输入价格' },
  { name: 'output_price', label: '输出价格' },
]
const requestPriceField: PriceField = { name: 'request_price', label: '按次价格' }
const cacheReadField: PriceField = { name: 'read_price', label: '缓存读取', emptyHint: '留空用输入价' }
type CacheWriteField = PriceField & { name: 'write_price' | 'long_write_price'; duration: string }
const cacheWriteFieldsByType: Record<'openai' | 'claude', CacheWriteField[]> = {
  openai: [
    { name: 'write_price', label: '缓存写入（30 分钟或未区分）', duration: '30 分钟', emptyHint: '留空用输入价' },
    { name: 'long_write_price', label: '缓存写入（12 小时）', duration: '12 小时', emptyHint: '留空用 30 分钟写入价' },
  ],
  claude: [
    { name: 'write_price', label: '缓存写入（5 分钟或未区分）', duration: '5 分钟', emptyHint: '留空用输入价' },
    { name: 'long_write_price', label: '缓存写入（1 小时）', duration: '1 小时', emptyHint: '留空用 5 分钟写入价' },
  ],
}

// Both sides use the same sample. Claude reports ordinary input and cache usage separately.
const sampleTokenUsage = {
  base: { input: 800_000, output: 200_000, read: 0, write: 0, longWrite: 0 },
  read: { input: 800_000, output: 200_000, read: 100_000, write: 0, longWrite: 0 },
  openai: { input: 800_000, output: 200_000, read: 100_000, write: 100_000, longWrite: 100_000 },
  claude: { input: 500_000, output: 200_000, read: 100_000, write: 100_000, longWrite: 100_000 },
}
const tokensPerMillion = 1_000_000
const tokenPriceUnit = '{{unit}} / 1M Tokens'

function effectivePrices(
  { input_price, output_price, request_price, cache, fast }: ModelTextPrices,
  context?: ModelContextPriceTier,
  useFast = false,
) {
  const standardInput = context?.input_price ?? input_price
  const standardOutput = context?.output_price ?? output_price
  const standardCache = context?.cache
  const standardWrite = standardCache?.write_price ?? cache?.write_price ?? standardInput
  const baseFast = useFast ? fast : undefined
  const contextFast = useFast ? context?.fast : undefined
  return {
    input_price: contextFast?.input_price ?? baseFast?.input_price ?? standardInput,
    output_price: contextFast?.output_price ?? baseFast?.output_price ?? standardOutput,
    request_price: request_price === undefined ? undefined : baseFast?.request_price ?? request_price,
    cache: cache && standardInput !== undefined && standardWrite !== undefined ? {
      read_price: contextFast?.cache?.read_price ?? baseFast?.cache?.read_price
        ?? standardCache?.read_price ?? cache.read_price ?? standardInput,
      write_price: contextFast?.cache?.write_price ?? baseFast?.cache?.write_price ?? standardWrite,
      long_write_price: contextFast?.cache?.long_write_price ?? baseFast?.cache?.long_write_price
        ?? standardCache?.long_write_price ?? cache.long_write_price ?? standardWrite,
    } : undefined,
  }
}

function sampleTokenCost({ input_price, output_price, cache }: ReturnType<typeof effectivePrices>, cacheType: ModelPrice['cache_type']) {
  if (input_price === undefined || output_price === undefined) return undefined
  const usage = sampleTokenUsage[cacheType ?? 'base']
  let input = usage.input
  if (cache && cacheType === 'read') input -= usage.read
  if (cache && cacheType === 'openai') input -= usage.read + usage.write + usage.longWrite
  const baseCost = input_price * (input / tokensPerMillion) + output_price * (usage.output / tokensPerMillion)
  if (!cache) return baseCost
  return baseCost
    + cache.read_price * (usage.read / tokensPerMillion)
    + cache.write_price * (usage.write / tokensPerMillion)
    + cache.long_write_price * (usage.longWrite / tokensPerMillion)
}

function ModelPricePreview({ row, next, byRequest, unit }: {
  row: ModelPrice
  next: ModelTextPrices | undefined
  byRequest: boolean
  unit: string
}) {
  const { t } = useTranslation()
  const usage = sampleTokenUsage[row.cache_type ?? 'base']
  const input = formatNumber(usage.input)
  const output = formatNumber(usage.output)
  const contextInput = usage.input + (row.cache_type === 'claude' ? usage.read + usage.write + usage.longWrite : 0)
  const hasContext = Boolean(row.supports_context_pricing && (row.context_tiers?.length || next?.context_tiers?.length))
  let description: string | undefined
  if (!byRequest || (row.request_price === undefined && row.input_price !== undefined)) {
    if (row.cache_type === 'claude') {
      description = t('普通输入 {{input}}、缓存读取 {{read}}、5 分钟写入 {{write}}、1 小时写入 {{longWrite}}、输出 {{output}} Tokens。关闭缓存计费时仅计算普通输入和输出。', {
        input, output, read: formatNumber(usage.read), write: formatNumber(usage.write), longWrite: formatNumber(usage.longWrite),
      })
    } else if (row.cache_type === 'openai') {
      description = t('输入 {{input}}（含缓存读取 {{read}}、30 分钟写入 {{write}}、12 小时写入 {{longWrite}}）、输出 {{output}} Tokens。', {
        input, output, read: formatNumber(usage.read), write: formatNumber(usage.write), longWrite: formatNumber(usage.longWrite),
      })
    } else if (row.cache_type === 'read') {
      description = t('输入 {{input}}（含缓存读取 {{read}}）、输出 {{output}} Tokens。', { input, output, read: formatNumber(usage.read) })
    } else {
      description = t('输入 {{input}}、输出 {{output}} Tokens。', { input, output })
    }
  }

  function displayCost(price: ModelTextPrices | undefined, context?: ModelContextPriceTier, fast = false) {
    if (!price) return '—'
    const effective = effectivePrices(price, context, fast)
    if (effective.request_price !== undefined) return t('{{price}} {{unit}} / 次', { price: effective.request_price, unit })
    const cost = sampleTokenCost(effective, row.cache_type)
    return cost === undefined ? t('未定价') : `${Number(cost.toPrecision(8))} ${unit}`
  }

  return (
    <div className='rounded-xl bg-surface-secondary px-3 py-2.5'>
      <p className='font-medium text-foreground'>{t('费用示例（分组优惠前）')}</p>
      {description && <p className='mt-1 text-xs'>{description}</p>}
      {description && hasContext && row.cache_type === 'claude' && (
        <p className='mt-1 text-xs'>{t('选档使用的完整输入为 {{value}} k Token。', { value: formatTokenThousands(contextInput) })}</p>
      )}
      <dl className='mt-2 grid grid-cols-2 gap-3'>
        {[{ label: t('修改前'), price: row }, { label: t('修改后'), price: next }].map(({ label, price }) => {
          const tokenExample = hasContext && price && price.request_price === undefined
          const context = tokenExample ? price.context_tiers?.findLast((tier) => tier.min_input_tokens <= contextInput) : undefined
          return (
            <div key={label} className='min-w-0'>
              <dt className='text-xs'>
                {label}
                {tokenExample && (
                  <span className='block text-muted'>
                    {context ? t('区间起始 {{value}} k Token', { value: formatTokenThousands(context.min_input_tokens) }) : t('基础价格')}
                  </span>
                )}
              </dt>
              <dd className='wrap-anywhere font-medium text-foreground tabular-nums'>
                {row.fast_enabled && <span className='me-1.5 text-xs font-normal text-muted'>{t('标准')}</span>}
                {displayCost(price, context)}
              </dd>
              {row.fast_enabled && (
                <dd className='wrap-anywhere font-medium text-foreground tabular-nums'>
                  <span className='me-1.5 text-xs font-normal text-muted'>Fast</span>
                  {displayCost(price, context, true)}
                </dd>
              )}
            </div>
          )
        })}
      </dl>
    </div>
  )
}

export function ModelPriceForm({ formId, row, unit, pending, onSave, onClose }: {
  formId: string
  row: ModelPrice
  unit: string
  pending: boolean
  onSave: (update: ModelPriceUpdate) => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  const [priceType, setPriceType] = useState(() => initialPriceType(row))
  const wasByRequest = row.request_price !== undefined
  const hadCache = row.cache !== undefined
  const canSelectMode = wasByRequest || row.supports_request_price
  const [byRequest, setByRequest] = useState(wasByRequest)
  const [cacheEnabled, setCacheEnabled] = useState(hadCache)
  const [draft, setDraft] = useState<Record<PriceTier, PriceDraft>>({ standard: {}, fast: {} })
  const [contextDrafts, setContextDrafts] = useState(() => (row.context_tiers ?? []).map((tier, id) => newContextTierDraft(id, tier)))
  const [contextExpanded, setContextExpanded] = useState(false)
  const [submitted, setSubmitted] = useState(false)
  const nextContextId = useRef(contextDrafts.length)
  const contextFieldToFocus = useRef<string | undefined>(undefined)
  const form = useRef<HTMLFormElement>(null)

  useEffect(() => {
    const name = contextFieldToFocus.current
    if (contextExpanded && name && form.current) {
      focusPriceField(form.current, name)
      contextFieldToFocus.current = undefined
    }
  }, [contextExpanded, contextDrafts.length])

  const textPricing = priceType === 'text'
  const unitPrice = textPricing ? undefined : unitPrices[priceType]
  const unitField = textPricing ? undefined : MODEL_UNIT_PRICE_FIELDS[priceType]
  const showCache = textPricing && !byRequest && row.cache_type !== undefined
  const splitCache = showCache && cacheEnabled
  const showsFast = textPricing && row.fast_enabled
  const showContext = textPricing && !byRequest && row.supports_context_pricing === true
  const cacheWriteFields = row.cache_type === 'openai' || row.cache_type === 'claude'
    ? cacheWriteFieldsByType[row.cache_type]
    : undefined
  const tokenFields = splitCache ? [...tokenPriceFields, cacheReadField, ...(cacheWriteFields ?? [])] : tokenPriceFields
  const fields: PriceField[] = unitField
    ? [{ name: unitField, label: '单价' }]
    : byRequest ? [requestPriceField] : tokenFields
  const tiers: PriceTier[] = showsFast ? ['standard', 'fast'] : ['standard']
  const saved: Record<PriceTier, PriceValues> = {
    standard: { ...priceValues(row), ...(unitField && { [unitField]: row[unitField] }) },
    fast: priceValues(row.fast),
  }
  const parsed: Record<PriceTier, PriceValues> = { standard: {}, fast: {} }
  const invalidFields: Record<PriceTier, PriceFieldName[]> = { standard: [], fast: [] }

  function draftValue(tier: PriceTier, name: PriceFieldName) {
    return draft[tier][name] ?? saved[tier][name]?.toString() ?? ''
  }

  for (const tier of tiers) {
    for (const { name, emptyHint } of fields) {
      const text = draftValue(tier, name)
      const value = parsePrice(text)
      parsed[tier][name] = value
      const required = tier === 'standard' && !emptyHint
      if (value === undefined && (required || text.trim())) invalidFields[tier].push(name)
    }
  }

  const { standard } = parsed
  const fast = showsFast ? parsed.fast : saved.fast
  const nextStandard: ModelTextRates | undefined = textPricing && invalidFields.standard.length === 0
    ? {
        input_price: byRequest ? row.input_price : standard.input_price,
        output_price: byRequest ? row.output_price : standard.output_price,
        request_price: standard.request_price,
        cache: splitCache ? cachePrices(standard) : undefined,
      }
    : undefined
  const inherited = nextStandard && priceValues(effectivePrices(nextStandard))
  const next: ModelTextPrices | undefined = nextStandard && invalidFields.fast.length === 0
    ? {
        ...nextStandard,
        fast: normalizeFastPrices(byRequest ? { request_price: fast.request_price } : {
          input_price: fast.input_price,
          output_price: fast.output_price,
          cache: splitCache ? cachePrices(fast) : undefined,
        }),
      }
    : undefined
  const contextRows = showContext ? contextDrafts.map((tier) => parseContextTier(tier, tokenFields, tiers)) : []
  const thresholdCounts = new Map<number, number>()
  for (const { price: { min_input_tokens } } of contextRows) {
    thresholdCounts.set(min_input_tokens, (thresholdCounts.get(min_input_tokens) ?? 0) + 1)
  }

  function thresholdError(minimum: number) {
    if (!minimum) return invalidThresholdMessage
    if ((thresholdCounts.get(minimum) ?? 0) > 1) return duplicateThresholdMessage
  }

  const invalidContext = contextRows.find(({ price, invalid }) => (
    thresholdError(price.min_input_tokens) || invalid.standard.length || invalid.fast.length
  ))
  const nextContextTiers = showContext && !invalidContext
    ? contextRows.map(({ price }) => price).sort((left, right) => left.min_input_tokens - right.min_input_tokens)
    : undefined
  const tiersChanged = nextContextTiers !== undefined && !sameContextTiers(row.context_tiers ?? [], nextContextTiers)
  const preview = next && !invalidContext ? { ...next, context_tiers: nextContextTiers } : undefined
  const validationError = t(invalidPriceMessage)
  const provider = t(getProvider(row.channel_type).label, { value: row.channel_type })
  const tokenColumns = showsFast ? 'min-[26.25rem]:grid-cols-2 sm:grid-cols-1' : 'min-[26.25rem]:grid-cols-2'

  function addContextTier() {
    const id = nextContextId.current++
    contextFieldToFocus.current = `context_${id}_minimum`
    setContextDrafts((current) => [...current, newContextTierDraft(id)])
  }

  function editContextTier(id: number, edit: (draft: ContextTierDraft) => ContextTierDraft) {
    setContextDrafts((current) => current.map((tier) => tier.id === id ? edit(tier) : tier))
  }

  function submit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending) return
    setSubmitted(true)
    const invalidTier = invalidFields.standard.length ? 'standard' : 'fast'
    const firstInvalid = invalidFields[invalidTier][0]
    if (firstInvalid) {
      focusPriceField(event.currentTarget, `${invalidTier}_${firstInvalid}`)
      return
    }
    if (invalidContext) {
      const { draft: { id }, price, invalid } = invalidContext
      const error = thresholdError(price.min_input_tokens)
      const speed = invalid.standard.length ? 'standard' : 'fast'
      const field = error ? `context_${id}_minimum` : `context_${id}_${speed}_${invalid[speed][0]}`
      if (contextExpanded) focusPriceField(event.currentTarget, field)
      else {
        contextFieldToFocus.current = field
        setContextExpanded(true)
      }
      toast.danger(error ? t(error) : validationError)
      return
    }
    const ratesChanged = tiers.some((tier) => fields.some(({ name }) => parsed[tier][name] !== saved[tier][name]))
    if (priceType === 'text') {
      if (!next) return
      if (ratesChanged || tiersChanged || byRequest !== wasByRequest || (showCache && cacheEnabled !== hadCache)) {
        onSave({ type: priceType, prices: tiersChanged ? { ...next, context_tiers: nextContextTiers } : next })
      } else onClose()
    } else {
      const price = standard[MODEL_UNIT_PRICE_FIELDS[priceType]]
      if (price === undefined) return
      if (ratesChanged) onSave({ type: priceType, price })
      else onClose()
    }
  }

  function renderField(tier: PriceTier, { name, label, emptyHint }: PriceField) {
    const isFast = tier === 'fast'
    const invalid = submitted && invalidFields[tier].includes(name)
    const placeholder = isFast ? inherited?.[name]?.toString() : emptyHint && t(emptyHint)
    const description = unitPrice?.description ?? (!isFast && name === 'request_price'
      ? row.input_price === undefined
        ? '按次价格适用于对话和文本生成。其他文本请求需要另行设置输入价和输出价。'
        : '对话和文本生成按次计费。其他文本请求使用已保存的输入价和输出价。'
      : undefined)
    return (
      <TextField
        key={name} name={`${tier}_${name}`} value={draftValue(tier, name)}
        className={name === 'read_price' ? 'col-span-full min-w-0' : 'min-w-0'}
        onChange={(value) => setDraft((current) => ({ ...current, [tier]: { ...current[tier], [name]: value } }))}
        isRequired={!isFast && !emptyHint} isInvalid={invalid} isDisabled={pending}
      >
        <Label>{t(label)}</Label>
        <Input fullWidth inputMode='decimal' autoComplete='off' placeholder={placeholder} />
        {description && <Description>{t(description)}</Description>}
        {invalid && <FieldError>{validationError}</FieldError>}
      </TextField>
    )
  }

  function renderContextTier({ draft: tierDraft, saved: tierSaved, price, invalid }: ReturnType<typeof parseContextTier>) {
    const { id, minimum } = tierDraft
    const error = submitted && thresholdError(price.min_input_tokens)
    const threshold = price.min_input_tokens && formatTokenThousands(price.min_input_tokens)
    return (
      <fieldset
        key={id} className='min-w-0 space-y-3 rounded-xl border border-separator p-3'
        aria-label={threshold ? t('区间起始 {{value}} k Token', { value: threshold }) : t('上下文区间')}
      >
        <div className='flex flex-wrap items-start justify-between gap-2'>
          <TextField
            name={`context_${id}_minimum`} value={minimum} onChange={(value) => editContextTier(id, (tier) => ({ ...tier, minimum: value }))}
            className='min-w-0 flex-1' isRequired isInvalid={Boolean(error)} isDisabled={pending}
          >
            <Label>{t('起始输入（k Token，含）')}</Label>
            <Input fullWidth inputMode='decimal' autoComplete='off' placeholder='128' />
            {error && <FieldError>{t(error)}</FieldError>}
          </TextField>
          <Button
            type='button' variant='danger-soft' size='sm' className='mt-5 shrink-0' isDisabled={pending}
            aria-label={threshold ? t('删除起始输入为 {{value}} k Token 的区间', { value: threshold }) : undefined}
            onPress={() => setContextDrafts((current) => current.filter((tier) => tier.id !== id))}
          >
            {t('删除区间')}
          </Button>
        </div>
        <div className={showsFast ? 'grid gap-3 sm:grid-cols-2' : 'grid'}>
          {tiers.map((tier) => {
            const effective = next && priceValues(effectivePrices(next, price, tier === 'fast'))
            return (
              <fieldset key={tier} className='min-w-0'>
                {showsFast && <legend className='pb-1.5 text-sm font-medium'>{t(tier === 'standard' ? '标准' : 'Fast 覆盖')}</legend>}
                <div className={`grid gap-2 ${tokenColumns}`}>
                  {tokenFields.map(({ name, label }) => {
                    const invalidPrice = submitted && invalid[tier].includes(name)
                    return (
                      <TextField
                        key={name} name={`context_${id}_${tier}_${name}`}
                        value={tierDraft.prices[tier][name] ?? tierSaved[tier][name]?.toString() ?? ''}
                        className={name === 'read_price' ? 'col-span-full min-w-0' : 'min-w-0'}
                        onChange={(value) => editContextTier(id, (current) => ({
                          ...current, prices: { ...current.prices, [tier]: { ...current.prices[tier], [name]: value } },
                        }))}
                        isInvalid={invalidPrice} isDisabled={pending}
                      >
                        <Label>{t(label)}</Label>
                        <Input fullWidth inputMode='decimal' autoComplete='off' placeholder={effective?.[name]?.toString()} />
                        {invalidPrice && <FieldError>{validationError}</FieldError>}
                      </TextField>
                    )
                  })}
                </div>
              </fieldset>
            )
          })}
        </div>
      </fieldset>
    )
  }

  return (
    <Form ref={form} id={formId} className='flex min-w-0 flex-col gap-3' aria-busy={pending} validationBehavior='aria' onSubmit={submit}>
      <div className='space-y-1 text-sm'>
        <p className='wrap-anywhere font-medium'>{t('上游模型：{{value}}', { value: row.model_name })}</p>
        <p className='wrap-anywhere text-xs text-muted'>{provider}</p>
        <p className='text-xs text-muted'>{t('同类型渠道中使用此上游模型的条目共享价格。')}</p>
      </div>
      {row.default_price_type !== 'translation' && (
        <Select
          className='w-full sm:w-64' value={priceType} isDisabled={pending}
          onChange={(key) => {
            const selected = editablePriceTypes.find((type) => type === key)
            if (selected && selected !== priceType) {
              setPriceType(selected)
              setSubmitted(false)
            }
          }}
        >
          <Label>{t('定价项目')}</Label>
          <Select.Trigger><Select.Value /><Select.Indicator /></Select.Trigger>
          <Select.Popover>
            <ListBox>
              {editablePriceTypes.map((type) => (
                <ListBox.Item key={type} id={type} textValue={t(priceTypeLabels[type])}>
                  {t(priceTypeLabels[type])}<ListBox.ItemIndicator />
                </ListBox.Item>
              ))}
            </ListBox>
          </Select.Popover>
        </Select>
      )}
      {textPricing && canSelectMode && (
        <RadioGroup
          name='pricing_mode' orientation='horizontal' className='gap-x-4 gap-y-1'
          value={byRequest ? 'request' : 'token'} onChange={(mode) => setByRequest(mode === 'request')} isDisabled={pending}
        >
          <Label className='w-full'>{t('计费方式')}</Label>
          <Radio value='token'>
            <Radio.Content>
              <Radio.Control className='rounded-full'><Radio.Indicator className='before:rounded-full' /></Radio.Control>
              {t('按 Token')}
            </Radio.Content>
          </Radio>
          <Radio value='request'>
            <Radio.Content>
              <Radio.Control className='rounded-full'><Radio.Indicator className='before:rounded-full' /></Radio.Control>
              {t('按次')}
            </Radio.Content>
          </Radio>
        </RadioGroup>
      )}
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <p className='min-w-0 wrap-anywhere font-medium text-foreground'>
          {t(unitPrice?.unit ?? (byRequest ? '{{unit}} / 次' : tokenPriceUnit), { unit })}
        </p>
        {showCache && (
          <Switch size='sm' isSelected={cacheEnabled} onChange={setCacheEnabled} isDisabled={pending}>
            <Switch.Content className='gap-2'>
              <span>{t('缓存拆分计费')}</span>
              <Switch.Control><Switch.Thumb /></Switch.Control>
            </Switch.Content>
          </Switch>
        )}
      </div>
      {showsFast && <p className='text-xs text-muted'>{t('Fast 留空沿用标准价，0 表示免费。')}</p>}
      <div className={showsFast ? 'grid gap-4 sm:grid-cols-2' : 'grid'}>
        {tiers.map((tier) => (
          <fieldset key={tier} className='min-w-0'>
            {showsFast && (
              <legend className='pb-1.5 font-medium text-foreground'>{t(tier === 'standard' ? '标准' : 'Fast 覆盖')}</legend>
            )}
            <div className={`grid gap-3 ${textPricing && !byRequest ? tokenColumns : ''}`}>
              {fields.map((field) => renderField(tier, field))}
            </div>
          </fieldset>
        ))}
      </div>
      {splitCache && (
        <p className='text-xs'>
          {t(cacheWriteFields
            ? '仅在上游报告缓存写入用量时，才按写入价计费。留空继承单价，0 表示免费。'
            : '以可信的上游缓存明细为准，缺少明细时按基础用量计费。留空继承单价，0 表示免费。')}
        </p>
      )}
      {showContext && (
        <Disclosure
          className='min-w-0 rounded-xl border border-separator'
          isExpanded={contextExpanded} onExpandedChange={setContextExpanded}
        >
          <Disclosure.Heading>
            <Disclosure.Trigger type='button' className='flex w-full items-center gap-2 rounded-xl px-3 py-2 text-start text-sm font-medium hover:bg-default/60'>
              {t('上下文区间')}
              {contextDrafts.length > 0 && <span aria-hidden className='text-xs font-normal text-muted'>({contextDrafts.length})</span>}
              <Disclosure.Indicator aria-hidden className='text-muted' />
            </Disclosure.Trigger>
          </Disclosure.Heading>
          <Disclosure.Content>
            <div className='flex min-w-0 flex-col gap-3 px-3 pb-3 pt-1'>
              <div className='flex flex-wrap items-start gap-2'>
                <p className='min-w-0 flex-1 text-xs text-muted'>
                  {t('1 k = 1,000 Token。按含缓存的完整输入选档，整笔请求用最高匹配档的单价。低于首档用基础价。')}
                </p>
                <Button type='button' variant='secondary' size='sm' isDisabled={pending} onPress={addContextTier}>
                  {t('添加区间')}
                </Button>
              </div>
              {contextRows.length > 0 && (
                <p className='text-xs text-muted'>{t('留空时显示继承后的单价。各区间独立计价，0 表示免费。')}</p>
              )}
              {contextRows.map(renderContextTier)}
            </div>
          </Disclosure.Content>
        </Disclosure>
      )}
      {textPricing && <ModelPricePreview row={row} next={preview} byRequest={byRequest} unit={unit} />}
    </Form>
  )
}

export function ModelTokenPriceCells({ row }: { row: ModelPrice | undefined }) {
  const { t } = useTranslation()
  const tokenRates = row?.request_price === undefined ? row : undefined
  const standard = tokenRates && effectivePrices(tokenRates)
  const cacheType = tokenRates?.cache_type
  const standardCache = cacheType ? standard?.cache : undefined
  const writeFields = cacheType === 'openai' || cacheType === 'claude' ? cacheWriteFieldsByType[cacheType] : undefined
  const empty = <span className='text-muted'>—</span>
  const cellClassName = 'wrap-anywhere tabular-nums'

  function renderRate(rate: number | undefined) {
    return rate === undefined ? empty : `${rate} / 1M`
  }

  return (
    <>
      <Table.Cell className={cellClassName}>{renderRate(standard?.input_price)}</Table.Cell>
      <Table.Cell className={cellClassName}>{renderRate(standard?.output_price)}</Table.Cell>
      <Table.Cell className={cellClassName}>{renderRate(standardCache?.read_price)}</Table.Cell>
      <Table.Cell className={cellClassName}>
        {standardCache && writeFields ? (
          <div className='grid gap-1'>
            {writeFields.map(({ name, duration }) => (
              <div key={name}>
                <span className='me-1.5 text-xs whitespace-nowrap text-muted'>{t(duration)} ·</span>
                {renderRate(standardCache[name])}
              </div>
            ))}
          </div>
        ) : empty}
      </Table.Cell>
    </>
  )
}

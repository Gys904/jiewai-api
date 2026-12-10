import { useState, type SyntheticEvent } from 'react'
import { Description, FieldError, Form, Input, Label, ListBox, Radio, RadioGroup, Select, Switch, TextField } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import {
  MODEL_UNIT_PRICE_FIELDS, normalizeFastPrices,
  type ModelCachePrices, type ModelPrice, type ModelPriceUpdate, type ModelTextPrices, type ModelTextRates,
  type ModelUnitPriceField, type ModelUnitPriceType,
} from '../../api/options'
import { DataTable as Table } from '../../components/common/DataTable'
import { formatNumber } from '../../lib/format'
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
  { input_price, output_price, request_price, cache }: ModelTextRates,
  fast?: ModelTextRates,
) {
  // Resolve the Standard cache rates before applying any Fast overrides.
  const standardWritePrice = cache?.write_price ?? input_price
  return {
    input_price: fast?.input_price ?? input_price,
    output_price: fast?.output_price ?? output_price,
    request_price: request_price === undefined ? undefined : fast?.request_price ?? request_price,
    cache: cache && input_price !== undefined && standardWritePrice !== undefined ? {
      read_price: fast?.cache?.read_price ?? cache.read_price ?? input_price,
      write_price: fast?.cache?.write_price ?? standardWritePrice,
      long_write_price: fast?.cache?.long_write_price ?? cache.long_write_price ?? standardWritePrice,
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

  function displayCost(price: ModelTextPrices | undefined, fast?: ModelTextRates) {
    if (!price) return '—'
    const effective = effectivePrices(price, fast)
    if (effective.request_price !== undefined) return t('{{price}} {{unit}} / 次', { price: effective.request_price, unit })
    const cost = sampleTokenCost(effective, row.cache_type)
    return cost === undefined ? t('未定价') : `${Number(cost.toPrecision(8))} ${unit}`
  }

  return (
    <div className='rounded-xl bg-surface-secondary px-3 py-2.5'>
      <p className='font-medium text-foreground'>{t('费用示例（分组优惠前）')}</p>
      {description && <p className='mt-1 text-xs'>{description}</p>}
      <dl className='mt-2 grid grid-cols-2 gap-3'>
        {[{ label: t('修改前'), price: row }, { label: t('修改后'), price: next }].map(({ label, price }) => (
          <div key={label} className='min-w-0'>
            <dt className='text-xs'>{label}</dt>
            <dd className='wrap-anywhere font-medium text-foreground tabular-nums'>
              {row.fast_enabled && <span className='me-1.5 text-xs font-normal text-muted'>{t('标准')}</span>}
              {displayCost(price)}
            </dd>
            {row.fast_enabled && (
              <dd className='wrap-anywhere font-medium text-foreground tabular-nums'>
                <span className='me-1.5 text-xs font-normal text-muted'>Fast</span>
                {displayCost(price, price?.fast)}
              </dd>
            )}
          </div>
        ))}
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
  const [submitted, setSubmitted] = useState(false)
  const textPricing = priceType === 'text'
  const unitPrice = textPricing ? undefined : unitPrices[priceType]
  const unitField = textPricing ? undefined : MODEL_UNIT_PRICE_FIELDS[priceType]
  const showCache = textPricing && !byRequest && row.cache_type !== undefined
  const splitCache = showCache && cacheEnabled
  const showsFast = textPricing && row.fast_enabled
  const cacheWriteFields = row.cache_type === 'openai' || row.cache_type === 'claude'
    ? cacheWriteFieldsByType[row.cache_type]
    : undefined
  const fields: PriceField[] = unitField
    ? [{ name: unitField, label: '单价' }]
    : byRequest
      ? [requestPriceField]
      : [...tokenPriceFields, ...(splitCache ? [cacheReadField, ...(cacheWriteFields ?? [])] : [])]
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
  const validationError = t('请输入大于或等于 0 的有效单价。')
  const provider = t(getProvider(row.channel_type).label, { value: row.channel_type })
  const tokenColumns = showsFast ? 'min-[26.25rem]:grid-cols-2 sm:grid-cols-1' : 'min-[26.25rem]:grid-cols-2'

  function submit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending) return
    setSubmitted(true)
    const invalidTier = invalidFields.standard.length ? 'standard' : 'fast'
    const firstInvalid = invalidFields[invalidTier][0]
    if (firstInvalid) {
      const field = event.currentTarget.elements.namedItem(`${invalidTier}_${firstInvalid}`)
      if (field instanceof HTMLElement) field.focus()
      return
    }
    const ratesChanged = tiers.some((tier) => fields.some(({ name }) => parsed[tier][name] !== saved[tier][name]))
    if (priceType === 'text') {
      if (!next) return
      if (ratesChanged || byRequest !== wasByRequest || (showCache && cacheEnabled !== hadCache)) {
        onSave({ type: priceType, prices: next })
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

  return (
    <Form id={formId} className='flex min-w-0 flex-col gap-3' aria-busy={pending} validationBehavior='aria' onSubmit={submit}>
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
      {textPricing && <ModelPricePreview row={row} next={next} byRequest={byRequest} unit={unit} />}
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

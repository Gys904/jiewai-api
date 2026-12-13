import type { ModelTextPrices, ModelTextRates, ModelUnitPriceField } from '../../api/options'

type ModelPriceRates = ModelTextPrices & Partial<Record<ModelUnitPriceField, number>>

export interface CatalogVariant {
  input_modalities: string[] | null
  output_modalities: string[] | null
  reasoning_efforts: string[] | null
  prices?: ModelPriceRates
}

export interface CatalogModel {
  name: string
  variants: CatalogVariant[]
}

export interface ModelCatalog {
  currency: string
  groups: { name: string; models: CatalogModel[] }[]
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

function isCapabilityList(value: unknown) {
  return value === null || (Array.isArray(value) && value.every((entry) => typeof entry === 'string'))
}

function isVariant(value: unknown) {
  if (!isRecord(value)) return false
  const { input_modalities, output_modalities, reasoning_efforts, prices } = value
  if (![input_modalities, output_modalities, reasoning_efforts].every(isCapabilityList)) return false
  if (prices === undefined) return true
  if (!isRecord(prices)) return false
  const tiers = prices.context_tiers
  return tiers === undefined || (Array.isArray(tiers) && tiers.every((tier: unknown) => (
    isRecord(tier) && typeof tier.min_input_tokens === 'number'
    && Number.isSafeInteger(tier.min_input_tokens) && tier.min_input_tokens > 0
  )))
}

export function isModelCatalog(data: unknown): data is ModelCatalog {
  return isRecord(data) && typeof data.currency === 'string' && Array.isArray(data.groups)
    && data.groups.every((group: unknown) => isRecord(group) && typeof group.name === 'string'
      && Array.isArray(group.models) && group.models.every((model: unknown) => isRecord(model)
        && typeof model.name === 'string' && Array.isArray(model.variants) && model.variants.every(isVariant)))
}

export interface ReferenceRate {
  label: string
  unit: string
  value: number
}

type RateField = [label: string, unit: string, value: number | undefined]

const tokenUnit = '{{unit}} / 百万 Tokens'
const requestUnit = '{{unit}} / 次'

function tokenFields(rates?: ModelTextRates): RateField[] {
  return [
    ['输入价格', tokenUnit, rates?.input_price],
    ['输出价格', tokenUnit, rates?.output_price],
    ['缓存读取价格', tokenUnit, rates?.cache?.read_price],
    ['缓存写入价格', tokenUnit, rates?.cache?.write_price],
    ['长时缓存写入价格', tokenUnit, rates?.cache?.long_write_price],
  ]
}

function configuredRates(fields: RateField[]): ReferenceRate[] {
  return fields.flatMap(([label, unit, value]) => (
    typeof value === 'number' && Number.isFinite(value) && value >= 0 ? [{ label, unit, value }] : []
  ))
}

// Keep configured overrides separate from standard rates rather than guessing effective prices.
export function referencePrices(prices?: ModelPriceRates) {
  return {
    standard: configuredRates([
      ...tokenFields(prices),
      ['按次价格', requestUnit, prices?.request_price],
      ['图片生成', '{{unit}} / 张', prices?.image_price],
      ['语音合成', '{{unit}} / 百万字符', prices?.speech_price],
      ['音频转写与翻译', requestUnit, prices?.transcription_price],
      ['文本翻译', '{{unit}} / 百万输入字符', prices?.translation_price],
    ]),
    fast: configuredRates([
      ...tokenFields(prices?.fast),
      ['按次价格', requestUnit, prices?.fast?.request_price],
    ]),
    tiers: (prices?.context_tiers ?? []).map((tier) => ({
      minInputTokens: tier.min_input_tokens,
      standard: configuredRates(tokenFields(tier)),
      fast: configuredRates(tokenFields(tier.fast)),
    })),
  }
}

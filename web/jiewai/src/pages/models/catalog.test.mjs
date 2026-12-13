import assert from 'node:assert/strict'
import test from 'node:test'
import { isModelCatalog, referencePrices } from './catalog.ts'

const variant = { input_modalities: null, output_modalities: [], reasoning_efforts: ['none', 'high'] }

function catalogWithVariants(variants) {
  return {
    currency: 'USD',
    groups: [
      { name: 'Empty group', models: [] },
      { name: 'Models', models: [{ name: 'public-alias', variants }] },
    ],
  }
}

test('accepts empty groups, an empty catalog, and variants with unknown or explicitly empty capabilities', () => {
  assert.equal(isModelCatalog({ currency: 'CNY', groups: [] }), true)
  assert.equal(isModelCatalog(catalogWithVariants([variant, { ...variant, reasoning_efforts: [] }])), true)
  assert.equal(isModelCatalog(catalogWithVariants([variant, { ...variant, prices: { input_price: 0 } }])), true)
})

test('rejects malformed lists and pricing thresholds rather than treating them as empty', () => {
  assert.equal(isModelCatalog({ currency: 'USD', groups: null }), false)
  assert.equal(isModelCatalog({ currency: 'USD', groups: [{ name: 'Missing models', models: null }] }), false)
  assert.equal(isModelCatalog(catalogWithVariants(null)), false)
  assert.equal(isModelCatalog(catalogWithVariants([{ ...variant, input_modalities: [0] }])), false)
  assert.equal(isModelCatalog(catalogWithVariants([{ ...variant, prices: { context_tiers: [{ min_input_tokens: '1000' }] } }])), false)
})

test('shows only configured prices, preserving zero and small nonzero rates and their units', () => {
  assert.deepEqual(referencePrices(), { standard: [], fast: [], tiers: [] })
  const { standard } = referencePrices({
    input_price: 0, output_price: 1e-8, request_price: 3,
    cache: { read_price: 0, long_write_price: 1 },
    image_price: 4, speech_price: 5, transcription_price: 6, translation_price: 7,
    internal_price: 99,
  })
  assert.deepEqual(standard.map(({ label, unit, value }) => [label, unit, value]), [
    ['输入价格', '{{unit}} / 百万 Tokens', 0],
    ['输出价格', '{{unit}} / 百万 Tokens', 1e-8],
    ['缓存读取价格', '{{unit}} / 百万 Tokens', 0],
    ['长时缓存写入价格', '{{unit}} / 百万 Tokens', 1],
    ['按次价格', '{{unit}} / 次', 3],
    ['图片生成', '{{unit}} / 张', 4],
    ['语音合成', '{{unit}} / 百万字符', 5],
    ['音频转写与翻译', '{{unit}} / 次', 6],
    ['文本翻译', '{{unit}} / 百万输入字符', 7],
  ])
})

test('keeps standard and Fast tier overrides separate without making up missing prices', () => {
  const { tiers, fast } = referencePrices({
    input_price: 8,
    output_price: 9,
    fast: { input_price: 2 },
    context_tiers: [{ min_input_tokens: 32_001, output_price: 3, fast: { cache: { write_price: 0 } } }],
  })
  assert.deepEqual(fast, [{ label: '输入价格', unit: '{{unit}} / 百万 Tokens', value: 2 }])
  assert.deepEqual(tiers, [{
    minInputTokens: 32_001,
    standard: [{ label: '输出价格', unit: '{{unit}} / 百万 Tokens', value: 3 }],
    fast: [{ label: '缓存写入价格', unit: '{{unit}} / 百万 Tokens', value: 0 }],
  }])
  assert.deepEqual(referencePrices({ request_price: 4, fast: { request_price: 0 } }).fast,
    [{ label: '按次价格', unit: '{{unit}} / 次', value: 0 }])
})

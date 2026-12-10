import assert from 'node:assert/strict'
import test from 'node:test'
import { amountText, compareAmounts, formatAmount, parseAmount } from './amount.ts'

test('round-trips exact amount strings without using JavaScript numbers', () => {
  for (const [input, canonical] of [
    ['+0010.', '10'],
    ['.02', '0.02'],
    ['-0.00000001', '-0.00000001'],
    ['92233720368.54775807', '92233720368.54775807'],
    ['-92233720368.54775808', '-92233720368.54775808'],
  ]) {
    assert.equal(amountText(parseAmount(input)), canonical)
  }
  for (const input of ['', '1e-8', '0.000000001', '92233720368.54775808', '-92233720368.54775809']) {
    assert.equal(parseAmount(input), undefined)
  }
})

test('sorts decimals exactly and preserves precision regardless of currency label', () => {
  assert.equal(compareAmounts('10', '9.98'), 1)
  assert.equal(compareAmounts('92233720368.54775806', '92233720368.54775807'), -1)
  assert.equal(compareAmounts('0.10', '0.1'), 0)
  assert.equal(formatAmount('0.00000001', 'CNY'), '0.00000001 CNY')
  assert.equal(formatAmount('0.00000001', 'USD'), '0.00000001 USD')
  assert.equal(formatAmount('-92233720368.54775808', 'CNY'), '-92,233,720,368.54775808 CNY')
})

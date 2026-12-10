const SCALE = 100_000_000n
const FRACTION_DIGITS = 8
const MIN_ATOMS = -(1n << 63n)
const MAX_ATOMS = (1n << 63n) - 1n

function decimalAtoms(value: string, maxWholeDigits?: number): bigint | undefined {
  if (typeof value !== 'string') return undefined
  const match = /^([+-]?)(\d*)(?:\.(\d{0,8}))?$/.exec(value.trim())
  if (!match) return undefined
  const [, sign, integer, fraction = ''] = match
  if (!integer && !fraction) return undefined
  const whole = integer.replace(/^0+/, '')
  if (maxWholeDigits !== undefined && whole.length > maxWholeDigits) return undefined
  const atoms = BigInt(whole + fraction.padEnd(FRACTION_DIGITS, '0'))
  return sign === '-' ? -atoms : atoms
}

/** Validates a decimal input for the signed int64 amount fields on the wire. */
export function parseAmount(value: string): bigint | undefined {
  const atoms = decimalAtoms(value, 11)
  return atoms !== undefined && atoms >= MIN_ATOMS && atoms <= MAX_ATOMS ? atoms : undefined
}

export function compareAmounts(a: string, b: string): number {
  const first = decimalAtoms(a)
  const second = decimalAtoms(b)
  if (first === undefined) return second === undefined ? 0 : -1
  if (second === undefined) return 1
  return first < second ? -1 : first > second ? 1 : 0
}

/** Canonical decimal text without grouping; also supports sums beyond int64. */
export function amountText(atoms: bigint): string {
  const magnitude = atoms < 0n ? -atoms : atoms
  const whole = magnitude / SCALE
  const fraction = (magnitude % SCALE).toString().padStart(FRACTION_DIGITS, '0').replace(/0+$/, '')
  return `${atoms < 0n ? '-' : ''}${whole}${fraction ? `.${fraction}` : ''}`
}

export function formatAmount(amount: string, unit?: string): string {
  const atoms = decimalAtoms(amount)
  if (atoms === undefined) return '—'
  const [whole, fraction] = amountText(atoms).split('.')
  const grouped = whole.replace(/\B(?=(\d{3})+(?!\d))/g, ',')
  const text = fraction ? `${grouped}.${fraction}` : grouped
  const label = unit?.trim()
  return label ? `${text} ${label}` : text
}

export function formatNumber(n: number): string {
  return n.toLocaleString('en-US')
}

/** 将整数 Token 数换算成千 Token，保留到单个 Token。 */
export function formatTokenThousands(tokens: number): string {
  const digits = String(tokens).padStart(4, '0')
  const whole = digits.slice(0, -3)
  const fraction = digits.slice(-3).replace(/0+$/, '')
  return fraction ? `${whole}.${fraction}` : whole
}

/** Unix 秒以浏览器所在时区与界面语言显示。 */
export function formatTime(ts: number): string {
  const locale = globalThis.document?.documentElement.lang || undefined
  return ts > 0 ? new Date(ts * 1000).toLocaleString(locale) : '-'
}

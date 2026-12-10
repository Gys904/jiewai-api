export function formatNumber(n: number): string {
  return n.toLocaleString('en-US')
}

/** Unix 秒以浏览器所在时区与界面语言显示。 */
export function formatTime(ts: number): string {
  const locale = globalThis.document?.documentElement.lang || undefined
  return ts > 0 ? new Date(ts * 1000).toLocaleString(locale) : '-'
}

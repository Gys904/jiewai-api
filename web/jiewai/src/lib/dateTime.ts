export function hasIncompleteDateTime(container: ParentNode | null): boolean {
  if (!container) return false
  // 分段输入未填完整时，日期组件仍保留上一次提交的值。
  return Array.from(container.querySelectorAll('[data-local-date-time]')).some((input) => (
    input.querySelector('[data-date-part="empty"]') && input.querySelector('[data-date-part="filled"]')
  ))
}

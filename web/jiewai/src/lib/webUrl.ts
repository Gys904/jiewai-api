export function getWebUrl(value: string | null | undefined) {
  if (!value?.trim()) return null
  try {
    const url = new URL(value, window.location.origin)
    return (url.protocol === 'https:' || url.protocol === 'http:') && !url.username && !url.password ? url : null
  } catch {
    return null
  }
}

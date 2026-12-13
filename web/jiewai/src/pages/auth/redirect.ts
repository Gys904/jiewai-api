export const DEFAULT_LANDING = '/dashboard'
export const PERSONAL_SETTINGS = '/profile'

const OAUTH_RETURN_PATH = 'jiewai-oauth-return-path'

export function getLocalPath(value: unknown): string | undefined {
  if (typeof value !== 'string' || !value.startsWith('/') || value.startsWith('//') || /[\\\s]/.test(value)) return
  return value
}

export function storeOAuthReturnPath(path?: string) {
  const localPath = getLocalPath(path)
  try {
    if (localPath) sessionStorage.setItem(OAUTH_RETURN_PATH, localPath)
    else sessionStorage.removeItem(OAUTH_RETURN_PATH)
  } catch {
    // 浏览器禁用存储时可回到默认页面。
  }
}

export function readOAuthReturnPath() {
  try {
    return getLocalPath(sessionStorage.getItem(OAUTH_RETURN_PATH))
  } catch {
    return undefined
  }
}

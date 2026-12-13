import { getOAuthAuthorizationUrl, type OAuthIntent, type OAuthProvider } from '../../../api/authFlows'
import { storeOAuthReturnPath } from '../redirect'

export async function startOAuth(provider: OAuthProvider, intent: OAuthIntent, returnTo?: string): Promise<void> {
  storeOAuthReturnPath(intent === 'login' ? returnTo : undefined)
  try {
    const authorization = await getOAuthAuthorizationUrl(provider, intent)
    window.location.assign(authorization.href)
  } catch (error) {
    storeOAuthReturnPath()
    throw error
  }
}

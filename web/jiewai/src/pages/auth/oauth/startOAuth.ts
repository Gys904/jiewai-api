import { getOAuthState, type OAuthProvider } from '../../../api/authFlows'
import type { SiteStatus } from '../../../types/api'

export async function startOAuth(provider: OAuthProvider, status: SiteStatus): Promise<void> {
  let authorization: URL
  if (provider === 'github') {
    if (!status.github_oauth || !status.github_client_id) throw new Error('站点尚未配置 GitHub 授权')
    authorization = new URL('https://github.com/login/oauth/authorize')
    authorization.searchParams.set('client_id', status.github_client_id)
    authorization.searchParams.set('scope', 'user:email')
  } else {
    if (!status.lark_client_id) throw new Error('站点尚未配置飞书授权')
    const redirectUri = `${status.server_address}/oauth/lark`
    let callback: URL | undefined
    try {
      callback = new URL(redirectUri)
    } catch {
      // 地址无效时，和回调站点不匹配一样提示检查配置。
    }
    if (callback?.origin !== window.location.origin || callback.pathname !== '/oauth/lark') {
      throw new Error('飞书回调地址与当前站点不一致，请从系统配置的站点地址发起授权')
    }
    authorization = new URL('https://open.feishu.cn/open-apis/authen/v1/index')
    authorization.searchParams.set('app_id', status.lark_client_id)
    authorization.searchParams.set('redirect_uri', redirectUri)
  }

  authorization.searchParams.set('state', await getOAuthState())
  window.location.assign(authorization.href)
}

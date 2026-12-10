function parseWebUrl(value: string | undefined, base?: string): URL | null {
  if (!value?.trim()) return null

  try {
    const url = new URL(value, base)
    const isWebUrl = url.protocol === 'http:' || url.protocol === 'https:'
    return isWebUrl && !url.username && !url.password ? url : null
  } catch {
    return null
  }
}

export function getTokenClientLinks(apiKey: string, origin: string, serverAddress?: string, chatLink?: string) {
  const server = parseWebUrl(serverAddress) ?? new URL(origin)
  server.search = ''
  server.hash = ''
  const address = server.href.replace(/\/+$/, '')

  const lobeChat = parseWebUrl(chatLink, origin)
  const nextChat = new URL(lobeChat?.href ?? 'https://app.nextchat.dev/')
  if (!nextChat.pathname.endsWith('/')) nextChat.pathname += '/'
  const nextSettings = new URLSearchParams({ settings: JSON.stringify({ key: apiKey, url: address }) })
  nextChat.hash = `/?${nextSettings}`

  if (lobeChat) {
    const baseURL = address.endsWith('/v1') ? address : `${address}/v1`
    lobeChat.searchParams.set('settings', JSON.stringify({ keyVaults: { openai: { apiKey, baseURL } } }))
  }

  const amaQuery = new URLSearchParams({ server: address, key: apiKey })
  const openCatQuery = new URLSearchParams({ domain: address, token: apiKey })

  return [
    { name: 'NextChat', url: nextChat.href },
    { name: 'AMA', url: `ama://set-api-key?${amaQuery}` },
    { name: 'OpenCat', url: `opencat://team/join?${openCatQuery}` },
    { name: 'LobeChat', url: lobeChat?.href ?? null },
  ]
}

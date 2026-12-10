export const OPENAI_CHANNEL = 1
const ANTHROPIC_CHANNEL = 14
const GEMINI_CHANNEL = 24
export const PROXY_CHANNEL = 43

export const CHANNEL_PROTOCOLS = [
  { id: 'openai', label: 'OpenAI', defaultType: OPENAI_CHANNEL },
  { id: 'anthropic', label: 'Anthropic Messages', defaultType: ANTHROPIC_CHANNEL },
  { id: 'gemini', label: 'Gemini 原生', defaultType: GEMINI_CHANNEL },
  { id: 'other', label: '其他协议', defaultType: null },
] as const

type ChannelProtocol = typeof CHANNEL_PROTOCOLS[number]['id']

const RESPONSES_TIP = '上游支持 Responses API 时，此渠道可转发 /v1/responses 请求。'

interface ProviderField {
  label: string
  placeholder?: string
  description?: string
  required?: boolean
}

interface ProviderConfigField extends ProviderField {
  name: 'api_version' | 'library_id' | 'plugin' | 'user_id'
  legacyOther?: boolean
  defaultValue?: string
}

interface ChannelProvider {
  id: number
  label: string
  protocol?: ChannelProtocol
  editOnly?: boolean
  baseUrl?: ProviderField | false
  config?: ProviderConfigField
  credentials?: 'aws' | 'vertex'
  keyHint?: string
  tip?: string
  balance?: 'usd' | 'cny' | 'cny-scaled' | 'quota'
}

// IDs mirror relay/channeltype/define.go. Providers with their own adapters appear under 其他协议.
const CHANNEL_PROVIDERS: ChannelProvider[] = [
  {
    id: OPENAI_CHANNEL,
    label: 'OpenAI',
    protocol: 'openai',
    baseUrl: {
      label: 'Base URL',
      placeholder: 'https://api.openai.com',
      description: '可填写服务根地址或以 /v1 结尾的 Base URL。留空使用 https://api.openai.com。',
    },
    tip: RESPONSES_TIP,
    balance: 'usd',
  },
  {
    id: 50,
    label: 'OpenAI 兼容',
    protocol: 'openai',
    editOnly: true,
    baseUrl: { label: 'Base URL', required: true, placeholder: 'https://api.example.com/v1', description: '填写上游 OpenAI SDK 使用的 Base URL，通常以 /v1 结尾。' },
    tip: RESPONSES_TIP,
  },
  {
    id: ANTHROPIC_CHANNEL,
    label: 'Anthropic',
    protocol: 'anthropic',
    baseUrl: {
      label: 'Base URL',
      placeholder: 'https://api.anthropic.com',
      description: '填写 /v1/messages 前的服务地址。留空使用 https://api.anthropic.com。',
    },
  },
  { id: 33, label: 'AWS Bedrock', credentials: 'aws', baseUrl: false },
  {
    id: 3,
    label: 'Azure OpenAI',
    protocol: 'openai',
    baseUrl: { label: 'Azure OpenAI Endpoint', required: true, placeholder: 'https://your-resource.openai.azure.com' },
    config: { name: 'api_version', label: '默认 API 版本', legacyOther: true, defaultValue: '2024-03-01-preview' },
    tip: '部署名称需与映射后的模型名称一致。聊天请求使用移除圆点后的部署名称。',
  },
  { id: 11, label: 'PaLM2' },
  {
    id: GEMINI_CHANNEL,
    label: 'Gemini',
    protocol: 'gemini',
    baseUrl: {
      label: 'Base URL',
      placeholder: 'https://generativelanguage.googleapis.com',
      description: '填写 API 版本路径前的服务地址。留空使用 https://generativelanguage.googleapis.com。',
    },
    config: { name: 'api_version', label: 'API 版本', legacyOther: true, placeholder: '如 v1beta', description: '留空时由服务端按模型选择 API 版本。' },
  },
  {
    id: 51,
    label: 'Gemini（OpenAI 兼容）',
    protocol: 'openai',
    baseUrl: {
      label: 'Base URL',
      placeholder: 'https://generativelanguage.googleapis.com/v1beta/openai/',
      description: '填写含 API 路径前缀的 Base URL（如 /v1beta/openai）。留空使用 Google 的默认地址。',
    },
  },
  { id: 28, label: 'Mistral AI', protocol: 'openai' },
  { id: 41, label: 'Novita', protocol: 'openai' },
  {
    id: 40,
    label: '火山引擎（豆包）',
    protocol: 'openai',
    tip: '将推理接入点 ID 添加为自定义模型，或将自定义模型别名映射到接入点 ID。',
  },
  { id: 15, label: '百度文心千帆', keyHint: 'APIKey|SecretKey', tip: '推理服务 V2 请选择「百度文心千帆 V2」。' },
  { id: 47, label: '百度文心千帆 V2', protocol: 'openai', tip: '使用百度推理服务 V2 的模型和 API Key。' },
  {
    id: 17,
    label: '阿里通义千问',
    config: { name: 'plugin', label: '插件参数', legacyOther: true, description: '对应上游请求的 X-DashScope-Plugin 请求头。' },
    tip: '百炼的 OpenAI 兼容接口请使用「阿里云百炼」。',
  },
  { id: 49, label: '阿里云百炼', protocol: 'openai' },
  {
    id: 18,
    label: '讯飞星火认知',
    keyHint: 'APPID|APISecret|APIKey',
    config: { name: 'api_version', label: '星火 API 版本', legacyOther: true, placeholder: '如 v2.1', description: '模型名称未指定版本时使用此配置。' },
    tip: '此类型使用 WebSocket。HTTP 接口请使用「讯飞星火认知 V2」。',
  },
  { id: 48, label: '讯飞星火认知 V2', protocol: 'openai', keyHint: 'HTTP 服务接口认证密钥' },
  { id: 16, label: '智谱 ChatGLM', keyHint: 'APIKey.SecretKey' },
  { id: 19, label: '360 智脑', protocol: 'openai' },
  { id: 25, label: 'Moonshot AI', protocol: 'openai' },
  { id: 23, label: '腾讯混元', keyHint: 'AppId|SecretId|SecretKey' },
  { id: 26, label: '百川大模型', protocol: 'openai' },
  { id: 27, label: 'MiniMax', protocol: 'openai' },
  { id: 29, label: 'Groq', protocol: 'openai' },
  { id: 30, label: 'Ollama', baseUrl: { label: '服务地址', placeholder: 'http://localhost:11434' } },
  { id: 31, label: '零一万物', protocol: 'openai' },
  { id: 32, label: '阶跃星辰', protocol: 'openai' },
  {
    id: 34,
    label: 'Coze',
    config: { name: 'user_id', label: 'User ID', required: true },
    tip: '模型使用 Bot ID，可带 bot- 前缀。',
  },
  { id: 35, label: 'Cohere' },
  { id: 36, label: 'DeepSeek', protocol: 'openai', balance: 'cny' },
  { id: 37, label: 'Cloudflare', config: { name: 'user_id', label: 'Account ID', required: true } },
  { id: 38, label: 'DeepL' },
  { id: 39, label: 'Together AI', protocol: 'openai' },
  { id: 42, label: 'Vertex AI', credentials: 'vertex' },
  {
    id: PROXY_CHANNEL,
    label: 'Proxy',
    baseUrl: { label: '上游地址', required: true, placeholder: 'https://api.example.com' },
    keyHint: '填写上游要求的 Authorization 值，例如 Bearer + 空格 + 密钥。',
  },
  { id: 44, label: 'SiliconFlow', protocol: 'openai', balance: 'cny' },
  { id: 45, label: 'xAI', protocol: 'openai' },
  { id: 46, label: 'Replicate' },
  {
    id: 8,
    label: '自定义渠道',
    protocol: 'openai',
    editOnly: true,
    baseUrl: { label: '代理地址', required: true, placeholder: 'https://api.example.com', description: '上游路径会附加原始请求路径，例如 /v1/chat/completions。' },
    tip: RESPONSES_TIP,
    balance: 'usd',
  },
  { id: 22, label: '知识库：FastGPT', protocol: 'openai', baseUrl: { label: '私有部署地址', placeholder: 'https://fastgpt.run/api/openapi' }, keyHint: 'APIKey-AppId' },
  { id: 21, label: '知识库：AI Proxy', config: { name: 'library_id', label: '知识库 ID', legacyOther: true } },
  { id: 20, label: 'OpenRouter', protocol: 'openai', balance: 'usd' },
  { id: 2, label: '代理：API2D', protocol: 'openai' },
  { id: 5, label: '代理：OpenAI-SB', protocol: 'openai', balance: 'cny-scaled' },
  { id: 7, label: '代理：OhMyGPT', protocol: 'openai' },
  { id: 10, label: '代理：AI Proxy', protocol: 'openai', balance: 'quota' },
  { id: 4, label: '代理：CloseAI', protocol: 'openai', balance: 'cny' },
  { id: 6, label: '代理：OpenAI Max', protocol: 'openai' },
  { id: 9, label: '代理：AI.LS', protocol: 'openai' },
  { id: 12, label: '代理：API2GPT', protocol: 'openai', balance: 'cny' },
  { id: 13, label: '代理：AIGC2D', protocol: 'openai', balance: 'quota' },
]

export function getProvider(id: number): ChannelProvider {
  return CHANNEL_PROVIDERS.find((option) => option.id === id) ?? { id, label: id === 0 ? '未知' : '类型 {{value}}' }
}

export function getProtocolProviders(protocol: ChannelProtocol, originalType?: number): ChannelProvider[] {
  const matchesProtocol = (provider: ChannelProvider) => (provider.protocol ?? 'other') === protocol
  const options = CHANNEL_PROVIDERS.filter((provider) => matchesProtocol(provider) && !provider.editOnly)
  if (originalType === undefined || options.some(({ id }) => id === originalType)) return options

  const original = getProvider(originalType)
  return matchesProtocol(original) ? [original, ...options] : options
}

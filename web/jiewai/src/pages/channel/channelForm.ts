import type { TFunction } from 'i18next'
import type { ChannelDetail, ChannelInput } from '../../api/channel'
import { getProvider, OPENAI_CHANNEL } from './providers'

export interface ChannelDraft {
  type: number | null
  name: string
  groups: string[]
  baseUrl: string
  providerValue: string
  priority: string
  weight: string
  key: string
  batch: boolean
  region: string
  projectId: string
  accessKey: string
  secretKey: string
  adc: string
}

export function splitChannelNames(value: string) {
  return [...new Set(value.split(',').filter(Boolean))]
}

export function parseChannelInteger(t: TFunction, value: string, label: string, unsigned = false) {
  const text = value.trim()
  const parsed = Number(text)
  if (!/^-?\d+$/.test(text) || !Number.isSafeInteger(parsed) || (unsigned && parsed < 0)) {
    throw new Error(unsigned
      ? t('{{value}}必须为非负整数，并在 JavaScript 安全整数范围内。', { value: label })
      : t('{{value}}必须为整数，并在 JavaScript 安全整数范围内。', { value: label }))
  }
  return parsed
}

function readObject(value: string): Record<string, unknown> {
  const result: unknown = JSON.parse(value)
  if (typeof result !== 'object' || result === null || Array.isArray(result)) throw new Error('Expected a JSON object')
  return result as Record<string, unknown>
}

export function readChannelConfig(value = '') {
  try {
    return { values: value.trim() && value.trim() !== 'null' ? readObject(value) : {}, invalid: false }
  } catch {
    return { values: {}, invalid: true }
  }
}

type ChannelConfig = ReturnType<typeof readChannelConfig>
type ChannelSettingsInput = Omit<ChannelInput, 'models' | 'model_mapping'>

const PROVIDER_CONFIG_FIELDS = new Set([
  'api_version', 'library_id', 'plugin', 'user_id', 'allow_fast',
  'region', 'ak', 'sk', 'vertex_ai_project_id', 'vertex_ai_adc',
])

function readConfigField(config: ChannelConfig['values'], field: string) {
  // Go 的 JSON 解码器也接受字段名大小写不同的旧配置。
  const key = Object.keys(config).findLast((name) => name.toLowerCase() === field)
  const value = key === undefined ? undefined : config[key]
  return typeof value === 'string' ? value : ''
}

function setConfigField(config: ChannelConfig['values'], field: string, value: string) {
  for (const key of Object.keys(config)) {
    if (key.toLowerCase() === field) delete config[key]
  }
  if (value) config[field] = value
}

export function createChannelDraft(original: ChannelDetail | undefined, config: ChannelConfig): ChannelDraft {
  const type = original?.type ?? OPENAI_CHANNEL
  const { credentials, config: field } = getProvider(type)
  const providerValue = field
    ? readConfigField(config.values, field.name) || (field.legacyOther ? original?.other : '') || ''
    : ''

  return {
    type,
    name: original?.name ?? '',
    groups: original ? splitChannelNames(original.group) : ['default'],
    baseUrl: original?.base_url ?? '',
    providerValue,
    priority: String(original?.priority ?? 0),
    weight: String(original?.weight ?? 0),
    region: credentials ? readConfigField(config.values, 'region') : '',
    projectId: credentials === 'vertex' ? readConfigField(config.values, 'vertex_ai_project_id') : '',
    key: '',
    batch: false,
    accessKey: '',
    secretKey: '',
    adc: '',
  }
}

function sameNames(first: string[], second: string[]) {
  return first.length === second.length && first.every((name, index) => name === second[index])
}

function isMasked(value: string) {
  return /^[*•●]{3,}$/.test(value) || /[*•●]{3,}/.test(value)
}

function usableCredential(value: string) {
  return value !== '' && !isMasked(value)
}

function readKey(t: TFunction, draft: ChannelDraft, batch: boolean) {
  const lines = draft.key.split(/\r\n?|\n/).map((line) => line.trim()).filter(Boolean)
  if (lines.length > 1 && !batch) throw new Error(t('请输入单个密钥。'))
  if (lines.some(isMasked)) throw new Error(t('请输入实际密钥。'))
  return lines.join('\n')
}

function normalizeBaseUrl(t: TFunction, value: string) {
  const normalized = value.trim().replace(/\/+$/, '')
  if (!normalized) return ''
  try {
    const url = new URL(normalized)
    if (/^https?:\/\//i.test(normalized) && (url.protocol === 'https:' || url.protocol === 'http:') && url.hostname) return normalized
  } catch {
    // 统一返回字段错误，避免把地址里的鉴权信息带进错误提示。
  }
  throw new Error(t('请输入以 http:// 或 https:// 开头的有效上游地址。'))
}

export function buildChannelSubmission(
  t: TFunction,
  draft: ChannelDraft,
  initial: ChannelDraft,
  storedConfig: ChannelConfig,
  original?: ChannelDetail,
): { input: ChannelSettingsInput & { id: number }; mode: 'edit' } | { input: ChannelSettingsInput & { key: string }; mode: 'add' } {
  if (draft.type === null) throw new Error(t('请选择服务商。'))
  const provider = getProvider(draft.type)
  const isNewType = !original || draft.type !== original.type
  const config = original ? { ...storedConfig.values } : {}
  let configChanged = isNewType
  const input: ChannelSettingsInput = {}
  let key = ''

  if (isNewType) {
    input.type = draft.type
    if (original?.other) input.other = ''
    // 切换类型时移除旧服务商的配置和凭据，保留其他自定义字段。
    for (const name of Object.keys(config)) {
      if (PROVIDER_CONFIG_FIELDS.has(name.toLowerCase())) delete config[name]
    }
  }
  if (!original || draft.name !== initial.name) {
    if (!draft.name.trim()) throw new Error(t('请输入渠道名称。'))
    input.name = draft.name.trim()
  }
  if (!original || !sameNames(draft.groups, initial.groups)) {
    if (draft.groups.length === 0) throw new Error(t('请至少选择一个分组。'))
    input.group = draft.groups.join(',')
    if (Array.from(input.group).length > 32) throw new Error(t('分组名称合计（含逗号）不能超过 32 个字符。'))
  }

  if (isNewType || draft.baseUrl !== initial.baseUrl) {
    input.base_url = provider.baseUrl === false ? '' : normalizeBaseUrl(t, draft.baseUrl)
    if (provider.baseUrl && provider.baseUrl.required && !input.base_url) {
      throw new Error(t('请输入{{value}}。', { value: t(provider.baseUrl.label) }))
    }
  }
  if (!original || draft.priority !== initial.priority) input.priority = parseChannelInteger(t, draft.priority, t('优先级'))
  if (!original || draft.weight !== initial.weight) input.weight = parseChannelInteger(t, draft.weight, t('权重'), true)

  const { config: field, credentials } = provider
  if (field && (isNewType || draft.providerValue !== initial.providerValue)) {
    const value = draft.providerValue.trim() || field.defaultValue || ''
    if (!value && field.required) throw new Error(t('请输入{{value}}。', { value: t(field.label) }))
    setConfigField(config, field.name, value)
    configChanged = true
    if (field.legacyOther && original?.other) input.other = ''
  }

  if (credentials === 'aws') {
    const replacingKey = isNewType || Boolean(draft.accessKey.trim() || draft.secretKey.trim())
    if (replacingKey || draft.region !== initial.region) {
      const region = draft.region.trim()
      const accessKey = draft.accessKey.trim() || readConfigField(config, 'ak')
      const secretKey = draft.secretKey.trim() || readConfigField(config, 'sk')
      if (!region || !usableCredential(accessKey) || !usableCredential(secretKey)) {
        throw new Error(t('请填写 AWS 区域、Access Key ID 和 Secret Access Key。'))
      }
      setConfigField(config, 'region', region)
      setConfigField(config, 'ak', accessKey)
      setConfigField(config, 'sk', secretKey)
      configChanged = true
      // POST 按换行拆 key，结构化渠道也需要一个非空的 key 才会创建记录。
      if (replacingKey) key = `${accessKey}|${secretKey}|${region}`
    }
  } else if (credentials === 'vertex') {
    const replacingKey = isNewType || Boolean(draft.adc.trim())
    if (replacingKey || draft.region !== initial.region || draft.projectId !== initial.projectId) {
      const region = draft.region.trim()
      const projectId = draft.projectId.trim()
      const rawAdc = draft.adc.trim() || readConfigField(config, 'vertex_ai_adc').trim()
      if (!region || !projectId || !usableCredential(rawAdc)) {
        throw new Error(t('请填写 Vertex AI 区域、项目 ID 和凭据 JSON。'))
      }
      let adc: string
      try {
        const parsed = readObject(rawAdc)
        if (typeof parsed.client_email !== 'string' || !parsed.client_email.trim()) throw new Error('Missing client_email')
        adc = JSON.stringify(parsed)
      } catch {
        throw new Error(t('Vertex AI 凭据须为包含 client_email 的 JSON 对象。'))
      }
      setConfigField(config, 'region', region)
      setConfigField(config, 'vertex_ai_project_id', projectId)
      setConfigField(config, 'vertex_ai_adc', replacingKey ? adc : rawAdc)
      configChanged = true
      if (replacingKey) key = `${region}|${projectId}|${adc}`
    }
  } else {
    key = readKey(t, draft, !original && draft.batch)
    if (isNewType && !key) throw new Error(t('请输入渠道密钥。'))
  }

  if (configChanged) input.config = JSON.stringify(config)
  if (!original) return { input: { ...input, key }, mode: 'add' }
  if (key) input.key = key
  return { input: { ...input, id: original.id }, mode: 'edit' }
}

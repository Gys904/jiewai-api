import { request } from './client'

export interface ManagedChannel {
  id: number
  name: string
  type: number
  status: number
}

export interface ManagedModelInput {
  name: string
  upstream: string
}

export type ModelModality = 'text' | 'image' | 'audio'
export type ReasoningEffort = 'none' | 'minimal' | 'low' | 'medium' | 'high' | 'xhigh' | 'max'

export interface ModelCapabilities {
  input_modalities: ModelModality[] | null
  output_modalities: ModelModality[] | null
  reasoning_efforts: ReasoningEffort[] | null
  translate_chat_reasoning?: boolean
}

export interface ManagedModel extends ManagedModelInput {
  channel_id: number
  enabled: boolean
  version: string
  priced: boolean
  supports_fast: boolean
  allow_fast: boolean
  system_prompt: string
  capabilities?: ModelCapabilities
  chat_reasoning_levels?: ReasoningEffort[]
}

export interface ModelGroup {
  id: number
  name: string
  version: number
  model_names: string[]
}

interface ModelManagement {
  channels: ManagedChannel[]
  models: ManagedModel[]
  groups: ModelGroup[]
}

export interface ManagedModelUpdate extends ManagedModelInput {
  original_name: string
  enabled: boolean
  expected_version: string
  allow_fast?: boolean
  system_prompt?: string
  capabilities?: ModelCapabilities | null
}

interface ModelTestResult {
  success: boolean
  message: string
  elapsed_ms: number
  model_name: string
}

type ModelGroupInput = Pick<ModelGroup, 'name' | 'model_names'>

const MODEL_PATH = '/api/admin/model'
const channelModelsPath = (channelId: number) => `${MODEL_PATH}/channels/${channelId}/models`
const modelGroupsPath = `${MODEL_PATH}/groups`

export const getModelManagement = (signal?: AbortSignal) =>
  request<ModelManagement>(`${MODEL_PATH}/`, { signal })

export const fetchManagedUpstreamModels = (channelId: number, signal?: AbortSignal) =>
  request<string[]>(`${MODEL_PATH}/channels/${channelId}/upstream`, { signal })

export const importManagedModels = (channelId: number, models: ManagedModelInput[]) =>
  request<void>(channelModelsPath(channelId), { method: 'POST', body: { models } })

export const updateManagedModel = (channelId: number, body: ManagedModelUpdate) =>
  request<void>(channelModelsPath(channelId), { method: 'PUT', body })

export const deleteManagedModel = (channelId: number, name: string, version: string) =>
  request<void>(channelModelsPath(channelId), { method: 'DELETE', body: { name, expected_version: version } })

export const testManagedModel = ({ channel_id, name }: Pick<ManagedModel, 'channel_id' | 'name'>) =>
  request<ModelTestResult>(`${MODEL_PATH}/channels/${channel_id}/test`, { method: 'POST', body: { name } })

export const createModelGroup = (body: ModelGroupInput) =>
  request<ModelGroup>(modelGroupsPath, { method: 'POST', body })

export const updateModelGroup = (id: number, body: ModelGroupInput & { expected_version: number }) =>
  request<ModelGroup>(`${modelGroupsPath}/${id}`, { method: 'PUT', body })

export const deleteModelGroup = (id: number, version: number) =>
  request<void>(`${modelGroupsPath}/${id}`, { method: 'DELETE', body: { expected_version: version } })

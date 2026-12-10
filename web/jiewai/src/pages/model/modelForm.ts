import type { TFunction } from 'i18next'
import type { ManagedModelInput } from '../../api/modelManagement'

const controlCharacter = /\p{Cc}/u
export const invalidPublicNameCharacters = /[,\p{Cc}]/u
const upstreamNameLimit = 255
const publicNameLimit = 191

export function readManagedModelInput(t: TFunction, upstreamId: string, alias: string, original?: ManagedModelInput): ManagedModelInput {
  const unchangedUpstream = upstreamId === original?.upstream
  const unchangedAlias = alias === original?.name
  const upstream = unchangedUpstream ? upstreamId : upstreamId.trim()
  const name = unchangedAlias ? alias : alias.trim() || upstream

  // An edit may leave either field at its exact legacy value.
  if (!unchangedUpstream) {
    if (!upstream || controlCharacter.test(upstreamId)) throw new Error(t('请输入单行上游模型名。'))
    if (Array.from(upstream).length > upstreamNameLimit) {
      throw new Error(t('上游模型名不能超过 {{value}} 个字符。', { value: upstreamNameLimit }))
    }
  }
  if (!unchangedAlias) {
    if (invalidPublicNameCharacters.test(alias) || invalidPublicNameCharacters.test(name)) {
      throw new Error(t('对外模型名不能包含逗号或控制字符。'))
    }
    if (Array.from(name).length > publicNameLimit) {
      throw new Error(t('对外模型名不能超过 {{value}} 个字符。', { value: publicNameLimit }))
    }
  }
  return { name, upstream }
}

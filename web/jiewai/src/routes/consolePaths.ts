import type { LogCategory } from '../api/options'

const ADMIN_PATH = '/admin'

export const TOPUP_PATH = '/topup'
export const ADMIN_REDEMPTION_PATH = `${ADMIN_PATH}${TOPUP_PATH}/redemption`
export const ADMIN_CHANNEL_PATH = `${ADMIN_PATH}/channel`
export const ADMIN_MODEL_PATH = `${ADMIN_PATH}/model`
export const ADMIN_USER_PATH = `${ADMIN_PATH}/user`

export const LOG_PATH = '/log'
export const USAGE_LOG_PATH = `${LOG_PATH}/usage`
export const QUOTA_LOG_PATH = `${LOG_PATH}/quota`
export const SECURITY_LOG_PATH = `${LOG_PATH}/security`
export const LEGACY_TEST_LOG_PATH = `${LOG_PATH}/test`

export const ADMIN_LOG_PATH = `${ADMIN_PATH}/log`
export const ADMIN_USAGE_LOG_PATH = `${ADMIN_LOG_PATH}/usage`
export const ADMIN_QUOTA_LOG_PATH = `${ADMIN_LOG_PATH}/quota`
export const ADMIN_TEST_LOG_PATH = `${ADMIN_LOG_PATH}/test`
export const ADMIN_AUDIT_PATH = `${ADMIN_LOG_PATH}/audit`

export const LOG_CATEGORY_LABELS: Record<LogCategory, string> = {
  call: '调用日志',
  quota: '余额明细',
  channel: '渠道检测与状态',
  security: '账号安全记录',
  operation: '管理操作记录',
}

export const ADMIN_SETTING_PATH = `${ADMIN_PATH}/setting`
export const SETTING_SECTIONS = [
  { id: 'site', label: '站点与内容' },
  { id: 'access', label: '登录与注册' },
  { id: 'integrations', label: '邮件与第三方登录' },
  { id: 'billing', label: '余额与计费' },
  { id: 'channels', label: '渠道与监控' },
  { id: 'logs', label: '日志与维护' },
] as const

export const DEFAULT_ADMIN_SETTING_PATH = `${ADMIN_SETTING_PATH}/${SETTING_SECTIONS[0].id}`
export type SettingSection = (typeof SETTING_SECTIONS)[number]['id']

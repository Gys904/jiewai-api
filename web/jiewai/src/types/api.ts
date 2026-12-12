/** 后端统一响应格式：HTTP 状态码基本恒为 200，成败看 success。 */
export interface ApiResponse<T = unknown> {
  success: boolean
  message: string
  data?: T
}

/** 登录接口只填充身份字段，GET /api/user/self 返回完整信息。 */
export interface User {
  id: number
  username: string
  display_name: string
  role: number
  status: number
  email?: string
  balance?: string
  spent_amount?: string
  request_count?: number
  group?: string
  aff_code?: string
  github_id?: string
  wechat_id?: string
  lark_id?: string
}

/** GET /api/status 的 data。 */
export interface SiteStatus {
  version: string
  update_repository?: string | null
  start_time: number
  system_name: string
  logo: string
  footer_html: string
  server_address: string
  top_up_link: string
  chat_link: string
  display_currency: string
  email_verification: boolean
  github_oauth: boolean
  github_client_id: string
  lark_client_id: string
  wechat_login: boolean
  wechat_qrcode: string
  turnstile_check: boolean
  turnstile_site_key: string
  oidc: boolean
  oidc_client_id: string
  oidc_well_known: string
  oidc_authorization_endpoint: string
  oidc_token_endpoint: string
  oidc_userinfo_endpoint: string
}

/** GET /api/user/dashboard 的一行：某天某个模型的用量，最近 7 天。 */
export interface DashboardRow {
  Day: string
  ModelName: string
  RequestCount: number
  amount: string
  PromptTokens: number
  CompletionTokens: number
}

/** 令牌状态：1 启用，2 禁用，3 过期，4 额度用尽。 */
export interface Token {
  id: number
  user_id: number
  key: string
  status: number
  name: string
  created_time: number
  accessed_time: number
  /** -1 表示永不过期，其余为 Unix 秒。 */
  expired_time: number
  remaining_amount: string
  unlimited_quota: boolean
  spent_amount: string
  models: string | null
  model_group_ids?: number[]
  subnet: string | null
}

export type LogProtocol = 'openai_chat' | 'openai_responses' | 'anthropic_messages' | 'gemini' | 'openai_other' | 'proxy'
export type LogOutcome = 'succeeded' | 'failed' | 'canceled' | 'incomplete'
export type QuotaLogEvent = 'redemption' | 'admin_topup' | 'admin_adjustment' | 'signup_bonus' | 'invitee_bonus' | 'inviter_bonus'
export type TestLogEvent = 'channel_test' | 'channel_disabled' | 'channel_enabled'
export type TestLogSource = 'manual' | 'scheduled' | 'automatic'

export interface LogAttempt {
  channel_id: number
  channel_name?: string
  channel_type?: number
  model_name?: string
  outcome: LogOutcome
  http_status?: number
  error_code?: string
  error_message?: string
  elapsed_time: number
  reserved_amount?: string
  refunded_amount?: string
  refund_failed?: boolean
}

export interface LogBillingPrices {
  input_price?: number
  output_price?: number
  request_price?: number
  unit_price?: number
  unit?: 'image' | 'million_characters' | 'request'
  cache_read_price?: number
  cache_write_price?: number
  cache_long_write_price?: number
  group_ratio?: number
  model_ratio?: number
  completion_ratio?: number
  version?: string
  currency?: string
}

type LogUsageSource = 'upstream' | 'estimated'

export interface LogBillingContext {
  input_tokens: number
  source: LogUsageSource
  /** 包含下限，0 表示基础档。 */
  min_input_tokens: number
  /** 不含上限，缺省表示无上限。 */
  max_input_tokens?: number
}

export interface LogBilling {
  status: 'settled' | 'refunded' | 'failed' | 'none'
  mode?: 'tokens' | 'request' | 'ratio' | 'images' | 'characters'
  usage_source?: LogUsageSource
  quantity?: number
  input_tokens: number
  output_tokens: number
  cache_read_tokens?: number
  cache_write_tokens?: number
  cache_long_write_tokens?: number
  cache_long_write_ttl?: string
  outbound_tier?: string
  upstream_tier?: string
  billed_tier?: string
  reserved_amount: string
  additional_amount: string
  refunded_amount: string
  settled_amount: string
  context?: LogBillingContext
  prices?: LogBillingPrices
  note?: string
}

/** 1–5 分别表示充值、消费、管理、系统和测试，6 表示未记为消费的调用。 */
export interface LogEntry {
  /** 个人日志查询不选择 id，序列化时可返回 0。 */
  id?: number
  user_id: number
  created_at: number
  type: number
  content: string
  username: string
  token_name: string
  model_name: string
  amount: string
  prompt_tokens: number
  completion_tokens: number
  channel: number
  request_id: string
  elapsed_time: number
  is_stream: boolean
  system_prompt_reset: boolean
  requested_model?: string
  protocol?: LogProtocol
  endpoint?: string
  outcome?: LogOutcome
  http_status?: number
  error_code?: string
  error_message?: string
  group?: string
  source?: TestLogSource
  event?: QuotaLogEvent | TestLogEvent
  actor_id?: number
  reference?: string
  amount_before?: string
  amount_after?: string
  attempts?: LogAttempt[]
  billing?: LogBilling
}

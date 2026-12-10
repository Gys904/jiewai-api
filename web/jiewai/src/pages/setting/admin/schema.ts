import type { SettingSection } from '../../../routes/consolePaths'

type FieldKind = 'switch' | 'secret' | 'integer' | 'decimal' | 'amount' | 'token-count' | 'url' | 'domains' | 'content' | 'currency' | 'billing-scope'

interface OptionField {
  key: string
  label: string
  kind?: FieldKind
  description?: string
  placeholder?: string
  defaultValue?: string
  trimTrailingSlash?: boolean
  refreshStatus?: boolean
  minimum?: number
  maximum?: number
  prerequisite?: string
  wide?: boolean
}

export interface OptionGroup {
  title?: string
  columns?: 2 | 3
  fields: readonly OptionField[]
}

export interface OptionCard {
  id: string
  title: string
  description?: string
  link?: { label: string; href: string }
  callbackPath?: string
  fullWidth?: boolean
  splitGroups?: boolean
  groups: readonly OptionGroup[]
  saveLabel?: string
}

export const currencies = [
  { id: 'CNY', label: '元（￥）' },
  { id: 'USD', label: 'USD（$）' },
  { id: 'CUSTOM', label: '其它' },
] as const
export const customCurrencyPrefix = 'CUSTOM:'
export const billingScopes = [
  { id: 'true', label: '当前 API 密钥' },
  { id: 'false', label: '整个账号' },
] as const

export const adminSections: Record<SettingSection, readonly OptionCard[]> = {
  site: [
    {
      id: 'server', title: '站点入口',
      groups: [
        {
          fields: [
            { key: 'ServerAddress', label: '外部访问地址', kind: 'url', placeholder: 'https://yourdomain.com', trimTrailingSlash: true, refreshStatus: true },
            { key: 'ChatLink', label: '聊天页面链接', kind: 'url', refreshStatus: true },
          ],
        },
      ],
    },
    {
      id: 'site', title: '站点外观', saveLabel: '保存站点外观',
      groups: [
        {
          columns: 2,
          fields: [
            { key: 'SystemName', label: '系统名称', refreshStatus: true },
            { key: 'Logo', label: 'Logo 图片地址', kind: 'url', refreshStatus: true },
          ],
        },
      ],
    },
    {
      id: 'notice', title: '站点公告', saveLabel: '保存公告',
      fullWidth: true,
      groups: [
        {
          fields: [
            { key: 'Notice', label: '公告内容', kind: 'content', description: '支持 Markdown 和 HTML。留空可移除公告。' },
          ],
        },
      ],
    },
    {
      id: 'pages', title: '页面内容', saveLabel: '保存页面内容',
      fullWidth: true,
      groups: [
        {
          columns: 2,
          fields: [
            { key: 'HomePageContent', label: '首页内容', kind: 'content', description: '支持 Markdown 和 HTML，或填写一个 HTTPS 链接来嵌入页面。留空恢复默认首页。' },
            { key: 'About', label: '关于页面', kind: 'content', description: '支持 Markdown 和 HTML，或填写一个 HTTPS 链接来嵌入页面。' },
            { key: 'Footer', label: '页脚', kind: 'content', description: '支持 HTML。留空恢复默认页脚。', refreshStatus: true, wide: true },
          ],
        },
      ],
    },
  ],
  access: [
    {
      id: 'login', title: '账号规则',
      fullWidth: true,
      splitGroups: true,
      groups: [
        {
          title: '新用户注册',
          fields: [
            { key: 'RegisterEnabled', label: '允许新用户注册', kind: 'switch', description: '关闭后，所有注册方式均停用。' },
            { key: 'PasswordRegisterEnabled', label: '允许使用密码注册', kind: 'switch' },
            { key: 'EmailVerificationEnabled', label: '密码注册时验证邮箱', kind: 'switch', refreshStatus: true },
          ],
        },
        {
          title: '登录方式',
          fields: [
            { key: 'PasswordLoginEnabled', label: '允许密码登录', kind: 'switch' },
          ],
        },
      ],
    },
    {
      id: 'email-domains', title: '邮箱域名白名单', saveLabel: '保存白名单',
      groups: [
        {
          fields: [
            { key: 'EmailDomainRestrictionEnabled', label: '启用邮箱域名白名单', kind: 'switch', prerequisite: 'EmailDomainWhitelist' },
            {
              key: 'EmailDomainWhitelist', label: '允许的邮箱域名', kind: 'domains',
              description: '每行填写一个域名，也可用逗号分隔。', placeholder: 'example.com',
            },
          ],
        },
      ],
    },
    {
      id: 'turnstile', title: 'Cloudflare Turnstile', saveLabel: '保存 Turnstile 设置',
      link: { label: '管理 Turnstile 站点', href: 'https://dash.cloudflare.com/' },
      groups: [
        {
          columns: 2,
          fields: [
            { key: 'TurnstileCheckEnabled', label: '启用 Turnstile 人机校验', kind: 'switch', prerequisite: 'TurnstileSiteKey', refreshStatus: true, wide: true },
            { key: 'TurnstileSiteKey', label: 'Turnstile Site Key', refreshStatus: true },
            { key: 'TurnstileSecretKey', label: 'Turnstile Secret Key', kind: 'secret' },
          ],
        },
      ],
    },
  ],
  integrations: [
    {
      id: 'smtp', title: 'SMTP 邮件', description: '用于发送验证码及余额通知。', saveLabel: '保存 SMTP 设置',
      fullWidth: true,
      splitGroups: true,
      groups: [
        {
          title: '服务器连接',
          columns: 2,
          fields: [
            { key: 'SMTPServer', label: 'SMTP 服务器地址', placeholder: 'smtp.example.com' },
            { key: 'SMTPPort', label: 'SMTP 端口', kind: 'integer', minimum: 1, maximum: 65535, placeholder: '587' },
          ],
        },
        {
          title: '发件账户',
          columns: 2,
          fields: [
            { key: 'SMTPAccount', label: 'SMTP 账户' },
            { key: 'SMTPFrom', label: 'SMTP 发送者邮箱', description: '留空使用 SMTP 账户。' },
            { key: 'SMTPToken', label: 'SMTP 访问凭证', kind: 'secret', wide: true },
          ],
        },
      ],
    },
    {
      id: 'github', title: 'GitHub OAuth', saveLabel: '保存 GitHub OAuth 设置', callbackPath: '/oauth/github',
      link: { label: '管理 GitHub OAuth 应用', href: 'https://github.com/settings/developers' },
      groups: [
        {
          columns: 2,
          fields: [
            { key: 'GitHubOAuthEnabled', label: '允许使用 GitHub 登录和注册', kind: 'switch', prerequisite: 'GitHubClientId', refreshStatus: true, wide: true },
            { key: 'GitHubClientId', label: 'GitHub Client ID', refreshStatus: true },
            { key: 'GitHubClientSecret', label: 'GitHub Client Secret', kind: 'secret' },
          ],
        },
      ],
    },
    {
      id: 'lark', title: '飞书授权登录', saveLabel: '保存飞书 OAuth 设置', callbackPath: '/oauth/lark',
      link: { label: '管理飞书应用', href: 'https://open.feishu.cn/app' },
      groups: [
        {
          columns: 2,
          fields: [
            { key: 'LarkClientId', label: '飞书 App ID', refreshStatus: true },
            { key: 'LarkClientSecret', label: '飞书 App Secret', kind: 'secret' },
          ],
        },
      ],
    },
    {
      id: 'wechat', title: 'WeChat Server', saveLabel: '保存 WeChat Server 设置',
      link: { label: '了解 WeChat Server', href: 'https://github.com/songquanpeng/wechat-server' },
      fullWidth: true,
      splitGroups: true,
      groups: [
        {
          title: '服务器连接',
          fields: [
            { key: 'WeChatServerAddress', label: 'WeChat Server 地址', kind: 'url', placeholder: 'https://yourdomain.com', trimTrailingSlash: true },
            { key: 'WeChatServerToken', label: 'WeChat Server 访问凭证', kind: 'secret' },
          ],
        },
        {
          title: '登录与公众号',
          fields: [
            { key: 'WeChatAuthEnabled', label: '允许使用微信登录和注册', kind: 'switch', prerequisite: 'WeChatServerAddress', refreshStatus: true },
            { key: 'WeChatAccountQRCodeImageURL', label: '微信公众号二维码图片链接', kind: 'url', refreshStatus: true },
          ],
        },
      ],
    },
  ],
  billing: [
    {
      id: 'balance', title: '余额设置', saveLabel: '保存余额设置',
      fullWidth: true,
      splitGroups: true,
      groups: [
        {
          title: '余额与提醒',
          columns: 3,
          fields: [
            { key: 'SignupBonus', label: '新用户注册奖励', kind: 'amount', defaultValue: '0' },
            { key: 'ReservationTokenBuffer', label: '预扣 Token 缓冲量', kind: 'token-count', defaultValue: '500', description: '估算按 Token 计费的预扣金额时使用。请求结束后按实际用量结算。' },
            { key: 'LowBalanceThreshold', label: '低余额提醒阈值', kind: 'amount', defaultValue: '0.002', description: '低于此余额时向用户发送邮件提醒。' },
          ],
        },
        {
          title: '邀请奖励',
          columns: 2,
          fields: [
            { key: 'InviterBonus', label: '邀请人奖励', kind: 'amount', defaultValue: '0' },
            { key: 'InviteeBonus', label: '受邀用户奖励', kind: 'amount', defaultValue: '0' },
          ],
        },
      ],
    },
    {
      id: 'billing', title: '计费与充值',
      fullWidth: true,
      groups: [
        {
          columns: 2,
          fields: [
            { key: 'DisplayCurrency', label: '货币显示单位', kind: 'currency', description: '切换单位时，显示的金额数值保持不变。', refreshStatus: true },
            { key: 'TopUpLink', label: '充值链接', kind: 'url', refreshStatus: true },
          ],
        },
        {
          title: '高级设置',
          columns: 2,
          fields: [
            { key: 'ApproximateTokenEnabled', label: '使用近似方法估算 Token 数', kind: 'switch', description: '按文本字节数估算。关闭后使用本地分词器计数。' },
            { key: 'DisplayTokenStatEnabled', label: '客户端账单范围', kind: 'billing-scope' },
          ],
        },
      ],
    },
  ],
  channels: [
    {
      id: 'monitor', title: '渠道检测与重试', saveLabel: '保存监控设置',
      fullWidth: true,
      splitGroups: true,
      groups: [
        {
          title: '渠道测试与自动化',
          fields: [
            { key: 'AutomaticDisableChannelEnabled', label: '测试失败时自动禁用渠道', kind: 'switch' },
            { key: 'AutomaticEnableChannelEnabled', label: '测试成功时自动启用渠道', kind: 'switch' },
            { key: 'ChannelDisableThreshold', label: '最长响应时间（秒）', kind: 'decimal', description: '全部渠道测试时，用于判断哪些渠道响应超时。' },
          ],
        },
        {
          title: '请求重试',
          fields: [
            { key: 'RetryTimes', label: '失败重试次数', kind: 'integer' },
          ],
        },
      ],
    },
  ],
  logs: [
    {
      id: 'logging', title: '日志设置',
      groups: [
        {
          fields: [{
            key: 'LogConsumeEnabled', label: '记录调用日志', kind: 'switch',
            description: '启用时保存调用结果、用量、计费及失败尝试。其他类别独立记录。',
          }],
        },
      ],
    },
  ],
}

export type { OptionField }

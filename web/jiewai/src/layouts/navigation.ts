import { Boxes, KeyRound, LayoutDashboard, MessageCircle, Network, ScrollText, Settings, UserRound, Users, Wallet, type LucideIcon } from 'lucide-react'
import { ROLE_ADMIN, ROLE_ROOT } from '../constants/roles'
import { PERSONAL_SETTINGS } from '../pages/auth/redirect'
import {
  ADMIN_AUDIT_PATH, ADMIN_CHANNEL_PATH, ADMIN_MODEL_PATH, ADMIN_QUOTA_LOG_PATH, ADMIN_SETTING_PATH,
  ADMIN_TEST_LOG_PATH, ADMIN_USAGE_LOG_PATH, ADMIN_USER_PATH, LOG_CATEGORY_LABELS, QUOTA_LOG_PATH, SECURITY_LOG_PATH,
  SETTING_SECTIONS, TOPUP_PATH, USAGE_LOG_PATH,
} from '../routes/consolePaths'

interface NavItem {
  to: string
  label: string
  icon: LucideIcon
  minRole?: number
  children?: { to: string; label: string }[]
}

export const NAV: NavItem[] = [
  { to: '/dashboard', label: '仪表盘', icon: LayoutDashboard },
  { to: '/chat', label: '聊天', icon: MessageCircle },
  { to: '/models', label: '模型广场', icon: Boxes },
  { to: '/token', label: 'API密钥', icon: KeyRound },
  { to: TOPUP_PATH, label: '充值中心', icon: Wallet },
  { to: USAGE_LOG_PATH, label: '调用日志', icon: ScrollText },
  { to: QUOTA_LOG_PATH, label: LOG_CATEGORY_LABELS.quota, icon: Wallet },
  { to: SECURITY_LOG_PATH, label: '账号安全记录', icon: KeyRound },
  { to: PERSONAL_SETTINGS, label: '个人资料', icon: UserRound },
  { to: ADMIN_CHANNEL_PATH, label: '渠道管理', icon: Network, minRole: ROLE_ADMIN },
  { to: ADMIN_MODEL_PATH, label: '模型管理', icon: Boxes, minRole: ROLE_ADMIN },
  { to: ADMIN_USER_PATH, label: '用户管理', icon: Users, minRole: ROLE_ADMIN },
  { to: ADMIN_USAGE_LOG_PATH, label: '调用日志', icon: ScrollText, minRole: ROLE_ADMIN },
  { to: ADMIN_QUOTA_LOG_PATH, label: LOG_CATEGORY_LABELS.quota, icon: Wallet, minRole: ROLE_ADMIN },
  { to: ADMIN_TEST_LOG_PATH, label: '渠道测试', icon: Network, minRole: ROLE_ADMIN },
  { to: ADMIN_AUDIT_PATH, label: '管理审计', icon: ScrollText, minRole: ROLE_ADMIN },
  {
    to: ADMIN_SETTING_PATH, label: '系统设置', icon: Settings, minRole: ROLE_ROOT,
    children: SETTING_SECTIONS.map(({ id, label }) => ({ to: `${ADMIN_SETTING_PATH}/${id}`, label })),
  },
]

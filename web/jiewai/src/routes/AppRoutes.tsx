import { lazy, Suspense, useEffect, useRef } from 'react'
import { matchPath, Navigate, Outlet, Route, Routes, useLocation, useNavigationType } from 'react-router'
import { ROLE_ADMIN, ROLE_ROOT } from '../constants/roles'
import { useAuth } from '../contexts/auth'
import { AppLayout } from '../layouts/AppLayout'
import { PublicLayout } from '../layouts/PublicLayout'
import { AboutPage } from '../pages/about'
import { LoginPage } from '../pages/auth/login'
import { GitHubOAuthPage, LarkOAuthPage } from '../pages/auth/oauth'
import { DEFAULT_LANDING, PERSONAL_SETTINGS } from '../pages/auth/redirect'
import { RegisterPage } from '../pages/auth/register'
import { PasswordResetConfirmPage, PasswordResetPage } from '../pages/auth/reset'
import { ChatPage } from '../pages/chat'
import { HomePage } from '../pages/home'
import { NotFoundPage } from '../pages/not-found'
import {
  ADMIN_AUDIT_PATH, ADMIN_CHANNEL_PATH, ADMIN_MODEL_PATH, ADMIN_QUOTA_LOG_PATH, ADMIN_REDEMPTION_PATH,
  ADMIN_SETTING_PATH, ADMIN_TEST_LOG_PATH, ADMIN_USAGE_LOG_PATH, ADMIN_USER_PATH, DEFAULT_ADMIN_SETTING_PATH,
  LEGACY_TEST_LOG_PATH, LOG_PATH, QUOTA_LOG_PATH, SECURITY_LOG_PATH, TOPUP_PATH, USAGE_LOG_PATH,
} from './consolePaths'
import { RequireAuth } from './RequireAuth'

const ChannelPage = lazy(() => import('../pages/channel').then(({ ChannelPage }) => ({ default: ChannelPage })))
const ChannelDrawer = lazy(() => import('../pages/channel').then(({ ChannelDrawer }) => ({ default: ChannelDrawer })))
const DashboardPage = lazy(() => import('../pages/dashboard').then(({ DashboardPage }) => ({ default: DashboardPage })))
const AuditPage = lazy(() => import('../pages/log/AuditPage').then(({ AuditPage }) => ({ default: AuditPage })))
const LogPage = lazy(() => import('../pages/log').then(({ LogPage }) => ({ default: LogPage })))
const ModelManagementPage = lazy(() => import('../pages/model').then(({ ModelManagementPage }) => ({ default: ModelManagementPage })))
const ProfilePage = lazy(() => import('../pages/setting/PersonalSettings').then(({ PersonalSettings }) => ({ default: PersonalSettings })))
const RedemptionPage = lazy(() => import('../pages/redemption').then(({ RedemptionPage }) => ({ default: RedemptionPage })))
const RedemptionDialog = lazy(() => import('../pages/redemption').then(({ RedemptionDialog }) => ({ default: RedemptionDialog })))
const SettingPage = lazy(() => import('../pages/setting').then(({ SettingPage }) => ({ default: SettingPage })))
const TokenPage = lazy(() => import('../pages/token').then(({ TokenPage }) => ({ default: TokenPage })))
const TokenDialog = lazy(() => import('../pages/token/TokenDialog').then(({ TokenDialog }) => ({ default: TokenDialog })))
const TopUpLayout = lazy(() => import('../pages/topup').then(({ TopUpLayout }) => ({ default: TopUpLayout })))
const TopUpPage = lazy(() => import('../pages/topup').then(({ TopUpPage }) => ({ default: TopUpPage })))
const UserPage = lazy(() => import('../pages/user').then(({ UserPage }) => ({ default: UserPage })))
const UserDialog = lazy(() => import('../pages/user/UserForm').then(({ UserDialog }) => ({ default: UserDialog })))

function LegacySettingsRedirect() {
  const { user } = useAuth()
  const { search, hash, state } = useLocation()
  const params = new URLSearchParams(search)
  const tab = params.get('tab')
  params.delete('tab')

  let pathname = PERSONAL_SETTINGS
  if (tab !== 'personal' && (user?.role ?? 0) >= ROLE_ROOT) {
    if (tab === 'operation') pathname = `${ADMIN_SETTING_PATH}/billing`
    else if (tab === 'system') pathname = `${ADMIN_SETTING_PATH}/access`
    else pathname = DEFAULT_ADMIN_SETTING_PATH
  }

  return <Navigate to={{ pathname, search: params.size ? `?${params}` : '', hash }} state={state} replace />
}

function RedirectWithLocation({ to }: { to: string }) {
  const { search, hash, state } = useLocation()
  return <Navigate to={{ pathname: to, search, hash }} state={state} replace />
}

const legacyAdminRoutes = [
  ['/channel', ADMIN_CHANNEL_PATH],
  ['/model', ADMIN_MODEL_PATH],
  ['/user', ADMIN_USER_PATH],
  ['/setting', ADMIN_SETTING_PATH],
  [`${TOPUP_PATH}/redemption`, ADMIN_REDEMPTION_PATH],
  ['/redemption', ADMIN_REDEMPTION_PATH],
] as const

function LegacyAdminRedirect({ from, to }: { from: string; to: string }) {
  const { pathname } = useLocation()
  return <RedirectWithLocation to={`${to}${pathname.slice(from.length)}`} />
}

export function AppRoutes() {
  const { pathname } = useLocation()
  const navigationType = useNavigationType()
  const { user, profile, profileError, refresh } = useAuth()
  const previousPath = useRef(pathname)
  const userId = user?.id
  const hasProfile = profile !== null

  useEffect(() => {
    const entered = previousPath.current !== pathname && navigationType !== 'REPLACE'
    previousPath.current = pathname
    const accountPage = [DEFAULT_LANDING, TOPUP_PATH, PERSONAL_SETTINGS].some((path) => matchPath(path, pathname))
    if (userId === undefined || !accountPage) return
    // 首次直达复用会话初始化结果。站内重新进入时读取最新额度和资料。
    if (entered || (!hasProfile && !profileError)) void refresh()
  }, [pathname, navigationType, userId, hasProfile, profileError, refresh])

  return (
    <Suspense fallback={null}>
      <Routes>
        <Route element={<PublicLayout />}>
          <Route index element={<HomePage />} />
          <Route path='about' element={<AboutPage />} />
          <Route path='chat' element={<ChatPage />} />
        </Route>
        <Route element={<RequireAuth><AppLayout /></RequireAuth>}>
          <Route path='dashboard' element={<DashboardPage />} />
          <Route path='token' element={<TokenPage />}>
            <Route path='add' element={<TokenDialog />} />
            <Route path='edit/:id' element={<TokenDialog />} />
          </Route>
          <Route element={<TopUpLayout />}>
            <Route path={TOPUP_PATH} element={<TopUpPage />} />
            <Route element={<RequireAuth minRole={ROLE_ADMIN}><Outlet /></RequireAuth>}>
              <Route path={ADMIN_REDEMPTION_PATH} element={<RedemptionPage />}>
                <Route path='add' element={<RedemptionDialog />} />
                <Route path='edit/:id' element={<RedemptionDialog />} />
              </Route>
            </Route>
          </Route>
          <Route path={LOG_PATH} element={<RedirectWithLocation to={USAGE_LOG_PATH} />} />
          <Route path={USAGE_LOG_PATH} element={<LogPage kind='usage' scope='self' />} />
          <Route path={QUOTA_LOG_PATH} element={<LogPage kind='quota' scope='self' />} />
          <Route path={SECURITY_LOG_PATH} element={<AuditPage scope='self' />} />
          <Route path={LEGACY_TEST_LOG_PATH} element={<RedirectWithLocation to={ADMIN_TEST_LOG_PATH} />} />
          <Route path={PERSONAL_SETTINGS} element={<ProfilePage />} />
          <Route path='user/edit' element={<RedirectWithLocation to={PERSONAL_SETTINGS} />} />
          <Route path='setting' element={<LegacySettingsRedirect />} />
          {legacyAdminRoutes.map(([from, to]) => (
            <Route key={from} path={`${from}/*`} element={<LegacyAdminRedirect from={from} to={to} />} />
          ))}
          <Route element={<RequireAuth minRole={ROLE_ROOT}><Outlet /></RequireAuth>}>
            <Route path={ADMIN_SETTING_PATH} element={<RedirectWithLocation to={DEFAULT_ADMIN_SETTING_PATH} />} />
            <Route path={`${ADMIN_SETTING_PATH}/:section`} element={<SettingPage />} />
          </Route>
          <Route element={<RequireAuth minRole={ROLE_ADMIN}><Outlet /></RequireAuth>}>
            <Route path={ADMIN_MODEL_PATH} element={<ModelManagementPage />} />
            <Route path={ADMIN_USAGE_LOG_PATH} element={<LogPage kind='usage' scope='admin' />} />
            <Route path={ADMIN_QUOTA_LOG_PATH} element={<LogPage kind='quota' scope='admin' />} />
            <Route path={ADMIN_TEST_LOG_PATH} element={<LogPage kind='test' scope='admin' />} />
            <Route path={ADMIN_AUDIT_PATH} element={<AuditPage scope='admin' />} />
            <Route path={ADMIN_CHANNEL_PATH} element={<ChannelPage />}>
              <Route path='add' element={<ChannelDrawer />} />
              <Route path='edit/:id' element={<ChannelDrawer />} />
            </Route>
            <Route path={ADMIN_USER_PATH} element={<UserPage />}>
              <Route path='add' element={<UserDialog />} />
              <Route path='edit/:id' element={<UserDialog />} />
            </Route>
          </Route>
        </Route>
        <Route path='login' element={<LoginPage />} />
        <Route path='register' element={<RegisterPage />} />
        <Route path='reset' element={<PasswordResetPage />} />
        <Route path='user/reset' element={<PasswordResetConfirmPage />} />
        <Route path='oauth/github' element={<GitHubOAuthPage />} />
        <Route path='oauth/lark' element={<LarkOAuthPage />} />
        <Route path='*' element={<NotFoundPage />} />
      </Routes>
    </Suspense>
  )
}

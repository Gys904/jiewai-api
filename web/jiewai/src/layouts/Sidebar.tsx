import { Fragment, useState } from 'react'
import { matchPath, NavLink, useLocation } from 'react-router'
import { Avatar, Disclosure } from '@heroui/react'
import { CircleHelp, House, LogOut } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { PendingButton } from '../components/common/PendingButton'
import { roleLabel } from '../constants/roles'
import { useAuth } from '../contexts/auth'
import { useStatus } from '../contexts/status'
import { getWebUrl } from '../lib/webUrl'
import { NAV } from './navigation'

const ROW = 'flex h-9 w-full shrink-0 items-center justify-start gap-3 rounded-2xl px-2 py-1.5 text-start text-sm font-medium'
const ITEM = `${ROW} transition-colors`
const ICON = 'flex size-5 shrink-0 items-center justify-center'
const LABEL = 'min-w-0 truncate'
const IDLE = 'text-foreground hover:bg-default/60'
const ACTIVE = 'bg-default text-foreground'

export function SidebarContents({ onNavigate }: { onNavigate?: () => void }) {
  const { t } = useTranslation()
  const { pathname } = useLocation()
  const { user, logout } = useAuth()
  const { status } = useStatus()
  const [signingOut, setSigningOut] = useState(false)
  const [expansion, setExpansion] = useState<Record<string, { pathname: string; open: boolean }>>({})
  const name = user?.display_name || user?.username || ''
  const role = user?.role ?? 0
  const items = NAV.filter(({ minRole, chat }) => role >= (minRole ?? 0) && (!chat || getWebUrl(status?.chat_link)))
  const firstManagementPath = items.find(({ minRole }) => minRole !== undefined)?.to

  return (
    <>
      <div className='px-4 pt-4 pb-1'>
        <div className='flex items-center gap-3 px-1 py-1'>
          <Avatar className='size-9 shrink-0'><Avatar.Fallback>{name.slice(0, 1).toUpperCase()}</Avatar.Fallback></Avatar>
          <div className='flex min-w-0 flex-col'>
            <span className='truncate text-sm leading-tight font-medium'>{name}</span>
            <span className='truncate text-xs leading-tight font-medium text-muted'>{t(roleLabel(role))}</span>
          </div>
        </div>
      </div>
      <nav aria-label={t('控制台导航')} className='flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto px-3 py-1'>
        {items.map(({ to, label, icon: Icon, children }) => {
          const content = (
            <>
              <span className={ICON}><Icon aria-hidden className='size-4' /></span>
              <span className={LABEL}>{t(label)}</span>
            </>
          )
          const active = Boolean(matchPath({ path: to, end: false }, pathname))
          return (
            <Fragment key={to}>
              {to === firstManagementPath && (
                <p className='mt-3 mb-1 px-2 text-xs font-medium text-muted'>{t('系统管理')}</p>
              )}
              {children ? (
                <Disclosure
                  className='shrink-0'
                  isExpanded={expansion[to]?.pathname === pathname ? expansion[to].open : active}
                  onExpandedChange={(open) => setExpansion((current) => ({ ...current, [to]: { pathname, open } }))}
                >
                  <Disclosure.Heading>
                    <Disclosure.Trigger className={`${ITEM} ${active ? ACTIVE : IDLE}`}>
                      {content}
                      <Disclosure.Indicator className='ms-auto shrink-0 text-muted' />
                    </Disclosure.Trigger>
                  </Disclosure.Heading>
                  <Disclosure.Content>
                    <div className='ms-4.5 mt-0.5 flex flex-col gap-0.5 border-s border-separator ps-6'>
                      {children.map((child) => (
                        <NavLink key={child.to} to={child.to} onClick={onNavigate} className={({ isActive }) => `${ITEM} ${isActive ? ACTIVE : IDLE}`}>
                          <span className={LABEL}>{t(child.label)}</span>
                        </NavLink>
                      ))}
                    </div>
                  </Disclosure.Content>
                </Disclosure>
              ) : (
                <NavLink to={to} onClick={onNavigate} className={({ isActive }) => `${ITEM} ${isActive ? ACTIVE : IDLE}`}>
                  {content}
                </NavLink>
              )}
            </Fragment>
          )
        })}
      </nav>
      <div className='flex flex-col gap-0.5 px-3 pt-2 pb-4'>
        <NavLink to='/' onClick={onNavigate} className={`${ITEM} ${IDLE}`}>
          <span className={ICON}><House aria-hidden className='size-4' /></span>
          <span className={LABEL}>{t('站点首页')}</span>
        </NavLink>
        <NavLink to='/about' onClick={onNavigate} className={`${ITEM} ${IDLE}`}>
          <span className={ICON}><CircleHelp aria-hidden className='size-4' /></span>
          <span className={LABEL}>{t('关于')}</span>
        </NavLink>
        <PendingButton
          variant='ghost'
          className={ROW}
          isPending={signingOut}
          icon={<span className={ICON}><LogOut aria-hidden className='m-0 size-4' /></span>}
          onPress={() => {
            setSigningOut(true)
            void logout().catch(() => {}).finally(() => {
              setSigningOut(false)
              onNavigate?.()
            })
          }}
        >
          <span className={LABEL}>{t('退出登录')}</span>
        </PendingButton>
      </div>
    </>
  )
}

export function Sidebar({ isOpen }: { isOpen: boolean }) {
  return (
    <aside
      id='console-sidebar'
      inert={!isOpen}
      className={`fixed inset-y-0 left-0 z-20 hidden w-60 flex-col bg-background transition-transform duration-200 ease-out motion-reduce:transition-none lg:flex ${isOpen ? 'translate-x-0' : '-translate-x-full'}`}
    >
      <SidebarContents />
    </aside>
  )
}

import { Suspense, useState } from 'react'
import { Button, Drawer } from '@heroui/react'
import { Menu, PanelLeft } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { matchPath, Outlet, useLocation } from 'react-router'
import { LanguageToggle } from '../components/common/LanguageToggle'
import { SiteFooter } from '../components/common/SiteFooter'
import { SystemUpdateAction } from '../components/common/SystemUpdates'
import { ThemeToggle } from '../components/common/ThemeToggle'
import { SystemUpdateProvider } from '../contexts/SystemUpdateProvider'
import { ADMIN_REDEMPTION_PATH } from '../routes/consolePaths'
import { NAV } from './navigation'
import { Sidebar, SidebarContents } from './Sidebar'

export function AppLayout() {
  return <SystemUpdateProvider><ConsoleLayout /></SystemUpdateProvider>
}

function ConsoleLayout() {
  const { t } = useTranslation()
  const { pathname } = useLocation()
  const [sidebarOpen, setSidebarOpen] = useState(true)
  const [menuOpen, setMenuOpen] = useState(false)
  const matchesPage = ({ to }: { to: string }) => matchPath({ path: to, end: false }, pathname)
  const item = NAV.find(matchesPage)
  const title = item?.children?.find(matchesPage)?.label ?? item?.label
    ?? (matchesPage({ to: ADMIN_REDEMPTION_PATH }) ? '兑换码管理' : '控制台')

  return (
    <div className='min-h-screen bg-background text-foreground'>
      <Sidebar isOpen={sidebarOpen} />
      <div className={`flex min-h-screen min-w-0 flex-col transition-[padding-left] duration-200 ease-out motion-reduce:transition-none ${sidebarOpen ? 'lg:pl-60' : ''}`}>
        <header className='sticky top-0 z-10 flex h-16 items-center gap-3 bg-background px-5 sm:gap-4 sm:px-6'>
          <Button
            isIconOnly
            size='sm'
            variant='ghost'
            className='shrink-0 lg:hidden'
            aria-label={t('打开导航')}
            aria-haspopup='dialog'
            aria-expanded={menuOpen}
            onPress={() => setMenuOpen(true)}
          >
            <Menu aria-hidden className='size-4' />
          </Button>
          <Button
            isIconOnly
            size='sm'
            variant='ghost'
            className='hidden shrink-0 lg:inline-flex'
            aria-label={t(sidebarOpen ? '关闭导航' : '打开导航')}
            aria-controls='console-sidebar'
            aria-expanded={sidebarOpen}
            onPress={() => setSidebarOpen((open) => !open)}
          >
            <PanelLeft aria-hidden className='size-4' />
          </Button>
          <h1 className='min-w-0 flex-1 truncate text-lg font-semibold sm:text-xl'>{t(title)}</h1>
          <div className='flex shrink-0 items-center gap-2'>
            <SystemUpdateAction />
            <ThemeToggle />
            <LanguageToggle />
          </div>
        </header>
        <main className='flex w-full min-w-0 flex-1 flex-col gap-4 px-5 pt-4 pb-10 sm:px-6'>
          <Suspense fallback={null}>
            <Outlet />
          </Suspense>
        </main>
        <SiteFooter />
      </div>
      {menuOpen && (
        <Drawer.Backdrop isOpen onOpenChange={setMenuOpen}>
          <Drawer.Content placement='left' className='w-64 max-w-[85vw]'>
            <Drawer.Dialog aria-label={t('控制台导航')} className='flex min-h-0 flex-col p-0'>
              <Drawer.CloseTrigger aria-label={t('关闭导航')} />
              <SidebarContents onNavigate={() => setMenuOpen(false)} />
            </Drawer.Dialog>
          </Drawer.Content>
        </Drawer.Backdrop>
      )}
    </div>
  )
}

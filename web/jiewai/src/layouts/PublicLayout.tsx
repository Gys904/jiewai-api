import { useState } from 'react'
import { Button, Drawer, buttonVariants } from '@heroui/react'
import { Menu, Network } from 'lucide-react'
import { Link, NavLink, Outlet } from 'react-router'
import { useTranslation } from 'react-i18next'
import { LanguageToggle } from '../components/common/LanguageToggle'
import { SiteFooter } from '../components/common/SiteFooter'
import { ThemeToggle } from '../components/common/ThemeToggle'
import { useAuth } from '../contexts/auth'
import { DEFAULT_SITE_NAME, useStatus } from '../contexts/status'
import { getWebUrl } from '../lib/webUrl'
import { DEFAULT_LANDING } from '../pages/auth/redirect'

export function PublicLayout() {
  const { t } = useTranslation()
  const { user, loading: checkingSession } = useAuth()
  const { status } = useStatus()
  const [menuOpen, setMenuOpen] = useState(false)
  const logo = getWebUrl(status?.logo)
  const chat = getWebUrl(status?.chat_link)
  const closeMenu = () => setMenuOpen(false)

  const links = [
    { to: '/', label: '首页' },
    { to: '/about', label: '关于' },
    ...(chat ? [{ to: '/chat', label: '聊天' }] : []),
  ].map(({ to, label }) => (
    <li key={to}>
      <NavLink
        to={to}
        end
        onClick={closeMenu}
        className='flex min-h-11 items-center rounded-full px-4 text-sm font-medium text-muted transition-colors hover:bg-surface-secondary hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus aria-[current=page]:bg-surface-secondary aria-[current=page]:text-foreground md:min-h-9'
      >
        {t(label)}
      </NavLink>
    </li>
  ))

  const accountLinks = user ? (
    <Link to={DEFAULT_LANDING} onClick={closeMenu} className={buttonVariants({ size: 'sm', variant: 'primary' })}>
      {t('进入控制台')}
    </Link>
  ) : !checkingSession ? (
    <>
      <Link to='/login' onClick={closeMenu} className={buttonVariants({ size: 'sm', variant: 'ghost' })}>{t('登录')}</Link>
      <Link to='/register' onClick={closeMenu} className={buttonVariants({ size: 'sm', variant: 'primary' })}>{t('注册')}</Link>
    </>
  ) : null

  return (
    <div className='flex min-h-screen flex-col bg-background text-foreground'>
      <header className='sticky top-0 z-30 border-b border-separator bg-background/85 backdrop-blur-lg'>
        <div className='flex h-16 w-full items-center justify-between gap-3 px-5 sm:px-6 md:grid md:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] lg:px-10 2xl:px-16'>
          <Link to='/' className='flex min-w-0 items-center gap-2.5 rounded-lg font-semibold tracking-tight focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-focus md:justify-self-start'>
            {logo ? (
              <img src={logo.href} alt='' className='size-8 shrink-0 rounded-lg object-contain' />
            ) : (
              <span className='grid size-8 shrink-0 place-items-center rounded-lg border border-separator bg-surface text-accent'>
                <Network aria-hidden className='size-[18px]' />
              </span>
            )}
            <span className='truncate'>{status?.system_name || DEFAULT_SITE_NAME}</span>
          </Link>
          <nav aria-label={t('站点导航')} className='hidden md:block'>
            <ul className='flex items-center gap-1'>{links}</ul>
          </nav>
          <div className='flex shrink-0 items-center justify-end gap-1'>
            <ThemeToggle />
            <LanguageToggle />
            <div className='hidden items-center gap-1 md:flex'>{accountLinks}</div>
            <div className='md:hidden'>
              <Drawer isOpen={menuOpen} onOpenChange={setMenuOpen}>
                <Button isIconOnly size='sm' variant='ghost' className='size-11' aria-label={t('打开导航')}>
                  <Menu aria-hidden className='size-5' />
                </Button>
                <Drawer.Backdrop>
                  <Drawer.Content placement='right'>
                    <Drawer.Dialog>
                      <Drawer.CloseTrigger aria-label={t('关闭导航')} />
                      <Drawer.Header><Drawer.Heading>{t('站点导航')}</Drawer.Heading></Drawer.Header>
                      <Drawer.Body>
                        <nav aria-label={t('站点导航')}>
                          <ul className='flex flex-col gap-1'>{links}</ul>
                        </nav>
                      </Drawer.Body>
                      {accountLinks && <Drawer.Footer className='border-t border-separator pt-4'>{accountLinks}</Drawer.Footer>}
                    </Drawer.Dialog>
                  </Drawer.Content>
                </Drawer.Backdrop>
              </Drawer>
            </div>
          </div>
        </div>
      </header>
      <main className='w-full min-w-0 flex-1 px-5 py-6 sm:px-6 sm:py-8 lg:px-10 2xl:px-16'><Outlet /></main>
      <SiteFooter />
    </div>
  )
}

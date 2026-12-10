import type { ReactNode } from 'react'
import { Network } from 'lucide-react'
import { Link } from 'react-router'
import { LanguageToggle } from '../components/common/LanguageToggle'
import { SiteFooter } from '../components/common/SiteFooter'
import { ThemeToggle } from '../components/common/ThemeToggle'
import { DEFAULT_SITE_NAME, useStatus } from '../contexts/status'
import { getWebUrl } from '../lib/webUrl'

export function AuthLayout({ title, description, children, plain = false }: {
  title: string
  description?: string
  children: ReactNode
  plain?: boolean
}) {
  const { status } = useStatus()
  const logo = getWebUrl(status?.logo)
  const name = status?.system_name || DEFAULT_SITE_NAME

  return (
    <div className={`flex flex-col bg-background text-foreground ${plain ? 'min-h-dvh' : 'min-h-screen'}`}>
      <header className={plain ? 'mx-auto flex h-16 w-full max-w-6xl items-center justify-end gap-1 px-5 sm:px-6' : 'flex items-center justify-end gap-1 px-5 pt-4'}>
        <ThemeToggle />
        <LanguageToggle />
      </header>
      <main className={`flex flex-1 items-center justify-center ${plain ? 'px-5 py-8 sm:py-12' : 'px-4 py-6'}`}>
        <div className={`flex w-full min-w-0 flex-col gap-6${plain ? ' auth-panel max-w-sm' : ''}`}>
          <div className={`flex flex-col items-center text-center ${plain ? 'gap-4' : 'gap-2'}`}>
            <Link to='/' className='flex max-w-full flex-col items-center gap-2 rounded-lg text-sm text-muted hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-focus'>
              {logo ? (
                <img src={logo.href} alt='' className='size-12 rounded-lg object-contain' />
              ) : plain && (
                <span className='grid size-12 place-items-center rounded-xl border border-separator bg-surface text-accent'>
                  <Network aria-hidden className='size-6' />
                </span>
              )}
              <span className='wrap-anywhere'>{name}</span>
            </Link>
            <div className='space-y-1.5'>
              <h1 className={plain ? 'text-3xl leading-tight font-semibold tracking-tight' : 'text-2xl font-semibold'}>{title}</h1>
              {description && <p className='text-sm leading-5 text-muted'>{description}</p>}
            </div>
          </div>
          {children}
        </div>
      </main>
      <SiteFooter />
    </div>
  )
}

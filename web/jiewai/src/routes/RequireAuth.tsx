import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Link, Navigate, useLocation } from 'react-router'
import { useAuth } from '../contexts/auth'

export function RequireAuth({ children, minRole }: { children: ReactNode; minRole?: number }) {
  const { t } = useTranslation()
  const { user, loading } = useAuth()
  const location = useLocation()

  if (loading) return null
  if (!user) return <Navigate to='/login' replace state={{ from: location }} />
  if (minRole !== undefined && user.role < minRole) {
    return (
      <div className='flex flex-col gap-2 rounded-2xl bg-surface p-4'>
        <h2 className='font-semibold'>{t('没有访问权限')}</h2>
        <Link className='w-fit text-sm text-accent hover:underline' to='/dashboard'>{t('返回仪表盘')}</Link>
      </div>
    )
  }
  return children
}

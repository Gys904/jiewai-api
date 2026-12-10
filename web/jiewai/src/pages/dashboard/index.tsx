import { useEffect, useMemo, useState } from 'react'
import { Alert, Card } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { getDashboard } from '../../api/user'
import { ModelBarChart, TrendCard } from '../../components/common/DashboardCharts'
import { useAuth } from '../../contexts/auth'
import { useStatus } from '../../contexts/status'
import { amountText, formatAmount } from '../../lib/amount'
import { lastDays, toDayPoints, toModelSeries, type DayPoint, type ModelSeries } from '../../lib/dashboard'
import { formatNumber } from '../../lib/format'

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <Card className='min-w-0 gap-3 rounded-2xl p-4'>
      <dt className='text-sm leading-5 font-medium text-muted'>{label}</dt>
      <dd className='wrap-anywhere text-2xl leading-8 font-semibold tabular-nums'>{value}</dd>
    </Card>
  )
}

export function DashboardPage() {
  const { t } = useTranslation()
  const { profile } = useAuth()
  const { status, loading: statusLoading } = useStatus()
  const unit = status?.display_currency
  const days = useMemo(() => lastDays(), [])
  const [data, setData] = useState<{ points: DayPoint[]; series: ModelSeries }>()
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    const controller = new AbortController()
    getDashboard(controller.signal)
      .then((data) => {
        if (controller.signal.aborted) return
        const rows = data ?? []
        if (!Array.isArray(rows)) throw new Error('统计响应格式无效')
        setData({ points: toDayPoints(rows, days), series: toModelSeries(rows, days) })
      })
      .catch((err: unknown) => {
        if (!controller.signal.aborted) setError(err instanceof Error ? err.message : '加载失败')
      })
    return () => controller.abort()
  }, [days])

  const points = data?.points ?? null
  const today = points?.at(-1)
  const totalTokens = points?.reduce((total, point) => total + point.tokens, 0)

  return (
    <div className='flex flex-col gap-4'>
      {error && (
        <Alert status='danger'>
          <Alert.Indicator />
          <Alert.Content><Alert.Description>{t(error)}</Alert.Description></Alert.Content>
        </Alert>
      )}

      <dl className='grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4'>
        <Stat label={t('余额')} value={statusLoading || profile?.balance === undefined ? '—' : formatAmount(profile.balance, unit)} />
        <Stat label={t('已消费金额')} value={statusLoading || profile?.spent_amount === undefined ? '—' : formatAmount(profile.spent_amount, unit)} />
        <Stat label={t('累计调用次数')} value={profile?.request_count === undefined ? '—' : formatNumber(profile.request_count)} />
        <Stat label={t('近 7 天 Tokens')} value={totalTokens === undefined ? '—' : formatNumber(totalTokens)} />
      </dl>

      <p className='text-sm text-muted'>{t('用量按 UTC 日期统计')}</p>
      <div className='grid grid-cols-1 gap-3 lg:grid-cols-3'>
        <TrendCard
          title={t('今日请求')}
          value={today && formatNumber(today.requests)}
          data={points}
          dataKey='requests'
          color='var(--chart-1)'
        />
        <TrendCard
          title={t('今日消耗')}
          value={!statusLoading && today ? formatAmount(amountText(today.amount), unit) : undefined}
          data={statusLoading ? null : points}
          dataKey='amount'
          color='var(--chart-2)'
          unit={unit}
        />
        <TrendCard
          title={t('今日 Tokens')}
          value={today && formatNumber(today.tokens)}
          data={points}
          dataKey='tokens'
          color='var(--chart-3)'
        />
      </div>
      <ModelBarChart series={data?.series ?? null} />
    </div>
  )
}

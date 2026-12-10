import { Bar, BarChart, CartesianGrid, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { Card } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { amountText, formatAmount } from '../../lib/amount'
import { OTHER_KEY, seriesColor, type DayPoint, type ModelSeries } from '../../lib/dashboard'
import { formatNumber } from '../../lib/format'

const TICK = { fontSize: 12, fill: 'var(--muted)' }
const TOOLTIP_STYLE = {
  background: 'var(--overlay)',
  border: '1px solid var(--border)',
  borderRadius: 12,
  color: 'var(--overlay-foreground)',
  fontSize: 12,
}

/** 2026-12-03 -> 12-03 */
const shortDate = (d: string) => d.slice(5)

interface TrendCardProps {
  title: string
  value?: string
  data: DayPoint[] | null
  dataKey: 'requests' | 'amount' | 'tokens'
  color: string
  unit?: string
}

// Only chart coordinates use an approximate number. Labels use the original atoms.
const amountCoordinate = (point: DayPoint) => Number(point.amount)

/** 单个指标：当天数值 + 最近 7 天折线。一个数字配一条线，不画图例。 */
export function TrendCard({ title, value, data, dataKey, color, unit }: TrendCardProps) {
  const { t } = useTranslation()

  return (
    <Card>
      <Card.Content>
        <p className='text-sm text-muted'>{title}</p>
        <p className='mt-1 wrap-anywhere text-2xl font-semibold tabular-nums'>{value ?? '—'}</p>
        <div
          className='mt-3 h-24'
          role={data ? 'img' : undefined}
          aria-label={data ? t('{{title}}，最近 {{days}} 天趋势', { title, days: data.length }) : undefined}
        >
          {data && (
            <ResponsiveContainer width='100%' height='100%'>
              <LineChart data={data} margin={{ top: 4, right: 8, bottom: 0, left: 8 }}>
                <XAxis dataKey='date' tickFormatter={shortDate} tick={TICK} axisLine={false} tickLine={false} interval='preserveStartEnd' />
                <Tooltip
                  contentStyle={TOOLTIP_STYLE}
                  labelFormatter={(l) => String(l)}
                  formatter={(v, _name, item) => {
                    if (dataKey !== 'amount') return [formatNumber(Number(v)), title]
                    const point = item.payload as DayPoint | undefined
                    return [typeof point?.amount === 'bigint' ? formatAmount(amountText(point.amount), unit) : '—', title]
                  }}
                />
                <Line type='monotone' dataKey={dataKey === 'amount' ? amountCoordinate : dataKey} stroke={color} strokeWidth={2} dot={false} activeDot={{ r: 4 }} isAnimationActive={false} />
              </LineChart>
            </ResponsiveContainer>
          )}
        </div>
      </Card.Content>
    </Card>
  )
}

/** 按模型堆叠的每日 Tokens。超过 5 个模型时其余并入“其他”（灰色）。 */
export function ModelBarChart({ series }: { series: ModelSeries | null }) {
  const { t } = useTranslation()
  const label = (key: string) => key === OTHER_KEY ? t('其他') : key

  return (
    <Card>
      <Card.Header>
        <Card.Title>{t('每日 Tokens（按模型）')}</Card.Title>
      </Card.Header>
      <Card.Content className='min-h-80'>
        {series === null ? null : series.keys.length === 0 ? (
          <p className='text-sm text-muted'>{t('近 7 天没有调用记录')}</p>
        ) : (
          <>
            <ul className='mb-3 flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted'>
              {series.keys.map((k, i) => (
                <li key={k} className='flex items-center gap-1.5'>
                  <span className='size-2.5 rounded-sm' style={{ background: seriesColor(k, i) }} />
                  {label(k)}
                </li>
              ))}
            </ul>
            <div className='h-72' role='img' aria-label={t('按模型堆叠的每日 Tokens 柱状图')}>
              <ResponsiveContainer width='100%' height='100%'>
                <BarChart data={series.data} barCategoryGap='33%'>
                  <CartesianGrid vertical={false} stroke='var(--separator)' />
                  <XAxis dataKey='date' tickFormatter={shortDate} tick={TICK} axisLine={false} tickLine={false} />
                  <YAxis tick={TICK} axisLine={false} tickLine={false} tickFormatter={(v) => formatNumber(Number(v))} width={56} />
                  <Tooltip
                    contentStyle={TOOLTIP_STYLE}
                    cursor={{ fill: 'var(--default)', opacity: 0.5 }}
                    formatter={(v, name) => [formatNumber(Number(v)), String(name)]}
                  />
                  {series.keys.map((k, i) => (
                    <Bar key={k} dataKey={k} name={label(k)} stackId='tokens' fill={seriesColor(k, i)} isAnimationActive={false} />
                  ))}
                </BarChart>
              </ResponsiveContainer>
            </div>
          </>
        )}
      </Card.Content>
    </Card>
  )
}

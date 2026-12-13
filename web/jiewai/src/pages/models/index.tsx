import { useEffect, useState } from 'react'
import { Button, Disclosure, toast } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { request } from '../../api/client'
import { formatNumber } from '../../lib/format'
import { i18n } from '../../locales'
import { isModelCatalog, referencePrices, type CatalogModel, type CatalogVariant, type ModelCatalog, type ReferenceRate } from './catalog'

const loadError = '无法加载模型广场。'
const modalityLabels = new Map([['text', '文本'], ['image', '图像'], ['audio', '音频']])

function Rates({ rates, currency }: { rates: ReferenceRate[]; currency: string }) {
  const { t } = useTranslation()
  if (!rates.length) return null
  return (
    <dl className='grid min-w-0 gap-x-4 gap-y-2 sm:grid-cols-2'>
      {rates.map(({ label, unit, value }) => (
        <div key={label} className='min-w-0'>
          <dt className='text-xs text-muted'>{t(label)}</dt>
          <dd className='wrap-anywhere font-medium tabular-nums'>{t(unit, { unit: `${value} ${currency}` })}</dd>
        </div>
      ))}
    </dl>
  )
}

function VariantPrices({ prices, currency }: { prices: CatalogVariant['prices']; currency: string }) {
  const { t } = useTranslation()
  const { standard, fast, tiers } = referencePrices(prices)
  return (
    <div className='space-y-2 border-t border-separator pt-3'>
      <p className='font-semibold'>{t('基础参考价')}</p>
      {standard.length || fast.length || tiers.length ? (
        <>
          <p className='text-xs leading-relaxed text-muted'>{t('未乘以用户分组倍率，实际调用费用可能不同。')}</p>
          <Rates rates={standard} currency={currency} />
          {fast.length > 0 && (
            <div className='space-y-2 rounded-xl bg-surface-secondary p-3'>
              <p className='font-medium'>{t('Fast 覆盖')}</p>
              <p className='text-xs text-muted'>{t('未列出的 Fast 费率沿用标准价。')}</p>
              <Rates rates={fast} currency={currency} />
            </div>
          )}
          {tiers.length > 0 && (
            <div className='space-y-2 pt-1'>
              <p className='font-medium'>{t('上下文计费区间')}</p>
              <p className='text-xs leading-relaxed text-muted'>
                {t('按输入 Token 总量选档。区间起点是计费门槛，不是模型的上下文上限。')}{' '}
                {t('各档只列已配置的覆盖项，其余标准价沿用基础价，Fast 沿用基础 Fast 覆盖或本档标准价。')}
              </p>
              {tiers.map((tier) => (
                <div key={tier.minInputTokens} className='space-y-2 rounded-xl bg-surface-secondary p-3'>
                  <p className='font-medium tabular-nums'>{t('输入达到 {{value}} Tokens（含）', { value: formatNumber(tier.minInputTokens) })}</p>
                  {tier.standard.length > 0 && (
                    <div className='space-y-1'>
                      <p className='text-xs font-semibold'>{t('标准覆盖')}</p>
                      <Rates rates={tier.standard} currency={currency} />
                    </div>
                  )}
                  {tier.fast.length > 0 && (
                    <div className='space-y-1'>
                      <p className='text-xs font-semibold'>{t('Fast 覆盖')}</p>
                      <Rates rates={tier.fast} currency={currency} />
                    </div>
                  )}
                  {!tier.standard.length && !tier.fast.length && <p className='text-xs text-muted'>{t('未配置覆盖项。')}</p>}
                </div>
              ))}
            </div>
          )}
        </>
      ) : <p className='text-muted'>{t('暂无适用的参考价。')}</p>}
    </div>
  )
}

function VariantDetails({ variant, currency, position }: { variant: CatalogVariant; currency: string; position?: number }) {
  const { t } = useTranslation()
  const capabilities = [
    { label: '输入模态', values: variant.input_modalities, empty: '无支持的模态', modality: true },
    { label: '输出模态', values: variant.output_modalities, empty: '无支持的模态', modality: true },
    { label: '推理档位', values: variant.reasoning_efforts, empty: '无可调档位', modality: false },
  ]
  return (
    <div className='min-w-0 space-y-3 px-4 pt-3 pb-4 text-sm'>
      {position !== undefined && <h4 className='font-semibold'>{t('方案 {{value}}', { value: position })}</h4>}
      <dl className='grid min-w-0 gap-2 sm:grid-cols-3'>
        {capabilities.map(({ label, values, empty, modality }) => (
          <div key={label} className='min-w-0'>
            <dt className='text-xs text-muted'>{t(label)}</dt>
            <dd className='wrap-anywhere font-medium'>
              {values === null ? t('未声明') : values.length === 0 ? t(empty) : values.map((value) => {
                const modalityLabel = modality ? modalityLabels.get(value) : undefined
                return modalityLabel ? t(modalityLabel) : value
              }).join(', ')}
            </dd>
          </div>
        ))}
      </dl>
      <VariantPrices prices={variant.prices} currency={currency} />
    </div>
  )
}

function ModelDisclosure({ model, currency }: { model: CatalogModel; currency: string }) {
  const { t } = useTranslation()
  return (
    <Disclosure className='min-w-0 rounded-xl border border-separator bg-surface'>
      {({ isExpanded }) => (
        <>
          <Disclosure.Heading>
            <Disclosure.Trigger type='button' className='flex min-h-11 w-full items-center gap-3 rounded-xl px-4 py-2 text-start text-sm font-medium hover:bg-default/60'>
              <span className='min-w-0 wrap-anywhere'>{model.name}</span>
              <Disclosure.Indicator aria-hidden className='text-muted' />
            </Disclosure.Trigger>
          </Disclosure.Heading>
          <Disclosure.Content>
            {isExpanded && (
              <div className='divide-y divide-separator border-t border-separator'>
                {model.variants.length === 0 ? <p className='px-4 py-3 text-sm text-muted'>{t('暂无模型参数。')}</p> : (
                  model.variants.map((variant, index) => (
                    <VariantDetails key={index} variant={variant} currency={currency} position={model.variants.length > 1 ? index + 1 : undefined} />
                  ))
                )}
              </div>
            )}
          </Disclosure.Content>
        </>
      )}
    </Disclosure>
  )
}

type CatalogState = { status: 'loading' } | { status: 'error' } | { status: 'ready'; data: ModelCatalog }

export function ModelsPage() {
  const { t } = useTranslation()
  const [state, setState] = useState<CatalogState>({ status: 'loading' })
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    void request<unknown>('/api/model-catalog', { signal }).then((data) => {
      if (signal.aborted) return
      if (!isModelCatalog(data)) throw new Error(loadError)
      setState({ status: 'ready', data })
    }).catch(() => {
      if (signal.aborted) return
      setState({ status: 'error' })
      toast.danger(i18n.t(loadError))
    })
    return () => controller.abort()
  }, [attempt])

  function retry() {
    setState({ status: 'loading' })
    setAttempt((value) => value + 1)
  }

  return (
    <div className='mx-auto flex w-full max-w-4xl min-w-0 flex-col gap-6 sm:gap-8'>
      <header className='space-y-2'>
        <h1 className='text-2xl font-semibold tracking-tight sm:text-3xl'>{t('模型广场')}</h1>
        <p className='max-w-2xl text-sm leading-relaxed text-muted'>{t('按分组查看已上架的模型和参数。此目录不代表当前账号或 API 密钥有权调用这些模型。')}</p>
      </header>
      {state.status === 'loading' && <p role='status' className='text-sm text-muted'>{t('加载中…')}</p>}
      {state.status === 'error' && (
        <div className='flex flex-wrap items-center gap-3 rounded-xl border border-separator bg-surface p-4'>
          <p className='text-sm'>{t(loadError)}</p>
          <Button type='button' size='sm' variant='secondary' onPress={retry}>{t('重试')}</Button>
        </div>
      )}
      {state.status === 'ready' && (state.data.groups.length === 0 ? (
        <p role='status' className='rounded-xl border border-separator bg-surface p-4 text-sm text-muted'>{t('暂无模型分组')}</p>
      ) : state.data.groups.map((group) => (
        <section key={group.name} className='min-w-0 space-y-2'>
          <h2 className='wrap-anywhere text-lg font-semibold'>{group.name}</h2>
          {group.models.length === 0 ? (
            <p className='rounded-xl border border-separator bg-surface px-4 py-3 text-sm text-muted'>{t('此分组暂无模型。')}</p>
          ) : (
            <ul className='space-y-2'>
              {group.models.map((model) => <li key={model.name}><ModelDisclosure model={model} currency={state.data.currency} /></li>)}
            </ul>
          )}
        </section>
      )))}
    </div>
  )
}

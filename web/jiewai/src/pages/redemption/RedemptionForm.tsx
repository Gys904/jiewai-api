import { useEffect, useRef, useState, type SyntheticEvent } from 'react'
import { Button, Description, FieldError, Form, Input, Label, Modal, TextField, toast } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import { useLocation, useNavigate, useOutletContext, useParams } from 'react-router'
import { createRedemptions, getRedemption, updateRedemption, type Redemption, type RedemptionBatch } from '../../api/redemption'
import { PendingButton } from '../../components/common/PendingButton'
import { useStatus } from '../../contexts/status'
import { amountText, parseAmount } from '../../lib/amount'
import { ADMIN_REDEMPTION_PATH } from '../../routes/consolePaths'
import { AdminNotice } from '../user/AdminControls'
import { parseInteger, parseRecordId } from '../user/adminFields'
import { RedemptionCodes } from './RedemptionCodes'

const DEFAULT_AMOUNT = '0.20'
const utf8 = new TextEncoder()

type RedemptionLoad = { redemption: Redemption } | { error: string }

function RedemptionEditor({ id, onClose }: { id?: string; onClose: () => void }) {
  const { t } = useTranslation()
  const refreshList = useOutletContext<() => void>()
  const { status } = useStatus()
  const redemptionId = parseRecordId(id)
  const isCreate = id === undefined
  const [result, setResult] = useState<RedemptionLoad>()
  const [retry, setRetry] = useState(0)
  const existing = result && 'redemption' in result ? result.redemption : undefined
  const loadError = !isCreate && redemptionId === undefined ? t('兑换码 ID 无效。')
    : result && 'error' in result ? result.error || t('加载兑换码详情失败。') : undefined
  const isLoading = redemptionId !== undefined && !result
  const [draftName, setName] = useState<string>()
  const [draftAmount, setAmount] = useState<string>()
  const [countText, setCountText] = useState('1')
  const [batch, setBatch] = useState<RedemptionBatch>()
  const [pending, setPending] = useState(false)
  const inFlight = useRef(false)
  const disabled = isLoading || pending
  const name = draftName ?? existing?.name ?? ''
  const amount = draftAmount ?? existing?.amount ?? (isCreate ? DEFAULT_AMOUNT : '')
  const atoms = parseAmount(amount)
  const count = parseInteger(countText)
  const unit = status?.display_currency
  const nameError = isCreate && (name === '' || utf8.encode(name).length > 20)
    ? t('兑换码名称必须为 1 至 20 个 UTF-8 字节。') : null
  const amountError = !isLoading && (atoms === undefined || atoms <= 0n) ? t('请输入大于 0 的金额（最多 8 位小数）。') : null
  const countError = count === undefined || count < 1 || count > 100 ? t('请输入 1 至 100 之间的整数。') : null
  const close = () => { if (!inFlight.current) onClose() }

  useEffect(() => {
    if (redemptionId === undefined) return
    const controller = new AbortController()
    getRedemption(redemptionId, controller.signal).then((redemption) => {
      if (controller.signal.aborted) return
      setResult(redemption?.id === redemptionId ? { redemption } : { error: '' })
    }).catch((reason: unknown) => {
      if (!controller.signal.aborted) setResult({ error: reason instanceof Error ? reason.message : '' })
    })
    return () => controller.abort()
  }, [redemptionId, retry])

  const submit = async (event: SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (isLoading || inFlight.current || nameError || atoms === undefined || amountError || (isCreate && countError)) return
    const input = { name, amount: amountText(atoms) }
    inFlight.current = true
    setPending(true)
    try {
      if (existing) {
        await updateRedemption(existing.id, input)
        toast.success(t('兑换码已更新。'))
      } else if (count !== undefined) {
        const generated = await createRedemptions({ ...input, count })
        setBatch(generated)
        if (generated.error) {
          toast.warning(t('已生成 {{value}} 个兑换码，剩余 {{remaining}} 个未生成。', {
            value: generated.codes.length,
            remaining: Math.max(0, count - generated.codes.length),
          }), { description: t(generated.error) })
        } else {
          toast.success(t('已生成 {{value}} 个兑换码。', { value: generated.codes.length }))
        }
      }
      refreshList()
    } catch (error) {
      toast.danger(error instanceof Error && error.message ? error.message : t('保存兑换码失败。'))
    } finally {
      inFlight.current = false
      setPending(false)
    }
  }

  const remaining = batch ? Math.max(0, (count ?? 0) - batch.codes.length) : 0
  const retryRemaining = Boolean(batch?.error) && remaining > 0
  const title = batch ? t('生成结果（{{value}} 个）', { value: batch.codes.length }) : isCreate ? t('新建兑换码') : t('编辑兑换码')
  const formId = 'redemption-form'
  const form = (
    <Form id={formId} aria-busy={isLoading} className='flex flex-col gap-4' onSubmit={submit}>
      <TextField isRequired={isCreate} isDisabled={disabled} name='name' value={name} onChange={setName} validate={() => nameError}>
        <Label>{t('名称')}</Label>
        <Input fullWidth autoComplete='off' />
        {isCreate && <Description>{t('最多 20 个 UTF-8 字节。')}</Description>}
        <FieldError />
      </TextField>
      <TextField isRequired isDisabled={disabled} name='amount' value={amount} onChange={setAmount} validate={() => amountError}>
        <Label>{unit ? t('{{label}}（{{unit}}）', { label: t('单个兑换码金额'), unit }) : t('单个兑换码金额')}</Label>
        <Input fullWidth inputMode='decimal' />
        <FieldError />
      </TextField>
      {isCreate && (
        <TextField isRequired isDisabled={pending} name='count' value={countText} onChange={setCountText} validate={() => countError}>
          <Label>{t('生成数量')}</Label>
          <Input fullWidth inputMode='numeric' />
          <Description>{t('每次可生成 1 至 100 个兑换码。')}</Description>
          <FieldError />
        </TextField>
      )}
    </Form>
  )

  return (
    <Modal.Backdrop
      isOpen isDismissable={!pending && !batch} isKeyboardDismissDisabled={pending}
      onOpenChange={(open) => { if (!open) close() }}
    >
      <Modal.Container placement='center' size='lg' scroll='inside'>
        <Modal.Dialog>
          <Modal.CloseTrigger aria-label={t('关闭兑换码窗口')} isDisabled={pending} />
          <Modal.Header className='shrink-0'><Modal.Heading>{title}</Modal.Heading></Modal.Header>
          <Modal.Body className='flex flex-col gap-4'>
            {loadError && <AdminNotice status='danger'>{loadError}</AdminNotice>}
            {!loadError && !batch && form}
            {batch && <RedemptionCodes codes={batch.codes} batchName={name} />}
          </Modal.Body>
          <Modal.Footer className='shrink-0'>
            <Button type='button' variant='tertiary' isDisabled={pending} onPress={close}>{batch ? t('返回列表') : t('关闭')}</Button>
            {batch && (
              <Button variant='outline' onPress={() => {
                setBatch(undefined)
                if (retryRemaining) {
                  setCountText(String(remaining))
                } else {
                  setName('')
                  setAmount(DEFAULT_AMOUNT)
                  setCountText('1')
                }
              }}>{retryRemaining ? t('继续生成剩余 {{value}} 个兑换码', { value: remaining }) : t('继续创建')}</Button>
            )}
            {loadError && redemptionId !== undefined && (
              <Button variant='outline' onPress={() => {
                setResult(undefined)
                setRetry((attempt) => attempt + 1)
              }}>{t('重试')}</Button>
            )}
            {!loadError && !batch && (
              <PendingButton type='submit' form={formId} isDisabled={isLoading} isPending={pending}>
                {isCreate ? t('生成兑换码') : t('保存')}
              </PendingButton>
            )}
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

export function RedemptionDialog() {
  const { id } = useParams()
  const { state } = useLocation()
  const navigate = useNavigate()
  const close = () => {
    if (state?.fromRedemptionList === true) void navigate(-1)
    else void navigate(ADMIN_REDEMPTION_PATH, { replace: true })
  }

  return <RedemptionEditor key={id ?? ''} id={id} onClose={close} />
}

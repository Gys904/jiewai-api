import { useState } from 'react'
import { Button, Label, Modal, TextArea, TextField, toast } from '@heroui/react'
import { Copy, Download, Eye } from 'lucide-react'
import { useTranslation } from 'react-i18next'

export function RedemptionCodes({ codes, batchName }: { codes: string[]; batchName?: string }) {
  const { t } = useTranslation()
  const [revealed, setRevealed] = useState(false)
  const isBatch = batchName !== undefined
  const title = isBatch ? t('生成的兑换码') : t('兑换码')
  const text = codes.join('\n')

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text)
      toast.success(t(isBatch ? '已复制全部兑换码。' : '已复制兑换码。'))
    } catch {
      toast.danger(t(revealed ? '无法访问剪贴板，请选中后手动复制。' : '无法访问剪贴板，查看后可手动复制。'))
    }
  }

  const download = () => {
    const url = URL.createObjectURL(new Blob([`${text}\n`], { type: 'text/plain;charset=utf-8' }))
    const link = document.createElement('a')
    link.href = url
    link.download = `${batchName?.replace(/[<>:"/\\|?*\p{Cc}]/gu, '_') || t('兑换码')}.txt`
    link.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  }

  return (
    <div className='flex flex-col gap-1'>
      <div className='flex flex-wrap items-center gap-1'>
        <span aria-hidden className='mr-1 font-mono text-muted'>••••••••</span>
        <span className='sr-only'>{t('兑换码已隐藏')}</span>
        <Button size='sm' variant={isBatch ? 'outline' : 'ghost'} isIconOnly={!isBatch} aria-label={isBatch ? t('复制全部兑换码') : t('复制兑换码')} onPress={() => void copy()}>
          <Copy aria-hidden className='size-4' />
          {isBatch && t('复制全部')}
        </Button>
        <Button size='sm' variant={isBatch ? 'outline' : 'ghost'} isIconOnly={!isBatch} aria-label={isBatch ? t('查看全部兑换码') : t('查看兑换码')} onPress={() => setRevealed(true)}>
          <Eye aria-hidden className='size-4' />
          {isBatch && t('查看')}
        </Button>
        {isBatch && (
          <Button size='sm' variant='outline' onPress={download}>
            <Download aria-hidden className='size-4' />
            {t('下载文本')}
          </Button>
        )}
      </div>
      {revealed && (
        <Modal.Backdrop isOpen onOpenChange={(open) => { if (!open) setRevealed(false) }}>
          <Modal.Container size='sm'>
            <Modal.Dialog>
              <Modal.CloseTrigger aria-label={t('关闭兑换码窗口')} />
              <Modal.Header><Modal.Heading>{title}</Modal.Heading></Modal.Header>
              <Modal.Body>
                <TextField isReadOnly value={text}>
                  <Label className='sr-only'>{title}</Label>
                  <TextArea fullWidth rows={isBatch ? Math.min(Math.max(codes.length, 3), 10) : 2} className='font-mono' spellCheck={false} onFocus={(event) => event.currentTarget.select()} />
                </TextField>
              </Modal.Body>
              <Modal.Footer>
                <Button variant='tertiary' onPress={() => setRevealed(false)}>{t('关闭')}</Button>
                <Button onPress={() => void copy()}>{isBatch ? t('复制全部') : t('复制兑换码')}</Button>
              </Modal.Footer>
            </Modal.Dialog>
          </Modal.Container>
        </Modal.Backdrop>
      )}
    </div>
  )
}

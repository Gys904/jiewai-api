import { AlertDialog, Button, Card, Label, ListBox, Select, TextArea } from '@heroui/react'
import { MessageCircle, RefreshCw, Trash2 } from 'lucide-react'
import { memo, useLayoutEffect, useMemo, useRef, useState, type SyntheticEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../../contexts/auth'
import { chatByteLength, MAX_CHAT_MESSAGE_BYTES, validChatMessage, type ChatTurn } from '../../lib/chatHistory'
import { sanitizeChatMarkdown } from './markdown'
import { useChatModels, useChatThread } from './useChat'

export function ChatPage() {
  const { user } = useAuth()
  if (!user || !Number.isSafeInteger(user.id) || user.id <= 0) return null
  return <ChatSession key={user.id} accountId={user.id} />
}

function PlainMessage({ text }: { text: string }) {
  return <p dir='auto' className='min-w-0 wrap-anywhere whitespace-pre-wrap'>{text}</p>
}

function FinalReply({ text }: { text: string }) {
  const html = useMemo(() => sanitizeChatMarkdown(text), [text])
  if (!html?.trim()) return <PlainMessage text={text} />
  return (
    <div
      dir='auto'
      className='rich-content min-w-0 overflow-x-auto wrap-anywhere [&_a]:text-accent [&_a]:underline [&_blockquote]:border-s-2 [&_blockquote]:border-separator [&_blockquote]:ps-3 [&_h1]:text-lg [&_h2]:text-base [&_:is(h1,h2,h3,h4,h5,h6)]:mb-1 [&_:is(h1,h2,h3,h4,h5,h6)]:font-semibold [&_li]:ms-5 [&_ol]:list-decimal [&_p:not(:last-child)]:mb-3 [&_pre]:overflow-x-auto [&_pre]:rounded-lg [&_pre]:bg-surface-secondary [&_pre]:p-3 [&_ul]:list-disc'
      dangerouslySetInnerHTML={{ __html: html }}
    />
  )
}

const TranscriptTurn = memo(function TranscriptTurn({ turn, running = false }: { turn: ChatTurn; running?: boolean }) {
  const { t } = useTranslation()
  return (
    <li className='flex min-w-0 flex-col gap-3'>
      <div className='max-w-[90%] self-end rounded-xl bg-surface-secondary px-4 py-3 sm:max-w-[80%]'>
        <p className='mb-1 text-xs font-medium text-muted'>{t('你')}</p>
        <PlainMessage text={turn.prompt} />
      </div>
      <div className='min-w-0 rounded-xl border border-separator px-4 py-3'>
        <div className='mb-2 flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-xs'>
          <span className='font-medium'>{t('助手')}</span>
          <span className='min-w-0 wrap-anywhere text-muted' dir='auto'>{turn.model}</span>
          {running && <span className='text-muted'>{t('生成中…')}</span>}
          {!running && turn.status === 'interrupted' && (
            <span className='rounded-md bg-warning-soft px-1.5 py-0.5 text-warning-soft-foreground'>{t('回复已中断')}</span>
          )}
        </div>
        {turn.reply.trim() ? (
          !running && turn.status === 'complete' ? <FinalReply text={turn.reply} /> : <PlainMessage text={turn.reply} />
        ) : (
          <p className='text-muted'>{t(running ? '正在等待模型回复…' : '未收到文字回复。')}</p>
        )}
      </div>
    </li>
  )
})

function ClearHistory({ disabled, onClear }: { disabled: boolean; onClear: () => void }) {
  const { t } = useTranslation()
  return (
    <AlertDialog>
      <Button type='button' variant='ghost' className='ms-auto min-h-10 shrink-0 self-end' isDisabled={disabled}>
        <Trash2 aria-hidden className='size-4' />{t('清空记录')}
      </Button>
      <AlertDialog.Backdrop>
        <AlertDialog.Container size='sm'>
          <AlertDialog.Dialog>
            <AlertDialog.Header>
              <AlertDialog.Icon status='danger' />
              <AlertDialog.Heading>{t('清空聊天记录？')}</AlertDialog.Heading>
            </AlertDialog.Header>
            <AlertDialog.Body><p>{t('这将删除当前账号在此浏览器保存的对话，无法撤销。')}</p></AlertDialog.Body>
            <AlertDialog.Footer>
              <Button slot='close' variant='tertiary'>{t('取消')}</Button>
              <Button slot='close' variant='danger' onPress={onClear}>{t('清空记录')}</Button>
            </AlertDialog.Footer>
          </AlertDialog.Dialog>
        </AlertDialog.Container>
      </AlertDialog.Backdrop>
    </AlertDialog>
  )
}

function ChatSession({ accountId }: { accountId: number }) {
  const { t } = useTranslation()
  const { result, reload } = useChatModels()
  const { turns, pending, send, stop, clear } = useChatThread(accountId)
  const [preferredModel, setPreferredModel] = useState(() => turns.at(-1)?.model ?? '')
  const [draft, setDraft] = useState('')
  const feed = useRef<HTMLDivElement>(null)
  const followLatest = useRef(true)
  const models = result.state === 'ready' ? result.models : []
  const model = models.includes(preferredModel) ? preferredModel : models[0] ?? null
  const generating = pending !== null
  const tooLarge = chatByteLength(draft) > MAX_CHAT_MESSAGE_BYTES
  const canSend = model !== null && !generating && validChatMessage(draft)
  const modelNotice = result.state === 'error' ? result.message : result.state === 'ready' && !models.length
    ? '当前账号没有可用的聊天模型。请联系管理员为你的分组启用支持文字输入、输出且已定价的模型。' : null

  useLayoutEffect(() => {
    if (followLatest.current && feed.current) feed.current.scrollTop = feed.current.scrollHeight
  }, [turns, pending, modelNotice])

  function submit(event: SyntheticEvent<HTMLFormElement>) {
    event.preventDefault()
    if (canSend && model && send(model, draft)) {
      followLatest.current = true
      setDraft('')
    }
  }

  return (
    <Card className='mx-auto flex h-[calc(100dvh-7rem)] min-h-[28rem] w-full max-w-4xl min-w-0 flex-col gap-0 overflow-hidden p-0'>
      <Card.Header className='shrink-0 flex-col gap-2 border-b border-separator px-3 py-3 sm:px-5'>
        <div className='flex w-full min-w-0 items-end gap-2'>
          <Select
            className='min-w-0 max-w-sm flex-1'
            value={model}
            onChange={(value) => { if (typeof value === 'string') setPreferredModel(value) }}
            placeholder={t(result.state === 'loading' ? '加载中…' : '无可用模型')}
            isDisabled={generating || models.length === 0}
          >
            <Label>{t('聊天模型')}</Label>
            <Select.Trigger className='min-h-10 min-w-0'>
              <Select.Value className='min-w-0 truncate' />
              <Select.Indicator />
            </Select.Trigger>
            <Select.Popover>
              <ListBox>
                {models.map((name) => (
                  <ListBox.Item key={name} id={name} textValue={name}>
                    <span className='min-w-0 wrap-anywhere'>{name}</span>
                    <ListBox.ItemIndicator />
                  </ListBox.Item>
                ))}
              </ListBox>
            </Select.Popover>
          </Select>
          {models.length > 0 && (
            <Button
              type='button' variant='ghost' isIconOnly className='size-10 shrink-0'
              aria-label={t('刷新模型列表')} isDisabled={generating} onPress={reload}
            >
              <RefreshCw aria-hidden className='size-4' />
            </Button>
          )}
          <ClearHistory disabled={generating || turns.length === 0} onClear={() => {
            if (clear()) {
              setDraft('')
              followLatest.current = true
            }
          }} />
        </div>
        <Card.Description className='w-full text-xs'>
          {t('按所选模型的价格扣除账号余额，无需 API 密钥。')}
        </Card.Description>
      </Card.Header>

      {modelNotice && (
        <div className='flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-separator bg-surface-secondary px-3 py-2 sm:px-5'>
          <p className='min-w-0 basis-52 grow wrap-anywhere text-sm'>{t(modelNotice)}</p>
          <Button type='button' size='sm' variant='outline' className='min-h-9 shrink-0' onPress={reload}>{t('刷新模型列表')}</Button>
        </div>
      )}
      <div
        ref={feed}
        role='region'
        aria-label={t('聊天记录')}
        tabIndex={0}
        className='min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain px-3 py-4 text-sm leading-relaxed focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-focus sm:px-5'
        onScroll={(event) => {
          const { scrollHeight, clientHeight, scrollTop } = event.currentTarget
          followLatest.current = scrollHeight - clientHeight - scrollTop <= 64
        }}
      >
        {turns.length || pending ? (
          <ol className='flex min-w-0 flex-col gap-6'>
            {turns.map((turn, index) => <TranscriptTurn key={index} turn={turn} />)}
            {pending && <TranscriptTurn key={turns.length} turn={pending} running />}
          </ol>
        ) : (
          <div className='flex min-h-full flex-col items-center justify-center gap-2 p-3 text-center'>
            <MessageCircle aria-hidden className='mb-1 size-7 text-muted' />
            <p className='text-base font-medium'>{t('开始一段对话')}</p>
            <p className='max-w-sm text-muted'>{t('选择聊天模型，然后发送一条文字消息。')}</p>
          </div>
        )}
      </div>
      <p className='sr-only' role='status'>
        {generating ? t('生成中…') : turns.length > 0 ? t(turns.at(-1)?.status === 'complete' ? '回复已完成' : '回复已中断') : ''}
      </p>

      <form className='flex shrink-0 flex-col gap-2 border-t border-separator px-3 py-3 sm:px-5' onSubmit={submit}>
        <div className='flex min-w-0 items-end gap-2'>
          <Label htmlFor='chat-draft' className='sr-only'>{t('你的消息')}</Label>
          <TextArea
            id='chat-draft'
            fullWidth
            autoComplete='off'
            className='min-w-0 resize-none text-base'
            rows={2}
            maxLength={MAX_CHAT_MESSAGE_BYTES}
            value={draft}
            placeholder={t('输入消息…')}
            aria-invalid={tooLarge || undefined}
            aria-describedby={tooLarge ? 'chat-draft-limit chat-context-note' : 'chat-context-note'}
            onChange={(event) => setDraft(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === 'Enter' && (event.ctrlKey || event.metaKey) && !event.nativeEvent.isComposing) {
                event.preventDefault()
                if (!event.repeat) event.currentTarget.form?.requestSubmit()
              }
            }}
          />
          {generating ? (
            <Button key='stop' type='button' variant='outline' className='min-h-11 shrink-0' onPress={stop}>{t('停止生成')}</Button>
          ) : (
            <Button key='send' type='submit' className='min-h-11 shrink-0' isDisabled={!canSend}>{t('发送')}</Button>
          )}
        </div>
        {tooLarge && <p id='chat-draft-limit' className='text-xs text-danger'>{t('消息过长，请缩短后再发送（上限 16 KiB）。')}</p>}
        <p id='chat-context-note' className='text-xs leading-relaxed text-muted'>
          {t('聊天记录保存在此浏览器。发送时会附带符合大小限制的近期完整对话。')}
        </p>
      </form>
    </Card>
  )
}

import { Button, Dropdown, Header, Label, Separator } from '@heroui/react'
import { Ellipsis, Pencil, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useStatus } from '../../contexts/status'
import { getTokenClientLinks } from './clientLinks'

interface TokenActionsProps {
  apiKey: string
  isUpdating: boolean
  onCopy: (value: string, client?: string) => void
  onReveal: (value: string) => void
  onEdit: () => void
  onDelete: () => void
}

export function TokenActions({ apiKey, isUpdating, onCopy, onReveal, onEdit, onDelete }: TokenActionsProps) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const clients = getTokenClientLinks(apiKey, window.location.origin, status?.server_address, status?.chat_link)
  const disabledClients = clients.flatMap(({ name, url }) => (url ? [] : [`copy-${name}`, `open-${name}`]))

  return (
    <div className='flex items-center gap-1'>
      <Dropdown>
        <Button isIconOnly size='sm' variant='ghost' aria-label={t('密钥与客户端')} isDisabled={!apiKey}>
          <Ellipsis aria-hidden className='size-4' />
        </Button>
        <Dropdown.Popover placement='bottom end'>
          <Dropdown.Menu aria-label={t('密钥与客户端')} disabledKeys={disabledClients}>
            <Dropdown.Item id='show-key' onAction={() => onReveal(apiKey)}>
              <Label>{t('查看密钥')}</Label>
            </Dropdown.Item>
            <Separator />
            <Dropdown.Section>
              <Header>{t('复制导入链接')}</Header>
              {clients.map(({ name, url }) => (
                <Dropdown.Item key={name} id={`copy-${name}`} onAction={() => url && onCopy(url, name)}>
                  <Label>{url ? name : t('{{name}}（需配置外部导入链接）', { name })}</Label>
                </Dropdown.Item>
              ))}
            </Dropdown.Section>
            <Separator />
            <Dropdown.Section>
              <Header>{t('打开客户端')}</Header>
              {clients.map(({ name, url }) => (
                <Dropdown.Item
                  key={name}
                  id={`open-${name}`}
                  onAction={() => {
                    if (url) window.open(url, '_blank', 'noopener,noreferrer')
                  }}
                >
                  <Label>{url ? name : t('{{name}}（需配置外部导入链接）', { name })}</Label>
                </Dropdown.Item>
              ))}
            </Dropdown.Section>
          </Dropdown.Menu>
        </Dropdown.Popover>
      </Dropdown>
      <Button isIconOnly size='sm' variant='ghost' aria-label={t('编辑')} isDisabled={isUpdating} onPress={onEdit}>
        <Pencil aria-hidden className='size-4' />
      </Button>
      <Button isIconOnly size='sm' variant='ghost' aria-label={t('删除')} isDisabled={isUpdating} onPress={onDelete}>
        <Trash2 aria-hidden className='size-4' />
      </Button>
    </div>
  )
}

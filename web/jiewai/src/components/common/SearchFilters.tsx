import { useId, useState, type ComponentProps, type ReactNode, type SyntheticEvent } from 'react'
import { Button, Form, Label, ListBox, SearchField, Select } from '@heroui/react'
import { RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

type SearchInputProps = Pick<ComponentProps<typeof SearchField>, 'autoFocus' | 'isDisabled' | 'name' | 'value' | 'variant'> & {
  placeholder: string
  label?: string
  inlineLabel?: boolean
  className?: string
  inputMode?: ComponentProps<typeof SearchField.Input>['inputMode']
  onChange?: (value: string) => void
  onSearch?: (value: string) => void
  onClear?: () => void
}

export function SearchInput({ placeholder, label, inlineLabel, className = 'w-full', inputMode, onChange, onSearch, onClear, ...props }: SearchInputProps) {
  const { t } = useTranslation()
  const clear = onClear ?? (onSearch && (() => onSearch('')))
  const fieldLabel = label ?? placeholder
  return (
    <SearchField
      {...props} aria-label={inlineLabel ? undefined : fieldLabel}
      className={`min-w-0 ${className}${inlineLabel ? ' flex-row items-center gap-2' : ''}`}
      onSubmit={onSearch && ((value) => onSearch(value.trim()))}
      onChange={clear ? (value) => {
        onChange?.(value)
        if (value === '') clear()
      } : onChange}
    >
      {inlineLabel && <Label className='shrink-0 whitespace-nowrap text-sm text-muted'>{fieldLabel}</Label>}
      <SearchField.Group className={inlineLabel ? 'min-w-0 flex-1' : undefined}>
        <SearchField.SearchIcon />
        <SearchField.Input className='w-full min-w-0' placeholder={placeholder} enterKeyHint='search' inputMode={inputMode} />
        <SearchField.ClearButton aria-label={label ? t('清除{{label}}', { label }) : t('清除搜索')} />
      </SearchField.Group>
    </SearchField>
  )
}

export function FilterSelect<Value extends string | number>({ label, allLabel, options, value, isDisabled, onChange }: {
  label: string
  allLabel: string
  options: readonly { value: Value; label: string }[]
  value?: Value
  isDisabled?: boolean
  onChange: (value: Value | undefined) => void
}) {
  return (
    <Select
      className='w-full min-w-0 flex-row items-center gap-2 @lg:w-auto' value={value ?? 'all'} isDisabled={isDisabled}
      onChange={(key) => {
        const selected = options.find((option) => option.value === key)?.value
        if (selected !== value) onChange(selected)
      }}
    >
      <Label className='max-w-[55%] shrink-0 truncate text-sm text-muted @lg:max-w-none'>{label}</Label>
      <Select.Trigger className='min-w-0 flex-1 @lg:w-32 @lg:flex-none'>
        <Select.Value className='min-w-0 truncate' /><Select.Indicator />
      </Select.Trigger>
      <Select.Popover>
        <ListBox className='max-h-60'>
          <ListBox.Item id='all' textValue={allLabel}>{allLabel}<ListBox.ItemIndicator /></ListBox.Item>
          {options.map((option) => (
            <ListBox.Item key={option.value} id={option.value} textValue={option.label}>
              <Label className='wrap-anywhere'>{option.label}</Label>
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
        </ListBox>
      </Select.Popover>
    </Select>
  )
}

export function SearchFilterBar({ label, search, filters, timeRange, actions, advanced, advancedCount = 0, onSubmit, onClear, onRefresh }: {
  label?: string
  search: ReactNode
  filters?: ReactNode
  timeRange?: ReactNode
  actions?: ReactNode
  advanced?: ReactNode
  advancedCount?: number
  onSubmit?: (event: SyntheticEvent<HTMLFormElement>) => void
  onClear?: () => void
  onRefresh?: () => void
}) {
  const { t } = useTranslation()
  const advancedId = useId()
  const [expanded, setExpanded] = useState(false)
  const className = '@container min-w-0'
  const content = (
    <div className='flex min-w-0 flex-wrap items-center gap-2'>
      <div className={`w-full min-w-0 ${filters ? '@lg:w-52' : '@lg:w-56 @lg:max-w-80 @lg:grow'}`}>{search}</div>
      {filters && (
        <div className='grid w-full min-w-0 grid-cols-[repeat(auto-fit,minmax(min(100%,10rem),1fr))] gap-2 @lg:contents'>
          {filters}
        </div>
      )}
      {timeRange}
      {advanced && <div id={advancedId} className={expanded ? 'contents' : 'hidden'}>{advanced}</div>}
      {(advanced || onClear || onRefresh || actions) && (
        <div className='flex max-w-full flex-wrap items-center gap-2'>
          {advanced && (
            <Button
              type='button' size='sm' variant='ghost' aria-controls={advancedId} aria-expanded={expanded}
              onPress={() => setExpanded((value) => !value)}
            >
              {expanded ? t('收起筛选') : advancedCount ? t('更多筛选（{{value}}）', { value: advancedCount }) : t('更多筛选')}
            </Button>
          )}
          {onClear && <Button type='button' size='sm' variant='outline' onPress={onClear}>{t('重置')}</Button>}
          {onRefresh && (
            <Button type='button' size='sm' variant='outline' onPress={onRefresh}>
              <RefreshCw aria-hidden className='size-4' />{t('刷新')}
            </Button>
          )}
          {actions}
        </div>
      )}
    </div>
  )

  return onSubmit ? (
    <Form aria-label={label} className={className} onSubmit={onSubmit}>
      {content}
      <button type='submit' hidden />
    </Form>
  ) : <div className={className}>{content}</div>
}

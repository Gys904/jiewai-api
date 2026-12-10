import { useMemo, useState, type Ref } from 'react'
import { Button, Calendar, DateField, DatePicker, Description, Label } from '@heroui/react'
import { fromDate, getLocalTimeZone, now } from '@internationalized/date'
import { X } from 'lucide-react'
import { useTranslation } from 'react-i18next'

interface DateTimePickerProps {
  label: string
  value: number | null
  onChange: (value: number | null) => void
  name?: string
  description?: string
  hideLabel?: boolean
  className?: string
  granularity?: 'minute' | 'second'
  isDisabled?: boolean
  ref?: Ref<HTMLDivElement>
}

export function DateTimePicker({
  label, value, onChange, name, description, hideLabel, className = '', granularity = 'second', isDisabled, ref,
}: DateTimePickerProps) {
  const { t } = useTranslation()
  const timeZone = getLocalTimeZone()
  const [placeholder] = useState(() => now(timeZone).set({ hour: 0, minute: 0, second: 0, millisecond: 0 }))
  const [inputVersion, setInputVersion] = useState(0)
  const date = useMemo(() => {
    if (value === null) return null
    const instant = new Date(value * 1000)
    return Number.isFinite(instant.getTime()) ? fromDate(instant, timeZone) : null
  }, [value, timeZone])

  return (
    <DatePicker
      ref={ref}
      name={name}
      className={`w-full min-w-0 ${className}`}
      value={date}
      onChange={(next) => onChange(next ? Math.floor(next.toDate().getTime() / 1000) : null)}
      placeholderValue={placeholder}
      granularity={granularity}
      hourCycle={24}
      hideTimeZone
      shouldForceLeadingZeros
      isDisabled={isDisabled}
    >
      <Label className={hideLabel ? 'sr-only' : undefined}>{label}</Label>
      <DateField.Group fullWidth>
        <DateField.InputContainer className='min-w-0'>
          <DateField.Input key={inputVersion} data-local-date-time className='gap-0 ps-2 sm:gap-px sm:ps-3'>
            {(segment) => (
              <DateField.Segment
                segment={segment}
                data-date-part={segment.isEditable ? (segment.isPlaceholder ? 'empty' : 'filled') : undefined}
              />
            )}
          </DateField.Input>
        </DateField.InputContainer>
        <DateField.Suffix className='me-1 gap-0.5 sm:me-2 sm:gap-1'>
          <Button
            slot={null}
            type='button'
            size='sm'
            variant='ghost'
            isIconOnly
            isDisabled={isDisabled}
            className='size-6'
            aria-label={t('清除{{label}}', { label })}
            onPress={() => {
              setInputVersion((version) => version + 1)
              onChange(null)
            }}
          >
            <X aria-hidden className='size-4' />
          </Button>
          <DatePicker.Trigger className='w-auto'>
            <DatePicker.TriggerIndicator />
          </DatePicker.Trigger>
        </DateField.Suffix>
      </DateField.Group>
      {description && <Description>{description}</Description>}
      <DatePicker.Popover>
        <Calendar aria-label={label}>
          <Calendar.Header>
            <Calendar.YearPickerTrigger>
              <Calendar.YearPickerTriggerHeading />
              <Calendar.YearPickerTriggerIndicator />
            </Calendar.YearPickerTrigger>
            <Calendar.NavButton slot='previous' />
            <Calendar.NavButton slot='next' />
          </Calendar.Header>
          <Calendar.Grid>
            <Calendar.GridHeader>{(day) => <Calendar.HeaderCell>{day}</Calendar.HeaderCell>}</Calendar.GridHeader>
            <Calendar.GridBody>{(day) => <Calendar.Cell date={day} />}</Calendar.GridBody>
          </Calendar.Grid>
          <Calendar.YearPickerGrid>
            <Calendar.YearPickerGridBody>{({ year }) => <Calendar.YearPickerCell year={year} />}</Calendar.YearPickerGridBody>
          </Calendar.YearPickerGrid>
        </Calendar>
      </DatePicker.Popover>
    </DatePicker>
  )
}

export function DateTimeRangeFilter({ start, end, onChange }: {
  start: number | null
  end: number | null
  onChange: (start: number | null, end: number | null) => void
}) {
  const { t } = useTranslation()
  const label = t('时间范围')
  return (
    <div role='group' aria-label={label} className='flex w-full min-w-0 max-w-full flex-wrap items-center gap-x-2 gap-y-1.5 @min-[39rem]:w-auto'>
      <span className='shrink-0 whitespace-nowrap text-sm text-muted'>{label}</span>
      <div className='grid w-full min-w-0 grid-cols-[auto_minmax(0,1fr)] items-center gap-x-2 gap-y-1.5 @min-[39rem]:w-auto @min-[39rem]:grid-cols-[15rem_auto_15rem]'>
        <DateTimePicker className='col-start-2 @min-[39rem]:col-start-auto' name='start_timestamp' label={t('起始时间')} hideLabel value={start} onChange={(value) => onChange(value, end)} />
        <span className='text-sm text-muted'>{t('至')}</span>
        <DateTimePicker name='end_timestamp' label={t('结束时间')} hideLabel value={end} onChange={(value) => onChange(start, value)} />
      </div>
    </div>
  )
}

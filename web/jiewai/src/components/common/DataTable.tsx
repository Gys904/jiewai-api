import { Fragment, type ComponentProps } from 'react'
import { ListBox, Pagination, Select, Table } from '@heroui/react'
import { useTranslation } from 'react-i18next'

export function DataTable({ className = '', ...props }: ComponentProps<typeof Table<'div'>>) {
  return <Table {...props} className={`min-w-0 border border-border ${className}`} />
}

function DataTableScrollContainer({ className = '', ...props }: ComponentProps<typeof Table.ScrollContainer<'div'>>) {
  return <Table.ScrollContainer {...props} className={`@container isolate min-w-0 ${className}`} />
}

const pinnedActions = 'sticky end-0 z-10'

type ActionProps<Props> = Omit<Props, 'className'> & { className?: string; pinned?: boolean }

function ActionColumn({ className = '', pinned = true, ...props }: ActionProps<ComponentProps<typeof Table.Column>>) {
  return <Table.Column {...props} className={`${pinned ? pinnedActions : ''} w-20 border-s border-separator bg-surface-secondary text-center whitespace-nowrap ${className}`} />
}

function ActionCell({ className = '', pinned = true, ...props }: ActionProps<ComponentProps<typeof Table.Cell>>) {
  return <Table.Cell {...props} className={`${pinned ? pinnedActions : ''} border-s border-separator bg-surface text-center ${className}`} />
}

DataTable.ScrollContainer = DataTableScrollContainer
DataTable.Content = Table.Content
DataTable.Header = Table.Header
DataTable.Column = Table.Column
DataTable.SortableColumnHeader = Table.SortableColumnHeader
DataTable.Body = Table.Body
DataTable.Row = Table.Row
DataTable.Cell = Table.Cell
DataTable.ActionColumn = ActionColumn
DataTable.ActionCell = ActionCell

const PAGE_SIZES = [10, 20, 50] as const

export function DataTablePagination({ label, page, maxPage, lastPage, pageSize, summary, isDisabled, isNextDisabled, onPageChange, onPageSizeChange }: {
  label: string
  page: number
  maxPage: number
  lastPage?: number
  pageSize: number
  summary?: string
  isDisabled: boolean
  isNextDisabled?: boolean
  onPageChange: (page: number) => void
  onPageSizeChange?: (pageSize: number) => void
}) {
  const { t } = useTranslation()
  const pageSizeLabel = t('每页行数')
  const nearby = [page - 1, page, page + 1].filter((number) => number >= 0 && number <= maxPage)
  const pages = [...new Set([0, ...nearby, ...(lastPage === undefined ? [] : [lastPage])])].sort((a, b) => a - b)

  return (
    <Table.Footer className='flex-wrap justify-between gap-2 text-xs'>
      <Pagination size='sm' aria-label={label} className='w-auto max-w-full justify-start'>
        <Pagination.Content className='max-w-full flex-wrap'>
          <Pagination.Item>
            <Pagination.Previous isDisabled={page === 0 || isDisabled} onPress={() => onPageChange(page - 1)}>
              <Pagination.PreviousIcon />
              <span className='sr-only'>{t('上一页')}</span>
            </Pagination.Previous>
          </Pagination.Item>
          {pages.map((number, index) => (
            <Fragment key={number}>
              {index > 0 && number - pages[index - 1] > 1 && <Pagination.Item><Pagination.Ellipsis /></Pagination.Item>}
              <Pagination.Item>
                <Pagination.Link
                  aria-label={t('第 {{value}} 页', { value: number + 1 })}
                  className={number === page ? 'border border-border font-semibold' : undefined}
                  isActive={number === page} isDisabled={isDisabled} onPress={() => onPageChange(number)}
                >
                  {number + 1}
                </Pagination.Link>
              </Pagination.Item>
            </Fragment>
          ))}
          <Pagination.Item>
            <Pagination.Next isDisabled={page >= maxPage || isDisabled || isNextDisabled} onPress={() => onPageChange(page + 1)}>
              <span className='sr-only'>{t('下一页')}</span>
              <Pagination.NextIcon />
            </Pagination.Next>
          </Pagination.Item>
        </Pagination.Content>
      </Pagination>
      <div className='ms-auto flex min-w-0 flex-wrap items-center justify-end gap-x-3 gap-y-1'>
        {summary !== undefined && <span aria-live='polite' className='text-muted'>{summary}</span>}
        {onPageSizeChange ? (
          <Select
            aria-label={pageSizeLabel} value={pageSize} isDisabled={isDisabled}
            onChange={(value) => {
              const size = PAGE_SIZES.find((option) => option === value)
              if (size !== undefined && size !== pageSize) onPageSizeChange(size)
            }}
          >
            <Select.Trigger
              type='button'
              className='min-h-8 items-center gap-2 whitespace-nowrap border-transparent bg-transparent py-1 ps-2 text-xs shadow-none hover:bg-default/60'
            >
              <span aria-hidden='true' className='text-muted'>{pageSizeLabel}</span>
              <Select.Value className='flex-none text-xs font-medium tabular-nums' />
              <Select.Indicator />
            </Select.Trigger>
            <Select.Popover placement='top end'>
              <ListBox>
                {PAGE_SIZES.map((size) => (
                  <ListBox.Item key={size} id={size} textValue={String(size)}>
                    {size}<ListBox.ItemIndicator />
                  </ListBox.Item>
                ))}
              </ListBox>
            </Select.Popover>
          </Select>
        ) : summary === undefined && <span className='text-muted'>{t('每页 {{value}} 行', { value: pageSize })}</span>}
      </div>
    </Table.Footer>
  )
}

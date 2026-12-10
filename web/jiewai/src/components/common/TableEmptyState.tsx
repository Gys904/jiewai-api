import { EmptyState } from '@heroui/react'

export function TableEmptyState({ title, description }: { title: string; description: string }) {
  // 多列表格可横向滚动，使用滚动容器的可见宽度居中。
  return (
    <EmptyState
      role='status'
      className='sticky start-0 flex min-h-44 w-[100cqw] max-w-full flex-col items-center justify-center gap-2 px-6 py-8 text-center'
    >
      <p className='text-base font-semibold text-foreground'>{title}</p>
      <p className='max-w-sm text-sm text-muted'>{description}</p>
    </EmptyState>
  )
}

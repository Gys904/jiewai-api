import { Skeleton } from '@heroui/react'

const bone = 'motion-reduce:animate-none'

export function TableLoading({ label }: { label: string }) {
  return (
    <div role='status' className='sticky start-0 w-[100cqw] max-w-full overflow-hidden rounded-2xl bg-surface'>
      <div aria-hidden>
        {[0, 1, 2, 3].map((row) => (
          <div key={row} className='grid h-11 grid-cols-3 items-center gap-3 border-b border-separator px-4 @lg:grid-cols-4'>
            <Skeleton animationType='pulse' className={`h-3 w-4/5 max-w-32 ${bone}`} />
            <Skeleton animationType='pulse' className={`h-3 w-2/3 max-w-24 ${bone}`} />
            <Skeleton animationType='pulse' className={`h-3 w-3/4 max-w-28 ${bone}`} />
            <Skeleton animationType='pulse' className={`hidden h-3 w-1/2 max-w-20 @lg:block ${bone}`} />
          </div>
        ))}
      </div>
      <p className='sr-only'>{label}</p>
    </div>
  )
}

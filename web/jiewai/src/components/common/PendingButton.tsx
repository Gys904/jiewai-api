import { Button, type ButtonProps } from '@heroui/react'
import type { ReactNode } from 'react'

export function PendingButton({ children, icon, ...props }: ButtonProps & { icon?: ReactNode }) {
  return (
    <Button {...props}>
      {(state) => (
        <>
          {icon}
          {typeof children === 'function' ? children(state) : children}
        </>
      )}
    </Button>
  )
}

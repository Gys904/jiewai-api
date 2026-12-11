import { Button, type ButtonProps } from '@heroui/react'
import type { ReactNode } from 'react'

export function PendingButton({ children, icon, ...props }: Omit<ButtonProps, 'children'> & { children?: ReactNode; icon?: ReactNode }) {
  return (
    <Button {...props}>
      {() => (
        <>
          {icon}
          {children}
        </>
      )}
    </Button>
  )
}

import { useState } from 'react'
import { Button, InputGroup, Label, TextField, type TextFieldProps } from '@heroui/react'
import { Eye, EyeOff } from 'lucide-react'
import { useTranslation } from 'react-i18next'

type PasswordFieldProps = Pick<TextFieldProps, 'name' | 'autoComplete' | 'minLength' | 'maxLength' | 'value' | 'onChange'> & {
  label: string
  placeholder: string
}

export function PasswordField({ label, placeholder, ...props }: PasswordFieldProps) {
  const { t } = useTranslation()
  const [visible, setVisible] = useState(false)

  return (
    <TextField {...props} isRequired type={visible ? 'text' : 'password'}>
      <Label>{label}</Label>
      <InputGroup fullWidth className='min-h-11'>
        <InputGroup.Input className='min-w-0 [&::-ms-reveal]:hidden' placeholder={placeholder} autoCapitalize='none' spellCheck={false} />
        <InputGroup.Suffix className='border-s-0 px-0.5'>
          <Button
            type='button'
            variant='ghost'
            size='sm'
            isIconOnly
            className='size-10 shrink-0 text-muted'
            aria-label={t(visible ? '隐藏{{label}}' : '显示{{label}}', { label })}
            onPress={() => setVisible((current) => !current)}
          >
            {visible ? <EyeOff aria-hidden className='size-4' /> : <Eye aria-hidden className='size-4' />}
          </Button>
        </InputGroup.Suffix>
      </InputGroup>
    </TextField>
  )
}

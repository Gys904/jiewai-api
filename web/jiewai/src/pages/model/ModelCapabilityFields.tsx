import { useId } from 'react'
import { Checkbox, CheckboxGroup, Label, Radio, RadioGroup, Switch } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import type { ModelCapabilities, ModelModality, ReasoningEffort } from '../../api/modelManagement'

const modalities = ['text', 'image', 'audio'] as const
const modalityLabels: Record<ModelModality, string> = { text: '文本', image: '图像', audio: '音频' }
const efforts = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'] as const
const reasoningModes = [
  ['unmarked', '未标注'],
  ['not-adjustable', '无可调档位'],
  ['allowed', '指定可选档位'],
] as const

export type ModelCapabilityDraft = Omit<Required<ModelCapabilities>, 'reasoning_efforts'> & {
  reasoning_efforts: ReasoningEffort[] | 'not-adjustable' | null
}

function CapabilityChoices<Value extends string>({ label, options, value, isDisabled, onChange, labelFor }: {
  label: string
  options: readonly Value[]
  value: Value[]
  isDisabled: boolean
  onChange: (selected: Value[]) => void
  labelFor?: (option: Value) => string
}) {
  return (
    <CheckboxGroup
      aria-label={label} className='**:data-[slot=checkbox]:mt-0' value={value} isDisabled={isDisabled}
      onChange={(selected) => onChange(options.filter((option) => selected.includes(option)))}
    >
      <div className='flex flex-wrap gap-x-4 gap-y-1'>
        {options.map((option) => (
          <Checkbox key={option} value={option}>
            <Checkbox.Content className='gap-2'>
              <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
              {labelFor ? labelFor(option) : option}
            </Checkbox.Content>
          </Checkbox>
        ))}
      </div>
    </CheckboxGroup>
  )
}

function ModalityField({ label, value, pending, onChange }: {
  label: string
  value: ModelModality[] | null
  pending: boolean
  onChange: (selected: ModelModality[] | null) => void
}) {
  const { t } = useTranslation()
  const statusId = useId()
  const status = value === null ? t('未标注') : value.length === 0 ? t('无支持的模态') : undefined
  return (
    <fieldset className='min-w-0 space-y-1.5'>
      <legend className='pb-1 text-sm font-medium'>{label}</legend>
      <div className='flex flex-wrap items-center gap-x-3 gap-y-1'>
        <Checkbox
          isSelected={value !== null} isDisabled={pending} aria-describedby={status ? statusId : undefined}
          onChange={(selected) => onChange(selected ? [] : null)}
        >
          <Checkbox.Content className='gap-2'>
            <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
            {t('标注模态')}
          </Checkbox.Content>
        </Checkbox>
        <span id={statusId} className='text-xs text-muted' aria-live='polite'>{status}</span>
      </div>
      <CapabilityChoices
        label={label} options={modalities} value={value ?? []} isDisabled={pending || value === null}
        onChange={onChange} labelFor={(modality) => t(modalityLabels[modality])}
      />
    </fieldset>
  )
}

export function ModelCapabilityFields({ value, onChange, pending, retargeting, verifiedChatLevels = [], translatableChatLevels }: {
  value: ModelCapabilityDraft
  onChange: (draft: ModelCapabilityDraft) => void
  pending: boolean
  retargeting: boolean
  verifiedChatLevels?: ReasoningEffort[]
  translatableChatLevels: ReasoningEffort[]
}) {
  const { t } = useTranslation()
  const headingId = useId()
  const chatDescriptionId = useId()
  const reasoning = value.reasoning_efforts
  const mode = reasoning === null ? 'unmarked' : reasoning === 'not-adjustable' ? 'not-adjustable' : 'allowed'
  const setReasoning = (selected: ModelCapabilityDraft['reasoning_efforts']) => onChange({ ...value, reasoning_efforts: selected })

  return (
    <section aria-labelledby={headingId} className='flex min-w-0 flex-col gap-3 rounded-xl border border-separator p-3'>
      <div className='space-y-1'>
        <h3 id={headingId} className='text-sm font-semibold'>{t('模型能力')}</h3>
        <p className='text-xs text-muted'>
          {t(retargeting ? '更换上游模型会清除原有能力标注和转换设置。保存后重新打开即可标注新模型。' : '能力标注不会启用 API 或改变价格。')}
        </p>
      </div>
      {!retargeting && (
        <>
          <div className='grid gap-3 sm:grid-cols-2'>
            <ModalityField label={t('输入模态')} value={value.input_modalities} pending={pending}
              onChange={(input_modalities) => onChange({ ...value, input_modalities })} />
            <ModalityField label={t('输出模态')} value={value.output_modalities} pending={pending}
              onChange={(output_modalities) => onChange({ ...value, output_modalities })} />
          </div>
          <div className='space-y-1.5 border-t border-separator pt-3'>
            <RadioGroup
              orientation='horizontal' className='gap-x-4 gap-y-1' isDisabled={pending} value={mode}
              onChange={(choice) => {
                if (choice !== mode) setReasoning(choice === 'allowed' ? [] : choice === 'not-adjustable' ? choice : null)
              }}
            >
              <Label className='w-full'>{t('推理档位')}</Label>
              {reasoningModes.map(([choice, label]) => (
                <Radio key={choice} value={choice}>
                  <Radio.Content className='gap-2'>
                    <Radio.Control className='rounded-full'><Radio.Indicator className='before:rounded-full' /></Radio.Control>
                    {t(label)}
                  </Radio.Content>
                </Radio>
              ))}
            </RadioGroup>
            {Array.isArray(reasoning) && (
              <>
                <CapabilityChoices label={t('可选推理档位')} options={efforts} value={reasoning} isDisabled={pending} onChange={setReasoning} />
                {reasoning.length === 0 && <p className='text-xs text-muted'>{t('请至少选择一个推理档位。')}</p>}
              </>
            )}
          </div>
          {verifiedChatLevels.length > 0 && (
            <div className='space-y-1 border-t border-separator pt-3'>
              <Switch
                size='sm' aria-describedby={chatDescriptionId} isSelected={value.translate_chat_reasoning}
                isDisabled={pending || translatableChatLevels.length === 0}
                onChange={(translate_chat_reasoning) => onChange({ ...value, translate_chat_reasoning })}
              >
                <Switch.Content className='gap-2'>
                  <Switch.Control><Switch.Thumb /></Switch.Control>
                  <Label>{t('Gemini Chat 推理档位转译')}</Label>
                </Switch.Content>
              </Switch>
              <p id={chatDescriptionId} className='text-xs text-muted' aria-live='polite'>
                {t('默认关闭。开启后，指定档位的 Chat 请求不会回退到会丢弃档位的渠道。')}{' '}
                {translatableChatLevels.length > 0
                  ? t('当前可转译的档位：{{value}}。', { value: translatableChatLevels.join(', ') })
                  : t('请先标注至少一个已验证档位（{{value}}）。', { value: verifiedChatLevels.join(', ') })}
              </p>
            </div>
          )}
        </>
      )}
    </section>
  )
}

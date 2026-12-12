import { useMemo, useState } from 'react'
import { Button, ComboBox, Description, Input, Label, ListBox, Radio, RadioGroup, Tag, TagGroup } from '@heroui/react'
import { useTranslation } from 'react-i18next'
import type { TokenModelAuthorization, TokenModelOptions } from '../../api/token'
import type { Token } from '../../types/api'

const scopes = [
  { value: 'all', label: '全部可用模型', description: '允许使用账号当前和以后可用的全部模型。' },
  { value: 'groups', label: '按模型分组选择', description: '授权名单在保存时固定，之后修改分组不会影响此令牌。' },
  { value: 'models', label: '指定模型', description: '仅允许使用所选模型。' },
] as const

type TokenModelScope = TokenModelAuthorization['model_scope']

export interface ModelPermissionDraft {
  scope: TokenModelScope | null
  groupIds: number[]
  modelNames: string[]
}

export type ModelCatalog = TokenModelOptions | 'failed' | null

type GroupPreview = { names: string[]; saved: boolean }

interface ResolvedModelPermission {
  change?: TokenModelAuthorization
  error?: string
  preview?: GroupPreview
}

export function createModelPermissionDraft(token: Token | null): ModelPermissionDraft {
  const groupIds = [...new Set(token?.model_group_ids)]
  return {
    scope: groupIds.length > 0 ? 'groups' : token?.models ? 'models' : token ? 'all' : null,
    groupIds,
    modelNames: [...new Set(token?.models?.split(',').filter(Boolean))],
  }
}

function sameSelection<T>(left: T[], right: T[]) {
  if (left.length !== right.length) return false
  const keys = new Set(right)
  return left.every((key) => keys.has(key))
}

const isSelectableModel = (name: string) => name.trim() !== '' && !name.includes(',')

export function resolveModelPermission(
  draft: ModelPermissionDraft, original: Token | null, catalog: ModelCatalog,
): ResolvedModelPermission {
  const saved = createModelPermissionDraft(original)
  if (!draft.scope) return { error: '请选择一种模型权限。' }
  if (draft.scope === 'all') {
    return saved.scope === 'all' ? {} : { change: { model_scope: 'all' } }
  }
  // Group membership may have changed; only a new selection replaces the token's frozen whitelist.
  if (draft.scope === 'groups' && saved.scope === 'groups' && sameSelection(draft.groupIds, saved.groupIds)) {
    return { preview: { names: saved.modelNames, saved: true } }
  }
  if (draft.scope === 'models' && saved.scope === 'models' && sameSelection(draft.modelNames, saved.modelNames)) return {}

  if (catalog === 'failed') return { error: '请重新加载模型选项后再修改权限。' }
  if (!catalog) return { error: '请等待模型选项加载完成。' }
  if (draft.scope === 'groups') {
    if (!draft.groupIds.length) return { error: '请至少选择一个模型分组。' }
    const groups = new Map(catalog.groups.map((group) => [group.id, group]))
    const selectedGroups = draft.groupIds.map((id) => groups.get(id))
    if (selectedGroups.some((group) => !group)) return { error: '修改权限前，请移除当前不可选的分组。' }
    const names = [...new Set(selectedGroups.flatMap((group) => group?.model_names ?? []))].sort()
    if (!names.length) return { error: '所选分组没有可授权的模型。' }
    return {
      change: { model_scope: 'groups', model_group_ids: draft.groupIds, expected_models: names },
      preview: { names, saved: false },
    }
  }

  if (!draft.modelNames.length) return { error: '请至少选择一个模型。' }
  const allowed = new Set([...catalog.models.filter(isSelectableModel), ...saved.modelNames])
  if (draft.modelNames.some((name) => !isSelectableModel(name) || !allowed.has(name))) {
    return { error: '有新选模型已不可用，请移除后重试。' }
  }
  return { change: { model_scope: 'models', models: draft.modelNames.join(',') } }
}

interface PickerProps<K extends string | number> {
  options: ReadonlyMap<K, string>
  selected: K[]
  onChange: (selected: K[]) => void
  getMissingLabel: (key: K) => string
  label: string
  searchLabel: string
  expandLabel: string
  selectedLabel: string
  noMatches: string
  noOptions: string
  isReady: boolean
  isDisabled: boolean
}

function PermissionPicker<K extends string | number>({
  options, selected, onChange, getMissingLabel, label, searchLabel, expandLabel, selectedLabel,
  noMatches, noOptions, isReady, isDisabled,
}: PickerProps<K>) {
  const [query, setQuery] = useState('')
  return (
    <ComboBox
      allowsEmptyCollection
      fullWidth
      isDisabled={isDisabled || !isReady}
      selectionMode='multiple'
      value={selected}
      inputValue={query}
      onInputChange={setQuery}
      defaultFilter={(text, input) => text.toLowerCase().includes(input.trim().toLowerCase())}
      onChange={(keys) => {
        const next = [
          ...selected.filter((key) => !options.has(key)),
          ...(keys as K[]).filter((key) => options.has(key)),
        ]
        if (sameSelection(next, selected)) return
        onChange(next)
        setQuery('')
      }}
    >
      <Label>{label}</Label>
      <ComboBox.InputGroup>
        <Input placeholder={searchLabel} />
        <ComboBox.Trigger aria-label={expandLabel} />
      </ComboBox.InputGroup>
      {selected.length > 0 && (
        <ComboBox.Value>
          {() => (
            <TagGroup
              aria-label={selectedLabel}
              size='sm'
              disabledKeys={isDisabled ? selected : undefined}
              onRemove={(keys) => onChange(selected.filter((key) => !keys.has(key)))}
            >
              <TagGroup.List>
                {selected.map((key) => {
                  const text = options.get(key) ?? getMissingLabel(key)
                  return <Tag key={key} id={key} textValue={text} className='max-w-full'><span className='min-w-0 wrap-anywhere'>{text}</span></Tag>
                })}
              </TagGroup.List>
            </TagGroup>
          )}
        </ComboBox.Value>
      )}
      {isReady && options.size === 0 && <Description>{noOptions}</Description>}
      <ComboBox.Popover>
        <ListBox selectionMode='multiple' className='max-h-56' renderEmptyState={() => <p className='p-2 text-sm text-muted'>{noMatches}</p>}>
          {Array.from(options, ([key, text]) => (
            <ListBox.Item key={key} id={key} textValue={text}>
              <span className='min-w-0 wrap-anywhere'>{text}</span>
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
        </ListBox>
      </ComboBox.Popover>
    </ComboBox>
  )
}

export function TokenModelPermissions({ draft, catalog, preview, onChange, onReload, isDisabled }: {
  draft: ModelPermissionDraft
  catalog: ModelCatalog
  preview?: GroupPreview
  onChange: (draft: ModelPermissionDraft) => void
  onReload: () => void
  isDisabled: boolean
}) {
  const { t } = useTranslation()
  const options = catalog === 'failed' ? null : catalog
  const groups = useMemo(() => new Map<number, string>(options?.groups.map(({ id, name }) => [id, name])), [options])
  const models = useMemo(() => new Map<string, string>(options?.models.filter(isSelectableModel).map((name) => [name, name])), [options])
  const scope = scopes.find(({ value }) => value === draft.scope)
  const restricted = draft.scope === 'groups' || draft.scope === 'models'

  return (
    <div className='flex min-w-0 flex-col gap-2'>
      <RadioGroup
        name='model_scope'
        orientation='horizontal'
        className='gap-x-4 gap-y-2'
        isRequired
        validationBehavior='aria'
        isDisabled={isDisabled}
        value={draft.scope}
        onChange={(choice) => {
          const next = scopes.find(({ value }) => value === choice)
          if (next) onChange({ ...draft, scope: next.value })
        }}
      >
        <Label className='w-full'>{t('模型权限')}</Label>
        {scopes.map(({ value, label }) => (
          <Radio key={value} value={value}>
            <Radio.Content>
              <Radio.Control className='rounded-full'><Radio.Indicator className='before:rounded-full' /></Radio.Control>
              {t(label)}
            </Radio.Content>
          </Radio>
        ))}
        <Description className='w-full'>{t(scope?.description ?? '每个令牌只能选择一种模型权限。')}</Description>
      </RadioGroup>
      {draft.scope === 'groups' && (
        <PermissionPicker
          options={groups}
          selected={draft.groupIds}
          onChange={(groupIds) => onChange({ ...draft, groupIds })}
          getMissingLabel={(id) => t(options ? '当前不可选的分组 #{{id}}' : '分组 #{{id}}', { id })}
          label={t('模型分组')}
          searchLabel={t('搜索模型分组')}
          expandLabel={t('展开模型分组选项')}
          selectedLabel={t('已选模型分组')}
          noMatches={t('没有匹配的模型分组')}
          noOptions={t('当前账号没有可选的模型分组。')}
          isReady={!!options}
          isDisabled={isDisabled}
        />
      )}
      {draft.scope === 'models' && (
        <PermissionPicker
          options={models}
          selected={draft.modelNames}
          onChange={(modelNames) => onChange({ ...draft, modelNames })}
          getMissingLabel={(name) => options ? t('{{name}}（当前不可选）', { name }) : name}
          label={t('可用模型')}
          searchLabel={t('搜索模型')}
          expandLabel={t('展开模型选项')}
          selectedLabel={t('已选模型')}
          noMatches={t('没有匹配的模型')}
          noOptions={t('当前账号没有可选模型。')}
          isReady={!!options}
          isDisabled={isDisabled}
        />
      )}
      {preview && (
        <div className='min-w-0 rounded-lg border border-separator p-2.5'>
          <p role='status' className='text-sm font-medium'>
            {t(preview.saved ? '已保存 {{count}} 个授权模型' : '将授权 {{count}} 个模型', { count: preview.names.length })}
          </p>
          {preview.names.length > 0 && (
            <ul className='mt-1 grid max-h-28 list-inside list-disc gap-1 overflow-y-auto text-xs text-muted sm:grid-cols-2'>
              {preview.names.map((name) => <li key={name} className='min-w-0 wrap-anywhere'>{name}</li>)}
            </ul>
          )}
        </div>
      )}
      {catalog === 'failed' || restricted ? (
        <div className='flex flex-wrap items-center justify-between gap-x-2 gap-y-1'>
          {catalog === 'failed' && <p role='status' className='text-xs text-muted'>{t('无法加载模型选项。')}</p>}
          {catalog === null && <p role='status' className='text-xs text-muted'>{t('正在加载模型选项…')}</p>}
          {catalog !== null && (
            <Button type='button' className='ms-auto' variant='ghost' size='sm' isDisabled={isDisabled} onPress={onReload}>
              {t(catalog === 'failed' ? '重新加载' : '刷新模型选项')}
            </Button>
          )}
        </div>
      ) : null}
    </div>
  )
}

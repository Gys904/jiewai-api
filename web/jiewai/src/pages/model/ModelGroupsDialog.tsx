import { useId, useState, type SyntheticEvent } from 'react'
import { Button, Checkbox, Form, Input, Label, Modal, TextField, toast } from '@heroui/react'
import { Pencil, Plus, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '../../api/client'
import { createModelGroup, deleteModelGroup, updateModelGroup, type ManagedModel, type ModelGroup } from '../../api/modelManagement'
import { DataTable as Table, DataTablePagination } from '../../components/common/DataTable'
import { PendingButton } from '../../components/common/PendingButton'
import { SearchInput } from '../../components/common/SearchFilters'
import { TableEmptyState } from '../../components/common/TableEmptyState'
import { AdminConfirm } from '../user/AdminControls'
import { ADMIN_PAGE_SIZE } from '../user/useAdminList'

type GroupDraft = {
  original?: ModelGroup
  name: string
  members: Set<string>
}

function GroupMembersField({ names, members, disabled, onChange }: {
  names: string[]
  members: ReadonlySet<string>
  disabled: boolean
  onChange: (names: string[], selected: boolean) => void
}) {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const [keyword, setKeyword] = useState('')
  const [page, setPage] = useState(0)
  const [pageSize, setPageSize] = useState(ADMIN_PAGE_SIZE)
  const matching = keyword ? names.filter((name) => name.toLowerCase().includes(keyword)) : names
  const lastPage = Math.max(0, Math.ceil(matching.length / pageSize) - 1)
  const currentPage = Math.min(page, lastPage)
  const visible = matching.slice(currentPage * pageSize, (currentPage + 1) * pageSize)
  const matchingMembers = matching.filter((name) => members.has(name)).length
  const memberCount = keyword ? names.filter((name) => members.has(name)).length : matchingMembers
  const selectAllLabel = t(keyword ? '选择全部匹配模型' : '选择全部模型')

  return (
    <div className='flex w-full min-w-0 flex-col gap-3'>
      {names.length > 0 && (
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <SearchInput
            placeholder={t('搜索对外模型名')} className='w-full sm:w-48 sm:max-w-80 sm:grow'
            value={search} onChange={setSearch} isDisabled={disabled}
            onSearch={(value) => {
              setSearch(value)
              setKeyword(value.toLowerCase())
              setPage(0)
            }}
          />
          <p className='text-xs text-muted'>{t('已选择 {{value}} 个模型', { value: memberCount })}</p>
        </div>
      )}
      <Table>
        <Table.ScrollContainer>
          <Table.Content className='table-fixed' aria-label={t('分组成员')}>
            <Table.Header>
              <Table.Column isRowHeader className='px-3'>
                <Checkbox
                  slot={null} isDisabled={disabled || matching.length === 0}
                  isSelected={matching.length > 0 && matchingMembers === matching.length}
                  isIndeterminate={matchingMembers > 0 && matchingMembers < matching.length}
                  onChange={(selected) => onChange(matching, selected)}
                >
                  <Checkbox.Content>
                    <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
                    {selectAllLabel}
                  </Checkbox.Content>
                </Checkbox>
              </Table.Column>
            </Table.Header>
            <Table.Body renderEmptyState={() => (
              <TableEmptyState
                title={t(keyword ? '没有匹配的模型' : '暂无可加入分组的模型')}
                description={t(keyword ? '试试更换关键词或清除搜索。' : '导入模型后即可将其加入分组。')}
              />
            )}>
              {visible.map((name) => (
                <Table.Row key={name} id={name}>
                  <Table.Cell className='min-w-0 px-3'>
                    <Checkbox
                      slot={null} className='w-full min-w-0' isSelected={members.has(name)} isDisabled={disabled}
                      onChange={(selected) => onChange([name], selected)}
                    >
                      <Checkbox.Content className='w-full min-w-0'>
                        <Checkbox.Control className='shrink-0'><Checkbox.Indicator /></Checkbox.Control>
                        <span className='min-w-0 truncate' title={name}>{name}</span>
                      </Checkbox.Content>
                    </Checkbox>
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
        {matching.length > 0 && (
          <DataTablePagination
            label={t('分组成员分页')} page={currentPage} maxPage={lastPage} lastPage={lastPage}
            pageSize={pageSize} isDisabled={disabled} onPageChange={setPage}
            onPageSizeChange={(size) => {
              setPageSize(size)
              setPage(0)
            }}
          />
        )}
      </Table>
    </div>
  )
}

export function ModelGroupsDialog({ groups, models, onClose, onSaved }: {
  groups: ModelGroup[]
  models: ManagedModel[]
  onClose: () => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const formId = useId()
  const [draft, setDraft] = useState<GroupDraft>()
  const [deleteTarget, setDeleteTarget] = useState<ModelGroup>()
  const [pending, setPending] = useState(false)
  const names = [...new Set(models.map((model) => model.name))].sort((first, second) => first.localeCompare(second))
  const title = draft ? (draft.original ? '编辑模型分组' : '新建模型分组') : '模型分组'
  const canClose = !pending && !deleteTarget

  const beginEdit = (original?: ModelGroup) => {
    setDraft({ original, name: original?.name ?? '', members: new Set(original?.model_names) })
  }

  const updateMembers = (names: string[], selected: boolean) => {
    setDraft((current) => {
      if (!current) return current
      const members = new Set(current.members)
      for (const name of names) {
        if (selected) members.add(name)
        else members.delete(name)
      }
      return { ...current, members }
    })
  }

  const saveChange = async (operation: () => Promise<unknown>, success: string, failure: string) => {
    if (pending) return
    setPending(true)
    try {
      await operation()
    } catch (error) {
      toast.danger(t(error instanceof Error && error.message ? error.message : failure))
      if (error instanceof ApiError && (error.status === 404 || error.status === 409)) {
        setDeleteTarget(undefined)
        onSaved()
      }
      return
    } finally {
      setPending(false)
    }
    toast.success(t(success))
    onSaved()
    onClose()
  }

  const submit = (event: SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (!draft || pending) return
    const name = draft.name.trim()
    if (!name || /\p{Cc}/u.test(draft.name) || Array.from(name).length > 64) {
      toast.danger(t('请输入不含控制字符的分组名称，最多 64 个字符。'))
      return
    }
    const body = { name, model_names: names.filter((modelName) => draft.members.has(modelName)) }
    const original = draft.original
    if (original) {
      void saveChange(
        () => updateModelGroup(original.id, { ...body, expected_version: original.version }),
        '模型分组已保存。', '保存模型分组失败，请重试。',
      )
    } else {
      void saveChange(() => createModelGroup(body), '模型分组已创建。', '保存模型分组失败，请重试。')
    }
  }

  return (
    <Modal.Backdrop
      isOpen isDismissable={canClose} isKeyboardDismissDisabled={!canClose}
      onOpenChange={(open) => { if (!open && canClose) onClose() }}
    >
      <Modal.Container size='lg' scroll='inside'>
        <Modal.Dialog>
          <Modal.CloseTrigger aria-label={t('关闭')} isDisabled={!canClose} />
          <Modal.Header className='shrink-0'>
            <Modal.Heading>{t(title)}</Modal.Heading>
            {!draft && <p className='mt-1 text-sm text-muted'>{t('一个模型可以加入多个分组。')}</p>}
          </Modal.Header>
          <Modal.Body className='min-w-0'>
            {draft ? (
              <Form className='flex min-w-0 flex-col gap-4' id={formId} onSubmit={submit} validationBehavior='aria'>
                <TextField
                  className='w-full' isRequired isDisabled={pending} value={draft.name}
                  onChange={(name) => setDraft((current) => current && { ...current, name })}
                >
                  <Label>{t('分组名称')}</Label>
                  <Input autoComplete='off' autoFocus />
                </TextField>
                <GroupMembersField names={names} members={draft.members} disabled={pending} onChange={updateMembers} />
              </Form>
            ) : groups.length > 0 ? (
              <ul className='min-w-0 divide-y divide-separator overflow-hidden rounded-xl border border-border'>
                {groups.map((group) => (
                  <li key={group.id} className='flex min-w-0 items-center gap-2 px-3 py-2.5'>
                    <div className='min-w-0 flex-1'>
                      <p className='truncate text-sm font-medium' title={group.name}>{group.name}</p>
                      <p className='text-xs text-muted'>{t('{{value}} 个模型', { value: group.model_names.length })}</p>
                    </div>
                    <Button
                      type='button' variant='ghost' size='sm' isIconOnly isDisabled={pending}
                      aria-label={t('编辑分组 {{value}}', { value: group.name })} onPress={() => beginEdit(group)}
                    >
                      <Pencil aria-hidden className='size-4' />
                    </Button>
                    <Button
                      type='button' variant='ghost' size='sm' isIconOnly isDisabled={pending}
                      aria-label={t('删除分组 {{value}}', { value: group.name })} onPress={() => setDeleteTarget(group)}
                    >
                      <Trash2 aria-hidden className='size-4' />
                    </Button>
                  </li>
                ))}
              </ul>
            ) : (
              <p role='status' className='rounded-xl border border-border px-4 py-8 text-center text-sm text-muted'>{t('暂无模型分组')}</p>
            )}
          </Modal.Body>
          <Modal.Footer className='shrink-0'>
            {draft ? (
              <>
                <Button variant='tertiary' isDisabled={pending} onPress={() => setDraft(undefined)}>{t('返回列表')}</Button>
                <PendingButton type='submit' form={formId} isPending={pending}>
                  {t(draft.original ? '保存' : '新建分组')}
                </PendingButton>
              </>
            ) : (
              <>
                <Button variant='tertiary' isDisabled={!canClose} onPress={onClose}>{t('关闭')}</Button>
                <Button isDisabled={!canClose} onPress={() => beginEdit()}>
                  <Plus aria-hidden className='size-4' />{t('新建分组')}
                </Button>
              </>
            )}
          </Modal.Footer>
          {deleteTarget && (
            <AdminConfirm
              title={t('删除模型分组？')}
              description={t('分组「{{value}}」及其成员关系将被移除。', { value: deleteTarget.name })}
              action={t('删除')} danger pending={pending}
              onClose={() => { if (!pending) setDeleteTarget(undefined) }}
              onConfirm={() => {
                void saveChange(
                  () => deleteModelGroup(deleteTarget.id, deleteTarget.version),
                  '模型分组已删除。', '删除模型分组失败，请重试。',
                )
              }}
            />
          )}
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  )
}

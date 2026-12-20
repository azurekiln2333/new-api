/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { Plus, Trash2 } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { getMultiKeyStatusConfig } from '../../lib/multi-key-utils'
import type {
  BatchCreateConcurrencyGroupItem,
  KeyConcurrencyGroup,
  KeyStatus,
} from '../../types'
import { MultiKeyConcurrencyGroupPicker } from './multi-key-concurrency-group-picker'

export type ConcurrencyGroupChange = {
  action:
    | 'create_concurrency_group'
    | 'update_concurrency_group'
    | 'delete_concurrency_group'
    | 'batch_create_concurrency_groups'
  group_id?: string
  name?: string
  max_concurrent_requests?: number
  confirm_assigned?: boolean
  key_entry_ids?: string[]
  // create/update/batch concurrency groups: credentials appended into the pool
  // in the same transaction. Each entry becomes one new Key allocation.
  append_keys?: { key: string }[]
  concurrency_groups?: BatchCreateConcurrencyGroupItem[]
}

type GroupDraft = {
  key: string
  /** Set only while editing an existing group. */
  id?: string
  name: string
  limit: string
  members: string[]
  append: string
}

const maxConcurrencyLimit = 1000000

/** One credential per nonblank line; the server trims and validates each. */
function parseAppendKeys(value: string): string[] {
  return value
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line !== '')
}

function duplicateGroupName(
  value: string,
  groups: KeyConcurrencyGroup[],
  editingID?: string
): boolean {
  const name = value.trim()
  if (name === '') return false
  return groups.some((group) => group.id !== editingID && group.name === name)
}

function validGroupName(
  value: string,
  groups: KeyConcurrencyGroup[],
  editingID?: string
): boolean {
  const name = value.trim()
  return (
    name !== '' &&
    [...name].length <= 64 &&
    !name.includes('\0') &&
    !duplicateGroupName(name, groups, editingID)
  )
}

function validLimit(value: string): boolean {
  const parsed = Number(value)
  return (
    /^\d+$/.test(value) &&
    Number.isSafeInteger(parsed) &&
    parsed >= 1 &&
    parsed <= maxConcurrencyLimit
  )
}

function emptyDraft(key: string): GroupDraft {
  return { key, name: '', limit: '10', members: [], append: '' }
}

function batchOwnerConflict(rows: GroupDraft[]): boolean {
  const owner = new Map<string, string>()
  for (const row of rows) {
    for (const id of row.members) {
      const previous = owner.get(id)
      if (previous !== undefined && previous !== row.key) return true
      owner.set(id, row.key)
    }
  }
  return false
}

function dedupe(values: string[]): string[] {
  return [...new Set(values)]
}

/**
 * Members of one group while editing it. The list shows only this group's Keys,
 * each removable in place; adding existing Keys is an explicit, cancellable
 * step that reuses the shared picker over the channel's other Keys, so saving
 * an edit can never move a Key the operator did not choose. A failed Key load
 * leaves the saved membership untouched and the removal actions usable until a
 * retry succeeds.
 */
function MultiKeyConcurrencyGroupMembers(props: {
  editor: GroupDraft
  groups: KeyConcurrencyGroup[]
  keys: KeyStatus[]
  keysLoading: boolean
  keysError: string | null
  disabled: boolean
  adding: boolean
  pending: string[]
  onPendingChange: (pending: string[]) => void
  onStartAdding: () => void
  onCancelAdding: () => void
  onConfirmAdding: () => void
  onRemove: (id: string) => void
}) {
  const { t } = useTranslation()
  const memberSet = useMemo(
    () => new Set(props.editor.members),
    [props.editor.members]
  )
  const keysByID = useMemo(() => {
    const byID = new Map<string, KeyStatus>()
    for (const key of props.keys) {
      if (typeof key.id === 'string' && key.id !== '') byID.set(key.id, key)
    }
    return byID
  }, [props.keys])
  // Keys that may still join this group: every live allocation of the channel
  // that is not already a member. Another group's member is selectable and
  // keeps its ownership hint, so moving it stays an explicit decision.
  const available = useMemo(
    () =>
      props.keys.filter(
        (key) =>
          typeof key.id === 'string' && key.id !== '' && !memberSet.has(key.id)
      ),
    [props.keys, memberSet]
  )

  return (
    <div className='min-w-0 space-y-2' data-testid='concurrency-group-members'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <span className='text-sm font-medium'>{t('Keys in this group')}</span>
        <span className='text-muted-foreground text-xs tabular-nums'>
          {props.editor.members.length}
        </span>
      </div>
      {props.keysError !== null && (
        <p className='text-destructive text-xs' role='alert'>
          {props.keysError}
        </p>
      )}
      {props.editor.members.length === 0 ? (
        <p className='text-muted-foreground rounded-md border px-3 py-2 text-sm'>
          {t('No Keys in this group')}
        </p>
      ) : (
        <ul
          className='max-h-56 min-w-0 space-y-1 overflow-x-hidden overflow-y-auto rounded-md border p-1'
          data-testid='concurrency-group-member-list'
        >
          {props.editor.members.map((id) => {
            const key = keysByID.get(id)
            // A Key deleted elsewhere stays listed by its stable id so the
            // operator can still retire it deliberately.
            const label = key?.name || key?.remark || key?.key_preview || id
            const status = key ? getMultiKeyStatusConfig(key.status).label : ''
            return (
              <li
                key={id}
                className='flex min-w-0 items-center gap-2 rounded-sm px-2 py-1.5 text-sm'
              >
                <span className='min-w-0 flex-1 truncate'>
                  <span className='font-medium'>{label}</span>
                  {status !== '' && (
                    <>
                      {' · '}
                      <span className='text-muted-foreground'>{t(status)}</span>
                    </>
                  )}
                </span>
                <Button
                  type='button'
                  size='sm'
                  variant='ghost'
                  disabled={props.disabled}
                  aria-label={t('Remove {{name}} from this group', {
                    name: label,
                  })}
                  onClick={() => props.onRemove(id)}
                >
                  <Trash2 className='size-3.5' aria-hidden />
                  {t('Remove')}
                </Button>
              </li>
            )
          })}
        </ul>
      )}
      {props.adding ? (
        <div className='min-w-0 space-y-2 rounded-md border p-2'>
          <MultiKeyConcurrencyGroupPicker
            keys={available}
            groups={props.groups}
            selected={props.pending}
            loading={props.keysLoading}
            error={props.keysError}
            disabled={props.disabled}
            onChange={props.onPendingChange}
          />
          <div className='flex flex-wrap justify-end gap-2'>
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={props.disabled}
              onClick={props.onCancelAdding}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='button'
              size='sm'
              disabled={
                props.disabled ||
                props.keysLoading ||
                props.keysError !== null ||
                props.pending.length === 0
              }
              onClick={props.onConfirmAdding}
            >
              {t('Add {{count}} Keys', { count: props.pending.length })}
            </Button>
          </div>
        </div>
      ) : (
        <Button
          type='button'
          size='sm'
          variant='outline'
          disabled={
            props.disabled || props.keysLoading || available.length === 0
          }
          onClick={props.onStartAdding}
        >
          <Plus className='size-3.5' aria-hidden />
          {t('Add existing Keys')}
        </Button>
      )}
    </div>
  )
}

export function MultiKeyConcurrencyGroups(props: {
  open: boolean
  groups: KeyConcurrencyGroup[]
  keys: KeyStatus[]
  keysLoading: boolean
  keysError: string | null
  canEdit: boolean
  /** The provider accepts static credentials, so new Keys may be appended. */
  canAppend: boolean
  busy: boolean
  stale: boolean
  onOpenChange: (open: boolean) => void
  onSave: (change: ConcurrencyGroupChange) => Promise<boolean>
  onRefresh: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [editor, setEditor] = useState<GroupDraft | null>(null)
  // Editing an existing group lists its members first; adding existing Keys is a
  // separate, cancellable step so a save can never silently swap the membership
  // of a live pool.
  const [addingMembers, setAddingMembers] = useState(false)
  const [pendingAdd, setPendingAdd] = useState<string[]>([])
  const [batchOpen, setBatchOpen] = useState(false)
  const [batchRows, setBatchRows] = useState<GroupDraft[]>([])
  const [deleting, setDeleting] = useState<KeyConcurrencyGroup | null>(null)
  const [rowSequence, setRowSequence] = useState(2)

  const membersOfGroup = (group: KeyConcurrencyGroup): string[] =>
    group.member_key_ids ?? []

  const closeEditor = () => {
    setAddingMembers(false)
    setPendingAdd([])
    setEditor(null)
  }

  const openCreate = () => {
    setAddingMembers(false)
    setPendingAdd([])
    setEditor(emptyDraft('editor'))
  }

  // member_key_ids is the authoritative echo of a group's members, so an edit
  // starts from exactly the saved set. The draft is local: a failed Key reload
  // in the add step cannot rewrite or clear it.
  const openEdit = (group: KeyConcurrencyGroup) => {
    setAddingMembers(false)
    setPendingAdd([])
    setEditor({
      key: 'editor',
      id: group.id,
      name: group.name,
      limit: String(group.max_concurrent_requests),
      members: membersOfGroup(group),
      append: '',
    })
  }

  const openBatch = () => {
    setBatchRows([emptyDraft('row-1'), emptyDraft('row-2')])
    setRowSequence(2)
    setBatchOpen(true)
  }

  const addBatchRow = () => {
    const next = rowSequence + 1
    setRowSequence(next)
    setBatchRows((rows) => [...rows, emptyDraft(`row-${next}`)])
  }

  const editorValid =
    editor !== null &&
    validGroupName(editor.name, props.groups, editor.id) &&
    !addingMembers &&
    validLimit(editor.limit)
  const editorAppendKeys = editor ? parseAppendKeys(editor.append) : []

  const save = async () => {
    if (!editor || !editorValid || props.busy || !props.canEdit) return
    const appendKeys = props.canAppend ? editorAppendKeys : []
    const saved = await props.onSave({
      action: editor.id
        ? 'update_concurrency_group'
        : 'create_concurrency_group',
      ...(editor.id ? { group_id: editor.id } : {}),
      name: editor.name.trim(),
      max_concurrent_requests: Number(editor.limit),
      key_entry_ids: editor.members,
      ...(appendKeys.length > 0
        ? { append_keys: appendKeys.map((key) => ({ key })) }
        : {}),
    })
    if (saved) closeEditor()
  }

  const batchNames = batchRows.map((row) => row.name.trim())
  const nonEmptyNames = batchNames.filter((name) => name !== '')
  const batchHasDuplicateNames =
    new Set(nonEmptyNames).size !== nonEmptyNames.length
  const batchHasExistingName = batchRows.some((row) =>
    duplicateGroupName(row.name, props.groups)
  )
  const batchHasInvalidRow = batchRows.some(
    (row) => !validGroupName(row.name, props.groups) || !validLimit(row.limit)
  )
  const batchValid =
    batchRows.length > 0 &&
    props.groups.length + batchRows.length <= 100 &&
    !batchHasDuplicateNames &&
    !batchHasExistingName &&
    !batchHasInvalidRow &&
    !batchOwnerConflict(batchRows)

  const saveBatch = async () => {
    if (!batchValid || props.busy || !props.canEdit) return
    const saved = await props.onSave({
      action: 'batch_create_concurrency_groups',
      concurrency_groups: batchRows.map((row) => {
        const rowAppendKeys = props.canAppend ? parseAppendKeys(row.append) : []
        return {
          name: row.name.trim(),
          max_concurrent_requests: Number(row.limit),
          key_entry_ids: row.members,
          ...(rowAppendKeys.length > 0
            ? { append_keys: rowAppendKeys.map((key) => ({ key })) }
            : {}),
        }
      }),
    })
    if (saved) {
      setBatchOpen(false)
      setBatchRows([])
    }
  }

  const remove = async (group: KeyConcurrencyGroup, confirmed: boolean) => {
    if (props.busy || !props.canEdit) return
    const saved = await props.onSave({
      action: 'delete_concurrency_group',
      group_id: group.id,
      confirm_assigned: confirmed,
    })
    if (saved) setDeleting(null)
  }

  const updateBatchRow = (key: string, patch: Partial<GroupDraft>) => {
    setBatchRows((rows) =>
      rows.map((row) => (row.key === key ? { ...row, ...patch } : row))
    )
  }

  const removeBatchRow = (key: string) => {
    setBatchRows((rows) => rows.filter((row) => row.key !== key))
  }

  const batchRowConflict = (row: GroupDraft): Set<string> => {
    const claimed = new Set<string>()
    for (const other of batchRows) {
      if (other.key === row.key) continue
      for (const id of other.members) claimed.add(id)
    }
    return claimed
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={(next) => {
        if (!props.busy) props.onOpenChange(next)
      }}
      title={t('Concurrency groups')}
      showCloseButton={false}
      contentClassName='h-[min(80dvh,var(--dialog-available-height))] min-h-0 w-[min(96vw,56rem)] min-w-0 overflow-hidden sm:max-w-[min(96vw,56rem)] [&>div.overscroll-contain]:flex-1 [&>div.overscroll-contain]:overflow-hidden'
      bodyClassName='flex h-full min-h-0 min-w-0 flex-col'
      footer={
        <Button
          variant='outline'
          disabled={props.busy}
          onClick={() => props.onOpenChange(false)}
        >
          {t('Close')}
        </Button>
      }
    >
      <div className='flex min-h-0 min-w-0 flex-1 flex-col gap-3'>
        {/* The toolbar stays outside the scrolling list so the create actions
            never move while an operator reads a long group list. */}
        <div
          className='flex shrink-0 flex-wrap items-center justify-between gap-2 border-b pb-3'
          data-testid='concurrency-group-toolbar'
        >
          <span className='text-sm tabular-nums'>
            {t('{{count}} concurrency groups', { count: props.groups.length })}
          </span>
          <div className='flex flex-wrap items-center gap-2'>
            <Button
              disabled={
                !props.canEdit || props.busy || props.groups.length >= 100
              }
              onClick={openCreate}
            >
              {t('Create concurrency group')}
            </Button>
            <Button
              variant='outline'
              disabled={
                !props.canEdit || props.busy || props.groups.length >= 100
              }
              onClick={openBatch}
            >
              {t('Batch create concurrency groups')}
            </Button>
          </div>
        </div>
        <div
          className='min-h-0 min-w-0 flex-1 overflow-x-hidden overflow-y-auto'
          data-testid='concurrency-group-list'
        >
          <div className='space-y-2'>
            {props.stale && (
              <ErrorState
                className='min-h-0 py-2'
                title={t('Failed to load key status')}
                onRetry={props.onRefresh}
              />
            )}
            {props.groups.length === 0 ? (
              <EmptyState
                className='min-h-0 py-4'
                title={t('No concurrency groups')}
              />
            ) : (
              <ul className='space-y-2'>
                {props.groups.map((group) => (
                  <li
                    key={group.id}
                    className='flex min-w-0 flex-col gap-2 rounded-md border px-3 py-2 sm:flex-row sm:items-center sm:justify-between'
                  >
                    <span
                      className='min-w-0 flex-1 truncate font-medium'
                      title={group.name}
                    >
                      {group.name}
                    </span>
                    <div className='flex shrink-0 items-center gap-3 text-sm'>
                      <span className='font-mono tabular-nums'>
                        {formatNumber(
                          props.stale ? null : group.current,
                          locale
                        )}
                        {' / '}
                        {formatNumber(group.max_concurrent_requests, locale)}
                      </span>
                      <span className='text-muted-foreground whitespace-nowrap'>
                        {t('{{count}} assigned Keys', {
                          count: group.assigned_keys,
                        })}
                      </span>
                      <span className='text-muted-foreground whitespace-nowrap'>
                        {group.scope === 'cluster'
                          ? t('Cluster')
                          : t('Instance')}
                      </span>
                    </div>
                    <div className='flex shrink-0 items-center gap-1.5'>
                      <Button
                        size='sm'
                        variant='outline'
                        disabled={!props.canEdit || props.busy}
                        onClick={() => openEdit(group)}
                      >
                        {t('Edit')}
                      </Button>
                      <Button
                        size='sm'
                        variant='destructive'
                        disabled={!props.canEdit || props.busy}
                        onClick={() => {
                          if (group.assigned_keys > 0) {
                            setDeleting(group)
                          } else {
                            void remove(group, false)
                          }
                        }}
                      >
                        {t('Delete')}
                      </Button>
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </div>
        </div>
      </div>
      <Dialog
        open={editor !== null}
        onOpenChange={(next) => {
          if (next || props.busy) return
          closeEditor()
        }}
        title={
          editor?.id
            ? t('Edit concurrency group')
            : t('Create concurrency group')
        }
        contentClassName='h-[min(84dvh,var(--dialog-available-height))] min-h-0 w-[min(96vw,56rem)] min-w-0 overflow-hidden sm:max-w-[min(96vw,56rem)] [&>div.overscroll-contain]:flex-1 [&>div.overscroll-contain]:overflow-hidden'
        bodyClassName='flex h-full min-h-0 min-w-0 flex-col'
        footer={
          <>
            <Button
              variant='outline'
              disabled={props.busy}
              onClick={closeEditor}
            >
              {t('Cancel')}
            </Button>
            <Button
              disabled={!editorValid || props.busy || !props.canEdit}
              onClick={() => void save()}
            >
              {t('Save')}
            </Button>
          </>
        }
      >
        {editor && (
          <div className='min-h-0 min-w-0 flex-1 space-y-3 overflow-x-hidden overflow-y-auto'>
            <div className='grid min-w-0 gap-2 sm:grid-cols-2'>
              <div className='min-w-0 space-y-2'>
                <div className='flex items-center justify-between gap-2'>
                  <Label htmlFor='concurrency-group-name'>
                    {t('Group name')}
                  </Label>
                  {duplicateGroupName(editor.name, props.groups, editor.id) && (
                    <span className='text-destructive text-xs whitespace-nowrap'>
                      {t('Group name already exists')}
                    </span>
                  )}
                </div>
                <Input
                  id='concurrency-group-name'
                  value={editor.name}
                  disabled={props.busy}
                  aria-invalid={duplicateGroupName(
                    editor.name,
                    props.groups,
                    editor.id
                  )}
                  onChange={(event) =>
                    setEditor({ ...editor, name: event.target.value })
                  }
                />
              </div>
              <div className='min-w-0 space-y-2'>
                <Label htmlFor='concurrency-group-limit'>
                  {t('Concurrency limit')}
                </Label>
                <Input
                  id='concurrency-group-limit'
                  inputMode='numeric'
                  value={editor.limit}
                  disabled={props.busy}
                  onChange={(event) =>
                    setEditor({ ...editor, limit: event.target.value })
                  }
                />
              </div>
            </div>
            {!editor.id ? (
              <MultiKeyConcurrencyGroupPicker
                keys={props.keys}
                groups={props.groups}
                selected={editor.members}
                loading={props.keysLoading}
                error={props.keysError}
                disabled={props.busy || !props.canEdit}
                onChange={(members) => setEditor({ ...editor, members })}
              />
            ) : (
              <MultiKeyConcurrencyGroupMembers
                editor={editor}
                groups={props.groups}
                keys={props.keys}
                keysLoading={props.keysLoading}
                keysError={props.keysError}
                disabled={props.busy || !props.canEdit}
                adding={addingMembers}
                pending={pendingAdd}
                onPendingChange={setPendingAdd}
                onStartAdding={() => {
                  setPendingAdd([])
                  setAddingMembers(true)
                }}
                onCancelAdding={() => {
                  setPendingAdd([])
                  setAddingMembers(false)
                }}
                onConfirmAdding={() => {
                  if (pendingAdd.length > 0) {
                    setEditor({
                      ...editor,
                      members: dedupe([...editor.members, ...pendingAdd]),
                    })
                  }
                  setPendingAdd([])
                  setAddingMembers(false)
                }}
                onRemove={(id) =>
                  setEditor({
                    ...editor,
                    members: editor.members.filter((value) => value !== id),
                  })
                }
              />
            )}
            {props.canAppend && (
              <div className='min-w-0 space-y-2'>
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <Label htmlFor='concurrency-group-append'>
                    {t('Append new Keys')}
                  </Label>
                  <span className='text-muted-foreground text-xs tabular-nums'>
                    {editorAppendKeys.length}
                  </span>
                </div>
                <Textarea
                  id='concurrency-group-append'
                  rows={3}
                  autoComplete='off'
                  spellCheck={false}
                  value={editor.append}
                  placeholder={t('Paste one Key per line')}
                  disabled={props.busy}
                  onChange={(event) =>
                    setEditor({ ...editor, append: event.target.value })
                  }
                />
              </div>
            )}
          </div>
        )}
      </Dialog>
      <Dialog
        open={batchOpen}
        onOpenChange={(next) => {
          if (!next && !props.busy) setBatchOpen(false)
        }}
        title={t('Batch create concurrency groups')}
        contentClassName='h-[min(84dvh,var(--dialog-available-height))] min-h-0 w-[min(96vw,64rem)] min-w-0 overflow-hidden sm:max-w-[min(96vw,64rem)] [&>div.overscroll-contain]:flex-1 [&>div.overscroll-contain]:overflow-hidden'
        bodyClassName='flex h-full min-h-0 min-w-0 flex-col'
        footer={
          <>
            <Button
              variant='outline'
              disabled={props.busy}
              onClick={() => setBatchOpen(false)}
            >
              {t('Cancel')}
            </Button>
            <Button
              disabled={!batchValid || props.busy || !props.canEdit}
              onClick={() => void saveBatch()}
            >
              {t('Save')}
            </Button>
          </>
        }
      >
        <div className='min-h-0 min-w-0 flex-1 space-y-3 overflow-x-hidden overflow-y-auto'>
          {batchRows.map((row, index) => {
            const claimed = batchRowConflict(row)
            const duplicateName =
              row.name.trim() !== '' &&
              nonEmptyNames.filter((name) => name === row.name.trim()).length >
                1
            const existingName =
              row.name.trim() !== '' &&
              !duplicateName &&
              duplicateGroupName(row.name, props.groups)
            const rowAppendKeys = props.canAppend
              ? parseAppendKeys(row.append)
              : []
            return (
              <fieldset
                key={row.key}
                className='min-w-0 space-y-2 rounded-md border px-3 py-2'
              >
                <legend className='px-1 text-sm'>
                  {t('Concurrency group')} {index + 1}
                </legend>
                <div className='grid min-w-0 gap-2 sm:grid-cols-2'>
                  <div className='min-w-0 space-y-2'>
                    <div className='flex items-center justify-between gap-2'>
                      <Label htmlFor={`batch-group-name-${row.key}`}>
                        {t('Group name')}
                      </Label>
                      {(duplicateName || existingName) && (
                        <span className='text-destructive text-xs whitespace-nowrap'>
                          {duplicateName
                            ? t('Duplicate group name in batch')
                            : t('Group name already exists')}
                        </span>
                      )}
                    </div>
                    <Input
                      id={`batch-group-name-${row.key}`}
                      value={row.name}
                      disabled={props.busy}
                      aria-invalid={duplicateName || existingName}
                      onChange={(event) =>
                        updateBatchRow(row.key, { name: event.target.value })
                      }
                    />
                  </div>
                  <div className='min-w-0 space-y-2'>
                    <Label htmlFor={`batch-group-limit-${row.key}`}>
                      {t('Concurrency limit')}
                    </Label>
                    <Input
                      id={`batch-group-limit-${row.key}`}
                      inputMode='numeric'
                      value={row.limit}
                      disabled={props.busy}
                      onChange={(event) =>
                        updateBatchRow(row.key, { limit: event.target.value })
                      }
                    />
                  </div>
                </div>
                <MultiKeyConcurrencyGroupPicker
                  keys={props.keys}
                  groups={props.groups}
                  selected={row.members}
                  disabledKeyIDs={claimed}
                  loading={props.keysLoading}
                  error={props.keysError}
                  disabled={props.busy || !props.canEdit}
                  onChange={(members) => updateBatchRow(row.key, { members })}
                />
                {props.canAppend && (
                  <div className='min-w-0 space-y-2'>
                    <div className='flex flex-wrap items-center justify-between gap-2'>
                      <Label htmlFor={`batch-append-${row.key}`}>
                        {t('Append new Keys')}
                      </Label>
                      <span className='text-muted-foreground text-xs tabular-nums'>
                        {rowAppendKeys.length}
                      </span>
                    </div>
                    <Textarea
                      id={`batch-append-${row.key}`}
                      rows={2}
                      autoComplete='off'
                      spellCheck={false}
                      value={row.append}
                      placeholder={t('Paste one Key per line')}
                      disabled={props.busy}
                      onChange={(event) =>
                        updateBatchRow(row.key, { append: event.target.value })
                      }
                    />
                  </div>
                )}
                <div className='flex justify-end'>
                  <Button
                    type='button'
                    size='sm'
                    variant='ghost'
                    disabled={props.busy || batchRows.length <= 1}
                    onClick={() => removeBatchRow(row.key)}
                  >
                    <Trash2 className='size-3.5' aria-hidden />
                    {t('Remove')}
                  </Button>
                </div>
              </fieldset>
            )
          })}
          <Button
            type='button'
            variant='outline'
            disabled={
              props.busy || props.groups.length + batchRows.length >= 100
            }
            onClick={addBatchRow}
          >
            <Plus className='size-3.5' aria-hidden />
            {t('Add Row')}
          </Button>
        </div>
      </Dialog>
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(next) => {
          if (!next && !props.busy) setDeleting(null)
        }}
        title={t('Delete concurrency group')}
        desc={t(
          'Assigned Keys return to their saved channel or independent concurrency policy.'
        )}
        confirmText={t('Delete')}
        destructive
        isLoading={props.busy}
        handleConfirm={() => {
          if (deleting) void remove(deleting, true)
        }}
      />
    </Dialog>
  )
}

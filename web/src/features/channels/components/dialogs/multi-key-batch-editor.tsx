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
import { Loader2 } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import { validReplacementSecret } from '../../lib/key-configuration'
import { getMultiKeyStatusConfig } from '../../lib/multi-key-utils'
import type { KeyConcurrencyGroup, KeyStatus } from '../../types'

/** One row's changed fields; absent fields keep the saved value. */
export interface BatchKeyEdit {
  /** Stable allocation ID as a decimal string. */
  id: string
  /** Allocation revision the row was read at; the server rejects a stale one. */
  rev: number
  name?: string
  remark?: string
  /** Replacement secret. Only present when the operator typed a new one. */
  secret?: string
  /** Shared group ID; an empty string leaves the saved group. */
  concurrencyGroupId?: string
}

type RowDraft = {
  /** Saved values the row compares against to decide what changed. */
  savedName: string
  savedRemark: string
  savedGroupId: string
  name: string
  remark: string
  secret: string
  groupId: string
}

const NAME_MAX_LENGTH = 255
const REMARK_MAX_LENGTH = 255

function draftFromKey(key: KeyStatus): RowDraft {
  const savedName = key.name ?? ''
  const savedRemark = key.remark ?? ''
  const savedGroupId = key.concurrency_group_id ?? ''
  return {
    savedName,
    savedRemark,
    savedGroupId,
    name: savedName,
    remark: savedRemark,
    secret: '',
    groupId: savedGroupId,
  }
}

function nameValid(value: string) {
  return [...value].length <= NAME_MAX_LENGTH && !value.includes('\0')
}

function remarkValid(value: string) {
  return [...value].length <= REMARK_MAX_LENGTH && !value.includes('\0')
}

function collectChanges(
  keys: KeyStatus[],
  drafts: Record<string, RowDraft>
): BatchKeyEdit[] {
  const changes: BatchKeyEdit[] = []
  for (const key of keys) {
    const id = key.id
    const rev = key.rev
    if (!id || rev == null) continue
    const draft = drafts[id]
    if (!draft) continue
    const change: BatchKeyEdit = { id, rev }
    let changed = false
    if (draft.name !== draft.savedName) {
      change.name = draft.name
      changed = true
    }
    if (draft.remark !== draft.savedRemark) {
      change.remark = draft.remark
      changed = true
    }
    if (draft.secret.trim() !== '') {
      change.secret = draft.secret.trim()
      changed = true
    }
    // A group is cleared by sending an empty string, so the difference has to
    // travel as an explicit field rather than being dropped as "unset".
    if (draft.groupId !== draft.savedGroupId) {
      change.concurrencyGroupId = draft.groupId
      changed = true
    }
    if (changed) changes.push(change)
  }
  return changes
}

function rowChanged(draft: RowDraft) {
  return (
    draft.name !== draft.savedName ||
    draft.remark !== draft.savedRemark ||
    draft.secret.trim() !== '' ||
    draft.groupId !== draft.savedGroupId
  )
}

export function MultiKeyBatchEditor(props: {
  keys: KeyStatus[]
  groups: KeyConcurrencyGroup[]
  open: boolean
  busy: boolean
  channelType: number
  vertexKeyType?: 'json' | 'api_key'
  canReplaceSecret: boolean
  onOpenChange: (open: boolean) => void
  onSave: (changes: BatchKeyEdit[]) => Promise<boolean>
}) {
  const { t } = useTranslation()
  const [drafts, setDrafts] = useState<Record<string, RowDraft>>({})
  const [saving, setSaving] = useState(false)

  const editableKeys = useMemo(
    () =>
      props.keys.filter(
        (key) =>
          typeof key.id === 'string' &&
          key.id !== '' &&
          typeof key.rev === 'number' &&
          Number.isSafeInteger(key.rev) &&
          key.rev >= 1
      ),
    [props.keys]
  )
  // A reopened dialog starts from the saved values again, so a replacement
  // secret typed in a previous session never survives into a new one.
  const [wasOpen, setWasOpen] = useState(props.open)
  if (props.open !== wasOpen) {
    setWasOpen(props.open)
    if (props.open) setDrafts({})
  }
  const changes = useMemo(
    () => collectChanges(editableKeys, drafts),
    [editableKeys, drafts]
  )
  const rowInvalid = (draft: RowDraft) =>
    !nameValid(draft.name) ||
    !remarkValid(draft.remark) ||
    !validReplacementSecret(
      draft.secret,
      props.channelType,
      props.vertexKeyType
    )
  const hasInvalidRow = editableKeys.some((key) => {
    const draft = drafts[key.id ?? '']
    return !!draft && rowInvalid(draft)
  })
  const disabled = props.busy || saving

  const patchRow = (id: string, patch: Partial<RowDraft>) => {
    setDrafts((previous) => {
      const key = editableKeys.find((item) => item.id === id)
      if (!key) return previous
      const base = previous[id] ?? draftFromKey(key)
      return { ...previous, [id]: { ...base, ...patch } }
    })
  }

  const handleClose = () => {
    if (saving) return
    setDrafts({})
    props.onOpenChange(false)
  }

  const handleSave = async () => {
    if (disabled || hasInvalidRow || changes.length === 0) return
    setSaving(true)
    try {
      const saved = await props.onSave(changes)
      if (saved) {
        // The replacement secret stays in component state only; dropping the
        // drafts on success removes it from memory with the dialog.
        setDrafts({})
        props.onOpenChange(false)
      }
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={(open) => {
        if (!open) {
          handleClose()
          return
        }
        props.onOpenChange(true)
      }}
      title={t('Batch edit Keys')}
      description={t(
        'Edit one row per Key. Only changed fields are saved. Leave the secret blank to keep it.'
      )}
      contentClassName='w-[min(96vw,64rem)] max-w-[min(96vw,64rem)] sm:max-w-[min(96vw,64rem)]'
      bodyClassName='space-y-3'
      footer={
        <>
          <span className='text-muted-foreground mr-auto text-xs tabular-nums'>
            {t('{{count}} Keys will be updated', { count: changes.length })}
          </span>
          <Button variant='outline' onClick={handleClose} disabled={saving}>
            {t('Cancel')}
          </Button>
          <Button
            onClick={handleSave}
            disabled={disabled || hasInvalidRow || changes.length === 0}
          >
            {saving ? (
              <Loader2 className='mr-2 h-4 w-4 animate-spin' aria-hidden />
            ) : null}
            {saving ? t('Saving...') : t('Save Changes')}
          </Button>
        </>
      }
    >
      {editableKeys.length === 0 ? (
        <p className='text-muted-foreground py-8 text-center text-sm'>
          {t('No Keys can be edited')}
        </p>
      ) : (
        <ul className='min-w-0 space-y-2'>
          {editableKeys.map((key) => {
            const id = key.id ?? ''
            const draft = drafts[id] ?? draftFromKey(key)
            const invalid = rowInvalid(draft)
            const status = getMultiKeyStatusConfig(key.status).label
            return (
              <li
                key={id}
                className='min-w-0 rounded-md border p-3'
                data-testid={`batch-key-row-${id}`}
              >
                <div className='text-muted-foreground mb-2 flex min-w-0 flex-wrap items-center gap-2 text-xs'>
                  <span className='font-medium tabular-nums'>
                    {key.index + 1}
                  </span>
                  <span
                    className='min-w-0 flex-1 truncate'
                    title={key.key_preview ?? undefined}
                  >
                    {key.key_preview || '-'}
                  </span>
                  <span>{t(status)}</span>
                  {rowChanged(draft) && (
                    <span className='text-foreground'>
                      {t('Change pending')}
                    </span>
                  )}
                </div>
                <div className='grid min-w-0 gap-2 sm:grid-cols-2 lg:grid-cols-4'>
                  <div className='min-w-0 space-y-1'>
                    <label
                      className='text-xs font-medium'
                      htmlFor={`batch-key-name-${id}`}
                    >
                      {t('Name')}
                    </label>
                    <Input
                      id={`batch-key-name-${id}`}
                      className='h-8 w-full min-w-0'
                      value={draft.name}
                      disabled={disabled}
                      aria-invalid={!nameValid(draft.name)}
                      onChange={(event) =>
                        patchRow(id, { name: event.target.value })
                      }
                    />
                  </div>
                  <div className='min-w-0 space-y-1'>
                    <label
                      className='text-xs font-medium'
                      htmlFor={`batch-key-remark-${id}`}
                    >
                      {t('Remark')}
                    </label>
                    <Input
                      id={`batch-key-remark-${id}`}
                      className='h-8 w-full min-w-0'
                      value={draft.remark}
                      disabled={disabled}
                      aria-invalid={!remarkValid(draft.remark)}
                      onChange={(event) =>
                        patchRow(id, { remark: event.target.value })
                      }
                    />
                  </div>
                  <div className='min-w-0 space-y-1'>
                    <label
                      className='text-xs font-medium'
                      htmlFor={`batch-key-secret-${id}`}
                    >
                      {t('Replace secret')}
                    </label>
                    <Input
                      id={`batch-key-secret-${id}`}
                      className='h-8 w-full min-w-0'
                      type='password'
                      autoComplete='new-password'
                      value={draft.secret}
                      aria-invalid={
                        !validReplacementSecret(
                          draft.secret,
                          props.channelType,
                          props.vertexKeyType
                        )
                      }
                      disabled={disabled || !props.canReplaceSecret}
                      placeholder={
                        props.canReplaceSecret
                          ? t('Leave empty to keep')
                          : t('Not allowed')
                      }
                      onChange={(event) =>
                        patchRow(id, { secret: event.target.value })
                      }
                    />
                  </div>
                  <div className='min-w-0 space-y-1'>
                    <label
                      className='text-xs font-medium'
                      htmlFor={`batch-key-group-${id}`}
                    >
                      {t('Concurrency group')}
                    </label>
                    <NativeSelect
                      id={`batch-key-group-${id}`}
                      size='sm'
                      className='w-full min-w-0'
                      value={draft.groupId}
                      disabled={disabled}
                      onChange={(event) =>
                        patchRow(id, { groupId: event.target.value })
                      }
                    >
                      <NativeSelectOption value=''>
                        {t('No concurrency group')}
                      </NativeSelectOption>
                      {draft.groupId !== '' &&
                        !props.groups.some(
                          (group) => group.id === draft.groupId
                        ) && (
                          // A saved group the channel list has not caught up with
                          // still has to show as the current value; otherwise the
                          // empty option would look like a pending removal.
                          <NativeSelectOption value={draft.groupId}>
                            {t('Saved concurrency group')}
                          </NativeSelectOption>
                        )}
                      {props.groups.map((group) => (
                        <NativeSelectOption key={group.id} value={group.id}>
                          {group.name}
                        </NativeSelectOption>
                      ))}
                    </NativeSelect>
                  </div>
                </div>
                {invalid && (
                  <p role='alert' className='text-destructive mt-2 text-xs'>
                    {t('Invalid parameters')}
                  </p>
                )}
              </li>
            )
          })}
        </ul>
      )}
    </Dialog>
  )
}

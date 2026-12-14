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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type { KeyConcurrencyGroup } from '../../types'

export type ConcurrencyGroupChange = {
  action:
    | 'create_concurrency_group'
    | 'update_concurrency_group'
    | 'delete_concurrency_group'
  group_id?: string
  name?: string
  max_concurrent_requests?: number
  confirm_assigned?: boolean
}

export function MultiKeyConcurrencyGroups(props: {
  open: boolean
  groups: KeyConcurrencyGroup[]
  canEdit: boolean
  busy: boolean
  stale: boolean
  onOpenChange: (open: boolean) => void
  onSave: (change: ConcurrencyGroupChange) => Promise<boolean>
  onRefresh: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [editor, setEditor] = useState<{
    id?: string
    name: string
    limit: string
  } | null>(null)
  const [deleting, setDeleting] = useState<KeyConcurrencyGroup | null>(null)
  const parsed = Number(editor?.limit)
  const valid =
    !!editor &&
    !props.groups.some(
      (group) => group.id !== editor.id && group.name === editor.name.trim()
    ) &&
    editor.name.trim() !== '' &&
    [...editor.name.trim()].length <= 64 &&
    !editor.name.includes('\0') &&
    /^\d+$/.test(editor.limit) &&
    Number.isSafeInteger(parsed) &&
    parsed >= 1 &&
    parsed <= 1000000

  const save = async () => {
    if (!editor || !valid || props.busy || !props.canEdit) return
    const saved = await props.onSave({
      action: editor.id
        ? 'update_concurrency_group'
        : 'create_concurrency_group',
      ...(editor.id ? { group_id: editor.id } : {}),
      name: editor.name.trim(),
      max_concurrent_requests: parsed,
    })
    if (saved) setEditor(null)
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

  return (
    <Dialog
      open={props.open}
      onOpenChange={(next) => {
        if (!props.busy) props.onOpenChange(next)
      }}
      title={t('Concurrency groups')}
      showCloseButton={false}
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
      <div className='space-y-3'>
        {props.stale && (
          <ErrorState
            className='min-h-0 py-2'
            title={t('Failed to load key status')}
            onRetry={props.onRefresh}
          />
        )}
        <Button
          disabled={!props.canEdit || props.busy || props.groups.length >= 100}
          onClick={() => setEditor({ name: '', limit: '10' })}
        >
          {t('Create concurrency group')}
        </Button>
        {props.groups.length === 0 && (
          <EmptyState
            className='min-h-0 py-4'
            title={t('No concurrency groups')}
          />
        )}
        <ul className='space-y-2'>
          {props.groups.map((group) => (
            <li
              key={group.id}
              className='min-w-0 space-y-2 rounded-md border p-3'
            >
              <div className='min-w-0 font-medium break-all'>{group.name}</div>
              <p className='text-muted-foreground text-sm'>
                <span className='font-mono tabular-nums'>
                  {formatNumber(props.stale ? null : group.current, locale)}
                  {' / '}
                  {formatNumber(group.max_concurrent_requests, locale)}
                </span>
                {' · '}
                {t('{{count}} assigned Keys', { count: group.assigned_keys })}
                {' · '}
                {group.scope === 'cluster' ? t('Cluster') : t('Instance')}
              </p>
              <div className='flex flex-wrap gap-2'>
                <Button
                  size='sm'
                  variant='outline'
                  disabled={!props.canEdit || props.busy}
                  onClick={() =>
                    setEditor({
                      id: group.id,
                      name: group.name,
                      limit: String(group.max_concurrent_requests),
                    })
                  }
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
      </div>
      <Dialog
        open={editor !== null}
        onOpenChange={(next) => {
          if (!next && !props.busy) setEditor(null)
        }}
        title={
          editor?.id
            ? t('Edit concurrency group')
            : t('Create concurrency group')
        }
        footer={
          <>
            <Button
              variant='outline'
              disabled={props.busy}
              onClick={() => setEditor(null)}
            >
              {t('Cancel')}
            </Button>
            <Button
              disabled={!valid || props.busy || !props.canEdit}
              onClick={() => void save()}
            >
              {t('Save')}
            </Button>
          </>
        }
      >
        {editor && (
          <div className='space-y-3'>
            <div className='space-y-2'>
              <Label htmlFor='concurrency-group-name'>{t('Group name')}</Label>
              <Input
                id='concurrency-group-name'
                value={editor.name}
                disabled={props.busy}
                onChange={(event) =>
                  setEditor({ ...editor, name: event.target.value })
                }
              />
            </div>
            <div className='space-y-2'>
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
            {!valid && (
              <p role='alert' className='text-destructive text-sm'>
                {t(
                  'Use a unique group name of up to 64 characters and a limit from 1 to 1000000.'
                )}
              </p>
            )}
          </div>
        )}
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

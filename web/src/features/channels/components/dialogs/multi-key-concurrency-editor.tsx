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
import { useEffectEvent, useLayoutEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'

import type { KeyConcurrencyGroup, KeyStatus } from '../../types'

export function MultiKeyConcurrencyEditor(props: {
  keyStatus: KeyStatus
  isSaving: boolean
  onCancel: () => void
  onSave: (value: number | null) => void
  embedded?: boolean
  invalidField?: string
  onDraftChange?: (
    value: number | null,
    groupId: string,
    valid: boolean
  ) => void
  groups?: KeyConcurrencyGroup[]
  onSaveGroup?: (groupId: string) => void
}) {
  const { t } = useTranslation()
  const initial = props.keyStatus.max_concurrent_requests ?? null
  const initialGroup = props.keyStatus.concurrency_group_id || ''
  const [groupId, setGroupId] = useState(initialGroup)
  const groups = props.groups ?? []
  const groupItems = [
    { value: 'none', label: t('No concurrency group') },
    ...groups.map((group) => ({ value: group.id, label: group.name })),
  ]
  const [inherit, setInherit] = useState(initial === null)
  const [limitText, setLimitText] = useState(String(initial ?? 0))
  const parsed = Number(limitText)
  const limitValid =
    inherit ||
    (/^\d+$/.test(limitText) &&
      Number.isSafeInteger(parsed) &&
      parsed >= 0 &&
      parsed <= 1000000)
  const groupValid =
    groupId === '' || groups.some((group) => group.id === groupId)
  // A named group overrides, but never erases, the saved fallback policy.
  const valid = props.embedded
    ? limitValid && groupValid
    : (groupId !== '' && groupValid) || (groupId === '' && limitValid)
  const value = inherit ? null : parsed
  const notifyDraftChange = useEffectEvent(() => {
    props.onDraftChange?.(value, groupId, valid)
  })
  useLayoutEffect(() => {
    notifyDraftChange()
  }, [value, groupId, valid])

  return (
    <div className='space-y-4'>
      {(props.onSaveGroup || props.embedded) && (
        <div className='space-y-2'>
          <Label htmlFor='key-concurrency-group'>
            {t('Concurrency group')}
          </Label>
          <Select
            items={groupItems}
            value={groupId || 'none'}
            disabled={props.isSaving}
            onValueChange={(value) =>
              setGroupId(value === 'none' || value === null ? '' : value)
            }
          >
            <SelectTrigger
              id='key-concurrency-group'
              className='w-full min-w-0'
              aria-invalid={
                !groupValid || props.invalidField === 'concurrency_group_id'
              }
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                {groupItems.map((item) => (
                  <SelectItem key={item.value} value={item.value}>
                    <span className='truncate'>{item.label}</span>
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Keys in the same group share its limit. Leaving restores the saved Key policy.'
            )}
          </p>
        </div>
      )}
      <div className='flex items-center justify-between gap-3'>
        <Label htmlFor='key-concurrency-inherit'>
          {t('Inherit channel concurrency')}
        </Label>
        <Switch
          id='key-concurrency-inherit'
          checked={inherit}
          onCheckedChange={setInherit}
          disabled={props.isSaving || (!props.embedded && groupId !== '')}
        />
      </div>
      <div className='space-y-2'>
        <Label htmlFor='key-concurrency-limit'>{t('Concurrency limit')}</Label>
        <Input
          id='key-concurrency-limit'
          inputMode='numeric'
          value={limitText}
          disabled={
            inherit || props.isSaving || (!props.embedded && groupId !== '')
          }
          aria-invalid={
            !limitValid || props.invalidField === 'max_concurrent_requests'
          }
          aria-describedby='key-concurrency-description'
          onChange={(event) => setLimitText(event.target.value)}
        />
        <p
          id='key-concurrency-description'
          className='text-muted-foreground text-xs'
        >
          {t(
            'Inherited Keys share the channel limit. An independent Key limit adds capacity; 0 is unlimited.'
          )}
        </p>
        {!valid && (
          <p role='alert' className='text-destructive text-sm'>
            {t(
              'max_concurrent_requests must be an integer between 0 and 1000000'
            )}
          </p>
        )}
      </div>
      {!props.embedded && (
        <div className='flex justify-end gap-2'>
          <Button
            variant='outline'
            disabled={props.isSaving}
            onClick={props.onCancel}
          >
            {t('Cancel')}
          </Button>
          <Button
            disabled={
              props.isSaving ||
              !valid ||
              (value === initial && groupId === initialGroup)
            }
            onClick={() => {
              if (!valid) return
              if (
                props.onSaveGroup &&
                (groupId !== '' || (initialGroup !== '' && value === initial))
              ) {
                props.onSaveGroup(groupId)
              } else {
                props.onSave(value)
              }
            }}
          >
            {props.isSaving && (
              <Loader2 className='mr-2 size-4 animate-spin' aria-hidden />
            )}
            {t('Save')}
          </Button>
        </div>
      )}
    </div>
  )
}

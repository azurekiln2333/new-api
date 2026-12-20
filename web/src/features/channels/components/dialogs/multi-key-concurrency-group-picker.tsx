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
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'

import { getMultiKeyStatusConfig } from '../../lib/multi-key-utils'
import type { KeyConcurrencyGroup, KeyStatus } from '../../types'

/**
 * Existing-Key selection shared by the create, edit and batch dialogs. It lists
 * every live allocation of the channel so membership can be chosen without
 * walking the paginated Key table, and shows the group each Key already belongs
 * to so moving it is an explicit decision.
 */
export function MultiKeyConcurrencyGroupPicker(props: {
  keys: KeyStatus[]
  groups: KeyConcurrencyGroup[]
  selected: string[]
  /** Keys another batch row already claimed; they cannot be selected again. */
  disabledKeyIDs?: Set<string>
  loading?: boolean
  error?: string | null
  disabled: boolean
  onChange: (selected: string[]) => void
}) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const selectedSet = useMemo(() => new Set(props.selected), [props.selected])
  const groupNames = useMemo(() => {
    const names = new Map<string, string>()
    for (const group of props.groups) names.set(group.id, group.name)
    return names
  }, [props.groups])
  const visible = useMemo(() => {
    const term = query.trim().toLowerCase()
    if (term === '') return props.keys
    return props.keys.filter((key) =>
      [key.name, key.remark, key.key_preview]
        .filter((value): value is string => typeof value === 'string')
        .some((value) => value.toLowerCase().includes(term))
    )
  }, [props.keys, query])
  const disabledSet = props.disabledKeyIDs ?? new Set<string>()
  const selectable = visible.filter((key) => key.id && !disabledSet.has(key.id))
  const allSelected =
    selectable.length > 0 &&
    selectable.every((key) => key.id && selectedSet.has(key.id))

  const toggle = (id: string, checked: boolean) => {
    if (checked) {
      if (selectedSet.has(id)) return
      props.onChange([...props.selected, id])
      return
    }
    props.onChange(props.selected.filter((value) => value !== id))
  }

  const toggleAll = (checked: boolean) => {
    const ids = selectable
      .map((key) => key.id)
      .filter((id): id is string => typeof id === 'string')
    if (!checked) {
      const remove = new Set(ids)
      props.onChange(props.selected.filter((id) => !remove.has(id)))
      return
    }
    const merged = new Set(props.selected)
    for (const id of ids) merged.add(id)
    props.onChange([...merged])
  }

  return (
    <div className='min-w-0 space-y-2'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <span className='text-sm font-medium'>{t('Select existing Keys')}</span>
        <span className='text-muted-foreground text-xs tabular-nums'>
          {props.selected.length} / {props.keys.length}
        </span>
      </div>
      <div className='flex flex-wrap items-center gap-2'>
        <Input
          className='h-8 min-w-0 flex-1'
          value={query}
          placeholder={t('Search Keys')}
          aria-label={t('Search Keys')}
          disabled={props.disabled}
          onChange={(event) => setQuery(event.target.value)}
        />
        <Button
          type='button'
          size='sm'
          variant='outline'
          disabled={props.disabled || selectable.length === 0}
          onClick={() => toggleAll(!allSelected)}
        >
          {allSelected ? t('Clear selection') : t('Select all')}
        </Button>
      </div>
      <ul className='max-h-56 min-w-0 space-y-1 overflow-x-hidden overflow-y-auto rounded-md border p-1'>
        {props.loading && (
          <li className='text-muted-foreground px-2 py-2 text-sm'>
            {t('Loading...')}
          </li>
        )}
        {!props.loading && props.error && (
          <li className='text-destructive px-2 py-2 text-sm'>{props.error}</li>
        )}
        {!props.loading && !props.error && visible.length === 0 && (
          <li className='text-muted-foreground px-2 py-2 text-sm'>
            {props.keys.length === 0 ? t('No Keys') : t('No matching Keys')}
          </li>
        )}
        {!props.loading &&
          !props.error &&
          visible.map((key) => {
            const id = key.id ?? ''
            const claimed = id !== '' && disabledSet.has(id)
            const groupName =
              typeof key.concurrency_group_id === 'string' &&
              key.concurrency_group_id !== ''
                ? groupNames.get(key.concurrency_group_id)
                : undefined
            const status = getMultiKeyStatusConfig(key.status).label
            return (
              <li key={id || `${key.index}`} className='min-w-0'>
                <label className='hover:bg-muted/60 flex min-w-0 items-center gap-2 rounded-sm px-2 py-1.5 text-sm'>
                  <Checkbox
                    checked={selectedSet.has(id)}
                    disabled={props.disabled || claimed || id === ''}
                    onCheckedChange={(checked) => toggle(id, checked === true)}
                  />
                  <span className='min-w-0 flex-1 truncate'>
                    <span className='text-muted-foreground tabular-nums'>
                      {key.index + 1}
                    </span>
                    {' · '}
                    <span className='font-medium'>
                      {key.name || key.remark || key.key_preview || '-'}
                    </span>
                    {' · '}
                    <span className='text-muted-foreground'>{t(status)}</span>
                  </span>
                  {groupName && (
                    <span className='text-muted-foreground max-w-28 shrink-0 truncate text-xs'>
                      {groupName}
                    </span>
                  )}
                  {claimed && (
                    <span className='text-muted-foreground shrink-0 text-xs'>
                      {t('Key already assigned to another row')}
                    </span>
                  )}
                </label>
              </li>
            )
          })}
      </ul>
    </div>
  )
}

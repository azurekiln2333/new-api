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
import { RotateCcw, Search } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import { cn } from '@/lib/utils'

import {
  AUDIT_RANGES,
  AUDIT_RANGE_LABELS,
  hasActiveAuditFilters,
  type AuditQueryState,
  type AuditRange,
} from '../lib/filters'

interface AuditLogFiltersProps {
  draft: AuditQueryState
  onChange: (patch: Partial<AuditQueryState>) => void
  onSearch: () => void
  onReset: () => void
  searching: boolean
  invalidRange: boolean
  className?: string
}

const TEXT_FILTERS: Array<{
  key: keyof AuditQueryState
  label: string
  placeholder: string
}> = [
  { key: 'requestId', label: 'Request ID', placeholder: 'req-…' },
  { key: 'username', label: 'Username', placeholder: 'root' },
  { key: 'action', label: 'Action', placeholder: 'option.update' },
  { key: 'clientIp', label: 'IP', placeholder: '198.51.100.7' },
  { key: 'actorEmail', label: 'Email', placeholder: 'root@example.com' },
  { key: 'method', label: 'Method', placeholder: 'PUT' },
]

/**
 * Every filter stays editable in one grid so nothing hides behind a toggle.
 * Text filters apply on Search, which also returns to the first page.
 */
export function AuditLogFilters(props: AuditLogFiltersProps) {
  const { t } = useTranslation()
  const active = hasActiveAuditFilters(props.draft)
  return (
    <div
      className={cn(
        'space-y-2 rounded-xl border bg-card p-2.5 sm:p-3',
        props.className
      )}
    >
      <div className='grid gap-2 sm:grid-cols-2 lg:grid-cols-4'>
        <label className='min-w-0 space-y-1 text-xs'>
          <span className='text-muted-foreground block truncate font-medium'>
            {t('Time range')}
          </span>
          <Combobox
            aria-label={t('Time range')}
            className='w-full'
            value={props.draft.range}
            onValueChange={(value: string | null) => {
              if (value) props.onChange({ range: value as AuditRange })
            }}
            options={AUDIT_RANGES.map((range) => ({
              value: range,
              label: t(AUDIT_RANGE_LABELS[range]),
            }))}
          />
        </label>
        <label className='min-w-0 space-y-1 text-xs'>
          <span className='text-muted-foreground block truncate font-medium'>
            {t('Category')}
          </span>
          <Combobox
            aria-label={t('Category')}
            className='w-full'
            value={props.draft.category ?? 'all'}
            onValueChange={(value: string | null) =>
              props.onChange({
                category: !value || value === 'all' ? undefined : value,
              })
            }
            options={[
              { value: 'all', label: t('All categories') },
              { value: 'login', label: t('Sign-in') },
              { value: 'security', label: t('Security') },
              { value: 'operation', label: t('Operation') },
              { value: 'access_token', label: t('API token') },
            ]}
          />
        </label>
        <label className='min-w-0 space-y-1 text-xs'>
          <span className='text-muted-foreground block truncate font-medium'>
            {t('Result')}
          </span>
          <Combobox
            aria-label={t('Result')}
            className='w-full'
            value={props.draft.success ?? 'all'}
            onValueChange={(value: string | null) =>
              props.onChange({
                success:
                  !value || value === 'all'
                    ? undefined
                    : (value as 'true' | 'false'),
              })
            }
            options={[
              { value: 'all', label: t('All results') },
              { value: 'true', label: t('Success') },
              { value: 'false', label: t('Failed') },
            ]}
          />
        </label>
        {TEXT_FILTERS.map((filter) => (
          <label key={filter.key} className='min-w-0 space-y-1 text-xs'>
            <span className='text-muted-foreground block truncate font-medium'>
              {t(filter.label)}
            </span>
            <Input
              aria-label={t(filter.label)}
              autoComplete='off'
              className='h-8 text-sm'
              placeholder={filter.placeholder}
              value={(props.draft[filter.key] as string | undefined) ?? ''}
              onChange={(event) =>
                props.onChange({
                  [filter.key]: event.target.value || undefined,
                })
              }
            />
          </label>
        ))}
      </div>
      {props.draft.range === 'custom' && (
        <div className='grid gap-2 sm:grid-cols-2'>
          <label className='min-w-0 space-y-1 text-xs'>
            <span className='text-muted-foreground block font-medium'>
              {t('Start Time')}
            </span>
            <Input
              aria-label={t('Start Time')}
              type='datetime-local'
              className='h-8 text-sm'
              value={toLocalInput(props.draft.startTimestamp)}
              onChange={(event) =>
                props.onChange({
                  startTimestamp: fromLocalInput(event.target.value),
                })
              }
            />
          </label>
          <label className='min-w-0 space-y-1 text-xs'>
            <span className='text-muted-foreground block font-medium'>
              {t('End Time')}
            </span>
            <Input
              aria-label={t('End Time')}
              type='datetime-local'
              className='h-8 text-sm'
              value={toLocalInput(props.draft.endTimestamp)}
              onChange={(event) =>
                props.onChange({
                  endTimestamp: fromLocalInput(event.target.value),
                })
              }
            />
          </label>
        </div>
      )}
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <p
          role={props.invalidRange ? 'alert' : undefined}
          className='text-destructive text-xs'
        >
          {props.invalidRange ? t('End time must be after start time') : null}
        </p>
        <div className='ms-auto flex items-center gap-1.5'>
          {active && (
            <Button
              type='button'
              variant='ghost'
              size='sm'
              onClick={props.onReset}
              className='gap-1'
            >
              <RotateCcw className='size-3.5' />
              {t('Reset')}
            </Button>
          )}
          <Button
            type='button'
            size='sm'
            onClick={props.onSearch}
            disabled={props.invalidRange || props.searching}
            className='gap-1'
          >
            <Search className='size-3.5' />
            {t('Search')}
          </Button>
        </div>
      </div>
    </div>
  )
}

function toLocalInput(timestamp?: number): string {
  if (!timestamp) return ''
  const date = new Date(timestamp * 1000)
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`
}

function fromLocalInput(value: string): number | undefined {
  if (!value) return undefined
  const parsed = new Date(value).getTime()
  return Number.isNaN(parsed) ? undefined : Math.floor(parsed / 1000)
}

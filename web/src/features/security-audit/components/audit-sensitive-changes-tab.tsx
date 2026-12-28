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
import { useQuery } from '@tanstack/react-query'
import { FileText } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { Skeleton } from '@/components/ui/skeleton'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { PanelWrapper } from '@/features/dashboard/components/ui/panel-wrapper'
import { formatTimestamp } from '@/lib/format'

import { getSensitiveChanges } from '../api'
import { sensitiveChangeLabel } from '../lib/labels'
import type { SensitiveChangeKind } from '../types'
import { ChangedSettingsDiff } from './audit-primitives'

const KINDS: Array<SensitiveChangeKind | 'all'> = [
  'all',
  'role',
  'channel_key',
  'api_token',
  'key_reveal',
  'oauth',
  'retention',
  'other',
]

/**
 * Sensitive changes: who changed a privileged value and what the value became.
 * Secret keys keep the event and drop the value; every row opens the audit
 * record itself instead of a second copy.
 */
export function AuditSensitiveChangesTab(props: {
  onOpenDetail: (eventId: string) => void
}) {
  const { t } = useTranslation()
  const [kind, setKind] = useState<SensitiveChangeKind | 'all'>('all')
  // The server filters by kind and paginates; asking for one kind keeps the
  // page size meaningful instead of filtering a single fetched page here.
  const query = useQuery({
    queryKey: ['security-audit-sensitive-changes', kind],
    queryFn: ({ signal }) =>
      getSensitiveChanges(
        kind === 'all' ? {} : { kind, page_size: 50 },
        signal
      ),
    retry: false,
  })
  const filter = (
    <Combobox
      aria-label={t('Change type')}
      className='w-44'
      value={kind}
      onValueChange={(value: string | null) => {
        if (value) setKind(value as SensitiveChangeKind | 'all')
      }}
      options={KINDS.map((value) => ({
        value,
        label:
          value === 'all'
            ? t('All change types')
            : sensitiveChangeLabel(value, t),
      }))}
    />
  )
  if (query.isPending) return <Skeleton className='h-72 w-full rounded-xl' />
  if (query.isError) {
    return (
      <ErrorState
        title={t('Failed to load sensitive changes')}
        onRetry={() => void query.refetch()}
      />
    )
  }
  const changes = query.data.changes
  return (
    <PanelWrapper
      title={t('Sensitive changes')}
      description={t(
        'Role, credential and retention changes recorded in the audit log'
      )}
      headerActions={filter}
      empty={!changes.length}
      emptyMessage={t('No sensitive changes in this period')}
      height='h-40'
    >
      <ul className='divide-y'>
        {changes.map((change) => (
          <li
            key={change.event_id}
            className='min-w-0 space-y-1.5 py-2.5 first:pt-0 last:pb-0'
          >
            <div className='flex min-w-0 flex-wrap items-center justify-between gap-2'>
              <div className='flex min-w-0 flex-wrap items-center gap-2'>
                <StatusBadge
                  label={sensitiveChangeLabel(change.kind, t)}
                  variant='warning'
                  copyable={false}
                />
                <span className='min-w-0 text-sm font-medium break-words'>
                  {change.summary}
                </span>
              </div>
              <Tooltip>
                <TooltipTrigger
                  render={
                    <Button
                      type='button'
                      variant='ghost'
                      size='icon-sm'
                      aria-label={t('Details')}
                      onClick={() => props.onOpenDetail(change.event_id)}
                    >
                      <FileText className='size-4' aria-hidden='true' />
                    </Button>
                  }
                />
                <TooltipContent>{t('Details')}</TooltipContent>
              </Tooltip>
            </div>
            <p className='text-muted-foreground text-xs'>
              {formatTimestamp(change.created_at)} · {change.username} ·{' '}
              <span className='font-mono'>{change.action}</span>
            </p>
            {!!change.changed_settings?.length && (
              <ChangedSettingsDiff
                settings={change.changed_settings}
                className='rounded-md border px-2'
              />
            )}
          </li>
        ))}
      </ul>
    </PanelWrapper>
  )
}

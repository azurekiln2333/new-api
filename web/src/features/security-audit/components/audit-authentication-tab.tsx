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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { StatusBadge } from '@/components/status-badge'
import { Combobox } from '@/components/ui/combobox'
import { Skeleton } from '@/components/ui/skeleton'
import { PanelWrapper } from '@/features/dashboard/components/ui/panel-wrapper'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestamp } from '@/lib/format'

import { getAuthenticationData } from '../api'
import type { AuthenticationBurst } from '../types'
import { RecentRows } from './audit-overview-tab'
import { EvidenceLinks } from './audit-primitives'

const RANGES = ['1h', '24h', '7d', '30d'] as const
type AuthRange = (typeof RANGES)[number]

/**
 * Authentication: recent sign-in/MFA events plus repeated-failure bursts. A
 * burst is a signal, not a verdict, so the card names the window and count.
 */
export function AuditAuthenticationTab(props: {
  onOpenDetail: (eventId: string) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [range, setRange] = useState<AuthRange>('24h')
  const query = useQuery({
    queryKey: ['security-audit-authentication', range],
    queryFn: ({ signal }) => getAuthenticationData(range, {}, signal),
    retry: false,
  })
  const rangeFilter = (
    <Combobox
      aria-label={t('Time range')}
      className='w-40'
      value={range}
      onValueChange={(value: string | null) => {
        if (value) setRange(value as AuthRange)
      }}
      options={RANGES.map((value) => ({ value, label: t(rangeLabel(value)) }))}
    />
  )
  if (query.isPending) {
    return <Skeleton className='h-72 w-full rounded-xl' />
  }
  if (query.isError) {
    return (
      <ErrorState
        title={t('Failed to load authentication events')}
        onRetry={() => void query.refetch()}
      />
    )
  }
  return (
    <div className='space-y-3'>
      <PanelWrapper
        title={t('Repeated authentication failures')}
        description={t(
          'Accounts or IP addresses with several failed attempts in the selected period'
        )}
        headerActions={rangeFilter}
        empty={!query.data.bursts.length}
        emptyMessage={t('No repeated authentication failures')}
        height='h-32'
      >
        <ul className='space-y-2'>
          {query.data.bursts.map((burst) => (
            <BurstRow
              key={`${burst.actor_user_id ?? ''}:${burst.ip ?? ''}:${burst.window_start}`}
              burst={burst}
              onOpenDetail={props.onOpenDetail}
            />
          ))}
        </ul>
      </PanelWrapper>
      <PanelWrapper
        title={t('Authentication events')}
        description={
          query.data.total != null
            ? t('{{count}} events in the selected period', {
                count: formatNumber(query.data.total, locale),
              })
            : t('{{count}} events in the selected period', {
                count: formatNumber(query.data.events.length, locale),
              })
        }
        empty={!query.data.events.length}
        emptyMessage={t('No authentication events in this period')}
        height='h-40'
      >
        <RecentRows
          rows={query.data.events}
          onOpenDetail={props.onOpenDetail}
        />
      </PanelWrapper>
    </div>
  )
}

function BurstRow(props: {
  burst: AuthenticationBurst
  onOpenDetail: (eventId: string) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const burst = props.burst
  return (
    <li className='flex min-w-0 flex-wrap items-start justify-between gap-2 border-b py-2 text-xs last:border-b-0'>
      <div className='min-w-0 space-y-0.5'>
        <div className='flex flex-wrap items-center gap-2'>
          <StatusBadge
            label={t('{{count}} failures', {
              count: formatNumber(burst.count, locale),
            })}
            variant='danger'
            copyable={false}
          />
          {burst.username && (
            <span className='font-medium'>{burst.username}</span>
          )}
          {burst.ip && <span className='font-mono'>{burst.ip}</span>}
        </div>
        <p className='text-muted-foreground'>
          {formatTimestamp(burst.window_start)} –{' '}
          {formatTimestamp(burst.window_end)}
        </p>
      </div>
      <EvidenceLinks eventIds={burst.event_ids} onOpen={props.onOpenDetail} />
    </li>
  )
}

function rangeLabel(value: AuthRange): string {
  switch (value) {
    case '1h':
      return 'Last hour'
    case '7d':
      return 'Last 7 days'
    case '30d':
      return 'Last 30 days'
    default:
      return 'Last 24 hours'
  }
}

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
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { StatusBadge } from '@/components/status-badge'
import { Skeleton } from '@/components/ui/skeleton'
import { PanelWrapper } from '@/features/dashboard/components/ui/panel-wrapper'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestamp } from '@/lib/format'

import { getAnomalies } from '../api'
import { SEVERITY_VARIANTS, anomalyLabel, severityLabel } from '../lib/labels'
import { EvidenceLinks } from './audit-primitives'

/**
 * Anomalies: heuristics over the retained audit rows. The banner states the
 * detection window because a missing signal never means "nothing happened".
 */
export function AuditAnomaliesTab(props: {
  onOpenDetail: (eventId: string) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const query = useQuery({
    queryKey: ['security-audit-anomalies'],
    queryFn: ({ signal }) => getAnomalies(signal),
    retry: false,
  })
  if (query.isPending) return <Skeleton className='h-72 w-full rounded-xl' />
  if (query.isError) {
    return (
      <ErrorState
        title={t('Failed to load anomalies')}
        onRetry={() => void query.refetch()}
      />
    )
  }
  return (
    <PanelWrapper
      title={t('Anomalies')}
      description={t(
        'Unusual sign-in, token and administrator activity in the last 30 days'
      )}
      empty={!query.data.items.length}
      emptyMessage={t('No anomalies detected in the last 30 days')}
      height='h-40'
    >
      <ul className='divide-y'>
        {query.data.items.map((item) => (
          <li
            key={String(item.id)}
            className='min-w-0 space-y-1.5 py-2.5 first:pt-0 last:pb-0'
          >
            <div className='flex min-w-0 flex-wrap items-center gap-2'>
              <StatusBadge
                label={severityLabel(item.severity, t)}
                variant={SEVERITY_VARIANTS[item.severity] ?? 'neutral'}
                copyable={false}
              />
              <span className='text-sm font-medium'>
                {anomalyLabel(item.kind, t)}
              </span>
              <StatusBadge
                label={t('Open')}
                variant='warning'
                copyable={false}
              />
            </div>
            <p className='text-muted-foreground text-xs'>
              {formatTimestamp(item.first_seen)} –{' '}
              {formatTimestamp(item.last_seen)}
              {item.username ? ` · ${item.username}` : ''}
              {item.ip ? ` · ${item.ip}` : ''} ·{' '}
              {t('{{count}} events', {
                count: formatNumber(item.count, locale),
              })}
            </p>
            {item.subject && (
              <p className='text-muted-foreground/80 truncate font-mono text-[11px]'>
                {item.subject}
              </p>
            )}
            {item.summary && (
              <p className='min-w-0 text-xs break-words'>{item.summary}</p>
            )}
            <EvidenceLinks
              eventIds={item.evidence_event_ids}
              onOpen={props.onOpenDetail}
            />
          </li>
        ))}
      </ul>
    </PanelWrapper>
  )
}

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
import { useInfiniteQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestamp } from '@/lib/format'

import {
  getOpsSystemLogs,
  type OpsSettings,
  type OpsSystemLogEntry,
} from '../api'

/**
 * Bounded system log viewer. Pages are fetched by cursor (`before_id`) so the
 * list stays stable while new entries arrive, and "Load older" walks the whole
 * retained ring instead of only the first page. Every message shown is already
 * redacted on the server before it entered the ring.
 */
function levelVariant(level: string): 'danger' | 'warning' | 'neutral' {
  if (level === 'fatal') return 'danger'
  if (level === 'error') return 'warning'
  return 'neutral'
}

export function SystemLogsTab(props: {
  settings: OpsSettings | undefined
  refreshKey?: number
  onRequestClear: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const logsQuery = useInfiniteQuery({
    queryKey: ['ops-system-logs', props.refreshKey ?? 0],
    queryFn: ({ pageParam }) =>
      getOpsSystemLogs({
        pageSize: 200,
        beforeId: pageParam > 0 ? pageParam : undefined,
      }),
    initialPageParam: 0,
    getNextPageParam: (lastPage) =>
      lastPage.has_more && lastPage.next_before
        ? lastPage.next_before
        : undefined,
    retry: false,
  })
  const pages = logsQuery.data?.pages ?? []
  const latest = pages[0]
  const items: OpsSystemLogEntry[] = pages.flatMap((page) => page.items)
  return (
    <div className='space-y-3'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='flex flex-wrap items-center gap-2'>
          <Button
            variant='outline'
            size='sm'
            onClick={() => void logsQuery.refetch()}
          >
            {t('Refresh')}
          </Button>
          <Button
            variant='destructive'
            size='sm'
            onClick={props.onRequestClear}
          >
            {t('Clear logs')}
          </Button>
        </div>
        {latest && (
          <span className='text-muted-foreground text-xs tabular-nums'>
            {t('{{shown}} of {{retained}} retained · capacity {{capacity}}', {
              shown: formatNumber(items.length, locale),
              retained: formatNumber(latest.retained, locale),
              capacity: formatNumber(latest.capacity, locale),
            })}
          </span>
        )}
      </div>
      {props.settings && (
        <p className='text-muted-foreground text-xs'>
          {t('Log retention: {{days}} days · ring capacity {{capacity}}', {
            days: props.settings.system_log_retention_days,
            capacity: props.settings.system_log_capacity,
          })}
        </p>
      )}
      {!props.settings && latest && (
        <p className='text-muted-foreground text-xs'>
          {t('Log retention: {{days}} days · ring capacity {{capacity}}', {
            days: latest.retention_days,
            capacity: latest.capacity,
          })}
        </p>
      )}
      <Card>
        <CardContent>
          {logsQuery.isPending && (
            <p className='text-muted-foreground text-sm'>{t('Loading...')}</p>
          )}
          {!logsQuery.isPending && items.length === 0 && (
            <p className='text-muted-foreground text-sm'>
              {t('No system logs retained')}
            </p>
          )}
          {!logsQuery.isPending && items.length > 0 && (
            <ul className='space-y-1 font-mono text-xs'>
              {items.map((entry) => (
                <li
                  key={entry.id}
                  className='flex gap-2 border-b pb-1 last:border-b-0'
                >
                  <span className='text-muted-foreground shrink-0'>
                    {formatTimestamp(entry.timestamp)}
                  </span>
                  <StatusBadge
                    label={entry.level}
                    variant={levelVariant(entry.level)}
                    copyable={false}
                  />
                  <span className='min-w-0 break-all whitespace-pre-wrap'>
                    {entry.message}
                  </span>
                </li>
              ))}
            </ul>
          )}
          {logsQuery.hasNextPage && (
            <div className='pt-2'>
              <Button
                variant='outline'
                size='sm'
                disabled={logsQuery.isFetchingNextPage}
                onClick={() => void logsQuery.fetchNextPage()}
              >
                {logsQuery.isFetchingNextPage
                  ? t('Loading...')
                  : t('Load older')}
              </Button>
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  )
}

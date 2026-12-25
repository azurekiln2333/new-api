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

import { LoadingState } from '@/components/loading-state'
import { toIntlLocale } from '@/i18n/languages'
import { formatBytes, formatTimestampToDate } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getLogStorageSummary } from '../api'

export function LogStorageSummary() {
  const { t, i18n } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const summary = useQuery({
    queryKey: ['log-storage-summary', userId],
    queryFn: async ({ signal }) =>
      requireServerSuccess(await getLogStorageSummary(signal)).data,
    staleTime: 30000,
    refetchInterval: 60000,
    retry: false,
    meta: { errorToast: false },
  })

  const capacity = summary.data?.request_content_capacity
  const totalCapacity = summary.data?.total_capacity
  const usageRetention = summary.data?.usage_event_retention
  let maintenance = t('Request content maintenance is pending')
  let maintenanceToneClass = 'border-border bg-background text-muted-foreground'
  if (capacity?.reclaim_state === 'reclaimed') {
    maintenance = t('Request content maintenance completed at {{time}}', {
      time: formatTimestampToDate(capacity.last_reclaimed_at),
    })
    maintenanceToneClass =
      'border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
  } else if (capacity?.reclaim_state === 'deferred_writer') {
    maintenance = t(
      'Request content maintenance is deferred while writers are active'
    )
    maintenanceToneClass =
      'border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300'
  } else if (capacity?.reclaim_state === 'reusable') {
    maintenance = t(
      'Deleted request content space is reusable inside the database'
    )
  } else if (capacity?.reclaim_state === 'pending_parts') {
    maintenance = t(
      'ClickHouse is waiting to remove inactive request content parts'
    )
  } else if (capacity?.reclaim_state === 'failed') {
    maintenance = t(
      'Request content maintenance failed; the next scheduled attempt will retry'
    )
    maintenanceToneClass =
      'border-destructive/30 bg-destructive/10 text-destructive'
  }

  let totalSweep = t('No sweep yet')
  if (totalCapacity) {
    switch (totalCapacity.reason) {
      case 'unlimited':
        totalSweep = t('Unlimited; no automatic cleanup')
        break
      case 'below_limit':
        totalSweep = t('Below the limit; nothing removed')
        break
      case 'swept':
        totalSweep = t('Removed oldest data to stay below the limit')
        break
      case 'unmeasurable':
        totalSweep = t(
          'Usage could not be estimated for {{table}}; nothing removed',
          { table: totalCapacity.unmeasured_table || t('a log table') }
        )
        break
      case 'blocked':
        totalSweep = t('Still over the limit; no other data can be removed')
        break
      case 'protected_over_limit':
        totalSweep = t(
          'Data that must stay takes {{protected}}, more than the {{limit}} limit; nothing more was removed',
          {
            protected: formatBytes(totalCapacity.protected_bytes, locale),
            limit: formatBytes(totalCapacity.limit_bytes, locale),
          }
        )
        break
      case 'measurement_failed':
        totalSweep = t(
          'Usage measurement failed; it is retried within 20 minutes'
        )
        break
      case 'batch_limit':
        totalSweep = t(
          'Stopped at the per-run batch limit; cleanup continues at the next check'
        )
        break
      case 'context_done':
        totalSweep = t(
          'Stopped at the per-run time limit; cleanup continues at the next check'
        )
        break
      case 'not_run':
      default:
        break
    }
  }

  return (
    <div
      className='bg-muted/20 text-muted-foreground flex min-w-0 flex-col gap-3 rounded-lg border p-4 text-sm'
      aria-live='polite'
    >
      {summary.isPending && <LoadingState inline message={t('Loading...')} />}
      {!summary.isPending && !summary.data && (
        <p className='text-xs'>{t('Storage metadata unavailable')}</p>
      )}
      {summary.data && (
        <>
          {capacity && (
            <div className='flex min-w-0 flex-col gap-2'>
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <p className='text-foreground font-medium tabular-nums'>
                  {t('Request content capacity: {{limit}}', {
                    limit:
                      capacity.limit_bytes === 0
                        ? t('Unlimited')
                        : formatBytes(capacity.limit_bytes, locale),
                  })}
                </p>
                {capacity.limit_bytes > 0 && (
                  <p
                    className={`rounded-md border px-2 py-0.5 text-xs ${maintenanceToneClass}`}
                  >
                    {maintenance}
                  </p>
                )}
              </div>
              <p className='text-xs'>
                {capacity.used_bytes == null
                  ? t(
                      'Request content usage has not been measured on this node'
                    )
                  : t('Captured request content: {{used}}, measured {{time}}', {
                      used: formatBytes(capacity.used_bytes, locale),
                      time: formatTimestampToDate(capacity.measured_at),
                    })}
              </p>
              <p className='text-xs leading-relaxed'>
                {t(
                  'Capacity counts original captured JSON bytes. Database allocation is shown separately below.'
                )}
              </p>
            </div>
          )}

          {totalCapacity && (
            <div className='bg-background/70 flex min-w-0 flex-col gap-1 rounded-md border px-3 py-2 text-xs'>
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <p className='text-foreground font-medium tabular-nums'>
                  {t('Total log capacity: {{limit}}', {
                    limit:
                      totalCapacity.limit_bytes === 0
                        ? t('Unlimited')
                        : formatBytes(totalCapacity.limit_bytes, locale),
                  })}
                </p>
                {totalCapacity.limit_bytes > 0 && (
                  <p>
                    {t('Target {{percent}}% of the limit', {
                      percent: totalCapacity.target_percent,
                    })}
                  </p>
                )}
              </div>
              <p className='tabular-nums'>
                {totalCapacity.used_bytes == null
                  ? t('Estimated usage has not been measured yet')
                  : t('Estimated usage: {{used}}', {
                      used: formatBytes(totalCapacity.used_bytes, locale),
                    })}
              </p>
              <p className='tabular-nums'>
                {t('Database disk size: {{disk}}', {
                  disk:
                    totalCapacity.disk_bytes == null
                      ? t('Unknown')
                      : formatBytes(totalCapacity.disk_bytes, locale),
                })}
              </p>
              <p>
                {totalCapacity.measured_at > 0
                  ? t('Usage estimated at {{time}}', {
                      time: formatTimestampToDate(totalCapacity.measured_at),
                    })
                  : t('Usage not estimated yet')}
              </p>
              {totalCapacity.measurement_failed_at > 0 &&
                totalCapacity.used_bytes != null && (
                  <p className='text-amber-700 dark:text-amber-300'>
                    {t(
                      'Usage measurement failed at {{time}} for {{table}}; the numbers above are from the last successful measurement',
                      {
                        time: formatTimestampToDate(
                          totalCapacity.measurement_failed_at
                        ),
                        table:
                          totalCapacity.unmeasured_table || t('a log table'),
                      }
                    )}
                  </p>
                )}
              <p>
                {totalCapacity.last_sweep_at > 0
                  ? t('Last cleanup check: {{time}}', {
                      time: formatTimestampToDate(totalCapacity.last_sweep_at),
                    })
                  : t('No cleanup check yet')}
              </p>
              <p>
                {t('Last cleanup result: {{result}}', {
                  result: totalSweep,
                })}
              </p>
              {totalCapacity.blocked_rows > 0 && (
                <p>
                  {t('{{rows}} usage logs without matching usage detail stay', {
                    rows: totalCapacity.blocked_rows.toLocaleString(locale),
                  })}
                </p>
              )}
              {(totalCapacity.deleted_logs > 0 ||
                totalCapacity.deleted_events > 0 ||
                totalCapacity.deleted_contents > 0) && (
                <p>
                  {t(
                    'Last cleanup removed {{logs}} logs, {{events}} usage events and {{contents}} request contents',
                    {
                      logs: totalCapacity.deleted_logs.toLocaleString(locale),
                      events:
                        totalCapacity.deleted_events.toLocaleString(locale),
                      contents:
                        totalCapacity.deleted_contents.toLocaleString(locale),
                    }
                  )}
                </p>
              )}
              <p className='leading-relaxed'>
                {t(
                  'Total capacity counts all log tables shown below. Usage is estimated from row counts and samples. Deleted space is reused by the database instead of shrinking the database file immediately.'
                )}
              </p>
            </div>
          )}

          <div className='bg-background/70 flex min-w-0 flex-col gap-1 rounded-md border px-3 py-2 text-xs'>
            <p className='text-foreground/90 font-medium tabular-nums'>
              {t(
                'Effective capture on this node: {{enabled}}, limit {{limit}}',
                {
                  enabled: summary.data.capture_enabled
                    ? t('Enabled')
                    : t('Disabled'),
                  limit: formatBytes(summary.data.capture_max_bytes, locale),
                }
              )}
            </p>
            {(summary.data.capture_enabled_override ||
              summary.data.capture_max_bytes_override) && (
              <p className='leading-relaxed'>
                {t(
                  'Environment overrides are active on this node. Saved capture settings apply only where no override is configured.'
                )}
              </p>
            )}
          </div>

          {summary.data.tables.length > 0 && (
            <dl className='bg-background/70 divide-y rounded-md border'>
              {summary.data.tables.map((table) => (
                <div
                  key={table.name}
                  className='flex items-center justify-between gap-4 px-3 py-2 text-xs'
                >
                  <dt className='text-foreground min-w-0 font-mono break-all'>
                    {table.name} ({table.database})
                  </dt>
                  <dd className='text-foreground shrink-0 font-medium tabular-nums'>
                    {table.bytes == null
                      ? t('Unknown')
                      : formatBytes(table.bytes, locale)}
                    {table.estimated && table.bytes != null
                      ? ` (${t('Estimated')})`
                      : ''}
                  </dd>
                </div>
              ))}
            </dl>
          )}
          {usageRetention && (
            <div className='bg-background/70 flex min-w-0 flex-col gap-1 rounded-md border px-3 py-2 text-xs'>
              <p>
                {t('Usage event detail: {{events}} events, oldest {{oldest}}', {
                  events: usageRetention.retained_events.toLocaleString(locale),
                  oldest:
                    usageRetention.oldest_occurred_at > 0
                      ? formatTimestampToDate(usageRetention.oldest_occurred_at)
                      : t('None'),
                })}
              </p>
              <p>
                {t(
                  'Hourly archive: {{rows}} rows; archive boundary: {{boundary}}',
                  {
                    rows: usageRetention.archive_rows.toLocaleString(locale),
                    boundary:
                      usageRetention.raw_boundary > 0
                        ? formatTimestampToDate(usageRetention.raw_boundary)
                        : t('Not started'),
                  }
                )}
              </p>
              <p>
                {t(
                  'Legacy acknowledgements: {{acks}}, {{stale}} without a backing row',
                  {
                    acks: usageRetention.legacy_acknowledgements.toLocaleString(
                      locale
                    ),
                    stale:
                      usageRetention.stale_legacy_acknowledgements.toLocaleString(
                        locale
                      ),
                  }
                )}
              </p>
              <p>
                {t(
                  'Usage event retention: {{days}} days, cleanup batch {{batch}}',
                  {
                    days:
                      usageRetention.retention_days === 0
                        ? t('Unlimited')
                        : usageRetention.retention_days,
                    batch: usageRetention.cleanup_batch,
                  }
                )}
              </p>
            </div>
          )}
        </>
      )}
      <p className='text-xs leading-relaxed'>
        {t(
          'Storage estimates are labeled. PostgreSQL reuses deleted space; returning it to the OS requires VACUUM FULL or pg_repack.'
        )}
      </p>
    </div>
  )
}

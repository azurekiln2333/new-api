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
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'

import type { ModelConcurrencyReading } from '../hooks/use-model-concurrency'
import type { ModelCapacityBound } from '../types'

/** U/L is coverage, not a utilization percentage or an admission guarantee. */
export function ModelConcurrencySummary(props: {
  model: string
  reading?: ModelConcurrencyReading
  pending: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const reading = props.reading
  const entry = reading?.entry
  const boundText = (bound: ModelCapacityBound): string => {
    if (bound.kind === 'unlimited') return '∞'
    if (bound.kind === 'unavailable') return t('Unavailable')
    return formatNumber(bound.value, locale)
  }
  let label = t('Unavailable')
  if (entry) {
    if (
      entry.state === 'known' &&
      entry.resource_ids.length === 0 &&
      entry.configured_limit.kind === 'finite' &&
      entry.configured_limit.value === 0
    ) {
      label = t('No serving pools')
    } else {
      const current =
        entry.current === null
          ? t('Unavailable')
          : formatNumber(entry.current, locale)
      label = `${current}/${boundText(entry.configured_limit)}`
    }
  }
  let accessibleLabel = `${t('Concurrency')}: ${label}`
  if (reading?.stale) accessibleLabel += `: ${t('Stale')}`

  return (
    <div
      role='group'
      aria-label={t('Model concurrency for {{model}}', { model: props.model })}
      className='mr-4 flex h-5 max-w-full min-w-0 shrink-0 flex-wrap items-center gap-1.5 text-xs'
    >
      {props.pending && !reading ? (
        <span
          aria-label={t('Loading...')}
          aria-busy='true'
          className='text-muted-foreground inline-flex h-5 items-center px-1.5 text-sm'
        >
          …
        </span>
      ) : (
        <TooltipProvider delay={0}>
          <Tooltip>
            <TooltipTrigger
              render={
                <StatusBadge
                  label={label}
                  aria-label={accessibleLabel}
                  tabIndex={0}
                  variant={reading?.stale ? 'warning' : 'info'}
                  copyable={false}
                  className='font-mono tabular-nums'
                  data-concurrency-stale={reading?.stale || undefined}
                />
              }
            />
            <TooltipContent className='flex max-h-[min(24rem,70svh)] max-w-[min(20rem,calc(100vw-2rem))] flex-col items-start overflow-y-auto text-left wrap-anywhere'>
              <p>
                {t('Shared serving-pool occupancy, including other models')}
              </p>
              {entry && reading && (
                <>
                  <p>
                    {t('Concurrency limit')}:{' '}
                    {boundText(entry.configured_limit)}
                  </p>
                  <p>
                    {t('Remaining concurrency')}:{' '}
                    {boundText(entry.configured_remaining)}
                  </p>
                  <p>
                    {t('Effective concurrency limit')}:{' '}
                    {boundText(entry.effective_limit)}
                  </p>
                  <p>
                    {t('Effective remaining concurrency')}:{' '}
                    {boundText(entry.effective_remaining)}
                  </p>
                  <p>
                    {t('Scope')}: {t('Cluster')}
                  </p>
                  <p>
                    {t('Last updated')}:{' '}
                    {reading.data.sample_time === null
                      ? t('Unavailable')
                      : formatTimestampToDate(
                          reading.data.sample_time,
                          'milliseconds'
                        )}
                  </p>
                  {reading.data.resources
                    .filter((resource) =>
                      entry.resource_ids.includes(resource.id)
                    )
                    .map((resource) => (
                      <p key={resource.id}>
                        {resource.id}:{' '}
                        {resource.current === null
                          ? t('Unavailable')
                          : formatNumber(resource.current, locale)}
                        /{boundText(resource.configured_limit)}
                      </p>
                    ))}
                  {reading.data.memberships
                    .filter((edge) => entry.membership_ids.includes(edge.id))
                    .map((edge) => (
                      <p key={edge.id}>
                        {edge.channel_pool_id}
                        {edge.account_resource_id
                          ? ` → ${edge.account_resource_id}`
                          : ''}
                      </p>
                    ))}
                  {reading.stale && (
                    <p>
                      {reading.refreshFailed
                        ? t('Last known sample; the latest refresh failed')
                        : t('Stale')}
                    </p>
                  )}
                </>
              )}
            </TooltipContent>
          </Tooltip>
        </TooltipProvider>
      )}
      {reading?.data.enforcement === 'off' && (
        <StatusBadge
          label={t('Counting only')}
          variant='neutral'
          copyable={false}
        />
      )}
      {reading?.refreshFailed && (
        <StatusBadge
          label={t('Refresh failed')}
          variant='warning'
          copyable={false}
          type='text'
        />
      )}
    </div>
  )
}

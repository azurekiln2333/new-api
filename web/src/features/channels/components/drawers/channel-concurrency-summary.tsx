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
import { useContext } from 'react'
import { useTranslation } from 'react-i18next'

import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  ChannelConcurrencyContext,
  useChannelConcurrencyKeyReadings,
  useChannelConcurrencyReading,
} from '../channel-concurrency-context'

/**
 * Live concurrency in the details drawer. It reads the same shared sample the
 * cards use, so opening a visible channel's details issues no extra request and
 * shows the identical number.
 */
export function ChannelConcurrencySummary(props: { channelId: number }) {
  const { t, i18n } = useTranslation()
  const context = useContext(ChannelConcurrencyContext)
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const reading = useChannelConcurrencyReading(props.channelId)

  // R60: an unread sample shows an en-dash numerator in blue-violet against its
  // still-known denominator, never an "Unavailable" text badge.
  const dash = <span className='text-chart-4'>–</span>
  const staleColor = (stale: boolean) => (stale ? 'text-chart-4' : undefined)

  const keys = useChannelConcurrencyKeyReadings(props.channelId)
  let sharedValue: React.ReactNode
  if (!reading) {
    sharedValue = context.isPending ? '…' : dash
  } else if (keys.shared === null || keys.shared === undefined) {
    sharedValue = dash
  } else {
    sharedValue = formatNumber(keys.shared, locale)
  }

  let currentValue: React.ReactNode
  if (!reading) {
    // Only the first sample of this set may be unknown-but-loading. Once the
    // refresh has settled, a missing sample shows an en-dash, not a text badge.
    currentValue = context.isPending ? (
      <span className='text-muted-foreground' aria-busy='true'>
        …
      </span>
    ) : (
      dash
    )
  } else if (reading.current === null) {
    const limit =
      reading.limit === null ? '∞' : formatNumber(reading.limit, locale)
    currentValue = (
      <span
        className='text-chart-4 font-mono text-sm tabular-nums'
        aria-label={`${t('Concurrency')}: – / ${limit}: ${t('No live sample has been read yet')}`}
        title={t('No live sample has been read yet')}
        data-concurrency-stale
      >
        –{' / '}
        {limit}
      </span>
    )
  } else {
    const current = formatNumber(reading.current, locale)
    const limit =
      reading.limit === null ? '∞' : formatNumber(reading.limit, locale)
    currentValue = (
      <span
        className={cn(
          'font-mono text-sm tabular-nums',
          staleColor(reading.stale)
        )}
        aria-label={
          reading.stale ? `${current} / ${limit}: ${t('Stale')}` : undefined
        }
        title={reading.stale ? t('Stale') : undefined}
        data-concurrency-stale={reading.stale || undefined}
      >
        {current}
        <span
          className={reading.stale ? 'text-chart-4' : 'text-muted-foreground'}
        >
          {' / '}
          {limit}
        </span>
      </span>
    )
  }

  let limitValue: React.ReactNode = '-'
  if (reading) {
    limitValue =
      reading.limit === null
        ? t('No limit')
        : formatNumber(reading.limit, locale)
  }

  let scopeValue = '-'
  if (reading) {
    scopeValue = reading.scope === 'cluster' ? t('Cluster') : t('Instance')
  }

  return (
    <section className='space-y-3' aria-label={t('Concurrency')}>
      <h3 className='text-muted-foreground text-xs font-semibold tracking-wider uppercase'>
        {t('Concurrency')}
      </h3>
      <dl className='divide-border divide-y rounded-lg border text-sm'>
        <div className='flex items-center justify-between gap-3 px-3 py-2'>
          <dt className='text-muted-foreground'>{t('Current requests')}</dt>
          <dd data-concurrency-current>{currentValue}</dd>
        </div>
        <div className='flex items-center justify-between gap-3 px-3 py-2'>
          <dt className='text-muted-foreground'>{t('Concurrency limit')}</dt>
          <dd className='font-mono tabular-nums'>{limitValue}</dd>
        </div>
        <div className='flex items-center justify-between gap-3 px-3 py-2'>
          <dt className='text-muted-foreground'>{t('Scope')}</dt>
          <dd>{scopeValue}</dd>
        </div>
        <div className='flex items-center justify-between gap-3 px-3 py-2'>
          <dt className='text-muted-foreground'>{t('Last updated')}</dt>
          <dd className='text-muted-foreground tabular-nums'>
            {reading
              ? formatTimestampToDate(reading.sampleTime, 'milliseconds')
              : '-'}
          </dd>
        </div>
        <div className='flex items-center justify-between gap-3 px-3 py-2'>
          <dt className='text-muted-foreground'>{t('Shared pool')}</dt>
          <dd
            className={cn(
              'font-mono text-sm tabular-nums',
              staleColor(reading?.stale ?? false)
            )}
            data-concurrency-shared
          >
            {sharedValue}
          </dd>
        </div>
        {reading?.stale && reading.refreshFailed ? (
          <div className='px-3 py-2'>
            <dd className='text-muted-foreground text-xs'>
              {t('Last known sample; the latest refresh failed')}
            </dd>
          </div>
        ) : null}
      </dl>
    </section>
  )
}

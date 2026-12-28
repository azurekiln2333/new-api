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
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type { ChannelConcurrencyKeyEntry } from '../../types'
import {
  useChannelConcurrencyKeyReadings,
  useChannelConcurrencyReading,
} from '../channel-concurrency-context'

/**
 * Per-Key concurrency rows shown in the channel details drawer. They read the
 * same shared sample cards use (no extra request): an inherited Key shows its
 * own count plus a Shared pool badge, an independent Key shows its own pool,
 * a Key with no cap (explicit zero, or an inherited Key on an unlimited
 * channel) shows ∞, and any unavailable sample shows Unknown instead of zero.
 */
export function ChannelKeyConcurrencyList(props: { channelId: number }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const reading = useChannelConcurrencyReading(props.channelId)
  const keys = useChannelConcurrencyKeyReadings(props.channelId)
  const rows = Object.values(keys.keys)
  if (!rows.length) return null
  const pending = !reading && keys.pending

  // The denominator is the configured pool cap and stays known when the live
  // sample is unavailable; only the live count becomes Unknown then. A Key with
  // no cap (an inherited Key on an unlimited channel, or an explicit zero) has
  // an open denominator, never Unknown.
  const formatLimit = (row: ChannelConcurrencyKeyEntry): string => {
    if (row.limit !== null) return formatNumber(row.limit, locale)
    return '∞'
  }

  return (
    <section
      className='space-y-3'
      aria-label={t('Key concurrency')}
      data-key-concurrency-list
    >
      <h3 className='text-muted-foreground text-xs font-semibold tracking-wider uppercase'>
        {t('Key concurrency')}
      </h3>
      <dl className='divide-border divide-y rounded-lg border text-sm'>
        {rows.map((row) => (
          <div
            key={row.id}
            data-key-concurrency-row={row.id}
            className='flex items-center justify-between gap-3 px-3 py-2'
          >
            <dt className='text-muted-foreground min-w-0 truncate font-mono text-xs'>
              #{row.id}
            </dt>
            <dd className='flex min-w-0 flex-wrap items-center justify-end gap-1.5'>
              {row.pool === 'shared' && (
                <StatusBadge
                  label={t('Shared pool')}
                  variant='neutral'
                  size='sm'
                  copyable={false}
                  showDot={false}
                  title={t('Shares the channel shared pool')}
                />
              )}
              {pending ? (
                <span className='text-muted-foreground' aria-busy='true'>
                  …
                </span>
              ) : (
                <span
                  className={
                    row.current === null
                      ? 'text-chart-4 font-mono text-xs tabular-nums'
                      : 'font-mono text-xs tabular-nums'
                  }
                  title={
                    row.current === null
                      ? t('No live sample has been read yet')
                      : undefined
                  }
                  data-key-concurrency-value={row.id}
                >
                  {row.current === null
                    ? '–'
                    : formatNumber(row.current, locale)}
                  {' / '}
                  {formatLimit(row)}
                </span>
              )}
            </dd>
          </div>
        ))}
      </dl>
    </section>
  )
}

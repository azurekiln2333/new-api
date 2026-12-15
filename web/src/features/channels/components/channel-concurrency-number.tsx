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

import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import type { ChannelConcurrencyLastKnown, ConcurrencyReading } from '../types'

/**
 * R60 card reading: the number only.
 *
 * A fresh sample is `live/limit` in the normal foreground colour. An
 * unavailable or overdue sample keeps the same channel's last real count in the
 * muted blue-purple tone, because a status word on the card is what the user
 * asked to remove. The limit and scope stay the newest configuration the
 * server reported; only the count is retained. The reason is exposed only
 * through the tooltip and the accessible name. A channel that never produced a
 * number shows a quiet dash.
 */
export function ChannelConcurrencyNumber(props: {
  reading: ConcurrencyReading | null
  lastKnown: ChannelConcurrencyLastKnown | undefined
  /** Interface locale from `toIntlLocale`, absent when the tag is unusable. */
  locale: string | undefined
}) {
  const { t } = useTranslation()
  const live =
    props.reading && props.reading.current !== null ? props.reading : null
  // The count is either live or this channel's own retained number. Both are
  // looked up by channel id upstream, so one channel's value can never stand in
  // for another's. Configuration follows the newest server answer.
  const current = live ? live.current : props.lastKnown?.current
  if (current === undefined) {
    return <span className='text-muted-foreground'>-</span>
  }
  const limit = live ? live.limit : (props.lastKnown?.limit ?? null)
  const scope = live ? live.scope : props.lastKnown?.scope
  const sampleTime = live ? live.sampleTime : (props.lastKnown?.sampleTime ?? 0)
  const label =
    limit === null
      ? `${formatNumber(current, props.locale)} / ∞`
      : `${formatNumber(current, props.locale)}/${formatNumber(limit, props.locale)}`
  const unavailable = live === null
  const stale = props.reading?.stale === true
  // The accessible name states the newest reason first; the tooltip lists every
  // applicable one.
  const reasons: string[] = []
  if (unavailable) reasons.push(t('Unavailable'))
  if (stale) {
    reasons.push(
      props.reading?.refreshFailed
        ? t('Last known sample; the latest refresh failed')
        : t('Stale')
    )
  }
  const ariaReason = reasons.at(-1)
  const muted = stale || unavailable
  const tone = cn(
    'rounded-sm font-mono text-sm whitespace-nowrap tabular-nums focus-visible:ring-ring focus-visible:ring-2 focus-visible:outline-none',
    muted ? 'text-concurrency-muted' : 'text-foreground'
  )

  return (
    <span className='inline-flex min-w-0 items-center gap-1.5'>
      <TooltipProvider delay={100}>
        <Tooltip>
          <TooltipTrigger
            render={
              <span
                // Focusable like the response and last-tested cells in the same
                // card, so the reason and full reading stay reachable by
                // keyboard as well as hover.
                tabIndex={0}
                className={tone}
                aria-label={ariaReason ? `${label}: ${ariaReason}` : undefined}
                data-concurrency-stale={muted || undefined}
              />
            }
          >
            {label}
          </TooltipTrigger>
          <TooltipContent side='top' className='text-left'>
            {[
              `${t('Current requests')}: ${formatNumber(current, props.locale)}`,
              limit === null
                ? `${t('Concurrency limit')}: ${t('No limit')}`
                : `${t('Concurrency limit')}: ${formatNumber(limit, props.locale)}`,
              `${t('Scope')}: ${scope === 'cluster' ? t('Cluster') : t('Instance')}`,
              ...(sampleTime > 0
                ? [
                    `${t('Last updated')}: ${formatTimestampToDate(sampleTime, 'milliseconds')}`,
                  ]
                : []),
              ...reasons,
            ].map((line) => (
              <p key={line}>{line}</p>
            ))}
          </TooltipContent>
        </Tooltip>
      </TooltipProvider>
    </span>
  )
}

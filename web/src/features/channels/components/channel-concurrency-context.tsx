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
/* eslint-disable react-refresh/only-export-components */
import { createContext, useContext } from 'react'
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

import { ChannelConcurrencyNumber } from './channel-concurrency-number'
import type {
  ChannelConcurrencyEntry,
  ChannelConcurrencyLastKnown,
  ConcurrencyReading,
} from '../types'

export type ChannelConcurrencyContextValue = {
  entriesById: Record<number, ChannelConcurrencyEntry>
  /**
   * Last real reading per channel, kept across an unavailable or failed
   * refresh so a card can keep showing a number instead of a status word.
   * Keyed by channel id, so one channel's value never stands in for another.
   */
  lastKnownById?: Record<number, ChannelConcurrencyLastKnown>
  /** True while the first sample of this visible set is still loading. */
  isPending: boolean
  /** True when the displayed sample is no longer current. */
  stale: boolean
  /** True when the latest refresh actually failed (age alone is not failure). */
  refreshFailed: boolean
}

/** Retained per-channel sample and the live reading shape used by consumers. */
export type { ChannelConcurrencyLastKnown, ConcurrencyReading }

const EMPTY: ChannelConcurrencyContextValue = {
  entriesById: {},
  isPending: false,
  stale: false,
  refreshFailed: false,
}

export const ChannelConcurrencyContext =
  createContext<ChannelConcurrencyContextValue>(EMPTY)

/** Live reading for one channel, or null when this set has not sampled it. */
export function useChannelConcurrencyReading(
  channelId: number | null
): ConcurrencyReading | null {
  const context = useContext(ChannelConcurrencyContext)
  if (channelId === null) return null
  const entry = context.entriesById[channelId]
  if (!entry) return null
  return {
    current: entry.current,
    limit: entry.limit,
    scope: entry.scope,
    sampleTime: entry.sample_time,
    stale: context.stale,
    refreshFailed: context.refreshFailed,
  }
}

/**
 * `current / cap` for one channel.
 *
 * Channel cards use `numericOnly` (R60): a fresh reading is the number in the
 * normal foreground colour, an unavailable or overdue reading keeps that
 * channel's last real number in a blue-purple tone, and the reason lives only in
 * the tooltip and accessible name. A channel that has never produced a number
 * shows a quiet dash. Other surfaces keep the status-badge presentation.
 */
export function ChannelConcurrencyCell(props: {
  channelId: number | null
  /** Tag aggregate rows have no channel of their own to sample. */
  aggregate?: boolean
  /** Channel cards show only the number; statuses stay in tooltip/aria. */
  numericOnly?: boolean
}) {
  const { t, i18n } = useTranslation()
  const context = useContext(ChannelConcurrencyContext)
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  // Hooks stay unconditional; an aggregate row simply owns no channel to look
  // up and falls back to the dash below.
  const reading = useChannelConcurrencyReading(
    props.aggregate ? null : props.channelId
  )
  const lastKnown =
    props.channelId === null
      ? undefined
      : context.lastKnownById?.[props.channelId]

  if (props.aggregate || props.channelId === null) {
    return <span className='text-muted-foreground'>-</span>
  }

  if (props.numericOnly) {
    return (
      <ChannelConcurrencyNumber
        reading={reading}
        lastKnown={lastKnown}
        locale={locale}
      />
    )
  }

  if (!reading || reading.current === null) {
    if (!reading && context.isPending) {
      return (
        <span className='text-muted-foreground' aria-busy='true'>
          …
        </span>
      )
    }
    return (
      <span className='inline-flex min-w-0 flex-wrap items-center gap-1.5'>
        <StatusBadge
          label={t('Unavailable')}
          variant={reading?.stale ? 'warning' : 'neutral'}
          size='sm'
          copyable={false}
          showDot={false}
          aria-label={
            reading?.stale ? `${t('Unavailable')}: ${t('Stale')}` : undefined
          }
          title={
            reading?.stale
              ? `${t('Unavailable')}: ${t('Stale')}`
              : t('Unavailable')
          }
          data-concurrency-stale={reading?.stale || undefined}
        />
        {reading?.stale && reading.refreshFailed ? (
          <StatusBadge
            label={t('Refresh failed')}
            variant='warning'
            type='text'
            size='sm'
            copyable={false}
            showDot={false}
            data-concurrency-stale
          />
        ) : null}
      </span>
    )
  }

  const current = formatNumber(reading.current, locale)
  const label =
    reading.limit === null
      ? `${current} / ∞`
      : `${current}/${formatNumber(reading.limit, locale)}`
  // A stale sample keeps its warning colour and accessible explanation.
  let variant: 'warning' | 'neutral' | 'info' = 'info'
  if (reading.stale) {
    variant = 'warning'
  } else if (reading.limit === null) {
    variant = 'neutral'
  }

  return (
    <span className='inline-flex min-w-0 flex-wrap items-center gap-1.5'>
      <TooltipProvider delay={100}>
        <Tooltip>
          <TooltipTrigger
            render={
              <StatusBadge
                label={label}
                variant={variant}
                size='sm'
                copyable={false}
                showDot={false}
                className='font-mono tabular-nums'
                aria-label={
                  reading.stale ? `${label}: ${t('Stale')}` : undefined
                }
                data-concurrency-stale={reading.stale || undefined}
              />
            }
          />
          <TooltipContent side='top' className='text-left'>
            {[
              `${t('Current requests')}: ${current}`,
              reading.limit === null
                ? `${t('Concurrency limit')}: ${t('No limit')}`
                : `${t('Concurrency limit')}: ${formatNumber(reading.limit, locale)}`,
              `${t('Scope')}: ${reading.scope === 'cluster' ? t('Cluster') : t('Instance')}`,
              `${t('Last updated')}: ${formatTimestampToDate(reading.sampleTime, 'milliseconds')}`,
            ].map((line) => (
              <p key={line}>{line}</p>
            ))}
            {reading.stale ? (
              <p>
                {reading.refreshFailed
                  ? t('Last known sample; the latest refresh failed')
                  : t('Stale')}
              </p>
            ) : null}
          </TooltipContent>
        </Tooltip>
      </TooltipProvider>
      {reading.stale && reading.refreshFailed ? (
        <StatusBadge
          label={t('Refresh failed')}
          variant='warning'
          type='text'
          size='sm'
          copyable={false}
          showDot={false}
          data-concurrency-stale
        />
      ) : null}
    </span>
  )
}

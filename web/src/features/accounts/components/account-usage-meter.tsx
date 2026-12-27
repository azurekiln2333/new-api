import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  summarizeAccountUsage,
  usageBarClass,
  usageToneTextClass,
  usageWindowTone,
  type AccountQuotaBucket,
  type UsageWindowRow,
} from '../lib/usage-summary'
import type { AccountUsage } from '../types'
import { AccountReasonLine } from './account-reason-line'

/** A row has room for two lines; what does not fit opens from the row. */
const INLINE_LIMITS = 2

/** `in 2h` or `3m ago`, in the reader's language. */
function relativeTime(seconds: number, locale: string | undefined): string {
  const distance = Math.abs(seconds)
  const formatter = new Intl.RelativeTimeFormat(locale, { style: 'narrow' })
  if (distance < 3600) {
    return formatter.format(Math.round(seconds / 60), 'minute')
  }
  if (distance < 86400) {
    return formatter.format(Math.round(seconds / 3600), 'hour')
  }
  return formatter.format(Math.round(seconds / 86400), 'day')
}

/**
 * Counts on once a minute while the row is mounted. A single interval per
 * mounted cell is cheaper than re-rendering the whole table on a timer, and it
 * stops as soon as the row unmounts.
 */
function useMinuteTick(): number {
  const [current, setCurrent] = useState(() => Math.floor(Date.now() / 1000))
  useEffect(() => {
    const timer = window.setInterval(() => {
      setCurrent(Math.floor(Date.now() / 1000))
    }, 60_000)
    return () => window.clearInterval(timer)
  }, [])
  return current
}

function UsageWindowLine(props: {
  window: UsageWindowRow
  /** Model names need more room than `5h`; the reset time gives some of its own. */
  wideLabel: boolean
  now: number
  locale: string | undefined
}) {
  const { t } = useTranslation()
  const { window: row, now, locale } = props
  const tone = usageWindowTone(row)
  const percent = row.percent
  const resets =
    row.resetAt && row.resetAt > now
      ? t('Resets {{time}}', { time: relativeTime(row.resetAt - now, locale) })
      : ''
  return (
    <div
      data-usage-window={row.id}
      role='group'
      aria-label={t(row.label)}
      className='flex min-w-0 items-center gap-1.5'
    >
      <span
        title={t(row.label)}
        className={cn(
          'text-muted-foreground shrink-0 truncate',
          props.wideLabel ? 'w-20' : 'w-11'
        )}
      >
        {t(row.label)}
      </span>
      <span
        role='progressbar'
        aria-label={t(row.label)}
        aria-valuenow={percent ?? undefined}
        aria-valuemin={0}
        aria-valuemax={100}
        className='bg-muted relative h-1.5 min-w-8 flex-1 overflow-hidden rounded-full'
      >
        <span
          className={cn(
            'absolute inset-y-0 left-0 rounded-full',
            usageBarClass(tone)
          )}
          style={{ width: `${percent ?? 0}%` }}
        />
      </span>
      <span className={cn('w-8 shrink-0 text-end', usageToneTextClass(tone))}>
        {percent !== null && `${formatNumber(percent, locale)}%`}
      </span>
      <span
        title={row.resetAt ? formatTimestampToDate(row.resetAt) : undefined}
        className={cn(
          'text-muted-foreground truncate',
          props.wideLabel ? 'min-w-0' : 'w-22 shrink-0'
        )}
      >
        {resets}
      </span>
    </div>
  )
}

function UsageBucketLine(props: {
  bucket: AccountQuotaBucket
  locale: string | undefined
}) {
  const { t } = useTranslation()
  const { bucket, locale } = props
  let value = t('Quota is unknown')
  if (bucket.status === 'error') {
    value = t('Failed to fetch quota')
  } else if (bucket.wireState === 'unlimited') {
    value = t('Unlimited')
  } else if (typeof bucket.remaining === 'number') {
    value = `${formatNumber(bucket.remaining, locale)} ${t(bucket.unit)}`
  } else if (typeof bucket.utilization === 'number') {
    value = `${formatNumber(bucket.utilization, locale)}%`
  }
  return (
    <div
      data-usage-bucket={bucket.id}
      className='flex min-w-0 items-center gap-1.5'
    >
      <span
        title={t(bucket.label)}
        className='text-muted-foreground min-w-0 truncate'
      >
        {t(bucket.label)}
      </span>
      <span
        className={cn(
          'shrink-0',
          bucket.status === 'error' && 'text-destructive'
        )}
      >
        {value}
      </span>
    </div>
  )
}

export interface AccountUsageMeterProps {
  snapshot?: AccountUsage | null
  supported?: boolean
  /** Extra failure reason that is not part of the stored snapshot. */
  errorMessage?: string
  /** The server is about to fetch the first usage on its own. */
  waiting?: boolean
  /** Puts the update time under the limits instead of beside them. */
  stacked?: boolean
  className?: string
}

/**
 * Compact usage: one line per limit with a bar, the used share and the reset
 * time. Two limits stay in view, so every row keeps the same height; the others
 * open from the row. Balances in a unit of their own (credits, core hours) are
 * label and value instead of a made-up bar.
 */
export function AccountUsageMeter(props: AccountUsageMeterProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const summary = summarizeAccountUsage(props.snapshot, props.supported ?? true)
  const now = useMinuteTick()
  const error = t(props.errorMessage || summary.errorMessage)
  const wideLabel = summary.windows.some((window) => t(window.label).length > 5)
  const lines = [
    ...summary.windows.map((window) => (
      <UsageWindowLine
        key={window.id}
        window={window}
        wideLabel={wideLabel}
        now={now}
        locale={locale}
      />
    )),
    ...summary.buckets.map((bucket) => (
      <UsageBucketLine key={bucket.id} bucket={bucket} locale={locale} />
    )),
  ]
  const hidden = lines.slice(INLINE_LIMITS)
  const moreLabel = t('+{{count}} more windows', { count: hidden.length })
  const age = summary.fetchedAt ? Math.max(0, now - summary.fetchedAt) : 0
  if (lines.length === 0) {
    if (error) {
      return (
        <AccountReasonLine
          title={t('The last usage refresh failed')}
          text={error}
        />
      )
    }
    if (!props.waiting) return null
    return (
      <p
        data-table-text='secondary'
        className='text-muted-foreground truncate text-xs'
      >
        {t('Waiting for the first refresh')}
      </p>
    )
  }

  return (
    <div
      data-slot='account-usage'
      data-table-text='secondary'
      className={cn(
        'flex min-w-0 text-xs tabular-nums',
        props.stacked ? 'flex-col gap-1' : 'items-center gap-3',
        props.className
      )}
    >
      <div className={cn('min-w-0 space-y-1', !props.stacked && 'flex-1')}>
        {lines.slice(0, INLINE_LIMITS)}
      </div>
      <div
        className={cn(
          'flex min-w-0',
          props.stacked ? 'items-center gap-3' : 'w-23 shrink-0 flex-col gap-1'
        )}
      >
        {summary.fetchedAt ? (
          <p
            className='text-muted-foreground max-w-full shrink-0 truncate'
            title={formatTimestampToDate(summary.fetchedAt)}
          >
            {age < 60
              ? t('Updated just now')
              : t('Updated {{ago}}', { ago: relativeTime(-age, locale) })}
          </p>
        ) : null}
        {(error || hidden.length > 0) && (
          <div className='flex max-w-full min-w-0 items-center gap-1.5'>
            {error && (
              <AccountReasonLine
                title={t('The last usage refresh failed')}
                text={error}
                className='min-w-0'
              />
            )}
            {hidden.length > 0 && (
              <Popover>
                <PopoverTrigger
                  render={
                    <button
                      type='button'
                      aria-label={moreLabel}
                      title={moreLabel}
                      className='text-muted-foreground hover:text-foreground focus-visible:ring-ring min-w-0 truncate rounded-sm underline decoration-dotted underline-offset-2 focus-visible:ring-2 focus-visible:outline-none'
                    />
                  }
                >
                  {error
                    ? `+${formatNumber(hidden.length, locale)}`
                    : moreLabel}
                </PopoverTrigger>
                <PopoverContent align='start' className='w-72 text-xs'>
                  {hidden}
                </PopoverContent>
              </Popover>
            )}
          </div>
        )}
      </div>
    </div>
  )
}

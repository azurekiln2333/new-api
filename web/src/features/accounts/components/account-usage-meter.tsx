import { AlertTriangle } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampRelative } from '@/lib/format'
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

function formatResetCountdown(
  resetAt: number | null,
  now: number,
  locale: string | undefined
): string {
  if (!resetAt) return ''
  const seconds = resetAt - now
  if (seconds <= 0) return ''
  const formatter = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' })
  if (seconds < 3600) {
    return formatter.format(Math.round(seconds / 60), 'minute')
  }
  if (seconds < 86400) {
    return formatter.format(Math.round(seconds / 3600), 'hour')
  }
  return formatter.format(Math.round(seconds / 86400), 'day')
}

/**
 * Counts down once a minute while the row is mounted. A single interval per
 * mounted cell is cheaper than re-rendering the whole table on a timer, and it
 * stops as soon as the row unmounts.
 */
function useMinuteTick(enabled: boolean): number {
  const [current, setCurrent] = useState(() => Math.floor(Date.now() / 1000))
  // Reading the clock happens in the interval only; the mount value comes from
  // the lazy initializer, so the effect never triggers a second render.
  useEffect(() => {
    if (!enabled) return
    const timer = window.setInterval(() => {
      setCurrent(Math.floor(Date.now() / 1000))
    }, 60_000)
    return () => window.clearInterval(timer)
  }, [enabled])
  return current
}

function UsageWindowLine(props: {
  window: UsageWindowRow
  now: number
  locale: string | undefined
}) {
  const { t } = useTranslation()
  const { window: row, now, locale } = props
  const tone = usageWindowTone(row)
  const percent = row.percent
  const countdown = formatResetCountdown(row.resetAt, now, locale)
  return (
    <div
      data-usage-window={row.id}
      role='group'
      aria-label={t(row.label)}
      className='flex min-w-0 items-center gap-1.5'
    >
      <span className='text-muted-foreground w-11 shrink-0 truncate text-[11px] tabular-nums'>
        {t(row.label)}
      </span>
      <span
        role='progressbar'
        aria-label={t(row.label)}
        aria-valuenow={percent ?? undefined}
        aria-valuemin={0}
        aria-valuemax={100}
        className='bg-muted relative h-1 min-w-0 flex-1 overflow-hidden rounded-full'
      >
        <span
          className={cn(
            'absolute inset-y-0 left-0 rounded-full',
            usageBarClass(tone)
          )}
          style={{ width: `${percent ?? 0}%` }}
        />
      </span>
      <span
        className={cn(
          'w-9 shrink-0 text-end text-[11px] tabular-nums',
          usageToneTextClass(tone)
        )}
      >
        {percent === null ? '-' : `${formatNumber(percent, locale)}%`}
      </span>
      <span className='text-muted-foreground hidden w-16 shrink-0 truncate text-[11px] tabular-nums sm:inline'>
        {countdown}
      </span>
    </div>
  )
}

function UsageBucketLine(props: { bucket: AccountQuotaBucket }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const bucket = props.bucket
  let value = '-'
  if (bucket.status === 'unfetched') {
    value = t('Quota is unknown')
  } else if (bucket.status === 'error') {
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
      className='flex min-w-0 items-center gap-1.5 text-[11px]'
    >
      <span className='text-muted-foreground w-11 shrink-0 truncate'>
        {t(bucket.label)}
      </span>
      <span
        className={cn(
          'min-w-0 flex-1 truncate text-end tabular-nums',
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
  className?: string
}

/**
 * Compact usage cell: one row per window with a 4px bar, percentage and reset
 * countdown. Windows past the second one collapse behind a hover tooltip so a
 * row never grows taller than the rest of the table; native-unit balances
 * (credits, core hours) render as label/value lines instead of a fake bar.
 */
export function AccountUsageMeter(props: AccountUsageMeterProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const summary = summarizeAccountUsage(props.snapshot, props.supported ?? true)
  const now = useMinuteTick(summary.windows.length > 0)
  let errorText = ''
  if (props.errorMessage) {
    errorText = t(props.errorMessage)
  } else if (summary.errorMessage) {
    errorText = t(summary.errorMessage)
  }
  const showUnsupported =
    !summary.supported &&
    summary.windows.length === 0 &&
    summary.buckets.length === 0
  const showEmpty =
    summary.supported &&
    !errorText &&
    summary.windows.length === 0 &&
    summary.buckets.length === 0

  const primary = summary.windows.slice(0, 2)
  const overflow = summary.windows.slice(2)

  return (
    <div
      data-slot='account-usage'
      className={cn(
        'max-w-full min-w-0 space-y-1 overflow-hidden text-xs',
        props.className
      )}
    >
      {primary.map((row) => (
        <UsageWindowLine key={row.id} window={row} now={now} locale={locale} />
      ))}
      {overflow.length > 0 && (
        <Tooltip>
          <TooltipTrigger
            render={
              <button
                type='button'
                className='text-muted-foreground hover:text-foreground text-[11px] underline decoration-dotted underline-offset-2'
              >
                {t('+{{count}} more windows', { count: overflow.length })}
              </button>
            }
          />
          <TooltipContent className='w-56'>
            <div className='space-y-1'>
              {overflow.map((row) => (
                <UsageWindowLine
                  key={row.id}
                  window={row}
                  now={now}
                  locale={locale}
                />
              ))}
            </div>
          </TooltipContent>
        </Tooltip>
      )}
      {summary.buckets.map((bucket) => (
        <UsageBucketLine key={bucket.id} bucket={bucket} />
      ))}
      {errorText && (
        <Tooltip>
          <TooltipTrigger
            render={
              <p
                role='alert'
                className='text-destructive flex max-w-full min-w-0 items-start gap-1'
              >
                <AlertTriangle
                  className='mt-0.5 size-3 shrink-0'
                  aria-hidden='true'
                />
                <span className='line-clamp-1 min-w-0 flex-1 break-all'>
                  {errorText}
                </span>
              </p>
            }
          />
          <TooltipContent className='max-w-[320px] break-words whitespace-pre-wrap'>
            {errorText}
          </TooltipContent>
        </Tooltip>
      )}
      {showUnsupported && (
        <p className='text-muted-foreground line-clamp-1 text-[11px]'>
          {t('This platform does not offer a usage query')}
        </p>
      )}
      {showEmpty && (
        <p className='text-muted-foreground line-clamp-1 text-[11px]'>
          {t('Usage has not been fetched')}
        </p>
      )}
      {summary.fetchedAt ? (
        <p className='text-muted-foreground truncate text-[10px] tabular-nums'>
          {t('Updated {{time}}', {
            time: formatTimestampRelative(summary.fetchedAt, 'seconds', locale),
          })}
        </p>
      ) : null}
    </div>
  )
}

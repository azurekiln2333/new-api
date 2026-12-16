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
import { getRouteApi } from '@tanstack/react-router'
import { Zap } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { CartesianGrid, Line, LineChart, XAxis, YAxis } from 'recharts'

import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { QuotaDetailsPopover } from '@/components/quota-details-popover'
import { StatBadge } from '@/components/stat-badge'
import { Button } from '@/components/ui/button'
import {
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
} from '@/components/ui/chart'
import { Skeleton } from '@/components/ui/skeleton'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useMediaQuery } from '@/hooks/use-media-query'
import { toIntlLocale } from '@/i18n/languages'
import { formatCompactNumber, formatLogQuota, formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { getLogStats, getUserLogStats } from '../api'
import { DEFAULT_LOG_STATS } from '../constants'
import { formatCacheHitRate } from '../lib/format'
import { buildLogStatsParams } from '../lib/utils'
import type { AdminLogUserScope, GetLogStatsParams } from '../types'
import {
  useLogsViewScope,
  useUsageLogsContext,
  type LogsViewAccess,
} from './usage-logs-provider'

const route = getRouteApi('/_authenticated/usage-logs/$section')

/**
 * A rate card opens the trend on its own series. Its whole box is the control,
 * so a click anywhere on the advertised value opens the trend the card shows;
 * the trend itself switches between both series once open.
 */
function RateStatBadge(props: {
  label: string
  value: string
  accent: string
  onOpenTrend: () => void
}) {
  return (
    <Button
      type='button'
      variant='ghost'
      size='sm'
      aria-haspopup='dialog'
      aria-label={`${props.label} ${props.value}`}
      onClick={props.onOpenTrend}
      className='border-border/60 bg-muted/25 hover:border-border hover:bg-muted/50 h-7 cursor-pointer gap-1 rounded-md border px-1.5 text-[10px] font-normal whitespace-nowrap shadow-xs transition-colors sm:gap-2 sm:px-2.5 sm:text-xs'
    >
      <span
        className={cn('h-3.5 w-0.5 rounded-full max-sm:hidden', props.accent)}
        aria-hidden='true'
      />
      <span className='text-muted-foreground'>{props.label}</span>
      <span className='text-foreground/85 font-mono font-semibold tabular-nums'>
        {props.value}
      </span>
    </Button>
  )
}

// Which series the trend draws. `both` keeps both axes and both lines.
type RateTrendMetric = 'rpm' | 'tpm' | 'both'

function CommonLogRateHistory(props: {
  metric: RateTrendMetric
  onMetricChange: (metric: RateTrendMetric) => void
  params: GetLogStatsParams
  viewAccess: LogsViewAccess
  userScope: AdminLogUserScope
  userId: number | undefined
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const showRPM = props.metric !== 'tpm'
  const showTPM = props.metric !== 'rpm'
  const start = props.params.start_timestamp
  const end = props.params.end_timestamp
  const validRange =
    start !== undefined &&
    end !== undefined &&
    Number.isSafeInteger(start) &&
    Number.isSafeInteger(end) &&
    start > 0 &&
    end >= start &&
    Number.isFinite(new Date(start * 1000).getTime()) &&
    Number.isFinite(new Date(end * 1000).getTime())
  const { data, isPending, isError, refetch } = useQuery({
    queryKey: [
      'usage-logs-rates',
      props.viewAccess,
      props.userScope,
      props.userId,
      props.params,
    ],
    enabled: validRange,
    placeholderData: undefined,
    queryFn: async ({ signal }) => {
      const params = { ...props.params, include_rates: true }
      const response =
        props.viewAccess === 'self'
          ? await getUserLogStats(params, signal)
          : await getLogStats(params, signal)
      return requireServerSuccess(response)
    },
  })

  if (!validRange) {
    return (
      <EmptyState
        title={t('Time range')}
        description={`${t('Select start time')} / ${t('Select end time')}`}
      />
    )
  }
  if (isPending) {
    return (
      <div role='status' aria-label={t('Loading')}>
        <LoadingState />
      </div>
    )
  }
  if (isError || !data) {
    return (
      <ErrorState
        title={t('Failed to load logs')}
        onRetry={() => void refetch()}
      />
    )
  }

  const rates = data.data?.rates
  const bucketSeconds = data.data?.bucket_seconds
  const hasSeries =
    Array.isArray(rates) &&
    rates.length > 0 &&
    rates.length <= 1440 &&
    typeof bucketSeconds === 'number' &&
    Number.isSafeInteger(bucketSeconds) &&
    bucketSeconds >= 60 &&
    rates.every(
      (point) =>
        Number.isSafeInteger(point.timestamp) &&
        Number.isFinite(point.rpm) &&
        point.rpm >= 0 &&
        Number.isFinite(point.tpm) &&
        point.tpm >= 0
    )
  const axisTime = new Intl.DateTimeFormat(locale, {
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  })
  const tooltipTime = new Intl.DateTimeFormat(locale, {
    dateStyle: 'medium',
    timeStyle: 'medium',
  })
  const rpmLabel = `${t('RPM')} · ${t('Requests per minute')}`
  const tpmLabel = `${t('TPM')} · ${t('Tokens per minute')}`
  let chartLabel = `${t('Requests per minute')} / ${t('Tokens per minute')}`
  if (props.metric === 'rpm') chartLabel = t('Requests per minute')
  if (props.metric === 'tpm') chartLabel = t('Tokens per minute')

  return (
    <div className='space-y-3'>
      <Tabs
        value={props.metric}
        onValueChange={(value) => {
          if (value === 'rpm' || value === 'tpm' || value === 'both') {
            props.onMetricChange(value)
          }
        }}
      >
        <TabsList
          aria-label={t('Rates to show')}
          className='grid w-full grid-cols-3 sm:w-fit sm:min-w-64'
        >
          <TabsTrigger value='rpm'>{t('RPM')}</TabsTrigger>
          <TabsTrigger value='tpm'>{t('TPM')}</TabsTrigger>
          <TabsTrigger value='both'>{t('Both')}</TabsTrigger>
        </TabsList>
      </Tabs>
      <p className='text-muted-foreground text-xs'>
        {t('Time range')}: {tooltipTime.format(new Date(start * 1000))} –{' '}
        {tooltipTime.format(new Date(end * 1000))}
      </p>
      {!hasSeries ? (
        <EmptyState title={t('No history data available')} />
      ) : (
        <>
          <p className='text-muted-foreground text-xs'>
            {t('Per-minute averages in buckets of up to {{seconds}} seconds', {
              seconds: formatNumber(bucketSeconds, locale),
            })}
          </p>
          <div className='flex flex-wrap items-center justify-between gap-2 text-xs'>
            {showRPM && (
              <span className='text-rose-600 dark:text-rose-400'>
                <span
                  aria-hidden='true'
                  className='mr-1 inline-block w-4 border-t-2 border-rose-500'
                />
                {rpmLabel}
              </span>
            )}
            {showTPM && (
              <span className='text-sky-600 dark:text-sky-400'>
                <span
                  aria-hidden='true'
                  className='mr-1 inline-block w-4 border-t-2 border-dashed border-sky-500'
                />
                {tpmLabel}
              </span>
            )}
          </div>
          <ChartContainer
            role='figure'
            aria-label={chartLabel}
            className='aspect-auto h-64 w-full min-w-0 sm:h-80'
            config={{
              rpm: { label: rpmLabel, color: 'var(--color-rose-500)' },
              tpm: { label: tpmLabel, color: 'var(--color-sky-500)' },
            }}
          >
            <LineChart
              data={rates}
              accessibilityLayer
              margin={{ top: 12, right: 4, bottom: 0, left: 4 }}
            >
              <CartesianGrid vertical={false} />
              <XAxis
                dataKey='timestamp'
                type='number'
                domain={['dataMin', 'dataMax']}
                tickFormatter={(value: number) =>
                  axisTime.format(new Date(value * 1000))
                }
                minTickGap={36}
              />
              {showRPM && (
                <YAxis
                  yAxisId='rpm'
                  width={56}
                  domain={[0, 'auto']}
                  tickFormatter={(value: number) =>
                    formatCompactNumber(value, locale)
                  }
                  stroke='var(--color-rpm)'
                />
              )}
              {showTPM && (
                <YAxis
                  yAxisId='tpm'
                  orient='right'
                  width={72}
                  domain={[0, 'auto']}
                  tickFormatter={(value: number) =>
                    formatCompactNumber(value, locale)
                  }
                  stroke='var(--color-tpm)'
                />
              )}
              <ChartTooltip
                content={
                  <ChartTooltipContent
                    labelFormatter={(_label, payload) =>
                      tooltipTime.format(
                        new Date(Number(payload[0]?.payload?.timestamp) * 1000)
                      )
                    }
                    formatter={(value, name) => (
                      <div className='flex flex-1 justify-between gap-4'>
                        <span>{name === 'rpm' ? rpmLabel : tpmLabel}</span>
                        <span className='font-mono tabular-nums'>
                          {formatNumber(Number(value), locale)}
                        </span>
                      </div>
                    )}
                  />
                }
              />
              {showRPM && (
                <Line
                  yAxisId='rpm'
                  dataKey='rpm'
                  type='linear'
                  stroke='var(--color-rpm)'
                  strokeWidth={2}
                  dot={rates.length === 1}
                  isAnimationActive={false}
                />
              )}
              {showTPM && (
                <Line
                  yAxisId='tpm'
                  dataKey='tpm'
                  type='linear'
                  stroke='var(--color-tpm)'
                  strokeWidth={2}
                  strokeDasharray='5 3'
                  dot={rates.length === 1}
                  isAnimationActive={false}
                />
              )}
            </LineChart>
          </ChartContainer>
        </>
      )}
    </div>
  )
}

export function CommonLogsStats() {
  const { t, i18n } = useTranslation()
  const [historyOpen, setHistoryOpen] = useState(false)
  const [rateTrendMetric, setRateTrendMetric] =
    useState<RateTrendMetric>('both')
  const isMobile = useMediaQuery('(max-width: 640px)')
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { isAdminView: isAdmin, userScope, viewAccess } = useLogsViewScope()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const searchParams = route.useSearch()
  const { sensitiveVisible, setDetailDialogCount } = useUsageLogsContext()
  // The usage facts do not carry the request-plugin audit record, so the
  // statistics endpoints refuse an audit filter. Totals stay unfiltered and
  // the caller labels them as covering all requests.
  const statsParams = useMemo(() => {
    const params = buildLogStatsParams({
      searchParams,
      columnFilters: [],
      isAdmin,
      userScope,
    })
    delete params.audit_filter
    return params
  }, [searchParams, isAdmin, userScope])

  const {
    data: statsResult,
    isLoading,
    isError,
    refetch,
  } = useQuery({
    queryKey: ['usage-logs-stats', viewAccess, userScope, userId, statsParams],
    queryFn: async ({ signal }) => {
      const result = isAdmin
        ? requireServerSuccess(await getLogStats(statsParams, signal))
        : requireServerSuccess(await getUserLogStats(statsParams, signal))

      return {
        stats: result.data ?? DEFAULT_LOG_STATS,
        coverage: result.coverage,
      }
    },
    placeholderData: (previousData, previousQuery) => {
      const previousKey = previousQuery?.queryKey
      if (
        previousKey?.[1] !== viewAccess ||
        previousKey?.[2] !== userScope ||
        previousKey?.[3] !== userId
      ) {
        return undefined
      }
      return previousData
    },
  })
  const stats = statsResult?.stats
  const coverage = statsResult?.coverage
  const hasObservedUsage = Boolean(
    stats &&
    [
      stats.quota,
      stats.rpm,
      stats.tpm,
      stats.cache_read_tokens ?? 0,
      stats.input_tokens ?? 0,
    ].some((value) => value !== 0)
  )
  const hasNoVerifiedUsage = coverage?.complete !== true && !hasObservedUsage
  const auditFiltered = isAdmin && Boolean(searchParams.auditFilter)
  const historyVisible = historyOpen && !isError && !isLoading
  useEffect(() => {
    if (!historyVisible) return
    setDetailDialogCount((count) => count + 1)
    return () => setDetailDialogCount((count) => Math.max(0, count - 1))
  }, [historyVisible, setDetailDialogCount])

  const rowClassName =
    'flex max-w-full min-w-0 flex-nowrap items-center gap-1 overflow-x-auto sm:flex-wrap sm:gap-2 sm:overflow-visible'

  if (isError) {
    return (
      <ErrorState
        className='min-h-0 p-3'
        title={t('Failed to load logs')}
        onRetry={() => void refetch()}
      />
    )
  }

  if (isLoading) {
    return (
      <div
        role='group'
        aria-label={t('Usage')}
        aria-busy='true'
        className={cn(rowClassName, 'sm:flex-nowrap')}
      >
        <Skeleton className='h-7 w-24 shrink-0 rounded-md sm:w-[150px]' />
        <Skeleton className='h-7 w-14 shrink-0 rounded-md sm:w-[100px]' />
        <Skeleton className='h-7 w-16 shrink-0 rounded-md sm:w-[120px]' />
        <Skeleton className='h-7 w-16 shrink-0 rounded-md sm:w-[130px]' />
      </div>
    )
  }

  const cacheReadTokens = stats?.cache_read_tokens
  const inputTokens = stats?.input_tokens
  const cacheHitRate =
    hasNoVerifiedUsage || cacheReadTokens == null || inputTokens == null
      ? '—'
      : formatCacheHitRate(cacheReadTokens, inputTokens)
  let usageValue = '••••'
  if (hasNoVerifiedUsage) {
    usageValue = '—'
  } else if (sensitiveVisible) {
    usageValue = formatLogQuota(stats?.quota ?? 0)
  }
  const rpmValue = hasNoVerifiedUsage ? '—' : String(stats?.rpm ?? 0)
  const tpmValue = hasNoVerifiedUsage
    ? '—'
    : formatNumber(stats?.tpm ?? 0, locale)

  return (
    <div className='flex min-w-0 flex-col gap-1'>
      <div role='group' aria-label={t('Usage')} className={rowClassName}>
        {auditFiltered && (
          <p role='status' className='text-muted-foreground w-full text-xs'>
            {t('Usage totals cover all requests and ignore the audit filter')}
          </p>
        )}
        <StatBadge
          label={t('Usage')}
          value={usageValue}
          accent='bg-sky-500/70'
        />
        <RateStatBadge
          label={t('RPM')}
          value={rpmValue}
          accent='bg-rose-500/65'
          onOpenTrend={() => {
            setRateTrendMetric('rpm')
            setHistoryOpen(true)
          }}
        />
        <RateStatBadge
          label={t('TPM')}
          value={tpmValue}
          accent='bg-slate-400/70'
          onOpenTrend={() => {
            setRateTrendMetric('tpm')
            setHistoryOpen(true)
          }}
        />
        {isMobile ? (
          <QuotaDetailsPopover
            title={t('Cache Hit Rate')}
            triggerLabel={`${t('Cache Hit Rate')} ${cacheHitRate}`}
            className='w-auto shrink-0'
            triggerClassName='border-border/60 bg-muted/25 text-foreground/85 h-7 w-auto justify-center gap-1 rounded-md border px-1.5 py-0 text-[10px] shadow-xs'
            details={[
              { label: t('Cache Hit Rate'), value: cacheHitRate },
              {
                label: t('Cache Read'),
                value:
                  hasNoVerifiedUsage || cacheReadTokens == null
                    ? '—'
                    : formatNumber(cacheReadTokens, locale),
              },
              {
                label: t('Input Tokens'),
                value:
                  hasNoVerifiedUsage || inputTokens == null
                    ? '—'
                    : formatNumber(inputTokens, locale),
              },
            ]}
          >
            <Zap className='size-3 text-emerald-500/70' aria-hidden='true' />
            <span className='font-mono font-semibold tabular-nums'>
              {cacheHitRate}
            </span>
          </QuotaDetailsPopover>
        ) : (
          <StatBadge
            label={t('Cache Hit Rate')}
            value={cacheHitRate}
            accent='bg-emerald-500/70'
          />
        )}
      </div>
      <Dialog
        open={historyOpen}
        onOpenChange={setHistoryOpen}
        title={`${t('RPM')} / ${t('TPM')} · ${t('Trend')}`}
        contentClassName='sm:max-w-4xl'
      >
        {historyOpen && (
          <CommonLogRateHistory
            metric={rateTrendMetric}
            onMetricChange={setRateTrendMetric}
            params={statsParams}
            viewAccess={viewAccess}
            userScope={userScope}
            userId={userId}
          />
        )}
      </Dialog>
      {hasNoVerifiedUsage && (
        <p role='status' className='text-muted-foreground text-xs'>
          {t('No verified usage data available')}
        </p>
      )}
    </div>
  )
}

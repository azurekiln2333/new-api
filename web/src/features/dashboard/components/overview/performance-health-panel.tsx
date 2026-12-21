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
import { Gauge, HeartPulse, Timer } from 'lucide-react'
import { useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { IconBadge, type IconBadgeTone } from '@/components/ui/icon-badge'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Skeleton } from '@/components/ui/skeleton'
import { getDashboardPerfMetricsSummary } from '@/features/performance-metrics/api'
import {
  formatLatency,
  formatThroughput,
  formatUptimePct,
  getSuccessRateDotClass,
  getSuccessRateTextClass,
} from '@/features/performance-metrics/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

const PERFORMANCE_WINDOW_HOURS = 24
const TOP_MODEL_LIMIT = 10

export function PerformanceHealthPanel() {
  const { t } = useTranslation()
  const metricsQuery = useQuery({
    queryKey: ['dashboard-perf-metrics-summary', PERFORMANCE_WINDOW_HOURS],
    queryFn: async () =>
      requireServerSuccess(
        await getDashboardPerfMetricsSummary(PERFORMANCE_WINDOW_HOURS)
      ),
    staleTime: 60 * 1000,
    retry: false,
  })

  const models = useMemo(
    () => metricsQuery.data?.data.models ?? [],
    [metricsQuery.data]
  )

  const summary = metricsQuery.data?.data.summary

  const topModels = useMemo(() => models.slice(0, TOP_MODEL_LIMIT), [models])
  const loading = metricsQuery.isLoading
  const hasData = models.length > 0

  let modelsSection: ReactNode
  if (loading) {
    modelsSection = (
      <div className='flex flex-1 flex-col justify-center gap-2'>
        {['success', 'latency', 'throughput', 'extra'].map((key) => (
          <Skeleton key={key} className='h-7 w-full rounded-lg' />
        ))}
      </div>
    )
  } else if (hasData) {
    modelsSection = (
      <div className='bg-muted/20 flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border'>
        <div className='text-muted-foreground border-b px-3 py-1.5 text-[11px] font-medium'>
          {t('Top models by traffic')}
        </div>
        <ScrollArea className='min-h-0 flex-1'>
          <div className='divide-border/60 divide-y'>
            {topModels.map((model) => (
              <div
                key={model.model_name}
                className='flex items-center justify-between gap-3 px-3 py-1.5 text-xs'
              >
                <span className='min-w-0 flex-1 truncate font-mono text-[11px] font-medium'>
                  {model.model_name}
                </span>
                <div className='flex shrink-0 items-center gap-3 font-mono text-[11px] tabular-nums'>
                  <span className='text-muted-foreground hidden sm:inline'>
                    {formatLatency(model.avg_latency_ms)}
                  </span>
                  <span className='text-muted-foreground hidden sm:inline'>
                    {formatThroughput(model.avg_tps)}
                  </span>
                  <span className='inline-flex items-center gap-1'>
                    <span
                      className={cn(
                        'size-1.5 rounded-full',
                        getSuccessRateDotClass(model.success_rate)
                      )}
                      aria-hidden='true'
                    />
                    <span
                      className={cn(
                        'font-semibold',
                        getSuccessRateTextClass(model.success_rate)
                      )}
                    >
                      {formatUptimePct(model.success_rate)}
                    </span>
                  </span>
                </div>
              </div>
            ))}
          </div>
        </ScrollArea>
      </div>
    )
  } else {
    modelsSection = (
      <div className='text-muted-foreground flex min-h-32 flex-1 items-center justify-center rounded-xl border border-dashed text-xs'>
        {t('No data available')}
      </div>
    )
  }

  return (
    <section
      role='region'
      aria-label={t('Performance health')}
      className='bg-card flex h-full flex-col overflow-hidden rounded-2xl border shadow-none'
    >
      <div className='border-b px-4 py-3 sm:px-5'>
        <div className='flex flex-col gap-1'>
          <div className='flex items-center gap-2 text-sm font-semibold'>
            <IconBadge tone='success' size='sm'>
              <HeartPulse />
            </IconBadge>
            <h3>{t('Performance health')}</h3>
          </div>
          <div className='text-muted-foreground text-xs'>
            {t('Performance metrics for the last 24 hours')}
          </div>
        </div>
      </div>

      {/* The body keeps the same 18rem height as the API Info body next to it.
          `grow` keeps that height as the flex base while still absorbing extra
          space from a stretched row, so neither card leaves a bottom gap. */}
      <div className='flex h-72 min-h-0 grow flex-col gap-3 p-3.5 sm:p-4'>
        <div className='grid shrink-0 grid-cols-3 gap-2'>
          <MetricCell
            icon={HeartPulse}
            label={t('Success rate')}
            value={formatUptimePct(summary?.success_rate ?? Number.NaN)}
            loading={loading}
            valueClassName={getSuccessRateTextClass(
              summary?.success_rate ?? Number.NaN
            )}
            tone='success'
          />
          <MetricCell
            icon={Timer}
            label={t('Average latency')}
            value={formatLatency(summary?.avg_latency_ms ?? 0)}
            loading={loading}
            tone='warning'
          />
          <MetricCell
            icon={Gauge}
            label={t('Throughput')}
            value={formatThroughput(summary?.avg_tps ?? 0)}
            loading={loading}
            tone='info'
          />
        </div>

        {modelsSection}
      </div>
    </section>
  )
}

function MetricCell(props: {
  icon: React.ComponentType<{ className?: string }>
  label: string
  value: string
  loading: boolean
  valueClassName?: string
  tone: IconBadgeTone
}) {
  const Icon = props.icon
  return (
    <div className='bg-muted/40 rounded-xl px-3 py-2.5'>
      <div className='text-muted-foreground flex items-center gap-1.5 text-[11px] font-medium'>
        <IconBadge tone={props.tone} size='xs'>
          <Icon />
        </IconBadge>
        <span className='truncate'>{props.label}</span>
      </div>
      {props.loading ? (
        <Skeleton className='mt-1.5 h-5 w-16' />
      ) : (
        <div
          className={cn(
            'mt-1.5 font-mono text-sm font-semibold tabular-nums',
            props.valueClassName
          )}
        >
          {props.value}
        </div>
      )}
    </div>
  )
}

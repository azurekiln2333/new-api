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
import { memo, useId, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import {
  formatLatency,
  formatThroughput,
  getSuccessRateDotClass,
} from '@/features/performance-metrics/lib/format'
import type { SuccessRatePoint } from '@/features/performance-metrics/types'
import { formatTimestamp } from '@/lib/format'
import { cn } from '@/lib/utils'

export type ModelPerfBadgeData = {
  window_start?: number
  window_end?: number
  avg_latency_ms: number
  success_rate: number
  avg_tps: number
  recent_success_series?: SuccessRatePoint[]
}

export interface ModelPerfBadgeProps extends React.HTMLAttributes<HTMLDivElement> {
  perf: ModelPerfBadgeData | undefined
}

const STATUS_SAMPLE_LIMIT = 24

export const ModelPerfBadge = memo(function ModelPerfBadge(
  props: ModelPerfBadgeProps
) {
  const { t } = useTranslation()
  const statusDetailsId = useId()
  const hasLatency =
    Number.isFinite(props.perf?.avg_latency_ms) &&
    (props.perf?.avg_latency_ms ?? 0) > 0
  const hasThroughput =
    Number.isFinite(props.perf?.avg_tps) && (props.perf?.avg_tps ?? 0) > 0
  const latencyText = hasLatency
    ? formatLatency(props.perf?.avg_latency_ms ?? 0)
    : '—s'
  const throughputText = hasThroughput
    ? formatThroughput(props.perf?.avg_tps ?? 0).replace(' t/s', 't/s')
    : '—t/s'
  const successRate = props.perf?.success_rate
  const hasSuccessRate =
    successRate != null &&
    Number.isFinite(successRate) &&
    successRate >= 0 &&
    successRate <= 100
  const statusSamples = useMemo(
    () =>
      (props.perf?.recent_success_series ?? [])
        .filter(
          (point) =>
            Number.isFinite(point.ts) &&
            Number.isFinite(point.success_rate) &&
            point.success_rate >= 0 &&
            point.success_rate <= 100
        )
        .sort((a, b) => a.ts - b.ts)
        .slice(-STATUS_SAMPLE_LIMIT),
    [props.perf?.recent_success_series]
  )
  const statusLabel =
    statusSamples.length > 0
      ? t('Success rate')
      : t('No performance data available')
  const successRateText = hasSuccessRate ? `${successRate.toFixed(2)}%` : '—'

  return (
    <div
      role='group'
      aria-label={t('Performance')}
      className={cn(
        'w-full min-w-0 @min-[360px]/model-card:w-40',
        props.className
      )}
    >
      <dl className='grid w-full min-w-0 grid-cols-3 gap-x-2 text-left text-xs tabular-nums @min-[360px]/model-card:grid-cols-[44px_56px_44px] @min-[360px]/model-card:text-right'>
        <div title={t('Average latency')} className='min-w-0'>
          <dt className='text-muted-foreground truncate text-[10px] leading-4'>
            {t('Latency')}
          </dt>
          <dd className='text-muted-foreground font-mono leading-4 whitespace-nowrap'>
            {latencyText}
          </dd>
        </div>
        <div title={t('Throughput')} className='min-w-0'>
          <dt className='text-muted-foreground truncate text-[10px] leading-4'>
            {t('Throughput')}
          </dt>
          <dd className='text-muted-foreground font-mono leading-4 whitespace-nowrap'>
            {throughputText}
          </dd>
        </div>
        <Tooltip>
          <TooltipTrigger
            render={(triggerProps, state) => (
              <div
                {...triggerProps}
                role='group'
                tabIndex={0}
                aria-describedby={state.open ? statusDetailsId : undefined}
              />
            )}
            aria-label={`${t('Success rate')}: ${successRateText}`}
            title={`${t('Success rate')}: ${successRateText}`}
            className='focus-visible:ring-ring min-w-0 rounded-sm outline-none focus-visible:ring-2'
          >
            <dt className='text-muted-foreground truncate text-[10px] leading-4'>
              {t('Status')}
            </dt>
            <dd
              role='img'
              aria-label={statusLabel}
              className='flex h-4 min-w-0 items-center gap-px'
            >
              {statusSamples.length > 0 ? (
                statusSamples.map((sample) => (
                  <span
                    key={sample.ts}
                    aria-hidden
                    className={cn(
                      'h-3 min-w-0 flex-1 rounded-sm',
                      getSuccessRateDotClass(sample.success_rate)
                    )}
                  />
                ))
              ) : (
                <span className='text-muted-foreground font-mono'>—</span>
              )}
            </dd>
          </TooltipTrigger>
          <TooltipContent
            id={statusDetailsId}
            role='tooltip'
            align='end'
            className='block max-w-72'
          >
            <dl className='grid grid-cols-[1fr_auto] gap-x-4 gap-y-1 tabular-nums'>
              <div className='contents'>
                <dt>{t('Success rate')}</dt>
                <dd className='text-right font-mono'>{successRateText}</dd>
              </div>
              {statusSamples.map((sample) => (
                <div key={sample.ts} className='contents'>
                  <dt>{formatTimestamp(sample.ts)}</dt>
                  <dd className='text-right font-mono'>
                    {sample.success_rate.toFixed(2)}%
                  </dd>
                </div>
              ))}
            </dl>
            <p className='text-muted-foreground mt-2'>
              {t(
                'Success rate excludes business rejections and includes the current partial hour.'
              )}
            </p>
          </TooltipContent>
        </Tooltip>
      </dl>
      {props.children}
    </div>
  )
})

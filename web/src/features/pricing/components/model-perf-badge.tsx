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
import { memo } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import {
  formatLatency,
  formatThroughput,
  formatUptimePct,
  getSuccessRateDotClass,
} from '@/features/performance-metrics/lib/format'
import type {
  PerfModelSummary,
  SuccessRatePoint,
} from '@/features/performance-metrics/types'
import { cn } from '@/lib/utils'

export type ModelPerfBadgeData = {
  window_start?: number
  window_end?: number
  avg_latency_ms: number
  success_rate: number
  avg_tps: number
  recent_success_series?: SuccessRatePoint[]
  success_rate_windows?: PerfModelSummary['success_rate_windows']
}

export interface ModelPerfBadgeProps extends React.HTMLAttributes<HTMLDivElement> {
  perf: ModelPerfBadgeData | undefined
  onDetails: () => void
}

const STATUS_WINDOWS = ['24h', '12h', '6h', '1h', '10min'] as const

export const ModelPerfBadge = memo(function ModelPerfBadge(
  props: ModelPerfBadgeProps
) {
  const { t } = useTranslation()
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
  // Older servers still supply the fixed 24-hour summary. Never relabel their
  // sparse hourly history as request-weighted rolling windows.
  const statusWindows: NonNullable<ModelPerfBadgeData['success_rate_windows']> =
    props.perf?.success_rate_windows ?? {
      '24h': hasSuccessRate ? successRate : undefined,
    }
  const statusSamples = STATUS_WINDOWS.map((window) => {
    const rate = statusWindows[window]
    if (rate == null || !Number.isFinite(rate) || rate < 0 || rate > 100) {
      return { window, rate: undefined }
    }
    return { window, rate }
  })
  const statusLabel = statusSamples.some((sample) => sample.rate !== undefined)
    ? t('Success rate')
    : t('No performance data available')
  const windowLabels = {
    '24h': t('24h'),
    '12h': t('12h'),
    '6h': t('6h'),
    '1h': t('1h'),
    '10min': t('10min'),
  }
  const successRateText = hasSuccessRate ? formatUptimePct(successRate) : '—'

  return (
    <div
      role='group'
      aria-label={t('Performance')}
      className={cn('ml-auto shrink-0', props.className)}
    >
      <dl className='flex items-start justify-end gap-x-2 text-right text-xs tabular-nums'>
        <div title={t('Average latency')} className='shrink-0'>
          <dt className='text-muted-foreground max-w-16 truncate text-xs leading-4'>
            {t('Latency')}
          </dt>
          <dd className='text-muted-foreground font-mono leading-4 whitespace-nowrap'>
            {latencyText}
          </dd>
        </div>
        <div title={t('Throughput')} className='shrink-0'>
          <dt className='text-muted-foreground max-w-16 truncate text-xs leading-4'>
            {t('Throughput')}
          </dt>
          <dd className='text-muted-foreground font-mono leading-4 whitespace-nowrap'>
            {throughputText}
          </dd>
        </div>
        <div className='shrink-0'>
          <dt className='text-muted-foreground max-w-16 truncate text-xs leading-4'>
            {t('Status')}
          </dt>
          {/* Keep bar dimensions fixed across theme density and active states. */}
          <dd className='flex shrink-0 justify-end [--spacing:4px]'>
            <Tooltip>
              <TooltipTrigger
                render={
                  <Button
                    type='button'
                    variant='ghost'
                    aria-label={`${t('Success rate')}: ${successRateText}`}
                    title={`${t('Success rate')}: ${successRateText}`}
                    onClick={props.onDetails}
                    className='h-4 w-auto shrink-0 translate-none! transform-none! rounded-sm border-0 p-0'
                  />
                }
              >
                <span
                  role='img'
                  aria-label={statusLabel}
                  className='flex h-4 shrink-0 items-center justify-end gap-0.5'
                >
                  {statusSamples.map((sample) => (
                    <span
                      key={sample.window}
                      aria-hidden
                      className={cn(
                        'h-3 w-1 shrink-0 rounded-full',
                        sample.rate !== undefined
                          ? getSuccessRateDotClass(sample.rate)
                          : 'bg-muted-foreground opacity-20'
                      )}
                    />
                  ))}
                </span>
              </TooltipTrigger>
              <TooltipContent>
                <dl className='grid min-w-32 gap-1 tabular-nums'>
                  {statusSamples.map((sample) => (
                    <div
                      key={sample.window}
                      className='flex items-center justify-between gap-4'
                    >
                      <dt>{windowLabels[sample.window]}</dt>
                      <dd className='font-mono'>
                        {sample.rate === undefined
                          ? t('No data')
                          : formatUptimePct(sample.rate)}
                      </dd>
                    </div>
                  ))}
                </dl>
              </TooltipContent>
            </Tooltip>
          </dd>
        </div>
      </dl>
      {props.children}
    </div>
  )
})

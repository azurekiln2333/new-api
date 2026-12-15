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

import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

import { formatUptimePct, getSuccessRateDotClass } from '../lib/format'
import { STATUS_RATE_WINDOWS, type SuccessRateWindows } from '../types'

/**
 * The five fixed success-rate bars and their tooltip. Validation, colours and
 * bar dimensions live here once, so the model square and the channel details
 * drawer cannot drift apart. The caller only supplies the rates.
 */
export function StatusRateBars(props: {
  windows: SuccessRateWindows | undefined
  /**
   * Rate used for the trigger's accessible name. The model square reports the
   * fixed summary there; surfaces without one fall back to the 24h window.
   */
  headlineRate?: number
  onDetails?: () => void
  className?: string
}) {
  const { t } = useTranslation()
  const samples = STATUS_RATE_WINDOWS.map((window) => {
    const rate = props.windows?.[window]
    if (rate == null || !Number.isFinite(rate) || rate < 0 || rate > 100) {
      return { window, rate: undefined }
    }
    return { window, rate }
  })
  const hasRate = samples.some((sample) => sample.rate !== undefined)
  const statusLabel = hasRate
    ? t('Success rate')
    : t('No performance data available')
  const windowLabels: Record<(typeof STATUS_RATE_WINDOWS)[number], string> = {
    '24h': t('24h'),
    '12h': t('12h'),
    '6h': t('6h'),
    '1h': t('1h'),
    '10min': t('10min'),
  }
  const headline =
    props.headlineRate != null && Number.isFinite(props.headlineRate)
      ? props.headlineRate
      : samples[0].rate
  const headlineValid =
    headline != null &&
    Number.isFinite(headline) &&
    headline >= 0 &&
    headline <= 100
  const headlineText = headlineValid ? formatUptimePct(headline) : '—'

  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            type='button'
            variant='ghost'
            aria-label={`${t('Success rate')}: ${headlineText}`}
            title={`${t('Success rate')}: ${headlineText}`}
            onClick={props.onDetails}
            className={cn(
              'h-4 w-auto shrink-0 translate-none! transform-none! rounded-sm border-0 p-0',
              props.className
            )}
          />
        }
      >
        <span
          role='img'
          aria-label={statusLabel}
          className='flex h-4 shrink-0 items-center justify-end gap-0.5'
        >
          {samples.map((sample) => (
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
          {samples.map((sample) => (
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
  )
}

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
import type { ReactNode } from 'react'

import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

function ringColorClass(percent: number | null, quality: boolean) {
  if (percent === null) return 'text-muted-foreground/40'
  if (quality) {
    if (percent >= 90) return 'text-emerald-600 dark:text-emerald-400'
    if (percent >= 70) return 'text-amber-600 dark:text-amber-400'
    return 'text-red-600 dark:text-red-400'
  }
  if (percent >= 90) return 'text-red-500'
  if (percent >= 70) return 'text-amber-500'
  return 'text-emerald-500'
}

function RingProgress(props: { percent: number | null; quality: boolean }) {
  const size = 22
  const stroke = 2.5
  const radius = (size - stroke) / 2
  const circumference = 2 * Math.PI * radius
  const offset =
    props.percent === null
      ? circumference
      : circumference - (props.percent / 100) * circumference

  return (
    <svg
      width={size}
      height={size}
      viewBox={`0 0 ${size} ${size}`}
      className='shrink-0 -rotate-90'
      aria-hidden='true'
    >
      <circle
        cx={size / 2}
        cy={size / 2}
        r={radius}
        fill='none'
        strokeWidth={stroke}
        stroke='currentColor'
        className='text-muted'
      />
      <circle
        cx={size / 2}
        cy={size / 2}
        r={radius}
        fill='none'
        strokeWidth={stroke}
        strokeLinecap='round'
        stroke='currentColor'
        strokeDasharray={circumference}
        strokeDashoffset={offset}
        className={cn(
          'transition-[stroke-dashoffset] duration-500',
          ringColorClass(props.percent, props.quality)
        )}
      />
    </svg>
  )
}

/** Shared instance-list and overview resource display; missing is never 0%. */
export function ResourceUsage(props: {
  value?: number | null
  unknownLabel?: string
  tooltip?: ReactNode
  /** Use positive semantics for a reference-match percentage. */
  quality?: boolean
  ariaLabel?: string
  compact?: boolean
  className?: string
  /** Optional explicit locale; omit to preserve the browser-default formatting. */
  locale?: Intl.LocalesArgument
  /** Retain the existing one-decimal resource display unless explicitly set. */
  maximumFractionDigits?: number
}) {
  const value =
    typeof props.value === 'number' && !Number.isNaN(props.value)
      ? props.value
      : null
  const percent = value === null ? null : Math.max(0, Math.min(100, value))
  const valueText =
    value === null
      ? (props.unknownLabel ?? '-')
      : `${new Intl.NumberFormat(props.locale, {
          maximumFractionDigits: props.maximumFractionDigits ?? 1,
        }).format(value)}%`
  const content = (
    <div
      className={cn(
        'flex items-center gap-2',
        props.compact && 'gap-1',
        props.className
      )}
    >
      <RingProgress percent={percent} quality={props.quality === true} />
      <span className='font-mono text-[11px] tabular-nums'>{valueText}</span>
    </div>
  )

  if (!props.tooltip) return content

  return (
    <TooltipProvider delay={100}>
      <Tooltip>
        <TooltipTrigger
          {...(props.ariaLabel ? { 'aria-label': props.ariaLabel } : {})}
          className={cn(
            'block rounded-sm text-left focus-visible:ring-2 focus-visible:outline-none',
            props.compact ? 'w-auto' : 'w-full'
          )}
        >
          {content}
        </TooltipTrigger>
        <TooltipContent className='max-w-80'>{props.tooltip}</TooltipContent>
      </Tooltip>
    </TooltipProvider>
  )
}

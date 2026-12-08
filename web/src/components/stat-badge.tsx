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
import type { ComponentProps } from 'react'

import { cn } from '@/lib/utils'

/** Compact labelled count/money badge used in data-table summary rows. */
export function StatBadge(props: {
  label: string
  value: string | number
  accent: string
}) {
  return (
    <span className='border-border/60 bg-muted/25 inline-flex h-7 shrink-0 items-center gap-1 rounded-md border px-1.5 text-[10px] whitespace-nowrap shadow-xs sm:gap-2 sm:px-2.5 sm:text-xs'>
      <span
        className={cn('h-3.5 w-0.5 rounded-full max-sm:hidden', props.accent)}
      />
      <span className='text-muted-foreground'>{props.label}</span>
      <span className='text-foreground/85 font-mono font-semibold tabular-nums'>
        {props.value}
      </span>
    </span>
  )
}

/**
 * Single-border card that groups data-table filters with their summary and
 * actions, matching the compact filtering surface shared by management pages.
 */
export function FilterCard(props: ComponentProps<'div'>) {
  return (
    <div
      {...props}
      className={cn(
        'bg-card/50 rounded-lg border p-2.5 sm:p-3',
        props.className
      )}
    />
  )
}

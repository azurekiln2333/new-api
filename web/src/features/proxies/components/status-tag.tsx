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

import { Badge } from '@/components/ui/badge'
import { cn } from '@/lib/utils'

export type StatusTone = 'good' | 'warn' | 'bad' | 'idle'

const TAG_CLASS_NAME: Record<StatusTone, string> = {
  good: 'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300',
  warn: 'bg-amber-50 text-amber-700 dark:bg-amber-500/15 dark:text-amber-300',
  bad: 'bg-destructive/10 text-destructive dark:bg-destructive/20',
  idle: 'bg-muted text-muted-foreground',
}

const DOT_CLASS_NAME: Record<StatusTone, string> = {
  good: 'bg-emerald-500',
  warn: 'bg-amber-500',
  bad: 'bg-destructive',
  idle: 'bg-muted-foreground/50',
}

/** Status word on a coloured dot, the same shape on every tab of the page. */
export function StatusTag(props: { tone: StatusTone; children: ReactNode }) {
  return (
    <Badge
      variant='secondary'
      className={cn('gap-1.5', TAG_CLASS_NAME[props.tone])}
    >
      <span
        className={cn('size-1.5 rounded-full', DOT_CLASS_NAME[props.tone])}
        aria-hidden='true'
      />
      {props.children}
    </Badge>
  )
}

/**
 * The one line under a status: why it is so, and what can be done about it.
 * A long reason is cut off instead of widening the column; hovering shows it.
 */
export function StatusNote(props: {
  text: string
  action?: {
    label: string
    /** Names the row for screen readers when the label is the same on each. */
    name?: string
    onClick: () => void
  }
}) {
  return (
    <span
      data-table-text='secondary'
      className='flex w-full max-w-44 min-w-0 items-center gap-1.5 text-xs sm:max-w-none'
    >
      {props.text && (
        <span className='text-destructive min-w-0 truncate' title={props.text}>
          {props.text}
        </span>
      )}
      {props.action && (
        <button
          type='button'
          className='text-primary focus-visible:ring-ring shrink-0 rounded-sm hover:underline focus-visible:ring-2 focus-visible:outline-none'
          aria-label={props.action.name}
          onClick={props.action.onClick}
        >
          {props.action.label}
        </button>
      )}
    </span>
  )
}

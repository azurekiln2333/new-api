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
import type { ComponentProps, ReactNode } from 'react'

import { cn } from '@/lib/utils'

import { CodeDisplay } from './code-display'

type Field = { label: string; value: ReactNode }

export function CodeMobileCard(props: {
  title: ReactNode
  kindLabel: string
  status: ReactNode
  code: string
  fullCodeLabel: string
  copyTooltip: string
  copyAriaLabel: string
  fields: Field[]
  actions: ReactNode
  selection?: ReactNode
  /** Extra control rendered beside the code, e.g. a share-link copy button. */
  codeAccessory?: ReactNode
  selected?: boolean
  inactive?: boolean
  rowProps: Omit<ComponentProps<'div'>, 'children' | 'className'>
  className?: string
}) {
  return (
    <div
      {...props.rowProps}
      role={props.rowProps.role ?? 'group'}
      data-state={props.selected ? 'selected' : undefined}
      style={
        props.inactive
          ? { backgroundColor: 'var(--table-disabled)' }
          : undefined
      }
      className={cn(
        'bg-card data-[state=selected]:bg-muted focus-visible:ring-ring cursor-pointer space-y-2.5 border-b px-3 py-2.5 last:border-b-0 focus-visible:ring-2 focus-visible:ring-inset focus-visible:outline-none',
        props.className
      )}
    >
      <div className='flex min-w-0 items-start justify-between gap-3'>
        <div className='flex min-w-0 items-start gap-2'>
          {props.selection}
          <div className='min-w-0'>
            <div className='truncate text-sm font-semibold'>{props.title}</div>
            <div className='text-muted-foreground text-[11px]'>
              {props.kindLabel}
            </div>
          </div>
        </div>
        <div className='flex-none [&_[data-slot=status-badge]]:max-w-none'>
          {props.status}
        </div>
      </div>
      <div className='flex min-w-0 items-center justify-between gap-2'>
        <div className='flex min-w-0 flex-1 items-center gap-1'>
          <div className='min-w-0 flex-1 [&_button:first-child]:max-w-full [&_button:first-child]:truncate [&_button:first-child]:px-0'>
            <CodeDisplay
              code={props.code}
              label={props.fullCodeLabel}
              copyTooltip={props.copyTooltip}
              copyAriaLabel={props.copyAriaLabel}
            />
          </div>
          {props.codeAccessory}
        </div>
        {props.actions}
      </div>
      {props.fields.map((field) => (
        <div
          key={field.label}
          className='flex items-center justify-between gap-2 text-xs'
        >
          <span className='text-muted-foreground'>{field.label}</span>
          <span className='min-w-0 text-right font-medium break-words tabular-nums'>
            {field.value}
          </span>
        </div>
      ))}
    </div>
  )
}

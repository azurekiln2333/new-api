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

import { DataTableRowActionMenu } from '@/components/data-table/core/row-action-menu'
import { Button } from '@/components/ui/button'
import {
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
} from '@/components/ui/dropdown-menu'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

export type RowIconAction = {
  id: string
  label: string
  icon: ReactNode
  onSelect: () => void
  disabled?: boolean
  destructive?: boolean
  pending?: boolean
  /** Rendered as a non-interactive hint line in the overflow menu. */
  disabledHint?: string
}

/**
 * Icon-only row actions matching the API keys table: one horizontal row of
 * ghost icon-sm buttons with a tooltip and aria-label, at most three common
 * actions inline and the rest inside a "..." menu. Never mixes text buttons
 * into the row and never wraps.
 */
export function RowIconActions(props: {
  actions: RowIconAction[]
  maxInline?: number
  menuLabel: string
  menuContentClassName?: string
  className?: string
}) {
  const maxInline = props.maxInline ?? 3
  const visible = props.actions.filter((action) => action.icon)
  const inline = visible.filter(
    (action) => action.destructive !== true
  )
  const inlineActions = inline.slice(0, maxInline)
  const overflow = visible.filter(
    (action) => !inlineActions.some((item) => item.id === action.id)
  )
  const orderedOverflow = [
    ...overflow.filter((action) => action.destructive !== true),
    ...overflow.filter((action) => action.destructive === true),
  ]

  return (
    <div
      className={cn(
        '-ml-1.5 flex min-w-0 flex-nowrap items-center gap-1',
        props.className
      )}
    >
      {inlineActions.map((action) => (
        <Tooltip key={action.id}>
          <TooltipTrigger
            render={
              <Button
                type='button'
                variant='ghost'
                size='icon-sm'
                aria-label={action.label}
                aria-busy={action.pending || undefined}
                disabled={action.disabled || action.pending}
                className={cn(
                  'shrink-0',
                  action.destructive &&
                    'text-destructive hover:text-destructive'
                )}
                onClick={(event) => {
                  event.stopPropagation()
                  if (action.disabled || action.pending) return
                  action.onSelect()
                }}
              />
            }
          >
            {action.icon}
          </TooltipTrigger>
          <TooltipContent>{action.label}</TooltipContent>
        </Tooltip>
      ))}
      {orderedOverflow.length > 0 && (
        <DataTableRowActionMenu
          ariaLabel={props.menuLabel}
          contentClassName={props.menuContentClassName ?? 'w-48'}
        >
          <DropdownMenuGroup>
            {orderedOverflow.map((action, index) => (
              <OverflowItem
                key={action.id}
                action={action}
                showSeparator={
                  action.destructive === true &&
                  orderedOverflow
                    .slice(0, index)
                    .some((item) => item.destructive !== true)
                }
              />
            ))}
          </DropdownMenuGroup>
        </DataTableRowActionMenu>
      )}
    </div>
  )
}

function OverflowItem(props: { action: RowIconAction; showSeparator: boolean }) {
  const action = props.action
  return (
    <>
      {props.showSeparator && <DropdownMenuSeparator />}
      <DropdownMenuItem
        disabled={action.disabled || action.pending}
        className={action.destructive ? 'text-destructive' : undefined}
        onSelect={() => {
          if (action.disabled || action.pending) return
          action.onSelect()
        }}
      >
        {action.label}
        <DropdownMenuShortcut>{action.icon}</DropdownMenuShortcut>
      </DropdownMenuItem>
      {action.disabledHint && (
        <DropdownMenuItem disabled className='text-xs normal-case'>
          {action.disabledHint}
        </DropdownMenuItem>
      )}
    </>
  )
}

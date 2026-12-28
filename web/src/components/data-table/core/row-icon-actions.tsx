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
import { MoreHorizontal } from 'lucide-react'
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
  /** Why the action cannot be used; shown in the tooltip and the menu. */
  disabledHint?: string
}

export function RowIconButton(props: {
  label: string
  tooltip: string
  blocked: boolean
  pending?: boolean
  destructive?: boolean
  icon: ReactNode
  onSelect: () => void
}) {
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            type='button'
            variant='ghost'
            size='icon-sm'
            aria-label={props.label}
            aria-busy={props.pending || undefined}
            aria-description={props.blocked ? props.tooltip : undefined}
            aria-disabled={props.blocked || undefined}
            focusableWhenDisabled
            disabled={props.blocked}
            className={cn(
              'shrink-0 disabled:pointer-events-auto',
              props.blocked && 'opacity-50',
              props.destructive && 'text-destructive hover:text-destructive'
            )}
            onClick={(event) => {
              event.stopPropagation()
              if (props.blocked) return
              props.onSelect()
            }}
          />
        }
      >
        {props.icon}
      </TooltipTrigger>
      <TooltipContent>{props.tooltip}</TooltipContent>
    </Tooltip>
  )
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
  /**
   * Disable only the overflow menu trigger, leaving inline actions usable.
   * A row that is being re-sorted by a save keeps its refresh icon clickable
   * while its menu cannot open into a list that is about to move.
   */
  menuDisabled?: boolean
  menuContentClassName?: string
  className?: string
}) {
  const maxInline = props.maxInline ?? 3
  const visible = props.actions.filter((action) => action.icon)
  const inline = visible.filter((action) => action.destructive !== true)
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
      {inlineActions.map((action) => {
        const blocked = action.disabled === true || action.pending === true
        const tooltip =
          blocked && action.disabledHint ? action.disabledHint : action.label
        return (
          <RowIconButton
            key={action.id}
            label={action.label}
            tooltip={tooltip}
            blocked={blocked}
            pending={action.pending === true}
            destructive={action.destructive === true}
            icon={action.icon}
            onSelect={action.onSelect}
          />
        )
      })}
      {orderedOverflow.length > 0 && (
        <DataTableRowActionMenu
          ariaLabel={props.menuLabel}
          contentClassName={props.menuContentClassName ?? 'w-48'}
          modal={false}
          trigger={
            props.menuDisabled ? (
              <Button
                variant='ghost'
                size='icon'
                aria-disabled
                focusableWhenDisabled
                disabled
                className='disabled:pointer-events-auto opacity-50'
              >
                <MoreHorizontal aria-hidden='true' />
              </Button>
            ) : undefined
          }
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

function OverflowItem(props: {
  action: RowIconAction
  showSeparator: boolean
}) {
  const action = props.action
  const blocked = action.disabled || action.pending
  return (
    <>
      {props.showSeparator && <DropdownMenuSeparator />}
      <DropdownMenuItem
        disabled={blocked}
        className={action.destructive ? 'text-destructive' : undefined}
        onSelect={() => {
          if (blocked) return
          action.onSelect()
        }}
      >
        {action.label}
        <DropdownMenuShortcut>{action.icon}</DropdownMenuShortcut>
      </DropdownMenuItem>
      {blocked && action.disabledHint && (
        <DropdownMenuItem disabled className='text-xs normal-case'>
          {action.disabledHint}
        </DropdownMenuItem>
      )}
    </>
  )
}

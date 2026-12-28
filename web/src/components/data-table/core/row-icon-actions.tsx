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
import { Loader2 } from 'lucide-react'
import type * as React from 'react'

import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

type RowIconActionButtonProps = {
  /** Accessible name and tooltip text. */
  label: string
  icon: React.ReactNode
  onClick: () => void
  disabled?: boolean
  /** Swaps the icon for an in-place spinner and keeps the button disabled. */
  loading?: boolean
  /** Extra classes, for example a destructive or success tint. */
  className?: string
}

/** One inline icon button inside a table row action group. */
export function RowIconActionButton(props: RowIconActionButtonProps) {
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            variant='ghost'
            size='icon-sm'
            onClick={props.onClick}
            disabled={props.disabled || props.loading}
            aria-label={props.label}
            aria-busy={props.loading}
            className={props.className}
          />
        }
      >
        {props.loading ? (
          <Loader2 className='animate-spin' aria-hidden='true' />
        ) : (
          props.icon
        )}
      </TooltipTrigger>
      <TooltipContent>{props.label}</TooltipContent>
    </Tooltip>
  )
}

type RowIconActionsProps = {
  children: React.ReactNode
  className?: string
}

/** Horizontal container for inline row icon actions and an optional menu. */
export function RowIconActions(props: RowIconActionsProps) {
  return (
    <div className={cn('-ml-1.5 flex items-center gap-1', props.className)}>
      {props.children}
    </div>
  )
}

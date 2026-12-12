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
import { Download, Edit, Power, PowerOff, Trash2 } from 'lucide-react'

import { DataTableRowActionMenu } from '@/components/data-table'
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

export type CodeRowActionLabels = {
  edit: string
  enable: string
  disable: string
  download: string
  delete: string
  menu: string
}

export function CodeManagementRowActions(props: {
  labels: CodeRowActionLabels
  editDisabled?: boolean
  toggleDisabled?: boolean
  enabled: boolean
  onEdit: () => void
  onToggle?: () => void
  onDownload: () => void
  onDelete: () => void
}) {
  const toggleLabel = props.enabled
    ? props.labels.disable
    : props.labels.enable
  const toggleIcon = props.enabled ? (
    <PowerOff aria-hidden='true' />
  ) : (
    <Power aria-hidden='true' />
  )

  return (
    <div className='-ml-1.5 flex shrink-0 items-center gap-1'>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='ghost'
              size='icon-sm'
              onClick={props.onEdit}
              disabled={props.editDisabled}
              aria-label={props.labels.edit}
            >
              <Edit aria-hidden='true' />
            </Button>
          }
        />
        <TooltipContent>{props.labels.edit}</TooltipContent>
      </Tooltip>
      {props.onToggle && (
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='ghost'
                size='icon-sm'
                onClick={props.onToggle}
                disabled={props.toggleDisabled}
                aria-label={toggleLabel}
              >
                {toggleIcon}
              </Button>
            }
          />
          <TooltipContent>{toggleLabel}</TooltipContent>
        </Tooltip>
      )}
      <DataTableRowActionMenu ariaLabel={props.labels.menu} modal={false}>
        <DropdownMenuGroup>
          <DropdownMenuItem
            disabled={props.editDisabled}
            onClick={props.onEdit}
          >
            {props.labels.edit}
            <DropdownMenuShortcut>
              <Edit aria-hidden='true' />
            </DropdownMenuShortcut>
          </DropdownMenuItem>
          {props.onToggle && (
            <DropdownMenuItem
              disabled={props.toggleDisabled}
              onClick={props.onToggle}
            >
              {toggleLabel}
              <DropdownMenuShortcut>{toggleIcon}</DropdownMenuShortcut>
            </DropdownMenuItem>
          )}
        </DropdownMenuGroup>
        <DropdownMenuSeparator />
        <DropdownMenuGroup>
          <DropdownMenuItem onClick={props.onDownload}>
            {props.labels.download}
            <DropdownMenuShortcut>
              <Download aria-hidden='true' />
            </DropdownMenuShortcut>
          </DropdownMenuItem>
        </DropdownMenuGroup>
        <DropdownMenuSeparator />
        <DropdownMenuGroup>
          <DropdownMenuItem variant='destructive' onClick={props.onDelete}>
            {props.labels.delete}
            <DropdownMenuShortcut>
              <Trash2 aria-hidden='true' />
            </DropdownMenuShortcut>
          </DropdownMenuItem>
        </DropdownMenuGroup>
      </DataTableRowActionMenu>
    </div>
  )
}

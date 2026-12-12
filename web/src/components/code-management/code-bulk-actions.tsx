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
import type { Table } from '@tanstack/react-table'
import { Download, Trash2 } from 'lucide-react'

import { CopyButton } from '@/components/copy-button'
import { DataTableBulkActions } from '@/components/data-table'
import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

type CodeManagementBulkActionsProps<TData> = {
  table: Table<TData>
  entityName: string
  copyLabel: string
  copySuccessLabel: string
  exportLabel: string
  deleteLabel: string
  onExport: (rows: TData[]) => void
  onDelete: (rows: TData[]) => void
  deleteDisabled?: boolean
}

export function CodeManagementBulkActions<
  TData extends { name: string; key: string },
>(props: CodeManagementBulkActionsProps<TData>) {
  const rows = props.table
    .getFilteredSelectedRowModel()
    .rows.map((row) => row.original)
  if (!rows.length) return null
  const copiedValue = rows
    .map((record) => `${record.name}\t${record.key}`)
    .join('\n')
  return (
    <DataTableBulkActions table={props.table} entityName={props.entityName}>
      <CopyButton
        value={copiedValue}
        variant='outline'
        size='icon'
        className='size-8'
        tooltip={props.copyLabel}
        successTooltip={props.copySuccessLabel}
        aria-label={props.copyLabel}
      />
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='outline'
              size='icon'
              className='size-8'
              aria-label={props.exportLabel}
              onClick={() => props.onExport(rows)}
            >
              <Download aria-hidden='true' />
            </Button>
          }
        />
        <TooltipContent>{props.exportLabel}</TooltipContent>
      </Tooltip>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='destructive'
              size='icon'
              className='size-8'
              aria-label={props.deleteLabel}
              disabled={props.deleteDisabled}
              onClick={() => props.onDelete(rows)}
            >
              <Trash2 aria-hidden='true' />
            </Button>
          }
        />
        <TooltipContent>{props.deleteLabel}</TooltipContent>
      </Tooltip>
    </DataTableBulkActions>
  )
}

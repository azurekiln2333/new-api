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
import {
  Eye,
  EyeOff,
  KeyRound,
  Layers,
  ListChecks,
  MoreHorizontal,
  Pencil,
  Pin,
  PinOff,
  Power,
  PowerOff,
  RefreshCw,
  Tags,
  Trash2,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { DataTableBulkActions } from '@/components/data-table'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'

import type { AccountMetadataPatch, UnifiedAccountRow } from '../types'

/** Takes the place of the filters while rows are selected. */
export function AccountsBulkActions(props: {
  table: Table<UnifiedAccountRow>
  refreshing: boolean
  savingMetadata: boolean
  clearingErrors: boolean
  switching: boolean
  onBatchEdit: () => void
  onRefresh: () => void
  onPatch: (patch: AccountMetadataPatch) => void
  onEditMetadata: (mode: 'group' | 'tags') => void
  onClearErrors: () => void
  onUpdateCredentials: () => void
  onSetDisabled: (disabled: boolean) => void
  onDelete: () => void
}) {
  const { t } = useTranslation()
  // These act on accounts stored here; CPA keeps its own credentials.
  const noLocal = !props.table
    .getFilteredSelectedRowModel()
    .rows.some((row) => row.original.kind === 'native')
  return (
    <DataTableBulkActions
      table={props.table}
      entityName={t('Account')}
      placement='toolbar'
    >
      <Button size='sm' variant='outline' onClick={props.onBatchEdit}>
        <Pencil aria-hidden='true' />
        {t('Batch edit')}
      </Button>
      <Button
        size='sm'
        variant='outline'
        disabled={props.refreshing}
        onClick={props.onRefresh}
      >
        <RefreshCw aria-hidden='true' />
        {t('Refresh usage')}
      </Button>
      <DropdownMenu modal={false}>
        <DropdownMenuTrigger
          render={<Button size='sm' variant='outline' aria-label={t('More')} />}
        >
          <MoreHorizontal aria-hidden='true' />
        </DropdownMenuTrigger>
        <DropdownMenuContent align='start' className='w-56'>
          <DropdownMenuItem
            disabled={props.switching}
            onClick={() => props.onSetDisabled(false)}
          >
            <Power className='size-4' aria-hidden='true' />
            {t('Enable')}
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={props.switching}
            onClick={() => props.onSetDisabled(true)}
          >
            <PowerOff className='size-4' aria-hidden='true' />
            {t('Disable')}
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem
            disabled={props.savingMetadata}
            onClick={() => props.onEditMetadata('group')}
          >
            <Layers className='size-4' aria-hidden='true' />
            {t('Change group')}
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={props.savingMetadata}
            onClick={() => props.onEditMetadata('tags')}
          >
            <Tags className='size-4' aria-hidden='true' />
            {t('Edit tags')}
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={props.savingMetadata}
            onClick={() => props.onPatch({ pinned: true })}
          >
            <Pin className='size-4' aria-hidden='true' />
            {t('Pin')}
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={props.savingMetadata}
            onClick={() => props.onPatch({ pinned: false })}
          >
            <PinOff className='size-4' aria-hidden='true' />
            {t('Unpin')}
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={props.savingMetadata}
            onClick={() => props.onPatch({ hidden: true })}
          >
            <EyeOff className='size-4' aria-hidden='true' />
            {t('Hide')}
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={props.savingMetadata}
            onClick={() => props.onPatch({ hidden: false })}
          >
            <Eye className='size-4' aria-hidden='true' />
            {t('Restore')}
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem
            disabled={props.clearingErrors || noLocal}
            onClick={props.onClearErrors}
          >
            <ListChecks className='size-4' aria-hidden='true' />
            {t('Clear errors')}
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={noLocal}
            onClick={props.onUpdateCredentials}
          >
            <KeyRound className='size-4' aria-hidden='true' />
            {t('Update credentials')}
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem
            variant='destructive'
            disabled={noLocal}
            onClick={props.onDelete}
          >
            <Trash2 className='size-4' aria-hidden='true' />
            {t('Delete selected accounts')}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </DataTableBulkActions>
  )
}

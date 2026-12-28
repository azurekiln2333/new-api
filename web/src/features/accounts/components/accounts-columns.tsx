import type { ColumnDef } from '@tanstack/react-table'
import { useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Checkbox } from '@/components/ui/checkbox'

import { accountRowExpiry, accountRowUsageSupported } from '../lib/account-row'
import type { UnifiedAccountRow } from '../types'
import { canonicalPlatform } from './account-platform'
import {
  AccountRowExpiry,
  AccountRowGroupTags,
  AccountRowIconActions,
  AccountRowIdentity,
  AccountRowScheduling,
  AccountRowSource,
  AccountRowUsage,
} from './account-row-cells'
import { AccountStatusCell } from './account-status'

/**
 * In the auto-layout table a cell keeps the width the colgroup gives it only
 * when its content does not take part in sizing: `w-0 min-w-full` shrinks the
 * wrapper to zero and stretches it back to the cell, so long text truncates
 * instead of pushing the column wider. Only the table columns get this; the
 * card view renders the same cells inside flex rows that must size to their
 * content.
 */
function CellContent(props: { children: ReactNode }) {
  return (
    <div data-cell-clamped='true' className='w-0 min-w-full'>
      {props.children}
    </div>
  )
}

/**
 * Columns of the credential list. The cells read the page state from the row
 * context, so the definitions stay the same while a refresh runs: new ones
 * would rebuild every cell and drop the keyboard focus.
 */
export function useAccountsColumns(): ColumnDef<UnifiedAccountRow>[] {
  const { t } = useTranslation()
  return useMemo(
    () => [
      // Filter-only columns: never rendered (hidden via columnVisibility), they
      // give the shared toolbar faceted filters a column to bind to.
      {
        id: 'group_name',
        header: t('Group'),
        enableHiding: false,
        accessorFn: (row) => row.group_name ?? '',
      },
      {
        id: 'pinned',
        header: t('Pinned'),
        enableHiding: false,
        accessorFn: (row) => (row.pinned ? 'true' : 'false'),
      },
      {
        id: 'visibility',
        header: t('Visibility'),
        enableHiding: false,
        accessorFn: (row) => (row.hidden ? 'hidden' : 'visible'),
      },
      {
        id: 'sort',
        header: t('Sort'),
        enableHiding: false,
      },
      {
        id: 'platform',
        header: t('Platform'),
        enableHiding: false,
        accessorFn: (row) => canonicalPlatform(row.platform ?? ''),
      },
      {
        id: 'type',
        header: t('Type'),
        enableHiding: false,
        accessorFn: (row) => (row.type ?? '').toLowerCase(),
      },
      {
        id: 'select',
        size: 36,
        enableHiding: false,
        header: ({ table }) => (
          <Checkbox
            checked={table.getIsAllPageRowsSelected()}
            indeterminate={table.getIsSomePageRowsSelected()}
            onCheckedChange={(checked) =>
              table.toggleAllPageRowsSelected(checked === true)
            }
            aria-label={t('Select all')}
          />
        ),
        cell: ({ row }) => (
          <Checkbox
            checked={row.getIsSelected()}
            onCheckedChange={(checked) => row.toggleSelected(checked === true)}
            aria-label={t('Select row')}
          />
        ),
      },
      {
        id: 'account',
        header: t('Account'),
        size: 210,
        enableHiding: false,
        accessorFn: (row) => row.name,
        cell: ({ row }) => (
          <CellContent>
            <AccountRowIdentity row={row.original} />
          </CellContent>
        ),
      },
      {
        accessorKey: 'status',
        header: t('Status'),
        size: 130,
        cell: ({ row }) => (
          <CellContent>
            <AccountStatusCell row={row.original} />
          </CellContent>
        ),
      },
      {
        id: 'usage',
        header: t('Plan usage'),
        size: 360,
        accessorFn: accountRowUsageSupported,
        cell: ({ row }) => (
          <CellContent>
            <AccountRowUsage row={row.original} />
          </CellContent>
        ),
      },
      {
        id: 'source',
        accessorKey: 'sourceKey',
        header: t('Source'),
        size: 110,
        cell: ({ row }) => (
          <CellContent>
            <AccountRowSource row={row.original} />
          </CellContent>
        ),
      },
      {
        id: 'group_tags',
        header: t('Group & tags'),
        size: 130,
        accessorFn: (row) =>
          [row.group_name ?? '', ...(row.tags ?? [])].filter(Boolean).join(' '),
        cell: ({ row }) => (
          <CellContent>
            <AccountRowGroupTags row={row.original} max={1} />
          </CellContent>
        ),
      },
      {
        id: 'scheduling',
        header: t('Scheduling'),
        size: 150,
        accessorFn: (row) =>
          row.kind === 'native' ? row.account.priority : null,
        cell: ({ row }) =>
          row.original.kind === 'native' ? (
            <CellContent>
              <AccountRowScheduling account={row.original.account} />
            </CellContent>
          ) : null,
      },
      {
        id: 'expires_at',
        header: t('Expires at'),
        size: 90,
        accessorFn: accountRowExpiry,
        cell: ({ row }) => (
          <CellContent>
            <AccountRowExpiry row={row.original} />
          </CellContent>
        ),
      },
      {
        id: 'actions',
        header: t('Actions'),
        size: 116,
        enableHiding: false,
        meta: { pinned: 'right' },
        cell: ({ row }) => <AccountRowIconActions row={row.original} />,
      },
    ],
    [t]
  )
}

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
import type {
  ColumnDef,
  SortingState,
  VisibilityState,
} from '@tanstack/react-table'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useDataTable } from '@/components/data-table'
import { Badge } from '@/components/ui/badge'
import { Checkbox } from '@/components/ui/checkbox'

import {
  NodeActionsCell,
  NodeGroupsCell,
  NodeLatencyCell,
  NodeNameCell,
  NodeStatusCell,
} from '../components/subscription-node-cells'
import { proxyProbe } from '../lib/proxy-probe'
import {
  compareNames,
  NODE_STATUSES,
  type SubscriptionNodeRow,
} from '../lib/subscription-nodes'
import { matchesOption, useClientTableState } from './use-client-table-state'

const SORT_STORAGE_KEY = 'proxies.subscription-nodes.sort'
const SORTABLE_COLUMNS = new Set(['name', 'type', 'status', 'latency'])

function readStoredSorting(): SortingState {
  try {
    const stored = JSON.parse(
      window.localStorage.getItem(SORT_STORAGE_KEY) ?? '{}'
    ) as { key?: string; direction?: string }
    if (stored.key && SORTABLE_COLUMNS.has(stored.key)) {
      return [{ id: stored.key, desc: stored.direction === 'desc' }]
    }
  } catch {
    // Without storage the list starts sorted by name.
  }
  return [{ id: 'name', desc: false }]
}

function useNodeColumns(): ColumnDef<SubscriptionNodeRow, unknown>[] {
  const { t } = useTranslation()
  return useMemo(
    () => [
      {
        id: 'select',
        // Covers every row the filters leave, not only the current page.
        header: ({ table }) => (
          <Checkbox
            checked={table.getIsAllRowsSelected()}
            indeterminate={table.getIsSomeRowsSelected()}
            onCheckedChange={(value) =>
              table.toggleAllRowsSelected(value === true)
            }
            aria-label={t('Select all')}
          />
        ),
        cell: ({ row }) => (
          <Checkbox
            checked={row.getIsSelected()}
            disabled={!row.getCanSelect()}
            onCheckedChange={(value) => row.toggleSelected(value === true)}
            aria-label={t('Select node {{name}}', { name: row.original.name })}
          />
        ),
        enableSorting: false,
        enableHiding: false,
        size: 40,
      },
      {
        accessorKey: 'name',
        header: t('Name'),
        size: 280,
        meta: { mobileTitle: true },
        enableHiding: false,
        sortingFn: (left, right) =>
          compareNames(left.original.name, right.original.name),
        cell: ({ row }) => <NodeNameCell node={row.original} />,
      },
      {
        id: 'subscription',
        accessorFn: (node) => node.subscription.name,
        header: t('Subscription'),
        size: 140,
        meta: { mobileHidden: true },
        enableHiding: false,
        enableSorting: false,
        cell: ({ row }) => (
          <span
            className='text-muted-foreground block w-0 min-w-full truncate'
            title={row.original.subscription.name}
          >
            {row.original.subscription.name}
          </span>
        ),
      },
      {
        accessorKey: 'type',
        header: t('Type'),
        size: 100,
        meta: { mobileHidden: true },
        filterFn: matchesOption,
        cell: ({ row }) => <Badge variant='outline'>{row.original.type}</Badge>,
      },
      {
        accessorKey: 'status',
        header: t('Status'),
        size: 250,
        meta: { mobileBadge: true },
        filterFn: matchesOption,
        sortingFn: (left, right) =>
          NODE_STATUSES.indexOf(left.original.status) -
          NODE_STATUSES.indexOf(right.original.status),
        cell: ({ row }) => <NodeStatusCell node={row.original} />,
      },
      {
        id: 'latency',
        accessorFn: (node) => proxyProbe(node).latency ?? undefined,
        header: t('Latency'),
        size: 150,
        meta: { mobileHidden: true },
        sortUndefined: 'last',
        cell: ({ row }) => <NodeLatencyCell node={row.original} />,
      },
      {
        id: 'groups',
        accessorFn: (node) => node.group_names ?? [],
        getUniqueValues: (node) => node.group_names ?? [],
        header: t('Groups'),
        size: 200,
        meta: { mobileHidden: true },
        filterFn: matchesOption,
        enableSorting: false,
        cell: ({ row }) => (
          <NodeGroupsCell groups={row.original.group_names ?? []} />
        ),
      },
      {
        id: 'actions',
        header: t('Actions'),
        enableHiding: false,
        enableSorting: false,
        cell: ({ row }) => <NodeActionsCell node={row.original} />,
      },
    ],
    [t]
  )
}

/**
 * Table of subscription nodes. Every node is loaded, so filters, sorting and
 * the selection cover all of them; the chosen order is kept in the browser.
 */
export function useSubscriptionNodeTable(
  rows: SubscriptionNodeRow[],
  options: { showSubscription: boolean }
) {
  const columns = useNodeColumns()
  const [columnVisibility, setColumnVisibility] = useState<VisibilityState>({})
  const { sorting, onSortingChange, ...state } = useClientTableState({
    pageSize: 50,
    sorting: readStoredSorting,
  })
  useEffect(() => {
    const [sort] = sorting
    if (!sort) return
    try {
      window.localStorage.setItem(
        SORT_STORAGE_KEY,
        JSON.stringify({ key: sort.id, direction: sort.desc ? 'desc' : 'asc' })
      )
    } catch {
      // The order still applies until the page is left.
    }
  }, [sorting])
  const { table } = useDataTable({
    data: rows,
    columns,
    ...state,
    sorting,
    onSortingChange,
    columnVisibility: {
      groups: rows.some((node) => (node.group_names ?? []).length > 0),
      ...columnVisibility,
      subscription: options.showSubscription,
    },
    onColumnVisibilityChange: setColumnVisibility,
    enableRowSelection: (row) => row.original.supported,
    getRowId: (node) => String(node.id),
    globalFilterFn: (row, _columnId, keyword: string) =>
      row.original.name.toLowerCase().includes(keyword.trim().toLowerCase()),
  })
  return { table, columns, sorting, onSortingChange }
}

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
import type { SortingState, Table } from '@tanstack/react-table'
import { Gauge } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import {
  DataTableBulkActions,
  DataTableFacetedFilter,
  DataTableToolbar,
} from '@/components/data-table'
import { SortSelect } from '@/components/data-table/toolbar/sort-select'
import { Button } from '@/components/ui/button'

import { useNodeRowActions } from '../hooks/use-node-row-actions'
import {
  compareNames,
  NODE_STATUS_KEYS,
  NODE_STATUSES,
  testableProxyId,
  type SubscriptionNodeRow,
} from '../lib/subscription-nodes'

/** Filters and order of the nodes. Selected rows put their own actions in the
 * same place. */
export function SubscriptionNodesToolbar(props: {
  table: Table<SubscriptionNodeRow>
  sorting: SortingState
  onSortingChange: (sorting: SortingState) => void
}) {
  const { t } = useTranslation()
  const { switches, engineConfigured } = useNodeRowActions()
  const table = props.table
  if (table.getFilteredSelectedRowModel().rows.length > 0) {
    return <NodeBulkActions table={table} />
  }
  const nodes = table.getCoreRowModel().rows.map((row) => row.original)
  const waitingToEnable = table
    .getFilteredRowModel()
    .rows.map((row) => row.original)
    .filter((node) => node.supported && !node.enabled)
  return (
    <DataTableToolbar
      table={table}
      searchPlaceholder={t('Search nodes')}
      additionalSearch={
        <>
          <DataTableFacetedFilter
            column={table.getColumn('groups')}
            title={t('Group')}
            options={nameOptions(
              nodes.flatMap((node) => node.group_names ?? [])
            )}
          />
          <DataTableFacetedFilter
            column={table.getColumn('type')}
            title={t('Type')}
            options={nameOptions(nodes.map((node) => node.type))}
          />
          <DataTableFacetedFilter
            column={table.getColumn('status')}
            title={t('Status')}
            options={NODE_STATUSES.map((status) => ({
              value: status,
              label: t(NODE_STATUS_KEYS[status]),
            }))}
          />
          <SortSelect
            sorting={props.sorting}
            onChange={props.onSortingChange}
            options={[
              { value: 'name', label: t('Sort: Name') },
              { value: 'type', label: t('Sort: Type') },
              { value: 'status', label: t('Sort: Status') },
              { value: 'latency', label: t('Sort: Latency') },
            ]}
          />
        </>
      }
      preActions={
        <Button
          size='sm'
          variant='outline'
          disabled={
            !engineConfigured ||
            switches.batch?.running === true ||
            waitingToEnable.length === 0
          }
          onClick={() => void switches.setMany(waitingToEnable, true)}
        >
          {t('Enable all')}
        </Button>
      }
    />
  )
}

function nameOptions(names: string[]) {
  return [...new Set(names)]
    .sort(compareNames)
    .map((name) => ({ value: name, label: name }))
}

function NodeBulkActions(props: { table: Table<SubscriptionNodeRow> }) {
  const { t } = useTranslation()
  const { switches, tests, engineConfigured } = useNodeRowActions()
  const selected = props.table
    .getFilteredSelectedRowModel()
    .rows.map((row) => row.original)
  const enabled = selected.filter((node) => node.enabled)
  const disabled = selected.filter((node) => !node.enabled)
  const testable = selected.flatMap((node) => testableProxyId(node) ?? [])
  const switching = switches.batch?.running === true
  // Progress and results are shown below, where they stay after the selection.
  const start = (run: Promise<void>) => {
    void run
    props.table.resetRowSelection()
  }
  return (
    <DataTableBulkActions
      table={props.table}
      entityName={t('node')}
      placement='toolbar'
    >
      <Button
        size='sm'
        disabled={!engineConfigured || switching || disabled.length === 0}
        onClick={() => start(switches.setMany(disabled, true))}
      >
        {t('Enable selected')}
      </Button>
      <Button
        size='sm'
        variant='outline'
        disabled={switching || enabled.length === 0}
        onClick={() => start(switches.setMany(enabled, false))}
      >
        {t('Disable selected')}
      </Button>
      <Button
        size='sm'
        variant='outline'
        disabled={tests.progress !== null || testable.length === 0}
        onClick={() => start(tests.testAll(testable))}
      >
        <Gauge className='size-4' aria-hidden='true' />
        {t('Test selected')}
      </Button>
    </DataTableBulkActions>
  )
}

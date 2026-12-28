import type { ColumnDef, VisibilityState } from '@tanstack/react-table'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DataTableFacetedFilter,
  DataTablePage,
  DataTableToolbar,
  useDataTable,
} from '@/components/data-table'
import { SortSelect } from '@/components/data-table/toolbar/sort-select'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { FilterCard } from '@/components/stat-badge'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { useMediaQuery } from '@/hooks'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  matchesOption,
  useClientTableState,
} from '../hooks/use-client-table-state'
import { useProxyList } from '../hooks/use-proxy-data'
import {
  ProxyRowContext,
  type ProxyRowActions,
} from '../hooks/use-proxy-row-actions'
import {
  PROXY_STATUS_KEYS,
  PROXY_STATUSES,
  proxyStatus,
} from '../lib/proxy-availability'
import { proxyEndpointLabel } from '../lib/proxy-display'
import { proxyProbe } from '../lib/proxy-probe'
import { compareNames } from '../lib/subscription-nodes'
import type { ProxyView } from '../types'
import { ProxyBulkActions } from './proxy-bulk-actions'
import {
  ProxyActionsCell,
  ProxyNameCell,
  ProxyStatusCell,
} from './proxy-table-cells'
import { TestAllButton, TestSummary } from './proxy-test-controls'

const NO_PROXIES: ProxyView[] = []

function useProxyColumns(): ColumnDef<ProxyView, unknown>[] {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  return useMemo(
    () => [
      {
        id: 'select',
        header: ({ table }) => (
          <Checkbox
            checked={table.getIsAllPageRowsSelected()}
            indeterminate={table.getIsSomePageRowsSelected()}
            onCheckedChange={(value) =>
              table.toggleAllPageRowsSelected(value === true)
            }
            aria-label={t('Select all')}
          />
        ),
        cell: ({ row }) => (
          <Checkbox
            checked={row.getIsSelected()}
            onCheckedChange={(value) => row.toggleSelected(value === true)}
            aria-label={t('Select proxy {{name}}', { name: row.original.name })}
          />
        ),
        enableSorting: false,
        enableHiding: false,
        size: 40,
      },
      {
        accessorKey: 'name',
        header: t('Name'),
        size: 300,
        meta: { mobileTitle: true },
        enableHiding: false,
        sortingFn: (left, right) =>
          compareNames(left.original.name, right.original.name),
        cell: ({ row }) => <ProxyNameCell proxy={row.original} />,
      },
      {
        accessorKey: 'protocol',
        header: t('Protocol'),
        size: 110,
        meta: { mobileHidden: true },
        enableSorting: false,
        filterFn: matchesOption,
        cell: ({ row }) => (
          <Badge variant='outline'>{row.original.protocol.toUpperCase()}</Badge>
        ),
      },
      {
        id: 'status',
        accessorFn: proxyStatus,
        header: t('Status'),
        size: 340,
        meta: { mobileBadge: true },
        enableSorting: false,
        filterFn: matchesOption,
        cell: ({ row }) => <ProxyStatusCell proxy={row.original} />,
      },
      {
        // Shown next to the status; this column only orders the rows.
        id: 'latency',
        accessorFn: (proxy) => proxyProbe(proxy).latency ?? undefined,
        enableHiding: false,
        sortUndefined: 'last',
      },
      {
        id: 'bound',
        accessorKey: 'bound_account_count',
        header: t('Bound accounts'),
        size: 120,
        meta: { mobileHidden: true },
        cell: ({ row }) => (
          <span className='tabular-nums'>
            {formatNumber(row.original.bound_account_count, locale)}
          </span>
        ),
      },
      {
        id: 'actions',
        header: t('Actions'),
        enableHiding: false,
        enableSorting: false,
        cell: ({ row }) => <ProxyActionsCell proxy={row.original} />,
      },
    ],
    [locale, t]
  )
}

/** Proxies managed by hand. Nodes of a subscription have their own tab. */
export function ProxyTable(props: {
  actions: ProxyRowActions
  onCreate: () => void
}) {
  const { t } = useTranslation()
  const tests = props.actions.tests
  const isMobile = useMediaQuery('(max-width: 640px)')
  const list = useProxyList()
  const proxies = list.data ?? NO_PROXIES
  const state = useClientTableState({
    pageSize: 20,
    sorting: [{ id: 'name', desc: false }],
  })
  const [columnVisibility, setColumnVisibility] = useState<VisibilityState>({})
  const columns = useProxyColumns()
  const { table } = useDataTable({
    data: proxies,
    columns,
    ...state,
    columnVisibility: { ...columnVisibility, latency: false },
    onColumnVisibilityChange: setColumnVisibility,
    enableRowSelection: true,
    getRowId: (row) => String(row.id),
    globalFilterFn: (row, _columnId, keyword: string) =>
      `${row.original.name}\n${proxyEndpointLabel(row.original)}`
        .toLowerCase()
        .includes(keyword.trim().toLowerCase()),
  })

  if (list.isLoadingError) {
    return (
      <ErrorState
        title={t('Failed to load proxies')}
        description={getServerErrorMessage(list.error)}
        onRetry={() => void list.refetch()}
      />
    )
  }
  if (list.isSuccess && proxies.length === 0) {
    return (
      <EmptyState
        title={t('No proxies found')}
        action={
          <Button size='sm' onClick={props.onCreate}>
            {t('Create proxy')}
          </Button>
        }
      />
    )
  }
  const hasSelection = table.getFilteredSelectedRowModel().rows.length > 0
  return (
    <ProxyRowContext.Provider value={props.actions}>
      <DataTablePage
        table={table}
        columns={columns}
        isLoading={list.isPending}
        emptyTitle={t('No proxies found')}
        applyHeaderSize
        fixedHeight={!isMobile}
        mobileProps={{ enableRowSelection: true }}
        toolbar={
          <FilterCard
            role='region'
            aria-label={t('Proxy filters')}
            className='space-y-2'
          >
            {hasSelection ? (
              <ProxyBulkActions table={table} />
            ) : (
              <DataTableToolbar
                table={table}
                searchPlaceholder={t('Search name or address')}
                additionalSearch={
                  <>
                    <DataTableFacetedFilter
                      column={table.getColumn('protocol')}
                      title={t('Protocol')}
                      options={[
                        { value: 'http', label: 'HTTP' },
                        { value: 'https', label: 'HTTPS' },
                        { value: 'socks5', label: 'SOCKS5' },
                        {
                          value: 'socks5h',
                          label: t('SOCKS5 with remote DNS'),
                        },
                      ]}
                    />
                    <DataTableFacetedFilter
                      column={table.getColumn('status')}
                      title={t('Status')}
                      options={PROXY_STATUSES.map((status) => ({
                        value: status,
                        label: t(PROXY_STATUS_KEYS[status]),
                      }))}
                    />
                    <SortSelect
                      sorting={state.sorting}
                      onChange={state.onSortingChange}
                      options={[
                        { value: 'name', label: t('Sort: Name') },
                        { value: 'latency', label: t('Sort: Latency') },
                        {
                          value: 'bound',
                          label: t('Sort: Bound accounts'),
                          desc: true,
                        },
                      ]}
                    />
                  </>
                }
                preActions={
                  <TestAllButton
                    tests={tests}
                    label={t('Test all')}
                    ids={proxies
                      .filter((proxy) => proxy.selectable)
                      .map((proxy) => proxy.id)}
                  />
                }
              />
            )}
            <TestSummary
              tests={tests}
              onShowFailures={() =>
                table.setColumnFilters([
                  { id: 'status', value: ['test_failed'] },
                ])
              }
            />
          </FilterCard>
        }
      />
    </ProxyRowContext.Provider>
  )
}

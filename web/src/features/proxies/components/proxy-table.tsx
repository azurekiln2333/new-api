import { useQuery } from '@tanstack/react-query'
import type {
  ColumnDef,
  ColumnFiltersState,
  PaginationState,
  RowSelectionState,
} from '@tanstack/react-table'
import { FlaskConical, Gauge, Pencil, Trash2 } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DataTablePage,
  RowIconActions,
  useDataTable,
} from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { getProxies } from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import { proxyAvailabilityLabel } from '../lib/proxy-availability'
import { proxyDisplayTitle, proxyEndpointLabel } from '../lib/proxy-display'
import type { ProxyView } from '../types'
import { ProxyBulkActions } from './proxy-bulk-actions'

export function ProxyTable(props: {
  onDetails: (proxy: ProxyView) => void
  onEdit: (proxy: ProxyView) => void
  onDelete: (proxy: ProxyView) => void
  onCheck: (proxy: ProxyView, kind: 'test' | 'quality') => void
}) {
  const { t, i18n } = useTranslation()
  const session = useProxySession()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [pagination, setPagination] = useState<PaginationState>({
    pageIndex: 0,
    pageSize: 20,
  })
  const [globalFilter, setGlobalFilter] = useState('')
  const [columnFilters, setColumnFilters] = useState<ColumnFiltersState>([])
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})
  const protocol =
    (
      columnFilters.find((filter) => filter.id === 'protocol')?.value as
        | string[]
        | undefined
    )?.[0] ?? ''
  const status =
    (
      columnFilters.find((filter) => filter.id === 'status')?.value as
        | string[]
        | undefined
    )?.[0] ?? ''
  const query = useQuery({
    queryKey: [
      ...session.queryKey,
      'list',
      pagination.pageIndex + 1,
      pagination.pageSize,
      globalFilter,
      protocol,
      status,
    ],
    queryFn: async ({ signal }) => {
      const request = session.beginRequest(signal)
      try {
        const page = await getProxies(
          {
            p: pagination.pageIndex + 1,
            page_size: pagination.pageSize,
            ...(globalFilter.trim() ? { keyword: globalFilter.trim() } : {}),
            ...(protocol ? { protocol } : {}),
            ...(status ? { status } : {}),
          },
          request.signal
        )
        if (!session.isCurrent()) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return page
      } finally {
        request.finish()
      }
    },
    enabled: session.isCurrent(),
  })
  const columns = useMemo<ColumnDef<ProxyView, unknown>[]>(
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
            aria-label={t('Select proxy {{name}}', {
              name: proxyDisplayTitle(row.original),
            })}
          />
        ),
        enableSorting: false,
        enableHiding: false,
        size: 40,
      },
      {
        accessorKey: 'name',
        header: t('Name'),
        meta: { mobileTitle: true },
        cell: ({ row }) => (
          <Button
            variant='link'
            className='h-auto justify-start p-0 text-start break-all whitespace-normal'
            aria-label={t('Details {{name}}', {
              name: proxyDisplayTitle(row.original),
            })}
            onClick={() => props.onDetails(row.original)}
          >
            {proxyDisplayTitle(row.original)}
          </Button>
        ),
      },
      {
        id: 'endpoint',
        header: t('Proxy'),
        cell: ({ row }) => (
          <span className='font-mono text-xs break-all'>
            {proxyEndpointLabel(row.original)}
          </span>
        ),
      },
      {
        accessorKey: 'protocol',
        header: t('Protocol'),
        cell: ({ row }) => (
          <Badge variant='outline'>{row.original.protocol}</Badge>
        ),
      },
      {
        accessorKey: 'status',
        header: t('Status'),
        meta: { mobileBadge: true },
        cell: ({ row }) => (
          <div className='flex flex-col items-start gap-1'>
            <Badge variant={row.original.selectable ? 'secondary' : 'outline'}>
              {t(proxyAvailabilityLabel(row.original))}
            </Badge>
            {row.original.expiring_soon && (
              <Badge variant='outline'>{t('Expiring soon')}</Badge>
            )}
          </div>
        ),
      },
      {
        id: 'probe',
        header: t('Connection status'),
        cell: ({ row }) => (
          <div className='text-sm'>
            {row.original.last_latency_ms !== null ? (
              <span>
                {formatNumber(row.original.last_latency_ms, locale)} ms
              </span>
            ) : (
              <span className='text-muted-foreground'>{t('Not checked')}</span>
            )}
            {row.original.last_exit_ip && (
              <div className='text-muted-foreground font-mono text-xs'>
                {row.original.last_exit_ip}
              </div>
            )}
          </div>
        ),
      },
      {
        accessorKey: 'bound_account_count',
        header: t('Bound accounts'),
        cell: ({ row }) =>
          formatNumber(row.original.bound_account_count, locale),
      },
      {
        id: 'actions',
        header: t('Actions'),
        enableHiding: false,
        cell: ({ row }) => {
          const name = proxyDisplayTitle(row.original)
          const linkedNode = row.original.node_id !== null
          const hasBindings = row.original.bound_account_count > 0
          const unavailable = !row.original.selectable
            ? t(proxyAvailabilityLabel(row.original))
            : undefined
          let deleteHint: string | undefined
          if (linkedNode) {
            deleteHint = t(
              'Managed engine listeners cannot be deleted from this list.'
            )
          } else if (hasBindings) {
            deleteHint = t(
              'This proxy cannot be deleted while it is used by accounts or backups.'
            )
          }
          return (
            <div className='flex justify-end'>
              <RowIconActions
                menuLabel={t('Actions for {{name}}', { name })}
                actions={[
                  {
                    id: 'test',
                    label: t('Test {{name}}', { name }),
                    icon: <FlaskConical className='size-4' aria-hidden />,
                    disabled: unavailable !== undefined,
                    disabledHint: unavailable,
                    onSelect: () => props.onCheck(row.original, 'test'),
                  },
                  {
                    id: 'quality',
                    label: t('Check quality {{name}}', { name }),
                    icon: <Gauge className='size-4' aria-hidden />,
                    disabled: unavailable !== undefined,
                    disabledHint: unavailable,
                    onSelect: () => props.onCheck(row.original, 'quality'),
                  },
                  {
                    id: 'edit',
                    label: t('Edit {{name}}', { name }),
                    icon: <Pencil className='size-4' aria-hidden />,
                    disabled: linkedNode,
                    disabledHint: linkedNode
                      ? t(
                          'Generated from a node subscription and managed by the proxy engine.'
                        )
                      : undefined,
                    onSelect: () => props.onEdit(row.original),
                  },
                  {
                    id: 'delete',
                    label: t('Delete {{name}}', { name }),
                    icon: <Trash2 className='size-4' aria-hidden />,
                    destructive: true,
                    disabled: linkedNode || hasBindings,
                    disabledHint: deleteHint,
                    onSelect: () => props.onDelete(row.original),
                  },
                ]}
              />
            </div>
          )
        },
      },
    ],
    [locale, props, t]
  )
  const { table } = useDataTable({
    data: query.data?.items ?? [],
    columns,
    enableRowSelection: true,
    getRowId: (row) => String(row.id),
    manualFiltering: true,
    manualPagination: true,
    totalCount: query.data?.total ?? 0,
    pagination,
    onPaginationChange: (update) => {
      setPagination(update)
      setRowSelection({})
    },
    rowSelection,
    onRowSelectionChange: setRowSelection,
    globalFilter,
    onGlobalFilterChange: (update) => {
      setGlobalFilter(update)
      setPagination((previous) => ({ ...previous, pageIndex: 0 }))
      setRowSelection({})
    },
    columnFilters,
    onColumnFiltersChange: (update) => {
      setColumnFilters(update)
      setPagination((previous) => ({ ...previous, pageIndex: 0 }))
      setRowSelection({})
    },
  })
  if (query.isError) {
    return (
      <ErrorState
        title={t('Failed to load proxies')}
        onRetry={() => void query.refetch()}
      />
    )
  }
  return (
    <DataTablePage
      table={table}
      columns={columns}
      isLoading={query.isPending}
      isFetching={query.isFetching}
      emptyTitle={t('No proxies found')}
      emptyDescription={t('Create a proxy or import a Clash subscription.')}
      toolbarProps={{
        searchPlaceholder: t('Filter by name...'),
        searchDebounceMs: 300,
        filters: [
          {
            columnId: 'protocol',
            title: t('Protocol'),
            singleSelect: true,
            options: [
              { value: 'http', label: 'HTTP' },
              { value: 'https', label: 'HTTPS' },
              { value: 'socks5', label: 'SOCKS5' },
              { value: 'socks5h', label: t('SOCKS5 with remote DNS') },
            ],
          },
          {
            columnId: 'status',
            title: t('Status'),
            singleSelect: true,
            options: [
              { value: 'active', label: t('Active') },
              { value: 'disabled', label: t('Disabled') },
            ],
          },
        ],
      }}
      bulkActions={<ProxyBulkActions table={table} />}
    />
  )
}

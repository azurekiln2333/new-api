import { useQuery, useQueryClient } from '@tanstack/react-query'
import type {
  ColumnDef,
  ColumnFiltersState,
  PaginationState,
  RowSelectionState,
} from '@tanstack/react-table'
import {
  Gauge,
  Loader2,
  MoreHorizontal,
  Pencil,
  ShieldCheck,
  Trash2,
} from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { DataTablePage, useDataTable } from '@/components/data-table'
import { DataTableRowActionMenu } from '@/components/data-table/core/row-action-menu'
import { ErrorState } from '@/components/error-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
} from '@/components/ui/dropdown-menu'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampRelative } from '@/lib/format'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { getProxies, testProxy } from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import { proxyAvailabilityLabel } from '../lib/proxy-availability'
import { proxyDisplayTitle, proxyEndpointLabel } from '../lib/proxy-display'
import {
  proxyRegionLabel,
  sortProxies,
  visibleProxies,
  type ProxySortKey,
  type ProxyTestEntry,
  type ProxyTestOutcome,
} from '../lib/proxy-list'
import type { ProxyView } from '../types'
import { ProxyBulkActions } from './proxy-bulk-actions'

function ProxyIconButton(props: {
  label: string
  tooltip: string
  busy?: boolean
  disabled?: boolean
  onClick: () => void
  children: React.ReactNode
}) {
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            variant='ghost'
            size='icon-sm'
            aria-label={props.label}
            aria-busy={props.busy || undefined}
            disabled={props.disabled}
            onClick={props.onClick}
          />
        }
      >
        {props.busy ? (
          <Loader2 className='animate-spin' aria-hidden='true' />
        ) : (
          props.children
        )}
      </TooltipTrigger>
      <TooltipContent>{props.tooltip}</TooltipContent>
    </Tooltip>
  )
}

/** Result of an inline test under the status badge: latency and exit region on
 * success, or the failure reason with a retry button. */
function ProbeResultLine(props: {
  entry: { outcome: ProxyTestOutcome; checkedAt: number }
  locale: string | undefined
  onRetry: () => void
}) {
  const { t, i18n } = useTranslation()
  const { outcome } = props.entry
  const checked = formatTimestampRelative(
    props.entry.checkedAt,
    'milliseconds',
    toIntlLocale(i18n.resolvedLanguage || i18n.language)
  )
  if (outcome.success) {
    const detail = [
      outcome.latencyMs === null
        ? ''
        : `${formatNumber(outcome.latencyMs, props.locale)} ms`,
      outcome.country,
    ]
      .filter(Boolean)
      .join(' · ')
    return (
      <span
        className='text-muted-foreground text-xs tabular-nums'
        title={checked}
      >
        {t('Test passed: {{detail}}', { detail })}
      </span>
    )
  }
  return (
    <span className='text-destructive text-xs' role='alert'>
      {t('Test failed: {{reason}}', { reason: outcome.failure })}
      <Button
        variant='link'
        size='sm'
        className='h-auto p-0 text-xs'
        onClick={props.onRetry}
      >
        {t('Retry')}
      </Button>
    </span>
  )
}

export function ProxyTable(props: {
  onDetails: (proxy: ProxyView) => void
  onEdit: (proxy: ProxyView) => void
  onDelete: (proxy: ProxyView) => void
  onCheckDialog: (proxy: ProxyView) => void
}) {
  const { t, i18n } = useTranslation()
  const session = useProxySession()
  const queryClient = useQueryClient()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [pagination, setPagination] = useState<PaginationState>({
    pageIndex: 0,
    pageSize: 20,
  })
  const [globalFilter, setGlobalFilter] = useState('')
  const [columnFilters, setColumnFilters] = useState<ColumnFiltersState>([])
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})
  const [sortKey, setSortKey] = useState<ProxySortKey>('name')
  const [checks, setChecks] = useState<Record<number, ProxyTestEntry>>({})
  const checkRequests = useRef<Record<number, AbortController>>({})
  useEffect(() => {
    const controllers = checkRequests.current
    return () => {
      for (const controller of Object.values(controllers)) controller.abort()
    }
  }, [])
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
  const runTest = useCallback(
    async (proxy: ProxyView) => {
      if (!session.isCurrent()) return
      checkRequests.current[proxy.id]?.abort()
      const controller = new AbortController()
      checkRequests.current[proxy.id] = controller
      const request = session.beginRequest(controller.signal)
      setChecks((previous) => ({
        ...previous,
        [proxy.id]: { state: 'running' },
      }))
      let outcome: ProxyTestOutcome
      try {
        const result = await testProxy(proxy.id, request.signal)
        outcome = result.success
          ? {
              success: true,
              latencyMs: result.latency_ms,
              exitIp: result.exit_ip,
              country: result.country,
              failure: '',
            }
          : {
              success: false,
              latencyMs: null,
              exitIp: '',
              country: '',
              failure: t('Connection test failed'),
            }
      } catch (failure) {
        if (!session.isCurrent() || controller.signal.aborted) return
        markServerErrorHandled(failure)
        outcome = {
          success: false,
          latencyMs: null,
          exitIp: '',
          country: '',
          failure: getServerErrorMessage(failure, t('Failed to check proxy')),
        }
      } finally {
        request.finish()
        if (checkRequests.current[proxy.id] === controller) {
          delete checkRequests.current[proxy.id]
        }
      }
      if (!session.isCurrent() || controller.signal.aborted) return
      setChecks((previous) => ({
        ...previous,
        [proxy.id]: { state: 'done', outcome, checkedAt: Date.now() },
      }))
      void queryClient.invalidateQueries({
        queryKey: [...session.queryKey, 'list'],
      })
    },
    [queryClient, session, t]
  )
  const rows = sortProxies(visibleProxies(query.data?.items ?? []), sortKey)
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
        cell: ({ row }) => {
          const proxy = row.original
          return (
            <div className='flex min-w-0 flex-col gap-0.5'>
              <Button
                variant='link'
                className='h-auto max-w-full justify-start overflow-hidden p-0 text-start text-sm font-medium text-ellipsis whitespace-nowrap'
                aria-label={t('Details {{name}}', { name: proxy.name })}
                title={proxy.name}
                onClick={() => props.onDetails(proxy)}
              >
                {proxy.name}
              </Button>
              <span
                className='text-muted-foreground truncate font-mono text-xs'
                title={proxyEndpointLabel(proxy)}
              >
                {proxyEndpointLabel(proxy)}
              </span>
            </div>
          )
        },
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
        cell: ({ row }) => {
          const proxy = row.original
          const entry = checks[proxy.id]
          return (
            <div className='flex min-w-0 flex-col items-start gap-0.5 text-sm'>
              <div className='flex items-center gap-1.5'>
                <Badge variant={proxy.selectable ? 'secondary' : 'outline'}>
                  {t(proxyAvailabilityLabel(proxy))}
                </Badge>
                {proxy.expiring_soon && (
                  <Badge variant='outline'>{t('Expiring soon')}</Badge>
                )}
              </div>
              {entry?.state === 'done' && (
                <ProbeResultLine
                  entry={entry}
                  locale={locale}
                  onRetry={() => void runTest(proxy)}
                />
              )}
            </div>
          )
        },
      },
      {
        id: 'latency',
        header: t('Latency'),
        meta: { mobileHidden: true },
        cell: ({ row }) => {
          const proxy = row.original
          const latency = proxy.last_latency_ms
          const region = proxyRegionLabel(proxy)
          const detail = [
            latency === null ? '' : `${formatNumber(latency, locale)} ms`,
            region,
          ]
            .filter(Boolean)
            .join(' · ')
          return (
            <div className='flex min-w-0 flex-col gap-0.5 text-sm'>
              {proxy.last_exit_ip && (
                <span className='font-mono text-xs'>{proxy.last_exit_ip}</span>
              )}
              {detail && (
                <span
                  className={
                    latency === null
                      ? 'text-destructive text-xs'
                      : 'text-muted-foreground text-xs tabular-nums'
                  }
                >
                  {detail}
                </span>
              )}
            </div>
          )
        },
      },
      {
        id: 'bound',
        header: () => (
          <span className='flex justify-end'>{t('Bound accounts')}</span>
        ),
        cell: ({ row }) => (
          <div className='text-right tabular-nums'>
            {formatNumber(row.original.bound_account_count, locale)}
          </div>
        ),
      },
      {
        id: 'actions',
        header: t('Actions'),
        enableHiding: false,
        cell: ({ row }) => {
          const proxy = row.original
          const running = checks[proxy.id]?.state === 'running'
          return (
            <div className='flex items-center justify-end gap-1'>
              <ProxyIconButton
                label={t('Test {{name}}', { name: proxy.name })}
                tooltip={t('Test')}
                busy={running}
                disabled={!proxy.selectable || running}
                onClick={() => void runTest(proxy)}
              >
                <Gauge aria-hidden='true' />
              </ProxyIconButton>
              <ProxyIconButton
                label={t('Edit {{name}}', { name: proxy.name })}
                tooltip={t('Edit')}
                disabled={proxy.node_id !== null}
                onClick={() => props.onEdit(proxy)}
              >
                <Pencil aria-hidden='true' />
              </ProxyIconButton>
              <DataTableRowActionMenu
                ariaLabel={t('Actions for {{name}}', { name: proxy.name })}
                trigger={
                  <Button
                    variant='ghost'
                    size='icon-sm'
                    className='data-popup-open:bg-muted'
                  >
                    <MoreHorizontal aria-hidden='true' />
                  </Button>
                }
              >
                <DropdownMenuItem
                  disabled={!proxy.selectable || running}
                  onClick={() => props.onCheckDialog(proxy)}
                >
                  {t('Quality')}
                  <DropdownMenuShortcut>
                    <ShieldCheck size={16} />
                  </DropdownMenuShortcut>
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  disabled={
                    proxy.node_id !== null || proxy.bound_account_count > 0
                  }
                  onClick={() => props.onDelete(proxy)}
                  className='text-destructive focus:text-destructive'
                >
                  {t('Delete {{name}}', { name: proxy.name })}
                  <DropdownMenuShortcut>
                    <Trash2 size={16} />
                  </DropdownMenuShortcut>
                </DropdownMenuItem>
              </DataTableRowActionMenu>
            </div>
          )
        },
      },
    ],
    [checks, locale, props, runTest, t]
  )
  const { table } = useDataTable({
    data: rows,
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
        additionalSearch: (
          <Select
            value={sortKey}
            onValueChange={(value) => {
              if (value) setSortKey(value as ProxySortKey)
            }}
          >
            <SelectTrigger className='h-8 w-[168px]' aria-label={t('Sort by')}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectItem value='name'>{t('Sort: Name')}</SelectItem>
              <SelectItem value='latency'>{t('Sort: Latency')}</SelectItem>
              <SelectItem value='bound_accounts'>
                {t('Sort: Bound accounts')}
              </SelectItem>
            </SelectContent>
          </Select>
        ),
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

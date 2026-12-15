import type { ColumnDef, ColumnFiltersState, OnChangeFn, PaginationState, Row, RowSelectionState } from '@tanstack/react-table'
import { createContext, useContext, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { DataTableBulkActions, DataTablePage, DataTableRow, useDataTable } from '@/components/data-table'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { StatusBadge } from '@/components/status-badge'
import { formatTimestampToDate } from '@/lib/format'
import { AuthOperationError } from '@/lib/secure-verification'

import { isCpaImportSelectionValid } from '../cpa-api'
import type { CpaCredential } from '../cpa-types'
import type { CpaRequestScope } from '../hooks/use-cpa-source'
import { useCpaUsage } from '../hooks/use-cpa-usage'
import { AccountUsageDisplay } from './account-usage-display'

const emptyCredentials: CpaCredential[] = []

export interface CpaCredentialsTableProps {
  items?: CpaCredential[]
  queryKey: readonly unknown[]
  revision: string
  scope: CpaRequestScope
  stopped: boolean
  loading: boolean
  fetching: boolean
  onFailure: (error: unknown) => unknown
  onSelectionChange: () => void
  importPending: boolean
  importDisabled: boolean
  onImport: (credentials: CpaCredential[]) => void
}

function cpaProvider(provider: string): string {
  if (provider.toLowerCase() === 'claude') return 'Claude'
  if (provider.toLowerCase() === 'codex') return 'Codex'
  return provider
}

type CpaUsageSource = Pick<CpaCredentialsTableProps, 'queryKey' | 'revision' | 'scope' | 'stopped' | 'onFailure'>
const CpaUsageContext = createContext<CpaUsageSource | null>(null)

function CpaCredentialUsage(props: { row: Row<CpaCredential> }) {
  const { t } = useTranslation()
  const source = useContext(CpaUsageContext)
  if (!source) throw new Error('CPA usage source is required')
  const credential = props.row.original
  const provider = credential.provider.toLowerCase()
  const supported = provider === 'claude' || provider === 'codex'
  const usage = useCpaUsage({
    queryKey: source.queryKey,
    revision: source.revision,
    scope: source.scope,
    authIndex: credential.auth_index,
    onFailure: source.onFailure,
  })
  const error = usage.error ? AuthOperationError.from(usage.error) : null
  let message: string | undefined
  if (error && error.code !== 'CPA_AUTH_FAILED' && error.code !== 'CPA_OUTCOME_UNKNOWN') message = 'Failed to fetch CPA usage'
  let canonical = provider
  if (provider === 'claude') canonical = 'anthropic'
  if (provider === 'codex') canonical = 'openai'

  return <AccountUsageDisplay
    provider={canonical}
    snapshot={usage.data?.usage}
    supported={supported}
    errorMessage={message}
    refreshLabel={t('Refresh usage for {{name}}', { name: credential.name || credential.auth_index })}
    refreshDisabled={source.stopped}
    refreshPending={usage.isFetching}
    onRefresh={supported ? () => { if (!source.stopped && !usage.isFetching) void usage.refetch() } : undefined}
  />
}

export function CpaCredentialsTable(props: CpaCredentialsTableProps) {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const [columnFilters, setColumnFilters] = useState<ColumnFiltersState>([])
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})
  const [pagination, setPagination] = useState<PaginationState>({ pageIndex: 0, pageSize: 20 })
  const usageSource = useMemo<CpaUsageSource>(() => ({
    queryKey: props.queryKey, revision: props.revision, scope: props.scope, stopped: props.stopped, onFailure: props.onFailure,
  }), [props.onFailure, props.queryKey, props.revision, props.scope, props.stopped])
  const changeSelection: OnChangeFn<RowSelectionState> = (updater) => {
    props.onSelectionChange()
    setRowSelection((current) => typeof updater === 'function' ? updater(current) : updater)
  }
  const changePage: OnChangeFn<PaginationState> = (updater) => {
    const next = typeof updater === 'function' ? updater(pagination) : updater
    if (next.pageIndex !== pagination.pageIndex || next.pageSize !== pagination.pageSize) {
      props.onSelectionChange()
      setRowSelection({})
    }
    setPagination(next)
  }
  const columns = useMemo<ColumnDef<CpaCredential>[]>(() => [
    { id: 'select', size: 44, enableHiding: false, header: ({ table }) => <Checkbox checked={table.getIsAllPageRowsSelected()} indeterminate={table.getIsSomePageRowsSelected()} onCheckedChange={(checked) => table.toggleAllPageRowsSelected(Boolean(checked))} aria-label={t('Select all CPA credentials')} />, cell: ({ row }) => <Checkbox checked={row.getIsSelected()} onCheckedChange={(checked) => row.toggleSelected(Boolean(checked))} aria-label={t('Select CPA credential {{name}}', { name: row.original.name || row.original.auth_index })} /> },
    { accessorKey: 'name', header: t('Name'), size: 180, meta: { mobileTitle: true }, cell: ({ row }) => <span className='font-medium [overflow-wrap:anywhere]'>{row.original.name || row.original.auth_index}</span> },
    { accessorKey: 'provider', header: t('Provider'), size: 100, cell: ({ row }) => cpaProvider(row.original.provider) },
    { accessorKey: 'status', header: t('Status'), size: 170, meta: { mobileBadge: true }, cell: ({ row }) => {
      const credential = row.original
      let label = credential.status || t('Unknown')
      let variant: 'success' | 'warning' | 'neutral' = 'neutral'
      if (credential.status === 'active') { label = t('Active'); variant = 'success' }
      if (credential.disabled) { label = t('Disabled'); variant = 'warning' }
      else if (credential.unavailable) { label = t('Unavailable'); variant = 'warning' }
      return <div className='space-y-1'><StatusBadge label={label} variant={variant} copyable={false} />{credential.status_message && <p className='max-w-64 break-words text-xs text-muted-foreground'>{credential.status_message}</p>}</div>
    } },
    { accessorKey: 'plan_type', header: t('Plan'), size: 100, cell: ({ row }) => row.original.plan_type || row.original.account_type || '-' },
    { id: 'account', header: t('Account'), size: 170, cell: ({ row }) => <span className='break-words'>{row.original.email || row.original.account || '-'}</span> },
    { accessorKey: 'last_refresh', header: t('Last refresh'), size: 155, cell: ({ row }) => row.original.last_refresh ? formatTimestampToDate(Date.parse(row.original.last_refresh), 'milliseconds') : '-' },
    { accessorKey: 'next_retry_after', header: t('Next retry'), size: 155, cell: ({ row }) => row.original.next_retry_after ? formatTimestampToDate(Date.parse(row.original.next_retry_after), 'milliseconds') : '-' },
    { id: 'usage', header: t('Plan usage'), size: 260, cell: CpaCredentialUsage },
  ], [t])
  const { table } = useDataTable({
    columns,
    data: props.items ?? emptyCredentials,
    getRowId: (credential) => credential.auth_index,
    enableRowSelection: true,
    rowSelection,
    onRowSelectionChange: changeSelection,
    pagination,
    onPaginationChange: changePage,
    columnVisibilityStorageKey: false,
    columnSizingStorageKey: false,
    columnFilters,
    onColumnFiltersChange: (updater) => {
      props.onSelectionChange()
      setRowSelection({})
      setColumnFilters((current) => typeof updater === 'function' ? updater(current) : updater)
    },
    globalFilter: search,
    onGlobalFilterChange: (updater) => {
      props.onSelectionChange()
      setRowSelection({})
      setSearch((current) => typeof updater === 'function' ? updater(current) : updater)
    },
  })
  const selected = table.getFilteredSelectedRowModel().rows.map((row) => row.original)
  const validSelection = isCpaImportSelectionValid(selected.map((credential) => credential.auth_index))

  return <CpaUsageContext value={usageSource}><DataTablePage
    table={table}
    columns={columns}
    isLoading={props.loading}
    isFetching={props.fetching}
    emptyTitle={t('No CPA credentials found')}
    applyHeaderSize
    bulkActions={<DataTableBulkActions table={table} entityName={t('CPA credentials')} placement='inline'>
      <Button size='sm' variant='outline' disabled={props.importPending || props.importDisabled || props.stopped || props.fetching || !validSelection} onClick={() => props.onImport(selected)}>
        {props.importPending ? t('Importing...') : t('Import to Local Accounts')}
      </Button>
    </DataTableBulkActions>}
    showMobileBulkActions
    mobileProps={{ enableRowSelection: true, getRowProps: (row) => ({ role: 'group', 'aria-label': row.original.name || row.original.auth_index }) }}
    toolbarProps={{ searchPlaceholder: t('Filter by name...'), searchDebounceMs: 300 }}
    renderRow={(row, helpers) => <DataTableRow row={row} key={row.id} aria-label={row.original.name || row.original.auth_index} getColumnClassName={(id) => helpers.getCellClassName(id)} cellRenderColumns={columns} />}
  /></CpaUsageContext>
}

import type { ColumnDef, ColumnFiltersState } from '@tanstack/react-table'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DataTablePage,
  DataTableRow,
  useDataTable,
} from '@/components/data-table'
import { StatusBadge } from '@/components/status-badge'
import { formatTimestampToDate } from '@/lib/format'
import { AuthOperationError } from '@/lib/secure-verification'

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
}

function cpaProvider(provider: string): string {
  if (provider.toLowerCase() === 'claude') return 'Claude'
  if (provider.toLowerCase() === 'codex') return 'Codex'
  return provider
}

function CpaCredentialUsage(props: {
  credential: CpaCredential
  source: CpaCredentialsTableProps
}) {
  const { t } = useTranslation()
  const provider = props.credential.provider.toLowerCase()
  const supported = provider === 'claude' || provider === 'codex'
  const usage = useCpaUsage({
    queryKey: props.source.queryKey,
    revision: props.source.revision,
    scope: props.source.scope,
    authIndex: props.credential.auth_index,
    onFailure: props.source.onFailure,
  })
  const error = usage.error ? AuthOperationError.from(usage.error) : null
  let message: string | undefined
  if (
    error &&
    error.code !== 'CPA_AUTH_FAILED' &&
    error.code !== 'CPA_OUTCOME_UNKNOWN'
  ) {
    message = 'Failed to fetch CPA usage'
  }
  let canonical = provider
  if (provider === 'claude') canonical = 'anthropic'
  if (provider === 'codex') canonical = 'openai'

  return (
    <AccountUsageDisplay
      provider={canonical}
      snapshot={usage.data?.usage}
      supported={supported}
      errorMessage={message}
      refreshLabel={t('Refresh usage for {{name}}', {
        name: props.credential.name || props.credential.auth_index,
      })}
      refreshDisabled={props.source.stopped}
      refreshPending={usage.isFetching}
      onRefresh={
        supported
          ? () => {
              if (!props.source.stopped && !usage.isFetching) {
                void usage.refetch()
              }
            }
          : undefined
      }
    />
  )
}

export function CpaCredentialsTable(props: CpaCredentialsTableProps) {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const [columnFilters, setColumnFilters] = useState<ColumnFiltersState>([])
  const columns = useMemo<ColumnDef<CpaCredential>[]>(
    () => [
      {
        accessorKey: 'name',
        header: t('Name'),
        size: 180,
        meta: { mobileTitle: true },
        cell: ({ row }) => (
          <span className='font-medium break-words'>
            {row.original.name || row.original.auth_index}
          </span>
        ),
      },
      {
        accessorKey: 'provider',
        header: t('Provider'),
        size: 100,
        cell: ({ row }) => cpaProvider(row.original.provider),
      },
      {
        accessorKey: 'status',
        header: t('Status'),
        size: 170,
        meta: { mobileBadge: true },
        cell: ({ row }) => {
          const credential = row.original
          let label = credential.status || t('Unknown')
          let variant: 'success' | 'warning' | 'neutral' = 'neutral'
          if (credential.status === 'active') {
            label = t('Active')
            variant = 'success'
          }
          if (credential.disabled) {
            label = t('Disabled')
            variant = 'warning'
          } else if (credential.unavailable) {
            label = t('Unavailable')
            variant = 'warning'
          }
          return (
            <div className='space-y-1'>
              <StatusBadge label={label} variant={variant} copyable={false} />
              {credential.status_message && (
                <p className='text-muted-foreground max-w-64 text-xs break-words'>
                  {credential.status_message}
                </p>
              )}
            </div>
          )
        },
      },
      {
        accessorKey: 'plan_type',
        header: t('Plan'),
        size: 100,
        cell: ({ row }) =>
          row.original.plan_type || row.original.account_type || '-',
      },
      {
        id: 'account',
        header: t('Account'),
        size: 170,
        cell: ({ row }) => (
          <span className='break-words'>
            {row.original.email || row.original.account || '-'}
          </span>
        ),
      },
      {
        accessorKey: 'last_refresh',
        header: t('Last refresh'),
        size: 155,
        cell: ({ row }) =>
          row.original.last_refresh
            ? formatTimestampToDate(
                Date.parse(row.original.last_refresh),
                'milliseconds'
              )
            : '-',
      },
      {
        accessorKey: 'next_retry_after',
        header: t('Next retry'),
        size: 155,
        cell: ({ row }) =>
          row.original.next_retry_after
            ? formatTimestampToDate(
                Date.parse(row.original.next_retry_after),
                'milliseconds'
              )
            : '-',
      },
      {
        id: 'usage',
        header: t('Plan usage'),
        size: 260,
        cell: ({ row }) => (
          <CpaCredentialUsage credential={row.original} source={props} />
        ),
      },
    ],
    [props, t]
  )
  const { table } = useDataTable({
    columns,
    data: props.items ?? emptyCredentials,
    getRowId: (credential) => credential.auth_index,
    enableRowSelection: false,
    columnVisibilityStorageKey: false,
    columnSizingStorageKey: false,
    columnFilters,
    onColumnFiltersChange: setColumnFilters,
    globalFilter: search,
    onGlobalFilterChange: setSearch,
  })

  return (
    <DataTablePage
      table={table}
      columns={columns}
      isLoading={props.loading}
      isFetching={props.fetching}
      emptyTitle={t('No CPA credentials found')}
      applyHeaderSize
      toolbarProps={{
        searchPlaceholder: t('Filter by name...'),
        searchDebounceMs: 300,
      }}
      renderRow={(row, helpers) => (
        <DataTableRow
          row={row}
          key={row.id}
          aria-label={row.original.name || row.original.auth_index}
          getColumnClassName={(id) => helpers.getCellClassName(id)}
          cellRenderColumns={columns}
        />
      )}
      mobileProps={{
        getRowProps: (row) => ({
          role: 'group',
          'aria-label': row.original.name || row.original.auth_index,
        }),
      }}
    />
  )
}

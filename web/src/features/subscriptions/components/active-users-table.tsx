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
import { useMutation, useQuery } from '@tanstack/react-query'
import type {
  ColumnDef,
  ColumnFiltersState,
  PaginationState,
  RowSelectionState,
} from '@tanstack/react-table'
import { Ban } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  DataTableBulkActions,
  DataTablePage,
  useDataTable,
} from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { TableId } from '@/components/table-id'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { useIsAdmin } from '@/hooks/use-admin'
import { handleServerError } from '@/lib/handle-server-error'
import {
  createServerError,
  getServerErrorMessage,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  cancelUserSubscriptions,
  getAdminPlans,
  getEffectiveSubscriptionUsers,
} from '../api'
import { formatTimestamp } from '../lib'
import type { EffectiveSubscriptionUser } from '../types'

export function ActiveUsersTable() {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const sessionID = useAuthStore((state) => state.auth.session?.sid)
  const isAdmin = useIsAdmin()
  const [pagination, setPagination] = useState<PaginationState>({
    pageIndex: 0,
    pageSize: 20,
  })
  const [columnFilters, setColumnFilters] = useState<ColumnFiltersState>([])
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})
  const planFilter =
    (columnFilters.find((filter) => filter.id === 'plan_id')?.value as
      | string[]
      | undefined)?.[0] ?? ''
  const [cancelTargets, setCancelTargets] = useState<
    EffectiveSubscriptionUser[] | null
  >(null)

  // Same-session role refreshes do not clear the global cache. Partition this
  // admin-only payload by the live viewer and never carry placeholders across.
  const query = useQuery({
    queryKey: [
      'admin-effective-subscriptions',
      user?.id,
      sessionID,
      user?.role,
      pagination.pageIndex,
      pagination.pageSize,
      planFilter,
    ],
    enabled: isAdmin,
    queryFn: async ({ signal }) => {
      const assertCurrentAdmin = () => {
        signal.throwIfAborted()
        const current = useAuthStore.getState().auth
        if (
          !isAdmin ||
          current.user?.id !== user?.id ||
          current.user?.role !== user?.role ||
          current.session?.sid !== sessionID
        ) {
          throw new DOMException('Aborted', 'AbortError')
        }
      }
      assertCurrentAdmin()
      const response = await getEffectiveSubscriptionUsers(
        {
          p: pagination.pageIndex + 1,
          page_size: pagination.pageSize,
          ...(planFilter ? { plan_id: Number(planFilter) } : {}),
        },
        signal
      )
      // Fence transports that settle after cancellation or an auth refresh.
      assertCurrentAdmin()
      if (!response.success || !response.data) {
        throw createServerError(response, t('Operation failed'))
      }
      return response.data
    },
    retry: false,
  })
  const plans = useQuery({
    queryKey: ['admin-subscription-plans', user?.id, sessionID, user?.role],
    enabled: isAdmin,
    queryFn: async () => {
      const response = await getAdminPlans()
      if (!response.success) throw createServerError(response)
      return response.data ?? []
    },
    retry: false,
  })
  const page = isAdmin ? query.data : undefined
  const planOptions = useMemo(() => {
    const known = new Map<number, string>()
    for (const record of plans.data ?? []) {
      known.set(record.plan.id, record.plan.title || `#${record.plan.id}`)
    }
    for (const item of page?.items ?? []) {
      if (!known.has(item.plan_id)) {
        known.set(item.plan_id, item.plan_title || `#${item.plan_id}`)
      }
    }
    return [...known].map(([id, title]) => ({ value: String(id), label: title }))
  }, [page?.items, plans.data])

  const cancellation = useMutation({
    mutationFn: (targets: EffectiveSubscriptionUser[]) =>
      cancelUserSubscriptions(targets.map((target) => target.subscription_id)),
    onSuccess: async (outcome) => {
      if (outcome.cancelled.length > 0) {
        toast.success(
          t('Subscriptions cancelled: {{count}}', {
            count: outcome.cancelled.length,
          })
        )
        for (const notice of outcome.notices) toast.info(notice)
        setRowSelection((previous) => {
          const next = { ...previous }
          for (const id of outcome.cancelled) delete next[String(id)]
          return next
        })
        await query.refetch()
      }
      if (outcome.failed.length > 0) {
        const reason = outcome.failed[0]?.message
        toast.error(
          t('Subscriptions not cancelled: {{count}}', {
            count: outcome.failed.length,
          }) + (reason ? `: ${reason}` : '')
        )
      }
      setCancelTargets(null)
    },
    onError: (error) => handleServerError(error, t('Operation failed')),
  })

  const columns = useMemo<ColumnDef<EffectiveSubscriptionUser>[]>(
    () => [
      {
        id: 'select',
        header: ({ table }) => (
          <Checkbox
            checked={table.getIsAllPageRowsSelected()}
            indeterminate={table.getIsSomePageRowsSelected()}
            onCheckedChange={(value) => table.toggleAllPageRowsSelected(!!value)}
            disabled={cancellation.isPending}
            aria-label={t('Select all')}
          />
        ),
        cell: ({ row }) => (
          <Checkbox
            checked={row.getIsSelected()}
            onCheckedChange={(value) => row.toggleSelected(!!value)}
            disabled={cancellation.isPending}
            aria-label={t('Select row {{number}}', { number: row.index + 1 })}
          />
        ),
        enableSorting: false,
        enableHiding: false,
        size: 40,
      },
      {
        accessorKey: 'user_id',
        header: t('User'),
        cell: ({ row }) => (
          <div className='min-w-0'>
            <div className='truncate font-medium'>
              {row.original.username || `#${row.original.user_id}`}
            </div>
            {row.original.display_name &&
              row.original.display_name !== row.original.username && (
                <div className='text-muted-foreground truncate text-xs'>
                  {row.original.display_name}
                </div>
              )}
          </div>
        ),
        size: 220,
        meta: { mobileTitle: true },
      },
      {
        accessorKey: 'plan_id',
        header: t('Plan'),
        cell: ({ row }) => (
          <div className='min-w-0'>
            <div className='truncate font-medium'>
              {row.original.plan_title || `#${row.original.plan_id}`}
            </div>
            <div className='text-muted-foreground text-xs'>
              {t('ID')}: {row.original.plan_id}
            </div>
          </div>
        ),
        size: 220,
      },
      {
        accessorKey: 'start_time',
        header: t('Start'),
        cell: ({ row }) => (
          <span className='text-sm whitespace-nowrap'>
            {formatTimestamp(row.original.start_time)}
          </span>
        ),
        size: 180,
      },
      {
        accessorKey: 'end_time',
        header: t('End'),
        cell: ({ row }) => (
          <span className='text-sm whitespace-nowrap'>
            {formatTimestamp(row.original.end_time)}
          </span>
        ),
        size: 180,
      },
      {
        accessorKey: 'subscription_id',
        header: t('ID'),
        cell: ({ row }) => <TableId value={row.original.subscription_id} />,
        size: 80,
        meta: { mobileHidden: true },
      },
      {
        id: 'actions',
        header: t('Actions'),
        cell: ({ row }) => (
          <Button
            variant='outline'
            size='sm'
            disabled={cancellation.isPending}
            onClick={() => setCancelTargets([row.original])}
            aria-label={t('Cancel subscription of {{name}}', {
              name: row.original.username || `#${row.original.user_id}`,
            })}
          >
            <Ban className='h-4 w-4' aria-hidden='true' />
            {t('Cancel')}
          </Button>
        ),
        enableSorting: false,
        enableHiding: false,
      },
    ],
    [cancellation.isPending, t]
  )

  const { table } = useDataTable({
    data: page?.items ?? [],
    columns,
    totalCount: page?.total ?? 0,
    getRowId: (row) => String(row.subscription_id),
    enableRowSelection: !cancellation.isPending,
    rowSelection,
    onRowSelectionChange: setRowSelection,
    pagination,
    onPaginationChange: (update) => {
      setPagination(update)
      setRowSelection({})
    },
    manualPagination: true,
    manualFiltering: true,
    columnFilters,
    onColumnFiltersChange: (update) => {
      setColumnFilters(update)
      setPagination((previous) => ({ ...previous, pageIndex: 0 }))
      setRowSelection({})
    },
    columnVisibilityStorageKey: false,
    columnSizingStorageKey: false,
    ensurePageInRange: (pageCount) => {
      if (
        isAdmin &&
        query.isSuccess &&
        !query.isFetching &&
        pagination.pageIndex >= Math.max(1, pageCount)
      ) {
        setPagination((previous) => ({
          ...previous,
          pageIndex: Math.max(0, pageCount - 1),
        }))
      }
    },
  })
  const selectedRows = table.getFilteredSelectedRowModel().rows

  if (!isAdmin) return null

  if (query.isError) {
    const description =
      query.error instanceof Error
        ? query.error.message
        : getServerErrorMessage(query.error, t('Operation failed'))
    return (
      <ErrorState
        description={description}
        onRetry={() => void query.refetch()}
      />
    )
  }

  return (
    <>
      <DataTablePage
        table={table}
        columns={columns}
        isLoading={query.isLoading}
        isFetching={query.isFetching}
        emptyTitle={t('No subscription records')}
        emptyDescription={t('No subscription records')}
        skeletonKeyPrefix='effective-subscriptions-skeleton'
        applyHeaderSize
        toolbarProps={{
          customSearch: null,
          filters: [
            {
              columnId: 'plan_id',
              title: t('Plan'),
              singleSelect: true,
              options: planOptions,
            },
          ],
        }}
        mobileProps={{ enableRowSelection: true }}
        showMobileBulkActions
        bulkActions={
          <DataTableBulkActions table={table} entityName={t('Subscription')}>
            <Button
              variant='destructive'
              size='sm'
              disabled={cancellation.isPending}
              onClick={() =>
                setCancelTargets(selectedRows.map((row) => row.original))
              }
            >
              <Ban className='h-4 w-4' aria-hidden='true' />
              {t('Cancel selected')}
            </Button>
          </DataTableBulkActions>
        }
      />
      <ConfirmDialog
        open={cancelTargets !== null}
        onOpenChange={(open) => {
          if (!open && !cancellation.isPending) setCancelTargets(null)
        }}
        destructive
        title={t('Cancel selected subscriptions ({{count}})?', {
          count: cancelTargets?.length ?? 0,
        })}
        desc={t(
          'Cancelling ends these subscriptions immediately and reverts any applicable group upgrade. Historical records are kept. Continue?'
        )}
        confirmText={t('Confirm cancel')}
        isLoading={cancellation.isPending}
        disabled={!cancelTargets?.length}
        handleConfirm={() => {
          if (cancelTargets?.length && !cancellation.isPending) {
            cancellation.mutate(cancelTargets)
          }
        }}
      />
    </>
  )
}

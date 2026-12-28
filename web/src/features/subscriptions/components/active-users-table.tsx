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
import { useQuery } from '@tanstack/react-query'
import type {
  ColumnDef,
  ColumnFiltersState,
  PaginationState,
  RowSelectionState,
} from '@tanstack/react-table'
import { Ban } from 'lucide-react'
import { useCallback, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  DataTableBulkActions,
  DataTablePage,
  RowIconButton,
  useDataTable,
} from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { TableId } from '@/components/table-id'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { canManageUserTarget } from '@/lib/admin-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import {
  createServerError,
  getServerErrorMessage,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  assertSubscriptionAdminIdentity,
  cancelUserSubscriptions,
  getAdminPlans,
  getEffectiveSubscriptionUsers,
  getSubscriptionAdminIdentity,
  isSubscriptionAdminIdentityCurrent,
} from '../api'
import { formatTimestamp } from '../lib'
import type { EffectiveSubscriptionUser } from '../types'

export function ActiveUsersTable() {
  const actor = useAuthStore((state) => state.auth.user)
  const sessionID = useAuthStore((state) => state.auth.session?.sid)
  const identity = getSubscriptionAdminIdentity(actor, sessionID)
  if (!actor || !identity) {
    return null
  }
  return (
    <ActiveUsersHost
      key={identity}
      identity={identity}
      userID={actor.id}
      role={actor.role}
      sessionID={sessionID}
    />
  )
}

function ActiveUsersHost(props: {
  identity: string
  userID: number
  role: number
  sessionID?: string
}) {
  const { t } = useTranslation()
  const mounted = useRef(true)
  const submitting = useRef(false)
  const [cancelling, setCancelling] = useState(false)
  const [pagination, setPagination] = useState<PaginationState>({
    pageIndex: 0,
    pageSize: 20,
  })
  const [columnFilters, setColumnFilters] = useState<ColumnFiltersState>([])
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})
  const [cancelTargets, setCancelTargets] = useState<
    EffectiveSubscriptionUser[] | null
  >(null)
  const [cancelFailure, setCancelFailure] = useState<{
    targets: EffectiveSubscriptionUser[]
    message: string
  } | null>(null)
  const planFilter =
    (
      columnFilters.find((filter) => filter.id === 'plan_id')?.value as
        | string[]
        | undefined
    )?.[0] ?? ''
  useLayoutEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])

  const isCurrentOwner = () =>
    mounted.current && isSubscriptionAdminIdentityCurrent(props.identity)
  const assertCurrentOwner = () => {
    if (!mounted.current) {
      throw new DOMException('Aborted', 'AbortError')
    }
    assertSubscriptionAdminIdentity(props.identity)
  }
  // Partition the payload by the live viewer. No previous-data placeholders
  // cross an actor boundary; fence transports that ignore cancellation too.
  const query = useQuery({
    queryKey: [
      'admin-effective-subscriptions',
      props.userID,
      props.sessionID,
      props.role,
      pagination.pageIndex,
      pagination.pageSize,
      planFilter,
    ],
    queryFn: async ({ signal }) => {
      signal.throwIfAborted()
      assertCurrentOwner()
      const response = await getEffectiveSubscriptionUsers(
        {
          p: pagination.pageIndex + 1,
          page_size: pagination.pageSize,
          ...(planFilter ? { plan_id: Number(planFilter) } : {}),
        },
        signal
      )
      signal.throwIfAborted()
      assertCurrentOwner()
      if (!response.success || !response.data) {
        throw createServerError(response, t('Operation failed'))
      }
      return response.data
    },
    retry: false,
  })
  const plans = useQuery({
    queryKey: ['admin-subscription-plans', props.identity],
    queryFn: async ({ signal }) => {
      signal.throwIfAborted()
      assertCurrentOwner()
      const response = await getAdminPlans(signal)
      signal.throwIfAborted()
      assertCurrentOwner()
      if (!response.success || !Array.isArray(response.data)) {
        throw createServerError(response, t('Loading failed'))
      }
      return response.data
    },
    retry: false,
    meta: { errorToast: false },
  })
  const page = query.data
  // The server applies the same rule: a non-root administrator cancels only
  // strictly lower tiers, while root also covers its own row. Memoized so the
  // columns below do not rebuild on every render.
  const canCancelRow = useCallback(
    (row: EffectiveSubscriptionUser) =>
      canManageUserTarget(props.role, row.role) ||
      (row.user_id === props.userID && props.role === ROLE.SUPER_ADMIN),
    [props.role, props.userID]
  )
  const planOptions = useMemo(() => {
    const known = new Map<number, string>()
    for (const record of plans.data ?? []) {
      known.set(record.plan.id, record.plan.title || `#${record.plan.id}`)
    }
    for (const row of page?.items ?? []) {
      if (!known.has(row.plan_id)) {
        known.set(row.plan_id, row.plan_title || `#${row.plan_id}`)
      }
    }
    return [...known].map(([id, title]) => ({
      value: String(id),
      label: title,
    }))
  }, [page?.items, plans.data])

  const handleCancel = async () => {
    if (
      submitting.current ||
      !cancelTargets?.length ||
      query.isFetching ||
      !isCurrentOwner()
    ) {
      return
    }
    assertCurrentOwner()
    const targets = cancelTargets
    submitting.current = true
    setCancelling(true)
    try {
      const outcome = await cancelUserSubscriptions(
        targets.map((row) => row.subscription_id),
        assertCurrentOwner
      )
      assertCurrentOwner()
      const failedIDs = new Set(
        outcome.failed.map((failure) => failure.subscriptionId)
      )
      setCancelFailure(
        outcome.failed.length
          ? {
              targets: targets.filter((row) =>
                failedIDs.has(row.subscription_id)
              ),
              message: outcome.failed[0]?.message ?? '',
            }
          : null
      )
      if (outcome.cancelled.length) {
        setRowSelection((previous) => {
          const next = { ...previous }
          for (const id of outcome.cancelled) {
            delete next[String(id)]
          }
          return next
        })
        await query.refetch()
        assertCurrentOwner()
        toast.success(
          t('Subscriptions cancelled: {{count}}', {
            count: outcome.cancelled.length,
          })
        )
        for (const notice of outcome.notices) {
          toast.info(notice)
        }
      }
      if (outcome.failed.length) {
        const reason = outcome.failed[0]?.message
        toast.error(
          t('Subscriptions not cancelled: {{count}}', {
            count: outcome.failed.length,
          }) + (reason ? `: ${reason}` : '')
        )
      }
      setCancelTargets(null)
    } catch (error) {
      if (isCurrentOwner()) {
        handleServerError(error, t('Operation failed'))
      }
    } finally {
      if (isCurrentOwner()) {
        submitting.current = false
        setCancelling(false)
      }
    }
  }

  const columns = useMemo<ColumnDef<EffectiveSubscriptionUser>[]>(
    () => [
      {
        id: 'select',
        header: ({ table }) => (
          <Checkbox
            checked={table.getIsAllPageRowsSelected()}
            indeterminate={table.getIsSomePageRowsSelected()}
            onCheckedChange={(value) =>
              table.toggleAllPageRowsSelected(!!value)
            }
            disabled={cancelling}
            aria-label={t('Select all')}
          />
        ),
        cell: ({ row }) => (
          <Checkbox
            checked={row.getIsSelected()}
            onCheckedChange={(value) => row.toggleSelected(!!value)}
            disabled={cancelling || !canCancelRow(row.original)}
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
        size: 180,
        cell: ({ row }) => (
          <span className='text-sm whitespace-nowrap'>
            {formatTimestamp(row.original.start_time)}
          </span>
        ),
      },
      {
        accessorKey: 'end_time',
        header: t('End'),
        size: 180,
        cell: ({ row }) => (
          <span className='text-sm whitespace-nowrap'>
            {formatTimestamp(row.original.end_time)}
          </span>
        ),
      },
      {
        accessorKey: 'subscription_id',
        header: t('ID'),
        size: 80,
        cell: ({ row }) => <TableId value={row.original.subscription_id} />,
        meta: { mobileHidden: true },
      },
      {
        id: 'actions',
        header: t('Actions'),
        enableSorting: false,
        enableHiding: false,
        cell: ({ row }) => {
          const manageable = canCancelRow(row.original)
          const label = t('Cancel subscription of {{name}}', {
            name: row.original.username || `#${row.original.user_id}`,
          })
          const blocked = cancelling || !manageable
          return (
            <RowIconButton
              label={label}
              tooltip={
                !manageable
                  ? t(
                      'You can only manage subscriptions of users below your own administrator level'
                    )
                  : label
              }
              blocked={blocked}
              destructive
              icon={<Ban className='size-4' aria-hidden='true' />}
              onSelect={() => setCancelTargets([row.original])}
            />
          )
        },
      },
    ],
    [cancelling, canCancelRow, t]
  )

  const { table } = useDataTable({
    data: page?.items ?? [],
    columns,
    totalCount: page?.total ?? 0,
    getRowId: (row) => String(row.subscription_id),
    enableRowSelection: (row) => !cancelling && canCancelRow(row.original),
    rowSelection,
    onRowSelectionChange: (update) => {
      if (!submitting.current) {
        setRowSelection(update)
      }
    },
    pagination,
    onPaginationChange: (update) => {
      if (submitting.current) {
        return
      }
      setPagination(update)
      setCancelTargets(null)
      setCancelFailure(null)
      setRowSelection({})
    },
    manualPagination: true,
    manualFiltering: true,
    columnFilters,
    onColumnFiltersChange: (update) => {
      if (submitting.current) {
        return
      }
      setColumnFilters(update)
      setPagination((previous) => ({ ...previous, pageIndex: 0 }))
      setCancelTargets(null)
      setCancelFailure(null)
      setRowSelection({})
    },
    columnVisibilityStorageKey: false,
    columnSizingStorageKey: false,
    ensurePageInRange: (pageCount) => {
      if (
        !submitting.current &&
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
        mobileProps={{ enableRowSelection: !cancelling }}
        showMobileBulkActions
        afterTable={
          <>
            {plans.isError && (
              <ErrorState
                description={getServerErrorMessage(
                  plans.error,
                  t('Loading failed')
                )}
                onRetry={() => void plans.refetch()}
                className='min-h-24'
              />
            )}
            {cancelFailure && !cancelling && (
              <ErrorState
                title={t('Subscriptions not cancelled: {{count}}', {
                  count: cancelFailure.targets.length,
                })}
                description={cancelFailure.message}
                onRetry={() => {
                  if (!submitting.current && isCurrentOwner()) {
                    setCancelTargets(cancelFailure.targets)
                  }
                }}
                className='min-h-24'
              />
            )}
          </>
        }
        bulkActions={
          <DataTableBulkActions table={table} entityName={t('Subscription')}>
            <Button
              variant='destructive'
              size='sm'
              disabled={cancelling}
              onClick={() =>
                setCancelTargets(
                  table
                    .getFilteredSelectedRowModel()
                    .rows.map((row) => row.original)
                    .filter(canCancelRow)
                )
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
          if (!open && !cancelling && isCurrentOwner()) {
            setCancelTargets(null)
          }
        }}
        destructive
        title={t('Cancel selected subscriptions ({{count}})?', {
          count: cancelTargets?.length ?? 0,
        })}
        desc={t(
          'Cancelling ends these subscriptions immediately and reverts any applicable group upgrade. Historical records are kept. Continue?'
        )}
        confirmText={t('Confirm cancel')}
        isLoading={cancelling}
        disabled={!cancelTargets?.length || query.isFetching}
        handleConfirm={() => void handleCancel()}
      />
    </>
  )
}

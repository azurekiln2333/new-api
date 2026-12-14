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
import { hashKey, useQuery, useQueryClient } from '@tanstack/react-query'
import { getRouteApi } from '@tanstack/react-router'
import type { ColumnDef } from '@tanstack/react-table'
import {
  useCallback,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
} from 'react'
import { useTranslation } from 'react-i18next'

import {
  DataTablePage,
  DataTableRow,
  useDataTable,
} from '@/components/data-table'
import {
  getAdminPlans,
  getSelfSubscriptionFull,
} from '@/features/subscriptions/api'
import { useMediaQuery } from '@/hooks'
import { usePollingVisibility } from '@/hooks/use-polling-visibility'
import { useTableUrlState } from '@/hooks/use-table-url-state'
import { handleServerError } from '@/lib/handle-server-error'
import { createServerError } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  DEFAULT_LOGS_DATA,
  LOG_TYPE_ALL_VALUE,
  LOG_TYPE_ENUM,
} from '../constants'
import type { UsageLog } from '../data/schema'
import { useLogAutoRefresh } from '../hooks/use-log-auto-refresh'
import { shouldShowBillingSource } from '../lib/billing-source'
import { useColumnsByCategory } from '../lib/columns'
import { parseLogOther } from '../lib/format'
import { fetchLogsByCategory } from '../lib/utils'
import type { GetLogsResponse, LogCategory } from '../types'
import { CommonLogsFilterBar } from './common-logs-filter-bar'
import { CommonLogsHeaderActions } from './common-logs-header-actions'
import { DetailsDialog } from './dialogs/details-dialog'
import { TaskLogsFilterBar } from './task-logs-filter-bar'
import { UsageLogsMobileList } from './usage-logs-mobile-card'
import {
  useLogsViewScope,
  useUsageLogsContext,
  type LogsViewAccess,
} from './usage-logs-provider'

import '../usage-logs.css'

const route = getRouteApi('/_authenticated/usage-logs/$section')

const logTypeRowTint: Record<number, string> = {
  [LOG_TYPE_ENUM.ERROR]: 'bg-rose-50/40 dark:bg-rose-950/20',
  [LOG_TYPE_ENUM.REFUND]: 'bg-blue-50/30 dark:bg-blue-950/15',
}

// Warning tint for logs where a quota conversion saturated (admin-only marker).
// Takes precedence over the per-type tint since it flags a billing anomaly.
const quotaSaturationRowTint = 'bg-amber-50/60 dark:bg-amber-950/25'

// Child controls and portal surfaces retain their own actions. Include custom
// focusable triggers as well as native controls (stream errors use an SVG).
const LOG_ROW_INTERACTIVE_SELECTOR =
  'button, a, input, select, textarea, label, summary, [role=button], [role=link], [role=checkbox], [role=switch], [role=combobox], [role=menuitem], [role=option], [contenteditable]:not([contenteditable=false]), [tabindex]:not([tabindex="-1"]), [data-slot$="-trigger"]'

function getColumnVisibilityStorageKey(
  logCategory: LogCategory,
  viewAccess: LogsViewAccess
): string {
  return `usage-logs:${logCategory}:${viewAccess}:column-visibility`
}

function deserializeLogTypeFilter(value: unknown): unknown[] {
  let values: unknown[] = []
  if (Array.isArray(value)) {
    values = value
  } else if (value) {
    values = [value]
  }
  return values.filter((item) => String(item) !== LOG_TYPE_ALL_VALUE)
}

interface UsageLogsTableProps {
  logCategory: LogCategory
}

export function UsageLogsTable({ logCategory }: UsageLogsTableProps) {
  const { t } = useTranslation()
  const getColumnClassName = useCallback(
    () => (logCategory === 'common' ? 'py-2' : 'py-3.5'),
    [logCategory]
  )
  const {
    isAdminView: isAdmin,
    isRootView: isRoot,
    viewAccess,
    userScope,
  } = useLogsViewScope()
  const {
    autoRefresh,
    detailDialogCount,
    userInfoDialogOpen,
    affinityDialogOpen,
  } = useUsageLogsContext()
  const queryClient = useQueryClient()
  const isMobile = useMediaQuery('(max-width: 640px)')
  const reducedMotion = useMediaQuery('(prefers-reduced-motion: reduce)')
  const visibility = usePollingVisibility<HTMLDivElement>()
  const setRootRef = visibility.ref
  const searchParams = route.useSearch()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const [detailTarget, setDetailTarget] = useState<{
    id: number
    scope: string
  } | null>(null)
  const { data: showBillingSource = false } = useQuery({
    queryKey: ['usage-log-billing-source', isAdmin, userId],
    enabled: logCategory === 'common' && userId != null,
    queryFn: async () => {
      if (isAdmin) {
        const plansResult = await getAdminPlans()
        return shouldShowBillingSource({
          isAdmin,
          plans: plansResult.success ? plansResult.data : undefined,
          subscriptions: undefined,
        })
      }

      const selfResult = await getSelfSubscriptionFull()
      return shouldShowBillingSource({
        isAdmin,
        plans: undefined,
        subscriptions: selfResult.success
          ? selfResult.data?.subscriptions
          : undefined,
      })
    },
  })

  const {
    columnFilters,
    onColumnFiltersChange,
    pagination,
    onPaginationChange,
    ensurePageInRange,
  } = useTableUrlState({
    search: route.useSearch(),
    navigate: route.useNavigate(),
    pagination: { defaultPage: 1, defaultPageSize: isMobile ? 20 : 100 },
    globalFilter: { enabled: false },
    columnFilters: [
      {
        columnId: 'created_at',
        searchKey: 'type',
        type: 'array' as const,
        deserialize: deserializeLogTypeFilter,
      },
      { columnId: 'model_name', searchKey: 'model', type: 'string' as const },
      { columnId: 'token_name', searchKey: 'token', type: 'string' as const },
      { columnId: 'group', searchKey: 'group', type: 'string' as const },
      ...(isAdmin
        ? [
            {
              columnId: 'channel',
              searchKey: 'channel',
              type: 'string' as const,
            },
            {
              columnId: 'username',
              searchKey: 'username',
              type: 'string' as const,
            },
          ]
        : []),
    ],
  })

  // The URL is the applied common-log predicate used by statistics and export.
  // Table filter state follows navigation in an effect and can still describe
  // the previous search during the first render of a new URL.
  const requestColumnFilters = logCategory === 'common' ? [] : columnFilters
  const silentPoll = useRef<{ queryHash: string; error?: unknown } | null>(null)

  const logsQueryKey = [
    'logs',
    logCategory,
    viewAccess,
    userScope,
    userId,
    pagination.pageIndex + 1,
    pagination.pageSize,
    requestColumnFilters,
    searchParams,
    t,
  ] as const

  const logsQueryHash = hashKey(logsQueryKey)
  const { data, isLoading, isFetching, isPlaceholderData, refetch } = useQuery({
    queryKey: logsQueryKey,
    queryFn: async ({ signal }) => {
      try {
        const result = await fetchLogsByCategory({
          logCategory,
          isAdmin,
          userScope,
          signal,
          page: pagination.pageIndex + 1,
          pageSize: pagination.pageSize,
          searchParams,
          columnFilters: requestColumnFilters,
        })

        if (!result?.success) {
          throw createServerError(result, t('Failed to load logs'))
        }

        return result.data || DEFAULT_LOGS_DATA
      } catch (error) {
        const queryHash = hashKey(logsQueryKey)
        if (silentPoll.current?.queryHash === queryHash) {
          silentPoll.current.error = error
          const previous = queryClient.getQueryData<
            NonNullable<GetLogsResponse['data']> | typeof DEFAULT_LOGS_DATA
          >(logsQueryKey)
          if (previous) return previous
        }
        throw error
      }
    },
    placeholderData: (previousData, previousQuery) => {
      if (
        previousQuery?.queryKey[1] === logCategory &&
        previousQuery.queryKey[2] === viewAccess &&
        previousQuery.queryKey[3] === userScope &&
        previousQuery.queryKey[4] === userId
      ) {
        return previousData
      }
      return undefined
    },
  })

  const logs = data?.items || []

  // Use the existing observer and complete query key. A failed silent poll
  // returns its cached page to React Query (preventing a global error toast),
  // then reports that same failure to the hook's quiet status indicator.
  const refreshLogs = useCallback(
    async (silent = false) => {
      const attempt: { queryHash: string; error?: unknown } = {
        queryHash: logsQueryHash,
      }
      if (silent) silentPoll.current = attempt
      let result
      try {
        result = await refetch({ cancelRefetch: false })
      } finally {
        if (silent && silentPoll.current === attempt) silentPoll.current = null
      }
      if ('error' in attempt) throw attempt.error
      if (result.isError) {
        const failure = result.error ?? new Error(t('Failed to load logs'))
        if (silent) throw failure
        handleServerError(failure, t('Failed to load logs'))
        return result.data?.items?.map((log) => log.id)
      }
      return result.data?.items?.map((log) => log.id)
    },
    [logsQueryHash, refetch, t]
  )
  const pollLogs = useCallback(() => refreshLogs(true), [refreshLogs])
  const { newRowIds, failed: autoRefreshFailed } = useLogAutoRefresh({
    option: logCategory === 'common' ? autoRefresh : 'off',
    enabled: logCategory === 'common',
    visible: visibility.visible,
    firstPage: pagination.pageIndex === 0,
    dialogOpen:
      detailTarget !== null ||
      detailDialogCount > 0 ||
      userInfoDialogOpen ||
      affinityDialogOpen,
    fetching: isFetching,
    reducedMotion,
    viewKey: logsQueryHash,
    refetch: pollLogs,
    rowIds: data && !isPlaceholderData ? logs.map((log) => log.id) : null,
  })
  const columns = useColumnsByCategory(
    logCategory,
    isAdmin,
    isRoot,
    showBillingSource,
    userScope
  )
  const isLoadingData = isLoading || (isFetching && !data)

  const { table } = useDataTable({
    data: logs as Record<string, unknown>[],
    columns: columns as ColumnDef<Record<string, unknown>>[],
    columnFilters,
    columnVisibilityStorageKey: getColumnVisibilityStorageKey(
      logCategory,
      viewAccess
    ),
    pagination,
    enableRowSelection: false,
    getRowId: (row, index) =>
      logCategory === 'common' ? String(row.id) : String(index),
    onPaginationChange,
    onColumnFiltersChange,
    manualPagination: true,
    manualFiltering: true,
    totalCount: data?.total || 0,
    ensurePageInRange,
  })

  const isCommon = logCategory === 'common'
  const detailScope = JSON.stringify([
    logCategory,
    viewAccess,
    userScope,
    userId,
  ])
  // Never retain a previous viewer's or page's record in the row-opened dialog.
  const detailLog =
    isCommon && detailTarget?.scope === detailScope
      ? (logs as UsageLog[]).find((log) => log.id === detailTarget.id)
      : undefined
  if (detailTarget && !detailLog) setDetailTarget(null)

  function openLogRowDetails(event: MouseEvent<HTMLDivElement>): void {
    if (
      !isCommon ||
      event.defaultPrevented ||
      event.button !== 0 ||
      event.altKey ||
      event.ctrlKey ||
      event.metaKey ||
      event.shiftKey ||
      window.getSelection()?.toString()
    ) {
      return
    }
    const target = event.target
    if (!(target instanceof Element) || !event.currentTarget.contains(target)) {
      return
    }
    const row = target.closest<HTMLElement>('[data-usage-log-id]')
    if (!row || !event.currentTarget.contains(row)) return
    const control = target.closest(LOG_ROW_INTERACTIVE_SELECTOR)
    if (control && control !== row && row.contains(control)) return
    const log = (logs as UsageLog[]).find(
      (entry) => entry.id === Number(row.dataset.usageLogId)
    )
    if (!log) return
    row.focus({ preventScroll: true })
    setDetailTarget({ id: log.id, scope: detailScope })
  }

  function handleLogRowKeyDown(event: KeyboardEvent<HTMLDivElement>): void {
    if (
      !isCommon ||
      event.key !== 'Enter' ||
      event.defaultPrevented ||
      event.repeat ||
      event.nativeEvent.isComposing ||
      event.altKey ||
      event.ctrlKey ||
      event.metaKey ||
      event.shiftKey
    ) {
      return
    }
    const target = event.target
    if (
      !(target instanceof HTMLElement) ||
      !target.matches('[data-usage-log-id]') ||
      !event.currentTarget.contains(target)
    ) {
      return
    }
    const log = (logs as UsageLog[]).find(
      (entry) => entry.id === Number(target.dataset.usageLogId)
    )
    if (!log) return
    event.preventDefault()
    setDetailTarget({ id: log.id, scope: detailScope })
  }

  return (
    <>
      <div
        ref={setRootRef}
        className='h-full min-h-0'
        onClick={openLogRowDetails}
        onKeyDown={handleLogRowKeyDown}
      >
        <DataTablePage
          table={table}
          compactPagination={isMobile && isCommon}
          columns={columns as ColumnDef<Record<string, unknown>>[]}
          isLoading={isLoadingData}
          isFetching={isFetching}
          emptyTitle={t('No Logs Found')}
          emptyDescription={t(
            'No usage logs available. Logs will appear here once API calls are made.'
          )}
          skeletonKeyPrefix='usage-log-skeleton'
          applyHeaderSize
          tableClassName={cn(
            '[&_[data-slot=table]]:text-[13px] [&_[data-slot=table]_td]:text-[13px] [&_[data-slot=table]_td_*]:text-[13px] [&_[data-slot=table]_th]:text-[13px] [&_[data-slot=table]_th_*]:text-[13px]'
          )}
          mobile={
            <UsageLogsMobileList
              table={table}
              isLoading={isLoadingData}
              logCategory={logCategory}
              newRowIds={newRowIds}
            />
          }
          toolbar={
            isCommon ? (
              <CommonLogsFilterBar
                table={table}
                refreshActions={
                  <CommonLogsHeaderActions
                    refreshOnly
                    refreshing={isFetching}
                    failed={autoRefreshFailed}
                    onRefresh={() => {
                      void refreshLogs().catch((error: unknown) =>
                        handleServerError(error, t('Failed to load logs'))
                      )
                    }}
                  />
                }
              />
            ) : (
              <TaskLogsFilterBar table={table} logCategory={logCategory} />
            )
          }
          renderRow={(row) => {
            const logId = isCommon ? (row.original.id as number) : undefined
            const logType = (row.original as Record<string, unknown>).type as
              | number
              | undefined
            let tintClass =
              isCommon && logType != null ? (logTypeRowTint[logType] ?? '') : ''
            if (isCommon && isAdmin) {
              const other = parseLogOther(
                ((row.original as Record<string, unknown>).other as string) ??
                  ''
              )
              if (other?.admin_info?.quota_saturation) {
                tintClass = quotaSaturationRowTint
              }
            }

            return (
              <DataTableRow
                key={row.id}
                row={row}
                className={cn(
                  'transition-colors',
                  isCommon &&
                    'focus-visible:ring-ring cursor-pointer focus-visible:ring-2 focus-visible:ring-inset focus-visible:outline-none',
                  tintClass,
                  logId != null &&
                    newRowIds.has(logId) &&
                    'usage-log-row-arrive'
                )}
                data-usage-log-id={logId}
                tabIndex={isCommon ? 0 : undefined}
                aria-label={
                  isCommon ? `${t('Log Details')} #${logId}` : undefined
                }
                aria-haspopup={isCommon ? 'dialog' : undefined}
                title={isCommon ? t('Click to view full details') : undefined}
                getColumnClassName={getColumnClassName}
                cellRenderColumns={table.options.columns}
              />
            )
          }}
        />
      </div>
      {detailLog && (
        <DetailsDialog
          log={detailLog}
          userScope={userScope}
          isAdmin={isAdmin}
          isRoot={isRoot}
          open
          onOpenChange={(open) => {
            if (!open) setDetailTarget(null)
          }}
        />
      )}
    </>
  )
}

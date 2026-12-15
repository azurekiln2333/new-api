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
import { getRouteApi } from '@tanstack/react-router'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DISABLED_ROW_DESKTOP,
  DISABLED_ROW_MOBILE,
  DataTablePage,
  DataTableRow,
  useDataTable,
} from '@/components/data-table'
import { getAdminPlans } from '@/features/subscriptions/api'
import { useMediaQuery } from '@/hooks'
import { useRowDetails } from '@/hooks/use-row-details'
import { useTableUrlState } from '@/hooks/use-table-url-state'
import {
  requireServerSuccess,
  createServerError,
} from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { getRedemptions, searchRedemptions } from '../api'
import {
  ERROR_MESSAGES,
  REDEMPTION_STATUS,
  getRedemptionStatusOptions,
} from '../constants'
import { isRedemptionExpired } from '../lib'
import type { GetRedemptionsParams, Redemption } from '../types'
import { DataTableBulkActions } from './data-table-bulk-actions'
import { useRedemptionsColumns } from './redemptions-columns'
import { RedemptionsDetailsDialog } from './redemptions-details-dialog'
import { RedemptionsMobileList } from './redemptions-mobile-list'
import { useRedemptions } from './redemptions-provider'

const route = getRouteApi('/_authenticated/redemption-codes/')

function isDisabledRedemptionRow(redemption: Redemption) {
  return (
    redemption.status !== REDEMPTION_STATUS.ENABLED ||
    isRedemptionExpired(redemption.expired_time, redemption.status)
  )
}

export function RedemptionsTable() {
  const { t } = useTranslation()
  const columns = useRedemptionsColumns()
  const actor = useAuthStore((state) => state.auth.user)
  const { data: plans = [] } = useQuery({
    queryKey: ['redemption-filter-plans', actor?.id, actor?.role],
    queryFn: async () => requireServerSuccess(await getAdminPlans()).data ?? [],
    enabled: (actor?.role ?? 0) >= 10,
  })
  const { refreshTrigger } = useRedemptions()
  const isMobile = useMediaQuery('(max-width: 640px)')

  const {
    globalFilter,
    onGlobalFilterChange,
    columnFilters,
    onColumnFiltersChange,
    pagination,
    onPaginationChange,
    ensurePageInRange,
  } = useTableUrlState({
    search: route.useSearch(),
    navigate: route.useNavigate(),
    pagination: { defaultPage: 1, defaultPageSize: isMobile ? 10 : 20 },
    globalFilter: { enabled: true, key: 'filter' },
    columnFilters: [
      { columnId: 'status', searchKey: 'status', type: 'array' },
      { columnId: 'kind', searchKey: 'kind', type: 'array' },
      {
        columnId: 'subscription_plan_id',
        searchKey: 'subscription_plan_id',
        type: 'array',
      },
    ],
  })
  const statusFilter =
    (columnFilters.find((filter) => filter.id === 'status')?.value as
      | string[]
      | undefined) ?? []
  const statusFilterValue = statusFilter[0] ?? ''
  const kind = (
    columnFilters.find((filter) => filter.id === 'kind')?.value as
      | string[]
      | undefined
  )?.[0]
  const planId = (
    columnFilters.find((filter) => filter.id === 'subscription_plan_id')
      ?.value as string[] | undefined
  )?.[0]
  const kindFilter =
    kind === 'quota' || kind === 'subscription' ? kind : undefined
  const planFilter = planId ? Number(planId) : undefined
  const planOptions = useMemo(
    () =>
      plans.map((entry) => ({
        value: String(entry.plan.id),
        label: entry.plan.title,
      })),
    [plans]
  )

  // Fetch data with React Query
  const { data, isLoading, isFetching } = useQuery({
    queryKey: [
      'redemptions',
      pagination.pageIndex + 1,
      pagination.pageSize,
      globalFilter,
      statusFilterValue,
      kindFilter,
      planFilter,
      refreshTrigger,
    ],
    queryFn: async () => {
      const hasFilter = globalFilter?.trim()
      const hasStatusFilter = statusFilterValue !== ''
      const params: GetRedemptionsParams = {
        p: pagination.pageIndex + 1,
        page_size: pagination.pageSize,
        kind: kindFilter,
        subscription_plan_id: planFilter,
      }

      const result =
        hasFilter || hasStatusFilter
          ? await searchRedemptions({
              ...params,
              keyword: globalFilter,
              status: statusFilterValue,
            })
          : await getRedemptions(params)

      if (!result.success) {
        throw createServerError(
          result,
          t(
            hasFilter || hasStatusFilter
              ? ERROR_MESSAGES.SEARCH_FAILED
              : ERROR_MESSAGES.LOAD_FAILED
          )
        )
      }

      return {
        items: result.data?.items || [],
        total: result.data?.total || 0,
      }
    },
    placeholderData: (previousData) => previousData,
  })

  const redemptions = data?.items || []
  const details = useRowDetails(
    redemptions,
    JSON.stringify([
      pagination,
      globalFilter,
      statusFilterValue,
      kindFilter,
      planFilter,
    ])
  )

  const { table } = useDataTable({
    data: redemptions,
    columns,
    enableRowSelection: true,
    getRowId: (row) => String(row.id),
    columnFilters,
    globalFilter,
    pagination,
    globalFilterFn: (row, _columnId, filterValue) => {
      const name = String(row.getValue('name')).toLowerCase()
      const id = String(row.getValue('id'))
      const searchValue = String(filterValue).toLowerCase()

      return name.includes(searchValue) || id.includes(searchValue)
    },
    onPaginationChange,
    onGlobalFilterChange,
    onColumnFiltersChange,
    manualPagination: true,
    manualFiltering: true,
    totalCount: data?.total || 0,
    ensurePageInRange,
  })

  const redemptionStatusOptions = useMemo(
    () => getRedemptionStatusOptions(t),
    [t]
  )

  return (
    <>
      <div
        className='h-full min-h-0'
        onClick={details.onClick}
        onKeyDown={details.onKeyDown}
      >
        <DataTablePage
          table={table}
          columns={columns}
          isLoading={isLoading}
          isFetching={isFetching}
          emptyTitle={t('No Redemption Codes Found')}
          emptyDescription={t(
            'No redemption codes available. Create your first redemption code to get started.'
          )}
          skeletonKeyPrefix='redemptions-skeleton'
          applyHeaderSize
          toolbarProps={{
            searchPlaceholder: t('Filter by name or ID...'),
            searchDebounceMs: 500,
            filters: [
              {
                columnId: 'status',
                title: t('Status'),
                options: redemptionStatusOptions,
                singleSelect: true,
              },
              {
                columnId: 'kind',
                title: t('Type'),
                options: [
                  { value: 'quota', label: t('Quota') },
                  { value: 'subscription', label: t('Subscription') },
                ],
                singleSelect: true,
              },
              {
                columnId: 'subscription_plan_id',
                title: t('Subscription plan'),
                options: planOptions,
                singleSelect: true,
              },
            ],
          }}
          mobile={
            <RedemptionsMobileList
              table={table}
              isLoading={isLoading}
              getRowProps={(row) =>
                details.getRowProps(
                  row.original,
                  `${t('Details')} #${row.original.id}: ${row.original.name}`
                )
              }
            />
          }
          renderRow={(row, helpers) => (
            <DataTableRow
              key={row.id}
              row={row}
              {...details.getRowProps(
                row.original,
                `${t('Details')} #${row.original.id}: ${row.original.name}`
              )}
              className={cn(
                'focus-visible:ring-ring cursor-pointer focus-visible:ring-2 focus-visible:ring-inset focus-visible:outline-none',
                isDisabledRedemptionRow(row.original) && DISABLED_ROW_DESKTOP
              )}
              getColumnClassName={(columnId) =>
                helpers.getCellClassName(columnId)
              }
              cellRenderColumns={table.options.columns}
            />
          )}
          getRowClassName={(row, { isMobile }) => {
            if (!isDisabledRedemptionRow(row.original)) return undefined
            return isMobile ? DISABLED_ROW_MOBILE : DISABLED_ROW_DESKTOP
          }}
          bulkActions={<DataTableBulkActions table={table} />}
        />
      </div>
      {details.detail && (
        <RedemptionsDetailsDialog
          redemption={details.detail}
          onClose={details.close}
        />
      )}
    </>
  )
}

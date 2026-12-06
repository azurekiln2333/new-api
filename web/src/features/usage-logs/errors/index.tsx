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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { DataTablePage, useDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { hasPermission } from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  getErrorMonitorGroups,
  type ErrorMonitorFilters,
  type ErrorMonitorGroup,
} from './api'
import { useErrorMonitorColumns } from './components/error-monitor-columns'
import { ErrorMonitorDetailsDialog } from './components/error-monitor-details-dialog'
import { ErrorMonitorExportDialog } from './components/error-monitor-export-dialog'
import { ErrorMonitorFilterBar } from './components/error-monitor-filter-bar'

const EMPTY_GROUPS: ErrorMonitorGroup[] = []
// Only the initial load and reset open on the last 24 hours, and the filter bar
// shows the same bounds the first read sends. Search keeps its original
// contract, so an emptied range still falls back to the previous seven days.
const DEFAULT_WINDOW_SECONDS = 24 * 60 * 60

function defaultWindow(): Pick<
  ErrorMonitorFilters,
  'start_timestamp' | 'end_timestamp'
> {
  const now = Math.floor(Date.now() / 1000)
  return { start_timestamp: now - DEFAULT_WINDOW_SECONDS, end_timestamp: now }
}

export function ErrorMonitor() {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const sid = useAuthStore((state) => state.auth.session?.sid)
  const canRead = hasPermission(user, 'log', 'read')
  const authorized = !!user && !!sid && user.role >= ROLE.ADMIN && canRead
  const identity = JSON.stringify([user?.id, sid, user?.role, canRead])

  return (
    <SectionPageLayout fixedContent>
      <SectionPageLayout.Title>{t('Error Monitor')}</SectionPageLayout.Title>
      <SectionPageLayout.Content>
        {authorized ? (
          <ErrorMonitorViewer
            key={identity}
            identity={identity}
            isRoot={user.role === ROLE.SUPER_ADMIN}
          />
        ) : (
          <ErrorState
            title={t('You do not have permission to view error monitoring')}
          />
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

function ErrorMonitorViewer(props: { identity: string; isRoot: boolean }) {
  const { t } = useTranslation()
  const [filters, setFilters] = useState<ErrorMonitorFilters>(() => ({
    page: 1,
    page_size: 20,
    ...defaultWindow(),
  }))
  const [draft, setDraft] = useState(filters)
  const [selected, setSelected] = useState<ErrorMonitorGroup | null>(null)
  const [invalid, setInvalid] = useState(false)
  const query = useQuery({
    queryKey: ['request-error-monitor', props.identity, 'groups', filters],
    queryFn: ({ signal }) => getErrorMonitorGroups(filters, signal),
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const columns = useErrorMonitorColumns(setSelected)
  const { table } = useDataTable({
    columns,
    data: query.isError ? EMPTY_GROUPS : (query.data?.items ?? EMPTY_GROUPS),
    getRowId: (group) => group.fingerprint,
    totalCount: query.isError ? 0 : (query.data?.total ?? 0),
    pagination: { pageIndex: filters.page - 1, pageSize: filters.page_size },
    onPaginationChange: (updater) => {
      if (query.isFetching || query.isError) return
      setSelected(null)
      setFilters((previous) => {
        const current = {
          pageIndex: previous.page - 1,
          pageSize: previous.page_size,
        }
        const next = typeof updater === 'function' ? updater(current) : updater
        return {
          ...previous,
          page: next.pageSize === previous.page_size ? next.pageIndex + 1 : 1,
          page_size: next.pageSize,
        }
      })
    },
    enableRowSelection: false,
    enableSorting: false,
    manualFiltering: true,
    manualPagination: true,
  })

  const search = () => {
    const now = Math.floor(Date.now() / 1000)
    const start = draft.start_timestamp ?? now - 7 * 24 * 60 * 60
    const end = draft.end_timestamp ?? now
    const valid =
      Number.isInteger(start) &&
      start > 0 &&
      start >= now - 7 * 24 * 60 * 60 &&
      Number.isInteger(end) &&
      end <= now &&
      end >= start &&
      (draft.status_code === undefined ||
        (Number.isInteger(draft.status_code) &&
          draft.status_code >= 100 &&
          draft.status_code <= 599)) &&
      (draft.channel_id === undefined ||
        (Number.isInteger(draft.channel_id) &&
          draft.channel_id > 0 &&
          draft.channel_id <= 2147483647))
    setInvalid(!valid)
    if (!valid) return
    setSelected(null)
    const next = { ...draft, page: 1, page_size: filters.page_size }
    if (JSON.stringify(next) === JSON.stringify(filters)) void query.refetch()
    else setFilters(next)
  }

  return (
    <div
      role='region'
      aria-label={t('Error Monitor')}
      aria-busy={query.isFetching}
      className='flex h-full min-h-0 flex-col gap-3'
    >
      <DataTablePage
        table={table}
        columns={columns}
        isLoading={query.isPending}
        isFetching={query.isFetching}
        emptyTitle={
          query.isError
            ? t('Failed to load error monitoring')
            : t('No request errors in this window')
        }
        paginationInFooter
        className='h-auto min-h-0 flex-1'
        toolbar={
          <div className='space-y-3'>
            <ErrorMonitorFilterBar
              table={table}
              filters={draft}
              onChange={(patch) => {
                setDraft((previous) => ({ ...previous, ...patch }))
                setInvalid(false)
              }}
              isFetching={query.isFetching}
              exportAction={
                // The searched filters describe the rows on screen; the unsaved
                // draft and a rejected read have nothing to export.
                query.isError ? undefined : (
                  <ErrorMonitorExportDialog
                    filters={filters}
                    onLoad={(windowFilters, signal) =>
                      getErrorMonitorGroups(windowFilters, signal)
                    }
                  />
                )
              }
              onSearch={search}
              onReset={() => {
                const next = {
                  page: 1,
                  page_size: filters.page_size,
                  ...defaultWindow(),
                }
                setDraft(next)
                setFilters(next)
                setSelected(null)
                setInvalid(false)
              }}
            />
            {invalid && (
              <Alert variant='destructive'>
                <AlertDescription>
                  {t(
                    'Choose a time range within the last seven days ending no later than now, a valid HTTP status, and a positive channel ID.'
                  )}
                </AlertDescription>
              </Alert>
            )}
            {query.isError && (
              <ErrorState
                title={t('Failed to load error monitoring')}
                onRetry={() => void query.refetch()}
              />
            )}
          </div>
        }
      />
      {selected && !query.isError && (
        <ErrorMonitorDetailsDialog
          key={`${selected.fingerprint}:${JSON.stringify(filters)}`}
          identity={props.identity}
          isRoot={props.isRoot}
          group={selected}
          filters={filters}
          onClose={() => setSelected(null)}
        />
      )}
    </div>
  )
}

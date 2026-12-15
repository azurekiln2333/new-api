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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, Loader2 } from 'lucide-react'
import { useCallback, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DataTablePage, useDataTable } from '@/components/data-table'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'

import { exportAudit, getAuditList } from '../api'
import { buildAuditParams, isValidAuditRange } from '../lib/filters'
import type { AuditQueryState } from '../lib/filters'
import { AuditDetailDialog } from './audit-detail-dialog'
import { useAuditColumns } from './audit-log-columns'
import { AuditLogFilters } from './audit-log-filters'

const EMPTY_ROWS: never[] = []

/**
 * The audit log tab: a server-filtered, server-paginated table plus an
 * on-demand detail dialog and a proof-gated export of the current filter.
 */
export function AuditLogTab(
  props: {
    onOpenDetail?: (eventId: string) => void
    onOpenSession?: (sessionId: string) => void
  } = {}
) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [draft, setDraft] = useState<AuditQueryState>({ range: 'all' })
  const [applied, setApplied] = useState<AuditQueryState>({ range: 'all' })
  const [pagination, setPagination] = useState({ p: 1, page_size: 20 })
  const [detailId, setDetailId] = useState<string | null>(null)
  const [exporting, setExporting] = useState(false)
  const verification = useSecureVerification()
  const invalidRange = !isValidAuditRange(draft)

  const params = useMemo(
    () => buildAuditParams(applied, pagination),
    [applied, pagination]
  )
  const query = useQuery({
    queryKey: ['security-audit-logs', params],
    queryFn: ({ signal }) => getAuditList(params, signal),
    enabled: isValidAuditRange(applied),
    retry: false,
    placeholderData: (previous) => previous,
  })

  const onOpenDetail = props.onOpenDetail
  const openDetail = useCallback(
    (eventId: string) => {
      if (onOpenDetail) onOpenDetail(eventId)
      else setDetailId(eventId)
    },
    [onOpenDetail]
  )
  const columns = useAuditColumns(openDetail)
  const rows = query.data?.items ?? EMPTY_ROWS
  const { table } = useDataTable({
    columns,
    data: rows,
    getRowId: (row) => row.event_id,
    totalCount: query.isError ? 0 : (query.data?.total ?? 0),
    pagination: { pageIndex: pagination.p - 1, pageSize: pagination.page_size },
    onPaginationChange: (updater) => {
      if (query.isFetching) return
      setPagination((previous) => {
        const current = {
          pageIndex: previous.p - 1,
          pageSize: previous.page_size,
        }
        const next = typeof updater === 'function' ? updater(current) : updater
        return {
          p: next.pageSize === previous.page_size ? next.pageIndex + 1 : 1,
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
    setPagination((previous) => ({ ...previous, p: 1 }))
    setApplied(draft)
  }
  const reset = () => {
    setDraft({ range: 'all' })
    setApplied({ range: 'all' })
    setPagination((previous) => ({ ...previous, p: 1 }))
  }

  const runExport = async (format: 'csv' | 'json') => {
    setExporting(true)
    try {
      const proof = await verification.requestVerification({
        scope: 'audit.export',
        title: t('Export audit records'),
        description: t('Confirm your identity before exporting audit records.'),
      })
      if (!proof) return
      const filename = await exportAudit(
        format,
        buildAuditParams(applied, { ...pagination, p: 1 }) as unknown as Record<
          string,
          unknown
        >,
        proof.proof_token
      )
      toast.success(t('Audit records exported'), { description: filename })
      void queryClient.invalidateQueries({ queryKey: ['security-audit-logs'] })
    } catch (error) {
      toast.error(error instanceof Error ? error.message : t('Export failed'))
    } finally {
      setExporting(false)
    }
  }

  return (
    <div className='flex h-full min-h-0 flex-col gap-2'>
      <AuditLogFilters
        draft={draft}
        onChange={(patch) =>
          setDraft((previous) => ({ ...previous, ...patch }))
        }
        onSearch={search}
        onReset={reset}
        searching={query.isFetching}
        invalidRange={invalidRange}
      />
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <p className='text-muted-foreground text-xs'>
          {query.data
            ? t('{{count}} matching records', { count: query.data.total })
            : null}
        </p>
        <DropdownMenu>
          <DropdownMenuTrigger
            render={
              <Button
                type='button'
                variant='outline'
                size='sm'
                disabled={exporting || invalidRange || query.isPending}
                className='gap-1'
              />
            }
          >
            {exporting ? (
              <Loader2 className='size-3.5 animate-spin' />
            ) : (
              <Download className='size-3.5' />
            )}
            {t('Export')}
          </DropdownMenuTrigger>
          <DropdownMenuContent align='end'>
            <DropdownMenuItem onClick={() => void runExport('csv')}>
              {t('CSV')}
            </DropdownMenuItem>
            <DropdownMenuItem onClick={() => void runExport('json')}>
              {t('JSON lines')}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
      {query.isError && (
        <Alert variant='destructive'>
          <AlertDescription className='flex items-center justify-between gap-2'>
            <span>{t('Failed to load audit records')}</span>
            <Button
              size='sm'
              variant='outline'
              onClick={() => void query.refetch()}
            >
              {t('Retry')}
            </Button>
          </AlertDescription>
        </Alert>
      )}
      <DataTablePage
        table={table}
        columns={columns}
        isLoading={query.isPending}
        isFetching={query.isFetching}
        emptyTitle={
          query.isError
            ? t('Failed to load audit records')
            : t('No audit records')
        }
        className='h-auto min-h-0 flex-1'
        applyHeaderSize
        getColumnClassName={() => 'py-2'}
        tableClassName='[&_[data-slot=table]]:text-[13px] [&_[data-slot=table]_td]:text-[13px] [&_[data-slot=table]_td_*]:text-[13px] [&_[data-slot=table]_th]:text-[13px] [&_[data-slot=table]_th_*]:text-[13px]'
      />
      <AuditDetailDialog
        eventId={detailId}
        onOpenSession={props.onOpenSession}
        onOpenChange={(open) => {
          if (!open) setDetailId(null)
        }}
      />
      {verification.isActive && (
        <SecureVerificationDialog {...verification.dialogProps} />
      )}
    </div>
  )
}

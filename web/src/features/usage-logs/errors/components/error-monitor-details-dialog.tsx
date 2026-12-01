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
import type { ColumnDef } from '@tanstack/react-table'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { DataTablePage, useDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import dayjs from '@/lib/dayjs'
import { formatNumber } from '@/lib/format'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'

import { getAllLogs } from '../../api'
import { DetailsDialog } from '../../components/dialogs/details-dialog'
import {
  DetailRow,
  DetailSection,
} from '../../components/dialogs/log-detail-layout'
import { usageLogSchema, type UsageLog } from '../../data/schema'
import {
  getErrorMonitorSamples,
  type ErrorMonitorFilters,
  type ErrorMonitorGroup,
  type ErrorMonitorMetadata,
  type ErrorMonitorSample,
} from '../api'
import { useErrorMonitorLabels } from './error-monitor-columns'

const EMPTY_SAMPLES: ErrorMonitorSample[] = []
const EMPTY_LOGS: UsageLog[] = []
// model.LogTypeError; this search never substitutes a monitor sample for a log.
const ERROR_LOG_TYPE = 5

export function ErrorMonitorCoverage(props: {
  metadata: ErrorMonitorMetadata
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const metadata = props.metadata
  return (
    <Alert>
      <AlertDescription className='space-y-1 text-xs'>
        <p>
          {t(
            'These are retained operational error occurrences, not billing totals or a complete request history.'
          )}
        </p>
        {!metadata.capture_enabled && (
          <p>
            {t(
              'Error capture is disabled. Previously retained occurrences may still be shown.'
            )}
          </p>
        )}
        {metadata.incomplete && (
          <p>{t('Error-monitor coverage is incomplete.')}</p>
        )}
        {!metadata.capture_continuity_verified && (
          <p>{t('Continuous capture has not been verified.')}</p>
        )}
        {metadata.window_truncated && (
          <p>{t('The rolling window was truncated by capacity limits.')}</p>
        )}
        <p>
          {t(
            'Retention: {{seconds}} seconds · Capacity: {{capacity}} occurrences',
            {
              seconds: formatNumber(metadata.retention_seconds, locale),
              capacity: formatNumber(metadata.capacity, locale),
            }
          )}
        </p>
        <p>
          {t('Discarded occurrences: {{total}}', {
            total: formatNumber(metadata.discarded_total, locale),
          })}
          {metadata.discarded_total_saturated &&
            ` · ${t('Counter limit reached')}`}
        </p>
        <p>
          {t('Observed at')}:{' '}
          {dayjs.unix(metadata.observed_at).format('YYYY-MM-DD HH:mm:ss')}
        </p>
        {metadata.coverage_started_at > 0 && (
          <p>
            {t('Coverage started at')}:{' '}
            {dayjs
              .unix(metadata.coverage_started_at)
              .format('YYYY-MM-DD HH:mm:ss')}
          </p>
        )}
        {metadata.truncated_until > 0 && (
          <p>
            {t('Capacity truncation affects the window until')}:{' '}
            {dayjs.unix(metadata.truncated_until).format('YYYY-MM-DD HH:mm:ss')}
          </p>
        )}
      </AlertDescription>
    </Alert>
  )
}

export function ErrorMonitorDetailsDialog(props: {
  identity: string
  isRoot: boolean
  group: ErrorMonitorGroup
  filters: ErrorMonitorFilters
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const labels = useErrorMonitorLabels()
  const [page, setPage] = useState(1)
  const [selected, setSelected] = useState<ErrorMonitorSample | null>(null)
  const filters = { ...props.filters, page, page_size: 20 }
  const query = useQuery({
    queryKey: [
      'request-error-monitor',
      props.identity,
      'samples',
      props.group.fingerprint,
      filters,
    ],
    queryFn: ({ signal }) =>
      getErrorMonitorSamples(props.group.fingerprint, filters, signal),
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const columns = useMemo<ColumnDef<ErrorMonitorSample>[]>(
    () => [
      {
        accessorKey: 'occurred_at',
        header: t('Time'),
        cell: ({ row }) =>
          dayjs.unix(row.original.occurred_at).format('YYYY-MM-DD HH:mm:ss'),
        meta: { label: t('Time'), mobileTitle: true },
      },
      {
        accessorKey: 'request_id',
        header: t('Request ID'),
        meta: { label: t('Request ID') },
      },
      {
        accessorKey: 'channel_id',
        header: t('Channel ID'),
        cell: ({ row }) =>
          row.original.channel_id > 0 ? `#${row.original.channel_id}` : '—',
        meta: { label: t('Channel ID') },
      },
      {
        accessorKey: 'model_name',
        header: t('Model name'),
        cell: ({ row }) => row.original.model_name || '—',
        meta: { label: t('Model name') },
      },
      {
        accessorKey: 'phase',
        header: t('Phase'),
        cell: ({ row }) =>
          labels.phases.get(row.original.phase) ?? labels.unknown,
        meta: { label: t('Phase') },
      },
      {
        accessorKey: 'retry_index',
        header: t('Retry index'),
        cell: ({ row }) => formatNumber(row.original.retry_index, locale),
        meta: { label: t('Retry index') },
      },
      {
        accessorKey: 'attempt_sequence',
        header: t('Attempt sequence'),
        cell: ({ row }) => formatNumber(row.original.attempt_sequence, locale),
        meta: { label: t('Attempt sequence') },
      },
      {
        id: 'retained',
        header: t('Matching retained logs'),
        enableHiding: false,
        cell: ({ row }) => {
          const available =
            !!row.original.request_id &&
            !/^mon-[a-f0-9]{32}$/.test(row.original.request_id)
          return available ? (
            <Button
              variant='outline'
              size='sm'
              onClick={() => setSelected(row.original)}
            >
              {t('Find retained logs')}
            </Button>
          ) : (
            <span className='text-muted-foreground text-xs'>
              {t('No retained-log correlation is available')}
            </span>
          )
        },
        meta: { label: t('Matching retained logs') },
      },
    ],
    [labels, locale, t]
  )
  const { table } = useDataTable({
    columns,
    data: query.isError ? EMPTY_SAMPLES : (query.data?.items ?? EMPTY_SAMPLES),
    getRowId: (sample, index) =>
      `${index}:${sample.request_id}:${sample.attempt_sequence}`,
    totalCount: query.isError ? 0 : (query.data?.total ?? 0),
    pagination: { pageIndex: page - 1, pageSize: 20 },
    onPaginationChange: (updater) => {
      if (query.isFetching || query.isError) return
      const current = { pageIndex: page - 1, pageSize: 20 }
      const next = typeof updater === 'function' ? updater(current) : updater
      setSelected(null)
      setPage(next.pageIndex + 1)
    },
    enableRowSelection: false,
    enableSorting: false,
    manualFiltering: true,
    manualPagination: true,
  })
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={t('Error evidence')}
      description={t('Safe samples from the selected error group and filters')}
      contentClassName='sm:max-w-5xl max-sm:w-[calc(100vw-1.5rem)]'
      contentHeight='min(75dvh, 48rem)'
      bodyClassName='space-y-4'
    >
      <DetailSection label={t('Error group')}>
        <DetailRow
          label={t('Category')}
          value={labels.categories.get(props.group.category) ?? labels.unknown}
        />
        <DetailRow
          label={t('HTTP status')}
          value={props.group.status_code || '—'}
        />
        <DetailRow
          label={t('Error code')}
          value={props.group.code || '—'}
          mono
        />
        <DetailRow label={t('Protocol')} value={props.group.protocol} />
        <DetailRow
          label={t('Phase')}
          value={labels.phases.get(props.group.phase) ?? labels.unknown}
        />
        <DetailRow
          label={t('Fingerprint')}
          value={props.group.fingerprint}
          mono
        />
      </DetailSection>
      {query.isError ? (
        <ErrorState
          title={t('Failed to load error evidence')}
          onRetry={() => void query.refetch()}
        />
      ) : (
        <>
          {query.data && <ErrorMonitorCoverage metadata={query.data} />}
          <DataTablePage
            table={table}
            columns={columns}
            isLoading={query.isPending}
            isFetching={query.isFetching}
            emptyTitle={t('No retained evidence in this window')}
            toolbarProps={null}
            paginationInFooter={false}
            compactPagination
            fixedHeight={false}
          />
          {selected && (
            <RetainedLogMatches
              key={JSON.stringify(selected)}
              identity={props.identity}
              sample={selected}
              isRoot={props.isRoot}
            />
          )}
        </>
      )}
    </Dialog>
  )
}

function RetainedLogMatches(props: {
  identity: string
  sample: ErrorMonitorSample
  isRoot: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [page, setPage] = useState(1)
  const [selectedLogId, setSelectedLogId] = useState<number | null>(null)
  const query = useQuery({
    queryKey: [
      'request-error-monitor',
      props.identity,
      'retained-logs',
      props.sample.request_id,
      props.sample.channel_id,
      page,
    ],
    queryFn: async ({ signal }) => {
      const response = requireServerSuccess(
        await getAllLogs(
          {
            request_id: props.sample.request_id,
            ...(props.sample.channel_id > 0
              ? { channel: props.sample.channel_id }
              : {}),
            type: ERROR_LOG_TYPE,
            match_mode: 'exact',
            p: page,
            page_size: 20,
          },
          signal
        )
      )
      if (
        response.success !== true ||
        !response.data ||
        !Number.isSafeInteger(response.data.total) ||
        response.data.total < 0
      ) {
        throw createServerError(response)
      }
      const candidates = z.array(usageLogSchema).parse(response.data.items)
      return {
        total: response.data.total,
        items: candidates.filter(
          (log) =>
            log.id > 0 &&
            log.request_id === props.sample.request_id &&
            log.channel === props.sample.channel_id &&
            log.type === ERROR_LOG_TYPE
        ),
      }
    },
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const columns = useMemo<ColumnDef<UsageLog>[]>(
    () => [
      {
        accessorKey: 'id',
        header: t('Log ID'),
        meta: { label: t('Log ID'), mobileTitle: true },
      },
      {
        accessorKey: 'created_at',
        header: t('Time'),
        cell: ({ row }) =>
          dayjs.unix(row.original.created_at).format('YYYY-MM-DD HH:mm:ss'),
        meta: { label: t('Time') },
      },
      {
        accessorKey: 'request_id',
        header: t('Request ID'),
        meta: { label: t('Request ID') },
      },
      {
        accessorKey: 'model_name',
        header: t('Model name'),
        meta: { label: t('Model name') },
      },
      {
        id: 'details',
        header: t('Details'),
        cell: ({ row }) => (
          <Button
            variant='ghost'
            size='sm'
            onClick={() => setSelectedLogId(row.original.id)}
          >
            {t('Details')}
          </Button>
        ),
        meta: { label: t('Details') },
      },
    ],
    [t]
  )
  const { table } = useDataTable({
    columns,
    data: query.isError ? EMPTY_LOGS : (query.data?.items ?? EMPTY_LOGS),
    getRowId: (log) => String(log.id),
    enableRowSelection: false,
    enableSorting: false,
    manualFiltering: true,
    manualPagination: true,
  })
  const selectedLog = query.isSuccess
    ? query.data.items.find((log) => log.id === selectedLogId)
    : undefined
  let content = <LoadingState />
  if (query.isError) {
    content = (
      <ErrorState
        title={t('Failed to load retained logs')}
        onRetry={() => void query.refetch()}
      />
    )
  } else if (query.isSuccess) {
    content = (
      <>
        <p className='text-muted-foreground text-xs'>
          {t('Retained-log candidates: {{total}}', {
            total: formatNumber(query.data.total, locale),
          })}
        </p>
        <DataTablePage
          table={table}
          columns={columns}
          emptyTitle={t('No matching retained logs on this page')}
          toolbarProps={null}
          showPagination={false}
          paginationInFooter={false}
          fixedHeight={false}
        />
        <div className='flex items-center gap-2'>
          <Button
            variant='outline'
            size='sm'
            disabled={query.isFetching || page <= 1}
            onClick={() => {
              setSelectedLogId(null)
              setPage((previous) => previous - 1)
            }}
          >
            {t('Previous')}
          </Button>
          <span className='text-muted-foreground text-xs'>
            {t('Page')} {formatNumber(page, locale)}
          </span>
          <Button
            variant='outline'
            size='sm'
            disabled={query.isFetching || page * 20 >= query.data.total}
            onClick={() => {
              setSelectedLogId(null)
              setPage((previous) => previous + 1)
            }}
          >
            {t('Load more')}
          </Button>
        </div>
        {selectedLog && (
          <DetailsDialog
            log={selectedLog}
            isAdmin
            isRoot={props.isRoot}
            open
            onOpenChange={(open) => {
              if (!open) setSelectedLogId(null)
            }}
          />
        )}
      </>
    )
  }
  return (
    <section
      aria-label={t('Matching retained logs')}
      className='space-y-3 border-t pt-3'
    >
      <h3 className='text-sm font-medium'>{t('Matching retained logs')}</h3>
      <p className='text-muted-foreground text-xs break-all'>
        {props.sample.request_id}
      </p>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Logs may have expired or may not have been recorded. A request can have multiple matching log entries.'
        )}
      </p>
      {content}
    </section>
  )
}

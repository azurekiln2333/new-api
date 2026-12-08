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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { DateTimePicker } from '@/components/datetime-picker'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import { usePollingVisibility } from '@/hooks/use-polling-visibility'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import {
  createServerError,
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  getCurrentLogCleanupTask,
  getCurrentUsageStatisticsVerification,
  getSystemTask,
  startLogCleanupTask,
  startUsageStatisticsVerification,
} from '../api'
import type { LogCleanupTask, UsageStatisticsVerificationTask } from '../types'

const HOURS_IN_DAY = 24
const TASK_POLL_INTERVAL_MS = 15_000

const getDateHoursAgo = (hours: number) => {
  const date = new Date()
  date.setHours(date.getHours() - hours)
  return date
}

const getDateDaysAgo = (days: number) => getDateHoursAgo(days * HOURS_IN_DAY)

const quickSelectOptions = [
  {
    label: '24 hours ago',
    getValue: () => getDateHoursAgo(24),
  },
  {
    label: '7 days ago',
    getValue: () => getDateDaysAgo(7),
  },
  {
    label: '30 days ago',
    getValue: () => getDateDaysAgo(30),
  },
]

function isActiveLogCleanupTask(task: LogCleanupTask | null) {
  return task?.status === 'pending' || task?.status === 'running'
}

function RetainedLogVerification(props: { active: boolean }) {
  const { t, i18n } = useTranslation()
  const titleId = useId()
  const queryClient = useQueryClient()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  const role = useAuthStore((state) => state.auth.user?.role)
  const [retainedTaskId, setRetainedTaskId] = useState<string>()
  const startController = useRef<AbortController | null>(null)
  const mounted = useRef(false)
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const currentTaskKey = [
    'usage-statistics-verification',
    userId,
    sessionId,
    role,
    'current',
  ]

  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
      startController.current?.abort()
    }
  }, [])

  const currentTask = useQuery({
    queryKey: currentTaskKey,
    enabled: props.active,
    queryFn: async ({ signal }) => {
      signal.throwIfAborted()
      const response = requireServerSuccess(
        await getCurrentUsageStatisticsVerification(signal)
      )
      signal.throwIfAborted()
      if (response.success !== true || response.data === undefined) {
        throw createServerError(response, t('Failed to load verification task'))
      }
      if (
        response.data &&
        (response.data.type !== 'usage_statistics_verify' ||
          !response.data.task_id)
      ) {
        throw new Error(t('Failed to load verification task'))
      }
      return response.data
    },
    refetchOnWindowFocus: false,
    retry: false,
    meta: { errorToast: false },
  })
  const currentTaskId = currentTask.data?.task_id
  useEffect(() => {
    if (currentTaskId) setRetainedTaskId(currentTaskId)
  }, [currentTaskId])
  // Discovery only returns active tasks. Keep the selected run after completion
  // so a later empty discovery cannot discard its persisted result or observer.
  const taskId = currentTaskId ?? retainedTaskId
  const task = useQuery({
    queryKey: [
      'usage-statistics-verification',
      userId,
      sessionId,
      role,
      taskId,
    ],
    enabled: props.active && !!taskId && !currentTask.isError,
    queryFn: async ({ signal }) => {
      signal.throwIfAborted()
      if (!taskId) throw new Error(t('Failed to load verification task'))
      const response = requireServerSuccess(
        await getSystemTask<UsageStatisticsVerificationTask>(taskId, signal)
      )
      signal.throwIfAborted()
      if (
        response.success !== true ||
        !response.data ||
        response.data.task_id !== taskId ||
        response.data.type !== 'usage_statistics_verify'
      ) {
        throw createServerError(response, t('Failed to load verification task'))
      }
      return response.data
    },
    refetchInterval: (query) => {
      if (query.state.status === 'error') return false
      const status = (query.state.data ?? currentTask.data)?.status
      return status === 'pending' || status === 'running'
        ? TASK_POLL_INTERVAL_MS
        : false
    },
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: false,
    retry: false,
    meta: { errorToast: false },
  })
  const start = useMutation({
    mutationFn: async () => {
      const current = useAuthStore.getState().auth
      if (
        !mounted.current ||
        current.user?.id !== userId ||
        current.user?.role !== role ||
        current.session?.sid !== sessionId
      ) {
        throw new DOMException('Aborted', 'AbortError')
      }
      const controller = new AbortController()
      startController.current = controller
      const response = requireServerSuccess(
        await startUsageStatisticsVerification(undefined, controller.signal)
      )
      controller.signal.throwIfAborted()
      if (
        response.success !== true ||
        !response.data ||
        response.data.type !== 'usage_statistics_verify' ||
        !response.data.task_id
      ) {
        throw createServerError(response, t('Failed to start verification'))
      }
      return response.data
    },
    onSuccess: (data) => {
      if (!mounted.current || startController.current?.signal.aborted) return
      setRetainedTaskId(data.task_id)
      queryClient.setQueryData(currentTaskKey, data)
    },
    retry: false,
    meta: { errorToast: false },
  })
  const observedTask = task.data ?? currentTask.data
  const active =
    observedTask?.status === 'pending' || observedTask?.status === 'running'
  const result = observedTask?.result
  const observation = active
    ? observedTask?.state
    : (result ?? observedTask?.state)
  const showObservation =
    observation != null &&
    observation.observed_at > 0 &&
    observedTask?.status !== 'failed'
  const progress = observation?.progress
  const queryError = currentTask.error ?? task.error
  const unavailable =
    !!queryError ||
    currentTask.isFetching ||
    task.isFetching ||
    !task.isFetchedAfterMount
  const snapshotVerified =
    !unavailable &&
    !start.isPending &&
    !start.isError &&
    observedTask?.status === 'succeeded' &&
    result?.scan_complete === true &&
    result.snapshot_verified === true &&
    result.source_changed === false &&
    result.cleanup_supported === true &&
    result.activation_installed === true &&
    result.reason_code === 'verified' &&
    result.source_kind === 'relational' &&
    result.observed_at > 0 &&
    Number.isSafeInteger(result.total) &&
    result.total >= 0 &&
    result.checked === result.total &&
    result.verified === result.total &&
    result.blocked === 0

  let status = t('Not checked')
  if (snapshotVerified) {
    status = t('Captured log set verified')
  } else if (queryError || start.isError) {
    status = t('Retained log verification not confirmed')
  } else if (start.isPending || active) {
    status = t('Verification in progress')
  } else if (observedTask) {
    status = t('Retained log verification not confirmed')
  }

  let reason: string | undefined
  if (
    result &&
    !snapshotVerified &&
    !unavailable &&
    !active &&
    !start.isPending &&
    !start.isError
  ) {
    switch (result.reason_code) {
      case 'lineage_not_installed':
        reason = t(
          'Statistics activation is not installed. No data was changed.'
        )
        break
      case 'row_proof_blocked':
        reason = t('Some retained logs do not have matching durable evidence.')
        break
      case 'source_changed':
        reason = t(
          'The retained log set changed during the check. Run a new check.'
        )
        break
      case 'clickhouse_cleanup_unsupported':
        reason = t(
          'This check does not support ClickHouse cleanup verification.'
        )
        break
      case 'query_failed':
        reason = t(
          'The check could not read the required evidence. Run a new check.'
        )
        break
      case 'cancelled':
        reason = t('Verification was cancelled before it could be confirmed.')
        break
      case 'invalid_target_timestamp':
        reason = t('The verification cutoff is invalid. Start a new check.')
        break
      case 'state_update_failed':
        reason = t('Verification progress could not be saved. Run a new check.')
        break
      case 'verified':
      default:
        reason = t(
          'Verification was not completed or could not be confirmed. Run a new check.'
        )
    }
  }

  return (
    <section
      aria-labelledby={titleId}
      className='flex min-w-0 flex-col gap-3 rounded-md border p-3'
    >
      <h5 id={titleId} className='font-medium'>
        {t('Retained log verification')}
      </h5>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Check whether numeric logs currently retained in this database have matching durable statistics. This check does not import, activate or delete data.'
        )}
      </p>
      {currentTask.isPending && (
        <LoadingState inline message={t('Loading...')} />
      )}
      {queryError && (
        <ErrorState
          className='min-h-0 py-3'
          title={t('Failed to load verification task')}
          description={getServerErrorMessage(queryError)}
          onRetry={() => {
            if (currentTask.isError) void currentTask.refetch()
            else void task.refetch()
          }}
        />
      )}
      {start.isError && (
        <ErrorState
          className='min-h-0 py-3'
          title={t('Failed to start verification')}
          description={t(
            'The start request could not be confirmed. Retry checks for an existing task without starting another check.'
          )}
          onRetry={() => {
            void currentTask.refetch().then((response) => {
              if (mounted.current && response.isSuccess && response.data) {
                start.reset()
              }
            })
          }}
        />
      )}
      <div className='flex flex-wrap items-center gap-3'>
        <Button
          type='button'
          variant='outline'
          disabled={
            currentTask.isPending ||
            currentTask.isFetching ||
            !!queryError ||
            start.isPending ||
            start.isError ||
            active
          }
          onClick={() => start.mutate()}
        >
          {t('Check retained logs')}
        </Button>
        <span role='status' aria-live='polite' className='text-sm'>
          {status}
        </span>
      </div>
      {(start.isPending || (taskId && task.isFetching)) && (
        <LoadingState inline message={t('Loading...')} />
      )}
      {showObservation && (
        <div className='flex min-w-0 flex-col gap-3'>
          {typeof progress === 'number' && Number.isFinite(progress) && (
            <Progress
              aria-label={t('Retained log verification progress')}
              value={Math.min(100, Math.max(0, progress))}
            />
          )}
          <dl className='grid min-w-0 grid-cols-1 gap-3 text-xs sm:grid-cols-2'>
            <div>
              <dt className='text-muted-foreground'>{t('Snapshot time')}</dt>
              <dd>{formatTimestampToDate(observation.observed_at)}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>{t('Log source')}</dt>
              <dd>
                {observation.source_kind === 'relational' &&
                  t('Relational database')}
                {observation.source_kind === 'clickhouse' && 'ClickHouse'}
                {observation.source_kind !== 'relational' &&
                  observation.source_kind !== 'clickhouse' &&
                  t('Unknown')}
              </dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>{t('Check scope')}</dt>
              <dd>
                {observation.target_timestamp == null
                  ? t('All retained numeric logs')
                  : t('Logs before {{date}} (exclusive)', {
                      date: formatTimestampToDate(observation.target_timestamp),
                    })}
              </dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>
                {t('Retained log time range')}
              </dt>
              <dd>
                {observation.min_timestamp == null ||
                observation.max_timestamp == null
                  ? t('No retained log time range')
                  : t('{{from}} to {{to}}', {
                      from: formatTimestampToDate(observation.min_timestamp),
                      to: formatTimestampToDate(observation.max_timestamp),
                    })}
              </dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>
                {t('Retained numeric logs')}
              </dt>
              <dd>{formatNumber(observation.total, locale)}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>{t('Checked logs')}</dt>
              <dd>{formatNumber(observation.checked, locale)}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>{t('Verified logs')}</dt>
              <dd>{formatNumber(observation.verified, locale)}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground'>{t('Blocked logs')}</dt>
              <dd>{formatNumber(observation.blocked, locale)}</dd>
            </div>
          </dl>
        </div>
      )}
      {reason && <p className='text-muted-foreground text-xs'>{reason}</p>}
      <p className='text-muted-foreground text-xs'>
        {t(
          'Verification compares retained logs with saved usage records. The freshness check detects changes to row counts and time ranges. Use server-guarded cleanup to delete logs.'
        )}
      </p>
    </section>
  )
}

/** Keep root-only task state and in-flight requests inside one live identity. */
export function HistoryLogCleanup() {
  const userId = useAuthStore((state) => state.auth.user?.id)
  const role = useAuthStore((state) => state.auth.user?.role)
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  if (!userId || (role ?? 0) < ROLE.SUPER_ADMIN) return null
  return <AuthorizedHistoryLogCleanup key={`${userId}:${role}:${sessionId}`} />
}

function AuthorizedHistoryLogCleanup() {
  const { t } = useTranslation()
  const visibility = usePollingVisibility<HTMLDivElement>()
  const titleId = useId()
  const [purgeDate, setPurgeDate] = useState<Date | undefined>(() =>
    getDateDaysAgo(30)
  )
  const [isStartingLogCleanup, setIsStartingLogCleanup] = useState(false)
  const [logCleanupTask, setLogCleanupTask] = useState<LogCleanupTask | null>(
    null
  )
  const [showConfirmDialog, setShowConfirmDialog] = useState(false)
  const cleanupStartController = useRef<AbortController | null>(null)

  useEffect(() => {
    if (!visibility.visible) return
    let cancelled = false
    const controller = new AbortController()

    async function fetchCurrentLogCleanupTask() {
      try {
        const res = await getCurrentLogCleanupTask(controller.signal)
        controller.signal.throwIfAborted()
        if (!cancelled && res.success && res.data) {
          setLogCleanupTask(res.data)
        }
      } catch {
        /* ignore */
      }
    }

    fetchCurrentLogCleanupTask()

    return () => {
      cancelled = true
      controller.abort()
    }
  }, [visibility.visible])

  useEffect(() => {
    return () => cleanupStartController.current?.abort()
  }, [])

  const purgeTimestamp = useMemo(() => {
    if (!purgeDate) return null
    return Math.floor(purgeDate.getTime() / 1000)
  }, [purgeDate])

  const formattedPurgeDate = useMemo(() => {
    if (!purgeDate) return ''
    return formatTimestampToDate(purgeDate.getTime(), 'milliseconds')
  }, [purgeDate])

  const logCleanupActive = isActiveLogCleanupTask(logCleanupTask)
  const logCleanupState = logCleanupTask?.state
  const logCleanupProgress = Math.min(
    100,
    Math.max(0, logCleanupState?.progress ?? 0)
  )
  const logCleanupProcessed = logCleanupState?.processed ?? 0
  const logCleanupTotal = logCleanupState?.total ?? 0
  const logCleanupTaskId = logCleanupTask?.task_id

  useEffect(() => {
    if (!visibility.visible || !logCleanupTaskId || !logCleanupActive) return

    let cancelled = false
    const controller = new AbortController()
    // The Node type definitions are in scope, so the browser globals are used
    // consistently as `setTimeout`/`clearTimeout` from the DOM library.
    let timer: ReturnType<typeof setTimeout>
    const poll = async () => {
      let active = true
      try {
        const res = await getSystemTask(logCleanupTaskId, controller.signal)
        controller.signal.throwIfAborted()
        if (cancelled) return
        if (res.success && res.data) {
          setLogCleanupTask(res.data)
          active = isActiveLogCleanupTask(res.data)
          if (!active && res.data.status === 'succeeded') {
            const count =
              res.data.result?.deleted_count ?? res.data.state?.processed ?? 0
            toast.success(
              count > 0
                ? t('{{count}} log entries removed.', { count })
                : t('No log entries matched the selected time.')
            )
          } else if (!active && res.data.status === 'failed') {
            handleServerError(res.data, t('Failed to clean logs'))
          }
        }
      } catch {
        // Retain the last progress and retry only after this request settles.
      }
      if (!cancelled && active) {
        timer = setTimeout(poll, TASK_POLL_INTERVAL_MS)
      }
    }
    timer = setTimeout(poll, TASK_POLL_INTERVAL_MS)

    return () => {
      cancelled = true
      controller.abort()
      clearTimeout(timer)
    }
  }, [logCleanupActive, logCleanupTaskId, t, visibility.visible])

  const handleRequestCleanLogs = () => {
    if (!purgeTimestamp) {
      toast.error(t('Select a timestamp before clearing logs.'))
      return
    }

    setShowConfirmDialog(true)
  }

  const handleCleanLogs = async () => {
    if (!purgeTimestamp) {
      toast.error(t('Select a timestamp before clearing logs.'))
      return
    }

    setIsStartingLogCleanup(true)
    const controller = new AbortController()
    cleanupStartController.current = controller
    try {
      const res = await startLogCleanupTask(purgeTimestamp, controller.signal)
      controller.signal.throwIfAborted()
      if (!res.success) {
        throw createServerError(res, t('Failed to clean logs'))
      }
      if (!res.data) {
        throw new Error(t('Failed to clean logs'))
      }
      setLogCleanupTask(res.data)
      setShowConfirmDialog(false)
      toast.success(t('Log cleanup task started.'))
    } catch (error) {
      if (controller.signal.aborted) return
      const message =
        error instanceof Error ? error.message : t('Failed to clean logs')
      handleServerError(error, message)
    } finally {
      if (!controller.signal.aborted) setIsStartingLogCleanup(false)
    }
  }

  return (
    <div
      ref={visibility.ref}
      role='group'
      aria-labelledby={titleId}
      className='flex min-w-0 flex-col gap-4'
    >
      <div>
        <h4 id={titleId} className='font-medium'>
          {t('Clean history logs')}
        </h4>
        <p className='text-muted-foreground mt-1 text-xs'>
          {t('Remove all log entries created before the selected timestamp.')}
        </p>
      </div>
      <RetainedLogVerification active={visibility.visible} />
      <DateTimePicker value={purgeDate} onChange={setPurgeDate} />
      <div className='flex flex-wrap gap-3'>
        {quickSelectOptions.map((option) => (
          <Button
            key={option.label}
            type='button'
            variant='outline'
            onClick={() => setPurgeDate(option.getValue())}
          >
            {t(option.label)}
          </Button>
        ))}
        <Button
          type='button'
          variant='destructive'
          onClick={handleRequestCleanLogs}
          disabled={isStartingLogCleanup || logCleanupActive}
        >
          {isStartingLogCleanup || logCleanupActive
            ? t('Cleaning...')
            : t('Clean logs')}
        </Button>
      </div>
      {logCleanupTask && (
        <div className='rounded-md border p-3'>
          <div className='mb-2 flex items-center justify-between gap-3 text-sm'>
            <span className='font-medium'>{t('Log cleanup progress')}</span>
            <span className='text-muted-foreground tabular-nums'>
              {logCleanupProgress}%
            </span>
          </div>
          <Progress value={logCleanupProgress} />
          <div className='text-muted-foreground mt-2 text-xs'>
            {t('{{processed}} of {{total}} log entries processed.', {
              processed: logCleanupProcessed,
              total: logCleanupTotal,
            })}
          </div>
          {logCleanupTask.status === 'failed' && logCleanupTask.error && (
            <div className='text-destructive mt-2 text-xs'>
              {logCleanupTask.error}
            </div>
          )}
        </div>
      )}

      <ConfirmDialog
        open={showConfirmDialog}
        onOpenChange={setShowConfirmDialog}
        title={t('Confirm log cleanup')}
        desc={
          <>
            {formattedPurgeDate
              ? t(
                  'This will permanently remove all log entries created before {{date}}.',
                  { date: formattedPurgeDate }
                )
              : t(
                  'This will permanently remove log entries before the selected timestamp.'
                )}{' '}
            {t('This action cannot be undone.')}
          </>
        }
        destructive
        isLoading={isStartingLogCleanup}
        confirmText={isStartingLogCleanup ? t('Cleaning...') : t('Delete logs')}
        handleConfirm={handleCleanLogs}
      />
    </div>
  )
}

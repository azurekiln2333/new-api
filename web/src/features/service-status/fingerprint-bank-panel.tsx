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
import { ChevronDown, Loader2, RefreshCw, RotateCcw } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { Button } from '@/components/ui/button'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { toIntlLocale } from '@/i18n/languages'
import { hasPermission } from '@/lib/admin-permissions'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import {
  checkFingerprintBankUpdate,
  FINGERPRINT_BANK_QUERY_KEY,
  fingerprintBankBuiltAt,
  fingerprintBankSourceLabel,
  getFingerprintBankStatus,
  getFingerprintBankUpdateTask,
  resetFingerprintBank,
  startFingerprintBankUpdate,
  type FingerprintBankCheck,
  type FingerprintBankStatus,
  type FingerprintBankUpdateTask,
} from './fingerprint-bank-api'

const UPDATE_TASK_QUERY_KEY = ['fingerprint-bank-update-task'] as const
const UPDATE_TASK_POLL_MS = 1500
const CHECK_TIMEOUT_MS = 15_000

export function FingerprintBankUpdate() {
  const { t, i18n } = useTranslation()
  const queryClient = useQueryClient()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const user = useAuthStore((state) => state.auth.user)
  const canWrite = hasPermission(user, 'system_setting', 'write')
  const [pendingCheck, setPendingCheck] = useState<FingerprintBankCheck | null>(
    null
  )
  const [resetOpen, setResetOpen] = useState(false)
  const [failure, setFailure] = useState('')
  // A task only toasts when this page watched it run and then finish. A task
  // that was already finished before the page mounted still shows its failure
  // reason but never announces itself again on reload.
  const observedRunningTaskId = useRef('')
  const announcedTaskId = useRef('')

  const statusQuery = useQuery({
    queryKey: FINGERPRINT_BANK_QUERY_KEY,
    queryFn: ({ signal }) => getFingerprintBankStatus(signal),
    enabled: canWrite,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })

  const pollingTaskId = useRef('')
  const refetchTask = useRef<(() => void) | null>(null)
  const taskQuery = useQuery({
    queryKey: UPDATE_TASK_QUERY_KEY,
    queryFn: ({ signal }) => getFingerprintBankUpdateTask(signal),
    enabled: canWrite,
    retry: false,
    refetchOnWindowFocus: false,
    staleTime: 0,
    gcTime: 0,
    meta: { errorToast: false },
  })
  refetchTask.current = () => {
    void taskQuery.refetch()
  }
  // A task the server reports as running is followed until it reaches a
  // terminal state; the interval only exists while such a task is present.
  const taskActive = taskQuery.data?.active === true
  const activeTaskId = taskActive ? (taskQuery.data?.task_id ?? '') : ''
  useEffect(() => {
    if (activeTaskId) observedRunningTaskId.current = activeTaskId
  }, [activeTaskId])
  useEffect(() => {
    if (!activeTaskId) {
      pollingTaskId.current = ''
      return
    }
    if (pollingTaskId.current === activeTaskId) return
    pollingTaskId.current = activeTaskId
    const timer = window.setInterval(
      () => refetchTask.current?.(),
      UPDATE_TASK_POLL_MS
    )
    return () => window.clearInterval(timer)
  }, [activeTaskId])
  const taskFinished =
    taskQuery.data?.active === false &&
    taskQuery.data.status !== 'pending' &&
    taskQuery.data.status !== 'running'
  const finishedTaskId = taskFinished ? (taskQuery.data?.task_id ?? '') : ''
  const finishedTaskStatus = taskFinished ? (taskQuery.data?.status ?? '') : ''
  const finishedTaskError = taskFinished ? (taskQuery.data?.error ?? '') : ''
  let failureText = ''
  if (finishedTaskStatus === 'failed') {
    failureText = finishedTaskError
      ? t('Failed to update the fingerprint reference bank: {{reason}}', {
          reason: finishedTaskError,
        })
      : t('Failed to update the fingerprint reference bank')
  }
  useEffect(() => {
    if (!finishedTaskId || finishedTaskId === announcedTaskId.current) return
    if (observedRunningTaskId.current !== finishedTaskId) return
    announcedTaskId.current = finishedTaskId
    if (finishedTaskStatus === 'succeeded') {
      toast.success(t('Fingerprint reference bank updated'))
      void queryClient.invalidateQueries({
        queryKey: FINGERPRINT_BANK_QUERY_KEY,
      })
      return
    }
    if (failureText) toast.error(failureText)
  }, [finishedTaskId, finishedTaskStatus, failureText, queryClient, t])
  useEffect(() => {
    setFailure(failureText)
  }, [failureText])
  const syncStatus = (status: FingerprintBankStatus) => {
    queryClient.setQueryData(FINGERPRINT_BANK_QUERY_KEY, status)
    void queryClient.invalidateQueries({ queryKey: FINGERPRINT_BANK_QUERY_KEY })
  }

  const checkMutation = useMutation({
    mutationFn: async () => {
      const controller = new AbortController()
      const timeoutMessage = t(
        'Checking for updates timed out after 15 seconds'
      )
      let timer = 0
      const timeout = new Promise<never>((_, reject) => {
        timer = window.setTimeout(() => {
          reject(new Error(timeoutMessage))
          // Stop the request after the race has settled so the abort cannot
          // race the timeout rejection.
          controller.abort()
        }, CHECK_TIMEOUT_MS)
      })
      try {
        return await Promise.race([
          checkFingerprintBankUpdate(controller.signal),
          timeout,
        ])
      } finally {
        window.clearTimeout(timer)
      }
    },
    onSuccess: (check) => {
      syncStatus(check)
      if (check.up_to_date) {
        toast.success(t('The fingerprint reference bank is already up to date'))
        return
      }
      setPendingCheck(check)
    },
    onError: (error) =>
      handleServerError(
        error,
        t('Failed to check the fingerprint reference bank')
      ),
  })

  const updateMutation = useMutation({
    mutationFn: (detectorSha256?: string) =>
      startFingerprintBankUpdate(detectorSha256),
    onSuccess: (task) => {
      setPendingCheck(null)
      if (task.task_id) {
        if (task.active) observedRunningTaskId.current = task.task_id
        queryClient.setQueryData(
          UPDATE_TASK_QUERY_KEY,
          (current: FingerprintBankUpdateTask | null | undefined) => {
            // A poll that already reported the task's outcome wins over the
            // queue response, which only says the task was created.
            if (
              current &&
              current.task_id === task.task_id &&
              current.status !== 'pending' &&
              current.status !== 'running'
            ) {
              return current
            }
            return task
          }
        )
      }
      void queryClient.invalidateQueries({ queryKey: UPDATE_TASK_QUERY_KEY })
    },
    onError: (error) =>
      handleServerError(
        error,
        t('Failed to update the fingerprint reference bank')
      ),
  })

  const resetMutation = useMutation({
    mutationFn: () => resetFingerprintBank(),
    onSuccess: (status) => {
      setResetOpen(false)
      syncStatus(status)
      toast.success(t('Restored the built-in fingerprint reference bank'))
    },
    onError: (error) =>
      handleServerError(
        error,
        t('Failed to restore the built-in fingerprint reference bank')
      ),
  })

  if (!canWrite) return null

  const status = statusQuery.data
  const task = taskQuery.data ?? null
  const taskTerminal =
    task !== null &&
    task.active === false &&
    (task.status === 'succeeded' || task.status === 'failed')
  const updating =
    task?.active === true ||
    updateMutation.isPending ||
    (updateMutation.isSuccess && !taskTerminal && !announcedTaskId.current)
  const busy =
    statusQuery.isPending || checkMutation.isPending || resetMutation.isPending
  const directoryPinned = status?.directory_override === true
  const sourceLabel = status
    ? fingerprintBankSourceLabel(status.source, t)
    : t('Unknown')
  const builtAt = status
    ? fingerprintBankBuiltAt(status.built_at, t)
    : t('Unknown')
  const modelCount = status
    ? formatNumber(status.model_count, locale)
    : t('Unknown')
  const checksum = status?.bank_sha256 || ''
  let updateButtonLabel = t('Update fingerprint bank')
  if (checkMutation.isPending) {
    updateButtonLabel = t('Checking for updates…')
  } else if (updating) {
    updateButtonLabel = t('Updating…')
  }

  let disabledReason = ''
  if (directoryPinned) {
    disabledReason = t(
      status?.disabled_reason ||
        'FINGERPRINT_DATA_DIR is set, so the reference bank is read from that directory'
    )
  } else if (status?.last_error) {
    disabledReason = t(status.last_error)
  }

  return (
    <div className='flex min-w-0 flex-col gap-1'>
      <div className='flex flex-wrap items-center justify-end gap-2'>
        <Popover>
          <PopoverTrigger
            render={<Button type='button' size='sm' variant='outline' />}
          >
            <span className='max-w-48 truncate'>
              {t('Reference bank: {{source}}', { source: sourceLabel })}
            </span>
            <ChevronDown aria-hidden='true' />
          </PopoverTrigger>
          <PopoverContent
            align='end'
            className='w-[min(22rem,calc(100vw-1rem))] gap-3 p-3 text-xs'
          >
            <dl className='text-muted-foreground grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5'>
              <dt>{t('Reference bank')}</dt>
              <dd className='text-foreground break-words'>{sourceLabel}</dd>
              <dt>{t('Reference bank built')}</dt>
              <dd className='text-foreground break-words'>{builtAt}</dd>
              <dt>{t('Reference models')}</dt>
              <dd className='text-foreground'>{modelCount}</dd>
              <dt>{t('Bank checksum')}</dt>
              <dd className='text-foreground flex min-w-0 items-center gap-1'>
                {checksum ? (
                  <>
                    <span className='font-mono break-all' title={checksum}>
                      {checksum.slice(0, 12)}
                    </span>
                    <CopyButton value={checksum} size='icon' />
                  </>
                ) : (
                  t('Unknown')
                )}
              </dd>
            </dl>
            <p className='text-muted-foreground'>
              {t(
                'Results are ranked against the reference bank active when they were scored.'
              )}
            </p>
            {status?.source === 'official' && (
              <Button
                type='button'
                size='sm'
                variant='outline'
                disabled={
                  updating || busy || directoryPinned || resetMutation.isPending
                }
                onClick={() => setResetOpen(true)}
              >
                <RotateCcw aria-hidden='true' />
                {t('Use built-in bank')}
              </Button>
            )}
          </PopoverContent>
        </Popover>
        <Button
          size='sm'
          variant='outline'
          disabled={updating || busy || directoryPinned}
          title={directoryPinned ? disabledReason : undefined}
          onClick={() => checkMutation.mutate()}
        >
          {checkMutation.isPending || updating ? (
            <Loader2 className='animate-spin' aria-hidden='true' />
          ) : (
            <RefreshCw aria-hidden='true' />
          )}
          {updateButtonLabel}
        </Button>
      </div>
      {statusQuery.isError && (
        <p role='alert' className='text-destructive text-xs'>
          {t('Failed to load the fingerprint reference bank')}
        </p>
      )}
      {disabledReason && (
        <p
          role={status?.last_error ? 'alert' : undefined}
          className={
            status?.last_error
              ? 'text-destructive max-w-96 text-xs [overflow-wrap:anywhere]'
              : 'text-muted-foreground max-w-96 text-xs [overflow-wrap:anywhere]'
          }
        >
          {disabledReason}
        </p>
      )}
      {failure && (
        <p
          role='alert'
          className='text-destructive max-w-96 text-xs [overflow-wrap:anywhere]'
        >
          {failure}
        </p>
      )}

      <ConfirmDialog
        open={pendingCheck !== null}
        onOpenChange={(open) => {
          if (!open && !updateMutation.isPending) setPendingCheck(null)
        }}
        title={t('Update fingerprint bank')}
        desc={t(
          'A newer official reference bank is available. Recorded results keep the bank they were scored against.'
        )}
        confirmText={t('Update fingerprint bank')}
        disabled={updateMutation.isPending}
        isLoading={updateMutation.isPending}
        handleConfirm={() => {
          if (pendingCheck?.latest) {
            updateMutation.mutate(pendingCheck.latest.detector_sha256)
          }
        }}
      >
        {pendingCheck && (
          <dl className='grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 px-1 text-sm'>
            <dt className='text-muted-foreground'>{t('Current')}</dt>
            <dd className='break-words'>
              {fingerprintBankBuiltAt(pendingCheck.built_at, t)}
            </dd>
            <dt className='text-muted-foreground'>{t('Published')}</dt>
            <dd className='break-words'>
              {fingerprintBankBuiltAt(pendingCheck.latest?.built_at ?? '', t)}
            </dd>
            <dt className='text-muted-foreground'>{t('Added models')}</dt>
            <dd>{formatNumber(pendingCheck.added_models, locale)}</dd>
            <dt className='text-muted-foreground'>{t('Removed models')}</dt>
            <dd>{formatNumber(pendingCheck.removed_models, locale)}</dd>
          </dl>
        )}
      </ConfirmDialog>

      <ConfirmDialog
        open={resetOpen}
        onOpenChange={(open) => {
          if (!open && !resetMutation.isPending) setResetOpen(false)
        }}
        title={t('Use built-in bank')}
        desc={t(
          'Return every instance to the built-in fingerprint reference bank.'
        )}
        confirmText={t('Use built-in bank')}
        disabled={resetMutation.isPending}
        isLoading={resetMutation.isPending}
        handleConfirm={() => resetMutation.mutate()}
      />
    </div>
  )
}

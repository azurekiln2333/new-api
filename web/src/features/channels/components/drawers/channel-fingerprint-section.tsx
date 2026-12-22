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
import { Fingerprint, RefreshCw, ShieldAlert, Waypoints } from 'lucide-react'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge, type StatusVariant } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Label } from '@/components/ui/label'
import { toIntlLocale } from '@/i18n/languages'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  FINGERPRINT_BANK_QUERY_KEY,
  fingerprintBankBuiltAt,
  fingerprintBankSourceLabel,
  getFingerprintBankStatus,
  isFingerprintBankOutdated,
} from '@/features/service-status/fingerprint-bank-api'
import {
  applyChannelFingerprintMapping,
  getChannelFingerprintJob,
  getChannelFingerprintSnapshots,
  previewChannelFingerprintMapping,
  recheckChannelModelFingerprint,
} from '../../api'
import { channelsQueryKeys } from '../../lib/query-keys'
import type {
  ChannelFingerprintMappingPreview,
  ChannelModelFingerprintSnapshot,
} from '../../types'

/** Terminal or in-flight state of one stored measurement. */
const FINGERPRINT_STATUS: Record<
  string,
  { label: string; variant: StatusVariant }
> = {
  running: { label: 'Running', variant: 'info' },
  completed: { label: 'Completed', variant: 'success' },
  inconclusive: { label: 'Inconclusive', variant: 'warning' },
  failed: { label: 'Failed', variant: 'danger' },
  cancelled: { label: 'Cancelled', variant: 'neutral' },
  manual: { label: 'Manually entered', variant: 'info' },
  mixed: { label: 'Mixed', variant: 'warning' },
}

/**
 * A missing measurement is unknown, never 0%.
 */
function percentText(
  value: number | null,
  locale: Intl.LocalesArgument
): string {
  return value === null ? '—' : `${formatNumber(value, locale)}%`
}

/**
 * Machine codes the server may store on a snapshot are shown through the
 * console language instead of as raw internal identifiers. Unknown codes keep
 * their value so no diagnostic is silently hidden.
 */
const FINGERPRINT_ERROR_LABEL: Record<string, string> = {
  probe_failed: 'Probe failed',
  reference_unavailable: 'Reference library unavailable',
  inconclusive: 'Inconclusive',
  cancelled: 'Cancelled',
  configuration_changed: 'Configuration changed',
}

function fingerprintErrorLabel(
  code: string,
  t: (key: string) => string
): string {
  const label = FINGERPRINT_ERROR_LABEL[code]
  return label ? t(label) : code
}

function ModelFingerprintRow(props: {
  snapshot: ChannelModelFingerprintSnapshot
  locale: Intl.LocalesArgument
  canOperate: boolean
  canWrite: boolean
  recheckPendingModel: string | null
  activeBankSHA256: string | null | undefined
  onRecheck: (modelName: string) => void
  onSetMapping: (modelName: string) => void
}) {
  const { t } = useTranslation()
  const snapshot = props.snapshot
  const olderBank = isFingerprintBankOutdated(
    snapshot.bank_sha256 ?? '',
    props.activeBankSHA256
  )
  const status = FINGERPRINT_STATUS[snapshot.status]
  const routedMismatch =
    snapshot.is_routed_mismatch &&
    snapshot.status === 'completed' &&
    snapshot.top_matched_model !== '' &&
    snapshot.top_match_percent !== null
  const checkedAt = new Date(snapshot.sampled_at * 1000).toLocaleString(
    props.locale
  )
  const checkedAtExact = formatTimestampToDate(snapshot.sampled_at)
  // The stored percentage only describes the configuration it was measured
  // under, so a stale row must be rechecked before it can drive a mapping.
  const canSetMapping =
    routedMismatch &&
    snapshot.fresh &&
    props.canWrite &&
    snapshot.top_matched_model !== snapshot.model_name

  return (
    <li
      aria-label={snapshot.model_name}
      className='min-w-0 space-y-2 rounded-lg border p-3'
    >
      <div className='flex min-w-0 flex-wrap items-start justify-between gap-2'>
        <h4 className='min-w-0 flex-[1_1_12rem] font-mono text-sm font-medium wrap-anywhere'>
          {snapshot.model_name}
        </h4>
        <span
          className='shrink-0 font-mono text-sm tabular-nums'
          aria-label={t('Reference match {{percent}}%', {
            percent: snapshot.requested_match_percent ?? '-',
          })}
        >
          {percentText(snapshot.requested_match_percent, props.locale)}
        </span>
      </div>

      {routedMismatch ? (
        <p className='text-warning flex items-start gap-1 text-xs'>
          <ShieldAlert
            className='mt-0.5 size-3.5 shrink-0'
            aria-hidden='true'
          />
          <span className='min-w-0 wrap-anywhere'>
            {t('Detected as {{model}} ({{percent}}%)', {
              model: snapshot.top_matched_model,
              percent: formatNumber(snapshot.top_match_percent, props.locale),
            })}
          </span>
        </p>
      ) : null}

      <div className='text-muted-foreground flex flex-wrap items-center gap-x-2 gap-y-1 text-xs'>
        <span>{t('Checked')}</span>
        <time
          dateTime={new Date(snapshot.sampled_at * 1000).toISOString()}
          title={checkedAtExact}
          className='font-mono tabular-nums'
        >
          {checkedAt}
        </time>
        {snapshot.fresh ? null : (
          <StatusBadge
            label={t('Stale')}
            variant='warning'
            size='sm'
            copyable={false}
          />
        )}
        {status && snapshot.status !== 'completed' ? (
          <StatusBadge
            label={t(status.label)}
            variant={status.variant}
            size='sm'
            copyable={false}
          />
        ) : null}
        {olderBank ? (
          <StatusBadge
            label={t('Older bank')}
            variant='warning'
            size='sm'
            copyable={false}
          />
        ) : null}
        {snapshot.error_code ? (
          <span className='wrap-anywhere'>
            {fingerprintErrorLabel(snapshot.error_code, t)}
          </span>
        ) : null}
      </div>

      {props.canOperate || canSetMapping ? (
        <div className='flex flex-wrap gap-2'>
          {props.canOperate ? (
            <Button
              type='button'
              variant='outline'
              size='sm'
              aria-label={t('Recheck {{model}} fingerprint', {
                model: snapshot.model_name,
              })}
              disabled={props.recheckPendingModel !== null}
              onClick={() => props.onRecheck(snapshot.model_name)}
            >
              <RefreshCw
                className={
                  props.recheckPendingModel === snapshot.model_name
                    ? 'size-3.5 animate-spin'
                    : 'size-3.5'
                }
                aria-hidden='true'
              />
              {t('Recheck')}
            </Button>
          ) : null}
          {canSetMapping ? (
            <Button
              type='button'
              size='sm'
              onClick={() => props.onSetMapping(snapshot.model_name)}
            >
              <Fingerprint className='size-3.5' aria-hidden='true' />
              {t('Set mapping')}
            </Button>
          ) : null}
        </div>
      ) : null}
    </li>
  )
}

function UntestedModelRow(props: {
  modelName: string
  canOperate: boolean
  recheckPendingModel: string | null
  onRecheck: (modelName: string) => void
}) {
  const { t } = useTranslation()

  return (
    <li
      aria-label={props.modelName}
      className='min-w-0 space-y-2 rounded-lg border border-dashed p-3'
    >
      <div className='flex min-w-0 flex-wrap items-start justify-between gap-2'>
        <h4 className='min-w-0 flex-[1_1_12rem] font-mono text-sm font-medium wrap-anywhere'>
          {props.modelName}
        </h4>
        <StatusBadge
          label={t('Not tested')}
          variant='neutral'
          size='sm'
          copyable={false}
          className='shrink-0'
        />
      </div>
      {props.canOperate ? (
        <Button
          type='button'
          variant='outline'
          size='sm'
          aria-label={t('Recheck {{model}} fingerprint', {
            model: props.modelName,
          })}
          disabled={props.recheckPendingModel !== null}
          onClick={() => props.onRecheck(props.modelName)}
        >
          <RefreshCw
            className={
              props.recheckPendingModel === props.modelName
                ? 'size-3.5 animate-spin'
                : 'size-3.5'
            }
            aria-hidden='true'
          />
          {t('Recheck')}
        </Button>
      ) : null}
    </li>
  )
}

/**
 * Per-model fingerprint measurements of one channel, with the paid single
 * model recheck and the 1-click routing correction. The correction is only
 * offered for a fresh completed measurement whose detected model differs from
 * the requested one, and it always opens a preview instead of mutating the
 * channel silently.
 */
export function ChannelFingerprintSection(props: {
  channelId: number
  /** The channel's enabled models; one without a snapshot was never tested. */
  models: readonly string[]
  onMappingApplied: (saved: ChannelFingerprintMappingPreview) => void
}) {
  const { t, i18n } = useTranslation()
  const queryClient = useQueryClient()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const user = useAuthStore((state) => state.auth.user)
  const canOperate = hasPermission(
    user,
    ADMIN_PERMISSION_RESOURCES.CHANNEL,
    ADMIN_PERMISSION_ACTIONS.OPERATE
  )
  const canWrite = hasPermission(
    user,
    ADMIN_PERMISSION_RESOURCES.CHANNEL,
    ADMIN_PERMISSION_ACTIONS.WRITE
  )
  const canReadBank = hasPermission(user, 'system_setting', 'read')
  const bankQuery = useQuery({
    queryKey: FINGERPRINT_BANK_QUERY_KEY,
    queryFn: ({ signal }) => getFingerprintBankStatus(signal),
    enabled: canReadBank,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const activeBank = bankQuery.data
  const activeBankSHA256 = activeBank?.bank_sha256 || null

  const [mappingModel, setMappingModel] = useState<string | null>(null)
  const [removeRequested, setRemoveRequested] = useState(true)
  const [confirmOverwrite, setConfirmOverwrite] = useState(false)
  // The accepted recheck job is polled by GET until it reaches a terminal
  // state. Only that read repeats: no second paid POST is ever issued. The
  // channel id is part of the record so a job can never keep another channel's
  // rows pending after the drawer switches.
  const [recheckJob, setRecheckJob] = useState<{
    id: string
    model: string
    channelId: number
    attempt: number
  } | null>(null)
  // The attempt counter makes each accepted run its own read even when the
  // server hands back the same job id for an already-active pair.
  const settledJobID = useRef<string | null>(null)
  const snapshotsQueryKey = channelsQueryKeys.fingerprintSnapshots(
    props.channelId
  )

  // The job becomes terminal before the server finishes writing its snapshot.
  // Bound the extra reads even if persistence fails and leaves a running row.
  const [pendingSnapshot, setPendingSnapshot] = useState<{
    model: string
    reads: number
  } | null>(null)
  const snapshots = useQuery({
    queryKey: snapshotsQueryKey,
    queryFn: ({ signal }) =>
      getChannelFingerprintSnapshots(props.channelId, signal),
    refetchInterval: (query) => {
      if (!pendingSnapshot || query.state.status === 'error') return false
      const row = query.state.data?.find(
        (item) => item.model_name === pendingSnapshot.model
      )
      return row?.status === 'running' &&
        query.state.dataUpdateCount < pendingSnapshot.reads + 4
        ? 1000
        : false
    },
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })

  const recheck = useMutation({
    mutationFn: (modelName: string) =>
      recheckChannelModelFingerprint(props.channelId, modelName),
    onSuccess: (job) => {
      toast.success(t('Fingerprint recheck started'))
      setPendingSnapshot(null)
      settledJobID.current = null
      setRecheckJob((previous) => ({
        id: job.job_id,
        model: job.model_name,
        channelId: props.channelId,
        attempt:
          previous !== null && previous.channelId === props.channelId
            ? previous.attempt + 1
            : 1,
      }))
    },
    onError: (error) => handleServerError(error, t('Failed to recheck')),
  })

  const activeRecheckJob =
    recheckJob !== null && recheckJob.channelId === props.channelId
      ? recheckJob
      : null
  const recheckJobQuery = useQuery({
    queryKey: [
      ...snapshotsQueryKey,
      'recheck_job',
      activeRecheckJob?.id ?? '',
      activeRecheckJob?.attempt ?? 0,
    ] as const,
    enabled: activeRecheckJob !== null,
    queryFn: ({ signal }) =>
      getChannelFingerprintJob(
        props.channelId,
        activeRecheckJob?.id ?? '',
        signal
      ),
    // A paid run takes as long as its upstream probes; poll slowly and stop at
    // any terminal state instead of leaving a timer that outlives the job. A
    // failed read also stops: repeating it cannot recover the missing state.
    refetchInterval: (query) => {
      if (query.state.status === 'error') return false
      const state = query.state.data?.state
      return state === undefined || state === 'running' || state === 'queued'
        ? 3000
        : false
    },
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })

  const jobState = recheckJobQuery.data?.state
  const jobTerminal =
    jobState !== undefined && jobState !== 'running' && jobState !== 'queued'
  useEffect(() => {
    if (!activeRecheckJob) return
    const settledKey = `${activeRecheckJob.channelId}:${activeRecheckJob.attempt}:${activeRecheckJob.id}`
    const settled = jobTerminal || recheckJobQuery.isError
    if (!settled || settledJobID.current === settledKey) return
    settledJobID.current = settledKey
    // Clearing the record releases every row. The snapshot list is re-read only
    // on a real terminal state; a failed read has no new state to show, and the
    // run itself may still be progressing server-side, so nothing claims either
    // outcome. The next recheck reuses that active run instead of paying twice.
    setRecheckJob(null)
    if (jobTerminal) {
      setPendingSnapshot({
        model: activeRecheckJob.model,
        reads:
          queryClient.getQueryState(snapshotsQueryKey)?.dataUpdateCount ?? 0,
      })
      void queryClient.invalidateQueries({
        queryKey: snapshotsQueryKey,
        exact: true,
      })
    }
  }, [
    activeRecheckJob,
    jobTerminal,
    queryClient,
    recheckJobQuery.isError,
    snapshotsQueryKey,
  ])

  // Preview is a read: it computes the exact next models, mapping and revision
  // without saving. Toggling the requested-model removal re-previews, because
  // the resulting models and the revision fence both change.
  const preview = useMutation({
    mutationFn: (params: { model: string; remove: boolean }) =>
      previewChannelFingerprintMapping(props.channelId, {
        model: params.model,
        remove_requested: params.remove,
      }),
    onSuccess: () => setConfirmOverwrite(false),
  })

  const apply = useMutation({
    mutationFn: (params: {
      model: string
      revision: string
      remove: boolean
      overwrite: boolean
    }) =>
      applyChannelFingerprintMapping(props.channelId, {
        model: params.model,
        revision: params.revision,
        remove_requested: params.remove,
        confirm_overwrite: params.overwrite,
      }),
    onSuccess: () => {
      setMappingModel(null)
      toast.success(t('Model mapping applied'))
      // The corrected channel changed models and model_mapping, and its pair
      // snapshot was invalidated server-side, so both the detail and the page
      // list must be re-read.
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.detail(props.channelId),
      })
      void queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.lists(),
      })
    },
    // A failed apply keeps the error next to the unchanged preview; the row's
    // own score is only replaced by an explicit recheck or a later reload.
    onError: () => undefined,
  })

  const openMapping = (modelName: string) => {
    setMappingModel(modelName)
    setRemoveRequested(true)
    setConfirmOverwrite(false)
    apply.reset()
    preview.reset()
    preview.mutate({ model: modelName, remove: true })
  }

  const closeMapping = () => {
    setMappingModel(null)
    preview.reset()
    apply.reset()
  }

  const items = snapshots.data ?? []
  const testedModels = new Set(items.map((item) => item.model_name))
  // A configured model with no snapshot has never been measured. It is listed
  // with an explicit Not tested state and its own recheck, so the first
  // measurement never requires leaving the drawer. The row only exists to start
  // that paid run, so a reader without the operate permission does not get it.
  const untestedModels = canOperate
    ? props.models.filter((modelName) => !testedModels.has(modelName))
    : []
  let recheckPendingModel: string | null = null
  if (recheck.isPending) {
    recheckPendingModel = recheck.variables ?? null
  } else if (activeRecheckJob !== null) {
    recheckPendingModel = activeRecheckJob.model
  }
  const previewData = preview.data
  const needsOverwrite = previewData?.overwrite_required === true
  let applyError: string | null = null
  if (apply.isError) {
    applyError = getServerErrorMessage(apply.error)
  } else if (preview.isError) {
    applyError = getServerErrorMessage(preview.error)
  }
  const applyDisabled =
    preview.isPending ||
    previewData === undefined ||
    (needsOverwrite && !confirmOverwrite)

  // A failed preview keeps the dialog open with only its error, an absent one
  // shows the loading state, and a loaded one renders the exact next state.
  let previewBody: ReactNode = null
  if (preview.isError) {
    previewBody = null
  } else if (previewData === undefined) {
    previewBody = <LoadingState message={t('Loading...')} />
  } else {
    previewBody = (
      <>
        <dl className='grid grid-cols-[auto_1fr] gap-x-3 gap-y-1'>
          <dt className='text-muted-foreground'>{t('Detected model')}</dt>
          <dd className='font-mono wrap-anywhere'>
            {previewData.detected_model}
          </dd>
          <dt className='text-muted-foreground'>{t('Mapping')}</dt>
          <dd className='font-mono wrap-anywhere'>
            {previewData.detected_model} →{' '}
            {previewData.effective_upstream_model}
          </dd>
          <dt className='text-muted-foreground'>{t('Models after saving')}</dt>
          <dd className='font-mono wrap-anywhere'>
            {previewData.models.join(', ')}
          </dd>
        </dl>

        <div className='flex items-start gap-2'>
          <Checkbox
            id='fingerprint-remove-requested'
            aria-label={t('Remove the requested model from this channel')}
            checked={removeRequested}
            onCheckedChange={(checked) => {
              const next = checked === true
              setRemoveRequested(next)
              if (mappingModel !== null) {
                preview.mutate({ model: mappingModel, remove: next })
              }
            }}
          />
          <Label
            htmlFor='fingerprint-remove-requested'
            className='text-muted-foreground text-sm leading-5 font-normal'
          >
            {t('Remove the requested model from this channel')}
          </Label>
        </div>

        {needsOverwrite ? (
          <div className='space-y-2 rounded-md border border-amber-500/40 bg-amber-500/5 p-2'>
            <p className='text-sm'>
              {t(
                'An existing mapping for {{model}} currently targets {{target}}.',
                {
                  model: previewData.detected_model,
                  target: previewData.previous_target ?? '-',
                }
              )}
            </p>
            <div className='flex items-start gap-2'>
              <Checkbox
                id='fingerprint-confirm-overwrite'
                aria-label={t(
                  'I understand this replaces the existing mapping'
                )}
                checked={confirmOverwrite}
                onCheckedChange={(checked) =>
                  setConfirmOverwrite(checked === true)
                }
              />
              <Label
                htmlFor='fingerprint-confirm-overwrite'
                className='text-muted-foreground text-sm leading-5 font-normal'
              >
                {t('I understand this replaces the existing mapping')}
              </Label>
            </div>
          </div>
        ) : null}
      </>
    )
  }

  let body: ReactNode
  const bankSummary = activeBank
    ? `${t('Reference bank')}: ${fingerprintBankSourceLabel(activeBank.source, t)} · ${fingerprintBankBuiltAt(activeBank.built_at, t)} · ${t('{{count}} models', { count: formatNumber(activeBank.model_count, locale) })}`
    : t('Current reference bank is unavailable')
  if (snapshots.isPending) {
    body = <LoadingState message={t('Loading...')} />
  } else if (snapshots.isError) {
    body = (
      <ErrorState
        icon={Waypoints}
        title={t('Failed to load model fingerprints')}
        description={getServerErrorMessage(snapshots.error)}
        onRetry={() => void snapshots.refetch()}
        className='min-h-[160px]'
      />
    )
  } else if (items.length === 0 && untestedModels.length === 0) {
    body = (
      <EmptyState
        icon={Fingerprint}
        title={t('No model fingerprints yet')}
        className='min-h-[120px] border'
      />
    )
  } else {
    body = (
      <ul className='flex min-w-0 flex-col gap-3'>
        {items.map((snapshot) => (
          <ModelFingerprintRow
            key={snapshot.model_name}
            snapshot={snapshot}
            locale={locale}
            canOperate={canOperate}
            canWrite={canWrite}
            recheckPendingModel={recheckPendingModel}
            activeBankSHA256={activeBankSHA256}
            onRecheck={(modelName) => recheck.mutate(modelName)}
            onSetMapping={openMapping}
          />
        ))}
        {untestedModels.map((modelName) => (
          <UntestedModelRow
            key={`untested-${modelName}`}
            modelName={modelName}
            canOperate={canOperate}
            recheckPendingModel={recheckPendingModel}
            onRecheck={(model) => recheck.mutate(model)}
          />
        ))}
      </ul>
    )
  }

  return (
    <section aria-label={t('Model fingerprints')} className='space-y-3'>
      <h3 className='text-muted-foreground text-xs font-semibold tracking-wider uppercase'>
        {t('Model fingerprints')}
      </h3>
      <p className='text-muted-foreground text-xs [overflow-wrap:anywhere]'>
        {bankSummary}
      </p>
      {body}
      <ConfirmDialog
        open={mappingModel !== null}
        onOpenChange={(open) => {
          if (!open) closeMapping()
        }}
        title={t('Preview model mapping')}
        desc={t(
          'Requests for the detected model will route to the upstream model this channel really serves.'
        )}
        confirmText={t('Apply mapping')}
        disabled={applyDisabled}
        isLoading={apply.isPending}
        handleConfirm={() => {
          if (mappingModel === null || previewData === undefined) return
          apply.mutate(
            {
              model: mappingModel,
              revision: previewData.revision,
              remove: removeRequested,
              overwrite: needsOverwrite ? confirmOverwrite : false,
            },
            { onSuccess: props.onMappingApplied }
          )
        }}
      >
        {mappingModel === null ? null : (
          <div className='space-y-3 px-1 text-sm'>
            {previewBody}
            {applyError ? (
              <p role='alert' className='text-destructive text-sm'>
                {applyError}
              </p>
            ) : null}
          </div>
        )}
      </ConfirmDialog>
    </section>
  )
}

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
import { Loader2, ShieldCheck, ShieldX, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import {
  getServerErrorMessage,
  getServerErrorSources,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  clearAudit,
  getAuditSettings,
  startAuditSegment,
  updateAuditRetention,
} from '../api'
import { resolveChainStatus } from '../lib/chain'
import { chainReasonLabel } from '../lib/labels'
import type { AuditSettings } from '../types'
import { AuditIpRecordingPolicy } from './audit-ip-recording-policy'
import { ChainStatusBadge } from './chain-status-badge'

function isRecord(value: unknown): value is Record<string, unknown> {
  return Boolean(value) && typeof value === 'object' && !Array.isArray(value)
}

function isNonNegativeInteger(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0
}

function isOptionalNonNegativeInteger(value: unknown): boolean {
  return value === undefined || isNonNegativeInteger(value)
}

type ValidatedAuditSettings = Omit<AuditSettings, 'record_ip_enabled'> & {
  record_ip_enabled?: boolean
}

function isAuditSettings(value: unknown): value is ValidatedAuditSettings {
  if (!isRecord(value) || !isRecord(value.chain)) return false
  const chain = value.chain
  return (
    isNonNegativeInteger(value.retention_days) &&
    isNonNegativeInteger(value.retention_min_days) &&
    isNonNegativeInteger(value.retention_max_days) &&
    value.retention_min_days <= value.retention_max_days &&
    value.retention_days >= value.retention_min_days &&
    value.retention_days <= value.retention_max_days &&
    (value.record_ip_enabled === undefined ||
      typeof value.record_ip_enabled === 'boolean') &&
    typeof chain.supported === 'boolean' &&
    typeof chain.verifiable === 'boolean' &&
    typeof chain.partial === 'boolean' &&
    isNonNegativeInteger(chain.verified_rows) &&
    isNonNegativeInteger(chain.total_rows) &&
    isNonNegativeInteger(chain.generation) &&
    isOptionalNonNegativeInteger(chain.legacy_rows) &&
    isOptionalNonNegativeInteger(chain.previous_key_rows) &&
    isOptionalNonNegativeInteger(chain.first_broken_seq) &&
    isOptionalNonNegativeInteger(chain.missing_to_seq) &&
    isOptionalNonNegativeInteger(chain.retained_from_seq) &&
    isOptionalNonNegativeInteger(chain.retained_to_seq) &&
    isOptionalNonNegativeInteger(chain.anchor_seq) &&
    (chain.reason === undefined || typeof chain.reason === 'string') &&
    (chain.broken_at_event_id === undefined ||
      typeof chain.broken_at_event_id === 'string')
  )
}

/**
 * Settings: retention, chain verification and destructive clear. Retention
 * and clear reuse the shared step-up dialog; the IP policy composes the
 * existing log settings form and its canonical option write path.
 */
export function AuditSettingsTab() {
  const { t, i18n } = useTranslation()
  // Interface language codes such as zhCN are not valid Intl locales, so every
  // formatter receives the normalized tag instead of the raw language.
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const role = useAuthStore((state) => state.auth.user?.role ?? 0)
  const isRoot = role >= ROLE.SUPER_ADMIN
  const verification = useSecureVerification()
  const query = useQuery({
    queryKey: ['security-audit-settings'],
    queryFn: async ({ signal }) => {
      const settings = await getAuditSettings(signal)
      if (!isAuditSettings(settings)) {
        throw new Error(t('Failed to load audit settings'))
      }
      return settings
    },
    retry: false,
  })
  const [retentionEdit, setRetentionEdit] = useState<{
    saved: number
    value: string
  } | null>(null)
  const [saving, setSaving] = useState(false)
  const [confirmClear, setConfirmClear] = useState(false)
  const [clearing, setClearing] = useState(false)
  const [cleared, setCleared] = useState<number | null>(null)
  const [startingSegment, setStartingSegment] = useState(false)

  if (query.isPending) {
    return (
      <div role='status' aria-label={t('Settings')} aria-busy='true'>
        <LoadingState />
      </div>
    )
  }
  if (query.isError) {
    return (
      <ErrorState
        title={t('Failed to load audit settings')}
        onRetry={() => void query.refetch()}
      />
    )
  }
  const settings = query.data
  const chain = settings.chain
  // The draft only applies to the saved value it was typed against, so a
  // refetch or a save replaces it without an effect writing state.
  const retention =
    retentionEdit && retentionEdit.saved === settings.retention_days
      ? retentionEdit.value
      : String(settings.retention_days)
  const resolved = resolveChainStatus(chain)
  const canStartSegment =
    isRoot &&
    chain.supported &&
    chain.reason === 'secret_changed' &&
    chain.generation > 0 &&
    (chain.anchor_seq ?? 0) > 0 &&
    resolved.state === 'unverified' &&
    !chain.partial
  const maximum = settings.retention_max_days
  const parsed = Number(retention)
  const retentionValid =
    retention.trim() !== '' &&
    Number.isInteger(parsed) &&
    parsed >= settings.retention_min_days &&
    parsed <= maximum

  const saveRetention = async () => {
    if (!retentionValid) return
    setSaving(true)
    try {
      const proof = await verification.requestVerification({
        scope: 'audit.retention',
        context: { retention_days: parsed },
        title: t('Change audit retention'),
        description: t(
          'Confirm your identity before changing how long audit records are kept.'
        ),
      })
      if (!proof) return
      const saved = await updateAuditRetention(parsed, proof.proof_token)
      setRetentionEdit({
        saved: saved.retention_days,
        value: String(saved.retention_days),
      })
      toast.success(t('Retention updated'))
      await queryClient.invalidateQueries({
        queryKey: ['security-audit-settings'],
      })
      await queryClient.invalidateQueries({ queryKey: ['security-audit-logs'] })
    } catch (error) {
      toast.error(
        error instanceof Error
          ? error.message
          : t('Failed to update audit retention')
      )
    } finally {
      setSaving(false)
    }
  }

  const runStartSegment = async () => {
    if (!canStartSegment || startingSegment) return
    setStartingSegment(true)
    try {
      const proof = await verification.requestVerification({
        scope: 'audit.segment.start',
        context: { generation: chain.generation },
        title: t('Start a new audit segment'),
        description: t(
          'Confirm your identity before starting a new audit segment.'
        ),
      })
      if (!proof) return
      await startAuditSegment(chain.generation, proof.proof_token)
      toast.success(t('New audit segment started'))
      await queryClient.invalidateQueries({
        predicate: (cachedQuery) =>
          Array.isArray(cachedQuery.queryKey) &&
          typeof cachedQuery.queryKey[0] === 'string' &&
          cachedQuery.queryKey[0].startsWith('security-audit-'),
      })
    } catch (error) {
      const segmentUnavailable = getServerErrorSources(error).some(
        (source) => source.code === 'AUDIT_SEGMENT_UNAVAILABLE'
      )
      if (segmentUnavailable) {
        await queryClient.invalidateQueries({
          predicate: (cachedQuery) =>
            Array.isArray(cachedQuery.queryKey) &&
            typeof cachedQuery.queryKey[0] === 'string' &&
            cachedQuery.queryKey[0].startsWith('security-audit-'),
        })
        toast.error(t('Audit chain state changed. Refresh and try again.'))
      } else {
        toast.error(
          getServerErrorMessage(error, t('Failed to start a new audit segment'))
        )
      }
    } finally {
      setStartingSegment(false)
    }
  }

  const runClear = async () => {
    setClearing(true)
    try {
      const proof = await verification.requestVerification({
        scope: 'audit.clear',
        title: t('Clear audit records'),
        description: t(
          'Confirm your identity before deleting every audit record.'
        ),
      })
      if (!proof) return
      const result = await clearAudit(proof.proof_token)
      setCleared(result.deleted)
      setConfirmClear(false)
      toast.success(t('Audit records cleared'))
      await queryClient.invalidateQueries()
    } catch (error) {
      toast.error(
        error instanceof Error
          ? error.message
          : t('Failed to clear audit records')
      )
    } finally {
      setClearing(false)
    }
  }

  return (
    <div className='space-y-3'>
      {/* The projection defaults to ON, so an older response without the
          field keeps the documented default instead of reading as disabled. */}
      <AuditIpRecordingPolicy
        recordIpEnabled={settings.record_ip_enabled !== false}
      />

      <section className='bg-card rounded-xl border p-3 sm:p-4'>
        <h3 className='text-sm font-semibold'>{t('Retention')}</h3>
        <p className='text-muted-foreground mt-1 text-xs'>
          {t(
            'Audit records older than this window are removed by the log cleanup task. 0 keeps every record.'
          )}
        </p>
        <div className='mt-3 flex flex-wrap items-end gap-2'>
          <label className='space-y-1 text-xs'>
            <span className='text-muted-foreground block font-medium'>
              {t('Retention days')}
            </span>
            <Input
              aria-label={t('Retention days')}
              type='number'
              min={settings.retention_min_days}
              max={maximum}
              step={1}
              className='h-8 w-32 text-sm'
              value={retention}
              disabled={!isRoot || saving}
              onChange={(event) =>
                setRetentionEdit({
                  saved: settings.retention_days,
                  value: event.target.value,
                })
              }
            />
          </label>
          <Button
            type='button'
            size='sm'
            disabled={!isRoot || !retentionValid || saving || !verification}
            onClick={() => void saveRetention()}
            className='gap-1'
          >
            {saving && <Loader2 className='size-3.5 animate-spin' />}
            {t('Save retention')}
          </Button>
          <span className='text-muted-foreground text-xs'>
            {t('Allowed range: {{min}}–{{max}} days', {
              min: settings.retention_min_days,
              max: formatNumber(maximum, locale),
            })}
          </span>
        </div>
        {!isRoot && (
          <p className='text-muted-foreground mt-2 text-xs'>
            {t('Only a root administrator can change retention.')}
          </p>
        )}
      </section>

      <section className='bg-card rounded-xl border p-3 sm:p-4'>
        <h3 className='flex items-center gap-2 text-sm font-semibold'>
          {t('Audit chain')}
          <ChainStatusBadge chain={chain} />
        </h3>
        <dl className='mt-3 grid gap-x-6 gap-y-1.5 text-xs sm:grid-cols-2'>
          <ChainRow
            label={t('Verified rows')}
            value={`${formatNumber(chain.verified_rows, locale)} / ${formatNumber(chain.total_rows, locale)}`}
          />
          <ChainRow
            label={t('Generation')}
            value={formatNumber(chain.generation, locale)}
          />
          {(resolved.firstBrokenSeq ?? 0) > 0 && (
            <ChainRow
              label={t('First broken sequence')}
              value={formatNumber(resolved.firstBrokenSeq ?? 0, locale)}
            />
          )}
          {(resolved.missingToSeq ?? 0) > 0 && (
            <ChainRow
              label={t('Missing up to sequence')}
              value={formatNumber(resolved.missingToSeq ?? 0, locale)}
            />
          )}
          {!!chain.retained_from_seq && (
            <ChainRow
              label={t('Retained sequence range')}
              value={`${chain.retained_from_seq} – ${chain.retained_to_seq ?? '—'}`}
            />
          )}
          {!!chain.anchor_seq && (
            <ChainRow
              label={t('Anchor sequence')}
              value={formatNumber(chain.anchor_seq, locale)}
            />
          )}
          {(chain.previous_key_rows ?? 0) > 0 && (
            <ChainRow
              label={t('Previous-key rows')}
              value={formatNumber(chain.previous_key_rows ?? 0, locale)}
            />
          )}
        </dl>
        {(resolved.reason || resolved.state !== 'verified') && (
          <p className='text-muted-foreground mt-2 text-xs'>
            {chainReasonLabel(resolved.reason, t) ||
              t('The chain is not verified for the current records.')}
          </p>
        )}
        {chain.reason === 'secret_changed' && resolved.state !== 'broken' && (
          <p className='text-muted-foreground mt-2 text-xs'>
            {t(
              'A signing-key change does not by itself mean the audit data was tampered with. Starting a new segment keeps existing rows; rows signed with the previous key remain stored but cannot be verified without that key.'
            )}
          </p>
        )}
        {(chain.previous_key_rows ?? 0) > 0 && (
          <p className='text-muted-foreground mt-2 text-xs'>
            {resolved.state === 'verified'
              ? t(
                  'Only the current segment is verified. {{count}} earlier rows remain stored but cannot be verified without the previous key.',
                  { count: formatNumber(chain.previous_key_rows ?? 0, locale) }
                )
              : t(
                  '{{count}} earlier rows signed with the previous key remain stored but cannot be verified without that key.',
                  { count: formatNumber(chain.previous_key_rows ?? 0, locale) }
                )}
          </p>
        )}
        {!chain.supported && (
          <p className='text-muted-foreground mt-2 text-xs'>
            {t('This log database cannot verify the audit chain.')}
          </p>
        )}
        {canStartSegment && (
          <div className='mt-3 space-y-2'>
            <Button
              type='button'
              size='sm'
              disabled={startingSegment || !verification}
              onClick={() => void runStartSegment()}
              className='gap-1'
            >
              {startingSegment ? (
                <Loader2 className='size-3.5 animate-spin' />
              ) : (
                <ShieldCheck className='size-3.5' />
              )}
              {t('Start a new audit segment')}
            </Button>
            <p className='text-muted-foreground text-xs'>
              {t(
                'This starts a new signing segment without deleting old audit rows. The previous segment cannot be verified without its signing key.'
              )}
            </p>
          </div>
        )}
        {!isRoot &&
          resolved.state === 'unverified' &&
          chain.reason === 'secret_changed' && (
            <p className='text-muted-foreground mt-2 text-xs'>
              {t('Only a root administrator can start a new audit segment.')}
            </p>
          )}
      </section>

      <section className='border-destructive/40 bg-card rounded-xl border p-3 sm:p-4'>
        <h3 className='text-destructive flex items-center gap-1.5 text-sm font-semibold'>
          <ShieldX className='size-4' />
          {t('Clear audit records')}
        </h3>
        <p className='text-muted-foreground mt-1 text-xs'>
          {t(
            'Deletes every audit record and keeps one clear marker so the deletion itself stays auditable. This cannot be undone.'
          )}
        </p>
        <Button
          type='button'
          variant='destructive'
          size='sm'
          className='mt-3 gap-1'
          disabled={!isRoot || clearing}
          onClick={() => setConfirmClear(true)}
        >
          {clearing ? (
            <Loader2 className='size-3.5 animate-spin' />
          ) : (
            <Trash2 className='size-3.5' />
          )}
          {t('Clear audit records')}
        </Button>
        {!isRoot && (
          <p className='text-muted-foreground mt-2 text-xs'>
            {t('Only a root administrator can clear audit records.')}
          </p>
        )}
        {cleared != null && (
          <div role='status' className='mt-2 space-y-0.5 text-xs'>
            <p className='font-medium'>{t('Audit records cleared')}</p>
            <p className='text-muted-foreground'>
              {t('{{count}} records deleted', {
                count: formatNumber(cleared, locale),
              })}
            </p>
          </div>
        )}
      </section>

      <ConfirmDialog
        open={confirmClear}
        onOpenChange={setConfirmClear}
        title={t('Clear audit records')}
        desc={t(
          'Every audit record is deleted and a clear marker is kept. This cannot be undone.'
        )}
        confirmText={t('Clear audit records')}
        destructive
        isLoading={clearing}
        handleConfirm={() => void runClear()}
      />

      {verification.isActive && (
        <SecureVerificationDialog {...verification.dialogProps} />
      )}
    </div>
  )
}

function ChainRow(props: { label: string; value: string }) {
  return (
    <div className='flex min-w-0 items-baseline justify-between gap-2'>
      <dt className='text-muted-foreground shrink-0'>{props.label}</dt>
      <dd className='min-w-0 truncate font-mono tabular-nums'>{props.value}</dd>
    </div>
  )
}

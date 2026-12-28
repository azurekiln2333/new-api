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
import {
  Archive,
  Download,
  History,
  Loader2,
  RefreshCw,
  RotateCcw,
  Trash2,
} from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { toIntlLocale } from '@/i18n/languages'
import { formatBytes, formatNumber, formatTimestamp } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  cleanupOpsBackups,
  createOpsBackup,
  deleteOpsBackup,
  downloadOpsBackup,
  getOpsBackup,
  listOpsBackups,
  restoreOpsBackup,
  updateOpsBackupRetention,
  type OpsBackupDetail,
  type OpsBackupRecord,
} from './api'

function backupStatusVariant(
  status: string
): 'success' | 'warning' | 'danger' | 'neutral' {
  switch (status) {
    case 'completed':
      return 'success'
    case 'running':
      return 'warning'
    case 'failed':
      return 'danger'
    default:
      return 'neutral'
  }
}

function restoreStatusVariant(
  status: string
): 'success' | 'warning' | 'danger' | 'neutral' {
  switch (status) {
    case 'completed':
      return 'success'
    case 'running':
      return 'warning'
    case 'failed':
      return 'danger'
    default:
      return 'neutral'
  }
}
// The server stores and returns only fixed state codes for failed backups
// and restores; the UI maps them to translated sentences, so driver text,
// directories and archive content never reach the page.
const BACKUP_STATE_LABELS: Record<string, string> = {
  checksum_mismatch: 'Checksum mismatch',
  unsupported_version: 'Unsupported archive version',
  incompatible_schema: 'Incompatible schema version',
  tampered: 'Archive is corrupt',
  corrupt: 'Archive is corrupt',
  password_required: 'Backup password required',
  password_wrong: 'Backup password is wrong',
  key_not_configured: 'Backup key not configured',
  key_file_missing: 'Backup key file missing',
  key_mismatch: 'Backup key mismatch',
  key_invalid: 'Backup key invalid',
  missing: 'Backup archive missing',
  unreadable: 'Backup archive unreadable',
  OPS_BACKUP_KEY_NOT_CONFIGURED: 'Backup key not configured',
  OPS_BACKUP_LOCKED: 'Another global operation is running',
  OPS_BACKUP_NOT_READY: 'Backup is not ready to restore',
  OPS_BACKUP_RESTORE_RUNNING: 'A restore is already running',
  OPS_BACKUP_INVALID: 'Invalid backup parameters',
  OPS_BACKUP_EXPORT_FAILED: 'Backup export failed',
  OPS_BACKUP_STORAGE: 'Backup storage is unavailable',
  OPS_BACKUP_RESTORE_FAILED: 'Restore failed',
  OPS_BACKUP_SNAPSHOT_FAILED: 'Safety snapshot failed',
  OPS_BACKUP_SNAPSHOT_UNREADABLE: 'Safety snapshot is not readable',
  OPS_BACKUP_RESTORE_BUSY: 'A restore is already running',
  OPS_BACKUP_STATE_UNVERIFIED: 'Restore state could not be verified',
  OPS_BACKUP_UNSUPPORTED_VERSION: 'Unsupported archive version',
  OPS_BACKUP_CLEANUP_INCOMPLETE: 'Cleanup did not finish',
}

function backupErrorLabel(code: string, translate: (key: string) => string) {
  const key =
    BACKUP_STATE_LABELS[code] ||
    BACKUP_STATE_LABELS[code.split('_').slice(0, 4).join('_')]
  return key ? translate(key) : translate('Operation failed')
}

// The server reports a running maintenance operation only by its fixed reason
// code; the UI maps each code to a translated sentence so the page never shows
// the raw `backup_create`-style identifier.
const ACTIVE_OPERATION_REASON_LABELS: Record<string, string> = {
  backup_create: 'A backup is being created',
  backup_restore: 'A backup is being restored',
  backup_cleanup: 'Expired backups are being cleaned up',
}

/**
 * Backup and restore console. Every action is a root-only browser action that
 * consumes a fresh proof bound to the exact archive id (or day value); the
 * page never receives archive bytes except through the proof-protected
 * download.
 */
export function OpsBackupPage() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const role = useAuthStore((state) => state.auth.user?.role ?? 0)
  const isRoot = role >= ROLE.SUPER_ADMIN
  const verification = useSecureVerification()

  const query = useQuery({
    queryKey: ['ops-backups'],
    queryFn: ({ signal }) => listOpsBackups(signal),
    enabled: isRoot,
    retry: false,
    // While a maintenance operation runs, re-read the status every 5 seconds
    // so the notice disappears as soon as the operation ends.
    refetchInterval: (queryState) =>
      queryState.state.data?.active_operation ? 5000 : false,
  })

  const [retention, setRetention] = useState('')
  const [savingRetention, setSavingRetention] = useState(false)
  const [creating, setCreating] = useState(false)
  const [cleaning, setCleaning] = useState(false)
  const [busyId, setBusyId] = useState<string | null>(null)
  const [confirmClear, setConfirmClear] = useState(false)
  const [restoreTarget, setRestoreTarget] = useState<OpsBackupRecord | null>(
    null
  )
  const [restoreConfirmText, setRestoreConfirmText] = useState('')
  const [deleteTarget, setDeleteTarget] = useState<OpsBackupRecord | null>(null)
  const [detail, setDetail] = useState<OpsBackupDetail | null>(null)
  const [detailId, setDetailId] = useState<string | null>(null)

  useEffect(() => {
    if (query.data) setRetention(String(query.data.retention_days))
  }, [query.data])

  if (!isRoot) {
    return (
      <SectionPageLayout fixedContent>
        <SectionPageLayout.Title>
          {t('Backup & Restore')}
        </SectionPageLayout.Title>
        <SectionPageLayout.Content>
          <EmptyState
            icon={Archive}
            title={t('Root access required')}
            description={t(
              'Only the root administrator can manage system backups.'
            )}
          />
        </SectionPageLayout.Content>
      </SectionPageLayout>
    )
  }

  const refresh = () =>
    queryClient.invalidateQueries({ queryKey: ['ops-backups'] })

  const createBackup = async () => {
    setCreating(true)
    try {
      const parsed = Number(retention)
      const overrideDays =
        retention.trim() !== '' && Number.isInteger(parsed) && parsed >= 0
          ? parsed
          : undefined
      // The creation proof binds the retention value the server will apply:
      // an explicit override, or the configured retention shown in the form.
      const retentionDays =
        overrideDays ??
        query.data?.retention_days ??
        query.data?.default_retention_days ??
        30
      const proof = await verification.requestVerification({
        scope: 'ops.backup.create',
        context: { retention_days: retentionDays },
        title: t('Create backup'),
        description: t(
          'Confirm your identity before creating a full backup of the primary database.'
        ),
      })
      if (!proof) return
      await createOpsBackup(overrideDays, proof.proof_token)
      toast.success(t('Backup created'))
      await refresh()
    } catch (error) {
      toast.error(error instanceof Error ? error.message : t('Backup failed'))
    } finally {
      setCreating(false)
    }
  }

  const downloadBackup = async (record: OpsBackupRecord) => {
    setBusyId(record.id)
    try {
      const proof = await verification.requestVerification({
        scope: 'ops.backup.download',
        context: { backup_id: record.id },
        title: t('Download backup'),
        description: t(
          'Confirm your identity before downloading this backup archive. The archive keeps stored credential values.'
        ),
      })
      if (!proof) return
      await downloadOpsBackup(record.id, proof.proof_token)
      toast.success(t('Download started'))
    } catch (error) {
      toast.error(
        error instanceof Error ? error.message : t('Failed to download backup')
      )
    } finally {
      setBusyId(null)
    }
  }

  const runRestore = async () => {
    const record = restoreTarget
    if (!record || restoreConfirmText.trim() !== record.id) return
    setBusyId(record.id)
    try {
      const proof = await verification.requestVerification({
        scope: 'ops.backup.restore',
        context: { backup_id: record.id },
        title: t('Restore backup'),
        description: t(
          'Confirm your identity before restoring this backup. The current database is replaced and a safety snapshot is created first.'
        ),
      })
      if (!proof) return
      const result = await restoreOpsBackup(record.id, proof.proof_token)
      toast.success(
        t('Backup restored. Safety snapshot: {{id}}', {
          id: result.snapshot_id,
        })
      )
      setRestoreTarget(null)
      setRestoreConfirmText('')
      await refresh()
    } catch (error) {
      toast.error(error instanceof Error ? error.message : t('Restore failed'))
    } finally {
      setBusyId(null)
    }
  }

  const runDelete = async () => {
    const record = deleteTarget
    if (!record) return
    setBusyId(record.id)
    try {
      const proof = await verification.requestVerification({
        scope: 'ops.backup.delete',
        context: { backup_id: record.id },
        title: t('Delete backup'),
        description: t(
          'Confirm your identity before deleting this backup archive.'
        ),
      })
      if (!proof) return
      await deleteOpsBackup(record.id, proof.proof_token)
      toast.success(t('Backup deleted'))
      setDeleteTarget(null)
      await refresh()
    } catch (error) {
      toast.error(
        error instanceof Error ? error.message : t('Failed to delete backup')
      )
    } finally {
      setBusyId(null)
    }
  }

  const runCleanup = async () => {
    setCleaning(true)
    try {
      const proof = await verification.requestVerification({
        scope: 'ops.backup.delete',
        context: { backup_id: 'cleanup-all' },
        title: t('Clean up expired backups'),
        description: t(
          'Confirm your identity before deleting every backup whose retention has expired.'
        ),
      })
      if (!proof) return
      const result = await cleanupOpsBackups(proof.proof_token)
      toast.success(
        t('Removed {{count}} expired backups', {
          count: formatNumber(result.removed_count, locale),
        })
      )
      setConfirmClear(false)
      await refresh()
    } catch (error) {
      toast.error(
        error instanceof Error
          ? error.message
          : t('Failed to clean up expired backups')
      )
    } finally {
      setCleaning(false)
    }
  }

  const saveRetention = async () => {
    const parsed = Number(retention)
    if (
      retention.trim() === '' ||
      !Number.isInteger(parsed) ||
      parsed < 0 ||
      parsed > (query.data?.retention_max_days ?? 3650)
    ) {
      return
    }
    setSavingRetention(true)
    try {
      const proof = await verification.requestVerification({
        scope: 'ops.backup.retention',
        context: { retention_days: parsed },
        title: t('Change backup retention'),
        description: t(
          'Confirm your identity before changing how long backup archives are kept.'
        ),
      })
      if (!proof) return
      const saved = await updateOpsBackupRetention(parsed, proof.proof_token)
      setRetention(String(saved.retention_days))
      toast.success(t('Retention updated'))
      await refresh()
    } catch (error) {
      toast.error(
        error instanceof Error
          ? error.message
          : t('Failed to update backup retention')
      )
    } finally {
      setSavingRetention(false)
    }
  }

  // The detail dialog asks the server to authenticate the archive and return
  // its manifest, so the page can show the integrity proof without ever
  // receiving archive bytes.
  const openDetail = async (record: OpsBackupRecord) => {
    setDetailId(record.id)
    setDetail(null)
    try {
      const loaded = await getOpsBackup(record.id)
      setDetail(loaded)
    } catch {
      setDetail({ backup: record })
    }
  }

  const retry = () => {
    void query.refetch()
  }

  return (
    <>
      <SectionPageLayout>
        <SectionPageLayout.Title>
          {t('Backup & Restore')}
        </SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='gap-1'
            disabled={query.isPending}
            onClick={() => void query.refetch()}
          >
            <RefreshCw className='size-3.5' />
            {t('Refresh')}
          </Button>
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='gap-1'
            disabled={creating}
            onClick={() => void createBackup()}
          >
            {creating ? (
              <Loader2 className='size-3.5 animate-spin' />
            ) : (
              <Archive className='size-3.5' />
            )}
            {t('Create backup')}
          </Button>
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <div className='space-y-3'>
            <Alert>
              <Archive />
              <AlertTitle>{t('Backups cover the primary database')}</AlertTitle>
              <AlertDescription>
                {t(
                  'A backup stores a portable logical copy of the primary database. Restoring replaces the current data and creates a safety snapshot of it first. The log database is restored separately by the database administrator.'
                )}
              </AlertDescription>
            </Alert>

            {query.isPending && (
              <div role='status' aria-label={t('Loading')} aria-busy='true'>
                <LoadingState />
              </div>
            )}

            {query.isError && (
              <ErrorState title={t('Failed to load backups')} onRetry={retry} />
            )}

            {query.data && (
              <>
                <section className='bg-card rounded-xl border p-3 sm:p-4'>
                  <h3 className='text-sm font-semibold'>{t('Retention')}</h3>
                  <p className='text-muted-foreground mt-1 text-xs'>
                    {t(
                      'Completed backups older than this window are removed by the expired-backup cleanup. 0 keeps backups until you delete them.'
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
                        min={0}
                        max={query.data.retention_max_days}
                        step={1}
                        className='h-8 w-32 text-sm'
                        value={retention}
                        disabled={savingRetention}
                        onChange={(event) => setRetention(event.target.value)}
                      />
                    </label>
                    <Button
                      type='button'
                      size='sm'
                      disabled={
                        savingRetention ||
                        !verification ||
                        retention.trim() === '' ||
                        !Number.isInteger(Number(retention)) ||
                        Number(retention) < 0 ||
                        Number(retention) > query.data.retention_max_days
                      }
                      onClick={() => void saveRetention()}
                      className='gap-1'
                    >
                      {savingRetention && (
                        <Loader2 className='size-3.5 animate-spin' />
                      )}
                      {t('Save retention')}
                    </Button>
                    <Button
                      type='button'
                      variant='destructive'
                      size='sm'
                      className='gap-1'
                      disabled={cleaning}
                      onClick={() => setConfirmClear(true)}
                    >
                      <Trash2 className='size-3.5' />
                      {t('Clean up expired backups')}
                    </Button>
                    <span className='text-muted-foreground text-xs'>
                      {t(
                        '0 keeps backups until deleted. Maximum {{max}} days.',
                        {
                          max: formatNumber(
                            query.data.retention_max_days,
                            locale
                          ),
                        }
                      )}
                    </span>
                  </div>
                  {query.data.active_operation && (
                    <p className='text-muted-foreground mt-2 text-xs'>
                      {t(
                        ACTIVE_OPERATION_REASON_LABELS[
                          query.data.active_operation.reason
                        ] ?? 'A maintenance operation is running'
                      )}
                    </p>
                  )}
                </section>

                {query.data.items.length === 0 ? (
                  <EmptyState
                    icon={Archive}
                    title={t('No backups yet')}
                    description={t(
                      'Create a backup before making large changes so you can restore the database later.'
                    )}
                  />
                ) : (
                  <div className='bg-card overflow-x-auto rounded-xl border'>
                    <table className='w-full text-left text-xs'>
                      <thead className='text-muted-foreground border-b'>
                        <tr>
                          <th className='px-3 py-2 font-medium'>
                            {t('Backup')}
                          </th>
                          <th className='px-3 py-2 font-medium'>
                            {t('Status')}
                          </th>
                          <th className='px-3 py-2 font-medium'>{t('Size')}</th>
                          <th className='px-3 py-2 font-medium'>
                            {t('Created')}
                          </th>
                          <th className='px-3 py-2 font-medium'>
                            {t('Expires')}
                          </th>
                          <th className='px-3 py-2 text-right font-medium'>
                            {t('Actions')}
                          </th>
                        </tr>
                      </thead>
                      <tbody>
                        {query.data.items.map((record) => (
                          <tr
                            key={record.id}
                            className='border-b last:border-b-0'
                          >
                            <td className='px-3 py-2 align-top'>
                              <div className='font-mono break-all'>
                                {record.id}
                              </div>
                              {(record.triggered_by === 'safety' ||
                                record.triggered_by === 'pre_restore' ||
                                record.triggered_by ===
                                  'pre_restore_snapshot') && (
                                <StatusBadge
                                  label={t('Pre-restore safety snapshot')}
                                  variant='info'
                                  copyable={false}
                                  className='mt-1'
                                />
                              )}
                              {record.error_message && (
                                <div className='text-destructive mt-1 max-w-xs break-words'>
                                  {backupErrorLabel(record.error_message, t)}
                                </div>
                              )}
                              {record.restore_error && (
                                <div className='text-destructive mt-1 max-w-xs break-words'>
                                  {backupErrorLabel(record.restore_error, t)}
                                </div>
                              )}
                            </td>
                            <td className='px-3 py-2 align-top'>
                              <div className='flex flex-col items-start gap-1'>
                                <StatusBadge
                                  label={record.status}
                                  variant={backupStatusVariant(record.status)}
                                  copyable={false}
                                />
                                {record.restore_status && (
                                  <StatusBadge
                                    label={t('Restore: {{status}}', {
                                      status: record.restore_status,
                                    })}
                                    variant={restoreStatusVariant(
                                      record.restore_status
                                    )}
                                    copyable={false}
                                  />
                                )}
                              </div>
                            </td>
                            <td className='px-3 py-2 align-top tabular-nums'>
                              {formatBytes(record.size_bytes, locale)}
                            </td>
                            <td className='px-3 py-2 align-top'>
                              {formatTimestamp(record.started_at)}
                            </td>
                            <td className='px-3 py-2 align-top'>
                              {record.expires_at > 0
                                ? formatTimestamp(record.expires_at)
                                : t('Never')}
                            </td>
                            <td className='px-3 py-2 align-top'>
                              <div className='flex justify-end gap-1'>
                                <Button
                                  type='button'
                                  variant='outline'
                                  size='sm'
                                  className='gap-1'
                                  disabled={detailId === record.id}
                                  onClick={() => void openDetail(record)}
                                >
                                  <History className='size-3.5' />
                                  {t('Inspect backup')}
                                </Button>
                                <Button
                                  type='button'
                                  variant='outline'
                                  size='sm'
                                  className='gap-1'
                                  disabled={
                                    record.status !== 'completed' ||
                                    busyId === record.id
                                  }
                                  onClick={() => void downloadBackup(record)}
                                >
                                  <Download className='size-3.5' />
                                  {t('Download')}
                                </Button>
                                <Button
                                  type='button'
                                  variant='outline'
                                  size='sm'
                                  className='gap-1'
                                  disabled={
                                    record.status !== 'completed' ||
                                    record.restore_status === 'running' ||
                                    busyId === record.id
                                  }
                                  onClick={() => {
                                    setRestoreTarget(record)
                                    setRestoreConfirmText('')
                                  }}
                                >
                                  <RotateCcw className='size-3.5' />
                                  {t('Restore')}
                                </Button>
                                <Button
                                  type='button'
                                  variant='destructive'
                                  size='sm'
                                  className='gap-1'
                                  disabled={
                                    record.restore_status === 'running' ||
                                    busyId === record.id
                                  }
                                  onClick={() => setDeleteTarget(record)}
                                >
                                  <Trash2 className='size-3.5' />
                                  {t('Delete')}
                                </Button>
                              </div>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </>
            )}
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>

      <ConfirmDialog
        open={confirmClear}
        onOpenChange={setConfirmClear}
        title={t('Clean up expired backups')}
        desc={t(
          'Every backup whose retention has expired is deleted, including its archive file. Backups still in use are skipped. This cannot be undone.'
        )}
        confirmText={t('Clean up expired backups')}
        destructive
        isLoading={cleaning}
        handleConfirm={() => void runCleanup()}
      />

      <ConfirmDialog
        open={restoreTarget !== null}
        onOpenChange={(open) => {
          if (!open) {
            setRestoreTarget(null)
            setRestoreConfirmText('')
          }
        }}
        title={t('Restore backup')}
        desc={
          restoreTarget
            ? t(
                'Restoring replaces the current primary database with this backup. A safety snapshot of the current data is created first. Type the backup ID to confirm.'
              )
            : ''
        }
        confirmText={t('Restore')}
        disabled={
          restoreTarget === null ||
          restoreConfirmText.trim() !== restoreTarget.id
        }
        destructive
        isLoading={restoreTarget !== null && busyId === restoreTarget.id}
        handleConfirm={() => void runRestore()}
      >
        {restoreTarget && (
          <div className='space-y-2'>
            <p className='font-mono text-xs break-all'>{restoreTarget.id}</p>
            <Input
              aria-label={t('Type the backup ID to confirm')}
              placeholder={t('Type the backup ID to confirm')}
              value={restoreConfirmText}
              onChange={(event) => setRestoreConfirmText(event.target.value)}
            />
          </div>
        )}
      </ConfirmDialog>

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title={t('Delete backup')}
        desc={
          deleteTarget
            ? t(
                'Deletes the record and its archive file. This cannot be undone.'
              )
            : ''
        }
        confirmText={t('Delete')}
        destructive
        isLoading={deleteTarget !== null && busyId === deleteTarget.id}
        handleConfirm={() => void runDelete()}
      />

      <Dialog
        open={detailId !== null}
        onOpenChange={(open) => {
          if (!open) {
            setDetailId(null)
            setDetail(null)
          }
        }}
      >
        <DialogContent className='max-h-[80vh] max-w-2xl overflow-y-auto'>
          <DialogHeader>
            <DialogTitle>{t('Backup detail')}</DialogTitle>
            <DialogDescription className='font-mono break-all'>
              {detailId ?? ''}
            </DialogDescription>
          </DialogHeader>
          {detail === null ? (
            <div role='status' aria-label={t('Loading')} aria-busy='true'>
              <LoadingState />
            </div>
          ) : (
            <div className='space-y-4 text-xs'>
              <div className='space-y-1'>
                <h3 className='text-sm font-semibold'>
                  {t('Archive verification')}
                </h3>
                <p>
                  {detail.manifest
                    ? t(
                        'The archive authenticated and its manifest was verified.'
                      )
                    : t('Could not verify the archive')}
                </p>
                <p className='text-muted-foreground'>
                  {t('Integrity proof')}:{' '}
                  <span className='font-mono break-all'>
                    {detail.backup.sha256 || t('Not available')}
                  </span>
                </p>
                {detail.backup.error_message && (
                  <p className='text-destructive'>
                    {backupErrorLabel(detail.backup.error_message, t)}
                  </p>
                )}
              </div>
              <div className='space-y-1'>
                <h3 className='text-sm font-semibold'>
                  {t('Archive manifest')}
                </h3>
                {detail.manifest ? (
                  <>
                    <p className='text-muted-foreground'>
                      {t('Tables and rows')}:{' '}
                      {formatNumber(detail.manifest.table_count, locale)} /{' '}
                      {formatNumber(detail.manifest.row_count, locale)}
                    </p>
                    <div className='max-h-64 overflow-y-auto rounded border'>
                      <table className='w-full text-left'>
                        <thead className='text-muted-foreground border-b'>
                          <tr>
                            <th className='px-2 py-1 font-medium'>
                              {t('Table')}
                            </th>
                            <th className='px-2 py-1 text-right font-medium'>
                              {t('Rows')}
                            </th>
                          </tr>
                        </thead>
                        <tbody>
                          {detail.manifest.tables.map((table) => (
                            <tr
                              key={table.name}
                              className='border-b last:border-b-0'
                            >
                              <td className='px-2 py-1 font-mono'>
                                {table.name}
                              </td>
                              <td className='px-2 py-1 text-right tabular-nums'>
                                {formatNumber(table.rows, locale)}
                              </td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  </>
                ) : (
                  <p className='text-muted-foreground'>
                    {t('No archive manifest is available.')}
                  </p>
                )}
              </div>
            </div>
          )}
        </DialogContent>
      </Dialog>

      {verification.isActive && (
        <SecureVerificationDialog {...verification.dialogProps} />
      )}
    </>
  )
}

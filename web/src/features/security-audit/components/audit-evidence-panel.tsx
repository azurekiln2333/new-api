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
*/
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, Loader2, ShieldAlert, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { downloadBlob } from '@/lib/download'
import { formatTimestamp } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  decodeAuditEvidenceBody,
  deleteAuditEvidence,
  getAuditEvidence,
} from '../api'
import type { AuditEvidence } from '../types'

export function AuditEvidencePanel(props: { requestId: string }) {
  const { t } = useTranslation()
  const role = useAuthStore((state) => state.auth.user?.role ?? 0)
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  const isRoot = role >= ROLE.SUPER_ADMIN && Boolean(sessionId)
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const [open, setOpen] = useState(false)
  const [confirmDelete, setConfirmDelete] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const query = useQuery({
    queryKey: ['security-audit-evidence', props.requestId, sessionId, isRoot],
    queryFn: ({ signal }) => getAuditEvidence(props.requestId, signal),
    enabled: isRoot && open,
    retry: false,
    staleTime: 0,
    gcTime: 0,
    meta: { errorToast: false },
  })

  if (!isRoot) return null

  const evidence = query.data
  const downloadEvidence = () => {
    if (!evidence?.body_available) return
    const bytes = decodeAuditEvidenceBody(evidence)
    downloadBlob(
      `audit-evidence-${encodeURIComponent(evidence.request_id)}.bin`,
      new Blob([bytes.slice().buffer], { type: 'application/octet-stream' })
    )
  }

  const runDelete = async () => {
    setDeleting(true)
    try {
      const proof = await verification.requestVerification({
        scope: 'audit.evidence.delete',
        context: { request_id: props.requestId },
        title: t('Delete retained evidence'),
        description: t(
          'Confirm your identity before deleting this retained audit evidence.'
        ),
      })
      if (!proof) return
      await deleteAuditEvidence(props.requestId, proof.proof_token)
      setConfirmDelete(false)
      await queryClient.invalidateQueries({
        queryKey: ['security-audit-evidence', props.requestId],
      })
      toast.success(t('Retained evidence deleted'))
    } catch (error) {
      toast.error(error instanceof Error ? error.message : t('Failed to delete audit evidence'))
    } finally {
      setDeleting(false)
    }
  }

  return (
    <section className='space-y-2 rounded-xl border border-destructive/40 bg-card p-3'>
      <div className='flex min-w-0 flex-wrap items-center justify-between gap-2'>
        <div className='flex min-w-0 items-center gap-2'>
          <ShieldAlert className='text-destructive size-4 shrink-0' aria-hidden='true' />
          <h3 className='text-sm font-semibold'>{t('Retained audit evidence')}</h3>
          <StatusBadge label={t('Root only')} variant='danger' size='sm' copyable={false} />
        </div>
        <Button type='button' variant='outline' size='sm' onClick={() => setOpen((value) => !value)}>
          {open ? t('Hide evidence') : t('Open retained evidence')}
        </Button>
      </div>
      {open && query.isPending && <LoadingState inline size='sm' message={t('Loading retained evidence...')} />}
      {open && query.isError && <ErrorState title={t('Failed to load retained evidence')} onRetry={() => void query.refetch()} />}
      {open && query.isSuccess && !evidence && (
        <p className='text-muted-foreground text-xs'>{t('No retained evidence')}</p>
      )}
      {open && query.isSuccess && evidence && (
        <EvidenceBody
          evidence={evidence}
          onDownload={downloadEvidence}
          onDelete={() => setConfirmDelete(true)}
          deleting={deleting}
        />
      )}
      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title={t('Delete retained evidence')}
        desc={t('This permanently removes the independently retained request evidence and records the deletion in the audit log.')}
        confirmText={t('Delete evidence')}
        destructive
        isLoading={deleting}
        handleConfirm={() => void runDelete()}
      />
      {verification.isActive && <SecureVerificationDialog {...verification.dialogProps} />}
    </section>
  )
}

function EvidenceBody(props: {
  evidence: AuditEvidence
  onDownload: () => void
  onDelete: () => void
  deleting: boolean
}) {
  const { t } = useTranslation()
  return (
    <div className='space-y-3 text-xs'>
      <div className='grid gap-1 sm:grid-cols-2'>
        <EvidenceField label={t('Request ID')} value={props.evidence.request_id} mono />
        <EvidenceField label={t('Created')} value={formatTimestamp(props.evidence.created_at)} />
        <EvidenceField label={t('User')} value={`${props.evidence.username} (#${props.evidence.user_id})`} />
        <EvidenceField label={t('Token')} value={`${props.evidence.token_name} (#${props.evidence.token_id})`} />
        <EvidenceField label={t('Model')} value={props.evidence.model_name} />
        <EvidenceField label={t('Channel')} value={String(props.evidence.channel_id)} />
        <EvidenceField label={t('IP')} value={props.evidence.ip} mono />
        <EvidenceField label={t('Route')} value={`${props.evidence.method} ${props.evidence.route}`} mono />
        <EvidenceField label={t('Reason')} value={props.evidence.reason} />
        <EvidenceField label={t('SHA-256')} value={props.evidence.sha256} mono />
      </div>
      <div className='flex flex-wrap gap-2'>
        <Button type='button' size='sm' variant='outline' disabled={!props.evidence.body_available} onClick={props.onDownload}>
          <Download className='size-3.5' aria-hidden='true' />
          {t('Download evidence')}
        </Button>
        <Button type='button' size='sm' variant='destructive' disabled={props.deleting} onClick={props.onDelete}>
          {props.deleting ? <Loader2 className='size-3.5 animate-spin' /> : <Trash2 className='size-3.5' aria-hidden='true' />}
          {t('Delete evidence')}
        </Button>
      </div>
      {!props.evidence.body_available && <p className='text-muted-foreground'>{t('The retained request body is unavailable.')}</p>}
      {props.evidence.body_available && <pre className='bg-muted/30 max-h-80 overflow-auto rounded border p-2 font-mono text-[11px] whitespace-pre-wrap break-all'>{new TextDecoder().decode(decodeAuditEvidenceBody(props.evidence))}</pre>}
      <div className='space-y-1'>
        <h4 className='font-medium'>{t('Request headers')}</h4>
        <pre className='bg-muted/30 max-h-40 overflow-auto rounded border p-2 font-mono text-[11px] whitespace-pre-wrap break-all'>{JSON.stringify(props.evidence.headers, null, 2)}</pre>
      </div>
    </div>
  )
}

function EvidenceField(props: { label: string; value: string; mono?: boolean }) {
  return <div className='flex min-w-0 items-baseline gap-2'><span className='text-muted-foreground shrink-0'>{props.label}</span><span className={props.mono ? 'min-w-0 break-all font-mono' : 'min-w-0 break-words'}>{props.value}</span></div>
}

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
import { Loader2, Plus, Trash2 } from 'lucide-react'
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
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { sha256Hex } from '@/lib/sha256'
import { useAuthStore } from '@/stores/auth-store'

import { admitPrehash, clearPrehash, deletePrehash, listPrehash } from '../api'
import type { PrehashEntry, PrehashPage } from '../types'

const PREHASH_PAGE_SIZE = 20
// Go's strings.TrimSpace set. String.trim differs: it keeps U+0085 and drops
// U+FEFF, which would bind the proof to another digest.
const SERVER_TRIM_PATTERN =
  /^[\t-\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]+|[\t-\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]+$/g

function isPrehashEntry(value: unknown): value is PrehashEntry {
  if (!value || typeof value !== 'object') return false
  const entry = value as Record<string, unknown>
  return (
    typeof entry.hash === 'string' &&
    typeof entry.preview === 'string' &&
    typeof entry.category === 'string' &&
    typeof entry.source === 'string' &&
    typeof entry.rune_len === 'number' &&
    typeof entry.created_at === 'number'
  )
}

function isPrehashPage(value: unknown): value is PrehashPage {
  if (!value || typeof value !== 'object') return false
  const page = value as Record<string, unknown>
  return (
    Array.isArray(page.items) &&
    page.items.every(isPrehashEntry) &&
    typeof page.total === 'number' &&
    typeof page.page === 'number'
  )
}

/**
 * C4: the global prehash block list. Each write is a root action behind the
 * shared step-up dialog; list, delete and clear bind their proof to the exact
 * target the server stores.
 */
export function AuditPrehashTab() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const role = useAuthStore((state) => state.auth.user?.role ?? 0)
  const isRoot = role >= ROLE.SUPER_ADMIN
  const verification = useSecureVerification()
  const [page, setPage] = useState(1)
  const [deleteTarget, setDeleteTarget] = useState<PrehashEntry | null>(null)
  const [deleting, setDeleting] = useState(false)
  const [clearConfirm, setClearConfirm] = useState(false)
  const [clearing, setClearing] = useState(false)
  const [admitText, setAdmitText] = useState('')
  const [admitCategory, setAdmitCategory] = useState('')
  const [admitting, setAdmitting] = useState(false)

  const query = useQuery({
    queryKey: ['security-audit-prehash', page],
    queryFn: async ({ signal }) => {
      const result = await listPrehash(
        { p: page, page_size: PREHASH_PAGE_SIZE },
        signal
      )
      if (!isPrehashPage(result)) {
        throw new Error(t('Failed to load flagged messages'))
      }
      return result
    },
    retry: false,
  })

  const refresh = async () => {
    await queryClient.invalidateQueries({
      queryKey: ['security-audit-prehash'],
    })
  }

  const runDelete = async () => {
    if (!deleteTarget || deleting) return
    setDeleting(true)
    try {
      const proof = await verification.requestVerification({
        scope: 'audit.prehash.delete',
        context: { hash: deleteTarget.hash },
        title: t('Remove flagged message'),
        description: t(
          'Confirm your identity before removing this message from the global list.'
        ),
      })
      if (!proof) return
      await deletePrehash(deleteTarget.hash, proof.proof_token)
      setDeleteTarget(null)
      toast.success(t('Flagged message removed'))
      await refresh()
    } catch (error) {
      toast.error(
        getServerErrorMessage(error, t('Failed to remove the flagged message'))
      )
    } finally {
      setDeleting(false)
    }
  }

  const runClear = async () => {
    if (clearing) return
    setClearing(true)
    try {
      const proof = await verification.requestVerification({
        scope: 'audit.prehash.clear',
        title: t('Clear flagged messages'),
        description: t(
          'Confirm your identity before clearing every flagged message.'
        ),
      })
      if (!proof) return
      const result = await clearPrehash(proof.proof_token)
      setClearConfirm(false)
      setPage(1)
      toast.success(
        t('{{count}} flagged messages cleared', {
          count: formatNumber(result.removed, locale),
        })
      )
      await refresh()
    } catch (error) {
      toast.error(
        getServerErrorMessage(error, t('Failed to clear flagged messages'))
      )
    } finally {
      setClearing(false)
    }
  }

  const runAdmit = async () => {
    if (admitting || admitText.trim() === '') return
    setAdmitting(true)
    try {
      const digest = await canonicalPrehashDigest(admitText)
      const proof = await verification.requestVerification({
        scope: 'audit.prehash.admit',
        context: { hash: digest },
        title: t('Add to flagged list'),
        description: t(
          'Confirm your identity before adding this message to the global list.'
        ),
      })
      if (!proof) return
      await admitPrehash(admitText, admitCategory.trim(), proof.proof_token)
      setAdmitText('')
      setAdmitCategory('')
      toast.success(t('Flagged message added'))
      await refresh()
    } catch (error) {
      toast.error(
        getServerErrorMessage(error, t('Failed to admit the flagged message'))
      )
    } finally {
      setAdmitting(false)
    }
  }

  if (query.isPending) {
    return (
      <div role='status' aria-label={t('Flagged messages')} aria-busy='true'>
        <LoadingState />
      </div>
    )
  }
  if (query.isError) {
    return (
      <ErrorState
        title={t('Failed to load flagged messages')}
        onRetry={() => void query.refetch()}
      />
    )
  }
  const data = query.data
  const totalPages = Math.max(
    1,
    Math.ceil(data.total / Math.max(data.page_size, 1))
  )

  return (
    <div className='space-y-3'>
      <section className='bg-card rounded-xl border p-3 sm:p-4'>
        <h3 className='text-sm font-semibold'>{t('Flagged messages')}</h3>
        <p className='text-muted-foreground mt-1 text-xs'>
          {t(
            'Messages confirmed as violations enter this global list and are blocked on every node. Only the digest and a short preview are stored.'
          )}
        </p>
        {isRoot && (
          <div className='mt-3 flex flex-wrap items-end gap-2'>
            <label className='w-full min-w-0 space-y-1 text-xs sm:w-auto sm:flex-1'>
              <span className='text-muted-foreground block font-medium'>
                {t('Message text')}
              </span>
              <Input
                aria-label={t('Message text')}
                value={admitText}
                onChange={(event) => setAdmitText(event.target.value)}
                placeholder={t('Enter the confirmed violation text')}
                className='h-8 text-sm'
              />
            </label>
            <label className='w-full space-y-1 text-xs sm:w-32'>
              <span className='text-muted-foreground block font-medium'>
                {t('Category')}
              </span>
              <Input
                aria-label={t('Category')}
                value={admitCategory}
                onChange={(event) => setAdmitCategory(event.target.value)}
                className='h-8 text-sm'
              />
            </label>
            <Button
              type='button'
              size='sm'
              className='gap-1'
              disabled={admitting || admitText.trim() === ''}
              onClick={() => void runAdmit()}
            >
              {admitting ? (
                <Loader2 className='size-3.5 animate-spin' />
              ) : (
                <Plus className='size-3.5' />
              )}
              {t('Add to flagged list')}
            </Button>
          </div>
        )}
        {!isRoot && (
          <p className='text-muted-foreground mt-2 text-xs'>
            {t('Only a root administrator can change the flagged list.')}
          </p>
        )}
      </section>

      <section className='bg-card rounded-xl border p-3 sm:p-4'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <h3 className='text-sm font-semibold'>
            {t('{{count}} flagged messages', {
              count: formatNumber(data.total, locale),
            })}
          </h3>
          {isRoot && (
            <Button
              type='button'
              variant='destructive'
              size='sm'
              className='gap-1'
              disabled={clearing || data.total === 0}
              onClick={() => setClearConfirm(true)}
            >
              {clearing ? (
                <Loader2 className='size-3.5 animate-spin' />
              ) : (
                <Trash2 className='size-3.5' />
              )}
              {t('Clear flagged messages')}
            </Button>
          )}
        </div>
        {data.items.length === 0 ? (
          <p className='text-muted-foreground mt-2 text-xs'>
            {t('No flagged message has been added to the global list yet.')}
          </p>
        ) : (
          <ul className='mt-2 divide-y'>
            {data.items.map((entry) => (
              <PrehashRow
                key={entry.hash}
                entry={entry}
                canWrite={isRoot}
                onDelete={setDeleteTarget}
              />
            ))}
          </ul>
        )}
        {totalPages > 1 && (
          <div className='mt-3 flex items-center justify-between gap-2 text-xs'>
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={page <= 1}
              onClick={() => setPage((current) => Math.max(1, current - 1))}
            >
              {t('Previous page')}
            </Button>
            <span className='text-muted-foreground tabular-nums'>
              {formatNumber(page, locale)} / {formatNumber(totalPages, locale)}
            </span>
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={page >= totalPages}
              onClick={() =>
                setPage((current) => Math.min(totalPages, current + 1))
              }
            >
              {t('Next page')}
            </Button>
          </div>
        )}
      </section>

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title={t('Remove flagged message')}
        desc={t(
          'Remove this digest from the global list? Messages matching it will no longer be blocked by the prehash rule.'
        )}
        destructive
        isLoading={deleting}
        confirmText={t('Remove from list')}
        handleConfirm={() => void runDelete()}
      />

      <ConfirmDialog
        open={clearConfirm}
        onOpenChange={setClearConfirm}
        title={t('Clear flagged messages')}
        desc={t(
          'Every flagged message digest is removed from the global list. This cannot be undone.'
        )}
        destructive
        isLoading={clearing}
        confirmText={t('Clear flagged messages')}
        handleConfirm={() => void runClear()}
      />

      {verification.isActive && (
        <SecureVerificationDialog {...verification.dialogProps} />
      )}
    </div>
  )
}

function PrehashRow(props: {
  entry: PrehashEntry
  canWrite: boolean
  onDelete: (entry: PrehashEntry) => void
}) {
  const { t } = useTranslation()
  const entry = props.entry
  let sourceLabel = entry.source
  if (entry.source === 'auto') sourceLabel = t('automatic')
  else if (entry.source === 'root') sourceLabel = t('root')
  return (
    <li className='flex min-w-0 items-start justify-between gap-2 py-2 text-xs first:pt-0 last:pb-0'>
      <div className='min-w-0 space-y-0.5'>
        <p className='min-w-0 font-medium break-words'>{entry.preview}</p>
        <p className='text-muted-foreground flex flex-wrap items-center gap-x-2 gap-y-0.5'>
          <span>{sourceLabel}</span>
          {entry.category && <span>{entry.category}</span>}
          <span className='font-mono'>{entry.hash.slice(0, 12)}</span>
          <span>{formatTimestampToDate(entry.created_at)}</span>
        </p>
      </div>
      {props.canWrite && (
        <Button
          type='button'
          variant='destructive'
          size='sm'
          className='shrink-0 gap-1'
          onClick={() => props.onDelete(entry)}
        >
          <Trash2 className='size-3.5' />
          {t('Remove from list')}
        </Button>
      )}
    </li>
  )
}

/**
 * The server binds the admit proof to the canonical digest of the exact text
 * it stores: trims the ends, collapses internal whitespace runs to one space
 * and hashes `prehash:v1\0` + canonical text with SHA-256. The browser repeats
 * that normalization so the proof targets the digest the server will store.
 */
async function canonicalPrehashDigest(text: string): Promise<string> {
  const canonical = text
    .replaceAll(SERVER_TRIM_PATTERN, '')
    .replaceAll(/[ \t\n\r\f\v]+/g, ' ')
  return sha256Hex(`prehash:v1\u0000${canonical}`)
}

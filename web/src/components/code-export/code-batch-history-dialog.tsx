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
import { useInfiniteQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { hasPermission } from '@/lib/admin-permissions'
import { formatTimestampToDate } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { listCodeBatches, type CodeExportScope } from './code-export-api'

export type CodeBatchHistoryDialogProps = {
  scope: CodeExportScope
  onExportBatch: (operationId: string) => void
  onClose: () => void
}

/**
 * Historical create-batch list. This is the recovery surface for a lost response:
 * the batch is already committed, so the operator finds it here and re-downloads
 * the original keys instead of submitting a duplicate create. The server lists and
 * exports only the caller's own batches.
 */
export function CodeBatchHistoryDialog(props: CodeBatchHistoryDialogProps) {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const sessionID = useAuthStore((state) => state.auth.session?.sid)
  const canRead =
    (user?.role ?? 0) >= ROLE.ADMIN &&
    (props.scope === 'redemption' || hasPermission(user, 'invitation', 'read'))
  const batches = useInfiniteQuery({
    queryKey: [
      'code-batches',
      props.scope,
      user?.id,
      sessionID,
      user?.role,
      canRead,
    ],
    enabled: canRead,
    initialPageParam: 1,
    queryFn: async ({ pageParam, signal }) => {
      const assertCurrentViewer = () => {
        signal.throwIfAborted()
        const current = useAuthStore.getState().auth
        if (
          !canRead ||
          current.user?.id !== user?.id ||
          current.user?.role !== user?.role ||
          current.session?.sid !== sessionID ||
          (props.scope === 'invitation' &&
            !hasPermission(current.user, 'invitation', 'read'))
        ) {
          throw new DOMException('Aborted', 'AbortError')
        }
      }
      assertCurrentViewer()
      const response = await listCodeBatches(props.scope, pageParam, 50, signal)
      assertCurrentViewer()
      return response
    },
    getNextPageParam: (lastPage, pages, lastPageParam) => {
      const loaded = pages.reduce((count, page) => count + page.items.length, 0)
      return lastPage.items.length > 0 && loaded < lastPage.total
        ? lastPageParam + 1
        : undefined
    },
    staleTime: 0,
    retry: false,
    meta: { errorToast: false },
  })

  if (!canRead) return null
  const items = batches.data?.pages.flatMap((page) => page.items) ?? []

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={t('Create history')}
      description={t(
        'Recover the original codes of a batch when the creation response was lost.'
      )}
      contentClassName='sm:max-w-2xl'
      footer={
        <Button variant='outline' onClick={props.onClose}>
          {t('Close')}
        </Button>
      }
    >
      <div aria-busy={batches.isFetching}>
        {batches.isLoading && <LoadingState className='min-h-32' />}
        {batches.isSuccess && items.length === 0 && (
          <EmptyState
            title={t('No create batches yet.')}
            className='min-h-32'
          />
        )}
        {items.length > 0 && (
          <ul className='divide-y'>
            {items.map((batch) => (
              <li
                key={batch.operation_id}
                className='flex items-center justify-between gap-4 py-3'
              >
                <div className='min-w-0'>
                  <p className='truncate text-sm font-medium'>
                    {formatTimestampToDate(batch.created_at)}
                  </p>
                  <p className='text-muted-foreground truncate text-xs'>
                    {t('{{count}} codes', { count: batch.count })}
                    {batch.creation_batch_id
                      ? ` · ${t('Shared claim limit')}`
                      : ''}
                  </p>
                </div>
                <Button
                  variant='outline'
                  size='sm'
                  onClick={() => props.onExportBatch(batch.operation_id)}
                >
                  {t('Export')}
                </Button>
              </li>
            ))}
          </ul>
        )}
        {batches.isError && (
          <ErrorState
            title={t('Failed to load create batches')}
            description={getServerErrorMessage(
              batches.error,
              t('Failed to load create batches')
            )}
            onRetry={() => {
              if (batches.isFetching) return
              if (batches.isFetchNextPageError) {
                void batches.fetchNextPage({ cancelRefetch: false })
              } else {
                void batches.refetch({ cancelRefetch: false })
              }
            }}
            className='min-h-32'
          />
        )}
        {batches.hasNextPage && !batches.isError && (
          <Button
            variant='outline'
            className='mt-3 w-full'
            disabled={batches.isFetching}
            onClick={() =>
              void batches.fetchNextPage({ cancelRefetch: false })
            }
          >
            {batches.isFetchingNextPage ? t('Loading...') : t('Load more')}
          </Button>
        )}
      </div>
    </Dialog>
  )
}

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
import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { toIntlLocale } from '@/i18n/languages'
import { hasPermission } from '@/lib/admin-permissions'
import { formatBytes, formatNumber, formatTimestamp } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getAllLogs, getLogRequestSession } from '../../api'
import { parseLogOther } from '../../lib/format'
import type { RequestContentMetadata, RequestSessionTurn } from '../../types'
import { RequestPluginAdminSteps } from '../request-plugin-record'
import { RequestContentSection } from './request-content-section'

interface RequestLogLink {
  metadata: RequestContentMetadata
  summary: { model?: string; endpoint?: string; createdAt?: number }
}

/** Request IDs resolve through the authorized log projection; they are not refs. */
async function requestLogLink(
  requestId: string,
  signal?: AbortSignal
): Promise<RequestLogLink | null> {
  const response = requireServerSuccess(
    await getAllLogs(
      {
        request_id: requestId,
        match_mode: 'exact',
        p: 1,
        page_size: 1,
      },
      signal
    )
  )
  const row = response.data?.items.find(
    (item) => 'request_id' in item && item.request_id === requestId
  )
  if (!row || !('other' in row) || !('model_name' in row)) return null
  const other = parseLogOther(row.other)
  const metadata = other?.admin_info?.request_content
  if (!metadata?.ref) return null
  return {
    metadata,
    summary: {
      model: row.model_name,
      endpoint: other?.request_path,
      createdAt: row.created_at,
    },
  }
}

/** Shared request/session viewer entry for audit and interception evidence. */
export function RequestContentDialog(props: {
  requestId?: string
  sessionId?: string
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const canRead =
    !!user && user.role >= ROLE.ADMIN && hasPermission(user, 'log', 'read')
  const request = useQuery({
    queryKey: ['request-content-link', user?.id, props.requestId],
    queryFn: ({ signal }) => requestLogLink(props.requestId ?? '', signal),
    enabled: props.open && canRead && !!props.requestId && !props.sessionId,
    retry: false,
    staleTime: 0,
    gcTime: 0,
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const session = useInfiniteQuery({
    queryKey: ['request-content-session', user?.id, props.sessionId],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      getLogRequestSession(props.sessionId ?? '', pageParam, signal),
    getNextPageParam: (lastPage) =>
      lastPage.has_more ? lastPage.next_cursor : undefined,
    enabled: props.open && canRead && !!props.sessionId,
    retry: false,
    staleTime: 0,
    gcTime: 0,
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const turns = session.data?.pages.flatMap((page) => page.turns) ?? []
  const contextTurns = session.data?.pages[0]?.context?.turns ?? []
  const loading = props.sessionId ? session.isPending : request.isPending
  const failed = props.sessionId ? session.isError : request.isError
  const retry = props.sessionId
    ? () => void session.refetch()
    : () => void request.refetch()
  const title = props.sessionId ? t('Session') : t('Original Request')

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={title}
      description={props.sessionId ?? props.requestId}
      descriptionClassName='sr-only'
      contentClassName='min-w-0 sm:max-w-3xl'
      contentHeight='min(72dvh, 720px)'
      bodyClassName='min-w-0 space-y-3'
    >
      {!canRead && (
        <p className='text-muted-foreground text-sm'>
          {t('Reading the original request needs log read permission.')}
        </p>
      )}
      {canRead && loading && <LoadingState />}
      {canRead && failed && (
        <ErrorState
          title={t('Failed to load original request content')}
          onRetry={retry}
        />
      )}
      {canRead && !props.sessionId && request.isSuccess && !request.data && (
        <EmptyState
          title={t('Original request content is no longer available')}
          className='min-h-40'
        />
      )}
      {canRead &&
        !props.sessionId &&
        request.data &&
        (request.data.metadata.status === 'invalid' ? (
          <RequestContentSection
            key={`${props.requestId}:${request.data.metadata.ref}`}
            metadata={request.data.metadata}
            summary={request.data.summary}
            rawOnly
          />
        ) : (
          <RequestContentSection
            key={`${props.requestId}:${request.data.metadata.ref}`}
            metadata={request.data.metadata}
            summary={request.data.summary}
          />
        ))}
      {canRead && props.sessionId && !session.isPending && !session.isError && (
        <div className='min-w-0 space-y-2'>
          {contextTurns.length > 0 && (
            <section className='space-y-1 rounded-md border border-dashed p-2'>
              <h3 className='text-muted-foreground text-xs font-medium'>
                {t('Context')}
              </h3>
              {contextTurns.map((turn) => (
                <SessionTurn key={`${turn.turn_seq}:${turn.ref}`} turn={turn} />
              ))}
            </section>
          )}
          {turns.length ? (
            turns.map((turn) => (
              <SessionTurn key={`${turn.turn_seq}:${turn.ref}`} turn={turn} />
            ))
          ) : (
            <EmptyState title={t('No session turns')} className='min-h-40' />
          )}
          {session.hasNextPage && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={session.isFetchingNextPage}
              aria-busy={session.isFetchingNextPage}
              onClick={() => void session.fetchNextPage()}
            >
              {session.isFetchingNextPage ? t('Loading...') : t('Load more')}
            </Button>
          )}
          {session.isFetchNextPageError && (
            <ErrorState
              className='min-h-0 py-2'
              title={t('Failed to load original request content')}
              onRetry={() => void session.fetchNextPage()}
            />
          )}
        </div>
      )}
    </Dialog>
  )
}

function SessionTurn(props: { turn: RequestSessionTurn }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [open, setOpen] = useState(false)
  const turn = props.turn
  const byteCount = turn.total_bytes
  return (
    <Collapsible
      open={open}
      onOpenChange={setOpen}
      className='bg-card min-w-0 rounded-lg border'
    >
      <CollapsibleTrigger className='flex w-full min-w-0 flex-wrap items-center gap-2 p-2 text-start text-xs'>
        <span className='font-medium'>
          {t('Turn')} {formatNumber(turn.turn_seq, locale)}
        </span>
        <span className='text-muted-foreground font-mono'>
          {turn.request_id}
        </span>
        <span className='text-muted-foreground'>
          {formatTimestamp(turn.created_at)}
        </span>
        <span className='text-muted-foreground'>
          {formatBytes(byteCount, locale)}
        </span>
        <span className='ms-auto'>{open ? t('Collapse') : t('Expand')}</span>
      </CollapsibleTrigger>
      <CollapsibleContent className='min-w-0 space-y-2 border-t p-2'>
        <p className='text-muted-foreground text-xs'>
          {t('{{count}} messages', { count: turn.messages.length })}
          {' · '}
          {t('Status')}: {turn.status}
        </p>
        {!!turn.messages.length && (
          <ul className='space-y-1'>
            {turn.messages.map((message) => (
              <li
                key={message.index}
                className='flex min-w-0 items-center gap-2 text-xs'
              >
                <span className='shrink-0 font-mono'>
                  #{message.index} {message.role || t('Unknown role')}
                </span>
                <span className='text-muted-foreground min-w-0 truncate font-mono'>
                  {message.canon_sha256}
                </span>
                {message.reused && (
                  <span className='text-muted-foreground shrink-0'>
                    {t('Reused')}
                  </span>
                )}
              </li>
            ))}
          </ul>
        )}
        {!!turn.findings?.length && (
          <RequestPluginAdminSteps steps={turn.findings} />
        )}
        <RequestContentSection
          key={`${turn.request_id}:${turn.ref}`}
          metadata={{
            ref: turn.ref,
            status: turn.status,
            captured_bytes: byteCount,
            truncated: false,
          }}
          summary={{ createdAt: turn.created_at }}
          rawOnly
        />
      </CollapsibleContent>
    </Collapsible>
  )
}

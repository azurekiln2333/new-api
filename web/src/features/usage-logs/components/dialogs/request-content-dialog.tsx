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
import {
  useInfiniteQuery,
  useQuery,
  type InfiniteData,
} from '@tanstack/react-query'
import { useEffect, useMemo, useState, type ReactNode } from 'react'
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
import type {
  AdminLogUserScope,
  RequestContentMetadata,
  RequestPluginAdminStep,
  RequestSessionTurn,
  RequestSessionWindow,
} from '../../types'
import { RequestPluginAdminSteps } from '../request-plugin-record'
import { useOptionalUsageLogsContext } from '../usage-logs-provider'
import { RequestContentPanel } from './request-content-panel'

interface RequestLogLink {
  metadata: RequestContentMetadata
  summary: { model?: string; endpoint?: string; createdAt?: number }
  steps: RequestPluginAdminStep[]
}

/** Request IDs resolve through the authorized log projection; they are not refs. */
async function requestLogLink(
  requestId: string,
  userScope: AdminLogUserScope,
  signal?: AbortSignal
): Promise<RequestLogLink | null> {
  const response = requireServerSuccess(
    await getAllLogs(
      {
        request_id: requestId,
        match_mode: 'exact',
        user_scope: userScope,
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
  if (!metadata?.ref && !other?.admin_info?.request_plugins?.length) return null
  return {
    metadata: metadata ?? {},
    steps: other?.admin_info?.request_plugins ?? [],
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
  userScope?: AdminLogUserScope
  onOpenSession?: (sessionId: string) => void
  extraContent?: ReactNode
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const viewerSession = useAuthStore((state) => state.auth.session?.sid)
  const canRead =
    !!user && user.role >= ROLE.ADMIN && hasPermission(user, 'log', 'read')
  const viewerKey = [
    user?.id,
    user?.role,
    viewerSession,
    canRead,
    props.userScope ?? 'all',
  ]
  const identity = JSON.stringify([
    ...viewerKey,
    props.requestId,
    props.sessionId,
    props.open,
  ])
  const [linkedSession, setLinkedSession] = useState<{
    identity: string
    id: string
  }>()
  const sessionId =
    props.sessionId ??
    (linkedSession?.identity === identity ? linkedSession.id : undefined)
  const setDetailDialogCount =
    useOptionalUsageLogsContext()?.setDetailDialogCount
  useEffect(() => {
    if (!props.open || !setDetailDialogCount) return
    setDetailDialogCount((count) => count + 1)
    return () => setDetailDialogCount((count) => Math.max(0, count - 1))
  }, [props.open, setDetailDialogCount])
  const request = useQuery({
    queryKey: [
      'request-content-link',
      ...viewerKey,
      props.open,
      props.requestId,
    ],
    queryFn: ({ signal }) =>
      requestLogLink(props.requestId ?? '', props.userScope ?? 'all', signal),
    enabled: props.open && canRead && !!props.requestId && !sessionId,
    retry: false,
    staleTime: 0,
    gcTime: 0,
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const sessionQueryKey = [
    'request-content-session',
    ...viewerKey,
    props.open,
    sessionId,
  ] as const
  const session = useInfiniteQuery<
    RequestSessionWindow,
    Error,
    InfiniteData<RequestSessionWindow>,
    typeof sessionQueryKey,
    string | undefined
  >({
    queryKey: sessionQueryKey,
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      getLogRequestSession(
        sessionId ?? '',
        pageParam,
        signal,
        props.userScope ?? 'all'
      ),
    getNextPageParam: (lastPage) =>
      lastPage.has_more ? lastPage.next_cursor : undefined,
    enabled: props.open && canRead && !!sessionId,
    retry: false,
    staleTime: 0,
    gcTime: 0,
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const turns = useMemo(() => {
    const bySequence = new Map<number, RequestSessionTurn>()
    for (const page of session.data?.pages ?? []) {
      for (const turn of page.turns) {
        const previous = bySequence.get(turn.turn_seq)
        if (
          !previous ||
          turn.created_at > previous.created_at ||
          (turn.created_at === previous.created_at && turn.ref >= previous.ref)
        ) {
          bySequence.set(turn.turn_seq, turn)
        }
      }
    }
    return [...bySequence.values()].sort((a, b) => a.turn_seq - b.turn_seq)
  }, [session.data])
  const contextTurns = session.data?.pages[0]?.context?.turns ?? []
  const loading = sessionId ? session.isPending : request.isPending
  const failed = sessionId ? session.isError && !session.data : request.isError
  const retry = sessionId
    ? () => void session.refetch()
    : () => void request.refetch()
  const title = sessionId ? t('Session') : t('Original Request')
  const openSession = (nextSessionId: string) => {
    if (props.onOpenSession) props.onOpenSession(nextSessionId)
    else setLinkedSession({ identity, id: nextSessionId })
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={(open) => {
        if (!open) setLinkedSession(undefined)
        props.onOpenChange(open)
      }}
      title={title}
      description={sessionId ?? props.requestId}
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
      {canRead && !sessionId && request.isSuccess && !request.data && (
        <EmptyState
          title={t('Original request content is no longer available')}
          className='min-h-40'
        />
      )}
      {canRead &&
        !sessionId &&
        request.data &&
        request.data.steps.length > 0 && (
          <RequestPluginAdminSteps steps={request.data.steps} />
        )}
      {canRead && props.extraContent}
      {canRead && !sessionId && request.data && (
        <RequestContentPanel
          key={`${identity}:${request.data.metadata.ref}`}
          metadata={request.data.metadata}
          summary={request.data.summary}
          rawOnly={request.data.metadata.status === 'invalid'}
          userScope={props.userScope}
          onOpenSession={openSession}
        />
      )}
      {canRead && sessionId && !session.isPending && session.data && (
        <div className='min-w-0 space-y-2'>
          {contextTurns.length > 0 && (
            <section className='space-y-1 rounded-md border border-dashed p-2'>
              <h3 className='text-muted-foreground text-xs font-medium'>
                {t('Context')}
              </h3>
              {contextTurns.map((turn) => (
                <SessionTurn
                  key={`${identity}:context:${turn.turn_seq}`}
                  turn={turn}
                  userScope={props.userScope}
                />
              ))}
            </section>
          )}
          {turns.length ? (
            turns.map((turn) => (
              <SessionTurn
                key={`${identity}:${turn.turn_seq}`}
                turn={turn}
                userScope={props.userScope}
              />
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

function SessionTurn(props: {
  turn: RequestSessionTurn
  userScope?: AdminLogUserScope
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [open, setOpen] = useState(false)
  const turn = props.turn
  const byteCount = turn.total_bytes
  const steps = turn.findings.filter(
    (finding): finding is RequestPluginAdminStep => {
      if (!finding || typeof finding !== 'object') return false
      const step = finding as Partial<RequestPluginAdminStep>
      return (
        typeof step.instance === 'string' &&
        typeof step.plugin === 'string' &&
        typeof step.stage === 'string' &&
        (step.findings == null || Array.isArray(step.findings))
      )
    }
  )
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
        {steps.length > 0 && <RequestPluginAdminSteps steps={steps} />}
        <RequestContentPanel
          key={`${turn.request_id}:${turn.ref}`}
          metadata={{
            ref: turn.ref,
            status: turn.status,
            captured_bytes: byteCount,
            body_sha256: turn.body_sha256,
            truncated: false,
          }}
          summary={{ createdAt: turn.created_at }}
          rawOnly
          userScope={props.userScope}
        />
      </CollapsibleContent>
    </Collapsible>
  )
}

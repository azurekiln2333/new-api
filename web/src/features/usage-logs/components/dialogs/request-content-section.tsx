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
import { useQuery } from '@tanstack/react-query'
import { ChevronDown, FileText } from 'lucide-react'
import { useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { IconBadge } from '@/components/ui/icon-badge'
import { toIntlLocale } from '@/i18n/languages'
import { hasPermission } from '@/lib/admin-permissions'
import { formatBytes } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { getServerErrorStatus } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getLogRequestContent, getLogRequestRaw } from '../../api'
import {
  canLoadRequestContent,
  getRequestContentStatusLabel,
} from '../../lib/request-content'
import type { RequestContentSummary } from '../../lib/request-content-view'
import type { AdminLogUserScope, RequestContentMetadata } from '../../types'
import { RequestContentDialog } from './request-content-dialog'
import { RequestContentViewer } from './request-content-viewer'

type RequestContentSectionProps = {
  metadata?: RequestContentMetadata
  summary?: RequestContentSummary
  rawOnly?: boolean
  userScope?: AdminLogUserScope
  onOpenSession?: (sessionId: string) => void
}

/** Shared, collapsed-by-default request body viewer for logs and security audit. */
export function RequestContentSection(props: RequestContentSectionProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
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
  const [session, setSession] = useState<{ identity: string; id: string }>()
  const sessionIdentity = JSON.stringify([...viewerKey, props.metadata?.ref])
  const sessionId =
    session?.identity === sessionIdentity ? session.id : undefined
  const [query, setQuery] = useState('')
  const [open, setOpen] = useState(false)
  const retrievable = canLoadRequestContent(props.metadata)
  const request = useQuery({
    queryKey: [
      'log-request-content-metadata',
      ...viewerKey,
      open,
      props.metadata?.ref,
    ],
    queryFn: ({ signal }) =>
      getLogRequestContent(props.metadata?.ref ?? '', signal),
    enabled:
      canRead &&
      retrievable &&
      open &&
      !props.rawOnly &&
      props.metadata?.status !== 'invalid',
    staleTime: 0,
    gcTime: 0,
    retry: false,
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const detail = !props.rawOnly && request.isSuccess ? request.data : undefined
  const metadata = detail ?? props.metadata
  const status = detail?.status ?? metadata?.status ?? 'not_recorded'
  const shouldReadRaw =
    canRead &&
    open &&
    retrievable &&
    !!metadata?.ref &&
    (props.rawOnly || status === 'invalid' || !!detail?.body_sha256)
  const raw = useQuery({
    queryKey: ['log-request-content-raw', ...viewerKey, open, metadata?.ref],
    queryFn: ({ signal }) =>
      getLogRequestRaw(metadata?.ref ?? '', signal, props.userScope),
    enabled: shouldReadRaw,
    staleTime: 0,
    gcTime: 0,
    retry: false,
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const capturedBytes = detail?.captured_bytes ?? metadata?.captured_bytes ?? 0
  const payload = useMemo(() => {
    if (!shouldReadRaw) return detail?.payload ?? null
    if (!raw.data?.text) return null
    try {
      return JSON.parse(raw.data.text) as unknown
    } catch {
      return null
    }
  }, [shouldReadRaw, detail?.payload, raw.data?.text])
  const loading =
    open &&
    (shouldReadRaw
      ? raw.isPending
      : !props.rawOnly && retrievable && request.isPending)
  const integrityMismatch =
    !!raw.data &&
    ((capturedBytes > 0 && raw.data.bytes.byteLength !== capturedBytes) ||
      (!!metadata?.body_sha256 &&
        raw.data.sha256 !== metadata.body_sha256.toLowerCase()))
  const failed =
    (shouldReadRaw ? raw.isError : request.isError) || integrityMismatch
  let body: ReactNode = null
  if (!canRead) {
    body = (
      <p className='text-muted-foreground py-2 text-xs'>
        {t('Reading the original request needs log read permission.')}
      </p>
    )
  } else if (loading) {
    body = (
      <LoadingState
        inline
        size='sm'
        message={t('Loading original request content...')}
      />
    )
  } else if (failed) {
    body = (
      <ErrorState
        className='min-h-0 py-3'
        title={
          getServerErrorStatus(raw.error ?? request.error) === 404
            ? t('Original request content is no longer available')
            : t('Failed to load original request content')
        }
        onRetry={() => void (shouldReadRaw ? raw.refetch() : request.refetch())}
      />
    )
  } else if (payload !== null || raw.data) {
    body = (
      <RequestContentViewer
        payload={payload ?? {}}
        rawText={raw.data?.text}
        rawBytes={raw.data?.bytes}
        rawOnly={payload === null}
        capturedBytes={capturedBytes}
        truncated={
          status === 'truncated' || detail?.truncated || metadata?.truncated
        }
        query={query}
        onQueryChange={setQuery}
        summary={props.summary}
      />
    )
  } else if (!retrievable) {
    body = (
      <p className='text-muted-foreground py-2 text-xs'>
        {t('Original request content is no longer available')}
      </p>
    )
  } else if (detail) {
    body = (
      <ErrorState
        className='min-h-0 py-3'
        title={t('Failed to load original request content')}
        onRetry={() => void request.refetch()}
      />
    )
  }

  return (
    <Collapsible
      open={open}
      onOpenChange={setOpen}
      className='min-w-0 space-y-1.5'
    >
      <CollapsibleTrigger className='group flex w-full cursor-pointer items-center gap-1.5 text-xs font-semibold'>
        <IconBadge tone='chart-3' size='xs'>
          <FileText aria-hidden='true' />
        </IconBadge>
        <span className='min-w-0 truncate'>{t('Original Request')}</span>
        <span className='text-muted-foreground text-xs font-normal'>
          {t(getRequestContentStatusLabel(status))}
        </span>
        <ChevronDown
          aria-hidden='true'
          className='text-muted-foreground ms-auto size-3.5 shrink-0 transition-transform group-aria-expanded:rotate-180'
        />
      </CollapsibleTrigger>
      <CollapsibleContent className='bg-muted/30 min-w-0 space-y-2 overflow-hidden rounded-md border p-2.5 max-sm:p-2'>
        <div className='flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1'>
          <StatusBadge
            label={t(getRequestContentStatusLabel(status))}
            variant={status === 'recorded' ? 'success' : 'neutral'}
            size='sm'
            copyable={false}
          />
          {canRead && metadata?.session_id && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={() => {
                const linkedSessionId = metadata.session_id
                if (!linkedSessionId) return
                if (props.onOpenSession) props.onOpenSession(linkedSessionId)
                else {
                  setSession({ identity: sessionIdentity, id: linkedSessionId })
                }
              }}
            >
              {t('Session')}
            </Button>
          )}
          {capturedBytes > 0 && (
            <span className='text-muted-foreground text-xs tabular-nums'>
              {t('{{size}} stored', {
                size: formatBytes(capturedBytes, locale),
              })}
            </span>
          )}
        </div>
        {body}
      </CollapsibleContent>
      {canRead && sessionId && !props.onOpenSession && (
        <RequestContentDialog
          sessionId={sessionId}
          userScope={props.userScope}
          open
          onOpenChange={(nextOpen) => {
            if (!nextOpen) setSession(undefined)
          }}
        />
      )}
    </Collapsible>
  )
}

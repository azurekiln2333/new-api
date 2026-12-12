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
import type { RequestContentMetadata } from '../../types'
import { RequestContentViewer } from './request-content-viewer'

type RequestContentSectionProps = {
  metadata?: RequestContentMetadata
  summary?: RequestContentSummary
  rawOnly?: boolean
}

/** Shared, collapsed-by-default request body viewer for logs and security audit. */
export function RequestContentSection(props: RequestContentSectionProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const user = useAuthStore((state) => state.auth.user)
  const canRead =
    !!user && user.role >= ROLE.ADMIN && hasPermission(user, 'log', 'read')
  const [query, setQuery] = useState('')
  const [open, setOpen] = useState(false)
  const metadata = props.metadata
  const retrievable = canLoadRequestContent(metadata)
  const request = useQuery({
    queryKey: ['log-request-content-metadata', user?.id, metadata?.ref],
    queryFn: ({ signal }) => getLogRequestContent(metadata?.ref ?? '', signal),
    enabled: canRead && retrievable && open && !props.rawOnly,
    staleTime: 0,
    gcTime: 0,
    retry: false,
    refetchOnReconnect: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const detail = !props.rawOnly && request.isSuccess ? request.data : undefined
  const status = detail?.status ?? metadata?.status ?? 'not_recorded'
  const shouldReadRaw =
    canRead &&
    open &&
    !!metadata?.ref &&
    (props.rawOnly || status === 'invalid')
  const raw = useQuery({
    queryKey: ['log-request-content-raw', user?.id, metadata?.ref],
    queryFn: ({ signal }) => getLogRequestRaw(metadata?.ref ?? '', signal),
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
    if (detail?.payload != null) return detail.payload
    if (!raw.data?.text) return null
    try {
      return JSON.parse(raw.data.text) as unknown
    } catch {
      return null
    }
  }, [detail?.payload, raw.data?.text])
  const loading = shouldReadRaw
    ? raw.isPending
    : retrievable && open && request.isPending
  const failed = shouldReadRaw ? raw.isError : request.isError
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
    </Collapsible>
  )
}

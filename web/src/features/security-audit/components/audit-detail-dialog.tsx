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
import { useTranslation } from 'react-i18next'

import { CodeBlock } from '@/components/ai-elements/code-block'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import {
  DetailRow,
  DetailSection,
} from '@/features/usage-logs/components/dialogs/log-detail-layout'
import { RequestContentSection } from '@/features/usage-logs/components/dialogs/request-content-section'
import { hasPermission } from '@/lib/admin-permissions'
import dayjs from '@/lib/dayjs'
import { formatTimestamp } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { getAuditDetail } from '../api'
import { categoryLabel } from '../lib/labels'
import type { AuditDetail } from '../types'
import { ChangedSettingsDiff } from './audit-primitives'
import { AuditEvidencePanel } from './audit-evidence-panel'

/**
 * The detail reads the row again from the server, because the list never
 * carries every field and the server re-redacts on every read. The raw-request
 * reference is requested only by a viewer allowed to read logs: an audit-only
 * grant must still open the audit metadata instead of failing the whole read.
 * A missing raw request is a normal state, not an error.
 */
export function AuditDetailDialog(props: {
  eventId: string | null
  onOpenChange: (open: boolean) => void
  onOpenSession?: (sessionId: string) => void
}) {
  const { t } = useTranslation()
  const eventId = props.eventId
  const user = useAuthStore((state) => state.auth.user)
  // Reading the linked raw request needs the log grant. An audit-only reader
  // still gets the audit row, so the flag is part of the request, not of the
  // permission check that decides whether this dialog opens at all.
  const canReadRawRequest =
    !!user && user.role >= ROLE.ADMIN && hasPermission(user, 'log', 'read')
  const query = useQuery({
    queryKey: [
      'security-audit-detail',
      user?.id,
      user?.role,
      eventId,
      canReadRawRequest,
    ],
    queryFn: ({ signal }) =>
      getAuditDetail(eventId ?? '', { includeRaw: canReadRawRequest, signal }),
    enabled: eventId != null,
    retry: false,
    staleTime: 0,
    gcTime: 0,
  })
  const detail = query.data
  return (
    <Dialog
      open={eventId != null}
      onOpenChange={props.onOpenChange}
      title={t('Audit event')}
      description={t('The complete record of this event')}
      descriptionClassName='sr-only'
      contentClassName='sm:max-w-3xl'
      contentHeight='auto'
      bodyClassName='space-y-4'
    >
      {query.isPending && <LoadingState />}
      {query.isError && (
        <ErrorState
          title={t('Failed to load audit record')}
          onRetry={() => void query.refetch()}
        />
      )}
      {detail && (
        <AuditDetailBody
          detail={detail}
          canReadRawRequest={canReadRawRequest}
          onOpenSession={props.onOpenSession}
        />
      )}
    </Dialog>
  )
}

function AuditDetailBody(props: {
  detail: AuditDetail
  canReadRawRequest: boolean
  onOpenSession?: (sessionId: string) => void
}) {
  const { t } = useTranslation()
  const detail = props.detail
  const raw = detail.raw_request
  return (
    <>
      <div className='min-w-0 space-y-1.5'>
        <p className='text-sm leading-relaxed font-medium break-words'>
          {detail.content || detail.action || t('Audit event')}
        </p>
        <div className='flex flex-wrap items-center gap-2 text-xs'>
          <StatusBadge
            label={detail.success ? t('Success') : t('Failed')}
            variant={detail.success ? 'success' : 'danger'}
            copyable={false}
          />
          <StatusBadge
            label={categoryLabel(detail.category, t)}
            variant='neutral'
            copyable={false}
          />
          <span className='text-muted-foreground tabular-nums'>
            {formatTimestamp(detail.created_at)}
          </span>
          {!!detail.latency_ms && (
            <span className='text-muted-foreground tabular-nums'>
              {t('{{value}} ms', { value: detail.latency_ms })}
            </span>
          )}
        </div>
      </div>

      <DetailSection label={t('Actor')}>
        <DetailRow
          label={t('Username')}
          value={
            detail.actor_email
              ? `${detail.username} (${detail.actor_email})`
              : detail.username
          }
        />
        {!!detail.actor_role && (
          <DetailRow label={t('Role')} value={detail.actor_role} />
        )}
        {detail.auth_method && (
          <DetailRow
            label={t('Authentication Method')}
            value={detail.auth_method}
          />
        )}
        {detail.credential_masked && (
          <DetailRow
            label={t('Credential')}
            value={detail.credential_masked}
            mono
          />
        )}
      </DetailSection>

      <DetailSection label={t('Request')}>
        <DetailRow label={t('Event ID')} value={detail.event_id} mono />
        {detail.request_id && (
          <DetailRow label={t('Request ID')} value={detail.request_id} mono />
        )}
        {detail.method && (
          <DetailRow label={t('Method')} value={detail.method} mono />
        )}
        {detail.route && (
          <DetailRow label={t('Route')} value={detail.route} mono />
        )}
        {detail.action && (
          <DetailRow label={t('Action')} value={detail.action} mono />
        )}
        {!!detail.status && (
          <DetailRow label='HTTP' value={detail.status} mono />
        )}
        {detail.client_ip && (
          <DetailRow label='IP' value={detail.client_ip} mono />
        )}
        {detail.user_agent && (
          <DetailRow label={t('Client')} value={detail.user_agent} />
        )}
      </DetailSection>

      {!!detail.changed_settings?.length && (
        <DetailSection label={t('Changed settings')}>
          <ChangedSettingsDiff settings={detail.changed_settings} />
        </DetailSection>
      )}

      {detail.request_id && <AuditEvidencePanel requestId={detail.request_id} />}

      <DetailSection label={t('Original request')}>
        {raw && props.canReadRawRequest ? (
          <div className='min-w-0 space-y-2'>
            <div className='flex flex-wrap items-center gap-2 text-xs'>
              <span className='text-muted-foreground font-mono'>{raw.ref}</span>
              {!!raw.created_at && (
                <span className='text-muted-foreground tabular-nums'>
                  {dayjs.unix(raw.created_at).format('YYYY-MM-DD HH:mm:ss')}
                </span>
              )}
            </div>
            {/* The shared viewer fetches the body itself; the detail response
                only proves a retrievable reference exists. */}
            <RequestContentSection
              key={raw.ref}
              metadata={{
                ref: raw.ref,
                status: raw.status,
                session_id: raw.session_id,
                captured_bytes: raw.captured_bytes,
                truncated: raw.truncated,
              }}
              summary={{ endpoint: detail.route, createdAt: raw.created_at }}
              onOpenSession={props.onOpenSession}
            />
          </div>
        ) : (
          <p className='text-muted-foreground text-xs'>
            {props.canReadRawRequest
              ? t('No original request content was retained for this record')
              : t('Reading the original request needs log read permission.')}
          </p>
        )}
      </DetailSection>

      {detail.other != null && (
        <DetailSection label={t('Additional information')}>
          <CodeBlock
            code={JSON.stringify(detail.other, null, 2)}
            language='json'
            maxExpandedLines={12}
            showToolbar={false}
          />
        </DetailSection>
      )}
    </>
  )
}

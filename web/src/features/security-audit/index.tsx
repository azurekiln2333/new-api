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
import { ShieldCheck } from 'lucide-react'
import { useCallback, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import { StatusBadge } from '@/components/status-badge'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { RequestContentDialog } from '@/features/usage-logs/components/dialogs/request-content-dialog'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { useAuthStore } from '@/stores/auth-store'

import { getAuditOverview, getAuditSummary } from './api'
import { AuditAnomaliesTab } from './components/audit-anomalies-tab'
import { AuditAuthenticationTab } from './components/audit-authentication-tab'
import { AuditDetailDialog } from './components/audit-detail-dialog'
import { AuditInterceptionTab } from './components/audit-interception-tab'
import { AuditLogTab } from './components/audit-log-tab'
import { AuditOverviewTab } from './components/audit-overview-tab'
import { AuditPrehashTab } from './components/audit-prehash-tab'
import { AuditRiskControlTab } from './components/audit-risk-control-tab'
import { AuditSensitiveChangesTab } from './components/audit-sensitive-changes-tab'
import { AuditSettingsTab } from './components/audit-settings-tab'
import { ChainStatusBadge } from './components/chain-status-badge'

type AuditTab =
  | 'overview'
  | 'logs'
  | 'authentication'
  | 'sensitive'
  | 'anomalies'
  | 'interception'
  | 'risk'
  | 'prehash'
  | 'settings'

const DEFAULT_TAB: AuditTab = 'logs'

/**
 * The one security audit center. Every tab reads the existing `audit_logs`
 * rows; the request body comes from the shared raw-request viewer, so nothing
 * here stores or copies a second audit record.
 */
export interface SecurityAuditSearch {
  tab?: AuditTab
  session_id?: string
  request_id?: string
  event_id?: string
}

export function SecurityAuditPage(
  props: {
    search?: SecurityAuditSearch
    onSearchChange?: (patch: Partial<SecurityAuditSearch>) => void
  } = {}
) {
  const { onSearchChange } = props
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const canRead = hasPermission(
    user,
    ADMIN_PERMISSION_RESOURCES.AUDIT,
    ADMIN_PERMISSION_ACTIONS.READ
  )
  const [localTab, setLocalTab] = useState<AuditTab>(DEFAULT_TAB)
  const [localDetailId, setLocalDetailId] = useState<string | null>(null)
  const [localSessionId, setLocalSessionId] = useState<string>()
  const sessionId = props.search ? props.search.session_id : localSessionId
  const openSession = (nextSessionId: string) => {
    setLocalSessionId(nextSessionId)
    onSearchChange?.({ session_id: nextSessionId, request_id: undefined })
  }
  const tab = props.search?.tab ?? localTab
  const detailId = props.search?.event_id ?? localDetailId
  const openDetail = useCallback(
    (eventId: string) => {
      setLocalDetailId(eventId)
      setLocalSessionId(undefined)
      onSearchChange?.({
        tab: 'logs',
        event_id: eventId,
        request_id: undefined,
        session_id: undefined,
      })
    },
    [onSearchChange]
  )
  const summary = useQuery({
    queryKey: ['security-audit-summary', user?.id, user?.role, canRead],
    queryFn: ({ signal }) => getAuditSummary(signal),
    enabled: canRead,
    retry: false,
  })
  const overview = useQuery({
    queryKey: ['security-audit-overview'],
    queryFn: ({ signal }) => getAuditOverview('24h', signal),
    enabled: canRead && tab === 'overview',
    retry: false,
  })
  const overviewChain = overview.data
    ? {
        supported: true,
        verifiable:
          overview.data.chain_ok && overview.data.chain_status === 'verified',
        partial: overview.data.chain_status === 'partial',
        reason: overview.data.chain_ok ? undefined : overview.data.chain_status,
        previous_key_rows: overview.data.previous_key_rows,
        verified_rows: 0,
        total_rows: 0,
        generation: 0,
      }
    : undefined

  if (!canRead) {
    return (
      <SectionPageLayout fixedContent>
        <SectionPageLayout.Title>{t('Security audit')}</SectionPageLayout.Title>
        <SectionPageLayout.Content>
          <div className='flex h-full items-center justify-center'>
            <div className='max-w-md space-y-2 text-center'>
              <ShieldCheck className='text-muted-foreground mx-auto size-8' />
              <h3 className='text-base font-semibold'>
                {t('Audit access required')}
              </h3>
              <p className='text-muted-foreground text-sm'>
                {t(
                  'You need the audit read permission to open the security audit center.'
                )}
              </p>
            </div>
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>
    )
  }

  return (
    <>
      <SectionPageLayout fixedContent>
        <SectionPageLayout.Title>{t('Security audit')}</SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <ChainStatusBadge
            chain={tab === 'overview' ? overviewChain : summary.data?.chain}
            loading={
              tab === 'overview'
                ? overview.isPending && !overview.isError
                : summary.isPending && !summary.isError
            }
          />
          {summary.data && (
            <StatusBadge
              label={t('{{count}} records', { count: summary.data.total })}
              variant='neutral'
              copyable={false}
            />
          )}
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <Tabs
            value={tab}
            onValueChange={(value) => {
              const next = value as AuditTab
              setLocalTab(next)
              onSearchChange?.({ tab: next })
            }}
            className='flex h-full min-h-0 flex-col'
          >
            <div className='-mx-1 shrink-0 overflow-x-auto px-1 pb-2'>
              <TabsList aria-label={t('Security audit views')}>
                <TabsTrigger value='overview'>{t('Overview')}</TabsTrigger>
                <TabsTrigger value='logs'>{t('Audit log')}</TabsTrigger>
                <TabsTrigger value='authentication'>
                  {t('Authentication')}
                </TabsTrigger>
                <TabsTrigger value='sensitive'>
                  {t('Sensitive changes')}
                </TabsTrigger>
                <TabsTrigger value='anomalies'>{t('Anomalies')}</TabsTrigger>
                <TabsTrigger value='interception'>
                  {t('Interception log')}
                </TabsTrigger>
                <TabsTrigger value='risk'>{t('Risk control')}</TabsTrigger>
                <TabsTrigger value='prehash'>
                  {t('Flagged messages')}
                </TabsTrigger>
                <TabsTrigger value='settings'>{t('Settings')}</TabsTrigger>
              </TabsList>
            </div>
            <div className='min-h-0 flex-1 overflow-y-auto'>
              <TabsContent value='overview' className='min-h-0'>
                <AuditOverviewTab
                  data={overview.data}
                  error={overview.isError}
                  isPending={overview.isPending}
                  onOpenDetail={openDetail}
                  onRetry={() => void overview.refetch()}
                />
              </TabsContent>
              <TabsContent value='logs' className='flex min-h-0 flex-col'>
                <AuditLogTab onOpenDetail={openDetail} />
              </TabsContent>
              <TabsContent value='authentication' className='min-h-0'>
                <AuditAuthenticationTab onOpenDetail={openDetail} />
              </TabsContent>
              <TabsContent value='sensitive' className='min-h-0'>
                <AuditSensitiveChangesTab onOpenDetail={openDetail} />
              </TabsContent>
              <TabsContent value='anomalies' className='min-h-0'>
                <AuditAnomaliesTab onOpenDetail={openDetail} />
              </TabsContent>
              <TabsContent value='interception' className='min-h-0'>
                <AuditInterceptionTab />
              </TabsContent>
              <TabsContent value='risk' className='min-h-0'>
                <AuditRiskControlTab />
              </TabsContent>
              <TabsContent value='prehash' className='min-h-0'>
                <AuditPrehashTab />
              </TabsContent>
              <TabsContent value='settings' className='min-h-0'>
                <AuditSettingsTab />
              </TabsContent>
            </div>
          </Tabs>
        </SectionPageLayout.Content>
      </SectionPageLayout>
      <AuditDetailDialog
        eventId={detailId ?? null}
        onOpenChange={(open) => {
          if (!open) {
            setLocalDetailId(null)
            onSearchChange?.({ event_id: undefined })
          }
        }}
        onOpenSession={openSession}
      />
      <RequestContentDialog
        requestId={props.search?.request_id}
        sessionId={sessionId}
        open={!!(props.search?.request_id || sessionId)}
        onOpenChange={(open) => {
          if (!open) {
            setLocalSessionId(undefined)
            onSearchChange?.({
              request_id: undefined,
              session_id: undefined,
            })
          }
        }}
      />
    </>
  )
}

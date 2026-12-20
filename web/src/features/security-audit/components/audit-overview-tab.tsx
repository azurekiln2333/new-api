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
import { Activity, Fingerprint, ShieldAlert, Users } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { StatusBadge } from '@/components/status-badge'
import { Skeleton } from '@/components/ui/skeleton'
import { PanelWrapper } from '@/features/dashboard/components/ui/panel-wrapper'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestamp } from '@/lib/format'

import { categoryLabel, chainReasonLabel } from '../lib/labels'
import type { AuditOverview, AuditRow } from '../types'
import { EmptyPanel, EvidenceLinks } from './audit-primitives'
import { ChainStatusBadge } from './chain-status-badge'

/**
 * Overview: the retained window's totals, category mix, noisiest IPs and the
 * latest high-risk events. Every list may be empty and the coverage line states
 * exactly which period the totals cover.
 */
export function AuditOverviewTab(props: {
  data?: AuditOverview
  error: boolean
  isPending: boolean
  onOpenDetail: (eventId: string) => void
  onRetry: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  if (props.isPending) {
    return (
      <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-4'>
        {Array.from({ length: 4 }, (_, index) => (
          <Skeleton key={index} className='h-28 w-full rounded-xl' />
        ))}
      </div>
    )
  }
  if (props.error || !props.data) {
    return (
      <ErrorState
        title={t('Failed to load the security overview')}
        onRetry={props.onRetry}
      />
    )
  }
  const overview = props.data
  const coverage = overview.coverage
  const chainVerified =
    overview.chain_ok && overview.chain_status === 'verified'
  return (
    <div className='space-y-3'>
      <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-4'>
        <OverviewStat
          icon={<Activity />}
          label={t('Audit records')}
          value={formatNumber(overview.total, locale)}
        />
        <OverviewStat
          icon={<Users />}
          label={t('Last 24 hours')}
          value={formatNumber(overview.last_24h.total, locale)}
          detail={t('{{success}} succeeded · {{failure}} failed', {
            success: formatNumber(overview.last_24h.success, locale),
            failure: formatNumber(overview.last_24h.failure, locale),
          })}
        />
        <OverviewStat
          icon={<ShieldAlert />}
          label={t('High risk')}
          value={formatNumber(overview.high_risk, locale)}
          tone={overview.high_risk > 0 ? 'danger' : undefined}
        />
        <div className='bg-card rounded-xl border p-3'>
          <div className='text-muted-foreground flex items-center gap-1.5 text-xs font-medium'>
            <Fingerprint className='size-3.5' />
            {t('Audit chain')}
          </div>
          <div className='mt-2 flex flex-wrap items-center gap-2'>
            <ChainStatusBadge
              chain={{
                supported: overview.chain_status !== 'unsupported',
                verifiable: chainVerified,
                partial: overview.chain_status === 'partial',
                reason: chainVerified ? undefined : overview.chain_status,
                previous_key_rows: overview.previous_key_rows,
                verified_rows: 0,
                total_rows: 0,
                generation: 0,
              }}
            />
            {!chainVerified && (
              <span className='text-muted-foreground text-xs'>
                {chainReasonLabel(overview.chain_status, t) ||
                  t('Not verified')}
              </span>
            )}
            {(overview.previous_key_rows ?? 0) > 0 && (
              <div className='space-y-1'>
                <span className='text-muted-foreground text-xs'>
                  {t('Previous-key rows: {{count}}', {
                    count: formatNumber(
                      overview.previous_key_rows ?? 0,
                      locale
                    ),
                  })}
                </span>
                <p className='text-muted-foreground text-xs'>
                  {chainVerified
                    ? t(
                        'Only the current segment is verified. {{count}} earlier rows remain stored but cannot be verified without the previous key.',
                        {
                          count: formatNumber(
                            overview.previous_key_rows ?? 0,
                            locale
                          ),
                        }
                      )
                    : t(
                        '{{count}} earlier rows signed with the previous key remain stored but cannot be verified without that key.',
                        {
                          count: formatNumber(
                            overview.previous_key_rows ?? 0,
                            locale
                          ),
                        }
                      )}
                </p>
              </div>
            )}
            {overview.chain_status === 'secret_changed' && (
              <p className='text-muted-foreground text-xs'>
                {t(
                  'A signing-key change does not by itself mean the audit data was tampered with. Starting a new segment keeps existing rows; rows signed with the previous key remain stored but cannot be verified without that key.'
                )}
              </p>
            )}
          </div>
        </div>
      </div>

      <p className='text-muted-foreground text-xs'>
        {t('Totals start from {{date}}', {
          date: formatTimestamp(coverage.coverage_started_at),
        })}
      </p>

      <div className='grid gap-3 lg:grid-cols-2'>
        <PanelWrapper
          title={t('Categories')}
          empty={!overview.categories.length}
          emptyMessage={t('No audit records in this period')}
          height='h-56'
        >
          <ul className='space-y-2'>
            {overview.categories.map((entry) => {
              const share =
                overview.total > 0 ? entry.count / overview.total : 0
              return (
                <li key={entry.category} className='space-y-1'>
                  <div className='flex items-center justify-between gap-2 text-xs'>
                    <span>{categoryLabel(entry.category, t)}</span>
                    <span className='text-muted-foreground tabular-nums'>
                      {formatNumber(entry.count, locale)}
                    </span>
                  </div>
                  <div className='bg-muted h-1.5 overflow-hidden rounded-full'>
                    <div
                      className='bg-chart-1 h-full rounded-full'
                      style={{ width: `${Math.round(share * 100)}%` }}
                    />
                  </div>
                </li>
              )
            })}
          </ul>
        </PanelWrapper>
        <PanelWrapper
          title={t('Top IP addresses')}
          empty={!overview.top_ips.length}
          emptyMessage={t('No IP activity in this period')}
          height='h-56'
        >
          <ul className='space-y-2'>
            {overview.top_ips.map((entry) => (
              <li
                key={entry.ip}
                className='flex items-center justify-between gap-2 text-xs'
              >
                <span className='font-mono'>{entry.ip}</span>
                <span className='flex items-center gap-2'>
                  <StatusBadge
                    label={t('{{count}} failed', {
                      count: entry.failure_count,
                    })}
                    variant={entry.failure_count > 0 ? 'danger' : 'neutral'}
                    copyable={false}
                  />
                  <span className='text-muted-foreground tabular-nums'>
                    {formatNumber(entry.count, locale)}
                  </span>
                </span>
              </li>
            ))}
          </ul>
        </PanelWrapper>
      </div>

      <PanelWrapper
        title={t('Recent high-risk events')}
        empty={!overview.recent_high_risk.length}
        emptyMessage={t('No high-risk events in this period')}
        height='h-40'
      >
        <RecentRows
          rows={overview.recent_high_risk}
          onOpenDetail={props.onOpenDetail}
        />
      </PanelWrapper>
    </div>
  )
}

function OverviewStat(props: {
  icon: React.ReactNode
  label: string
  value: string
  detail?: string
  tone?: 'danger'
}) {
  return (
    <div className='bg-card rounded-xl border p-3'>
      <div className='text-muted-foreground flex items-center gap-1.5 text-xs font-medium'>
        {props.icon}
        {props.label}
      </div>
      <div
        className={
          props.tone === 'danger'
            ? 'text-destructive mt-2 font-mono text-xl font-semibold tabular-nums'
            : 'mt-2 font-mono text-xl font-semibold tabular-nums'
        }
      >
        {props.value}
      </div>
      {props.detail && (
        <p className='text-muted-foreground mt-1 text-xs tabular-nums'>
          {props.detail}
        </p>
      )}
    </div>
  )
}

export function RecentRows(props: {
  rows: AuditRow[]
  onOpenDetail: (eventId: string) => void
}) {
  const { t } = useTranslation()
  if (!props.rows.length) {
    return <EmptyPanel message={t('No high-risk events in this period')} />
  }
  return (
    <ul className='divide-y'>
      {props.rows.map((row) => (
        <li
          key={row.event_id}
          className='flex min-w-0 flex-wrap items-center justify-between gap-2 py-2 text-xs first:pt-0 last:pb-0'
        >
          <div className='min-w-0 space-y-0.5'>
            <div className='flex items-center gap-2'>
              <span className='font-mono font-medium'>{row.action}</span>
              <StatusBadge
                label={row.success ? t('Success') : t('Failed')}
                variant={row.success ? 'success' : 'danger'}
                copyable={false}
              />
            </div>
            <div className='text-muted-foreground truncate'>
              {formatTimestamp(row.created_at)} · {row.username || '—'} ·{' '}
              {row.client_ip || row.ip || '—'}
            </div>
          </div>
          <EvidenceLinks
            eventIds={[row.event_id]}
            onOpen={props.onOpenDetail}
          />
        </li>
      ))}
    </ul>
  )
}

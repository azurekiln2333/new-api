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
import { Activity, Gauge, ListTodo, ScrollText } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { StatusBadge, type StatusVariant } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { toIntlLocale } from '@/i18n/languages'
import { hasPermission } from '@/lib/admin-permissions'
import { formatNumber } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  clearOpsSystemLogs,
  getOpsDashboard,
  getOpsSettings,
  listOpsAlertEvents,
  type OpsAlertEvent,
  type OpsDashboardData,
  type OpsLatencyDistribution,
  type OpsTab,
} from './api'
import { AlertRulesTab } from './components/alert-rules-tab'
import { SystemLogsTab } from './components/system-logs-tab'

const WINDOWS = [300, 900, 3600, 21600, 86400]
const DEFAULT_WINDOW = 3600

function gradeVariant(grade: string): StatusVariant {
  if (grade === 'healthy') return 'success'
  if (grade === 'degraded') return 'warning'
  if (grade === 'critical') return 'danger'
  return 'neutral'
}

function ruleKindLabel(t: (key: string) => string, kind: string): string {
  switch (kind) {
    case 'error_rate':
      return t('Error rate')
    case 'p95_latency':
      return t('P95 latency')
    case 'cpu_pressure':
      return t('CPU pressure')
    case 'channel_unavailable':
      return t('Channel unavailable')
    default:
      return kind
  }
}

/**
 * Ops monitoring center (admin): windowed dashboard, alert rules, alert
 * events and the bounded redacted system log ring. Every capability is checked
 * with the same authz permissions the server enforces: a user without the ops
 * dashboard or system log permission sees the access message instead of data.
 */
export function OpsMonitorPage() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const user = useAuthStore((state) => state.auth.user)
  const canDashboard =
    !!user && user.role >= ROLE.ADMIN && hasPermission(user, 'ops', 'dashboard')
  const canLogs =
    !!user &&
    user.role >= ROLE.ADMIN &&
    hasPermission(user, 'ops', 'system_logs')
  const canRules =
    !!user &&
    user.role >= ROLE.ADMIN &&
    hasPermission(user, 'ops', 'alert_rules')
  // A user may hold only the system_logs permission: open on the first tab
  // they can actually see instead of a blank dashboard tab.
  const visibleTabs: OpsTab[] = [
    ...(canDashboard ? (['dashboard'] as const) : []),
    ...(canRules ? (['rules'] as const) : []),
    ...(canRules ? (['events'] as const) : []),
    ...(canLogs ? (['logs'] as const) : []),
  ]
  const initialTab: OpsTab = visibleTabs[0] ?? 'dashboard'

  const [tab, setTab] = useState<OpsTab>(initialTab)
  const [windowSeconds, setWindowSeconds] = useState(DEFAULT_WINDOW)
  const [showClearLogs, setShowClearLogs] = useState(false)
  const [systemLogsRefresh, setSystemLogsRefresh] = useState(0)
  const activeTab = visibleTabs.includes(tab) ? tab : initialTab

  const dashboardQuery = useQuery({
    queryKey: ['ops-dashboard', windowSeconds],
    queryFn: ({ signal }) => getOpsDashboard(windowSeconds, signal),
    enabled: canDashboard,
    retry: false,
  })
  // The settings endpoint requires the dashboard permission; only request it
  // when this user can read the dashboard.
  const settingsQuery = useQuery({
    queryKey: ['ops-settings'],
    queryFn: getOpsSettings,
    enabled: canDashboard,
    retry: false,
  })

  if (!canDashboard && !canLogs && !canRules) {
    return (
      <SectionPageLayout fixedContent>
        <SectionPageLayout.Title>{t('Ops monitoring')}</SectionPageLayout.Title>
        <SectionPageLayout.Content>
          <div className='flex h-full items-center justify-center'>
            <div className='max-w-md space-y-2 text-center'>
              <Gauge className='text-muted-foreground mx-auto size-8' />
              <h3 className='text-base font-semibold'>
                {t('Ops access required')}
              </h3>
              <p className='text-muted-foreground text-sm'>
                {t('You need the ops monitoring permission to open this page.')}
              </p>
            </div>
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>
    )
  }

  const dashboard = dashboardQuery.data
  const settings = settingsQuery.data

  return (
    <>
      <SectionPageLayout fixedContent>
        <SectionPageLayout.Title>{t('Ops monitoring')}</SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          {dashboard && (
            <StatusBadge
              label={t('Health {{score}}', {
                score: formatNumber(dashboard.health.score, locale),
              })}
              variant={gradeVariant(dashboard.health.grade)}
              copyable={false}
            />
          )}
          <Select
            value={String(windowSeconds)}
            onValueChange={(value) => setWindowSeconds(Number(value))}
          >
            <SelectTrigger aria-label={t('Time window')} className='w-40'>
              <SelectValue>
                {t('{{minutes}} min', { minutes: windowSeconds / 60 })}
              </SelectValue>
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                {WINDOWS.map((value) => (
                  <SelectItem
                    key={value}
                    value={String(value)}
                    className='[&_[data-slot=select-item-text]]:items-center'
                  >
                    {t('{{minutes}} min', { minutes: value / 60 })}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <Tabs
            value={activeTab}
            onValueChange={(value) => setTab(value as OpsTab)}
            className='flex h-full min-h-0 flex-col'
          >
            <div className='-mx-1 shrink-0 overflow-x-auto px-1 pb-2'>
              <TabsList aria-label={t('Ops monitoring views')}>
                {canDashboard && (
                  <TabsTrigger value='dashboard'>{t('Dashboard')}</TabsTrigger>
                )}
                {canRules && (
                  <TabsTrigger value='rules'>{t('Alert rules')}</TabsTrigger>
                )}
                {canRules && (
                  <TabsTrigger value='events'>{t('Alert events')}</TabsTrigger>
                )}
                {canLogs && (
                  <TabsTrigger value='logs'>{t('System logs')}</TabsTrigger>
                )}
              </TabsList>
            </div>
            <div className='min-h-0 flex-1 overflow-y-auto'>
              {canDashboard && (
                <TabsContent value='dashboard' className='min-h-0'>
                  <DashboardTab
                    data={dashboard}
                    loading={dashboardQuery.isPending}
                    error={dashboardQuery.isError}
                    onRetry={() => void dashboardQuery.refetch()}
                  />
                </TabsContent>
              )}
              {canRules && (
                <TabsContent value='rules' className='min-h-0'>
                  <AlertRulesTab />
                </TabsContent>
              )}
              {canRules && (
                <TabsContent value='events' className='min-h-0'>
                  <AlertEventsTab />
                </TabsContent>
              )}
              {canLogs && (
                <TabsContent value='logs' className='min-h-0'>
                  <SystemLogsTab
                    settings={settings}
                    refreshKey={systemLogsRefresh}
                    onRequestClear={() => setShowClearLogs(true)}
                  />
                </TabsContent>
              )}
            </div>
          </Tabs>
        </SectionPageLayout.Content>
      </SectionPageLayout>
      <ConfirmDialog
        open={showClearLogs}
        onOpenChange={setShowClearLogs}
        title={t('Clear system logs')}
        desc={t(
          'This clears the current node system log ring. New log lines continue to be recorded afterwards.'
        )}
        confirmText={t('Clear')}
        destructive
        handleConfirm={() => {
          void clearOpsSystemLogs()
            .then(() => {
              toast.success(t('System logs cleared'))
              setShowClearLogs(false)
              setSystemLogsRefresh((value) => value + 1)
            })
            .catch(() => toast.error(t('Failed to clear system logs')))
        }}
      />
    </>
  )
}

function DashboardTab(props: {
  data: OpsDashboardData | undefined
  loading: boolean
  error: boolean
  onRetry: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  if (props.loading) {
    return (
      <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-4'>
        {Array.from({ length: 4 }, (_, index) => (
          <div key={index} className='bg-card h-28 rounded-xl border p-3' />
        ))}
      </div>
    )
  }
  if (props.error || !props.data) {
    return (
      <ErrorState
        title={t('Failed to load the ops dashboard')}
        onRetry={props.onRetry}
      />
    )
  }
  const data = props.data
  const totals = data.totals
  const latency = data.latency
  return (
    <div className='space-y-3'>
      <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-4'>
        <StatCard
          title={t('Composite gateway health')}
          value={formatNumber(data.health.score, locale)}
          detail={data.health.detail}
          icon={<Gauge className='size-4' />}
          badge={
            <StatusBadge
              label={data.health.grade}
              variant={gradeVariant(data.health.grade)}
              copyable={false}
            />
          }
        />
        <StatCard
          title={t('Requests')}
          value={formatNumber(totals.consume_count, locale)}
          detail={
            totals.unknown_measure > 0
              ? t('{{count}} events carry an unknown measure', {
                  count: totals.unknown_measure,
                })
              : totals.detail
          }
          icon={<Activity className='size-4' />}
        />
        <StatCard
          title={t('Error rate')}
          value={`${formatNumber(data.health.error_rate, locale)}%`}
          detail={t('{{errors}} errors', {
            errors: formatNumber(totals.error_count, locale),
          })}
          icon={<ListTodo className='size-4' />}
        />
        <StatCard
          title={t('Firing alert rules')}
          value={formatNumber(data.firing_rules, locale)}
          detail={t('{{count}} recorded events', {
            count: data.recent_alert_events,
          })}
          icon={<ScrollText className='size-4' />}
          tone={data.firing_rules > 0 ? 'danger' : undefined}
        />
      </div>

      <div className='grid gap-3 lg:grid-cols-2'>
        <Card>
          <CardHeader>
            <CardTitle>{t('Latency percentiles')}</CardTitle>
            <CardDescription>
              {t('Computed from {{samples}} recorded durations', {
                samples: latency.samples,
              })}
            </CardDescription>
          </CardHeader>
          <CardContent>
            {latency.samples === 0 ? (
              <p className='text-muted-foreground text-sm'>
                {t('No duration samples in this window')}
              </p>
            ) : (
              <LatencyTable latency={latency} locale={locale} />
            )}
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>{t('System pressure')}</CardTitle>
            <CardDescription>
              {t('Current process monitor sample')}
            </CardDescription>
          </CardHeader>
          <CardContent className='space-y-1 text-sm'>
            <div className='flex justify-between'>
              <span>{t('CPU')}</span>
              <span className='tabular-nums'>
                {data.system.cpu_sampled
                  ? `${formatNumber(data.system.cpu_percent, locale)}%`
                  : t('No sample')}
              </span>
            </div>
            <div className='flex justify-between'>
              <span>{t('Memory')}</span>
              <span className='tabular-nums'>
                {`${formatNumber(data.system.memory_percent, locale)}%`}
              </span>
            </div>
            <div className='flex justify-between'>
              <span>{t('Disk')}</span>
              <span className='tabular-nums'>
                {`${formatNumber(data.system.disk_percent, locale)}%`}
              </span>
            </div>
            <div className='text-muted-foreground pt-1 text-xs'>
              {t('Coverage: {{coverage}}', { coverage: data.health.coverage })}
            </div>
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>{t('Channel switch rate')}</CardTitle>
            <CardDescription>{data.channel_switch.detail}</CardDescription>
          </CardHeader>
          <CardContent className='space-y-1 text-sm'>
            <div className='flex justify-between'>
              <span>{t('Switches')}</span>
              <span className='tabular-nums'>
                {formatNumber(data.channel_switch.switches, locale)}
              </span>
            </div>
            <div className='flex justify-between'>
              <span>{t('Attempts')}</span>
              <span className='tabular-nums'>
                {formatNumber(data.channel_switch.attempts, locale)}
              </span>
            </div>
            <div className='flex justify-between'>
              <span>{t('Switch rate')}</span>
              <span className='tabular-nums'>
                {`${formatNumber(data.channel_switch.rate, locale)}%`}
              </span>
            </div>
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>{t('Error breakdown')}</CardTitle>
            <CardDescription>
              {t('Grouped retained request errors in this window')}
            </CardDescription>
          </CardHeader>
          <CardContent>
            <ErrorBreakdown data={data} locale={locale} />
          </CardContent>
        </Card>
      </div>

      <Card>
        <CardHeader>
          <CardTitle>{t('Channel health')}</CardTitle>
          <CardDescription>
            {t('Observed channels in this window')}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <ChannelHealthTable data={data} locale={locale} />
        </CardContent>
      </Card>
    </div>
  )
}

function StatCard(props: {
  title: string
  value: string
  detail?: string
  icon: React.ReactNode
  badge?: React.ReactNode
  tone?: 'danger'
}) {
  return (
    <div className='bg-card rounded-xl border p-3'>
      <div className='text-muted-foreground flex items-center justify-between text-xs font-medium'>
        <span className='flex items-center gap-1.5'>
          {props.icon}
          {props.title}
        </span>
        {props.badge}
      </div>
      <div
        className={
          props.tone === 'danger'
            ? 'text-destructive mt-2 text-2xl font-semibold tabular-nums'
            : 'mt-2 text-2xl font-semibold tabular-nums'
        }
      >
        {props.value}
      </div>
      {props.detail && (
        <div className='text-muted-foreground mt-1 truncate text-xs'>
          {props.detail}
        </div>
      )}
    </div>
  )
}

function LatencyTable(props: {
  latency: OpsLatencyDistribution
  locale: string | undefined
}) {
  const { t } = useTranslation()
  const rows = [
    { key: 'p50', label: 'P50', value: props.latency.p50_ms },
    { key: 'p95', label: 'P95', value: props.latency.p95_ms },
    { key: 'p99', label: 'P99', value: props.latency.p99_ms },
    { key: 'avg', label: t('Average'), value: props.latency.avg_ms },
    { key: 'max', label: t('Max'), value: props.latency.max_ms },
  ]
  return (
    <div className='space-y-1 text-sm'>
      {rows.map((row) => (
        <div key={row.key} className='flex justify-between'>
          <span>{row.label}</span>
          <span className='tabular-nums'>
            {formatNumber(row.value, props.locale)} ms
          </span>
        </div>
      ))}
    </div>
  )
}

function ErrorBreakdown(props: {
  data: OpsDashboardData
  locale: string | undefined
}) {
  const { t } = useTranslation()
  if (!props.data.errors || props.data.errors.length === 0) {
    return (
      <p className='text-muted-foreground text-sm'>
        {t('No grouped errors in this window')}
      </p>
    )
  }
  return (
    <ul className='space-y-2 text-sm'>
      {props.data.errors.map((row) => (
        <li
          key={`${row.category}-${row.code}-${row.status_code}`}
          className='flex items-center justify-between gap-2'
        >
          <span className='min-w-0 truncate'>
            <span className='font-mono'>{row.status_code}</span> {row.category}{' '}
            <span className='text-muted-foreground'>/{row.code}</span>
          </span>
          <span className='flex items-center gap-2 tabular-nums'>
            <span>{formatNumber(row.count, props.locale)}</span>
            <span className='text-muted-foreground text-xs'>
              {`${formatNumber(row.share, props.locale)}%`}
            </span>
          </span>
        </li>
      ))}
    </ul>
  )
}

function ChannelHealthTable(props: {
  data: OpsDashboardData
  locale: string | undefined
}) {
  const { t } = useTranslation()
  if (!props.data.channels || props.data.channels.length === 0) {
    return (
      <p className='text-muted-foreground text-sm'>
        {t('No channel activity in this window')}
      </p>
    )
  }
  return (
    <div className='overflow-x-auto'>
      <table className='w-full text-sm'>
        <thead>
          <tr className='text-muted-foreground border-b text-left text-xs'>
            <th className='py-1 pr-2'>{t('Channel')}</th>
            <th className='py-1 pr-2 text-right'>{t('Success')}</th>
            <th className='py-1 pr-2 text-right'>{t('Errors')}</th>
            <th className='py-1 text-right'>{t('Error rate')}</th>
          </tr>
        </thead>
        <tbody>
          {props.data.channels.map((channel) => (
            <tr key={channel.channel_id} className='border-b last:border-b-0'>
              <td className='py-1 pr-2'>
                {channel.channel_name || `#${channel.channel_id}`}
              </td>
              <td className='py-1 pr-2 text-right tabular-nums'>
                {formatNumber(channel.success_count, props.locale)}
              </td>
              <td className='py-1 pr-2 text-right tabular-nums'>
                {formatNumber(channel.error_count, props.locale)}
              </td>
              <td className='py-1 text-right tabular-nums'>
                {`${formatNumber(channel.error_rate, props.locale)}%`}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function eventStatusVariant(status: OpsAlertEvent['status']) {
  return status === 'firing' ? 'danger' : 'success'
}

function AlertEventsTab() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const eventsQuery = useQuery({
    queryKey: ['ops-alert-events'],
    queryFn: () => listOpsAlertEvents({ page: 1, pageSize: 50 }),
    retry: false,
  })
  const events: OpsAlertEvent[] = eventsQuery.data?.items ?? []
  return (
    <div className='space-y-3'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h3 className='text-sm font-semibold'>{t('Alert events')}</h3>
        <Button
          variant='outline'
          size='sm'
          onClick={() => void eventsQuery.refetch()}
        >
          {t('Refresh')}
        </Button>
      </div>
      <Card>
        <CardContent>
          {eventsQuery.isPending && (
            <p className='text-muted-foreground text-sm'>{t('Loading...')}</p>
          )}
          {!eventsQuery.isPending && events.length === 0 && (
            <p className='text-muted-foreground text-sm'>
              {t('No alert events recorded yet')}
            </p>
          )}
          {!eventsQuery.isPending && events.length > 0 && (
            <ul className='space-y-2 text-sm'>
              {events.map((event) => (
                <li
                  key={event.id}
                  className='flex flex-wrap items-center justify-between gap-2 border-b pb-2 last:border-b-0'
                >
                  <span className='min-w-0'>
                    <span className='font-medium'>
                      {event.rule_name || `#${event.rule_id}`}
                    </span>{' '}
                    <span className='text-muted-foreground'>
                      {ruleKindLabel(t, event.kind)}
                    </span>
                  </span>
                  <span className='flex items-center gap-2 text-xs'>
                    <StatusBadge
                      label={event.status}
                      variant={eventStatusVariant(event.status)}
                      copyable={false}
                    />
                    <span className='tabular-nums'>
                      {formatNumber(event.observed_value, locale)} /{' '}
                      {formatNumber(event.threshold, locale)}
                    </span>
                  </span>
                </li>
              ))}
            </ul>
          )}
        </CardContent>
      </Card>
    </div>
  )
}

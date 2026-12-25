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
import {
  ArrowUpRight,
  Cpu,
  ListOrdered,
  ShieldCheck,
  ShieldOff,
} from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { StatusBadge } from '@/components/status-badge'
import { Alert, AlertAction, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { listRequestPluginInstances } from '@/features/task-plugins/api'
import { PluginIcon } from '@/features/task-plugins/components/plugin-icon'
import { REQUEST_PLUGIN_INSTANCES_QUERY_KEY } from '@/features/task-plugins/lib/request-plugins'
import type { RequestPluginInstance } from '@/features/task-plugins/types'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatNumber } from '@/lib/format'
import { resolveLocalizedText } from '@/lib/localized-text'
import { ROLE } from '@/lib/roles'
import {
  getServerErrorStatus,
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { unbanAuditUser } from '../api'
import type { ApiEnvelope } from '../types'
import { EmptyPanel } from './audit-primitives'

/**
 * The rule and reviewer plugins the security center relies on. Their settings
 * stay on the Request processing page; this view only reports whether the
 * instances that enforce them are present and enabled.
 */
const RISK_CONTROL_PLUGINS = [
  'request-filter',
  'content-moderation',
  'request-redact',
] as const

/**
 * Runtime contract for the server-owned background reviewer and C3/C6 state.
 * The page does not infer any of these values from the saved plugin instances:
 * queue, CPU, suspicion and bans are runtime facts returned by the server.
 */
export interface RiskControlRuntime {
  queue: {
    depth: number
    capacity: number
    workers_active: number
    workers_total: number
  }
  cpu_paused: boolean
  cpu_usage: number
  cpu_threshold: number
  auto_ban: {
    enabled: boolean
    threshold: number
    window_seconds: number
  }
  suspicion: {
    window_seconds: number
    accounts: Array<{
      user_id: number
      username: string
      score: number
      confirmed_violations: number
      last_seen: number
    }>
  }
  banned: Array<{
    user_id: number
    username: string
    banned_at: number
    violations: number
  }>
  record_retention: {
    record_non_hits: boolean
    hit_retention_days: number
    non_hit_retention_days: number
  }
}

const RISK_CONTROL_RUNTIME_PATH = '/api/security-audit/risk-control'

class RiskControlRuntimeUnsupportedError extends Error {
  constructor() {
    super('The risk control runtime endpoint is not supported by this server')
    this.name = 'RiskControlRuntimeUnsupportedError'
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return Boolean(value) && typeof value === 'object' && !Array.isArray(value)
}

function isNonNegativeNumber(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0
}

function isNonNegativeInteger(value: unknown): value is number {
  return isNonNegativeNumber(value) && Number.isInteger(value)
}

function isBoolean(value: unknown): value is boolean {
  return typeof value === 'boolean'
}

function isRiskControlRuntime(value: unknown): value is RiskControlRuntime {
  if (!isRecord(value)) return false
  const queue = value.queue
  const autoBan = value.auto_ban
  const suspicion = value.suspicion
  const retention = value.record_retention
  if (!isRecord(queue) || !isRecord(autoBan) || !isRecord(suspicion)) {
    return false
  }
  if (!isRecord(retention)) return false
  if (
    !isNonNegativeInteger(queue.depth) ||
    !isNonNegativeInteger(queue.capacity) ||
    !isNonNegativeInteger(queue.workers_active) ||
    !isNonNegativeInteger(queue.workers_total) ||
    !isBoolean(value.cpu_paused) ||
    !isNonNegativeNumber(value.cpu_usage) ||
    !isNonNegativeNumber(value.cpu_threshold) ||
    !isBoolean(autoBan.enabled) ||
    !isNonNegativeInteger(autoBan.threshold) ||
    !isNonNegativeInteger(autoBan.window_seconds) ||
    !isNonNegativeInteger(suspicion.window_seconds) ||
    !isBoolean(retention.record_non_hits) ||
    !isNonNegativeInteger(retention.hit_retention_days) ||
    !isNonNegativeInteger(retention.non_hit_retention_days)
  ) {
    return false
  }
  if (!Array.isArray(suspicion.accounts) || !Array.isArray(value.banned)) {
    return false
  }
  if (
    !suspicion.accounts.every(
      (account) =>
        isRecord(account) &&
        isNonNegativeInteger(account.user_id) &&
        typeof account.username === 'string' &&
        isNonNegativeNumber(account.score) &&
        isNonNegativeInteger(account.confirmed_violations) &&
        isNonNegativeNumber(account.last_seen)
    )
  ) {
    return false
  }
  return value.banned.every(
    (account) =>
      isRecord(account) &&
      isNonNegativeInteger(account.user_id) &&
      typeof account.username === 'string' &&
      isNonNegativeNumber(account.banned_at) &&
      isNonNegativeInteger(account.violations)
  )
}

/**
 * Read the server-owned runtime projection. A missing endpoint is a supported
 * deployment state while the backend capability is being rolled out, but it
 * is never converted into zero CPU, an empty queue, or no bans. Unit tests may
 * mock this HTTP boundary; production has no fallback data.
 */
async function readRiskControlRuntime(
  signal?: AbortSignal
): Promise<RiskControlRuntime> {
  try {
    const response = await api.get<ApiEnvelope<unknown>>(
      RISK_CONTROL_RUNTIME_PATH,
      {
        signal,
        disableDuplicate: true,
        skipErrorHandler: true,
      }
    )
    const envelope = requireServerSuccess(response.data)
    if (envelope.success !== true || !isRiskControlRuntime(envelope.data)) {
      throw new Error('Invalid risk control runtime response')
    }
    return envelope.data
  } catch (error) {
    const status = getServerErrorStatus(error)
    if (status === 404 || status === 501) {
      throw new RiskControlRuntimeUnsupportedError()
    }
    throw error
  }
}

/**
 * Risk control: read-only status of the existing request-processing plugin
 * instances plus the server-reported C3/C6 runtime. Nothing here edits a rule
 * or reviewer: the center links to the page that already owns that
 * configuration, so there is one rule editor. The unban entry is visible to
 * root only and never sends a request until the audited endpoint exists.
 */
export function AuditRiskControlTab() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const role = useAuthStore((state) => state.auth.user?.role ?? 0)
  const isRoot = role >= ROLE.SUPER_ADMIN
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const [unbanningUserId, setUnbanningUserId] = useState<number | null>(null)
  const instancesQuery = useQuery({
    queryKey: REQUEST_PLUGIN_INSTANCES_QUERY_KEY,
    queryFn: () => listRequestPluginInstances(),
    retry: false,
  })
  const runtimeQuery = useQuery({
    queryKey: ['security-audit-risk-control'],
    queryFn: ({ signal }) => readRiskControlRuntime(signal),
    retry: false,
    meta: { errorToast: false },
  })

  const runtime = runtimeQuery.data
  let banWindow = ''
  if (runtime) {
    const seconds = runtime.auto_ban.window_seconds
    const windowUnits = [
      { seconds: 86400, unit: 'day' },
      { seconds: 3600, unit: 'hour' },
      { seconds: 60, unit: 'minute' },
      { seconds: 1, unit: 'second' },
    ] as const
    const exactUnit = windowUnits.find(
      (candidate) => seconds > 0 && seconds % candidate.seconds === 0
    )
    // Unit inflection is not ordinary number formatting: Intl supplies the
    // exact duration and locale's plural form without rounding a partial day.
    banWindow = new Intl.NumberFormat(locale, {
      style: 'unit',
      unit: exactUnit?.unit ?? 'second',
      unitDisplay: 'long',
      maximumFractionDigits: 0,
    }).format(seconds / (exactUnit?.seconds ?? 1))
  }
  const relevant = (instancesQuery.data ?? []).filter((instance) =>
    (RISK_CONTROL_PLUGINS as readonly string[]).includes(instance.plugin)
  )
  const missing = RISK_CONTROL_PLUGINS.filter(
    (plugin) => !relevant.some((instance) => instance.plugin === plugin)
  )
  const enabled = relevant.filter((instance) => instance.enabled).length
  const runtimeUnsupported =
    runtimeQuery.error instanceof RiskControlRuntimeUnsupportedError

  const unbanAccount = async (account: {
    user_id: number
    username: string
  }) => {
    if (!isRoot || unbanningUserId !== null) return
    setUnbanningUserId(account.user_id)
    try {
      const proof = await verification.requestVerification({
        scope: 'audit.unban',
        context: { user_id: account.user_id },
        title: t('Unban account'),
        description: t('Confirm your identity before unbanning {{username}}.', {
          username: account.username || `#${account.user_id}`,
        }),
      })
      if (!proof) return
      await unbanAuditUser(account.user_id, proof.proof_token)
      toast.success(t('Account unbanned'))
      await queryClient.invalidateQueries({
        queryKey: ['security-audit-risk-control'],
      })
    } catch (error) {
      toast.error(
        getServerErrorMessage(error, t('Failed to unban the account'))
      )
    } finally {
      setUnbanningUserId(null)
    }
  }

  return (
    <div className='space-y-3'>
      <section className='bg-card rounded-xl border p-3 sm:p-4'>
        <div className='flex min-w-0 flex-wrap items-start justify-between gap-2'>
          <div className='min-w-0 space-y-1'>
            <h3 className='flex items-center gap-1.5 text-sm font-semibold'>
              <ShieldCheck className='size-4' />
              {t('Request rule and review status')}
            </h3>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Blocking, moderation and redaction rules are the request processing plugins. This view reports their status; change them on the Request processing page.'
              )}
            </p>
          </div>
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='gap-1'
            render={<a href='/request-processing' />}
            role='link'
          >
            {t('Open request processing')}
            <ArrowUpRight className='size-3.5' />
          </Button>
        </div>
        {instancesQuery.isSuccess && (
          <p className='text-muted-foreground mt-2 text-xs tabular-nums'>
            {t('{{enabled}} of {{total}} instances enabled', {
              enabled: formatNumber(enabled, locale),
              total: formatNumber(relevant.length, locale),
            })}
          </p>
        )}
      </section>

      {instancesQuery.isPending && (
        <div
          role='status'
          aria-label={t('Request processing')}
          aria-busy='true'
        >
          <Skeleton className='h-72 w-full rounded-xl' />
        </div>
      )}
      {instancesQuery.isError && (
        <ErrorState
          title={t('Failed to load request processing instances')}
          onRetry={() => void instancesQuery.refetch()}
        />
      )}
      {instancesQuery.isSuccess && relevant.length === 0 && (
        <EmptyPanel
          message={t(
            'No request processing instance for blocking, moderation or redaction is configured'
          )}
        />
      )}
      {instancesQuery.isSuccess && relevant.length > 0 && (
        <ul className='bg-card divide-y rounded-xl border'>
          {relevant.map((instance) => (
            <InstanceRow
              key={instance.id}
              instance={instance}
              language={i18n.language}
            />
          ))}
        </ul>
      )}

      {instancesQuery.isSuccess && missing.length > 0 && (
        <p className='text-muted-foreground text-xs'>
          {t('Not configured: {{plugins}}', {
            plugins: missing.join(', '),
          })}
        </p>
      )}

      {runtimeQuery.isError && runtimeUnsupported && (
        <Alert>
          <AlertDescription>
            {t('Runtime interface is not supported by this server.')}
          </AlertDescription>
          <AlertAction>
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={() => void runtimeQuery.refetch()}
            >
              {t('Retry')}
            </Button>
          </AlertAction>
        </Alert>
      )}
      {runtimeQuery.isError && !runtimeUnsupported && (
        <ErrorState
          title={t('Failed to load risk control status')}
          onRetry={() => void runtimeQuery.refetch()}
          className='min-h-0'
        />
      )}

      <div className='grid gap-3 sm:grid-cols-2'>
        <section
          role='region'
          aria-label={t('Background review runtime')}
          className='bg-card rounded-xl border p-3 sm:p-4'
        >
          <h3 className='flex items-center gap-1.5 text-sm font-semibold'>
            <Cpu className='size-4' />
            {t('Background review runtime')}
          </h3>
          <RuntimePanelState
            label={t('Background review runtime')}
            query={runtimeQuery}
          >
            {runtime && (
              <>
                <div className='mt-2 flex flex-wrap items-center gap-1.5'>
                  <StatusBadge
                    label={
                      runtime.cpu_paused
                        ? t('Paused: CPU above threshold')
                        : t('CPU below threshold')
                    }
                    variant={runtime.cpu_paused ? 'warning' : 'success'}
                    copyable={false}
                  />
                  <span className='text-muted-foreground text-xs tabular-nums'>
                    {t('CPU {{usage}}% of {{threshold}}%', {
                      usage: formatNumber(runtime.cpu_usage, locale),
                      threshold: formatNumber(runtime.cpu_threshold, locale),
                    })}
                  </span>
                </div>
                <dl className='mt-3 grid grid-cols-2 gap-x-4 gap-y-1.5 text-xs'>
                  <RuntimeRow
                    label={t('Queue')}
                    value={t('{{depth}} of {{capacity}}', {
                      depth: formatNumber(runtime.queue.depth, locale),
                      capacity: formatNumber(runtime.queue.capacity, locale),
                    })}
                  />
                  <RuntimeRow
                    label={t('Workers')}
                    value={t('{{active}} of {{total}}', {
                      active: formatNumber(
                        runtime.queue.workers_active,
                        locale
                      ),
                      total: formatNumber(runtime.queue.workers_total, locale),
                    })}
                  />
                </dl>
                <p className='text-muted-foreground mt-2 text-xs'>
                  {t(
                    'The background reviewer pauses while gateway CPU is above its threshold and never delays relay requests.'
                  )}
                </p>
              </>
            )}
          </RuntimePanelState>
        </section>

        <section
          role='region'
          aria-label={t('Automatic ban')}
          className='bg-card rounded-xl border p-3 sm:p-4'
        >
          <h3 className='flex items-center gap-1.5 text-sm font-semibold'>
            <ShieldOff className='size-4' />
            {t('Automatic ban')}
          </h3>
          <RuntimePanelState label={t('Automatic ban')} query={runtimeQuery}>
            {runtime && (
              <>
                <div className='mt-2 flex flex-wrap items-center gap-1.5'>
                  <StatusBadge
                    label={runtime.auto_ban.enabled ? t('Enabled') : t('Off')}
                    variant={runtime.auto_ban.enabled ? 'danger' : 'neutral'}
                    copyable={false}
                  />
                  {runtime.auto_ban.enabled && (
                    <span className='text-muted-foreground text-xs'>
                      {t('{{count}} confirmed violations within {{window}}', {
                        count: formatNumber(runtime.auto_ban.threshold, locale),
                        window: banWindow,
                      })}
                    </span>
                  )}
                </div>
                <p className='text-muted-foreground mt-2 text-xs'>
                  {runtime.auto_ban.enabled
                    ? t(
                        'Only confirmed violations count toward the threshold; suspicion alone never bans an account.'
                      )
                    : t(
                        'Automatic ban is off until an operator enables it. Only confirmed violations count toward the threshold; suspicion alone never bans an account.'
                      )}
                </p>
              </>
            )}
          </RuntimePanelState>
        </section>
      </div>

      <SuspicionPanel runtime={runtime} locale={locale} query={runtimeQuery} />

      <RecordRetentionPanel
        runtime={runtime}
        locale={locale}
        query={runtimeQuery}
      />

      <section
        role='region'
        aria-label={t('Banned accounts')}
        className='bg-card rounded-xl border p-3 sm:p-4'
      >
        <h3 className='flex items-center gap-1.5 text-sm font-semibold'>
          <ListOrdered className='size-4' />
          {t('Banned accounts')}
        </h3>
        <RuntimePanelState label={t('Banned accounts')} query={runtimeQuery}>
          {runtime && (
            <>
              {runtime.banned.length === 0 ? (
                <p className='text-muted-foreground mt-2 text-xs'>
                  {t('No account is banned by automatic review.')}
                </p>
              ) : (
                <ul className='mt-2 divide-y'>
                  {runtime.banned.map((account) => (
                    <li
                      key={account.user_id}
                      className='flex min-w-0 flex-wrap items-center justify-between gap-2 py-2 text-xs first:pt-0 last:pb-0'
                    >
                      <span className='min-w-0 truncate'>
                        {account.username || `#${account.user_id}`}
                      </span>
                      <span className='text-muted-foreground tabular-nums'>
                        {t('{{count}} confirmed violations', {
                          count: formatNumber(account.violations, locale),
                        })}
                      </span>
                      <UnbanEntry
                        isRoot={isRoot}
                        isBusy={unbanningUserId !== null}
                        onUnban={() => void unbanAccount(account)}
                      />
                    </li>
                  ))}
                </ul>
              )}
              <p className='text-muted-foreground mt-2 text-xs'>
                {t('Unban is a root action and needs re-authentication.')}
              </p>
            </>
          )}
        </RuntimePanelState>
      </section>

      {verification.isActive && (
        <SecureVerificationDialog {...verification.dialogProps} />
      )}
    </div>
  )
}

function InstanceRow(props: {
  instance: RequestPluginInstance
  language: string
}) {
  const { t } = useTranslation()
  const name =
    resolveLocalizedText(props.instance.name, props.language) ||
    props.instance.plugin
  let scope = t('Channels only')
  if (props.instance.global) scope = t('All requests')
  else if (props.instance.groups.length) {
    scope = props.instance.groups.join(', ')
  }
  return (
    <li className='flex min-w-0 flex-wrap items-center justify-between gap-2 p-3 first:rounded-t-xl last:rounded-b-xl'>
      <div className='flex min-w-0 items-center gap-2'>
        <PluginIcon
          plugin={{ key: props.instance.plugin, name, hasIcon: false }}
          size={18}
        />
        <div className='min-w-0'>
          <p className='min-w-0 text-sm font-medium break-words'>{name}</p>
          <p className='text-muted-foreground text-xs break-words'>
            {props.instance.plugin} · {scope}
          </p>
        </div>
      </div>
      <StatusBadge
        label={props.instance.enabled ? t('Enabled') : t('Disabled')}
        variant={props.instance.enabled ? 'success' : 'neutral'}
        copyable={false}
      />
    </li>
  )
}

function SuspicionPanel(props: {
  runtime: RiskControlRuntime | undefined
  locale: string | undefined
  query: { isPending: boolean; isError: boolean }
}) {
  const { t } = useTranslation()
  const accounts = props.runtime?.suspicion.accounts ?? []
  return (
    <section
      role='region'
      aria-label={t('Suspicion scores')}
      className='bg-card rounded-xl border p-3 sm:p-4'
    >
      <h3 className='text-sm font-semibold'>{t('Suspicion scores')}</h3>
      <RuntimePanelState label={t('Suspicion scores')} query={props.query}>
        {props.runtime && (
          <>
            <p className='text-muted-foreground mt-1 text-xs'>
              {t(
                'Suspicion accumulates from flagged turns over the window. It is evidence for review, not a ban decision.'
              )}
            </p>
            {accounts.length === 0 ? (
              <p className='text-muted-foreground mt-2 text-xs'>
                {t('No account has accumulated suspicion in this window.')}
              </p>
            ) : (
              <ul className='mt-2 divide-y'>
                {accounts.map((account) => (
                  <li
                    key={account.user_id}
                    className='flex min-w-0 flex-wrap items-center justify-between gap-2 py-2 text-xs first:pt-0 last:pb-0'
                  >
                    <span className='min-w-0 truncate'>
                      {account.username || `#${account.user_id}`}
                    </span>
                    <span className='flex items-center gap-2'>
                      <span className='text-muted-foreground tabular-nums'>
                        {t('Score {{score}}', {
                          score: formatNumber(account.score, props.locale),
                        })}
                      </span>
                      <StatusBadge
                        label={t('{{count}} confirmed', {
                          count: formatNumber(
                            account.confirmed_violations,
                            props.locale
                          ),
                        })}
                        variant={
                          account.confirmed_violations > 0
                            ? 'warning'
                            : 'neutral'
                        }
                        copyable={false}
                      />
                    </span>
                  </li>
                ))}
              </ul>
            )}
          </>
        )}
      </RuntimePanelState>
    </section>
  )
}

/**
 * C6: review-record retention and the non-hit switch. Both belong to the same
 * instance config as the reviewer, so this panel reports them and points at
 * the one settings page that writes them. It never adds a second retention
 * control.
 */
function RecordRetentionPanel(props: {
  runtime: RiskControlRuntime | undefined
  locale: string | undefined
  query: { isPending: boolean; isError: boolean }
}) {
  const { t } = useTranslation()
  const retention = props.runtime?.record_retention
  return (
    <section
      role='region'
      aria-label={t('Review record retention')}
      className='bg-card rounded-xl border p-3 sm:p-4'
    >
      <h3 className='text-sm font-semibold'>{t('Review record retention')}</h3>
      <RuntimePanelState
        label={t('Review record retention')}
        query={props.query}
      >
        {retention && (
          <>
            <dl className='mt-2 grid gap-x-6 gap-y-1.5 text-xs sm:grid-cols-2'>
              <div className='flex min-w-0 items-baseline justify-between gap-2'>
                <dt className='text-muted-foreground shrink-0'>
                  {t('Record non-hits')}
                </dt>
                <dd>
                  <StatusBadge
                    label={retention.record_non_hits ? t('On') : t('Off')}
                    variant={retention.record_non_hits ? 'success' : 'neutral'}
                    copyable={false}
                  />
                </dd>
              </div>
              <div className='flex min-w-0 items-baseline justify-between gap-2'>
                <dt className='text-muted-foreground shrink-0'>
                  {t('Hit retention')}
                </dt>
                <dd className='font-mono tabular-nums'>
                  {retention.hit_retention_days > 0
                    ? t('{{count}} days', {
                        count: formatNumber(
                          retention.hit_retention_days,
                          props.locale
                        ),
                      })
                    : t('Audit retention')}
                </dd>
              </div>
              <div className='flex min-w-0 items-baseline justify-between gap-2'>
                <dt className='text-muted-foreground shrink-0'>
                  {t('Non-hit retention')}
                </dt>
                <dd className='font-mono tabular-nums'>
                  {retention.non_hit_retention_days > 0
                    ? t('{{count}} days', {
                        count: formatNumber(
                          retention.non_hit_retention_days,
                          props.locale
                        ),
                      })
                    : t('Audit retention')}
                </dd>
              </div>
            </dl>
            <p className='text-muted-foreground mt-2 text-xs'>
              {t(
                'Hit and non-hit retention belong to the request processing instance. Expiring these records never deletes a signed audit row.'
              )}
            </p>
          </>
        )}
      </RuntimePanelState>
    </section>
  )
}

function RuntimePanelState(props: {
  label: string
  query: { isPending: boolean; isError: boolean }
  children: ReactNode
}) {
  const { t } = useTranslation()
  if (props.query.isPending) {
    return (
      <div
        role='status'
        aria-label={props.label}
        aria-busy='true'
        className='mt-2'
      >
        <Skeleton className='h-5 w-32' />
      </div>
    )
  }
  if (props.query.isError) {
    return (
      <div className='mt-2'>
        <StatusBadge
          label={t('Not available')}
          variant='neutral'
          copyable={false}
        />
      </div>
    )
  }
  return props.children
}

/**
 * The unban entry is rendered only for root. It reuses the shared
 * secure-verification dialog with the `audit.unban` scope and the account id
 * as the proof context, then calls the audited unban endpoint.
 */
function UnbanEntry(props: {
  isRoot: boolean
  isBusy: boolean
  onUnban: () => void
}) {
  const { t } = useTranslation()
  if (!props.isRoot) return null
  return (
    <Button
      type='button'
      variant='outline'
      size='sm'
      disabled={props.isBusy}
      onClick={props.onUnban}
    >
      {t('Unban')}
    </Button>
  )
}

function RuntimeRow(props: { label: string; value: string }) {
  return (
    <div className='flex min-w-0 items-baseline justify-between gap-2'>
      <dt className='text-muted-foreground shrink-0'>{props.label}</dt>
      <dd className='min-w-0 truncate font-mono tabular-nums'>{props.value}</dd>
    </div>
  )
}

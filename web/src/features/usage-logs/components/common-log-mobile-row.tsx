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
import type { Cell } from '@tanstack/react-table'
import { ChevronDown } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StatusBadge, type StatusVariant } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import dayjs from '@/lib/dayjs'
import { formatLogQuota, formatNumber, formatUseTime } from '@/lib/format'
import { isAdminRole, ROLE } from '@/lib/roles'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import type { UsageLog } from '../data/schema'
import {
  formatLogTokenSummary,
  formatModelName,
  getResponseTimeColor,
  getLogKeyLabel,
  logTokenName,
  parseLogOther,
  renderLogContent,
} from '../lib/format'
import { summarizeLogAudit } from '../lib/request-content'
import {
  getLogTypeConfig,
  isDisplayableLogType,
  isTimingLogType,
} from '../lib/utils'
import { CommonLogMobileCard } from './common-log-mobile-card'
import { RequestPluginLogMarker } from './request-plugin-record'
import { StreamTpsCell } from './timing-metrics-cell'
import { useUsageLogsContext } from './usage-logs-provider'

/**
 * One dense two-line log row. Line 1 answers "what, where, how much" and line 2
 * "how big, how long, how it ended"; tapping expands a height-limited summary
 * that only carries the facts the row cannot show. The full card view stays
 * one tap away through the same expand interaction.
 */
export function CommonLogMobileRow<TData>(props: {
  log: UsageLog
  cells: Map<string, Cell<TData, unknown>>
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { sensitiveVisible } = useUsageLogsContext()
  const [expanded, setExpanded] = useState(false)

  const log = props.log
  const other = parseLogOther(log.other)
  const displayable = isDisplayableLogType(log.type)
  const timing = isTimingLogType(log.type)
  const model = formatModelName(log)
  const config = getLogTypeConfig(log.type)

  const showTime = props.cells.has('created_at')
  const showModel = displayable && props.cells.has('model_name')
  const showChannel = displayable && props.cells.has('channel')
  const showCost = displayable && props.cells.has('quota')
  const showTokens =
    displayable &&
    props.cells.has('prompt_tokens') &&
    (log.prompt_tokens > 0 || log.completion_tokens > 0)
  const showUseTime = timing && props.cells.has('use_time') && log.use_time > 0
  const showTokenName =
    displayable && props.cells.has('token_name') && !!log.token_name
  const showUser = props.cells.has('user') && !!log.username
  const showIp = props.cells.has('ip')

  const channelLabel =
    log.channel > 0
      ? [log.channel_name, `#${log.channel}`].filter(Boolean).join(' ')
      : ''
  const keyLabel = showChannel && log.channel > 0 ? getLogKeyLabel(other) : null
  const displayedKeyLabel = sensitiveVisible ? keyLabel : '••••'
  const group = log.group || other?.group || ''
  const nodeName = props.cells.has('node_name')
    ? other?.admin_info?.node_name || ''
    : ''
  const cacheRead = other?.cache_tokens ?? 0
  const cacheWrite =
    (other?.cache_creation_tokens_5m ?? 0) +
      (other?.cache_creation_tokens_1h ?? 0) ||
    other?.cache_creation_tokens ||
    0

  const tokensPerSecond =
    log.use_time > 0 && log.completion_tokens > 0
      ? log.completion_tokens / log.use_time
      : null
  const streamFailed =
    log.is_stream === true &&
    other?.stream_status != null &&
    other.stream_status.status !== 'ok'
  // The observe hit is written under admin_info only, so this count is zero for
  // any payload a regular user can receive. Gating on the role keeps the badge
  // off even if such a payload were ever delivered.
  const role = useAuthStore((state) => state.auth.user?.role ?? ROLE.GUEST)
  const observedHits = isAdminRole(role)
    ? countObservedHits(other?.admin_info?.request_plugins ?? [])
    : 0
  const adminInfo = isAdminRole(role) ? other?.admin_info : undefined
  const auditSummary = displayable ? summarizeLogAudit(adminInfo) : null
  const showAuditMarker =
    displayable &&
    isAdminRole(role) &&
    (auditSummary != null || Boolean(other?.request_plugins?.length))

  // Operation logs carry rendered content instead of model/token metrics.
  const contentPreview = displayable
    ? ''
    : (renderLogContent(other, t) ?? log.content ?? '')

  // The expanded summary only repeats nothing: every line here is absent from
  // the row above. The full channel name is one such line, because the row
  // truncates it to keep the model readable; it is plain text so it cannot
  // impersonate a channel badge. Group is skipped on operation logs, which
  // have no model row to attribute it to.
  const expandedFacts: string[] = []
  if (showChannel && channelLabel) {
    expandedFacts.push(
      `${t('Channel')} ${sensitiveVisible ? channelLabel : '••••'}${keyLabel !== null ? ` · ${t('Key')}: ${displayedKeyLabel}` : ''}`
    )
  }
  if (group && displayable && props.cells.has('token_name')) {
    expandedFacts.push(`${t('Group')} ${group}`)
  }
  if (nodeName) {
    expandedFacts.push(
      `${t('Processing Node')} ${sensitiveVisible ? nodeName : '••••'}`
    )
  }
  if (cacheRead > 0) {
    expandedFacts.push(`${t('Cache')} ↓ ${formatNumber(cacheRead, locale)}`)
  }
  if (cacheWrite > 0) {
    expandedFacts.push(`${t('Cache')} ↑ ${formatNumber(cacheWrite, locale)}`)
  }
  if (streamFailed) {
    const softErrors = other?.stream_status?.error_count ?? 0
    expandedFacts.push(
      softErrors > 0
        ? `${t('Stream Status')} ${t('Error')} · ${t('Soft Errors')} ${softErrors}`
        : `${t('Stream Status')} ${t('Error')}`
    )
  }

  return (
    <div className='@container/log-row min-w-0' data-slot='mobile-log-row'>
      <div className='flex min-w-0 flex-col gap-1 px-3 py-1.5'>
        <div
          className='flex min-w-0 items-center gap-2'
          data-slot='mobile-log-primary'
        >
          {showTime && (
            <span className='text-muted-foreground shrink-0 text-[11px] tabular-nums'>
              {dayjs.unix(log.created_at).format('MM-DD HH:mm:ss')}
            </span>
          )}
          <StatusBadge
            label={t(config.label)}
            variant={config.color as StatusVariant}
            copyable={false}
            showDot
            className='h-4 shrink-0 px-0 text-[11px]'
          />
          {showModel && (
            <span className='text-foreground min-w-0 flex-1 truncate text-[13px] leading-4 font-medium'>
              {model.name || '-'}
            </span>
          )}
          {!showModel && <span className='min-w-0 flex-1' />}
          {showCost && (
            <span className='text-foreground shrink-0 text-xs font-medium tabular-nums'>
              {formatLogQuota(log.quota)}
            </span>
          )}
        </div>
        <div className='flex min-w-0 items-center gap-2 text-[11px] leading-4'>
          <Button
            type='button'
            variant='ghost'
            aria-expanded={expanded}
            onClick={() => setExpanded((value) => !value)}
            className='text-muted-foreground hover:text-foreground h-auto min-w-0 flex-1 items-center justify-start gap-2 px-0 py-0 text-left text-[11px] leading-4 font-normal whitespace-normal'
          >
            {contentPreview ? (
              <span className='min-w-0 flex-1 truncate'>{contentPreview}</span>
            ) : (
              <>
                {showTokens && (
                  <span className='shrink-0 tabular-nums'>
                    ↑{formatLogTokenSummary(log.prompt_tokens)} ↓
                    {formatLogTokenSummary(log.completion_tokens)}
                  </span>
                )}
                {showChannel && channelLabel && (
                  <span
                    className={cn(
                      'text-foreground/80 flex min-w-0 flex-1 items-center gap-1',
                      keyLabel !== null && 'min-w-12'
                    )}
                  >
                    <span className='min-w-0 flex-1 truncate'>
                      {sensitiveVisible ? channelLabel : '••••'}
                    </span>
                    {keyLabel !== null && (
                      <StatusBadge
                        label={displayedKeyLabel ?? undefined}
                        aria-label={`${t('Key')} ${displayedKeyLabel}`}
                        copyable={false}
                        variant='neutral'
                        size='sm'
                        showDot={false}
                        className='h-4 max-w-[60%] overflow-hidden px-0 text-[11px]'
                      />
                    )}
                  </span>
                )}
                {!showChannel && <span className='min-w-0 flex-1' />}
                {showTokenName && (
                  <span
                    className={cn(
                      'max-w-[38%] shrink-0 truncate',
                      keyLabel !== null && 'min-w-0 shrink'
                    )}
                  >
                    {sensitiveVisible ? logTokenName(log, t) : '••••'}
                  </span>
                )}
                {showUser && (
                  <span
                    className={cn(
                      'max-w-[30%] shrink-0 truncate',
                      keyLabel !== null && 'min-w-0 shrink'
                    )}
                  >
                    {sensitiveVisible ? log.username : '••••'}
                  </span>
                )}
                {/* The caller IP stays on the collapsed row: it is a list
                    column, not a hidden detail. */}
                {showIp && (
                  <span className='shrink-0 font-mono tabular-nums'>
                    {log.ip || t('Not recorded')}
                  </span>
                )}
                {showUseTime && (
                  <span
                    className={cn(
                      'shrink-0 tabular-nums',
                      timingTextClass(log.use_time, log.completion_tokens)
                    )}
                  >
                    {formatUseTime(log.use_time)}
                  </span>
                )}
              </>
            )}
          </Button>
          {!contentPreview && timing && props.cells.has('is_stream') && (
            <StreamTpsCell
              compact
              className={cn(
                'shrink-0',
                !streamFailed && 'hidden @min-[20rem]/log-row:flex'
              )}
              isStream={log.is_stream}
              isTask={other?.is_task === true}
              isSyncTask={other?.task_sync === true}
              tokensPerSecond={tokensPerSecond}
              streamStatus={other?.stream_status}
            />
          )}
          <ChevronDown
            aria-hidden='true'
            className={cn(
              'text-muted-foreground size-3.5 shrink-0 transition-transform',
              expanded && 'rotate-180'
            )}
          />
        </div>
      </div>
      {showAuditMarker && (
        <div className='min-w-0 px-3 pb-1.5'>
          <RequestPluginLogMarker
            items={other?.request_plugins}
            adminInfo={adminInfo}
          />
        </div>
      )}
      {expanded && (
        <div
          className='border-border/40 max-h-40 overflow-y-auto border-t px-3 pt-2 pb-2.5'
          data-slot='mobile-log-expanded'
        >
          {contentPreview ? (
            <p className='text-foreground text-[11px] leading-4 [overflow-wrap:anywhere] whitespace-pre-wrap'>
              {contentPreview}
            </p>
          ) : (
            <div className='flex min-w-0 flex-col gap-1 text-[11px] leading-4'>
              {expandedFacts.length > 0 ? (
                <ul className='text-muted-foreground flex min-w-0 flex-col gap-1'>
                  {expandedFacts.map((fact) => (
                    <li key={fact} className='min-w-0 [overflow-wrap:anywhere]'>
                      {fact}
                    </li>
                  ))}
                </ul>
              ) : (
                <p className='text-muted-foreground/70 min-w-0'>
                  {t('No additional details recorded')}
                </p>
              )}
            </div>
          )}
          <details className='mt-2 border-t border-dashed pt-2'>
            <summary className='text-muted-foreground cursor-pointer text-[11px] leading-4'>
              {t('Full details')}
            </summary>
            <div className='pt-2'>
              <CommonLogMobileCard log={log} cells={props.cells} />
            </div>
          </details>
        </div>
      )}
    </div>
  )
}

/** Mirrors the desktop timing bar colour so a dense row keeps the latency signal. */
function timingTextClass(seconds: number, completionTokens: number): string {
  const variant = getResponseTimeColor(seconds, completionTokens)
  if (variant === 'success') return 'text-success'
  if (variant === 'warning') return 'text-warning'
  return 'text-destructive'
}

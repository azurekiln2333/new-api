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
  ArrowDownToLine,
  ArrowUpFromLine,
  Coins,
  Server,
  Sigma,
  Waypoints,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { StatusBadge } from '@/components/status-badge'
import { StatusRateBars } from '@/features/performance-metrics/components/status-rate-bars'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuotaWithCurrency } from '@/lib/currency'
import { formatNumber, formatTimestampToDate, formatTokens } from '@/lib/format'

import type { ChannelModelUsage, ChannelUsageDetail } from '../../types'

function OverviewMetric(props: {
  icon: React.ComponentType<{ className?: string }>
  label: string
  value: string
}) {
  const Icon = props.icon

  return (
    <div className='bg-background flex min-w-0 items-center gap-2 px-3 py-2.5'>
      <Icon
        className='text-muted-foreground/70 size-3.5 shrink-0'
        aria-hidden='true'
      />
      <div className='min-w-0 flex-1'>
        <div className='text-muted-foreground truncate text-[10px] font-medium tracking-wider uppercase'>
          {props.label}
        </div>
        <div className='text-foreground font-mono text-sm font-semibold break-words tabular-nums'>
          {props.value}
        </div>
      </div>
    </div>
  )
}

function UsageOverview(props: {
  usage: ChannelUsageDetail
  usedQuota: number
  unknownEmpty: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const usage = props.usage

  return (
    <div className='bg-muted/20 grid overflow-hidden rounded-lg border sm:grid-cols-2 xl:grid-cols-3'>
      <OverviewMetric
        icon={Sigma}
        label={t('Total tokens')}
        value={
          props.unknownEmpty ? '—' : formatTokens(usage.total_tokens, locale)
        }
      />
      <OverviewMetric
        icon={ArrowDownToLine}
        label={t('Input tokens')}
        value={
          props.unknownEmpty ? '—' : formatTokens(usage.prompt_tokens, locale)
        }
      />
      <OverviewMetric
        icon={ArrowUpFromLine}
        label={t('Output tokens')}
        value={
          props.unknownEmpty
            ? '—'
            : formatTokens(usage.completion_tokens, locale)
        }
      />
      <OverviewMetric
        icon={Waypoints}
        label={t('Requests')}
        value={
          props.unknownEmpty ? '—' : formatNumber(usage.request_count, locale)
        }
      />
      <OverviewMetric
        icon={Coins}
        label={t('Consumed quota')}
        value={formatQuotaWithCurrency(props.usedQuota, {
          digitsLarge: 2,
          digitsSmall: 4,
          locale,
        })}
      />
    </div>
  )
}

function ModelUsageList(props: {
  models: ChannelModelUsage[]
  coverageComplete: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)

  return (
    <ul aria-label={t('Model status')} className='flex min-w-0 flex-col gap-3'>
      {props.models.map((model) => {
        const knownUsage =
          props.coverageComplete || hasObservedModelUsage(model)
        const metrics = [
          {
            label: t('Input tokens'),
            value: knownUsage ? formatTokens(model.prompt_tokens, locale) : '—',
          },
          {
            label: t('Output tokens'),
            value: knownUsage
              ? formatTokens(model.completion_tokens, locale)
              : '—',
          },
          {
            label: t('Total tokens'),
            value: knownUsage ? formatTokens(model.total_tokens, locale) : '—',
          },
          {
            label: t('Requests'),
            value: knownUsage ? formatNumber(model.request_count, locale) : '—',
          },
          {
            label: t('Last used'),
            value:
              knownUsage || model.last_used_at !== 0
                ? formatTimestampToDate(model.last_used_at)
                : '—',
          },
        ]

        return (
          <li key={model.model_name} className='min-w-0 rounded-lg border p-3'>
            <div className='flex min-w-0 flex-wrap items-start justify-between gap-2'>
              <h4 className='min-w-0 flex-[1_1_12rem] font-mono text-sm font-medium wrap-anywhere'>
                {model.model_name}
              </h4>
              <StatusBadge
                label={model.enabled ? t('Enabled') : t('Disabled')}
                variant={model.enabled ? 'success' : 'neutral'}
                size='sm'
                copyable={false}
                showDot={false}
                className='shrink-0'
              />
            </div>
            <div className='mt-2 flex min-w-0 items-center gap-2'>
              <span className='text-muted-foreground text-xs'>
                {t('Status')}
              </span>
              {/* The same five bars and tooltip as the model square, scoped to
                  this channel's requests for this model. */}
              <StatusRateBars windows={model.success_rate_windows} />
            </div>
            <dl className='mt-3 grid min-w-0 grid-cols-2 gap-x-4 gap-y-3 sm:grid-cols-3'>
              {metrics.map((metric) => (
                <div key={metric.label} className='min-w-0'>
                  <dt className='text-muted-foreground text-xs wrap-anywhere'>
                    {metric.label}
                  </dt>
                  <dd className='mt-0.5 font-mono text-sm wrap-anywhere whitespace-normal tabular-nums'>
                    {metric.value}
                  </dd>
                </div>
              ))}
            </dl>
          </li>
        )
      })}
    </ul>
  )
}

function hasObservedModelUsage(model: ChannelModelUsage): boolean {
  return (
    model.request_count !== 0 ||
    model.prompt_tokens !== 0 ||
    model.completion_tokens !== 0 ||
    model.total_tokens !== 0 ||
    model.quota !== 0 ||
    model.last_used_at !== 0
  )
}

/** Totals plus the per-model usage and status list of one channel. */
export function ChannelUsageSummary(props: {
  usage: ChannelUsageDetail
  usedQuota: number
}) {
  const { t } = useTranslation()
  const usage = props.usage
  const unknownEmpty =
    usage.coverage?.complete !== true &&
    usage.request_count === 0 &&
    usage.prompt_tokens === 0 &&
    usage.completion_tokens === 0 &&
    usage.total_tokens === 0 &&
    usage.quota === 0 &&
    usage.models.every((model) => !hasObservedModelUsage(model))

  return (
    <div className='space-y-6'>
      <section className='space-y-3' aria-label={t('Model usage')}>
        <h3 className='text-muted-foreground text-xs font-semibold tracking-wider uppercase'>
          {t('Model usage')}
        </h3>
        <UsageOverview
          usage={usage}
          usedQuota={props.usedQuota}
          unknownEmpty={unknownEmpty}
        />
      </section>

      <section
        className='flex min-w-0 flex-col gap-3'
        aria-label={t('Model status')}
      >
        <h3 className='text-muted-foreground text-xs font-semibold tracking-wider uppercase'>
          {t('Model status')}
        </h3>
        {usage.models.length > 0 ? (
          <ModelUsageList
            models={usage.models}
            coverageComplete={usage.coverage?.complete === true}
          />
        ) : (
          <EmptyState
            icon={Server}
            title={
              usage.coverage?.complete === true
                ? t('No usage recorded yet')
                : t('No verified usage data available')
            }
            className='min-h-[200px] border'
          />
        )}
      </section>
    </div>
  )
}

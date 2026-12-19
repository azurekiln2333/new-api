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
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { StaggerContainer, StaggerItem } from '@/components/page-transition'
import {
  getSiteUsageSummary,
  getUserQuotaDates,
} from '@/features/dashboard/api'
import { useSummaryCardsConfig } from '@/features/dashboard/hooks/use-dashboard-config'
import type { QuotaDataItem } from '@/features/dashboard/types'
import { useStatus } from '@/hooks/use-status'
import { toIntlLocale } from '@/i18n/languages'
import { getCurrencyLabel, isCurrencyDisplayEnabled } from '@/lib/currency'
import { formatCompactNumber, formatNumber, formatQuota } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { computeTimeRange } from '@/lib/time'
import { useAuthStore } from '@/stores/auth-store'

import { StatCard } from '../ui/stat-card'

const SUMMARY_SPARKLINE_BUCKETS = 12

type SummarySparklineKey = 'usage' | 'requests' | 'tokens'

function getBucketIndex(
  timestamp: number,
  start: number,
  end: number,
  bucketCount: number
): number {
  if (end <= start) return 0
  const ratio = (timestamp - start) / (end - start)
  return Math.min(bucketCount - 1, Math.max(0, Math.floor(ratio * bucketCount)))
}

function buildSummarySparklines(
  data: QuotaDataItem[],
  start: number,
  end: number
): Record<SummarySparklineKey, number[]> {
  const usage = Array.from({ length: SUMMARY_SPARKLINE_BUCKETS }, () => 0)
  const requests = Array.from({ length: SUMMARY_SPARKLINE_BUCKETS }, () => 0)
  const tokens = Array.from({ length: SUMMARY_SPARKLINE_BUCKETS }, () => 0)

  for (const item of data) {
    const timestamp = Number(item.created_at) || start
    const index = getBucketIndex(
      timestamp,
      start,
      end,
      SUMMARY_SPARKLINE_BUCKETS
    )
    usage[index] += Number(item.quota) || 0
    requests[index] += Number(item.count) || 0
    tokens[index] += Number(item.token_used) || 0
  }

  return {
    usage,
    requests,
    tokens,
  }
}

function getSummarySparkline(
  key: string,
  sparklineData: Record<SummarySparklineKey, number[]>
): number[] | undefined {
  if (key === 'usage') return sparklineData.usage
  if (key === 'requests') return sparklineData.requests
  if (key === 'tokens') return sparklineData.tokens
  return undefined
}

export function SummaryCards() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const user = useAuthStore((state) => state.auth.user)
  const { status, loading } = useStatus()

  const summaryTimeRange = useMemo(() => computeTimeRange(1), [])
  const usedQuota = Number(user?.used_quota ?? 0)
  const requestCount = Number(user?.request_count ?? 0)
  const canReadSiteSummary = (user?.role ?? ROLE.GUEST) >= ROLE.ADMIN

  const siteSummaryQuery = useQuery({
    queryKey: [
      'dashboard',
      'overview',
      'site-summary',
      user?.id,
      user?.role,
      summaryTimeRange.start_timestamp,
      summaryTimeRange.end_timestamp,
    ],
    enabled: Boolean(user?.id) && canReadSiteSummary,
    queryFn: async ({ signal }) => {
      const response = requireServerSuccess(
        await getSiteUsageSummary(summaryTimeRange, signal)
      )
      const summary = response.data
      if (
        !summary ||
        summary.start_timestamp !== summaryTimeRange.start_timestamp ||
        summary.end_timestamp !== summaryTimeRange.end_timestamp ||
        !Array.isArray(summary.trend) ||
        !summary.last_24h ||
        !summary.historical ||
        ![
          summary.last_24h.quota,
          summary.last_24h.token_used,
          summary.last_24h.count,
          summary.historical.quota,
          summary.historical.count,
        ].every((value) => Number.isFinite(value) && value >= 0)
      ) {
        throw createServerError(response, 'Failed to load usage statistics')
      }
      return summary
    },
    staleTime: 60 * 1000,
    retry: false,
    meta: { errorToast: false },
  })
  // Disabled queries can retain data; authorization also gates render-time use.
  const siteSummary =
    canReadSiteSummary && siteSummaryQuery.isSuccess
      ? siteSummaryQuery.data
      : undefined

  const usageTrendQuery = useQuery({
    queryKey: [
      'dashboard',
      'overview',
      'summary-sparklines',
      user?.id,
      user?.role,
      summaryTimeRange.start_timestamp,
      summaryTimeRange.end_timestamp,
    ],
    enabled: Boolean(user?.id),
    queryFn: async ({ signal }) =>
      requireServerSuccess(
        await getUserQuotaDates(
          {
            start_timestamp: summaryTimeRange.start_timestamp,
            end_timestamp: summaryTimeRange.end_timestamp,
            default_time: 'hour',
          },
          false,
          signal
        )
      ),
    staleTime: 60 * 1000,
  })

  const summaryValues = useMemo(() => {
    return {
      usedDisplay: formatQuota(usedQuota),
      requestCountDisplay: formatNumber(requestCount),
    }
  }, [requestCount, usedQuota])

  const currencyEnabledFromStore = isCurrencyDisplayEnabled()
  const statusCurrencyFlag =
    typeof status?.display_in_currency === 'boolean'
      ? Boolean(status.display_in_currency)
      : undefined
  const currencyEnabled =
    statusCurrencyFlag !== undefined
      ? statusCurrencyFlag
      : currencyEnabledFromStore
  const currencyLabel = currencyEnabled ? getCurrencyLabel() : 'Tokens'

  const sparklineData = useMemo(
    () =>
      buildSummarySparklines(
        usageTrendQuery.data?.data ?? [],
        summaryTimeRange.start_timestamp,
        summaryTimeRange.end_timestamp
      ),
    [
      summaryTimeRange.end_timestamp,
      summaryTimeRange.start_timestamp,
      usageTrendQuery.data?.data,
    ]
  )

  const recentUsage = useMemo(
    () =>
      (usageTrendQuery.data?.data ?? []).reduce(
        (total, item) => total + (Number(item.quota) || 0),
        0
      ),
    [usageTrendQuery.data?.data]
  )

  const recentTokens = useMemo(
    () =>
      (usageTrendQuery.data?.data ?? []).reduce(
        (total, item) => total + (Number(item.token_used) || 0),
        0
      ),
    [usageTrendQuery.data?.data]
  )
  const hasIncompleteCoverage =
    !usageTrendQuery.isPending &&
    ((usageTrendQuery.isError && !usageTrendQuery.data) ||
      (usageTrendQuery.data?.coverage?.complete !== true &&
        (usageTrendQuery.data?.data?.length ?? 0) === 0))
  const recentUsageDisplay = hasIncompleteCoverage
    ? '—'
    : formatQuota(recentUsage)

  const siteSparklines = useMemo(
    () =>
      siteSummary &&
      (siteSummary.recent_coverage?.complete === true ||
        siteSummary.trend.length > 0)
        ? buildSummarySparklines(
            siteSummary.trend,
            summaryTimeRange.start_timestamp,
            summaryTimeRange.end_timestamp
          )
        : undefined,
    [siteSummary, summaryTimeRange]
  )
  const todayUsageDisplay = recentUsageDisplay

  const items = useSummaryCardsConfig({
    ...summaryValues,
    todayUsageDisplay,
    tokensDisplay: hasIncompleteCoverage
      ? '—'
      : formatCompactNumber(recentTokens, locale),
    currencyEnabled,
    currencyLabel,
  }).map((config, index) => {
    const tones = ['accent-1', 'accent-2', 'accent-3'] as const
    let sparkline: number[] | undefined
    if (!hasIncompleteCoverage) {
      sparkline =
        config.key === 'todayUsage'
          ? sparklineData.usage
          : getSummarySparkline(config.key, sparklineData)
    }

    let siteTotal: number | undefined
    let personalTotal = usedQuota
    let siteDisplay = ''
    const recent = config.key === 'todayUsage' || config.key === 'tokens'
    if (siteSummary) {
      if (config.key === 'todayUsage') {
        siteTotal = siteSummary.last_24h.quota
        personalTotal = recentUsage
        siteDisplay = formatQuota(siteTotal)
      } else if (config.key === 'tokens') {
        siteTotal = siteSummary.last_24h.token_used
        personalTotal = recentTokens
        siteDisplay = formatCompactNumber(siteTotal, locale)
      } else if (config.key === 'usage') {
        siteTotal = siteSummary.historical.quota
        siteDisplay = formatQuota(siteTotal)
      } else if (config.key === 'requests') {
        siteTotal = siteSummary.historical.count
        personalTotal = requestCount
        siteDisplay = formatNumber(siteTotal, locale)
      }
    }
    const siteCoverage = recent
      ? siteSummary?.recent_coverage
      : siteSummary?.historical_coverage
    const comparable =
      siteCoverage?.complete === true &&
      (!recent || usageTrendQuery.data?.coverage?.complete === true) &&
      !hasIncompleteCoverage
    let comparisonValue = siteDisplay
    if (siteTotal !== undefined && comparable) {
      const share = siteTotal > 0 ? (personalTotal / siteTotal) * 100 : 0
      comparisonValue = t('{{total}} · {{share}} share', {
        total: siteDisplay,
        share: `${formatNumber(Number.isFinite(share) ? share : 0, locale)}%`,
      })
    }
    const details =
      siteTotal !== undefined
        ? [
            {
              label:
                siteCoverage?.complete === true
                  ? t('Site-wide')
                  : t('Site-wide (observed)'),
              value: comparisonValue,
              tone: 'muted' as const,
            },
          ]
        : undefined
    let comparisonSparkline: number[] | undefined
    if (siteSparklines && !hasIncompleteCoverage) {
      comparisonSparkline =
        config.key === 'todayUsage'
          ? siteSparklines.usage
          : getSummarySparkline(config.key, siteSparklines)
    }

    return {
      key: config.key,
      title: config.title,
      value: config.value,
      details,
      comparisonSparkline,
      desc: config.description,
      icon: config.icon,
      tone: tones[index % tones.length],
      sparkline,
      sparklineVariant: 'line' as const,
    }
  })

  return (
    <div className='bg-card overflow-hidden rounded-2xl border shadow-none'>
      <div className='flex flex-col gap-2.5 p-3 sm:gap-3 sm:p-5'>
        <div className='flex flex-wrap items-start justify-between gap-3'>
          <div className='flex flex-col gap-1'>
            <h3 className='text-sm font-semibold sm:text-base'>
              {t('Usage at a glance')}
            </h3>
            <p className='text-muted-foreground text-xs sm:text-sm'>
              {t('Monitor balance, usage, and request volume')}
            </p>
          </div>
        </div>
        <StaggerContainer className='grid grid-cols-2 gap-1.5 sm:gap-3 lg:grid-cols-4'>
          {items.map((it) => (
            <StaggerItem
              key={it.key}
              className='bg-background/60 rounded-lg border px-2 py-1.5 sm:rounded-xl sm:p-3'
            >
              <StatCard
                title={it.title}
                value={it.value}
                description={it.desc}
                icon={it.icon}
                tone={it.tone}
                valueLabel={t('Personal')}
                details={it.details}
                comparisonSparkline={it.comparisonSparkline}
                sparkline={it.sparkline}
                sparklineVariant={it.sparklineVariant}
                loading={loading}
                compactMobile
              />
            </StaggerItem>
          ))}
        </StaggerContainer>
      </div>
    </div>
  )
}

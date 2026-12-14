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
// ----------------------------------------------------------------------------
// Rankings types
// ----------------------------------------------------------------------------
//
// Shape of the real data shown on the /rankings page.

import type { TFunction } from 'i18next'

import type { StatisticsCoverage } from '@/lib/statistics-coverage-types'

export const CANONICAL_RANKING_PERIODS = [
  'calendar_today',
  'calendar_week',
  'calendar_month',
  'calendar_year',
  'rolling_24h',
  'rolling_7d',
  'rolling_30d',
  'rolling_365d',
  'all',
] as const

export type CanonicalRankingPeriod = (typeof CANONICAL_RANKING_PERIODS)[number]

export const LEGACY_RANKING_PERIODS = [
  'today',
  'week',
  'month',
  'year',
] as const

export type LegacyRankingPeriod = (typeof LEGACY_RANKING_PERIODS)[number]
export type RankingPeriod = CanonicalRankingPeriod | LegacyRankingPeriod

export const RANKING_PERIOD_OPTIONS: Array<{
  id: CanonicalRankingPeriod
  group: 'calendar' | 'rolling' | 'all'
}> = [
  { id: 'calendar_today', group: 'calendar' },
  { id: 'calendar_week', group: 'calendar' },
  { id: 'calendar_month', group: 'calendar' },
  { id: 'calendar_year', group: 'calendar' },
  { id: 'rolling_24h', group: 'rolling' },
  { id: 'rolling_7d', group: 'rolling' },
  { id: 'rolling_30d', group: 'rolling' },
  { id: 'rolling_365d', group: 'rolling' },
  { id: 'all', group: 'all' },
]

export const RANKING_PERIOD_VALUES = [
  ...CANONICAL_RANKING_PERIODS,
  ...LEGACY_RANKING_PERIODS,
] as const

/** Old URLs retain their original rolling windows, never calendar semantics. */
export function normalizeRankingPeriod(
  period?: string | null
): CanonicalRankingPeriod {
  if (isCanonicalRankingPeriod(period)) return period
  switch (period) {
    case 'today':
      return 'rolling_24h'
    case 'week':
      return 'rolling_7d'
    case 'month':
      return 'rolling_30d'
    case 'year':
      return 'rolling_365d'
    default:
      return 'rolling_7d'
  }
}

export function isCanonicalRankingPeriod(
  period: string | null | undefined
): period is CanonicalRankingPeriod {
  return (CANONICAL_RANKING_PERIODS as readonly string[]).includes(period ?? '')
}

/** Shared labels keep the selector and both chart captions on one contract. */
export function getRankingPeriodLabel(
  period: RankingPeriod,
  t: TFunction
): string {
  switch (normalizeRankingPeriod(period)) {
    case 'calendar_today':
      return t('Rankings period: Today')
    case 'calendar_week':
      return t('Rankings period: This week')
    case 'calendar_month':
      return t('Rankings period: This month')
    case 'calendar_year':
      return t('Rankings period: This year')
    case 'rolling_24h':
      return t('Rankings period: Last 24 hours')
    case 'rolling_7d':
      return t('Rankings period: Last 7 days')
    case 'rolling_30d':
      return t('Rankings period: Last 30 days')
    case 'rolling_365d':
      return t('Rankings period: Last 365 days')
    case 'all':
      return t('Rankings period: All time')
    default:
      return t('Rankings period: Last 7 days')
  }
}

export type RankingCategoryId =
  | 'all'
  | 'programming'
  | 'roleplay'
  | 'marketing'
  | 'translation'
  | 'science'
  | 'finance'
  | 'health'
  | 'legal'
  | 'education'
  | 'productivity'
  | 'multimodal'

export type RankingTokenTotals = {
  total_tokens: number
  cache_read_tokens: number
  cache_creation_tokens: number
}

export type ModelRanking = {
  rank: number
  /** Previous rank in the same period; undefined means "new". */
  previous_rank?: number
  model_name: string
  vendor: string
  vendor_icon?: string
  category: RankingCategoryId
  /** Total tokens routed through this model in the period. */
  total_tokens: number
  cache_read_tokens: number
  cache_creation_tokens: number
  /** Share of all tokens served (0..1). */
  share: number
  /** Period-over-period change in token volume (%). */
  growth_pct: number
}

export type VendorRanking = {
  rank: number
  vendor: string
  vendor_icon?: string
  total_tokens: number
  cache_read_tokens: number
  cache_creation_tokens: number
  share: number
  growth_pct: number
  /** Number of distinct models from this vendor with traffic. */
  models_count: number
  /** Top model from this vendor in the period. */
  top_model: string
}

export type RankingMover = {
  model_name: string
  vendor: string
  vendor_icon?: string
  /** Positive = climbed, negative = dropped. */
  rank_delta: number
  current_rank: number
  /** Token-volume change percent. */
  growth_pct: number
}

/**
 * One sample of a model's token usage at a given timestamp.
 * Flat shape ready to feed VChart's stacked-bar spec.
 */
export type ModelHistoryPoint = {
  ts: string
  /** Pre-formatted x-axis label (e.g. "May 5", "12:00"). */
  label: string
  /** Model display name shown in tooltip / legend. */
  model: string
  vendor: string
  /** Token count routed through the model in this bucket. */
  tokens: number
}

export type ModelHistorySeries = {
  /** Flat points ready for VChart, ordered oldest → newest. */
  points: ModelHistoryPoint[]
  /** Models that appear in the series, sorted by total tokens desc. */
  models: Array<{ name: string; vendor: string; total: number }>
  /** Bucket count (used for sizing axis ticks). */
  buckets: number
}

/**
 * One sample of a vendor's market share at a given timestamp. `share` is
 * normalised within the bucket (sums to 1.0 across all vendors at the same
 * `ts`); `tokens` is preserved for tooltip use.
 */
export type VendorSharePoint = {
  ts: string
  label: string
  vendor: string
  share: number
  tokens: number
}

export type VendorShareSeries = {
  /** Flat points ready for VChart, ordered oldest → newest. */
  points: VendorSharePoint[]
  /** Vendors that appear in the series, sorted by aggregate tokens desc. */
  vendors: Array<{ name: string; total: number; share: number }>
  buckets: number
}

export type RankingsSnapshot = {
  totals: RankingTokenTotals
  // Overall (all categories) ------------------------------------------------
  models: ModelRanking[]
  vendors: VendorRanking[]
  /** Largest rank gainers in this period. */
  top_movers: RankingMover[]
  /** Largest rank losers in this period. */
  top_droppers: RankingMover[]
  /** Stacked-bar history of token usage by model over the period. */
  models_history: ModelHistorySeries
  /** 100%-stacked area history of token share by vendor over the period. */
  vendor_share_history: VendorShareSeries
}

export type RankingsResponse = {
  success: boolean
  message?: string
  data: RankingsSnapshot
  coverage?: StatisticsCoverage
  previous_coverage?: StatisticsCoverage
}

// ----------------------------------------------------------------------------
// Model usage drawer
// ----------------------------------------------------------------------------

export type RankingModelUsageTotals = {
  requests: number
  tokens: number
  quota: number
}

/**
 * One user's ranking row inside the model usage drawer.
 *
 * When `masked` is true, `user_id` is absent. Signed-in viewers receive a
 * partial `display_name` for other users; anonymous viewers receive an opaque
 * placeholder. Full non-self names are restricted to administrators.
 */
export type RankingModelUsageUser = {
  rank: number
  masked: boolean
  display_name: string
  user_id?: number
  requests: number
  tokens: number
  quota: number
}

export type RankingModelUsage = {
  model_name: string
  period: RankingPeriod
  start_time: number
  end_time: number
  totals: RankingModelUsageTotals
  users: RankingModelUsageUser[]
}

export type RankingModelUsageResponse = {
  success: boolean
  message?: string
  data: RankingModelUsage
  coverage?: StatisticsCoverage
}

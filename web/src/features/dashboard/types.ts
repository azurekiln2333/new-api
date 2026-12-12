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
import type { StatisticsCoverage } from '@/lib/statistics-coverage-types'
import type { TimeGranularity } from '@/lib/time'

export type { StatisticsCoverage }

// ============================================================================
// Quota & Usage Data Types
// ============================================================================

export interface QuotaDataItem {
  id?: number
  user_id?: number
  username?: string
  model_name?: string
  created_at: number
  cache_read_tokens?: number
  cache_creation_tokens?: number
  token_used?: number
  count?: number
  quota?: number
}

export interface QuotaDataResponse {
  success: boolean
  data: QuotaDataItem[]
  coverage?: StatisticsCoverage
}

/** Aggregated site-only counters; the server caches this read for 60 seconds. */
export interface SiteUsageSummary {
  generated_at: number
  start_timestamp: number
  end_timestamp: number
  last_24h: { quota: number; token_used: number; count: number }
  historical: { quota: number; count: number }
  trend: QuotaDataItem[]
  recent_coverage: StatisticsCoverage
  historical_coverage: StatisticsCoverage
}

export interface SiteUsageSummaryResponse {
  success: boolean
  message?: string
  data?: SiteUsageSummary
}

export interface FlowQuotaDataItem {
  user_id?: number
  username?: string
  node_name?: string
  use_group?: string
  token_id?: number
  token_name?: string
  channel_id?: number
  channel_name?: string
  model_name?: string
  token_used?: number
  count?: number
  quota?: number
}

export interface FlowQuotaDataResponse {
  success: boolean
  data?: FlowQuotaDataItem[]
  coverage?: StatisticsCoverage
  message?: string
}

export type FlowMetric = 'quota' | 'tokens' | 'requests'

export type FlowOverflowMode = 'aggregate' | 'hide'

export type FlowRole = 'user' | 'admin' | 'root'

export type FlowNodeKind =
  | 'user'
  | 'node'
  | 'token'
  | 'group'
  | 'model'
  | 'channel'

export interface FlowNodeFilter {
  kind: FlowNodeKind
  id: string
}

export interface FlowLinkSelection {
  source: string
  target: string
}

export interface FlowBuildOptions {
  role?: FlowRole
  selectedUsers?: string[]
  selectedNodes?: FlowNodeFilter[]
  activeNode?: FlowNodeFilter
  activeLink?: FlowLinkSelection
  colorPalette?: readonly string[]
  visibleStages?: FlowNodeKind[]
  topNodeLimit?: number
  overflowMode?: FlowOverflowMode
  // When true, sensitive node labels (users, tokens, nodes, groups, channels)
  // are partially masked in the rendered graph while keeping node identity so
  // the Sankey shape stays intact.
  maskSensitive?: boolean
  // Resolves the label for a token whose record no longer exists (deleted).
  // Lets the caller inject a localized string such as "Deleted (123)".
  deletedTokenLabel?: (tokenId: number) => string
  otherNodeLabel?: (kind: FlowNodeKind) => string
}

export interface DashboardFlowNode {
  id: string
  label: string
  kind: FlowNodeKind
  value: number
  requests: number
  quota: number
  tokens: number
  color: string
  colorKey: string
  highlighted?: boolean
  dimmed?: boolean
}

export interface DashboardFlowLink {
  source: string
  target: string
  value: number
  requests: number
  quota: number
  tokens: number
  sourceLabel: string
  targetLabel: string
  color: string
  linkColor: string
  linkAlpha: number
  hoverColor: string
  colorKey: string
  share: number
  highlighted?: boolean
  dimmed?: boolean
}

export interface DashboardFlowGraph {
  nodes: DashboardFlowNode[]
  links: DashboardFlowLink[]
}

export interface FlowUserFilterOption {
  value: string
  label: string
  valueLabel: string
  valueRaw: number
  color: string
}

export interface FlowNodeFilterOption {
  kind: FlowNodeKind
  value: string
  label: string
  valueLabel: string
  valueRaw: number
  color: string
}

export interface FlowFilterOptions {
  users: FlowUserFilterOption[]
  nodes: FlowNodeFilterOption[]
}

export interface FlowSummary {
  quota: number
  tokens: number
  requests: number
}

export interface ProcessedFlowData {
  summary: FlowSummary
  flow: DashboardFlowGraph
  filterOptions: FlowFilterOptions
}

// ============================================================================
// Uptime Monitoring Types
// ============================================================================

export interface UptimeMonitor {
  name: string
  uptime: number
  status: number
  group?: string
}

export interface UptimeGroupResult {
  categoryName: string
  monitors: UptimeMonitor[]
}

// ============================================================================
// Dashboard Filter Types
// ============================================================================

export interface DashboardFilters {
  start_timestamp?: Date
  end_timestamp?: Date
  time_granularity?: TimeGranularity
  username?: string
}

export type ConsumptionDistributionChartType = 'bar' | 'area'

// The charts that mix several models can show the same buckets measured in
// consumed quota or in tokens.
export type ChartMetric = 'quota' | 'tokens'

export type ModelAnalyticsChartTab = 'trend' | 'proportion' | 'top'

export interface DashboardChartPreferences {
  consumptionDistributionChart: ConsumptionDistributionChartType
  modelAnalyticsChart: ModelAnalyticsChartTab
  defaultTimeRangeDays: number
  defaultTimeGranularity: TimeGranularity
}

// User analytics selections are held by the dashboard parent so they survive
// switching between dashboard sub-sections, matching the model/flow filters.
export interface UserChartsFilters {
  timeGranularity: TimeGranularity
  selectedRange: number
  topUserLimit: number
}

// ============================================================================
// API Info Types
// ============================================================================

export interface ApiInfoItem {
  url: string
  route: string
  description: string
  color: string
  /** Persistent entry id assigned by the settings editor. */
  id: number
}

// ----------------------------------------------------------------------------
// Instance resource summary
// ----------------------------------------------------------------------------

export type InstanceResourceStatus =
  | 'healthy'
  | 'stale'
  | 'unknown'
  | 'disabled'

export type InstanceMonitoringStatus = 'enabled' | 'disabled' | 'unknown'

export type InstanceResourceUsage = {
  /** null means the value is unknown, not zero. */
  cpu_percent: number | null
  memory_percent: number | null
  storage_percent: number | null
}

export type InstanceResourceSummary = {
  /** Stable key derived from the configured entry id (never a node name). */
  key: string
  /** Configured route label of the entry that keys this group. */
  name: string
  status: InstanceResourceStatus
  /** Configured public API URLs bound to this instance. */
  domains: string[]
  /**
   * Public binding membership; never join by URL. Older servers omit this
   * field, so their resource readings remain unassociated.
   */
  entry_ids?: number[]
  resources: InstanceResourceUsage
  /** null when the instance has no usable sample. */
  observed_at: number | null
  stale: boolean
  disabled: boolean
}

export type InstanceResourceSummaryResponse = {
  instances: InstanceResourceSummary[]
  generated_at: number
  /** Aggregate state reported by the sampling nodes. */
  monitoring: InstanceMonitoringStatus
}

export interface PingStatus {
  latency: number | null
  testing: boolean
  error: boolean
  /** Why a browser-side measurement could not produce a number. */
  reason?: 'mixed-content' | 'timeout' | 'unreachable'
}

export type PingStatusMap = Record<string, PingStatus>

// ============================================================================
// Chart Types
// ============================================================================

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type VChartSpec = Record<string, any>

export interface ProcessedChartData {
  spec_pie: VChartSpec
  spec_line: VChartSpec
  spec_area: VChartSpec
  spec_model_line: VChartSpec
  spec_rank_bar: VChartSpec
  totalQuotaDisplay: string
  totalTokensDisplay: string
  totalCountDisplay: string
}

export interface ProcessedUserChartData {
  spec_user_rank: VChartSpec
  spec_user_trend: VChartSpec
}

// ============================================================================
// Announcement Types
// ============================================================================

export interface AnnouncementItem {
  id?: number
  content: string
  publishDate?: string
  type?: 'default' | 'ongoing' | 'success' | 'warning' | 'error'
  extra?: string
}

// ============================================================================
// FAQ Types
// ============================================================================

export interface FAQItem {
  id?: number
  question: string
  answer: string
}

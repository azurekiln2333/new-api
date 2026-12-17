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
import { api } from '@/lib/api'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'

const BASE = '/api/ops'

type ApiEnvelope<T> = {
  success?: boolean
  message?: string
  data?: T
}

function unwrap<T>(envelope: ApiEnvelope<T>, fallback: string): T {
  const data = requireServerSuccess(envelope).data
  if (data === undefined || data === null) {
    throw createServerError(envelope, fallback)
  }
  return data
}

export type OpsTab = 'dashboard' | 'rules' | 'events' | 'logs'

export const OPS_MONITOR_TABS: readonly OpsTab[] = [
  'dashboard',
  'rules',
  'events',
  'logs',
]

export type OpsWindowTotals = {
  start_timestamp: number
  end_timestamp: number
  consume_count: number
  error_count: number
  unknown_measure: number
  prompt_tokens: number
  completion_tokens: number
  quota_magnitude: number
  coverage: string
  ready: boolean
  detail: string
}

export type OpsLatencyDistribution = {
  samples: number
  p50_ms: number
  p95_ms: number
  p99_ms: number
  avg_ms: number
  max_ms: number
}

export type OpsErrorBreakdownRow = {
  category: string
  code: string
  status_code: number
  count: number
  share: number
}

export type OpsChannelSwitchSummary = {
  window_seconds: number
  switches: number
  attempts: number
  rate: number
  detail: string
}

export type OpsHealthSummary = {
  score: number
  grade: string
  detail: string
  error_rate: number
  p95_ms: number
  cpu_percent: number
  coverage: string
}

export type OpsSystemSnapshot = {
  cpu_percent: number
  cpu_sampled: boolean
  memory_percent: number
  disk_percent: number
  sampled_at: number
}

export type OpsChannelHealth = {
  channel_id: number
  channel_name: string
  success_count: number
  error_count: number
  error_rate: number
  observed: boolean
}

export type OpsDashboardData = {
  generated_at: number
  totals: OpsWindowTotals
  latency: OpsLatencyDistribution
  errors?: OpsErrorBreakdownRow[]
  error_coverage?: {
    retained: number
    window_total: number
    missing: number
    ready: boolean
    detail: string
  }
  channel_switch: OpsChannelSwitchSummary
  health: OpsHealthSummary
  system: OpsSystemSnapshot
  firing_rules: number
  recent_alert_events: number
  channels: OpsChannelHealth[]
}

export type OpsSystemLogEntry = {
  id: number
  level: string
  message: string
  timestamp: number
}

export type OpsSystemLogPage = {
  items: OpsSystemLogEntry[]
  total: number
  retained: number
  capacity: number
  dropped: number
  retention_days: number
  page_size: number
  has_more: boolean
  next_before?: number
}

export type OpsSettings = {
  event_retention_days: number
  system_log_retention_days: number
  system_log_capacity: number
  report_enabled: boolean
  report_frequency: string
  report_recipient: string
  ring_retained: number
  ring_capacity: number
  ring_dropped: number
}

export type OpsAlertRule = {
  id: number
  name: string
  kind: string
  threshold: number
  window_seconds: number
  cooldown_seconds: number
  channel_id: number
  notify_channel: string
  has_secret: boolean
  has_target: boolean
  enabled: boolean
  status: string
  last_triggered_at: number
  last_evaluated_at: number
  last_observed_value: number
  last_observed_detail: string
  revision: number
  updated_at: number
}

export type OpsAlertRuleInput = {
  name: string
  kind: string
  threshold: number
  window_seconds: number
  cooldown_seconds: number
  channel_id: number
  notify_channel: string
  notify_target: string
  notify_secret?: string
  clear_secret?: boolean
  enabled: boolean
  revision?: number
}

export type OpsAlertEvent = {
  id: number
  rule_id: number
  rule_name: string
  kind: string
  status: string
  observed_value: number
  threshold: number
  window_seconds: number
  detail: string
  triggered_at: number
  resolved_at: number
  last_observed_at: number
}

export type OpsAlertEventsPage = {
  items: OpsAlertEvent[]
  total: number
  page: number
  page_size: number
}

export type OpsAlertNotification = {
  id: number
  event_id: number
  channel: string
  status: string
  attempts: number
  next_retry_at: number
  last_error: string
  delivered_at: number
  created_at: number
  updated_at: number
}

export type OpsDigest = {
  id: number
  frequency: string
  period_start: number
  period_end: number
  status: string
  attempts: number
  last_error: string
  delivered_at: number
  created_at: number
  updated_at: number
}

export async function getOpsDashboard(
  windowSeconds: number,
  signal?: AbortSignal
): Promise<OpsDashboardData> {
  const res = await api.get(
    `${BASE}/dashboard?window_seconds=${windowSeconds}`,
    { signal }
  )
  return unwrap<OpsDashboardData>(res.data, 'Failed to load ops dashboard')
}

export async function getOpsSystemLogs(params: {
  level?: string
  beforeId?: number
  pageSize?: number
}): Promise<OpsSystemLogPage> {
  const search = new URLSearchParams()
  if (params.level) search.set('level', params.level)
  if (params.beforeId) search.set('before_id', String(params.beforeId))
  if (params.pageSize) search.set('page_size', String(params.pageSize))
  const res = await api.get(`${BASE}/system-logs?${search.toString()}`)
  return unwrap<OpsSystemLogPage>(res.data, 'Failed to load system logs')
}

export async function clearOpsSystemLogs(): Promise<void> {
  const res = await api.delete(`${BASE}/system-logs`)
  requireServerSuccess(res.data)
}

export async function getOpsSettings(): Promise<OpsSettings> {
  const res = await api.get(`${BASE}/settings`)
  return unwrap<OpsSettings>(res.data, 'Failed to load ops settings')
}

export async function listOpsAlertRules(): Promise<OpsAlertRule[]> {
  const res = await api.get(`${BASE}/alert-rules`)
  return unwrap<{ items: OpsAlertRule[] }>(
    res.data,
    'Failed to load alert rules'
  ).items
}

export async function createOpsAlertRule(
  input: OpsAlertRuleInput
): Promise<OpsAlertRule> {
  const res = await api.post(`${BASE}/alert-rules`, input)
  return unwrap<OpsAlertRule>(res.data, 'Failed to create alert rule')
}

export async function updateOpsAlertRule(
  id: number,
  input: OpsAlertRuleInput
): Promise<OpsAlertRule> {
  const res = await api.put(`${BASE}/alert-rules/${id}`, input)
  return unwrap<OpsAlertRule>(res.data, 'Failed to update alert rule')
}

export async function setOpsAlertRuleEnabled(
  id: number,
  enabled: boolean
): Promise<void> {
  const res = await api.post(`${BASE}/alert-rules/${id}/enabled`, { enabled })
  requireServerSuccess(res.data)
}

export async function deleteOpsAlertRule(id: number): Promise<void> {
  const res = await api.delete(`${BASE}/alert-rules/${id}`)
  requireServerSuccess(res.data)
}

export async function evaluateOpsAlertRules(): Promise<{ fired: number }> {
  const res = await api.post(`${BASE}/alert-rules/evaluate`, {})
  return unwrap<{ fired: number }>(res.data, 'Failed to evaluate alert rules')
}

export async function listOpsAlertEvents(params: {
  page?: number
  pageSize?: number
  ruleId?: number
  status?: string
}): Promise<OpsAlertEventsPage> {
  const search = new URLSearchParams()
  if (params.page) search.set('page', String(params.page))
  if (params.pageSize) search.set('page_size', String(params.pageSize))
  if (params.ruleId) search.set('rule_id', String(params.ruleId))
  if (params.status) search.set('status', params.status)
  const res = await api.get(`${BASE}/alert-events?${search.toString()}`)
  return unwrap<OpsAlertEventsPage>(res.data, 'Failed to load alert events')
}

export async function listOpsAlertNotifications(
  eventId?: number
): Promise<OpsAlertNotification[]> {
  const search = eventId ? `?event_id=${eventId}` : ''
  const res = await api.get(`${BASE}/alert-notifications${search}`)
  return unwrap<{ items: OpsAlertNotification[] }>(
    res.data,
    'Failed to load alert notifications'
  ).items
}

export async function listOpsDigests(limit = 20): Promise<OpsDigest[]> {
  const res = await api.get(`${BASE}/digests?limit=${limit}`)
  return unwrap<{ items: OpsDigest[] }>(res.data, 'Failed to load ops digests')
    .items
}

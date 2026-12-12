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
import type { AuditFilters } from '../types'

export type AuditRange =
  | 'all'
  | '30m'
  | '1h'
  | '6h'
  | '24h'
  | '7d'
  | '30d'
  | 'custom'

export const AUDIT_RANGES: readonly AuditRange[] = [
  'all',
  '30m',
  '1h',
  '6h',
  '24h',
  '7d',
  '30d',
  'custom',
]

export const AUDIT_RANGE_LABELS: Record<AuditRange, string> = {
  all: 'All time',
  '30m': 'Last 30 minutes',
  '1h': 'Last hour',
  '6h': 'Last 6 hours',
  '24h': 'Last 24 hours',
  '7d': 'Last 7 days',
  '30d': 'Last 30 days',
  custom: 'Custom range',
}

const RANGE_MS: Record<Exclude<AuditRange, 'all' | 'custom'>, number> = {
  '30m': 30 * 60 * 1000,
  '1h': 60 * 60 * 1000,
  '6h': 6 * 60 * 60 * 1000,
  '24h': 24 * 60 * 60 * 1000,
  '7d': 7 * 24 * 60 * 60 * 1000,
  '30d': 30 * 24 * 60 * 60 * 1000,
}

/**
 * Resolve a preset into an inclusive [start, end] window. `all` and `custom`
 * return no timestamps; a custom range carries its own values on the state.
 */
export function resolveRangeTimestamps(
  range: AuditRange,
  now: number = Date.now()
): { start_timestamp?: number; end_timestamp?: number } {
  if (range === 'all' || range === 'custom') return {}
  const span = RANGE_MS[range]
  return {
    start_timestamp: Math.floor((now - span) / 1000),
    end_timestamp: Math.floor(now / 1000),
  }
}

export interface AuditQueryState {
  range: AuditRange
  startTimestamp?: number
  endTimestamp?: number
  username?: string
  actorEmail?: string
  action?: string
  method?: string
  category?: string
  success?: 'true' | 'false'
  clientIp?: string
  requestId?: string
}

export const DEFAULT_AUDIT_QUERY: AuditQueryState = { range: 'all' }

export interface AuditPagination {
  p: number
  page_size: number
}

/** Map the console filter state to the server's query parameter names. */
export function buildAuditParams(
  state: AuditQueryState,
  pagination: AuditPagination,
  now: number = Date.now()
): AuditFilters {
  const params: AuditFilters = { ...pagination }
  const timestamps =
    state.range === 'custom'
      ? {
          start_timestamp: state.startTimestamp,
          end_timestamp: state.endTimestamp,
        }
      : resolveRangeTimestamps(state.range, now)
  if (timestamps.start_timestamp !== undefined) {
    params.start_timestamp = timestamps.start_timestamp
  }
  if (timestamps.end_timestamp !== undefined) {
    params.end_timestamp = timestamps.end_timestamp
  }
  const text: [
    (
      | 'username'
      | 'actor_email'
      | 'action'
      | 'method'
      | 'category'
      | 'client_ip'
      | 'request_id'
    ),
    string | undefined,
  ][] = [
    ['username', state.username],
    ['actor_email', state.actorEmail],
    ['action', state.action],
    ['method', state.method],
    ['category', state.category],
    ['client_ip', state.clientIp],
    ['request_id', state.requestId],
  ]
  for (const [key, value] of text) {
    const trimmed = value?.trim()
    if (trimmed) {
      params[key] = trimmed
    }
  }
  if (state.success) params.success = state.success
  return params
}

export function isValidAuditRange(state: AuditQueryState): boolean {
  return (
    state.startTimestamp === undefined ||
    state.endTimestamp === undefined ||
    state.startTimestamp <= state.endTimestamp
  )
}

export function hasActiveAuditFilters(state: AuditQueryState): boolean {
  return (
    state.range !== 'all' ||
    Boolean(
      state.username ||
      state.actorEmail ||
      state.action ||
      state.method ||
      state.category ||
      state.success ||
      state.clientIp ||
      state.requestId
    )
  )
}

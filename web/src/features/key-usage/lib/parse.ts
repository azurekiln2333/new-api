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
import { UNKNOWN_STATISTICS_COVERAGE } from '@/lib/statistics-coverage-types'
import type { StatisticsCoverage } from '@/lib/statistics-coverage-types'

import type {
  KeyUsage,
  KeyUsageLogType,
  KeyUsageQuotaSource,
  KeyUsageRecentLog,
  KeyUsageStatus,
  KeyUsageWindow,
  KeyUsageWindowName,
} from '../types'

const WINDOW_NAMES: KeyUsageWindowName[] = ['24h', '7d']
const LOG_TYPES: KeyUsageLogType[] = [2, 5, 6]
const STATUSES: KeyUsageStatus[] = ['enabled', 'exhausted']
const QUOTA_SOURCES: KeyUsageQuotaSource[] = ['database', 'redis']
const COVERAGE_STATES = [
  'unknown',
  'partial',
  'retained_verified',
  'complete',
] as const

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

/** Counters are non-negative integers; a boolean, string or NaN is a defect. */
function readCount(value: unknown, field: string): number {
  if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 0) {
    throw new Error(`Invalid response: ${field}`)
  }
  return value
}

function readBoolean(value: unknown, field: string): boolean {
  if (typeof value !== 'boolean') throw new Error(`Invalid response: ${field}`)
  return value
}

function readEnum<T extends string>(
  value: unknown,
  allowed: readonly T[],
  field: string
): T {
  if (typeof value !== 'string' || !allowed.includes(value as T)) {
    throw new Error(`Invalid response: ${field}`)
  }
  return value as T
}

function readCoverage(value: unknown): StatisticsCoverage {
  if (!isRecord(value)) return UNKNOWN_STATISTICS_COVERAGE
  return {
    complete: value.complete === true,
    coverage: readEnum(
      value.coverage,
      COVERAGE_STATES,
      'usage.coverage.coverage'
    ),
    historical_coverage: readEnum(
      value.historical_coverage,
      COVERAGE_STATES,
      'usage.coverage.historical_coverage'
    ),
    live_coverage: readEnum(
      value.live_coverage,
      COVERAGE_STATES,
      'usage.coverage.live_coverage'
    ),
    legacy_baseline_included: value.legacy_baseline_included === true,
    start_timestamp: readCount(
      value.start_timestamp,
      'usage.coverage.start_timestamp'
    ),
    end_timestamp: readCount(
      value.end_timestamp,
      'usage.coverage.end_timestamp'
    ),
  }
}

function readWindow(value: unknown, name: KeyUsageWindowName): KeyUsageWindow {
  if (!isRecord(value)) throw new Error(`Invalid response: usage.${name}`)
  return {
    consume_count: readCount(value.consume_count, `usage.${name}.consume_count`),
    quota: readCount(value.quota, `usage.${name}.quota`),
    refund_quota: readCount(value.refund_quota, `usage.${name}.refund_quota`),
    prompt_tokens: readCount(
      value.prompt_tokens,
      `usage.${name}.prompt_tokens`
    ),
    completion_tokens: readCount(
      value.completion_tokens,
      `usage.${name}.completion_tokens`
    ),
    coverage: readCoverage(value.coverage),
  }
}

function readRecentLog(value: unknown): KeyUsageRecentLog {
  if (!isRecord(value)) throw new Error('Invalid response: recent_logs')
  return {
    created_at: readCount(value.created_at, 'recent_logs.created_at'),
    type: readEnum(value.type, LOG_TYPES, 'recent_logs.type'),
    quota: readCount(value.quota, 'recent_logs.quota'),
    prompt_tokens: readCount(value.prompt_tokens, 'recent_logs.prompt_tokens'),
    completion_tokens: readCount(
      value.completion_tokens,
      'recent_logs.completion_tokens'
    ),
    use_time: readCount(value.use_time, 'recent_logs.use_time'),
    is_stream: readBoolean(value.is_stream, 'recent_logs.is_stream'),
  }
}

/**
 * Narrow the public payload to the fields this page renders.
 *
 * The endpoint is unauthenticated, so a malformed or partially deployed
 * response must surface as a handled error instead of rendering `NaN` or a
 * fabricated zero. Unknown extra fields are ignored rather than trusted.
 */
export function parseKeyUsage(data: unknown): KeyUsage {
  if (!isRecord(data)) throw new Error('Invalid response')
  if (!isRecord(data.usage)) throw new Error('Invalid response: usage')
  const usage = {} as Record<KeyUsageWindowName, KeyUsageWindow>
  for (const name of WINDOW_NAMES) {
    usage[name] = readWindow(data.usage[name], name)
  }
  if (!Array.isArray(data.recent_logs)) {
    throw new Error('Invalid response: recent_logs')
  }
  const expiresAt = data.expires_at
  return {
    remaining_quota: readCount(data.remaining_quota, 'remaining_quota'),
    used_quota: readCount(data.used_quota, 'used_quota'),
    unlimited: readBoolean(data.unlimited, 'unlimited'),
    expires_at: expiresAt === null ? null : readCount(expiresAt, 'expires_at'),
    status: readEnum(data.status, STATUSES, 'status'),
    quota_source: readEnum(data.quota_source, QUOTA_SOURCES, 'quota_source'),
    as_of: readCount(data.as_of, 'as_of'),
    usage,
    recent_logs: data.recent_logs.slice(0, 20).map(readRecentLog),
  }
}

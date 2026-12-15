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

/** The lookup request travels in a JSON body; the key never reaches the URL. */
export type KeyUsageLookupRequest = {
  api_key: string
  turnstile_token?: string
}

/** Windows are keyed `24h` and `7d` by the server contract. */
export type KeyUsageWindowName = '24h' | '7d'

export type KeyUsageWindow = {
  consume_count: number
  quota: number
  refund_quota: number
  prompt_tokens: number
  completion_tokens: number
  coverage: StatisticsCoverage
}

export type KeyUsageLogType = 2 | 5 | 6

export type KeyUsageRecentLog = {
  created_at: number
  type: KeyUsageLogType
  quota: number
  prompt_tokens: number
  completion_tokens: number
  use_time: number
  is_stream: boolean
}

export type KeyUsageStatus = 'enabled' | 'exhausted'

export type KeyUsageQuotaSource = 'database' | 'redis'

export type KeyUsage = {
  remaining_quota: number
  used_quota: number
  unlimited: boolean
  expires_at: number | null
  status: KeyUsageStatus
  quota_source: KeyUsageQuotaSource
  as_of: number
  usage: Record<KeyUsageWindowName, KeyUsageWindow>
  recent_logs: KeyUsageRecentLog[]
}

/** Kinds the page renders differently; none of them expose server internals. */
export type KeyUsageLookupFailure =
  | 'unavailable'
  | 'disabled'
  | 'rate_limited'
  | 'temporarily_unavailable'

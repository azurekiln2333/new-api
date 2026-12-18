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
export interface PublicKeyUsageWindow {
  consume_count: number
  quota: number
  refund_quota: number
  prompt_tokens: number
  completion_tokens: number
  coverage: {
    complete: boolean
    coverage: string
    historical_coverage: string
    live_coverage: string
    legacy_baseline_included: boolean
    start_timestamp: number
    end_timestamp: number
  }
}

export interface PublicKeyUsageLog {
  created_at: number
  type: number
  quota: number
  prompt_tokens: number
  completion_tokens: number
  use_time: number
  is_stream: boolean
}

export interface PublicKeyUsage {
  remaining_quota: number
  used_quota: number
  unlimited: boolean
  expires_at: number | null
  status: string
  quota_source: string
  as_of: number
  usage: Record<string, PublicKeyUsageWindow>
  recent_logs: PublicKeyUsageLog[]
}

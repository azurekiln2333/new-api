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
import { formatTimestampToDate } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

export const FINGERPRINT_BANK_QUERY_KEY = ['fingerprint-bank-status'] as const

export interface FingerprintBankStatus {
  source: string
  built_at: string
  model_count: number
  bank_sha256: string
  detector_sha256: string
  directory_override: boolean
  disabled_reason?: string
  last_error?: string
  stored_bank_id?: number
}

export interface FingerprintBankCheck extends FingerprintBankStatus {
  up_to_date: boolean
  added_models: number
  removed_models: number
  latest?: FingerprintBankStatus
}

export interface FingerprintBankUpdateTask {
  task_id: string
  status: 'pending' | 'running' | 'succeeded' | 'failed'
  active: boolean
  error?: string
  created?: boolean
  bank_status?: FingerprintBankStatus
}

const BANK_PATH = '/api/option/fingerprint_bank'

const SOURCE_LABELS: Record<string, string> = {
  builtin: 'Built-in',
  official: 'Official',
  directory: 'Directory',
}

export function fingerprintBankSourceLabel(
  source: string,
  t: (key: string) => string
): string {
  return t(
    Object.hasOwn(SOURCE_LABELS, source) ? SOURCE_LABELS[source] : 'Unknown'
  )
}

/** The bank build time as the console's YYYY-MM-DD HH:mm:ss value. */
export function fingerprintBankBuiltAt(
  builtAt: string,
  t: (key: string) => string
): string {
  if (!builtAt) return t('Unknown')
  const parsed = Date.parse(builtAt)
  if (!Number.isFinite(parsed)) return t('Unknown')
  return formatTimestampToDate(parsed / 1000)
}

/**
 * A stored row is only reported as scored against another bank when both
 * identities are known and differ; an unrecorded identity stays unknown.
 */
export function isFingerprintBankOutdated(
  bankSHA256: string,
  activeBankSHA256: string | null | undefined
): boolean {
  if (!bankSHA256 || !activeBankSHA256) return false
  return bankSHA256 !== activeBankSHA256
}

async function readBankResponse<T>(
  request: Promise<{ data: { success: boolean; data: T } }>
): Promise<T> {
  return requireServerSuccess((await request).data).data
}

export function getFingerprintBankStatus(signal?: AbortSignal) {
  return readBankResponse(
    api.get<{ success: boolean; data: FingerprintBankStatus }>(BANK_PATH, {
      signal,
    })
  )
}

export function checkFingerprintBankUpdate(signal?: AbortSignal) {
  return readBankResponse(
    api.post<{ success: boolean; data: FingerprintBankCheck }>(
      `${BANK_PATH}/check`,
      {},
      { signal }
    )
  )
}

export function updateFingerprintBank(
  detectorSha256?: string,
  signal?: AbortSignal
) {
  return readBankResponse(
    api.post<{ success: boolean; data: FingerprintBankStatus }>(
      `${BANK_PATH}/update`,
      detectorSha256 ? { detector_sha256: detectorSha256 } : {},
      { signal }
    )
  )
}

export function startFingerprintBankUpdate(
  detectorSha256?: string,
  signal?: AbortSignal
) {
  return readBankResponse(
    api.post<{ success: boolean; data: FingerprintBankUpdateTask }>(
      `${BANK_PATH}/update`,
      detectorSha256 ? { detector_sha256: detectorSha256 } : {},
      { signal }
    )
  )
}

export function getFingerprintBankUpdateTask(signal?: AbortSignal) {
  return readBankResponse(
    api.get<{ success: boolean; data: FingerprintBankUpdateTask | null }>(
      `${BANK_PATH}/update`,
      { signal }
    )
  )
}

export function resetFingerprintBank(signal?: AbortSignal) {
  return readBankResponse(
    api.post<{ success: boolean; data: FingerprintBankStatus }>(
      `${BANK_PATH}/reset`,
      {},
      { signal }
    )
  )
}

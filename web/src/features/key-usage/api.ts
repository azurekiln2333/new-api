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

import { parseKeyUsage } from './lib/parse'
import type { KeyUsage, KeyUsageLookupFailure } from './types'

export type KeyUsageLookupResult =
  | { ok: true; data: KeyUsage }
  | { ok: false; failure: KeyUsageLookupFailure; retryAfter?: number }

function readRetryAfter(value: unknown): number | undefined {
  if (typeof value !== 'string') return undefined
  const seconds = Number.parseInt(value, 10)
  return Number.isFinite(seconds) && seconds > 0 ? seconds : undefined
}

/**
 * Possession-based read of one key's usage.
 *
 * The endpoint answers 401 for every rejected credential, so this request must
 * never enter the dashboard session-refresh path: `skipAuthRefresh` and
 * `skipErrorHandler` keep a public 401 from redirecting to sign-in or showing
 * a session-expired toast. `validateStatus` accepts every status so the failure
 * kind is mapped here instead of by the shared interceptor.
 */
export async function lookupKeyUsage(
  apiKey: string,
  turnstileToken?: string,
  signal?: AbortSignal
): Promise<KeyUsageLookupResult> {
  const response = await api.post<{
    success?: boolean
    data?: unknown
  }>(
    '/api/key-usage/lookup',
    turnstileToken ? { api_key: apiKey, turnstile_token: turnstileToken } : { api_key: apiKey },
    {
      skipAuthRefresh: true,
      skipErrorHandler: true,
      validateStatus: () => true,
      signal,
    }
  )

  if (response.status === 200 && response.data?.success === true) {
    return { ok: true, data: parseKeyUsage(response.data.data) }
  }
  if (response.status === 404) return { ok: false, failure: 'disabled' }
  if (response.status === 429) {
    return {
      ok: false,
      failure: 'rate_limited',
      retryAfter: readRetryAfter(response.headers?.['retry-after']),
    }
  }
  if (response.status === 401) return { ok: false, failure: 'unavailable' }
  return { ok: false, failure: 'temporarily_unavailable' }
}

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
import type { PublicKeyUsage } from './types'

export type PublicKeyUsageOutcome =
  | { kind: 'ok'; data: PublicKeyUsage }
  | { kind: 'rate_limited' }
  | { kind: 'unavailable' }
  | { kind: 'disabled' }
  | { kind: 'error' }

// The API key and the single-use verification token are sent only in the POST
// JSON body. Nothing here puts them in a URL, storage or console output.
export async function lookupPublicKeyUsage(
  apiKey: string,
  turnstileToken: string,
  signal?: AbortSignal
): Promise<PublicKeyUsageOutcome> {
  const body: Record<string, string> = { api_key: apiKey }
  if (turnstileToken) body.turnstile_token = turnstileToken
  try {
    const response = await fetch('/api/key-usage/lookup', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
      cache: 'no-store',
      credentials: 'omit',
      signal,
    })
    if (response.status === 404) return { kind: 'disabled' }
    if (response.status === 429) return { kind: 'rate_limited' }
    if (response.status === 401) return { kind: 'unavailable' }
    if (!response.ok) return { kind: 'error' }
    const payload: unknown = await response.json()
    if (
      typeof payload !== 'object' ||
      payload === null ||
      !('success' in payload) ||
      payload.success !== true ||
      !('data' in payload) ||
      typeof payload.data !== 'object' ||
      payload.data === null
    ) {
      return { kind: 'error' }
    }
    return { kind: 'ok', data: payload.data as PublicKeyUsage }
  } catch {
    return { kind: 'error' }
  }
}

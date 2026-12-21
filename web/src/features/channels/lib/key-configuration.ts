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
import { getServerErrorSources } from '@/lib/server-error-message'

export type KeyConfigurationField =
  | 'name'
  | 'secret'
  | 'remark'
  | 'reason'
  | 'upstream_protocol'
  | 'concurrency'
  | 'models'

const keyConfigurationErrorFields = new Set<KeyConfigurationField>([
  'name',
  'secret',
  'remark',
  'reason',
  'upstream_protocol',
  'concurrency',
  'models',
])

// The API answers 400 with error_field; the Axios interceptor re-throws it.
export function keyConfigurationErrorFieldFrom(
  value: unknown
): KeyConfigurationField | null {
  for (const source of getServerErrorSources(value)) {
    const rawField = source.error_field
    if (
      rawField === 'max_concurrent_requests' ||
      rawField === 'concurrency_group_id'
    ) {
      return 'concurrency'
    }
    if (
      typeof rawField === 'string' &&
      keyConfigurationErrorFields.has(rawField as KeyConfigurationField)
    ) {
      return rawField as KeyConfigurationField
    }
  }
  return null
}

export function validReplacementSecret(
  secret: string,
  channelType: number,
  vertexKeyType?: 'json' | 'api_key'
) {
  if (secret === '') return true
  const value = secret.trim()
  if (value === '' || value.includes('\0')) return false
  if (channelType === 41) {
    // Vertex AI accepts either a service-account JSON object or, when the
    // channel is configured for API Key mode, any single-line key value.
    if (vertexKeyType === 'api_key') {
      return !/[\r\n]/.test(value) && !value.startsWith('[')
    }
    try {
      const parsed: unknown = JSON.parse(value)
      return !!parsed && typeof parsed === 'object' && !Array.isArray(parsed)
    } catch {
      return false
    }
  }
  return !/[\r\n]/.test(value) && !value.startsWith('[')
}

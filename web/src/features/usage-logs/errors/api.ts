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
import { z } from 'zod'

import { api } from '@/lib/api'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'

export interface ErrorMonitorFilters {
  page: number
  page_size: number
  category?: string
  status_code?: number
  channel_id?: number
  model_name?: string
  start_timestamp?: number
  end_timestamp?: number
}

const count = z.number().int().nonnegative().max(Number.MAX_SAFE_INTEGER)
const metadataSchema = z.object({
  capture_enabled: z.boolean(),
  retention_seconds: count,
  capacity: count,
  window_truncated: z.boolean(),
  incomplete: z.boolean(),
  capture_continuity_verified: z.boolean(),
  discarded_total: count,
  discarded_total_saturated: z.boolean(),
  truncated_until: count,
  observed_at: count,
  coverage_started_at: count,
})
const groupSchema = z.object({
  fingerprint: z.string().regex(/^[a-f0-9]{64}$/),
  category: z.string(),
  status_code: count,
  code: z.string(),
  protocol: z.string(),
  phase: z.string(),
  count,
  first_seen: count,
  latest_seen: count,
  channel_ids: z.array(count),
  channel_ids_truncated: z.boolean(),
  model_names: z.array(z.string()),
  model_names_truncated: z.boolean(),
})
const sampleSchema = z.object({
  occurred_at: count,
  request_id: z.string(),
  channel_id: count,
  model_name: z.string(),
  retry_index: count,
  attempt_sequence: count,
  phase: z.string(),
  category: z.string(),
  status_code: count,
  code: z.string(),
  protocol: z.string(),
})
const paginationSchema = z.object({
  total: count,
  page: z.number().int().positive(),
  page_size: z.number().int().positive(),
})
const groupsSchema = metadataSchema.extend(paginationSchema.shape).extend({
  items: z.array(groupSchema),
})
const samplesSchema = metadataSchema.extend(paginationSchema.shape).extend({
  items: z.array(sampleSchema),
})

export type ErrorMonitorMetadata = z.infer<typeof metadataSchema>
export type ErrorMonitorGroup = z.infer<typeof groupSchema>
export type ErrorMonitorSample = z.infer<typeof sampleSchema>

export async function getErrorMonitorGroups(
  filters: ErrorMonitorFilters,
  signal: AbortSignal
) {
  const response = await api.get<{ success: boolean; data?: unknown }>(
    '/api/log/errors',
    { params: filters, signal, disableDuplicate: true }
  )
  const body = requireServerSuccess(response.data)
  if (body.success !== true) throw createServerError(body)
  return groupsSchema.parse(body.data)
}

export async function getErrorMonitorSamples(
  fingerprint: string,
  filters: ErrorMonitorFilters,
  signal: AbortSignal
) {
  const response = await api.get<{ success: boolean; data?: unknown }>(
    `/api/log/errors/${encodeURIComponent(fingerprint)}`,
    { params: filters, signal, disableDuplicate: true }
  )
  const body = requireServerSuccess(response.data)
  if (body.success !== true) throw createServerError(body)
  return samplesSchema.parse(body.data)
}

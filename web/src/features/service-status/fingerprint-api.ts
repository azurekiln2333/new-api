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
import {
  parseChannelSettings,
  supportsChannelEndpointSelection,
} from '@/features/channels/lib'
import type {
  ChannelSettings,
  GetChannelResponse,
  KeyStatus,
  MultiKeyStatusResponse,
} from '@/features/channels/types'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export interface FingerprintProbe {
  id: string
  state: 'queued' | 'running' | 'complete' | 'failed' | 'cancelled'
  expected_count: number
  parsed_count: number
  prompt_tokens: number
  output_tokens: number
  max_tokens: number
  /** Actual challenge text sent for this probe. */
  prompt?: string
  /** True when the retained prompt was cut at the memory cap. */
  prompt_truncated?: boolean
  /** Actual model reply for this probe. */
  output?: string
  /** True when the retained reply was cut at the memory cap. */
  output_truncated?: boolean
  error?: string
}

export interface FingerprintCandidate {
  Model: string
  DisplayName: string
  Family: string
  FamilyName: string
  Score: number
  Probability: number | null
}

export interface FingerprintAnalysis {
  Decision: string
  Prediction: string
  PredictionName: string
  Family: string
  FamilyName: string
  Results: FingerprintCandidate[] | null
  Probability: number | null
  UsedOutputs: number
  Reason: string
  BankVersion: string
}

export interface FingerprintJob {
  id: string
  channel_id: number
  channel_name: string
  model: string
  endpoint: string
  state: 'running' | 'completed' | 'inconclusive' | 'failed' | 'cancelled'
  probes: FingerprintProbe[]
  analysis?: FingerprintAnalysis
  error?: string
  request_budget: number
  requests_used: number
  token_budget: number
  tokens_used: number
  detector_version: string
  bank_sha256: string
  detector_sha256: string
  attribution: string
  limitation: string
  started_at: number
  finished_at?: number
}

export interface FingerprintContext {
  model: string
  endpoint_type: string
  count: number
  key_entry_id?: string
  expected_rev?: number
  key_index?: number
}

export interface FingerprintPreview extends FingerprintContext {
  preview_id: string
  expires_at: number
  channel_id: number
  probes: { id: string; prompt: string; expected_count: number }[]
}

export interface StartFingerprintPayload extends FingerprintContext {
  preview_id: string
}

export interface FingerprintChannel {
  id: number
  type: number
  models: string[]
  is_multi_key: boolean
  supported_endpoints?: ChannelSettings['supported_endpoints']
}

/** Read the existing sanitized channel view, never the credential endpoint. */
export async function getFingerprintChannel(
  channelId: number,
  signal?: AbortSignal
): Promise<FingerprintChannel> {
  const response = await api.get<GetChannelResponse>(
    `/api/channel/${channelId}`,
    { signal }
  )
  const channel = requireServerSuccess(response.data).data
  if (!channel || channel.id !== channelId) {
    throw new Error('Channel does not exist')
  }
  return {
    id: channel.id,
    type: channel.type,
    models: channel.models
      .split(',')
      .map((name) => name.trim())
      .filter(Boolean),
    is_multi_key: channel.channel_info.is_multi_key,
    supported_endpoints: supportsChannelEndpointSelection(channel.type)
      ? parseChannelSettings(channel.setting).supported_endpoints
      : undefined,
  }
}

/** Read only the masked allocation metadata from the existing management API. */
export async function getFingerprintKeys(
  channelId: number,
  page: number,
  signal?: AbortSignal
) {
  const response = await api.post<MultiKeyStatusResponse>(
    '/api/channel/multi_key/manage',
    {
      channel_id: channelId,
      action: 'get_key_status',
      page,
      page_size: 50,
    },
    { signal }
  )
  const data = requireServerSuccess(response.data).data
  if (!data) {
    throw new Error('Channel key configuration changed, reload and retry')
  }
  return {
    page: data.page,
    total_pages: data.total_pages,
    revision: data.revision,
    keys: (data.keys ?? []).map(
      (key): KeyStatus => ({
        id: key.id,
        rev: key.rev,
        index: key.index,
        status: key.status,
        key_preview: key.key_preview,
        scope_mode: key.scope_mode,
        models: key.models,
      })
    ),
  }
}

/** Preview generates server-held prompts only; it does not dispatch a probe. */
export async function previewChannelFingerprint(
  channelId: number,
  payload: FingerprintContext,
  signal?: AbortSignal
): Promise<FingerprintPreview> {
  const response = await api.post<{
    success: boolean
    message?: string
    data: FingerprintPreview
  }>(`/api/channel/${channelId}/fingerprint/preview`, payload, { signal })
  return requireServerSuccess(response.data).data
}

export async function startChannelFingerprint(
  channelId: number,
  payload: StartFingerprintPayload,
  signal?: AbortSignal
) {
  const response = await api.post<{
    success: boolean
    message?: string
    data: FingerprintJob
  }>(`/api/channel/${channelId}/fingerprint`, payload, { signal })
  return requireServerSuccess(response.data).data
}

export async function getChannelFingerprint(
  channelId: number,
  jobId: string,
  signal?: AbortSignal
) {
  const response = await api.get<{
    success: boolean
    message?: string
    data: FingerprintJob
  }>(`/api/channel/${channelId}/fingerprint/${jobId}`, { signal })
  return requireServerSuccess(response.data).data
}

export async function cancelChannelFingerprint(
  channelId: number,
  jobId: string,
  signal?: AbortSignal
) {
  const response = await api.post<{
    success: boolean
    message?: string
    data: FingerprintJob
  }>(
    `/api/channel/${channelId}/fingerprint/${jobId}/cancel`,
    {},
    { signal }
  )
  return requireServerSuccess(response.data).data
}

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
import { createServerError } from '@/lib/server-error-message'

import type { InstanceRotation } from './types'

export type InstanceProbeMode = 'origin_ca' | 'public' | 'direct'

export type CloudflareSettings = {
  enabled: boolean
  zone_id: string
  record_name: string
  trace_url: string
  probe_mode: InstanceProbeMode
  port: number
  token_configured: boolean
  revision: string
}

export type CloudflareSettingsResponse = {
  success: boolean
  message: string
  data?: CloudflareSettings
}

export type CloudflareSettingsRequest = CloudflareSettings & {
  token?: string
  unbind?: true
}

export type CloudflareTestRequest = Omit<CloudflareSettingsRequest, 'unbind'>

type VerifiedBodyRequest = {
  bodyText: string
  proofToken: string
}

export type CloudflareTestResponse = {
  success: boolean
  message: string
  data?: boolean
}

export type InstanceRotationRequest = {
  manual_out: boolean
  version: number
  revision: string
}

export type InstanceRotationResponse = {
  success: boolean
  message: string
  data?: InstanceRotation
}

/** Hash the exact UTF-8 JSON bytes that will be sent as the request body. */
export async function digestInstanceDNSBody(
  bodyText: string,
  nodeName?: string
): Promise<string> {
  const input = nodeName === undefined ? bodyText : `${nodeName}\n${bodyText}`
  const digest = await globalThis.crypto.subtle.digest(
    'SHA-256',
    new TextEncoder().encode(input)
  )
  return Array.from(new Uint8Array(digest), (byte) =>
    byte.toString(16).padStart(2, '0')
  ).join('')
}

async function postVerifiedJSON<TResponse>(
  path: string,
  bodyText: string,
  proofToken: string,
  fallback: string
): Promise<TResponse> {
  const response = await api.post<TResponse>(path, bodyText, {
    headers: {
      'Content-Type': 'application/json',
      'X-Security-Proof': proofToken,
    },
    singleUseAuthorization: true,
  })
  const result = response.data as {
    success?: boolean
    message?: string
    data?: unknown
  }
  if (!result.success) throw createServerError(result, fallback)
  return response.data
}

async function putVerifiedJSON<TResponse>(
  path: string,
  bodyText: string,
  proofToken: string,
  fallback: string
): Promise<TResponse> {
  const response = await api.put<TResponse>(path, bodyText, {
    headers: {
      'Content-Type': 'application/json',
      'X-Security-Proof': proofToken,
    },
    singleUseAuthorization: true,
  })
  const result = response.data as {
    success?: boolean
    message?: string
    data?: unknown
  }
  if (!result.success) throw createServerError(result, fallback)
  return response.data
}

export async function getCloudflareSettings(): Promise<CloudflareSettings> {
  try {
    const response = await api.get<CloudflareSettingsResponse>(
      '/api/system-info/cloudflare',
      { disableDuplicate: true }
    )
    if (!response.data.success || !response.data.data) {
      throw createServerError(response.data, 'Failed to load settings')
    }
    return response.data.data
  } catch (error) {
    throw createServerError(error, 'Failed to load settings')
  }
}

export async function saveCloudflareSettings(
  request: VerifiedBodyRequest
): Promise<CloudflareSettings> {
  const response = await putVerifiedJSON<{
    success: boolean
    message: string
    data?: CloudflareSettings
  }>(
    '/api/system-info/cloudflare',
    request.bodyText,
    request.proofToken,
    'Operation failed'
  )
  if (!response.data) throw createServerError(response, 'Operation failed')
  return response.data
}

export async function testCloudflareConnection(
  request: VerifiedBodyRequest
): Promise<boolean> {
  const response = await postVerifiedJSON<CloudflareTestResponse>(
    '/api/system-info/cloudflare/test',
    request.bodyText,
    request.proofToken,
    'Connection failed'
  )
  if (response.data !== true) {
    throw createServerError(response, 'Connection failed')
  }
  return true
}

export async function updateInstanceRotation(
  nodeName: string,
  request: VerifiedBodyRequest
): Promise<InstanceRotation> {
  const response = await postVerifiedJSON<{
    success: boolean
    message: string
    data?: InstanceRotation
  }>(
    `/api/system-info/instances/${encodeURIComponent(nodeName)}/rotation`,
    request.bodyText,
    request.proofToken,
    'Operation failed'
  )
  if (!response.data) throw createServerError(response, 'Operation failed')
  return response.data
}

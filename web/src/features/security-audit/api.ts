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
import { t } from 'i18next'

import { api, getFreshAuthHeaders } from '@/lib/api'
import { downloadBlob } from '@/lib/download'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'

import type {
  AnomaliesData,
  ApiEnvelope,
  AuditDetail,
  AuditEvidence,
  AuditFilters,
  AuditListResult,
  AuditOverview,
  AuditRow,
  AuditSettings,
  AuditSummary,
  AuthenticationData,
  ChangedSetting,
  ClearAuditResult,
  InterceptionEntry,
  InterceptionFilters,
  InterceptionsData,
  SensitiveChangesData,
} from './types'

const BASE = '/api/security-audit'

const noStoreConfig = {
  headers: { 'Cache-Control': 'no-store' },
  disableDuplicate: true,
  skipErrorHandler: true,
} as const

function decodeBase64(value: string): Uint8Array {
  if (!/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/.test(value)) {
    throw new Error('Audit evidence integrity check failed')
  }
  const binary = globalThis.atob(value)
  const bytes = new Uint8Array(binary.length)
  for (let index = 0; index < binary.length; index += 1) {
    bytes[index] = binary.charCodeAt(index)
  }
  return bytes
}

async function sha256(bytes: Uint8Array): Promise<string> {
  if (typeof globalThis.crypto?.subtle !== 'undefined') {
    const digest = await globalThis.crypto.subtle.digest(
      'SHA-256',
      bytes.slice().buffer
    )
    return Array.from(new Uint8Array(digest), (byte) =>
      byte.toString(16).padStart(2, '0')
    ).join('')
  }
  const forge = await import('node-forge')
  const digest = forge.md.sha256.create()
  for (let offset = 0; offset < bytes.byteLength; offset += 0x8000) {
    digest.update(
      String.fromCharCode(
        ...bytes.slice(offset, Math.min(offset + 0x8000, bytes.byteLength))
      )
    )
  }
  return digest.digest().toHex()
}

/** Read `/api/security-audit/settings/retention` response payload. */
function unwrap<T>(envelope: ApiEnvelope<T>, fallback: string): T {
  const data = requireServerSuccess(envelope).data
  if (data === undefined || data === null) {
    throw createServerError(envelope, fallback)
  }
  return data
}

export async function getAuditList(
  filters: AuditFilters,
  signal?: AbortSignal
): Promise<AuditListResult> {
  const response = await api.get<ApiEnvelope<AuditListResult>>(`${BASE}/logs`, {
    params: filters,
    signal,
    disableDuplicate: true,
  })
  return unwrap(response.data, t('Failed to load audit records'))
}

export async function getAuditEvidence(
  requestId: string,
  signal?: AbortSignal
): Promise<AuditEvidence | null> {
  const response = await api.get<ApiEnvelope<AuditEvidence | null>>(
    `${BASE}/evidence/${encodeURIComponent(requestId)}`,
    { ...noStoreConfig, signal }
  )
  const evidence = requireServerSuccess(response.data).data ?? null
  if (!evidence || !evidence.body_available) return evidence
  const bytes = decodeBase64(evidence.body_base64)
  if ((await sha256(bytes)) !== evidence.sha256.toLowerCase()) {
    throw new Error('Audit evidence integrity check failed')
  }
  return evidence
}

export function decodeAuditEvidenceBody(evidence: AuditEvidence): Uint8Array {
  if (!evidence.body_available) {
    throw new Error('Audit evidence integrity check failed')
  }
  return decodeBase64(evidence.body_base64)
}

export async function deleteAuditEvidence(
  requestId: string,
  proofToken: string,
  signal?: AbortSignal
): Promise<{ deleted: boolean }> {
  const response = await api.delete<ApiEnvelope<{ deleted: boolean }>>(
    `${BASE}/evidence/${encodeURIComponent(requestId)}`,
    {
      ...noStoreConfig,
      headers: {
        'Cache-Control': 'no-store',
        'X-Security-Proof': proofToken,
      },
      singleUseAuthorization: true,
      signal,
    }
  )
  return unwrap(response.data, t('Failed to delete audit evidence'))
}

export async function getAuditDetail(
  eventId: string,
  options: { includeRaw?: boolean; signal?: AbortSignal } = {}
): Promise<AuditDetail> {
  const response = await api.get<ApiEnvelope<AuditDetail>>(
    `${BASE}/logs/${encodeURIComponent(eventId)}`,
    {
      params: options.includeRaw ? { include_raw: 1 } : undefined,
      signal: options.signal,
      disableDuplicate: true,
      skipErrorHandler: true,
    }
  )
  const data = requireServerSuccess(response.data).data
  if (!data) {
    throw createServerError(response.data, t('Failed to load audit record'))
  }
  return {
    ...data,
    changed_settings: data.changed_settings ?? [],
    raw_request: data.raw_request ?? null,
  }
}

export async function getAuditOverview(
  range: '24h' | '7d' = '24h',
  signal?: AbortSignal
): Promise<AuditOverview> {
  const response = await api.get<ApiEnvelope<AuditOverview>>(
    `${BASE}/overview`,
    { params: { range }, signal, disableDuplicate: true }
  )
  return unwrap(response.data, t('Failed to load the security overview'))
}

export async function getAuthenticationData(
  range: '1h' | '24h' | '7d' | '30d' = '24h',
  options: {
    outcome?: 'success' | 'failure'
    ip?: string
    username?: string
    p?: number
    page_size?: number
  } = {},
  signal?: AbortSignal
): Promise<AuthenticationData> {
  const response = await api.get<ApiEnvelope<AuthenticationData>>(
    `${BASE}/authentication`,
    { params: { range, ...options }, signal, disableDuplicate: true }
  )
  const data = unwrap(response.data, t('Failed to load authentication events'))
  return {
    events: data.events ?? [],
    bursts: data.bursts ?? [],
    total: data.total,
    page: data.page,
    page_size: data.page_size,
  }
}

export async function getSensitiveChanges(
  options: {
    kind?: string
    actor_username?: string
    start_timestamp?: number
    end_timestamp?: number
    p?: number
    page_size?: number
  } = {},
  signal?: AbortSignal
): Promise<SensitiveChangesData> {
  const response = await api.get<ApiEnvelope<SensitiveChangesData>>(
    `${BASE}/sensitive-changes`,
    { params: options, signal, disableDuplicate: true }
  )
  const data = unwrap(response.data, t('Failed to load sensitive changes'))
  return {
    changes: data.changes ?? [],
    total: data.total,
    page: data.page,
    page_size: data.page_size,
  }
}

export async function getAnomalies(
  signal?: AbortSignal
): Promise<AnomaliesData> {
  const response = await api.get<ApiEnvelope<AnomaliesData>>(
    `${BASE}/anomalies`,
    { signal, disableDuplicate: true }
  )
  const data = unwrap(response.data, t('Failed to load anomalies'))
  return { items: data.items ?? [] }
}

/**
 * Read the interception log. The server projects the administrator
 * request-plugin steps already stored on usage logs, so observe hits on a
 * successful consume request are included — an error-log-only query would miss
 * them. Paging and every filter run on the server, so `total` and `counts`
 * describe the whole filtered set rather than one fetched page.
 */
export async function getInterceptions(
  filters: InterceptionFilters = {},
  signal?: AbortSignal
): Promise<InterceptionsData> {
  const response = await api.get<ApiEnvelope<InterceptionsData>>(
    `${BASE}/interceptions`,
    { params: filters, signal, disableDuplicate: true }
  )
  const data = unwrap(response.data, t('Failed to load interception records'))
  return {
    items: data.items ?? [],
    counts: data.counts ?? {},
    total: data.total ?? 0,
    page: data.page ?? 1,
    page_size: data.page_size ?? 0,
    scanned_logs: data.scanned_logs ?? 0,
    truncated: data.truncated ?? false,
  }
}

/** Read one independently retained interception and its complete log snapshot. */
export async function getInterception(
  id: number,
  signal?: AbortSignal
): Promise<InterceptionEntry> {
  const response = await api.get<ApiEnvelope<InterceptionEntry>>(
    `${BASE}/interceptions/${encodeURIComponent(String(id))}`,
    { ...noStoreConfig, signal }
  )
  return unwrap(response.data, t('Failed to load interception details'))
}

export async function getAuditSettings(
  signal?: AbortSignal
): Promise<AuditSettings> {
  const response = await api.get<ApiEnvelope<AuditSettings>>(
    `${BASE}/settings`,
    {
      signal,
      disableDuplicate: true,
    }
  )
  return unwrap(response.data, t('Failed to load audit settings'))
}

export async function getAuditSummary(
  signal?: AbortSignal
): Promise<AuditSummary> {
  const response = await api.get<ApiEnvelope<AuditSummary>>(`${BASE}/summary`, {
    signal,
    disableDuplicate: true,
  })
  return unwrap(response.data, t('Failed to load the audit summary'))
}

/**
 * Clear every business audit record in the current chain generation. The
 * server writes the tombstone before it reports success, so the UI must treat
 * a resolved call as an irreversible change.
 */
export async function clearAudit(
  proofToken: string,
  signal?: AbortSignal
): Promise<ClearAuditResult> {
  const response = await api.post<ApiEnvelope<ClearAuditResult>>(
    `${BASE}/clear`,
    { confirm: true },
    {
      headers: { 'X-Security-Proof': proofToken },
      singleUseAuthorization: true,
      signal,
    }
  )
  return unwrap(response.data, t('Failed to clear audit records'))
}

export async function updateAuditRetention(
  retentionDays: number,
  proofToken: string,
  signal?: AbortSignal
): Promise<{ retention_days: number; applied: boolean }> {
  const response = await api.put<
    ApiEnvelope<{ retention_days: number; applied: boolean }>
  >(
    `${BASE}/settings/retention`,
    { retention_days: retentionDays },
    {
      headers: { 'X-Security-Proof': proofToken },
      singleUseAuthorization: true,
      signal,
    }
  )
  return unwrap(response.data, t('Failed to update audit retention'))
}

/** Read `filename=...` (or `filename*=UTF-8''...`) from a Content-Disposition. */
export function filenameFromDisposition(header: string | null): string {
  if (!header) return ''
  const match = /filename\*?=(?:UTF-8''|")?([^";]+)/i.exec(header)
  if (!match) return ''
  try {
    return decodeURIComponent(match[1].replaceAll(/["']/g, '').trim())
  } catch {
    return match[1].replaceAll(/["']/g, '').trim()
  }
}

/**
 * Download the filtered audit rows. Export is a POST with the proof header so
 * the proof never lands in an access log; the response is the file itself.
 * The server reads the filter from the query string and only the format from
 * the body, so the filters must travel as params, not inside the payload.
 */
export async function exportAudit(
  format: 'csv' | 'json',
  filters: Record<string, unknown>,
  proofToken: string,
  signal?: AbortSignal
): Promise<string> {
  const headers = {
    ...(await getFreshAuthHeaders(signal)),
    'Content-Type': 'application/json',
    'X-Security-Proof': proofToken,
  }
  const query = new URLSearchParams()
  for (const [key, value] of Object.entries(filters)) {
    if (value === undefined || value === null || value === '') continue
    query.append(key, String(value))
  }
  const search = query.toString()
  const response = await fetch(`${BASE}/export${search ? `?${search}` : ''}`, {
    method: 'POST',
    credentials: 'include',
    headers,
    body: JSON.stringify({ format }),
    signal,
  })
  if (!response.ok) {
    const body: unknown = await response.json().catch(() => null)
    throw createServerError(body ?? { status: response.status })
  }
  const contentType = response.headers.get('Content-Type') ?? ''
  if (contentType.includes('application/json')) {
    const body: unknown = await response.json().catch(() => null)
    throw createServerError(body)
  }
  const filename =
    filenameFromDisposition(response.headers.get('Content-Disposition')) ||
    `security-audit.${format === 'csv' ? 'csv' : 'ndjson'}`
  downloadBlob(filename, await response.blob())
  return filename
}

/** Changed-settings rows are rendered as a diff; secrets never carry values. */
export function normalizeChangedSettings(
  value: ChangedSetting[] | undefined
): ChangedSetting[] {
  return (value ?? []).filter(
    (setting) => setting.secret || setting.before !== setting.after
  )
}

/**
 * The audit identity is the server-issued string `event_id`. A numeric database
 * id is an internal key, never a fallback: a row without an event id cannot be
 * opened, and inventing an id would address a different record.
 */
export function auditRowId(row: AuditRow): string {
  return row.event_id
}

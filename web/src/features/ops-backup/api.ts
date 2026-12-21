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

export interface OpsBackupManifestTable {
  name: string
  rows: number
}

export interface OpsBackupManifest {
  format: string
  schema_version: number
  database_type: string
  created_at: number
  tables: OpsBackupManifestTable[]
  table_count: number
  row_count: number
  redacted?: Record<string, string>
}

export interface OpsBackupRecord {
  id: string
  file_name: string
  status: 'running' | 'completed' | 'failed' | string
  size_bytes: number
  sha256: string
  schema_version: number
  database_type: string
  encrypted: boolean
  triggered_by: string
  error_message: string
  retention_days: number
  started_at: number
  finished_at: number
  expires_at: number
  restore_status: string
  restore_error: string
  restore_started_at: number
  restored_at: number
  created_at: number
  expires_at_time?: string
  finished_at_time?: string
}

export interface OpsBackupActiveOperation {
  id: string
  owner: string
  reason: string
  expires_at: number
}

export interface OpsBackupList {
  items: OpsBackupRecord[]
  retention_days: number
  default_retention_days: number
  retention_max_days: number
  active_operation: OpsBackupActiveOperation | null
  key_configured?: boolean
}

export interface OpsBackupDetail {
  backup: OpsBackupRecord
  manifest?: OpsBackupManifest
}

export interface OpsBackupRestoreResult {
  backup_id: string
  snapshot_id: string
  restored_at: number
}

export interface OpsBackupCleanupResult {
  removed_count: number
  removed_ids: string[]
}

interface ApiEnvelope<T> {
  success: boolean
  message?: string
  code?: string
  data?: T
}

const BASE = '/api/ops-backup'

function unwrap<T>(envelope: ApiEnvelope<T>, fallback: string): T {
  const data = requireServerSuccess(envelope).data
  if (data === undefined || data === null) {
    throw createServerError(envelope, fallback)
  }
  return data
}

export async function listOpsBackups(
  signal?: AbortSignal
): Promise<OpsBackupList> {
  const response = await api.get<ApiEnvelope<OpsBackupList>>(`${BASE}/`, {
    signal,
    disableDuplicate: true,
  })
  return unwrap(response.data, t('Failed to load backups'))
}

export async function getOpsBackup(
  id: string,
  signal?: AbortSignal
): Promise<OpsBackupDetail> {
  const response = await api.get<ApiEnvelope<OpsBackupDetail>>(
    `${BASE}/${encodeURIComponent(id)}`,
    { signal, disableDuplicate: true }
  )
  return unwrap(response.data, t('Failed to load backup'))
}

export async function createOpsBackup(
  retentionDays: number | undefined,
  proofToken: string,
  signal?: AbortSignal
): Promise<OpsBackupRecord> {
  const response = await api.post<ApiEnvelope<OpsBackupRecord>>(
    `${BASE}/`,
    retentionDays === undefined ? {} : { retention_days: retentionDays },
    {
      headers: { 'X-Security-Proof': proofToken },
      singleUseAuthorization: true,
      signal,
    }
  )
  return unwrap(response.data, t('Backup failed'))
}

export async function restoreOpsBackup(
  id: string,
  proofToken: string,
  signal?: AbortSignal
): Promise<OpsBackupRestoreResult> {
  const response = await api.post<ApiEnvelope<OpsBackupRestoreResult>>(
    `${BASE}/${encodeURIComponent(id)}/restore`,
    {},
    {
      headers: { 'X-Security-Proof': proofToken },
      singleUseAuthorization: true,
      signal,
    }
  )
  return unwrap(response.data, t('Restore failed'))
}

export async function deleteOpsBackup(
  id: string,
  proofToken: string,
  signal?: AbortSignal
): Promise<{ id: string }> {
  const response = await api.delete<ApiEnvelope<{ id: string }>>(
    `${BASE}/${encodeURIComponent(id)}`,
    {
      headers: { 'X-Security-Proof': proofToken },
      singleUseAuthorization: true,
      signal,
    }
  )
  return unwrap(response.data, t('Failed to delete backup'))
}

export async function cleanupOpsBackups(
  proofToken: string,
  signal?: AbortSignal
): Promise<OpsBackupCleanupResult> {
  const response = await api.post<ApiEnvelope<OpsBackupCleanupResult>>(
    `${BASE}/cleanup`,
    {},
    {
      headers: { 'X-Security-Proof': proofToken },
      singleUseAuthorization: true,
      signal,
    }
  )
  return unwrap(response.data, t('Failed to clean up expired backups'))
}

export async function updateOpsBackupRetention(
  retentionDays: number,
  proofToken: string,
  signal?: AbortSignal
): Promise<{ retention_days: number }> {
  const response = await api.put<ApiEnvelope<{ retention_days: number }>>(
    `${BASE}/retention`,
    { retention_days: retentionDays },
    {
      headers: { 'X-Security-Proof': proofToken },
      singleUseAuthorization: true,
      signal,
    }
  )
  return unwrap(response.data, t('Failed to update backup retention'))
}

/** Read `filename=...` from a Content-Disposition header. */
export function opsBackupFilename(header: string | null, fallback: string) {
  if (!header) return fallback
  const match = /filename\*?=(?:UTF-8''|")?([^";]+)/i.exec(header)
  if (!match) return fallback
  try {
    return decodeURIComponent(match[1].replaceAll(/["']/g, '').trim())
  } catch {
    return match[1].replaceAll(/["']/g, '').trim()
  }
}

/**
 * Download one archive. Download is a POST with the proof header so the proof
 * never lands in an access log and the proof is bound to this exact archive
 * id; the response is the archive file itself.
 */
export async function downloadOpsBackup(
  id: string,
  proofToken: string,
  signal?: AbortSignal
): Promise<string> {
  const headers = {
    ...(await getFreshAuthHeaders(signal)),
    'Content-Type': 'application/json',
    'X-Security-Proof': proofToken,
  }
  const response = await fetch(`${BASE}/${encodeURIComponent(id)}/download`, {
    method: 'POST',
    credentials: 'include',
    headers,
    body: '{}',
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
  const filename = opsBackupFilename(
    response.headers.get('Content-Disposition'),
    `${id}.naibackup`
  )
  downloadBlob(filename, await response.blob())
  return filename
}

import { api } from '@/lib/api'
import { authRequestOptions, authResult } from '@/lib/secure-verification'

import type {
  CpaAggregatedCredentialsResult,
  CpaCredentialsResult,
  CpaCredentialStatusResult,
  CpaSettings,
  CpaSettingsInput,
  CpaSource,
  CpaSourceInput,
  CpaSourceTestInput,
  CpaUsageResult,
} from './cpa-types'

export async function listCpaSources(signal?: AbortSignal) {
  return authResult<CpaSource[]>(
    api.get('/api/cpa/sources', {
      ...authRequestOptions,
      signal,
      disableDuplicate: true,
    })
  )
}

export async function createCpaSource(
  input: CpaSourceInput,
  signal?: AbortSignal,
  proof?: string
) {
  return authResult<CpaSource>(
    api.post('/api/cpa/sources', input, {
      ...authRequestOptions,
      signal,
      ...(proof ? { headers: { 'X-Security-Proof': proof } } : {}),
    })
  )
}

export async function updateCpaSource(
  id: number,
  input: CpaSourceInput,
  signal?: AbortSignal,
  proof?: string
) {
  return authResult<CpaSource>(
    api.put(`/api/cpa/sources/${id}`, input, {
      ...authRequestOptions,
      signal,
      ...(proof ? { headers: { 'X-Security-Proof': proof } } : {}),
    })
  )
}

export async function deleteCpaSource(id: number, signal?: AbortSignal) {
  return authResult<{ id: number }>(
    api.delete(`/api/cpa/sources/${id}`, {
      ...authRequestOptions,
      signal,
    })
  )
}

export async function testCpaSourceConnection(
  input: CpaSourceTestInput,
  signal?: AbortSignal
) {
  return authResult<CpaCredentialsResult>(
    api.post('/api/cpa/sources/test', input, {
      ...authRequestOptions,
      signal,
    })
  )
}

export async function getAllCpaCredentials(
  sourceId?: number,
  signal?: AbortSignal
) {
  return authResult<CpaAggregatedCredentialsResult>(
    api.get('/api/cpa/sources/credentials', {
      ...authRequestOptions,
      params: sourceId ? { source_id: sourceId } : undefined,
      signal,
      disableDuplicate: true,
    })
  )
}

// Enables or disables CPA credentials of one source. The endpoint is scoped to
// a source, so a mixed selection sends one request per source and merges the
// per-item results.
export async function setCpaCredentialsDisabled(
  sourceId: number,
  items: { auth_index: string; disabled: boolean }[],
  signal?: AbortSignal
) {
  return authResult<{ items: CpaCredentialStatusResult[] }>(
    api.patch(
      `/api/cpa/sources/${sourceId}/credentials/status`,
      { items },
      { ...authRequestOptions, signal }
    )
  )
}

export async function getCpaSourceUsage(
  sourceId: number,
  authIndex: string,
  signal?: AbortSignal
) {
  return authResult<CpaUsageResult>(
    api.post(
      `/api/cpa/sources/${sourceId}/credentials/${encodeURIComponent(authIndex)}/usage`,
      {},
      { ...authRequestOptions, signal }
    )
  )
}

// Legacy single-source endpoints kept for backward compatibility.
export async function getCpaSettings(signal?: AbortSignal) {
  return authResult<CpaSettings>(
    api.get('/api/cpa/settings', {
      ...authRequestOptions,
      signal,
      disableDuplicate: true,
    })
  )
}

export async function getCpaCredentials(signal?: AbortSignal) {
  return authResult<CpaCredentialsResult>(
    api.get('/api/cpa/credentials', {
      ...authRequestOptions,
      signal,
      disableDuplicate: true,
    })
  )
}

export async function getCpaUsage(authIndex: string, signal?: AbortSignal) {
  return authResult<CpaUsageResult>(
    api.post(
      `/api/cpa/credentials/${encodeURIComponent(authIndex)}/usage`,
      {},
      { ...authRequestOptions, signal }
    )
  )
}

export async function updateCpaSettings(
  input: CpaSettingsInput,
  proof?: string,
  signal?: AbortSignal
) {
  return authResult<CpaSettings>(
    api.put('/api/cpa/settings', input, {
      ...authRequestOptions,
      signal,
      ...(proof ? { headers: { 'X-Security-Proof': proof } } : {}),
    })
  )
}

export async function testCpaConnection(
  revision: string,
  _proof?: string,
  signal?: AbortSignal
) {
  return authResult<CpaCredentialsResult>(
    api.post(
      '/api/cpa/test',
      { revision },
      {
        ...authRequestOptions,
        signal,
      }
    )
  )
}

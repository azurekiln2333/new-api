import { api } from '@/lib/api'
import { authRequestOptions, authResult, AuthOperationError } from '@/lib/secure-verification'
import { getServerErrorMessageKey, isServerErrorCancelled } from '@/lib/server-error-message'

import type {
  CpaCredentialImportInput,
  CpaCredentialImportResult,
  CpaCredentialsResult,
  CpaSettings,
  CpaSettingsInput,
  CpaUsageResult,
} from './cpa-types'

export async function getCpaSettings(signal?: AbortSignal) {
  return authResult<CpaSettings>(api.get('/api/cpa/settings', { ...authRequestOptions, signal, disableDuplicate: true }))
}

export async function getCpaCredentials(signal?: AbortSignal) {
  return authResult<CpaCredentialsResult>(api.get('/api/cpa/credentials', { ...authRequestOptions, signal, disableDuplicate: true }))
}

export function normalizeCpaImportAuthIndexes(authIndexes: readonly string[]): string[] {
  const encoder = new TextEncoder()
  const encoded = [...new Map(authIndexes.map((authIndex) => [authIndex, encoder.encode(authIndex)])).entries()]
  encoded.sort((left, right) => {
    const leftBytes = left[1]
    const rightBytes = right[1]
    for (let index = 0; index < Math.min(leftBytes.length, rightBytes.length); index++) {
      if (leftBytes[index] !== rightBytes[index]) return leftBytes[index] - rightBytes[index]
    }
    return leftBytes.length - rightBytes.length
  })
  return encoded.map(([authIndex]) => authIndex)
}

export function isCpaImportSelectionValid(authIndexes: readonly string[]): boolean {
  const encoder = new TextEncoder()
  const decoder = new TextDecoder('utf-8', { ignoreBOM: true })
  return authIndexes.length > 0 && authIndexes.length <= 100 && authIndexes.every((authIndex) => {
    const encoded = encoder.encode(authIndex)
    return encoded.length > 0 && encoded.length <= 128 && decoder.decode(encoded) === authIndex &&
      authIndex.trim() === authIndex && !/[\\/:\u0000-\u001f\u007f-\u009f]/u.test(authIndex)
  })
}

export function cpaSourceImportPath(sourceId?: number): string {
  if (sourceId === undefined) return '/api/cpa/credentials/import'
  if (!Number.isSafeInteger(sourceId) || sourceId <= 0) {
    throw new AuthOperationError('Invalid parameters', 'CPA_SETTINGS_INVALID')
  }
  return `/api/cpa/sources/${sourceId}/credentials/import`
}

export async function importCpaCredentials(input: CpaCredentialImportInput, proof: string, signal: AbortSignal, sourceId?: number): Promise<CpaCredentialImportResult> {
  try {
    // The legacy single-source route stays the default; a unified source id
    // selects the per-source route. Body and proof stay `{revision,
    // auth_indexes}` either way: source identity is carried by the route,
    // mirroring the existing multi-source usage route.
    const result = await authResult<CpaCredentialImportResult>(api.post(cpaSourceImportPath(sourceId), input, {
      ...authRequestOptions,
      signal,
      headers: { 'X-Security-Proof': proof },
      singleUseAuthorization: true,
    }))
    if (!Number.isSafeInteger(result.created) || result.created < 0 || !Number.isSafeInteger(result.failed) || result.failed < 0 ||
      !Array.isArray(result.items) || result.items.length > 100 || result.created + result.failed !== result.items.length ||
      result.items.some((item) => !item || !Number.isSafeInteger(item.index) || item.index < 0 || item.source !== 'cliproxy-auth-files' || typeof item.success !== 'boolean' ||
        item.account_id !== undefined && (typeof item.account_id !== 'number' || !Number.isSafeInteger(item.account_id) || item.account_id <= 0))) {
      throw new AuthOperationError('Invalid response', 'CPA_INVALID_RESPONSE')
    }
    // Keep only the fixed import projection. Neither unknown response metadata
    // nor upstream error strings can reach component state or mutation caches.
    return {
      created: result.created,
      failed: result.failed,
      items: result.items.map((item) => ({
        index: item.index,
        source: 'cliproxy-auth-files',
        success: item.success,
        ...(item.success && typeof item.account_id === 'number' && Number.isSafeInteger(item.account_id) && item.account_id > 0 ? { account_id: item.account_id } : {}),
        ...(!item.success ? { message: 'Invalid credential file' } : {}),
      })),
    }
  } catch (error) {
    if (isServerErrorCancelled(error)) throw error
    const failure = AuthOperationError.from(error)
    let message = getServerErrorMessageKey(failure) ?? 'Failed to import CPA credentials'
    switch (failure.code) {
      case 'CPA_SETTINGS_CHANGED':
      case 'CPA_SETTINGS_INVALID':
        message = 'CPA settings changed. Reload settings before importing.'
        break
      case 'CPA_CREDENTIAL_FILE_INVALID': message = 'Invalid credential file'; break
      case 'CPA_CREDENTIAL_NOT_FOUND': message = 'Content not found.'; break
      case 'CPA_AUTH_FAILED': message = 'CPA rejected the management key'; break
      case 'CPA_OUTCOME_UNKNOWN': message = 'CPA request outcome is unknown. Test the connection to resume.'; break
      case 'CPA_BUSY':
      case 'CPA_STORAGE_UNAVAILABLE':
      case 'CPA_NOT_CONFIGURED': message = 'Please try again later.'; break
      case 'CPA_INVALID_RESPONSE': message = 'Invalid response'; break
      case 'CPA_TIMEOUT': message = 'Request failed'; break
      case 'CPA_RATE_LIMITED': message = 'Too many requests'; break
      case 'CPA_REQUEST_FAILED': message = 'Upstream request failed'; break
    }
    throw new AuthOperationError(message, failure.code)
  }
}

export async function getCpaUsage(authIndex: string, signal?: AbortSignal) {
  return authResult<CpaUsageResult>(api.post(
    `/api/cpa/credentials/${encodeURIComponent(authIndex)}/usage`,
    {},
    { ...authRequestOptions, signal }
  ))
}

export async function updateCpaSettings(input: CpaSettingsInput, proof: string, signal?: AbortSignal) {
  return authResult<CpaSettings>(api.put('/api/cpa/settings', input, {
    ...authRequestOptions,
    signal,
    headers: { 'X-Security-Proof': proof },
    singleUseAuthorization: true,
  }))
}

export async function testCpaConnection(revision: string, proof: string, signal?: AbortSignal) {
  return authResult<CpaCredentialsResult>(api.post('/api/cpa/test', { revision }, {
    ...authRequestOptions,
    signal,
    headers: { 'X-Security-Proof': proof },
    singleUseAuthorization: true,
  }))
}

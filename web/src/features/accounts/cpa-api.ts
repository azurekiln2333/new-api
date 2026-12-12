import { api } from '@/lib/api'
import { authRequestOptions, authResult } from '@/lib/secure-verification'

import type {
  CpaCredentialsResult,
  CpaSettings,
  CpaSettingsInput,
  CpaUsageResult,
} from './cpa-types'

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
  proof: string,
  signal?: AbortSignal
) {
  return authResult<CpaSettings>(
    api.put('/api/cpa/settings', input, {
      ...authRequestOptions,
      signal,
      headers: { 'X-Security-Proof': proof },
      singleUseAuthorization: true,
    })
  )
}

export async function testCpaConnection(
  revision: string,
  proof: string,
  signal?: AbortSignal
) {
  return authResult<CpaCredentialsResult>(
    api.post(
      '/api/cpa/test',
      { revision },
      {
        ...authRequestOptions,
        signal,
        headers: { 'X-Security-Proof': proof },
        singleUseAuthorization: true,
      }
    )
  )
}

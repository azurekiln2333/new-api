import { api } from '@/lib/api'
import { authRequestOptions, authResult } from '@/lib/secure-verification'

import type {
  Account,
  AccountImportResult,
  AccountInput,
  AccountListParams,
  AccountUsage,
} from './types'

export async function getAccounts(
  params: AccountListParams,
  signal?: AbortSignal
) {
  return authResult<{ items: Account[]; total: number }>(
    api.get('/api/account/', { params, signal })
  )
}

export async function getAccount(id: number, signal?: AbortSignal) {
  return authResult<Account>(api.get(`/api/account/${id}`, { signal }))
}

export async function saveAccount(
  input: AccountInput,
  proof: string,
  id?: number,
  signal?: AbortSignal
) {
  const options = {
    ...authRequestOptions,
    signal,
    headers: { 'X-Security-Proof': proof },
    singleUseAuthorization: true,
  }
  if (id) {
    return authResult<Account>(api.put(`/api/account/${id}`, input, options))
  }
  return authResult<Account>(api.post('/api/account/', input, options))
}

export async function deleteAccounts(
  ids: number[],
  proof: string,
  signal?: AbortSignal
) {
  return authResult<number>(
    api.post(
      '/api/account/batch/delete',
      { ids },
      {
        ...authRequestOptions,
        signal,
        headers: { 'X-Security-Proof': proof },
        singleUseAuthorization: true,
      }
    )
  )
}

export async function clearAccountErrors(ids: number[], signal?: AbortSignal) {
  return authResult<number>(
    api.post('/api/account/batch/clear-error', { ids }, { signal })
  )
}

export async function refreshAccountUsage(id: number, signal?: AbortSignal) {
  return authResult<AccountUsage>(
    api.post(`/api/account/${id}/usage`, {}, { signal })
  )
}

export async function testAccount(id: number, signal?: AbortSignal) {
  return authResult<AccountUsage>(
    api.post(`/api/account/${id}/test`, {}, { signal })
  )
}

export async function updateAccountCredentials(
  ids: number[],
  credentialsJSON: string,
  clear: string[],
  proof: string,
  signal?: AbortSignal
) {
  // Syntax/object validation happens before authorization. Preserve the original
  // credential bytes rather than rounding numeric credentials through JS.
  const body = `{"ids":${JSON.stringify(ids)},"credentials":${credentialsJSON},"clear_credentials":${JSON.stringify(clear)}}`
  return authResult<{ id: number; success: boolean; message: string }[]>(
    api.post('/api/account/batch/update-credentials', body, {
      ...authRequestOptions,
      signal,
      transformRequest: [(value: string) => value],
      headers: {
        'X-Security-Proof': proof,
        'Content-Type': 'application/json',
      },
      singleUseAuthorization: true,
    })
  )
}

export async function importAccounts(
  data: string,
  proof: string,
  signal?: AbortSignal
) {
  return authResult<AccountImportResult>(
    api.post('/api/account/import', data, {
      ...authRequestOptions,
      signal,
      // Keep imported JSON bytes intact, including integers beyond JS's exact
      // number range. Parsing in the dialog validates syntax only.
      transformRequest: [(value: string) => value],
      headers: {
        'X-Security-Proof': proof,
        'Content-Type': 'application/json',
      },
      singleUseAuthorization: true,
    })
  )
}

export async function exportAccounts(
  ids: number[],
  proof: string,
  signal: AbortSignal
) {
  const response = await api.get<Blob>('/api/account/export', {
    ...authRequestOptions,
    params: { ids: ids.join(',') },
    headers: { 'X-Security-Proof': proof },
    responseType: 'blob',
    singleUseAuthorization: true,
    signal,
  })
  // A JSON attachment is expected here. The API uses an error HTTP status for
  // every failed export, so a successful body can be downloaded without caching
  // clear credentials in React Query or rendering them in a dialog.
  return response.data
}

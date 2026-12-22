import { api } from '@/lib/api'
import { authRequestOptions, authResult } from '@/lib/secure-verification'

import type { CpaUsageItem } from './cpa-types'
import type {
  Account,
  AccountBatchUpdatePatch,
  AccountBatchUpdateResult,
  AccountCredentialsParams,
  AccountCredentialListResponse,
  AccountCredentialIdentity,
  AccountGroupOption,
  AccountImportResult,
  AccountInput,
  AccountListParams,
  AccountMetadataPatch,
  AccountMetadataPatchResponse,
  AccountUsage,
  AccountUsageBatchItem,
} from './types'
export async function getAccounts(
  params: AccountListParams,
  signal?: AbortSignal
) {
  return authResult<{ items: Account[]; total: number }>(
    api.get('/api/account/', { params, signal })
  )
}

// Unified server-filtered credential list (local + CPA rows with metadata).
export async function getAccountCredentials(
  params: AccountCredentialsParams,
  signal?: AbortSignal
) {
  return authResult<AccountCredentialListResponse>(
    api.get('/api/account/credentials', { params, signal })
  )
}

export async function getAccountGroups(
  source: string | undefined,
  signal?: AbortSignal
) {
  return authResult<{ items: AccountGroupOption[] }>(
    api.get('/api/account/groups', {
      params: source ? { source } : undefined,
      signal,
    })
  )
}

// Sparse metadata patch: only the supplied fields are written; omitted fields,
// priority, weight and scheduler state are never sent or overwritten.
export async function patchAccountMetadata(
  items: AccountCredentialIdentity[],
  patch: AccountMetadataPatch,
  signal?: AbortSignal
) {
  const body: Record<string, unknown> = { items }
  if ('pinned' in patch) body.pinned = patch.pinned
  if ('hidden' in patch) body.hidden = patch.hidden
  if ('group_name' in patch) body.group_name = patch.group_name
  if ('tags' in patch) body.tags = patch.tags
  return authResult<AccountMetadataPatchResponse>(
    api.patch('/api/account/credentials/metadata', body, { signal })
  )
}

export async function getAccount(id: number, signal?: AbortSignal) {
  return authResult<Account>(api.get(`/api/account/${id}`, { signal }))
}

export async function saveAccount(
  input: AccountInput,
  id?: number,
  signal?: AbortSignal
) {
  const options = {
    ...authRequestOptions,
    signal,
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

// Mixed batch refresh: one request carries up to 100 items, splitting local
// account ids (`ids`) from CPA `{source_id, auth_index}` pairs (`cpa`). A
// local-only request answers with a bare array (legacy shape); any CPA item
// switches the response to an `{items}` envelope. Both shapes are reduced to
// the same per-item list so callers never branch on the transport.
export async function batchRefreshAccountUsage(
  items: (number | CpaUsageItem)[],
  signal?: AbortSignal
): Promise<AccountUsageBatchItem[]> {
  const ids = items.flatMap((item) => (typeof item === 'number' ? [item] : []))
  const cpa = items.flatMap((item) =>
    typeof item === 'number' ? [] : [item]
  )
  const result = await authResult<
    AccountUsageBatchItem[] | { items: AccountUsageBatchItem[] }
  >(
    api.post(
      '/api/account/batch/refresh-usage',
      cpa.length ? { ids, cpa } : { ids },
      { signal }
    )
  )
  if (Array.isArray(result)) return result
  return Array.isArray(result?.items) ? result.items : []
}

// Local-account batch edit. Only explicitly checked fields are sent; the server
// validates each account and answers per item.
export async function batchUpdateAccounts(
  ids: number[],
  patch: AccountBatchUpdatePatch,
  signal?: AbortSignal
) {
  return authResult<AccountBatchUpdateResult[]>(
    api.post('/api/account/batch/update', { ids, patch }, { signal })
  )
}

// Enables or disables local accounts through the batch status patch. CPA
// credentials are toggled per source with their own endpoint; see
// `setCpaCredentialsDisabled` in `cpa-api.ts`.
export async function setAccountEnabled(
  ids: number[],
  disabled: boolean,
  signal?: AbortSignal
) {
  return authResult<
    { id?: number; success: boolean; message?: string }[]
  >(
    api.post(
      '/api/account/batch/update',
      {
        ids,
        patch: { status: disabled ? 'disabled' : 'active' },
      },
      { signal }
    )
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
  signal?: AbortSignal
) {
  // Syntax/object validation happens before submission. Preserve the original
  // credential bytes rather than rounding numeric credentials through JS.
  const body = `{"ids":${JSON.stringify(ids)},"credentials":${credentialsJSON},"clear_credentials":${JSON.stringify(clear)}}`
  return authResult<{ id: number; success: boolean; message: string }[]>(
    api.post('/api/account/batch/update-credentials', body, {
      ...authRequestOptions,
      signal,
      transformRequest: [(value: string) => value],
      headers: {
        'Content-Type': 'application/json',
      },
    })
  )
}

export async function importAccounts(data: string, signal?: AbortSignal) {
  return authResult<AccountImportResult>(
    api.post('/api/account/import', data, {
      ...authRequestOptions,
      signal,
      // Keep imported JSON bytes intact, including integers beyond JS's exact
      // number range. Parsing in the dialog validates syntax only.
      transformRequest: [(value: string) => value],
      headers: {
        'Content-Type': 'application/json',
      },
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

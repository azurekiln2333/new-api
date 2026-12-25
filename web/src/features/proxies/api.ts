import { api } from '@/lib/api'
import { downloadBlob } from '@/lib/download'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'

import type {
  ClashGroupPreview,
  ClashImportInput,
  ClashImportResult,
  MihomoSettings,
  ProxyCluster,
  ProxyDataPayload,
  ProxyImportResult,
  ProxyInput,
  ProxyBatchCreateResult,
  ProxyNode,
  ProxyNodeBatchResult,
  ProxyPage,
  ProxyQuery,
  ProxySubscription,
  ProxyView,
} from './types'

interface Envelope<T> {
  success: boolean
  data?: T
  message?: string
  message_key?: string
}

function resultData<T>(value: Envelope<T>): T {
  requireServerSuccess(value)
  if (value.data === undefined || value.data === null) {
    throw createServerError(value)
  }
  return value.data
}

// Routine changes need only the signed-in browser session. A proof exists, and
// is sent, only for an action that discloses clear credentials.
function proofOptions(proof: string | undefined, signal: AbortSignal) {
  if (!proof) return { signal }
  return {
    signal,
    singleUseAuthorization: true,
    headers: { 'X-Security-Proof': proof },
  }
}

function toProxyWireInput(
  input: ProxyInput
): Omit<ProxyInput, 'clear_username'> {
  const { clear_username, ...payload } = input
  if (clear_username) payload.username = ''
  return payload
}

export async function getProxies(
  params: ProxyQuery,
  signal?: AbortSignal
): Promise<ProxyPage<ProxyView>> {
  const response = await api.get<Envelope<ProxyPage<ProxyView>>>(
    '/api/proxy/',
    {
      params,
      signal,
      disableDuplicate: true,
    }
  )
  return resultData(response.data)
}

export async function getProxy(
  id: number,
  signal?: AbortSignal
): Promise<ProxyView> {
  const response = await api.get<Envelope<ProxyView>>(`/api/proxy/${id}`, {
    signal,
    disableDuplicate: true,
  })
  return resultData(response.data)
}

export async function saveProxy(
  id: number | undefined,
  input: ProxyInput,
  proof: string | undefined,
  signal: AbortSignal
): Promise<ProxyView> {
  const options = proofOptions(proof, signal)
  const wireInput = toProxyWireInput(input)
  const response =
    id === undefined
      ? await api.post<Envelope<ProxyView>>('/api/proxy/', wireInput, options)
      : await api.put<Envelope<ProxyView>>(
          `/api/proxy/${id}`,
          wireInput,
          options
        )
  return resultData(response.data)
}

export async function deleteProxy(
  id: number,
  proof: string | undefined,
  signal: AbortSignal
): Promise<void> {
  const response = await api.delete<Envelope<unknown>>(
    `/api/proxy/${id}`,
    proofOptions(proof, signal)
  )
  requireServerSuccess(response.data)
}

export async function batchDeleteProxies(
  ids: number[],
  proof: string | undefined,
  signal: AbortSignal
): Promise<number> {
  const response = await api.post<Envelope<number>>(
    '/api/proxy/batch/delete',
    { ids },
    proofOptions(proof, signal)
  )
  return resultData(response.data)
}

export async function batchCreateProxies(
  data: string,
  proof: string | undefined,
  signal: AbortSignal
): Promise<ProxyBatchCreateResult> {
  const response = await api.post<Envelope<ProxyBatchCreateResult>>(
    '/api/proxy/batch/create',
    { data },
    proofOptions(proof, signal)
  )
  return resultData(response.data)
}

export async function testProxy(
  id: number,
  signal?: AbortSignal
): Promise<ProxyTestResult> {
  // The probe is low risk and authorized by the root browser session alone.
  const response = await api.post<Envelope<ProxyTestResult>>(
    `/api/proxy/${id}/test`,
    {},
    { signal }
  )
  return resultData(response.data)
}

export async function checkProxyQuality(
  id: number,
  signal?: AbortSignal
): Promise<ProxyQualityResult> {
  // The quality probe is low risk and authorized by the root browser session.
  const response = await api.post<Envelope<ProxyQualityResult>>(
    `/api/proxy/${id}/quality`,
    {},
    { signal }
  )
  return resultData(response.data)
}

/** Accept the raw sub2api DataPayload restricted to its proxy-only subset. */
export async function importProxies(
  payload: ProxyDataPayload,
  proof: string | undefined,
  signal: AbortSignal
): Promise<ProxyImportResult> {
  const response = await api.post<Envelope<ProxyImportResult>>(
    '/api/proxy/import',
    payload,
    proofOptions(proof, signal)
  )
  return resultData(response.data)
}

export async function exportProxies(
  ids: number[],
  proof: string | undefined,
  signal: AbortSignal
): Promise<void> {
  const response = await api.post<Blob>(
    '/api/proxy/export',
    { ids },
    {
      ...proofOptions(proof, signal),
      responseType: 'blob',
    }
  )
  const contentDisposition = response.headers['content-disposition'] as
    | string
    | undefined
  const filename =
    contentDisposition?.match(/filename="?([^";]+)"?/i)?.[1] ?? 'proxies.json'
  downloadBlob(filename, response.data)
}

export async function getProxySubscriptions(
  page = 1,
  signal?: AbortSignal
): Promise<ProxyPage<ProxySubscription>> {
  const response = await api.get<Envelope<ProxyPage<ProxySubscription>>>(
    '/api/proxy/subscriptions',
    { params: { p: page, page_size: 100 }, signal, disableDuplicate: true }
  )
  return resultData(response.data)
}

export async function getProxyNodes(
  id: number,
  page = 1,
  signal?: AbortSignal,
  sort?: { sort?: string; order?: string }
): Promise<ProxyPage<ProxyNode>> {
  const response = await api.get<Envelope<ProxyPage<ProxyNode>>>(
    `/api/proxy/subscriptions/${id}/nodes`,
    {
      params: {
        p: page,
        page_size: 100,
        ...(sort?.sort ? { sort: sort.sort } : {}),
        ...(sort?.order ? { order: sort.order } : {}),
      },
      signal,
      disableDuplicate: true,
    }
  )
  return resultData(response.data)
}

/** Group rows of a subscription. They share the node shape, so the same enable
 * and status handling applies. */
export async function getProxyNodeGroups(
  id: number,
  signal?: AbortSignal
): Promise<ProxyNode[]> {
  const response = await api.get<Envelope<ProxyPage<ProxyNode>>>(
    `/api/proxy/subscriptions/${id}/nodes`,
    { params: { kind: 'group' }, signal, disableDuplicate: true }
  )
  return resultData(response.data).items
}

export const BATCH_ENABLE_LIMIT = 2000

export interface ProxyNodePage {
  items: ProxyNode[]
  total: number
}

/** Reads every node of a subscription page by page until the backend's
 * reported total is covered, so subscriptions larger than one page are never
 * silently truncated to the first page. */
export async function getAllProxyNodes(
  id: number,
  signal?: AbortSignal,
  sort?: { sort?: string; order?: string }
): Promise<ProxyNodePage> {
  const items: ProxyNode[] = []
  let total = 0
  for (let page = 1; ; page++) {
    const result = await getProxyNodes(id, page, signal, sort)
    total = result.total
    items.push(...result.items)
    if (result.items.length === 0 || items.length >= total) break
  }
  return { items, total }
}

/** Applies one batch change to node IDs. The backend accepts at most
 * BATCH_ENABLE_LIMIT IDs per request, so larger selections are sent as
 * consecutive batches. */
export async function setProxyNodesEnabledBatched(
  ids: number[],
  enabled: boolean,
  authorize: (ids: number[]) => Promise<{
    proof?: string
    request: { signal: AbortSignal; finish: () => void }
  } | null>,
  onProgress?: (done: number, total: number) => void
): Promise<{
  succeeded: number
  failures: { id: number; reason: string }[]
  completed: boolean
}> {
  const total = Math.max(ids.length, 1)
  let succeeded = 0
  const failures: { id: number; reason: string }[] = []
  let done = 0
  for (let start = 0; start < ids.length; start += BATCH_ENABLE_LIMIT) {
    const chunk = ids.slice(start, start + BATCH_ENABLE_LIMIT)
    const authorized = await authorize(chunk)
    if (!authorized) {
      return { succeeded, failures, completed: false }
    }
    try {
      const result = await batchSetProxyNodesEnabled(
        chunk,
        enabled,
        authorized.proof,
        authorized.request.signal
      )
      succeeded += result.succeeded
      failures.push(...(result.failures ?? []))
      done += chunk.length
      onProgress?.(Math.min(done, total), total)
    } finally {
      authorized.request.finish()
    }
  }
  return { succeeded, failures, completed: true }
}

export async function getMihomoSettings(
  signal?: AbortSignal
): Promise<MihomoSettings> {
  const response = await api.get<Envelope<MihomoSettings>>(
    '/api/proxy/mihomo',
    {
      signal,
      disableDuplicate: true,
    }
  )
  return resultData(response.data)
}

export async function importClash(
  input: ClashImportInput,
  proof: string | undefined,
  signal: AbortSignal
): Promise<ClashImportResult> {
  const response = await api.post<Envelope<ClashImportResult>>(
    '/api/proxy/subscriptions/import',
    input,
    proofOptions(proof, signal)
  )
  return resultData(response.data)
}

export async function previewClash(
  input: ClashImportInput,
  signal: AbortSignal
): Promise<ClashGroupPreview> {
  const response = await api.post<Envelope<ClashGroupPreview>>(
    '/api/proxy/subscriptions/import',
    { ...input, preview: true },
    { signal, singleUseAuthorization: false }
  )
  return resultData(response.data)
}

export async function batchSetProxyNodesEnabled(
  ids: number[],
  enabled: boolean,
  proof: string | undefined,
  signal: AbortSignal
): Promise<ProxyNodeBatchResult> {
  const response = await api.post<Envelope<ProxyNodeBatchResult>>(
    '/api/proxy/nodes/batch-enable',
    { ids, enabled },
    proofOptions(proof, signal)
  )
  return resultData(response.data)
}

export async function setProxyNodeEnabled(
  id: number,
  enabled: boolean,
  proof: string | undefined,
  signal: AbortSignal
): Promise<ProxyNode> {
  const response = await api.post<Envelope<ProxyNode>>(
    `/api/proxy/nodes/${id}/enable`,
    { enabled },
    proofOptions(proof, signal)
  )
  return resultData(response.data)
}

export async function saveMihomoSettings(
  input: Partial<MihomoSettings> & { secret?: string; clear_secret?: boolean },
  proof: string | undefined,
  signal: AbortSignal
): Promise<MihomoSettings> {
  const response = await api.put<Envelope<MihomoSettings>>(
    '/api/proxy/mihomo',
    input,
    proofOptions(proof, signal)
  )
  return resultData(response.data)
}

export async function synchronizeMihomo(
  signal?: AbortSignal
): Promise<{ enabled: boolean; applied: number }> {
  // Applying the current engine configuration is authorized by the root
  // browser session, like saving the settings themselves.
  const response = await api.post<
    Envelope<{ enabled: boolean; applied: number }>
  >('/api/proxy/mihomo/sync', {}, { signal })
  return resultData(response.data)
}

export async function getProxyCluster(
  signal?: AbortSignal
): Promise<ProxyCluster> {
  const response = await api.get<Envelope<ProxyCluster>>('/api/proxy/cluster', {
    signal,
    disableDuplicate: true,
  })
  return resultData(response.data)
}

export async function deployMihomo(
  enabled: boolean,
  signal?: AbortSignal
): Promise<ProxyCluster> {
  // Enabling, disabling and retrying the engine is authorized by the root
  // browser session alone, so a retry never pops a verification dialog.
  const response = await api.put<Envelope<ProxyCluster>>(
    '/api/proxy/cluster/mihomo',
    { enabled },
    { signal }
  )
  return resultData(response.data)
}

export interface ProxyTestResult {
  success: boolean
  latency_ms: number
  exit_ip: string
  country: string
  country_code?: string
  region?: string
  city?: string
  checked_at: number
}

export interface ProxyQualityResult {
  proxy_id: number
  exit_ip: string
  country: string
  country_code?: string
  score: number
  grade: string
  passed_count: number
  warn_count: number
  failed_count: number
  challenge_count: number
  checked_at: number
  items: {
    target: string
    status: string
    http_status: number
    latency_ms: number
    error_class?: string
  }[]
}

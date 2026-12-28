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

/** Reads a paged list until the server's own total is covered. */
async function readAllPages<T>(
  readPage: (page: number) => Promise<ProxyPage<T>>
): Promise<T[]> {
  const items: T[] = []
  for (let page = 1; ; page++) {
    const result = await readPage(page)
    items.push(...result.items)
    if (result.items.length === 0 || items.length >= result.total) return items
  }
}

/** Every proxy of the Proxies tab, so its filters, sorting and "test all"
 * cover the whole list. `includeNodes` adds the enabled subscription nodes,
 * which an account can be bound to as well. */
export function getAllProxies(
  signal?: AbortSignal,
  includeNodes = false
): Promise<ProxyView[]> {
  const scope = includeNodes ? {} : ({ exclude_nodes: true } as const)
  return readAllPages((p) =>
    getProxies({ p, page_size: 100, ...scope }, signal)
  )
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

export function getAllProxySubscriptions(
  signal?: AbortSignal
): Promise<ProxySubscription[]> {
  return readAllPages((page) => getProxySubscriptions(page, signal))
}

export async function getProxyNodes(
  id: number,
  page = 1,
  signal?: AbortSignal
): Promise<ProxyPage<ProxyNode>> {
  const response = await api.get<Envelope<ProxyPage<ProxyNode>>>(
    `/api/proxy/subscriptions/${id}/nodes`,
    { params: { p: page, page_size: 100 }, signal, disableDuplicate: true }
  )
  return resultData(response.data)
}

export function getAllProxyNodes(
  id: number,
  signal?: AbortSignal
): Promise<ProxyNode[]> {
  return readAllPages((page) => getProxyNodes(id, page, signal))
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

/** The server accepts far more, but smaller batches keep the progress moving. */
const NODE_BATCH_SIZE = 50

/** Enables or disables nodes batch by batch. Each node succeeds or fails on
 * its own; the failed ones are returned with their reason. */
export async function setProxyNodesEnabled(
  ids: number[],
  enabled: boolean,
  signal: AbortSignal,
  onProgress: (done: number) => void
): Promise<ProxyNodeBatchResult['failures']> {
  const failures: ProxyNodeBatchResult['failures'] = []
  for (let start = 0; start < ids.length; start += NODE_BATCH_SIZE) {
    const batch = ids.slice(start, start + NODE_BATCH_SIZE)
    const response = await api.post<Envelope<ProxyNodeBatchResult>>(
      '/api/proxy/nodes/batch-enable',
      { ids: batch, enabled },
      { signal }
    )
    failures.push(...resultData(response.data).failures)
    onProgress(start + batch.length)
  }
  return failures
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
  signal: AbortSignal
): Promise<ClashImportResult> {
  const response = await api.post<Envelope<ClashImportResult>>(
    '/api/proxy/subscriptions/import',
    input,
    { signal }
  )
  return resultData(response.data)
}

/** Downloads a URL subscription again and applies what changed. Groups that
 * were left out of the first import stay out. */
export async function refreshClashSubscription(
  id: number,
  signal: AbortSignal
): Promise<ClashImportResult> {
  const response = await api.post<Envelope<ClashImportResult>>(
    '/api/proxy/subscriptions/import',
    { subscription_id: id, refresh: true },
    { signal }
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

export async function setProxyNodeEnabled(
  id: number,
  enabled: boolean,
  signal: AbortSignal
): Promise<ProxyNode> {
  const response = await api.post<Envelope<ProxyNode>>(
    `/api/proxy/nodes/${id}/enable`,
    { enabled },
    { signal }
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
  /** Why the test failed; absent when it passed. */
  failure_class?: string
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

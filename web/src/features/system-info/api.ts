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
import type { SystemTaskFilters } from '@/features/system-settings/types'
import { api } from '@/lib/api'
import { AuthOperationError } from '@/lib/secure-verification'
import { requireServerSuccess } from '@/lib/server-error-message'

import type {
  NodeSync,
  NodeSyncResponse,
  NodeUpdateMode,
  NodeUpdateStatusResponse,
  NodeUpdateTargetsResponse,
  NodeUpdateTriggerResponse,
  SecretBoxStatusResponse,
  SystemInstanceDeleteResponse,
  SystemInstanceListResponse,
  SystemTaskHistoryDeleteResponse,
} from './types'

/** Each sync topic and whether every node has loaded its latest change. */
export async function getNodeSync(): Promise<NodeSync> {
  const res = await api.get<NodeSyncResponse>('/api/system-info/sync')
  const sync = requireServerSuccess(res.data).data
  return { topics: sync?.topics ?? [], nodes: sync?.nodes ?? [] }
}

export async function listSystemInstances() {
  const res = await api.get<SystemInstanceListResponse>(
    '/api/system-info/instances'
  )
  return res.data
}

/**
 * Whether live nodes agree with this master node's secret-box key.
 * The response only names nodes; it never carries keys or fingerprints.
 */
export async function getSecretBoxStatus(): Promise<SecretBoxStatusResponse> {
  const res = await api.get<{
    success: boolean
    message: string
    data?: Partial<SecretBoxStatusResponse>
  }>('/api/system-info/secret-box/status')
  const status = requireServerSuccess(res.data).data
  return {
    configured: status?.configured === true,
    mismatched_nodes: status?.mismatched_nodes ?? [],
    unreported_nodes: status?.unreported_nodes ?? [],
  }
}

export async function deleteStaleSystemInstances() {
  const res = await api.delete<SystemInstanceDeleteResponse>(
    '/api/system-info/stale-instances'
  )
  return res.data
}

export async function deleteStaleSystemInstance(nodeName: string) {
  const res = await api.delete<SystemInstanceDeleteResponse>(
    `/api/system-info/instances/${encodeURIComponent(nodeName)}`
  )
  return res.data
}

/** Block or restore every edge-node call of one listed instance. */
export async function setEdgeInstanceDisabled(
  nodeName: string,
  disabled: boolean
) {
  const res = await api.post<{
    success: boolean
    message?: string
    data?: { node_name: string; disabled: boolean }
  }>(
    `/api/system-info/instances/${encodeURIComponent(nodeName)}/edge-disable`,
    { disabled }
  )
  return res.data
}

export async function deleteSystemTaskHistory(
  filters: Pick<SystemTaskFilters, 'type' | 'status'>
) {
  const res = await api.delete<SystemTaskHistoryDeleteResponse>(
    '/api/system-task/history',
    { params: filters }
  )
  return res.data
}

/** Instances with their manual updater capability state. */
export async function getNodeUpdateTargets() {
  const res = await api.get<NodeUpdateTargetsResponse>(
    '/api/system-info/update/targets',
    { disableDuplicate: true }
  )
  return requireServerSuccess(res.data)
}

/** The newest node update task, or null when none exists. */
export async function getNodeUpdateStatus(signal?: AbortSignal) {
  const res = await api.get<NodeUpdateStatusResponse>(
    '/api/system-info/update/status',
    { disableDuplicate: true, signal }
  )
  return requireServerSuccess(res.data)
}

/**
 * Trigger a manual multi-node update. The request carries only the mode and
 * node names; the proof is bound to that exact body by the server.
 */
export async function triggerNodeUpdate(
  body: string,
  proofToken: string,
  signal?: AbortSignal
) {
  const res = await api.post<NodeUpdateTriggerResponse>(
    '/api/system-info/update',
    body,
    {
      headers: {
        'Content-Type': 'application/json',
        'X-Security-Proof': proofToken,
      },
      singleUseAuthorization: true,
      skipErrorHandler: true,
      skipBusinessError: true,
      signal,
    }
  )
  const data = res.data
  if (!data.success) {
    throw new AuthOperationError(data.message || 'Operation failed', data.code)
  }
  return data.data
}

export type { NodeUpdateMode }

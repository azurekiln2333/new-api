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
// Phase 1 egress catalog: /api/proxy/egress/* fixed contract
// (design-proxy-mihomo-egress.md §3, §3.1). IDs stay decimal strings.
import { api } from '@/lib/api'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'

export type EgressEndpointKind = 'cluster_node' | 'proxy' | 'mihomo_node'
export type EgressUnavailableReason =
  | 'stale'
  | 'disabled'
  | 'missing_relay_url'
  | 'unhealthy'
  | 'unknown'

export interface EgressEndpoint {
  id: string
  kind: EgressEndpointKind
  source_key: string
  name: string
  group_ids: string[]
  enabled: boolean
  online: boolean
  eligible: boolean
  unavailable_reason: EgressUnavailableReason | '' | string
  relay_url: string
  exit_ip: string | null
  region: string | null
  latency_ms: number | null
  checked_at: number | null
  bound_channel_count: number
  /** Probe observation fields appended by the egress probe backend.
   *  Optional here so older servers that omit them still work. */
  last_checked_at?: number | null
  last_success_at?: number | null
  probe_state?: EgressProbeState | string
  failure_reason?: string
  failure_detail?: string
  observed_by?: string
  is_local?: boolean
  instance_online?: boolean
  /** Heartbeat timestamp used for "Last checked" when no probe ran yet. */
  heartbeat_at?: number | null
  is_master?: boolean
}

export type EgressProbeState = 'online' | 'failed' | 'syncing' | 'unknown'

export interface EgressGroup {
  id: string
  name: string
  description: string
  enabled: boolean
  revision: number
  endpoint_ids: string[]
  eligible_count: number
  bound_channel_count: number
  kind?: string
  selected?: string
  direct?: boolean
  source_subscription_id?: string
  source_name?: string
}

export interface EgressPage<T> {
  items: T[]
  total: number
  page: number
  page_size: number
}

export interface EgressEndpointQuery {
  p?: number
  page_size?: number
  kind?: string
  group_id?: string
  keyword?: string
}

export interface EgressGroupInput {
  name: string
  description: string
  enabled: boolean
  endpoint_ids: string[]
}

export interface EgressEndpointTestResult {
  eligible: boolean
  latency_ms: number | null
  checked_at: number | null
  unavailable_reason: string
  last_checked_at?: number | null
  last_success_at?: number | null
  probe_state?: EgressProbeState | string
  failure_reason?: string
  failure_detail?: string
  observed_by?: string
  is_local?: boolean
  instance_online?: boolean
}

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

function proofOptions(proof: string, signal: AbortSignal) {
  return {
    signal,
    singleUseAuthorization: true,
    headers: { 'X-Security-Proof': proof },
  }
}

function requireSuccess(value: Envelope<unknown>): void {
  requireServerSuccess(value)
}

export async function getEgressEndpoints(
  params: EgressEndpointQuery,
  signal?: AbortSignal
): Promise<EgressPage<EgressEndpoint>> {
  const response = await api.get<Envelope<EgressPage<EgressEndpoint>>>(
    '/api/proxy/egress/endpoints',
    { params, signal, disableDuplicate: true }
  )
  return resultData(response.data)
}

export async function getEgressGroups(
  params: { p?: number; page_size?: number },
  signal?: AbortSignal
): Promise<EgressPage<EgressGroup>> {
  const response = await api.get<Envelope<EgressPage<EgressGroup>>>(
    '/api/proxy/egress/groups',
    { params, signal, disableDuplicate: true }
  )
  return resultData(response.data)
}

/**
 * Converts wire decimal-string IDs into proof-context integers.
 * Throws before any verification request when an ID is not a positive safe
 * integer (9007199254740992+), so no action is authorized with empty IDs.
 */
export function proofIds(ids: readonly string[]): number[] {
  const values: number[] = []
  for (const id of ids) {
    if (!/^[1-9]\d*$/.test(id) || id.length > 16) {
      throw new EgressIdError(id)
    }
    const value = Number(id)
    if (!Number.isSafeInteger(value)) {
      throw new EgressIdError(id)
    }
    values.push(value)
  }
  return values
}

export class EgressIdError extends Error {
  id: string
  constructor(id: string) {
    super('Egress ID exceeds the safe integer range')
    this.name = 'EgressIdError'
    this.id = id
  }
}

function sessionOptions(signal: AbortSignal) {
  // Session-scoped egress actions no longer require a step-up proof; keep
  // the fresh-auth branch in the request interceptor off for them.
  return { signal, singleUseAuthorization: false }
}

export async function createEgressGroup(
  input: EgressGroupInput,
  proof: string,
  signal: AbortSignal
): Promise<EgressGroup> {
  // The server now authorizes group create/update with the root browser
  // session only; the proof parameter is kept for source compatibility and
  // is never sent.
  void proof
  const response = await api.post<Envelope<EgressGroup>>(
    '/api/proxy/egress/groups',
    input,
    sessionOptions(signal)
  )
  return resultData(response.data)
}

export async function updateEgressGroup(
  id: string,
  expected_revision: number,
  input: Partial<EgressGroupInput>,
  proof: string,
  signal: AbortSignal
): Promise<EgressGroup> {
  void proof
  const response = await api.put<Envelope<EgressGroup>>(
    `/api/proxy/egress/groups/${encodeURIComponent(id)}`,
    { ...input, expected_revision },
    sessionOptions(signal)
  )
  return resultData(response.data)
}

export async function selectEgressGroupMember(
  id: string,
  member: string,
  direct: boolean,
  signal: AbortSignal
): Promise<EgressGroup> {
  const response = await api.post<Envelope<EgressGroup>>(
    `/api/proxy/egress/groups/${encodeURIComponent(id)}/select`,
    { member, direct },
    sessionOptions(signal)
  )
  return resultData(response.data)
}

export async function deleteEgressGroup(
  id: string,
  expected_revision: number,
  proof: string,
  signal: AbortSignal
): Promise<void> {
  const response = await api.delete<Envelope<{ deleted: boolean }>>(
    `/api/proxy/egress/groups/${encodeURIComponent(id)}?expected_revision=${expected_revision}`,
    proofOptions(proof, signal)
  )
  requireSuccess(response.data)
  if (response.data.data?.deleted !== true) {
    throw createServerError(response.data)
  }
}

export async function updateEgressEndpointDomain(
  id: string,
  domain: string,
  proof: string | undefined,
  signal: AbortSignal
): Promise<void> {
  // Saving or clearing a domain only decides the connection address; the
  // peer is still authenticated by inner mTLS and HMAC, so no step-up proof
  // is requested. The proof argument stays for source compatibility.
  void proof
  const response = await api.put<Envelope<unknown>>(
    `/api/proxy/egress/endpoints/${encodeURIComponent(id)}/domain`,
    { domain },
    sessionOptions(signal)
  )
  requireSuccess(response.data)
}

export async function testEgressEndpoint(
  id: string,
  proof: string | undefined,
  signal: AbortSignal
): Promise<EgressEndpointTestResult> {
  void proof
  const response = await api.post<Envelope<EgressEndpointTestResult>>(
    `/api/proxy/egress/endpoints/${encodeURIComponent(id)}/test`,
    undefined,
    sessionOptions(signal)
  )
  return resultData(response.data)
}

// Only delete-eGroup still needs a single-use proof; domain edits, endpoint
// probes and group create/update are authorized by the root browser session.
export const EGRESS_PROOF_ACTIONS = {
  deleteGroup: 'egress_group_delete',
} as const

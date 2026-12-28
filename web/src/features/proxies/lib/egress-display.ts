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
import type { TFunction } from 'i18next'

import type { EgressEndpoint, EgressProbeState } from '../egress-api'
import { clusterEndpointDomain } from './proxy-display'

/**
 * Visibility filter for the egress node table. "Online" hides nodes whose
 * heartbeat went stale so the working egress set stays readable; the choice
 * is remembered locally so reloading the page keeps the admin's view.
 */
export type EgressVisibility = 'online' | 'all'

export const EGRESS_VISIBILITY_STORAGE_KEY = 'proxies.egress.visibility'

export function readEgressVisibility(): EgressVisibility {
  if (typeof window === 'undefined') return 'online'
  try {
    return window.localStorage.getItem(EGRESS_VISIBILITY_STORAGE_KEY) === 'all'
      ? 'all'
      : 'online'
  } catch {
    return 'online'
  }
}

export function writeEgressVisibility(value: EgressVisibility): void {
  try {
    window.localStorage.setItem(EGRESS_VISIBILITY_STORAGE_KEY, value)
  } catch {
    // Storage can be unavailable in private mode; the filter still works.
  }
}

const PROBE_STATES: readonly EgressProbeState[] = [
  'online',
  'failed',
  'syncing',
  'unknown',
]

function isProbeState(value: string | undefined): value is EgressProbeState {
  return PROBE_STATES.some((state) => state === value)
}

/**
 * Probe state of one endpoint. The probe batch appends `probe_state`; older
 * servers only report `eligible`/`online`/`unavailable_reason`, so the same
 * four states are derived from those fields instead of showing nothing.
 */
export function egressProbeState(
  endpoint: Pick<
    EgressEndpoint,
    'probe_state' | 'eligible' | 'enabled' | 'unavailable_reason'
  >
): EgressProbeState {
  if (isProbeState(endpoint.probe_state)) return endpoint.probe_state
  if (!endpoint.enabled) return 'unknown'
  if (endpoint.eligible) return 'online'
  switch (endpoint.unavailable_reason) {
    case 'unhealthy':
      return 'failed'
    case 'syncing':
      return 'syncing'
    default:
      return 'unknown'
  }
}

/**
 * Reachability of one egress endpoint, decided by heartbeat first and the
 * standalone domain second. `offline` means the node instance itself stopped
 * reporting; it is hidden by default no matter what its domain says. A live
 * node whose domain is unset or being probed still counts as `online`, and
 * the domain state only explains whether traffic can be forwarded.
 */
export type EgressNodeReach = 'online' | 'offline'

export type EgressDomainState = 'ready' | 'failed' | 'checking' | 'unset'

export interface EgressNodeStatus {
  reach: EgressNodeReach
  domain: EgressDomainState
  /** Short state line shown under the node: forwarding, not reachability. */
  hint: 'none' | 'unset' | 'checking' | 'failed'
}

/**
 * Whether an instance is still alive. Both checks use the server's answer
 * (`instance_online` from the system-instance heartbeat rule) so the console,
 * the instance list and the egress directory agree on the same threshold.
 */
export function egressInstanceOnline(endpoint: EgressEndpoint): boolean {
  return endpoint.instance_online !== false
}

/**
 * Full reachability picture for one endpoint: heartbeat first, domain second.
 * The forwarding verdict itself stays with the server; this only decides what
 * the row says.
 */
export function egressNodeStatus(endpoint: EgressEndpoint): EgressNodeStatus {
  if (!egressInstanceOnline(endpoint)) {
    return { reach: 'offline', domain: 'unset', hint: 'none' }
  }
  if (endpoint.kind !== 'cluster_node') {
    return { reach: 'online', domain: 'unset', hint: 'none' }
  }
  const domain = clusterEndpointDomain(endpoint)
  if (!domain) {
    return { reach: 'online', domain: 'unset', hint: 'unset' }
  }
  const probe = egressProbeState(endpoint)
  if (probe === 'failed') {
    return { reach: 'online', domain: 'failed', hint: 'failed' }
  }
  if (probe === 'online') {
    return { reach: 'online', domain: 'ready', hint: 'none' }
  }
  return { reach: 'online', domain: 'checking', hint: 'checking' }
}

export function egressNodeOffline(endpoint: EgressEndpoint): boolean {
  return !egressInstanceOnline(endpoint)
}

/**
 * Whether an endpoint shows up as Live in the directory. The node instance
 * must still report its heartbeat; domain and probe state only decide
 * forwarding.
 */
export function egressVisibleOnline(endpoint: EgressEndpoint): boolean {
  return !egressNodeOffline(endpoint)
}

export interface EgressGroupOnlineInput {
  endpoint_ids: readonly string[]
}

/**
 * Online members of a region group, counted with the same heartbeat rule as
 * the node list so the card never disagrees with the rows above it.
 */
export function egressGroupOnlineCount(
  group: EgressGroupOnlineInput,
  endpoints: readonly EgressEndpoint[]
): number {
  const online = new Set(
    endpoints
      .filter((endpoint) => !egressNodeOffline(endpoint))
      .map((endpoint) => endpoint.id)
  )
  return group.endpoint_ids.filter((id) => online.has(id)).length
}

/** Only a failed probe is treated as unreachable; a syncing node stays listed. */
export function egressProbeFailed(endpoint: EgressEndpoint): boolean {
  return egressProbeState(endpoint) === 'failed'
}

export function egressLastChecked(endpoint: EgressEndpoint): number | null {
  return endpoint.last_checked_at ?? endpoint.checked_at ?? null
}

export function egressLastSuccess(endpoint: EgressEndpoint): number | null {
  if (endpoint.last_success_at != null) return endpoint.last_success_at
  return egressProbeState(endpoint) === 'online'
    ? egressLastChecked(endpoint)
    : null
}

/**
 * Short failure text shown right after the status word. The short code maps to
 * one literal sentence; an HTTP status keeps its code so "HTTP 502" stays
 * distinguishable from a timeout.
 */
export function egressFailureText(
  endpoint: EgressEndpoint,
  t: TFunction
): string {
  const detail = endpoint.failure_detail?.trim()
  switch (endpoint.failure_reason) {
    case 'timeout':
      return t('Timed out')
    case 'dns':
      return t('DNS failed')
    case 'tls':
      return t('TLS failed')
    case 'connect':
      return t('Connection failed')
    case 'http_status':
      return detail ? t('HTTP {{status}}', { status: detail }) : t('HTTP error')
    case 'rejected':
      return t('Rejected')
    case 'redis':
      return t('Redis unavailable')
    case 'stale':
      return t('Heartbeat stale')
    case 'missing_relay_url':
      return t('No relay address')
    case 'not_configured':
      return t('Not configured')
    case 'unhealthy':
      return t('Probe failed')
    default:
      return detail || endpoint.unavailable_reason || t('Probe failed')
  }
}

export function egressProbeStateText(
  endpoint: EgressEndpoint,
  t: TFunction
): string {
  switch (egressProbeState(endpoint)) {
    case 'online':
      return t('Online')
    case 'syncing':
      return t('Syncing')
    case 'failed':
      return t('Failed')
    default:
      return t('Not checked')
  }
}

/**
 * Short second line under the status word, describing whether the standalone
 * domain can be used for forwarding. `none` means there is nothing extra to
 * say: a live node with a working domain already shows its latency.
 */
export type EgressDomainHint = 'none' | 'unset' | 'checking' | 'failed'

export function egressDomainHint(endpoint: EgressEndpoint): EgressDomainHint {
  return egressNodeStatus(endpoint).hint
}

/**
 * The egress directory order shared with the system-instance list: the master
 * instance first, then natural name order. Input is not mutated.
 */
export function egressSortedEndpoints(
  endpoints: readonly EgressEndpoint[]
): EgressEndpoint[] {
  return [...endpoints].sort((left, right) => {
    if (left.is_master !== right.is_master) return left.is_master ? -1 : 1
    return naturalNameCompare(
      left.name || left.source_key,
      right.name || right.source_key
    )
  })
}

function naturalNameCompare(left: string, right: string): number {
  return new Intl.Collator(undefined, {
    numeric: true,
    sensitivity: 'base',
  }).compare(left, right)
}

/** Endpoints shown by the default (online) filter: heartbeat fresh. */
export function egressOnlineEndpoints(
  endpoints: readonly EgressEndpoint[]
): EgressEndpoint[] {
  return endpoints.filter((endpoint) => !egressNodeOffline(endpoint))
}

/** Reachability word for a row: heartbeat first, never "Not checked". */
export function egressReachText(
  endpoint: EgressEndpoint,
  t: TFunction
): string {
  return egressInstanceOnline(endpoint) ? t('Online') : t('Lost contact')
}

/** Region groups are shown as their names; an unknown member keeps its ID. */
export function egressGroupLabels(
  groupIDs: readonly string[],
  groups: readonly { id: string; name: string }[]
): string[] {
  const names = new Map(groups.map((group) => [group.id, group.name]))
  return groupIDs.map((id) => names.get(id) ?? `#${id}`)
}

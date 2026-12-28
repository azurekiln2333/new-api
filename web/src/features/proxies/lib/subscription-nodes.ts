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

import type { EgressGroup } from '../egress-api'
import type { ProxyNode, ProxySubscription } from '../types'
import { clusterReasonKey } from './mihomo-engine-status'
import { proxyProbe } from './proxy-probe'

/** Sort and filter order of the status column. */
export const NODE_STATUSES = [
  'available',
  'test_failed',
  'waiting',
  'failed',
  'engine_off',
  'not_enabled',
  'unsupported',
] as const
export type SubscriptionNodeStatus = (typeof NODE_STATUSES)[number]

export const NODE_STATUS_KEYS: Record<SubscriptionNodeStatus, string> = {
  available: 'Available',
  test_failed: 'Test failed',
  waiting: 'Waiting for engine',
  failed: 'Synchronization failed',
  engine_off: 'Engine is not running',
  not_enabled: 'Not enabled',
  unsupported: 'Not supported',
}

/** A node as the list shows it. */
export interface SubscriptionNodeRow extends ProxyNode {
  subscription: Pick<ProxySubscription, 'id' | 'name'>
  status: SubscriptionNodeStatus
  /** "Via ..." line; empty when the node connects directly. */
  chain: string
}

/** Where the engine of an enabled node stands. The server only reports the
 * cluster engine, so with an external engine the synchronization result is the
 * proof that the node was applied. */
function engineStatus(
  node: ProxyNode,
  externalEngine: boolean
): SubscriptionNodeStatus {
  let status: string | undefined = node.engine_status
  if (externalEngine && status === 'unavailable') {
    status =
      { synced: 'ready', failed: 'failed' }[node.sync_status] ?? 'pending'
  }
  switch (status) {
    case 'ready':
      return 'available'
    case 'failed':
      return 'failed'
    case 'pending':
      return 'waiting'
    default:
      return 'engine_off'
  }
}

export function subscriptionNodeStatus(
  node: ProxyNode,
  externalEngine: boolean
): SubscriptionNodeStatus {
  if (!node.supported) return 'unsupported'
  if (!node.enabled) return 'not_enabled'
  const status = engineStatus(node, externalEngine)
  return status === 'available' && proxyProbe(node).failure
    ? 'test_failed'
    : status
}

/** English key of the reason under a status that needs one. */
export function subscriptionNodeReason(
  node: ProxyNode,
  status: SubscriptionNodeStatus
): string {
  switch (status) {
    case 'test_failed':
      return proxyProbe(node).failure
    case 'failed':
      return node.engine_reason
        ? clusterReasonKey({ code: node.engine_reason })
        : ''
    case 'unsupported':
      return node.unsupported_reason ?? ''
    default:
      return ''
  }
}

/** The proxy id a test of this node goes through. Before the node is enabled
 * and handed to the engine there is nothing to connect to yet. */
export function testableProxyId(node: SubscriptionNodeRow): number | null {
  if (!node.enabled || node.status === 'waiting') return null
  return node.proxy_id ?? null
}

/** Egress group created from a group of this subscription, by source name. */
export function subscriptionGroups(
  groups: readonly EgressGroup[],
  subscriptionId: number
): Map<string, EgressGroup> {
  const bySourceName = new Map<string, EgressGroup>()
  for (const group of groups) {
    if (group.source_subscription_id !== String(subscriptionId)) continue
    bySourceName.set(group.source_name || group.name, group)
  }
  return bySourceName
}

/** The member a manual group currently uses; empty for automatic groups. */
export function selectedMember(group: EgressGroup): string {
  return group.direct ? 'DIRECT' : (group.selected ?? '')
}

/** "Via …" line of a node that dials through another node or group. */
export function chainLabel(
  node: ProxyNode,
  groups: ReadonlyMap<string, EgressGroup>,
  t: TFunction
): string {
  if (!node.chain_next) return ''
  const group = groups.get(node.chain_next)
  if (!group) return t('Via {{name}}', { name: node.chain_next })
  const member = selectedMember(group)
  // A node inside its own front group never dials through itself: the engine
  // uses the next member, so there is no current member to name here.
  if (!member || member === node.name) {
    return t('Via group {{group}}', { group: group.name })
  }
  if (member === 'DIRECT') {
    return t('Via group {{group}} (current Direct)', { group: group.name })
  }
  return t('Via group {{group}} (current {{node}})', {
    group: group.name,
    node: member,
  })
}

/** Rows of the node list, by name so equal values keep that order. */
export function subscriptionNodeRows(
  subscriptions: readonly ProxySubscription[],
  /** Loaded nodes, in the order of the subscriptions. */
  nodes: readonly (ProxyNode[] | undefined)[],
  exitGroups: readonly EgressGroup[],
  externalEngine: boolean,
  t: TFunction
): SubscriptionNodeRow[] {
  return subscriptions
    .flatMap((subscription, index) => {
      const groups = subscriptionGroups(exitGroups, subscription.id)
      return (nodes[index] ?? []).map((node) => ({
        ...node,
        subscription,
        status: subscriptionNodeStatus(node, externalEngine),
        chain: chainLabel(node, groups, t),
      }))
    })
    .sort((left, right) => compareNames(left.name, right.name))
}

const NATURAL_ORDER = new Intl.Collator(undefined, {
  numeric: true,
  sensitivity: 'base',
})

/** "Node 2" sorts before "Node 10". */
export function compareNames(left: string, right: string): number {
  return NATURAL_ORDER.compare(left, right)
}

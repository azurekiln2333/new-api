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
import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Skeleton } from '@/components/ui/skeleton'
import { getServerErrorMessage } from '@/lib/server-error-message'

import type { EgressGroup } from '../egress-api'
import { useSubscriptionNodes } from '../hooks/use-proxy-data'
import { useProxySession } from '../hooks/use-proxy-session'
import { proxyProbe } from '../lib/proxy-probe'
import {
  subscriptionGroups,
  subscriptionNodeStatus,
} from '../lib/subscription-nodes'
import type { ProxyNode, ProxySubscription } from '../types'
import {
  SubscriptionGroupCard,
  type SubscriptionGroupEntry,
} from './subscription-group-card'

const SKELETON_CARDS = ['a', 'b', 'c']

function latenciesByName(rows: readonly ProxyNode[]): Map<string, number> {
  const latencies = new Map<string, number>()
  for (const row of rows) {
    const { latency } = proxyProbe(row)
    if (latency !== null) latencies.set(row.name, latency)
  }
  return latencies
}

function groupEntries(
  subscription: ProxySubscription,
  rows: readonly ProxyNode[],
  nodes: readonly ProxyNode[],
  exits: ReadonlyMap<string, EgressGroup>,
  externalEngine: boolean
): SubscriptionGroupEntry[] {
  const latencies = latenciesByName([...rows, ...nodes])
  if (rows.length === 0) {
    return subscription.groups.map((group) => ({
      key: `${subscription.id}:${group.name}`,
      name: group.name,
      kind: group.type,
      members: group.proxies,
      subscription: subscription.name,
      latencies,
    }))
  }
  return rows.map((node) => {
    const exit = exits.get(node.name)
    return {
      key: `${subscription.id}:${node.name}`,
      name: exit?.name ?? node.name,
      kind: exit?.kind || node.type,
      members: node.members ?? [],
      subscription: subscription.name,
      row: { node, status: subscriptionNodeStatus(node, externalEngine) },
      exit,
      latencies,
    }
  })
}

/** The proxy groups of the subscriptions, one card each. */
export function SubscriptionGroups(props: {
  subscriptions: readonly ProxySubscription[]
  /** Loaded nodes, in the order of the subscriptions. */
  nodes: readonly (ProxyNode[] | undefined)[]
  exitGroups: readonly EgressGroup[]
  externalEngine: boolean
  keyword: string
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const session = useProxySession()
  const stored = useSubscriptionNodes(props.subscriptions, 'group')
  if (stored.isPending) {
    return (
      <div
        role='status'
        aria-label={t('Loading...')}
        className='grid gap-3 md:grid-cols-2 xl:grid-cols-3'
      >
        {SKELETON_CARDS.map((key) => (
          <Skeleton key={key} className='h-32 rounded-lg' />
        ))}
      </div>
    )
  }
  if (stored.error) {
    return (
      <ErrorState
        title={t('Failed to load groups')}
        description={getServerErrorMessage(stored.error)}
        onRetry={() =>
          void client.refetchQueries({
            queryKey: [...session.queryKey, 'subscription-nodes'],
          })
        }
      />
    )
  }
  const entries = props.subscriptions.flatMap((subscription, index) =>
    groupEntries(
      subscription,
      stored.data[index] ?? [],
      props.nodes[index] ?? [],
      subscriptionGroups(props.exitGroups, subscription.id),
      props.externalEngine
    )
  )
  const keyword = props.keyword.trim().toLowerCase()
  const visible = entries.filter((entry) =>
    [entry.name, ...entry.members].some((name) =>
      name.toLowerCase().includes(keyword)
    )
  )
  if (visible.length === 0) {
    return <EmptyState title={t('No subscription groups found')} />
  }
  return (
    <div className='space-y-3'>
      {entries.some((entry) => !entry.row) && (
        <p className='text-muted-foreground text-xs'>
          {t('Update the subscription to enable and switch its groups.')}
        </p>
      )}
      <div className='grid items-start gap-3 md:grid-cols-2 xl:grid-cols-3'>
        {visible.map((entry) => (
          <SubscriptionGroupCard
            key={entry.key}
            group={entry}
            showSubscription={props.subscriptions.length > 1}
          />
        ))}
      </div>
    </div>
  )
}

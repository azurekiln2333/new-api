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
import {
  useQueries,
  useQuery,
  type UseQueryResult,
} from '@tanstack/react-query'

import { SHOWN_IN_PLACE } from '@/lib/query-client'

import {
  getAllProxies,
  getAllProxyNodes,
  getAllProxySubscriptions,
  getMihomoSettings,
  getProxyCluster,
  getProxyNodeGroups,
} from '../api'
import { clusterEngineSummary } from '../lib/mihomo-engine-status'
import type { ProxyNode, ProxySubscription } from '../types'
import { runInSession, useProxySession } from './use-proxy-session'

const SETTLING_POLL_INTERVAL = 5000

/** Every proxy an administrator manages by hand. */
export function useProxyList() {
  const session = useProxySession()
  return useQuery({
    queryKey: [...session.queryKey, 'list'],
    queryFn: ({ signal }) => runInSession(session, signal, getAllProxies),
    meta: SHOWN_IN_PLACE,
  })
}

export function useProxySubscriptions() {
  const session = useProxySession()
  return useQuery({
    queryKey: [...session.queryKey, 'subscriptions'],
    queryFn: ({ signal }) =>
      runInSession(session, signal, getAllProxySubscriptions),
    meta: SHOWN_IN_PLACE,
  })
}

export function useMihomoSettings(enabled = true) {
  const session = useProxySession()
  return useQuery({
    queryKey: [...session.queryKey, 'mihomo-settings'],
    queryFn: ({ signal }) => runInSession(session, signal, getMihomoSettings),
    enabled,
    meta: SHOWN_IN_PLACE,
  })
}

/** The cluster engine on every instance, read again until all have settled. */
export function useProxyCluster(enabled = true) {
  const session = useProxySession()
  return useQuery({
    queryKey: [...session.queryKey, 'proxy-cluster'],
    queryFn: ({ signal }) => runInSession(session, signal, getProxyCluster),
    enabled,
    meta: SHOWN_IN_PLACE,
    refetchInterval: (query) =>
      clusterEngineSummary(query.state.data, false).pending ? 2000 : false,
  })
}

/**
 * The nodes, or the group rows, of several subscriptions in the given order.
 * An enabled node reaches the engines after its request returned, so the rows
 * are read again until none of them is waiting.
 */
export function useSubscriptionNodes(
  subscriptions: readonly ProxySubscription[],
  kind: 'node' | 'group'
) {
  const session = useProxySession()
  const read = kind === 'node' ? getAllProxyNodes : getProxyNodeGroups
  return useQueries({
    queries: subscriptions.map((subscription) => ({
      queryKey: [
        ...session.queryKey,
        'subscription-nodes',
        subscription.id,
        kind,
      ],
      queryFn: ({ signal }: { signal: AbortSignal }) =>
        runInSession(session, signal, (scoped) =>
          read(subscription.id, scoped)
        ),
      meta: SHOWN_IN_PLACE,
      refetchInterval: (query: { state: { data?: ProxyNode[] } }) =>
        query.state.data?.some((node) => node.engine_status === 'pending')
          ? SETTLING_POLL_INTERVAL
          : (false as const),
    })),
    combine: combineNodes,
  })
}

function combineNodes(results: UseQueryResult<ProxyNode[]>[]) {
  return {
    /** One entry per subscription; undefined until it is loaded. */
    data: results.map((result) => result.data),
    isPending: results.some((result) => result.isPending),
    /** Set when one of them never loaded; a failed refresh keeps the rows. */
    error: results.find((result) => result.isLoadingError)?.error ?? null,
  }
}

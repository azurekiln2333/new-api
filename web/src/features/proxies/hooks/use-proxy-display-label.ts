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
import { useQuery } from '@tanstack/react-query'

import { useAuthStore } from '@/stores/auth-store'

import { getAllProxyNodes, getProxy, getProxySubscriptions } from '../api'
import { proxyLabelFor } from '../lib/proxy-name'

export interface ProxyDisplayLabel {
  /** Empty when the reference could not be read yet. */
  label: string
}

const EMPTY: ProxyDisplayLabel = { label: '' }

async function findNodeName(
  nodeId: number,
  signal: AbortSignal
): Promise<string | undefined> {
  let seen = 0
  for (let page = 1; ; page++) {
    const subscriptions = await getProxySubscriptions(page, signal)
    for (const subscription of subscriptions.items) {
      const nodes = await getAllProxyNodes(subscription.id, signal)
      const found = nodes.items.find((node) => node.id === nodeId)
      if (found) return found.name
    }
    seen += subscriptions.items.length
    if (subscriptions.items.length === 0 || seen >= subscriptions.total) {
      return undefined
    }
  }
}

/**
 * Display label for a proxy referenced by an account (by its stored proxy id).
 * The label is derived for display only; the stored id is never replaced. A
 * managed engine listener is shown by its subscription node's name and never
 * by the internal listener address or port; without the node name it falls
 * back to its neutral role. Unknown references return an empty label and the
 * caller keeps its short `#id` form. It works on any page: only the root
 * session, which owns the proxy inventory, reads it.
 */
export function useProxyDisplayLabel(
  proxyId: number | null | undefined
): ProxyDisplayLabel {
  const auth = useAuthStore((state) => state.auth)
  const isRoot = auth.user?.role === 100
  const query = useQuery({
    queryKey: ['proxy-label', auth.session?.sid ?? '', proxyId ?? 0],
    enabled: Boolean(isRoot && proxyId && proxyId > 0),
    staleTime: 60_000,
    queryFn: async ({ signal }) => {
      try {
        const proxy = await getProxy(proxyId as number, signal)
        const nodeName =
          proxy.node_id === null
            ? undefined
            : await findNodeName(proxy.node_id, signal)
        return { label: proxyLabelFor(proxyId, proxy, nodeName) }
      } catch (error) {
        if (signal.aborted) throw error
        return EMPTY
      }
    },
  })
  return query.data ?? EMPTY
}

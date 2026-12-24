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
import { useContext } from 'react'

import { getProxy, getProxyNodes, getProxySubscriptions } from '../api'
import { proxyLabelFor } from '../lib/proxy-name'
import type { ProxyNode } from '../types'
import { ProxySessionContext, type ProxySession } from './use-proxy-session'

export interface ProxyDisplayLabel {
  /** Empty when the reference could not be read yet. */
  label: string
}

const EMPTY: ProxyDisplayLabel = { label: '' }

async function findNode(
  subscriptions: { id: number }[],
  nodeId: number,
  signal: AbortSignal
): Promise<ProxyNode | undefined> {
  for (const subscription of subscriptions) {
    const page = await getProxyNodes(subscription.id, 1, signal)
    const found = page.items.find((node) => node.id === nodeId)
    if (found) return found
  }
  return undefined
}

/**
 * Display label for a proxy referenced by an account or channel (by its stored
 * proxy id). The label is derived for display only; the stored id is never
 * replaced. A managed engine listener is shown by its subscription node's name
 * and never by the internal listener address or port; without the node name it
 * falls back to its neutral role. Unknown references return an empty label and
 * the caller keeps its short `#id` form.
 */
export function useProxyDisplayLabel(
  proxyId: number | null | undefined
): ProxyDisplayLabel {
  const session = useContext(ProxySessionContext)
  const query = useQuery({
    queryKey: [
      ...(session?.queryKey ?? ['proxy-label']),
      'label',
      proxyId ?? 0,
    ],
    enabled: Boolean(session && proxyId && proxyId > 0),
    staleTime: 60_000,
    queryFn: async ({ signal }) => {
      const current = session as ProxySession
      const request = current.beginRequest(signal)
      try {
        const proxy = await getProxy(proxyId as number, request.signal)
        let nodeName: string | undefined
        if (proxy.node_id !== null) {
          const subscriptions = await getProxySubscriptions(1, request.signal)
          const node = await findNode(
            subscriptions.items,
            proxy.node_id,
            request.signal
          )
          nodeName = node?.name
        }
        if (!current.isCurrent()) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return { label: proxyLabelFor(proxyId, proxy, nodeName) }
      } catch {
        if (!current.isCurrent()) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return EMPTY
      } finally {
        request.finish()
      }
    },
  })
  return query.data ?? EMPTY
}

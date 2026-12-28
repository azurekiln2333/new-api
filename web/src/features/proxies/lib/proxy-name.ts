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
import { proxyDisplayTitle } from './proxy-display'

type ProxyReference = Parameters<typeof proxyDisplayTitle>[0] & { id: number }

/**
 * Display label for a proxy referenced by an account or channel. The value is
 * derived for display only: the stored proxy id is never replaced. A managed
 * engine listener is shown by its subscription node's name and never by the
 * internal listener address or port; without a node name it falls back to its
 * neutral role. Unknown references keep the short `#id` form.
 */
export function proxyLabelFor(
  proxyId: number | null | undefined,
  proxy: ProxyReference | undefined,
  nodeName?: string
): string {
  if (proxyId === null || proxyId === undefined || proxyId <= 0) return ''
  if (proxy && proxy.id === proxyId) {
    return proxyDisplayTitle(proxy, nodeName)
  }
  return `#${proxyId}`
}

/** Name of a subscription node when the caller already holds the node list. */
export function subscriptionNodeName<T extends { id: number; name: string }>(
  nodes: readonly T[] | undefined,
  nodeId: number | null | undefined
): string | undefined {
  if (!nodeId) return undefined
  return nodes?.find((node) => node.id === nodeId)?.name
}

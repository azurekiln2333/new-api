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
import type { ProxyView } from '../types'

/** A managed engine listener is a proxy row generated from an enabled node
 * subscription (`node_id` is set). Its stored name and host come from the
 * engine defaults and are never edited here, so the console shows them by
 * their neutral role instead of the stored defaults. The stored host stays
 * available where the real connection address is needed. User-created proxies
 * and subscription names are never rewritten. */
export function isManagedEngineListener(
  proxy: Pick<ProxyView, 'node_id'>
): boolean {
  return proxy.node_id !== null && proxy.node_id !== undefined
}

/** Neutral listener name used for user-visible labels; the stored row name is
 * never echoed for generated listeners. */
export function proxyDisplayTitle(
  proxy: Pick<ProxyView, 'node_id' | 'name'>
): string {
  return isManagedEngineListener(proxy)
    ? `Engine listener #${proxy.node_id}`
    : proxy.name
}

/** The literal system default listener host is the built-in loopback host;
 * show it as the loopback address without changing stored data. */
export function engineHostLabel(host: string): string {
  return host.trim().toLowerCase() === 'mihomo' ? '127.0.0.1' : host
}

export function proxyEndpointLabel(
  proxy: Pick<ProxyView, 'node_id' | 'host' | 'port'>
): string {
  const host = isManagedEngineListener(proxy)
    ? engineHostLabel(proxy.host)
    : proxy.host
  return `${host}:${proxy.port}`
}

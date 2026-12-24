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

export type ProxySortKey = 'name' | 'latency' | 'bound_accounts'

/** Order of the sort selector: name, latency, bound accounts. */
export const PROXY_SORT_KEYS: readonly ProxySortKey[] = [
  'name',
  'latency',
  'bound_accounts',
]

export interface ProxyTestOutcome {
  success: boolean
  latencyMs: number | null
  exitIp: string
  country: string
  /** Translated failure reason; empty when the probe succeeded. */
  failure: string
}

export type ProxyTestEntry =
  | { state: 'running' }
  | { state: 'done'; outcome: ProxyTestOutcome; checkedAt: number }

function compareNames(left: ProxyView, right: ProxyView): number {
  return left.name.localeCompare(right.name, undefined, {
    numeric: true,
    sensitivity: 'base',
  })
}

/**
 * Visible rows of the Proxies tab in display order. Engine listeners never
 * appear here; they are managed in the Subscriptions tab. The server already
 * applies keyword, protocol and status filters.
 */
export function visibleProxies(items: readonly ProxyView[]): ProxyView[] {
  return items.filter((proxy) => proxy.node_id === null)
}

/**
 * In-memory sort of the current page. Name is natural order. Latency and bound
 * accounts sort descending and push rows without a value to the bottom.
 */
export function sortProxies(
  items: readonly ProxyView[],
  key: ProxySortKey
): ProxyView[] {
  const sorted = [...items]
  if (key === 'latency') {
    sorted.sort((left, right) => {
      const a = left.last_latency_ms
      const b = right.last_latency_ms
      if (a === null && b === null) return compareNames(left, right)
      if (a === null) return 1
      if (b === null) return -1
      return a - b || compareNames(left, right)
    })
    return sorted
  }
  if (key === 'bound_accounts') {
    sorted.sort(
      (left, right) =>
        right.bound_account_count - left.bound_account_count ||
        compareNames(left, right)
    )
    return sorted
  }
  sorted.sort(compareNames)
  return sorted
}

export function proxyRegionLabel(proxy: ProxyView): string {
  return [proxy.last_country, proxy.last_region, proxy.last_city]
    .filter(Boolean)
    .join(' · ')
}

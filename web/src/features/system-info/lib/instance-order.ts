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
import type { SystemInstance } from '../types'

/**
 * Shared instance ordering and reachability helpers for the system-info
 * instance list and the egress node tables. Ordering: the master instance is
 * always first, the remaining instances follow natural name order so that
 * `node-2` sorts before `node-10`.
 */

/** localStorage key remembering whether offline instances are shown. */
export const INSTANCE_FILTER_STORAGE_KEY = 'system-info.instances.show-stale'

/** Display name of a node: the reported node identity, else the record name. */
export function getInstanceName(
  instance: Pick<SystemInstance, 'node_name' | 'info'>
): string {
  return instance.info?.node?.name || instance.node_name
}

/** Whether the node runs master-only background tasks. */
export function isInstanceMaster(
  instance: Pick<SystemInstance, 'info'>
): boolean {
  return instance.info?.role?.is_master === true
}

/**
 * Whether the node is still reporting. The server decides `status` with the
 * same heartbeat threshold (`stale_after_seconds`) used by the egress
 * directory, so every list uses this single predicate to count online nodes
 * and hide stale ones.
 */
export function isInstanceOnline(
  instance: Pick<SystemInstance, 'status'>
): boolean {
  return instance.status === 'online'
}

/**
 * Whether the node is the instance serving the current browser. The server
 * reports its own node name (`self`) from the same identity that decides
 * `is_local` on the egress directory; a node matches when its name equals it.
 * An empty answer never matches.
 */
export function isInstanceLocal(
  instance: Pick<SystemInstance, 'node_name' | 'info'>,
  selfNodeName: string
): boolean {
  if (!selfNodeName) return false
  return instance.node_name === selfNodeName
}

function naturalCompare(left: string, right: string): number {
  const collator = new Intl.Collator(undefined, {
    numeric: true,
    sensitivity: 'base',
  })
  return collator.compare(left, right)
}

/**
 * Master first, then natural name order. The input array is not mutated;
 * instances with the same name keep their relative order.
 */
export function sortSystemInstances<T extends Pick<SystemInstance, 'node_name' | 'info'>>(
  instances: readonly T[]
): T[] {
  return [...instances].sort((left, right) => {
    const leftMaster = isInstanceMaster(left)
    const rightMaster = isInstanceMaster(right)
    if (leftMaster !== rightMaster) return leftMaster ? -1 : 1
    return naturalCompare(getInstanceName(left), getInstanceName(right))
  })
}

/** Whether offline instances should be shown. Hidden by default. */
export function readShowStaleInstances(): boolean {
  if (typeof window === 'undefined') return false
  try {
    return (
      window.localStorage.getItem(INSTANCE_FILTER_STORAGE_KEY) === 'all'
    )
  } catch {
    return false
  }
}

export function writeShowStaleInstances(show: boolean): void {
  try {
    window.localStorage.setItem(
      INSTANCE_FILTER_STORAGE_KEY,
      show ? 'all' : 'online'
    )
  } catch {
    // Storage can be unavailable in private mode; the filter still works.
  }
}

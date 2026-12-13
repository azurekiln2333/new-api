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
import type { QueryClient } from '@tanstack/react-query'

import {
  modelChannelPriorityQueryKeys,
  modelKeyRouteQueryKeys,
} from '@/features/models/lib/query-keys'

import { channelsQueryKeys } from './query-keys'

/**
 * A channel or Key edit changes the routing cards' concurrency limits, Key
 * status, model scope and channel status. The routing cards read that state
 * from the Key-route order query, so invalidate it (and the priority order it
 * shares candidates with) instead of leaving stale numbers until a full reload.
 * Only mounted queries refetch, so a closed page costs nothing.
 */
export function invalidateChannelRoutingQueries(client?: QueryClient): void {
  if (!client) return
  void client.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
  void client.invalidateQueries({
    queryKey: modelKeyRouteQueryKeys.all,
    refetchType: 'active',
  })
  void client.invalidateQueries({
    queryKey: modelChannelPriorityQueryKeys.all,
    refetchType: 'active',
  })
}

/** Visibility changes must discard labels before any replacement read starts. */
export async function refreshChannelVisibilityQueries(
  client?: QueryClient
): Promise<void> {
  if (!client) return
  const prefixes = [
    ['playground-channels'],
    ['playground-channel-options'],
    ['playground-channel-selected'],
    ['usage-log-channel-options'],
    ['usage-log-channel-label'],
    ['fingerprint-channels'],
    ['fingerprint-channel-selected'],
    ['fingerprint-channel'],
    ['fingerprint-keys'],
    modelChannelPriorityQueryKeys.all,
    modelKeyRouteQueryKeys.all,
    ['upstream-channels'],
  ] as const
  const filters = {
    predicate: (query: { queryKey: readonly unknown[] }) =>
      prefixes.some((prefix) =>
        prefix.every((part, index) => query.queryKey[index] === part)
      ),
  }
  // Cancel the entire old generation before clearing any source or starting
  // an active refetch. Disabled observers also need their cached data reset.
  await client.cancelQueries({
    predicate: (query) =>
      filters.predicate(query) ||
      ['fingerprint-preview', 'fingerprint-job'].includes(
        String(query.queryKey[0])
      ),
  })
  client.removeQueries({
    ...filters,
    predicate: (query) =>
      filters.predicate(query) && query.getObserversCount() === 0,
  })
  await Promise.all([
    client.resetQueries(filters),
    client.invalidateQueries({ queryKey: channelsQueryKeys.lists() }),
  ])
}

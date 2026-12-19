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
import { useQuery, type QueryClient } from '@tanstack/react-query'

import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getRankingModelUsage, getRankings } from '../api'
import {
  normalizeRankingPeriod,
  type RankingPeriod,
  type RankingsResponse,
} from '../types'

export const rankingsQueryPrefix = ['rankings'] as const

export function rankingsQueryOptions(period: RankingPeriod) {
  const canonicalPeriod = normalizeRankingPeriod(period)
  const isCalendarPeriod = canonicalPeriod.startsWith('calendar_')
  return {
    queryKey: [...rankingsQueryPrefix, canonicalPeriod] as const,
    queryFn: async ({ signal }: { signal: AbortSignal }) =>
      requireServerSuccess(await getRankings(canonicalPeriod, signal)),
    // Calendar boundaries can move while another window or route is open.
    staleTime: isCalendarPeriod ? 0 : 5 * 60 * 1000,
    ...(isCalendarPeriod ? { gcTime: 0 } : {}),
  }
}

/**
 * Prefetch the page's default snapshot before the route finishes loading.
 *
 * The rankings endpoint is anonymous/global (no viewer scoping), so warming it
 * from the route guard costs no extra request once the component mounts and it
 * runs in parallel with the `/api/status` gate instead of after it.
 *
 * A calendar window keeps `gcTime: 0`, so prefetching it would drop the entry as
 * soon as nothing observes it; only the stable windows are prefetched and the
 * calendar selection fetches its own fresh boundary.
 */
export function prefetchRankings(queryClient: QueryClient, period: RankingPeriod) {
  const canonicalPeriod = normalizeRankingPeriod(period)
  if (canonicalPeriod.startsWith('calendar_')) return Promise.resolve()
  return queryClient
    .fetchQuery(rankingsQueryOptions(canonicalPeriod))
    .then(() => undefined)
    .catch(() => undefined)
}

/** Seed a previously seen snapshot so a re-entry renders instantly. */
export function readRankingsSnapshot(
  queryClient: QueryClient,
  period: RankingPeriod
): RankingsResponse | undefined {
  return queryClient.getQueryData<RankingsResponse>([
    ...rankingsQueryPrefix,
    normalizeRankingPeriod(period),
  ])
}

export function useRankings(period: RankingPeriod) {
  return useQuery({
    ...rankingsQueryOptions(period),
    // Keep the previous window's numbers on screen while a new period loads
    // instead of blanking the whole page into the grey skeleton.
    placeholderData: (previous) => previous,
  })
}

/**
 * Per-model usage and user ranking for the model usage drawer.
 *
 * The query key includes the viewer identity and role so a payload masked for
 * one viewer is never served to another. Only a session change clears the
 * query cache, so an in-session role downgrade must also invalidate the key —
 * otherwise an admin-scoped (fully named) response could be reused after the
 * role dropped. AbortSignal cancels the request when the drawer closes or the
 * model/period changes.
 */
export function useRankingModelUsage(
  modelName: string,
  period: RankingPeriod,
  enabled: boolean
) {
  const user = useAuthStore((state) => state.auth.user)
  const viewerKey = user?.id ?? 'anon'
  const roleKey = user?.role ?? 0
  const canonicalPeriod = normalizeRankingPeriod(period)
  const isCalendarPeriod = canonicalPeriod.startsWith('calendar_')

  return useQuery({
    queryKey: [
      'rankings',
      'model-usage',
      modelName,
      canonicalPeriod,
      viewerKey,
      roleKey,
    ],
    queryFn: async ({ signal }) => {
      const result = await getRankingModelUsage(
        modelName,
        canonicalPeriod,
        signal
      )
      return requireServerSuccess(result)
    },
    enabled: enabled && modelName.length > 0,
    // Closing the drawer clears its model name, releasing the old query.
    staleTime: isCalendarPeriod ? 0 : 60 * 1000,
    ...(isCalendarPeriod ? { gcTime: 0 } : {}),
  })
}

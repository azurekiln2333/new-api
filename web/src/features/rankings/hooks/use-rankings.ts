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

import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getRankingModelUsage, getRankings } from '../api'
import { normalizeRankingPeriod, type RankingPeriod } from '../types'

export function useRankings(period: RankingPeriod) {
  const canonicalPeriod = normalizeRankingPeriod(period)
  const isCalendarPeriod = canonicalPeriod.startsWith('calendar_')
  return useQuery({
    queryKey: ['rankings', canonicalPeriod],
    queryFn: async ({ signal }) =>
      requireServerSuccess(await getRankings(canonicalPeriod, signal)),
    // Calendar boundaries can move while another window or route is open.
    staleTime: isCalendarPeriod ? 0 : 5 * 60 * 1000,
    ...(isCalendarPeriod ? { gcTime: 0 } : {}),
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

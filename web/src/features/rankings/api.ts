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
import { api } from '@/lib/api'

import {
  normalizeRankingPeriod,
  type RankingModelUsageResponse,
  type RankingPeriod,
  type RankingsResponse,
} from './types'

export async function getRankings(
  period: RankingPeriod,
  signal?: AbortSignal,
  options?: { skipErrorHandler?: boolean }
): Promise<RankingsResponse> {
  const res = await api.get<RankingsResponse>('/api/rankings', {
    params: { period: normalizeRankingPeriod(period) },
    signal,
    // Rankings are a global aggregate, not viewer-scoped, so a 401 here never
    // means this viewer's session expired and must not trigger a refresh.
    skipAuthRefresh: true,
    ...(options?.skipErrorHandler ? { skipErrorHandler: true } : {}),
    // See getNotice in @/lib/api: the client's global `no-store` forbids the
    // browser from keeping the response at all, so it would never hold the
    // server ETag and every revisit would refetch the whole snapshot. The
    // server sends `private, no-cache` with a strong payload ETag.
    headers: { 'Cache-Control': null },
  })
  return res.data
}

/**
 * Per-model usage plus the user ranking for the model usage drawer.
 *
 * `model` is sent as a query param (not a path segment) so model names that
 * contain a slash still resolve. The server masks other users' identities
 * before responding, so the payload is already viewer-safe.
 */
export async function getRankingModelUsage(
  modelName: string,
  period: RankingPeriod,
  signal?: AbortSignal
): Promise<RankingModelUsageResponse> {
  const res = await api.get<RankingModelUsageResponse>(
    '/api/rankings/model-usage',
    {
      params: { model: modelName, period: normalizeRankingPeriod(period) },
      signal,
    }
  )
  return res.data
}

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
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useEffect, useMemo, useRef, useState } from 'react'

import { usePageVisible } from '@/hooks/use-polling-visibility'

import { getChannelConcurrency } from '../api'
import { channelsQueryKeys } from '../lib/channel-actions'
import type {
  ChannelConcurrencyEntry,
  ChannelConcurrencyLastKnown,
} from '../types'

/** Contract bound of the batch endpoint; larger sets are split, not truncated. */
export const CHANNEL_CONCURRENCY_BATCH_SIZE = 200

/** Cards and an open drawer read one live sample on this cadence. */
export const CHANNEL_CONCURRENCY_REFRESH_MS = 5000

/**
 * A sample is no longer presented as live after one refresh interval has been
 * missed. This is intentionally based on the local query receipt time rather
 * than the coordinator's sample clock, which may be skewed.
 */
export const CHANNEL_CONCURRENCY_STALE_AFTER_MS =
  CHANNEL_CONCURRENCY_REFRESH_MS * 2

/**
 * Live concurrency for one visible set of channels, sampled as one batched,
 * shared query: every card and the open details drawer read this result instead
 * of polling on their own. Sets larger than the endpoint's 200-ID contract are
 * split into bounded requests and merged, never silently truncated.
 *
 * The timer pauses when the tab is hidden (`refetchIntervalInBackground`) and
 * when no channel is visible, and the last sample is retained on failure so the
 * UI can present it as stale rather than replacing it with zero.
 */
export function useChannelConcurrency(ids: number[], active = true) {
  const pageVisible = usePageVisible()
  const enabled = active && pageVisible
  const idsKey = [...new Set(ids)].sort((a, b) => a - b).join(',')
  const uniqueIds = useMemo(
    () => (idsKey ? idsKey.split(',').map(Number) : []),
    [idsKey]
  )

  const query = useQuery({
    queryKey: channelsQueryKeys.concurrency(uniqueIds),
    queryFn: async ({ signal }) => {
      const entries: ChannelConcurrencyEntry[] = []
      for (
        let start = 0;
        start < uniqueIds.length;
        start += CHANNEL_CONCURRENCY_BATCH_SIZE
      ) {
        const batch = uniqueIds.slice(
          start,
          start + CHANNEL_CONCURRENCY_BATCH_SIZE
        )
        entries.push(...(await getChannelConcurrency(batch, signal)))
      }
      return entries
    },
    enabled: enabled && uniqueIds.length > 0,
    refetchInterval: CHANNEL_CONCURRENCY_REFRESH_MS,
    // A hidden tab must not keep sampling the coordinator every 5 seconds.
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: false,
    placeholderData: keepPreviousData,
    meta: { errorToast: false },
  })

  // React Query pauses the interval while the tab is hidden. Refetch when the
  // user returns so a retained sample is never mistaken for a fresh one. Depend
  // on React Query's `refetch` callback rather than the whole query object, so a
  // render that only changes query state does not re-subscribe these listeners.
  const refetch = query.refetch
  useEffect(() => {
    if (!active || uniqueIds.length === 0 || typeof window === 'undefined') {
      return
    }

    let refreshing = false
    const refetchWhenVisible = () => {
      if (document.visibilityState === 'hidden' || refreshing) return
      refreshing = true
      void refetch({ cancelRefetch: false }).finally(() => {
        refreshing = false
      })
    }
    const handleVisibilityChange = () => {
      if (document.visibilityState === 'visible') refetchWhenVisible()
    }

    document.addEventListener('visibilitychange', handleVisibilityChange)
    window.addEventListener('focus', refetchWhenVisible)
    return () => {
      document.removeEventListener('visibilitychange', handleVisibilityChange)
      window.removeEventListener('focus', refetchWhenVisible)
    }
  }, [active, refetch, uniqueIds.length])

  // Age transitions happen between query updates, so schedule one render at
  // the freshness boundary. The timestamp comes from React Query's local
  // receipt time; `sample_time` is server-owned and can have clock skew.
  const [, setFreshnessTick] = useState(0)
  useEffect(() => {
    if (
      query.data === undefined ||
      query.isPlaceholderData ||
      query.dataUpdatedAt <= 0
    ) {
      return
    }

    const age = Math.max(0, Date.now() - query.dataUpdatedAt)
    if (age >= CHANNEL_CONCURRENCY_STALE_AFTER_MS) return

    const timer = window.setTimeout(
      () => setFreshnessTick((tick) => tick + 1),
      CHANNEL_CONCURRENCY_STALE_AFTER_MS - age
    )
    return () => window.clearTimeout(timer)
  }, [query.data, query.dataUpdatedAt, query.isPlaceholderData])

  const entriesById = useMemo(() => {
    // `keepPreviousData` intentionally keeps the old payload during a key
    // transition. Do not expose those entries as current readings for the new
    // visible set while its first request is still pending.
    if (query.isPlaceholderData) return {}

    const map: Record<number, ChannelConcurrencyEntry> = {}
    for (const entry of query.data ?? []) map[entry.id] = entry
    return map
  }, [query.data, query.isPlaceholderData])

  const hasData = query.data !== undefined
  const refreshFailed = query.isError && hasData && !query.isPlaceholderData
  const sampleAgeMs = hasData
    ? Math.max(0, Date.now() - query.dataUpdatedAt)
    : null
  const stale =
    hasData &&
    (query.isPlaceholderData ||
      refreshFailed ||
      (sampleAgeMs !== null &&
        sampleAgeMs >= CHANNEL_CONCURRENCY_STALE_AFTER_MS))

  // The last real count per channel survives an unavailable or failed refresh,
  // because a card must keep showing a number instead of a status word. The map
  // is keyed by channel id, so one channel's number or sample time can never
  // stand in for another's. Entries seen earlier in the session are kept, so
  // returning to a page shows its last real reading instead of a dash. The
  // committed value is stored in an effect instead of during render so an
  // abandoned render cannot replace it.
  const lastKnownRef = useRef<Record<number, ChannelConcurrencyLastKnown>>({})
  const lastKnownById = useMemo(() => {
    if (query.data === undefined || query.isPlaceholderData) {
      return lastKnownRef.current
    }
    const merged: Record<number, ChannelConcurrencyLastKnown> = {
      ...lastKnownRef.current,
    }
    for (const entry of query.data) {
      if (entry.current === null) continue
      merged[entry.id] = {
        current: entry.current,
        limit: entry.limit,
        scope: entry.scope,
        sampleTime: entry.sample_time,
      }
    }
    return merged
  }, [query.data, query.isPlaceholderData])
  useEffect(() => {
    lastKnownRef.current = lastKnownById
  }, [lastKnownById])

  return {
    ...query,
    // React Query treats placeholder data as a successful query. For this
    // live sample, the visible set is still waiting for its first result.
    isPending: query.isPending || (query.isPlaceholderData && !query.isError),
    entriesById,
    lastKnownById,
    /**
     * True when the displayed sample is no longer live, including a pending
     * identity transition, an overdue refresh, or a failed refresh.
     */
    stale,
    /** True only when the latest refresh actually failed. */
    refreshFailed,
    /** Age of the last locally received sample, or null before first data. */
    sampleAgeMs,
  }
}

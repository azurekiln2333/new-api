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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useMemo, useState } from 'react'

import {
  CHANNEL_CONCURRENCY_REFRESH_MS,
  CHANNEL_CONCURRENCY_STALE_AFTER_MS,
} from '@/features/channels/hooks/use-channel-concurrency'
import { usePageVisible } from '@/hooks/use-polling-visibility'
import { getServerErrorStatus } from '@/lib/server-error-message'

import { modelKeyRouteQueryKeys } from '../lib/query-keys'
import {
  getModelConcurrency,
  MODEL_CONCURRENCY_BATCH_SIZE,
} from '../model-concurrency-api'
import type {
  ModelChannelPriorityQueryIdentity,
  ModelConcurrencyData,
  ModelConcurrencyEntry,
} from '../types'

/**
 * Statuses that mean the running gateway does not serve this read at all,
 * rather than that one sample failed.
 */
function isUnservedRoute(status: number | undefined): boolean {
  return status === 404 || status === 405 || status === 501
}

type ModelConcurrencyBatch = {
  data: ModelConcurrencyData
  receivedAt: number
}

export type ModelConcurrencyReading = {
  entry: ModelConcurrencyEntry
  data: ModelConcurrencyData
  stale: boolean
  refreshFailed: boolean
}

/** One page timer, including visible collapsed headers, never a timer per row. */
export function useModelConcurrency(props: {
  models: string[]
  group: string
  identity: ModelChannelPriorityQueryIdentity
  sessionId?: string
  available: boolean
}) {
  const client = useQueryClient()
  const pageVisible = usePageVisible()
  const modelsKey = JSON.stringify([...new Set(props.models)].sort())
  const models = useMemo<string[]>(() => JSON.parse(modelsKey), [modelsKey])
  const queryKey = useMemo(
    () =>
      [
        ...modelKeyRouteQueryKeys.all,
        'concurrency',
        props.group,
        props.identity.userId,
        props.identity.role,
        props.identity.canRead,
        props.identity.canWrite,
        props.sessionId,
        models,
      ] as const,
    [
      props.group,
      props.identity.userId,
      props.identity.role,
      props.identity.canRead,
      props.identity.canWrite,
      props.sessionId,
      models,
    ]
  )
  const active = props.available && props.identity.canRead && models.length > 0
  const query = useQuery({
    queryKey,
    queryFn: async ({ signal }): Promise<ModelConcurrencyBatch[]> => {
      // Split model scopes only. A model's resource graph is always one sample.
      const generation = new AbortController()
      const abortGeneration = () => generation.abort(signal.reason)
      if (signal.aborted) abortGeneration()
      else signal.addEventListener('abort', abortGeneration, { once: true })

      try {
        const requests: Array<Promise<ModelConcurrencyBatch>> = []
        for (
          let start = 0;
          start < models.length;
          start += MODEL_CONCURRENCY_BATCH_SIZE
        ) {
          requests.push(
            getModelConcurrency(
              models.slice(start, start + MODEL_CONCURRENCY_BATCH_SIZE),
              props.group,
              generation.signal
            ).then((data) => ({ data, receivedAt: Date.now() }))
          )
        }
        const batches = await Promise.all(requests)
        signal.throwIfAborted()
        return batches
      } catch (error) {
        // No sibling can publish after one batch fails. Abort this generation
        // before a retry or the next page tick can start another set of reads.
        generation.abort(error)
        throw error
      } finally {
        signal.removeEventListener('abort', abortGeneration)
      }
    },
    enabled: active && pageVisible,
    gcTime: 0,
    staleTime: 0,
    // A sample is sent once. The page renders the inline Retry itself, while
    // the app default would back off for ~15s on a missing route and keep the
    // header pending, and a repeated HTTP 500 must stay here instead of
    // leaving the routing editor for the global /500 page.
    retry: false,
    refetchInterval: (current) =>
      isUnservedRoute(getServerErrorStatus(current.state.error))
        ? false
        : CHANNEL_CONCURRENCY_REFRESH_MS,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false, handleInternalServerError: true },
  })

  // Disabling an observer alone does not cancel its HTTP work. In particular,
  // a hidden tab or unavailable catalog must release the current generation.
  useEffect(() => {
    if (!active || !pageVisible) {
      void client.cancelQueries({ queryKey, exact: true })
    }
  }, [active, pageVisible, client, queryKey])

  const [freshnessVersion, freshnessTick] = useState(0)
  useEffect(() => {
    const now = Date.now()
    const deadlines = (query.data ?? [])
      .map((batch) => batch.receivedAt + CHANNEL_CONCURRENCY_STALE_AFTER_MS)
      .filter((deadline) => deadline > now)
    if (!deadlines.length) return
    const timer = window.setTimeout(
      () => freshnessTick((tick) => tick + 1),
      Math.min(...deadlines) - now
    )
    return () => window.clearTimeout(timer)
  }, [query.data, freshnessVersion])

  const status = getServerErrorStatus(query.error)
  const denied = status === 401 || status === 403
  // An unserved route is a capability gap, not a failed sample: presenting it
  // as a retryable error inserts a banner above the card list, which shifts
  // the last card out of view and stops its own polling. Once a sample has
  // been rejected as unserved, the retained earlier sample is dropped, so
  // neither an old reading nor a failed-refresh marker survives the change.
  const unserved = isUnservedRoute(status)
  const readings = new Map<string, ModelConcurrencyReading>()
  if (active && !denied && !unserved) {
    const requestedModels = new Set(models)
    for (const batch of query.data ?? []) {
      const stale =
        query.isError ||
        Date.now() - batch.receivedAt >= CHANNEL_CONCURRENCY_STALE_AFTER_MS
      for (const entry of batch.data.items) {
        if (entry.group !== props.group || !requestedModels.has(entry.model)) {
          continue
        }
        readings.set(entry.model, {
          entry,
          data: batch.data,
          stale,
          refreshFailed: query.isError,
        })
      }
    }
  }
  return {
    readings,
    /** True when this gateway does not serve the capacity read at all. */
    unserved,
    isPending: active && !unserved && query.isPending,
    error: unserved ? null : query.error,
    isError: !unserved && query.isError,
    refetch: query.refetch,
  }
}

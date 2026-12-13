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
import { useEffect, useMemo, useRef, useState } from 'react'

import { getServerErrorStatus } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getModelFingerprints } from '../api'
import { FILTER_ALL } from '../constants'
import type { ModelFingerprintItem, PricingModel } from '../types'

type UsableGroups = Record<string, { desc: string; ratio: number | string }>

export type ModelFingerprintScope = {
  group: string
  usableGroup: UsableGroups
  /**
   * Current pricing group ratios. The server only treats a usable group as
   * selectable when it also has a billing ratio, so an entry without one would
   * always answer 403. Omitting this keeps the previous usable-group gate.
   */
  groupRatio?: Record<string, number>
  models: readonly PricingModel[]
  /** Limit a direct details route to one model. */
  requestedModel?: string
  /** Disable fetching until the selected view is ready to render indicators. */
  enabled?: boolean
}

export const MODEL_FINGERPRINT_FRESHNESS_SECONDS = 24 * 60 * 60
const MODEL_FINGERPRINT_REFRESH_INTERVAL_MS = 60 * 1000

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function isPublicFingerprintItem(
  value: unknown
): value is ModelFingerprintItem {
  if (!isRecord(value)) return false
  if (typeof value.model_name !== 'string' || value.model_name.length === 0) {
    return false
  }
  if (
    typeof value.match_percent !== 'number' ||
    !Number.isFinite(value.match_percent) ||
    typeof value.min !== 'number' ||
    !Number.isFinite(value.min) ||
    typeof value.max !== 'number' ||
    !Number.isFinite(value.max) ||
    typeof value.sampled_at !== 'number' ||
    !Number.isSafeInteger(value.sampled_at)
  ) {
    return false
  }
  return (
    value.match_percent >= 0 &&
    value.match_percent <= 100 &&
    value.min >= 0 &&
    value.min <= value.match_percent &&
    value.max >= value.match_percent &&
    value.max <= 100 &&
    value.sampled_at > 0
  )
}

export function isFreshModelFingerprint(
  item: ModelFingerprintItem,
  nowSeconds = Date.now() / 1000
): boolean {
  return (
    isPublicFingerprintItem(item) &&
    item.sampled_at <= nowSeconds &&
    nowSeconds - item.sampled_at <= MODEL_FINGERPRINT_FRESHNESS_SECONDS
  )
}

// A 401/403 is the server refusing this viewer/group read, not a refresh that
// may recover on the next tick. Cached samples and further polling both stop.
function isFingerprintAuthorizationRefusal(error: unknown): boolean {
  const status = getServerErrorStatus(error)
  return status === 401 || status === 403
}

export function useModelFingerprints(scope: ModelFingerprintScope) {
  const queryClient = useQueryClient()
  const userId = useAuthStore((state) => state.auth.user?.id ?? null)
  const role = useAuthStore((state) => state.auth.user?.role ?? 0)
  const sessionId = useAuthStore((state) => state.auth.session?.sid ?? null)
  const userIdRef = useRef(userId)
  const roleRef = useRef(role)
  const sessionIdRef = useRef(sessionId)
  const bootstrapState = useAuthStore((state) => state.auth.bootstrapState)
  const [, refreshTime] = useState(0)
  const now = Date.now()
  const modelNames = useMemo(() => {
    if (
      !scope.group ||
      scope.group === FILTER_ALL ||
      scope.group === 'auto' ||
      !Object.hasOwn(scope.usableGroup, scope.group) ||
      (scope.groupRatio !== undefined &&
        !Object.hasOwn(scope.groupRatio, scope.group))
    ) {
      return []
    }
    return [
      ...new Set(
        scope.models
          .filter((model) => model.enable_groups?.includes(scope.group))
          .map((model) => model.model_name)
          .filter((modelName) => modelName.length > 0)
      ),
    ].sort()
  }, [scope.group, scope.groupRatio, scope.models, scope.usableGroup])
  const modelNamesKey = JSON.stringify(modelNames)
  const modelNameSet = useMemo(() => new Set(modelNames), [modelNames])
  const publicGroup = modelNames.length > 0 ? scope.group : null
  const requestedModel = scope.requestedModel ?? null
  const hasRequestedModel =
    requestedModel === null || modelNameSet.has(requestedModel)
  // A visitor with no session hint and no session is already decided anonymous
  // by the public boot path, which deliberately leaves the state at `idle`
  // instead of recording a server verdict. Treat exactly that state as ready; a
  // pending check still gates the read, and the viewer/session query key below
  // keeps a later sign-in on its own entry.
  const bootstrapReady =
    bootstrapState === 'complete' ||
    (bootstrapState === 'idle' && userId === null && sessionId === null)
  const queryEnabled =
    (scope.enabled ?? true) &&
    bootstrapReady &&
    publicGroup !== null &&
    hasRequestedModel
  const queryKey = useMemo(
    () =>
      [
        'public-model-fingerprints',
        userId,
        role,
        sessionId,
        publicGroup,
        requestedModel,
        modelNamesKey,
      ] as const,
    [modelNamesKey, publicGroup, requestedModel, role, sessionId, userId]
  )
  const previousQueryKey = useRef(queryKey)
  userIdRef.current = userId
  roleRef.current = role
  sessionIdRef.current = sessionId

  useEffect(() => {
    const previous = previousQueryKey.current
    if (previous === queryKey) return
    previousQueryKey.current = queryKey
    void queryClient.cancelQueries({ queryKey: previous, exact: true })
    queryClient.removeQueries({ queryKey: previous, exact: true })
  }, [queryClient, queryKey])

  useEffect(() => {
    if (!queryEnabled) {
      void queryClient.cancelQueries({ queryKey, exact: true })
    }
  }, [queryClient, queryEnabled, queryKey])

  const query = useQuery({
    queryKey,
    enabled: queryEnabled,
    queryFn: async ({ signal }) => {
      if (!publicGroup) return []
      const expectedViewer = [userId, role, sessionId] as const
      const response: unknown = await getModelFingerprints(
        publicGroup,
        requestedModel ?? undefined,
        signal
      )
      if (
        userIdRef.current !== expectedViewer[0] ||
        roleRef.current !== expectedViewer[1] ||
        sessionIdRef.current !== expectedViewer[2]
      ) {
        throw new Error('Fingerprint viewer changed')
      }
      if (!isRecord(response) || response.success !== true) {
        throw new Error('Fingerprint response was not successful')
      }
      if (!isRecord(response.data) || !Array.isArray(response.data.items)) {
        throw new Error('Fingerprint response items are invalid')
      }
      const result: ModelFingerprintItem[] = []
      for (const item of response.data.items) {
        if (!isPublicFingerprintItem(item) || !isFreshModelFingerprint(item)) {
          continue
        }
        if (!modelNameSet.has(item.model_name)) continue
        if (requestedModel && item.model_name !== requestedModel) continue
        result.push({
          model_name: item.model_name,
          match_percent: item.match_percent,
          min: item.min,
          max: item.max,
          sampled_at: item.sampled_at,
        })
      }
      return result
    },
    staleTime: MODEL_FINGERPRINT_REFRESH_INTERVAL_MS,
    gcTime: 0,
    placeholderData: () => undefined,
    // Keep polling while a cached aggregate exists. Keying the interval off
    // `status === 'success'` stopped it forever after one failed refresh, and
    // the observer then masked samples that are still inside the 24-hour
    // window.
    refetchInterval: (currentQuery) =>
      queryEnabled &&
      currentQuery.state.data !== undefined &&
      !isFingerprintAuthorizationRefusal(currentQuery.state.error) &&
      userIdRef.current === userId &&
      roleRef.current === role &&
      sessionIdRef.current === sessionId
        ? MODEL_FINGERPRINT_REFRESH_INTERVAL_MS
        : false,
    refetchOnWindowFocus: true,
    retry: false,
    meta: { errorToast: false },
  })

  // An explicit authorization answer revokes the read: a 401/403 is the server
  // saying this viewer/group pair is not allowed, so cached samples must not
  // survive it. Any other failure is a transient refresh problem, and the
  // still-fresh sample stays visible until its own 24-hour window closes.
  const isUnauthorized = useMemo(
    () => query.isError && isFingerprintAuthorizationRefusal(query.error),
    [query.error, query.isError]
  )

  const fingerprints = useMemo(() => {
    const result = new Map<string, ModelFingerprintItem>()
    // A disabled observer can still contain cached data. Never expose it while
    // the view, viewer bootstrap or selected-group eligibility is unavailable,
    // and never after an explicit authorization refusal.
    if (!queryEnabled || isUnauthorized) return result
    for (const item of query.data ?? []) {
      if (
        (!requestedModel || item.model_name === requestedModel) &&
        modelNameSet.has(item.model_name) &&
        isFreshModelFingerprint(item, now / 1000)
      ) {
        result.set(item.model_name, item)
      }
    }
    return result
  }, [
    isUnauthorized,
    modelNameSet,
    now,
    query.data,
    queryEnabled,
    requestedModel,
  ])

  const nextExpiry = useMemo(() => {
    const timestamps = [...fingerprints.values()].map(
      (item) => (item.sampled_at + MODEL_FINGERPRINT_FRESHNESS_SECONDS) * 1000
    )
    return timestamps.length > 0 ? Math.min(...timestamps) : null
  }, [fingerprints])

  useEffect(() => {
    if (nextExpiry === null) return
    const timeout = window.setTimeout(
      () => refreshTime((tick) => tick + 1),
      Math.max(1, nextExpiry - Date.now() + 1)
    )
    return () => window.clearTimeout(timeout)
  }, [nextExpiry])

  return {
    fingerprints,
    error: query.isError ? query.error : null,
    isEnabled: queryEnabled,
    isFetching: query.isFetching,
  }
}

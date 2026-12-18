import {
  useMutation,
  useQueryClient,
  type QueryFilters,
} from '@tanstack/react-query'
import { useCallback, useEffect, useMemo, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { modelKeyRouteQueryKeys } from '@/features/models/lib/query-keys'
import { hasPermission } from '@/lib/admin-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { refreshChannelConcurrency } from '../api'
import { channelsQueryKeys } from '../lib/query-keys'
import type { ChannelConcurrencyEntry } from '../types'

function activeActorMatches(
  expectedSession: string | undefined,
  expectedUserId: number | undefined,
  expectedRole: number | undefined,
  expectedCanOperate: boolean
): boolean {
  const current = useAuthStore.getState().auth
  const canOperate =
    !!current.user && hasPermission(current.user, 'channel', 'operate')
  return (
    !!current.user &&
    current.user.id === expectedUserId &&
    current.user.role === expectedRole &&
    current.session?.sid === expectedSession &&
    current.user.role >= ROLE.ADMIN &&
    expectedCanOperate &&
    canOperate === expectedCanOperate
  )
}

/** One operator action reconciles owners before re-reading existing projections. */
export function useRefreshChannelConcurrency() {
  const client = useQueryClient()
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const sessionId = useAuthStore((state) => state.auth.session?.sid)
  const canOperate =
    !!user &&
    user.role >= ROLE.ADMIN &&
    hasPermission(user, 'channel', 'operate')
  const controller = useRef<AbortController | null>(null)
  const attemptSequence = useRef(0)
  const activeAttempt = useRef(0)
  // Each mounted projection registers one callback; callbacks stay alive
  // across operator refreshes until their own component unmounts.
  const projections = useRef(new Set<(signal: AbortSignal) => Promise<void>>())
  const registerProjection = useCallback(
    (refresh: (signal: AbortSignal) => Promise<void>) => {
      projections.current.add(refresh)
      return () => {
        projections.current.delete(refresh)
      }
    },
    []
  )
  const mutation = useMutation({
    meta: { errorToast: false },
    mutationFn: async ({
      signal,
      attempt,
    }: {
      signal: AbortSignal
      attempt: number
    }) => {
      const filters: QueryFilters[] = [
        { queryKey: channelsQueryKeys.concurrencyFamily() },
        { queryKey: modelKeyRouteQueryKeys.all },
        {
          predicate: ({ queryKey }) =>
            queryKey[0] === 'channels' &&
            queryKey[1] === 'detail' &&
            queryKey[3] === 'multi_key_status',
        },
      ]
      const ensureOwnAttempt = () => {
        signal.throwIfAborted()
        if (
          attempt !== activeAttempt.current ||
          !activeActorMatches(sessionId, user?.id, user?.role, canOperate)
        ) {
          throw new DOMException('Aborted', 'AbortError')
        }
      }
      // Cancel before and after reconciliation: interval polling and newly
      // opened projections can otherwise race the operator's sample.
      ensureOwnAttempt()
      for (const filter of filters) {
        await client.cancelQueries(filter)
      }
      ensureOwnAttempt()
      await refreshChannelConcurrency(signal)
      ensureOwnAttempt()
      for (const filter of filters) {
        await client.cancelQueries(filter)
      }
      ensureOwnAttempt()
      for (const filter of filters) {
        await client.invalidateQueries(
          { ...filter, refetchType: 'active' },
          { throwOnError: true }
        )
        ensureOwnAttempt()
      }
      // Only active projections participate. Closed route cards and inactive
      // status pages remain stale in cache until they are opened again.
      for (const [queryKey, entries] of client.getQueriesData<
        ChannelConcurrencyEntry[]
      >({
        queryKey: channelsQueryKeys.concurrencyFamily(),
        type: 'active',
      })) {
        const expectedIds = queryKey[2]
        if (
          !Array.isArray(expectedIds) ||
          !Array.isArray(entries) ||
          entries.some(
            (entry) =>
              !entry ||
              typeof entry !== 'object' ||
              !Number.isSafeInteger(entry.id)
          )
        ) {
          throw new Error(t('Concurrency readings are unavailable'))
        }
        const readings = new Map(entries.map((entry) => [entry.id, entry]))
        if (
          entries.length !== expectedIds.length ||
          readings.size !== entries.length
        ) {
          throw new Error(t('Concurrency readings are unavailable'))
        }
        for (const id of expectedIds) {
          const entry = readings.get(id)
          if (
            !entry ||
            !Number.isSafeInteger(entry.id) ||
            entry.id !== id ||
            typeof entry.current !== 'number' ||
            !Number.isSafeInteger(entry.current) ||
            entry.current < 0 ||
            (entry.limit !== null &&
              (typeof entry.limit !== 'number' ||
                !Number.isSafeInteger(entry.limit) ||
                entry.limit < 1)) ||
            !['cluster', 'instance'].includes(entry.scope) ||
            !Number.isSafeInteger(entry.sample_time) ||
            entry.sample_time <= 0
          ) {
            throw new Error(t('Concurrency readings are unavailable'))
          }
          const shared = entry.shared
          const keys = entry.keys
          if (shared === undefined && keys === undefined) continue
          if (
            shared === undefined ||
            shared === null ||
            typeof shared !== 'number' ||
            !Number.isSafeInteger(shared) ||
            shared < 0 ||
            shared > entry.current
          ) {
            throw new Error(t('Concurrency readings are unavailable'))
          }
          if (keys === undefined) continue
          if (!Array.isArray(keys)) {
            throw new Error(t('Concurrency readings are unavailable'))
          }
          const keyIds = new Set(keys.map((key) => key?.id))
          if (keyIds.size !== keys.length) {
            throw new Error(t('Concurrency readings are unavailable'))
          }
          for (const key of keys) {
            const invalidKey =
              !key ||
              typeof key !== 'object' ||
              typeof key.id !== 'string' ||
              !/^[1-9]\d*$/.test(key.id) ||
              typeof key.current !== 'number' ||
              !Number.isSafeInteger(key.current) ||
              key.current < 0 ||
              key.current > entry.current ||
              !['key', 'shared', 'unlimited'].includes(key.pool) ||
              (key.pool === 'key' &&
                (typeof key.limit !== 'number' ||
                  !Number.isSafeInteger(key.limit) ||
                  key.limit < 1 ||
                  key.current > key.limit)) ||
              (key.pool === 'unlimited' && key.limit !== null) ||
              (key.pool === 'shared' &&
                (key.limit !== entry.limit || key.current > shared))
            if (invalidKey) {
              throw new Error(t('Concurrency readings are unavailable'))
            }
          }
        }
      }
      for (const [, order] of client.getQueriesData<{
        items: { concurrency_current: number | null }[]
      }>({ queryKey: modelKeyRouteQueryKeys.all, type: 'active' })) {
        if (
          !order ||
          !Array.isArray(order.items) ||
          order.items.some(
            (item) =>
              !Number.isSafeInteger(item.concurrency_current) ||
              (item.concurrency_current ?? -1) < 0
          )
        ) {
          throw new Error(t('Concurrency readings are unavailable'))
        }
      }
      // A dialog can switch page/channel while one status read is pending. Walk
      // registrations again after awaits so the latest mounted projection is
      // read. Failure from an unmounted editor is stale; failure from a still
      // mounted editor remains visible to the operator.
      const refreshed = new Set<(signal: AbortSignal) => Promise<void>>()
      while (true) {
        ensureOwnAttempt()
        const next = [...projections.current].find(
          (refresh) => !refreshed.has(refresh)
        )
        if (!next) break
        refreshed.add(next)
        try {
          await next(signal)
        } catch (error) {
          ensureOwnAttempt()
          if (projections.current.has(next)) throw error
        }
      }
    },
  })
  const reset = mutation.reset
  const mutateAsync = mutation.mutateAsync
  useEffect(() => {
    return () => {
      activeAttempt.current++
      controller.current?.abort()
      controller.current = null
      reset()
    }
  }, [user?.id, user?.role, sessionId, canOperate, reset])

  const refresh = useCallback(async () => {
    if (!canOperate || controller.current) return
    if (!activeActorMatches(sessionId, user?.id, user?.role, canOperate)) return
    const pending = new AbortController()
    const attempt = ++attemptSequence.current
    activeAttempt.current = attempt
    controller.current = pending
    try {
      await mutateAsync({ signal: pending.signal, attempt })
      if (
        attempt === activeAttempt.current &&
        !pending.signal.aborted &&
        activeActorMatches(sessionId, user?.id, user?.role, canOperate)
      ) {
        toast.success(t('Concurrency refreshed'))
      }
    } catch (error: unknown) {
      if (
        attempt === activeAttempt.current &&
        !pending.signal.aborted &&
        activeActorMatches(sessionId, user?.id, user?.role, canOperate)
      ) {
        handleServerError(error, t('Failed to refresh concurrency'))
      }
    } finally {
      if (controller.current === pending) controller.current = null
    }
  }, [canOperate, mutateAsync, sessionId, t, user?.id, user?.role])

  return useMemo(
    () => ({
      refresh,
      registerProjection,
      isRefreshing: mutation.isPending,
      canOperate,
    }),
    [canOperate, mutation.isPending, refresh, registerProjection]
  )
}

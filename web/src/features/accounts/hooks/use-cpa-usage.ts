import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useMemo } from 'react'

import { AuthOperationError } from '@/lib/secure-verification'

import { getCpaUsage } from '../cpa-api'
import { useAccounts } from './use-accounts'
import type { CpaRequestScope } from './use-cpa-source'

export function cpaUsageQueryKey(
  queryKey: readonly unknown[],
  revision: string,
  authIndex: string
) {
  return [...queryKey, revision, 'usage', authIndex] as const
}

export async function fetchCpaUsage(
  props: {
    scope: CpaRequestScope
    authIndex: string
    getGate: () => { code: string } | null
    onFailure: (error: unknown) => unknown
  },
  signal?: AbortSignal
) {
  const owner = props.scope.begin(signal)
  try {
    if (!owner.isCurrent()) {
      throw new AuthOperationError('Request cancelled', 'AUTH_CANCELLED')
    }
    const gate = props.getGate()
    if (gate) throw new AuthOperationError('Please try again later.', gate.code)
    const result = await getCpaUsage(props.authIndex, owner.signal)
    if (!owner.isCurrent()) {
      throw new AuthOperationError('Request cancelled', 'AUTH_CANCELLED')
    }
    if (result.auth_index !== props.authIndex) {
      throw new AuthOperationError('Invalid response')
    }
    return result
  } catch (error) {
    if (owner.isCurrent()) props.onFailure(error)
    throw error
  } finally {
    owner.finish()
  }
}

export function useCpaUsage(props: {
  queryKey: readonly unknown[]
  revision: string
  authIndex: string
  scope: CpaRequestScope
  onFailure: (error: unknown) => unknown
}) {
  const accounts = useAccounts()
  const queryClient = useQueryClient()
  const queryKey = useMemo(
    () => cpaUsageQueryKey(props.queryKey, props.revision, props.authIndex),
    [props.authIndex, props.queryKey, props.revision]
  )
  const fetch = useCallback(
    (signal?: AbortSignal) =>
      fetchCpaUsage(
        {
          scope: props.scope,
          authIndex: props.authIndex,
          getGate: accounts.getCpaGate,
          onFailure: props.onFailure,
        },
        signal
      ),
    [accounts.getCpaGate, props.authIndex, props.onFailure, props.scope]
  )
  useEffect(
    () => () => {
      void queryClient.cancelQueries({ queryKey })
    },
    [queryClient, queryKey]
  )
  return useQuery({
    queryKey,
    queryFn: ({ signal }) => fetch(signal),
    enabled: false,
    retry: false,
    staleTime: 5 * 60 * 1000,
    refetchOnMount: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    meta: { errorToast: false },
  })
}

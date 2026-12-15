import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useMemo, useRef } from 'react'

import { AuthOperationError } from '@/lib/secure-verification'

import { getCpaCredentials, getCpaSettings } from '../cpa-api'
import type { CpaCredentialsResult, CpaSettings } from '../cpa-types'
import { useAccounts, type CpaGate } from '../components/accounts-provider'
import { useAccountRequestScope } from './use-account-request-scope'

interface CpaImportGuard {
  gate: CpaGate | null
  reloadSettings: boolean
}

const initialImportGuard: CpaImportGuard = { gate: null, reloadSettings: false }

// Query cancellation and source/revision disposal abort the exact request. A
// transport which still resolves late cannot publish to another owner.
export function useCpaRequestScope(revision: string) {
  const scope = useAccountRequestScope()
  const revisionRef = useRef(revision)
  revisionRef.current = revision
  const lifetime = useMemo(() => ({ active: true, aborts: new Set<() => void>() }), [revision])
  useEffect(() => {
    lifetime.active = true
    return () => {
      lifetime.active = false
      lifetime.aborts.forEach((abort) => abort())
      lifetime.aborts.clear()
    }
  }, [lifetime])
  const begin = useCallback((signal?: AbortSignal) => {
    const owner = scope.begin()
    const abort = () => owner.abort()
    lifetime.aborts.add(abort)
    if (signal?.aborted || !lifetime.active) abort()
    signal?.addEventListener('abort', abort, { once: true })
    return {
      signal: owner.signal,
      abort,
      finish: () => { signal?.removeEventListener('abort', abort); lifetime.aborts.delete(abort); owner.finish() },
      isCurrent: () => lifetime.active && owner.isCurrent() && revisionRef.current === revision,
    }
  }, [lifetime, revision, scope.begin])
  return { begin, queryKey: scope.queryKey }
}

export type CpaRequestScope = ReturnType<typeof useCpaRequestScope>

export function useCpaSource() {
  const viewer = useCpaRequestScope('settings')
  const queryClient = useQueryClient()
  const accounts = useAccounts()
  const viewerID = viewer.queryKey[1]
  const viewerRole = viewer.queryKey[2]
  const sessionID = viewer.queryKey[3]
  const queryKey = useMemo(() => ['cpa', viewerID, viewerRole, sessionID] as const, [viewerID, viewerRole, sessionID])
  const settingsKey = useMemo(() => [...queryKey, 'settings'] as const, [queryKey])
  const importGuardKey = useMemo(() => [...queryKey, 'import-guard'] as const, [queryKey])
  // Only non-secret control state survives a CPA subtree or Accounts remount.
  // Its exact viewer/session key never authorizes a request; the server's
  // durable gate and security proof remain authoritative.
  const importGuard = useQuery({
    queryKey: importGuardKey,
    queryFn: () => initialImportGuard,
    initialData: initialImportGuard,
    enabled: false,
    staleTime: Infinity,
    gcTime: Infinity,
  })
  const setImportReloadRequired = useCallback((reloadSettings: boolean) => {
    queryClient.setQueryData<CpaImportGuard>(importGuardKey, (current) => ({
      ...(current ?? initialImportGuard), reloadSettings,
    }))
  }, [importGuardKey, queryClient])
  const settings = useQuery({
    queryKey: settingsKey,
    queryFn: async ({ signal }) => {
      const owner = viewer.begin(signal)
      try {
        const result = await getCpaSettings(owner.signal)
        if (!owner.isCurrent()) throw new AuthOperationError('Request cancelled', 'AUTH_CANCELLED')
        return result
      } finally { owner.finish() }
    },
    enabled: viewerRole === 100,
    retry: false,
    staleTime: Infinity,
    refetchOnMount: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    meta: { errorToast: false },
  })
  const revision = settings.data?.revision ?? ''
  const scope = useCpaRequestScope(revision)
  const listKey = useMemo(() => [...queryKey, revision, 'credentials'] as const, [queryKey, revision])
  const gate = importGuard.data.gate ?? accounts.cpaGate
  const stopped = gate !== null || Boolean(settings.data?.auth_failed_at)
  const setGate = useCallback((value: CpaGate | null) => {
    queryClient.setQueryData<CpaImportGuard>(importGuardKey, (current) => ({
      ...(current ?? initialImportGuard), gate: value,
    }))
    accounts.setCpaGate(value)
  }, [accounts.setCpaGate, importGuardKey, queryClient])
  const getGate = useCallback(() => queryClient.getQueryData<CpaImportGuard>(importGuardKey)?.gate ?? accounts.getCpaGate(), [accounts.getCpaGate, importGuardKey, queryClient])

  useEffect(() => {
    if (settings.data?.auth_failed_at && !getGate()) setGate({ code: 'CPA_AUTH_FAILED', revision })
  }, [getGate, revision, setGate, settings.data?.auth_failed_at])

  const captureFailure = useCallback((error: unknown) => {
    const failure = AuthOperationError.from(error)
    if (failure.code === 'CPA_AUTH_FAILED' || failure.code === 'CPA_OUTCOME_UNKNOWN') {
      setGate({ code: failure.code, revision })
    }
    return failure
  }, [revision, setGate])

  const list = useQuery({
    queryKey: listKey,
    queryFn: async ({ signal }) => {
      const owner = scope.begin(signal)
      try {
        const closed = getGate()
        if (closed) throw new AuthOperationError('Please try again later.', closed.code)
        const result = await getCpaCredentials(owner.signal)
        if (!owner.isCurrent()) throw new AuthOperationError('Request cancelled', 'AUTH_CANCELLED')
        return result
      } catch (error) {
        if (owner.isCurrent()) captureFailure(error)
        throw error
      } finally { owner.finish() }
    },
    enabled: viewerRole === 100 && Boolean(settings.data?.key_configured && settings.data.base_url) && !stopped,
    retry: false,
    staleTime: Infinity,
    refetchOnMount: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    meta: { errorToast: false },
  })

  const reloadImportSettings = async () => {
    const owner = viewer.begin()
    try {
      const result = await settings.refetch()
      if (!owner.isCurrent() || result.isError) return false
      setImportReloadRequired(false)
      if (result.data?.revision === revision) await list.refetch()
      return owner.isCurrent()
    } finally { owner.finish() }
  }

  const updateSettings = useCallback((saved: CpaSettings, input: { management_key?: string; clear_key?: boolean }) => {
    const changed = saved.revision !== revision
    if (changed) queryClient.removeQueries({ queryKey: [...queryKey, revision] })
    const priorGate = getGate()
    // A URL-only edit also changes revision. For an unknown send, a new key is
    // proven by a changed revision on the same canonical URL, not by nonempty
    // draft text (which can be byte-identical to the saved key).
    const changedKey = Boolean(input.management_key) && changed && saved.base_url === settings.data?.base_url
    const recovered = input.clear_key || changedKey || priorGate?.code === 'CPA_AUTH_FAILED' && saved.auth_failed_at === 0
    if (recovered && saved.auth_failed_at === 0) setGate(null)
    queryClient.setQueryData(settingsKey, saved)
  }, [getGate, queryClient, queryKey, revision, setGate, settings.data?.base_url, settingsKey])

  const applyProbe = useCallback(async (result: CpaCredentialsResult, owner: { isCurrent: () => boolean }) => {
    await queryClient.cancelQueries({ queryKey: [...queryKey, revision, 'usage'] })
    if (!owner.isCurrent()) return
    await queryClient.resetQueries({ queryKey: [...queryKey, revision, 'usage'] })
    if (!owner.isCurrent()) return
    queryClient.setQueryData<CpaSettings>(settingsKey, (current) => current ? { ...current, auth_failed_at: 0 } : current)
    setGate(null)
    queryClient.setQueryData(listKey, result)
  }, [listKey, queryClient, queryKey, revision, setGate, settingsKey])

  return { scope, queryKey, listKey, settingsKey, settings, list, revision, stopped, gate, getGate, captureFailure, updateSettings, applyProbe,
    importReloadRequired: importGuard.data.reloadSettings, setImportReloadRequired, reloadImportSettings,
  }
}

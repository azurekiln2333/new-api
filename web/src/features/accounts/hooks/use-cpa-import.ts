import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useRef, useState } from 'react'

import { AuthOperationError } from '@/lib/secure-verification'
import { getServerErrorMessageKey, isServerErrorCancelled } from '@/lib/server-error-message'

import { importCpaCredentials, isCpaImportSelectionValid, normalizeCpaImportAuthIndexes } from '../cpa-api'
import type { CpaCredential, CpaCredentialImportInput, CpaCredentialImportResult } from '../cpa-types'
import { useAccounts } from '../components/accounts-provider'
import type { CpaRequestScope } from './use-cpa-source'

export type CpaImportState =
  | { phase: 'idle' | 'authorizing' | 'importing' }
  | { phase: 'result'; result: CpaCredentialImportResult }
  | { phase: 'error'; message: string; reloadSettings: boolean }

interface CpaImportRequest {
  id: number
  owner: ReturnType<CpaRequestScope['begin']>
  input: CpaCredentialImportInput
  queryKey: readonly unknown[]
}

export function useCpaImport(props: {
  revision: string
  scope: CpaRequestScope
  stopped: boolean
  requiresSettingsReload: boolean
  onFailure: (error: unknown) => unknown
  onSettingsChanged: () => void
}) {
  const accounts = useAccounts()
  const client = useQueryClient()
  const requestRef = useRef<CpaImportRequest | null>(null)
  const nextAttempt = useRef(0)
  const [state, setState] = useState<CpaImportState>({ phase: 'idle' })
  const close = useCallback(() => {
    const request = requestRef.current
    requestRef.current = null
    request?.owner.abort()
    setState((current) => current.phase === 'idle' ? current : { phase: 'idle' })
  }, [])
  useEffect(() => () => {
    const request = requestRef.current
    requestRef.current = null
    request?.owner.abort()
  }, [props.scope.begin])

  const mutation = useMutation({
    // The attempt is ref-owned: proofs never become React Query variables,
    // results or errors, and a cancelled late promise cannot own a new attempt.
    mutationFn: async (attempt: number) => {
      const request = requestRef.current
      if (!request || request.id !== attempt) return
      const owner = request.owner
      try {
        if (!owner.isCurrent()) return
        if (accounts.getCpaGate()) { setState({ phase: 'idle' }); return }
        const proof = await accounts.authorizeOperation({
          scope: 'cpa.credentials.import',
          context: request.input,
        }, undefined, owner.signal)
        if (!owner.isCurrent() || requestRef.current !== request) return
        if (!proof) {
          setState({ phase: 'idle' })
          return
        }
        if (accounts.getCpaGate()) {
          setState({ phase: 'idle' })
          return
        }
        setState({ phase: 'importing' })
        const result = await importCpaCredentials(request.input, proof, owner.signal)
        if (!owner.isCurrent() || requestRef.current !== request) return
        void client.invalidateQueries({ queryKey: request.queryKey })
        setState({ phase: 'result', result })
      } catch (error) {
        if (!owner.isCurrent() || requestRef.current !== request || isServerErrorCancelled(error)) return
        const failure = AuthOperationError.from(error)
        props.onFailure(failure)
        const reloadSettings = failure.code === 'CPA_SETTINGS_CHANGED' || failure.code === 'CPA_SETTINGS_INVALID'
        if (reloadSettings) {
          props.onSettingsChanged()
        }
        setState({
          phase: 'error',
          message: getServerErrorMessageKey(failure) ?? (failure.code?.startsWith('CPA_') ? failure.message : 'Failed to import CPA credentials'),
          reloadSettings,
        })
      } finally {
        owner.finish()
        if (requestRef.current === request) requestRef.current = null
      }
    },
    retry: false,
    meta: { errorToast: false },
  })

  const start = (credentials: CpaCredential[]) => {
    const authIndexes = credentials.map((credential) => credential.auth_index)
    if (requestRef.current || props.requiresSettingsReload || props.stopped || accounts.verificationActive || accounts.getCpaGate() || !props.revision ||
      !isCpaImportSelectionValid(authIndexes)) return
    const owner = props.scope.begin()
    if (!owner.isCurrent()) { owner.abort(); owner.finish(); return }
    // Snapshot once before requesting a proof; normalization matches Go's
    // byte-ordered string set and the POST sends this very same input object.
    const request: CpaImportRequest = {
      id: ++nextAttempt.current,
      owner,
      input: { revision: props.revision, auth_indexes: normalizeCpaImportAuthIndexes(authIndexes) },
      queryKey: props.scope.queryKey,
    }
    requestRef.current = request
    owner.signal.addEventListener('abort', () => { if (requestRef.current === request) close() }, { once: true })
    setState({ phase: 'authorizing' })
    mutation.mutate(request.id)
  }

  return {
    state,
    start,
    close,
    pending: state.phase === 'authorizing' || state.phase === 'importing',
  }
}

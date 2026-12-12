import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react'

import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import type {
  RequestVerificationOptions,
  VerificationOperation,
} from '@/features/auth/secure-verification/types'
import { useAuthStore } from '@/stores/auth-store'

import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import {
  AccountsContext,
  type AccountContext,
  type AccountSource,
  type CpaGate,
} from '../hooks/use-accounts'

export function AccountsProvider(props: {
  children: ReactNode
  source?: AccountSource
}) {
  const verification = useSecureVerification()
  const scope = useAccountRequestScope()
  const beginRequest = scope.begin
  const source = props.source ?? 'native'
  const sourceRef = useRef(source)
  sourceRef.current = source
  const previousSource = useRef(source)
  const [cpaGate, updateCpaGate] = useState<CpaGate | null>(null)
  const gateRef = useRef<CpaGate | null>(null)
  const requestVerification = verification.requestVerification
  const cancelVerification = verification.cancel

  useEffect(() => {
    if (previousSource.current !== source) cancelVerification()
    previousSource.current = source
  }, [cancelVerification, source])

  const setCpaGate = useCallback((gate: CpaGate | null) => {
    gateRef.current = gate
    updateCpaGate(gate)
  }, [])
  const getCpaGate = useCallback(() => gateRef.current, [])

  const authorizeOperation = useCallback(
    async (
      operation: VerificationOperation,
      options?: Pick<RequestVerificationOptions, 'title' | 'description'>,
      signal?: AbortSignal
    ) => {
      if (useAuthStore.getState().auth.user?.role !== 100 || signal?.aborted) {
        return null
      }
      const requestedSource = sourceRef.current
      const owner = beginRequest()
      const cancel = () => {
        owner.abort()
        cancelVerification()
      }
      owner.signal.addEventListener('abort', cancel, { once: true })
      signal?.addEventListener('abort', cancel, { once: true })
      try {
        const proof = await requestVerification({ ...operation, ...options })
        if (
          !owner.isCurrent() ||
          signal?.aborted ||
          sourceRef.current !== requestedSource
        ) {
          return null
        }
        return proof?.proof_token ?? null
      } finally {
        owner.signal.removeEventListener('abort', cancel)
        signal?.removeEventListener('abort', cancel)
        owner.finish()
      }
    },
    [cancelVerification, requestVerification, beginRequest]
  )

  const value = useMemo<AccountContext>(
    () => ({
      verificationActive: verification.isActive,
      authorize: (action, ids) =>
        authorizeOperation({
          scope: 'admin.account.manage',
          context: { action, ids: [...ids] },
        }),
      authorizeOperation,
      cancelVerification,
      cpaGate,
      getCpaGate,
      setCpaGate,
    }),
    [
      authorizeOperation,
      cancelVerification,
      cpaGate,
      getCpaGate,
      setCpaGate,
      verification.isActive,
    ]
  )

  return (
    <AccountsContext value={value}>
      {props.children}
      <SecureVerificationDialog {...verification.dialogProps} />
    </AccountsContext>
  )
}

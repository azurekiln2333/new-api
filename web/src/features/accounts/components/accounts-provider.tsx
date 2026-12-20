import { useCallback, useMemo, type ReactNode } from 'react'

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
import { AccountsContext, type AccountContext } from '../hooks/use-accounts'

export function AccountsProvider(props: { children: ReactNode }) {
  const verification = useSecureVerification()
  const scope = useAccountRequestScope()
  const beginRequest = scope.begin
  const requestVerification = verification.requestVerification
  const cancelVerification = verification.cancel

  const authorizeOperation = useCallback(
    async (
      operation: VerificationOperation,
      options?: Pick<RequestVerificationOptions, 'title' | 'description'>,
      signal?: AbortSignal
    ) => {
      const actor = useAuthStore.getState().auth.user
      if (!actor || signal?.aborted) return null
      if (actor.role !== 100) return null
      const owner = beginRequest()
      const cancel = () => {
        owner.abort()
        cancelVerification()
      }
      owner.signal.addEventListener('abort', cancel, { once: true })
      signal?.addEventListener('abort', cancel, { once: true })
      try {
        const proof = await requestVerification({ ...operation, ...options })
        if (!owner.isCurrent() || signal?.aborted) {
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
    }),
    [authorizeOperation, cancelVerification, verification.isActive]
  )

  return (
    <AccountsContext value={value}>
      {props.children}
      <SecureVerificationDialog {...verification.dialogProps} />
    </AccountsContext>
  )
}

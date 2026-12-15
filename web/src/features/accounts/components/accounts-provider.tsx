import { createContext, useContext, useMemo, type ReactNode } from 'react'

import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthStore } from '@/stores/auth-store'

import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import type { AccountAction } from '../types'

type AccountContext = {
  authorize: (action: AccountAction, ids: number[]) => Promise<string | null>
  verificationActive: boolean
}

const AccountsContext = createContext<AccountContext | null>(null)

export function AccountsProvider(props: { children: ReactNode }) {
  const verification = useSecureVerification()
  const scope = useAccountRequestScope()
  const requestVerification = verification.requestVerification
  const value = useMemo<AccountContext>(() => ({
    verificationActive: verification.isActive,
    authorize: async (action, ids) => {
      const original = useAuthStore.getState().auth
      if (original.user?.role !== 100) return null
      const owner = scope.begin()
      try {
        const proof = await requestVerification({
          scope: 'admin.account.manage', context: { action, ids: [...ids] },
        })
        return owner.isCurrent() ? proof?.proof_token ?? null : null
      } finally { owner.finish() }
    },
  }), [requestVerification, verification.isActive, scope.begin])

  return (
    <AccountsContext value={value}>
      {props.children}
      <SecureVerificationDialog {...verification.dialogProps} />
    </AccountsContext>
  )
}

export function useAccounts(): AccountContext {
  const context = useContext(AccountsContext)
  if (!context) throw new Error('AccountsProvider is required')
  return context
}

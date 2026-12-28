import { createContext, useContext } from 'react'

import type {
  RequestVerificationOptions,
  VerificationOperation,
} from '@/features/auth/secure-verification/types'

export type AccountContext = {
  authorizeOperation: (
    operation: VerificationOperation,
    options?: Pick<RequestVerificationOptions, 'title' | 'description'>,
    signal?: AbortSignal
  ) => Promise<string | null>
  cancelVerification: () => void
  verificationActive: boolean
}

export const AccountsContext = createContext<AccountContext | null>(null)

export function useAccounts(): AccountContext {
  const context = useContext(AccountsContext)
  if (!context) throw new Error('AccountsProvider is required')
  return context
}

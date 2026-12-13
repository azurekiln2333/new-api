import { createContext, useContext } from 'react'

import type {
  RequestVerificationOptions,
  VerificationOperation,
} from '@/features/auth/secure-verification/types'

import type { AccountAction } from '../types'

export type AccountContext = {
  authorize: (action: AccountAction, ids: number[]) => Promise<string | null>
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

import { createContext, useContext } from 'react'

import type {
  RequestVerificationOptions,
  VerificationOperation,
} from '@/features/auth/secure-verification/types'

import type { AccountAction } from '../types'

export type AccountSource = 'native' | 'cpa'
export type CpaGateCode = 'CPA_AUTH_FAILED' | 'CPA_OUTCOME_UNKNOWN'
export interface CpaGate {
  code: CpaGateCode
  revision: string
}

export type AccountContext = {
  authorize: (action: AccountAction, ids: number[]) => Promise<string | null>
  authorizeOperation: (
    operation: VerificationOperation,
    options?: Pick<RequestVerificationOptions, 'title' | 'description'>,
    signal?: AbortSignal
  ) => Promise<string | null>
  cancelVerification: () => void
  verificationActive: boolean
  cpaGate: CpaGate | null
  getCpaGate: () => CpaGate | null
  setCpaGate: (gate: CpaGate | null) => void
}

export const AccountsContext = createContext<AccountContext | null>(null)

export function useAccounts(): AccountContext {
  const context = useContext(AccountsContext)
  if (!context) throw new Error('AccountsProvider is required')
  return context
}

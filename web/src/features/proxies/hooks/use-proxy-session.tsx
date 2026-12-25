import { createContext, useContext } from 'react'

import type { ProxyAction } from '../types'

export type ProxyRequest = { signal: AbortSignal; finish: () => void }
export type ProxySession = {
  queryKey: readonly ['managed-proxies', string]
  beginRequest: (externalSignal?: AbortSignal) => ProxyRequest
  isCurrent: () => boolean
  /** Starts a guarded change. Only credential export asks for verification. */
  authorize: (
    action: ProxyAction,
    ids: number[],
    externalSignal?: AbortSignal
  ) => Promise<{ proof?: string; request: ProxyRequest } | null>
  cancelVerification: () => void
}
export const ProxySessionContext = createContext<ProxySession | null>(null)

export function useProxySession(): ProxySession {
  const value = useContext(ProxySessionContext)
  if (!value) throw new Error('Proxy management requires a browser session')
  return value
}

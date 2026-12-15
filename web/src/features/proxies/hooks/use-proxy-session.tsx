import { createContext, useCallback, useContext, useEffect, useMemo, useRef, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'

import { SecureVerificationDialog } from '@/features/auth/secure-verification/components/secure-verification-dialog'
import { useSecureVerification } from '@/features/auth/secure-verification/hooks/use-secure-verification'
import { useAuthStore } from '@/stores/auth-store'

import type { ProxyAction } from '../types'

type ProxyRequest = { signal: AbortSignal; finish: () => void }
type ProxySession = {
  queryKey: readonly ['managed-proxies', string]
  beginRequest: (externalSignal?: AbortSignal) => ProxyRequest
  isCurrent: () => boolean
  authorize: (action: ProxyAction, ids: number[], externalSignal?: AbortSignal) => Promise<{ proof: string; request: ProxyRequest } | null>
  cancelVerification: () => void
}
const ProxySessionContext = createContext<ProxySession | null>(null)

export function ProxySessionProvider(props: { identity: string; children: ReactNode }) {
  const client = useQueryClient()
  const verification = useSecureVerification()
  const live = useRef(true)
  const controllers = useRef(new Set<AbortController>())
  useEffect(() => {
    live.current = true
    return () => {
      live.current = false
      for (const controller of controllers.current) controller.abort()
      controllers.current.clear()
      verification.cancel()
      void client.cancelQueries({ queryKey: ['managed-proxies', props.identity] })
      client.removeQueries({ queryKey: ['managed-proxies', props.identity] })
    }
  }, [client, props.identity, verification.cancel])
  const isCurrent = useCallback(() => {
    const auth = useAuthStore.getState().auth
    return live.current && auth.user?.role === 100 && props.identity === `${auth.user?.id}:${auth.user?.role}:${auth.session?.sid}`
  }, [props.identity])
  const beginRequest = useCallback((externalSignal?: AbortSignal): ProxyRequest => {
    const controller = new AbortController()
    controllers.current.add(controller)
    const abort = () => controller.abort(externalSignal?.reason)
    if (externalSignal?.aborted) abort()
    else externalSignal?.addEventListener('abort', abort, { once: true })
    return {
      signal: controller.signal,
      finish: () => {
        controllers.current.delete(controller)
        externalSignal?.removeEventListener('abort', abort)
      },
    }
  }, [])
  const authorize = useCallback(async (action: ProxyAction, ids: number[], externalSignal?: AbortSignal) => {
    if (!isCurrent()) return null
    const request = beginRequest(externalSignal)
    const cancelVerification = () => verification.cancel()
    request.signal.addEventListener('abort', cancelVerification, { once: true })
    try {
      const proof = await verification.requestVerification({ scope: 'proxy.manage', context: { action, ids: [...new Set(ids)].sort((a, b) => a - b) } })
      if (!proof || request.signal.aborted || !isCurrent()) {
        request.signal.removeEventListener('abort', cancelVerification)
        request.finish()
        return null
      }
      request.signal.removeEventListener('abort', cancelVerification)
      return { proof: proof.proof_token, request }
    } catch (error) {
      request.finish()
      throw error
    }
  }, [beginRequest, isCurrent, verification.cancel, verification.requestVerification])
  const cancelVerification = useCallback(() => verification.cancel(), [verification.cancel])
  const value = useMemo<ProxySession>(() => ({ queryKey: ['managed-proxies', props.identity], beginRequest, isCurrent, authorize, cancelVerification }), [authorize, beginRequest, cancelVerification, isCurrent, props.identity])
  return <ProxySessionContext.Provider value={value}>{props.children}<SecureVerificationDialog {...verification.dialogProps} /></ProxySessionContext.Provider>
}

export function useProxySession(): ProxySession {
  const value = useContext(ProxySessionContext)
  if (!value) throw new Error('Proxy management requires a browser session')
  return value
}

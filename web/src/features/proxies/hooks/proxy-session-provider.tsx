import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useMemo, useRef, type ReactNode } from 'react'

import { SecureVerificationDialog } from '@/features/auth/secure-verification/components/secure-verification-dialog'
import { useSecureVerification } from '@/features/auth/secure-verification/hooks/use-secure-verification'
import { useAuthStore } from '@/stores/auth-store'

import type { ProxyAction } from '../types'
import {
  ProxySessionContext,
  type ProxyRequest,
  type ProxySession,
} from './use-proxy-session'

/** The only proxy action that reveals clear credentials. */
const DISCLOSURE_ACTION: ProxyAction = 'export'

export function ProxySessionProvider(props: {
  identity: string
  children: ReactNode
}) {
  const client = useQueryClient()
  const { cancel, requestVerification, dialogProps } = useSecureVerification()
  const live = useRef(true)
  const controllers = useRef(new Set<AbortController>())
  useEffect(() => {
    const pending = controllers.current
    live.current = true
    return () => {
      live.current = false
      for (const controller of pending) controller.abort()
      pending.clear()
      cancel()
      void client.cancelQueries({
        queryKey: ['managed-proxies', props.identity],
      })
      client.removeQueries({ queryKey: ['managed-proxies', props.identity] })
    }
  }, [client, props.identity, cancel])
  const isCurrent = useCallback(() => {
    const auth = useAuthStore.getState().auth
    return (
      live.current &&
      auth.user?.role === 100 &&
      props.identity ===
        `${auth.user?.id}:${auth.user?.role}:${auth.session?.sid}`
    )
  }, [props.identity])
  const beginRequest = useCallback(
    (externalSignal?: AbortSignal): ProxyRequest => {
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
    },
    []
  )
  const authorize = useCallback(
    async (
      action: ProxyAction,
      ids: number[],
      externalSignal?: AbortSignal
    ) => {
      if (!isCurrent()) return null
      const request = beginRequest(externalSignal)
      if (action !== DISCLOSURE_ACTION) return { request }
      const cancelVerification = () => cancel()
      request.signal.addEventListener('abort', cancelVerification, {
        once: true,
      })
      try {
        const proof = await requestVerification({
          scope: 'proxy.manage',
          context: { action, ids: [...new Set(ids)].sort((a, b) => a - b) },
        })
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
    },
    [beginRequest, isCurrent, cancel, requestVerification]
  )
  const cancelVerification = useCallback(() => cancel(), [cancel])
  const value = useMemo<ProxySession>(
    () => ({
      queryKey: ['managed-proxies', props.identity],
      beginRequest,
      isCurrent,
      authorize,
      cancelVerification,
    }),
    [authorize, beginRequest, cancelVerification, isCurrent, props.identity]
  )
  return (
    <ProxySessionContext.Provider value={value}>
      {props.children}
      <SecureVerificationDialog {...dialogProps} />
    </ProxySessionContext.Provider>
  )
}

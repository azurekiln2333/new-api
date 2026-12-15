import { useQueryClient } from '@tanstack/react-query'
import axios from 'axios'
import { useEffect, useRef, useState } from 'react'

import { AuthOperationError } from '@/lib/secure-verification'

import {
  completeAccountOAuth,
  pollAccountOAuth,
  startAccountOAuth,
} from '../oauth-api'
import type {
  AccountOAuthCompletion,
  AccountOAuthFlow,
  AccountOAuthStart,
} from '../oauth-types'
import { useAccountRequestScope } from './use-account-request-scope'

type Owner = ReturnType<ReturnType<typeof useAccountRequestScope>['begin']>
type FlowView = {
  flow: AccountOAuthFlow | null
  busy: boolean
  error: 'failed' | 'expired' | 'invalid' | 'unknown' | null
}
const initialView: FlowView = { flow: null, busy: false, error: null }

export function useAccountOAuth(
  input: AccountOAuthStart,
  onCreated: () => void
) {
  const client = useQueryClient()
  const scope = useAccountRequestScope()
  const [view, setView] = useState<FlowView>(initialView)
  const draft = JSON.stringify([
    input.provider,
    input.method,
    input.name,
    input.notes,
  ])
  const draftRef = useRef(draft)
  draftRef.current = draft
  const active = useRef<{
    owner: Owner
    draft: string
    timer?: ReturnType<typeof setTimeout>
    expiryTimer?: ReturnType<typeof setTimeout>
    busy: boolean
    uncertain: boolean
    flow: AccountOAuthFlow | null
  } | null>(null)
  const onCreatedRef = useRef(onCreated)
  onCreatedRef.current = onCreated

  useEffect(() => {
    setView(initialView)
    return () => {
      const attempt = active.current
      active.current = null
      if (attempt?.timer) clearTimeout(attempt.timer)
      if (attempt?.expiryTimer) clearTimeout(attempt.expiryTimer)
      attempt?.owner.abort()
    }
  }, [scope.begin, input.provider, input.method, input.name, input.notes])

  function stop(error: FlowView['error']) {
    const attempt = active.current
    active.current = null
    if (attempt?.timer) clearTimeout(attempt.timer)
    if (attempt?.expiryTimer) clearTimeout(attempt.expiryTimer)
    attempt?.owner.abort()
    setView({ flow: null, busy: false, error })
  }

  function receive(
    flow: AccountOAuthFlow,
    attempt: NonNullable<typeof active.current>
  ) {
    if (
      active.current !== attempt ||
      draftRef.current !== attempt.draft ||
      !attempt.owner.isCurrent()
    ) {
      return
    }
    if (flow.expires_at * 1000 <= Date.now() || flow.status === 'expired') {
      stop('expired')
      return
    }
    if (flow.status === 'failed') {
      stop('failed')
      return
    }
    if (flow.status === 'succeeded') {
      active.current = null
      if (attempt.expiryTimer) clearTimeout(attempt.expiryTimer)
      attempt.owner.finish()
      setView({ flow: null, busy: false, error: null })
      void client.invalidateQueries({ queryKey: scope.queryKey })
      onCreatedRef.current()
      return
    }
    attempt.flow = flow
    attempt.busy = false
    setView({ flow, busy: false, error: attempt.uncertain ? 'unknown' : null })
    const remaining = flow.expires_at * 1000 - Date.now()
    if (!attempt.expiryTimer) {
      attempt.expiryTimer = setTimeout(() => {
        if (active.current === attempt && attempt.owner.isCurrent()) {
          stop('expired')
        }
      }, remaining)
    }
    attempt.timer = setTimeout(
      () => {
        if (active.current !== attempt || !attempt.owner.isCurrent()) return
        if (flow.expires_at * 1000 <= Date.now()) {
          stop('expired')
          return
        }
        attempt.busy = true
        setView((current) => ({ ...current, busy: true }))
        void pollAccountOAuth(flow, attempt.owner.signal)
          .then((next) => {
            receive(next, attempt)
          })
          .catch((error: unknown) => {
            if (active.current === attempt && attempt.owner.isCurrent()) {
              if (handleTerminalError(error)) return
              attempt.busy = false
              setView({ flow: attempt.flow, busy: false, error: 'unknown' })
            }
          })
      },
      Math.min(remaining, Math.max(1000, flow.poll_after_ms))
    )
  }

  async function start() {
    if (active.current) return
    if (
      [...(input.name ?? '')].length > 100 ||
      new TextEncoder().encode(input.notes ?? '').length > 12000 ||
      (input.name ?? '').includes('\0') ||
      (input.notes ?? '').includes('\0')
    ) {
      setView({ flow: null, busy: false, error: 'invalid' })
      return
    }
    const owner = scope.begin()
    const attempt = {
      owner,
      draft,
      busy: true,
      uncertain: false,
      flow: null as AccountOAuthFlow | null,
      timer: undefined as ReturnType<typeof setTimeout> | undefined,
      expiryTimer: undefined as ReturnType<typeof setTimeout> | undefined,
    }
    active.current = attempt
    owner.signal.addEventListener(
      'abort',
      () => {
        if (active.current !== attempt) return
        active.current = null
        if (attempt.timer) clearTimeout(attempt.timer)
        if (attempt.expiryTimer) clearTimeout(attempt.expiryTimer)
        setView(initialView)
      },
      { once: true }
    )
    setView({ flow: null, busy: true, error: null })
    try {
      if (!owner.isCurrent()) {
        stop(null)
        return
      }
      receive(await startAccountOAuth(input, owner.signal), attempt)
    } catch (error) {
      if (
        active.current === attempt &&
        owner.isCurrent() &&
        !handleTerminalError(error)
      ) {
        stop('failed')
      }
    }
  }

  async function complete(completion: AccountOAuthCompletion) {
    const attempt = active.current
    if (
      !attempt?.flow ||
      attempt.busy ||
      attempt.uncertain ||
      !attempt.owner.isCurrent()
    )
      return
    if (attempt.timer) clearTimeout(attempt.timer)
    attempt.busy = true
    attempt.uncertain = true
    setView((current) => ({ ...current, busy: true }))
    try {
      receive(
        await completeAccountOAuth(
          attempt.flow,
          completion,
          attempt.owner.signal
        ),
        attempt
      )
    } catch (error) {
      // Completing a one-use code is never automatically retried.
      if (active.current === attempt && attempt.owner.isCurrent()) {
        if (handleTerminalError(error)) return
        if (
          error instanceof AuthOperationError &&
          error.code === 'ACCOUNT_OAUTH_INVALID' &&
          axios.isAxiosError(error.cause) &&
          error.cause.response?.status === 400
        ) {
          attempt.busy = false
          attempt.uncertain = false
          setView({ flow: attempt.flow, busy: false, error: 'invalid' })
          return
        }
        attempt.busy = false
        await checkStatus()
      }
    }
  }

  async function checkStatus() {
    const attempt = active.current
    if (!attempt?.flow || attempt.busy || !attempt.owner.isCurrent()) return
    if (attempt.timer) clearTimeout(attempt.timer)
    attempt.busy = true
    setView({ flow: attempt.flow, busy: true, error: 'unknown' })
    try {
      receive(
        await pollAccountOAuth(attempt.flow, attempt.owner.signal),
        attempt
      )
    } catch (error) {
      if (active.current === attempt && attempt.owner.isCurrent()) {
        if (handleTerminalError(error)) return
        attempt.busy = false
        setView({ flow: attempt.flow, busy: false, error: 'unknown' })
      }
    }
  }

  function handleTerminalError(error: unknown): boolean {
    if (
      error instanceof AuthOperationError &&
      error.code === 'ACCOUNT_OAUTH_EXPIRED'
    ) {
      stop('expired')
      return true
    }
    const cause = error instanceof AuthOperationError ? error.cause : error
    if (
      axios.isAxiosError(cause) &&
      (cause.response?.status === 401 || cause.response?.status === 403)
    ) {
      stop(null)
      return true
    }
    return false
  }

  return { ...view, start, complete, checkStatus }
}

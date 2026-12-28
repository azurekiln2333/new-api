/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { refreshClashSubscription } from '../api'
import type { ProxySubscription } from '../types'
import { runInSession, useProxySession } from './use-proxy-session'

export interface SubscriptionRefreshResult {
  created: number
  updated: number
  /** Why the subscription kept its old content; empty when it was updated. */
  error: string
}

export interface SubscriptionRefresh {
  running: boolean
  /** Outcome of the last run, by subscription id. */
  results: Readonly<Record<number, SubscriptionRefreshResult>>
  run: (subscriptions: readonly ProxySubscription[]) => Promise<void>
}

/** Downloads URL subscriptions again, one after another. */
export function useSubscriptionRefresh(): SubscriptionRefresh {
  const { t } = useTranslation()
  const client = useQueryClient()
  const session = useProxySession()
  const [running, setRunning] = useState(false)
  const [results, setResults] = useState<SubscriptionRefresh['results']>({})

  const run = async (subscriptions: readonly ProxySubscription[]) => {
    if (running || subscriptions.length === 0) return
    setRunning(true)
    setResults({})
    for (const { id } of subscriptions) {
      let result: SubscriptionRefreshResult
      try {
        const { created, updated } = await runInSession(
          session,
          undefined,
          (signal) => refreshClashSubscription(id, signal)
        )
        result = { created, updated, error: '' }
      } catch (failure) {
        if (!session.isCurrent()) return
        markServerErrorHandled(failure)
        result = {
          created: 0,
          updated: 0,
          error: getServerErrorMessage(
            failure,
            t('Failed to update the subscription')
          ),
        }
      }
      setResults((previous) => ({ ...previous, [id]: result }))
    }
    await Promise.all([
      client.invalidateQueries({ queryKey: session.queryKey }),
      client.invalidateQueries({ queryKey: ['egress-catalog'] }),
    ])
    if (session.isCurrent()) setRunning(false)
  }

  return { running, results, run }
}

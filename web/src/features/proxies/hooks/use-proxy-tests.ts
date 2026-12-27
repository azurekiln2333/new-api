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

import { testProxy, type ProxyTestResult } from '../api'
import type { ProxyNode, ProxyView } from '../types'
import { runInSession, useProxySession } from './use-proxy-session'

/** The server runs this many tests at the same time. */
const TEST_CONCURRENCY = 4

/** Why a test ended without a result. */
export interface ProxyTestError {
  /** The proxy, or the engine behind a node, was not there to be tested. */
  unavailable: boolean
  message: string
}

export interface ProxyTests {
  /** Proxy ids under test. */
  running: ReadonlySet<number>
  errors: Readonly<Record<number, ProxyTestError>>
  /** Counts of a running "test all". */
  progress: { done: number; total: number } | null
  /** Outcome of the last "test all". */
  summary: { passed: number; failed: number } | null
  test: (id: number) => Promise<unknown>
  testAll: (ids: number[]) => Promise<void>
}

/** The stored fields a finished test changes; a failed one keeps the latency
 * of the last connection, exactly like the server does. */
function testedFields(result: ProxyTestResult) {
  if (!result.success) {
    return {
      last_checked_at: result.checked_at,
      last_probe_status: result.failure_class ?? 'unavailable',
    }
  }
  return {
    last_checked_at: result.checked_at,
    last_probe_status: 'pass',
    last_latency_ms: result.latency_ms,
    last_exit_ip: result.exit_ip,
    last_country: result.country,
    last_region: result.region ?? '',
    last_city: result.city ?? '',
  }
}

/**
 * Connection tests of proxies and node listeners. A result is written into the
 * loaded rows, so every list shows it in place without another request.
 */
export function useProxyTests(): ProxyTests {
  const { t } = useTranslation()
  const client = useQueryClient()
  const session = useProxySession()
  const [running, setRunning] = useState<ProxyTests['running']>(new Set())
  const [errors, setErrors] = useState<ProxyTests['errors']>({})
  const [progress, setProgress] = useState<ProxyTests['progress']>(null)
  const [summary, setSummary] = useState<ProxyTests['summary']>(null)

  const store = (id: number, result: ProxyTestResult) => {
    const fields = testedFields(result)
    client.setQueryData<ProxyView[]>([...session.queryKey, 'list'], (rows) =>
      rows?.map((row) => (row.id === id ? { ...row, ...fields } : row))
    )
    client.setQueriesData<ProxyNode[]>(
      { queryKey: [...session.queryKey, 'subscription-nodes'] },
      (rows) =>
        rows?.map((row) => (row.proxy_id === id ? { ...row, ...fields } : row))
    )
  }

  const test = async (id: number): Promise<boolean> => {
    setRunning((previous) => new Set(previous).add(id))
    let error: ProxyTestError | undefined
    let passed = false
    try {
      const result = await runInSession(session, undefined, (signal) =>
        testProxy(id, signal)
      )
      passed = result.success
      store(id, result)
      if (result.failure_class === 'unavailable') {
        error = { unavailable: true, message: t('Proxy is unavailable') }
      }
    } catch (failure) {
      if (!session.isCurrent()) return false
      markServerErrorHandled(failure)
      error = {
        unavailable: false,
        message: getServerErrorMessage(failure, t('Failed to check proxy')),
      }
    }
    setErrors(({ [id]: _previous, ...others }) =>
      error ? { ...others, [id]: error } : others
    )
    setRunning((previous) => {
      const next = new Set(previous)
      next.delete(id)
      return next
    })
    return passed
  }

  const testAll = async (ids: number[]) => {
    if (progress || ids.length === 0) return
    setSummary(null)
    setProgress({ done: 0, total: ids.length })
    let passed = 0
    let done = 0
    const queue = ids.values()
    const work = async () => {
      for (const id of queue) {
        if (await test(id)) passed++
        if (!session.isCurrent()) return
        done++
        setProgress({ done, total: ids.length })
      }
    }
    await Promise.all(Array.from({ length: TEST_CONCURRENCY }, work))
    if (!session.isCurrent()) return
    setProgress(null)
    setSummary({ passed, failed: ids.length - passed })
  }

  return { running, errors, progress, summary, test, testAll }
}

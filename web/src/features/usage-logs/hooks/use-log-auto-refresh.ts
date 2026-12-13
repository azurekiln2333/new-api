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
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from 'react'

import {
  logAutoRefreshInterval,
  newLogRowIds,
  shouldPollLogs,
  type LogAutoRefreshConditions,
  type LogAutoRefreshOption,
} from '../lib/auto-refresh'

export const LOG_AUTO_REFRESH_FAILURE_TTL_MS = 30_000
export const LOG_NEW_ROW_HIGHLIGHT_MS = 1_600
const EMPTY_ROW_IDS: ReadonlySet<number> = new Set()

export interface LogAutoRefreshInput extends LogAutoRefreshConditions {
  /** A successful fetch returns the ids of that exact query, never placeholder rows. */
  refetch: () => Promise<readonly number[] | undefined>
  /** Null while initial or placeholder data is displayed. Empty is a loaded page. */
  rowIds: readonly number[] | null
  /** Complete query identity, including viewer, scope, filters, page and page size. */
  viewKey: string
  option: LogAutoRefreshOption
  fetching?: boolean
  reducedMotion?: boolean
}

export interface LogAutoRefreshState {
  refreshing: boolean
  lastRefreshAt: number
  failed: boolean
  newRowIds: ReadonlySet<number>
  clearNewRows: () => void
}

/** Poll only the visible first page; fence results against query/interval changes. */
export function useLogAutoRefresh(
  input: LogAutoRefreshInput
): LogAutoRefreshState {
  const [state, setState] = useState(() => ({
    viewKey: input.viewKey,
    option: input.option,
    refreshing: false,
    lastRefreshAt: 0,
    failed: false,
    newRowIds: EMPTY_ROW_IDS,
  }))
  const latest = useRef(input)
  const baseline = useRef({ viewKey: input.viewKey, ids: input.rowIds })
  const generation = useRef(0)
  const inFlight = useRef(false)
  const failureTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const rowTimer = useRef<ReturnType<typeof setTimeout> | null>(null)

  useLayoutEffect(() => {
    latest.current = input
  }, [input])

  useLayoutEffect(() => {
    const activeGeneration = ++generation.current
    baseline.current = { viewKey: input.viewKey, ids: latest.current.rowIds }
    setState({
      viewKey: input.viewKey,
      option: input.option,
      refreshing: false,
      lastRefreshAt: 0,
      failed: false,
      newRowIds: EMPTY_ROW_IDS,
    })
    return () => {
      // Increment on cleanup too: A -> B -> A and unmount invalidate old work.
      generation.current = activeGeneration + 1
      if (failureTimer.current !== null) clearTimeout(failureTimer.current)
      if (rowTimer.current !== null) clearTimeout(rowTimer.current)
    }
  }, [input.viewKey, input.option])
  // Only an explicitly successful interval poll compares and emits arrivals.
  useEffect(() => {
    if (baseline.current.viewKey !== input.viewKey || input.rowIds === null) {
      return
    }
    if (!inFlight.current) baseline.current.ids = input.rowIds
  }, [input.rowIds, input.viewKey])

  const interval = logAutoRefreshInterval(input.option)
  useEffect(() => {
    if (interval === false) return
    const timer = setInterval(() => {
      const current = latest.current
      if (
        !shouldPollLogs(current) ||
        current.fetching ||
        current.rowIds === null ||
        inFlight.current
      ) {
        return
      }
      const startedGeneration = generation.current
      // Snapshot the last settled page before the fetch. Manual/focus reads
      // between ticks become the baseline rather than belated arrivals.
      const before = baseline.current.ids ?? current.rowIds
      inFlight.current = true
      setState((previous) => ({ ...previous, refreshing: true }))

      void (async () => {
        try {
          const returned = await current.refetch()
          if (generation.current !== startedGeneration) return
          const visible = latest.current
          const fresh =
            returned && !visible.reducedMotion && shouldPollLogs(visible)
              ? newLogRowIds(before, returned)
              : []
          if (returned) {
            baseline.current = { viewKey: visible.viewKey, ids: returned }
          }
          setState((previous) => ({
            ...previous,
            failed: false,
            lastRefreshAt: Date.now(),
            newRowIds: new Set(fresh),
          }))
          if (failureTimer.current !== null) clearTimeout(failureTimer.current)
          if (rowTimer.current !== null) clearTimeout(rowTimer.current)
          if (fresh.length > 0) {
            rowTimer.current = setTimeout(() => {
              rowTimer.current = null
              setState((previous) => ({
                ...previous,
                newRowIds: EMPTY_ROW_IDS,
              }))
            }, LOG_NEW_ROW_HIGHLIGHT_MS)
          }
        } catch {
          if (generation.current !== startedGeneration) return
          setState((previous) => ({ ...previous, failed: true }))
          if (failureTimer.current !== null) clearTimeout(failureTimer.current)
          failureTimer.current = setTimeout(() => {
            failureTimer.current = null
            setState((previous) => ({ ...previous, failed: false }))
          }, LOG_AUTO_REFRESH_FAILURE_TTL_MS)
        } finally {
          inFlight.current = false
          if (generation.current === startedGeneration) {
            setState((previous) => ({ ...previous, refreshing: false }))
          }
        }
      })()
    }, interval)
    return () => clearInterval(timer)
  }, [interval])

  const clearNewRows = useCallback(() => {
    setState((previous) => ({ ...previous, newRowIds: EMPTY_ROW_IDS }))
  }, [])
  const currentView =
    state.viewKey === input.viewKey && state.option === input.option
  return {
    refreshing: currentView && state.refreshing,
    lastRefreshAt: currentView ? state.lastRefreshAt : 0,
    failed: currentView && state.failed,
    newRowIds:
      currentView && !input.reducedMotion && shouldPollLogs(input)
        ? state.newRowIds
        : EMPTY_ROW_IDS,
    clearNewRows,
  }
}

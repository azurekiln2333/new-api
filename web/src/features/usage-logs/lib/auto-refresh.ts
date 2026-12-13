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
/**
 * Optional auto-refresh for the usage-log list.
 *
 * The list is a table of one page, so a poll is only worth running when the
 * user can act on it: the tab is visible, the section is on screen, the first
 * page is shown, and no details dialog covers the rows. Off is the default and
 * the only safe default, because a console left open on a shared screen would
 * otherwise keep querying forever.
 *
 * The interval is persisted per browser as a short token, never as a number, so
 * a future interval can be added without rewriting stored values.
 */
export const LOG_AUTO_REFRESH_OPTIONS = {
  OFF: 'off',
  ONE_MINUTE: '1m',
  FIVE_MINUTES: '5m',
} as const

export type LogAutoRefreshOption =
  (typeof LOG_AUTO_REFRESH_OPTIONS)[keyof typeof LOG_AUTO_REFRESH_OPTIONS]

export const LOG_AUTO_REFRESH_STORAGE_KEY = 'usage-logs:auto-refresh'

export const DEFAULT_LOG_AUTO_REFRESH: LogAutoRefreshOption =
  LOG_AUTO_REFRESH_OPTIONS.OFF

/** Milliseconds per persisted option. Off has no interval. */
export const LOG_AUTO_REFRESH_INTERVALS: Record<
  LogAutoRefreshOption,
  number | false
> = {
  [LOG_AUTO_REFRESH_OPTIONS.OFF]: false,
  [LOG_AUTO_REFRESH_OPTIONS.ONE_MINUTE]: 60_000,
  [LOG_AUTO_REFRESH_OPTIONS.FIVE_MINUTES]: 5 * 60_000,
}

export function isLogAutoRefreshOption(
  value: unknown
): value is LogAutoRefreshOption {
  return (
    value === LOG_AUTO_REFRESH_OPTIONS.OFF ||
    value === LOG_AUTO_REFRESH_OPTIONS.ONE_MINUTE ||
    value === LOG_AUTO_REFRESH_OPTIONS.FIVE_MINUTES
  )
}

function resolveStorage(): Storage | null {
  if (typeof window === 'undefined') {
    return null
  }
  try {
    return window.localStorage
  } catch {
    // Access itself throws in some privacy configurations.
    return null
  }
}

export function readLogAutoRefresh(
  storage: Pick<Storage, 'getItem'> | null = resolveStorage()
): LogAutoRefreshOption {
  if (!storage) return DEFAULT_LOG_AUTO_REFRESH
  try {
    const stored = storage.getItem(LOG_AUTO_REFRESH_STORAGE_KEY)
    return isLogAutoRefreshOption(stored) ? stored : DEFAULT_LOG_AUTO_REFRESH
  } catch {
    return DEFAULT_LOG_AUTO_REFRESH
  }
}

export function writeLogAutoRefresh(
  option: LogAutoRefreshOption,
  storage: Pick<Storage, 'setItem'> | null = resolveStorage()
): void {
  if (!storage) return
  try {
    storage.setItem(LOG_AUTO_REFRESH_STORAGE_KEY, option)
  } catch {
    // Storage can be full or unavailable; the in-memory choice still applies.
  }
}

export function logAutoRefreshInterval(
  option: LogAutoRefreshOption
): number | false {
  return LOG_AUTO_REFRESH_INTERVALS[option] ?? false
}

/** Conditions that must all hold for a poll to be useful to the viewer. */
export interface LogAutoRefreshConditions {
  /** The chosen interval is not off and the tab is a visible, focused one. */
  enabled: boolean
  /** The list itself is on screen, not inside a collapsed or hidden section. */
  visible: boolean
  /** Page 1 only: a new row belongs at the top of the page being shown. */
  firstPage: boolean
  /** No details dialog covers the rows while the user reads one log. */
  dialogOpen: boolean
}

/**
 * Whether background polling should run. Each reason is separate so the header
 * can explain a paused poll instead of silently doing nothing, and so a test can
 * pin one guard without the others.
 */
export function shouldPollLogs(conditions: LogAutoRefreshConditions): boolean {
  return (
    conditions.enabled &&
    conditions.visible &&
    conditions.firstPage &&
    !conditions.dialogOpen
  )
}

/**
 * The ids of rows that were not in the previous list, newest first, capped so a
 * burst after a long pause cannot animate the whole page. Only the leading
 * additions count: a row that merely moved keeps its identity and must not fade
 * in again, which is why membership is compared by id rather than by index.
 */
export function newLogRowIds(
  previousIds: readonly number[] | null,
  currentIds: readonly number[],
  max = 20
): number[] {
  if (!previousIds || currentIds.length === 0) return []
  const known = new Set(previousIds)
  const fresh: number[] = []
  for (const id of currentIds) {
    if (fresh.length >= max || known.has(id)) break
    if (Number.isSafeInteger(id) && id > 0 && !fresh.includes(id)) {
      fresh.push(id)
    }
  }
  return fresh
}

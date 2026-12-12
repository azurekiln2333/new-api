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
import { describe, expect, it } from 'vitest'

import {
  DEFAULT_LOG_AUTO_REFRESH,
  LOG_AUTO_REFRESH_INTERVALS,
  LOG_AUTO_REFRESH_OPTIONS,
  LOG_AUTO_REFRESH_STORAGE_KEY,
  isLogAutoRefreshOption,
  logAutoRefreshInterval,
  newLogRowIds,
  readLogAutoRefresh,
  shouldPollLogs,
  writeLogAutoRefresh,
} from '../auto-refresh'

function memoryStorage(initial: Record<string, string> = {}) {
  const values = new Map(Object.entries(initial))
  return {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => void values.set(key, value),
    entries: () => [...values.entries()],
  }
}

describe('log auto-refresh policy', () => {
  it('is off by default, so an unattended console never polls', () => {
    expect(DEFAULT_LOG_AUTO_REFRESH).toBe(LOG_AUTO_REFRESH_OPTIONS.OFF)
    expect(logAutoRefreshInterval(LOG_AUTO_REFRESH_OPTIONS.OFF)).toBe(false)
    expect(readLogAutoRefresh(memoryStorage())).toBe(
      LOG_AUTO_REFRESH_OPTIONS.OFF
    )
    expect(readLogAutoRefresh(null)).toBe(LOG_AUTO_REFRESH_OPTIONS.OFF)
  })

  it('maps the persisted tokens to one and five minutes', () => {
    expect(logAutoRefreshInterval(LOG_AUTO_REFRESH_OPTIONS.ONE_MINUTE)).toBe(
      LOG_AUTO_REFRESH_INTERVALS[LOG_AUTO_REFRESH_OPTIONS.ONE_MINUTE]
    )
    expect(logAutoRefreshInterval(LOG_AUTO_REFRESH_OPTIONS.FIVE_MINUTES)).toBe(
      300_000
    )
  })

  it('ignores a stored value it does not know instead of guessing an interval', () => {
    const storage = memoryStorage({ [LOG_AUTO_REFRESH_STORAGE_KEY]: '7m' })
    expect(readLogAutoRefresh(storage)).toBe(LOG_AUTO_REFRESH_OPTIONS.OFF)
    expect(isLogAutoRefreshOption('7m')).toBe(false)
    expect(isLogAutoRefreshOption('5m')).toBe(true)
  })

  it('persists the chosen token and survives storage failures', () => {
    const storage = memoryStorage()
    writeLogAutoRefresh(LOG_AUTO_REFRESH_OPTIONS.FIVE_MINUTES, storage)
    expect(storage.getItem(LOG_AUTO_REFRESH_STORAGE_KEY)).toBe(
      LOG_AUTO_REFRESH_OPTIONS.FIVE_MINUTES
    )
    expect(readLogAutoRefresh(storage)).toBe(
      LOG_AUTO_REFRESH_OPTIONS.FIVE_MINUTES
    )

    const throwing = {
      getItem: () => {
        throw new Error('blocked')
      },
      setItem: () => {
        throw new Error('blocked')
      },
    }
    expect(() =>
      writeLogAutoRefresh(LOG_AUTO_REFRESH_OPTIONS.ONE_MINUTE, throwing)
    ).not.toThrow()
    expect(readLogAutoRefresh(throwing)).toBe(LOG_AUTO_REFRESH_OPTIONS.OFF)
  })

  it('polls only on a visible first page with no dialog open', () => {
    const allowed = {
      enabled: true,
      visible: true,
      firstPage: true,
      dialogOpen: false,
    }
    expect(shouldPollLogs(allowed)).toBe(true)

    for (const guard of ['enabled', 'visible', 'firstPage'] as const) {
      expect(shouldPollLogs({ ...allowed, [guard]: false })).toBe(false)
    }
    expect(shouldPollLogs({ ...allowed, dialogOpen: true })).toBe(false)
  })

  it('reports only rows that were absent before, capped, keeping order', () => {
    expect(newLogRowIds(null, [9, 8, 7])).toEqual([])
    expect(newLogRowIds([9, 8], [9, 8, 7])).toEqual([])
    // Newest rows lead the page, so they are the ones reported.
    expect(newLogRowIds([5, 4], [7, 6, 5, 4])).toEqual([7, 6])
    // Reordered or older rows at the tail are not newly arrived log entries.
    expect(newLogRowIds([5, 4], [4, 5, 6])).toEqual([])
    expect(
      newLogRowIds(
        [1],
        Array.from({ length: 30 }, (_, i) => 100 - i)
      )
    ).toHaveLength(20)
  })
})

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
  DEFAULT_AUDIT_QUERY,
  buildAuditParams,
  hasActiveAuditFilters,
  isValidAuditRange,
  resolveRangeTimestamps,
  type AuditQueryState,
} from '../lib/filters'

const NOW = 1788600600 * 1000 // 2026-09-04T15:30:00Z

describe('resolveRangeTimestamps', () => {
  it.each([
    ['30m', 30 * 60],
    ['1h', 60 * 60],
    ['6h', 6 * 60 * 60],
    ['24h', 24 * 60 * 60],
    ['7d', 7 * 24 * 60 * 60],
    ['30d', 30 * 24 * 60 * 60],
  ] as const)('anchors %s to the current instant', (range, span) => {
    expect(resolveRangeTimestamps(range, NOW)).toEqual({
      start_timestamp: Math.floor(NOW / 1000) - span,
      end_timestamp: Math.floor(NOW / 1000),
    })
  })

  it.each(['all', 'custom'] as const)('sends no timestamps for %s', (range) => {
    expect(resolveRangeTimestamps(range, NOW)).toEqual({})
  })
})

describe('buildAuditParams', () => {
  it('sends only pagination for the default filter state', () => {
    expect(
      buildAuditParams(DEFAULT_AUDIT_QUERY, { p: 1, page_size: 20 }, NOW)
    ).toEqual({ p: 1, page_size: 20 })
  })

  it('maps the preset range and trims every text filter', () => {
    const state: AuditQueryState = {
      range: '24h',
      username: ' root ',
      actorEmail: ' root@example.com ',
      action: ' option.update ',
      method: ' PUT ',
      category: ' operation ',
      success: 'false',
      clientIp: ' 198.51.100.7 ',
      requestId: ' req-1 ',
    }
    expect(buildAuditParams(state, { p: 3, page_size: 50 }, NOW)).toEqual({
      p: 3,
      page_size: 50,
      start_timestamp: Math.floor(NOW / 1000) - 86400,
      end_timestamp: Math.floor(NOW / 1000),
      username: 'root',
      actor_email: 'root@example.com',
      action: 'option.update',
      method: 'PUT',
      category: 'operation',
      success: 'false',
      client_ip: '198.51.100.7',
      request_id: 'req-1',
    })
  })

  it('keeps an explicit custom range and drops blank text filters', () => {
    expect(
      buildAuditParams(
        {
          range: 'custom',
          startTimestamp: 1788000000,
          endTimestamp: 1788600000,
          username: '   ',
          action: '',
        },
        { p: 1, page_size: 20 },
        NOW
      )
    ).toEqual({
      p: 1,
      page_size: 20,
      start_timestamp: 1788000000,
      end_timestamp: 1788600000,
    })
  })
})

describe('isValidAuditRange', () => {
  it('rejects a custom range whose end precedes its start', () => {
    expect(
      isValidAuditRange({
        range: 'custom',
        startTimestamp: 1788600000,
        endTimestamp: 1788000000,
      })
    ).toBe(false)
    expect(
      isValidAuditRange({
        range: 'custom',
        startTimestamp: 1788000000,
        endTimestamp: 1788600000,
      })
    ).toBe(true)
    expect(isValidAuditRange(DEFAULT_AUDIT_QUERY)).toBe(true)
  })
})

describe('hasActiveAuditFilters', () => {
  it('reports the default state as unfiltered and any set field as filtered', () => {
    expect(hasActiveAuditFilters(DEFAULT_AUDIT_QUERY)).toBe(false)
    expect(hasActiveAuditFilters({ range: '1h' })).toBe(true)
    expect(hasActiveAuditFilters({ range: 'all', requestId: 'req-1' })).toBe(
      true
    )
    expect(hasActiveAuditFilters({ range: 'all', success: 'false' })).toBe(true)
    expect(hasActiveAuditFilters({ range: 'all', username: '   ' })).toBe(true)
  })
})

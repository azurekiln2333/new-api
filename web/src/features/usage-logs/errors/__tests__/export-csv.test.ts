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
import { afterEach, expect, it, vi } from 'vitest'

import { formatTimestampToDate } from '@/lib/format'

import type { ErrorMonitorGroup } from '../api'
import { getErrorGroupCsvHeader, getErrorGroupCsvRow } from '../lib/export'

const group: ErrorMonitorGroup = {
  fingerprint: 'c'.repeat(64),
  category: 'transport',
  status_code: 502,
  code: 'upstream_transport_error',
  protocol: 'openai',
  phase: 'attempt',
  count: 129,
  first_seen: 1796097500,
  latest_seen: 1796097600,
  channel_ids: [38, 42],
  channel_ids_truncated: true,
  model_names: ['gpt-4o', '=cmd|calc'],
  model_names_truncated: false,
}

const labels = {
  categories: new Map([['transport', 'Transport']]),
  phases: new Map([['attempt', 'Attempt']]),
  unknown: 'Unknown',
}

afterEach(() => {
  vi.restoreAllMocks()
})

it('writes the monitor columns in the same order the list shows them', () => {
  const t = (key: string) => key

  expect(getErrorGroupCsvHeader(t)).toEqual([
    'Category',
    'Occurrences',
    'HTTP status',
    'Error code',
    'Protocol',
    'Phase',
    'Channels',
    'Models',
    'First seen',
    'Latest seen',
  ])
})

it('keeps translated category and phase labels, raw codes and the truncation marker', () => {
  const t = (key: string) => key

  expect(getErrorGroupCsvRow(group, labels, t)).toEqual([
    'Transport',
    '129',
    '502',
    'upstream_transport_error',
    'openai',
    'Attempt',
    '#38, #42 · List truncated',
    'gpt-4o, =cmd|calc',
    // The CSV uses the viewer's local time, like the list.
    formatTimestampToDate(group.first_seen),
    formatTimestampToDate(group.latest_seen),
  ])
})

it('uses the honest unknown label and an empty status when the server recorded none', () => {
  const t = (key: string) => key

  expect(
    getErrorGroupCsvRow(
      {
        ...group,
        category: 'unmapped',
        phase: 'unmapped',
        status_code: 0,
        channel_ids: [],
        model_names: [],
        channel_ids_truncated: false,
      },
      labels,
      t
    )
  ).toEqual([
    'Unknown',
    '129',
    '',
    'upstream_transport_error',
    'openai',
    'Unknown',
    '',
    '',
    // The CSV uses the viewer's local time, like the list.
    formatTimestampToDate(group.first_seen),
    formatTimestampToDate(group.latest_seen),
  ])
})

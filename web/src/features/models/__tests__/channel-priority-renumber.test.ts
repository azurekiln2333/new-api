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
import { describe, expect, test } from 'vitest'

import { planChannelPriorityRenumber } from '../lib/channel-priority-renumber'
import type { ModelChannelPriorityItem } from '../types'

function channel(
  id: number,
  allGroupsPriority: number | null,
  groupPriority: number | null,
  effectivePriority: number
): ModelChannelPriorityItem {
  return {
    id,
    name: `Channel ${id}`,
    type: 1,
    status: 1,
    weight: 1,
    channel_priority: effectivePriority,
    all_groups_priority: allGroupsPriority,
    group_priority: groupPriority,
    effective_priority: effectivePriority,
    source: groupPriority === null ? 'channel' : 'group',
  }
}

describe('planChannelPriorityRenumber', () => {
  test('numbers the complete list from N down to 1 so the displayed order stays', () => {
    const items = [
      channel(10, null, null, 0),
      channel(20, null, null, 0),
      channel(30, null, null, 0),
    ]
    expect(planChannelPriorityRenumber(items, 'default')).toEqual([
      { id: 10, previous: null, priority: 3 },
      { id: 20, previous: null, priority: 2 },
      { id: 30, previous: null, priority: 1 },
    ])
  })

  test('uses the all-groups override for the empty-group scope and the group override otherwise', () => {
    const items = [
      channel(10, 5, 9, 9),
      channel(20, 4, null, 4),
    ]
    expect(planChannelPriorityRenumber(items, '')).toEqual([
      { id: 10, previous: 5, priority: 2 },
      { id: 20, previous: 4, priority: 1 },
    ])
    expect(planChannelPriorityRenumber(items, 'default')).toEqual([
      { id: 10, previous: 9, priority: 2 },
      { id: 20, previous: null, priority: 1 },
    ])
  })

  test('reports nothing when every override already matches its display rank', () => {
    const items = [
      channel(10, null, 3, 3),
      channel(20, null, 2, 2),
      channel(30, null, 1, 1),
    ]
    expect(planChannelPriorityRenumber(items, 'default')).toEqual([])
  })

  test('keeps weights and channel IDs untouched and returns no weight field', () => {
    const items = [
      channel(10, null, null, 0),
      channel(20, null, null, 0),
    ]
    const changes = planChannelPriorityRenumber(items, 'default')
    expect(changes.map((change) => Object.keys(change).sort())).toEqual([
      ['id', 'previous', 'priority'],
      ['id', 'previous', 'priority'],
    ])
    expect(items.map((item) => item.weight)).toEqual([1, 1])
  })
})

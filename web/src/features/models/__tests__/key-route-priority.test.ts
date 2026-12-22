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

import {
  MAX_KEY_ROUTE_PRIORITY,
  planKeyRoutePriorityChanges,
  type KeyRoutePriorityChange,
} from '../lib/key-route-priority'
import type { ModelKeyRouteItem } from '../types'

/** Builds the minimal route item the priority planner reads. */
function key(entryId: string, priority: number): ModelKeyRouteItem {
  return {
    channel_id: 1,
    channel_name: 'channel',
    channel_type: 1,
    channel_status: 1,
    channel_priority: 100,
    entry_priority: priority,
    entry_weight: 1,
    priority_override: priority,
    weight_override: 1,
    effective_priority: priority,
    effective_weight: 1,
    entry_id: entryId,
    key_index: Number(entryId),
    key_name: `Key ${entryId}`,
    key_status: 1,
    bound_user_id: 0,
    new: false,
    concurrency_current: null,
    concurrency_scope: '',
  }
}

function applied(
  items: ModelKeyRouteItem[],
  changes: KeyRoutePriorityChange[]
): ModelKeyRouteItem[] {
  const byId = new Map(
    changes.map((change) => [change.entryId, change.priority])
  )
  return items.map((item) =>
    byId.has(item.entry_id)
      ? { ...item, effective_priority: byId.get(item.entry_id) as number }
      : item
  )
}

/** The saved order after the drop; same-tier order comes from this list. */
function savedOrder(
  items: ModelKeyRouteItem[],
  movingId: string,
  targetId: string,
  position: 'before' | 'after'
): string[] {
  const ids = items.map((item) => item.entry_id)
  const remaining = ids.filter((id) => id !== movingId)
  const targetIndex = remaining.indexOf(targetId)
  if (targetIndex < 0) return ids
  remaining.splice(targetIndex + (position === 'after' ? 1 : 0), 0, movingId)
  return remaining
}

/** Priority-descending, ties broken by the saved order the server returns. */
function renderedOrder(
  items: ModelKeyRouteItem[],
  changes: KeyRoutePriorityChange[],
  order: string[]
): string[] {
  const updated = applied(items, changes)
  return [...updated]
    .sort(
      (left, right) =>
        right.effective_priority - left.effective_priority ||
        order.indexOf(left.entry_id) - order.indexOf(right.entry_id)
    )
    .map((item) => item.entry_id)
}

/** Asserts the plan puts the Key in exactly the requested slot. */
function expectLands(
  items: ModelKeyRouteItem[],
  movingId: string,
  targetId: string,
  position: 'before' | 'after'
) {
  const changes = planKeyRoutePriorityChanges(
    items,
    movingId,
    targetId,
    position
  )
  const order = savedOrder(items, movingId, targetId, position)
  expect({ changes, order }).toEqual({
    changes,
    order: renderedOrder(items, changes, order),
  })
}

describe('planKeyRoutePriorityChanges', () => {
  test('a drop that keeps the current index writes nothing', () => {
    // Removing 1 and re-inserting it before 2 is the same slot it occupies.
    const items = [key('1', 30), key('2', 20), key('3', 10)]
    expect(planKeyRoutePriorityChanges(items, '1', '2', 'before')).toEqual([])
    expect(planKeyRoutePriorityChanges(items, '2', '1', 'after')).toEqual([])
    expect(planKeyRoutePriorityChanges(items, '3', '2', 'after')).toEqual([])
  })

  test('a full-zero list moves to the front with +10', () => {
    const items = [key('1', 0), key('2', 0), key('3', 0)]
    expect(planKeyRoutePriorityChanges(items, '3', '1', 'before')).toEqual([
      { entryId: '3', priority: 10 },
    ])
    expectLands(items, '3', '1', 'before')
  })

  test('a full-zero list moves to the end with -10', () => {
    const items = [key('1', 0), key('2', 0), key('3', 0)]
    expect(planKeyRoutePriorityChanges(items, '1', '3', 'after')).toEqual([
      { entryId: '1', priority: -10 },
    ])
    expectLands(items, '1', '3', 'after')
  })

  test('a full-zero interior drop splits the tier instead of staying at zero', () => {
    const items = [key('1', 0), key('2', 0), key('3', 0)]
    expect(planKeyRoutePriorityChanges(items, '1', '2', 'after')).toEqual([
      { entryId: '2', priority: 2 },
      { entryId: '1', priority: 1 },
    ])
    expectLands(items, '1', '2', 'after')
    expectLands(items, '3', '2', 'before')
  })

  test('an interior drop splits only the tier it lands in and leaves every other tier alone', () => {
    // Keys 1..4 share tier 0; moving 2 after 3 keeps [1,3] above it, 2 in the
    // middle and [4] below it. The tier above stays untouched.
    const items = [key('1', 0), key('2', 0), key('3', 0), key('4', 0)]
    expect(planKeyRoutePriorityChanges(items, '2', '3', 'after')).toEqual([
      { entryId: '1', priority: 2 },
      { entryId: '3', priority: 2 },
      { entryId: '2', priority: 1 },
    ])
    expectLands(items, '2', '3', 'after')
    const tiered = [key('1', 10), key('2', 0), key('3', 0), key('4', 0)]
    expect(planKeyRoutePriorityChanges(tiered, '2', '3', 'after')).toEqual([
      { entryId: '3', priority: 2 },
      { entryId: '2', priority: 1 },
    ])
    expectLands(tiered, '2', '3', 'after')
    expectLands(tiered, '4', '2', 'before')
    expect(
      planKeyRoutePriorityChanges(tiered, '2', '3', 'after').find(
        (change) => change.entryId === '1'
      )
    ).toBeUndefined()
  })

  test('an interior drop shifts the tiers above before splitting the target tier', () => {
    // The tier above (2) is too close to leave room for the split, so it moves
    // up by the smallest amount that opens the gap, then tier 0 splits.
    const items = [key('1', 2), key('2', 0), key('3', 0), key('4', 0)]
    expect(planKeyRoutePriorityChanges(items, '2', '3', 'after')).toEqual([
      { entryId: '1', priority: 3 },
      { entryId: '3', priority: 2 },
      { entryId: '2', priority: 1 },
    ])
    expectLands(items, '2', '3', 'after')
  })

  test('a split that would exceed the priority range renumbers the whole list by tier first', () => {
    const top = MAX_KEY_ROUTE_PRIORITY
    const items = [
      key('1', top),
      key('2', top - 2),
      key('3', top - 2),
      key('4', top - 2),
    ]
    const changes = planKeyRoutePriorityChanges(items, '2', '3', 'after')
    expect(changes.every((change) => change.priority <= top)).toBe(true)
    expect(changes).toEqual([
      { entryId: '1', priority: 4 },
      { entryId: '2', priority: 3 },
      { entryId: '4', priority: 1 },
      { entryId: '3', priority: 2 },
    ])
    expectLands(items, '2', '3', 'after')
  })

  test('a full-zero tier still splits when a Key returns to the middle of it', () => {
    const items = [
      key('1', 0),
      key('2', 0),
      key('3', 0),
      key('4', 0),
      key('5', 0),
    ]
    for (const movingId of ['1', '2', '3', '4', '5']) {
      for (const targetId of ['1', '2', '3', '4', '5']) {
        if (movingId === targetId) continue
        for (const position of ['before', 'after'] as const) {
          const changes = planKeyRoutePriorityChanges(
            items,
            movingId,
            targetId,
            position
          )
          expectLands(items, movingId, targetId, position)
          const order = savedOrder(items, movingId, targetId, position)
          const index = order.indexOf(movingId)
          if (index === 0 || index === order.length - 1) continue
          const moved = applied(items, changes)
          expect(
            moved.find((item) => item.entry_id === movingId)
              ?.effective_priority
          ).not.toBe(0)
        }
      }
    }
  })

  test('dragging into a tier of three joins that tier', () => {
    // 4 is below the 3/3/3 tier; dropping it after 2 must make it a peer.
    const items = [key('1', 3), key('2', 3), key('3', 3), key('4', 0)]
    expect(planKeyRoutePriorityChanges(items, '4', '2', 'after')).toEqual([
      { entryId: '4', priority: 3 },
    ])
    expectLands(items, '4', '2', 'after')
    expectLands(items, '4', '1', 'after')
    expectLands(items, '4', '3', 'after')
  })

  test('a drop on the boundary splits an existing tier', () => {
    const items = [key('1', 30), key('2', 30), key('3', 20)]
    expect(planKeyRoutePriorityChanges(items, '1', '2', 'after')).toEqual([
      { entryId: '1', priority: 25 },
    ])
    expect(planKeyRoutePriorityChanges(items, '2', '1', 'before')).toEqual([
      { entryId: '2', priority: 40 },
    ])
  })

  test('a Key already between the neighbours is not rewritten', () => {
    // 10 sits between the 30 leader and the 0/0/0 tail, so the drop into that
    // slot is already expressible by order alone.
    const items = [
      key('1', 30),
      key('2', 10),
      key('3', 0),
      key('4', 0),
      key('5', 0),
    ]
    expect(planKeyRoutePriorityChanges(items, '2', '3', 'before')).toEqual([])
    expectLands(items, '2', '3', 'before')
  })

  test('dragging the 30 leader between 10 and the first zero takes 5', () => {
    // Not blocked by a shared target tier: the slot spans two different tiers.
    const items = [
      key('1', 30),
      key('2', 10),
      key('3', 0),
      key('4', 0),
      key('5', 0),
    ]
    const changes = planKeyRoutePriorityChanges(items, '1', '2', 'after')
    expect(changes).toEqual([{ entryId: '1', priority: 5 }])
    expectLands(items, '1', '2', 'after')
  })

  test('a strict gap between tiers takes an integer midpoint', () => {
    const items = [key('1', 30), key('2', 20), key('3', 10), key('4', 0)]
    const changes = planKeyRoutePriorityChanges(items, '1', '3', 'before')
    expect(changes).toEqual([{ entryId: '1', priority: 15 }])
    expectLands(items, '1', '3', 'before')
  })

  test('crossing to the front steps 10 above the top tier', () => {
    const items = [key('1', 30), key('2', 20), key('3', 10)]
    expect(planKeyRoutePriorityChanges(items, '3', '1', 'before')).toEqual([
      { entryId: '3', priority: 40 },
    ])
    expectLands(items, '3', '1', 'before')
  })

  test('crossing to the end steps 10 below the bottom tier', () => {
    const items = [key('1', 30), key('2', 20), key('3', 10)]
    expect(planKeyRoutePriorityChanges(items, '1', '3', 'after')).toEqual([
      { entryId: '1', priority: 0 },
    ])
    expectLands(items, '1', '3', 'after')
  })

  test('a packed head tier is split to make room', () => {
    // Dropping 3 between 30 and 30 must land inside that tier, not below it.
    const items = [key('1', 30), key('2', 30), key('3', 10)]
    const changes = planKeyRoutePriorityChanges(items, '3', '1', 'after')
    expect(changes).toEqual([{ entryId: '3', priority: 30 }])
    expectLands(items, '3', '1', 'after')
  })

  test('adjacent tiers shift the cheaper side', () => {
    const items = [key('1', 30), key('2', 29), key('3', 20)]
    const changes = planKeyRoutePriorityChanges(items, '3', '2', 'before')
    expect(changes.every((change) => Number.isInteger(change.priority))).toBe(
      true
    )
    expectLands(items, '3', '2', 'before')
    expect(
      planKeyRoutePriorityChanges(items, '3', '2', 'before')
    ).toContainEqual({ entryId: '1', priority: 31 })
  })

  test('a packed block shifts as one unit', () => {
    const items = [key('1', 30), key('2', 29), key('3', 28), key('4', 10)]
    const changes = planKeyRoutePriorityChanges(items, '4', '2', 'after')
    expect(changes).toEqual([
      { entryId: '3', priority: 27 },
      { entryId: '4', priority: 28 },
    ])
    expectLands(items, '4', '2', 'after')
  })

  test('a tie goes to the side with fewer affected entries', () => {
    const items = [key('1', 30), key('2', 29), key('3', 29), key('4', 29)]
    const changes = planKeyRoutePriorityChanges(items, '4', '1', 'after')
    expect(changes).toEqual([
      { entryId: '1', priority: 31 },
      { entryId: '4', priority: 30 },
    ])
    expectLands(items, '4', '1', 'after')
  })

  test('crossing to the top works when the top tier is packed', () => {
    const top = MAX_KEY_ROUTE_PRIORITY
    const items = [key('1', top), key('2', top), key('3', 0)]
    const changes = planKeyRoutePriorityChanges(items, '3', '1', 'before')
    expect(
      changes.every(
        (change) =>
          change.priority <= MAX_KEY_ROUTE_PRIORITY &&
          Number.isInteger(change.priority)
      )
    ).toBe(true)
    expectLands(items, '3', '1', 'before')
  })

  test('crossing to the bottom works when the bottom tier is packed', () => {
    const bottom = -MAX_KEY_ROUTE_PRIORITY
    const items = [key('1', 10), key('2', bottom), key('3', bottom)]
    const changes = planKeyRoutePriorityChanges(items, '1', '3', 'after')
    expect(
      changes.every(
        (change) =>
          change.priority >= -MAX_KEY_ROUTE_PRIORITY &&
          Number.isInteger(change.priority)
      )
    ).toBe(true)
    expectLands(items, '1', '3', 'after')
  })

  test('untouched entries keep their exact priority', () => {
    const items = [key('1', 30), key('2', 29), key('3', 28), key('4', 10)]
    const changes = planKeyRoutePriorityChanges(items, '4', '2', 'after')
    const after = applied(items, changes)
    const touched = new Set(changes.map((change) => change.entryId))
    for (const item of items) {
      if (touched.has(item.entry_id)) continue
      const updated = after.find((entry) => entry.entry_id === item.entry_id)
      expect(updated?.effective_priority).toBe(item.effective_priority)
    }
    for (const change of changes) {
      const before = items.find((item) => item.entry_id === change.entryId)
      expect(change.priority).not.toBe(before?.effective_priority)
    }
  })

  test('the result always lands in the requested slot', () => {
    const items = [key('1', 30), key('2', 21), key('3', 20), key('4', 10)]
    for (const movingId of ['1', '2', '3', '4']) {
      for (const targetId of ['1', '2', '3', '4']) {
        if (movingId === targetId) continue
        for (const position of ['before', 'after'] as const) {
          expectLands(items, movingId, targetId, position)
        }
      }
    }
  })

  test('never invents fractional or out-of-range priorities', () => {
    const top = MAX_KEY_ROUTE_PRIORITY
    const items = [
      key('1', top),
      key('2', top - 1),
      key('3', -top + 1),
      key('4', -top),
    ]
    for (const movingId of ['1', '2', '3', '4']) {
      for (const targetId of ['1', '2', '3', '4']) {
        if (movingId === targetId) continue
        for (const position of ['before', 'after'] as const) {
          for (const change of planKeyRoutePriorityChanges(
            items,
            movingId,
            targetId,
            position
          )) {
            expect(Number.isInteger(change.priority)).toBe(true)
            expect(change.priority).toBeLessThanOrEqual(top)
            expect(change.priority).toBeGreaterThanOrEqual(-top)
          }
        }
      }
    }
  })

  test('emits only entryId and priority, never a weight', () => {
    const items = [key('1', 30), key('2', 20), key('3', 10)]
    const changes = planKeyRoutePriorityChanges(items, '3', '1', 'before')
    expect(changes.map((change) => Object.keys(change).sort())).toEqual(
      changes.map(() => ['entryId', 'priority'])
    )
  })

  test('reports nothing for an unknown or self target', () => {
    const items = [key('1', 30), key('2', 20)]
    expect(planKeyRoutePriorityChanges(items, '1', '1', 'after')).toEqual([])
    expect(planKeyRoutePriorityChanges(items, '1', 'missing', 'after')).toEqual(
      []
    )
    expect(planKeyRoutePriorityChanges(items, 'missing', '1', 'after')).toEqual(
      []
    )
  })
})

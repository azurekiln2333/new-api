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
import type { ModelKeyRouteItem } from '../types'

/** Priorities stay inside the lossless web-console range, like the gateway. */
export const MAX_KEY_ROUTE_PRIORITY = Number.MAX_SAFE_INTEGER

export type KeyRoutePriorityChange = {
  entryId: string
  priority: number
}

/**
 * Splits the tier the moving Key lands inside so its value really changes.
 *
 * `slot` indexes `rest`, the list without the moving Key. Same-tier entries
 * above the slot take p+2, the moving Key p+1 and entries below it keep p.
 * When the nearest tier above (u) is closer than p+2, every tier above p moves
 * up by p+3-u first; when that would leave the priority range the complete
 * list is renumbered by tier instead (lowest tier 1, one step per tier) and the
 * split is applied to those values. Only entries whose value changed are
 * returned, in the list's own order.
 */
function splitSameTierDrop(
  items: ModelKeyRouteItem[],
  moving: ModelKeyRouteItem,
  rest: ModelKeyRouteItem[],
  slot: number,
  priority: number
): KeyRoutePriorityChange[] {
  const values = splitTierValues(moving.entry_id, rest, slot, priority)
  const changes: KeyRoutePriorityChange[] = []
  for (const item of items) {
    const next = values.get(item.entry_id)
    if (next !== undefined && next !== item.effective_priority) {
      changes.push({ entryId: item.entry_id, priority: next })
    }
  }
  return changes
}

function splitTierValues(
  movingId: string,
  rest: ModelKeyRouteItem[],
  slot: number,
  priority: number
): Map<string, number> {
  const tiers = [...new Set(rest.map((item) => item.effective_priority))].sort(
    (left, right) => right - left
  )
  const upper = tiers.find((value) => value > priority)
  const bump =
    upper !== undefined && upper <= priority + 2 ? priority + 3 - upper : 0
  const fits =
    upper === undefined
      ? priority + 2 <= MAX_KEY_ROUTE_PRIORITY
      : upper + bump <= MAX_KEY_ROUTE_PRIORITY
  if (!fits) {
    // One step per tier from the lowest tier up leaves room for the split, so
    // the whole list follows tier order again and the split is applied to the
    // renumbered values; the shift above then opens the last two steps.
    const renumbered = new Map(
      tiers.map((value, index) => [value, tiers.length - index])
    )
    return applyTierSplit(
      movingId,
      rest,
      slot,
      renumbered.get(priority) ?? priority,
      (item) =>
        renumbered.get(item.effective_priority) ?? item.effective_priority
    )
  }
  return applyTierSplit(
    movingId,
    rest,
    slot,
    priority,
    (item) => item.effective_priority
  )
}

function applyTierSplit(
  movingId: string,
  rest: ModelKeyRouteItem[],
  slot: number,
  priority: number,
  read: (item: ModelKeyRouteItem) => number
): Map<string, number> {
  const upper = rest.reduce<number | undefined>((lowest, item) => {
    const current = read(item)
    if (current <= priority) return lowest
    return lowest === undefined || current < lowest ? current : lowest
  }, undefined)
  const bump =
    upper !== undefined && upper <= priority + 2 ? priority + 3 - upper : 0
  const next = new Map<string, number>()
  rest.forEach((item, index) => {
    const current = read(item)
    if (current === priority) {
      next.set(item.entry_id, index < slot ? priority + 2 : priority)
    } else if (current > priority) {
      next.set(item.entry_id, current + bump)
    } else {
      next.set(item.entry_id, current)
    }
  })
  next.set(movingId, priority + 1)
  return next
}

/**
 * The priority changes a dragged Key needs so it lands in the requested slot.
 *
 * The drop slot is resolved after the moving Key is removed from the list, so
 * its two neighbours are the Keys that will actually flank it afterwards.
 * Dropping where the Key already sits writes nothing. Between two Keys of one
 * tier the Key joins that tier; when it was already in that tier the drop
 * splits the tier so the new position is expressed by real value changes.
 * Between two tiers it takes an integer midpoint; when those tiers are
 * adjacent, the cheaper side is shifted as one block of consecutive tiers,
 * preserving every other order and tier membership. Dropping at the front or
 * end steps 10 past the boundary tier, clamped to the priority range. Weights
 * never change, and entries whose priority did not move are never reported.
 */
export function planKeyRoutePriorityChanges(
  items: ModelKeyRouteItem[],
  movingId: string,
  targetId: string,
  position: 'before' | 'after'
): KeyRoutePriorityChange[] {
  const moving = items.find((item) => item.entry_id === movingId)
  if (!moving || movingId === targetId) return []
  const rest = items.filter((item) => item.entry_id !== movingId)
  const targetIndex = rest.findIndex((item) => item.entry_id === targetId)
  if (targetIndex < 0) return []

  const originalIndex = items.findIndex((item) => item.entry_id === movingId)
  const slot = targetIndex + (position === 'after' ? 1 : 0)
  if (slot === originalIndex) return []

  const above = slot > 0 ? rest[slot - 1] : undefined
  const below = slot < rest.length ? rest[slot] : undefined
  const hi = above ? above.effective_priority : MAX_KEY_ROUTE_PRIORITY + 1
  const lo = below ? below.effective_priority : -MAX_KEY_ROUTE_PRIORITY - 1

  // Between two Keys of the same tier a drop that keeps the moving Key inside
  // that tier splits it, so the dropped position is expressed by the values.
  if (above && below && hi === lo) {
    if (hi !== moving.effective_priority) {
      return [{ entryId: movingId, priority: hi }]
    }
    return splitSameTierDrop(items, moving, rest, slot, hi)
  }

  // The Key already sorts strictly between these tiers, so the slot is set.
  if (moving.effective_priority < hi && moving.effective_priority > lo) {
    return []
  }

  const changes = new Map<string, number>()
  const moved = (entryId: string, priority: number) =>
    changes.set(entryId, priority)
  let hiBound = hi
  let loBound = lo

  if (hiBound - loBound < 2) {
    // No integer gap: shift the cheaper side by one, widening the shifted
    // block until a gap opens on its far side.
    const tiersByPriority = new Map<number, ModelKeyRouteItem[]>()
    for (const item of rest) {
      const group = tiersByPriority.get(item.effective_priority)
      if (group) group.push(item)
      else tiersByPriority.set(item.effective_priority, [item])
    }
    const tiers = [...tiersByPriority.entries()]
      .sort(([left], [right]) => right - left)
      .map(([priority, group]) => ({ priority, items: group }))
    const aboveTier = above
      ? tiers.findIndex((tier) => tier.priority === hi)
      : -1
    const belowTier = below
      ? tiers.findIndex((tier) => tier.priority === lo)
      : tiers.length

    let upFrom = aboveTier
    let upCount = 0
    while (upFrom >= 0) {
      upCount += tiers[upFrom].items.length
      const canStop =
        upFrom === 0
          ? tiers[0].priority < MAX_KEY_ROUTE_PRIORITY
          : tiers[upFrom - 1].priority - tiers[upFrom].priority >= 2
      if (canStop) break
      upFrom -= 1
    }
    let downTo = belowTier
    let downCount = 0
    while (downTo < tiers.length) {
      downCount += tiers[downTo].items.length
      const canStop =
        downTo === tiers.length - 1
          ? tiers[downTo].priority > -MAX_KEY_ROUTE_PRIORITY
          : tiers[downTo].priority - tiers[downTo + 1].priority >= 2
      if (canStop) break
      downTo += 1
    }
    const canUp = upFrom >= 0
    const canDown = downTo < tiers.length
    if (!canUp && !canDown) return []
    if (canUp && (!canDown || upCount <= downCount)) {
      for (let index = upFrom; index <= aboveTier; index += 1) {
        const tier = tiers[index]
        for (const item of tier.items) {
          moved(item.entry_id, tier.priority + 1)
        }
      }
      hiBound = tiers[aboveTier].priority + 1
    } else {
      for (let index = belowTier; index <= downTo; index += 1) {
        const tier = tiers[index]
        for (const item of tier.items) {
          moved(item.entry_id, tier.priority - 1)
        }
      }
      loBound = tiers[belowTier].priority - 1
    }
  }

  if (slot === 0) {
    moved(movingId, Math.min(MAX_KEY_ROUTE_PRIORITY, loBound + 10))
  } else if (slot === rest.length) {
    moved(movingId, Math.max(-MAX_KEY_ROUTE_PRIORITY, hiBound - 10))
  } else {
    moved(movingId, loBound + Math.trunc((hiBound - loBound) / 2))
  }

  const current = new Map(
    items.map((item) => [item.entry_id, item.effective_priority])
  )
  const result: KeyRoutePriorityChange[] = []
  for (const [entryId, priority] of changes) {
    if (current.get(entryId) === priority) continue
    result.push({ entryId, priority })
  }
  return result
}

/**
 * The priority changes that renumber a complete list in display order.
 *
 * The top entry becomes N and each entry below it one less, so the highest
 * priority still wins first. `previous` is the saved override the entry had,
 * so undo can write back exactly that value, including null (inherited).
 * Entries whose priority already matches are not reported.
 */
export type KeyRouteRenumberChange = {
  entryId: string
  priority: number
  previous: number | null
}

export function planKeyRouteRenumber(
  items: ModelKeyRouteItem[]
): KeyRouteRenumberChange[] {
  const changes: KeyRouteRenumberChange[] = []
  items.forEach((item, index) => {
    const priority = items.length - index
    if (item.priority_override === priority) return
    changes.push({
      entryId: item.entry_id,
      priority,
      previous: item.priority_override ?? null,
    })
  })
  return changes
}

/** Groups items into visible priority tiers, highest priority first. */
export function groupKeyRouteTiers(items: ModelKeyRouteItem[]) {
  const tiers: Array<{ priority: number; items: ModelKeyRouteItem[] }> = []
  for (const item of items) {
    const current = tiers.at(-1)
    if (current?.priority === item.effective_priority) {
      current.items.push(item)
    } else {
      tiers.push({ priority: item.effective_priority, items: [item] })
    }
  }
  return tiers
}

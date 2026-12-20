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
 * The priority a dragged Key takes when it lands between tiers, or null when
 * it already occupies the requested slot.
 *
 * Drag order is priority descending: dropping `before` a target outranks it,
 * dropping `after` ranks below it. A gap of at least two between neighbouring
 * tiers reuses the midpoint. Adjacent tiers have no room, so the cheaper side
 * is renumbered to make room, mirroring `planChannelPriorityMove` in the
 * gateway.
 */
export function planKeyRoutePriority(
  items: ModelKeyRouteItem[],
  movingId: string,
  targetId: string,
  position: 'before' | 'after'
): number | null {
  const moving = items.find((item) => item.entry_id === movingId)
  const target = items.find((item) => item.entry_id === targetId)
  if (!moving || !target || movingId === targetId) return null
  // Staying inside the same tier is a pure reorder: sharing a priority already
  // makes those Keys weighted peers, so the priority must not change.
  if (moving.effective_priority === target.effective_priority) return null
  const levels = [
    ...new Set(
      items
        .filter((item) => item.entry_id !== movingId)
        .map((item) => item.effective_priority)
    ),
  ].sort((left, right) => right - left)
  const targetIndex = levels.indexOf(target.effective_priority)
  if (targetIndex < 0) return null
  const index = targetIndex + (position === 'after' ? 1 : 0)
  let hi = index > 0 ? levels[index - 1] : MAX_KEY_ROUTE_PRIORITY + 1
  let lo = index < levels.length ? levels[index] : -MAX_KEY_ROUTE_PRIORITY - 1
  if (moving.effective_priority < hi && moving.effective_priority > lo) {
    return null
  }
  if (hi - lo < 2) {
    const counts = new Map<number, number>()
    for (const item of items) {
      if (item.entry_id === movingId) continue
      counts.set(
        item.effective_priority,
        (counts.get(item.effective_priority) ?? 0) + 1
      )
    }
    let up = index - 1
    let upCost = 0
    while (up >= 0) {
      upCost += counts.get(levels[up]) ?? 0
      const canStop =
        (up === 0 && levels[up] < MAX_KEY_ROUTE_PRIORITY) ||
        (up > 0 && levels[up - 1] - levels[up] > 1)
      if (canStop) break
      up--
    }
    let down = index
    let downCost = 0
    while (down < levels.length) {
      downCost += counts.get(levels[down]) ?? 0
      const canStop =
        (down === levels.length - 1 &&
          levels[down] > -MAX_KEY_ROUTE_PRIORITY) ||
        (down + 1 < levels.length && levels[down] - levels[down + 1] > 1)
      if (canStop) break
      down++
    }
    const canUp = up >= 0 && index > 0
    const canDown = down < levels.length && index < levels.length
    if (!canUp && !canDown) return null
    if (canUp && (!canDown || upCost < downCost)) {
      hi++
    } else {
      lo--
    }
  }
  if (index === 0) return Math.min(MAX_KEY_ROUTE_PRIORITY, lo + 10)
  if (index === levels.length) return Math.max(-MAX_KEY_ROUTE_PRIORITY, hi - 10)
  return lo + Math.trunc((hi - lo) / 2)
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

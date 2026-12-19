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
  useRef,
  useState,
  type KeyboardEvent,
  type PointerEvent,
} from 'react'

import { planKeyRoutePriority } from '../lib/key-route-priority'
import type { ModelKeyRouteItem } from '../types'

type KeyRouteDrop = {
  id: string
  targetId: string
  position: 'before' | 'after'
}

type KeyRouteGesture = {
  pointerId: number
  id: string
  revision: string
  startX: number
  startY: number
  drop: KeyRouteDrop | null
}

/** Exact string-ID permutations, not channel priority tiers or numeric IDs. */
export function useModelKeyRouteDrag(options: {
  items: ModelKeyRouteItem[]
  /** The rendered projection; all items are retained for the saved permutation. */
  visibleItems: ModelKeyRouteItem[]
  revision: string
  enabled: boolean
  save: (entryIds: string[], revision: string) => Promise<boolean>
  /** Applies the priority a drop implies to the dragged Key. */
  applyPriority?: (entryId: string, priority: number) => Promise<boolean>
  onDraggingChange: (dragging: boolean) => void
}) {
  const root = useRef<HTMLOListElement>(null)
  const gesture = useRef<KeyRouteGesture | null>(null)
  const latest = useRef(options)
  latest.current = options
  const [drop, setDrop] = useState<KeyRouteDrop | null>(null)
  const [sourceId, setSourceId] = useState<string | null>(null)

  const cancel = useCallback(() => {
    const current = gesture.current
    gesture.current = null
    if (current && root.current?.hasPointerCapture(current.pointerId)) {
      root.current.releasePointerCapture(current.pointerId)
    }
    setDrop(null)
    setSourceId(null)
    latest.current.onDraggingChange(false)
  }, [])

  function commit(next: KeyRouteDrop, revision: string): void {
    if (!latest.current.enabled) return
    const visible = latest.current.visibleItems
    if (
      !visible.some((item) => item.entry_id === next.id) ||
      !visible.some((item) => item.entry_id === next.targetId)
    ) {
      return
    }
    // Move exactly one Key in the complete snapshot. Filtering before saving or
    // swapping visible slots would reorder/drop hidden Keys. Remove the moved
    // ID from either array and the untouched subsequence is identical.
    const ids = latest.current.items.map((item) => item.entry_id)
    const remaining = ids.filter((id) => id !== next.id)
    const targetIndex = remaining.indexOf(next.targetId)
    if (!ids.includes(next.id) || targetIndex < 0) return
    const index = targetIndex + (next.position === 'after' ? 1 : 0)
    remaining.splice(index, 0, next.id)
    // The dropped position also decides the priority tier, so the saved order
    // and the dispatched priority describe the same layout.
    const priority = planKeyRoutePriority(
      latest.current.items,
      next.id,
      next.targetId,
      next.position
    )
    const applyPriority = latest.current.applyPriority
    const changedOrder = !remaining.every((id, i) => id === ids[i])
    if (!changedOrder && (priority === null || !applyPriority)) return
    const handle = root.current?.querySelector<HTMLButtonElement>(
      `[data-route-entry-id="${next.id}"] [data-key-route-drag-handle]`
    )
    const restoreFocus = handle === document.activeElement
    const save = changedOrder
      ? latest.current.save(remaining, revision)
      : Promise.resolve(true)
    void save
      .then((saved) => {
        // Read the callback at resolution time: a committed order publishes a
        // new revision that the priority write must carry.
        const apply = latest.current.applyPriority
        if (saved && priority !== null && apply) {
          return apply(next.id, priority)
        }
        return false
      })
      .then(() => {
        if (!restoreFocus) return
        requestAnimationFrame(() => {
          if (!handle?.isConnected) return
          if (
            document.activeElement === document.body ||
            document.activeElement === handle
          ) {
            handle.focus({ preventScroll: true })
          }
        })
      })
  }

  function start(event: PointerEvent<HTMLButtonElement>, id: string): void {
    if (!latest.current.enabled || gesture.current || event.button !== 0) {
      return
    }
    if (!root.current) return
    event.preventDefault()
    event.currentTarget.focus({ preventScroll: true })
    gesture.current = {
      pointerId: event.pointerId,
      id,
      revision: latest.current.revision,
      startX: event.clientX,
      startY: event.clientY,
      drop: null,
    }
    root.current.setPointerCapture(event.pointerId)
    latest.current.onDraggingChange(true)
    setSourceId(id)
  }

  function move(event: PointerEvent<HTMLOListElement>): void {
    const current = gesture.current
    const list = root.current
    if (!current || !list || current.pointerId !== event.pointerId) return
    if (
      Math.hypot(
        event.clientX - current.startX,
        event.clientY - current.startY
      ) < 4
    ) {
      if (current.drop) {
        current.drop = null
        setDrop(null)
      }
      return
    }
    const bounds = list.getBoundingClientRect()
    let target: HTMLElement | null = null
    let distance = Infinity
    if (
      event.clientX >= bounds.left &&
      event.clientX <= bounds.right &&
      event.clientY >= bounds.top &&
      event.clientY <= bounds.bottom
    ) {
      for (const card of list.querySelectorAll<HTMLElement>(
        '[data-route-entry-id]'
      )) {
        const rect = card.getBoundingClientRect()
        const dx = event.clientX - rect.left - rect.width / 2
        const dy = event.clientY - rect.top - rect.height / 2
        const squared = dx * dx + dy * dy
        if (squared < distance) {
          distance = squared
          target = card
        }
      }
    }
    let next: KeyRouteDrop | null = null
    const targetId = target?.dataset.routeEntryId
    if (target && targetId && targetId !== current.id) {
      const rect = target.getBoundingClientRect()
      next = {
        id: current.id,
        targetId,
        position:
          event.clientX < rect.left + rect.width / 2 ? 'before' : 'after',
      }
    }
    if (
      next?.targetId === current.drop?.targetId &&
      next?.position === current.drop?.position
    ) {
      return
    }
    current.drop = next
    setDrop(next)
  }

  function keyDown(event: KeyboardEvent<HTMLButtonElement>, id: string): void {
    if (event.key === 'Escape') {
      event.preventDefault()
      cancel()
      return
    }
    if (!latest.current.enabled || gesture.current) return
    let delta = 0
    if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') delta = -1
    if (event.key === 'ArrowRight' || event.key === 'ArrowDown') delta = 1
    if (!delta) return
    event.preventDefault()
    const index = latest.current.visibleItems.findIndex(
      (item) => item.entry_id === id
    )
    const target = latest.current.visibleItems[index + delta]
    if (index < 0 || !target) return
    commit(
      {
        id,
        targetId: target.entry_id,
        position: delta < 0 ? 'before' : 'after',
      },
      latest.current.revision
    )
  }

  const visibleIdentity = options.visibleItems
    .map((item) => item.entry_id)
    .join(',')
  useEffect(() => {
    cancel()
  }, [options.enabled, options.revision, visibleIdentity, cancel])
  useEffect(() => {
    const escape = (event: globalThis.KeyboardEvent) => {
      if (event.key === 'Escape') cancel()
    }
    window.addEventListener('blur', cancel)
    window.addEventListener('resize', cancel)
    window.addEventListener('keydown', escape)
    return () => {
      window.removeEventListener('blur', cancel)
      window.removeEventListener('resize', cancel)
      window.removeEventListener('keydown', escape)
      gesture.current = null
      latest.current.onDraggingChange(false)
    }
  }, [cancel])

  return {
    root,
    drop,
    sourceId,
    start,
    keyDown,
    rootEvents: {
      onPointerMove: move,
      onPointerUp: (event: PointerEvent<HTMLOListElement>) => {
        const current = gesture.current
        if (!current || current.pointerId !== event.pointerId) return
        move(event)
        const selected = current.drop
        cancel()
        if (selected) commit(selected, current.revision)
      },
      onPointerCancel: cancel,
      onLostPointerCapture: cancel,
    },
  }
}

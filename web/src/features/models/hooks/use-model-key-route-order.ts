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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'

import {
  isKeyRoutingPriority,
  isKeyRoutingWeight,
} from '@/features/channels/lib/key-routing-policy'
import { hasPermission } from '@/lib/admin-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { isServerErrorCancelled } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { modelKeyRouteQueryKeys } from '../lib/query-keys'
import {
  applyModelKeyRouteGlobal,
  getModelKeyRouteOrder,
  resetModelKeyRouteOrder,
  saveModelKeyRouteOrder,
  saveModelKeyRouteSettings,
  saveModelKeyRouteSettingsBatch,
} from '../model-key-route-api'
import type {
  ModelChannelPriorityQueryIdentity,
  ModelKeyRouteApplyGlobal,
  ModelKeyRouteOrder,
  ModelKeyRoutePriorityChange,
  ModelKeyRouteReset,
  ModelKeyRouteSave,
  ModelKeyRouteSettings,
  ModelKeyRouteSettingsBatch,
} from '../types'

type RouteWrite =
  | { kind: 'save'; request: ModelKeyRouteSave }
  | { kind: 'reset'; request: ModelKeyRouteReset }
  | { kind: 'settings'; request: ModelKeyRouteSettings }
  | { kind: 'settings-batch'; request: ModelKeyRouteSettingsBatch }
  | { kind: 'apply-global'; request: ModelKeyRouteApplyGlobal }

// Share read capacity across rendered cards; TanStack Query owns caching,
// deduplication, retries and cancellation for each exact query identity.
const MAX_CONCURRENT_KEY_ROUTE_READS = 4

/** Base cadence; the catalog lengthens it when many visible cards are expanded. */
export const MODEL_KEY_ROUTE_REFRESH_MS = 30_000

const waitingKeyRouteReads: Array<() => void> = []
let activeKeyRouteReads = 0

async function readModelKeyRouteOrder(
  model: string,
  group: string,
  signal: AbortSignal
): Promise<ModelKeyRouteOrder> {
  signal.throwIfAborted()
  await new Promise<void>((resolve, reject) => {
    const start = () => {
      signal.removeEventListener('abort', cancel)
      activeKeyRouteReads += 1
      resolve()
    }
    const cancel = () => {
      const index = waitingKeyRouteReads.indexOf(start)
      if (index !== -1) waitingKeyRouteReads.splice(index, 1)
      reject(signal.reason)
    }
    if (activeKeyRouteReads < MAX_CONCURRENT_KEY_ROUTE_READS) {
      start()
    } else {
      waitingKeyRouteReads.push(start)
      signal.addEventListener('abort', cancel, { once: true })
    }
  })
  try {
    signal.throwIfAborted()
    return await getModelKeyRouteOrder(model, group, signal)
  } finally {
    activeKeyRouteReads -= 1
    waitingKeyRouteReads.shift()?.()
  }
}

export function useModelKeyRouteOrder(props: {
  model: string
  group: string
  identity: ModelChannelPriorityQueryIdentity
  sessionId?: string
  expanded: boolean
  visible: boolean
  refreshInterval: number
  available: boolean
  editing?: boolean
}) {
  const client = useQueryClient()
  const mounted = useRef(true)
  const busy = useRef(false)
  const available = useRef(props.available)
  available.current = props.available
  const expanded = useRef(props.expanded)
  expanded.current = props.expanded
  const controller = useRef<AbortController | null>(null)
  const [saving, setSaving] = useState(false)
  const [dragging, setDragging] = useState(false)
  const [optimisticOrder, setOptimisticOrder] =
    useState<ModelKeyRouteOrder | null>(null)
  const queryKey = modelKeyRouteQueryKeys.order(
    props.model,
    props.group,
    props.identity,
    props.sessionId
  )
  const query = useQuery({
    queryKey,
    queryFn: ({ signal }) =>
      readModelKeyRouteOrder(props.model, props.group, signal),
    // Offscreen expanded cards keep their snapshot without spending the page's
    // polling allowance. They resume when visible; collapsed cards never read.
    enabled:
      props.available &&
      props.identity.canRead &&
      props.expanded &&
      props.visible &&
      !saving &&
      !dragging &&
      !props.editing,
    staleTime: props.refreshInterval,
    refetchInterval:
      props.expanded && props.visible ? props.refreshInterval : false,
    refetchIntervalInBackground: false,
    refetchOnReconnect: props.expanded && props.visible,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const snapshot =
    props.available && !query.isError && query.data?.group === props.group
      ? (optimisticOrder ?? query.data)
      : undefined
  const mutation = useMutation({
    mutationFn: (operation: RouteWrite & { signal: AbortSignal }) => {
      if (operation.kind === 'reset') {
        return resetModelKeyRouteOrder(operation.request, operation.signal)
      }
      if (operation.kind === 'settings') {
        return saveModelKeyRouteSettings(operation.request, operation.signal)
      }
      if (operation.kind === 'settings-batch') {
        return saveModelKeyRouteSettingsBatch(
          operation.request,
          operation.signal
        )
      }
      if (operation.kind === 'apply-global') {
        return applyModelKeyRouteGlobal(operation.request, operation.signal)
      }
      return saveModelKeyRouteOrder(operation.request, operation.signal)
    },
    meta: { errorToast: false },
  })

  function isCurrent(): boolean {
    const auth = useAuthStore.getState().auth
    const user = auth.user
    return !!(
      mounted.current &&
      available.current &&
      user &&
      auth.session?.sid === props.sessionId &&
      user.id === props.identity.userId &&
      user.role === props.identity.role &&
      user.role >= ROLE.ADMIN &&
      hasPermission(user, 'channel', 'read') === props.identity.canRead &&
      hasPermission(user, 'channel', 'write') === props.identity.canWrite
    )
  }

  async function persist(operation: RouteWrite): Promise<ModelKeyRouteOrder | null> {
    if (!snapshot || busy.current || !props.identity.canWrite) return null
    if (!isCurrent()) return null
    busy.current = true
    setSaving(true)
    const previous = snapshot
    const writeController = new AbortController()
    controller.current = writeController
    try {
      await client.cancelQueries({ queryKey, exact: true })
      if (!isCurrent() || writeController.signal.aborted) return null
      if (operation.kind === 'save') {
        const itemsById = new Map(
          previous.items.map((item) => [item.entry_id, item])
        )
        // The single save writes order and tier together, so the optimistic
        // snapshot applies both and matches what the server returns.
        const priorities = new Map(
          (operation.request.priority_changes ?? []).map((change) => [
            change.entry_id,
            change.priority,
          ])
        )
        setOptimisticOrder({
          ...previous,
          custom: true,
          custom_scope: props.group === '' ? 'all' : 'group',
          items: operation.request.entry_ids.flatMap((id) => {
            const item = itemsById.get(id)
            if (!item) return []
            const priority = priorities.get(id)
            return [
              priority === undefined
                ? item
                : {
                    ...item,
                    priority_override: priority,
                    // A null override falls back to the Key's own priority.
                    effective_priority:
                      priority ?? item.entry_priority ?? 0,
                  },
            ]
          }),
        })
      }
      const result = await mutation.mutateAsync({
        ...operation,
        signal: writeController.signal,
      })
      if (
        !isCurrent() ||
        writeController.signal.aborted ||
        result.model !== previous.model ||
        result.group !== props.group
      ) {
        return null
      }
      if (operation.kind === 'settings') {
        const saved = result.items.find(
          (item) => item.entry_id === operation.request.entry_id
        )
        if (
          !saved ||
          saved.priority_override !== operation.request.priority ||
          saved.weight_override !== operation.request.weight
        ) {
          throw new Error('Key route changed. Refresh and try again.')
        }
      }
      if (operation.kind === 'settings-batch') {
        for (const entryId of operation.request.entry_ids) {
          const saved = result.items.find((item) => item.entry_id === entryId)
          if (
            !saved ||
            saved.priority_override !== operation.request.priority ||
            saved.weight_override !== operation.request.weight
          ) {
            throw new Error('Key route changed. Refresh and try again.')
          }
        }
      }
      if (operation.kind === 'save') {
        for (const change of operation.request.priority_changes ?? []) {
          const saved = result.items.find(
            (item) => item.entry_id === change.entry_id
          )
          if (!saved || saved.priority_override !== change.priority) {
            throw new Error('Key route changed. Refresh and try again.')
          }
        }
      }
      if (operation.kind === 'apply-global') {
        const affected = { queryKey: modelKeyRouteQueryKeys.model(props.model) }
        await client.cancelQueries(affected)
        if (!isCurrent() || writeController.signal.aborted) return null
        await client.invalidateQueries(affected)
      } else {
        await client.cancelQueries({ queryKey, exact: true })
      }
      if (!isCurrent() || writeController.signal.aborted) return null
      client.setQueryData(queryKey, result)
      return result
    } catch (error: unknown) {
      if (isCurrent() && !isServerErrorCancelled(error)) {
        setOptimisticOrder(null)
        handleServerError(error)
        if (operation.kind === 'settings' && expanded.current) {
          // Refresh the CAS revision without unmounting the open draft editor.
          const refreshed = await query.refetch()
          if (refreshed.isError) {
            await client.invalidateQueries({
              queryKey,
              exact: true,
              refetchType: 'none',
            })
          }
        } else if (expanded.current) {
          await query.refetch()
        } else {
          // Mark the collapsed snapshot stale without an immediate refetch.
          await client.invalidateQueries({
            queryKey,
            exact: true,
            refetchType: 'none',
          })
        }
      }
      return null
    } finally {
      busy.current = false
      controller.current = null
      if (mounted.current) {
        setOptimisticOrder(null)
        setSaving(false)
      }
    }
  }

  function save(
    entryIds: string[],
    revision: string,
    priorityChanges: ModelKeyRoutePriorityChange[] = []
  ): Promise<boolean> {
    // The permutation and the tiers a drop implies are one atomic write, so the
    // server never publishes an order whose priorities still describe the old
    // layout. An empty change set is omitted, keeping the legacy body shape.
    return persist({
      kind: 'save',
      request: {
        model: props.model,
        group: props.group,
        revision,
        entry_ids: entryIds,
        ...(priorityChanges.length > 0
          ? { priority_changes: priorityChanges }
          : {}),
      },
    }).then((result) => result !== null)
  }

  /**
   * Renumbers the complete list in display order, keeping the highest priority
   * first. Returns the published snapshot so the caller can undo with its
   * revision and the overrides it replaced; null means nothing was saved.
   */
  function renumber(
    entryIds: string[],
    revision: string,
    priorityChanges: ModelKeyRoutePriorityChange[]
  ): Promise<ModelKeyRouteOrder | null> {
    return persist({
      kind: 'save',
      request: {
        model: props.model,
        group: props.group,
        revision,
        entry_ids: entryIds,
        ...(priorityChanges.length > 0
          ? { priority_changes: priorityChanges }
          : {}),
      },
    })
  }

  function settings(
    entryId: string,
    revision: string,
    priority: number | null,
    weight: number | null
  ): Promise<boolean> {
    if (
      !/^[1-9]\d*$/.test(entryId) ||
      !snapshot?.items.some((item) => item.entry_id === entryId) ||
      !isKeyRoutingPriority(priority) ||
      !isKeyRoutingWeight(weight)
    ) {
      return Promise.resolve(false)
    }
    return persist({
      kind: 'settings',
      request: {
        model: props.model,
        group: props.group,
        revision,
        entry_id: entryId,
        priority,
        weight,
      },
    }).then((result) => result !== null)
  }

  function settingsBatch(
    entryIds: string[],
    revision: string,
    priority: number | null,
    weight: number | null
  ): Promise<boolean> {
    const unique = [...new Set(entryIds)]
    if (
      unique.length === 0 ||
      unique.length !== entryIds.length ||
      unique.some(
        (entryId) =>
          !/^[1-9]\d*$/.test(entryId) ||
          !snapshot?.items.some((item) => item.entry_id === entryId)
      ) ||
      !isKeyRoutingPriority(priority) ||
      !isKeyRoutingWeight(weight)
    ) {
      return Promise.resolve(false)
    }
    return persist({
      kind: 'settings-batch',
      request: {
        model: props.model,
        group: props.group,
        revision,
        entry_ids: unique,
        priority,
        weight,
      },
    }).then((result) => result !== null)
  }

  function reset(revision: string): Promise<boolean> {
    return persist({
      kind: 'reset',
      request: {
        model: props.model,
        group: props.group,
        revision,
      },
    }).then((result) => result !== null)
  }

  function applyGlobal(
    revision: string,
    globalRevision: string
  ): Promise<boolean> {
    if (!revision || !globalRevision) return Promise.resolve(false)
    return persist({
      kind: 'apply-global',
      request: {
        model: props.model,
        group: props.group,
        revision,
        global_revision: globalRevision,
      },
    }).then((result) => result !== null)
  }

  useEffect(() => {
    if (!props.available) controller.current?.abort()
  }, [props.available])
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
      controller.current?.abort()
    }
  }, [])

  return {
    query,
    snapshot,
    saving,
    dragging,
    setDragging,
    save,
    renumber,
    reset,
    applyGlobal,
    settings,
    settingsBatch,
  }
}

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

import { hasPermission } from '@/lib/admin-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { isServerErrorCancelled } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { modelKeyRouteQueryKeys } from '../lib/query-keys'
import {
  getModelKeyRouteOrder,
  resetModelKeyRouteOrder,
  saveModelKeyRouteOrder,
} from '../model-key-route-api'
import type {
  ModelChannelPriorityQueryIdentity,
  ModelKeyRouteOrder,
  ModelKeyRouteReset,
  ModelKeyRouteSave,
} from '../types'

type RouteWrite =
  | { kind: 'save'; request: ModelKeyRouteSave }
  | { kind: 'reset'; request: ModelKeyRouteReset }

// Share read capacity across rendered cards; TanStack Query owns caching,
// deduplication, retries and cancellation for each exact query identity.
const MAX_CONCURRENT_KEY_ROUTE_READS = 4

/**
 * An expanded card refreshes its Key order on this cadence. The order request
 * also carries concurrency limits, so a slower cadence keeps a large routing
 * page (many expanded cards) inside the management API's per-IP budget while a
 * channel save invalidates the query directly.
 */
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
  available: boolean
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
    // Collapsed cards must not fetch at all: one request per rendered model
    // exhausts the per-IP management budget on a large catalog.
    enabled:
      props.available &&
      props.identity.canRead &&
      props.expanded &&
      !saving &&
      !dragging,
    staleTime: MODEL_KEY_ROUTE_REFRESH_MS,
    refetchInterval: props.expanded ? MODEL_KEY_ROUTE_REFRESH_MS : false,
    refetchIntervalInBackground: false,
    refetchOnReconnect: props.expanded,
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

  async function persist(operation: RouteWrite): Promise<boolean> {
    if (!snapshot || busy.current || !props.identity.canWrite || !isCurrent()) {
      return false
    }
    busy.current = true
    setSaving(true)
    const previous = snapshot
    const writeController = new AbortController()
    controller.current = writeController
    try {
      await client.cancelQueries({ queryKey, exact: true })
      if (!isCurrent() || writeController.signal.aborted) return false
      if (operation.kind === 'save') {
        const itemsById = new Map(
          previous.items.map((item) => [item.entry_id, item])
        )
        setOptimisticOrder({
          ...previous,
          custom: true,
          custom_scope: props.group === '' ? 'all' : 'group',
          items: operation.request.entry_ids.flatMap((id) => {
            const item = itemsById.get(id)
            return item ? [item] : []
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
        return false
      }
      await client.cancelQueries({ queryKey, exact: true })
      if (!isCurrent() || writeController.signal.aborted) return false
      client.setQueryData(queryKey, result)
      return true
    } catch (error: unknown) {
      if (isCurrent() && !isServerErrorCancelled(error)) {
        setOptimisticOrder(null)
        handleServerError(error)
        if (expanded.current) {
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
      return false
    } finally {
      busy.current = false
      controller.current = null
      if (mounted.current) {
        setOptimisticOrder(null)
        setSaving(false)
      }
    }
  }

  function save(entryIds: string[], revision: string): Promise<boolean> {
    return persist({
      kind: 'save',
      request: {
        model: props.model,
        group: props.group,
        revision,
        entry_ids: entryIds,
      },
    })
  }

  function reset(revision: string): Promise<boolean> {
    return persist({
      kind: 'reset',
      request: {
        model: props.model,
        group: props.group,
        revision,
      },
    })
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

  return { query, snapshot, saving, dragging, setDragging, save, reset }
}

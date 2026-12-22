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
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  previewPriorityDrop,
  type PriorityChange,
  type PriorityDrop,
  type PriorityPreviewState,
} from '@/features/channels/lib/channel-priority-order'
import { hasPermission } from '@/lib/admin-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { isServerErrorCancelled } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  modelChannelPriorityQueryKeys,
  modelKeyRouteQueryKeys,
} from '../lib/query-keys'
import {
  getModelChannelPriorityOrder,
  reorderModelChannelPriority,
  resetModelChannelPriority,
} from '../model-priority-api'
import type {
  ModelChannelPriorityMove,
  ModelChannelPriorityOrder,
  ModelChannelPriorityQueryIdentity,
  ModelChannelPriorityReset,
} from '../types'

type PriorityWrite =
  | { kind: 'reorder'; request: ModelChannelPriorityMove }
  | { kind: 'reset'; request: ModelChannelPriorityReset }

type PrioritySession = {
  revision: string
  drop: PriorityDrop | null
  serial: number
}

export function useModelRoutingPriority(props: {
  model: string
  group: string
  identity: ModelChannelPriorityQueryIdentity
  sessionId?: string
  available: boolean
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const mounted = useRef(true)
  const available = useRef(props.available)
  available.current = props.available
  const busy = useRef(false)
  const session = useRef<PrioritySession | null>(null)
  const previewController = useRef<AbortController | null>(null)
  const writeController = useRef<AbortController | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const [active, setActive] = useState(false)
  const [saving, setSaving] = useState(false)
  const [optimisticDrop, setOptimisticDrop] = useState<PriorityDrop | null>(
    null
  )
  const [lastMove, setLastMove] = useState<ModelChannelPriorityOrder | null>(
    null
  )
  const [previewStore] = useState(() => {
    const listeners = new Set<() => void>()
    let snapshot: PriorityPreviewState = {
      drop: null,
      preview: null,
      preparing: false,
    }
    return {
      getSnapshot: () => snapshot,
      subscribe: (listener: () => void) => {
        listeners.add(listener)
        return () => {
          listeners.delete(listener)
        }
      },
      publish: (next: PriorityPreviewState) => {
        snapshot = next
        for (const listener of listeners) listener()
      },
    }
  })
  const queryKey = modelChannelPriorityQueryKeys.order(
    props.model,
    props.group,
    props.identity,
    props.sessionId
  )
  const query = useQuery({
    queryKey,
    queryFn: ({ signal }) =>
      getModelChannelPriorityOrder(props.model, props.group, signal),
    enabled: props.available && props.identity.canRead && props.model !== '',
    meta: { errorToast: false },
  })
  const snapshot =
    props.available &&
    props.identity.canRead &&
    !query.isError &&
    query.data?.model === props.model &&
    query.data?.group === props.group
      ? query.data
      : undefined
  const mutation = useMutation({
    mutationFn: (operation: PriorityWrite & { signal: AbortSignal }) => {
      if (operation.kind === 'reset') {
        return resetModelChannelPriority(operation.request, operation.signal)
      }
      return reorderModelChannelPriority(operation.request, operation.signal)
    },
    meta: { errorToast: false },
  })

  function isCurrent(): boolean {
    const auth = useAuthStore.getState().auth
    const user = auth.user
    if (!mounted.current || !available.current || !user) return false
    return (
      auth.session?.sid === props.sessionId &&
      user.id === props.identity.userId &&
      user.role === props.identity.role &&
      user.role >= ROLE.ADMIN &&
      hasPermission(user, 'channel', 'read') === props.identity.canRead &&
      hasPermission(user, 'channel', 'write') === props.identity.canWrite
    )
  }

  const cancel = useCallback(() => {
    clearTimeout(timer.current)
    previewController.current?.abort()
    previewController.current = null
    session.current = null
    setActive(false)
    setOptimisticDrop(null)
    previewStore.publish({ drop: null, preview: null, preparing: false })
  }, [previewStore])

  function refresh(): void {
    void client.invalidateQueries({
      queryKey: modelChannelPriorityQueryKeys.orders(),
    })
    void client.invalidateQueries({
      queryKey: modelChannelPriorityQueryKeys.models(props.identity),
    })
    // Inherited Key order and its revision resolve these channel priorities.
    void client.invalidateQueries({
      queryKey: modelKeyRouteQueryKeys.model(props.model),
    })
  }

  function begin(): void {
    if (!props.identity.canWrite || !snapshot || busy.current || !isCurrent()) {
      return
    }
    cancel()
    session.current = { revision: snapshot.revision, drop: null, serial: 0 }
    setActive(true)
  }

  function select(drop: PriorityDrop | null): void {
    const current = session.current
    if (!current || busy.current || !isCurrent()) return
    clearTimeout(timer.current)
    previewController.current?.abort()
    current.drop = drop
    current.serial++
    previewStore.publish({ drop, preview: null, preparing: drop !== null })
    if (!drop) return
    const serial = current.serial
    timer.current = setTimeout(() => {
      if (session.current !== current || busy.current || !isCurrent()) return
      const controller = new AbortController()
      previewController.current = controller
      void reorderModelChannelPriority(
        {
          model: props.model,
          group: props.group,
          revision: current.revision,
          ...drop,
          preview: true,
        },
        controller.signal
      )
        .then((result) => {
          if (
            controller.signal.aborted ||
            session.current !== current ||
            current.serial !== serial ||
            busy.current ||
            !isCurrent() ||
            result.model !== props.model ||
            result.group !== props.group
          ) {
            return
          }
          previewStore.publish({
            drop,
            preparing: false,
            preview: {
              revision: result.revision,
              items: result.items.map((item) => ({
                id: item.id,
                priority: item.effective_priority,
              })),
              changes: result.changes,
            },
          })
        })
        .catch((error: unknown) => {
          if (
            controller.signal.aborted ||
            session.current !== current ||
            current.serial !== serial ||
            busy.current ||
            !isCurrent() ||
            isServerErrorCancelled(error)
          ) {
            return
          }
          cancel()
          setLastMove(null)
          handleServerError(error)
          refresh()
        })
    }, 200)
  }

  async function persist(
    operation: PriorityWrite
  ): Promise<ModelChannelPriorityOrder | null> {
    if (!props.identity.canWrite || !snapshot || busy.current || !isCurrent()) {
      return null
    }
    busy.current = true
    setSaving(true)
    clearTimeout(timer.current)
    previewController.current?.abort()
    const controller = new AbortController()
    writeController.current = controller
    try {
      await client.cancelQueries({ queryKey, exact: true })
      if (!isCurrent() || controller.signal.aborted) return null
      const result = await mutation.mutateAsync({
        ...operation,
        signal: controller.signal,
      })
      if (
        !isCurrent() ||
        controller.signal.aborted ||
        result.model !== props.model ||
        result.group !== props.group
      ) {
        return null
      }
      // A read started while saving must not replace the committed response.
      await client.cancelQueries({ queryKey, exact: true })
      if (!isCurrent() || controller.signal.aborted) return null
      client.setQueryData(queryKey, result)
      const canUndo =
        operation.kind === 'reorder' &&
        operation.request.restore === undefined &&
        result.changes.length > 0
      setLastMove(canUndo ? result : null)
      if (operation.kind === 'reset') {
        toast.success(t('Model priority scope reset'))
      } else if (
        operation.request.restore === undefined &&
        result.changes.length > 0
      ) {
        // A restore is the renumber or undo write; its caller owns the only
        // message for it, so the shared save notice would be a second toast.
        toast.success(t('Model priorities saved'))
      }
      refresh()
      return result
    } catch (error: unknown) {
      if (isCurrent() && !isServerErrorCancelled(error)) {
        setLastMove(null)
        handleServerError(error)
        refresh()
      }
      return null
    } finally {
      busy.current = false
      writeController.current = null
      if (mounted.current) {
        setSaving(false)
        cancel()
      }
    }
  }

  async function commit(): Promise<void> {
    const current = session.current
    if (busy.current) return
    if (
      !current?.drop ||
      !props.identity.canWrite ||
      !snapshot ||
      !isCurrent()
    ) {
      cancel()
      return
    }
    setOptimisticDrop(current.drop)
    await persist({
      kind: 'reorder',
      request: {
        model: props.model,
        group: props.group,
        revision: current.revision,
        ...current.drop,
      },
    })
  }

  /**
   * Applies a nullable-state restore to the complete scope. The caller builds
   * the changes from the scope it numbered, so undo writes back the exact
   * overrides the renumber replaced, including null (inherited).
   */
  async function renumber(
    revision: string,
    restore: PriorityChange[]
  ): Promise<ModelChannelPriorityOrder | null> {
    if (restore.length === 0) return null
    return persist({
      kind: 'reorder',
      request: {
        model: props.model,
        group: props.group,
        revision,
        restore,
      },
    })
  }

  const undo = lastMove?.revision === snapshot?.revision ? lastMove : null

  async function restore(): Promise<void> {
    if (!undo) return
    await persist({
      kind: 'reorder',
      request: {
        model: props.model,
        group: props.group,
        revision: undo.revision,
        restore: undo.changes.map((change) => ({
          id: change.id,
          previous: change.priority,
          priority: change.previous,
        })),
      },
    })
  }

  async function reset(revision: string, onSettled: () => void): Promise<void> {
    await persist({
      kind: 'reset',
      request: { model: props.model, group: props.group, revision },
    })
    if (isCurrent()) onSettled()
  }

  useEffect(() => {
    if (!props.available) {
      writeController.current?.abort()
      cancel()
      return
    }
    if (!busy.current) cancel()
  }, [props.available, snapshot?.revision, cancel])
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
      clearTimeout(timer.current)
      previewController.current?.abort()
      writeController.current?.abort()
      session.current = null
    }
  }, [])

  const channels = useMemo(
    () =>
      (snapshot?.items ?? []).map((item) => ({
        ...item,
        priority: item.effective_priority,
      })),
    [snapshot]
  )
  const items = useMemo(
    () =>
      optimisticDrop
        ? previewPriorityDrop(channels, optimisticDrop, true, 'asc')
        : channels,
    [channels, optimisticDrop]
  )

  return {
    query,
    snapshot,
    channels,
    items,
    previewStore,
    active,
    saving,
    undo,
    begin,
    select,
    commit,
    cancel,
    restore,
    renumber,
    reset,
  }
}

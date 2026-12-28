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
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { setProxyNodeEnabled, setProxyNodesEnabled } from '../api'
import type { ProxyNode } from '../types'
import { runInSession, useProxySession } from './use-proxy-session'

export interface NodeBatch {
  enabled: boolean
  running: boolean
  done: number
  total: number
  failures: { node: ProxyNode; reason: string }[]
  /** Set when the run stopped before every node was sent. */
  error: string
  /** What a retry sends: the failed nodes, or all of them after an error. */
  remaining: readonly ProxyNode[]
}

export interface NodeSwitches {
  /** Nodes whose own switch is being saved. */
  saving: ReadonlySet<number>
  /** Why the last change of a node's own switch failed. */
  errors: Readonly<Record<number, string>>
  /** The last change of many nodes, running or finished. */
  batch: NodeBatch | null
  toggle: (node: ProxyNode) => Promise<void>
  setMany: (nodes: readonly ProxyNode[], enabled: boolean) => Promise<void>
  dismissBatch: () => void
}

/** Enables and disables subscription nodes and groups. */
export function useNodeSwitches(): NodeSwitches {
  const { t } = useTranslation()
  const client = useQueryClient()
  const session = useProxySession()
  const [saving, setSaving] = useState<NodeSwitches['saving']>(new Set())
  const [errors, setErrors] = useState<NodeSwitches['errors']>({})
  const [batch, setBatch] = useState<NodeBatch | null>(null)

  const reload = () =>
    Promise.all([
      client.invalidateQueries({
        queryKey: [...session.queryKey, 'subscription-nodes'],
      }),
      client.invalidateQueries({
        queryKey: [...session.queryKey, 'proxy-cluster'],
      }),
    ])

  const toggle = async (node: ProxyNode) => {
    if (saving.has(node.id)) return
    setSaving((previous) => new Set(previous).add(node.id))
    let error = ''
    try {
      await runInSession(session, undefined, (signal) =>
        setProxyNodeEnabled(node.id, !node.enabled, signal)
      )
      // The switch turns with the reloaded row, never ahead of the server.
      await reload()
    } catch (failure) {
      if (!session.isCurrent()) return
      markServerErrorHandled(failure)
      error = getServerErrorMessage(failure, t('Failed to update node'))
    }
    setErrors(({ [node.id]: _previous, ...others }) =>
      error ? { ...others, [node.id]: error } : others
    )
    setSaving((previous) => {
      const next = new Set(previous)
      next.delete(node.id)
      return next
    })
  }

  const setMany = async (nodes: readonly ProxyNode[], enabled: boolean) => {
    if (batch?.running || nodes.length === 0) return
    const byId = new Map(nodes.map((node) => [node.id, node]))
    let state: NodeBatch = {
      enabled,
      running: true,
      done: 0,
      total: byId.size,
      failures: [],
      error: '',
      remaining: [],
    }
    const update = (change: Partial<NodeBatch>) => {
      state = { ...state, ...change }
      setBatch(state)
    }
    update({})
    try {
      const failed = await runInSession(session, undefined, (signal) =>
        setProxyNodesEnabled([...byId.keys()], enabled, signal, (done) =>
          update({ done })
        )
      )
      const failures = failed.flatMap(({ id, reason }) => {
        const node = byId.get(id)
        return node ? [{ node, reason }] : []
      })
      update({
        running: false,
        failures,
        remaining: failures.map((failure) => failure.node),
      })
    } catch (failure) {
      if (!session.isCurrent()) return
      markServerErrorHandled(failure)
      update({
        running: false,
        error: getServerErrorMessage(failure, t('Failed to update nodes')),
        remaining: nodes,
      })
    }
    await reload()
  }

  return {
    saving,
    errors,
    batch,
    toggle,
    setMany,
    dismissBatch: () => setBatch(null),
  }
}

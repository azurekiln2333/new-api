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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { NodeUpdateDialog } from '../components/node-update-dialog'
import { nodeUpdateTargetReady } from '../node-update'
import type { NodeUpdateStatusResponse, NodeUpdateTargetsResponse } from '../types'

const targetsResponse: NodeUpdateTargetsResponse = {
  success: true,
  message: '',
  data: {
    self: 'node-a',
    nodes: [
      { node_name: 'node-a', online: true, update_capable: true },
      { node_name: 'node-b', online: true, update_capable: true },
      { node_name: 'node-c', online: true, update_capable: false },
      { node_name: 'node-d', online: false, update_capable: true },
    ],
  },
}

const runningTask: NonNullable<NodeUpdateStatusResponse['data']> = {
  id: 7,
  task_id: '7',
  type: 'node_update',
  status: 'running',
  error: '',
  created_at: 1730650000,
  updated_at: 1730650001,
  state: {
    mode: 'rolling',
    current: 'node-b',
    progress: 50,
    total: 2,
    processed: 1,
    nodes: [
      { node_name: 'node-a', status: 'pending' },
      { node_name: 'node-b', status: 'restarting' },
    ],
  },
}

const proofResponse = {
  success: true,
  data: {
    scope: 'instance_update.trigger',
    methods: [{ method: 'session', available: true }],
    oauth_providers: [],
    password_encryption_enabled: false,
  },
}

function mockApi() {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/system-info/update/targets') {
      return { data: targetsResponse }
    }
    if (url === '/api/system-info/update/status') {
      return { data: { success: true, message: '', data: null } }
    }
    if (url === '/api/verify/methods') {
      return { data: proofResponse }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/verify') {
      return {
        data: {
          success: true,
          data: {
            proof_token: 'proof-1',
            scope: 'instance_update.trigger',
            method: 'session',
            expires_at: Math.floor(Date.now() / 1000) + 60,
          },
        },
      }
    }
    if (url === '/api/system-info/update') {
      return { data: { success: true, message: '', data: runningTask } }
    }
    throw new Error(`Unexpected POST ${url}`)
  })
  return { get, post }
}

function renderDialog(onTriggered = vi.fn()) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <NodeUpdateDialog
        open
        onOpenChange={vi.fn()}
        onTriggered={onTriggered}
      />
    </QueryClientProvider>
  )
  return { client, onTriggered }
}

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.setUser(null)
  vi.restoreAllMocks()
})

test('target readiness requires an online node with a configured updater', () => {
  expect(
    nodeUpdateTargetReady({
      node_name: 'a',
      online: true,
      update_capable: true,
    })
  ).toBe(true)
  expect(
    nodeUpdateTargetReady({
      node_name: 'a',
      online: true,
      update_capable: false,
    })
  ).toBe(false)
  expect(
    nodeUpdateTargetReady({
      node_name: 'a',
      online: false,
      update_capable: true,
    })
  ).toBe(false)
})

test('only ready nodes are selectable and show why the others cannot update', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  mockApi()
  renderDialog()

  const dialog = await screen.findByRole('dialog')
  await waitFor(() =>
    expect(within(dialog).getAllByRole('checkbox')).toHaveLength(4)
  )
  const boxes = within(dialog).getAllByRole('checkbox')
  expect(boxes[0]).toBeChecked()
  expect(boxes[1]).toBeChecked()
  expect(boxes[2]).toHaveAttribute('aria-disabled', 'true')
  expect(boxes[2]).not.toBeChecked()
  expect(boxes[3]).toHaveAttribute('aria-disabled', 'true')

  expect(within(dialog).getByText('This node')).toBeVisible()
  expect(within(dialog).getByText('Updater not configured')).toBeVisible()
  expect(within(dialog).getByText('Offline')).toBeVisible()
  expect(
    within(dialog).getByRole('button', { name: 'Update 2 nodes' })
  ).toBeEnabled()
})

test('submitting requests step-up for the chosen mode and sorted nodes', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const { post } = mockApi()
  const user = userEvent.setup()
  const onTriggered = vi.fn()
  renderDialog(onTriggered)

  const dialog = await screen.findByRole('dialog')
  const parallel = await within(dialog).findByRole('radio', {
    name: /All at once \(parallel\)/,
  })
  await user.click(parallel)
  await user.click(
    within(dialog).getByRole('button', { name: 'Update 2 nodes' })
  )

  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/system-info/update',
      JSON.stringify({ mode: 'parallel', nodes: ['node-a', 'node-b'] }),
      expect.objectContaining({
        headers: {
          'Content-Type': 'application/json',
          'X-Security-Proof': 'proof-1',
        },
      })
    )
  )
  await waitFor(() => expect(onTriggered).toHaveBeenCalledTimes(1))
})

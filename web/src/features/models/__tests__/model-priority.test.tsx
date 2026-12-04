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
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
  act,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Toaster, toast } from 'sonner'
import { afterEach, expect, test, vi } from 'vitest'

import { ChannelPriorityGuide } from '@/features/channels/components/channel-priority-guide'
import { Models } from '@/features/models'
import { modelChannelPriorityQueryKeys } from '@/features/models/lib/query-keys'
import type {
  ModelChannelPriorityItem,
  ModelChannelPriorityModel,
  ModelChannelPriorityMove,
  ModelChannelPriorityOrder,
} from '@/features/models/types'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

const models: ModelChannelPriorityModel[] = [
  {
    model: 'model-alpha',
    channel_count: 3,
    groups: ['default', 'premium'],
    override_scopes: ['', 'premium'],
  },
  {
    model: 'model-beta',
    channel_count: 3,
    groups: ['default'],
    override_scopes: ['default'],
  },
  {
    model: 'model-retired-group',
    channel_count: 0,
    groups: [],
    override_scopes: ['archived-group', '', 'auto'],
  },
]

function priorityItem(
  id: number,
  priority: number,
  source: ModelChannelPriorityItem['source'],
  groupPriority: number | null = null
): ModelChannelPriorityItem {
  return {
    id,
    name: `Channel ${id}`,
    type: 1,
    status: id === 30 ? 2 : 1,
    weight: id,
    channel_priority: priority,
    all_groups_priority: source === 'channel' ? null : priority,
    group_priority: groupPriority,
    effective_priority: groupPriority ?? priority,
    source,
  }
}

const initialOrder: ModelChannelPriorityOrder = {
  model: 'model-alpha',
  group: '',
  revision: 'alpha-all-v1',
  items: [
    priorityItem(10, 30, 'all_groups'),
    priorityItem(20, 20, 'all_groups'),
    priorityItem(30, 10, 'channel'),
  ],
  changes: [],
}

const movedOrder: ModelChannelPriorityOrder = {
  ...initialOrder,
  revision: 'alpha-all-v2',
  items: [
    priorityItem(10, 30, 'all_groups'),
    priorityItem(30, 25, 'all_groups'),
    priorityItem(20, 20, 'all_groups'),
  ],
  changes: [{ id: 30, previous: null, priority: 25 }],
}

const resetOrder: ModelChannelPriorityOrder = {
  model: 'model-beta',
  group: 'default',
  revision: 'beta-default-reset',
  items: [
    priorityItem(10, 30, 'channel'),
    priorityItem(20, 20, 'channel'),
    priorityItem(30, 10, 'channel'),
  ],
  changes: [],
}

const queries: QueryClient[] = []
let conflictNextReorder = false
let latestOrder = initialOrder
let catalogFailuresRemaining = 0
let catalogFailureStatus: number | undefined
let holdResetResponse = false
let releaseResetResponse: (() => void) | undefined
let releaseCatalogResponse: (() => void) | undefined
let catalogResponseGate: Promise<void> | undefined

function renderModelsPage(canWrite = true, canRead = true) {
  useAuthStore.getState().auth.setUser({
    id: 7,
    username: 'priority-admin',
    role: 10,
    permissions: {
      admin_permissions: {
        channel: { read: canRead, write: canWrite },
      },
    },
  })

  const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/channel/model_priority/models') {
      if (catalogFailuresRemaining > 0) {
        catalogFailuresRemaining--
        if (catalogFailureStatus !== undefined) {
          const status = catalogFailureStatus
          catalogFailureStatus = undefined
          throw Object.assign(new Error('Forbidden'), {
            response: { status },
          })
        }
        return {
          data: { success: false, message: 'Catalog refresh failed' },
        }
      }
      await catalogResponseGate
      return { data: { success: true, data: models } }
    }
    if (url === '/api/channel/model_priority/order') {
      const requestConfig = config as
        | { params?: Record<string, unknown> }
        | undefined
      const model = String(requestConfig?.params?.model ?? '')
      const group = String(requestConfig?.params?.group ?? '')
      if (latestOrder.model === model && latestOrder.group === group) {
        return { data: { success: true, data: latestOrder } }
      }
      if (model === 'model-retired-group' && group === 'archived-group') {
        return {
          data: {
            success: true,
            data: {
              model,
              group,
              revision: 'retired-archived-v1',
              items: [],
              changes: [],
            } satisfies ModelChannelPriorityOrder,
          },
        }
      }
      if (model === 'model-beta' && group === 'default') {
        return {
          data: {
            success: true,
            data: {
              ...resetOrder,
              items: [
                priorityItem(10, 30, 'group', 40),
                priorityItem(20, 20, 'all_groups'),
                priorityItem(30, 10, 'channel'),
              ],
              revision: 'beta-default-v1',
            },
          },
        }
      }
      if (model === 'model-beta') {
        return {
          data: {
            success: true,
            data: {
              ...initialOrder,
              model,
              revision: 'beta-all-v1',
            },
          },
        }
      }
      if (group === 'premium') {
        return {
          data: {
            success: true,
            data: {
              ...initialOrder,
              group,
              revision: 'alpha-premium-v1',
              items: [
                priorityItem(10, 30, 'group', 40),
                priorityItem(20, 20, 'all_groups'),
                priorityItem(30, 10, 'channel'),
              ],
            },
          },
        }
      }
      return { data: { success: true, data: initialOrder } }
    }
    return { data: { success: true, data: [] } }
  })

  const post = vi.spyOn(api, 'post').mockImplementation(async (url, body) => {
    if (url === '/api/channel/model_priority/reorder') {
      const move = body as ModelChannelPriorityMove
      if (conflictNextReorder && !move.preview) {
        conflictNextReorder = false
        return {
          data: {
            success: false,
            message_key: 'Model priorities changed. Refresh and try again.',
            message: 'Model priorities changed. Refresh and try again.',
          },
        }
      }
      if (move.restore) {
        const restored = {
          ...(move.model === 'model-beta' && move.group === 'default'
            ? {
                ...resetOrder,
                revision: `${move.revision}-restored`,
                items: [
                  priorityItem(10, 30, 'group', 40),
                  priorityItem(20, 20, 'all_groups'),
                  priorityItem(30, 10, 'channel'),
                ],
              }
            : initialOrder),
          model: move.model,
          group: move.group,
        }
        latestOrder = restored
        return { data: { success: true, data: restored } }
      }
      const result =
        move.model === 'model-alpha' && move.group === ''
          ? movedOrder
          : {
              ...initialOrder,
              model: move.model,
              group: move.group,
              revision: `${move.revision}-saved`,
              items: [
                priorityItem(10, 30, 'group', 40),
                priorityItem(30, 25, 'group', 25),
                priorityItem(20, 20, 'all_groups'),
              ],
              changes: [{ id: 30, previous: null, priority: 25 }],
            }
      latestOrder = result
      return { data: { success: true, data: result } }
    }
    if (url === '/api/channel/model_priority/reset') {
      const request = body as { model: string; group: string; revision: string }
      if (holdResetResponse) {
        await new Promise<void>((resolve) => {
          releaseResetResponse = resolve
        })
      }
      const result: ModelChannelPriorityOrder = {
        ...resetOrder,
        model: request.model,
        group: request.group,
        revision: `${request.revision}-reset`,
        items:
          request.model === 'model-retired-group' &&
          request.group === 'archived-group'
            ? []
            : resetOrder.items,
      }
      latestOrder = result
      return { data: { success: true, data: result } }
    }
    return { data: { success: true, data: {} } }
  })

  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  })
  queries.push(client)

  const root = createRootRoute()
  const authenticated = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
  })
  const modelsRoute = createRoute({
    getParentRoute: () => authenticated,
    path: 'models/$section',
    component: Models,
  })
  const router = createRouter({
    routeTree: root.addChildren([authenticated.addChildren([modelsRoute])]),
    history: createMemoryHistory({ initialEntries: ['/models/priority'] }),
  })

  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
      <Toaster />
    </QueryClientProvider>
  )
  return { client, get, post }
}

afterEach(() => {
  cleanup()
  queries.splice(0).forEach((client) => client.clear())
  useAuthStore.getState().auth.reset()
  toast.dismiss()
  vi.restoreAllMocks()
  releaseResetResponse?.()
  releaseCatalogResponse?.()
  catalogResponseGate = undefined
  catalogFailuresRemaining = 0
  catalogFailureStatus = undefined
  holdResetResponse = false
  releaseResetResponse = undefined
  releaseCatalogResponse = undefined
  conflictNextReorder = false
  latestOrder = initialOrder
})

test('the Models priority tab selects model and group, reorders, undoes, and resets that scope', async () => {
  const user = userEvent.setup()
  const { get, post } = renderModelsPage()

  expect(
    await screen.findByRole('tab', { name: 'Model priority' })
  ).toHaveAttribute('aria-selected', 'true')
  expect((await screen.findAllByText('Model + all groups'))[0]).toBeVisible()
  expect(get).toHaveBeenCalledWith(
    '/api/channel/model_priority/order',
    expect.objectContaining({ params: { model: 'model-alpha', group: '' } })
  )

  const handle = await screen.findByRole('button', {
    name: 'Reorder channel 30',
  })
  fireEvent.keyDown(handle, { key: 'ArrowUp' })
  await waitFor(() =>
    expect(
      [...document.querySelectorAll<HTMLElement>('[data-sortable-id]')].map(
        (item) => item.dataset.sortableId
      )
    ).toEqual(['channel:10', 'channel:30', 'channel:20'])
  )
  await user.click(await screen.findByRole('button', { name: 'Undo' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_priority/reorder',
      expect.objectContaining({
        model: 'model-alpha',
        group: '',
        revision: 'alpha-all-v1',
        id: 30,
        target_id: 20,
        position: 'before',
      }),
      expect.anything()
    )
  )
  expect(post).toHaveBeenLastCalledWith(
    '/api/channel/model_priority/reorder',
    {
      model: 'model-alpha',
      group: '',
      revision: 'alpha-all-v2',
      restore: [{ id: 30, previous: 25, priority: null }],
    },
    expect.anything()
  )

  await user.click(screen.getByRole('combobox', { name: 'Model' }))
  await user.click(await screen.findByRole('option', { name: 'model-beta' }))
  await screen.findByRole('button', { name: 'Reorder channel 10' })
  await user.click(screen.getByRole('combobox', { name: 'Scope' }))
  await user.click(await screen.findByRole('option', { name: 'default' }))
  expect((await screen.findAllByText('Model + group'))[0]).toBeVisible()
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith(
      '/api/channel/model_priority/order',
      expect.objectContaining({
        params: { model: 'model-beta', group: 'default' },
      })
    )
  )

  await user.click(screen.getByRole('button', { name: 'Reset this scope' }))
  const confirmation = within(await screen.findByRole('alertdialog'))
  expect(confirmation.getByText('Reset model priority?')).toBeVisible()
  await user.click(
    confirmation.getByRole('button', { name: 'Reset this scope' })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_priority/reset',
      {
        model: 'model-beta',
        group: 'default',
        revision: 'beta-default-v1',
      },
      expect.anything()
    )
  )
})

test('a stale revision shows the conflict and reloads the selected scope', async () => {
  conflictNextReorder = true
  const { get } = renderModelsPage()
  const handle = await screen.findByRole('button', {
    name: 'Reorder channel 30',
  })

  fireEvent.keyDown(handle, { key: 'ArrowUp' })
  expect(
    await screen.findByText('Model priorities changed. Refresh and try again.')
  ).toBeVisible()
  await waitFor(() =>
    expect(
      get.mock.calls.filter(
        ([url]) => url === '/api/channel/model_priority/order'
      ).length
    ).toBeGreaterThan(1)
  )
  expect(screen.queryByRole('button', { name: 'Undo' })).not.toBeInTheDocument()
})

test('channel read permission hides the priority tab and read-only access disables writes', async () => {
  renderModelsPage(false)
  await screen.findAllByText('Model + all groups')
  expect(screen.getByRole('tab', { name: 'Model priority' })).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Reorder channel 10' })
  ).toBeDisabled()
  expect(
    screen.getByRole('button', { name: 'Reset this scope' })
  ).toBeDisabled()

  cleanup()
  queries.splice(0).forEach((client) => client.clear())
  renderModelsPage(true, false)
  expect(
    screen.queryByRole('tab', { name: 'Model priority' })
  ).not.toBeInTheDocument()
})

test('reset confirmation disables Undo without announcing Saving until reset starts', async () => {
  holdResetResponse = true
  const user = userEvent.setup()
  const { post } = renderModelsPage()
  const move = await screen.findByRole('button', { name: 'Reorder channel 30' })

  fireEvent.keyDown(move, { key: 'ArrowUp' })
  const undo = await screen.findByRole('button', { name: 'Undo' })
  await user.click(screen.getByRole('button', { name: 'Reset this scope' }))
  expect(undo).toBeDisabled()
  expect(screen.queryByText('Saving...')).not.toBeInTheDocument()

  const confirmation = within(await screen.findByRole('alertdialog'))
  await user.click(
    confirmation.getByRole('button', { name: 'Reset this scope' })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_priority/reset',
      expect.objectContaining({
        model: 'model-alpha',
        group: '',
        revision: 'alpha-all-v2',
      }),
      expect.anything()
    )
  )
  expect((await screen.findAllByText('Saving...'))[0]).toBeVisible()
  await act(async () => releaseResetResponse?.())
})

test('a failed catalog refresh masks old rows and retry preserves selected scope and Undo', async () => {
  const user = userEvent.setup()
  const { client, post } = renderModelsPage()
  await screen.findByRole('button', { name: 'Reorder channel 10' })

  await user.click(screen.getByRole('combobox', { name: 'Model' }))
  await user.click(await screen.findByRole('option', { name: 'model-beta' }))
  await user.click(screen.getByRole('combobox', { name: 'Scope' }))
  await user.click(await screen.findByRole('option', { name: 'default' }))
  const move = await screen.findByRole('button', { name: 'Reorder channel 30' })
  fireEvent.keyDown(move, { key: 'ArrowUp' })
  await screen.findByRole('button', { name: 'Undo' })

  catalogFailuresRemaining = 1
  await act(async () => {
    await client.invalidateQueries({
      queryKey: modelChannelPriorityQueryKeys.models({
        userId: 7,
        role: 10,
        canRead: true,
        canWrite: true,
      }),
      exact: true,
    })
  })
  expect(await screen.findByRole('button', { name: 'Retry' })).toBeVisible()
  expect(
    screen.queryByRole('combobox', { name: 'Model' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('combobox', { name: 'Scope' })
  ).not.toBeInTheDocument()
  expect(document.querySelector('[data-sortable-id]')).not.toBeInTheDocument()
  expect(screen.queryByText('Channel 10')).not.toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(
    await screen.findByRole('button', { name: 'Reorder channel 30' })
  ).toBeVisible()
  expect(screen.getByRole('combobox', { name: 'Model' })).toHaveTextContent(
    'model-beta'
  )
  expect(screen.getByRole('combobox', { name: 'Scope' })).toHaveTextContent(
    'default'
  )
  expect(screen.getByRole('button', { name: 'Undo' })).toBeEnabled()
  await user.click(screen.getByRole('button', { name: 'Undo' }))
  await waitFor(() =>
    expect(post).toHaveBeenLastCalledWith(
      '/api/channel/model_priority/reorder',
      {
        model: 'model-beta',
        group: 'default',
        revision: 'beta-default-v1-saved',
        restore: [{ id: 30, previous: 25, priority: null }],
      },
      expect.anything()
    )
  )
})

test('identity changes, 403 responses, and read revocation hide privileged content', async () => {
  const { client } = renderModelsPage()
  await screen.findByRole('button', { name: 'Reorder channel 10' })
  catalogResponseGate = new Promise<void>((resolve) => {
    releaseCatalogResponse = resolve
  })

  await act(async () => {
    useAuthStore.getState().auth.setUser({
      id: 8,
      username: 'other-admin',
      role: 10,
      permissions: {
        admin_permissions: { channel: { read: true, write: true } },
      },
    })
  })
  expect(document.querySelector('[data-sortable-id]')).not.toBeInTheDocument()
  await act(async () => releaseCatalogResponse?.())
  await screen.findByRole('button', { name: 'Reorder channel 10' })

  catalogFailuresRemaining = 1
  catalogFailureStatus = 403
  await act(async () => {
    await client.invalidateQueries({
      queryKey: modelChannelPriorityQueryKeys.models({
        userId: 8,
        role: 10,
        canRead: true,
        canWrite: true,
      }),
      exact: true,
    })
  })
  expect(await screen.findByRole('button', { name: 'Retry' })).toBeVisible()
  expect(
    screen.queryByRole('combobox', { name: 'Model' })
  ).not.toBeInTheDocument()
  expect(document.querySelector('[data-sortable-id]')).not.toBeInTheDocument()

  await act(async () => {
    useAuthStore.getState().auth.setUser({
      id: 8,
      username: 'other-admin',
      role: 10,
      permissions: { admin_permissions: { channel: { read: false } } },
    })
  })
  await waitFor(() =>
    expect(
      screen.queryByRole('tab', { name: 'Model priority' })
    ).not.toBeInTheDocument()
  )
  expect(document.querySelector('[data-sortable-id]')).not.toBeInTheDocument()
})

test('a persisted former group remains resettable when its model has no current channels', async () => {
  const user = userEvent.setup()
  const { get, post } = renderModelsPage()

  await screen.findByRole('combobox', { name: 'Model' })
  await user.click(screen.getByRole('combobox', { name: 'Model' }))
  await user.click(
    await screen.findByRole('option', { name: 'model-retired-group' })
  )
  const scope = screen.getByRole('combobox', { name: 'Scope' })
  await user.click(scope)
  const options = screen.getAllByRole('option')
  expect(options.map((option) => option.textContent?.trim())).toEqual([
    'All Groups',
    'archived-group',
  ])
  await user.click(screen.getByRole('option', { name: 'archived-group' }))

  expect(await screen.findByText('No channels found')).toBeVisible()
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith(
      '/api/channel/model_priority/order',
      expect.objectContaining({
        params: { model: 'model-retired-group', group: 'archived-group' },
      })
    )
  )
  const reset = screen.getByRole('button', { name: 'Reset this scope' })
  expect(reset).toBeEnabled()
  await user.click(reset)
  const confirm = within(await screen.findByRole('alertdialog'))
  await user.click(confirm.getByRole('button', { name: 'Reset this scope' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_priority/reset',
      {
        model: 'model-retired-group',
        group: 'archived-group',
        revision: 'retired-archived-v1',
      },
      expect.anything()
    )
  )
})

test('the channel priority guide explains model-priority precedence', () => {
  render(<ChannelPriorityGuide open viewMode='table' onOpenChange={() => {}} />)
  expect(
    screen.getByText(
      'Model priority overrides channel priority for models with a saved model order.'
    )
  ).toBeVisible()
})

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
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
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
    channel_count: 4,
    groups: ['default', 'premium'],
    override_scopes: ['', 'premium'],
    vendor_id: 0,
  },
  {
    model: 'model-premium',
    channel_count: 1,
    groups: ['premium'],
    override_scopes: [],
    vendor_id: 0,
  },
  {
    model: 'model-beta',
    channel_count: 3,
    groups: ['default'],
    override_scopes: ['default'],
    vendor_id: 0,
  },
  {
    model: 'model-retired-group',
    channel_count: 0,
    groups: [],
    override_scopes: ['archived-group', '', 'auto'],
    vendor_id: 0,
  },
]

function priorityItem(
  id: number,
  priority: number,
  source: ModelChannelPriorityItem['source'],
  groupPriority: number | null = null,
  status = 1
): ModelChannelPriorityItem {
  return {
    id,
    name: `Channel ${id}`,
    type: 1,
    status,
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
    priorityItem(10, 30, 'channel'),
    priorityItem(20, 30, 'channel', null, 2),
    priorityItem(30, 10, 'channel'),
    priorityItem(40, 0, 'channel'),
  ],
  changes: [],
}

const movedOrder: ModelChannelPriorityOrder = {
  ...initialOrder,
  revision: 'alpha-all-v2',
  items: [
    priorityItem(30, 40, 'all_groups'),
    priorityItem(10, 30, 'channel'),
    priorityItem(20, 30, 'channel', null, 2),
    priorityItem(40, 0, 'channel'),
  ],
  changes: [{ id: 30, previous: null, priority: 40 }],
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

const betaDefaultOrder: ModelChannelPriorityOrder = {
  ...resetOrder,
  revision: 'beta-default-v1',
  items: [
    priorityItem(10, 40, 'group', 40),
    priorityItem(20, 40, 'all_groups'),
    priorityItem(30, 10, 'channel'),
  ],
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
let orderResponseGate: Promise<void> | undefined
let reorderResponseGate: Promise<void> | undefined
let releaseScopeResponse: (() => void) | undefined
let oldScopeSignal: AbortSignal | undefined
let queuedReorderOrders: ModelChannelPriorityOrder[] = []
let failReorder = false
let holdReorderFailure = false
let failureGate: Promise<void> | undefined
let releaseFailureGate: (() => void) | undefined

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
        | { params?: Record<string, unknown>; signal?: AbortSignal }
        | undefined
      const params = requestConfig?.params ?? {}
      const model = String(params.model ?? '')
      const group = String(params.group ?? '')
      const response = (order: ModelChannelPriorityOrder) => ({
        data: { success: true, data: order },
      })
      if (orderResponseGate && model === 'model-alpha' && group === '') {
        oldScopeSignal = requestConfig?.signal
        await orderResponseGate
      }
      if (latestOrder.model === model && latestOrder.group === group) {
        return response(latestOrder)
      }
      if (model === 'model-retired-group' && group === 'archived-group') {
        return response({
          model,
          group,
          revision: 'retired-archived-v1',
          items: [],
          changes: [],
        })
      }
      if (model === 'model-beta' && group === 'default') {
        return response(betaDefaultOrder)
      }
      if (model === 'model-beta') {
        return response({
          ...initialOrder,
          model,
          group,
          revision: `${model}-all-v1`,
        })
      }
      if (group === 'premium') {
        return response({
          ...initialOrder,
          group,
          revision: 'alpha-premium-v1',
          items: [
            priorityItem(10, 40, 'group', 40),
            priorityItem(20, 30, 'all_groups'),
            priorityItem(30, 10, 'channel'),
          ],
        })
      }
      return response({
        ...initialOrder,
        model,
        group,
        revision: `${model}-${group || 'all'}-v1`,
      })
    }
    if (url === '/api/channel/concurrency') {
      const requestConfig = config as
        | { params?: Record<string, unknown> }
        | undefined
      const ids = String(requestConfig?.params?.ids ?? '')
        .split(',')
        .filter(Boolean)
        .map(Number)
      return {
        data: {
          success: true,
          data: {
            items: ids.map((id) => {
              // Concurrency fixtures stay explicit per channel id, so no value
              // is computed by chained conditions.
              let current: number | null = 2
              if (id === 20) current = null
              else if (id === 30) current = 4
              let limit: number | null = 8
              if (id === 30) limit = null
              else if (id === 10) limit = 5
              return {
                id,
                current,
                limit,
                scope: id === 20 ? 'instance' : 'cluster',
                sample_time: 1_700_000_000_000,
              }
            }),
          },
        },
      }
    }
    return { data: { success: true, data: [] } }
  })

  const post = vi
    .spyOn(api, 'post')
    .mockImplementation(async (url, body, config) => {
      if (url === '/api/channel/model_priority/reorder') {
        const move = body as ModelChannelPriorityMove
        if (reorderResponseGate && !move.preview && !move.restore) {
          oldScopeSignal = config?.signal as AbortSignal | undefined
          await reorderResponseGate
        }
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
        if (failReorder && !move.preview && !move.restore) {
          if (holdReorderFailure) await failureGate
          return {
            data: {
              success: false,
              message: 'Model priorities could not be saved.',
            },
          }
        }
        if (move.restore) {
          const restored: ModelChannelPriorityOrder = {
            ...(move.model === 'model-beta' && move.group === 'default'
              ? betaDefaultOrder
              : initialOrder),
            model: move.model,
            group: move.group,
            revision: `${move.revision}-restored`,
            changes: [],
          }
          latestOrder = restored
          return { data: { success: true, data: restored } }
        }

        const defaultSaved: ModelChannelPriorityOrder = {
          ...initialOrder,
          model: move.model,
          group: move.group,
          revision: `${move.revision}-saved`,
          items: [
            priorityItem(30, 50, 'group', 50),
            priorityItem(10, 40, 'group', 40),
            priorityItem(
              20,
              40,
              'all_groups',
              null,
              move.model === 'model-alpha' ? 2 : 1
            ),
            ...(move.model === 'model-alpha'
              ? [priorityItem(40, 0, 'channel')]
              : []),
          ],
          changes: [{ id: 30, previous: null, priority: 50 }],
        }
        const saved = move.preview
          ? (queuedReorderOrders[0] ?? defaultSaved)
          : (queuedReorderOrders.shift() ??
            (move.model === 'model-alpha' && move.group === ''
              ? movedOrder
              : defaultSaved))
        const result = move.preview
          ? { ...saved, revision: `${move.revision}-preview` }
          : saved
        if (!move.preview) latestOrder = result
        return { data: { success: true, data: result } }
      }
      if (url === '/api/channel/model_priority/reset') {
        const request = body as {
          model: string
          group: string
          revision: string
        }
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
  releaseFailureGate?.()
  releaseScopeResponse?.()
  catalogResponseGate = undefined
  orderResponseGate = undefined
  reorderResponseGate = undefined
  failureGate = undefined
  queuedReorderOrders = []
  failReorder = false
  holdReorderFailure = false
  catalogFailuresRemaining = 0
  catalogFailureStatus = undefined
  holdResetResponse = false
  releaseResetResponse = undefined
  releaseCatalogResponse = undefined
  releaseFailureGate = undefined
  releaseScopeResponse = undefined
  oldScopeSignal = undefined

  conflictNextReorder = false
  latestOrder = initialOrder
})

test('the Models priority tab selects model and group, reorders, undoes, and resets that scope', async () => {
  const user = userEvent.setup()
  const { get, post } = renderModelsPage()

  expect(
    await screen.findByRole('tab', { name: 'Model priority' })
  ).toHaveAttribute('aria-selected', 'true')
  expect(
    await screen.findByRole('button', { name: 'model-alpha' })
  ).toHaveAttribute('aria-expanded', 'true')
  expect(await screen.findByText('2/5')).toBeVisible()
  expect(screen.getByText('4 / ∞')).toBeVisible()
  expect(screen.getByText('Unavailable')).toBeVisible()
  expect(screen.getAllByText('Channel priority')).toHaveLength(4)
  expect(
    screen.getByText('Disabled channels are not dispatchable')
  ).toBeVisible()
  const disabledCard = screen
    .getByText('Channel 20')
    .closest('[data-dispatchable]')
  expect(disabledCard).toBeVisible()
  expect(disabledCard).toHaveAttribute('aria-disabled', 'true')
  expect(disabledCard).toHaveAttribute('data-dispatchable', 'false')
  expect(
    screen.queryByRole('button', { name: 'Reorder channel 20' })
  ).not.toBeInTheDocument()
  expect(
    [...document.querySelectorAll<HTMLElement>('[data-sortable-id]')].map(
      (item) => item.dataset.sortableId
    )
  ).toEqual(['channel:10', 'channel:30', 'channel:40'])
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
    ).toEqual(['channel:30', 'channel:10', 'channel:40'])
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
        target_id: 10,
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
      restore: [{ id: 30, previous: 40, priority: null }],
    },
    expect.anything()
  )

  await user.click(screen.getByRole('combobox', { name: 'Group' }))
  await user.click(await screen.findByRole('option', { name: 'default' }))
  expect(
    screen.queryByRole('button', { name: 'model-premium' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'model-beta' }))
  await screen.findByRole('button', { name: 'Reorder channel 10' })
  expect(screen.getByText('Model + group')).toBeVisible()
  expect(screen.getByText('Model + all groups')).toBeVisible()
  expect(screen.getByText('Weighted peers')).toBeVisible()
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

test('keyboard save failure rolls back order and focus without overlapping writes', async () => {
  const user = userEvent.setup()
  holdReorderFailure = true
  failReorder = true
  failureGate = new Promise<void>((resolve) => {
    releaseFailureGate = resolve
  })
  const { post } = renderModelsPage()
  const handle = await screen.findByRole('button', {
    name: 'Reorder channel 30',
  })

  handle.focus()
  await user.keyboard('{ArrowUp}')
  await waitFor(() =>
    expect(
      [...document.querySelectorAll<HTMLElement>('[data-sortable-id]')].map(
        (item) => item.dataset.sortableId
      )
    ).toEqual(['channel:30', 'channel:10', 'channel:40'])
  )
  expect(
    screen.getByRole('button', { name: 'Reorder channel 10' })
  ).toBeDisabled()
  fireEvent.keyDown(handle, { key: 'ArrowDown' })
  expect(
    [...document.querySelectorAll<HTMLElement>('[data-sortable-id]')].map(
      (item) => item.dataset.sortableId
    )
  ).toEqual(['channel:30', 'channel:10', 'channel:40'])
  await waitFor(() =>
    expect(
      post.mock.calls.filter(
        ([url]) => url === '/api/channel/model_priority/reorder'
      )
    ).toHaveLength(1)
  )

  await act(async () => {
    releaseFailureGate?.()
    await failureGate
  })
  await waitFor(() =>
    expect(
      [...document.querySelectorAll<HTMLElement>('[data-sortable-id]')].map(
        (item) => item.dataset.sortableId
      )
    ).toEqual(['channel:10', 'channel:30', 'channel:40'])
  )
  await waitFor(() => {
    expect(handle).toBeEnabled()
    expect(handle).toHaveFocus()
  })
  expect(
    await screen.findByText('Model priorities could not be saved.')
  ).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Undo' })).not.toBeInTheDocument()
})

test('successive keyboard moves from a shared priority tier preserve order and focus', async () => {
  const user = userEvent.setup()
  const firstSavedOrder: ModelChannelPriorityOrder = {
    ...betaDefaultOrder,
    revision: 'beta-keyboard-up',
    items: [
      priorityItem(20, 50, 'group', 50),
      priorityItem(10, 40, 'group', 40),
      priorityItem(30, 10, 'channel'),
    ],
    changes: [{ id: 20, previous: null, priority: 50 }],
  }
  const secondSavedOrder: ModelChannelPriorityOrder = {
    ...betaDefaultOrder,
    revision: 'beta-keyboard-down',
    items: [
      priorityItem(10, 40, 'group', 40),
      priorityItem(20, 30, 'group', 30),
      priorityItem(30, 10, 'channel'),
    ],
    changes: [{ id: 20, previous: 50, priority: 30 }],
  }
  queuedReorderOrders = [firstSavedOrder, secondSavedOrder]
  renderModelsPage()
  await screen.findByRole('button', { name: 'Reorder channel 30' })
  await user.click(screen.getByRole('combobox', { name: 'Group' }))
  await user.click(await screen.findByRole('option', { name: 'default' }))
  await user.click(screen.getByRole('button', { name: 'model-beta' }))
  const handle = await screen.findByRole('button', {
    name: 'Reorder channel 20',
  })
  expect(screen.getByText('Weighted peers')).toBeVisible()

  reorderResponseGate = new Promise<void>((resolve) => {
    releaseScopeResponse = resolve
  })
  handle.focus()
  await user.keyboard('{ArrowUp}')
  await waitFor(() =>
    expect(
      [...document.querySelectorAll<HTMLElement>('[data-sortable-id]')].map(
        (item) => item.dataset.sortableId
      )
    ).toEqual(['channel:20', 'channel:10', 'channel:30'])
  )
  expect(handle).toBeDisabled()
  await act(async () => {
    releaseScopeResponse?.()
    await reorderResponseGate
  })
  reorderResponseGate = undefined
  await waitFor(() => {
    expect(handle).toBeEnabled()
    expect(handle).toHaveFocus()
    expect(screen.getByRole('button', { name: 'Undo' })).toBeEnabled()
  })
  expect(
    [...document.querySelectorAll<HTMLElement>('[data-sortable-id]')].map(
      (item) => item.dataset.sortableId
    )
  ).toEqual(['channel:20', 'channel:10', 'channel:30'])

  await user.keyboard('{ArrowDown}')
  await waitFor(() => {
    expect(
      [...document.querySelectorAll<HTMLElement>('[data-sortable-id]')].map(
        (item) => item.dataset.sortableId
      )
    ).toEqual(['channel:10', 'channel:20', 'channel:30'])
    expect(handle).toBeEnabled()
    expect(handle).toHaveFocus()
  })
})

test.each(['read', 'reorder'] as const)(
  'switching groups cancels the old %s and ignores its late response',
  async (operation) => {
    const user = userEvent.setup()
    const { client } = renderModelsPage()
    const handle = await screen.findByRole('button', {
      name: 'Reorder channel 30',
    })
    const responseGate = new Promise<void>((resolve) => {
      releaseScopeResponse = resolve
    })
    if (operation === 'reorder') {
      reorderResponseGate = responseGate
      handle.focus()
      await user.keyboard('{ArrowUp}')
    } else {
      orderResponseGate = responseGate
      await user.click(screen.getByRole('button', { name: 'Refresh' }))
    }
    await waitFor(() => expect(oldScopeSignal).toBeDefined())
    expect(oldScopeSignal?.aborted).toBe(false)

    await user.click(screen.getByRole('combobox', { name: 'Group' }))
    await user.click(await screen.findByRole('option', { name: 'default' }))
    await waitFor(() => expect(oldScopeSignal?.aborted).toBe(true))
    await user.click(screen.getByRole('button', { name: 'model-beta' }))
    await screen.findByRole('button', { name: 'Reorder channel 20' })
    expect(screen.getByText('Weighted peers')).toBeVisible()

    await act(async () => {
      releaseScopeResponse?.()
      await responseGate
    })
    await waitFor(() => expect(client.isMutating()).toBe(0))
    expect(screen.getByRole('combobox', { name: 'Group' })).toHaveTextContent(
      'default'
    )
    expect(screen.getByRole('button', { name: 'model-alpha' })).toHaveAttribute(
      'aria-expanded',
      'false'
    )
    expect(screen.getByRole('button', { name: 'model-beta' })).toHaveAttribute(
      'aria-expanded',
      'true'
    )
    expect(
      [...document.querySelectorAll<HTMLElement>('[data-sortable-id]')].map(
        (item) => item.dataset.sortableId
      )
    ).toEqual(['channel:10', 'channel:20', 'channel:30'])
    expect(screen.queryByText('Channel 40')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Undo' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Model priorities saved')).not.toBeInTheDocument()
  }
)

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
  expect(
    await screen.findByText('All Groups is a configuration scope')
  ).toBeVisible()
  expect(screen.getByRole('button', { name: 'model-alpha' })).toBeVisible()
  expect(screen.getByRole('button', { name: 'model-premium' })).toBeVisible()
  await screen.findByRole('button', { name: 'Reorder channel 10' })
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

  await user.click(screen.getByRole('combobox', { name: 'Group' }))
  await user.click(await screen.findByRole('option', { name: 'default' }))
  await user.click(screen.getByRole('button', { name: 'model-beta' }))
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
  expect(screen.getByRole('combobox', { name: 'Group' })).toHaveTextContent(
    'default'
  )
  expect(screen.getByRole('button', { name: 'model-beta' })).toHaveAttribute(
    'aria-expanded',
    'true'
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
        restore: [{ id: 30, previous: 50, priority: null }],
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

  await user.click(
    await screen.findByRole('button', { name: 'model-retired-group' })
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

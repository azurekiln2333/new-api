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
  redirect,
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
import { createInstance, type i18n as I18nInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { Toaster, toast } from 'sonner'
import { afterEach, expect, test, vi } from 'vitest'

import type { TaskPluginOption } from '@/features/channels/api'
import { invalidateChannelRoutingQueries } from '@/features/channels/lib/channel-route-invalidation'
import type { Channel } from '@/features/channels/types'
import { Models } from '@/features/models'
import { MODEL_KEY_ROUTE_REFRESH_MS } from '@/features/models/hooks/use-model-key-route-order'
import { MODELS_DEFAULT_SECTION } from '@/features/models/section-registry'
import type {
  ModelChannelPriorityModel,
  ModelKeyRouteItem,
  ModelKeyRouteOrder,
  ModelKeyRouteReset,
  ModelKeyRouteSave,
} from '@/features/models/types'
import enLocale from '@/i18n/locales/en.json'
import frLocale from '@/i18n/locales/fr.json'
import jaLocale from '@/i18n/locales/ja.json'
import ruLocale from '@/i18n/locales/ru.json'
import viLocale from '@/i18n/locales/vi.json'
import zhTwLocale from '@/i18n/locales/zh-TW.json'
import zhLocale from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

function intersectionEntry(
  target: Element,
  isIntersecting: boolean
): IntersectionObserverEntry {
  const rect = target.getBoundingClientRect()
  return {
    target,
    isIntersecting,
    boundingClientRect: rect,
    intersectionRatio: isIntersecting ? 1 : 0,
    intersectionRect: rect,
    rootBounds: null,
    time: 0,
  }
}

async function completeRoutingReads(
  pending: Array<() => void>,
  expected: number
) {
  let completed = 0
  await act(async () => {
    while (completed < expected) {
      await waitFor(() => expect(pending.length).toBeGreaterThan(0))
      const batch = pending.splice(0)
      for (const respond of batch) respond()
      completed += batch.length
      // Flush this response batch and its query notifications inside act.
      await new Promise<void>((resolve) => setTimeout(resolve, 0))
    }
  })
  expect(completed).toBe(expected)
}

const catalog: ModelChannelPriorityModel[] = [
  {
    model: 'model-alpha',
    channel_count: 2,
    groups: ['default', 'premium', 'auto'],
    override_scopes: ['archived'],
    vendor_id: 1,
  },
  {
    model: 'model-beta',
    channel_count: 1,
    groups: ['default'],
    override_scopes: [],
    vendor_id: 2,
  },
]

const vendors = [
  { id: 1, name: 'Acme Labs' },
  { id: 2, name: 'Other Supplier' },
]

const firstKey: ModelKeyRouteItem = {
  channel_id: 1,
  channel_name: 'Channel One',
  channel_type: 1,
  channel_status: 1,
  channel_priority: 20,
  entry_id: '9007199254740993',
  key_index: 0,
  key_name: 'Primary',
  key_status: 1,
  bound_user_id: 0,
  new: false,
  concurrency_current: 0,
  concurrency_limit: 5,
  concurrency_scope: 'instance',
}
const secondKey: ModelKeyRouteItem = {
  ...firstKey,
  channel_id: 2,
  channel_name: 'Channel Two',
  channel_priority: 10,
  entry_id: '9007199254740995',
  key_name: 'Backup',
}
const initialOrder: ModelKeyRouteOrder = {
  model: 'model-alpha',
  group: 'default',
  custom: false,
  custom_scope: '',
  revision: 'alpha-default-v1',
  items: [firstKey, secondKey],
}
const clients: QueryClient[] = []

/** Minimal channel row for the editor's detail read. */
function channelRow(id: number): Channel {
  return {
    id,
    type: 1,
    key: '',
    status: 1,
    name: `Channel ${id}`,
    weight: 0,
    created_time: 0,
    test_time: 0,
    response_time: 0,
    other: '',
    balance: 0,
    balance_updated_time: 0,
    models: 'model-alpha',
    group: 'default',
    used_quota: 0,
    remark: '',
    max_input_tokens: 0,
    other_info: '',
    channel_info: {
      is_multi_key: true,
      multi_key_size: 2,
      multi_key_polling_index: 0,
      multi_key_mode: 'random',
    },
    settings: '{}',
  }
}

function renderModelsPage(
  options: {
    canRead?: boolean
    canWrite?: boolean
    order?: ModelKeyRouteOrder
    models?: ModelChannelPriorityModel[]
    vendors?: Array<{ id: number; name: string }>
    failVendorPage?: number
    channelDetails?: Record<number, Channel>
    taskPlugins?: TaskPluginOption[]
    canManageKeys?: boolean
    routedModel?: string
    failSave?: boolean
    holdSave?: boolean
    holdReads?: boolean
    controlledReadResponses?: boolean
    failRead?: boolean
    i18n?: I18nInstance
  } = {}
) {
  useAuthStore.getState().auth.setUser({
    id: 7,
    username: 'routing-admin',
    role: 10,
    permissions: {
      admin_permissions: {
        channel: {
          read: options.canRead ?? true,
          write: options.canWrite ?? true,
          operate: options.canManageKeys ?? false,
          sensitive_write: options.canManageKeys ?? false,
        },
        task_plugin: { bind: options.canManageKeys ?? false },
      },
    },
  })
  let serverOrder = options.order ?? initialOrder
  let rejectRead = options.failRead ?? false
  let releaseSave: (() => void) | undefined
  const saveGate = options.holdSave
    ? new Promise<void>((resolve) => {
        releaseSave = resolve
      })
    : undefined
  let releaseReads: (() => void) | undefined
  const readGate = options.holdReads
    ? new Promise<void>((resolve) => {
        releaseReads = resolve
      })
    : undefined
  const primaryModel = options.models?.[0]?.model ?? initialOrder.model
  let failVendorPage = options.failVendorPage
  const pendingReadResponses: Array<() => void> = []
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/channel/model_priority/models') {
      return { data: { success: true, data: options.models ?? catalog } }
    }
    if (url === '/api/channel/model_key_route/order') {
      await readGate
      if (options.controlledReadResponses) {
        await new Promise<void>((resolve) => pendingReadResponses.push(resolve))
      }
      if (rejectRead) {
        return { data: { success: false, message: 'Route read failed' } }
      }
      const params = config?.params as { model: string; group: string }
      const order =
        params.model === primaryModel
          ? serverOrder
          : { ...initialOrder, items: [firstKey] }
      return {
        data: {
          success: true,
          data: {
            ...order,
            model: options.routedModel ?? params.model,
            group: params.group,
          },
        },
      }
    }
    // Metadata fallback uses the real table and its ordinary API contracts.
    if (url === '/api/models/') {
      return {
        data: {
          success: true,
          data: { items: [], total: 0, page: 1, page_size: 10 },
        },
      }
    }
    // Match the endpoint's 100-row cap, including its returned page size.
    if (url === '/api/vendors/') {
      const params = config?.params as
        | { p?: number; page_size?: number }
        | undefined
      const page = params?.p ?? 1
      if (page === failVendorPage) {
        return { data: { success: false, message: 'Supplier page failed' } }
      }
      const pageSize = Math.min(params?.page_size ?? 10, 100)
      const allVendors = options.vendors ?? vendors
      return {
        data: {
          success: true,
          data: {
            items: allVendors.slice((page - 1) * pageSize, page * pageSize),
            total: allVendors.length,
            page,
            page_size: pageSize,
          },
        },
      }
    }
    // The channel editor loads the full row through its ordinary detail route.
    if (/^\/api\/channel\/\d+$/.test(String(url))) {
      const id = Number(String(url).split('/').pop())
      return {
        data: {
          success: true,
          data: {
            ...channelRow(id),
            name: `Edited Channel ${id}`,
            ...options.channelDetails?.[id],
          },
        },
      }
    }
    // The editor's supporting reads keep their ordinary contracts.
    if (url === '/api/channel/default_base_urls') {
      return { data: { success: true, data: {} } }
    }
    if (url === '/api/group/') {
      return { data: { success: true, data: ['default'] } }
    }
    if (url === '/api/channel/models') {
      return { data: { success: true, data: [{ id: 'model-alpha' }] } }
    }
    if (url === '/api/prefill_group') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/task_plugin_options') {
      return { data: { success: true, data: options.taskPlugins ?? [] } }
    }
    if (/^\/api\/channel\/\d+\/plugin_credentials$/.test(String(url))) {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                index: 0,
                label: 'Routing account',
                account_id: 'routing-account',
              },
            ],
          },
        },
      }
    }
    if (url === '/api/request_plugin/instances') {
      return { data: { success: true, data: { instances: [] } } }
    }
    return { data: { success: true, data: [] } }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url, body) => {
    if (url === '/api/channel/multi_key/manage') {
      const request = body as { action: string; channel_id: number }
      if (request.action === 'get_key_status') {
        return {
          data: {
            success: true,
            data: {
              revision: 3,
              keys: [
                {
                  id: '301',
                  rev: 2,
                  index: 0,
                  status: 1,
                  key_preview: '****',
                  remark: 'Routing allocation',
                },
              ],
              total: 1,
              page: 1,
              page_size: 10,
              total_pages: 1,
              enabled_count: 1,
              manual_disabled_count: 0,
              auto_disabled_count: 0,
              quota_supported: false,
            },
          },
        }
      }
      throw new Error(`Unexpected Key action ${request.action}`)
    }
    if (url === '/api/channel/model_key_route/order') {
      await saveGate
      if (options.failSave) {
        return {
          data: {
            success: false,
            message_key: 'Key route changed. Refresh and try again.',
            message: 'Key route changed. Refresh and try again.',
          },
        }
      }
      const request = body as ModelKeyRouteSave
      serverOrder = {
        ...serverOrder,
        model: options.routedModel ?? request.model,
        group: request.group,
        custom: true,
        custom_scope: 'group',
        revision: 'alpha-default-v2',
        items: request.entry_ids.map((id) => {
          const item = serverOrder.items.find((entry) => entry.entry_id === id)
          if (!item) throw new Error('Unexpected Key ID')
          return item
        }),
      }
      return { data: { success: true, data: serverOrder } }
    }
    if (url === '/api/channel/model_key_route/reset') {
      const request = body as ModelKeyRouteReset
      serverOrder = {
        ...initialOrder,
        model: request.model,
        group: request.group,
        revision: 'alpha-default-reset',
      }
      return { data: { success: true, data: serverOrder } }
    }
    throw new Error(`Unexpected POST ${url}`)
  })
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  })
  clients.push(client)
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
  const indexRoute = createRoute({
    getParentRoute: () => authenticated,
    path: 'models/',
    beforeLoad: () => {
      throw redirect({
        to: '/models/$section',
        params: { section: MODELS_DEFAULT_SECTION },
      })
    },
  })
  const router = createRouter({
    routeTree: root.addChildren([
      authenticated.addChildren([indexRoute, modelsRoute]),
    ]),
    history: createMemoryHistory({ initialEntries: ['/models/'] }),
  })
  const page = (
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
      <Toaster />
    </QueryClientProvider>
  )
  render(
    options.i18n ? (
      <I18nextProvider i18n={options.i18n}>{page}</I18nextProvider>
    ) : (
      page
    )
  )
  return {
    get,
    post,
    router,
    client,
    pendingReadResponses,
    releaseReads: () => releaseReads?.(),
    releaseSave: () => releaseSave?.(),
    allowReads: () => {
      rejectRead = false
    },
    allowVendorPages: () => {
      failVendorPage = undefined
    },
  }
}

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  toast.dismiss()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

test('a collapsed routing card requests no Key order and shows the expand hint', async () => {
  const { get, client } = renderModelsPage()
  const tab = await screen.findByRole('tab', { name: 'Model routing' })
  expect(tab).toHaveAttribute('aria-selected', 'true')
  expect(screen.getAllByRole('tab')[0]).toBe(tab)
  const alpha = await screen.findByRole('button', {
    name: 'Expand Keys for model-alpha',
  })
  const beta = screen.getByRole('button', {
    name: 'Expand Keys for model-beta',
  })
  expect(alpha).toHaveAttribute('aria-expanded', 'false')
  expect(beta).toHaveAttribute('aria-expanded', 'false')
  expect(within(alpha).getByText('Expand to load routing order')).toBeVisible()
  expect(within(beta).getByText('Expand to load routing order')).toBeVisible()
  expect(screen.queryByText('Keys: 2')).not.toBeInTheDocument()
  expect(
    screen.queryByRole('list', { name: /Keys for/ })
  ).not.toBeInTheDocument()
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(0)
})

test('an expanded card loads its saved custom source', async () => {
  const user = userEvent.setup()
  const { get, client } = renderModelsPage({
    order: { ...initialOrder, custom: true, custom_scope: 'group' },
  })
  const trigger = await screen.findByRole('button', {
    name: 'Expand Keys for model-alpha',
  })
  expect(
    within(trigger).getByText('Expand to load routing order')
  ).toBeVisible()
  expect(within(trigger).queryByText('Custom order')).not.toBeInTheDocument()
  await user.click(trigger)
  expect(await within(trigger).findByText('Custom order')).toBeVisible()
  expect(within(trigger).getByText('Keys: 2')).toBeVisible()
  expect(trigger).toHaveAttribute('aria-expanded', 'true')
  // Collapsing hides the cached summary but preserves the order for reopening.
  await user.click(trigger)
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
  expect(
    within(trigger).getByText('Expand to load routing order')
  ).toBeVisible()
  expect(within(trigger).queryByText('Custom order')).not.toBeInTheDocument()
  await user.click(trigger)
  expect(await within(trigger).findByText('Custom order')).toBeVisible()
  expect(within(trigger).getByText('Keys: 2')).toBeVisible()
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(1)
})

test('a known model renders its shared provider icon beside the name', async () => {
  renderModelsPage({ models: [{ ...catalog[0], model: 'gpt-4o' }] })
  const trigger = await screen.findByRole('button', {
    name: 'Expand Keys for gpt-4o',
  })
  // The icon wrapper and its SVG title both carry the provider name.
  const icon = within(trigger).getAllByTitle('OpenAI')[0]
  expect(icon).toHaveAttribute('aria-hidden', 'true')
  await waitFor(() => expect(icon.querySelector('svg')).not.toBeNull())
  expect(screen.getByRole('heading', { name: 'gpt-4o' })).toBeVisible()
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
})

test('only expanded cards request routing order, one request each', async () => {
  const user = userEvent.setup()
  const models = [
    'route-one',
    'route-two',
    'route-three',
    'route-four',
    'route-five',
    'route-six',
  ].map((model) => ({ ...catalog[1], model }))
  const { get, releaseReads, client } = renderModelsPage({
    models,
    holdReads: true,
  })
  try {
    const firstHeader = await screen.findByRole('button', {
      name: 'Expand Keys for route-one',
    })
    const lastHeader = screen.getByRole('button', {
      name: 'Expand Keys for route-six',
    })
    await user.click(firstHeader)
    await waitFor(() =>
      expect(
        get.mock.calls.filter(
          ([url]) => url === '/api/channel/model_key_route/order'
        )
      ).toHaveLength(1)
    )
    await user.click(lastHeader)
    await waitFor(() =>
      expect(
        get.mock.calls.filter(
          ([url]) => url === '/api/channel/model_key_route/order'
        )
      ).toHaveLength(2)
    )
    expect(
      within(
        screen.getByRole('button', { name: 'Collapse Keys for route-one' })
      ).getByText('Loading...')
    ).toBeVisible()
    await act(async () => releaseReads())
    await waitFor(() => expect(client.isFetching()).toBe(0))
    expect(
      get.mock.calls
        .filter(([url]) => url === '/api/channel/model_key_route/order')
        .map(
          ([, config]) =>
            (config?.params as { model?: string } | undefined)?.model
        )
    ).toEqual(['route-one', 'route-six'])
    for (const model of ['route-two', 'route-three', 'route-four']) {
      expect(
        get.mock.calls.some(
          ([url, config]) =>
            url === '/api/channel/model_key_route/order' &&
            (config?.params as { model?: string } | undefined)?.model === model
        )
      ).toBe(false)
    }
  } finally {
    await act(async () => releaseReads())
    await waitFor(() => expect(client.isFetching()).toBe(0))
  }
})

test('filtering away an expanded model cancels its pending read', async () => {
  const user = userEvent.setup()
  const models = ['route-five', 'route-six'].map((model) => ({
    ...catalog[1],
    model,
  }))
  const { get, releaseReads, client } = renderModelsPage({
    models,
    holdReads: true,
  })
  try {
    await user.click(
      await screen.findByRole('button', { name: 'Expand Keys for route-five' })
    )
    await waitFor(() =>
      expect(
        get.mock.calls.filter(
          ([url]) => url === '/api/channel/model_key_route/order'
        )
      ).toHaveLength(1)
    )
    await user.type(screen.getByRole('searchbox'), 'six')
    expect(
      screen.queryByRole('heading', { name: 'route-five' })
    ).not.toBeInTheDocument()
    const startedReads = get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
    expect(startedReads).toHaveLength(1)
    expect(startedReads[0][1]?.signal?.aborted).toBe(true)
    await act(async () => releaseReads())
    await waitFor(() => expect(client.isFetching()).toBe(0))
  } finally {
    await act(async () => releaseReads())
    await waitFor(() => expect(client.isFetching()).toBe(0))
  }
})

test('only expanded cards poll and expansion uses the cached order', async () => {
  // Keep user-event, observer notifications and animation frames on real time.
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  const user = userEvent.setup()
  const { get, client } = renderModelsPage()
  const alpha = await screen.findByRole('button', {
    name: 'Expand Keys for model-alpha',
  })
  const beta = screen.getByRole('button', {
    name: 'Expand Keys for model-beta',
  })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  // Idle collapsed page: no order request, no timer.
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(0)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(MODEL_KEY_ROUTE_REFRESH_MS * 3)
  })
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(0)

  await user.click(alpha)
  expect(
    await screen.findByRole('list', { name: 'Keys for model-alpha' })
  ).toBeVisible()
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(1)
  // Expanding a second card is one more request; collapsing is none.
  await user.click(beta)
  expect(
    await screen.findByRole('list', { name: 'Keys for model-beta' })
  ).toBeVisible()
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(2)
  await user.click(beta)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(MODEL_KEY_ROUTE_REFRESH_MS - 1)
  })
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(2)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1)
  })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(
    get.mock.calls
      .filter(([url]) => url === '/api/channel/model_key_route/order')
      .map(
        ([, config]) =>
          (config?.params as { model?: string } | undefined)?.model
      )
  ).toEqual(['model-alpha', 'model-beta', 'model-alpha'])
  expect(beta).toHaveAttribute('aria-expanded', 'false')

  await user.click(alpha)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(MODEL_KEY_ROUTE_REFRESH_MS * 2)
  })
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(3)
})

test('clicking the model name and header summary expands and collapses Keys', async () => {
  const user = userEvent.setup()
  const { get } = renderModelsPage()
  const heading = await screen.findByRole('heading', { name: 'model-alpha' })
  await user.click(within(heading).getByText('model-alpha'))
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  const keys = within(list).getAllByRole('listitem')
  expect(list).toHaveClass('flex', 'flex-wrap', 'gap-2')
  expect(keys[0]).toHaveClass('sm:w-52')
  expect(within(keys[0]).getByText('Channel One')).toBeVisible()
  expect(within(keys[0]).getByText('#1')).toBeVisible()
  expect(within(keys[0]).getByText('Primary')).toBeVisible()
  expect(within(keys[0]).getByText('0/5')).toBeVisible()
  expect(within(keys[1]).getByText('Channel Two')).toBeVisible()
  expect(within(keys[1]).getByText('#2')).toBeVisible()
  expect(get).toHaveBeenCalledWith(
    '/api/channel/model_key_route/order',
    expect.objectContaining({
      params: { model: 'model-alpha', group: 'default' },
    })
  )
  const collapse = screen.getByRole('button', {
    name: 'Collapse Keys for model-alpha',
  })
  expect(collapse).toHaveAttribute('aria-expanded', 'true')
  await user.click(within(collapse).getByText('Keys: 2'))
  expect(collapse).toHaveAttribute('aria-expanded', 'false')
  expect(
    screen.queryByRole('list', { name: 'Keys for model-alpha' })
  ).not.toBeInTheDocument()
  expect(screen.queryByText('Channel One')).not.toBeInTheDocument()
})

test.each(['{Enter}', ' '])(
  'the focused header toggles with %s without a separate chevron trigger',
  async (key) => {
    const user = userEvent.setup()
    renderModelsPage()
    const trigger = await screen.findByRole('button', {
      name: 'Expand Keys for model-alpha',
    })
    expect(within(trigger).getByText('model-alpha')).toBeVisible()
    expect(
      within(screen.getByRole('heading', { name: 'model-alpha' })).getAllByRole(
        'button'
      )
    ).toEqual([trigger])
    act(() => trigger.focus())
    await user.keyboard(key)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(
      await screen.findByRole('list', { name: 'Keys for model-alpha' })
    ).toBeVisible()
    expect(trigger).toHaveFocus()
    await user.keyboard(key)
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(
      screen.queryByRole('list', { name: 'Keys for model-alpha' })
    ).not.toBeInTheDocument()
  }
)

test.each(['ArrowLeft', 'ArrowUp', 'ArrowRight', 'ArrowDown'])(
  '%s saves a cross-channel Key permutation with exact IDs and revision',
  async (key) => {
    const user = userEvent.setup()
    const { post, releaseSave } = renderModelsPage({ holdSave: true })
    await user.click(
      await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
    )
    const name = ['ArrowLeft', 'ArrowUp'].includes(key) ? 'Backup' : 'Primary'
    const handle = await screen.findByRole('button', {
      name: `Reorder Key ${name}`,
    })
    act(() => handle.focus())
    fireEvent.keyDown(handle, { key })
    const list = screen.getByRole('list', { name: 'Keys for model-alpha' })
    await waitFor(() => {
      const keys = within(list).getAllByRole('listitem')
      expect(within(keys[0]).getByText('Backup')).toBeVisible()
      expect(within(keys[1]).getByText('Primary')).toBeVisible()
    })
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/model_key_route/order',
        {
          model: 'model-alpha',
          group: 'default',
          revision: 'alpha-default-v1',
          entry_ids: ['9007199254740995', '9007199254740993'],
        },
        expect.anything()
      )
    )
    expect(handle).toBeDisabled()
    await act(async () => releaseSave())
    await waitFor(() => {
      expect(handle).toBeEnabled()
      expect(handle).toHaveFocus()
    })
    expect(screen.getByText('Custom order')).toBeVisible()
  }
)

test('fallback responses preserve the requested model scope', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage({ routedModel: 'model-family' })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const handle = await screen.findByRole('button', {
    name: 'Reorder Key Backup',
  })
  fireEvent.keyDown(handle, { key: 'ArrowLeft' })
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/order',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1',
        entry_ids: ['9007199254740995', '9007199254740993'],
      },
      expect.anything()
    )
  )
  await waitFor(() => expect(handle).toBeEnabled())
  expect(screen.getByText('Custom order')).toBeVisible()
})

test('failed saves report the conflict and restore server order', async () => {
  const user = userEvent.setup()
  const { get, releaseSave } = renderModelsPage({
    failSave: true,
    holdSave: true,
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const handle = await screen.findByRole('button', {
    name: 'Reorder Key Backup',
  })
  fireEvent.keyDown(handle, { key: 'ArrowUp' })
  const list = screen.getByRole('list', { name: 'Keys for model-alpha' })
  await waitFor(() =>
    expect(
      within(within(list).getAllByRole('listitem')[0]).getByText('Backup')
    ).toBeVisible()
  )
  await act(async () => releaseSave())
  expect(
    await screen.findByText('Key route changed. Refresh and try again.')
  ).toBeVisible()
  await waitFor(() => {
    expect(
      get.mock.calls.filter(
        ([url, config]) =>
          url === '/api/channel/model_key_route/order' &&
          (config?.params as { model?: string } | undefined)?.model ===
            'model-alpha'
      )
    ).toHaveLength(2)
    const keys = within(list).getAllByRole('listitem')
    expect(within(keys[0]).getByText('Primary')).toBeVisible()
    expect(within(keys[1]).getByText('Backup')).toBeVisible()
  })
  expect(screen.queryByText('Custom order')).not.toBeInTheDocument()
})

test('the supplier filter narrows cards to one vendor and defaults to All', async () => {
  const user = userEvent.setup()
  renderModelsPage()
  const count = await screen.findByText('2 / 2 models')
  const supplier = screen.getByRole('combobox', { name: 'Supplier' })
  expect(supplier).toHaveTextContent('All')
  await waitFor(() => expect(supplier).toBeEnabled())
  await user.click(supplier)
  expect(
    screen.getAllByRole('option').map((option) => option.textContent?.trim())
  ).toEqual(['All', 'Acme Labs', 'Other Supplier'])
  await user.click(screen.getByRole('option', { name: 'Acme Labs' }))
  expect(count).toHaveTextContent('1 / 2 models')
  expect(screen.getByRole('heading', { name: 'model-alpha' })).toBeVisible()
  expect(
    screen.queryByRole('heading', { name: 'model-beta' })
  ).not.toBeInTheDocument()
  await user.click(supplier)
  await user.click(screen.getByRole('option', { name: 'All' }))
  expect(count).toHaveTextContent('2 / 2 models')
  expect(screen.getByRole('heading', { name: 'model-beta' })).toBeVisible()
})

test('the supplier filter combines with search and the group selector', async () => {
  const user = userEvent.setup()
  renderModelsPage({
    models: [
      { ...catalog[0], vendor_id: 1 },
      { ...catalog[1], vendor_id: 1 },
      { ...catalog[1], model: 'model-gamma', vendor_id: 2 },
    ],
  })
  const count = await screen.findByText('3 / 3 models')
  const supplier = screen.getByRole('combobox', { name: 'Supplier' })
  await waitFor(() => expect(supplier).toBeEnabled())
  await user.click(supplier)
  await user.click(screen.getByRole('option', { name: 'Acme Labs' }))
  expect(count).toHaveTextContent('2 / 3 models')
  await user.type(screen.getByRole('searchbox'), 'beta')
  expect(count).toHaveTextContent('1 / 3 models')
  expect(screen.getByRole('heading', { name: 'model-beta' })).toBeVisible()
  // A model of another supplier does not appear under this filter.
  await user.clear(screen.getByRole('searchbox'))
  await user.type(screen.getByRole('searchbox'), 'gamma')
  expect(count).toHaveTextContent('0 / 3 models')
  expect(screen.getByText('No model found.')).toBeVisible()
})

test('a Key card opens the channel editor for its channel, not for a drag', async () => {
  const user = userEvent.setup()
  const { get, post } = renderModelsPage()
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  const [firstCard, secondCard] = within(list).getAllByRole('listitem')
  expect(firstCard.tagName).toBe('LI')
  expect(firstCard).not.toHaveAttribute('role')
  expect(firstCard).not.toHaveAttribute('tabindex')
  const edit = within(firstCard).getByRole('button', {
    name: 'Edit Channel: Channel One · Primary',
  })
  const handle = within(firstCard).getByRole('button', {
    name: 'Reorder Key Primary',
  })
  expect(edit.tagName).toBe('BUTTON')
  expect(edit).toHaveAttribute('type', 'button')
  expect(edit).toHaveAttribute('aria-haspopup', 'dialog')
  expect(edit).toHaveClass('absolute', 'inset-0', 'size-full')
  expect(edit).not.toContainElement(handle)
  expect(handle).not.toContainElement(edit)
  expect(within(firstCard).getAllByRole('button')).toEqual([edit, handle])
  expect(edit.querySelector('button, a, input, [tabindex]')).toBeNull()

  // The drag handle keeps its own behaviour and never opens the editor.
  // A click is dispatched directly because the gesture itself needs pointer
  // capture, which jsdom does not implement.
  fireEvent.click(
    within(secondCard).getByRole('button', { name: 'Reorder Key Backup' })
  )
  expect(get).not.toHaveBeenCalledWith('/api/channel/2', expect.anything())

  // The card-wide native button opens the shared editor for that channel.
  await user.click(
    within(secondCard).getByRole('button', {
      name: 'Edit Channel: Channel Two · Backup',
    })
  )
  const editor = await screen.findByRole('dialog', { name: 'Edit Channel' })
  expect(get).toHaveBeenCalledWith('/api/channel/2', expect.anything())
  expect(
    await within(editor).findByRole('button', { name: 'Update Channel' })
  ).toBeVisible()
  expect(post).not.toHaveBeenCalled()

  // Escape closes it and the routing order is still there.
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Channel' })
    ).not.toBeInTheDocument()
  )
  expect(
    screen.getByRole('list', { name: 'Keys for model-alpha' })
  ).toBeVisible()

  // Enter on the focused card control opens the same editor.
  act(() => edit.focus())
  await user.keyboard('{Enter}')
  const otherEditor = await screen.findByRole('dialog', {
    name: 'Edit Channel',
  })
  expect(
    await within(otherEditor).findByRole('button', { name: 'Update Channel' })
  ).toBeVisible()
  expect(get).toHaveBeenCalledWith('/api/channel/1', expect.anything())
})

test('an identity-only Key card edits the loaded channel instead of creating a new one', async () => {
  const user = userEvent.setup()
  const { get, post } = renderModelsPage()
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await user.click(
    await screen.findByRole('button', {
      name: 'Edit Channel: Channel Two · Backup',
    })
  )
  const editor = await screen.findByRole('dialog', { name: 'Edit Channel' })
  const name = await within(editor).findByDisplayValue('Edited Channel 2')
  await user.clear(name)
  await user.type(name, 'Updated from routing')
  await user.click(
    within(editor).getByRole('button', { name: 'Update Channel' })
  )
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/channel/',
      expect.objectContaining({ id: 2, name: 'Updated from routing' }),
      expect.anything()
    )
  )
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Channel' })
    ).not.toBeInTheDocument()
  )
  expect(post).not.toHaveBeenCalled()
  expect(get).toHaveBeenCalledWith('/api/channel/2', expect.anything())
  expect(
    screen.getByRole('list', { name: 'Keys for model-alpha' })
  ).toBeVisible()
})

test('the drag handle never opens the channel editor', async () => {
  // The pointer gesture itself needs pointer capture, which jsdom does not
  // implement; this covers the click that ends a press on the handle.
  const user = userEvent.setup()
  const { get, post } = renderModelsPage()
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  const [firstCard, secondCard] = within(list).getAllByRole('listitem')
  for (const card of [firstCard, secondCard]) {
    const handle = within(card).getByRole('button', { name: /Reorder Key/ })
    fireEvent.click(handle)
    act(() => handle.focus())
    await user.keyboard('{Enter} ')
  }
  expect(
    screen.queryByRole('dialog', { name: 'Edit Channel' })
  ).not.toBeInTheDocument()
  expect(
    get.mock.calls.some(([url]) => /^\/api\/channel\/\d+$/.test(String(url)))
  ).toBe(false)
  expect(post).not.toHaveBeenCalled()
})

test('a card without channel edit permission is not a button', async () => {
  const user = userEvent.setup()
  renderModelsPage({ canWrite: false })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const list = await screen.findByRole('list', { name: 'Keys for model-alpha' })
  const [firstCard] = within(list).getAllByRole('listitem')
  expect(firstCard).not.toHaveAttribute('role')
  expect(firstCard).not.toHaveAttribute('tabindex')
  expect(
    within(firstCard).queryByRole('button', { name: /Edit Channel/ })
  ).not.toBeInTheDocument()
  await user.click(within(firstCard).getByText('Channel One'))
  expect(
    screen.queryByRole('dialog', { name: 'Edit Channel' })
  ).not.toBeInTheDocument()
})

test('search and concrete group selection update filtered and total model counts', async () => {
  const user = userEvent.setup()
  const { get } = renderModelsPage()
  const search = await screen.findByRole('searchbox', {
    name: 'Search models...',
  })
  const count = screen.getByText('2 / 2 models')
  expect(count).toHaveAttribute('role', 'status')
  await user.type(search, 'BETA')
  expect(count).toHaveTextContent('1 / 2 models')
  expect(
    screen.queryByRole('heading', { name: 'model-alpha' })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('heading', { name: 'model-beta' })).toBeVisible()
  await user.type(search, '-missing')
  expect(screen.getByText('No model found.')).toBeVisible()
  expect(count).toHaveTextContent('0 / 2 models')
  await user.clear(search)
  expect(count).toHaveTextContent('2 / 2 models')
  await user.click(screen.getByRole('combobox', { name: 'Group' }))
  expect(
    screen.getAllByRole('option').map((option) => option.textContent?.trim())
  ).toEqual(['default', 'premium'])
  await user.click(screen.getByRole('option', { name: 'premium' }))
  expect(count).toHaveTextContent('1 / 2 models')
  expect(screen.getByRole('heading', { name: 'model-alpha' })).toBeVisible()
  expect(
    screen.queryByRole('heading', { name: 'model-beta' })
  ).not.toBeInTheDocument()
  await user.click(
    screen.getByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await screen.findByText('Primary')
  expect(get).toHaveBeenCalledWith(
    '/api/channel/model_key_route/order',
    expect.objectContaining({
      params: { model: 'model-alpha', group: 'premium' },
    })
  )
})

test.each([
  ['en', '2 / 1,234 models'],
  ['zhCN', '2 / 1,234 个模型'],
  ['zhTW', '2 / 1,234 個模型'],
  ['fr', '2 / 1\u202f234 modèles'],
  ['ru', 'моделей: 2 / 1\u00a0234'],
  ['ja', '2 / 1,234 モデル'],
  ['vi', '2 / 1.234 mô hình'],
  ['invalid_locale', '2 / 1,234 models'],
])(
  'model counts follow a language change to %s',
  async (language, expected) => {
    const i18n = createInstance()
    await i18n.init({
      lng: 'en',
      fallbackLng: 'en',
      initAsync: false,
      interpolation: { escapeValue: false },
      resources: {
        en: enLocale,
        zhCN: zhLocale,
        zhTW: zhTwLocale,
        fr: frLocale,
        ru: ruLocale,
        ja: jaLocale,
        vi: viLocale,
      },
    })
    // A four-digit catalog with only two visible cards exercises number grouping
    // without mounting or fetching routes for thousands of filtered-out models.
    renderModelsPage({
      i18n,
      models: [
        ...catalog,
        ...Array.from({ length: 1232 }, (_, index) => ({
          model: `retired-model-${index}`,
          channel_count: 0,
          groups: [],
          override_scopes: [],
          vendor_id: 0,
        })),
      ],
    })
    const count = await screen.findByText('2 / 1,234 models')
    await act(async () => {
      await i18n.changeLanguage(language)
    })
    expect(count.textContent).toBe(expected)
  }
)

test('confirmed reset replaces custom order without collapsing the card', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage({
    order: {
      ...initialOrder,
      custom: true,
      custom_scope: 'group',
      items: [secondKey, firstKey],
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  const collapse = screen.getByRole('button', {
    name: 'Collapse Keys for model-alpha',
  })
  const reset = await screen.findByRole('button', { name: 'Reset' })
  expect(collapse).not.toContainElement(reset)
  await user.click(reset)
  expect(collapse).toHaveAttribute('aria-expanded', 'true')
  expect(post).not.toHaveBeenCalled()
  const dialog = within(await screen.findByRole('alertdialog'))
  await user.click(dialog.getByRole('button', { name: 'Reset' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/model_key_route/reset',
      {
        model: 'model-alpha',
        group: 'default',
        revision: 'alpha-default-v1',
      },
      expect.anything()
    )
  )
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(within(collapse).getByText('Channel priority')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Reset' })
  ).not.toBeInTheDocument()
  const list = screen.getByRole('list', { name: 'Keys for model-alpha' })
  expect(
    within(within(list).getAllByRole('listitem')[0]).getByText('Primary')
  ).toBeVisible()
})

test('Reset on a collapsed header opens confirmation without a stale order read', async () => {
  const user = userEvent.setup()
  const { get, post } = renderModelsPage({
    order: { ...initialOrder, custom: true, custom_scope: 'group' },
  })
  const trigger = await screen.findByRole('button', {
    name: 'Expand Keys for model-alpha',
  })
  await user.click(trigger)
  await screen.findByRole('list', { name: 'Keys for model-alpha' })
  await user.click(trigger)
  await user.click(screen.getByRole('button', { name: 'Reset' }))
  const confirmation = await screen.findByRole('alertdialog')
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
  expect(
    screen.queryByRole('list', { name: 'Keys for model-alpha', hidden: true })
  ).not.toBeInTheDocument()
  expect(post).not.toHaveBeenCalled()
  await user.click(within(confirmation).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(confirmation).not.toBeInTheDocument())
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
  // A collapsed card must not poll or refetch on its own.
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(1)
})

test('read-only cards preserve status and concurrency', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage({
    canWrite: false,
    order: {
      ...initialOrder,
      custom: true,
      custom_scope: 'group',
      items: [
        {
          ...firstKey,
          channel_status: 2,
          key_status: 3,
          key_name: '',
          concurrency_current: null,
          new: true,
        },
        { ...secondKey, concurrency_limit: 0 },
      ],
    },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  expect(await screen.findByText('Key #1')).toBeVisible()
  expect(screen.getByText('Disabled')).toBeVisible()
  expect(screen.getByText('Auto Disabled')).toBeVisible()
  expect(screen.getByText('New')).toBeVisible()
  expect(screen.getByText('-/5')).toBeVisible()
  expect(screen.getByText('0/∞')).toBeVisible()
  const handle = screen.getByRole('button', { name: 'Reorder Key Key #1' })
  expect(handle).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Reset' })).toBeDisabled()
  fireEvent.keyDown(handle, { key: 'ArrowRight' })
  expect(post).not.toHaveBeenCalled()
})

test('a channel edit refreshes the expanded routing cards without a reload', async () => {
  const user = userEvent.setup()
  const { get, client } = renderModelsPage()
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await screen.findByRole('list', { name: 'Keys for model-alpha' })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  const orderReads = () =>
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    ).length
  expect(orderReads()).toBe(1)
  act(() => invalidateChannelRoutingQueries(client))
  await waitFor(() => expect(orderReads()).toBe(2))
  await waitFor(() => expect(client.isFetching()).toBe(0))
  // A collapsed card stays quiet after the invalidation.
  expect(
    get.mock.calls.filter(
      ([url, config]) =>
        url === '/api/channel/model_key_route/order' &&
        (config?.params as { model?: string } | undefined)?.model ===
          'model-beta'
    )
  ).toHaveLength(0)
})

test('a login-plugin Key opens its own account manager without a channel-page provider', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage({
    canManageKeys: true,
    channelDetails: {
      2: {
        ...channelRow(2),
        type: 61,
        name: 'Routing plugin channel',
        base_url: 'https://routing-plugin.example.test',
        setting: JSON.stringify({ task_plugin_key: 'routing-login' }),
      },
    },
    taskPlugins: [
      {
        key: 'routing-login',
        name: 'Routing Login',
        models: ['model-alpha'],
        login: true,
      },
    ],
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  await user.click(
    await screen.findByRole('button', {
      name: 'Edit Channel: Channel Two · Backup',
    })
  )
  const editor = await screen.findByRole('dialog', { name: 'Edit Channel' })
  expect(
    await within(editor).findByDisplayValue('Routing plugin channel')
  ).toBeVisible()
  expect(await within(editor).findByText('Routing account')).toBeVisible()
  await user.click(within(editor).getByRole('button', { name: 'Manage Keys' }))
  const manager = await screen.findByRole('dialog', {
    name: /Multi-Key Management/,
  })
  expect(await within(manager).findByText('Routing allocation')).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({ channel_id: 2, action: 'get_key_status' }),
    expect.anything()
  )
  await user.keyboard('{Escape}')
  await waitFor(() => expect(manager).not.toBeInTheDocument())
  expect(editor).toBeVisible()
  await user.keyboard('{Escape}')
  await waitFor(() => expect(editor).not.toBeInTheDocument())
  expect(
    screen.getByRole('list', { name: 'Keys for model-alpha' })
  ).toBeVisible()
})

test('the supplier selector includes assignments beyond the first 100 vendors', async () => {
  const user = userEvent.setup()
  const allVendors = Array.from({ length: 101 }, (_, index) => ({
    id: 101 - index,
    name: `Supplier ${101 - index}`,
  }))
  const { get, client } = renderModelsPage({ vendors: allVendors })
  await screen.findByText('2 / 2 models')
  await waitFor(() => expect(client.isFetching()).toBe(0))
  await user.click(screen.getByRole('combobox', { name: 'Supplier' }))
  await user.click(await screen.findByRole('option', { name: 'Supplier 1' }))
  expect(screen.getByText('1 / 2 models')).toBeVisible()
  expect(screen.getByRole('heading', { name: 'model-alpha' })).toBeVisible()
  expect(
    screen.queryByRole('heading', { name: 'model-beta' })
  ).not.toBeInTheDocument()
  expect(get).toHaveBeenCalledWith(
    '/api/vendors/',
    expect.objectContaining({ params: { p: 2, page_size: 100 } })
  )
  expect(
    get.mock.calls.filter(([url]) => url === '/api/vendors/')
  ).toHaveLength(2)
})

test('a failed later supplier page offers Retry instead of a successful partial selector', async () => {
  const user = userEvent.setup()
  const allVendors = Array.from({ length: 101 }, (_, index) => ({
    id: 101 - index,
    name: `Supplier ${101 - index}`,
  }))
  const { allowVendorPages } = renderModelsPage({
    vendors: allVendors,
    failVendorPage: 2,
  })
  expect(await screen.findByText('Supplier page failed')).toBeVisible()
  expect(screen.getByRole('combobox', { name: 'Supplier' })).toBeDisabled()
  allowVendorPages()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  const supplier = screen.getByRole('combobox', { name: 'Supplier' })
  await waitFor(() => expect(supplier).toBeEnabled())
  await user.click(supplier)
  await user.click(await screen.findByRole('option', { name: 'Supplier 1' }))
  expect(screen.getByRole('heading', { name: 'model-alpha' })).toBeVisible()
})

test('expanded offscreen cards retain their order but pause reads until visible again', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  const observed = new Map<Element, IntersectionObserverCallback>()
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(private callback: IntersectionObserverCallback) {}
      observe(target: Element) {
        observed.set(target, this.callback)
      }
      disconnect() {}
    }
  )
  const user = userEvent.setup()
  const { get, client } = renderModelsPage()
  const alpha = await screen.findByRole('button', {
    name: 'Expand Keys for model-alpha',
  })
  const beta = screen.getByRole('button', {
    name: 'Expand Keys for model-beta',
  })
  const alphaCard = screen.getByRole('article', { name: 'model-alpha' })
  const betaCard = screen.getByRole('article', { name: 'model-beta' })
  act(() => {
    observed.get(alphaCard)?.(
      [intersectionEntry(alphaCard, true)],
      {} as IntersectionObserver
    )
    observed.get(betaCard)?.(
      [intersectionEntry(betaCard, true)],
      {} as IntersectionObserver
    )
  })
  await user.click(alpha)
  await user.click(beta)
  await screen.findByRole('list', { name: 'Keys for model-beta' })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  act(() => {
    observed.get(alphaCard)?.(
      [intersectionEntry(alphaCard, false)],
      {} as IntersectionObserver
    )
  })
  await act(async () => {
    await vi.advanceTimersByTimeAsync(180_000)
  })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  const alphaReads = get.mock.calls.filter(
    ([url, config]) =>
      url === '/api/channel/model_key_route/order' &&
      (config?.params as { model?: string } | undefined)?.model ===
        'model-alpha'
  )
  expect(alphaReads).toHaveLength(1)
  expect(
    get.mock.calls.filter(
      ([url, config]) =>
        url === '/api/channel/model_key_route/order' &&
        (config?.params as { model?: string } | undefined)?.model ===
          'model-beta'
    )
  ).toHaveLength(7)
  expect(alpha).toHaveAttribute('aria-expanded', 'true')
  expect(
    within(
      screen.getByRole('list', { name: 'Keys for model-alpha' })
    ).getByText('Primary')
  ).toBeVisible()
  act(() => {
    observed.get(alphaCard)?.(
      [intersectionEntry(alphaCard, true)],
      {} as IntersectionObserver
    )
  })
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000)
  })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(
    get.mock.calls.filter(
      ([url, config]) =>
        url === '/api/channel/model_key_route/order' &&
        (config?.params as { model?: string } | undefined)?.model ===
          'model-alpha'
    )
  ).toHaveLength(2)
})

test(
  '61 expanded cards stay below the three-minute API budget and can still save',
  { timeout: 30_000 },
  async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    vi.stubGlobal(
      'IntersectionObserver',
      class {
        constructor(private callback: IntersectionObserverCallback) {}
        observe(target: Element) {
          this.callback(
            [intersectionEntry(target, true)],
            this as unknown as IntersectionObserver
          )
        }
        disconnect() {}
      }
    )
    const models = Array.from({ length: 61 }, (_, index) => ({
      ...catalog[0],
      model: `budget-model-${index + 1}`,
    }))
    const { get, post, client, pendingReadResponses } = renderModelsPage({
      models,
      controlledReadResponses: true,
    })
    await screen.findByRole('button', { name: 'Expand Keys for budget-model-61' })
    act(() => {
      for (const trigger of screen.getAllByRole('button', {
        name: /^Expand Keys for budget-model-/,
      })) {
        fireEvent.click(trigger)
      }
    })
    await completeRoutingReads(pendingReadResponses, 61)
    expect(client.isFetching()).toBe(0)
    expect(
      get.mock.calls.filter(
        ([url]) => url === '/api/channel/model_key_route/order'
      )
    ).toHaveLength(61)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(180_000)
    })
    await completeRoutingReads(pendingReadResponses, 61)
    expect(client.isFetching()).toBe(0)
    expect(get.mock.calls.length).toBeLessThan(360)
    expect(
      get.mock.calls.filter(
        ([url]) => url === '/api/channel/model_key_route/order'
      ).length
    ).toBeGreaterThan(61)
    const first = screen.getByRole('list', { name: 'Keys for budget-model-1' })
    fireEvent.keyDown(
      within(first).getByRole('button', { name: 'Reorder Key Backup' }),
      { key: 'ArrowLeft' }
    )
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/model_key_route/order',
        expect.objectContaining({
          model: 'budget-model-1',
          entry_ids: ['9007199254740995', '9007199254740993'],
        }),
        expect.anything()
      )
    )
    expect(
      await within(
        screen.getByRole('article', { name: 'budget-model-1' })
      ).findByText('Custom order')
    ).toBeVisible()
  }
)

test('channel-read denial falls back to metadata once', async () => {
  const { get, router } = renderModelsPage({ canRead: false })
  const metadata = await screen.findByRole('tab', { name: 'Models' })
  expect(metadata).toHaveAttribute('aria-selected', 'true')
  expect(
    screen.queryByRole('tab', { name: 'Model routing' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('tab', { name: 'Model priority' })
  ).not.toBeInTheDocument()
  await waitFor(() =>
    expect(router.state.location.pathname).toBe('/models/metadata')
  )
  expect(
    get.mock.calls.some(([url]) => url === '/api/channel/model_priority/models')
  ).toBe(false)
  expect(
    get.mock.calls.some(([url]) => url === '/api/channel/model_key_route/order')
  ).toBe(false)
})

test('empty catalogs show the shared model empty state', async () => {
  renderModelsPage({ models: [] })
  expect(await screen.findByText('No models available')).toBeVisible()
  expect(screen.queryByRole('searchbox')).not.toBeInTheDocument()
})

test('failed reads retry into the shared empty Key state', async () => {
  const user = userEvent.setup()
  const { allowReads } = renderModelsPage({
    order: { ...initialOrder, items: [] },
    failRead: true,
  })
  await user.click(
    await screen.findByRole('button', { name: 'Expand Keys for model-alpha' })
  )
  expect(await screen.findByText('Route read failed')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: /Reorder Key/ })
  ).not.toBeInTheDocument()
  allowReads()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('No Keys available')).toBeVisible()
})

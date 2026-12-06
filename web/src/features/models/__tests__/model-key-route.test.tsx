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

import { CHANNEL_CONCURRENCY_REFRESH_MS } from '@/features/channels/hooks/use-channel-concurrency'
import { Models } from '@/features/models'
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

const catalog: ModelChannelPriorityModel[] = [
  {
    model: 'model-alpha',
    channel_count: 2,
    groups: ['default', 'premium', 'auto'],
    override_scopes: ['archived'],
  },
  {
    model: 'model-beta',
    channel_count: 1,
    groups: ['default'],
    override_scopes: [],
  },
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

function renderModelsPage(
  options: {
    canRead?: boolean
    canWrite?: boolean
    order?: ModelKeyRouteOrder
    models?: ModelChannelPriorityModel[]
    routedModel?: string
    failSave?: boolean
    holdSave?: boolean
    holdReads?: boolean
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
        },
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
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/channel/model_priority/models') {
      return { data: { success: true, data: options.models ?? catalog } }
    }
    if (url === '/api/channel/model_key_route/order') {
      await readGate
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
    if (url === '/api/models/' || url === '/api/vendors/') {
      return {
        data: {
          success: true,
          data: { items: [], total: 0, page: 1, page_size: 10 },
        },
      }
    }
    return { data: { success: true, data: [] } }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url, body) => {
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
    releaseReads: () => releaseReads?.(),
    releaseSave: () => releaseSave?.(),
    allowReads: () => {
      rejectRead = false
    },
  }
}

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.getState().auth.reset()
  toast.dismiss()
  vi.restoreAllMocks()
  vi.useRealTimers()
})

test('channel-read admins land on routing with collapsed Key counts and source badges', async () => {
  const { get } = renderModelsPage()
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
  expect(await within(alpha).findByText('Keys: 2')).toBeVisible()
  expect(await within(beta).findByText('Keys: 1')).toBeVisible()
  expect(within(alpha).getByText('Channel priority')).toBeVisible()
  expect(within(beta).getByText('Channel priority')).toBeVisible()
  expect(
    screen.queryByRole('list', { name: /Keys for/ })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByText('Expand to load routing order')
  ).not.toBeInTheDocument()
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(2)
})

test('a collapsed custom routing header shows its saved source without expanding', async () => {
  renderModelsPage({
    order: { ...initialOrder, custom: true, custom_scope: 'group' },
  })
  const trigger = await screen.findByRole('button', {
    name: 'Expand Keys for model-alpha',
  })
  expect(await within(trigger).findByText('Custom order')).toBeVisible()
  expect(within(trigger).getByText('Keys: 2')).toBeVisible()
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
  expect(
    screen.queryByRole('list', { name: 'Keys for model-alpha' })
  ).not.toBeInTheDocument()
})

test('a known model renders its shared provider icon beside the name', async () => {
  renderModelsPage({ models: [{ ...catalog[0], model: 'gpt-4o' }] })
  const trigger = await screen.findByRole('button', {
    name: 'Expand Keys for gpt-4o',
  })
  const icon = within(trigger).getByTitle('OpenAI')
  expect(icon).toHaveAttribute('aria-hidden', 'true')
  await waitFor(() => expect(icon.querySelector('svg')).not.toBeNull())
  expect(screen.getByRole('heading', { name: 'gpt-4o' })).toBeVisible()
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
})

test.each([false, true])(
  'background reads use four slots and drain the queue after responses (failure: %s)',
  async (failRead) => {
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
      failRead,
    })
    try {
      const lastHeader = await screen.findByRole('button', {
        name: 'Expand Keys for route-six',
      })
      expect(within(lastHeader).getByText('Loading...')).toBeVisible()
      await waitFor(() =>
        expect(
          get.mock.calls.filter(
            ([url]) => url === '/api/channel/model_key_route/order'
          )
        ).toHaveLength(4)
      )
      await act(async () => releaseReads())
      await waitFor(() => expect(client.isFetching()).toBe(0))
      expect(
        get.mock.calls
          .filter(([url]) => url === '/api/channel/model_key_route/order')
          .map(
            ([, config]) =>
              (config?.params as { model?: string } | undefined)?.model
          )
      ).toEqual(models.map((item) => item.model))
      const expectedSource = failRead
        ? 'Failed to load Key routing'
        : 'Channel priority'
      expect(await within(lastHeader).findByText(expectedSource)).toBeVisible()
      expect(lastHeader).toHaveAttribute('aria-expanded', 'false')
    } finally {
      await act(async () => releaseReads())
      await waitFor(() => expect(client.isFetching()).toBe(0))
    }
  }
)

test('filtering away queued models cancels their background reads', async () => {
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
    await waitFor(() =>
      expect(
        get.mock.calls.filter(
          ([url]) => url === '/api/channel/model_key_route/order'
        )
      ).toHaveLength(4)
    )
    await user.type(screen.getByRole('searchbox'), 'six')
    expect(
      screen.queryByRole('heading', { name: 'route-five' })
    ).not.toBeInTheDocument()
    const startedReads = get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
    expect(startedReads).toHaveLength(4)
    for (const [, config] of startedReads) {
      expect(config?.signal?.aborted).toBe(true)
    }
    await act(async () => releaseReads())
    const trigger = screen.getByRole('button', {
      name: 'Expand Keys for route-six',
    })
    expect(await within(trigger).findByText('Keys: 1')).toBeVisible()
    await waitFor(() => expect(client.isFetching()).toBe(0))
    expect(
      get.mock.calls
        .filter(([url]) => url === '/api/channel/model_key_route/order')
        .map(
          ([, config]) =>
            (config?.params as { model?: string } | undefined)?.model
        )
    ).toEqual([
      'route-one',
      'route-two',
      'route-three',
      'route-four',
      'route-six',
    ])
  } finally {
    await act(async () => releaseReads())
    await waitFor(() => expect(client.isFetching()).toBe(0))
  }
})

test('only expanded cards poll and expansion uses the background cache', async () => {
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
  await within(alpha).findByText('Keys: 2')
  await within(beta).findByText('Keys: 1')
  await waitFor(() => expect(client.isFetching()).toBe(0))
  await act(async () => {
    await vi.advanceTimersByTimeAsync(CHANNEL_CONCURRENCY_REFRESH_MS * 3)
  })
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(2)

  await user.click(alpha)
  expect(
    screen.getByRole('list', { name: 'Keys for model-alpha' })
  ).toBeVisible()
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(2)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(CHANNEL_CONCURRENCY_REFRESH_MS - 1)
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
    await vi.advanceTimersByTimeAsync(CHANNEL_CONCURRENCY_REFRESH_MS * 2)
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

test('Reset on a collapsed header opens confirmation without expanding the card', async () => {
  const user = userEvent.setup()
  const { post } = renderModelsPage({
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

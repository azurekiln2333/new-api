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
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { useEffect } from 'react'
import { I18nextProvider } from 'react-i18next'
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'
import { useModelKeyRouteOrder } from '@/features/models/hooks/use-model-key-route-order'
import { modelKeyRouteQueryKeys } from '@/features/models/lib/query-keys'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import type {
  Channel,
  ChannelConcurrencyEntry,
  MultiKeyStatusResponse,
} from '../../types'
import { ChannelConcurrencyCell } from '../channel-concurrency-context'
import { ChannelConcurrencyRefreshButton } from '../channel-concurrency-refresh-button'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { ChannelsTable } from '../channels-table'
import { MultiKeyManageDialog } from '../dialogs/multi-key-manage-dialog'
import { ChannelConcurrencySummary } from '../drawers/channel-concurrency-summary'
import { ChannelDetailsDrawer } from '../drawers/channel-details-drawer'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})
const clients: QueryClient[] = []

function channel(name: string, id = 3, status = 1, hidden?: boolean): Channel {
  return {
    id,
    type: 1,
    key: '',
    status,
    ...(hidden === undefined ? {} : { hidden }),
    name,
    created_time: 0,
    test_time: 0,
    response_time: 0,
    other: '',
    balance: 0,
    balance_updated_time: 0,
    models: 'gpt-4o',
    group: 'vip',
    used_quota: 0,
    other_info: '',
    remark: '',
    max_input_tokens: 0,
    channel_info: {
      is_multi_key: false,
      multi_key_size: 0,
      multi_key_polling_index: 0,
      multi_key_mode: 'random',
    },
    settings: '{}',
  }
}

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  localStorage.clear()
  useAuthStore.getState().auth.reset()
})

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  clients.splice(0).forEach((client) => client.clear())
  vi.unstubAllGlobals()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

function TestChannelDetailsDrawer() {
  const { open, setOpen, currentRow } = useChannels()
  if (open !== 'channel-details' || !currentRow) return null
  return (
    <ChannelDetailsDrawer
      key={currentRow.id}
      channel={currentRow}
      open
      onOpenChange={(value) => !value && setOpen(null)}
    />
  )
}

async function renderChannelsPage(
  searchGate: () => Promise<void>,
  filtered = true,
  hidden = false,
  options: {
    initialEntry?: string
    itemsByStatus?: Record<string, Channel[]>
    readyName?: string
    withDetailsDrawer?: boolean
    groups?: () => Promise<{
      success: boolean
      data?: string[]
      message?: string
    }>
  } = {}
) {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/channel/search' || url === '/api/channel') {
      await searchGate()
      const params = config?.params as { status?: string } | undefined
      const pages = options.itemsByStatus
      const items = pages?.[params?.status ?? 'all'] ??
        pages?.all ?? [{ ...channel('prod'), hidden }]
      return {
        data: {
          success: true,
          data: {
            items,
            total: items.length,
            type_counts: {},
          },
        },
      }
    }
    if (url === '/api/group/') {
      return {
        data: options.groups
          ? await options.groups()
          : { success: true, data: ['vip'] },
      }
    }
    if (url === '/api/channel/concurrency') {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                id: 3,
                current: 2,
                limit: 5,
                scope: 'cluster',
                sample_time: 1000,
              },
            ],
          },
        },
      }
    }
    if (url.endsWith('/usage')) {
      return {
        data: {
          success: true,
          data: {
            channel_id: 3,
            request_count: 0,
            prompt_tokens: 0,
            completion_tokens: 0,
            total_tokens: 0,
            quota: 0,
            models: [],
          },
        },
      }
    }
    return { data: { success: true, data: ['vip'] } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const channelsRoute = createRoute({
    getParentRoute: () => auth,
    path: 'channels/',
    component: () => (
      <ChannelsProvider>
        <TooltipProvider>
          <ChannelsTable />
          {options.withDetailsDrawer ? <TestChannelDetailsDrawer /> : null}
        </TooltipProvider>
      </ChannelsProvider>
    ),
  })
  const initialEntry =
    options.initialEntry ??
    (filtered
      ? '/channels/?filter=prod&group=%5B%22vip%22%5D&status=%5B%22enabled%22%5D&model=gpt-4o'
      : '/channels/')
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([channelsRoute])]),
    history: createMemoryHistory({ initialEntries: [initialEntry] }),
  })
  await router.load()
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  expect(
    (await screen.findAllByText(options.readyName ?? 'prod', { exact: true }))
      .length
  ).toBeGreaterThan(0)
  return get
}

it('the table list warns only for missing configured groups and clears the warning after recreation', async () => {
  localStorage.setItem('channels:view-mode', 'table')
  const rows = [
    { ...channel('prod'), group: ' default, retired, vip, retired, VIP ' },
    { ...channel('prod-valid', 4), group: 'default,vip' },
  ]
  const original = structuredClone(rows)
  let groups = ['default', 'vip']
  const put = vi.spyOn(api, 'put')
  const post = vi.spyOn(api, 'post')
  const get = await renderChannelsPage(() => Promise.resolve(), true, false, {
    itemsByStatus: { all: rows },
    groups: async () => ({ success: true, data: groups }),
  })
  const warning = await screen.findByRole('note', {
    name: 'Group no longer exists',
  })
  expect(within(warning).getByText('retired', { exact: true })).toBeVisible()
  expect(within(warning).getByText('VIP', { exact: true })).toBeVisible()
  expect(
    within(warning).queryByText('vip', { exact: true })
  ).not.toBeInTheDocument()
  expect(
    within(warning).queryByText('default', { exact: true })
  ).not.toBeInTheDocument()
  expect(
    screen.getAllByRole('note', { name: 'Group no longer exists' })
  ).toHaveLength(1)
  expect(get.mock.calls.filter(([url]) => url === '/api/group/')).toHaveLength(
    1
  )
  groups = ['default', 'vip', 'retired', 'VIP']
  await userEvent.setup().click(screen.getByRole('button', { name: 'Refresh' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('note', { name: 'Group no longer exists' })
    ).not.toBeInTheDocument()
  )
  expect(get.mock.calls.filter(([url]) => url === '/api/group/')).toHaveLength(
    2
  )
  expect(rows).toEqual(original)
  expect(put).not.toHaveBeenCalled()
  expect(post).not.toHaveBeenCalled()
})

it('the card list hides missing-group warnings on cards and shows them in the details drawer until recreated', async () => {
  localStorage.setItem('channels:view-mode', 'card')
  const rows = [
    { ...channel('prod'), group: ' default, retired, vip, retired, VIP ' },
    { ...channel('prod-valid', 4), group: 'default,vip' },
  ]
  const original = structuredClone(rows)
  let groups = ['default', 'vip']
  const put = vi.spyOn(api, 'put')
  const post = vi.spyOn(api, 'post')
  const get = await renderChannelsPage(() => Promise.resolve(), false, false, {
    itemsByStatus: { all: rows },
    withDetailsDrawer: true,
    groups: async () => ({ success: true, data: groups }),
  })
  await waitFor(() => expect(clients.at(-1)?.isFetching()).toBe(0))
  expect(
    screen.queryByRole('note', { name: 'Group no longer exists' })
  ).not.toBeInTheDocument()

  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'prod' }))
  const drawer = await screen.findByRole('dialog', { name: 'prod' })
  const warning = await within(drawer).findByRole('note', {
    name: 'Group no longer exists',
  })
  expect(within(warning).getByText('retired', { exact: true })).toBeVisible()
  expect(within(warning).getByText('VIP', { exact: true })).toBeVisible()
  expect(
    within(warning).queryByText('vip', { exact: true })
  ).not.toBeInTheDocument()
  expect(
    within(warning).queryByText('default', { exact: true })
  ).not.toBeInTheDocument()
  expect(get.mock.calls.filter(([url]) => url === '/api/group/')).toHaveLength(
    1
  )

  await user.click(within(drawer).getByRole('button', { name: 'Close' }))
  await waitFor(() =>
    expect(screen.queryByRole('dialog', { name: 'prod' })).toBeNull()
  )

  groups = ['default', 'vip', 'retired', 'VIP']
  await user.click(screen.getByRole('button', { name: 'Refresh' }))
  await waitFor(() => expect(clients.at(-1)?.isFetching()).toBe(0))
  expect(
    screen.queryByRole('note', { name: 'Group no longer exists' })
  ).not.toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: 'prod' }))
  const refreshedDrawer = await screen.findByRole('dialog', { name: 'prod' })
  expect(
    within(refreshedDrawer).queryByRole('note', {
      name: 'Group no longer exists',
    })
  ).not.toBeInTheDocument()
  expect(get.mock.calls.filter(([url]) => url === '/api/group/')).toHaveLength(
    2
  )
  expect(rows).toEqual(original)
  expect(put).not.toHaveBeenCalled()
  expect(post).not.toHaveBeenCalled()
})

it.each(['card', 'table'])(
  'the %s list does not infer group deletion from a pending or failed group read',
  async (view) => {
    localStorage.setItem('channels:view-mode', view)
    let release!: () => void
    let gate = new Promise<void>((resolve) => {
      release = resolve
    })
    let response: { success: boolean; data?: string[]; message?: string } = {
      success: false,
      message: 'Group catalog unavailable',
    }
    const rows = [{ ...channel('prod'), group: 'default,retired' }]
    const get = await renderChannelsPage(
      () => Promise.resolve(),
      false,
      false,
      {
        itemsByStatus: { all: rows },
        withDetailsDrawer: view === 'card',
        groups: async () => {
          await gate
          return response
        },
      }
    )
    expect(
      screen.queryByRole('note', { name: 'Group no longer exists' })
    ).not.toBeInTheDocument()
    await act(async () => {
      release()
    })
    await waitFor(() => expect(clients.at(-1)?.isFetching()).toBe(0))
    expect(
      screen.queryByRole('note', { name: 'Group no longer exists' })
    ).not.toBeInTheDocument()

    const user = userEvent.setup()
    if (view === 'card') {
      await user.click(screen.getByRole('button', { name: 'prod' }))
      const failedDrawer = await screen.findByRole('dialog', { name: 'prod' })
      expect(
        within(failedDrawer).queryByRole('note', {
          name: 'Group no longer exists',
        })
      ).not.toBeInTheDocument()
      await user.click(
        within(failedDrawer).getByRole('button', { name: 'Close' })
      )
      await waitFor(() =>
        expect(screen.queryByRole('dialog', { name: 'prod' })).toBeNull()
      )
    }

    response = { success: true, data: ['default'] }
    gate = Promise.resolve()
    const refresh = screen.getByRole('button', { name: 'Refresh' })
    await user.click(refresh)
    if (view === 'card') {
      await waitFor(() => expect(clients.at(-1)?.isFetching()).toBe(0))
      expect(
        screen.queryByRole('note', { name: 'Group no longer exists' })
      ).not.toBeInTheDocument()
      await user.click(screen.getByRole('button', { name: 'prod' }))
      const drawer = await screen.findByRole('dialog', { name: 'prod' })
      const warning = await within(drawer).findByRole('note', {
        name: 'Group no longer exists',
      })
      expect(
        within(warning).getByText('retired', { exact: true })
      ).toBeVisible()
      await user.click(within(drawer).getByRole('button', { name: 'Close' }))
      await waitFor(() =>
        expect(screen.queryByRole('dialog', { name: 'prod' })).toBeNull()
      )
    } else {
      const warning = await screen.findByRole('note', {
        name: 'Group no longer exists',
      })
      expect(
        within(warning).getByText('retired', { exact: true })
      ).toBeVisible()
    }

    response = { success: false, message: 'Group catalog unavailable' }
    await user.click(refresh)
    await waitFor(() => expect(clients.at(-1)?.isFetching()).toBe(0))
    if (view === 'card') {
      await user.click(screen.getByRole('button', { name: 'prod' }))
      const drawer = await screen.findByRole('dialog', { name: 'prod' })
      expect(
        within(drawer).queryByRole('note', { name: 'Group no longer exists' })
      ).not.toBeInTheDocument()
    } else {
      expect(
        screen.queryByRole('note', { name: 'Group no longer exists' })
      ).not.toBeInTheDocument()
    }
    expect(
      get.mock.calls.filter(([url]) => url === '/api/group/')
    ).toHaveLength(3)
  }
)

it('the channel page samples its one batched query only while the table is in view', async () => {
  vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] })
  let notify: IntersectionObserverCallback = () => {}
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(callback: IntersectionObserverCallback) {
        notify = callback
      }
      observe() {}
      disconnect() {}
    }
  )
  const get = await renderChannelsPage(() => Promise.resolve())
  const reads = () =>
    get.mock.calls.filter(([url]) => url === '/api/channel/concurrency').length
  await act(async () => {
    await vi.advanceTimersByTimeAsync(15_000)
  })
  expect(reads()).toBe(0)
  act(() =>
    notify(
      [{ isIntersecting: true } as IntersectionObserverEntry],
      {} as IntersectionObserver
    )
  )
  await waitFor(() => expect(reads()).toBe(1))
  await waitFor(() =>
    expect(screen.getAllByText(/2\s*\/\s*5/).length).toBeGreaterThan(0)
  )
  act(() =>
    notify(
      [{ isIntersecting: false } as IntersectionObserverEntry],
      {} as IntersectionObserver
    )
  )
  await act(async () => {
    await vi.advanceTimersByTimeAsync(15_000)
  })
  expect(reads()).toBe(1)
})

it('refetches the channel list with the current filters and marks Refresh busy while it runs', async () => {
  let gate = Promise.resolve()
  const get = await renderChannelsPage(() => gate)
  const searchCalls = () =>
    get.mock.calls.filter(([url]) => url === '/api/channel/search')
  const refresh = screen.getByRole('button', { name: 'Refresh' })
  expect(searchCalls()).toHaveLength(1)
  expect(refresh).toHaveAttribute('aria-busy', 'false')

  let release!: () => void
  gate = new Promise((resolve) => {
    release = resolve
  })
  refresh.focus()
  await userEvent.setup().keyboard('{Enter}')

  await waitFor(() => expect(searchCalls()).toHaveLength(2))
  expect(searchCalls()[1][1]?.params).toEqual(searchCalls()[0][1]?.params)
  expect(refresh).toHaveAttribute('aria-busy', 'true')
  release()
  await waitFor(() => expect(refresh).toHaveAttribute('aria-busy', 'false'))
})

it.each([
  {
    source: 'saved list preference',
    initialEntry: '/channels/',
    endpoint: '/api/channel',
  },
  {
    source: 'legacy list URL value',
    initialEntry: '/channels/?status=%5B%22not-hidden%22%5D',
    endpoint: '/api/channel',
  },
  {
    source: 'saved search preference',
    initialEntry: '/channels/?filter=prod',
    endpoint: '/api/channel/search',
  },
  {
    source: 'legacy search URL value',
    initialEntry: '/channels/?filter=prod&status=%5B%22not-hidden%22%5D',
    endpoint: '/api/channel/search',
  },
])(
  'maps the retired Not hidden $source to All',
  async ({ initialEntry, endpoint }) => {
    localStorage.setItem('channel-status-filter', 'not-hidden')
    const rows = [
      channel('enabled-visible', 13, 1, false),
      channel('disabled-visible', 14, 2, false),
      channel('legacy-null-visible', 15, 1),
    ]
    const get = await renderChannelsPage(
      () => Promise.resolve(),
      false,
      false,
      { initialEntry, itemsByStatus: { all: rows }, readyName: rows[0].name }
    )
    const listCalls = get.mock.calls.filter(([url]) => url === endpoint)
    expect(listCalls.length).toBeGreaterThan(0)
    for (const [, config] of listCalls) {
      expect(
        (config?.params as { status?: string } | undefined)?.status
      ).toBeUndefined()
    }
    for (const row of rows) {
      expect(screen.getByText(row.name, { exact: true })).toBeVisible()
    }
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /^Status/ }))
    for (const option of ['All', 'Enabled', 'Disabled', 'Hidden']) {
      expect(screen.getByRole('option', { name: option })).toBeVisible()
    }
    expect(
      screen.queryByRole('option', { name: 'Not hidden' })
    ).not.toBeInTheDocument()
    await user.keyboard('{Escape}')
  }
)

it.each([
  {
    status: 'all',
    label: 'All',
    expected: ['enabled-visible', 'disabled-visible', 'legacy-null-visible'],
  },
  {
    status: 'enabled',
    label: 'Enabled',
    expected: ['enabled-visible', 'legacy-null-visible'],
  },
  { status: 'disabled', label: 'Disabled', expected: ['disabled-visible'] },
  {
    status: 'hidden',
    label: 'Hidden',
    expected: ['enabled-hidden', 'disabled-hidden'],
  },
])(
  'selects $label and shows the server-filtered result including legacy NULL visibility',
  async ({ status, label, expected }) => {
    const rows = [
      channel('enabled-hidden', 11, 1, true),
      channel('disabled-hidden', 12, 2, true),
      channel('enabled-visible', 13, 1, false),
      channel('disabled-visible', 14, 2, false),
      channel('legacy-null-visible', 15, 1),
    ]
    const resultPages: Record<string, Channel[]> = {
      all: [rows[2], rows[3], rows[4]],
      enabled: [rows[2], rows[4]],
      disabled: [rows[3]],
      hidden: [rows[0], rows[1]],
    }
    const get = await renderChannelsPage(
      () => Promise.resolve(),
      false,
      false,
      {
        initialEntry: '/channels/',
        itemsByStatus: resultPages,
        readyName: 'enabled-visible',
      }
    )
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /^Status/ }))
    await user.click(screen.getByRole('option', { name: label }))
    await user.keyboard('{Escape}')
    await waitFor(() => {
      const request = [...get.mock.calls]
        .reverse()
        .find(
          ([url, config]) =>
            (url === '/api/channel' || url === '/api/channel/search') &&
            (config?.params as { status?: string } | undefined)?.status ===
              (status === 'all' ? undefined : status)
        )
      expect(request).toBeDefined()
    })
    for (const name of expected) {
      expect(await screen.findByText(name, { exact: true })).toBeVisible()
    }
    for (const row of rows.filter((item) => !expected.includes(item.name))) {
      await waitFor(() =>
        expect(
          screen.queryByText(row.name, { exact: true })
        ).not.toBeInTheDocument()
      )
    }
  }
)

it.each([
  { status: 'hidden', label: 'Hidden' },
  { status: 'all', label: 'All' },
])(
  'restores the $label preference and sends the matching server filter',
  async ({ status, label }) => {
    localStorage.setItem('channel-status-filter', status)
    const get = await renderChannelsPage(
      () => Promise.resolve(),
      false,
      status === 'hidden'
    )
    const expectedStatus = status === 'all' ? undefined : status
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/channel',
        expect.objectContaining({
          params: expect.objectContaining({ status: expectedStatus }),
        })
      )
    )
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('button', { name: new RegExp(`Status.*${label}`) })
    )
    for (const option of ['All', 'Enabled', 'Disabled', 'Hidden']) {
      expect(screen.getByRole('option', { name: option })).toBeVisible()
    }
    expect(
      screen.queryByRole('option', { name: 'Not hidden' })
    ).not.toBeInTheDocument()
    await user.keyboard('{Escape}')
  }
)

it.each([
  { filtered: false, endpoint: '/api/channel' },
  { filtered: true, endpoint: '/api/channel/search' },
])(
  'cancels an unfinished $endpoint request when leaving the channel page',
  async ({ filtered, endpoint }) => {
    let gate = Promise.resolve()
    const get = await renderChannelsPage(() => gate, filtered)
    let release!: () => void
    gate = new Promise((resolve) => {
      release = resolve
    })

    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Refresh' }))
    const listCalls = () => get.mock.calls.filter(([url]) => url === endpoint)
    await waitFor(() => expect(listCalls()).toHaveLength(2))
    const signal = listCalls()[1][1]?.signal
    expect(signal).toBeInstanceOf(AbortSignal)
    expect(signal?.aborted).toBe(false)

    cleanup()

    expect(signal?.aborted).toBe(true)
    release()
  }
)

type ManualConcurrencyProps = {
  ids: number[]
  row?: Channel
  withModelRoute?: boolean
}

// Read the ids query parameter from an axios request config. The spy's
// implementation infers the config's params generic as {}, so the lookup is
// centralised here instead of repeated at each assertion.
function requestIds(config: unknown): string {
  const params = (config as { params?: { ids?: unknown } } | undefined)?.params
  return String(params?.ids)
}

// Mock call bodies are typed unknown by vi.spyOn(api, 'post'). Each call site
// narrows through this accessor rather than repeating the cast.
function requestBody(body: unknown): Record<string, unknown> {
  return body as Record<string, unknown>
}

function ManualConcurrencyView(props: ManualConcurrencyProps) {
  const { setConcurrencyIds, setConcurrencyVisible, setCurrentRow } =
    useChannels()
  useEffect(() => {
    setConcurrencyIds(props.ids)
    setConcurrencyVisible(true)
    setCurrentRow(props.row ?? null)
  }, [
    props.ids,
    props.row,
    setConcurrencyIds,
    setConcurrencyVisible,
    setCurrentRow,
  ])
  return (
    <>
      <ChannelConcurrencyRefreshButton />
      <ChannelConcurrencyCell channelId={props.ids[0] ?? null} />
      <ChannelConcurrencySummary channelId={props.ids[0] ?? 0} />
      {props.withModelRoute && <ManualModelRouteReading />}
      {props.row && <MultiKeyManageDialog open onOpenChange={() => {}} />}
    </>
  )
}

function ManualModelRouteReading() {
  const route = useModelKeyRouteOrder({
    model: 'gpt-4o',
    group: 'vip',
    identity: {
      userId: 1,
      role: ROLE.SUPER_ADMIN,
      canRead: true,
      canWrite: true,
    },
    expanded: true,
    visible: true,
    available: true,
    refreshInterval: 30_000,
  })
  return (
    <output aria-label='Model route concurrency'>
      {route.snapshot?.items[0]?.concurrency_current ?? 'unknown'}
    </output>
  )
}

function mountManualConcurrency(props: ManualConcurrencyProps) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const view = (value: typeof props) => (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <ChannelsProvider>
          <TooltipProvider>
            <ManualConcurrencyView {...value} />
          </TooltipProvider>
        </ChannelsProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
  const rendered = render(view(props))
  return {
    client,
    rerender: (value: typeof props) => rendered.rerender(view(value)),
  }
}

function concurrencyEntries(
  ids: string,
  current: number | null,
  shared: number | null | 'omitted' = current,
  keys: ChannelConcurrencyEntry['keys'] = []
): ChannelConcurrencyEntry[] {
  return ids
    .split(',')
    .filter(Boolean)
    .map((id) => ({
      id: Number(id),
      current,
      limit: 5,
      scope: 'cluster',
      sample_time: 1000,
      ...(shared === 'omitted' ? {} : { shared }),
      keys,
    }))
}

it('manual refresh batches all 201 visible channels, refreshes details and active model routes, and serializes duplicate clicks', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  let current = 2
  let finish!: () => void
  const gate = new Promise<void>((resolve) => {
    finish = resolve
  })
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/channel/concurrency') {
      return {
        data: {
          success: true,
          data: { items: concurrencyEntries(requestIds(config), current) },
        },
      }
    }
    if (url === '/api/channel/model_key_route/order') {
      return {
        data: {
          success: true,
          data: {
            model: 'gpt-4o',
            group: 'vip',
            revision: 'r1',
            items: [{ concurrency_current: current }],
          },
        },
      }
    }
    throw new Error(`Unexpected read ${url}`)
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async () => {
    await gate
    return {
      data: {
        success: true,
        data: { expired_owners: 1, retired_boot_owners: 2 },
      },
    }
  })
  const success = vi.spyOn(toast, 'success')
  const ids = Array.from({ length: 201 }, (_, index) => index + 1)
  const { client } = mountManualConcurrency({ ids, withModelRoute: true })
  client.setQueryData(
    modelKeyRouteQueryKeys.order('closed', 'vip', {
      userId: 1,
      role: ROLE.SUPER_ADMIN,
      canRead: true,
      canWrite: true,
    }),
    { items: [] }
  )
  await screen.findByText('2/5', { exact: true })
  const refresh = screen.getByRole('button', { name: 'Refresh concurrency' })
  await userEvent.setup().dblClick(refresh)
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(refresh).toHaveAttribute('aria-busy', 'true')
  expect(refresh).toBeDisabled()
  expect(success).not.toHaveBeenCalled()
  current = 3
  await act(async () => {
    finish()
    await gate
  })
  await waitFor(() => expect(refresh).toBeEnabled())
  expect(refresh).toHaveAttribute('aria-busy', 'false')
  expect(screen.getByText('3/5', { exact: true })).toBeVisible()
  expect(screen.getByRole('region', { name: 'Concurrency' })).toHaveTextContent(
    '3 / 5'
  )
  expect(screen.getByLabelText('Model route concurrency')).toHaveTextContent(
    '3'
  )
  expect(success).toHaveBeenCalledWith('Concurrency refreshed')
  const batches = get.mock.calls.filter(
    ([url]) => url === '/api/channel/concurrency'
  )
  expect(
    batches.map(([, config]) => requestIds(config).split(',').length)
  ).toEqual([200, 1, 200, 1])
  expect(
    get.mock.calls.filter(
      ([url]) => url === '/api/channel/model_key_route/order'
    )
  ).toHaveLength(2)
})

it.each(['partial failure', 'transport failure', 'unknown sample'])(
  'manual refresh does not announce success or manufacture zero after %s',
  async (failure) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    let current: number | null = 2
    const get = vi
      .spyOn(api, 'get')
      .mockImplementation(async (_url, config) => ({
        data: {
          success: true,
          data: { items: concurrencyEntries(requestIds(config), current) },
        },
      }))
    vi.spyOn(api, 'post').mockImplementation(async () => {
      if (failure === 'transport failure') {
        throw new Error('Coordinator unavailable')
      }
      if (failure === 'partial failure') {
        return {
          data: {
            success: false,
            message: 'Incomplete owner scan',
            data: { expired_owners: 4, retired_boot_owners: 0 },
          },
        }
      }
      current = null
      return {
        data: {
          success: true,
          data: { expired_owners: 0, retired_boot_owners: 0 },
        },
      }
    })
    const success = vi.spyOn(toast, 'success')
    const error = vi.spyOn(toast, 'error')
    mountManualConcurrency({ ids: [3] })
    await screen.findByText('2/5', { exact: true })
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Refresh concurrency' }))
    await waitFor(() => expect(error).toHaveBeenCalled())
    expect(success).not.toHaveBeenCalled()
    expect(screen.queryByText('0/5', { exact: true })).not.toBeInTheDocument()
    if (failure !== 'unknown sample') {
      expect(screen.getByText('2/5', { exact: true })).toBeVisible()
      expect(get).toHaveBeenCalledTimes(1)
    } else {
      expect(screen.getAllByText('Unavailable').length).toBeGreaterThan(0)
    }
    expect(
      screen.getByRole('button', { name: 'Refresh concurrency' })
    ).toBeEnabled()
  }
)

it.each([
  { role: ROLE.USER, operate: true },
  { role: ROLE.ADMIN, operate: false },
])(
  'manual refresh cannot run with role $role and operate $operate',
  async ({ role, operate }) => {
    useAuthStore.getState().auth.setUser({
      id: 2,
      username: 'viewer',
      role,
      permissions: { admin_permissions: { channel: { operate } } },
    })
    const post = vi.spyOn(api, 'post')
    mountManualConcurrency({ ids: [] })
    const refresh = screen.getByRole('button', { name: 'Refresh concurrency' })
    expect(refresh).toBeDisabled()
    await userEvent.setup().click(refresh)
    expect(post).not.toHaveBeenCalled()
  }
)

it('late POST completion after actor change is aborted without new samples or feedback', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  let finish!: () => void
  const gate = new Promise<void>((resolve) => {
    finish = resolve
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async () => {
    await gate
    return {
      data: {
        success: true,
        data: { expired_owners: 1, retired_boot_owners: 0 },
      },
    }
  })
  const get = vi.spyOn(api, 'get')
  const success = vi.spyOn(toast, 'success')
  const error = vi.spyOn(toast, 'error')
  mountManualConcurrency({ ids: [] })
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Refresh concurrency' }))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  const signal = post.mock.calls[0][2]?.signal
  act(() => useAuthStore.getState().auth.reset())
  expect(signal?.aborted).toBe(true)
  await act(async () => {
    finish()
    await gate
  })
  expect(get).not.toHaveBeenCalled()
  expect(success).not.toHaveBeenCalled()
  expect(error).not.toHaveBeenCalled()
})

const refreshTestRow = (id = 7) => ({
  ...channel('keys', id),
  channel_info: {
    is_multi_key: true,
    multi_key_size: 2,
    multi_key_polling_index: 0,
    multi_key_mode: 'random' as const,
  },
})

it.each([
  { name: 'a null shared count with no Keys', shared: null, keys: [] },
  {
    name: 'Key samples without a shared count',
    shared: 'omitted' as const,
    keys: [{ id: '701', current: 1, limit: 3, pool: 'key' as const }],
  },
  {
    name: 'an unavailable Key current count',
    shared: 0,
    keys: [
      { id: '701', current: null, limit: null, pool: 'unlimited' as const },
    ],
  },
])(
  'manual refresh rejects $name rather than reporting a complete sample',
  async ({ shared, keys }) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    const get = vi
      .spyOn(api, 'get')
      .mockImplementation(async (_url, config) => ({
        data: {
          success: true,
          data: {
            items: concurrencyEntries(requestIds(config), 1, shared, keys),
          },
        },
      }))
    vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: { expired_owners: 0, retired_boot_owners: 0 },
      },
    })
    const success = vi.spyOn(toast, 'success')
    const error = vi.spyOn(toast, 'error')
    mountManualConcurrency({ ids: [3] })
    await screen.findByText('1/5', { exact: true })
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Refresh concurrency' }))
    await waitFor(() => expect(error).toHaveBeenCalled())
    expect(success).not.toHaveBeenCalled()
    expect(screen.queryByText('0/5', { exact: true })).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Refresh concurrency' })
    ).toBeEnabled()
    expect(get).toHaveBeenCalledTimes(2)
  }
)

it('manual refresh keeps a genuine zero shared count and accepts a complete empty Key sample', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  const get = vi.spyOn(api, 'get').mockImplementation(async (_url, config) => ({
    data: {
      success: true,
      data: { items: concurrencyEntries(requestIds(config), 1, 0, []) },
    },
  }))
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: { expired_owners: 0, retired_boot_owners: 0 },
    },
  })
  const success = vi.spyOn(toast, 'success')
  const error = vi.spyOn(toast, 'error')
  mountManualConcurrency({ ids: [3] })
  await screen.findByText('1/5', { exact: true })
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Refresh concurrency' }))
  await waitFor(() =>
    expect(success).toHaveBeenCalledWith('Concurrency refreshed')
  )
  expect(error).not.toHaveBeenCalled()
  expect(get).toHaveBeenCalledTimes(2)
})

it('manual refresh waits for the same channel Key status and announces success after the page is reloaded', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  let statusCalls = 0
  let finish!: () => void
  const gate = new Promise<void>((resolve) => {
    finish = resolve
  })
  const row = refreshTestRow()
  const post = vi
    .spyOn(api, 'post')
    .mockImplementation(async (url, body, config) => {
      if (url === '/api/channel/concurrency/refresh') {
        return {
          data: {
            success: true,
            data: { expired_owners: 1, retired_boot_owners: 0 },
          },
        }
      }
      const request = body as {
        action: string
        page: number
        page_size: number
      }
      expect(request.action).toBe('get_key_status')
      statusCalls++
      if (statusCalls === 2) await gate
      expect(config?.signal).toBeInstanceOf(AbortSignal)
      const name = statusCalls === 1 ? 'Before refresh' : 'After refresh'
      return {
        data: {
          success: true,
          data: {
            keys: [{ id: '701', index: 0, rev: 1, status: 1, name }],
            total: 1,
            total_pages: 1,
            page: request.page,
            page_size: request.page_size,
            enabled_count: 1,
            manual_disabled_count: 0,
            auto_disabled_count: 0,
          },
        },
      }
    })
  const success = vi.spyOn(toast, 'success')
  mountManualConcurrency({ ids: [], row })
  const dialog = await screen.findByRole('dialog', {
    name: /Multi-Key Management/,
  })
  await within(dialog).findByText('Before refresh')
  await userEvent
    .setup()
    .click(within(dialog).getByRole('button', { name: 'Refresh' }))
  await waitFor(() => expect(statusCalls).toBe(2))
  expect(success).not.toHaveBeenCalled()
  expect(within(dialog).getByRole('button', { name: 'Refresh' })).toBeDisabled()
  await act(async () => {
    finish()
    await gate
  })
  expect(await within(dialog).findByText('After refresh')).toBeVisible()
  await waitFor(() =>
    expect(success).toHaveBeenCalledWith('Concurrency refreshed')
  )
  const statusCallsMade = post.mock.calls.filter(
    ([, body]) => requestBody(body).action === 'get_key_status'
  )
  expect(
    statusCallsMade.map(([, body]) => {
      const request = requestBody(body)
      return {
        channel_id: request.channel_id,
        page: request.page,
        page_size: request.page_size,
      }
    })
  ).toEqual([
    { channel_id: 7, page: 1, page_size: 10 },
    { channel_id: 7, page: 1, page_size: 10 },
  ])
  expect(clients.at(-1)?.isFetching()).toBe(0)
})

it('manual refresh cancels the old channel Key status and waits for the newly selected channel', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  let statusCalls = 0
  let finish!: () => void
  const gate = new Promise<void>((resolve) => {
    finish = resolve
  })
  const post = vi
    .spyOn(api, 'post')
    .mockImplementation(async (url, body, config) => {
      if (url === '/api/channel/concurrency/refresh') {
        return {
          data: {
            success: true,
            data: { expired_owners: 1, retired_boot_owners: 0 },
          },
        }
      }
      const request = body as {
        action: string
        channel_id: number
        page: number
        page_size: number
      }
      expect(request.action).toBe('get_key_status')
      statusCalls++
      if (statusCalls === 2) await gate
      expect(config?.signal).toBeInstanceOf(AbortSignal)
      let name = 'Stale channel seven'
      if (request.channel_id === 8) name = 'Channel eight'
      else if (statusCalls === 1) name = 'Before refresh'
      return {
        data: {
          success: true,
          data: {
            keys: [
              {
                id: `${request.channel_id}01`,
                index: 0,
                rev: 1,
                status: 1,
                name,
              },
            ],
            total: 1,
            total_pages: 1,
            page: request.page,
            page_size: request.page_size,
            enabled_count: 1,
            manual_disabled_count: 0,
            auto_disabled_count: 0,
          },
        },
      }
    })
  const success = vi.spyOn(toast, 'success')
  const { rerender } = mountManualConcurrency({
    ids: [],
    row: refreshTestRow(7),
  })
  const dialog = await screen.findByRole('dialog', {
    name: /Multi-Key Management/,
  })
  await within(dialog).findByText('Before refresh')
  await userEvent
    .setup()
    .click(within(dialog).getByRole('button', { name: 'Refresh' }))
  await waitFor(() => expect(statusCalls).toBe(2))
  const statusRequests = post.mock.calls.filter(
    ([, body]) => requestBody(body).action === 'get_key_status'
  )
  const supersededSignal = statusRequests[1][2]?.signal
  expect(supersededSignal?.aborted).toBe(false)

  rerender({ ids: [], row: refreshTestRow(8) })
  await waitFor(() => expect(supersededSignal?.aborted).toBe(true))
  await act(async () => {
    finish()
    await gate
  })
  expect(await within(dialog).findByText('Channel eight')).toBeVisible()
  expect(
    within(dialog).queryByText('Stale channel seven')
  ).not.toBeInTheDocument()
  await waitFor(() =>
    expect(success).toHaveBeenCalledWith('Concurrency refreshed')
  )
  const finalStatusRequests = post.mock.calls.filter(
    ([, body]) => requestBody(body).action === 'get_key_status'
  )
  expect(
    finalStatusRequests.map(([, body]) => requestBody(body).channel_id)
  ).toEqual([7, 7, 8, 8])
})

it('multi-Key status refresh after session change uses the new session and ignores the old response', async () => {
  const user = { id: 1, username: 'root', role: ROLE.SUPER_ADMIN }
  const session = (sid: string) => ({
    sid,
    current: true,
    login_method: 'password',
    ip: '127.0.0.1',
    user_agent: 'test',
    created_at: 1,
    last_active_at: 1,
    expires_at: 100,
  })
  useAuthStore.getState().auth.setBundle({
    access_token: 'first-token',
    token_type: 'Bearer',
    access_expires_at: 100,
    user,
    session: session('session-a'),
  })
  let finishOld!: (response: { data: MultiKeyStatusResponse }) => void
  const oldResponse = new Promise<{ data: MultiKeyStatusResponse }>(
    (resolve) => {
      finishOld = resolve
    }
  )
  let statusCalls = 0
  const post = vi
    .spyOn(api, 'post')
    .mockImplementation(async (_url, body, config) => {
      expect((body as { action: string }).action).toBe('get_key_status')
      statusCalls++
      if (statusCalls === 1) return oldResponse
      expect(config?.signal?.aborted).toBe(false)
      return {
        data: {
          success: true,
          data: {
            keys: [
              { id: '701', index: 0, rev: 1, status: 1, name: 'Session B key' },
            ],
            total: 1,
            total_pages: 1,
            page: 1,
            page_size: 10,
            enabled_count: 1,
            manual_disabled_count: 0,
            auto_disabled_count: 0,
          },
        },
      }
    })
  const { client } = mountManualConcurrency({ ids: [], row: refreshTestRow() })
  const dialog = await screen.findByRole('dialog', {
    name: /Multi-Key Management/,
  })
  await waitFor(() => expect(statusCalls).toBe(1))
  const oldSignal = post.mock.calls[0][2]?.signal
  act(() =>
    useAuthStore.getState().auth.setBundle({
      access_token: 'second-token',
      token_type: 'Bearer',
      access_expires_at: 100,
      user,
      session: session('session-b'),
    })
  )
  await waitFor(() => expect(statusCalls).toBe(2))
  expect(oldSignal?.aborted).toBe(true)
  expect(await within(dialog).findByText('Session B key')).toBeVisible()
  await act(async () => {
    finishOld({
      data: {
        success: true,
        data: {
          keys: [
            {
              id: '701',
              index: 0,
              rev: 1,
              status: 1,
              name: 'Stale session A key',
            },
          ],
          total: 1,
          total_pages: 1,
          page: 1,
          page_size: 10,
          enabled_count: 1,
          manual_disabled_count: 0,
          auto_disabled_count: 0,
        },
      },
    })
    await oldResponse
  })
  expect(
    within(dialog).queryByText('Stale session A key')
  ).not.toBeInTheDocument()
  expect(within(dialog).getByText('Session B key')).toBeVisible()
  expect(within(dialog).queryByText('Loading...')).not.toBeInTheDocument()
  expect(client.isFetching()).toBe(0)
})

it('revoking channel operation permission keeps the read-only Key list and disables writes', async () => {
  const user = {
    id: 2,
    username: 'operator',
    role: ROLE.ADMIN,
    permissions: { admin_permissions: { channel: { operate: true } } },
  }
  const session = {
    sid: 'operator-session',
    current: true,
    login_method: 'password',
    ip: '127.0.0.1',
    user_agent: 'test',
    created_at: 1,
    last_active_at: 1,
    expires_at: 100,
  }
  useAuthStore.getState().auth.setBundle({
    access_token: 'operator-token',
    token_type: 'Bearer',
    access_expires_at: 100,
    user,
    session,
  })
  let finish!: (response: { data: MultiKeyStatusResponse }) => void
  const pending = new Promise<{ data: MultiKeyStatusResponse }>((resolve) => {
    finish = resolve
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async () => pending)
  const { client } = mountManualConcurrency({ ids: [], row: refreshTestRow() })
  const dialog = await screen.findByRole('dialog', {
    name: /Multi-Key Management/,
  })
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  const signal = post.mock.calls[0][2]?.signal
  act(() =>
    useAuthStore.getState().auth.setBundle({
      access_token: 'revoked-token',
      token_type: 'Bearer',
      access_expires_at: 100,
      user: {
        ...user,
        permissions: { admin_permissions: { channel: { operate: false } } },
      },
      session,
    })
  )
  // The audited Key status read is a read-only endpoint: a reader without the
  // operate permission keeps the list and the single toolbar refresh control,
  // which falls back to reloading the Key list without posting a concurrency
  // reconciliation. The in-flight list read is not aborted and every mutation
  // control stays disabled.
  expect(signal?.aborted).not.toBe(true)
  const dialogScope = within(dialog)
  const refresh = dialogScope.getByRole('button', { name: 'Refresh' })
  await act(async () => {
    finish({
      data: {
        success: true,
        data: {
          keys: [{ id: '701', index: 0, rev: 1, status: 1 }],
          total: 1,
          total_pages: 1,
          page: 1,
          page_size: 10,
          enabled_count: 1,
          manual_disabled_count: 0,
          auto_disabled_count: 0,
        },
      },
    })
    await pending
  })
  expect(client.isFetching()).toBe(0)
  expect(within(dialog).getByText('701')).toBeVisible()

  const callsBefore = post.mock.calls.length
  expect(refresh).toBeEnabled()
  await userEvent.setup().click(refresh)
  await waitFor(() => expect(post).toHaveBeenCalledTimes(callsBefore + 1))
  const [url, body] = post.mock.calls.at(-1) ?? []
  expect(url).toBe('/api/channel/multi_key/manage')
  expect(requestBody(body).action).toBe('get_key_status')
  expect(
    post.mock.calls.some(
      ([calledUrl]) => calledUrl === '/api/channel/concurrency/refresh'
    )
  ).toBe(false)
  await waitFor(() => expect(client.isFetching()).toBe(0))
})

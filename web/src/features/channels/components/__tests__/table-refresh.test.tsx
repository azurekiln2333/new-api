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
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api'

import type { Channel } from '../../types'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { ChannelsTable } from '../channels-table'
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
})

afterEach(() => {
  cleanup()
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

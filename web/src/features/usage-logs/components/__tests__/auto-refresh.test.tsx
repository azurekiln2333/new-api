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
import {
  focusManager,
  QueryClientProvider,
  type QueryClient,
} from '@tanstack/react-query'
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
import { useState } from 'react'
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { createAppQueryClient } from '@/lib/query-client'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { UsageLogs } from '../..'
import { usageLogSchema } from '../../data/schema'
import { LOG_AUTO_REFRESH_STORAGE_KEY } from '../../lib/auto-refresh'
import { MOBILE_LOG_VIEW_STORAGE_KEY } from '../../lib/mobile-log-view'
import { RequestContentDialog } from '../dialogs/request-content-dialog'
import { UsageLogsProvider } from '../usage-logs-provider'
import { UsageLogsTable } from '../usage-logs-table'

const pointerCapture = Object.getOwnPropertyDescriptor(
  HTMLElement.prototype,
  'setPointerCapture'
)

const clients: QueryClient[] = []
const MINUTE = 60_000

function record(id: number) {
  return usageLogSchema.parse({
    id,
    user_id: 1,
    created_at: 1_788_840_000,
    type: 2,
    content: '',
    request_id: `refresh-request-${id}`,
    model_name: 'gpt-4o-mini',
    other: '{}',
  })
}

function LogsFixtureContent(props: {
  fullPage?: boolean
  sessionDialog?: boolean
}) {
  const [sessionOpen, setSessionOpen] = useState(props.sessionDialog ?? false)
  if (props.fullPage) return <UsageLogs />
  return (
    <>
      <UsageLogsTable logCategory='common' />
      {sessionOpen && (
        <RequestContentDialog
          sessionId='pause-session'
          open
          onOpenChange={setSessionOpen}
        />
      )}
    </>
  )
}

async function fixture(
  options: {
    view?: 'desktop' | 'compact' | 'card'
    reducedMotion?: boolean
    role?: number
    initialEntry?: string
    fullPage?: boolean
    sessionDialog?: boolean
  } = {}
) {
  const view = options.view ?? 'desktop'
  const nativeMatchMedia = window.matchMedia.bind(window)
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => {
    if (query === '(max-width: 640px)') {
      return { ...nativeMatchMedia(query), matches: view !== 'desktop' }
    }
    if (query.includes('prefers-reduced-motion')) {
      return {
        ...nativeMatchMedia(query),
        matches: Boolean(options.reducedMotion),
      }
    }
    return nativeMatchMedia(query)
  })
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'tester',
    role: options.role ?? ROLE.ADMIN,
  })
  if (options.sessionDialog) {
    window.localStorage.setItem(LOG_AUTO_REFRESH_STORAGE_KEY, '1m')
  }
  window.localStorage.setItem(
    MOBILE_LOG_VIEW_STORAGE_KEY,
    view === 'card' ? 'card' : 'compact'
  )
  const source = {
    records: [record(3), record(2)],
    fail: false,
    hold: null as Promise<void> | null,
  }
  const requests: string[] = []
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data: unknown = { quota: 0, rpm: 0, tpm: 0 }
    if (url.startsWith('/api/log?') || url.startsWith('/api/log/self?')) {
      requests.push(url)
      // Snapshot before awaiting: a later filter response must not rewrite an
      // older pending request's fixture data.
      const items = [...source.records]
      await source.hold
      if (source.fail) throw new Error('temporary log read failure')
      data = { items, total: 200 }
    } else if (url === '/api/log/session/pause-session') {
      data = {
        turns: [],
        context: { turns: [] },
        has_more: false,
        next_cursor: '',
      }
    } else if (url === '/api/subscription/self') {
      data = { subscriptions: [] }
    } else if (url === '/api/user/self/groups') {
      data = {}
    } else if (
      url === '/api/group/' ||
      url === '/api/subscription/admin/plans'
    ) {
      data = []
    } else if (url.startsWith('/api/channel/options')) {
      data = { items: [], has_more: false }
    }
    return { data: { success: true, data } }
  })
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const logs = createRoute({
    getParentRoute: () => auth,
    path: '/usage-logs/$section',
    component: () => (
      <LogsFixtureContent
        fullPage={options.fullPage}
        sessionDialog={options.sessionDialog}
      />
    ),
    validateSearch: (search: Record<string, unknown>) => ({
      ...search,
      type: search.type == null ? undefined : [String(search.type)],
    }),
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([logs])]),
    history: createMemoryHistory({
      initialEntries: [options.initialEntry ?? '/usage-logs/common'],
    }),
    defaultPendingMinMs: 0,
  })
  const client = createAppQueryClient()
  client.setDefaultOptions({
    queries: { retry: false, refetchOnWindowFocus: false },
  })
  clients.push(client)
  client.setQueryData(['status'], {}, { updatedAt: Date.now() + MINUTE })
  render(
    <QueryClientProvider client={client}>
      <UsageLogsProvider>
        <RouterProvider router={router} />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
  const rowRole = view === 'desktop' ? 'row' : 'group'
  let row: HTMLElement
  if (options.sessionDialog) {
    row = await screen.findByRole('dialog', { name: /^Session$/ })
  } else if (
    options.fullPage &&
    !options.initialEntry?.startsWith('/usage-logs/common')
  ) {
    row = await screen.findByRole('heading', {
      name: options.initialEntry?.includes('/drawing')
        ? 'Drawing Logs'
        : 'Task Logs',
    })
  } else {
    row = await screen.findByRole(rowRole, { name: 'Log Details #3' })
  }
  await waitFor(() => expect(client.isFetching()).toBe(0))
  return { row, rowRole, source, requests, get, router, client }
}

async function choose(label: 'Off' | '1 minute' | '5 minutes') {
  const user = userEvent.setup()
  await user.click(screen.getByRole('combobox', { name: /^Auto refresh$/ }))
  await user.click(screen.getByRole('option', { name: label }))
}

async function tick(ms = MINUTE) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms)
  })
}

beforeEach(() => {
  Object.defineProperty(HTMLElement.prototype, 'setPointerCapture', {
    configurable: true,
    value: () => undefined,
  })
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  localStorage.clear()
  focusManager.setFocused(true)
  // Keep query notifications and Base UI microtasks real; only the actual
  // repeating poll is advanced. Pure-hook tests cover marker/failure TTLs.
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
})
afterEach(() => {
  cleanup()
  if (pointerCapture) {
    Object.defineProperty(
      HTMLElement.prototype,
      'setPointerCapture',
      pointerCapture
    )
  } else Reflect.deleteProperty(HTMLElement.prototype, 'setPointerCapture')
  for (const client of clients.splice(0)) client.clear()
  useAuthStore.getState().auth.reset()
  focusManager.setFocused(undefined)
  localStorage.clear()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

it.each([
  ['drawing', 'Drawing Logs'],
  ['task', 'Task Logs'],
] as const)(
  'N1 keeps the %s page title and scope filter without a redundant log-category tab',
  async (section, title) => {
    await fixture({ initialEntry: `/usage-logs/${section}`, fullPage: true })
    expect(await screen.findByRole('heading', { name: title })).toBeVisible()
    expect(
      screen.queryByRole('tab', { name: 'Drawing Logs' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('tab', { name: 'Task Logs' })
    ).not.toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'All' })).toBeVisible()
    expect(screen.getByRole('tab', { name: 'Only Mine' })).toBeVisible()
  }
)

it.each(['desktop', 'compact', 'card'] as const)(
  'the real %s toolbar persists the interval and marks only new stable log ids',
  async (view) => {
    const { row, rowRole, source, requests } = await fixture({ view })
    expect(row).not.toHaveClass('usage-log-row-arrive')
    expect(screen.getByRole('button', { name: /^Search$/ })).toBeVisible()
    expect(screen.getByRole('button', { name: /^Export$/ })).toBeVisible()
    await tick(5 * MINUTE)
    expect(requests).toHaveLength(1)
    await choose('1 minute')
    expect(localStorage.getItem(LOG_AUTO_REFRESH_STORAGE_KEY)).toBe('1m')
    source.records.unshift(record(9))
    await tick()
    const fresh = await screen.findByRole(rowRole, { name: 'Log Details #9' })
    await waitFor(() => expect(fresh).toHaveClass('usage-log-row-arrive'))
    expect(screen.getByRole(rowRole, { name: 'Log Details #3' })).toBe(row)
    expect(row).not.toHaveClass('usage-log-row-arrive')
    await choose('Off')
    const count = requests.length
    await tick(5 * MINUTE)
    expect(requests).toHaveLength(count)
    // The existing manual path still works with the interval disabled.
    source.records.unshift(record(10))
    fireEvent.click(screen.getByRole('button', { name: /^Refresh$/ }))
    expect(
      await screen.findByRole(rowRole, { name: 'Log Details #10' })
    ).not.toHaveClass('usage-log-row-arrive')
  }
)

it('waits five minutes and preserves the complete applied admin filter and page size', async () => {
  const initialEntry =
    '/usage-logs/common?user_scope=others&pageSize=20&model=gpt-4o-mini&group=default&token=fixture-token&username=alice&channel=7&requestId=req-filter&upstreamRequestId=upstream-filter&type=2&match=exact&startTime=1788825600000&endTime=1788912000000'
  const { requests } = await fixture({ initialEntry })
  await choose('5 minutes')
  await tick(5 * MINUTE - 1)
  expect(requests).toHaveLength(1)
  await tick(1)
  await waitFor(() => expect(requests).toHaveLength(2))
  expect(requests[1]).toBe(requests[0])
  expect(
    Object.fromEntries(new URL(requests[1], 'http://localhost').searchParams)
  ).toMatchObject({
    p: '1',
    page_size: '20',
    user_scope: 'others',
    model_name: 'gpt-4o-mini',
    group: 'default',
    token_name: 'fixture-token',
    username: 'alice',
    channel: '7',
    request_id: 'req-filter',
    upstream_request_id: 'upstream-filter',
    type: '2',
    match_mode: 'exact',
  })
})

it.each(['export', 'mobile inspection', 'trend', 'mobile filter'] as const)(
  'pauses refresh while the existing %s dialog is open and resumes after close',
  async (kind) => {
    const mobile = kind === 'mobile inspection' || kind === 'mobile filter'
    const { row, requests } = await fixture({
      view: mobile ? 'card' : 'desktop',
    })
    await choose('1 minute')
    if (kind === 'export') {
      fireEvent.click(screen.getByRole('button', { name: /^Export$/ }))
    } else if (kind === 'trend') {
      fireEvent.click(screen.getByRole('button', { name: /^RPM / }))
    } else if (kind === 'mobile filter') {
      fireEvent.click(screen.getByRole('button', { name: /^Filter$/ }))
    } else {
      fireEvent.click(within(row).getByRole('button', { name: /^Time:/ }))
    }
    let title = 'Export logs'
    if (kind === 'mobile inspection') title = 'Time'
    if (kind === 'trend') title = 'RPM / TPM · Trend'
    if (kind === 'mobile filter') title = 'Filter'
    const dialog = await screen.findByRole('dialog', { name: title })
    await tick(2 * MINUTE)
    expect(requests).toHaveLength(1)
    if (kind === 'mobile inspection') {
      expect(
        within(dialog).getByRole('button', { name: 'Copy to clipboard' })
      ).toBeVisible()
    } else if (kind === 'export') {
      expect(
        within(dialog).getByRole('button', { name: 'Export' })
      ).toBeVisible()
    }
    await userEvent.setup().keyboard('{Escape}')
    await waitFor(() => expect(dialog).not.toBeInTheDocument())
    await tick()
    await waitFor(() => expect(requests).toHaveLength(2))
  }
)

it('pauses refresh for the shared session dialog even when no log detail is open', async () => {
  const { requests } = await fixture({
    sessionDialog: true,
    role: ROLE.SUPER_ADMIN,
  })
  const dialog = await screen.findByRole('dialog', { name: /^Session$/ })
  await tick(2 * MINUTE)
  expect(requests).toHaveLength(1)
  fireEvent.click(within(dialog).getByRole('button', { name: /^Close$/ }))
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
  await tick()
  await waitFor(() => expect(requests).toHaveLength(2))
})

it('pauses for a hidden page and an open detail dialog while retaining manual actions', async () => {
  const { row, requests, client } = await fixture()
  await choose('1 minute')
  act(() => focusManager.setFocused(false))
  await tick(2 * MINUTE)
  expect(requests).toHaveLength(1)
  act(() => focusManager.setFocused(true))
  fireEvent.click(row)
  const dialog = await screen.findByRole('dialog', { name: /^Log Details/ })
  await tick()
  expect(requests).toHaveLength(1)
  fireEvent.click(within(dialog).getByRole('button', { name: /^Close$/ }))
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
  await tick()
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(requests).toHaveLength(2)
})

it('pauses the interval for the existing details-cell entry until it closes', async () => {
  const { row, requests } = await fixture()
  await choose('1 minute')
  fireEvent.click(within(row).getByTitle('Click to view full details'))
  const dialog = await screen.findByRole('dialog', { name: /^Log Details/ })
  await tick(2 * MINUTE)
  expect(requests).toHaveLength(1)
  fireEvent.click(within(dialog).getByRole('button', { name: /^Close$/ }))
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
  await tick()
  await waitFor(() => expect(requests).toHaveLength(2))
})

it('skips an existing request, keeps rows on failure without a global toast, and recovers on the next tick', async () => {
  const { requests, source, client } = await fixture()
  const errorToast = vi.spyOn(toast, 'error')
  await choose('1 minute')
  let release: (() => void) | undefined
  source.hold = new Promise<void>((resolve) => {
    release = resolve
  })
  fireEvent.click(screen.getByRole('button', { name: /^Refresh$/ }))
  await waitFor(() => expect(requests).toHaveLength(2))
  expect(screen.getByRole('button', { name: /^Refresh$/ })).toBeDisabled()
  await tick(2 * MINUTE)
  expect(requests).toHaveLength(2)
  await act(async () => {
    release?.()
  })
  source.hold = null
  await waitFor(() => expect(client.isFetching()).toBe(0))
  source.fail = true
  await tick()
  const failure = await screen.findByText('Failed to load logs', {
    selector: '[role="status"]',
  })
  expect(failure).toBeVisible()
  expect(errorToast).not.toHaveBeenCalled()
  expect(screen.getByRole('row', { name: 'Log Details #3' })).toBeVisible()
  source.fail = false
  source.records.unshift(record(9))
  await tick()
  expect(
    await screen.findByRole('row', { name: 'Log Details #9' })
  ).toBeVisible()
  await waitFor(() =>
    expect(screen.getByRole('row', { name: 'Log Details #9' })).toHaveClass(
      'usage-log-row-arrive'
    )
  )
})

it('does not animate initial or placeholder rows after changing filter and page size', async () => {
  const { router, source, client, requests } = await fixture()
  await choose('1 minute')
  let release: (() => void) | undefined
  source.hold = new Promise<void>((resolve) => {
    release = resolve
  })
  await tick()
  source.records = [record(20)]
  await act(async () => {
    void router.navigate({
      to: '/usage-logs/$section',
      params: { section: 'common' },
      search: { model: 'different', pageSize: 20 },
    })
  })
  await waitFor(() => expect(requests).toHaveLength(3))
  expect(screen.getByRole('row', { name: 'Log Details #3' })).not.toHaveClass(
    'usage-log-row-arrive'
  )
  await tick()
  expect(requests).toHaveLength(3)
  await act(async () => {
    release?.()
  })
  source.hold = null
  const fresh = await screen.findByRole('row', { name: 'Log Details #20' })
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(fresh).not.toHaveClass('usage-log-row-arrive')
  await tick()
  expect(fresh).not.toHaveClass('usage-log-row-arrive')
})

it.each(['desktop', 'compact'] as const)(
  'reduced motion refreshes the %s data without applying a row animation',
  async (view) => {
    const { source, rowRole } = await fixture({ view, reducedMotion: true })
    await choose('1 minute')
    source.records.unshift(record(9))
    await tick()
    expect(
      await screen.findByRole(rowRole, { name: 'Log Details #9' })
    ).not.toHaveClass('usage-log-row-arrive')
  }
)

it('keeps ordinary-user refresh on the self endpoint despite forged admin filters', async () => {
  const { requests } = await fixture({
    role: ROLE.USER,
    initialEntry:
      '/usage-logs/common?user_scope=others&username=alice&channel=7',
  })
  await choose('1 minute')
  await tick()
  await waitFor(() => expect(requests).toHaveLength(2))
  for (const url of requests) {
    expect(url).toMatch(/^\/api\/log\/self\?/)
    const params = new URL(url, 'http://localhost').searchParams
    for (const key of ['user_scope', 'username', 'channel']) {
      expect(params.has(key)).toBe(false)
    }
  }
})

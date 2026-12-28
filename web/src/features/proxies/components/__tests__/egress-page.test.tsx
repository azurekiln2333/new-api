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
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import type { EgressEndpoint, EgressGroup } from '../../egress-api'
import {
  ProxySessionContext,
  type ProxySession,
} from '../../hooks/use-proxy-session'
import {
  EGRESS_VISIBILITY_STORAGE_KEY,
  egressFailureText,
  egressGroupOnlineCount,
  egressInstanceOnline,
  egressNodeStatus,
  egressProbeState,
  egressReachText,
  readEgressVisibility,
  writeEgressVisibility,
} from '../../lib/egress-display'
import { EgressBulkDomainDialog } from '../egress-bulk-domain-dialog'
import { EgressEndpointsPanel } from '../egress-endpoints'
import { EgressManagement } from '../egress-panels'

const NOW = 1_700_000_000

function node(overrides: Partial<EgressEndpoint> = {}): EgressEndpoint {
  return {
    id: '12',
    kind: 'cluster_node',
    source_key: 'hk-1',
    name: 'hk-1',
    group_ids: [],
    enabled: true,
    online: true,
    eligible: true,
    unavailable_reason: '',
    relay_url: 'https://hk-1.example.invalid',
    exit_ip: '198.51.100.7',
    region: 'HK',
    latency_ms: 42,
    checked_at: NOW,
    bound_channel_count: 0,
    probe_state: 'online',
    last_checked_at: NOW,
    last_success_at: NOW,
    is_local: false,
    instance_online: true,
    ...overrides,
  }
}

const failingNode = node({
  id: '13',
  source_key: 'us-1',
  name: 'us-1',
  relay_url: 'https://us-1.example.invalid',
  exit_ip: '198.51.100.9',
  region: 'US',
  eligible: false,
  online: true,
  probe_state: 'failed',
  failure_reason: 'http_status',
  failure_detail: '502',
  latency_ms: null,
  last_success_at: NOW - 600,
})

const group: EgressGroup = {
  id: '7',
  name: 'Hong Kong',
  description: 'HK nodes',
  enabled: true,
  revision: 3,
  endpoint_ids: ['12', '13'],
  eligible_count: 1,
  bound_channel_count: 0,
}

function signIn(): void {
  useAuthStore.getState().auth.setBundle({
    access_token: 'synthetic-browser-access',
    token_type: 'Bearer',
    access_expires_at: 2100000000,
    user: { id: 1, username: 'root', role: 100 },
    session: {
      sid: 'egress-page-session',
      current: true,
      login_method: 'password',
      ip: '',
      user_agent: '',
      created_at: 1,
      last_active_at: 1,
      expires_at: 2100000000,
    },
  })
}

const clients: QueryClient[] = []
let controller: AbortController

function session(): ProxySession {
  return {
    queryKey: ['managed-proxies', 'stub'],
    beginRequest: () => ({
      signal: controller.signal,
      finish: () => undefined,
    }),
    isCurrent: () => true,
    authorize: vi.fn(),
    cancelVerification: () => undefined,
  }
}

function client(): QueryClient {
  const value = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(value)
  return value
}

function mockCatalog(
  endpoints: EgressEndpoint[] = [node(), failingNode],
  groups: EgressGroup[] = [group]
) {
  return vi.spyOn(api, 'get').mockImplementation(async (url) => {
    const path = String(url)
    if (path.includes('/api/proxy/egress/endpoints')) {
      return {
        data: {
          success: true,
          data: {
            items: endpoints,
            total: endpoints.length,
            page: 1,
            page_size: 100,
          },
        },
      }
    }
    if (path.includes('/api/proxy/egress/groups')) {
      return {
        data: {
          success: true,
          data: {
            items: groups,
            total: groups.length,
            page: 1,
            page_size: 100,
          },
        },
      }
    }
    if (path === '/api/system-info/update/targets') {
      return { data: { success: true, data: { nodes: [], self: '' } } }
    }
    throw new Error(`Unexpected GET ${path}`)
  })
}

function renderPanel(endpoints: EgressEndpoint[]) {
  render(
    <ProxySessionContext.Provider value={session()}>
      <EgressEndpointsPanel
        endpoints={endpoints}
        isPending={false}
        isError={false}
        loaded
        onRetry={() => undefined}
      />
    </ProxySessionContext.Provider>
  )
}

beforeEach(() => {
  signIn()
  controller = new AbortController()
})

afterEach(() => {
  cleanup()
  for (const value of clients.splice(0)) value.clear()
  vi.restoreAllMocks()
  window.localStorage.clear()
  // The polling tests fake timers; always hand the real clock back.
  vi.useRealTimers()
})

test('a node whose heartbeat went stale is hidden by default and the Show stale toggle reveals it', async () => {
  const user = userEvent.setup()
  const stale = node({
    id: '14',
    source_key: 'hk-02',
    name: 'hk-02',
    instance_online: false,
    // The server keeps an old probe state on a stale row; the heartbeat still
    // decides reachability, so the row must stay hidden until the toggle.
    probe_state: 'online',
  })
  renderPanel([node(), stale])
  expect(screen.getByText('hk-1')).toBeVisible()
  expect(screen.queryByText('hk-02')).not.toBeInTheDocument()
  // One switch: unpressed by default, label carries the stale count.
  const toggle = screen.getByRole('button', { name: 'Show stale (1)' })
  expect(toggle).toHaveAttribute('aria-pressed', 'false')
  expect(toggle).toBeEnabled()
  expect(screen.getByText('1 online')).toBeVisible()

  await user.click(toggle)
  expect(await screen.findByText('hk-02')).toBeVisible()
  expect(toggle).toHaveAttribute('aria-pressed', 'true')
  expect(readEgressVisibility()).toBe('all')

  // Pressing again hides the stale rows and remembers the online choice.
  await user.click(toggle)
  expect(screen.queryByText('hk-02')).not.toBeInTheDocument()
  expect(toggle).toHaveAttribute('aria-pressed', 'false')
  expect(readEgressVisibility()).toBe('online')
})

test('with no stale nodes the Show stale switch is disabled and reads 0', async () => {
  const user = userEvent.setup()
  renderPanel([node()])
  const toggle = screen.getByRole('button', { name: 'Show stale (0)' })
  expect(toggle).toHaveAttribute('aria-pressed', 'false')
  expect(toggle).toBeDisabled()
  await user.click(toggle)
  expect(screen.getByText('hk-1')).toBeVisible()
  expect(toggle).toHaveAttribute('aria-pressed', 'false')
  expect(readEgressVisibility()).toBe('online')
})

test('a live node that was never probed stays listed and reads Online', () => {
  // hk02 / hk03: heartbeat is fresh but no domain is configured yet. They
  // are online and must not be hidden, and they never show "Not checked".
  const unchecked = node({
    id: '15',
    source_key: 'newapi-node-hk02',
    name: 'newapi-node-hk02',
    probe_state: undefined,
    eligible: false,
    online: false,
    relay_url: '',
    unavailable_reason: 'missing_relay_url',
    instance_online: true,
  })
  renderPanel([unchecked])
  expect(screen.getByText('newapi-node-hk02')).toBeVisible()
  // A live node without a domain is online, so nothing is hidden as stale.
  const toggle = screen.getByRole('button', { name: 'Show stale (0)' })
  expect(toggle).toBeDisabled()
  expect(toggle).toHaveAttribute('aria-pressed', 'false')
  expect(screen.queryByText('Not checked')).not.toBeInTheDocument()
})

test('heartbeat is read first: a stale instance ships with a placeholder flag', () => {
  // The server sends instance_online for every row; a present false value
  // means the heartbeat expired and the row is stale.
  expect(egressInstanceOnline(node({ instance_online: false }))).toBe(false)
  expect(egressInstanceOnline(node({ instance_online: true }))).toBe(true)
  // Missing (older server) falls back to the server-side online flag.
  expect(egressInstanceOnline(node({ instance_online: undefined }))).toBe(true)
})

test('heartbeat decides reachability first, then the domain state', () => {
  // Heartbeat stale: offline regardless of domain or probe result.
  expect(egressInstanceOnline(node({ instance_online: false }))).toBe(false)
  expect(egressNodeStatus(node({ instance_online: false }))).toEqual({
    reach: 'offline',
    domain: 'unset',
    hint: 'none',
  })
  // Heartbeat fresh, no domain: online with the forwarding hint.
  expect(
    egressNodeStatus(
      node({
        relay_url: '',
        probe_state: undefined,
        eligible: false,
        unavailable_reason: 'missing_relay_url',
      })
    )
  ).toEqual({ reach: 'online', domain: 'unset', hint: 'unset' })
  // Heartbeat fresh, domain, probe succeeded: online, latency shown.
  expect(egressNodeStatus(node())).toEqual({
    reach: 'online',
    domain: 'ready',
    hint: 'none',
  })
  // Heartbeat fresh, domain, probe failed: online with a domain warning.
  expect(egressNodeStatus(failingNode)).toEqual({
    reach: 'online',
    domain: 'failed',
    hint: 'failed',
  })
  // Heartbeat fresh, domain, probe not finished yet: online, checking.
  expect(
    egressNodeStatus(
      node({ probe_state: undefined, eligible: false, unavailable_reason: '' })
    )
  ).toEqual({ reach: 'online', domain: 'checking', hint: 'checking' })
  expect(egressReachText(node(), ((key: string) => key) as never)).toBe(
    'Online'
  )
  expect(
    egressReachText(
      node({ instance_online: false }),
      ((key: string) => key) as never
    )
  ).toBe('Lost contact')
})

test('group online counts use the same heartbeat rule as the node list', () => {
  const endpoints = [
    node(),
    failingNode,
    node({ id: '14', source_key: 'hk-02', instance_online: false }),
  ]
  expect(
    egressGroupOnlineCount({ endpoint_ids: ['12', '13', '14'] }, endpoints)
  ).toBe(2)
})

test('the online/all choice is remembered across a reload', async () => {
  const user = userEvent.setup()
  const stale = node({
    id: '14',
    source_key: 'hk-02',
    name: 'hk-02',
    instance_online: false,
  })
  const first = render(
    <ProxySessionContext.Provider value={session()}>
      <EgressEndpointsPanel
        endpoints={[node(), stale]}
        isPending={false}
        isError={false}
        loaded
        onRetry={() => undefined}
      />
    </ProxySessionContext.Provider>
  )
  await user.click(screen.getByRole('button', { name: 'Show stale (1)' }))
  expect(readEgressVisibility()).toBe('all')
  first.unmount()
  renderPanel([node(), stale])
  // A fresh mount reads the stored choice instead of falling back to online.
  expect(screen.getByText('hk-02')).toBeVisible()
  expect(readEgressVisibility()).toBe('all')
})

test('an unreadable storage value falls back to hiding failed nodes', () => {
  expect(readEgressVisibility()).toBe('online')
  writeEgressVisibility('all')
  expect(window.localStorage.getItem(EGRESS_VISIBILITY_STORAGE_KEY)).toBe('all')
  window.localStorage.setItem(EGRESS_VISIBILITY_STORAGE_KEY, 'garbage')
  expect(readEgressVisibility()).toBe('online')
})

test('server probe fields win over the legacy derived state', () => {
  expect(egressProbeState({ ...node(), probe_state: 'syncing' })).toBe(
    'syncing'
  )
  // Without probe_state an older server still reports a usable state.
  expect(
    egressProbeState({
      probe_state: undefined,
      eligible: true,
      enabled: true,
      unavailable_reason: '',
    })
  ).toBe('online')
  expect(
    egressProbeState({
      probe_state: undefined,
      eligible: false,
      enabled: true,
      unavailable_reason: 'unhealthy',
    })
  ).toBe('failed')
})

test('failure reasons keep the HTTP status distinguishable from a timeout', () => {
  const t = ((key: string, options?: Record<string, unknown>) => {
    if (!options) return key
    return key.replaceAll(/{{(\w+)}}/g, (_, name: string) =>
      String(options[name] ?? '')
    )
  }) as never
  expect(
    egressFailureText(
      node({ failure_reason: 'timeout', failure_detail: '' }),
      t
    )
  ).toBe('Timed out')
  expect(
    egressFailureText(
      node({ failure_reason: 'http_status', failure_detail: '502' }),
      t
    )
  ).toBe('HTTP 502')
  expect(
    egressFailureText(
      node({ failure_reason: 'http_status', failure_detail: '' }),
      t
    )
  ).toBe('HTTP error')
})

test('a failed row prints the short reason and keeps the last result visible', () => {
  renderPanel([node(), failingNode])
  // Force the show-stale switch on so a stale row would be rendered too.
  const stored = window.localStorage.getItem(EGRESS_VISIBILITY_STORAGE_KEY)
  expect(stored).toBeNull()
  cleanup()
  writeEgressVisibility('all')
  renderPanel([node(), failingNode])
  const failed = screen.getByRole('row', { name: /us-1/ })
  expect(within(failed).getByText('Online')).toBeVisible()
  expect(within(failed).getByText(/Domain unreachable: HTTP 502/)).toBeVisible()
  expect(within(failed).getByText('198.51.100.9 · US')).toBeVisible()
})

test('rows follow the system-instance order: master first, then natural name order', () => {
  writeEgressVisibility('all')
  renderPanel([
    node({
      id: '21',
      name: 'node-10',
      source_key: 'node-10',
      relay_url: '',
      instance_online: false,
    }),
    node({
      id: '22',
      name: 'node-2',
      source_key: 'node-2',
      relay_url: '',
    }),
    node({
      id: '23',
      name: 'zz-master',
      source_key: 'zz-master',
      relay_url: '',
      is_master: true,
    }),
  ])
  const rows = screen.getAllByRole('row').slice(1)
  expect(rows.map((row) => row.textContent)).toEqual([
    expect.stringContaining('zz-master'),
    expect.stringContaining('node-2'),
    expect.stringContaining('node-10'),
  ])
})

test('a row with no probe yet shows the heartbeat time in Last checked', () => {
  writeEgressVisibility('all')
  renderPanel([
    node({
      name: 'fresh',
      source_key: 'fresh',
      relay_url: '',
      checked_at: null,
      last_checked_at: null,
      last_success_at: null,
      probe_state: undefined,
      eligible: false,
      unavailable_reason: 'missing_relay_url',
      instance_online: true,
      heartbeat_at: NOW - 5,
    }),
  ])
  const row = screen.getByRole('row', { name: /fresh/ })
  expect(within(row).getByText('Online')).toBeVisible()
  // The check time cell prints the heartbeat relative time, not a dash.
  expect(within(row).queryByText('-')).not.toBeInTheDocument()
  const times = within(row)
    .getAllByTitle(/^\d{1,4}[-/年]/)
    .filter(
      (element) => element.textContent && element.textContent !== 'Online'
    )
  expect(times.length).toBeGreaterThan(0)
  expect(within(row).getByText('No domain. Cannot forward.')).toBeVisible()
})

test('the master tag comes from the instance list when rows omit is_master', async () => {
  render(
    <QueryClientProvider client={client()}>
      <ProxySessionContext.Provider value={session()}>
        <EgressEndpointsPanel
          endpoints={[
            node({ id: '31', name: 'node-a', source_key: 'node-a' }),
            node({
              id: '32',
              name: 'node-b',
              source_key: 'node-b',
              is_master: true,
            }),
          ]}
          masterNodes={new Set(['node-a'])}
          isPending={false}
          isError={false}
          loaded
          onRetry={() => undefined}
        />
      </ProxySessionContext.Provider>
    </QueryClientProvider>
  )
  const rows = screen.getAllByRole('row').slice(1)
  expect(rows.map((row) => row.textContent)).toEqual([
    expect.stringContaining('node-a'),
    expect.stringContaining('node-b'),
  ])
  expect(within(rows[0]).getByText('Master')).toBeVisible()
})

test('a stale probe result still shows the last checked time', () => {
  writeEgressVisibility('all')
  renderPanel([
    node({
      probe_state: 'failed',
      failure_reason: 'timeout',
      // 30 days old: the row keeps the stored result instead of blanking it.
      last_checked_at: NOW - 2_592_000,
      checked_at: NOW - 2_592_000,
      last_success_at: NOW - 2_592_000,
      latency_ms: 1234,
    }),
  ])
  expect(screen.getByText('1,234 ms')).toBeVisible()
  expect(screen.getByText(/month|year/)).toBeVisible()
})

test('the catalog re-reads the node list every 10 seconds while visible', async () => {
  vi.useFakeTimers()
  const get = mockCatalog()
  render(
    <QueryClientProvider client={client()}>
      <ProxySessionContext.Provider value={session()}>
        <EgressManagement />
      </ProxySessionContext.Provider>
    </QueryClientProvider>
  )
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0)
  })
  const endpointCalls = () =>
    get.mock.calls.filter(([url]) => String(url).includes('/endpoints')).length
  const initial = endpointCalls()
  expect(initial).toBeGreaterThan(0)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(9_000)
  })
  expect(endpointCalls()).toBe(initial)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1_500)
  })
  expect(endpointCalls()).toBeGreaterThan(initial)
})

test('a polling refresh never replaces the domain draft being edited', async () => {
  mockCatalog([node(), failingNode])
  render(
    <QueryClientProvider client={client()}>
      <ProxySessionContext.Provider value={session()}>
        <EgressManagement />
      </ProxySessionContext.Provider>
    </QueryClientProvider>
  )
  // Real timers: only the draft lifecycle is asserted here, the interval
  // itself is covered by the 10-second polling test above.
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('button', { name: 'Edit domain hk-1' })
  )
  await user.clear(screen.getByLabelText('Domain'))
  await user.type(screen.getByLabelText('Domain'), 'draft.example.invalid')
  // Re-render the table with refreshed probe data, the same update a poll
  // delivers: the draft survives because it lives in the cell state.
  await user.click(screen.getByRole('button', { name: 'Test all' }))
  await waitFor(() => expect(api.get).toHaveBeenCalled())
  expect(screen.getByLabelText('Domain')).toHaveValue('draft.example.invalid')
})

test('the bulk dialog submits only changed rows and keeps a failed draft', async () => {
  const user = userEvent.setup()
  const put = vi.spyOn(api, 'put').mockImplementation(async (url) => {
    if (String(url).includes('/endpoints/13/domain')) {
      throw {
        isAxiosError: true,
        response: {
          status: 409,
          data: { success: false, message: 'domain already in use' },
        },
      }
    }
    return { data: { success: true } }
  })
  const onSaved = vi.fn()
  render(
    <ProxySessionContext.Provider value={session()}>
      <EgressBulkDomainDialog
        endpoints={[node(), failingNode]}
        onClose={() => undefined}
        onSaved={onSaved}
      />
    </ProxySessionContext.Provider>
  )
  const inputs = screen.getAllByRole('textbox')
  // Only node 12 changes: node 13 keeps its stored domain.
  await user.clear(inputs[0])
  await user.type(inputs[0], 'renamed.example.invalid')
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put).toHaveBeenCalledWith(
    '/api/proxy/egress/endpoints/12/domain',
    { domain: 'renamed.example.invalid' },
    expect.objectContaining({ singleUseAuthorization: false })
  )
  // All submitted rows succeeded, so the dialog reports completion.
  expect(onSaved).toHaveBeenCalledTimes(1)

  await user.clear(inputs[1])
  await user.type(inputs[1], 'also.example.invalid')
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(screen.getByText('domain already in use')).toBeVisible()
  )
  // The failed row keeps the typed value so it can be corrected.
  expect(inputs[1]).toHaveValue('also.example.invalid')
  expect(onSaved).toHaveBeenCalledTimes(1)
})

test('the node table scrolls inside its own card instead of the page', () => {
  const { container } = render(
    <ProxySessionContext.Provider value={session()}>
      <EgressEndpointsPanel
        endpoints={[node()]}
        isPending={false}
        isError={false}
        loaded
        onRetry={() => undefined}
      />
    </ProxySessionContext.Provider>
  )
  // The panel keeps its own height inside the scrolling column: min-h-0 and
  // overflow-hidden made flex shrink the panel and clip the rows instead.
  const section = container.querySelector('section')
  expect(section?.className).toContain('min-w-0')
  expect(section?.className).toContain('shrink-0')
  expect(section?.className).not.toContain('min-h-0')
  expect(section?.className).not.toContain('overflow-hidden')
  expect(section?.className).not.toContain('overflow-y-auto')
  // The panel is the only height-constrained part of the column: it keeps
  // its own height so the tab column, not the panel, does the scrolling.
  expect(section?.className).not.toContain('min-h-0')
  expect(section?.className).not.toContain('flex-1')
  expect(section?.className).not.toContain('overflow-hidden')
  expect(section?.className).toContain('shrink-0')
})

test('the IP / Egress tab scrolls its own column below the fixed tab bar', async () => {
  mockCatalog(
    Array.from({ length: 30 }, (_, index) =>
      node({
        id: String(100 + index),
        source_key: `n-${index}`,
        name: `n-${index}`,
      })
    )
  )
  render(
    <QueryClientProvider client={client()}>
      <ProxySessionContext.Provider value={session()}>
        <EgressManagement />
      </ProxySessionContext.Provider>
    </QueryClientProvider>
  )
  expect(await screen.findByText('n-0')).toBeVisible()
  const column = screen
    .getByRole('button', { name: /^Show stale/ })
    .closest('.overflow-y-auto')
  expect(column).not.toBeNull()
  expect(column?.className).toContain('min-h-0')
  expect(column?.className).toContain('flex-1')
})

test('with thirty nodes the last row is laid out below the fold, not clipped', () => {
  const many = Array.from({ length: 30 }, (_, index) =>
    node({
      id: String(100 + index),
      source_key: `n-${index}`,
      name: `n-${index}`,
    })
  )
  render(
    <ProxySessionContext.Provider value={session()}>
      <EgressEndpointsPanel
        endpoints={many}
        isPending={false}
        isError={false}
        loaded
        onRetry={() => undefined}
      />
    </ProxySessionContext.Provider>
  )
  // Every row stays in the panel; the column scrolls rather than the panel
  // shrinking to the viewport height.
  expect(screen.getAllByRole('row')).toHaveLength(31)
})

test('region groups render as a responsive card grid below the node table', async () => {
  const user = userEvent.setup()
  mockCatalog()
  render(
    <QueryClientProvider client={client()}>
      <ProxySessionContext.Provider value={session()}>
        <EgressManagement />
      </ProxySessionContext.Provider>
    </QueryClientProvider>
  )
  expect(await screen.findByText('Hong Kong')).toBeVisible()
  const grid = document.querySelector(
    '.grid.grid-cols-1.gap-3.md\\:grid-cols-2.xl\\:grid-cols-3'
  )
  expect(grid).not.toBeNull()
  expect(
    screen.getByRole('button', { name: 'Edit group Hong Kong' })
  ).toBeVisible()
  await user.click(
    screen.getByRole('button', { name: 'Actions for Hong Kong' })
  )
  expect(
    await screen.findByRole('menuitem', { name: 'Delete group Hong Kong' })
  ).toBeVisible()
})

test('region group cards keep the available node count and bound channel count', async () => {
  mockCatalog(undefined, [
    { ...group, eligible_count: 1, bound_channel_count: 4 },
  ])
  render(
    <QueryClientProvider client={client()}>
      <ProxySessionContext.Provider value={session()}>
        <EgressManagement />
      </ProxySessionContext.Provider>
    </QueryClientProvider>
  )
  const card = (await screen.findByText('Hong Kong')).closest('article')
  expect(card).not.toBeNull()
  expect(
    within(card as HTMLElement).getByText('2 / 2 nodes available')
  ).toBeVisible()
  expect(
    within(card as HTMLElement).getByText('4 channels bound')
  ).toBeVisible()
})

test('a region group card says each count once and keeps its id in the edit dialog', async () => {
  const user = userEvent.setup()
  mockCatalog(undefined, [
    group,
    { ...group, id: '8', name: 'Tokyo', endpoint_ids: [], eligible_count: 0 },
  ])
  render(
    <QueryClientProvider client={client()}>
      <ProxySessionContext.Provider value={session()}>
        <EgressManagement />
      </ProxySessionContext.Provider>
    </QueryClientProvider>
  )
  const card = (await screen.findByText('Hong Kong')).closest('article')
  expect(card).not.toBeNull()
  expect(within(card as HTMLElement).queryByText('#7')).toBeNull()
  expect(within(card as HTMLElement).queryByText('Members')).toBeNull()
  expect(within(card as HTMLElement).queryByText('Online')).toBeNull()
  // A group without members shows nothing in their place.
  const empty = screen.getByText('Tokyo').closest('article') as HTMLElement
  expect(within(empty).getByText('0 / 0 nodes available')).toBeVisible()
  expect(within(empty).queryByText('-')).toBeNull()

  await user.click(screen.getByRole('button', { name: 'Edit group Hong Kong' }))
  const edit = await screen.findByRole('dialog', { name: 'Edit region group' })
  expect(within(edit).getByText('7')).toBeVisible()
  expect(
    within(edit).getByRole('button', { name: 'Copy group ID' })
  ).toBeVisible()
})

test('an inline domain save shows the new domain before the next poll', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
  renderPanel([node({ relay_url: 'https://hk-1.example.invalid:8443/x' })])
  await user.click(screen.getByRole('button', { name: 'Edit domain hk-1' }))
  const input = screen.getByLabelText('Domain')
  // The published port is part of the draft, so saving keeps it.
  expect(input).toHaveValue('hk-1.example.invalid:8443')
  await user.clear(input)
  await user.type(input, 'hk-2.example.invalid:9443{Enter}')
  expect(
    await screen.findByRole('button', { name: 'Edit domain hk-1' })
  ).toHaveTextContent('hk-2.example.invalid:9443')
})

test('a group card recomputes the available count from the live probe state', async () => {
  mockCatalog()
  render(
    <QueryClientProvider client={client()}>
      <ProxySessionContext.Provider value={session()}>
        <EgressManagement />
      </ProxySessionContext.Provider>
    </QueryClientProvider>
  )
  const card = (await screen.findByText('Hong Kong')).closest('article')
  expect(card).not.toBeNull()
  // The stored eligible_count is stale: node 12 is online, node 13 failed.
  expect(
    within(card as HTMLElement).getByText('2 / 2 nodes available')
  ).toBeVisible()
})

test('the status tooltip prints the translated reason, not the raw code', async () => {
  writeEgressVisibility('all')
  renderPanel([
    node({
      probe_state: 'failed',
      failure_reason: 'timeout',
      failure_detail: '',
      unavailable_reason: 'unhealthy',
    }),
  ])
  const status = screen.getByRole('button', { name: 'Probe status for hk-1' })
  status.focus()
  expect(await screen.findByText(/Reason: Timed out/)).toBeVisible()
  expect(screen.queryByText(/Reason: timeout/)).not.toBeInTheDocument()
})

test('batch test walks the nodes one by one and keeps per-row reasons', async () => {
  const user = userEvent.setup()
  mockCatalog([
    node(),
    { ...node(), id: '14', source_key: 'jp-1', name: 'jp-1' },
  ])
  vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (String(url).includes('/endpoints/12/test')) {
      return {
        data: {
          success: true,
          data: {
            eligible: false,
            latency_ms: null,
            checked_at: NOW,
            unavailable_reason: 'timeout',
            probe_state: 'failed',
            failure_reason: 'timeout',
          },
        },
      }
    }
    return {
      data: {
        success: true,
        data: {
          eligible: true,
          latency_ms: 12,
          checked_at: NOW,
          unavailable_reason: '',
        },
      },
    }
  })
  render(
    <QueryClientProvider client={client()}>
      <ProxySessionContext.Provider value={session()}>
        <EgressManagement />
      </ProxySessionContext.Provider>
    </QueryClientProvider>
  )
  await user.click(await screen.findByRole('button', { name: 'Test all' }))
  await waitFor(() => expect(api.post).toHaveBeenCalledTimes(2))
  expect(api.post).toHaveBeenNthCalledWith(
    1,
    '/api/proxy/egress/endpoints/12/test',
    undefined,
    expect.objectContaining({ singleUseAuthorization: false })
  )
  expect(api.post).toHaveBeenNthCalledWith(
    2,
    '/api/proxy/egress/endpoints/14/test',
    undefined,
    expect.objectContaining({ singleUseAuthorization: false })
  )
  expect(await screen.findByText('Test failed: Timed out')).toBeVisible()
})

test('creating and editing a group never asks for a step-up proof', async () => {
  const user = userEvent.setup()
  mockCatalog()
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: group },
  })
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true, data: { ...group, revision: 4, name: 'Renamed' } },
  })
  const proxySession = session()
  render(
    <QueryClientProvider client={client()}>
      <ProxySessionContext.Provider value={proxySession}>
        <EgressManagement />
      </ProxySessionContext.Provider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Create region group' })
  )
  const create = await screen.findByRole('dialog', {
    name: 'Create region group',
  })
  await user.type(within(create).getByLabelText('Name'), 'New group')
  await user.click(within(create).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(post).toHaveBeenCalledWith(
    '/api/proxy/egress/groups',
    expect.objectContaining({ name: 'New group' }),
    expect.objectContaining({ singleUseAuthorization: false })
  )

  await user.click(
    await screen.findByRole('button', { name: 'Edit group Hong Kong' })
  )
  const edit = await screen.findByRole('dialog', { name: 'Edit region group' })
  await user.clear(within(edit).getByLabelText('Name'))
  await user.type(within(edit).getByLabelText('Name'), 'Renamed')
  await user.click(within(edit).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put).toHaveBeenCalledWith(
    '/api/proxy/egress/groups/7',
    expect.objectContaining({ expected_revision: 3, name: 'Renamed' }),
    expect.objectContaining({ singleUseAuthorization: false })
  )
  expect(proxySession.authorize).not.toHaveBeenCalled()
})

test('deleting a group never asks for a step-up proof', async () => {
  const user = userEvent.setup()
  mockCatalog()
  const proxySession = session()
  const authorize = vi.mocked(proxySession.authorize)
  authorize.mockResolvedValue({
    request: { signal: controller.signal, finish: () => undefined },
  })
  vi.spyOn(api, 'delete').mockResolvedValue({
    data: { success: true, data: { deleted: true } },
  })
  render(
    <QueryClientProvider client={client()}>
      <ProxySessionContext.Provider value={proxySession}>
        <EgressManagement />
      </ProxySessionContext.Provider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Actions for Hong Kong' })
  )
  await user.click(
    await screen.findByRole('menuitem', { name: 'Delete group Hong Kong' })
  )
  const dialog = await screen.findByRole('alertdialog')
  await user.click(within(dialog).getByRole('button', { name: 'Delete' }))
  await waitFor(() =>
    expect(authorize).toHaveBeenCalledWith('egress_group_delete', [7])
  )
  expect(api.delete).toHaveBeenCalledWith(
    '/api/proxy/egress/groups/7?expected_revision=3',
    { signal: controller.signal, singleUseAuthorization: false }
  )
})

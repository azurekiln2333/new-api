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
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { createAppQueryClient } from '@/lib/query-client'
import { useAuthStore } from '@/stores/auth-store'

import { ProxySessionProvider } from '../../hooks/proxy-session-provider'
import { useNodeSwitches } from '../../hooks/use-node-switches'
import { useProxyQuality } from '../../hooks/use-proxy-quality'
import { useProxyTests } from '../../hooks/use-proxy-tests'
import { useSubscriptionRefresh } from '../../hooks/use-subscription-refresh'
import type { ProxyNode, ProxySubscription } from '../../types'
import { ProxySubscriptions } from '../proxy-subscriptions'

const SORT_KEY = 'proxies.subscription-nodes.sort'

function node(id: number, name: string, change: Partial<ProxyNode> = {}) {
  return {
    id,
    name,
    type: 'ss',
    server: 'node.invalid',
    port: 443,
    supported: true,
    enabled: false,
    sync_status: 'disabled',
    listener_port: null,
    engine_status: 'disabled',
    group_names: [],
    ...change,
  } satisfies ProxyNode
}

/** A node the engine runs, together with the proxy its tests go through. */
function readyNode(id: number, name: string, change: Partial<ProxyNode> = {}) {
  return node(id, name, {
    enabled: true,
    sync_status: 'synced',
    engine_status: 'ready',
    engine_applied: 1,
    engine_total: 1,
    listener_port: 17000 + id,
    proxy_id: 100 + id,
    ...change,
  })
}

function subscription(
  id: number,
  name: string,
  change: Partial<ProxySubscription> = {}
): ProxySubscription {
  return {
    id,
    name,
    source: 'file',
    node_count: 0,
    groups: [],
    last_fetched_at: 1_700_000_000,
    ...change,
  }
}

const streaming = {
  id: '21',
  name: 'Streaming',
  description: '',
  enabled: true,
  revision: 1,
  endpoint_ids: ['31', '32'],
  eligible_count: 1,
  bound_channel_count: 2,
  kind: 'select',
  selected: 'HK 10',
  source_subscription_id: '3',
  source_name: 'Streaming',
}

/** What the stubbed server answers; a test changes it before rendering. */
interface Server {
  controllerUrl: string
  clusterEnabled: boolean
  subscriptions: ProxySubscription[]
  nodes: Record<number, ProxyNode[]>
  groups: Record<number, ProxyNode[]>
  exitGroups: (typeof streaming)[]
}

let server: Server
let clients: QueryClient[] = []
const onImport = vi.fn()
const onOpenEngine = vi.fn()

function answer(data: unknown) {
  return { data: { success: true, data } }
}

function answerPage(items: unknown[], params?: { p?: number }) {
  const page = params?.p ?? 1
  return answer({
    items: items.slice((page - 1) * 100, page * 100),
    total: items.length,
  })
}

beforeEach(() => {
  useAuthStore.getState().auth.setBundle({
    access_token: 'synthetic-browser-access',
    token_type: 'Bearer',
    access_expires_at: 2100000000,
    user: { id: 1, username: 'root', role: 100 },
    session: {
      sid: 'proxy-nodes-session',
      current: true,
      login_method: 'password',
      ip: '',
      user_agent: '',
      created_at: 1,
      last_active_at: 1,
      expires_at: 2100000000,
    },
  })
  window.localStorage.clear()
  onImport.mockClear()
  onOpenEngine.mockClear()
  server = {
    controllerUrl: 'http://127.0.0.1:9090',
    clusterEnabled: true,
    subscriptions: [subscription(3, 'Synthetic', { node_count: 6 })],
    nodes: {
      3: [
        node(11, 'HK 1', {
          group_names: ['Streaming', 'Auto', 'Asia'],
          chain_next: 'Front node',
        }),
        node(12, 'HK 10', { type: 'vmess', chain_next: 'Streaming' }),
        node(13, 'US 2', {
          type: 'trojan',
          supported: false,
          unsupported_reason: 'This node disabled certificate verification',
        }),
        readyNode(14, 'HK 2', {
          chain_next: 'Streaming',
          last_probe_status: 'pass',
          last_latency_ms: 62,
          last_country: 'Hong Kong',
          last_checked_at: 1_700_000_000,
        }),
        readyNode(15, 'JP 1', { engine_applied: 4, engine_total: 4 }),
        node(16, 'SG 1', {
          enabled: true,
          sync_status: 'failed',
          engine_status: 'failed',
          engine_reason: 'listener_failed',
        }),
      ],
    },
    groups: {
      3: [
        node(41, 'Streaming', {
          type: 'select',
          members: ['HK 2', 'HK 10', 'DIRECT'],
        }),
        node(42, 'Auto', {
          type: 'url-test',
          supported: false,
          unsupported_reason: 'Group has no usable members',
          members: [],
        }),
      ],
    },
    exitGroups: [streaming],
  }
  vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    const path = String(url)
    const params = config?.params as { p?: number; kind?: string } | undefined
    if (path === '/api/proxy/mihomo') {
      return answer({
        controller_url: server.controllerUrl,
        listen_host: 'mihomo',
        port_base: 17890,
        secret_configured: false,
      })
    }
    if (path === '/api/proxy/cluster') {
      return answer({
        local_enabled: server.clusterEnabled,
        nodes: [
          {
            name: 'local',
            domain: '',
            online: true,
            status: server.clusterEnabled ? 'ready' : 'disabled',
            applied: 2,
          },
        ],
      })
    }
    if (path === '/api/proxy/egress/groups') {
      return answerPage(server.exitGroups, params)
    }
    const nodes = path.match(/^\/api\/proxy\/subscriptions\/(\d+)\/nodes$/)
    if (nodes) {
      const rows = params?.kind === 'group' ? server.groups : server.nodes
      return answerPage(rows[Number(nodes[1])] ?? [], params)
    }
    if (path === '/api/proxy/subscriptions') {
      return answerPage(server.subscriptions, params)
    }
    return answerPage([])
  })
  vi.spyOn(api, 'post').mockResolvedValue(answer({}))
})

afterEach(() => {
  cleanup()
  clients.forEach((client) => client.clear())
  clients = []
  vi.restoreAllMocks()
})

function Page() {
  const work = {
    tests: useProxyTests(),
    quality: useProxyQuality(),
    switches: useNodeSwitches(),
    refresh: useSubscriptionRefresh(),
  }
  return (
    <ProxySubscriptions
      work={work}
      onImport={onImport}
      onOpenEngine={onOpenEngine}
    />
  )
}

function renderPage(
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
) {
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <ProxySessionProvider identity='1:100:proxy-nodes-session'>
        <Page />
      </ProxySessionProvider>
    </QueryClientProvider>
  )
  return userEvent.setup()
}

async function findRow(name: string): Promise<HTMLElement> {
  const link = await screen.findByRole('button', { name: `Details ${name}` })
  const row = link.closest('tr')
  if (!row) throw new Error(`row of ${name} missing`)
  return row
}

function rowNames(): (string | null)[] {
  return screen
    .getAllByRole('button', { name: /^Details / })
    .map((link) => link.textContent)
}

function filters() {
  return within(
    screen.getByRole('region', { name: 'Subscription node filters' })
  )
}

function batchRequests() {
  return vi
    .mocked(api.post)
    .mock.calls.filter(([url]) => url === '/api/proxy/nodes/batch-enable')
    .map(([, body]) => body as { ids: number[]; enabled: boolean })
}

test('a row shows its status, latency, groups and the node or group it goes through', async () => {
  const user = renderPage()

  const ready = within(await findRow('HK 2'))
  expect(ready.getByText('Available')).toBeVisible()
  expect(ready.getByText('62 ms · Hong Kong')).toBeVisible()
  expect(ready.getByText('Via group Streaming (current HK 10)')).toBeVisible()
  // The selected member of the group it dials through is this node itself.
  expect(
    within(await findRow('HK 10')).getByText('Via group Streaming')
  ).toBeVisible()
  expect(
    within(await findRow('JP 1')).getByText('Available on 4/4 instances')
  ).toBeVisible()

  const idle = within(await findRow('HK 1'))
  expect(idle.getByText('Not enabled')).toBeVisible()
  expect(idle.getByText('Via Front node')).toBeVisible()
  expect(idle.getByText('Streaming')).toBeVisible()
  expect(idle.getByText('Auto')).toBeVisible()
  expect(idle.queryByText('Asia')).not.toBeInTheDocument()
  expect(idle.getByText('+1')).toHaveAttribute('title', 'Streaming, Auto, Asia')

  const unsupported = within(await findRow('US 2'))
  expect(unsupported.getByText('Not supported')).toBeVisible()
  expect(
    unsupported.getByText('This node disabled certificate verification')
  ).toBeVisible()
  expect(
    unsupported.getByRole('switch', { name: 'Enable US 2' })
  ).toHaveAttribute('aria-disabled', 'true')

  await user.click(ready.getByRole('button', { name: 'Details HK 2' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'HK 2' }))
  expect(dialog.getByText('node.invalid:443')).toBeVisible()
  expect(dialog.getByText('Internal port')).toBeVisible()
  expect(dialog.getByText('17014')).toBeVisible()
  // A value that is not known has no entry at all.
  expect(dialog.queryByText('Exit IP')).not.toBeInTheDocument()
})

test('nodes the engine refused are counted, filtered and handed over again', async () => {
  const user = renderPage()
  expect(
    within(await findRow('SG 1')).getByText('Listener failed to bind')
  ).toBeVisible()
  const notice = (
    await screen.findByText('1 nodes failed to synchronize')
  ).closest<HTMLElement>('[role="alert"]')
  if (!notice) throw new Error('failure notice missing')

  await user.click(
    within(notice).getByRole('button', { name: 'Show failures' })
  )
  expect(rowNames()).toEqual(['SG 1'])

  server.nodes[3] = [readyNode(16, 'SG 1')]
  await user.click(within(notice).getByRole('button', { name: 'Retry' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/proxy/mihomo/sync',
      {},
      expect.objectContaining({ signal: expect.any(AbortSignal) })
    )
  )
  await waitFor(() =>
    expect(
      screen.queryByText('1 nodes failed to synchronize')
    ).not.toBeInTheDocument()
  )
})

test('nodes sort naturally by name and keep the chosen order in the browser', async () => {
  window.localStorage.setItem(
    SORT_KEY,
    JSON.stringify({ key: 'name', direction: 'desc' })
  )
  const user = renderPage()
  await findRow('HK 1')
  expect(rowNames()).toEqual(['US 2', 'SG 1', 'JP 1', 'HK 10', 'HK 2', 'HK 1'])

  await user.click(filters().getByRole('combobox', { name: 'Sort' }))
  await user.click(await screen.findByRole('option', { name: 'Sort: Latency' }))
  // Untested nodes follow the tested one, still in the order of their names.
  await waitFor(() =>
    expect(rowNames()).toEqual([
      'HK 2',
      'HK 1',
      'HK 10',
      'JP 1',
      'SG 1',
      'US 2',
    ])
  )
  expect(JSON.parse(window.localStorage.getItem(SORT_KEY) ?? '{}')).toEqual({
    key: 'latency',
    direction: 'asc',
  })
})

test('selected nodes replace the filters, and a retry sends only what failed', async () => {
  vi.mocked(api.post).mockResolvedValueOnce(
    answer({
      succeeded: 1,
      failed: 1,
      items: [],
      failures: [{ id: 12, reason: 'mihomo is not enabled' }],
    })
  )
  const user = renderPage()
  await user.click(await screen.findByLabelText('Select node HK 1'))
  await user.click(screen.getByLabelText('Select node HK 10'))
  expect(screen.queryByPlaceholderText('Search nodes')).not.toBeInTheDocument()
  expect(
    filters().getByRole('button', { name: 'Disable selected' })
  ).toBeDisabled()

  await user.click(filters().getByRole('button', { name: 'Enable selected' }))
  expect(await screen.findByText('Completed 1 of 2')).toBeVisible()
  expect(screen.getByText('HK 10: mihomo is not enabled')).toBeVisible()
  expect(screen.getByPlaceholderText('Search nodes')).toBeVisible()

  vi.mocked(api.post).mockResolvedValueOnce(
    answer({ succeeded: 1, failed: 0, items: [], failures: [] })
  )
  const notice = screen
    .getByText('Completed 1 of 2')
    .closest<HTMLElement>('[role="alert"]')
  if (!notice) throw new Error('batch notice missing')
  await user.click(within(notice).getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('Completed 1 of 1')).toBeVisible()
  expect(batchRequests()).toEqual([
    { ids: [11, 12], enabled: true },
    { ids: [12], enabled: true },
  ])
  // A routine change never asks for a second factor.
  expect(
    vi.mocked(api.post).mock.calls.some(([url]) => url === '/api/verify')
  ).toBe(false)

  await user.click(screen.getByRole('button', { name: 'Dismiss' }))
  expect(screen.queryByText('Completed 1 of 1')).not.toBeInTheDocument()
})

test('a switch turns with the confirmed state and explains a refusal in its row', async () => {
  const user = renderPage()
  const row = within(await findRow('HK 1'))
  vi.mocked(api.post).mockRejectedValueOnce({
    response: {
      status: 409,
      data: { success: false, message: 'Proxy changed; reload and try again' },
    },
  })
  await user.click(row.getByRole('switch', { name: 'Enable HK 1' }))
  expect(
    await row.findByText('Proxy changed; reload and try again')
  ).toBeVisible()
  expect(row.getByRole('switch', { name: 'Enable HK 1' })).not.toBeChecked()

  server.nodes[3] = server.nodes[3].map((item) =>
    item.id === 11 ? { ...item, enabled: true, engine_status: 'pending' } : item
  )
  await user.click(row.getByRole('switch', { name: 'Enable HK 1' }))
  expect(await row.findByText('Waiting for engine')).toBeVisible()
  expect(row.getByRole('switch', { name: 'Disable HK 1' })).toBeChecked()
  expect(
    row.queryByText('Proxy changed; reload and try again')
  ).not.toBeInTheDocument()
  expect(screen.getByText('1 nodes are waiting for the engine')).toBeVisible()
  expect(row.getByRole('button', { name: 'Test HK 1' })).toHaveAttribute(
    'aria-disabled',
    'true'
  )
})

test('a node test reports its result in the row and keeps the keyboard focus', async () => {
  const user = renderPage()
  const row = within(await findRow('HK 2'))
  let finish: (value: unknown) => void = () => undefined
  vi.mocked(api.post).mockReturnValueOnce(
    new Promise((resolve) => {
      finish = resolve
    })
  )
  const button = row.getByRole('button', { name: 'Test HK 2' })
  await user.click(button)
  expect(row.getByText('Testing...')).toBeVisible()
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/114/test',
    {},
    expect.objectContaining({ signal: expect.any(AbortSignal) })
  )
  finish(answer({ success: false, failure_class: 'dns', checked_at: 1 }))
  expect(await row.findByText('Test failed')).toBeVisible()
  expect(row.getByText('DNS failed')).toBeVisible()
  // The latency of the last good connection is not the state of a broken one.
  expect(row.queryByText(/62 ms/)).not.toBeInTheDocument()
  expect(button).toHaveFocus()

  vi.mocked(api.post).mockResolvedValueOnce(
    answer({
      success: true,
      latency_ms: 88,
      exit_ip: '203.0.113.9',
      country: 'Japan',
      checked_at: 2,
    })
  )
  await user.click(row.getByRole('button', { name: 'Retry HK 2' }))
  expect(await row.findByText('88 ms · Japan')).toBeVisible()
  expect(row.queryByText('DNS failed')).not.toBeInTheDocument()

  vi.mocked(api.post).mockResolvedValueOnce(
    answer({ success: false, failure_class: 'unavailable', checked_at: 3 })
  )
  await user.click(button)
  expect(await row.findByText('Engine is not running')).toBeVisible()
  await user.click(row.getByRole('button', { name: 'Enable the engine' }))
  expect(onOpenEngine).toHaveBeenCalledOnce()
})

test('without an engine nothing can be enabled until the row above turns it on', async () => {
  server.controllerUrl = ''
  server.clusterEnabled = false
  const put = vi.spyOn(api, 'put').mockImplementation(async () => {
    server.controllerUrl = 'http://127.0.0.1:9090'
    server.clusterEnabled = true
    return answer({ local_enabled: true, nodes: [] })
  })
  const user = renderPage()
  const row = within(await findRow('HK 1'))
  expect(row.getByRole('switch', { name: 'Enable HK 1' })).toHaveAttribute(
    'aria-disabled',
    'true'
  )
  expect(filters().getByRole('button', { name: 'Enable all' })).toBeDisabled()

  const engine = within(screen.getByRole('region', { name: 'Engine status' }))
  expect(
    engine.getByText('Nodes need the cluster engine before they can be used.')
  ).toBeVisible()
  await user.click(engine.getByRole('button', { name: 'Enable' }))
  expect(await screen.findByText('Ready 1 / 1')).toBeVisible()
  expect(put).toHaveBeenCalledWith(
    '/api/proxy/cluster/mihomo',
    { enabled: true },
    expect.objectContaining({ signal: expect.any(AbortSignal) })
  )
  await waitFor(() =>
    expect(filters().getByRole('button', { name: 'Enable all' })).toBeEnabled()
  )
})

test('with an external engine a synchronized node is available', async () => {
  server.clusterEnabled = false
  server.nodes[3] = [
    readyNode(14, 'HK 2', { engine_status: 'unavailable' }),
    readyNode(15, 'JP 1', {
      engine_status: 'unavailable',
      sync_status: 'pending',
    }),
  ]
  renderPage()
  expect(
    await within(await findRow('HK 2')).findByText('Available')
  ).toBeVisible()
  expect(
    within(await findRow('JP 1')).getByText('Waiting for engine')
  ).toBeVisible()
  const engine = within(screen.getByRole('region', { name: 'Engine status' }))
  expect(engine.getByText('External engine')).toBeVisible()
  expect(
    engine.queryByText('Nodes need the cluster engine before they can be used.')
  ).not.toBeInTheDocument()
})

test('filters, selection and enable all cover every node, not only the page', async () => {
  server.nodes[3] = Array.from({ length: 120 }, (_, index) =>
    node(1000 + index, `Node ${index + 1}`, {
      type: index === 110 ? 'hysteria2' : 'ss',
      group_names: index === 115 ? ['Extra'] : ['Core'],
    })
  )
  vi.mocked(api.post).mockResolvedValue(
    answer({ succeeded: 50, failed: 0, items: [], failures: [] })
  )
  const user = renderPage()
  await findRow('Node 1')
  expect(rowNames()).toHaveLength(50)

  await user.click(filters().getByRole('button', { name: 'Type' }))
  await user.click(await screen.findByRole('option', { name: /hysteria2/ }))
  expect(rowNames()).toEqual(['Node 111'])
  await user.keyboard('{Escape}')
  await user.click(filters().getByRole('button', { name: 'Reset' }))
  await user.click(filters().getByRole('button', { name: 'Group' }))
  await user.click(await screen.findByRole('option', { name: /Extra/ }))
  expect(rowNames()).toEqual(['Node 116'])
  await user.keyboard('{Escape}')
  await user.click(filters().getByRole('button', { name: 'Reset' }))

  await user.click(screen.getByRole('checkbox', { name: 'Select all' }))
  expect(filters().getByLabelText('120 selected')).toBeVisible()
  await user.click(screen.getByRole('checkbox', { name: 'Select all' }))

  await user.click(filters().getByRole('button', { name: 'Enable all' }))
  expect(await screen.findByText('Completed 120 of 120')).toBeVisible()
  expect(batchRequests().map((request) => request.ids.length)).toEqual([
    50, 50, 20,
  ])
})

test('several subscriptions are listed together or one at a time', async () => {
  server.subscriptions = [
    subscription(3, 'Synthetic', { node_count: 1 }),
    subscription(4, 'Linked', { node_count: 1, source: 'url' }),
  ]
  server.nodes = { 3: [node(11, 'HK 1')], 4: [node(51, 'DE 1')] }
  vi.mocked(api.post).mockRejectedValueOnce({
    response: {
      status: 424,
      data: {
        success: false,
        message: 'The subscription server could not be reached',
      },
    },
  })
  const user = renderPage()
  await findRow('HK 1')
  expect(rowNames()).toEqual(['DE 1', 'HK 1'])
  expect(within(await findRow('DE 1')).getByText('Linked')).toBeVisible()

  // Only a link can be read again, so the file is left out.
  await user.click(filters().getByRole('button', { name: 'Update' }))
  const failure = await screen.findByText(
    'Linked: The subscription server could not be reached'
  )
  const alert = failure.closest<HTMLElement>('[role="alert"]')
  if (!alert) throw new Error('refresh failure missing')
  await user.click(
    within(alert).getByRole('button', { name: 'Change the link' })
  )
  expect(onImport).toHaveBeenCalledWith(
    expect.objectContaining({ id: 4, name: 'Linked' })
  )
  vi.mocked(api.post).mockResolvedValueOnce(
    answer({ subscription_id: 4, created: 2, updated: 1, unsupported: [] })
  )
  await user.click(within(alert).getByRole('button', { name: 'Retry' }))
  expect(
    await screen.findByText('Linked: 2 nodes added, 1 nodes updated')
  ).toBeVisible()
  expect(vi.mocked(api.post).mock.calls.map(([, body]) => body)).toEqual([
    { subscription_id: 4, refresh: true },
    { subscription_id: 4, refresh: true },
  ])

  await user.click(filters().getByRole('combobox', { name: 'Subscription' }))
  await user.click(await screen.findByRole('option', { name: 'Synthetic' }))
  await waitFor(() => expect(rowNames()).toEqual(['HK 1']))
  expect(
    screen.queryByRole('columnheader', { name: 'Subscription' })
  ).not.toBeInTheDocument()

  // A file has to be picked again, which is what the import is for.
  onImport.mockClear()
  await user.click(filters().getByRole('button', { name: 'Update' }))
  expect(onImport).toHaveBeenCalledWith(expect.objectContaining({ id: 3 }))
})

test('a manual group switches to the member that is picked', async () => {
  const user = renderPage()
  await findRow('HK 1')
  await user.click(filters().getByRole('button', { name: 'Groups' }))
  const card = within(await screen.findByRole('article', { name: 'Streaming' }))
  expect(card.getByText('Manual selection')).toBeVisible()
  expect(card.getByText('2 channels bound')).toBeVisible()
  expect(card.getByText('HK 10')).toBeVisible()

  await user.click(card.getByRole('button', { name: '3 members' }))
  expect(card.getByRole('button', { name: 'HK 10' })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  vi.mocked(api.post).mockImplementationOnce(async () => {
    server.exitGroups = [{ ...streaming, selected: 'HK 2' }]
    return answer(server.exitGroups[0])
  })
  await user.click(card.getByRole('button', { name: /^HK 2\s*62 ms$/ }))
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/egress/groups/21/select',
    { member: 'HK 2', direct: false },
    expect.objectContaining({ singleUseAuthorization: false })
  )
  // The latency of the member comes from its own last test.
  expect(await card.findByText('HK 2 · 62 ms')).toBeVisible()

  vi.mocked(api.post).mockRejectedValueOnce({
    response: {
      status: 409,
      data: { success: false, message: 'Egress configuration changed' },
    },
  })
  await user.click(card.getByRole('button', { name: 'Direct connection' }))
  expect(api.post).toHaveBeenLastCalledWith(
    '/api/proxy/egress/groups/21/select',
    { member: 'DIRECT', direct: true },
    expect.anything()
  )
  expect(await card.findByText('Egress configuration changed')).toBeVisible()
  expect(card.getByText('HK 2 · 62 ms')).toBeVisible()
})

test('a group is enabled like a node, and an unusable one says why', async () => {
  const user = renderPage()
  await findRow('HK 1')
  await user.click(filters().getByRole('button', { name: 'Groups' }))
  const unusable = within(await screen.findByRole('article', { name: 'Auto' }))
  expect(unusable.getByText('Automatic speed test')).toBeVisible()
  expect(unusable.getByText('Group has no usable members')).toBeVisible()
  expect(unusable.getByRole('switch', { name: 'Enable Auto' })).toHaveAttribute(
    'aria-disabled',
    'true'
  )

  await user.click(screen.getByRole('switch', { name: 'Enable Streaming' }))
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/nodes/41/enable',
    { enabled: true },
    expect.objectContaining({ signal: expect.any(AbortSignal) })
  )

  await user.type(screen.getByPlaceholderText('Search groups'), 'hk 10')
  expect(screen.getByRole('article', { name: 'Streaming' })).toBeVisible()
  expect(
    screen.queryByRole('article', { name: 'Auto' })
  ).not.toBeInTheDocument()
})

test('groups of an old import are shown until the subscription is updated', async () => {
  server.groups = {}
  server.exitGroups = []
  server.subscriptions = [
    subscription(3, 'Synthetic', {
      groups: [{ name: 'Streaming', type: 'select', proxies: ['HK 2'] }],
    }),
  ]
  const user = renderPage()
  await findRow('HK 1')
  await user.click(filters().getByRole('button', { name: 'Groups' }))
  const card = within(await screen.findByRole('article', { name: 'Streaming' }))
  expect(
    screen.getByText('Update the subscription to enable and switch its groups.')
  ).toBeVisible()
  expect(card.queryByRole('switch')).not.toBeInTheDocument()
  await user.click(card.getByRole('button', { name: '1 members' }))
  expect(card.getByText('HK 2')).toBeVisible()
  expect(card.queryByRole('button', { name: 'HK 2' })).not.toBeInTheDocument()
})

test('the empty tab offers the import and a failed load can be repeated', async () => {
  server.subscriptions = []
  const user = renderPage()
  expect(await screen.findByText('No node subscriptions found')).toBeVisible()
  await user.click(
    screen.getByRole('button', { name: 'Import node subscription' })
  )
  expect(onImport).toHaveBeenCalledWith()

  cleanup()
  server.subscriptions = [subscription(3, 'Synthetic')]
  const get = vi.mocked(api.get)
  const reply = get.getMockImplementation()
  let failing = true
  get.mockImplementation(async (url, config) => {
    if (failing && /\/(nodes|cluster)$/.test(String(url))) {
      throw Object.assign(new Error('Request failed'), {
        isAxiosError: true,
        response: {
          status: 500,
          data: { success: false, message: 'Please try again later.' },
        },
      })
    }
    return reply?.(url, config)
  })
  const leavePage = vi.fn()
  const notify = vi.spyOn(toast, 'error')
  const again = renderPage(createAppQueryClient(leavePage))
  expect(await screen.findByText('Failed to load nodes')).toBeVisible()
  expect(screen.getByText('Please try again later.')).toBeVisible()
  const engine = screen.getByText(
    'Failed to load cluster · Please try again later.'
  )
  expect(leavePage).not.toHaveBeenCalled()
  expect(notify).not.toHaveBeenCalled()

  failing = false
  await again.click(within(engine).getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText(/^Ready/)).toBeVisible()
  await again.click(screen.getByRole('button', { name: 'Retry' }))
  await findRow('HK 1')
})

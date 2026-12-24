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
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { ProxySessionProvider } from '../../hooks/proxy-session-provider'
import { ClashImportDialog } from '../clash-import-dialog'
import { ProxySubscriptions } from '../proxy-subscriptions'

const clients: QueryClient[] = []

function signIn(): void {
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
}

function renderSubscriptions() {
  const user = userEvent.setup()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const view = render(
    <QueryClientProvider client={client}>
      <ProxySessionProvider
        identity={`1:100:${useAuthStore.getState().auth.session?.sid ?? ''}`}
      >
        <ProxySubscriptions onOpenEngineSettings={() => {}} />
      </ProxySessionProvider>
    </QueryClientProvider>
  )
  return { user, client, ...view }
}

const subscription = {
  id: 3,
  name: 'Synthetic subscription',
  source: 'file',
  node_count: 6,
  groups: [
    {
      name: 'Streaming',
      type: 'select',
      proxies: ['HK 1', 'HK 10', 'DIRECT'],
    },
    { name: 'Auto', type: 'url-test', proxies: ['HK 1', 'HK 10', 'HK 20'] },
  ],
}

const nodes = [
  {
    id: 11,
    name: 'HK 1',
    type: 'ss',
    server: 'node.invalid',
    port: 443,
    supported: true,
    enabled: false,
    sync_status: 'disabled',
    listener_port: 17890,
    engine_status: 'disabled' as const,
    last_latency_ms: 62,
    group_names: ['Streaming'],
    chain_next: 'Front Group',
  },
  {
    id: 12,
    name: 'HK 10',
    type: 'vmess',
    server: 'node.invalid',
    port: 443,
    supported: true,
    enabled: false,
    sync_status: 'disabled',
    listener_port: null,
    engine_status: 'disabled' as const,
    group_names: [],
  },
  {
    id: 13,
    name: 'US 2',
    type: 'trojan',
    server: 'node.invalid',
    port: 443,
    supported: false,
    enabled: false,
    sync_status: 'disabled',
    listener_port: null,
    unsupported_reason: 'This node disabled certificate verification',
    engine_status: 'failed' as const,
    group_names: [],
  },
  {
    id: 14,
    name: 'HK 2',
    type: 'ss',
    server: 'node.invalid',
    port: 443,
    supported: true,
    enabled: true,
    sync_status: 'ready',
    listener_port: 17891,
    engine_status: 'ready' as const,
    chain_next: 'HK 1',
    group_names: [],
  },
  {
    id: 15,
    name: 'JP 1',
    type: 'ss',
    server: 'node.invalid',
    port: 443,
    supported: true,
    enabled: true,
    sync_status: 'ready',
    listener_port: 17892,
    engine_status: 'ready' as const,
    chain_next: 'Streaming',
    group_names: [],
  },
  {
    id: 16,
    name: 'SG 1',
    type: 'ss',
    server: 'node.invalid',
    port: 443,
    supported: true,
    enabled: true,
    sync_status: 'ready',
    listener_port: 17893,
    engine_status: 'ready' as const,
    chain_next: 'Streaming',
    group_names: [],
  },
]

const groupRows = [
  {
    ...nodes[0],
    id: 41,
    name: 'Streaming',
    type: 'select',
    supported: true,
    enabled: false,
    engine_status: 'disabled' as const,
    members: ['HK 1', 'HK 10', 'DIRECT'],
  },
  {
    ...nodes[0],
    id: 42,
    name: 'Auto',
    type: 'url-test',
    supported: false,
    unsupported_reason: 'Group has no usable members',
    enabled: false,
    engine_status: 'disabled' as const,
    members: [],
  },
]

beforeEach(() => {
  signIn()
  window.localStorage.clear()
  vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    const path = String(url)
    if (path.includes('/api/verify/methods')) {
      return {
        data: {
          success: true,
          data: {
            scope: 'proxy.manage',
            methods: [{ method: 'password', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    if (path.includes('/api/proxy/mihomo')) {
      return {
        data: {
          success: true,
          data: {
            controller_url: 'http://127.0.0.1:9090',
            listen_host: 'mihomo',
            port_base: 17890,
            secret_configured: false,
          },
        },
      }
    }
    if (path.includes('/api/proxy/cluster')) {
      return {
        data: {
          success: true,
          data: {
            local_enabled: true,
            nodes: [
              {
                name: 'local',
                domain: '',
                online: true,
                status: 'ready',
                applied: 2,
              },
            ],
          },
        },
      }
    }
    if (path.includes('/api/proxy/egress/groups')) {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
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
              },
              {
                id: '23',
                name: 'Auto',
                description: '',
                enabled: true,
                revision: 1,
                endpoint_ids: ['31', '32', '33'],
                eligible_count: 2,
                bound_channel_count: 0,
                kind: 'url-test',
                selected: 'HK 10',
                source_subscription_id: '3',
                source_name: 'Auto',
              },
              {
                id: '22',
                name: 'Unrelated manual group',
                description: '',
                enabled: true,
                revision: 1,
                endpoint_ids: [],
                eligible_count: 0,
                bound_channel_count: 0,
              },
            ],
            total: 2,
          },
        },
      }
    }
    if (path.includes('/api/proxy/egress/endpoints')) {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                id: '31',
                kind: 'mihomo_node',
                source_key: '11',
                name: '11',
                group_ids: ['21'],
                enabled: true,
                online: true,
                eligible: true,
                unavailable_reason: '',
                relay_url: '',
                exit_ip: null,
                region: null,
                latency_ms: 62,
                checked_at: null,
                bound_channel_count: 0,
              },
              {
                id: '32',
                kind: 'mihomo_node',
                source_key: '12',
                name: '12',
                group_ids: ['21'],
                enabled: true,
                online: true,
                eligible: true,
                unavailable_reason: '',
                relay_url: '',
                exit_ip: null,
                region: null,
                latency_ms: 91,
                checked_at: null,
                bound_channel_count: 0,
              },
              {
                id: '33',
                kind: 'mihomo_node',
                source_key: '13',
                name: '13',
                group_ids: ['21'],
                enabled: true,
                online: true,
                eligible: true,
                unavailable_reason: '',
                relay_url: '',
                exit_ip: null,
                region: null,
                latency_ms: 120,
                checked_at: null,
                bound_channel_count: 0,
              },
            ],
            total: 2,
          },
        },
      }
    }
    if (path.includes('/nodes')) {
      const params = config?.params as { kind?: string } | undefined
      const items = params?.kind === 'group' ? groupRows : nodes
      return {
        data: { success: true, data: { items, total: items.length } },
      }
    }
    if (path.includes('/subscriptions')) {
      return {
        data: { success: true, data: { items: [subscription], total: 1 } },
      }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  vi.spyOn(api, 'post').mockImplementation(async (url, data) => {
    const path = String(url)
    if (path === '/api/verify') {
      const action = (data as { context?: { action?: string } }).context?.action
      return {
        data: {
          success: true,
          data: {
            scope: 'proxy.manage',
            method: 'password',
            expires_at: 2100000000,
            proof_token: `synthetic-${action}-proof`,
          },
        },
      }
    }
    if (path === '/api/proxy/nodes/batch-enable') {
      return {
        data: {
          success: true,
          data: {
            succeeded: 1,
            failed: 1,
            items: [],
            failures: [{ id: 12, reason: 'mihomo is not enabled' }],
          },
        },
      }
    }
    if (path.endsWith('/select')) {
      return {
        data: {
          success: true,
          data: {
            id: '21',
            name: 'Streaming',
            description: '',
            enabled: true,
            revision: 2,
            endpoint_ids: ['31', '32'],
            eligible_count: 1,
            bound_channel_count: 2,
            kind: 'select',
            selected: 'HK 10',
            source_subscription_id: '3',
            source_name: 'Streaming',
          },
        },
      }
    }
    return {
      data: {
        success: true,
        data: { subscription_id: 3, imported: 3, skipped: 0 },
      },
    }
  })
})

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
})

async function answerVerification(user: ReturnType<typeof userEvent.setup>) {
  const verification = await screen.findByRole('dialog', {
    name: 'Security verification',
  })
  const input = await within(verification).findByLabelText('Password', {
    exact: true,
    selector: 'input',
  })
  await user.type(input, 'synthetic-root-password')
  await waitFor(() => expect(input).toHaveValue('synthetic-root-password'))
  const verify = within(verification).getByRole('button', { name: 'Verify' })
  await waitFor(() => expect(verify).toBeEnabled())
  await user.click(verify)
}

async function verifyPassword(user: ReturnType<typeof userEvent.setup>) {
  await answerVerification(user)
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Security verification' })
    ).not.toBeInTheDocument()
  )
}

test('top engine status row shows ready count, engine settings and failed-node retry', async () => {
  const onOpenEngineSettings = vi.fn()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <ProxySessionProvider
        identity={`1:100:${useAuthStore.getState().auth.session?.sid ?? ''}`}
      >
        <ProxySubscriptions onOpenEngineSettings={onOpenEngineSettings} />
      </ProxySessionProvider>
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('button', {
      name: 'View nodes Synthetic subscription',
    })
  )
  const statusRow = await screen.findByText('Cluster engine ready on 1 of 1')
  expect(statusRow).toBeVisible()
  const engineSettings = screen.getAllByRole('button', {
    name: 'Engine settings',
  })
  expect(engineSettings.length).toBeGreaterThan(0)
  await user.click(engineSettings[0])
  expect(onOpenEngineSettings).toHaveBeenCalled()

  expect(
    await screen.findByText('Some nodes failed to synchronize: US 2')
  ).toBeVisible()
  const getMock = vi.mocked(api.get)
  const before = getMock.mock.calls.filter(([url]) =>
    String(url).includes('/api/proxy/subscriptions/3/nodes')
  ).length
  const banner = screen
    .getByText('Some nodes failed to synchronize: US 2')
    .closest('[role="alert"]')
  await user.click(
    within(banner as HTMLElement).getByRole('button', { name: 'Retry' })
  )
  await waitFor(() => {
    const after = getMock.mock.calls.filter(([url]) =>
      String(url).includes('/api/proxy/subscriptions/3/nodes')
    ).length
    expect(after).toBeGreaterThan(before)
  })
})

test('node rows show group badges, chain hint and detail dialog with internal port', async () => {
  const { user } = renderSubscriptions()
  await user.click(
    await screen.findByRole('button', {
      name: 'View nodes Synthetic subscription',
    })
  )
  const row = await screen.findByTestId('node-row-11')
  expect(within(row).getByText('HK 1')).toBeVisible()
  expect(within(row).getByText('Streaming')).toBeVisible()
  expect(within(row).getByText('62 ms')).toBeVisible()
  expect(within(row).getByText('Via Front Group')).toBeVisible()

  // A dialer-proxy pointing at a group shows the group name and its current member.
  const viaGroup = await screen.findByTestId('node-row-15')
  expect(
    within(viaGroup).getByText('Via group Streaming (current HK 10)')
  ).toBeVisible()
  const viaNode = await screen.findByTestId('node-row-14')
  expect(within(viaNode).getByText('Via HK 1')).toBeVisible()
  const failedRow = await screen.findByTestId('node-row-13')
  expect(within(failedRow).getByText('Synchronization failed')).toBeVisible()
  expect(
    within(failedRow).getByRole('button', { name: 'Retry US 2' })
  ).toBeVisible()

  await user.click(
    within(row).getByRole('button', { name: 'Actions for HK 1' })
  )
  const dialog = await screen.findByRole('dialog')
  expect(within(dialog).getByText('Internal port')).toBeVisible()
  expect(within(dialog).getByText('17890')).toBeVisible()
  expect(within(dialog).getByText('HK 1')).not.toBeNull()
  expect(within(dialog).getByText('Chain')).toBeVisible()
  expect(within(dialog).getByText('Via Front Group')).toBeVisible()
})

test('sorting toggles column order, sends sort params and persists the choice', async () => {
  const { user } = renderSubscriptions()
  await user.click(
    await screen.findByRole('button', {
      name: 'View nodes Synthetic subscription',
    })
  )
  await screen.findByTestId('node-row-11')
  const getMock = vi.mocked(api.get)
  const nodeCalls = () =>
    getMock.mock.calls.filter(([url]) =>
      String(url).includes('/api/proxy/subscriptions/3/nodes')
    )
  expect(nodeCalls().at(-1)?.[1]).toEqual(
    expect.objectContaining({
      params: expect.objectContaining({ sort: 'name', order: 'asc' }),
    })
  )

  await user.click(screen.getByRole('columnheader', { name: /Latency/ }))
  await waitFor(() =>
    expect(nodeCalls().at(-1)?.[1]).toEqual(
      expect.objectContaining({
        params: expect.objectContaining({ sort: 'latency', order: 'asc' }),
      })
    )
  )
  expect(
    window.localStorage.getItem('proxies.subscription-nodes.sort')
  ).toContain('latency')
})

test('batch enabling sends one request with batch proof and lists per-node failures', async () => {
  const { user } = renderSubscriptions()
  await user.click(
    await screen.findByRole('button', {
      name: 'View nodes Synthetic subscription',
    })
  )
  await screen.findByTestId('node-row-11')
  await user.click(screen.getByLabelText('Select node HK 1'))
  await user.click(screen.getByLabelText('Select node HK 10'))
  await user.click(screen.getByRole('button', { name: 'Enable selected' }))
  await verifyPassword(user)

  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        scope: 'proxy.manage',
        context: { action: 'node_enable_batch', ids: [11, 12] },
      }),
      expect.anything()
    )
  )
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/proxy/nodes/batch-enable',
      { ids: [11, 12], enabled: true },
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Completed 1 of 2'
  )
  // The dialog is closed after the test; the per-node failure stays in the list.
  expect(await screen.findByText('HK 10: mihomo is not enabled')).toBeVisible()
})

function findMenuItem(name: string): HTMLElement {
  const items = screen.getAllByRole('menuitem', { name })
  const last = items.at(-1)
  if (!last) throw new Error(`menu item ${name} missing`)
  return last
}

test('group view lists synced groups and switches the selected member', async () => {
  const { user } = renderSubscriptions()
  await user.click(
    await screen.findByRole('button', {
      name: 'View nodes Synthetic subscription',
    })
  )
  await user.click(await screen.findByRole('button', { name: 'Groups' }))
  expect((await screen.findAllByText('Streaming')).length).toBeGreaterThan(1)
  expect(screen.queryByText('Unrelated manual group')).not.toBeInTheDocument()

  const streamingCard = screen
    .getByText('Streaming', { selector: 'p' })
    .closest('article')
  if (!streamingCard) throw new Error('Streaming group card missing')
  await user.click(
    within(streamingCard).getByRole('button', { name: 'Choose' })
  )
  expect(findMenuItem('Direct connection')).toBeVisible()
  await user.click(findMenuItem('Direct connection'))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/proxy/egress/groups/21/select',
      { member: 'DIRECT', direct: true },
      expect.objectContaining({ singleUseAuthorization: false })
    )
  )
  expect(
    within(streamingCard).getByText((content) =>
      content.startsWith('Current selection:')
    )
  ).toBeVisible()

  await user.click(
    within(streamingCard).getByRole('button', { name: 'Members' })
  )
  const member = await within(streamingCard).findByRole('button', {
    name: 'HK 10',
  })
  await user.click(member)
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/proxy/egress/groups/21/select',
      { member: 'HK 10', direct: false },
      expect.objectContaining({ singleUseAuthorization: false })
    )
  )

  // Group type and current selection of non-select groups follow the design draft.
  const autoCard = screen
    .getByText('Auto', { selector: 'p' })
    .closest('article')
  if (!autoCard) throw new Error('Auto group card missing')
  expect(
    within(autoCard).getByText('Automatic speed test · 3 members')
  ).toBeVisible()
  expect(
    within(autoCard).getByText('Current selection: HK 10 · 91 ms')
  ).toBeVisible()
  expect(within(autoCard).queryByRole('button', { name: 'Choose' })).toBeNull()
})

test('a group is enabled like a node and an unusable group says why', async () => {
  const { user } = renderSubscriptions()
  await user.click(
    await screen.findByRole('button', {
      name: 'View nodes Synthetic subscription',
    })
  )
  await user.click(await screen.findByRole('button', { name: 'Groups' }))

  expect(await screen.findByText('Group has no usable members')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Enable Auto' })).toBeDisabled()

  await user.click(screen.getByRole('button', { name: 'Enable Streaming' }))
  await verifyPassword(user)
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        context: { action: 'node_enable', ids: [41] },
      }),
      expect.anything()
    )
  )
})

test('group cards show the selected node latency from one endpoints request', async () => {
  const { user } = renderSubscriptions()
  await user.click(
    await screen.findByRole('button', {
      name: 'View nodes Synthetic subscription',
    })
  )
  await user.click(await screen.findByRole('button', { name: 'Groups' }))
  const streamingCard = (
    await screen.findByText('Streaming', { selector: 'p' })
  ).closest('article')
  if (!streamingCard) throw new Error('Streaming group card missing')
  const autoCard = screen
    .getByText('Auto', { selector: 'p' })
    .closest('article')
  if (!autoCard) throw new Error('Auto group card missing')

  // Selected node and its latency come from the existing endpoints response.
  expect(
    await within(streamingCard).findByText('Current selection: HK 10 · 91 ms')
  ).toBeVisible()
  expect(
    await within(autoCard).findByText('Current selection: HK 10 · 91 ms')
  ).toBeVisible()
  const endpointCalls = vi
    .mocked(api.get)
    .mock.calls.filter(([url]) =>
      String(url).includes('/api/proxy/egress/endpoints')
    )
  expect(endpointCalls.length).toBeGreaterThan(0)
  for (const [, options] of endpointCalls) {
    expect(
      (options as { params?: { group_id?: string } }).params?.group_id
    ).toBeUndefined()
  }
})

test('group cards omit the latency when the selected endpoint has none', async () => {
  const baseGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    if (String(url).includes('/api/proxy/egress/endpoints')) {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                id: '31',
                kind: 'mihomo_node',
                source_key: '12',
                name: '12',
                group_ids: ['21'],
                enabled: true,
                online: true,
                eligible: true,
                unavailable_reason: '',
                relay_url: '',
                exit_ip: null,
                region: null,
                latency_ms: null,
                checked_at: null,
                bound_channel_count: 0,
              },
            ],
            total: 1,
          },
        },
      }
    }
    if (!baseGet) throw new Error('base mock missing')
    return baseGet(url, options)
  })
  const { user } = renderSubscriptions()
  await user.click(
    await screen.findByRole('button', {
      name: 'View nodes Synthetic subscription',
    })
  )
  await user.click(await screen.findByRole('button', { name: 'Groups' }))
  const streamingCard = (
    await screen.findByText('Streaming', { selector: 'p' })
  ).closest('article')
  if (!streamingCard) throw new Error('Streaming group card missing')

  expect(
    await within(streamingCard).findByText('Current selection: HK 10')
  ).toBeVisible()
  expect(within(streamingCard).queryByText(/\d+ ms/)).toBeNull()
})

test('import dialog previews nodes and groups and enables all supported nodes', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const props = { open: true, onOpenChange: vi.fn(), onImported: vi.fn() }
  render(
    <QueryClientProvider client={client}>
      <ProxySessionProvider
        identity={`1:100:${useAuthStore.getState().auth.session?.sid ?? ''}`}
      >
        <ClashImportDialog {...props} />
      </ProxySessionProvider>
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  const dialog = await screen.findByRole('dialog')
  await user.type(within(dialog).getByLabelText('Name'), 'Synthetic')
  await user.click(within(dialog).getByLabelText('Paste subscription YAML'))
  await user.paste('proxies: []')

  const postMock = vi.mocked(api.post)
  postMock.mockImplementation(async (url, data) => {
    const path = String(url)
    if (path === '/api/verify') {
      const action = (data as { context?: { action?: string } }).context?.action
      return {
        data: {
          success: true,
          data: {
            scope: 'proxy.manage',
            method: 'password',
            expires_at: 2100000000,
            proof_token: `synthetic-${action}-proof`,
          },
        },
      }
    }
    if (
      path === '/api/proxy/subscriptions/import' &&
      (data as { preview?: boolean }).preview
    ) {
      return {
        data: {
          success: true,
          data: {
            nodes: 3,
            unsupported: [
              {
                name: 'US 2',
                type: 'trojan',
                reason: 'This node disabled certificate verification',
              },
            ],
            group_plan: [
              {
                name: 'Streaming',
                source_name: 'Streaming',
                members: 2,
                exists: false,
                renamed: false,
                selected: true,
              },
              {
                name: 'Existing',
                source_name: 'Existing',
                members: 1,
                exists: true,
                renamed: false,
                selected: true,
              },
            ],
            unsupported_groups: [],
            catalog: {
              nodes: [
                {
                  name: 'HK 1',
                  type: 'ss',
                  supported: true,
                  groups: ['Streaming'],
                  mihomo_enabled: true,
                },
                {
                  name: 'Landing',
                  type: 'ss',
                  supported: true,
                  groups: [],
                  mihomo_enabled: true,
                  dialer_proxy: 'Front Group',
                },
                {
                  name: 'US 2',
                  type: 'trojan',
                  supported: false,
                  unsupported_reason: 'Node chain has a cycle',
                  groups: [],
                  mihomo_enabled: false,
                },
              ],
              groups: [
                {
                  name: 'Front Group',
                  type: 'select',
                  kind: 'select',
                  members: ['HK 1'],
                  groups: [],
                  builtins: [],
                  has_cycle: false,
                },
              ],
              providers: [
                {
                  name: 'Remote',
                  type: 'http',
                  override_dialer_proxy: 'Front Group',
                  need_upload: false,
                  nodes: 4,
                },
                {
                  name: 'Local',
                  type: 'file',
                  path: 'local.yaml',
                  need_upload: true,
                  nodes: 0,
                  skipped:
                    'The provider is a local file; import that file as its own subscription',
                },
              ],
            },
          },
        },
      }
    }
    if (path === '/api/proxy/subscriptions/import') {
      return {
        data: {
          success: true,
          data: { subscription_id: 3, imported: 3, skipped: 0 },
        },
      }
    }
    if (path === '/api/proxy/nodes/batch-enable') {
      return {
        data: {
          success: true,
          data: { succeeded: 2, failed: {} },
        },
      }
    }
    return { data: { success: true, data: {} } }
  })

  const supportedIds = nodes
    .filter((node) => node.supported)
    .map((node) => node.id)
  expect(await screen.findByText('3 nodes will be imported')).toBeVisible()
  expect(screen.getByText('1 nodes are not supported')).toBeVisible()
  expect(
    screen.getByText(
      /US 2 \(trojan\): This node disabled certificate verification/
    )
  ).toBeVisible()
  expect(screen.getByText('Chains via front: 1')).toBeVisible()
  expect(screen.getByText(/Landing \(ss\): Via Front Group/)).toBeVisible()
  expect(screen.getByText('Providers')).toBeVisible()
  expect(screen.getByText(/Remote \(http\): Via Front Group/)).toBeVisible()
  expect(screen.getByText('4 nodes')).toBeVisible()
  expect(
    screen.getByText(
      'The provider is a local file; import that file as its own subscription'
    )
  ).toBeVisible()
  expect(screen.getByLabelText('Create group Streaming')).toBeChecked()
  expect(screen.getByLabelText('Sync group Existing')).toBeChecked()
  expect(
    screen.getByRole('checkbox', {
      name: 'Enable all supported nodes after import',
    })
  ).toBeChecked()
  // Unchecking an existing group stops it from being synced.
  await user.click(screen.getByLabelText('Sync group Existing'))

  await user.click(within(dialog).getByRole('button', { name: 'Import' }))
  await answerVerification(user)
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/proxy/subscriptions/import',
      expect.objectContaining({
        name: 'Synthetic',
        group_selection: ['Streaming'],
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  await answerVerification(user)
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/proxy/nodes/batch-enable',
      { ids: supportedIds, enabled: true },
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        context: { action: 'node_enable_batch', ids: supportedIds },
      }),
      expect.anything()
    )
  )
})

// A subscription can hold more nodes than one page; the list, its filters and
// its batch actions cover the whole subscription.
function manyNodeType(index: number): string {
  if (index === 110) return 'hysteria2'
  return index % 2 === 0 ? 'ss' : 'vmess'
}

const manyNodes = Array.from({ length: 120 }, (_, index) => ({
  id: 1000 + index,
  name: `Node ${String(index + 1).padStart(3, '0')}`,
  type: manyNodeType(index),
  server: 'node.invalid',
  port: 443,
  supported: true,
  enabled: false,
  sync_status: 'disabled',
  listener_port: null,
  engine_status: 'disabled' as const,
  group_names: index === 115 ? ['Extra'] : ['Core'],
}))

test('filters, selection and enable all cover the whole subscription across pages', async () => {
  const originalGet = vi.mocked(api.get).getMockImplementation()
  if (!originalGet) throw new Error('api.get mock is not installed')
  vi.mocked(api.get).mockImplementation(async (url) => {
    const path = String(url)
    if (path.includes('/api/proxy/subscriptions/3/nodes')) {
      return {
        data: {
          success: true,
          data: { items: manyNodes, total: manyNodes.length },
        },
      }
    }
    return originalGet(url)
  })
  const { user } = renderSubscriptions()
  await user.click(
    await screen.findByRole('button', {
      name: 'View nodes Synthetic subscription',
    })
  )
  await screen.findByTestId('node-row-1000')

  // Type and group filter options include values that appear far beyond the first 100 nodes.
  await user.click(screen.getByRole('button', { name: 'Type' }))
  await user.click(await screen.findByRole('menuitem', { name: 'hysteria2' }))
  expect(await screen.findByTestId('node-row-1110')).toBeVisible()
  expect(screen.queryByTestId('node-row-1000')).not.toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: 'Type: hysteria2' }))
  await user.click(await screen.findByRole('menuitem', { name: 'All' }))
  await user.click(screen.getByRole('button', { name: 'Group' }))
  await user.click(await screen.findByRole('menuitem', { name: 'Extra' }))
  expect(await screen.findByTestId('node-row-1115')).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Group: Extra' }))
  await user.click(await screen.findByRole('menuitem', { name: 'All' }))

  // Select all selects every supported node, not just the visible page.
  await user.click(screen.getByLabelText('Select all'))
  expect(await screen.findByText('120 selected')).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Enable all' }))
  await verifyPassword(user)
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        scope: 'proxy.manage',
        context: expect.objectContaining({
          action: 'node_enable_batch',
          ids: expect.arrayContaining([
            manyNodes[0].id,
            manyNodes[99].id,
            manyNodes[100].id,
            manyNodes[119].id,
          ]),
        }),
      }),
      expect.anything()
    )
  )
})

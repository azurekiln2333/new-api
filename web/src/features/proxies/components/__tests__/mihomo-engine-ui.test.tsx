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

import {
  ProxySessionContext,
  type ProxySession,
} from '../../hooks/use-proxy-session'
import {
  clusterEngineSummary,
  clusterReasonKey,
  clusterStatusRowReason,
  readClusterShowOffline,
  writeClusterShowOffline,
} from '../../lib/mihomo-engine-status'
import type { ProxyCluster } from '../../types'
import { MihomoSettingsDialog } from '../mihomo-settings-dialog'
import { ProxyClusterEngineRow } from '../proxy-cluster-engine-row'

const clients: QueryClient[] = []

const panelSession: ProxySession = {
  queryKey: ['managed-proxies', 'stub'],
  beginRequest: () => ({
    signal: new AbortController().signal,
    finish: () => undefined,
  }),
  isCurrent: () => true,
  authorize: vi.fn(),
  cancelVerification: () => undefined,
}

const settings = {
  controller_url: '',
  listen_host: 'mihomo',
  port_base: 17890,
  secret_configured: false,
}

function signIn(): void {
  useAuthStore.getState().auth.setBundle({
    access_token: 'synthetic-browser-access',
    token_type: 'Bearer',
    access_expires_at: 2100000000,
    user: { id: 1, username: 'root', role: 100 },
    session: {
      sid: 'proxy-ui-session',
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

function clusterFixture(): ProxyCluster {
  return {
    local_enabled: true,
    nodes: [
      {
        name: 'hk-1',
        domain: 'hk-1.example.invalid',
        online: true,
        is_master: false,
        is_local: false,
        status: 'ready',
        applied: 3,
      },
      {
        name: 'us-1',
        domain: '',
        online: true,
        is_master: false,
        is_local: false,
        status: 'failed',
        applied: 0,
        reason: { code: 'binary_missing' },
      },
      {
        name: 'lost-1',
        domain: '',
        online: false,
        is_master: false,
        is_local: false,
        status: 'unavailable',
        applied: 0,
      },
    ],
  }
}

function renderQuery(element: React.ReactElement) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  return render(
    <QueryClientProvider client={client}>
      <ProxySessionContext.Provider value={panelSession}>
        {element}
      </ProxySessionContext.Provider>
    </QueryClientProvider>
  )
}

beforeEach(() => {
  signIn()
  window.localStorage.clear()
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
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
      return { data: { success: true, data: settings } }
    }
    return { data: { success: true, data: clusterFixture() } }
  })
})

afterEach(() => {
  cleanup()
  for (const client of clients) client.clear()
  clients.length = 0
  window.localStorage.clear()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
  vi.useRealTimers()
})

test('summary counts only online ready instances and stays pending while any instance is settling', () => {
  const summary = clusterEngineSummary(clusterFixture(), false)
  expect(summary.ready).toBe(1)
  expect(summary.total).toBe(3)
  expect(summary.failed).toBe(1)
  expect(summary.pending).toBe(false)
  expect(clusterEngineSummary(clusterFixture(), true).pending).toBe(true)
  expect(summary.failure?.code).toBe('binary_missing')
})

test('every bounded reason code maps to a user-facing sentence', () => {
  for (const code of [
    'binary_missing',
    'workdir_unwritable',
    'port_in_use',
    'config_rejected',
    'start_timeout',
    'process_exited',
    'node_invalid',
    'listener_failed',
    'database_error',
  ]) {
    expect(clusterReasonKey({ code })).not.toBe('Engine failed to start')
  }
  expect(clusterReasonKey({ code: 'unknown-code' })).toBe(
    'Engine failed to start'
  )
})

test('the offline toggle is remembered across reads', () => {
  expect(readClusterShowOffline()).toBe(false)
  writeClusterShowOffline(true)
  expect(readClusterShowOffline()).toBe(true)
})

test('cluster engine tab lists instances with reason and hides offline until toggled', async () => {
  const user = userEvent.setup()
  renderQuery(
    <MihomoSettingsDialog open onOpenChange={() => {}} onSaved={() => {}} />
  )
  const dialog = await screen.findByRole('dialog', {
    name: 'Proxy engine settings',
  })
  // Default tab is the cluster engine tab.
  await within(dialog).findByText('hk-1')
  expect(within(dialog).getByText('hk-1.example.invalid')).toBeVisible()
  // An instance without a domain shows the placeholder instead of a blank cell.
  expect(within(dialog).getByText('Not set')).toBeVisible()
  expect(within(dialog).getByText('us-1')).toBeVisible()
  expect(within(dialog).queryByText('lost-1')).not.toBeInTheDocument()
  // Bounded failure reason and advice are visible for the failed instance.
  expect(
    within(dialog).getAllByText('Engine binary is missing', { exact: false })
      .length
  ).toBeGreaterThan(0)
  // Toggle reveals the offline instance and persists.
  const toggle = within(dialog).getByText('Show offline instances (1)')
  await user.click(toggle)
  expect(within(dialog).getByText('lost-1')).toBeVisible()
  expect(readClusterShowOffline()).toBe(true)
  // The failure reason also renders a retry action in the summary.
  expect(within(dialog).getByRole('button', { name: 'Retry' })).toBeVisible()
})

test('external engine tab renders its actions in the dialog footer only on that tab', async () => {
  const user = userEvent.setup()
  renderQuery(
    <MihomoSettingsDialog open onOpenChange={() => {}} onSaved={() => {}} />
  )
  const dialog = await screen.findByRole('dialog', {
    name: 'Proxy engine settings',
  })
  await within(dialog).findByText('hk-1')
  expect(
    within(dialog).queryByRole('button', { name: 'Sync nodes' })
  ).not.toBeInTheDocument()
  await user.click(within(dialog).getByRole('tab', { name: 'External engine' }))
  // The external tab reveals the saved controller form once settings resolve.
  await waitFor(() =>
    expect(within(dialog).getByLabelText('Controller URL')).toBeVisible()
  )
  expect(await within(dialog).findByLabelText('Controller URL')).toBeVisible()
  expect(
    within(dialog).getByRole('button', { name: 'Sync nodes' })
  ).toBeVisible()
  expect(
    within(dialog).getByRole('button', { name: 'Save settings' })
  ).toBeVisible()
  expect(within(dialog).getByRole('button', { name: 'Cancel' })).toBeVisible()
})

test('sync nodes stays enabled with unchanged settings and locks only while the form has unsaved edits', async () => {
  const user = userEvent.setup()
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (String(url).includes('/api/proxy/mihomo')) {
      return {
        data: {
          success: true,
          data: { ...settings, controller_url: 'http://127.0.0.1:9090' },
        },
      }
    }
    return { data: { success: true, data: clusterFixture() } }
  })
  renderQuery(
    <MihomoSettingsDialog open onOpenChange={() => {}} onSaved={() => {}} />
  )
  const dialog = await screen.findByRole('dialog', {
    name: 'Proxy engine settings',
  })
  await user.click(within(dialog).getByRole('tab', { name: 'External engine' }))
  const sync = await within(dialog).findByRole('button', {
    name: 'Sync nodes',
  })
  expect(within(dialog).getByLabelText('Controller URL')).toHaveValue(
    'http://127.0.0.1:9090'
  )
  expect(sync).toBeEnabled()
  const port = within(dialog).getByLabelText('Listener port base')
  await user.clear(port)
  await user.type(port, '17891')
  expect(sync).toBeDisabled()
})

test('the subscriptions list renders the master tag first and marks the local instance', async () => {
  const nodes = [
    {
      name: 'alpha',
      domain: '',
      online: true,
      is_master: false,
      is_local: true,
      status: 'ready' as const,
      applied: 1,
    },
    {
      name: 'zulu',
      domain: '',
      online: true,
      is_master: true,
      is_local: false,
      status: 'ready' as const,
      applied: 1,
    },
  ]
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (String(url).includes('/api/proxy/cluster')) {
      return {
        data: { success: true, data: { local_enabled: true, nodes } },
      }
    }
    return { data: { success: true, data: settings } }
  })
  renderQuery(
    <MihomoSettingsDialog open onOpenChange={() => {}} onSaved={() => {}} />
  )
  const dialog = await screen.findByRole('dialog', {
    name: 'Proxy engine settings',
  })
  const rows = await within(dialog).findAllByRole('row')
  expect(rows[1]).toHaveTextContent('zulu')
  expect(rows[1]).toHaveTextContent('Master')
  expect(rows[2]).toHaveTextContent('alpha')
  expect(rows[2]).toHaveTextContent('Local')
})

test('skipped nodes are named with their reason in the instance table', async () => {
  const nodes = [
    {
      name: 'hk-1',
      domain: '',
      online: true,
      is_master: false,
      is_local: false,
      status: 'ready' as const,
      applied: 1,
      skipped: [{ code: 'node_invalid', node: 'node:7' }],
    },
  ]
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (String(url).includes('/api/proxy/cluster')) {
      return {
        data: { success: true, data: { local_enabled: true, nodes } },
      }
    }
    return { data: { success: true, data: settings } }
  })
  renderQuery(
    <MihomoSettingsDialog open onOpenChange={() => {}} onSaved={() => {}} />
  )
  const dialog = await screen.findByRole('dialog', {
    name: 'Proxy engine settings',
  })
  expect(await within(dialog).findByText(/node:7/)).toBeVisible()
})

test('an unresponsive instance surfaces a reason and a retry button in the subscriptions status row', async () => {
  const nodes = [
    {
      name: 'hk-1',
      domain: '',
      online: true,
      is_master: false,
      is_local: true,
      status: 'unresponsive' as const,
      applied: 0,
    },
  ]
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (String(url).includes('/api/proxy/cluster')) {
      return {
        data: { success: true, data: { local_enabled: true, nodes } },
      }
    }
    return { data: { success: true, data: settings } }
  })
  const onOpen = vi.fn()
  renderQuery(<ProxyClusterEngineRow externalEngine={false} onOpen={onOpen} />)
  expect(
    await screen.findByText(/Instance stopped reporting progress/)
  ).toBeVisible()
  expect(screen.getByRole('button', { name: 'Retry' })).toBeVisible()
  expect(clusterStatusRowReason(nodes)?.code).toBe('unresponsive')
})

test('the subscription nodes engine status row offers enable when disabled and opens the dialog', async () => {
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (String(url).includes('/api/proxy/cluster')) {
      return {
        data: {
          success: true,
          data: { local_enabled: false, nodes: clusterFixture().nodes },
        },
      }
    }
    return { data: { success: true, data: settings } }
  })
  const user = userEvent.setup()
  const onOpen = vi.fn()
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true, data: clusterFixture() } })
  renderQuery(<ProxyClusterEngineRow externalEngine={false} onOpen={onOpen} />)
  expect(
    await screen.findByText(
      'Nodes need the cluster engine before they can be used.'
    )
  ).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Enable' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/proxy/cluster/mihomo',
      { enabled: true },
      expect.objectContaining({ signal: expect.any(AbortSignal) })
    )
  )
  await user.click(screen.getByRole('button', { name: 'Engine settings' }))
  expect(onOpen).toHaveBeenCalledTimes(1)
})

test('polling refreshes while a deployment is pending and stops once every instance is ready', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const pendingCluster: ProxyCluster = {
    local_enabled: true,
    nodes: [
      {
        name: 'hk-1',
        domain: '',
        online: true,
        is_master: false,
        is_local: false,
        status: 'pending',
        phase: 'starting',
        applied: 0,
      },
    ],
  }
  let calls = 0
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (String(url).includes('/api/proxy/cluster')) {
      calls += 1
      return {
        data: {
          success: true,
          data: calls >= 3 ? clusterFixture() : pendingCluster,
        },
      }
    }
    return { data: { success: true, data: settings } }
  })
  renderQuery(
    <MihomoSettingsDialog open onOpenChange={() => {}} onSaved={() => {}} />
  )
  await act(async () => {
    await vi.advanceTimersByTimeAsync(2500)
  })
  const dialog = screen.getByRole('dialog', { name: 'Proxy engine settings' })
  await within(dialog).findByText('Ready 1 / 3')
  const afterReady = calls
  await act(async () => {
    await vi.advanceTimersByTimeAsync(4500)
  })
  expect(calls).toBe(afterReady)
})

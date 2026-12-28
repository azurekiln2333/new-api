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
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { downloadBlob } from '@/lib/download'
import { createAppQueryClient } from '@/lib/query-client'
import { useAuthStore } from '@/stores/auth-store'

import {
  batchCreateProxies,
  batchDeleteProxies,
  checkProxyQuality,
  deleteProxy,
  exportProxies,
  getMihomoSettings,
  getProxy,
  getProxies,
  getProxyNodes,
  getProxySubscriptions,
  importClash,
  importProxies,
  saveMihomoSettings,
  saveProxy,
  setProxyNodeEnabled,
  synchronizeMihomo,
  testProxy,
} from '../../api'
import { Proxies } from '../../index'
import type { ProxyAction, ProxyInput } from '../../types'

vi.mock('@/lib/download', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/download')>()),
  downloadBlob: vi.fn(),
}))

const clients: QueryClient[] = []
const proxy = {
  id: 7,
  name: 'Synthetic proxy',
  protocol: 'http',
  host: 'proxy.invalid',
  port: 8080,
  status: 'active',
  expires_at: 0,
  expiry_warn_days: 7,
  expiring_soon: false,
  fallback_mode: 'none',
  backup_proxy_id: null,
  node_id: null,
  bound_account_count: 0,
  username_configured: true,
  password_configured: true,
  credentials_masked: { username: 'set', password: 'set' },
  selectable: true,
  availability: 'ready',
  sync_status: '',
  last_latency_ms: 42,
  last_exit_ip: '203.0.113.7',
  last_country: 'Synthetic',
  last_country_code: '',
  last_region: '',
  last_city: '',
  last_checked_at: 1_700_000_000,
  last_probe_status: 'pass',
  created_time: 1,
  updated_time: 1,
}
const syntheticNode = {
  id: 11,
  name: 'SS synthetic',
  type: 'ss',
  server: 'node.invalid',
  port: 443,
  supported: true,
  enabled: false,
  sync_status: 'disabled',
  listener_port: null as number | null,
}
const mihomoSettings = {
  controller_url: '',
  listen_host: 'mihomo',
  port_base: 17890,
  secret_configured: false,
}
const proxyCluster = {
  local_enabled: false,
  nodes: [
    {
      name: 'hk-1',
      domain: 'hk-1.example.invalid',
      online: true,
      status: 'ready' as const,
      applied: 2,
    },
    {
      name: 'us-1',
      domain: '',
      online: false,
      status: 'failed' as const,
      applied: 0,
    },
  ],
}
const qualityResult = {
  proxy_id: 7,
  exit_ip: '203.0.113.7',
  country: 'Synthetic',
  score: 78,
  grade: 'B',
  passed_count: 1,
  warn_count: 0,
  failed_count: 1,
  challenge_count: 0,
  checked_at: 1,
  items: [
    {
      target: 'openai',
      status: 'fail',
      http_status: 403,
      latency_ms: 0,
      error_class: 'upstream',
    },
  ],
}

function signIn(role = 100, sid = 'proxy-ui-session'): void {
  useAuthStore.getState().auth.setBundle({
    access_token: 'synthetic-browser-access',
    token_type: 'Bearer',
    access_expires_at: 2100000000,
    user: { id: 1, username: 'root', role },
    session: {
      sid,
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

function setup(
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
): ReturnType<typeof userEvent.setup> {
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <Proxies />
    </QueryClientProvider>
  )
  return userEvent.setup()
}

beforeEach(() => {
  signIn()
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
      return { data: { success: true, data: mihomoSettings } }
    }
    if (path.includes('/api/proxy/cluster')) {
      return { data: { success: true, data: proxyCluster } }
    }
    if (path.includes('/egress/')) {
      return { data: { success: true, data: { items: [], total: 0 } } }
    }
    if (path.includes('/nodes')) {
      return {
        data: { success: true, data: { items: [syntheticNode], total: 1 } },
      }
    }
    if (path.includes('/subscriptions')) {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                id: 3,
                name: 'Synthetic subscription',
                source: 'file',
                node_count: 1,
                groups: [],
              },
            ],
            total: 1,
          },
        },
      }
    }
    if (/\/api\/proxy\/\d+$/.test(path)) {
      return { data: { success: true, data: proxy } }
    }
    return {
      data: {
        success: true,
        data: { items: [proxy], total: 1, page: 1, page_size: 20 },
      },
    }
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
    if (path.endsWith('/test')) {
      return {
        data: {
          success: true,
          data: {
            success: true,
            latency_ms: 65,
            exit_ip: '203.0.113.7',
            country: 'Synthetic',
            checked_at: 1_700_000_100,
          },
        },
      }
    }
    if (path.endsWith('/quality')) {
      return { data: { success: true, data: qualityResult } }
    }
    if (path.endsWith('/enable')) {
      return { data: { success: true, data: syntheticNode } }
    }
    if (path.endsWith('/nodes/batch-enable')) {
      return { data: { success: true, data: { failures: [] } } }
    }
    if (path.endsWith('/subscriptions/import')) {
      if ((data as { preview?: boolean }).preview) {
        return {
          data: {
            success: true,
            data: {
              nodes: 1,
              unsupported: [],
              group_plan: [],
              unsupported_groups: [],
            },
          },
        }
      }
      return {
        data: {
          success: true,
          data: { subscription_id: 3, created: 1, updated: 0, unsupported: [] },
        },
      }
    }
    if (path.endsWith('/batch/delete')) {
      return { data: { success: true, data: 1 } }
    }
    if (path.endsWith('/batch/create')) {
      return { data: { success: true, data: { created: 1, skipped: 0 } } }
    }
    if (path.endsWith('/import')) {
      return {
        data: {
          success: true,
          data: { proxy_created: 1, proxy_reused: 0, proxy_failed: 0 },
        },
      }
    }
    return { data: { success: true, data: { enabled: true, applied: 1 } } }
  })
  vi.spyOn(api, 'put').mockImplementation(async (url, body) => {
    if (String(url).endsWith('/mihomo')) {
      return { data: { success: true, data: mihomoSettings } }
    }
    if (String(url) === '/api/proxy/cluster/mihomo') {
      const enabled = (body as { enabled?: boolean }).enabled === true
      return {
        data: {
          success: true,
          data: { ...proxyCluster, local_enabled: enabled },
        },
      }
    }
    return { data: { success: true, data: proxy } }
  })
  vi.spyOn(api, 'delete').mockResolvedValue({ data: { success: true } })
})

afterEach(() => {
  cleanup()
  for (const client of clients) client.clear()
  clients.length = 0
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

/** Changes one answer of the stubbed server; other requests are unchanged. */
function stubGet(matches: (path: string) => boolean, data: unknown): void {
  const reply = vi.mocked(api.get).getMockImplementation()
  if (!reply) throw new Error('Proxy API fixture is not initialized')
  vi.mocked(api.get).mockImplementation(async (url, options) =>
    matches(String(url))
      ? { data: { success: true, data } }
      : reply(url, options)
  )
}

async function chooseMore(
  user: ReturnType<typeof userEvent.setup>,
  item: string
): Promise<void> {
  await user.click(screen.getByRole('button', { name: 'More' }))
  await user.click(await screen.findByRole('menuitem', { name: item }))
}

async function openEngineSettings(
  user: ReturnType<typeof userEvent.setup>
): Promise<HTMLElement> {
  await screen.findByText('Synthetic proxy')
  await chooseMore(user, 'Proxy engine settings')
  return screen.findByRole('dialog', { name: 'Proxy engine settings' })
}

async function openSubscriptionNodes(
  user: ReturnType<typeof userEvent.setup>
): Promise<void> {
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('tab', { name: /^Subscription nodes/ }))
  await screen.findByText('SS synthetic')
}

function expectNoVerification(): void {
  expect(
    screen.queryByRole('dialog', { name: 'Security verification' })
  ).not.toBeInTheDocument()
  expect(
    vi.mocked(api.post).mock.calls.filter(([url]) => url === '/api/verify')
  ).toHaveLength(0)
}

test('proxy client preserves CRUD, actions, pagination, subscriptions and mihomo contracts', async () => {
  const signal = new AbortController().signal
  const proof = 'synthetic-bound-proof'
  const actions: ProxyAction[] = ['create', 'update', 'delete']
  const clearUsername: ProxyInput = { username: '', clear_username: true }
  const put = vi.mocked(api.put)
  expect(actions).toEqual(['create', 'update', 'delete'])
  expect(clearUsername.clear_username).toBe(true)

  await getProxies(
    {
      p: 2,
      page_size: 25,
      keyword: 'synthetic',
      protocol: 'socks5',
      status: 'active',
    },
    signal
  )
  expect(api.get).toHaveBeenCalledWith(
    '/api/proxy/',
    expect.objectContaining({
      params: {
        p: 2,
        page_size: 25,
        keyword: 'synthetic',
        protocol: 'socks5',
        status: 'active',
      },
      signal,
      disableDuplicate: true,
    })
  )
  await getProxy(7, signal)
  expect(api.get).toHaveBeenCalledWith(
    '/api/proxy/7',
    expect.objectContaining({ signal, disableDuplicate: true })
  )
  await saveProxy(7, clearUsername, proof, signal)
  expect(put).toHaveBeenCalledWith(
    '/api/proxy/7',
    { username: '' },
    expect.objectContaining({
      signal,
      singleUseAuthorization: true,
      headers: { 'X-Security-Proof': proof },
    })
  )
  expect(put.mock.calls.at(-1)?.[1]).not.toHaveProperty('clear_username')
  await deleteProxy(7, proof, signal)
  expect(api.delete).toHaveBeenCalledWith(
    '/api/proxy/7',
    expect.objectContaining({
      signal,
      singleUseAuthorization: true,
      headers: { 'X-Security-Proof': proof },
    })
  )
  await batchCreateProxies('http://user:pass@proxy.invalid:8080', proof, signal)
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/batch/create',
    { data: 'http://user:pass@proxy.invalid:8080' },
    expect.objectContaining({
      singleUseAuthorization: true,
      headers: { 'X-Security-Proof': proof },
    })
  )
  await batchDeleteProxies([7, 9], proof, signal)
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/batch/delete',
    { ids: [7, 9] },
    expect.objectContaining({
      singleUseAuthorization: true,
      headers: { 'X-Security-Proof': proof },
    })
  )
  await testProxy(7, signal)
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/7/test',
    {},
    expect.not.objectContaining({
      singleUseAuthorization: true,
      headers: { 'X-Security-Proof': proof },
    })
  )
  await checkProxyQuality(7, signal)
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/7/quality',
    {},
    expect.not.objectContaining({
      singleUseAuthorization: true,
      headers: { 'X-Security-Proof': proof },
    })
  )
  await getProxySubscriptions(2, signal)
  expect(api.get).toHaveBeenCalledWith(
    '/api/proxy/subscriptions',
    expect.objectContaining({
      params: { p: 2, page_size: 100 },
      signal,
      disableDuplicate: true,
    })
  )
  await getProxyNodes(3, 4, signal)
  expect(api.get).toHaveBeenCalledWith(
    '/api/proxy/subscriptions/3/nodes',
    expect.objectContaining({
      params: { p: 4, page_size: 100 },
      signal,
      disableDuplicate: true,
    })
  )
  await getMihomoSettings(signal)
  expect(api.get).toHaveBeenCalledWith(
    '/api/proxy/mihomo',
    expect.objectContaining({ signal, disableDuplicate: true })
  )
  await importClash(
    {
      name: 'Synthetic subscription',
      source: 'url',
      url: 'https://subscription.invalid/synthetic',
    },
    signal
  )
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/subscriptions/import',
    expect.objectContaining({ name: 'Synthetic subscription' }),
    { signal }
  )
  await setProxyNodeEnabled(11, false, signal)
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/nodes/11/enable',
    { enabled: false },
    { signal }
  )
  await saveMihomoSettings(
    {
      controller_url: '',
      listen_host: 'mihomo',
      port_base: 17890,
      clear_secret: true,
    },
    proof,
    signal
  )
  expect(api.put).toHaveBeenCalledWith(
    '/api/proxy/mihomo',
    expect.objectContaining({ clear_secret: true }),
    expect.objectContaining({
      singleUseAuthorization: true,
      headers: { 'X-Security-Proof': proof },
    })
  )
  await synchronizeMihomo(signal)
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/mihomo/sync',
    {},
    expect.not.objectContaining({
      singleUseAuthorization: true,
      headers: { 'X-Security-Proof': proof },
    })
  )
})

test('proxy-only DataPayload import and raw attachment export preserve wire values', async () => {
  const signal = new AbortController().signal
  const proof = 'synthetic-bound-proof'
  const payload = {
    type: 'sub2api-data' as const,
    version: 1 as const,
    exported_at: '2026-12-12T00:00:00Z',
    proxies: [
      {
        proxy_key: 'synthetic-key',
        name: 'Synthetic',
        protocol: 'http' as const,
        host: 'proxy.invalid',
        port: 8080,
        username: 'synthetic-user',
        password: 'synthetic-password',
        status: 'active' as const,
      },
    ],
    accounts: [] as [],
  }
  await importProxies(payload, proof, signal)
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/import',
    payload,
    expect.objectContaining({
      singleUseAuthorization: true,
      headers: { 'X-Security-Proof': proof },
    })
  )
  const rawBundle = new Blob([JSON.stringify(payload)], {
    type: 'application/json',
  })
  vi.mocked(api.post).mockResolvedValueOnce({
    data: rawBundle,
    headers: {
      'content-disposition': 'attachment; filename="synthetic-proxies.json"',
    },
  })
  await exportProxies([7], proof, signal)
  expect(api.post).toHaveBeenLastCalledWith(
    '/api/proxy/export',
    { ids: [7] },
    expect.objectContaining({
      responseType: 'blob',
      singleUseAuthorization: true,
      headers: { 'X-Security-Proof': proof },
      signal,
    })
  )
  expect(downloadBlob).toHaveBeenCalledWith('synthetic-proxies.json', rawBundle)
})

test('the tabs count proxies and nodes, and exits only once they are loaded', async () => {
  setup()
  await screen.findByText('Synthetic proxy')
  expect(
    screen.getByRole('heading', { name: 'Proxy management' })
  ).toBeVisible()
  expect(screen.getByRole('tab', { name: 'Proxies 1' })).toBeVisible()
  expect(
    await screen.findByRole('tab', { name: 'Subscription nodes 1' })
  ).toBeVisible()
  expect(
    await screen.findByRole('tab', { name: 'IP / Egress 0' })
  ).toBeVisible()
})

test('the details show masked credentials and the last test', async () => {
  const user = setup()
  await screen.findByText('Synthetic proxy')
  await user.click(
    screen.getByRole('button', { name: 'Details Synthetic proxy' })
  )
  const details = await screen.findByRole('dialog', { name: 'Proxy details' })
  expect(within(details).getByText('proxy.invalid:8080')).toBeVisible()
  expect(within(details).getAllByText('Configured')).toHaveLength(2)
  expect(within(details).getByText('42 ms')).toBeVisible()
  expect(
    within(details).getByRole('button', { name: 'Copy proxy address' })
  ).toBeVisible()
  // Values that are not known are left out instead of shown as a dash.
  expect(within(details).queryByText('Failure reason')).not.toBeInTheDocument()
  expect(details).not.toHaveTextContent('—')
})

test('edit retains write-only credentials and saves from the browser session', async () => {
  const user = setup()
  const put = vi.mocked(api.put)
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('button', { name: 'Edit Synthetic proxy' }))
  const editor = await screen.findByRole('dialog', { name: 'Edit proxy' })
  await user.clear(within(editor).getByLabelText('Name'))
  await user.type(within(editor).getByLabelText('Name'), 'Renamed proxy')
  await user.click(within(editor).getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/proxy/7',
      expect.objectContaining({ name: 'Renamed proxy' }),
      { signal: expect.any(AbortSignal) }
    )
  )
  expect(put.mock.calls.at(-1)?.[1]).not.toHaveProperty('username')
  expect(put.mock.calls.at(-1)?.[1]).not.toHaveProperty('password')
  expectNoVerification()
})

test('non-root does not fetch inventory and demotion discards a credential draft', async () => {
  signIn(10)
  const user = setup()
  expect(
    screen.queryByRole('heading', { name: 'Proxy management' })
  ).not.toBeInTheDocument()
  expect(api.get).not.toHaveBeenCalled()
  act(() => signIn())
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('button', { name: 'Edit Synthetic proxy' }))
  const editor = await screen.findByRole('dialog', { name: 'Edit proxy' })
  await user.type(
    within(editor).getByLabelText('Proxy password'),
    'synthetic-unsaved-secret'
  )
  act(() => signIn(1))
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(document.body).not.toHaveTextContent('synthetic-unsaved-secret')
})

test('subscription inventory remains available without a proxy engine', async () => {
  const user = setup()
  await openSubscriptionNodes(user)
  expect(screen.queryByText('mihomo is not enabled')).not.toBeInTheDocument()
  expect(
    screen.getByRole('switch', { name: 'Enable SS synthetic' })
  ).toHaveAttribute('aria-disabled', 'true')

  await chooseMore(user, 'Proxy engine settings')
  const settings = await screen.findByRole('dialog', {
    name: 'Proxy engine settings',
  })
  await user.click(
    within(settings).getByRole('tab', { name: 'External engine' })
  )
  expect(await within(settings).findByLabelText('Listener host')).toHaveValue(
    'mihomo'
  )
  expect(settings).not.toHaveTextContent(/mihomo|clash/i)
  await user.click(within(settings).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Proxy engine settings' })
    ).not.toBeInTheDocument()
  )
})

test('the engine dialog shows deployment notices only when the server reports a cluster state', async () => {
  stubGet((path) => path === '/api/proxy/cluster', {
    local_enabled: true,
    nodes: [],
  })
  const settings = await openEngineSettings(setup())
  expect(within(settings).getByText('No instances reported yet.')).toBeVisible()
  expect(
    within(settings).getByRole('button', { name: 'Disable cluster engine' })
  ).toBeVisible()
})

test('a failed save retains the unsaved form and allows another attempt', async () => {
  const user = setup()
  const put = vi.mocked(api.put)
  put.mockRejectedValueOnce(new Error('proxy storage unavailable'))
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('button', { name: 'Edit Synthetic proxy' }))
  const editor = await screen.findByRole('dialog', { name: 'Edit proxy' })
  await user.type(
    within(editor).getByLabelText('Proxy password'),
    'synthetic-new-secret'
  )
  await user.click(within(editor).getByRole('button', { name: 'Save changes' }))
  expect(await within(editor).findByRole('alert')).toBeVisible()
  expect(within(editor).getByLabelText('Proxy password')).toHaveValue(
    'synthetic-new-secret'
  )
  await user.click(within(editor).getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
  expect(put.mock.calls[1]?.[1]).toMatchObject({
    password: 'synthetic-new-secret',
  })
  expectNoVerification()
})

test('actor change aborts an in-flight write and ignores its late response', async () => {
  const user = setup()
  let complete!: (value: {
    data: { success: boolean; data: typeof proxy }
  }) => void
  vi.mocked(api.put).mockImplementation(
    () =>
      new Promise((resolve) => {
        complete = resolve
      })
  )
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('button', { name: 'Edit Synthetic proxy' }))
  const editor = await screen.findByRole('dialog', { name: 'Edit proxy' })
  await user.click(within(editor).getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
  const signal = vi.mocked(api.put).mock.calls[0][2]?.signal
  act(() => signIn(100, 'proxy-ui-replacement-session'))
  await waitFor(() => expect(signal?.aborted).toBe(true))
  await user.click(await screen.findByRole('button', { name: 'Create proxy' }))
  const replacement = await screen.findByRole('dialog', {
    name: 'Create proxy',
  })
  await user.type(within(replacement).getByLabelText('Name'), 'Keep this draft')
  await act(async () => {
    complete({ data: { success: true, data: proxy } })
  })
  expect(within(replacement).getByLabelText('Name')).toHaveValue(
    'Keep this draft'
  )
})

test('a test shows its result in the row and needs no step-up proof', async () => {
  const user = setup()
  await screen.findByText('Synthetic proxy')
  const row = within(screen.getByRole('row', { name: /Synthetic proxy/ }))
  const result = () => row.getByTitle(/^Last checked/)
  expect(row.getByText('Available')).toBeVisible()
  expect(result()).toHaveTextContent('42 ms · Synthetic')
  await user.click(row.getByRole('button', { name: 'Test Synthetic proxy' }))
  await waitFor(() => expect(result()).toHaveTextContent('65 ms · Synthetic'))
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/7/test',
    {},
    { signal: expect.any(AbortSignal) }
  )
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  expectNoVerification()
})

test('a quality check starts from the row, reports in the details and survives closing them', async () => {
  const reply = vi.mocked(api.post).getMockImplementation()
  if (!reply) throw new Error('Proxy API fixture is not initialized')
  let finish!: () => void
  const checked = new Promise<void>((resolve) => {
    finish = resolve
  })
  vi.mocked(api.post).mockImplementation(async (url, data, options) => {
    if (String(url).endsWith('/quality')) await checked
    return reply(url, data, options)
  })
  const user = setup()
  await screen.findByText('Synthetic proxy')
  const start = () =>
    screen.getByRole('button', { name: 'Check quality Synthetic proxy' })
  await user.click(start())
  const details = await screen.findByRole('dialog', { name: 'Proxy details' })
  expect(
    within(details).getByRole('button', { name: 'Checking...' })
  ).toBeDisabled()
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/7/quality',
    {},
    { signal: expect.any(AbortSignal) }
  )
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(start()).toHaveAttribute('aria-disabled', 'true')

  act(() => finish())
  await waitFor(() => expect(start()).not.toHaveAttribute('aria-disabled'))
  await user.click(
    screen.getByRole('button', { name: 'Details Synthetic proxy' })
  )
  const quality = within(
    within(
      await screen.findByRole('dialog', { name: 'Proxy details' })
    ).getByRole('region', { name: 'Proxy quality' })
  )
  expect(quality.getByText('B', { exact: true })).toBeVisible()
  expect(quality.getByText('openai')).toBeVisible()
  expectNoVerification()
})

test('a failed test keeps its reason in the row with a retry that runs again', async () => {
  const reply = vi.mocked(api.post).getMockImplementation()
  if (!reply) throw new Error('Proxy API fixture is not initialized')
  let attempts = 0
  vi.mocked(api.post).mockImplementation(async (url, data, options) => {
    if (String(url) !== '/api/proxy/7/test') return reply(url, data, options)
    attempts += 1
    if (attempts === 1) {
      return {
        data: {
          success: true,
          data: {
            success: false,
            failure_class: 'timeout',
            checked_at: 1_700_000_100,
          },
        },
      }
    }
    throw {
      isAxiosError: true,
      response: {
        status: 502,
        data: { success: false, message: 'Bad gateway' },
      },
    }
  })
  const user = setup()
  await screen.findByText('Synthetic proxy')
  const row = within(screen.getByRole('row', { name: /Synthetic proxy/ }))
  await user.click(row.getByRole('button', { name: 'Test Synthetic proxy' }))
  expect(await row.findByText('Test failed')).toBeVisible()
  expect(row.getByText('Connection timed out')).toBeVisible()
  expect(row.queryByText('42 ms · Synthetic')).not.toBeInTheDocument()

  await user.click(row.getByRole('button', { name: 'Retry Synthetic proxy' }))
  expect(await row.findByText('Bad gateway')).toBeVisible()
  expect(attempts).toBe(2)
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
})

test('the list leaves engine listeners to the server and sorts, filters and tests every proxy', async () => {
  const rows = [
    { ...proxy, id: 9, name: 'Proxy 10', last_latency_ms: 20 },
    { ...proxy, id: 10, name: 'Proxy 2', last_latency_ms: 120 },
    {
      ...proxy,
      id: 11,
      name: 'Proxy 3',
      protocol: 'socks5',
      last_probe_status: 'dns',
      bound_account_count: 4,
    },
    {
      ...proxy,
      id: 12,
      name: 'Proxy 4',
      selectable: false,
      availability: 'expired',
    },
  ]
  stubGet((path) => path === '/api/proxy/', { items: rows, total: 4 })
  const user = setup()
  await screen.findByText('Proxy 10')
  expect(api.get).toHaveBeenCalledWith(
    '/api/proxy/',
    expect.objectContaining({
      params: { p: 1, page_size: 100, exclude_nodes: true },
    })
  )
  const names = () =>
    screen
      .getAllByRole('button', { name: /^Details / })
      .map((button) => button.textContent)
  const sortBy = async (option: string) => {
    await user.click(screen.getByRole('combobox', { name: 'Sort' }))
    await user.click(await screen.findByRole('option', { name: option }))
  }
  expect(names()).toEqual(['Proxy 2', 'Proxy 3', 'Proxy 4', 'Proxy 10'])
  await sortBy('Sort: Latency')
  await waitFor(() =>
    expect(names().slice(0, 2)).toEqual(['Proxy 10', 'Proxy 4'])
  )
  await sortBy('Sort: Bound accounts')
  await waitFor(() => expect(names()[0]).toBe('Proxy 3'))
  expect(screen.getByText('DNS failed')).toBeVisible()
  // An expired proxy, or one that accounts still use, says why not.
  expect(
    screen.getByRole('button', { name: 'Test Proxy 4' })
  ).toHaveAccessibleDescription('Expired')
  await user.click(screen.getByRole('button', { name: 'Actions for Proxy 3' }))
  expect(
    await screen.findByRole('menuitem', { name: /^Delete Proxy 3/ })
  ).toHaveAttribute('aria-disabled', 'true')
  expect(
    screen.getByText(
      'This proxy cannot be deleted while it is used by accounts or backups.'
    )
  ).toBeVisible()
  await user.keyboard('{Escape}')

  await user.type(
    screen.getByPlaceholderText('Search name or address'),
    'proxy 1'
  )
  await waitFor(() => expect(names()).toEqual(['Proxy 10']))
  await user.click(screen.getByRole('button', { name: 'Test all' }))
  expect(
    await screen.findByText('Test all finished: 3 passed, 0 failed')
  ).toBeVisible()
  const tested = vi
    .mocked(api.post)
    .mock.calls.map(([url]) => String(url))
    .filter((url) => url.endsWith('/test'))
  expect(tested.sort()).toEqual([
    '/api/proxy/10/test',
    '/api/proxy/11/test',
    '/api/proxy/9/test',
  ])
})

test('selected proxies are exported and deleted from the filter bar', async () => {
  const user = setup()
  await screen.findByText('Synthetic proxy')
  await user.click(
    screen.getByRole('checkbox', { name: 'Select proxy Synthetic proxy' })
  )
  const bar = within(screen.getByRole('region', { name: 'Proxy filters' }))
  expect(
    bar.queryByPlaceholderText('Search name or address')
  ).not.toBeInTheDocument()
  expect(
    bar.getByRole('button', { name: 'Copy selected proxies' })
  ).toHaveTextContent('Copy')
  expect(
    bar.getByRole('button', { name: 'Export selected proxies' })
  ).toHaveTextContent('Export')
  await user.click(bar.getByRole('button', { name: 'Delete selected proxies' }))
  const confirm = await screen.findByRole('alertdialog', {
    name: 'Delete 1 proxies?',
  })
  await user.click(within(confirm).getByRole('button', { name: 'Delete' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/proxy/batch/delete',
      { ids: [7] },
      { signal: expect.any(AbortSignal) }
    )
  )
  expect(
    await bar.findByPlaceholderText('Search name or address')
  ).toBeVisible()
  expectNoVerification()
})

test('a proxy is deleted after a confirmation that keeps a refusal in view', async () => {
  vi.mocked(api.delete).mockRejectedValueOnce({
    response: {
      status: 409,
      data: {
        success: false,
        message: 'Proxy is in use by accounts or other proxies',
      },
    },
  })
  const user = setup()
  await screen.findByText('Synthetic proxy')
  await user.click(
    screen.getByRole('button', { name: 'Actions for Synthetic proxy' })
  )
  await user.click(
    await screen.findByRole('menuitem', { name: 'Delete Synthetic proxy' })
  )
  const confirm = await screen.findByRole('alertdialog', {
    name: 'Delete proxy Synthetic proxy?',
  })
  await user.click(within(confirm).getByRole('button', { name: 'Delete' }))
  expect(await within(confirm).findByRole('alert')).toHaveTextContent(
    'Proxy is in use by accounts or other proxies'
  )
  await user.click(within(confirm).getByRole('button', { name: 'Delete' }))
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(api.delete).toHaveBeenLastCalledWith('/api/proxy/7', {
    signal: expect.any(AbortSignal),
  })
  expectNoVerification()
})

test('an empty or unreadable list says so and offers the next step', async () => {
  stubGet((path) => path === '/api/proxy/', { items: [], total: 0 })
  const user = setup()
  expect(await screen.findByText('No proxies found')).toBeVisible()
  await user.click(screen.getAllByRole('button', { name: 'Create proxy' })[1])
  expect(
    await screen.findByRole('dialog', { name: 'Create proxy' })
  ).toBeVisible()

  cleanup()
  const reply = vi.mocked(api.get).getMockImplementation()
  let failing = true
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    if (failing && String(url) === '/api/proxy/') throw new Error('offline')
    return reply?.(url, options)
  })
  const again = setup()
  expect(await screen.findByText('Failed to load proxies')).toBeVisible()
  failing = false
  await again.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('No proxies found')).toBeVisible()
})

test('a server failure keeps the list page open with its reason and a retry', async () => {
  const reply = vi.mocked(api.get).getMockImplementation()
  let failing = true
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    if (failing && String(url) === '/api/proxy/') {
      throw Object.assign(new Error('Request failed'), {
        isAxiosError: true,
        response: {
          status: 500,
          data: { success: false, message: 'Please try again later.' },
        },
      })
    }
    return reply?.(url, options)
  })
  const leavePage = vi.fn()
  const notify = vi.spyOn(toast, 'error')
  const user = setup(createAppQueryClient(leavePage))
  expect(await screen.findByText('Failed to load proxies')).toBeVisible()
  expect(screen.getByText('Please try again later.')).toBeVisible()
  expect(leavePage).not.toHaveBeenCalled()
  expect(notify).not.toHaveBeenCalled()

  failing = false
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('Synthetic proxy')).toBeVisible()
})

test('enabled mihomo node can be disabled after controller settings are empty', async () => {
  stubGet((path) => path.endsWith('/nodes'), {
    items: [
      {
        ...syntheticNode,
        supported: false,
        enabled: true,
        sync_status: 'pending',
        listener_port: 17890,
      },
    ],
    total: 1,
  })
  const user = setup()
  await openSubscriptionNodes(user)
  await user.click(screen.getByRole('switch', { name: 'Disable SS synthetic' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/proxy/nodes/11/enable',
      { enabled: false },
      { signal: expect.any(AbortSignal) }
    )
  )
  expectNoVerification()
})

test('node enable failure uses the neutral engine-disabled message in its row', async () => {
  stubGet((path) => path === '/api/proxy/mihomo', {
    ...mihomoSettings,
    controller_url: 'http://127.0.0.1:9090',
  })
  const reply = vi.mocked(api.post).getMockImplementation()
  if (!reply) throw new Error('Proxy API fixture is not initialized')
  vi.mocked(api.post).mockImplementation(async (url, data, options) => {
    if (String(url) !== '/api/proxy/nodes/11/enable') {
      return reply(url, data, options)
    }
    throw {
      isAxiosError: true,
      response: {
        status: 409,
        data: {
          success: false,
          message: 'mihomo is not enabled',
          message_key: 'mihomo is not enabled',
        },
      },
    }
  })
  const user = setup()
  await openSubscriptionNodes(user)
  await user.click(screen.getByRole('switch', { name: 'Enable SS synthetic' }))
  const row = screen.getByRole('row', { name: /SS synthetic/ })
  expect(
    await within(row).findByText('Proxy engine is not enabled')
  ).toBeVisible()
  expect(row).not.toHaveTextContent(/mihomo/i)
})

test('an imported subscription opens, and its nodes are enabled in the background', async () => {
  stubGet((path) => path === '/api/proxy/mihomo', {
    ...mihomoSettings,
    controller_url: 'http://127.0.0.1:9090',
  })
  stubGet((path) => path.endsWith('/nodes'), {
    items: [
      syntheticNode,
      { ...syntheticNode, id: 12, name: 'Running', enabled: true },
      { ...syntheticNode, id: 13, name: 'Unknown', supported: false },
    ],
    total: 3,
  })
  const reply = vi.mocked(api.post).getMockImplementation()
  if (!reply) throw new Error('Proxy API fixture is not initialized')
  let finish!: () => void
  const enabled = new Promise<void>((resolve) => {
    finish = resolve
  })
  vi.mocked(api.post).mockImplementation(async (url, data, options) => {
    if (String(url).endsWith('/batch-enable')) await enabled
    return reply(url, data, options)
  })
  const user = setup()
  await screen.findByText('Synthetic proxy')
  await user.click(
    screen.getByRole('button', { name: 'Import node subscription' })
  )
  const dialog = await screen.findByRole('dialog', {
    name: 'Import node subscription',
  })
  await user.type(within(dialog).getByLabelText('Name'), 'Synthetic')
  await user.click(within(dialog).getByLabelText('Paste subscription YAML'))
  await user.paste('proxies: []')
  await user.click(within(dialog).getByRole('button', { name: 'Next' }))
  await user.click(
    await within(dialog).findByRole('button', { name: 'Import' })
  )

  expect(await screen.findByText('Updating 0 of 1')).toBeVisible()
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  expect(
    screen.getByRole('tab', { name: /^Subscription nodes/ })
  ).toHaveAttribute('aria-selected', 'true')
  expect(api.post).toHaveBeenLastCalledWith(
    '/api/proxy/nodes/batch-enable',
    { ids: [11], enabled: true },
    { signal: expect.any(AbortSignal) }
  )
  // The work goes on while another tab is open.
  await user.click(screen.getByRole('tab', { name: /^Proxies/ }))
  act(() => finish())
  await user.click(screen.getByRole('tab', { name: /^Subscription nodes/ }))
  expect(await screen.findByText('Completed 1 of 1')).toBeVisible()
  expectNoVerification()
})

test('the engine dialog deploys the managed engine to the cluster from the browser session without a proof', async () => {
  const user = setup()
  const settings = await openEngineSettings(user)
  expect(within(settings).getByText('hk-1')).toBeVisible()
  // The fixture's cluster switch is off, so the panel reports the disabled
  // state; once enabled the offline toggle and per-instance states appear.
  expect(within(settings).queryByText('us-1')).not.toBeInTheDocument()
  expect(within(settings).getByText('2')).toBeVisible()
  await user.click(
    within(settings).getByRole('button', { name: 'Enable cluster engine' })
  )
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith(
      '/api/proxy/cluster/mihomo',
      { enabled: true },
      expect.objectContaining({ signal: expect.anything() })
    )
  )
  const putOptions = vi.mocked(api.put).mock.calls.at(-1)?.[2] as Record<
    string,
    unknown
  >
  expect(putOptions.headers).toBeUndefined()
  expect(api.post).not.toHaveBeenCalledWith(
    '/api/verify',
    expect.anything(),
    expect.anything()
  )
})

test('a failed cluster engine deployment reports its reason in the dialog', async () => {
  vi.mocked(api.put).mockImplementation(async (url) => {
    if (String(url) === '/api/proxy/cluster/mihomo') {
      throw {
        isAxiosError: true,
        response: {
          status: 409,
          data: { success: false, message: 'deployment refused' },
        },
      }
    }
    return { data: { success: true, data: proxy } }
  })
  const user = setup()
  const settings = await openEngineSettings(user)
  await user.click(
    await within(settings).findByRole('button', {
      name: 'Enable cluster engine',
    })
  )
  const error = await within(settings).findByRole('alert')
  expect(error).toHaveTextContent('deployment refused')
  expect(
    within(settings).getByRole('button', { name: 'Enable cluster engine' })
  ).toBeEnabled()
  expect(
    screen.getByRole('dialog', { name: 'Proxy engine settings' })
  ).toBeVisible()
})

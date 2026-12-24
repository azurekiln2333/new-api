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
import { downloadBlob } from '@/lib/download'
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
  last_latency_ms: 0,
  last_exit_ip: '203.0.113.7',
  last_country: 'Synthetic',
  last_country_code: '',
  last_region: '',
  last_city: '',
  last_checked_at: 0,
  last_probe_status: '',
  created_time: 1,
  updated_time: 1,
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

function setup(): ReturnType<typeof userEvent.setup> {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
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
    if (path.includes('/nodes')) {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                id: 11,
                name: 'SS synthetic',
                type: 'ss',
                server: 'node.invalid',
                port: 443,
                supported: true,
                enabled: false,
                sync_status: 'disabled',
                listener_port: null,
              },
            ],
            total: 1,
          },
        },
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
            latency_ms: 0,
            exit_ip: '203.0.113.7',
            country: 'Synthetic',
            checked_at: 1,
          },
        },
      }
    }
    if (path.endsWith('/quality')) {
      return { data: { success: true, data: qualityResult } }
    }
    if (path.endsWith('/enable')) {
      return {
        data: {
          success: true,
          data: {
            id: 11,
            name: 'SS synthetic',
            type: 'ss',
            server: 'node.invalid',
            port: 443,
            supported: true,
            enabled: false,
            sync_status: 'disabled',
            listener_port: null,
          },
        },
      }
    }
    if (path.endsWith('/subscriptions/import')) {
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

async function verifyProxyAction(
  user: ReturnType<typeof userEvent.setup>
): Promise<void> {
  const verification = await screen.findByRole('dialog', {
    name: 'Security verification',
  })
  await user.type(
    within(verification).getByLabelText('Password', {
      exact: true,
      selector: 'input',
    }),
    'synthetic-root-password'
  )
  await user.click(within(verification).getByRole('button', { name: 'Verify' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Security verification' })
    ).not.toBeInTheDocument()
  )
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
    proof,
    signal
  )
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/subscriptions/import',
    expect.objectContaining({ name: 'Synthetic subscription' }),
    expect.objectContaining({
      singleUseAuthorization: true,
      headers: { 'X-Security-Proof': proof },
    })
  )
  await setProxyNodeEnabled(11, false, proof, signal)
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/nodes/11/enable',
    { enabled: false },
    expect.objectContaining({
      singleUseAuthorization: true,
      headers: { 'X-Security-Proof': proof },
    })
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

test('root sees masked proxy details and explicit zero latency', async () => {
  const user = setup()
  await screen.findByText('Synthetic proxy')
  await user.click(
    screen.getByRole('button', { name: 'Details Synthetic proxy' })
  )
  const details = await screen.findByRole('dialog', { name: 'Proxy details' })
  expect(within(details).getByText('proxy.invalid:8080')).toBeVisible()
  expect(within(details).getAllByText('Configured')).toHaveLength(2)
  expect(details).not.toHaveTextContent('synthetic-single-use-proof')
  expect(within(details).getByText('0 ms')).toBeVisible()
})

test('edit retains write-only credentials and uses a single update-bound proof', async () => {
  const user = setup()
  const put = vi.mocked(api.put)
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('button', { name: 'Edit Synthetic proxy' }))
  const editor = await screen.findByRole('dialog', { name: 'Edit proxy' })
  await user.clear(within(editor).getByLabelText('Name'))
  await user.type(within(editor).getByLabelText('Name'), 'Renamed proxy')
  await user.click(within(editor).getByRole('button', { name: 'Save changes' }))
  const verification = await screen.findByRole('dialog', {
    name: 'Security verification',
  })
  expect(put).not.toHaveBeenCalledWith(
    '/api/proxy/7',
    expect.anything(),
    expect.anything()
  )
  await user.type(
    within(verification).getByLabelText('Password', {
      exact: true,
      selector: 'input',
    }),
    'synthetic-root-password'
  )
  await user.click(within(verification).getByRole('button', { name: 'Verify' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/proxy/7',
      expect.objectContaining({ name: 'Renamed proxy' }),
      expect.objectContaining({
        singleUseAuthorization: true,
        headers: { 'X-Security-Proof': 'synthetic-update-proof' },
      })
    )
  )
  expect(put.mock.calls.at(-1)?.[1]).not.toHaveProperty('username')
  expect(put.mock.calls.at(-1)?.[1]).not.toHaveProperty('password')
  expect(api.post).toHaveBeenCalledWith(
    '/api/verify',
    expect.objectContaining({
      scope: 'proxy.manage',
      context: { action: 'update', ids: [7] },
    }),
    expect.anything()
  )
})

test('non-root does not fetch inventory and demotion discards a credential draft', async () => {
  signIn(10)
  const user = setup()
  expect(
    screen.queryByRole('heading', { name: 'Proxies' })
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
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('tab', { name: 'Subscriptions' }))
  await user.click(
    await screen.findByRole('button', {
      name: 'View nodes Synthetic subscription',
    })
  )
  await screen.findByText('SS synthetic')
  expect(screen.queryByText('mihomo is not enabled')).not.toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: 'Proxy engine settings' })
  ).toBeVisible()
  await user.click(
    screen.getByRole('button', { name: 'Proxy engine settings' })
  )
  const settings = await screen.findByRole('dialog', {
    name: 'Proxy engine settings',
  })
  expect(within(settings).getByLabelText('Listener host')).toHaveValue('mihomo')
  expect(settings).not.toHaveTextContent(/mihomo|clash/i)
  await user.click(within(settings).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Proxy engine settings' })
    ).not.toBeInTheDocument()
  )
  expect(
    screen.getByRole('button', { name: 'Enable SS synthetic' })
  ).toBeDisabled()
})

test('the engine dialog shows deployment notices only when the server reports a cluster state', async () => {
  const user = setup()
  const originalGet = vi.mocked(api.get).getMockImplementation()
  if (!originalGet) throw new Error('Proxy API fixture is not initialized')
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    if (String(url) === '/api/proxy/cluster') {
      return {
        data: {
          success: true,
          data: { local_enabled: true, nodes: [] },
        },
      }
    }
    return originalGet(url, options)
  })
  await screen.findByText('Synthetic proxy')
  await user.click(
    screen.getByRole('button', { name: 'Proxy engine settings' })
  )
  const settings = await screen.findByRole('dialog', {
    name: 'Proxy engine settings',
  })
  expect(within(settings).getByText('No instances reported yet.')).toBeVisible()
  expect(
    within(settings).getByRole('button', { name: 'Disable cluster engine' })
  ).toBeVisible()
})

test('cancelled proof retains the unsaved form and allows a fresh authorization attempt', async () => {
  const user = setup()
  const put = vi.mocked(api.put)
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('button', { name: 'Edit Synthetic proxy' }))
  const editor = await screen.findByRole('dialog', { name: 'Edit proxy' })
  await user.type(
    within(editor).getByLabelText('Proxy password'),
    'synthetic-new-secret'
  )
  await user.click(within(editor).getByRole('button', { name: 'Save changes' }))
  const verification = await screen.findByRole('dialog', {
    name: 'Security verification',
  })
  await user.click(within(verification).getByRole('button', { name: 'Cancel' }))
  expect(put).not.toHaveBeenCalledWith(
    '/api/proxy/7',
    expect.anything(),
    expect.anything()
  )
  await waitFor(() =>
    expect(within(editor).getByLabelText('Proxy password')).toHaveValue(
      'synthetic-new-secret'
    )
  )
  await user.click(within(editor).getByRole('button', { name: 'Save changes' }))
  await verifyProxyAction(user)
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/proxy/7',
      expect.objectContaining({ password: 'synthetic-new-secret' }),
      expect.anything()
    )
  )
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
  await verifyProxyAction(user)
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

test('test and quality run from the browser session without a step-up proof', async () => {
  const user = setup()
  await screen.findByText('Synthetic proxy')
  expect(
    screen.queryByText('Test passed: 0 ms · Synthetic')
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Test Synthetic proxy' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/proxy/7/test',
      {},
      expect.objectContaining({ signal: expect.any(AbortSignal) })
    )
  )
  const result = await screen.findByText('Test passed: 0 ms · Synthetic')
  expect(result).toBeVisible()
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  expect(api.post).not.toHaveBeenCalledWith(
    '/api/verify',
    expect.anything(),
    expect.anything()
  )
  await user.click(
    screen.getByRole('button', { name: 'Actions for Synthetic proxy' })
  )
  await user.click(await screen.findByRole('menuitem', { name: /Quality/ }))
  const dialog = await screen.findByRole('dialog', { name: 'Proxy quality' })
  await user.click(within(dialog).getByRole('button', { name: 'Run check' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/proxy/7/quality',
      {},
      expect.objectContaining({ signal: expect.any(AbortSignal) })
    )
  )
  await within(dialog).findByText('B', { exact: true })
  expect(
    screen.queryByRole('dialog', { name: 'Security verification' })
  ).not.toBeInTheDocument()
  await user.click(within(dialog).getByText('Close', { selector: 'button' }))
})

test('inline test keeps a failure reason with a retry that runs again', async () => {
  let attempts = 0
  const originalPost = vi.mocked(api.post).getMockImplementation()
  vi.spyOn(api, 'post').mockImplementation(async (url, data, options) => {
    if (String(url) === '/api/proxy/7/test') {
      attempts += 1
      throw {
        isAxiosError: true,
        response: {
          status: 502,
          data: { success: false, message: 'Bad gateway' },
        },
      }
    }
    if (originalPost) return originalPost(url, data, options)
    throw new Error(`Unexpected POST ${String(url)}`)
  })
  const user = setup()
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('button', { name: 'Test Synthetic proxy' }))
  const alert = await screen.findByText(/Test failed:/)
  expect(alert).toHaveTextContent('Bad gateway')
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  await waitFor(() => expect(attempts).toBe(2))
})

test('proxies tab hides engine listeners and sorts by name or latency', async () => {
  const originalGet = vi.mocked(api.get).getMockImplementation()
  if (!originalGet) {
    throw new Error('Proxy API fixture is not initialized')
  }
  const managed = {
    ...proxy,
    id: 8,
    name: 'mihomo-node-11',
    host: 'mihomo',
    port: 17890,
    node_id: 11,
  }
  const slow = {
    ...proxy,
    id: 9,
    name: 'Proxy 10',
    last_latency_ms: 120,
    last_exit_ip: '198.51.100.9',
  }
  const fast = {
    ...proxy,
    id: 10,
    name: 'Proxy 2',
    last_latency_ms: 20,
    last_exit_ip: '198.51.100.2',
  }
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    const path = String(url)
    if (path === '/api/proxy/' || path.startsWith('/api/proxy/?')) {
      return {
        data: {
          success: true,
          data: {
            items: [slow, managed, fast],
            total: 3,
            page: 1,
            page_size: 20,
          },
        },
      }
    }
    return originalGet(url, options)
  })
  const user = setup()
  await screen.findByText('Proxy 10')
  expect(document.body).not.toHaveTextContent('Engine listener #11')
  expect(document.body).not.toHaveTextContent('mihomo-node-11')
  const names = () =>
    screen
      .getAllByRole('button', { name: /^Details / })
      .map((node) => node.getAttribute('aria-label'))
  expect(names()).toEqual(['Details Proxy 2', 'Details Proxy 10'])
  expect(screen.getByText('20 ms · Synthetic')).toBeVisible()
  expect(screen.getByText('120 ms · Synthetic')).toBeVisible()
  await user.click(screen.getByRole('combobox', { name: 'Sort by' }))
  await user.click(await screen.findByRole('option', { name: 'Sort: Latency' }))
  await waitFor(() =>
    expect(names()).toEqual(['Details Proxy 2', 'Details Proxy 10'])
  )
  await user.click(screen.getByRole('combobox', { name: 'Sort by' }))
  await user.click(await screen.findByRole('option', { name: 'Sort: Name' }))
  await waitFor(() =>
    expect(names()).toEqual(['Details Proxy 2', 'Details Proxy 10'])
  )
})

test('enabled mihomo node can be disabled after controller settings are empty', async () => {
  const user = setup()
  const originalGet = vi.mocked(api.get).getMockImplementation()
  if (!originalGet) {
    throw new Error('Proxy API fixture is not initialized')
  }
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    if (String(url).endsWith('/nodes')) {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                id: 11,
                name: 'SS synthetic',
                type: 'ss',
                server: 'node.invalid',
                port: 443,
                supported: false,
                enabled: true,
                sync_status: 'pending',
                listener_port: 17890,
              },
            ],
            total: 1,
          },
        },
      }
    }
    return originalGet(url, options)
  })
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('tab', { name: 'Subscriptions' }))
  await user.click(
    await screen.findByRole('button', {
      name: 'View nodes Synthetic subscription',
    })
  )
  const disable = await screen.findByRole('button', {
    name: 'Disable SS synthetic',
  })
  expect(disable).toBeEnabled()
  await user.click(disable)
  await verifyProxyAction(user)
  expect(api.post).toHaveBeenCalledWith(
    '/api/verify',
    expect.objectContaining({
      scope: 'proxy.manage',
      context: { action: 'node_enable', ids: [11] },
    }),
    expect.anything()
  )
  expect(api.post).toHaveBeenCalledWith(
    '/api/proxy/nodes/11/enable',
    { enabled: false },
    expect.objectContaining({ singleUseAuthorization: true })
  )
})

test('node enable failure uses the neutral engine-disabled message instead of a global toast', async () => {
  const user = setup()
  const originalGet = vi.mocked(api.get).getMockImplementation()
  if (!originalGet) {
    throw new Error('Proxy API fixture is not initialized')
  }
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    if (String(url).endsWith('/nodes')) {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                id: 11,
                name: 'SS synthetic',
                type: 'ss',
                server: 'node.invalid',
                port: 443,
                supported: true,
                enabled: false,
                sync_status: 'disabled',
                listener_port: null,
              },
            ],
            total: 1,
          },
        },
      }
    }
    if (String(url).includes('/api/proxy/mihomo')) {
      return {
        data: {
          success: true,
          data: { ...mihomoSettings, controller_url: 'http://127.0.0.1:9090' },
        },
      }
    }
    return originalGet(url, options)
  })
  const originalPost = vi.mocked(api.post).getMockImplementation()
  vi.spyOn(api, 'post').mockImplementation(async (url, data, options) => {
    if (String(url) === '/api/proxy/nodes/11/enable') {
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
    }
    if (originalPost) return originalPost(url, data, options)
    throw new Error(`Unexpected POST ${String(url)}`)
  })
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('tab', { name: 'Subscriptions' }))
  await user.click(
    await screen.findByRole('button', {
      name: 'View nodes Synthetic subscription',
    })
  )
  await user.click(
    await screen.findByRole('button', { name: 'Enable SS synthetic' })
  )
  await verifyProxyAction(user)
  const error = await screen.findByRole('alert')
  expect(error).toHaveTextContent('Proxy engine is not enabled')
  expect(error).not.toHaveTextContent(/mihomo/i)
})

test('the engine dialog deploys the managed engine to the cluster with a deploy proof and shows every instance state', async () => {
  const user = setup()
  await screen.findByText('Synthetic proxy')
  await user.click(
    screen.getByRole('button', { name: 'Proxy engine settings' })
  )
  const settings = await screen.findByRole('dialog', {
    name: 'Proxy engine settings',
  })
  expect(within(settings).getByText('hk-1.example.invalid')).toBeVisible()
  expect(within(settings).getByText('hk-1')).toBeVisible()
  expect(within(settings).getByText('us-1')).toBeVisible()
  expect(within(settings).getByText('Ready')).toBeVisible()
  expect(within(settings).getByText('Failed')).toBeVisible()
  expect(within(settings).getByText('2')).toBeVisible()
  await user.click(
    within(settings).getByRole('button', { name: 'Enable cluster engine' })
  )
  await verifyProxyAction(user)
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith(
      '/api/proxy/cluster/mihomo',
      { enabled: true },
      expect.objectContaining({
        singleUseAuthorization: true,
        headers: { 'X-Security-Proof': 'synthetic-mihomo_deploy-proof' },
      })
    )
  )
  expect(api.post).toHaveBeenCalledWith(
    '/api/verify',
    expect.objectContaining({
      scope: 'proxy.manage',
      context: { action: 'mihomo_deploy', ids: [] },
    }),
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
  await screen.findByText('Synthetic proxy')
  await user.click(
    screen.getByRole('button', { name: 'Proxy engine settings' })
  )
  const settings = await screen.findByRole('dialog', {
    name: 'Proxy engine settings',
  })
  await user.click(
    await within(settings).findByRole('button', {
      name: 'Enable cluster engine',
    })
  )
  await verifyProxyAction(user)
  const error = await within(settings).findByRole('alert')
  expect(error).toHaveTextContent('deployment refused')
  expect(
    within(settings).getByRole('button', { name: 'Enable cluster engine' })
  ).toBeEnabled()
  expect(
    screen.getByRole('dialog', { name: 'Proxy engine settings' })
  ).toBeVisible()
})

test('a managed engine listener is a subscription entry, not a proxies tab row', async () => {
  const originalGet = vi.mocked(api.get).getMockImplementation()
  if (!originalGet) {
    throw new Error('Proxy API fixture is not initialized')
  }
  const managed = {
    ...proxy,
    id: 8,
    name: 'mihomo-node-11',
    host: 'mihomo',
    port: 17890,
    node_id: 11,
    username_configured: false,
    password_configured: false,
    credentials_masked: { username: '', password: '' },
  }
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    const path = String(url)
    if (path.includes('/subscriptions')) {
      return originalGet(url, options)
    }
    if (path.includes('/api/proxy/mihomo') || path.includes('/nodes')) {
      return originalGet(url, options)
    }
    if (path === '/api/proxy/' || path.startsWith('/api/proxy/?')) {
      return {
        data: {
          success: true,
          data: { items: [proxy, managed], total: 2, page: 1, page_size: 100 },
        },
      }
    }
    return originalGet(url, options)
  })
  const user = setup()
  await screen.findByText('Synthetic proxy')
  expect(document.body).not.toHaveTextContent('Engine listener #11')
  expect(document.body).not.toHaveTextContent('mihomo-node-11')
  expect(document.body).not.toHaveTextContent('mihomo:17890')
  await user.click(
    screen.getByRole('button', { name: 'Details Synthetic proxy' })
  )
  const details = await screen.findByRole('dialog', { name: 'Proxy details' })
  expect(details).toHaveTextContent('proxy.invalid:8080')
  await user.click(
    within(details).getByRole('button', { name: 'Copy proxy address' })
  )
})

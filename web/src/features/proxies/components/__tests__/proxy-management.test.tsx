import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { Proxies } from '../../index'

const clients: QueryClient[] = []
const proxy = {
  id: 7, name: 'Synthetic proxy', protocol: 'http', host: 'proxy.invalid', port: 8080,
  status: 'active', expires_at: 0, expiry_warn_days: 7, expiring_soon: false,
  fallback_mode: 'none', backup_proxy_id: null, node_id: null, bound_account_count: 0,
  username_configured: true, password_configured: true,
  credentials_masked: { username: 'set', password: 'set' }, selectable: true, availability: 'ready',
  sync_status: '', last_latency_ms: 0, last_exit_ip: '203.0.113.7', last_country: 'Synthetic',
  last_country_code: '', last_region: '', last_city: '', last_checked_at: 0, last_probe_status: '',
  created_time: 1, updated_time: 1,
}

function signIn(role = 100, sid = 'proxy-ui-session'): void {
  useAuthStore.getState().auth.setBundle({
    access_token: 'synthetic-browser-access', token_type: 'Bearer', access_expires_at: 2100000000,
    user: { id: 1, username: 'root', role },
    session: { sid, current: true, login_method: 'password', ip: '', user_agent: '', created_at: 1, last_active_at: 1, expires_at: 2100000000 },
  })
}

function setup(): ReturnType<typeof userEvent.setup> {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  clients.push(client)
  render(<QueryClientProvider client={client}><Proxies /></QueryClientProvider>)
  return userEvent.setup()
}

beforeEach(() => {
  signIn()
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (String(url).includes('/api/verify/methods')) return { data: { success: true, data: { scope: 'proxy.manage', methods: [{ method: 'password', available: true }], oauth_providers: [], password_encryption_enabled: false } } }
    if (String(url).includes('/api/proxy/mihomo')) return { data: { success: true, data: { controller_url: '', listen_host: 'mihomo', port_base: 17890, secret_configured: false } } }
    if (String(url).includes('/nodes')) return { data: { success: true, data: { items: [{ id: 11, name: 'SS synthetic', type: 'ss', server: 'node.invalid', port: 443, supported: true, enabled: false, sync_status: 'disabled', listener_port: null }], total: 1 } } }
    if (String(url).includes('/subscriptions')) return { data: { success: true, data: { items: [{ id: 3, name: 'Synthetic subscription', source: 'file', node_count: 1, groups: [] }], total: 1 } } }
    return { data: { success: true, data: { items: [proxy], total: 1, page: 1, page_size: 20 } } }
  })
  vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/verify') return { data: { success: true, data: { scope: 'proxy.manage', method: 'password', expires_at: 2100000000, proof_token: 'synthetic-single-use-proof' } } }
    return { data: { success: true, data: proxy } }
  })
})

afterEach(() => {
  cleanup()
  for (const client of clients) client.clear()
  clients.length = 0
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

test('root sees masked saved proxy details and explicit zero latency', async () => {
  const user = setup()
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('button', { name: 'Details Synthetic proxy' }))
  const details = await screen.findByRole('dialog', { name: 'Proxy details' })
  expect(within(details).getByText('proxy.invalid:8080')).toBeVisible()
  expect(within(details).getByText('Configured')).toBeVisible()
  expect(details).not.toHaveTextContent('synthetic-single-use-proof')
  expect(within(details).getByText('0 ms')).toBeVisible()
})

test('edit keeps blank write-only credentials omitted and uses one scoped proof without replay', async () => {
  const user = setup()
  const put = vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true, data: proxy } })
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('button', { name: 'Edit Synthetic proxy' }))
  const editor = await screen.findByRole('dialog', { name: 'Edit proxy' })
  expect(within(editor).getByLabelText('Proxy username')).toHaveValue('')
  expect(within(editor).getByLabelText('Proxy password')).toHaveValue('')
  await user.clear(within(editor).getByLabelText('Name'))
  await user.type(within(editor).getByLabelText('Name'), 'Renamed proxy')
  await user.click(within(editor).getByRole('button', { name: 'Save changes' }))
  const verification = await screen.findByRole('dialog', { name: 'Security verification' })
  expect(put).not.toHaveBeenCalled()
  await user.type(within(verification).getByLabelText('Password', { exact: true }), 'synthetic-root-password')
  await user.click(within(verification).getByRole('button', { name: 'Verify' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  const [path, body, options] = put.mock.calls[0]
  expect(path).toBe('/api/proxy/7')
  expect(body).toMatchObject({ name: 'Renamed proxy' })
  expect(body).not.toHaveProperty('username')
  expect(body).not.toHaveProperty('password')
  expect(options).toMatchObject({ singleUseAuthorization: true, headers: { 'X-Security-Proof': 'synthetic-single-use-proof' } })
  expect(api.post).toHaveBeenCalledWith('/api/verify', expect.objectContaining({ scope: 'proxy.manage', context: { action: 'update', ids: [7] } }), expect.anything())
})

test('non-root never fetches proxy inventory and demotion discards an open credential editor', async () => {
  signIn(10)
  const user = setup()
  expect(screen.queryByRole('heading', { name: 'Proxies' })).not.toBeInTheDocument()
  expect(api.get).not.toHaveBeenCalled()
  act(() => signIn())
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('button', { name: 'Edit Synthetic proxy' }))
  const editor = await screen.findByRole('dialog', { name: 'Edit proxy' })
  await user.type(within(editor).getByLabelText('Proxy password'), 'synthetic-unsaved-secret')
  act(() => signIn(1))
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
  expect(document.body).not.toHaveTextContent('synthetic-unsaved-secret')
})

test('Clash inventory stays visible without mihomo and node enable remains unavailable', async () => {
  const user = setup()
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('tab', { name: 'Subscriptions' }))
  await user.click(await screen.findByRole('button', { name: 'View nodes Synthetic subscription' }))
  await screen.findByText('SS synthetic')
  expect(screen.getByText('mihomo is not enabled')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Enable SS synthetic' })).toBeDisabled()
  expect(api.post).not.toHaveBeenCalled()
})

test('failed save retains the draft and does not expose request credentials', async () => {
  const user = setup()
  vi.spyOn(api, 'put').mockRejectedValue({ response: { status: 500, data: { code: 'AUTH_INTERNAL_ERROR' } }, config: { data: 'synthetic-unsaved-secret' } })
  await screen.findByText('Synthetic proxy')
  await user.click(screen.getByRole('button', { name: 'Edit Synthetic proxy' }))
  const editor = await screen.findByRole('dialog', { name: 'Edit proxy' })
  await user.type(within(editor).getByLabelText('Proxy password'), 'synthetic-unsaved-secret')
  await user.click(within(editor).getByRole('button', { name: 'Save changes' }))
  const verification = await screen.findByRole('dialog', { name: 'Security verification' })
  await user.type(within(verification).getByLabelText('Password', { exact: true }), 'synthetic-root-password')
  await user.click(within(verification).getByRole('button', { name: 'Verify' }))
  await within(editor).findByRole('alert')
  expect(within(editor).getByLabelText('Proxy password')).toHaveValue('synthetic-unsaved-secret')
  expect(within(editor).getByRole('alert')).not.toHaveTextContent('synthetic-unsaved-secret')
})

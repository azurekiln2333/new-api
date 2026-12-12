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
import { AxiosError } from 'axios'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { Accounts } from '../../index'

const clients: QueryClient[] = []
const credential = {
  auth_index: 'synthetic-claude-index',
  name: 'Synthetic CPA Claude',
  provider: 'claude',
  status: 'active',
  disabled: false,
  unavailable: false,
  plan_type: 'pro',
  last_refresh: '2030-01-02T03:04:05Z',
  quota: { signals: {} },
  success: 0,
  failed: 0,
}
const settings = {
  base_url: 'https://synthetic-cpa.invalid',
  key_configured: true,
  auth_failed_at: 0,
  revision: 'synthetic-revision-1',
}

function cpaError(code: string) {
  return new AxiosError(
    'Synthetic CPA failure',
    undefined,
    undefined,
    undefined,
    {
      status: 503,
      statusText: 'Unavailable',
      headers: {},
      config: {} as never,
      data: {
        success: false,
        code,
        error_class: 'uncertain',
        message: 'Please try again later.',
      },
    }
  )
}

async function mountAccounts() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  client.setQueryData(['status'], {}, { updatedAt: Date.now() + 60_000 })
  const root = createRootRoute()
  const authenticated = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
  })
  const accounts = createRoute({
    getParentRoute: () => authenticated,
    path: 'accounts/',
    component: Accounts,
    validateSearch: (search: Record<string, unknown>) => search,
  })
  const router = createRouter({
    routeTree: root.addChildren([authenticated.addChildren([accounts])]),
    history: createMemoryHistory({ initialEntries: ['/accounts'] }),
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await screen.findByRole('heading', { name: 'Accounts' })
  await userEvent.setup().click(screen.getByRole('tab', { name: 'CPA' }))
  return client
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/cpa/settings') {
      return { data: { success: true, data: { ...settings } } }
    }
    if (url === '/api/cpa/credentials') {
      return {
        data: { success: true, data: { items: [credential], fetched_at: 100 } },
      }
    }
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope: 'cpa.settings.update',
            methods: [{ method: 'password', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
})

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  vi.restoreAllMocks()
})

test('CPA uses its own source and usage endpoint while preserving a true zero and absent windows', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        auth_index: credential.auth_index,
        usage: {
          fetched_at: 101,
          five_hour: { utilization: 0 },
          seven_day: { utilization: 73 },
        },
      },
    },
  })
  await mountAccounts()
  const row = await screen.findByRole('row', { name: /Synthetic CPA Claude/ })
  expect(within(row).getByText('pro')).toBeVisible()
  expect(within(row).getByText('Usage has not been fetched')).toBeVisible()
  expect(within(row).queryByRole('progressbar')).not.toBeInTheDocument()
  await userEvent.setup().click(
    within(row).getByRole('button', {
      name: 'Refresh usage for Synthetic CPA Claude',
    })
  )
  expect(
    await within(row).findByRole('progressbar', { name: '5h' })
  ).toHaveAttribute('aria-valuenow', '0')
  expect(within(row).getByText('0%')).toBeVisible()
  expect(
    within(row).queryByRole('progressbar', { name: '7d Opus' })
  ).not.toBeInTheDocument()
  expect(post.mock.calls.map(([url]) => url)).toEqual([
    '/api/cpa/credentials/synthetic-claude-index/usage',
  ])
  expect(
    screen.queryByRole('button', { name: 'Create account' })
  ).not.toBeInTheDocument()
})

test.each(['CPA_AUTH_FAILED', 'CPA_OUTCOME_UNKNOWN'])(
  'CPA %s stops all automatic list and row calls until an explicit probe',
  async (code) => {
    const post = vi.spyOn(api, 'post').mockRejectedValue(cpaError(code))
    await mountAccounts()
    const row = await screen.findByRole('row', { name: /Synthetic CPA Claude/ })
    await userEvent.setup().click(
      within(row).getByRole('button', {
        name: 'Refresh usage for Synthetic CPA Claude',
      })
    )
    await waitFor(() =>
      expect(screen.getByRole('alert')).toHaveTextContent(
        code === 'CPA_AUTH_FAILED'
          ? 'CPA rejected the management key'
          : 'CPA request outcome is unknown. Test the connection to resume.'
      )
    )
    expect(
      within(row).getByRole('button', {
        name: 'Refresh usage for Synthetic CPA Claude',
      })
    ).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Refresh CPA credentials' })
    ).toBeDisabled()
    fireFocus()
    expect(post).toHaveBeenCalledTimes(1)
    expect(
      vi
        .mocked(api.get)
        .mock.calls.filter(([url]) => url === '/api/cpa/credentials')
    ).toHaveLength(1)
  }
)

function fireFocus() {
  act(() => {
    window.dispatchEvent(new Event('focus'))
    document.dispatchEvent(new Event('visibilitychange'))
  })
}

test('CPA settings keep blank keys write-only and bind replacement and clear to distinct one-use proofs', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockImplementation(async (url, input) => {
    if (url === '/api/verify') {
      return {
        data: {
          success: true,
          data: {
            proof_token: 'synthetic-cpa-proof',
            scope: (input as { scope: string }).scope,
            method: 'password',
            expires_at: Math.floor(Date.now() / 1000) + 300,
          },
        },
      }
    }
    return { data: { success: true, data: { items: [], fetched_at: 102 } } }
  })
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: {
      success: true,
      data: { ...settings, revision: 'synthetic-revision-2' },
    },
  })
  await mountAccounts()
  await user.click(screen.getByRole('button', { name: 'CPA settings' }))
  let dialog = screen.getByRole('dialog', { name: 'CPA settings' })
  const key = within(dialog).getByLabelText('Management key', { exact: true })
  expect(key).toHaveValue('')
  expect(key).toHaveAttribute('type', 'password')
  expect(key).toHaveAttribute('placeholder', 'Configured')
  await user.clear(within(dialog).getByLabelText('Base URL', { exact: true }))
  await user.type(
    within(dialog).getByLabelText('Base URL', { exact: true }),
    'https://synthetic-cpa.invalid/new'
  )
  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
  let verification = await screen.findByRole('dialog', {
    name: 'Security verification',
  })
  await user.type(
    within(verification).getByLabelText('Password', { selector: 'input' }),
    'synthetic-password'
  )
  await user.click(within(verification).getByRole('button', { name: 'Verify' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0][1]).toEqual({
    base_url: 'https://synthetic-cpa.invalid/new',
    revision: settings.revision,
  })
  expect(put.mock.calls[0][2]).toMatchObject({
    singleUseAuthorization: true,
    headers: { 'X-Security-Proof': 'synthetic-cpa-proof' },
  })
  const proof = vi
    .mocked(api.post)
    .mock.calls.find(([url]) => url === '/api/verify')?.[1]
  expect(proof).toMatchObject({
    scope: 'cpa.settings.update',
    context: {
      base_url: 'https://synthetic-cpa.invalid/new',
      revision: settings.revision,
      key_action: 'keep',
    },
  })
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'CPA settings' })
    ).not.toBeInTheDocument()
  )
  await user.click(screen.getByRole('button', { name: 'CPA settings' }))
  dialog = screen.getByRole('dialog', { name: 'CPA settings' })
  await user.type(
    within(dialog).getByLabelText('Management key', { exact: true }),
    'synthetic-unsaved-key'
  )
  await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await user.click(screen.getByRole('button', { name: 'CPA settings' }))
  dialog = screen.getByRole('dialog', { name: 'CPA settings' })
  expect(
    within(dialog).getByLabelText('Management key', { exact: true })
  ).toHaveValue('')
  expect(localStorage.length).toBe(0)
  await user.click(
    within(dialog).getByRole('checkbox', { name: 'Clear saved management key' })
  )
  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
  verification = await screen.findByRole('dialog', {
    name: 'Security verification',
  })
  await user.type(
    within(verification).getByLabelText('Password', { selector: 'input' }),
    'synthetic-password'
  )
  await user.click(within(verification).getByRole('button', { name: 'Verify' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
  expect(put.mock.calls[1][1]).toMatchObject({
    clear_key: true,
    revision: 'synthetic-revision-2',
  })
})

test('switching source or session aborts pending CPA reads and prevents their late usage from reaching the native cache', async () => {
  let finish: (value: unknown) => void = () => undefined
  let signal: AbortSignal | undefined
  vi.spyOn(api, 'post').mockImplementation((_url, _body, options) => {
    signal = options?.signal as AbortSignal
    return new Promise((resolve) => {
      finish = resolve
    })
  })
  const client = await mountAccounts()
  const row = await screen.findByRole('row', { name: /Synthetic CPA Claude/ })
  await userEvent.setup().click(
    within(row).getByRole('button', {
      name: 'Refresh usage for Synthetic CPA Claude',
    })
  )
  await userEvent
    .setup()
    .click(screen.getByRole('tab', { name: 'new-api accounts' }))
  expect(signal?.aborted).toBe(true)
  await act(async () => {
    finish({
      data: {
        success: true,
        data: {
          auth_index: credential.auth_index,
          usage: { fetched_at: 102, five_hour: { utilization: 99 } },
        },
      },
    })
  })
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
  const native = client.getQueriesData({ queryKey: ['accounts'] })
  expect(JSON.stringify(native)).not.toContain('synthetic-claude-index')
  act(() =>
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'ordinary', role: 1 })
  )
  expect(screen.queryByRole('tab', { name: 'CPA' })).not.toBeInTheDocument()
})

test.each(['source', 'session'])(
  'CPA batch usage stops queued requests and rejects late cache writes after a %s switch',
  async (change) => {
    const pending: { signal: AbortSignal; finish: (value: unknown) => void }[] =
      []
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/cpa/settings') {
        return { data: { success: true, data: { ...settings } } }
      }
      if (url === '/api/cpa/credentials') {
        return {
          data: {
            success: true,
            data: {
              items: [1, 2, 3].map((id) => ({
                ...credential,
                auth_index: `synthetic-batch-${id}`,
              })),
              fetched_at: 100,
            },
          },
        }
      }
      return { data: { success: true, data: { items: [], total: 0 } } }
    })
    const post = vi.spyOn(api, 'post').mockImplementation(
      (_url, _body, options) =>
        new Promise((finish) => {
          pending.push({ signal: options?.signal as AbortSignal, finish })
        })
    )
    const client = await mountAccounts()
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('button', { name: 'Refresh all usage' })
    )
    await waitFor(() => expect(pending).toHaveLength(2))
    if (change === 'source') {
      await user.click(screen.getByRole('tab', { name: 'new-api accounts' }))
    } else {
      act(() =>
        useAuthStore
          .getState()
          .auth.setUser({ id: 2, username: 'ordinary', role: 1 })
      )
    }
    expect(pending.every((request) => request.signal.aborted)).toBe(true)
    await act(async () => {
      pending.forEach((request, index) => {
        request.finish({
          data: {
            success: true,
            data: {
              auth_index: `synthetic-batch-${index + 1}`,
              usage: { fetched_at: 102, five_hour: { utilization: 99 } },
            },
          },
        })
      })
    })
    expect(post).toHaveBeenCalledTimes(2)
    const usageQueries = client
      .getQueriesData({ queryKey: ['cpa'] })
      .filter(([key]) => key.includes('usage'))
    expect(usageQueries.every(([, value]) => value === undefined)).toBe(true)
  }
)

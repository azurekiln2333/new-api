import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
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

import type { CpaCredential, CpaSource } from '../../cpa-types'
import { Accounts } from '../../index'
import type { Account } from '../../types'

const clients: QueryClient[] = []

const localAccount: Account = {
  id: 17,
  name: 'Local Claude',
  notes: '',
  platform: 'anthropic',
  type: 'oauth',
  credentials_masked: { access_token: 'set' },
  extra: {},
  proxy_id: null,
  proxy_pending: false,
  concurrency: 2,
  priority: 10,
  rate_multiplier: 1,
  status: 'active',
  error_message: '',
  schedulable: true,
  expires_at: 0,
  auto_pause_on_expired: true,
  usage_snapshot: null,
  usage_fetched_at: Math.floor(Date.now() / 1000),
  created_time: 1,
  updated_time: 1,
}

const sourceOne: CpaSource = {
  id: 1,
  name: 'Primary CPA',
  base_url: 'https://cpa-one.example.test',
  key_configured: true,
  enabled: true,
  auth_failed_at: 0,
  revision: 'rev-1',
  created_time: 10,
  updated_time: 10,
}

const sourceTwo: CpaSource = {
  id: 2,
  name: 'Backup CPA',
  base_url: 'https://cpa-two.example.test',
  key_configured: true,
  enabled: true,
  auth_failed_at: 0,
  revision: 'rev-2',
  created_time: 11,
  updated_time: 11,
}

const credOne: CpaCredential = {
  source_id: 1,
  source_name: 'Primary CPA',
  auth_index: 'synthetic-claude-index',
  name: 'Synthetic CPA Claude',
  provider: 'claude',
  status: 'active',
  disabled: false,
  unavailable: false,
  account_type: 'oauth',
  plan_type: 'pro',
  last_refresh: '2030-01-02T03:04:05Z',
  quota: { signals: {} },
  success: 0,
  failed: 0,
}

const credTwo: CpaCredential = {
  source_id: 2,
  source_name: 'Backup CPA',
  auth_index: 'synthetic-codex-index',
  name: 'Synthetic CPA Codex',
  provider: 'codex',
  status: 'active',
  disabled: false,
  unavailable: false,
  account_type: 'oauth',
  plan_type: 'plus',
  last_refresh: '2030-01-02T03:04:05Z',
  quota: { signals: {} },
  success: 0,
  failed: 0,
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

async function mountAccounts(initialPath = '/accounts') {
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
    history: createMemoryHistory({ initialEntries: [initialPath] }),
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await screen.findByRole('heading', { name: 'Accounts' })
  return client
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne, sourceTwo] } }
    }
    if (url === '/api/cpa/sources/credentials') {
      return {
        data: {
          success: true,
          data: { items: [credOne, credTwo], errors: [], fetched_at: 100 },
        },
      }
    }
    return {
      data: { success: true, data: { items: [localAccount], total: 1 } },
    }
  })
})

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  vi.restoreAllMocks()
})

test('unified accounts table merges local and multiple CPA sources without tabs and supports per-source usage', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        source_id: 1,
        auth_index: credOne.auth_index,
        usage: {
          fetched_at: 101,
          five_hour: { utilization: 0 },
          seven_day: { utilization: 73 },
        },
      },
    },
  })
  await mountAccounts()

  // No separate tabs; local and both CPA sources appear in one unified table.
  expect(screen.queryByRole('tab', { name: 'CPA' })).not.toBeInTheDocument()
  expect(
    screen.queryByRole('tab', { name: 'new-api accounts' })
  ).not.toBeInTheDocument()

  const localRow = await screen.findByRole('row', {
    name: 'Details #17: Local Claude',
  })
  expect(within(localRow).getByText('Local')).toBeVisible()

  const cpaOneRow = await screen.findByRole('row', {
    name: 'Synthetic CPA Claude',
  })
  expect(within(cpaOneRow).getByText('CPA · Primary CPA')).toBeVisible()
  expect(
    within(cpaOneRow).getByText('Usage has not been fetched')
  ).toBeVisible()

  const cpaTwoRow = await screen.findByRole('row', {
    name: 'Synthetic CPA Codex',
  })
  expect(within(cpaTwoRow).getByText('CPA · Backup CPA')).toBeVisible()

  // Local action buttons remain visible in the unified page header.
  expect(screen.getByRole('button', { name: 'Create account' })).toBeVisible()
  expect(screen.getByRole('button', { name: 'CPA sources (2)' })).toBeVisible()

  // Per-row CPA usage calls multi-source endpoint and preserves true 0%.
  await userEvent.setup().click(
    within(cpaOneRow).getByRole('button', {
      name: 'Refresh usage for Synthetic CPA Claude',
    })
  )
  expect(
    await within(cpaOneRow).findByRole('progressbar', { name: '5h' })
  ).toHaveAttribute('aria-valuenow', '0')
  expect(within(cpaOneRow).getByText('0%')).toBeVisible()
  expect(
    within(cpaOneRow).queryByRole('progressbar', { name: '7d Opus' })
  ).not.toBeInTheDocument()
  expect(post.mock.calls.map(([url]) => url)).toEqual([
    '/api/cpa/sources/1/credentials/synthetic-claude-index/usage',
  ])
})

test.each(['CPA_AUTH_FAILED', 'CPA_OUTCOME_UNKNOWN'])(
  'CPA %s isolates failing source alert while preserving healthy sources and disabling that source usage button',
  async (code) => {
    vi.spyOn(api, 'post').mockRejectedValue(cpaError(code))
    await mountAccounts()

    const cpaOneRow = await screen.findByRole('row', {
      name: 'Synthetic CPA Claude',
    })
    await userEvent.setup().click(
      within(cpaOneRow).getByRole('button', {
        name: 'Refresh usage for Synthetic CPA Claude',
      })
    )
    await waitFor(() =>
      expect(screen.getByRole('alert')).toHaveTextContent(
        code === 'CPA_AUTH_FAILED'
          ? 'Primary CPA: CPA rejected the management key'
          : 'Primary CPA: CPA request outcome is unknown. Test the connection to resume.'
      )
    )
    expect(
      within(cpaOneRow).getByRole('button', {
        name: 'Refresh usage for Synthetic CPA Claude',
      })
    ).toBeDisabled()
    // Source 2 and Local account remain completely functional.
    expect(
      screen.getByRole('row', { name: 'Details #17: Local Claude' })
    ).toBeVisible()
    const cpaTwoRow = screen.getByRole('row', { name: 'Synthetic CPA Codex' })
    expect(
      within(cpaTwoRow).getByRole('button', {
        name: 'Refresh usage for Synthetic CPA Codex',
      })
    ).toBeEnabled()
  }
)

test('adding a new CPA source allows pre-save connection testing and saving without 2FA verification', async () => {
  const user = userEvent.setup()
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/cpa/sources/test') {
      return {
        data: {
          success: true,
          data: { items: [credOne, credTwo], fetched_at: 200 },
        },
      }
    }
    if (url === '/api/cpa/sources') {
      return {
        data: {
          success: true,
          data: {
            ...sourceOne,
            id: 9,
            name: 'cpa.azurekiln.cn',
            base_url: 'https://cpa.azurekiln.cn',
          },
        },
      }
    }
    throw new Error(`Unexpected POST ${String(url)}`)
  })

  await mountAccounts()
  await user.click(screen.getByRole('button', { name: 'CPA sources' }))

  // When no CPA sources exist yet, dialog opens straight into Add CPA source form.
  const dialog = screen.getByRole('dialog', { name: 'Add CPA source' })
  const testButton = within(dialog).getByRole('button', {
    name: 'Test CPA connection',
  })
  expect(testButton).toBeDisabled()

  await user.type(
    within(dialog).getByLabelText('Base URL', { exact: true }),
    'https://cpa.azurekiln.cn'
  )
  await user.type(
    within(dialog).getByLabelText('Management key', { exact: true }),
    'synthetic-live-cpa-key'
  )

  // Test button is immediately enabled BEFORE saving!
  expect(testButton).toBeEnabled()
  await user.click(testButton)
  expect(
    await within(dialog).findByText('Connected (2 credentials)')
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/cpa/sources/test',
    {
      base_url: 'https://cpa.azurekiln.cn',
      management_key: 'synthetic-live-cpa-key',
    },
    expect.any(Object)
  )

  // Save creates source directly without any 2FA verification dialog!
  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(
      post.mock.calls.filter(([url]) => url === '/api/cpa/sources')
    ).toHaveLength(1)
  )
  expect(
    screen.queryByRole('dialog', { name: 'Security verification' })
  ).not.toBeInTheDocument()
  expect(localStorage.length).toBe(0)
})

test('editing an existing CPA source keeps management key write-only and supports direct testing without retyping', async () => {
  const user = userEvent.setup()
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { items: [credOne], fetched_at: 201 } },
  })
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: {
      success: true,
      data: { ...sourceOne, name: 'Renamed CPA', revision: 'rev-1b' },
    },
  })

  await mountAccounts()
  await user.click(
    await screen.findByRole('button', { name: 'CPA sources (2)' })
  )
  const listDialog = screen.getByRole('dialog', { name: 'CPA sources' })
  expect(within(listDialog).getByText('Primary CPA')).toBeVisible()
  expect(within(listDialog).getByText('Backup CPA')).toBeVisible()

  await user.click(
    within(listDialog).getAllByRole('button', { name: 'Edit' })[0]
  )
  const editDialog = screen.getByRole('dialog', { name: 'Edit CPA source' })
  const keyInput = within(editDialog).getByLabelText('Management key', {
    exact: true,
  })
  expect(keyInput).toHaveValue('')
  expect(keyInput).toHaveAttribute('type', 'password')
  expect(keyInput).toHaveAttribute('placeholder', 'Configured')

  // Test works without retyping the saved management key.
  const testButton = within(editDialog).getByRole('button', {
    name: 'Test CPA connection',
  })
  expect(testButton).toBeEnabled()
  await user.click(testButton)
  expect(
    await within(editDialog).findByText('Connected (1 credentials)')
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/cpa/sources/test',
    { id: 1, base_url: 'https://cpa-one.example.test' },
    expect.any(Object)
  )

  await user.clear(
    within(editDialog).getByLabelText('Source name', { exact: true })
  )
  await user.type(
    within(editDialog).getByLabelText('Source name', { exact: true }),
    'Renamed CPA'
  )
  await user.click(
    within(editDialog).getByRole('button', { name: 'Save changes' })
  )
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0][0]).toBe('/api/cpa/sources/1')
  expect(put.mock.calls[0][1]).toEqual({
    name: 'Renamed CPA',
    base_url: 'https://cpa-one.example.test',
    enabled: true,
    revision: 'rev-1',
  })
  expect(
    screen.queryByRole('dialog', { name: 'Security verification' })
  ).not.toBeInTheDocument()
})

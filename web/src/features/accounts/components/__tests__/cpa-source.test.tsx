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
import type { Account, AccountListParams } from '../../types'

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

function cpaMethods(method = 'password') {
  return {
    data: {
      success: true,
      data: {
        scope: 'cpa.settings.update',
        methods: [{ method, available: true }],
        oauth_providers: [],
        password_encryption_enabled: false,
      },
    },
  }
}

function cpaProof(method = 'password') {
  return {
    data: {
      success: true,
      data: {
        proof_token: 'synthetic-cpa-proof',
        scope: 'cpa.settings.update',
        method,
        expires_at: Math.floor(Date.now() / 1000) + 60,
      },
    },
  }
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/verify/methods') return cpaMethods()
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

test('CPA rows show the account above the searchable credential filename', async () => {
  const filename = 'credential-0123.json'
  const email = 'primary@example.test'
  const originalGet = vi.mocked(api.get).getMockImplementation()
  if (!originalGet) throw new Error('api.get mock is not configured')
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    if (url !== '/api/cpa/sources/credentials') return originalGet(url, options)
    return {
      data: {
        success: true,
        data: {
          items: [{ ...credTwo, email, name: filename, account: 'secondary' }],
          errors: [],
          fetched_at: 100,
        },
      },
    }
  })
  await mountAccounts(`/accounts?filter=${filename}`)
  const row = await screen.findByRole('row', { name: email })
  expect(within(row).getByText(email)).toBeVisible()
  expect(within(row).getByText(filename)).toBeVisible()
  expect(within(row).getByText('plus')).toBeVisible()
  expect(
    within(row).getByRole('button', { name: `Refresh usage for ${email}` })
  ).toBeEnabled()
})

test.each([20, 21])(
  'mixed pagination shows each of %i local and 20 CPA rows once, local first',
  async (localCount) => {
    const user = userEvent.setup()
    const locals = Array.from({ length: localCount }, (_, index) => ({
      ...localAccount,
      id: index + 1,
      name: `Local row ${index + 1}`,
    }))
    const credentials = Array.from({ length: 20 }, (_, index) => ({
      ...credOne,
      auth_index: `index-${index}`,
      name: `CPA row ${index + 1}`,
    }))
    vi.mocked(api.get).mockImplementation(async (url, options) => {
      if (url === '/api/cpa/sources') {
        return { data: { success: true, data: [sourceOne] } }
      }
      if (url === '/api/cpa/sources/credentials') {
        return {
          data: {
            success: true,
            data: { items: credentials, errors: [], fetched_at: 100 },
          },
        }
      }
      const params = options?.params as AccountListParams
      const start = (params.p - 1) * params.page_size
      const items = locals.slice(start, start + params.page_size)
      return { data: { success: true, data: { items, total: localCount } } }
    })

    await mountAccounts()
    const names = () =>
      screen.getAllByText(/^(Local|CPA) row /).map((row) => row.textContent)
    const next = () => screen.getByRole('button', { name: 'Go to next page' })
    await screen.findByText(String(localCount + credentials.length))
    expect(names()).toEqual(locals.slice(0, 20).map((item) => item.name))
    await user.click(next())
    await screen.findByText('CPA row 1')
    const cpaNames = credentials.map((item) => item.name)
    if (localCount === 20) {
      expect(names()).toEqual(cpaNames)
    } else {
      expect(names()).toEqual(['Local row 21', ...cpaNames.slice(0, 19)])
      await user.click(next())
      await screen.findByText('CPA row 20')
      expect(names()).toEqual(['CPA row 20'])
    }
    expect(next()).toBeDisabled()
    const exportButton = screen.getByRole('button', { name: 'Export accounts' })
    expect(exportButton).toBeDisabled()
  }
)

test('a direct mixed page waits for both counts before correcting the URL', async () => {
  let release: () => void = () => undefined
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne, sourceTwo] } }
    }
    if (url === '/api/cpa/sources/credentials') {
      await pending
      return {
        data: {
          success: true,
          data: { items: [credOne, credTwo], errors: [], fetched_at: 100 },
        },
      }
    }
    const params = options?.params as AccountListParams
    const items = params.p === 1 ? [localAccount] : []
    return { data: { success: true, data: { items, total: 1 } } }
  })
  await mountAccounts('/accounts?page=2&pageSize=2')
  await screen.findByRole('button', { name: 'CPA sources (2)' })
  release()
  expect(await screen.findByRole('row', { name: credTwo.name })).toBeVisible()
  expect(screen.queryByRole('row', { name: credOne.name })).toBeNull()
  expect(screen.getByRole('button', { name: 'Go to next page' })).toBeDisabled()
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

test('a saved source probe restores only its stopped rows without reloading the page', async () => {
  const user = userEvent.setup()
  const post = vi
    .spyOn(api, 'post')
    .mockRejectedValueOnce(cpaError('CPA_OUTCOME_UNKNOWN'))
    .mockRejectedValueOnce(cpaError('CPA_AUTH_FAILED'))
    .mockResolvedValueOnce({
      data: { success: true, data: { items: [credOne], fetched_at: 102 } },
    })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          source_id: 1,
          auth_index: credOne.auth_index,
          usage: { fetched_at: 103, five_hour: { utilization: 37 } },
        },
      },
    })
  await mountAccounts()
  const refresh = (credential: CpaCredential) =>
    screen.getByRole('button', { name: `Refresh usage for ${credential.name}` })
  await screen.findByRole('row', { name: credOne.name })
  await user.click(refresh(credOne))
  await waitFor(() => expect(refresh(credOne)).toBeDisabled())
  await user.click(refresh(credTwo))
  await waitFor(() => {
    expect(screen.getByRole('alert')).toHaveTextContent('Primary CPA:')
    expect(screen.getByRole('alert')).toHaveTextContent('Backup CPA:')
  })

  await user.click(screen.getByRole('button', { name: 'CPA sources (2)' }))
  const dialog = screen.getByRole('dialog', { name: 'CPA sources' })
  await user.click(within(dialog).getAllByRole('button', { name: 'Test' })[0])
  await within(dialog).findByText('Connected (1 credentials)')
  expect(post).toHaveBeenLastCalledWith(
    '/api/cpa/sources/test',
    { id: 1 },
    expect.any(Object)
  )
  await user.click(within(dialog).getAllByRole('button', { name: 'Close' })[0])
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
  expect(screen.getByRole('alert')).not.toHaveTextContent('Primary CPA:')
  expect(screen.getByRole('alert')).toHaveTextContent('Backup CPA:')
  expect(refresh(credTwo)).toBeDisabled()
  expect(refresh(credOne)).toBeEnabled()
  await user.click(refresh(credOne))
  const usage = await screen.findByRole('progressbar', { name: '5h' })
  expect(usage).toHaveAttribute('aria-valuenow', '37')
  expect(post).toHaveBeenCalledTimes(4)
})

test('a failed saved probe or successful draft probe cannot resume the saved source', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post')
    .mockRejectedValueOnce(cpaError('CPA_OUTCOME_UNKNOWN'))
    .mockRejectedValueOnce(cpaError('CPA_BUSY'))
    .mockResolvedValue({
      data: { success: true, data: { items: [], fetched_at: 102 } },
    })
  await mountAccounts()
  const name = `Refresh usage for ${credOne.name}`
  await user.click(await screen.findByRole('button', { name }))
  const alert = await screen.findByRole('alert')
  await user.click(within(alert).getByRole('button', { name: 'Manage source' }))
  const dialog = screen.getByRole('dialog', { name: 'Edit CPA source' })
  const probe = within(dialog).getByRole('button', {
    name: 'Test CPA connection',
  })
  await user.click(probe)
  await within(dialog).findByText('Please try again later.')
  expect(alert).toHaveTextContent('Primary CPA:')
  await user.type(within(dialog).getByLabelText('Base URL'), '/draft')
  await user.click(probe)
  await within(dialog).findByText('Connected (0 credentials)')
  await user.click(within(dialog).getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
  expect(screen.getByRole('alert')).toHaveTextContent('Primary CPA:')
  expect(screen.getByRole('button', { name })).toBeDisabled()
})

test('a new CPA source requires verification to save its key but not to test', async () => {
  const user = userEvent.setup()
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/verify/methods') return cpaMethods()
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/verify') return cpaProof()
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

  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
  const verification = within(
    await screen.findByRole('dialog', { name: 'Security verification' })
  )
  expect(post).toHaveBeenCalledTimes(1)
  await user.type(
    verification.getByLabelText('Password', { selector: 'input' }),
    'synthetic-password'
  )
  await user.click(verification.getByRole('button', { name: 'Verify' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/cpa/sources',
      expect.objectContaining({ management_key: 'synthetic-live-cpa-key' }),
      expect.objectContaining({
        headers: { 'X-Security-Proof': 'synthetic-cpa-proof' },
      })
    )
  )
  expect(post).toHaveBeenCalledWith(
    '/api/verify',
    expect.objectContaining({
      scope: 'cpa.settings.update',
      context: {
        base_url: 'https://cpa.azurekiln.cn',
        revision: 'source:create',
        key_action: 'replace',
      },
    }),
    expect.any(Object)
  )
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

test('a successful CPA probe does not mask a save failure or prevent retry', async () => {
  const user = userEvent.setup()
  const saved = { ...sourceOne, id: 3, name: 'Third CPA' }
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({
      data: { success: true, data: { items: [credOne, credTwo] } },
    })
    .mockResolvedValueOnce(cpaProof('session'))
    .mockRejectedValueOnce(cpaError('CPA_STORAGE_UNAVAILABLE'))
    .mockResolvedValueOnce(cpaProof('session'))
    .mockResolvedValueOnce({ data: { success: true, data: saved } })
  await mountAccounts()
  await user.click(
    await screen.findByRole('button', { name: 'CPA sources (2)' })
  )
  const dialog = within(screen.getByRole('dialog'))
  await user.click(dialog.getByRole('button', { name: 'Add CPA source' }))
  await user.type(dialog.getByLabelText('Base URL'), saved.base_url)
  await user.type(dialog.getByLabelText('Management key'), 'synthetic-test')
  await user.click(dialog.getByRole('button', { name: 'Test CPA connection' }))
  await dialog.findByText('Connected (2 credentials)')
  const save = dialog.getByRole('button', { name: 'Save changes' })
  vi.mocked(api.get).mockResolvedValueOnce(cpaMethods('session'))
  await user.click(save)
  await dialog.findByText('Failed to save configuration')
  expect(
    dialog.queryByText('Connected (2 credentials)')
  ).not.toBeInTheDocument()
  expect(
    dialog.queryByText('Failed to load CPA credentials')
  ).not.toBeInTheDocument()
  expect(dialog.getByLabelText('Management key')).toHaveValue('synthetic-test')
  vi.mocked(api.get)
    .mockResolvedValueOnce(cpaMethods('session'))
    .mockRejectedValue(cpaError('CPA_REQUEST_FAILED'))
  await user.click(save)
  expect(await dialog.findByText(saved.name)).toBeVisible()
  expect(
    dialog.queryByText('Failed to save configuration')
  ).not.toBeInTheDocument()
  expect(post.mock.calls.map(([url]) => url)).toEqual([
    '/api/cpa/sources/test',
    '/api/verify',
    '/api/cpa/sources',
    '/api/verify',
    '/api/cpa/sources',
  ])
})

test('a failed CPA probe still allows saving the source', async () => {
  const user = userEvent.setup()
  const saved = { ...sourceOne, id: 3, name: 'Offline CPA' }
  const post = vi
    .spyOn(api, 'post')
    .mockRejectedValueOnce(cpaError('CPA_TIMEOUT'))
    .mockResolvedValueOnce(cpaProof('session'))
    .mockResolvedValueOnce({ data: { success: true, data: saved } })
  await mountAccounts()
  await user.click(
    await screen.findByRole('button', { name: 'CPA sources (2)' })
  )
  const dialog = within(screen.getByRole('dialog'))
  await user.click(dialog.getByRole('button', { name: 'Add CPA source' }))
  await user.type(dialog.getByLabelText('Base URL'), saved.base_url)
  await user.type(dialog.getByLabelText('Management key'), 'synthetic-test')
  await user.click(dialog.getByRole('button', { name: 'Test CPA connection' }))
  await dialog.findByText('Request failed')
  vi.mocked(api.get)
    .mockResolvedValueOnce(cpaMethods('session'))
    .mockRejectedValue(cpaError('CPA_REQUEST_FAILED'))
  await user.click(dialog.getByRole('button', { name: 'Save changes' }))
  expect(await dialog.findByText(saved.name)).toBeVisible()
  expect(post.mock.calls.map(([url]) => url)).toEqual([
    '/api/cpa/sources/test',
    '/api/verify',
    '/api/cpa/sources',
  ])
})

test.each(['replace', 'clear'] as const)(
  'CPA management key %s requires verification and cancellation preserves the draft',
  async (action) => {
    const user = userEvent.setup()
    const post = vi.spyOn(api, 'post').mockResolvedValue(cpaProof())
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: {
        success: true,
        data: { ...sourceOne, revision: 'rev-key-changed' },
      },
    })
    await mountAccounts()
    await user.click(
      await screen.findByRole('button', { name: 'CPA sources (2)' })
    )
    await user.click(
      within(screen.getByRole('dialog')).getAllByRole('button', {
        name: 'Edit',
      })[0]
    )
    let form = within(screen.getByRole('dialog', { name: 'Edit CPA source' }))
    if (action === 'replace') {
      await user.type(
        form.getByLabelText('Management key'),
        'synthetic-new-key'
      )
    } else {
      await user.click(
        form.getByRole('checkbox', { name: 'Clear saved management key' })
      )
    }
    await user.click(form.getByRole('button', { name: 'Save changes' }))
    let verification = within(
      await screen.findByRole('dialog', { name: 'Security verification' })
    )
    expect(put).not.toHaveBeenCalled()
    expect(post).not.toHaveBeenCalled()
    await user.click(verification.getByRole('button', { name: 'Cancel' }))
    form = within(
      await screen.findByRole('dialog', { name: 'Edit CPA source' })
    )
    if (action === 'replace') {
      expect(form.getByLabelText('Management key')).toHaveValue(
        'synthetic-new-key'
      )
    } else {
      expect(
        form.getByRole('checkbox', { name: 'Clear saved management key' })
      ).toBeChecked()
    }
    expect(put).not.toHaveBeenCalled()
    await user.click(form.getByRole('button', { name: 'Save changes' }))
    verification = within(
      await screen.findByRole('dialog', { name: 'Security verification' })
    )
    await user.type(
      verification.getByLabelText('Password', { selector: 'input' }),
      'synthetic-password'
    )
    await user.click(verification.getByRole('button', { name: 'Verify' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        scope: 'cpa.settings.update',
        context: {
          base_url: sourceOne.base_url,
          revision: `source:${sourceOne.id}:${sourceOne.revision}`,
          key_action: action,
        },
      }),
      expect.any(Object)
    )
    expect(put).toHaveBeenCalledWith(
      '/api/cpa/sources/1',
      expect.objectContaining(
        action === 'clear'
          ? { clear_key: true }
          : { management_key: 'synthetic-new-key' }
      ),
      expect.objectContaining({
        headers: { 'X-Security-Proof': 'synthetic-cpa-proof' },
        signal: expect.any(AbortSignal),
      })
    )
  }
)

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
  usage_fetched_at: 0,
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

// Stored server snapshot: this is what must render after a page reload with no
// browser-memory state and no extra usage request.
const cpaCredential: CpaCredential = {
  source_id: 1,
  source_name: 'Primary CPA',
  auth_index: 'synthetic-claude-index',
  name: 'cpa-record.json',
  provider: 'claude',
  status: 'active',
  disabled: false,
  unavailable: false,
  account_type: 'oauth',
  email: 'cpa-user@example.test',
  plan_type: 'pro',
  last_refresh: '2030-01-02T03:04:05Z',
  quota: { signals: {} },
  success: 0,
  failed: 0,
  usage_supported: true,
  usage_snapshot: {
    fetched_at: Math.floor(Date.now() / 1000) - 120,
    usage: {
      fetched_at: Math.floor(Date.now() / 1000) - 120,
      five_hour: { utilization: 42 },
      seven_day: { utilization: 88 },
    },
  },
}

function credentialRow(credential: CpaCredential) {
  return {
    kind: 'cpa',
    row_id: `cpa:${credential.source_id}:${credential.auth_index}`,
    source_key: `cpa:${credential.source_id}`,
    source_id: credential.source_id,
    source_name: credential.source_name,
    source_label: `CPA · ${credential.source_name}`,
    name: credential.name,
    platform: credential.provider,
    type: 'oauth',
    status: 'active',
    pinned: false,
    hidden: false,
    group_name: '',
    tags: [],
    credential,
  }
}

function localRow(account: Account) {
  return {
    kind: 'local',
    row_id: `local:${account.id}`,
    source_key: 'local',
    source_label: 'Local',
    name: account.name,
    platform: account.platform,
    type: account.type,
    status: account.status,
    pinned: false,
    hidden: false,
    group_name: '',
    tags: [],
    account,
  }
}

function credentialsResponse(items: unknown[], stats?: Record<string, number>) {
  return {
    data: {
      success: true,
      data: {
        items,
        total: items.length,
        page: 1,
        page_size: 20,
        groups: [],
        stats: stats ?? {
          all: items.filter((row) => !(row as { hidden?: boolean }).hidden)
            .length,
          normal: items.filter(
            (row) =>
              !(row as { hidden?: boolean }).hidden &&
              (row as { status?: string }).status === 'active'
          ).length,
          abnormal: items.filter(
            (row) =>
              !(row as { hidden?: boolean }).hidden &&
              (row as { status?: string }).status === 'error'
          ).length,
          disabled: items.filter(
            (row) =>
              !(row as { hidden?: boolean }).hidden &&
              (row as { status?: string }).status === 'disabled'
          ).length,
          hidden: items.filter((row) => (row as { hidden?: boolean }).hidden)
            .length,
        },
        errors: [],
      },
    },
  }
}

/** Serves one page of the list; a function is asked again on every read. */
function mockList(
  items: unknown[] | (() => unknown[]),
  sources: CpaSource[] = [sourceOne]
) {
  return vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: sources } }
    }
    if (url === '/api/account/credentials') {
      return credentialsResponse(typeof items === 'function' ? items() : items)
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
}

async function mountAccounts(options?: { pageSize?: string }) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  if (options?.pageSize) localStorage.setItem('page-size', options.pageSize)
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
  return client
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
})

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  vi.restoreAllMocks()
})

test('table cells stay inside the colgroup widths while cards size to their content', async () => {
  const user = userEvent.setup()
  const longReason =
    'Refresh token was revoked by the provider. Sign in to this account again to restore its access and its usage windows.'
  mockList([
    {
      ...localRow({
        ...localAccount,
        status: 'error',
        error_message: longReason,
      }),
      group_name: 'Team Alpha',
      tags: ['prod'],
    },
  ])
  await mountAccounts()

  const row = await screen.findByRole('row', { name: /Local Claude/ })
  const clamped = row.querySelectorAll('[data-cell-clamped="true"]')
  // account, status, usage, group_tags, expires_at, scheduling (the group is
  // set, the account has no expiry, so five of them render).
  expect(clamped.length).toBeGreaterThanOrEqual(4)
  for (const cell of clamped) {
    expect(cell).toHaveClass('w-0')
    expect(cell).toHaveClass('min-w-full')
  }
  // The clamp keeps the long reason inside the cell instead of pushing the
  // status column wider: the button truncates, not the table.
  expect(within(row).getByRole('button', { name: longReason })).toHaveClass(
    'truncate'
  )

  await user.click(screen.getByRole('button', { name: 'Card view' }))
  const card = await screen.findByRole('group', { name: /Local Claude/ })
  expect(card.querySelector('[data-cell-clamped]')).toBeNull()
  // Source and tags stay readable inside the card: no zero-width clamp.
  expect(within(card).getByText('Local')).toBeVisible()
  expect(within(card).getByText('prod')).toBeVisible()
})

test('stored CPA usage renders from the list payload without a browser-memory fetch', async () => {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne] } }
    }
    if (url === '/api/account/credentials') {
      return credentialsResponse([credentialRow(cpaCredential)])
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: {} },
  })

  await mountAccounts()

  const row = await screen.findByRole('row', {
    name: /cpa-user@example\.test/,
  })
  // The account and its plan say who it is; the file name is a detail.
  expect(within(row).getByText('cpa-user@example.test')).toBeVisible()
  expect(within(row).getByText('Pro')).toBeVisible()
  expect(row).not.toHaveTextContent('cpa-record.json')
  // Both windows render from `usage_snapshot`, including the threshold colour.
  expect(within(row).getByRole('progressbar', { name: '5h' })).toHaveAttribute(
    'aria-valuenow',
    '42'
  )
  expect(within(row).getByRole('progressbar', { name: '7d' })).toHaveAttribute(
    'aria-valuenow',
    '88'
  )
  expect(within(row).getByText('42%')).toBeVisible()
  expect(within(row).getByText('88%')).toBeVisible()
  // Freshness line instead of "usage has not been fetched".
  expect(within(row).getByText(/Updated/)).toBeVisible()
  expect(
    within(row).queryByText('Waiting for the first refresh')
  ).not.toBeInTheDocument()
  // No per-row usage request; the snapshot came with the list.
  const usagePosts = post.mock.calls.filter(([url]) =>
    String(url).includes('/usage')
  )
  expect(usagePosts).toHaveLength(0)
  expect(get).toHaveBeenCalled()
})

test('server expiry, not last refresh, drives the CPA expiry column', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne] } }
    }
    if (url === '/api/account/credentials') {
      return credentialsResponse([
        credentialRow({
          ...cpaCredential,
          access_token_expires_at: '2031-05-06T07:08:09Z',
        }),
      ])
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })

  await mountAccounts()
  const row = await screen.findByRole('row', {
    name: /cpa-user@example\.test/,
  })
  expect(within(row).getByText(/2031-05-06/)).toBeVisible()
  expect(within(row).queryByText(/2030-01-02/)).not.toBeInTheDocument()
})

test('batch edit submits only the checked local fields for a mixed selection', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne] } }
    }
    if (url === '/api/account/credentials') {
      return credentialsResponse([
        localRow(localAccount),
        credentialRow(cpaCredential),
      ])
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/account/batch/update') {
      return { data: { success: true, data: [{ id: 17, success: true }] } }
    }
    return { data: { success: true, data: [] } }
  })

  await mountAccounts()
  const localRowElement = await screen.findByRole('row', {
    name: /Local Claude/,
  })
  const cpaRowElement = await screen.findByRole('row', {
    name: /cpa-user@example\.test/,
  })
  await user.click(within(localRowElement).getByRole('checkbox'))
  await user.click(within(cpaRowElement).getByRole('checkbox'))

  const bulk = screen.getByRole('toolbar', { name: /Bulk actions/ })
  await user.click(within(bulk).getByRole('button', { name: 'Batch edit' }))
  const dialog = await screen.findByRole('dialog', { name: 'Batch edit' })
  // The mixed selection explains the local-only scope.
  expect(
    within(dialog).getByText('Applies only to 1 local accounts')
  ).toBeVisible()

  await user.click(within(dialog).getByRole('checkbox', { name: 'Priority' }))
  await user.type(within(dialog).getByLabelText('Priority value'), '7')
  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))

  await waitFor(() => {
    const updateCall = post.mock.calls.find(([url]) =>
      String(url).includes('/api/account/batch/update')
    )
    expect(updateCall).toBeDefined()
    expect(updateCall?.[1]).toEqual({ ids: [17], patch: { priority: 7 } })
  })
  // Unchecked fields never travel: metadata stayed untouched.
  expect(
    post.mock.calls.some(([url]) =>
      String(url).includes('/credentials/metadata')
    )
  ).toBe(false)
})

test('batch edit offers a proxy that comes after the first hundred', async () => {
  const user = userEvent.setup()
  const proxies = Array.from({ length: 101 }, (_, index) => ({
    id: index + 1,
    name: `Proxy ${index + 1}`,
  }))
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, options) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/account/credentials') {
      return credentialsResponse([localRow(localAccount)])
    }
    if (url === '/api/proxy/') {
      const page = (options?.params as { p: number } | undefined)?.p ?? 1
      const items = proxies.slice((page - 1) * 100, page * 100)
      return { data: { success: true, data: { items, total: 101 } } }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/account/batch/update') {
      return { data: { success: true, data: [{ id: 17, success: true }] } }
    }
    return { data: { success: true, data: [] } }
  })

  await mountAccounts()
  const row = await screen.findByRole('row', { name: /Local Claude/ })
  await user.click(within(row).getByRole('checkbox'))
  const bulk = screen.getByRole('toolbar', { name: /Bulk actions/ })
  await user.click(within(bulk).getByRole('button', { name: 'Batch edit' }))
  const dialog = await screen.findByRole('dialog', { name: 'Batch edit' })
  await user.click(within(dialog).getByRole('checkbox', { name: 'Proxy' }))
  const picker = within(dialog).getByRole('combobox', { name: 'Proxy' })
  await user.clear(picker)
  await user.type(picker, 'Proxy 101')
  await user.click(
    await screen.findByRole('option', { name: 'Proxy 101 (#101)' })
  )
  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/account/batch/update',
      { ids: [17], patch: { proxy_id: 101 } },
      expect.anything()
    )
  )
  // Enabled subscription nodes can be bound too, so they are not left out.
  for (const [url, options] of get.mock.calls) {
    if (url === '/api/proxy/') {
      expect(options?.params).not.toHaveProperty('exclude_nodes')
    }
  }
})

test('partial batch failure keeps failed rows selected and names each reason', async () => {
  const user = userEvent.setup()
  const secondAccount: Account = {
    ...localAccount,
    id: 18,
    name: 'Second Claude',
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/account/credentials') {
      return credentialsResponse([
        localRow(localAccount),
        localRow(secondAccount),
      ])
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/account/batch/update') {
      return {
        data: {
          success: true,
          data: [
            { id: 17, success: true },
            {
              id: 18,
              success: false,
              message: 'Account changed; reload and try again',
            },
          ],
        },
      }
    }
    return { data: { success: true, data: [] } }
  })

  await mountAccounts()
  const first = await screen.findByRole('row', { name: /Local Claude/ })
  const second = await screen.findByRole('row', { name: /Second Claude/ })
  await user.click(within(first).getByRole('checkbox'))
  await user.click(within(second).getByRole('checkbox'))

  const bulk = screen.getByRole('toolbar', { name: /Bulk actions/ })
  await user.click(within(bulk).getByRole('button', { name: 'Batch edit' }))
  const dialog = await screen.findByRole('dialog', { name: 'Batch edit' })
  await user.click(
    within(dialog).getByRole('checkbox', { name: 'Concurrency' })
  )
  await user.type(within(dialog).getByLabelText('Concurrency value'), '4')
  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))

  const stillOpen = await screen.findByRole('dialog', { name: 'Batch edit' })
  expect(
    within(stillOpen).getByText('Account changed; reload and try again')
  ).toBeVisible()
  // Close the dialog: the failed row must stay selected so the operator can
  // retry just that one, while the successful row is released.
  await user.click(within(stillOpen).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => {
    expect(
      screen.queryByRole('dialog', { name: 'Batch edit' })
    ).not.toBeInTheDocument()
  })
  const secondAgain = await screen.findByRole('row', {
    name: /Second Claude/,
  })
  const firstAgain = await screen.findByRole('row', { name: /Local Claude/ })
  expect(within(secondAgain).getByRole('checkbox')).toBeChecked()
  expect(within(firstAgain).getByRole('checkbox')).not.toBeChecked()
})

test('a card holds the same facts as the row in the list', async () => {
  const user = userEvent.setup()
  mockList([
    {
      ...credentialRow({
        ...cpaCredential,
        status: 'error',
        status_message: 'Refresh token was revoked',
        access_token_expires_at: '2031-05-06T12:00:00Z',
      }),
      pinned: true,
      group_name: 'Team Alpha',
      tags: ['prod'],
    },
    localRow(localAccount),
  ])
  await mountAccounts()

  const facts = async (role: 'row' | 'group') => {
    const item = within(
      await screen.findByRole(role, { name: 'cpa-user@example.test' })
    )
    expect(item.getByRole('img', { name: 'Claude' })).toBeVisible()
    expect(item.getByLabelText('Pinned')).toBeVisible()
    for (const text of [
      'cpa-user@example.test',
      'Pro',
      'Error',
      'Primary CPA',
      'Team Alpha',
      '2031-05-06',
      '42%',
      '88%',
    ]) {
      expect(item.getAllByText(text)).toHaveLength(1)
    }
    expect(
      item.getByRole('button', { name: 'Refresh token was revoked' })
    ).toBeVisible()
    return item
  }
  await facts('row')
  await user.click(screen.getByRole('button', { name: 'Card view' }))
  const card = await facts('group')
  expect(card.getByText('prod')).toBeVisible()
  expect(screen.queryByRole('table')).not.toBeInTheDocument()

  // Cards have no header row, so the page is selected from above them.
  await user.click(screen.getByRole('checkbox', { name: 'Select all' }))
  expect(
    screen.getByRole('toolbar', { name: 'Bulk actions for 2 selected records' })
  ).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Clear selection' }))

  await user.click(screen.getByRole('button', { name: 'Table view' }))
  expect(await screen.findByRole('row', { name: /Local Claude/ })).toBeVisible()
})

test('only credentials that look the same carry a mark', async () => {
  const team = { ...cpaCredential, auth_index: 'synthetic-team-a1b2' }
  const plus = {
    ...cpaCredential,
    auth_index: 'synthetic-plus-c3d4',
    plan_type: 'max_5x',
  }
  const elsewhere = {
    ...cpaCredential,
    source_id: 2,
    source_name: 'Backup CPA',
    auth_index: 'synthetic-other-e5f6',
  }
  mockList(
    [credentialRow(team), credentialRow(plus), credentialRow(elsewhere)],
    [sourceOne, { ...sourceOne, id: 2, name: 'Backup CPA' }]
  )
  await mountAccounts()
  const rows = await screen.findAllByRole('row', {
    name: 'cpa-user@example.test',
  })
  expect(within(rows[0]).getByText('#a1b2')).toBeVisible()
  expect(within(rows[1]).getByText('#c3d4')).toBeVisible()
  expect(within(rows[1]).getByText('Max 5x')).toBeVisible()
  expect(rows[2]).not.toHaveTextContent('#')
})

test('a failing credential says why in one line that opens to what to do', async () => {
  const user = userEvent.setup()
  const reason = 'invalid_grant: the refresh token was already used'
  mockList([
    localRow({ ...localAccount, status: 'error', error_message: reason }),
    localRow({ ...localAccount, id: 18, name: 'Paused', quota_paused: true }),
    localRow({
      ...localAccount,
      id: 19,
      name: 'Cooling',
      rate_limit_reset_at: Math.floor(Date.now() / 1000) + 3600,
    }),
    localRow({ ...localAccount, id: 20, name: 'Off', status: 'disabled' }),
  ])
  await mountAccounts()
  const failed = await screen.findByRole('row', { name: /Local Claude/ })
  expect(within(failed).getByText('Token expired')).toBeVisible()
  await user.click(within(failed).getByRole('button', { name: reason }))
  const popover = await screen.findByRole('dialog', { name: 'Token expired' })
  expect(within(popover).getByText(reason)).toBeVisible()
  expect(
    within(popover).getByText(
      'Sign in again or replace the credential, then refresh its usage.'
    )
  ).toBeVisible()
  // Reading the reason is not opening the account.
  expect(
    screen.queryByRole('dialog', { name: 'Account details' })
  ).not.toBeInTheDocument()

  const status = (name: string) =>
    within(screen.getByRole('row', { name: new RegExp(name) }))
  expect(status('Paused').getByText('Quota exhausted')).toBeVisible()
  expect(
    status('Paused').getByRole('button', { name: /once its quota resets/ })
  ).toBeVisible()
  expect(
    status('Cooling').getByRole('button', { name: /^Cooldown ends at / })
  ).toBeVisible()
  // The administrator turned this one off, so there is nothing to explain.
  expect(status('Off').getByText('Disabled')).toBeVisible()
  expect(
    status('Off')
      .getAllByRole('button')
      .map((button) => button.getAttribute('aria-label'))
  ).toEqual(['Refresh usage for Off', 'Edit', 'More actions for Off'])
})

test('a first usage the server is still fetching appears without a click', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  try {
    const waiting = { ...cpaCredential, usage_snapshot: undefined }
    const stopped = {
      ...waiting,
      source_id: 2,
      source_name: 'Paused CPA',
      auth_index: 'synthetic-paused-index',
      email: 'paused@example.test',
    }
    let fetched = false
    const get = mockList(
      () => [
        credentialRow(fetched ? cpaCredential : waiting),
        credentialRow(stopped),
      ],
      [sourceOne, { ...sourceOne, id: 2, name: 'Paused CPA', enabled: false }]
    )
    const reads = () =>
      get.mock.calls.filter(([url]) => url === '/api/account/credentials')
        .length
    await mountAccounts()
    const row = await screen.findByRole('row', { name: /cpa-user/ })
    expect(
      await within(row).findByText('Waiting for the first refresh')
    ).toBeVisible()
    // Nobody fetches a source that is turned off, so its row promises nothing.
    expect(
      within(screen.getByRole('row', { name: /paused@/ })).queryByText(
        'Waiting for the first refresh'
      )
    ).not.toBeInTheDocument()

    fetched = true
    const before = reads()
    await vi.advanceTimersByTimeAsync(15_000)
    expect(await within(row).findByText('42%')).toBeVisible()
    expect(reads()).toBe(before + 1)
    // With every usage in place the list stops asking.
    await vi.advanceTimersByTimeAsync(60_000)
    expect(reads()).toBe(before + 1)
  } finally {
    vi.useRealTimers()
  }
})

test('searching and filtering keep the page as it is while new rows load', async () => {
  const user = userEvent.setup()
  const answers: (() => void)[] = []
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, options) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne] } }
    }
    if (url === '/api/account/credentials') {
      const params = (options?.params ?? {}) as Record<string, unknown>
      if (!params.keyword) return credentialsResponse([localRow(localAccount)])
      await new Promise<void>((resolve) => answers.push(resolve))
      return credentialsResponse([
        localRow({ ...localAccount, id: 18, name: 'Found Claude' }),
      ])
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  await mountAccounts()
  await screen.findByRole('row', { name: /Local Claude/ })

  const search = screen.getByPlaceholderText('Filter by name...')
  await user.type(search, 'found')
  await waitFor(() => expect(answers).toHaveLength(1))
  expect(screen.getByRole('row', { name: /Local Claude/ })).toBeVisible()
  expect(screen.getByRole('button', { name: /^All/ })).toHaveTextContent('1')
  answers[0]()
  expect(await screen.findByRole('row', { name: /Found Claude/ })).toBeVisible()
  expect(search).toHaveFocus()
  expect(search).toHaveValue('found')

  await user.click(screen.getByRole('button', { name: 'Expand' }))
  await user.click(screen.getByRole('button', { name: 'Type' }))
  await user.click(await screen.findByRole('option', { name: 'OAuth' }))
  await waitFor(() => expect(answers).toHaveLength(2))
  expect(
    get.mock.calls
      .filter(([url]) => url === '/api/account/credentials')
      .at(-1)?.[1]?.params
  ).toMatchObject({ keyword: 'found', type: 'oauth' })
  // The filters that were opened stay open for the next choice.
  expect(screen.getByRole('button', { name: 'Status' })).toBeVisible()
  answers[1]()
})

test('a chosen column stays on the next page and after a reload', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockImplementation(async (url, options) => {
    if (url === '/api/account/credentials') {
      const params = (options?.params ?? {}) as Record<string, unknown>
      const response = credentialsResponse([
        localRow(
          params.p === 2
            ? { ...localAccount, id: 18, name: 'Second Claude' }
            : localAccount
        ),
      ])
      response.data.data.total = 2
      return response
    }
    if (url === '/api/cpa/sources') return { data: { success: true, data: [] } }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  await mountAccounts({ pageSize: '1' })
  await screen.findByRole('row', { name: /Local Claude/ })
  await user.click(screen.getByRole('button', { name: 'View' }))
  await user.click(
    await screen.findByRole('menuitemcheckbox', { name: 'Scheduling' })
  )
  await user.keyboard('{Escape}')
  // The scheduling numbers wrap inside their 150px cell instead of covering
  // the next column.
  const firstRow = screen.getByRole('row', { name: /Local Claude/ })
  expect(firstRow.querySelector('dl')).toHaveClass('flex-wrap')
  await user.click(screen.getByRole('button', { name: 'Go to next page' }))
  await screen.findByRole('row', { name: /Second Claude/ })
  expect(screen.getByRole('columnheader', { name: 'Scheduling' })).toBeVisible()

  cleanup()
  await mountAccounts({ pageSize: '1' })
  await screen.findByRole('row', { name: /Local Claude/ })
  expect(screen.getByRole('columnheader', { name: 'Scheduling' })).toBeVisible()
})

test('a usage refresh goes on while another page is opened', async () => {
  const user = userEvent.setup()
  mockList([localRow(localAccount)])
  let finish: () => void = () => undefined
  vi.spyOn(api, 'post').mockImplementation(async () => {
    await new Promise<void>((resolve) => {
      finish = resolve
    })
    return { data: { success: true, data: [{ id: 17, success: true }] } }
  })
  await mountAccounts()
  await screen.findByRole('row', { name: /Local Claude/ })
  await user.click(screen.getByRole('button', { name: 'Refresh usage' }))
  const progress = { name: 'Refreshing usage 0/1' }
  expect(await screen.findByRole('button', progress)).toBeDisabled()
  await user.click(screen.getByRole('button', { name: /^Disabled/ }))
  expect(screen.getByRole('button', progress)).toBeDisabled()
  finish()
  expect(
    await screen.findByText('Usage refreshed: 1 done, 0 failed')
  ).toBeVisible()
  expect(screen.getByRole('button', { name: 'Refresh usage' })).toBeEnabled()
})

test('the header refresh sends every credential on the list, even with a CPA row selected', async () => {
  const user = userEvent.setup()
  const secondCpa: CpaCredential = {
    ...cpaCredential,
    auth_index: 'synthetic-second-index',
    email: 'second@example.test',
  }
  mockList([
    localRow(localAccount),
    credentialRow(cpaCredential),
    credentialRow(secondCpa),
  ])
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/account/batch/refresh-usage') {
      return { data: { success: true, data: [] } }
    }
    return { data: { success: true, data: [] } }
  })

  await mountAccounts()
  // The header refresh is the only one before a row is selected.
  const headerRefresh = screen.getByRole('button', { name: 'Refresh usage' })
  const firstCpaRow = await screen.findByRole('row', {
    name: /cpa-user@example\.test/,
  })
  await user.click(within(firstCpaRow).getByRole('checkbox'))

  await user.click(headerRefresh)
  await waitFor(() => {
    const refreshCalls = post.mock.calls.filter(
      ([url]) => url === '/api/account/batch/refresh-usage'
    )
    expect(refreshCalls.length).toBeGreaterThan(0)
    const body = refreshCalls[0]?.[1] as {
      ids?: number[]
      cpa?: { source_id: number; auth_index: string }[]
    }
    expect(body.ids).toEqual([17])
    expect(body.cpa).toEqual(
      expect.arrayContaining([
        { source_id: 1, auth_index: 'synthetic-claude-index' },
        { source_id: 1, auth_index: 'synthetic-second-index' },
      ])
    )
    expect(body.cpa).toHaveLength(2)
  })
})

test('a reload that fails keeps the list and says so', async () => {
  const get = mockList([localRow(localAccount)])
  const client = await mountAccounts()
  await screen.findByRole('row', { name: /Local Claude/ })
  get.mockRejectedValue(new Error('gateway went away'))
  await client.invalidateQueries()
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Failed to load accounts · gateway went away'
  )
  expect(screen.getByRole('row', { name: /Local Claude/ })).toBeVisible()
})

test('an empty gateway offers every way to add the first credential', async () => {
  const user = userEvent.setup()
  mockList([], [])
  await mountAccounts()
  expect(await screen.findByText('No accounts found')).toBeVisible()
  expect(screen.queryByRole('table')).not.toBeInTheDocument()
  expect(
    screen.queryByRole('region', { name: 'Account filters' })
  ).not.toBeInTheDocument()

  const add = () => screen.getAllByRole('button', { name: 'Add credential' })
  expect(add()).toHaveLength(2)
  for (const [item, dialog] of [
    ['Local account', 'Create account'],
    ['Import accounts', 'Import accounts'],
    ['CPA source', 'Add CPA source'],
  ]) {
    await user.click(add()[1])
    await user.click(await screen.findByRole('menuitem', { name: item }))
    const opened = await screen.findByRole('dialog', { name: dialog })
    await user.click(
      within(opened).getAllByRole('button', { name: /^(Cancel|Close)$/ })[0]
    )
    await waitFor(() => expect(opened).not.toBeInTheDocument())
  }
})

test('changing pages clears selection instead of restoring it on return', async () => {
  const user = userEvent.setup()
  const secondAccount: Account = {
    ...localAccount,
    id: 18,
    name: 'Second Claude',
  }
  const requestedPages: number[] = []
  vi.spyOn(api, 'get').mockImplementation(async (url, options) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      const params = (options?.params ?? {}) as Record<string, unknown>
      const requestedPage = Number(params.p ?? 1)
      requestedPages.push(requestedPage)
      return {
        data: {
          success: true,
          data: {
            items: [
              requestedPage === 2
                ? localRow(secondAccount)
                : localRow(localAccount),
            ],
            total: 2,
            groups: [],
            errors: [],
          },
        },
      }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })

  const previousPageSize = localStorage.getItem('page-size')
  try {
    await mountAccounts({ pageSize: '1' })
    const first = await screen.findByRole('row', { name: /Local Claude/ })
    await user.click(within(first).getByRole('checkbox'))
    expect(within(first).getByRole('checkbox')).toBeChecked()

    await user.click(screen.getByRole('button', { name: 'Go to next page' }))
    const next = await screen.findByRole('row', { name: /Second Claude/ })
    await waitFor(() => expect(requestedPages.at(-1)).toBe(2))
    expect(within(next).getByRole('checkbox')).not.toBeChecked()
    await user.click(
      screen.getByRole('button', { name: 'Go to previous page' })
    )
    const back = await screen.findByRole('row', { name: /Local Claude/ })
    await waitFor(() => expect(requestedPages.at(-1)).toBe(1))
    expect(within(back).getByRole('checkbox')).not.toBeChecked()
    await waitFor(() =>
      expect(screen.queryByRole('toolbar', { name: /Bulk actions/ })).toBeNull()
    )
  } finally {
    if (previousPageSize === null) localStorage.removeItem('page-size')
    else localStorage.setItem('page-size', previousPageSize)
  }
})

test('changing visibility filters clears selection instead of restoring it on return', async () => {
  const user = userEvent.setup()
  const hiddenAccount: Account = {
    ...localAccount,
    id: 19,
    name: 'Hidden Claude',
  }
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, options) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      const params = (options?.params ?? {}) as Record<string, unknown>
      const isHidden = params.visibility === 'hidden'
      return {
        data: {
          success: true,
          data: {
            items: [localRow(isHidden ? hiddenAccount : localAccount)],
            total: 1,
            groups: [],
            errors: [],
          },
        },
      }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })

  await mountAccounts()
  const first = await screen.findByRole('row', { name: /Local Claude/ })
  await user.click(within(first).getByRole('checkbox'))
  expect(within(first).getByRole('checkbox')).toBeChecked()

  await user.click(screen.getByRole('button', { name: /^Hidden/ }))
  const hiddenRow = await screen.findByRole('row', { name: /Hidden Claude/ })
  expect(within(hiddenRow).getByRole('checkbox')).not.toBeChecked()
  await waitFor(() => {
    const calls = get.mock.calls.filter(
      ([url]) => url === '/api/account/credentials'
    )
    expect(calls.at(-1)?.[1]?.params).toMatchObject({ visibility: 'hidden' })
  })
  await user.click(screen.getByRole('button', { name: /^Hidden/ }))
  const returned = await screen.findByRole('row', { name: /Local Claude/ })
  expect(within(returned).getByRole('checkbox')).not.toBeChecked()
  await waitFor(() =>
    expect(screen.queryByRole('toolbar', { name: /Bulk actions/ })).toBeNull()
  )
})

test('stat chips filter the list and exclude hidden rows from "All"', async () => {
  const user = userEvent.setup()
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/account/credentials') {
      return credentialsResponse([localRow(localAccount)])
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })

  await mountAccounts()
  await screen.findByRole('row', { name: /Local Claude/ })

  const all = screen.getByRole('button', { name: /^All/ })
  expect(all).toHaveAttribute('aria-pressed', 'true')
  for (const [name, params] of [
    [/^Healthy/, { status: 'active', visibility: 'visible' }],
    [/^Healthy/, { visibility: 'visible' }],
  ] as const) {
    await user.click(screen.getByRole('button', { name }))
    await waitFor(() =>
      expect(
        get.mock.calls
          .filter(([url]) => url === '/api/account/credentials')
          .at(-1)?.[1]?.params
      ).toMatchObject(params)
    )
    expect(screen.getByRole('button', { name })).toHaveAttribute(
      'aria-pressed',
      String('status' in params)
    )
  }
  await user.click(screen.getByRole('button', { name: /^Hidden/ }))
  await waitFor(() => {
    const calls = get.mock.calls.filter(
      ([url]) => url === '/api/account/credentials'
    )
    expect(calls.at(-1)?.[1]?.params).toMatchObject({
      visibility: 'hidden',
    })
  })
  // Re-clicking the active chip clears it back to the unfiltered list.
  await user.click(screen.getByRole('button', { name: /^Hidden/ }))
  await waitFor(() => {
    const calls = get.mock.calls.filter(
      ([url]) => url === '/api/account/credentials'
    )
    expect(calls.at(-1)?.[1]?.params).toMatchObject({
      visibility: 'visible',
    })
  })
  expect(screen.getByRole('button', { name: /^All/ })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
})

test('partial metadata batch failure reports the unupdated count and keeps every selected row', async () => {
  const user = userEvent.setup()
  const secondAccount: Account = {
    ...localAccount,
    id: 18,
    name: 'Second Claude',
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/account/credentials') {
      return credentialsResponse([
        localRow(localAccount),
        localRow(secondAccount),
      ])
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  const patch = vi.spyOn(api, 'patch').mockImplementation(async (url) => {
    if (url === '/api/account/credentials/metadata') {
      return { data: { success: true, data: { updated: 1 } } }
    }
    return { data: { success: true, data: {} } }
  })

  await mountAccounts()
  const first = await screen.findByRole('row', { name: /Local Claude/ })
  const second = await screen.findByRole('row', { name: /Second Claude/ })
  await user.click(within(first).getByRole('checkbox'))
  await user.click(within(second).getByRole('checkbox'))

  const bulk = screen.getByRole('toolbar', { name: /Bulk actions/ })
  await user.click(within(bulk).getByRole('button', { name: 'Batch edit' }))
  const dialog = await screen.findByRole('dialog', { name: 'Batch edit' })
  await user.click(within(dialog).getByRole('checkbox', { name: 'Group' }))
  await user.type(within(dialog).getByLabelText('Group name'), 'team-alpha')
  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))

  expect(patch).toHaveBeenCalledWith(
    '/api/account/credentials/metadata',
    expect.objectContaining({ group_name: 'team-alpha' }),
    expect.anything()
  )
  const stillOpen = await screen.findByRole('dialog', { name: 'Batch edit' })
  expect(
    within(stillOpen).getByText('1 accounts were not updated')
  ).toBeVisible()
  expect(
    within(stillOpen).getByText('Failed to update account metadata')
  ).toBeVisible()
  await user.click(within(stillOpen).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Batch edit' })
    ).not.toBeInTheDocument()
  )
  const firstAgain = await screen.findByRole('row', { name: /Local Claude/ })
  const secondAgain = await screen.findByRole('row', { name: /Second Claude/ })
  expect(within(firstAgain).getByRole('checkbox')).toBeChecked()
  expect(within(secondAgain).getByRole('checkbox')).toBeChecked()
})

test('stat chip counts match the status each chip filters, and rate limit is separately filterable', async () => {
  const user = userEvent.setup()
  const rateLimited: Account = {
    ...localAccount,
    id: 19,
    name: 'Rate Limited Claude',
    status: 'error',
    rate_limit_reset_at: Math.floor(Date.now() / 1000) + 3600,
  }
  const errored: Account = {
    ...localAccount,
    id: 20,
    name: 'Errored Claude',
    status: 'error',
  }
  const disabled: Account = {
    ...localAccount,
    id: 21,
    name: 'Disabled Claude',
    status: 'disabled',
  }
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/account/credentials') {
      return credentialsResponse([
        localRow(localAccount),
        localRow(rateLimited),
        localRow(errored),
        localRow(disabled),
        {
          ...localRow({ ...localAccount, id: 22, name: 'Hidden Claude' }),
          hidden: true,
        },
      ])
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })

  await mountAccounts()
  await screen.findByRole('row', { name: /Local Claude/ })
  const stats = screen.getByRole('group', { name: 'Account statistics' })
  expect(stats).toHaveAttribute(
    'title',
    'Statistics cover all matching credentials'
  )
  expect(within(stats).getByRole('button', { name: /^All/ })).toHaveTextContent(
    '4'
  )
  expect(
    within(stats).getByRole('button', { name: /^Healthy/ })
  ).toHaveTextContent('1')
  expect(
    within(stats).getByRole('button', { name: /^Abnormal/ })
  ).toHaveTextContent('2')
  expect(
    within(stats).getByRole('button', { name: /^Disabled/ })
  ).toHaveTextContent('1')
  expect(
    within(stats).getByRole('button', { name: /^Hidden/ })
  ).toHaveTextContent('1')

  await user.click(within(stats).getByRole('button', { name: /^Abnormal/ }))
  await waitFor(() => {
    const calls = get.mock.calls.filter(
      ([url]) => url === '/api/account/credentials'
    )
    expect(calls.at(-1)?.[1]?.params).toMatchObject({
      status: 'error',
    })
  })
  await waitFor(() =>
    expect(
      within(
        screen.getByRole('group', { name: 'Account statistics' })
      ).getByRole('button', { name: /^Abnormal/ })
    ).toHaveAttribute('aria-pressed', 'true')
  )
})

test('a pin disables the row menu while saving and re-sorts the row on refetch', async () => {
  const user = userEvent.setup()
  let pinned = false
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/account/credentials') {
      // After the pin the server re-sorts the pinned row to the top.
      const rows = [
        { ...localRow(localAccount), pinned },
        localRow({ ...localAccount, id: 18, name: 'Second Claude' }),
      ]
      return credentialsResponse(
        pinned ? [rows[0], rows[1]] : [rows[1], rows[0]]
      )
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  let releasePatch!: () => void
  const patch = vi.spyOn(api, 'patch').mockImplementation(async (url) => {
    if (url === '/api/account/credentials/metadata') {
      await new Promise<void>((resolve) => {
        releasePatch = resolve
      })
      pinned = true
      return { data: { success: true, data: { updated: 1 } } }
    }
    return { data: { success: true, data: {} } }
  })

  await mountAccounts()
  // The unpinned row starts below the other row.
  const second = await screen.findByRole('row', { name: /Second Claude/ })
  const first = await screen.findByRole('row', { name: /Local Claude/ })
  expect(within(first).queryByLabelText('Pinned')).not.toBeInTheDocument()

  // Pin the second row from its overflow menu.
  await user.click(
    within(first).getByRole('button', { name: 'More actions for Local Claude' })
  )
  await user.click(await screen.findByRole('menuitem', { name: 'Pin' }))

  // While the patch is saving the row menu trigger is disabled.
  await waitFor(() => {
    expect(
      within(first).getByRole('button', {
        name: 'More actions for Local Claude',
      })
    ).toHaveAttribute('aria-disabled', 'true')
  })
  // The other row's menu stays usable.
  expect(
    within(second).getByRole('button', {
      name: 'More actions for Second Claude',
    })
  ).not.toHaveAttribute('aria-disabled')

  await waitFor(() =>
    expect(patch).toHaveBeenCalledWith(
      '/api/account/credentials/metadata',
      { items: [{ kind: 'local', account_id: 17 }], pinned: true },
      expect.anything()
    )
  )

  // Let the save finish; the refetch re-sorts the pinned row to the top.
  releasePatch()
  await waitFor(() =>
    expect(within(first).getByLabelText('Pinned')).toBeInTheDocument()
  )
  // The row moved to the top.
  const rows = screen.getAllByRole('row', { name: /Claude/ })
  expect(rows[0]).toBe(first)
  expect(rows[1]).toBe(second)
  // The menu trigger is usable again and opens.
  const trigger = within(first).getByRole('button', {
    name: 'More actions for Local Claude',
  })
  expect(trigger).not.toHaveAttribute('aria-disabled')
  await user.click(trigger)
  expect(await screen.findByRole('menuitem', { name: 'Unpin' })).toBeVisible()
})

test('the rate-limited status filter is answered by the server across pages', async () => {
  const user = userEvent.setup()
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/account/credentials') {
      return credentialsResponse([localRow(localAccount)])
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })

  await mountAccounts()
  await screen.findByRole('row', { name: /Local Claude/ })
  await user.click(screen.getByRole('button', { name: 'Expand' }))
  await user.click(screen.getByRole('button', { name: 'Status' }))
  await user.click(await screen.findByRole('option', { name: 'Rate limited' }))
  await waitFor(() => {
    const calls = get.mock.calls.filter(
      ([url]) => url === '/api/account/credentials'
    )
    // The server, not the current page, applies the derived condition.
    expect(calls.at(-1)?.[1]?.params).toMatchObject({
      status: 'rate_limited',
    })
  })
})

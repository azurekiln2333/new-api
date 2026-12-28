import {
  QueryClient,
  QueryClientProvider,
  QueryObserver,
} from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  act,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { useSidebarData } from '@/hooks/use-sidebar-data'
import { api } from '@/lib/api'
import { Route as AccountsRoute } from '@/routes/_authenticated/accounts'
import { useAuthStore } from '@/stores/auth-store'

import type { CNBOrganization } from '../../cnb-types'
import { Accounts } from '../../index'
import { accountFormDefaults, accountFormPayload } from '../../lib/account-form'
import type { Account, AccountUsage } from '../../types'
import { platformIconKey } from '../account-platform'
import { AccountUsageCell } from '../account-usage-cell'
import { AccountsDetailsDialog } from '../accounts-details-dialog'
import { AccountsImportResult } from '../accounts-import-dialog'
import { AccountsMutateDrawer } from '../accounts-mutate-drawer'
import { AccountsProvider } from '../accounts-provider'

const clients: QueryClient[] = []
const account: Account = {
  id: 17,
  name: 'Synthetic Claude',
  notes: 'saved note',
  platform: 'anthropic',
  type: 'oauth',
  credentials_masked: { access_token: 'set', refresh_token: 'set' },
  extra: {},
  proxy_id: null,
  proxy_pending: false,
  concurrency: 3,
  priority: 50,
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

const cnbAccount: Account = {
  ...account,
  id: 42,
  name: 'Synthetic CNB organization',
  platform: 'cnb',
  type: 'apikey',
  credentials_masked: { apiKey: 'set' },
  usage_snapshot: {
    fetched_at: 1_900_000_020,
    quota_buckets: [
      {
        id: 'credits',
        kind: 'credits',
        label: 'CNB credits',
        unit: 'credits',
        state: 'known',
        total: 10,
        used: 4,
        remaining: 6,
        frozen: 0,
      },
    ],
  },
  usage_fetched_at: 1_900_000_020,
}

const cnbOrganization: CNBOrganization = {
  id: 42,
  org: 'synthetic-org',
  name: 'Synthetic CNB organization',
  repo: 'synthetic-org/repository',
  endpoint: 'https://synthetic-org-9001.cnb.run',
  upstream_mode: 'inherit',
  status: 'online',
  enabled: true,
  registered_at: 1_900_000_000,
  probed_at: 1_900_000_010,
  registration_token_configured: true,
  registration_token_masked: '••••••••',
  account_ids: [42],
  revision: '17',
  quota_state: 'known',
  quota_snapshot: cnbAccount.usage_snapshot,
}

function unifiedLocalResponse(
  accounts: Account[],
  total = accounts.length,
  params?: { p?: number; page_size?: number }
) {
  const p = params?.p ?? 1
  const pageSize = params?.page_size ?? 20
  const pageItems = accounts.slice((p - 1) * pageSize, p * pageSize)
  return {
    data: {
      success: true,
      data: {
        items: pageItems.map((item) => ({
          kind: 'local',
          row_id: `local:${item.id}`,
          source_key: 'local',
          source_label: 'Local',
          name: item.name,
          platform: item.platform,
          type: item.type,
          status: item.status,
          pinned: false,
          hidden: false,
          group_name: '',
          tags: [],
          account: item,
        })),
        total,
        page: p,
        page_size: pageSize,
        groups: [],
        errors: [],
      },
    },
  }
}

function wrapper(children: React.ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
})

afterEach(() => {
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  sessionStorage.clear()
  vi.restoreAllMocks()
})

test.each([1, 10])(
  'non-root role %s loses the Accounts menu and cannot open the direct route',
  async (role) => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    })
    clients.push(client)
    client.setQueryData(['status'], { SidebarModulesAdmin: '', chats: [] })
    const sidebar = renderHook(() => useSidebarData(), {
      wrapper: (props: { children: React.ReactNode }) => (
        <QueryClientProvider client={client}>
          {props.children}
        </QueryClientProvider>
      ),
    })
    expect(
      sidebar.result.current.navGroups
        .flatMap((group) => group.items)
        .some((item) => item.url === '/accounts')
    ).toBe(true)
    act(() =>
      useAuthStore
        .getState()
        .auth.setUser({ id: 2, username: 'non-root', role })
    )
    expect(
      sidebar.result.current.navGroups
        .flatMap((group) => group.items)
        .some((item) => item.url === '/accounts')
    ).toBe(false)
    const get = vi.spyOn(api, 'get')
    const root = createRootRoute()
    const authenticated = createRoute({
      getParentRoute: () => root,
      id: '_authenticated',
    })
    const accounts = createRoute({
      getParentRoute: () => authenticated,
      path: 'accounts/',
      beforeLoad: AccountsRoute.options.beforeLoad as () => void,
      component: Accounts,
    })
    const denied = createRoute({
      getParentRoute: () => root,
      path: '403',
      component: () => <p>403</p>,
    })
    const router = createRouter({
      routeTree: root.addChildren([
        authenticated.addChildren([accounts]),
        denied,
      ]),
      history: createMemoryHistory({ initialEntries: ['/accounts'] }),
    })
    render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    )
    expect(await screen.findByText('403')).toBeVisible()
    expect(router.state.location.pathname).toBe('/403')
    expect(
      screen.queryByRole('heading', { name: /^Accounts$/ })
    ).not.toBeInTheDocument()
    expect(
      get.mock.calls.some(([url]) => String(url).startsWith('/api/account/'))
    ).toBe(false)
  }
)

test('editing an account starts with blank write-only inputs and keeps absent credentials out of the payload', () => {
  const defaults = accountFormDefaults(account)
  expect(defaults.credentials.access_token).toBe('')
  expect(accountFormPayload(defaults).credentials).toEqual({})
  const result = render(
    wrapper(
      <AccountsProvider>
        <AccountsMutateDrawer account={account} onClose={vi.fn()} />
      </AccountsProvider>
    )
  )
  expect(screen.getByLabelText('Access token')).toHaveValue('')
  expect(screen.getByLabelText('Access token')).toHaveAttribute(
    'type',
    'password'
  )
  expect(screen.getByLabelText('Access token')).toHaveAttribute(
    'placeholder',
    'Configured'
  )
  fireEvent.click(
    screen.getByRole('checkbox', { name: 'Clear saved Access token' })
  )
  expect(
    screen.getByRole('checkbox', { name: 'Clear saved Access token' })
  ).toBeChecked()
  result.unmount()
  render(
    wrapper(
      <AccountsProvider>
        <AccountsMutateDrawer
          account={{ ...account, id: 18, name: 'Second' }}
          onClose={vi.fn()}
        />
      </AccountsProvider>
    )
  )
  expect(screen.getByLabelText('Access token')).toHaveValue('')
  expect(
    screen.getByRole('checkbox', { name: 'Clear saved Access token' })
  ).not.toBeChecked()
})

test('a new account uses platform, connection and details steps before validation or saving', async () => {
  const user = userEvent.setup()
  const post = vi.spyOn(api, 'post')
  render(
    wrapper(
      <AccountsProvider>
        <AccountsMutateDrawer onClose={vi.fn()} />
      </AccountsProvider>
    )
  )
  expect(screen.getByRole('combobox', { name: 'Platform' })).toBeVisible()
  expect(screen.queryByLabelText('Access token')).not.toBeInTheDocument()
  expect(
    screen.queryByLabelText('Name', { exact: true })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: /^Next step$/ }))
  expect(
    screen.getByRole('combobox', { name: 'Connection method' })
  ).toBeVisible()
  await user.type(
    screen.getByLabelText('Access token'),
    'synthetic-wizard-access'
  )
  await user.click(screen.getByRole('button', { name: /^Next step$/ }))
  expect(screen.getByLabelText('Name', { exact: true })).toBeVisible()
  expect(screen.getByRole('combobox', { name: /^Proxy$/ })).toBeVisible()
  expect(
    screen.queryByRole('spinbutton', { name: 'Concurrency' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(await screen.findByText('Account name is required')).toBeVisible()
  expect(post).not.toHaveBeenCalled()
})

test('a site account is created step by step for the platform the operator picked', async () => {
  const user = userEvent.setup()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: account } })
  const onClose = vi.fn()
  render(
    wrapper(
      <AccountsProvider>
        <AccountsMutateDrawer onClose={onClose} />
      </AccountsProvider>
    )
  )
  await user.click(screen.getByRole('combobox', { name: 'Platform' }))
  await user.click(await screen.findByRole('option', { name: 'New API site' }))
  expect(screen.queryByLabelText('Site address')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Next step' }))

  expect(
    screen.getByRole('combobox', { name: 'Connection method' })
  ).toBeEnabled()
  expect(
    screen.queryByText('Leave a secret empty to keep its saved value.')
  ).not.toBeInTheDocument()
  await user.type(
    screen.getByLabelText('Site address'),
    'https://site.example.invalid'
  )
  await user.type(screen.getByLabelText('Password'), 'synthetic-password')
  await user.click(screen.getByRole('button', { name: 'Next step' }))
  expect(
    await screen.findByText('Account credentials are required')
  ).toBeVisible()
  await user.type(screen.getByLabelText('Username'), 'synthetic-user')
  await user.click(screen.getByRole('button', { name: 'Next step' }))

  expect(screen.queryByLabelText('Password')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(await screen.findByText('Account name is required')).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  await user.type(screen.getByLabelText('Name', { exact: true }), 'Site user')
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(onClose).toHaveBeenCalled())
  expect(post.mock.calls[0][1]).toMatchObject({
    name: 'Site user',
    platform: 'newapi',
    type: 'upstream',
    credentials: {
      site_url: 'https://site.example.invalid',
      username: 'synthetic-user',
      password: 'synthetic-password',
      auth_mode: 'password',
    },
  })
})

test('the check-in panel opens the site account form at its connection step', async () => {
  const user = userEvent.setup()
  render(
    wrapper(
      <AccountsProvider>
        <AccountsMutateDrawer
          initialPlatform='newapi'
          initialSiteUrl='https://site.example.invalid'
          onClose={vi.fn()}
        />
      </AccountsProvider>
    )
  )
  expect(screen.getByLabelText('Site address')).toHaveValue(
    'https://site.example.invalid'
  )
  expect(
    screen.getByRole('combobox', { name: 'Connection method' })
  ).toBeEnabled()
  await user.click(screen.getByRole('button', { name: 'Previous step' }))
  expect(screen.getByRole('combobox', { name: 'Platform' })).toBeEnabled()
})

test('a new OAuth account cannot advance when only its refresh token is entered', async () => {
  const user = userEvent.setup()
  render(
    wrapper(
      <AccountsProvider>
        <AccountsMutateDrawer onClose={vi.fn()} />
      </AccountsProvider>
    )
  )
  await user.click(screen.getByRole('button', { name: /^Next step$/ }))
  await user.type(
    screen.getByLabelText('Refresh token'),
    'synthetic-refresh-only'
  )
  await user.click(screen.getByRole('button', { name: /^Next step$/ }))
  expect(
    await screen.findByText('Account credentials are required')
  ).toBeVisible()
  expect(
    screen.queryByLabelText('Name', { exact: true })
  ).not.toBeInTheDocument()
})

test('a Claude zero-percent window and weekly usage render with accessible progress and a reset time', () => {
  render(
    wrapper(
      <AccountUsageCell
        account={account}
        snapshot={{
          fetched_at: 1,
          five_hour: { utilization: 0, resets_at: '2030-01-02T03:04:05Z' },
          seven_day: { utilization: 73 },
        }}
      />
    )
  )
  expect(screen.getByRole('progressbar', { name: '5h' })).toHaveAttribute(
    'aria-valuenow',
    '0'
  )
  expect(screen.getByRole('progressbar', { name: '7d' })).toHaveAttribute(
    'aria-valuenow',
    '73'
  )
  expect(screen.getByText('0%')).toBeVisible()
  expect(screen.getByText(/2030-01-02/)).toBeVisible()
})

test('a failed manual refresh keeps the previous quota bars and summarizes an upstream error body', async () => {
  const longBody = JSON.stringify({
    type: 'error',
    error: {
      type: 'rate_limit_error',
      message:
        'Rate limit reached for account usage requests, please retry later after the rolling window resets and avoid polling in the background.',
    },
  })
  vi.spyOn(api, 'post').mockRejectedValue(
    new Error(`Request failed with status code 429: ${longBody}`)
  )
  render(
    wrapper(
      <AccountUsageCell
        account={account}
        snapshot={{
          fetched_at: 1,
          five_hour: { utilization: 42 },
        }}
      />
    )
  )
  expect(screen.getByRole('progressbar', { name: '5h' })).toHaveAttribute(
    'aria-valuenow',
    '42'
  )
  await userEvent
    .setup()
    .click(
      screen.getByRole('button', { name: 'Refresh usage for Synthetic Claude' })
    )
  // The old quota bar stays visible next to the failure message.
  await waitFor(() =>
    expect(screen.getByRole('alert')).toHaveTextContent(
      'Failed to fetch account usage'
    )
  )
  expect(screen.getByRole('progressbar', { name: '5h' })).toHaveAttribute(
    'aria-valuenow',
    '42'
  )
  expect(screen.queryByText(/\{\s*"type"/)).not.toBeInTheDocument()
  expect(
    screen.getByRole('alert').querySelector('.line-clamp-2')
  ).not.toBeNull()
})

test('an upstream JSON error message is reduced to its message fragment inline', () => {
  render(
    wrapper(
      <AccountUsageCell
        account={account}
        snapshot={{
          fetched_at: 1,
          error_class: 'rate_limit',
          message: JSON.stringify({
            type: 'error',
            error: {
              type: 'rate_limit_error',
              message: 'Account usage is rate limited; retry later.',
            },
          }),
        }}
      />
    )
  )
  const alert = screen.getByRole('alert')
  expect(alert).toHaveTextContent('Account usage is rate limited; retry later.')
  expect(alert.textContent).not.toContain('{')
  expect(screen.queryByText(/rate_limit_error/)).not.toBeInTheDocument()
})

test('a cached auth failure and a failed manual refresh both remain visible inline', async () => {
  vi.spyOn(api, 'post').mockRejectedValue(
    new Error('synthetic upstream unavailable')
  )
  render(
    wrapper(
      <AccountUsageCell
        account={account}
        snapshot={{
          fetched_at: 1,
          error_class: 'auth',
          message: 'Access token expired',
        }}
      />
    )
  )
  expect(screen.getByRole('alert')).toHaveTextContent('Access token expired')
  await userEvent
    .setup()
    .click(
      screen.getByRole('button', { name: 'Refresh usage for Synthetic Claude' })
    )
  await waitFor(() =>
    expect(screen.getByRole('alert')).toHaveTextContent(
      'Failed to fetch account usage'
    )
  )
  expect(
    screen.getByRole('button', { name: 'Refresh usage for Synthetic Claude' })
  ).toBeEnabled()
})

test('Codex primary and secondary windows show percentages while unsupported accounts show a reason', () => {
  const result = render(
    wrapper(
      <AccountUsageCell
        account={{ ...account, platform: 'openai' }}
        snapshot={{
          fetched_at: 1,
          rate_limit: {
            primary_window: {
              used_percent: 12.5,
              reset_at: 1900000000,
              limit_window_seconds: 18000,
            },
            secondary_window: {
              used_percent: 98,
              reset_at: 1900000001,
              limit_window_seconds: 604800,
            },
          },
        }}
      />
    )
  )
  expect(
    screen.getByRole('progressbar', { name: 'Primary window' })
  ).toHaveAttribute('aria-valuenow', '12.5')
  expect(
    screen.getByRole('progressbar', { name: 'Secondary window' })
  ).toHaveAttribute('aria-valuenow', '98')
  result.unmount()
  render(
    wrapper(<AccountUsageCell account={{ ...account, platform: 'gemini' }} />)
  )
  expect(
    screen.getByText('Plan usage is not supported for this account')
  ).toBeVisible()
  expect(screen.queryByRole('button')).not.toBeInTheDocument()
})

test('partial import results show successful counts, preserved proxies and each safe failure', () => {
  render(
    <AccountsImportResult
      result={{
        account_created: 1,
        account_failed: 2,
        proxy_created: 2,
        proxy_reused: 0,
        proxy_failed: 0,
        errors: [
          { kind: 'account', message: 'Invalid account data' },
          { kind: 'account', message: 'Account proxy reference was not found' },
        ],
      }}
    />
  )
  expect(screen.getByRole('status')).toHaveTextContent(
    'Imported 1 accounts; 2 failed'
  )
  expect(
    screen.getByText('Preserved 2 proxies; 0 reused; 0 failed')
  ).toBeVisible()
  expect(screen.getAllByRole('listitem')).toHaveLength(2)
})

test('a late usage refresh cannot attach to another row or a different viewer cache', async () => {
  const user = userEvent.setup()
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  let finish: (value: {
    data: {
      success: boolean
      data: { id: number; success: boolean; usage_snapshot: AccountUsage }[]
    }
  }) => void = () => undefined
  vi.spyOn(api, 'post').mockImplementation(
    () =>
      new Promise((resolve) => {
        finish = resolve
      })
  )
  const client = new QueryClient({
    defaultOptions: { mutations: { retry: false } },
  })
  clients.push(client)
  const firstKey = ['accounts', 1, 100, '', 'native', {}]
  const otherKey = ['accounts', 2, 100, '', 'native', {}]
  const second = { ...account, id: 18, name: 'Other account' }
  client.setQueryData(firstKey, { items: [account, second], total: 2 })
  client.setQueryData(otherKey, { items: [account], total: 1 })
  const result = render(
    <QueryClientProvider client={client}>
      <AccountUsageCell account={account} />
    </QueryClientProvider>
  )
  await user.click(
    screen.getByRole('button', { name: 'Refresh usage for Synthetic Claude' })
  )
  result.rerender(
    <QueryClientProvider client={client}>
      <AccountUsageCell account={second} />
    </QueryClientProvider>
  )
  await act(async () => {
    finish({
      data: {
        success: true,
        data: [
          {
            id: account.id,
            success: true,
            usage_snapshot: {
              fetched_at: 10,
              five_hour: { utilization: 87 },
            },
          },
        ],
      },
    })
  })
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
  expect(client.getQueryData(firstKey)).toEqual({
    items: [account, second],
    total: 2,
  })
  expect(client.getQueryData(otherKey)).toEqual({ items: [account], total: 1 })
  await user.click(
    screen.getByRole('button', { name: 'Refresh usage for Other account' })
  )
  act(() =>
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'other-root', role: 100 })
  )
  await act(async () => {
    finish({
      data: {
        success: true,
        data: [
          {
            id: account.id,
            success: true,
            usage_snapshot: {
              fetched_at: 11,
              five_hour: { utilization: 88 },
            },
          },
        ],
      },
    })
  })
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
  expect(client.getQueryData(otherKey)).toEqual({ items: [account], total: 1 })
})

test('a newer server snapshot overrides a local refresh, and skipped pages keep their invalidated state', async () => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  const now = Math.floor(Date.now() / 1000)
  // The refresh estimate is slightly older than the later server snapshot.
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: [
        {
          id: 18,
          success: true,
          usage_snapshot: {
            fetched_at: now + 15,
            five_hour: { utilization: 70 },
          },
        },
      ],
    },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const prefix = ['accounts', 1, 100, '', 'credentials']
  const withB = [...prefix, JSON.stringify({ visibility: 'visible', page: 1 })]
  const withoutB = [
    ...prefix,
    JSON.stringify({ visibility: 'visible', page: 2 }),
  ]
  // A previously cached filter page that lists B (e.g. the visible page
  // before B was hidden). It was invalidated when A was hidden and must not be
  // resurrected when B is refreshed from another page.
  const invalidatedWithB = [
    ...prefix,
    JSON.stringify({ visibility: 'visible', page: 3 }),
  ]
  const withA = [...prefix, JSON.stringify({ visibility: 'all', page: 1 })]
  const otherViewer = [
    'accounts',
    2,
    100,
    '',
    'credentials',
    JSON.stringify({ visibility: 'visible', page: 1 }),
  ]
  const nested = (account: Account) => ({
    kind: 'local',
    account: {
      ...account,
      usage_snapshot: { fetched_at: now, five_hour: { utilization: 10 } },
    },
  })
  const b = { ...account, id: 18, name: 'B account' }
  const a = { ...account, id: 17, name: 'A account' }
  // setQueryData clones the stored value; keep the stored objects so the
  // identity of untouched pages can be asserted below.
  type Page = { items: ReturnType<typeof nested>[]; total: number }
  client.setQueryData<Page>(withB, { items: [nested(b)], total: 1 })
  client.setQueryData<Page>(withoutB, { items: [], total: 0 })
  client.setQueryData<Page>(invalidatedWithB, { items: [nested(b)], total: 1 })
  client.setQueryData<Page>(withA, { items: [nested(a)], total: 1 })
  client.setQueryData<Page>(otherViewer, { items: [nested(b)], total: 1 })
  const pageWithoutB = client.getQueryData<Page>(withoutB)
  const pageInvalidatedWithB = client.getQueryData<Page>(invalidatedWithB)
  const viewerPage = client.getQueryData<Page>(otherViewer)
  // A non-active filter page is invalidated by the table; pages which do not
  // belong to the refreshed row must keep that state after an unrelated
  // row refresh.
  await client.invalidateQueries({ queryKey: withoutB, exact: true })
  await client.invalidateQueries({ queryKey: invalidatedWithB, exact: true })
  const invalidatedBefore = client.getQueryState(withoutB)?.isInvalidated
  const updatedBefore = client.getQueryState(withoutB)?.dataUpdatedAt
  const invalidatedWithBBefore =
    client.getQueryState(invalidatedWithB)?.isInvalidated
  const invalidatedWithBUpdatedBefore =
    client.getQueryState(invalidatedWithB)?.dataUpdatedAt
  expect(invalidatedBefore).toBe(true)
  expect(invalidatedWithBBefore).toBe(true)

  // Make the page that holds B the page currently on screen (an active
  // observer); any other cached page is inactive and must stay untouched.
  const observerWithB = new QueryObserver(client, {
    queryKey: withB,
  })
  const unsubscribeWithB = observerWithB.subscribe(() => undefined)

  const result = render(
    <QueryClientProvider client={client}>
      <AccountUsageCell account={b} />
    </QueryClientProvider>
  )
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Refresh usage for B account' }))
  await waitFor(() =>
    expect(client.getQueryData<Page>(withB)?.items[0]).toMatchObject({
      account: { usage_snapshot: { five_hour: { utilization: 70 } } },
    })
  )
  unsubscribeWithB()

  // The page without the refreshed row is untouched: same data object,
  // invalidated flag and dataUpdatedAt (it was not re-fetched).
  expect(client.getQueryData<Page>(withoutB)).toBe(pageWithoutB)
  expect(client.getQueryState(withoutB)?.isInvalidated).toBe(true)
  expect(client.getQueryState(withoutB)?.dataUpdatedAt).toBe(updatedBefore)
  // The invalidated visible page that still lists B (the row was hidden by a
  // filter change) must keep its old snapshot and invalidated state.
  expect(client.getQueryData<Page>(invalidatedWithB)).toBe(pageInvalidatedWithB)
  expect(client.getQueryState(invalidatedWithB)?.isInvalidated).toBe(true)
  expect(client.getQueryState(invalidatedWithB)?.dataUpdatedAt).toBe(
    invalidatedWithBUpdatedBefore
  )
  // The active all-visibility page containing A (not B) keeps A's snapshot
  // untouched: refresh by id never leaks into another account.
  expect(client.getQueryData<Page>(withA)?.items[0]).toMatchObject({
    account: { usage_snapshot: { five_hour: { utilization: 10 } } },
  })
  // Another viewer/session prefix is unchanged.
  expect(client.getQueryData<Page>(otherViewer)).toBe(viewerPage)

  // A list refetch delivering a newer server snapshot (same account id, same
  // session) wins over the local refresh estimate.
  result.rerender(
    <QueryClientProvider client={client}>
      <AccountUsageCell
        account={{
          ...b,
          usage_snapshot: {
            fetched_at: now + 20,
            five_hour: { utilization: 71 },
          },
          usage_fetched_at: now + 20,
        }}
      />
    </QueryClientProvider>
  )
  expect(screen.getByRole('progressbar', { name: '5h' })).toHaveAttribute(
    'aria-valuenow',
    '71'
  )
})

test('a same-second later refresh and a server reset win over the local estimate', async () => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  const now = Math.floor(Date.now() / 1000)
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: [
          {
            id: account.id,
            success: true,
            usage_snapshot: { fetched_at: now, five_hour: { utilization: 70 } },
          },
        ],
      },
    })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: [
          {
            id: account.id,
            success: true,
            usage_snapshot: { fetched_at: now, five_hour: { utilization: 71 } },
          },
        ],
      },
    })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const key = ['accounts', 1, 100, '', 'native', {}]
  client.setQueryData(key, { items: [account], total: 1 })
  const result = render(
    <QueryClientProvider client={client}>
      <AccountUsageCell account={account} />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await user.click(
    screen.getByRole('button', { name: 'Refresh usage for Synthetic Claude' })
  )
  await waitFor(() =>
    expect(screen.getByRole('progressbar', { name: '5h' })).toHaveAttribute(
      'aria-valuenow',
      '70'
    )
  )
  // A server row carrying the refreshed value at the same second (as the
  // list refetch would) must not keep the older 70% local estimate: the
  // later successful callback replaces it.
  result.rerender(
    <QueryClientProvider client={client}>
      <AccountUsageCell
        account={{
          ...account,
          usage_snapshot: {
            fetched_at: now,
            five_hour: { utilization: 71 },
          },
          usage_fetched_at: now,
        }}
      />
    </QueryClientProvider>
  )
  expect(screen.getByRole('progressbar', { name: '5h' })).toHaveAttribute(
    'aria-valuenow',
    '71'
  )
  // A list refetch after replacing the same account's credential clears the
  // server snapshot (usage_snapshot: null); the stale local estimate must not
  // hide that reset.
  result.rerender(
    <QueryClientProvider client={client}>
      <AccountUsageCell
        account={{ ...account, usage_snapshot: null, usage_fetched_at: 0 }}
      />
    </QueryClientProvider>
  )
  expect(screen.getByText('Usage has not been fetched')).toBeVisible()
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
  expect(post).toHaveBeenCalledTimes(1)
})

test('a successful row refresh updates only the native list and preserves CPA caches', async () => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: [
        {
          id: account.id,
          success: true,
          usage_snapshot: { fetched_at: 12, five_hour: { utilization: 15 } },
        },
      ],
    },
  })
  const client = new QueryClient({
    defaultOptions: { mutations: { retry: false } },
  })
  clients.push(client)
  const key = ['accounts', 1, 100, '', 'native', {}]
  const otherKey = ['accounts', 2, 100, '', 'native', {}]
  const cpaSourcesKey = ['accounts', 1, 100, '', 'cpa-sources']
  const cpaCredentialsKey = [
    'accounts',
    1,
    100,
    '',
    'cpa-credentials',
    'all',
    'revision',
  ]
  const cpaSources = [{ id: 5, name: 'Synthetic CPA' }]
  const cpaCredentials = { items: [{ auth_index: 'cpa-1' }], total: 1 }
  client.setQueryData(key, { items: [account], total: 1 })
  client.setQueryData(otherKey, { items: [account], total: 1 })
  client.setQueryData(cpaSourcesKey, cpaSources)
  client.setQueryData(cpaCredentialsKey, cpaCredentials)
  render(
    <QueryClientProvider client={client}>
      <AccountUsageCell account={account} />
    </QueryClientProvider>
  )
  await userEvent
    .setup()
    .click(
      screen.getByRole('button', { name: 'Refresh usage for Synthetic Claude' })
    )
  await waitFor(() =>
    expect(screen.getByRole('progressbar', { name: '5h' })).toHaveAttribute(
      'aria-valuenow',
      '15'
    )
  )
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  expect(
    client.getQueryData<{ items: Account[] }>(key)?.items[0].usage_snapshot
      ?.five_hour?.utilization
  ).toBe(15)
  expect(client.getQueryData(otherKey)).toEqual({ items: [account], total: 1 })
  expect(client.getQueryData(cpaSourcesKey)).toEqual(cpaSources)
  expect(client.getQueryData(cpaCredentialsKey)).toEqual(cpaCredentials)
})

test('changing the same root session aborts a row request and hides the late result', async () => {
  const signals: AbortSignal[] = []
  let finish: (value: {
    data: {
      success: boolean
      data: { id: number; success: boolean; usage_snapshot: AccountUsage }[]
    }
  }) => void = () => undefined
  vi.spyOn(api, 'post').mockImplementation((_url, _body, options) => {
    if (options?.signal) signals.push(options.signal as AbortSignal)
    return new Promise((resolve) => {
      finish = resolve
    })
  })
  render(wrapper(<AccountUsageCell account={account} />))
  await userEvent
    .setup()
    .click(
      screen.getByRole('button', { name: 'Refresh usage for Synthetic Claude' })
    )
  expect(signals).toHaveLength(1)
  act(() =>
    useAuthStore.setState((state) => ({
      auth: {
        ...state.auth,
        session: {
          sid: 'replacement-session',
          current: true,
          login_method: 'password',
          ip: '',
          user_agent: '',
          created_at: 1,
          last_active_at: 1,
          expires_at: 1900000000,
        },
      },
    }))
  )
  expect(signals[0].aborted).toBe(true)
  await act(async () => {
    finish({
      data: {
        success: true,
        data: [
          {
            id: account.id,
            success: true,
            usage_snapshot: { fetched_at: 13, five_hour: { utilization: 95 } },
          },
        ],
      },
    })
  })
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
})

test('editing notes omits untouched masked metadata and unchanged account settings', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        scope: 'admin.account.manage',
        methods: [{ method: 'password', available: true }],
        oauth_providers: [],
        password_encryption_enabled: false,
      },
    },
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        proof_token: 'synthetic-proof',
        scope: 'admin.account.manage',
        method: 'password',
        expires_at: Math.floor(Date.now() / 1000) + 300,
      },
    },
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true, data: account } })
  render(
    wrapper(
      <AccountsProvider>
        <AccountsMutateDrawer
          account={{
            ...account,
            extra_json: '{"large":9007199254740993,"secret":"set"}',
          }}
          onClose={vi.fn()}
        />
      </AccountsProvider>
    )
  )
  await user.click(screen.getByRole('button', { name: /^Advanced settings$/ }))
  expect(screen.getByLabelText('Metadata')).toHaveValue(
    '{"large":9007199254740993,"secret":"set"}'
  )
  await user.clear(screen.getByLabelText('Notes'))
  await user.type(screen.getByLabelText('Notes'), 'only the note changes')
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(
    screen.queryByRole('dialog', { name: 'Security verification' })
  ).not.toBeInTheDocument()
  expect(put.mock.calls[0][1]).toEqual({ notes: 'only the note changes' })
})

test('editing metadata keeps raw numbers, explicit zero settings and a disabled scheduling flag', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        scope: 'admin.account.manage',
        methods: [{ method: 'password', available: true }],
        oauth_providers: [],
        password_encryption_enabled: false,
      },
    },
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        proof_token: 'synthetic-proof',
        scope: 'admin.account.manage',
        method: 'password',
        expires_at: Math.floor(Date.now() / 1000) + 300,
      },
    },
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true, data: account } })
  render(
    wrapper(
      <AccountsProvider>
        <AccountsMutateDrawer
          account={{ ...account, extra_json: '{}' }}
          onClose={vi.fn()}
        />
      </AccountsProvider>
    )
  )
  await user.click(screen.getByRole('button', { name: /^Advanced settings$/ }))
  fireEvent.change(screen.getByLabelText('Metadata'), {
    target: { value: '{"large":9007199254740993,"enabled":false}' },
  })
  fireEvent.change(screen.getByLabelText('Concurrency'), {
    target: { value: '0' },
  })
  fireEvent.change(screen.getByLabelText('Rate multiplier'), {
    target: { value: '0' },
  })
  await user.click(screen.getByRole('switch', { name: 'Schedulable' }))
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(
    screen.queryByRole('dialog', { name: 'Security verification' })
  ).not.toBeInTheDocument()
  expect(put.mock.calls[0][1]).toEqual({
    extra_json: '{"large":9007199254740993,"enabled":false}',
    concurrency: 0,
    rate_multiplier: 0,
    schedulable: false,
  })
})

test('account details show a bound engine node by node name, never by listener id or port', async () => {
  useAuthStore.getState().auth.setBundle({
    access_token: 'synthetic-browser-access',
    token_type: 'Bearer',
    access_expires_at: 2100000000,
    user: { id: 1, username: 'root', role: 100 },
    session: {
      sid: 'proxy-label-session',
      current: true,
      login_method: 'password',
      ip: '',
      user_agent: '',
      created_at: 1,
      last_active_at: 1,
      expires_at: 2100000000,
    },
  })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    const path = String(url)
    if (path === '/api/proxy/42') {
      return {
        data: {
          success: true,
          data: {
            id: 42,
            name: 'mihomo-node-11',
            node_id: 11,
            host: '127.0.0.1',
            port: 17890,
          },
        },
      }
    }
    if (path === '/api/proxy/subscriptions') {
      return {
        data: {
          success: true,
          data: {
            items: [{ id: 3, name: 'Synthetic subscription' }],
            total: 1,
          },
        },
      }
    }
    if (path === '/api/proxy/subscriptions/3/nodes') {
      return {
        data: {
          success: true,
          data: {
            items: [{ id: 11, name: 'Hong Kong 01' }],
            total: 1,
          },
        },
      }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <AccountsDetailsDialog
        account={{ ...account, proxy_id: 42 }}
        onClose={vi.fn()}
      />
    </QueryClientProvider>
  )
  const dialog = screen.getByRole('dialog', { name: 'Account details' })
  const proxyValue = await within(dialog).findByText('Proxy')
  await waitFor(() =>
    expect(proxyValue.nextElementSibling).toHaveTextContent('Hong Kong 01')
  )
  expect(dialog).not.toHaveTextContent('Engine listener')
  expect(dialog).not.toHaveTextContent('17890')
})

test('account details expose scheduling settings and expiry without exposing credential values', () => {
  render(
    wrapper(
      <AccountsDetailsDialog
        account={{
          ...account,
          schedulable: false,
          concurrency: 0,
          rate_multiplier: 0,
          expires_at: 1900000000,
          proxy_pending: true,
          extra_json: '{"large":9007199254740993}',
        }}
        onClose={vi.fn()}
      />
    )
  )
  const dialog = screen.getByRole('dialog', { name: 'Account details' })
  expect(
    within(dialog).getByText('Schedulable').nextElementSibling
  ).toHaveTextContent('Disabled')
  expect(
    within(dialog).getByText('Concurrency').nextElementSibling
  ).toHaveTextContent('0')
  expect(
    within(dialog).getByText('Rate multiplier').nextElementSibling
  ).toHaveTextContent('0')
  expect(
    within(dialog).getByText('Proxy').nextElementSibling
  ).toHaveTextContent('Pending')
  expect(within(dialog).getByText(/9007199254740993/)).toBeVisible()
})

test('account details show the email only when it adds to the name, and metadata only when it holds something', () => {
  render(
    wrapper(
      <AccountsDetailsDialog
        account={{
          ...account,
          name: 'synthetic@example.com',
          email: 'Synthetic@Example.com',
          extra: {},
          extra_json: '{}',
        }}
        onClose={vi.fn()}
      />
    )
  )
  const dialog = screen.getByRole('dialog', { name: 'Account details' })
  // Name already says the email, so the Email row does not repeat it, and an
  // empty metadata object keeps its section away.
  expect(within(dialog).queryByText('Email')).toBeNull()
  expect(within(dialog).queryByText('Metadata')).toBeNull()
})

test('account details keep a different email and a stored metadata document', () => {
  render(
    wrapper(
      <AccountsDetailsDialog
        account={{
          ...account,
          name: 'Synthetic Claude',
          email: 'synthetic@example.com',
          extra: { role: 'backup' },
          extra_json: '{"role":"backup"}',
        }}
        onClose={vi.fn()}
      />
    )
  )
  const dialog = screen.getByRole('dialog', { name: 'Account details' })
  expect(
    within(dialog).getByText('Email').nextElementSibling
  ).toHaveTextContent('synthetic@example.com')
  expect(within(dialog).getByText('Metadata')).toBeVisible()
  expect(within(dialog).getByText(/"role":"backup"/)).toBeVisible()
})

test('changing account type drops hidden credentials instead of submitting stale tokens', () => {
  const values = accountFormDefaults()
  values.credentials.access_token = 'synthetic-hidden-token'
  values.credentials.token = 'synthetic-setup-token'
  values.type = 'setup-token'
  expect(accountFormPayload(values).credentials).toEqual({
    token: 'synthetic-setup-token',
  })
})

test('platform icon keys stay visible in both themes', () => {
  // Kimi's color glyph is a white-filled letter for dark backgrounds; it uses
  // the monochrome currentColor variant. Other dedicated logos keep .Color.
  expect(platformIconKey('kimi')).toBe('Kimi')
  expect(platformIconKey('Kimi')).toBe('Kimi')
  expect(platformIconKey('anthropic')).toBe('Claude.Color')
  expect(platformIconKey('openai')).toBe('OpenAI.Color')
})

test('raw extra metadata preserves large JSON integers through the drawer payload', () => {
  const values = accountFormDefaults({
    ...account,
    extra_json: '{"large":9007199254740993}',
  })
  expect(accountFormPayload(values).extra_json).toBeUndefined()
  values.extra_json = '{"large":9007199254740993,"enabled":false}'
  expect(accountFormPayload(values, true).extra_json).toBe(values.extra_json)
})

async function renderAccounts(
  mobile: boolean,
  options: {
    items?: Account[]
    total?: number
    cnb?: CNBOrganization[]
    queryClient?: QueryClient
    onHistory?: (history: { back: () => void; forward: () => void }) => void
  } = {}
) {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  const original = window.matchMedia.bind(window)
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...original(query),
    matches: query === '(max-width: 640px)' ? mobile : original(query).matches,
  }))
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  const fixture = options
  vi.spyOn(api, 'get').mockImplementation(async (url, request) => {
    // request is the axios config; the fixture options never shadow it.
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/cnb/orgs') {
      return { data: { success: true, data: { items: fixture.cnb ?? [] } } }
    }
    const params = (request?.params ?? {}) as {
      p?: number
      page_size?: number
    }
    const items = fixture.items ?? [account]
    const total = fixture.total ?? fixture.items?.length ?? 1
    // Paginate exactly once, using the requested page and the fixture total.
    // Single shared list so a requested page can resolve to any row in it.
    return unifiedLocalResponse(items, total, params)
  })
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
  options.onHistory?.({
    back: () => router.history.back(),
    forward: () => router.history.forward(),
  })
  await router.load()
  const app = <RouterProvider router={router} />
  render(
    options.queryClient ? (
      <QueryClientProvider client={options.queryClient}>
        {app}
      </QueryClientProvider>
    ) : (
      wrapper(app)
    )
  )
  const cards = mobile || localStorage.getItem('accounts:view-mode') === 'card'
  return screen.findByRole(cards ? 'group' : 'row', {
    name: `Details #${options.items?.[0]?.id ?? account.id}: ${options.items?.[0]?.name ?? account.name}`,
  })
}

test('accounts render the persisted card view, toggle the list view and open details from a card', async () => {
  const user = userEvent.setup()
  localStorage.setItem('accounts:view-mode', 'card')
  await renderAccounts(false)
  // Card view renders the platform logo and no table rows.
  const card = screen.getByRole('group', {
    name: /^Details #17: Synthetic Claude$/,
  })
  expect(card).toBeVisible()
  expect(within(card).getByRole('img', { name: 'Claude' })).toBeVisible()
  expect(screen.queryByRole('row')).not.toBeInTheDocument()
  // The platform icon is the shared lobe icon, not a
  // plain text cell.
  expect(
    screen.queryByRole('columnheader', { name: 'Platform' })
  ).not.toBeInTheDocument()
  // The toggle switches to the table view and persists the choice.
  const tableToggle = screen.getByRole('button', { name: 'Table view' })
  expect(tableToggle).toHaveAttribute('aria-pressed', 'false')
  await user.click(tableToggle)
  expect(
    await screen.findByRole('row', { name: 'Details #17: Synthetic Claude' })
  ).toBeVisible()
  expect(localStorage.getItem('accounts:view-mode')).toBe('table')
  // Switching back to cards keeps the stored choice.
  await user.click(screen.getByRole('button', { name: 'Card view' }))
  expect(
    await screen.findByRole('group', {
      name: /^Details #17: Synthetic Claude$/,
    })
  ).toBeVisible()
  expect(localStorage.getItem('accounts:view-mode')).toBe('card')
})

test('clicking a card opens its details while controls inside the card do not', async () => {
  localStorage.setItem('accounts:view-mode', 'card')
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        fetched_at: Math.floor(Date.now() / 1000),
        five_hour: { utilization: 5 },
      },
    },
  })
  await renderAccounts(false)
  const card = await screen.findByRole('group', {
    name: /^Details #17: Synthetic Claude$/,
  })
  // A control inside the card handles its own click: selecting the row does
  // not open the details dialog.
  fireEvent.click(within(card).getByRole('checkbox'))
  expect(within(card).getByRole('checkbox')).toBeChecked()
  expect(
    screen.queryByRole('dialog', { name: 'Account details' })
  ).not.toBeInTheDocument()
  // The per-row refresh button also stays independent from the card body.
  fireEvent.click(
    within(card).getByRole('button', {
      name: 'Refresh usage for Synthetic Claude',
    })
  )
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(
    screen.queryByRole('dialog', { name: 'Account details' })
  ).not.toBeInTheDocument()
  fireEvent.click(card)
  expect(
    await screen.findByRole('dialog', { name: 'Account details' })
  ).toBeVisible()
})

test('browser back and forward navigation cannot resurrect selections from another page', async () => {
  const first = account
  const second = { ...account, id: 18, name: 'Second page account' }
  const all = [first, second]
  localStorage.setItem('page-size', '1')
  let history: { back: () => void; forward: () => void } | undefined
  const user = userEvent.setup()
  const firstRow = await renderAccounts(false, {
    items: all,
    total: 2,
    onHistory: (value) => {
      history = value
    },
  })
  await user.click(within(firstRow).getByRole('checkbox'))
  await user.click(screen.getByRole('button', { name: /^Go to next page$/ }))
  const secondRow = await screen.findByRole('row', {
    name: 'Details #18: Second page account',
  })
  expect(
    screen.queryByRole('row', { name: 'Details #17: Synthetic Claude' })
  ).not.toBeInTheDocument()
  await user.click(within(secondRow).getByRole('checkbox'))
  expect(within(secondRow).getByRole('checkbox')).toBeChecked()
  expect(history).toBeDefined()

  await act(async () => {
    history?.back()
  })
  const firstPageRow = await screen.findByRole('row', {
    name: 'Details #17: Synthetic Claude',
  })
  expect(within(firstPageRow).getByRole('checkbox')).not.toBeChecked()

  await act(async () => {
    history?.forward()
  })
  const returnedSecondPageRow = await screen.findByRole('row', {
    name: 'Details #18: Second page account',
  })
  expect(within(returnedSecondPageRow).getByRole('checkbox')).not.toBeChecked()
  expect(
    screen.queryByRole('toolbar', {
      name: /^Bulk actions for 1 selected records$/,
    })
  ).not.toBeInTheDocument()
})

test('going back restores the search the address had', async () => {
  const user = userEvent.setup()
  let history: { back: () => void } | undefined
  await renderAccounts(false, {
    onHistory: (value) => {
      history = value
    },
  })
  const lastRead = () =>
    vi
      .mocked(api.get)
      .mock.calls.filter(([url]) => url === '/api/account/credentials')
      .at(-1)?.[1]?.params
  const search = () => screen.getByPlaceholderText('Filter by name...')
  await user.type(search(), 'claude')
  await waitFor(() => expect(lastRead()).toMatchObject({ keyword: 'claude' }))
  await act(async () => {
    history?.back()
  })
  await waitFor(() => expect(search()).toHaveValue(''))
  expect(lastRead()).toMatchObject({ keyword: '' })
})

test('mounting never POSTs usage; a manual batch refresh aborts on viewer replacement and leaves another session cache untouched', async () => {
  const items = [17, 18, 19, 20, 21].map((id) => ({
    ...account,
    id,
    usage_fetched_at: 0,
  }))
  const pending: {
    signal: AbortSignal
    finish: (value: { data: { success: boolean; data: unknown } }) => void
  }[] = []
  const post = vi.spyOn(api, 'post').mockImplementation(
    (_url, _body, options) =>
      new Promise((resolve) => {
        pending.push({
          signal: options?.signal as AbortSignal,
          finish: resolve,
        })
      })
  )
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const otherKey = ['accounts', 2, 100, 'other-session', 'native', {}]
  client.setQueryData(otherKey, { items: [account], total: 1 })
  await renderAccounts(false, { items, queryClient: client })
  // Opening the page shows the persisted snapshot; stale rows are never
  // refreshed automatically on mount.
  expect(post).not.toHaveBeenCalled()
  expect(pending).toHaveLength(0)
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Refresh usage' }))
  await waitFor(() => expect(pending).toHaveLength(1))
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    return unifiedLocalResponse([], 0)
  })
  act(() =>
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'other-root', role: 100 })
  )
  expect(pending.every((request) => request.signal.aborted)).toBe(true)
  await act(async () => {
    pending.forEach((request) =>
      request.finish({
        data: {
          success: true,
          data: [
            { id: 17, success: true },
            { id: 18, success: true },
            { id: 19, success: true },
            { id: 20, success: true },
            { id: 21, success: true },
          ],
        },
      })
    )
  })
  expect(
    post.mock.calls.filter(
      ([url]) => url === '/api/account/batch/refresh-usage'
    )
  ).toHaveLength(1)
  expect(post.mock.calls[0]?.[1]).toEqual({
    ids: [17, 18, 19, 20, 21],
  })
  expect(client.getQueryState(otherKey)?.isInvalidated).toBe(false)
  // The aborted refresh neither reports a result nor stays in progress.
  expect(screen.queryByText(/^Usage refreshed/)).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Refresh usage' })).toBeVisible()
})

test('an account usage conflict remains a reload instruction instead of a generic upstream error', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message: 'Account changed; reload and try again' },
  })
  render(wrapper(<AccountUsageCell account={account} />))
  await userEvent
    .setup()
    .click(
      screen.getByRole('button', { name: 'Refresh usage for Synthetic Claude' })
    )
  await waitFor(() =>
    expect(screen.getByRole('alert')).toHaveTextContent(
      'Account changed; reload and try again'
    )
  )
})

test('cancelling bulk credentials clears the JSON, clear-field list and validation error', async () => {
  const user = userEvent.setup()
  const row = await renderAccounts(false)
  await user.click(within(row).getByRole('checkbox'))
  const bulk = screen.getByRole('toolbar', { name: /^Bulk actions for/ })
  await user.click(within(bulk).getByRole('button', { name: 'More' }))
  await user.click(
    await screen.findByRole('menuitem', { name: 'Update credentials' })
  )
  let dialog = screen.getByRole('dialog', { name: /^Update credentials$/ })
  fireEvent.change(within(dialog).getByLabelText('Credentials JSON'), {
    target: { value: '[' },
  })
  await user.type(
    within(dialog).getByLabelText('Clear credential fields'),
    'refresh_token'
  )
  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
  expect(await within(dialog).findByRole('alert')).toHaveTextContent(
    'Credentials must be a JSON object'
  )
  await user.click(within(dialog).getByRole('button', { name: /^Cancel$/ }))
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
  await user.click(within(bulk).getByRole('button', { name: 'More' }))
  await user.click(
    await screen.findByRole('menuitem', { name: 'Update credentials' })
  )
  dialog = screen.getByRole('dialog', { name: /^Update credentials$/ })
  expect(within(dialog).getByLabelText('Credentials JSON')).toHaveValue('')
  expect(within(dialog).getByLabelText('Clear credential fields')).toHaveValue(
    ''
  )
  expect(within(dialog).queryByRole('alert')).not.toBeInTheDocument()
})

test.each([false, true])(
  'account row selection stays independent of details and keyboard details reopen (mobile=%s)',
  async (mobile) => {
    const user = userEvent.setup()
    const row = await renderAccounts(mobile)
    await user.click(within(row).getByRole('checkbox'))
    expect(
      screen.queryByRole('dialog', { name: 'Account details' })
    ).not.toBeInTheDocument()
    await user.click(within(row).getByText(account.name))
    const dialog = await screen.findByRole('dialog', {
      name: 'Account details',
    })
    expect(within(dialog).getAllByText('Configured')).toHaveLength(2)
    await user.keyboard('{Escape}')
    await waitFor(() => expect(dialog).not.toBeInTheDocument())
    expect(row).toHaveFocus()
    await user.keyboard('{Enter}')
    expect(
      await screen.findByRole('dialog', { name: 'Account details' })
    ).toBeVisible()
  }
)

test('a CNB organization is an ordinary credentials row with its organization status and no separate tab', async () => {
  const user = userEvent.setup()
  const row = await renderAccounts(false, {
    items: [cnbAccount],
    cnb: [cnbOrganization],
  })
  expect(within(row).getByText('Online')).toBeVisible()
  expect(within(row).getByText('Synthetic CNB organization')).toBeVisible()
  expect(screen.queryByRole('tab')).not.toBeInTheDocument()
  await user.click(within(row).getByText(cnbAccount.name))
  const dialog = await screen.findByRole('dialog', { name: 'Account details' })
  expect(
    within(dialog).getByRole('region', { name: 'CNB organization' })
  ).toBeVisible()
  expect(
    within(dialog).getByRole('button', { name: 'Rotate registration token' })
  ).toBeEnabled()
  expect(
    within(dialog).getByRole('button', { name: 'Probe workspace' })
  ).toBeEnabled()
  expect(
    within(dialog).getByRole('button', { name: 'Refresh quota' })
  ).toBeEnabled()
  expect(
    within(dialog).getByRole('button', { name: 'Disable organization' })
  ).toBeEnabled()
  expect(within(dialog).getByText('Workspace endpoint')).toBeVisible()
  expect(within(dialog).getByText('Organization quota')).toBeVisible()
  expect(within(dialog).getByText('Workspace integration')).toBeVisible()
  expect(dialog).not.toHaveTextContent('synthetic-workspace-api-key')
})

test('the platform filter always offers CNB and requests platform=cnb', async () => {
  const user = userEvent.setup()
  await renderAccounts(false, { items: [cnbAccount], cnb: [cnbOrganization] })
  await user.click(screen.getByRole('button', { name: /^Platform/ }))
  await user.click(await screen.findByRole('option', { name: /^CNB/ }))
  await waitFor(() =>
    expect(
      vi
        .mocked(api.get)
        .mock.calls.some(
          ([url, options]) =>
            url === '/api/account/credentials' &&
            (options?.params as { platform?: string } | undefined)?.platform ===
              'cnb'
        )
    ).toBe(true)
  )
})

test('the accounts content keeps a single scrollable column instead of nested tabs', async () => {
  await renderAccounts(false)
  expect(document.querySelector('[role=tablist]')).not.toBeInTheDocument()
  const content = document.querySelector<HTMLElement>(
    '[data-slot=section-page-content]'
  )
  const scroller = content ?? screen.getByRole('table').parentElement
  expect(scroller).not.toBeNull()
  const column = document.querySelector<HTMLElement>('.min-h-0.flex-1')
  expect(column).not.toBeNull()
  expect(column?.className).toContain('min-h-0 flex-1')
})

test('header actions use icon-plus-label buttons and row actions live in the two-icon plus More cluster', async () => {
  const user = userEvent.setup()
  await renderAccounts(false)
  for (const name of ['Refresh usage', 'Add credential']) {
    const button = screen.getByRole('button', { name })
    const icon = button.querySelector('svg')
    expect(icon).not.toBeNull()
    expect(icon).toHaveAttribute('aria-hidden', 'true')
    expect(button).toHaveTextContent(name)
  }
  expect(screen.getByRole('button', { name: 'Add credential' })).toHaveClass(
    'bg-primary'
  )
  expect(screen.getByRole('button', { name: 'Refresh usage' })).toHaveClass(
    'border-border'
  )
  // One menu adds, whatever the way; the rest of the page actions stay apart.
  await user.click(screen.getByRole('button', { name: 'Add credential' }))
  for (const name of ['Local account', 'Import accounts', 'CPA source']) {
    expect(screen.getByRole('menuitem', { name })).toBeVisible()
  }
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
  )
  await user.click(screen.getByRole('button', { name: 'More' }))
  expect(
    screen.getAllByRole('menuitem').map((item) => item.textContent)
  ).toEqual(['Export accounts'])
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
  )

  const row = screen.getByRole('row', {
    name: 'Details #17: Synthetic Claude',
  })
  const visibleActions = [
    'Refresh usage for Synthetic Claude',
    'Edit',
    'More actions for Synthetic Claude',
  ]
  const buttons = visibleActions.map((name) =>
    within(row).getByRole('button', { name })
  )
  for (const button of buttons) {
    expect(button.textContent).toBe('')
    expect(button.querySelector('svg')).toHaveAttribute('aria-hidden', 'true')
  }
  const group = buttons[0].parentElement
  expect(group).not.toBeNull()
  const ordered = within(group as HTMLElement)
    .getAllByRole('button')
    .map((button) => button.getAttribute('aria-label'))
  expect(ordered).toEqual(visibleActions)

  await user.click(buttons[2])
  for (const name of [
    'Test',
    'Change group',
    'Edit tags',
    'Pin',
    'Hide',
    'Delete',
  ]) {
    expect(screen.getByRole('menuitem', { name })).toBeVisible()
  }
})

test('CNB rows keep the Manage item in the row More menu', async () => {
  await renderAccounts(false, {
    items: [cnbAccount],
    cnb: [cnbOrganization],
  })
  const row = screen.getByRole('row', {
    name: 'Details #42: Synthetic CNB organization',
  })
  await userEvent.setup().click(
    within(row).getByRole('button', {
      name: 'More actions for Synthetic CNB organization',
    })
  )
  expect(screen.getByRole('menuitem', { name: 'Manage' })).toBeVisible()
  expect(screen.queryByRole('menuitem', { name: 'Test' })).toBeNull()
})

test('the bulk menu keeps every batch action', async () => {
  const row = await renderAccounts(false)
  const user = userEvent.setup()
  await user.click(within(row).getByRole('checkbox'))
  const bulk = screen.getByRole('toolbar', { name: /^Bulk actions for/ })
  for (const name of ['Batch edit', 'Refresh usage']) {
    expect(within(bulk).getByRole('button', { name })).toBeVisible()
  }
  await user.click(within(bulk).getByRole('button', { name: 'More' }))
  for (const name of [
    'Pin',
    'Unpin',
    'Hide',
    'Restore',
    'Change group',
    'Edit tags',
    'Clear errors',
    'Update credentials',
    'Enable',
    'Disable',
    'Delete selected accounts',
  ]) {
    expect(screen.getByRole('menuitem', { name })).toBeVisible()
  }
  await user.click(screen.getByRole('menuitem', { name: 'Edit tags' }))
  expect(await screen.findByRole('dialog', { name: 'Edit tags' })).toBeVisible()
})

test('mobile rows keep every icon action inside the card without horizontal overflow', async () => {
  const row = await renderAccounts(true)
  const names = [
    'Refresh usage for Synthetic Claude',
    'Edit',
    'More actions for Synthetic Claude',
  ]
  const buttons = names.map((name) => within(row).getByRole('button', { name }))
  for (const button of buttons) {
    expect(button.textContent).toBe('')
  }
  await userEvent.setup().click(buttons[2])
  for (const name of [
    'Test',
    'Change group',
    'Edit tags',
    'Pin',
    'Hide',
    'Delete',
  ]) {
    expect(screen.getByRole('menuitem', { name })).toBeVisible()
  }
})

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
  fireEvent,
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

import type {
  CpaCredential,
  CpaSource,
  CpaUsageSnapshot,
} from '../../cpa-types'
import { Accounts } from '../../index'
import { validateTagItems } from '../../lib/account-metadata'
import { cpaSourceStopCode } from '../../lib/cpa-usage'
import type { Account, AccountListParams } from '../../types'

// The bulk enable/disable path reports per-row failures through a toast, so the
// toast calls are the observable contract for partial failures.
const { toastError, toastSuccess } = vi.hoisted(() => ({
  toastError: vi.fn(),
  toastSuccess: vi.fn(),
}))
vi.mock('sonner', () => ({
  toast: { error: toastError, success: toastSuccess },
}))

const clients: QueryClient[] = []

// Dialog titles also render an sr-only Close button in the header corner, so
// footer actions are scoped inside the footer slot to stay unambiguous.
function footer(dialog: HTMLElement): HTMLElement {
  const element = dialog.querySelector<HTMLElement>(
    '[data-slot="dialog-footer"]'
  )
  if (!element) throw new Error('dialog footer not found')
  return element
}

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

function unifiedResponse(
  items: (
    | { kind: 'local'; account: Account; hidden?: boolean }
    | { kind: 'cpa'; credential: CpaCredential; hidden?: boolean }
  )[],
  options: {
    total?: number
    errors?: { source_id?: number; source_name?: string; code?: string }[]
    groups?: string[]
    stats?: {
      all: number
      normal: number
      abnormal: number
      disabled: number
      hidden: number
    }
    usage?: Record<string, CpaUsageSnapshot>
  } = {}
) {
  return {
    data: {
      success: true,
      data: {
        items: items.map((item) =>
          item.kind === 'local'
            ? {
                kind: 'local',
                row_id: `local:${item.account.id}`,
                source_key: 'local',
                source_label: 'Local',
                name: item.account.name,
                platform: item.account.platform,
                type: item.account.type,
                status: item.account.status,
                pinned: false,
                hidden: false,
                group_name: '',
                tags: [],
                account: item.account,
              }
            : {
                kind: 'cpa',
                row_id: `cpa:${item.credential.source_id}:${item.credential.auth_index}`,
                source_key: `cpa:${item.credential.source_id}`,
                source_id: item.credential.source_id,
                source_name: item.credential.source_name,
                source_label: `CPA · ${item.credential.source_name}`,
                name: item.credential.name,
                platform: item.credential.provider,
                type: 'oauth',
                status: 'active',
                pinned: false,
                hidden: false,
                group_name: '',
                tags: [],
                credential: {
                  ...item.credential,
                  ...(options.usage?.[item.credential.auth_index]
                    ? {
                        usage_snapshot:
                          options.usage[item.credential.auth_index],
                      }
                    : {}),
                },
              }
        ),
        total: options.total ?? items.length,
        page: 1,
        page_size: 20,
        groups: options.groups ?? [],
        stats: options.stats ?? {
          all: items.filter((row) => !row.hidden).length,
          normal: items.filter(
            (row) =>
              !row.hidden &&
              (row.kind === 'local'
                ? row.account.status
                : row.credential.status) === 'active'
          ).length,
          abnormal: items.filter(
            (row) =>
              !row.hidden &&
              (row.kind === 'local'
                ? row.account.status
                : row.credential.status) === 'error'
          ).length,
          disabled: items.filter(
            (row) =>
              !row.hidden &&
              (row.kind === 'local'
                ? row.account.status
                : row.credential.status) === 'disabled'
          ).length,
          hidden: items.filter((row) => row.hidden).length,
        },
        errors: options.errors ?? [],
      },
    },
  }
}

interface UnifiedResponseOptions {
  total?: number
  errors?: { source_id?: number; source_name?: string; code?: string }[]
  groups?: string[]
  pageSize?: number
  page?: number
  stats?: {
    all: number
    normal: number
    abnormal: number
    disabled: number
    hidden: number
  }
  /** Stored usage snapshots keyed by auth_index, like the server persists. */
  usage?: Record<string, CpaUsageSnapshot>
}

function unifiedMock(
  locals: Account[],
  credentials: CpaCredential[],
  options?: UnifiedResponseOptions
) {
  const all = [
    ...locals.map((account) => ({ kind: 'local' as const, account })),
    ...credentials.map((credential) => ({
      kind: 'cpa' as const,
      credential,
    })),
  ]
  const start = ((options?.page ?? 1) - 1) * (options?.pageSize ?? 20)
  const pageItems = all.slice(start, start + (options?.pageSize ?? 20))
  const implicitStats = {
    all:
      locals.filter(
        (account) => !(account as Account & { hidden?: boolean }).hidden
      ).length + credentials.length,
    normal:
      locals.filter((account) => account.status === 'active').length +
      credentials.filter(
        (credential) =>
          !credential.disabled &&
          !credential.unavailable &&
          credential.status === 'active'
      ).length,
    abnormal:
      locals.filter((account) => account.status === 'error').length +
      credentials.filter(
        (credential) =>
          !credential.disabled &&
          (credential.unavailable || credential.status !== 'active')
      ).length,
    disabled:
      locals.filter((account) => account.status === 'disabled').length +
      credentials.filter((credential) => credential.disabled).length,
    hidden: locals.filter(
      (account) => (account as Account & { hidden?: boolean }).hidden
    ).length,
  }
  return unifiedResponse(pageItems, {
    total: options?.total ?? all.length,
    errors: options?.errors,
    groups: options?.groups,
    stats: options?.stats ?? implicitStats,
    usage: options?.usage,
  })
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

/** Opens the page header More menu. */
async function openHeaderMore(user: ReturnType<typeof userEvent.setup>) {
  // The bulk action bar renders its own More trigger; the header one comes
  // first in the document order.
  const [trigger] = screen.getAllByRole('button', { name: 'More' })
  await user.click(trigger as HTMLElement)
}

/** Opens the page header More menu and selects one of its items. */
async function clickHeaderMore(
  user: ReturnType<typeof userEvent.setup>,
  name: string
) {
  await openHeaderMore(user)
  await user.click(await screen.findByRole('menuitem', { name }))
}

/** Opens the list of CPA sources from the button beside the source filter. */
async function openCpaSources(
  user: ReturnType<typeof userEvent.setup>,
  count: number
) {
  await user.click(
    await screen.findByRole('button', { name: `Manage sources (${count})` })
  )
}

/** Opens the form for a new CPA source from the page header. */
async function addCpaSource(user: ReturnType<typeof userEvent.setup>) {
  // An empty list offers the same button again below the header.
  const [trigger] = screen.getAllByRole('button', { name: 'Add credential' })
  await user.click(trigger as HTMLElement)
  await user.click(await screen.findByRole('menuitem', { name: 'CPA source' }))
}

/** Opens a row's More actions menu and selects one of its items. */
async function clickRowMore(
  user: ReturnType<typeof userEvent.setup>,
  rowName: string,
  name: string
) {
  await user.click(
    screen.getByRole('button', { name: `More actions for ${rowName}` })
  )
  await user.click(await screen.findByRole('menuitem', { name }))
}

/** Opens the bulk action bar's More menu and selects one of its items. */
async function clickBulkMore(
  user: ReturnType<typeof userEvent.setup>,
  name: string
) {
  await openBulkMore(user)
  await user.click(await screen.findByRole('menuitem', { name }))
}

/** Opens the bulk action bar's More menu without picking an item. */
async function openBulkMore(user: ReturnType<typeof userEvent.setup>) {
  const bulk = screen.getByRole('toolbar', { name: /^Bulk actions for/ })
  await user.click(within(bulk).getByRole('button', { name: 'More' }))
}

/** Clicks a button rendered directly in the bulk action bar. */
async function clickBulkAction(
  user: ReturnType<typeof userEvent.setup>,
  name: string
) {
  const bulk = screen.getByRole('toolbar', { name: /^Bulk actions for/ })
  await user.click(within(bulk).getByRole('button', { name }))
}

async function closeMenus() {
  await userEvent.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('menu')).not.toBeInTheDocument()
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

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/verify/methods') return cpaMethods()
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne, sourceTwo] } }
    }
    if (url === '/api/account/credentials') {
      return unifiedMock([localAccount], [credOne, credTwo])
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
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
  vi.unstubAllGlobals()
})

test('unified accounts table merges local and multiple CPA sources without tabs and supports per-source usage', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: [
        {
          source_id: 1,
          auth_index: credOne.auth_index,
          success: true,
          usage_snapshot: {
            fetched_at: 101,
            usage: {
              fetched_at: 101,
              five_hour: { utilization: 0 },
              seven_day: { utilization: 73 },
            },
          },
        },
      ],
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
  expect(within(cpaOneRow).getByText('Primary CPA')).toBeVisible()
  expect(
    within(cpaOneRow).getByText('Waiting for the first refresh')
  ).toBeVisible()

  const cpaTwoRow = await screen.findByRole('row', {
    name: 'Synthetic CPA Codex',
  })
  expect(within(cpaTwoRow).getByText('Backup CPA')).toBeVisible()

  // Every way to add a credential is behind one button, and the sources open
  // beside the filter that narrows the list to one of them.
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Add credential' }))
  for (const name of ['Local account', 'Import accounts', 'CPA source']) {
    expect(await screen.findByRole('menuitem', { name })).toBeVisible()
  }
  await closeMenus()
  expect(
    screen.getByRole('button', { name: 'Manage sources (2)' })
  ).toBeVisible()

  // Per-row CPA usage calls the mixed batch endpoint and preserves true 0%.
  await user.click(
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
    '/api/account/batch/refresh-usage',
  ])
  expect(post.mock.calls[0]?.[1]).toEqual({
    ids: [],
    cpa: [{ source_id: 1, auth_index: 'synthetic-claude-index' }],
  })
})

test('CPA rows show the account and its plan, and keep the file name in the details', async () => {
  const user = userEvent.setup()
  const filename = 'credential-0123.json'
  const email = 'primary@example.test'
  const originalGet = vi.mocked(api.get).getMockImplementation()
  if (!originalGet) throw new Error('api.get mock is not configured')
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    if (url !== '/api/account/credentials') return originalGet(url, options)
    return unifiedMock(
      [],
      [{ ...credTwo, email, name: filename, account: 'secondary' }]
    )
  })
  await mountAccounts(`/accounts?filter=${filename}`)
  const row = await screen.findByRole('row', { name: email })
  expect(within(row).getByText(email)).toBeVisible()
  expect(within(row).getByText('Plus')).toBeVisible()
  expect(within(row).getByRole('img', { name: 'Codex' })).toBeVisible()
  expect(row).not.toHaveTextContent(filename)
  expect(
    within(row).getByRole('button', { name: `Refresh usage for ${email}` })
  ).not.toHaveAttribute('aria-disabled', 'true')

  await user.click(within(row).getByText(email))
  const dialog = await screen.findByRole('dialog', { name: 'Account details' })
  expect(within(dialog).getByText(filename)).toBeVisible()
  expect(within(dialog).getByText('synthetic-codex-index')).toBeVisible()
  for (const name of ['Copy Credential file', 'Copy Auth index']) {
    expect(within(dialog).getByRole('button', { name })).toBeVisible()
  }
  await user.click(
    within(dialog).getByRole('button', { name: 'Manage source' })
  )
  expect(
    await screen.findByRole('dialog', { name: 'Edit CPA source' })
  ).toBeVisible()
  expect(
    screen.queryByRole('dialog', { name: 'Account details' })
  ).not.toBeInTheDocument()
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
      if (url === '/api/account/groups') {
        return { data: { success: true, data: { items: [] } } }
      }
      const params = (options?.params ?? {}) as AccountListParams
      const p = params.p ?? 1
      if (url === '/api/account/credentials') {
        const pageSize = params.page_size ?? 20
        const start = (p - 1) * pageSize
        const all = [
          ...locals.map((account) => ({ kind: 'local' as const, account })),
          ...credentials.map((credential) => ({
            kind: 'cpa' as const,
            credential,
          })),
        ]
        return unifiedResponse(all.slice(start, start + pageSize), {
          total: locals.length + credentials.length,
        })
      }
      return {
        data: { success: true, data: { items: locals, total: localCount } },
      }
    })

    await mountAccounts()
    const next = () => screen.getByRole('button', { name: 'Go to next page' })
    await screen.findByText(String(localCount + credentials.length))
    const titles = () =>
      screen.getAllByText(/^(Local|CPA) row /).map((node) => node.textContent)
    expect(titles()).toEqual(locals.slice(0, 20).map((item) => item.name))
    await user.click(next())
    await screen.findByText('CPA row 1')
    const cpaNames = credentials.map((item) => item.name)
    if (localCount === 20) {
      expect(titles()).toEqual(cpaNames)
    } else {
      expect(titles()).toEqual(['Local row 21', ...cpaNames.slice(0, 19)])
      await user.click(next())
      await screen.findByText('CPA row 20')
      expect(titles()).toEqual(['CPA row 20'])
    }
    expect(next()).toBeDisabled()
    // Export lives in the header More menu and stays disabled when the
    // selection scope holds no local accounts.
    await openHeaderMore(user)
    expect(
      screen.getByRole('menuitem', { name: 'Export accounts' })
    ).toHaveAttribute('data-disabled', '')
  }
)

test('a direct mixed page waits for the unified count before rendering the requested page', async () => {
  let release: () => void = () => undefined
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne, sourceTwo] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      await pending
      const params = (options?.params ?? {}) as AccountListParams
      return unifiedMock([localAccount], [credOne, credTwo], {
        page: params.p ?? 1,
        pageSize: params.page_size ?? 20,
        total: 3,
      })
    }
    const params = (options?.params ?? {}) as AccountListParams
    const items = (params.p ?? 1) === 1 ? [localAccount] : []
    return { data: { success: true, data: { items, total: 1 } } }
  })
  await mountAccounts('/accounts?page=2&pageSize=2')
  expect(
    await screen.findByRole('button', { name: 'Manage sources (2)' })
  ).toBeVisible()
  // The page must not silently fall back to an unfiltered legacy list while
  // the unified request is still pending.
  expect(screen.queryByRole('row', { name: credOne.name })).toBeNull()
  release()
  expect(await screen.findByRole('row', { name: credTwo.name })).toBeVisible()
  expect(screen.queryByRole('row', { name: credOne.name })).toBeNull()
  expect(screen.getByRole('button', { name: 'Go to next page' })).toBeDisabled()
})

test.each([
  'CPA_AUTH_FAILED',
  'CPA_OUTCOME_UNKNOWN',
  'CPA_RATE_LIMITED',
  'CPA_INVALID_RESPONSE',
])(
  'CPA %s only stops the whole source for source-level failures',
  async (code) => {
    toastError.mockClear()
    vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: {
          items: [
            {
              kind: 'cpa',
              source_id: credOne.source_id,
              auth_index: credOne.auth_index,
              success: false,
              code,
              error_class:
                code === 'CPA_RATE_LIMITED' ? 'rate_limit' : 'response',
              message:
                code === 'CPA_RATE_LIMITED'
                  ? 'Too many requests'
                  : 'Invalid response',
            },
          ],
        },
      },
    })
    await mountAccounts()
    const cpaOneRow = await screen.findByRole('row', {
      name: 'Synthetic CPA Claude',
    })
    const refreshOne = within(cpaOneRow).getByRole('button', {
      name: 'Refresh usage for Synthetic CPA Claude',
    })
    await userEvent.setup().click(refreshOne)
    const sourceLevel = cpaSourceStopCode(code)
    if (sourceLevel) {
      await waitFor(() =>
        expect(screen.getByRole('alert')).toHaveTextContent(
          code === 'CPA_AUTH_FAILED'
            ? 'Primary CPA: CPA rejected the management key'
            : 'Primary CPA: CPA request outcome is unknown. Test the connection to resume.'
        )
      )
      // The stop survives the list refetch triggered by the click: the row's
      // refresh button is disabled once the stopped state has been applied.
      expect(
        await within(
          screen.getByRole('row', { name: 'Synthetic CPA Claude' })
        ).findByRole('button', {
          name: 'Refresh usage for Synthetic CPA Claude',
        })
      ).toHaveAttribute('aria-disabled', 'true')
    } else {
      // The row that failed says why; nothing else on the page changes.
      const reason =
        code === 'CPA_RATE_LIMITED' ? 'Too many requests' : 'Invalid response'
      expect(
        await within(
          screen.getByRole('row', { name: 'Synthetic CPA Claude' })
        ).findByRole('button', { name: reason })
      ).toBeVisible()
      expect(refreshOne).not.toHaveAttribute('aria-disabled', 'true')
      expect(screen.queryByText('CPA source connection issue')).toBeNull()
      expect(toastError).not.toHaveBeenCalled()
      expect(
        within(
          screen.getByRole('row', { name: 'Synthetic CPA Codex' })
        ).getByRole('button', {
          name: 'Refresh usage for Synthetic CPA Codex',
        })
      ).not.toHaveAttribute('aria-disabled', 'true')
    }
  }
)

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
    await waitFor(() => {
      const rowNow = screen.getByRole('row', { name: 'Synthetic CPA Claude' })
      expect(
        within(rowNow).getByRole('button', {
          name: 'Refresh usage for Synthetic CPA Claude',
        })
      ).toHaveAttribute('aria-disabled', 'true')
    })
    // Source 2 and Local account remain completely functional.
    expect(
      screen.getByRole('row', { name: 'Details #17: Local Claude' })
    ).toBeVisible()
    const cpaTwoRow = screen.getByRole('row', { name: 'Synthetic CPA Codex' })
    expect(
      within(cpaTwoRow).getByRole('button', {
        name: 'Refresh usage for Synthetic CPA Codex',
      })
    ).not.toHaveAttribute('aria-disabled', 'true')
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
        data: [
          {
            source_id: 1,
            auth_index: credOne.auth_index,
            success: true,
            usage_snapshot: {
              fetched_at: 103,
              usage: { fetched_at: 103, five_hour: { utilization: 37 } },
            },
          },
        ],
      },
    })
  await mountAccounts()
  const refresh = (credential: CpaCredential) =>
    screen.getByRole('button', { name: `Refresh usage for ${credential.name}` })
  await screen.findByRole('row', { name: credOne.name })
  await user.click(refresh(credOne))
  await waitFor(() =>
    expect(refresh(credOne)).toHaveAttribute('aria-disabled', 'true')
  )
  await user.click(refresh(credTwo))
  await waitFor(() => {
    expect(screen.getByRole('alert')).toHaveTextContent('Primary CPA:')
    expect(screen.getByRole('alert')).toHaveTextContent('Backup CPA:')
  })

  await openCpaSources(user, 2)
  const dialog = screen.getByRole('dialog', { name: 'CPA sources' })
  await user.click(
    within(dialog).getByRole('button', { name: 'Test Primary CPA' })
  )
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
  expect(refresh(credTwo)).toHaveAttribute('aria-disabled', 'true')
  expect(refresh(credOne)).not.toHaveAttribute('aria-disabled', 'true')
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
  // The edit form's footer offers Back, not Close, so the dialog's own close
  // control (header corner) is the way out.
  await user.click(within(dialog).getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
  expect(screen.getByRole('alert')).toHaveTextContent('Primary CPA:')
  expect(screen.getByRole('button', { name })).toHaveAttribute(
    'aria-disabled',
    'true'
  )
})

test('a new CPA source tests and saves its key without verification', async () => {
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
  await addCpaSource(user)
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
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/cpa/sources',
      expect.objectContaining({ management_key: 'synthetic-live-cpa-key' }),
      expect.not.objectContaining({ headers: expect.anything() })
    )
  )
  expect(
    screen.queryByRole('dialog', { name: 'Security verification' })
  ).not.toBeInTheDocument()
  expect(post.mock.calls.map(([url]) => url)).not.toContain('/api/verify')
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
  await openCpaSources(user, 2)
  const listDialog = screen.getByRole('dialog', { name: 'CPA sources' })
  expect(within(listDialog).getByText('Primary CPA')).toBeVisible()
  expect(within(listDialog).getByText('Backup CPA')).toBeVisible()

  await user.click(
    within(listDialog).getByRole('button', { name: 'Edit Primary CPA' })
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
    .mockRejectedValueOnce(cpaError('CPA_STORAGE_UNAVAILABLE'))
    .mockResolvedValueOnce({ data: { success: true, data: saved } })
  await mountAccounts()
  await openCpaSources(user, 2)
  const dialog = within(screen.getByRole('dialog'))
  await user.click(dialog.getByRole('button', { name: 'Add CPA source' }))
  await user.type(dialog.getByLabelText('Base URL'), saved.base_url)
  await user.type(dialog.getByLabelText('Management key'), 'synthetic-test')
  await user.click(dialog.getByRole('button', { name: 'Test CPA connection' }))
  await dialog.findByText('Connected (2 credentials)')
  const save = dialog.getByRole('button', { name: 'Save changes' })
  await user.click(save)
  await dialog.findByText('Failed to save configuration')
  expect(
    dialog.queryByText('Connected (2 credentials)')
  ).not.toBeInTheDocument()
  expect(
    dialog.queryByText('Failed to load CPA credentials')
  ).not.toBeInTheDocument()
  expect(dialog.getByLabelText('Management key')).toHaveValue('synthetic-test')
  vi.mocked(api.get).mockRejectedValue(cpaError('CPA_REQUEST_FAILED'))
  await user.click(save)
  expect(await dialog.findByText(saved.name)).toBeVisible()
  expect(
    dialog.queryByText('Failed to save configuration')
  ).not.toBeInTheDocument()
  expect(post.mock.calls.map(([url]) => url)).toEqual([
    '/api/cpa/sources/test',
    '/api/cpa/sources',
    '/api/cpa/sources',
  ])
})

test('a failed CPA probe still allows saving the source', async () => {
  const user = userEvent.setup()
  const saved = { ...sourceOne, id: 3, name: 'Offline CPA' }
  const post = vi
    .spyOn(api, 'post')
    .mockRejectedValueOnce(cpaError('CPA_TIMEOUT'))
    .mockResolvedValueOnce({ data: { success: true, data: saved } })
  await mountAccounts()
  await openCpaSources(user, 2)
  const dialog = within(screen.getByRole('dialog'))
  await user.click(dialog.getByRole('button', { name: 'Add CPA source' }))
  await user.type(dialog.getByLabelText('Base URL'), saved.base_url)
  await user.type(dialog.getByLabelText('Management key'), 'synthetic-test')
  await user.click(dialog.getByRole('button', { name: 'Test CPA connection' }))
  await dialog.findByText('Request timed out. Try again later.')
  vi.mocked(api.get).mockRejectedValue(cpaError('CPA_REQUEST_FAILED'))
  await user.click(dialog.getByRole('button', { name: 'Save changes' }))
  expect(await dialog.findByText(saved.name)).toBeVisible()
  expect(post.mock.calls.map(([url]) => url)).toEqual([
    '/api/cpa/sources/test',
    '/api/cpa/sources',
  ])
})

test.each(['replace', 'clear'] as const)(
  'CPA management key %s saves directly and a failed save preserves the draft',
  async (action) => {
    const user = userEvent.setup()
    const post = vi.spyOn(api, 'post')
    const put = vi
      .spyOn(api, 'put')
      .mockRejectedValueOnce(cpaError('CPA_STORAGE_UNAVAILABLE'))
      .mockResolvedValueOnce({
        data: {
          success: true,
          data: { ...sourceOne, revision: 'rev-key-changed' },
        },
      })
    await mountAccounts()
    await openCpaSources(user, 2)
    await user.click(
      within(screen.getByRole('dialog')).getByRole('button', {
        name: 'Edit Primary CPA',
      })
    )
    const form = within(screen.getByRole('dialog', { name: 'Edit CPA source' }))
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
    await form.findByText('Failed to save configuration')
    if (action === 'replace') {
      expect(form.getByLabelText('Management key')).toHaveValue(
        'synthetic-new-key'
      )
    } else {
      expect(
        form.getByRole('checkbox', { name: 'Clear saved management key' })
      ).toBeChecked()
    }
    await user.click(form.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
    expect(post).not.toHaveBeenCalled()
    expect(
      screen.queryByRole('dialog', { name: 'Security verification' })
    ).not.toBeInTheDocument()
    expect(put).toHaveBeenLastCalledWith(
      '/api/cpa/sources/1',
      expect.objectContaining(
        action === 'clear'
          ? { clear_key: true }
          : { management_key: 'synthetic-new-key' }
      ),
      expect.not.objectContaining({ headers: expect.anything() })
    )
  }
)

test('row metadata actions send sparse identity patches and never priority/weight', async () => {
  const user = userEvent.setup()
  const flags = {
    localPinned: false,
    localHidden: false,
    cpaPinned: false,
    cpaHidden: false,
  }
  const respond = () => {
    const base = unifiedMock([localAccount], [credOne, credTwo])
    const items = base.data.data.items as Record<string, unknown>[]
    for (const item of items) {
      if (item.kind === 'local') {
        item.pinned = flags.localPinned
        item.hidden = flags.localHidden
      } else if (item.row_id === `cpa:1:${credOne.auth_index}`) {
        item.pinned = flags.cpaPinned
        item.hidden = flags.cpaHidden
      }
    }
    return base
  }
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne, sourceTwo] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      return respond()
    }
    return {
      data: { success: true, data: { items: [localAccount], total: 1 } },
    }
  })
  const patch = vi
    .spyOn(api, 'patch')
    .mockImplementation(async (_url, body) => {
      const payload = body as Record<string, unknown>
      const items = (payload.items ?? []) as Record<string, unknown>[]
      if ('pinned' in payload) {
        for (const item of items) {
          if (item.kind === 'local') flags.localPinned = Boolean(payload.pinned)
          else flags.cpaPinned = Boolean(payload.pinned)
        }
      }
      if ('hidden' in payload) {
        for (const item of items) {
          if (item.kind === 'local') flags.localHidden = Boolean(payload.hidden)
          else flags.cpaHidden = Boolean(payload.hidden)
        }
      }
      return {
        data: { success: true, data: { updated: items.length, items } },
      }
    })
  await mountAccounts()

  // CPA row: identity is (source_id, auth_index), never the visible name.
  await screen.findByRole('row', {
    name: 'Synthetic CPA Claude',
  })
  await clickRowMore(user, 'Synthetic CPA Claude', 'Pin')
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(1))
  expect(patch.mock.calls[0][0]).toBe('/api/account/credentials/metadata')
  expect(patch.mock.calls[0][1]).toEqual({
    items: [
      { kind: 'cpa', source_id: 1, auth_index: 'synthetic-claude-index' },
    ],
    pinned: true,
  })
  expect(patch.mock.calls[0][1]).not.toHaveProperty('priority')
  expect(patch.mock.calls[0][1]).not.toHaveProperty('weight')
  await waitFor(() =>
    expect(
      within(
        screen.getByRole('row', { name: 'Synthetic CPA Claude' })
      ).getByLabelText('Pinned')
    ).toBeVisible()
  )

  // Local row: identity is the positive account_id.
  await screen.findByRole('row', {
    name: 'Details #17: Local Claude',
  })
  await clickRowMore(user, 'Local Claude', 'Hide')
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(2))
  expect(patch.mock.calls[1][1]).toEqual({
    items: [{ kind: 'local', account_id: 17 }],
    hidden: true,
  })
  expect(patch.mock.calls[1][1]).not.toHaveProperty('priority')
  expect(patch.mock.calls[1][1]).not.toHaveProperty('weight')

  // Restoring an already-hidden row sends explicit hidden: false.
  await clickRowMore(user, 'Local Claude', 'Restore')
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(3))
  expect(patch.mock.calls[2][1]).toEqual({
    items: [{ kind: 'local', account_id: 17 }],
    hidden: false,
  })
})

test('batch metadata dialog keeps selection identity and preserves explicit empty values', async () => {
  const user = userEvent.setup()
  const patch = vi
    .spyOn(api, 'patch')
    .mockImplementation(async (_url, body) => {
      const payload = body as Record<string, unknown>
      const items = (payload.items ?? []) as Record<string, unknown>[]
      return {
        data: { success: true, data: { updated: items.length, items } },
      }
    })
  await mountAccounts()

  const cpaRow = await screen.findByRole('row', {
    name: 'Synthetic CPA Claude',
  })
  await user.click(within(cpaRow).getByRole('checkbox'))
  const localRow = await screen.findByRole('row', {
    name: 'Details #17: Local Claude',
  })
  await user.click(within(localRow).getByRole('checkbox'))

  await clickBulkAction(user, 'Batch edit')
  const dialog = screen.getByRole('dialog', { name: 'Batch edit' })
  // The count is interpolated from the two selected rows.
  expect(
    within(dialog).getByText('Checked fields apply to 2 selected accounts.')
  ).toBeVisible()
  // Clear tags is an explicit empty value for every selected row.
  await user.click(within(dialog).getByRole('checkbox', { name: 'Tags' }))
  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(patch).toHaveBeenCalled())
  expect(patch.mock.calls.at(-1)?.[1]).toEqual({
    items: [
      { kind: 'local', account_id: 17 },
      { kind: 'cpa', source_id: 1, auth_index: 'synthetic-claude-index' },
    ],
    tags: [],
  })
  expect(patch.mock.calls.at(-1)?.[1]).not.toHaveProperty('priority')
  expect(patch.mock.calls.at(-1)?.[1]).not.toHaveProperty('weight')
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Batch edit' })
    ).not.toBeInTheDocument()
  )
  // The second batch edit submits only the checked group field, with an
  // explicit empty value to clear the group.
  await waitFor(() =>
    expect(
      screen.getByRole('toolbar', { name: /^Bulk actions for/ })
    ).toBeVisible()
  )
  await clickBulkAction(user, 'Batch edit')
  const groupDialog = screen.getByRole('dialog', { name: 'Batch edit' })
  await user.click(within(groupDialog).getByRole('checkbox', { name: 'Group' }))
  await user.click(
    within(groupDialog).getByRole('button', { name: 'Save changes' })
  )
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(2))
  expect(patch.mock.calls.at(-1)?.[1]).toEqual({
    items: [
      { kind: 'local', account_id: 17 },
      { kind: 'cpa', source_id: 1, auth_index: 'synthetic-claude-index' },
    ],
    group_name: '',
  })
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Batch edit' })
    ).not.toBeInTheDocument()
  )
})

test('metadata batch actions only target visible rows in the current filtered list', async () => {
  const user = userEvent.setup()
  const patch = vi
    .spyOn(api, 'patch')
    .mockImplementation(async (_url, body) => {
      const payload = body as Record<string, unknown>
      const items = (payload.items ?? []) as Record<string, unknown>[]
      return {
        data: { success: true, data: { updated: items.length, items } },
      }
    })
  const get = vi.mocked(api.get)
  const hiddenLocal = { ...localAccount, id: 19, name: 'Hidden Local' }
  // The server returns rows according to the requested visibility filter:
  // "all" includes the hidden row, "visible" omits it.
  get.mockImplementation(async (url, options) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne, sourceTwo] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      const visibility = (options?.params as AccountListParams | undefined)
        ?.visibility
      return visibility === 'all'
        ? unifiedMock([localAccount, hiddenLocal], [credOne])
        : unifiedMock([localAccount], [])
    }
    return {
      data: { success: true, data: { items: [localAccount], total: 1 } },
    }
  })
  await mountAccounts('/accounts?visibility=%5B%22all%22%5D')

  const cpaRow = await screen.findByRole('row', {
    name: 'Synthetic CPA Claude',
  })
  expect(
    screen.getByRole('row', { name: 'Details #19: Hidden Local' })
  ).toBeVisible()
  await user.click(within(cpaRow).getByRole('checkbox'))
  const localRow = await screen.findByRole('row', {
    name: 'Details #17: Local Claude',
  })
  await user.click(within(localRow).getByRole('checkbox'))
  await clickBulkMore(user, 'Hide')

  const visibilityCalls = () =>
    get.mock.calls
      .filter(([url]) => url === '/api/account/credentials')
      .map(
        ([, options]) =>
          (options?.params as AccountListParams | undefined)?.visibility
      )
  // The all-visibility scope was queried at least once; the second entry comes from
  // the table re-rendering the same filter after the batch hide.
  expect(
    visibilityCalls().filter((v) => v === 'all').length
  ).toBeGreaterThanOrEqual(1)

  // The bulk actions stand where the filters were until nothing is selected.
  expect(screen.queryByRole('button', { name: 'Expand' })).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Clear selection' }))
  // Switching the visibility filter re-queries the server; rows absent from the
  // fresh response cannot be part of a batch metadata request.
  await user.click(screen.getByRole('button', { name: 'Expand' }))
  await user.click(screen.getByRole('button', { name: /Visibility/ }))
  await user.click(await screen.findByRole('option', { name: 'Visible' }))
  await waitFor(() =>
    expect(visibilityCalls().filter((v) => v !== 'all')).toEqual(['visible'])
  )
  await waitFor(() =>
    expect(
      screen.queryByRole('row', { name: 'Synthetic CPA Claude' })
    ).not.toBeInTheDocument()
  )
  expect(
    screen.queryByRole('row', { name: 'Details #19: Hidden Local' })
  ).not.toBeInTheDocument()
  const survivingLocalRow = await screen.findByRole('row', {
    name: 'Details #17: Local Claude',
  })
  expect(
    within(survivingLocalRow).queryByRole('checkbox', { checked: true })
  ).not.toBeInTheDocument()
  await user.click(within(survivingLocalRow).getByRole('checkbox'))
  await clickBulkAction(user, 'Batch edit')
  const groupDialog = screen.getByRole('dialog', { name: 'Batch edit' })
  await user.click(within(groupDialog).getByRole('checkbox', { name: 'Group' }))
  await user.type(within(groupDialog).getByLabelText('Group name'), 'Team A')
  await user.click(
    within(groupDialog).getByRole('button', { name: 'Save changes' })
  )
  await waitFor(() => expect(patch).toHaveBeenCalled())
  expect(patch.mock.calls.at(-1)?.[1]).toEqual({
    items: [{ kind: 'local', account_id: 17 }],
    group_name: 'Team A',
  })
})

test('unified list errors are shown explicitly and never fall back to unfiltered legacy lists', async () => {
  const get = vi.mocked(api.get)
  get.mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne, sourceTwo] } }
    }
    if (url === '/api/account/credentials') {
      throw cpaError('CPA_REQUEST_FAILED')
    }
    return {
      data: { success: true, data: { items: [localAccount], total: 1 } },
    }
  })
  await mountAccounts()
  expect(await screen.findByText('Failed to load accounts')).toBeVisible()
  expect(
    screen.queryByRole('row', { name: 'Details #17: Local Claude' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('row', { name: 'Synthetic CPA Claude' })
  ).not.toBeInTheDocument()
  expect(
    get.mock.calls.some(
      ([url]) =>
        url === '/api/account/' || url === '/api/cpa/sources/credentials'
    )
  ).toBe(false)
})

test('the type filter is sent to the unified endpoint and partial source errors stay visible', async () => {
  const get = vi.mocked(api.get)
  get.mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne, sourceTwo] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      return unifiedMock([localAccount], [credOne], {
        total: 1,
        groups: [],
        errors: [
          {
            source_id: 2,
            source_name: 'Backup CPA',
            code: 'CPA_AUTH_FAILED',
          },
        ],
      })
    }
    return {
      data: { success: true, data: { items: [localAccount], total: 1 } },
    }
  })
  await mountAccounts(
    '/accounts?type=%5B%22oauth%22%5D&platform=%5B%22anthropic%22%5D&status=%5B%22active%22%5D'
  )

  await screen.findByRole('row', { name: 'Details #17: Local Claude' })
  const call = get.mock.calls.find(
    ([url]) => url === '/api/account/credentials'
  )
  expect(call).toBeDefined()
  expect(call?.[1]?.params).toMatchObject({
    type: 'oauth',
    platform: 'anthropic',
    status: 'active',
    visibility: 'visible',
    source: 'all',
  })
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Backup CPA: CPA rejected the management key'
  )
})

const selectedCheckboxes = () =>
  screen
    .getAllByRole('checkbox')
    .filter(
      (checkbox) =>
        checkbox.getAttribute('aria-checked') === 'true' &&
        checkbox.getAttribute('aria-label') === 'Select row'
    )

interface MetadataRowFixture {
  kind: 'local' | 'cpa'
  name: string
  pinned: boolean
  hidden: boolean
  group_name?: string
  tags?: string[]
  sourceId?: number
}

function unifiedRowsMock(rows: MetadataRowFixture[]) {
  const items = rows.map((row, index) =>
    row.kind === 'local'
      ? {
          kind: 'local' as const,
          row_id: `local:${index + 1}`,
          source_key: 'local',
          source_label: 'Local',
          name: row.name,
          platform: 'anthropic',
          type: 'oauth',
          status: 'active',
          pinned: row.pinned,
          hidden: row.hidden,
          group_name: row.group_name ?? '',
          tags: row.tags ?? [],
          account: {
            ...localAccount,
            id: index + 1,
            name: row.name,
            priority: 0,
          },
        }
      : {
          kind: 'cpa' as const,
          row_id: `cpa:${row.sourceId ?? 1}:${row.name}`,
          source_key: `cpa:${row.sourceId ?? 1}`,
          source_id: row.sourceId ?? 1,
          source_name: row.sourceId === 2 ? sourceTwo.name : sourceOne.name,
          source_label: `CPA · ${row.sourceId === 2 ? sourceTwo.name : sourceOne.name}`,
          name: row.name,
          platform: 'claude',
          type: 'oauth',
          status: 'active',
          pinned: row.pinned,
          hidden: row.hidden,
          group_name: row.group_name ?? '',
          tags: row.tags ?? [],
          credential: {
            ...credOne,
            source_id: row.sourceId ?? 1,
            source_name: row.sourceId === 2 ? sourceTwo.name : sourceOne.name,
            auth_index: row.name,
            name: row.name,
          },
        }
  )
  return {
    data: {
      success: true,
      data: {
        items,
        total: items.length,
        page: 1,
        page_size: 20,
        groups: [],
        errors: [],
      },
    },
  }
}

test('export scope: CPA-only selection disables local export; empty and mixed selection keep local scope', async () => {
  const user = userEvent.setup()
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      return unifiedMock([localAccount], [credOne])
    }
    return {
      data: { success: true, data: { items: [localAccount], total: 1 } },
    }
  })
  await mountAccounts()

  // The header More menu unmounts when it closes, so its Export item is read
  // again after every selection change instead of holding a stale node.
  const exportDisabled = async () => {
    await openHeaderMore(user)
    const item = screen.getByRole('menuitem', { name: 'Export accounts' })
    const disabled = item.hasAttribute('data-disabled')
    await closeMenus()
    return disabled
  }

  // No selection: falls back to the local rows on the current page.
  expect(await exportDisabled()).toBe(false)

  const localRow = await screen.findByRole('row', {
    name: 'Details #17: Local Claude',
  })
  const cpaRow = await screen.findByRole('row', {
    name: 'Synthetic CPA Claude',
  })

  // Only CPA selected: local export is disabled instead of exporting page rows.
  await user.click(within(cpaRow).getByRole('checkbox'))
  expect(selectedCheckboxes()).toHaveLength(1)
  expect(await exportDisabled()).toBe(true)

  // Mixed selection: export is enabled again (selected locals only).
  await user.click(within(localRow).getByRole('checkbox'))
  expect(selectedCheckboxes()).toHaveLength(2)
  expect(await exportDisabled()).toBe(false)

  // Clearing both returns to the unselected fallback.
  await user.click(within(cpaRow).getByRole('checkbox'))
  await user.click(within(localRow).getByRole('checkbox'))
  expect(await exportDisabled()).toBe(false)
})

test('export scope: mixed selection passes only selected local IDs to the export dialog', async () => {
  const user = userEvent.setup()
  const secondLocal = { ...localAccount, id: 18, name: 'Second Local' }
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      return unifiedMock([localAccount, secondLocal], [credOne])
    }
    return {
      data: {
        success: true,
        data: { items: [localAccount, secondLocal], total: 2 },
      },
    }
  })
  const proof = vi.spyOn(api, 'post').mockImplementation(async (url, body) => {
    if (url === '/api/verify') {
      const context = (body as { context?: Record<string, unknown> })?.context
      return {
        data: {
          success: true,
          data: {
            proof_token: 'synthetic-proof',
            scope: 'admin.account.manage',
            method: 'session',
            context,
            expires_at: Math.floor(Date.now() / 1000) + 300,
          },
        },
      }
    }
    return { data: { success: true, data: null } }
  })
  // The export itself is a GET returning a Blob; keep the real dialog flow.
  const transport = vi.mocked(api.get)
  const previousGet = transport.getMockImplementation()
  transport.mockImplementation(async (url, config) => {
    if (url === '/api/account/export') {
      return {
        data: new Blob(['synthetic export'], { type: 'application/json' }),
      }
    }
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope: 'admin.account.manage',
            methods: [{ method: 'session', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    return previousGet ? previousGet(url, config) : { data: null }
  })
  vi.stubGlobal(
    'URL',
    class extends URL {
      static createObjectURL = vi.fn(() => 'blob:synthetic')
      static revokeObjectURL = vi.fn()
    }
  )
  const click = vi
    .spyOn(HTMLAnchorElement.prototype, 'click')
    .mockImplementation(() => undefined)
  await mountAccounts('/accounts')

  // #17 is on the page but must stay out of the export scope.
  const firstLocal = await screen.findByRole('row', {
    name: 'Details #17: Local Claude',
  })
  expect(within(firstLocal).getByRole('checkbox')).not.toBeChecked()
  const secondLocalRow = await screen.findByRole('row', {
    name: 'Details #18: Second Local',
  })
  const cpaRow = await screen.findByRole('row', {
    name: 'Synthetic CPA Claude',
  })
  await user.click(within(cpaRow).getByRole('checkbox'))
  await user.click(within(secondLocalRow).getByRole('checkbox'))
  expect(within(firstLocal).getByRole('checkbox')).not.toBeChecked()

  await clickHeaderMore(user, 'Export accounts')
  const dialog = await screen.findByRole('dialog', {
    name: 'Export credential files',
  })
  await user.click(
    within(dialog).getByRole('button', { name: 'Export credentials' })
  )
  // Only opening the dialog does not authorize anything; the confirmation's
  // Download generates the step-up proof for the selected local ID.
  expect(proof.mock.calls.some(([url]) => url === '/api/verify')).toBe(false)
  const confirm = await screen.findByRole('alertdialog', {
    name: 'Export account credentials?',
  })
  expect(click).not.toHaveBeenCalled()
  await user.click(within(confirm).getByRole('button', { name: 'Download' }))
  // A successful export downloads once through a temporary anchor and releases
  // the object URL, and asks the server for the selected local ID only.
  await waitFor(() => expect(click).toHaveBeenCalledTimes(1))
  expect(URL.createObjectURL).toHaveBeenCalledTimes(1)
  expect(URL.revokeObjectURL).toHaveBeenCalledTimes(1)
  const verifyCall = proof.mock.calls.find(([url]) => url === '/api/verify')
  expect(
    (verifyCall?.[1] as { context?: unknown } | undefined)?.context
  ).toEqual({ action: 'export', ids: [18] })
  const exportCall = transport.mock.calls.find(
    ([url]) => url === '/api/account/export'
  )
  expect(exportCall?.[1]).toMatchObject({ params: { ids: '18' } })
  expect(within(firstLocal).getByRole('checkbox')).not.toBeChecked()
  expect(
    proof.mock.calls.filter(([url]) => url === '/api/verify')
  ).toHaveLength(1)
})

test('stored CPA usage under credential.usage_snapshot survives a page reload', async () => {
  const now = Math.floor(Date.now() / 1000)
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      return unifiedResponse([
        {
          kind: 'cpa',
          credential: {
            ...credOne,
            usage_snapshot: {
              usage: {
                fetched_at: now - 60,
                five_hour: { utilization: 63 },
                seven_day: { utilization: 79 },
              },
              fetched_at: now - 60,
            },
          },
        },
      ])
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  await mountAccounts('/accounts')
  const row = await screen.findByRole('row', { name: /Synthetic CPA Claude/ })
  expect(within(row).getByRole('progressbar', { name: '5h' })).toHaveAttribute(
    'aria-valuenow',
    '63'
  )
  expect(within(row).getByRole('progressbar', { name: '7d' })).toHaveAttribute(
    'aria-valuenow',
    '79'
  )
})

test('bulk enable and disable send the agreed contracts and name partial failures', async () => {
  const user = userEvent.setup()
  toastError.mockClear()
  toastSuccess.mockClear()
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/account/batch/update') {
      return {
        data: {
          success: true,
          data: [
            { id: 1, success: true },
            {
              id: 2,
              success: false,
              message: 'Account changed; reload and try again',
            },
          ],
        },
      }
    }
    throw new Error(`Unexpected POST ${String(url)}`)
  })
  const patch = vi.spyOn(api, 'patch').mockImplementation(async (url) => {
    if (url === '/api/cpa/sources/1/credentials/status') {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                auth_index: 'bulk-cpa',
                success: false,
                message: 'Source key expired',
              },
            ],
          },
        },
      }
    }
    throw new Error(`Unexpected PATCH ${String(url)}`)
  })
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      return unifiedRowsMock([
        { kind: 'local', name: 'Local A', pinned: false, hidden: false },
        { kind: 'local', name: 'Local B', pinned: false, hidden: false },
        { kind: 'cpa', name: 'bulk-cpa', pinned: false, hidden: false },
      ])
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  await mountAccounts('/accounts?visibility=%5B%22all%22%5D')
  await screen.findByRole('row', { name: /Local A/ })
  // Every metadata write revalidates the list and swaps in new row nodes, so
  // select from the live DOM each round instead of keeping stale handles.
  for (let guard = 0; guard < 5; guard += 1) {
    const unchecked = screen
      .getAllByRole('checkbox')
      .filter(
        (candidate) =>
          candidate.getAttribute('aria-label') === 'Select row' &&
          candidate.getAttribute('aria-checked') === 'false'
      )
    if (unchecked.length === 0) break
    await user.click(unchecked[0] as HTMLElement)
  }

  // Enable sends the status patch for local rows and one per-source PATCH for
  // the CPA credential, with disabled:false.
  await clickBulkMore(user, 'Enable')
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(post.mock.calls[0][0]).toBe('/api/account/batch/update')
  expect(post.mock.calls[0][1]).toEqual({
    ids: [1, 2],
    patch: { status: 'active' },
  })
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(1))
  expect(patch.mock.calls[0][0]).toBe('/api/cpa/sources/1/credentials/status')
  expect(patch.mock.calls[0][1]).toEqual({
    items: [{ auth_index: 'bulk-cpa', disabled: false }],
  })
  // Every failed row is named; the merged call never reports success.
  await waitFor(() => expect(toastError).toHaveBeenCalledTimes(1))
  const failures = String(toastError.mock.calls[0]?.[0])
  expect(failures).toContain('Account changed; reload and try again')
  expect(failures).toContain('Source key expired')
  expect(toastSuccess).not.toHaveBeenCalled()

  await clickBulkMore(user, 'Disable')
  await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
  expect(post.mock.calls[1][1]).toEqual({
    ids: [1, 2],
    patch: { status: 'disabled' },
  })
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(2))
  expect(patch.mock.calls[1][1]).toEqual({
    items: [{ auth_index: 'bulk-cpa', disabled: true }],
  })
})

test('bulk Pin/Unpin/Hide/Restore always send explicit true/false regardless of row state', async () => {
  const user = userEvent.setup()
  const patch = vi
    .spyOn(api, 'patch')
    .mockImplementation(async (_url, body) => {
      const payload = body as Record<string, unknown>
      const items = (payload.items ?? []) as Record<string, unknown>[]
      return { data: { success: true, data: { updated: items.length, items } } }
    })
  const allPinned = unifiedRowsMock([
    { kind: 'local', name: 'Pinned A', pinned: true, hidden: true },
    { kind: 'cpa', name: 'pinned-cpa', pinned: true, hidden: true },
  ])
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') return allPinned
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  await mountAccounts('/accounts?visibility=%5B%22all%22%5D')

  await screen.findByRole('row', { name: /Pinned A/ })
  await screen.findByRole('row', { name: /pinned-cpa/ })
  // The credentials query revalidates after every metadata write and renders a
  // fresh table, so select from the live DOM rather than stale handles.
  const selectRemaining = async () => {
    const boxes = screen
      .getAllByRole('checkbox')
      .filter(
        (checkbox) =>
          checkbox.getAttribute('aria-label') === 'Select row' &&
          checkbox.getAttribute('aria-checked') === 'false'
      )
    for (const checkbox of boxes) await user.click(checkbox)
  }
  await selectRemaining()

  // All pinned: Pin still sends true; Unpin sends false.
  await clickBulkMore(user, 'Pin')
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(1))
  expect(patch.mock.calls[0][1]).toMatchObject({ pinned: true })
  await clickBulkMore(user, 'Unpin')
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(2))
  expect(patch.mock.calls[1][1]).toMatchObject({ pinned: false })

  // All hidden: Hide still sends true; Restore sends false.
  await clickBulkMore(user, 'Hide')
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(3))
  expect(patch.mock.calls[2][1]).toMatchObject({ hidden: true })
  await clickBulkMore(user, 'Restore')
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(4))
  expect(patch.mock.calls[3][1]).toMatchObject({ hidden: false })

  // Mixed rows and repeated clicks keep the explicit directions.
  await selectRemaining()
  await clickBulkMore(user, 'Pin')
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(5))
  expect(patch.mock.calls[4][1]).toMatchObject({
    items: [
      { kind: 'local', account_id: 1 },
      { kind: 'cpa', source_id: 1, auth_index: 'pinned-cpa' },
    ],
    pinned: true,
  })
  await clickBulkMore(user, 'Unpin')
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(6))
  expect(patch.mock.calls[5][1]).toMatchObject({ pinned: false })

  for (const call of patch.mock.calls) {
    expect(call[1]).not.toHaveProperty('priority')
    expect(call[1]).not.toHaveProperty('weight')
  }
})

test('bulk actions on mixed pinned/hidden rows send forward values and keep single-row toggle', async () => {
  const user = userEvent.setup()
  const patch = vi
    .spyOn(api, 'patch')
    .mockImplementation(async (_url, body) => {
      const payload = body as Record<string, unknown>
      const items = (payload.items ?? []) as Record<string, unknown>[]
      return { data: { success: true, data: { updated: items.length, items } } }
    })
  const mixed = unifiedRowsMock([
    { kind: 'local', name: 'Mixed Pinned', pinned: true, hidden: false },
    { kind: 'cpa', name: 'mixed-plain', pinned: false, hidden: true },
  ])
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') return mixed
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  await mountAccounts('/accounts?visibility=%5B%22all%22%5D')

  await screen.findByRole('row', { name: /Mixed Pinned/ })
  await screen.findByRole('row', { name: /mixed-plain/ })
  // Single-row toggle stays a toggle.
  await clickRowMore(user, 'Mixed Pinned', 'Unpin')
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(1))
  expect(patch.mock.calls[0][1]).toEqual({
    items: [{ kind: 'local', account_id: 1 }],
    pinned: false,
  })
  await clickRowMore(user, 'mixed-plain', 'Pin')
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(2))
  expect(patch.mock.calls[1][1]).toEqual({
    items: [{ kind: 'cpa', source_id: 1, auth_index: 'mixed-plain' }],
    pinned: true,
  })

  // Mixed selection: forward actions regardless of the mixed values.
  const rows = screen
    .getAllByRole('checkbox')
    .filter(
      (checkbox) =>
        checkbox.getAttribute('aria-label') === 'Select row' &&
        checkbox.getAttribute('aria-checked') === 'false'
    )
  for (const checkbox of rows) await user.click(checkbox)
  await clickBulkMore(user, 'Hide')
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(3))
  expect(patch.mock.calls[2][1]).toMatchObject({ hidden: true })
  await clickBulkMore(user, 'Restore')
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(4))
  expect(patch.mock.calls[3][1]).toMatchObject({ hidden: false })
})

test('metadata tags round-trip commas and newlines without splitting', async () => {
  const user = userEvent.setup()
  const patch = vi
    .spyOn(api, 'patch')
    .mockImplementation(async (_url, body) => {
      const payload = body as Record<string, unknown>
      const items = (payload.items ?? []) as Record<string, unknown>[]
      return { data: { success: true, data: { updated: items.length, items } } }
    })
  const withTags = unifiedRowsMock([
    {
      kind: 'local',
      name: 'Tagged Local',
      pinned: false,
      hidden: false,
      tags: ['east,west', 'line\nbreak'],
    },
  ])
  // Each credentials read returns a fresh object, so the table re-renders the
  // row after a save and every tag edit starts from the stored tags.
  let storedTags = ['east,west', 'line\nbreak']
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      const page = withTags.data.data
      return {
        ...withTags,
        data: {
          ...withTags.data,
          data: {
            ...page,
            items: page.items.map((item) => ({
              ...item,
              tags: [...storedTags],
            })),
          },
        },
      }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  await mountAccounts()

  await screen.findByRole('row', { name: /Tagged Local/ })
  await clickRowMore(user, 'Tagged Local', 'Edit tags')
  const dialog = screen.getByRole('dialog', { name: 'Edit tags' })
  // Wait until the dialog has loaded the row's saved tags before asserting on
  // the list; the first paint still shows the empty initial state.
  await within(dialog).findByLabelText('Tag item 2')
  // The hint describes one tag per item instead of comma-separated input.
  expect(
    within(dialog).getByText(
      'One tag per item. Click Add tag to add another; remove all items to clear every tag.'
    )
  ).toBeVisible()
  // Both original tags are shown as individual items. A newline must be
  // compared with toHaveValue: getByDisplayValue folds line breaks to spaces.
  expect(within(dialog).getByLabelText('Tag item 1')).toHaveValue('east,west')
  expect(within(dialog).getByLabelText('Tag item 2')).toHaveValue('line\nbreak')
  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(1))
  storedTags = ['east,west', 'line\nbreak']
  expect(patch.mock.calls[0][1]).toEqual({
    items: [{ kind: 'local', account_id: 1 }],
    tags: ['east,west', 'line\nbreak'],
  })

  // New tags are added as separate items, never split by comma.
  await clickRowMore(user, 'Tagged Local', 'Edit tags')
  const secondDialog = screen.getByRole('dialog', { name: 'Edit tags' })
  const addTag = within(secondDialog).getByRole('button', { name: 'Add tag' })
  await user.click(addTag)
  const inputs = within(secondDialog).getAllByRole('textbox')
  await user.type(inputs.at(-1) as HTMLElement, 'one,two')
  expect(within(secondDialog).getAllByRole('textbox')).toHaveLength(3)
  // Publish the saved tags before the mutation settles, so the invalidated
  // credentials read already returns them to the table.
  storedTags = ['east,west', 'line\nbreak', 'one,two']
  await user.click(
    within(secondDialog).getByRole('button', { name: 'Save changes' })
  )
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(2))
  expect(patch.mock.calls[1][1]).toMatchObject({
    tags: ['east,west', 'line\nbreak', 'one,two'],
  })
  // The reopened dialog must start from the refetched tags.
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit tags' })
    ).not.toBeInTheDocument()
  )

  // Explicit empty list still clears all tags.
  const rowAfterSave = await screen.findByRole('row', {
    name: /Tagged Local/,
  })
  await user.click(
    await within(rowAfterSave).findByRole('button', { name: 'Show all tags' })
  )
  expect(await screen.findByText('one,two')).toBeVisible()
  await user.keyboard('{Escape}')
  await clickRowMore(user, 'Tagged Local', 'Edit tags')
  const thirdDialog = screen.getByRole('dialog', { name: 'Edit tags' })
  // Removing an item shifts the later items down by one, so the first slot
  // always holds the next item to remove. The button that takes the removed
  // slot keeps focus for keyboard users.
  const removeButtons = () =>
    within(thirdDialog).queryAllByRole('button', {
      name: /^Remove tag item/,
    })
  await within(thirdDialog).findByLabelText('Tag item 3')
  expect(removeButtons()).toHaveLength(3)
  for (let i = 0; i < 3; i++) {
    await user.click(removeButtons().at(0) as HTMLElement)
    expect(
      within(thirdDialog).queryAllByRole('button', {
        name: /^Remove tag item/,
      })
    ).toHaveLength(2 - i)
    if (i < 2) {
      expect(document.activeElement?.getAttribute('aria-label')).toBe(
        'Remove tag item 1'
      )
    }
  }
  expect(within(thirdDialog).queryAllByRole('textbox')).toHaveLength(0)
  await user.click(
    within(thirdDialog).getByRole('button', { name: 'Save changes' })
  )
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(3))
  expect(patch.mock.calls[2][1]).toEqual({
    items: [{ kind: 'local', account_id: 1 }],
    tags: [],
  })
})

test('View toggles a hideable column off and back on', async () => {
  const user = userEvent.setup()
  await mountAccounts()
  await screen.findByRole('row', { name: 'Details #17: Local Claude' })
  const sourceHeader = () =>
    screen.queryByRole('columnheader', { name: 'Source' })
  expect(sourceHeader()).toBeVisible()
  // The filter-only helper columns stay hidden by default and are not offered
  // in the View menu (they have enableHiding=false).
  expect(
    screen.queryByRole('columnheader', { name: 'Group' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('columnheader', { name: 'Visibility' })
  ).not.toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: 'View' }))
  expect(
    await screen.findByRole('menuitemcheckbox', { name: 'Source' })
  ).toHaveAttribute('aria-checked', 'true')
  expect(
    screen.queryByRole('menuitemcheckbox', { name: 'Group' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('menuitemcheckbox', { name: 'Visibility' })
  ).not.toBeInTheDocument()

  // Hiding a column removes it from the table. Base UI checkbox menu items
  // keep the menu open after toggle, so the same menu stays usable.
  await user.click(
    await screen.findByRole('menuitemcheckbox', { name: 'Source' })
  )
  await waitFor(() => expect(sourceHeader()).not.toBeInTheDocument())

  // While the menu is still open the toggle reflects the hidden state and
  // restores the column without reopening the menu.
  const hiddenToggle = await screen.findByRole('menuitemcheckbox', {
    name: 'Source',
  })
  expect(hiddenToggle).toHaveAttribute('aria-checked', 'false')
  await user.click(hiddenToggle)
  await waitFor(() => expect(sourceHeader()).toBeVisible())
  expect(
    screen.getByRole('menuitemcheckbox', { name: 'Source' })
  ).toHaveAttribute('aria-checked', 'true')
})

test('columns nobody filled stay out of the list and the View menu brings them back', async () => {
  const user = userEvent.setup()
  await mountAccounts()
  await screen.findByRole('row', { name: 'Details #17: Local Claude' })
  for (const name of ['Account', 'Status', 'Plan usage', 'Source', 'Actions']) {
    expect(screen.getByRole('columnheader', { name })).toBeVisible()
  }
  const extra = ['Group & tags', 'Scheduling', 'Expires at']
  for (const name of extra) {
    expect(screen.queryByRole('columnheader', { name })).toBeNull()
  }
  await user.click(screen.getByRole('button', { name: 'View' }))
  for (const name of extra) {
    await user.click(await screen.findByRole('menuitemcheckbox', { name }))
    expect(await screen.findByRole('columnheader', { name })).toBeVisible()
  }
})

test('group, tags and expiry take a column as soon as one row has them', async () => {
  const page = unifiedRowsMock([
    {
      kind: 'local',
      name: 'Grouped Local',
      pinned: false,
      hidden: false,
      group_name: 'Team A',
    },
  ])
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/account/credentials') {
      return {
        data: {
          ...page.data,
          data: {
            ...page.data.data,
            items: page.data.data.items.map((item) => ({
              ...item,
              account: { ...localAccount, expires_at: 1_925_035_200 },
            })),
          },
        },
      }
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  await mountAccounts()
  const row = await screen.findByRole('row', { name: /Local Claude|Grouped/ })
  expect(within(row).getByText('Team A')).toBeVisible()
  expect(
    screen.getByRole('columnheader', { name: 'Group & tags' })
  ).toBeVisible()
  expect(within(row).getByText(/^2031-01-01$/)).toBeVisible()
  expect(screen.getByRole('columnheader', { name: 'Expires at' })).toBeVisible()
})

test('tag editing preserves a tag containing a newline and a comma through labelled items', async () => {
  const user = userEvent.setup()
  const patch = vi
    .spyOn(api, 'patch')
    .mockImplementation(async (_url, body) => {
      const payload = body as Record<string, unknown>
      const items = (payload.items ?? []) as Record<string, unknown>[]
      return { data: { success: true, data: { updated: items.length, items } } }
    })
  const rawTag = 'east,west\nsecond line'
  const withTags = unifiedRowsMock([
    {
      kind: 'local',
      name: 'Lossless Local',
      pinned: false,
      hidden: false,
      tags: [rawTag],
    },
  ])
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') return withTags
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  await mountAccounts()
  await screen.findByRole('row', { name: /Lossless Local/ })
  await clickRowMore(user, 'Lossless Local', 'Edit tags')
  const dialog = screen.getByRole('dialog', { name: 'Edit tags' })

  // The label points at the item list; each tag lives in its own labelled
  // textbox, so a comma or newline is kept verbatim rather than split.
  const tagItems = dialog.querySelector<HTMLElement>(
    `#${within(dialog).getByText('Tags').getAttribute('for') ?? ''}`
  )
  expect(tagItems).toBeVisible()
  const firstTag = within(dialog).getByLabelText('Tag item 1')
  expect(firstTag).toHaveValue(rawTag)

  await user.click(within(dialog).getByRole('button', { name: 'Add tag' }))
  const secondTag = within(dialog).getByLabelText('Tag item 2')
  await user.type(secondTag, 'a,b')
  expect(secondTag).toHaveValue('a,b')
  // A newline is kept inside its item rather than splitting it into two tags.
  fireEvent.change(secondTag, { target: { value: 'a,b\nc' } })
  expect(secondTag).toHaveValue('a,b\nc')
  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(1))
  expect(patch.mock.calls[0][1]).toEqual({
    items: [{ kind: 'local', account_id: 1 }],
    tags: [rawTag, 'a,b\nc'],
  })
})

test('tag validation keeps items and reports duplicates, length and count', () => {
  expect(validateTagItems(['east,west', ' line\nbreak '])).toEqual({
    ok: true,
    tags: ['east,west', 'line\nbreak'],
  })
  expect(validateTagItems(['a', 'a'])).toEqual({
    ok: false,
    reason: 'duplicate',
  })
  expect(validateTagItems(['x'.repeat(65)])).toEqual({
    ok: false,
    reason: 'too_long',
  })
  expect(
    validateTagItems(Array.from({ length: 21 }, (_, i) => `tag-${i}`))
  ).toEqual({ ok: false, reason: 'too_many' })
  expect(validateTagItems(['', '  ', 'kept'])).toEqual({
    ok: true,
    tags: ['kept'],
  })
})

test('deleting a CPA source through the dialog refetches the unified list and groups', async () => {
  const user = userEvent.setup()
  const get = vi.mocked(api.get)
  let sources: CpaSource[] = [sourceOne]
  get.mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: sources } }
    }
    if (url === '/api/account/groups') {
      return {
        data: {
          success: true,
          data: {
            items: sources.length ? [{ name: 'Production', count: 1 }] : [],
          },
        },
      }
    }
    if (url === '/api/account/credentials') {
      return unifiedMock([], sources.length ? [credOne] : [], {
        total: sources.length,
        groups: sources.length ? ['Production'] : [],
      })
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  vi.spyOn(api, 'delete').mockImplementation(async () => {
    sources = []
    return { data: { success: true, data: null } }
  })
  await mountAccounts()
  await screen.findByRole('row', { name: 'Synthetic CPA Claude' })
  const credentialCalls = () =>
    get.mock.calls.filter(([url]) => url === '/api/account/credentials').length
  const groupCalls = () =>
    get.mock.calls.filter(([url]) => url === '/api/account/groups').length
  const beforeCredentials = credentialCalls()
  const beforeGroups = groupCalls()

  await openCpaSources(user, 1)
  const dialog = await screen.findByRole('dialog', { name: /CPA sources/ })
  await clickRowMore(user, 'Primary CPA', 'Delete Primary CPA')
  const confirm = await screen.findByRole('alertdialog')
  await user.click(within(confirm).getByRole('button', { name: 'Delete' }))

  await waitFor(() =>
    expect(credentialCalls()).toBeGreaterThan(beforeCredentials)
  )
  await waitFor(() => expect(groupCalls()).toBeGreaterThan(beforeGroups))
  // The dialog lists the remaining (now empty) sources in a modal layer that
  // hides the table from role queries; close it before checking the rows.
  await user.click(
    within(footer(dialog)).getByRole('button', { name: 'Close' })
  )
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
  await waitFor(() =>
    expect(
      screen.queryByRole('row', { name: 'Synthetic CPA Claude' })
    ).not.toBeInTheDocument()
  )
})

test('row and details usage refreshes stay in sync in both directions', async () => {
  const user = userEvent.setup()
  // Opening the page renders the stored snapshot and never POSTs; only the two
  // manual refreshes below can hit the mixed batch refresh endpoint.
  const now = Math.floor(Date.now() / 1000)
  let step = 0
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/account/batch/refresh-usage') {
      step += 1
      return {
        data: {
          success: true,
          data: [
            {
              id: localAccount.id,
              success: true,
              usage_snapshot: {
                fetched_at: now + step,
                five_hour: { utilization: 70 + step - 1 },
              },
            },
          ],
        },
      }
    }
    throw new Error(`Unexpected POST ${String(url)}`)
  })
  const freshSnapshot = { fetched_at: now, five_hour: { utilization: 10 } }
  const freshAccount = {
    ...localAccount,
    usage_snapshot: freshSnapshot,
    usage_fetched_at: now,
  }
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      return unifiedMock([freshAccount], [credOne])
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  await mountAccounts('/accounts')
  const row = await screen.findByRole('row', {
    name: 'Details #17: Local Claude',
  })
  expect(
    await within(row).findByRole('progressbar', { name: '5h' })
  ).toHaveAttribute('aria-valuenow', '10')
  expect(post).not.toHaveBeenCalled()

  // First manual refresh (row): 70%. Updates the details dialog opened before
  // any list refetch.
  await user.click(
    within(row).getByRole('button', {
      name: 'Refresh usage for Local Claude',
    })
  )
  await waitFor(() =>
    expect(
      within(row).getByRole('progressbar', { name: '5h' })
    ).toHaveAttribute('aria-valuenow', '70')
  )
  expect(post).toHaveBeenCalledTimes(1)
  await user.click(within(row).getByText('Local Claude'))
  const dialog = await screen.findByRole('dialog', { name: 'Account details' })
  expect(
    within(dialog).getByRole('progressbar', { name: '5h' })
  ).toHaveAttribute('aria-valuenow', '70')

  // Second manual refresh (details): 71%. The list rows behind the modal are
  // hidden from role queries while it is open, so the sync back to the row is
  // checked after closing it.
  await user.click(
    within(dialog).getByRole('button', {
      name: 'Refresh usage for Local Claude',
    })
  )
  await waitFor(() =>
    expect(
      within(dialog).getByRole('progressbar', { name: '5h' })
    ).toHaveAttribute('aria-valuenow', '71')
  )
  expect(post).toHaveBeenCalledTimes(2)
  await user.click(
    within(footer(dialog)).getByRole('button', { name: 'Close' })
  )
  await waitFor(() => expect(dialog).not.toBeInTheDocument())
  const rowAfterClose = await screen.findByRole('row', {
    name: 'Details #17: Local Claude',
  })
  expect(
    within(rowAfterClose).getByRole('progressbar', { name: '5h' })
  ).toHaveAttribute('aria-valuenow', '71')
  expect(
    post.mock.calls.every(([url]) => url === '/api/account/batch/refresh-usage')
  ).toBe(true)
  expect(post.mock.calls.map(([, body]) => body)).toEqual([
    { ids: [localAccount.id] },
    { ids: [localAccount.id] },
  ])
  // The CPA credential never receives the local refresh.
  const cpaRow = await screen.findByRole('row', {
    name: 'Synthetic CPA Claude',
  })
  expect(
    within(cpaRow).getByText('Waiting for the first refresh')
  ).toBeVisible()
})

test('saving a CPA source refetches the unified list and group options through the dialog', async () => {
  const user = userEvent.setup()
  const get = vi.mocked(api.get)
  let saved: CpaSource | null = null
  get.mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: saved ? [saved] : [] } }
    }
    if (url === '/api/account/groups') {
      return {
        data: {
          success: true,
          data: {
            items: saved ? [{ name: 'Team A', count: 1 }] : [],
          },
        },
      }
    }
    if (url === '/api/account/credentials') {
      return unifiedMock([], saved ? [credOne] : [], {
        total: saved ? 1 : 0,
        groups: saved ? ['Team A'] : [],
      })
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      saved = {
        ...sourceOne,
        name: 'New CPA',
        base_url: 'https://new-cpa.example.test',
      }
      return { data: { success: true, data: saved } }
    }
    return { data: { success: true, data: null } }
  })
  await mountAccounts()
  await screen.findByText('No accounts found')
  const credentialCalls = () =>
    get.mock.calls.filter(([url]) => url === '/api/account/credentials').length
  const groupCalls = () =>
    get.mock.calls.filter(([url]) => url === '/api/account/groups').length
  const beforeCredentials = credentialCalls()
  const beforeGroups = groupCalls()

  await addCpaSource(user)
  const dialog = await screen.findByRole('dialog', {
    name: 'Add CPA source',
  })
  expect(
    within(dialog).queryByRole('button', { name: 'Add CPA source' })
  ).not.toBeInTheDocument()
  await user.type(
    within(dialog).getByLabelText('Base URL'),
    'new-cpa.example.test'
  )
  await user.type(
    within(dialog).getByLabelText('Management key'),
    'synthetic-key'
  )
  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(credentialCalls()).toBeGreaterThan(beforeCredentials)
  )
  await waitFor(() => expect(groupCalls()).toBeGreaterThan(beforeGroups))
  // Saving returns to the list inside the still-open dialog; the table rows
  // behind the modal are hidden from role queries until it closes.
  const listDialog = await screen.findByRole('dialog', { name: 'CPA sources' })
  expect(
    await within(listDialog).findByText('New CPA', { exact: true })
  ).toBeVisible()
  await user.click(
    within(footer(listDialog)).getByRole('button', { name: 'Close' })
  )
  await waitFor(() => expect(listDialog).not.toBeInTheDocument())
  await waitFor(() =>
    expect(
      screen.getByRole('row', { name: 'Synthetic CPA Claude' })
    ).toBeVisible()
  )
})

test('CPA-only batch refresh renders the typed items envelope after a reload', async () => {
  const now = Math.floor(Date.now() / 1000)
  // The server persists the refreshed usage snapshot on the credential.
  let persistedUsage: CpaUsageSnapshot | undefined
  vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/account/batch/refresh-usage') {
      const usage_snapshot: CpaUsageSnapshot = {
        usage: {
          fetched_at: now + 10,
          five_hour: { utilization: 57 },
          seven_day: { utilization: 81 },
        },
        fetched_at: now + 10,
      }
      persistedUsage = usage_snapshot
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                kind: 'cpa',
                source_id: 1,
                auth_index: credOne.auth_index,
                success: true,
                usage_snapshot,
              },
            ],
          },
        },
      }
    }
    throw new Error(`Unexpected POST ${String(url)}`)
  })
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      return unifiedMock(
        [],
        [credOne],
        persistedUsage
          ? { usage: { [credOne.auth_index]: persistedUsage } }
          : undefined
      )
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  await mountAccounts('/accounts')
  const row = await screen.findByRole('row', { name: /Synthetic CPA Claude/ })
  await userEvent.click(
    within(row).getByRole('button', {
      name: 'Refresh usage for Synthetic CPA Claude',
    })
  )
  await waitFor(() =>
    expect(
      within(row).getByRole('progressbar', { name: '5h' })
    ).toHaveAttribute('aria-valuenow', '57')
  )
  // A fresh mount with no browser-memory state reads the persisted snapshot
  // from the list payload (no usage POST on mount).
  cleanup()
  await mountAccounts('/accounts')
  const reloaded = await screen.findByRole('row', {
    name: /Synthetic CPA Claude/,
  })
  expect(
    within(reloaded).getByRole('progressbar', { name: '5h' })
  ).toHaveAttribute('aria-valuenow', '57')
})

test('server credential counts stay stable across pages with local and CPA rows', async () => {
  const stats = { all: 41, normal: 36, abnormal: 2, disabled: 2, hidden: 1 }
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      return unifiedMock([localAccount], [credOne], { total: 41, stats })
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  await mountAccounts('/accounts?page=2&pageSize=20')
  const chips = await screen.findByRole('group', { name: 'Account statistics' })
  await waitFor(() =>
    expect(
      within(chips).getByRole('button', { name: /^All/ })
    ).toHaveTextContent('41')
  )
  expect(
    within(chips).getByRole('button', { name: /^Healthy/ })
  ).toHaveTextContent('36')
  expect(
    within(chips).getByRole('button', { name: /^Abnormal/ })
  ).toHaveTextContent('2')
  expect(
    within(chips).getByRole('button', { name: /^Disabled/ })
  ).toHaveTextContent('2')
  expect(
    within(chips).getByRole('button', { name: /^Hidden/ })
  ).toHaveTextContent('1')
})

test('a stored CPA usage error code renders its translated message instead of the raw code', async () => {
  const now = Math.floor(Date.now() / 1000)
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/sources') {
      return { data: { success: true, data: [sourceOne] } }
    }
    if (url === '/api/account/groups') {
      return { data: { success: true, data: { items: [] } } }
    }
    if (url === '/api/account/credentials') {
      return unifiedMock([], [credOne], {
        usage: {
          [credOne.auth_index]: {
            fetched_at: now - 60,
            error_code: 'CPA_AUTH_FAILED',
            error_at: now - 60,
            usage: {
              fetched_at: now - 120,
              five_hour: { utilization: 42 },
            },
          },
        },
      })
    }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  await mountAccounts('/accounts')
  const row = await screen.findByRole('row', { name: /Synthetic CPA Claude/ })
  expect(within(row).getByRole('progressbar', { name: '5h' })).toHaveAttribute(
    'aria-valuenow',
    '42'
  )
  expect(
    within(row).getByRole('button', { name: 'CPA rejected the management key' })
  ).toBeVisible()
  expect(within(row).queryByText('CPA_AUTH_FAILED')).not.toBeInTheDocument()
})

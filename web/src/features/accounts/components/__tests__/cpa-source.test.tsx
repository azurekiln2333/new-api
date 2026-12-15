import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from '@tanstack/react-router'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError } from 'axios'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { PageFooterProvider } from '@/components/layout/components/page-footer'
import { useAuthStore } from '@/stores/auth-store'

import { isCpaImportSelectionValid, normalizeCpaImportAuthIndexes } from '../../cpa-api'
import { Accounts } from '../../index'

const clients: QueryClient[] = []
const credential = {
  auth_index: 'synthetic-claude-index', name: 'Synthetic CPA Claude', provider: 'claude',
  status: 'active', disabled: false, unavailable: false, plan_type: 'pro',
  last_refresh: '2030-01-02T03:04:05Z', quota: { signals: {} }, success: 0, failed: 0,
}
const settings = { base_url: 'https://synthetic-cpa.invalid', key_configured: true, auth_failed_at: 0, revision: 'synthetic-revision-1' }

function cpaError(code: string) {
  return new AxiosError('Synthetic CPA failure', undefined, undefined, undefined, {
    status: 503, statusText: 'Unavailable', headers: {}, config: {} as never,
    data: { success: false, code, error_class: 'uncertain', message: 'Please try again later.' },
  })
}

async function mountAccounts(existingClient?: QueryClient) {
  const client = existingClient ?? new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } })
  if (!existingClient) clients.push(client)
  client.setQueryData(['status'], {}, { updatedAt: Date.now() + 60_000 })
  const root = createRootRoute()
  const authenticated = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const accounts = createRoute({ getParentRoute: () => authenticated, path: 'accounts/', component: Accounts, validateSearch: (search: Record<string, unknown>) => search })
  const router = createRouter({ routeTree: root.addChildren([authenticated.addChildren([accounts])]), history: createMemoryHistory({ initialEntries: ['/accounts'] }) })
  const footer = document.createElement('div')
  document.body.append(footer)
  render(<QueryClientProvider client={client}><PageFooterProvider container={footer}><RouterProvider router={router} /></PageFooterProvider></QueryClientProvider>)
  await screen.findByRole('heading', { name: 'Accounts' })
  await userEvent.setup().click(screen.getByRole('tab', { name: 'CPA' }))
  return client
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/cpa/settings') return { data: { success: true, data: { ...settings } } }
    if (url === '/api/cpa/credentials') return { data: { success: true, data: { items: [credential], fetched_at: 100 } } }
    if (url === '/api/verify/methods') return { data: { success: true, data: { scope: 'cpa.settings.update', methods: [{ method: 'password', available: true }], oauth_providers: [], password_encryption_enabled: false } } }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
})

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  document.body.replaceChildren()
  vi.restoreAllMocks()
})

function mockCpaImport(result: { created: number; failed: number; items: { index: number; source: string; success: boolean; account_id?: number; message?: string }[] }) {
  return vi.spyOn(api, 'post').mockImplementation(async (url, input) => {
    if (url === '/api/verify') return { data: { success: true, data: { proof_token: 'synthetic-import-proof', scope: (input as { scope: string }).scope, method: 'password', expires_at: Math.floor(Date.now() / 1000) + 300 } } }
    return { data: { success: true, data: result } }
  })
}

async function selectCpaImport(user: ReturnType<typeof userEvent.setup>) {
  const row = await screen.findByRole('row', { name: /Synthetic CPA Claude/ })
  await user.click(within(row).getByRole('checkbox'))
  await user.click(screen.getByRole('button', { name: 'Import to Local Accounts', exact: true }))
  return screen.findByRole('dialog', { name: 'Security verification' })
}

async function confirmCpaImport(user: ReturnType<typeof userEvent.setup>) {
  const verification = await screen.findByRole('dialog', { name: 'Security verification' })
  await user.type(within(verification).getByLabelText('Password', { selector: 'input' }), 'synthetic-password')
  await user.click(within(verification).getByRole('button', { name: 'Verify', exact: true }))
}

test('CPA import selection preserves exact identities and sorts the proof set by UTF-8 without mutating rows', () => {
  const indexes = ['\u{10000}', 'z-index', '\ue000', 'a-index', 'z-index']
  expect(normalizeCpaImportAuthIndexes(indexes)).toEqual(['a-index', 'z-index', '\ue000', '\u{10000}'])
  expect(indexes).toEqual(['\u{10000}', 'z-index', '\ue000', 'a-index', 'z-index'])
  expect(isCpaImportSelectionValid(['source-index', '索引', '\u{10000}'])).toBe(true)
  expect(isCpaImportSelectionValid(Array.from({ length: 100 }, (_, index) => `row-${index}`))).toBe(true)
  for (const invalid of [[], [''], [' a'], ['a '], ['../a'], ['a\\b'], ['a:b'], ['a\u0001'], ['a\u0085'], ['\ud800'], ['界'.repeat(43)], Array.from({ length: 101 }, () => 'a')]) {
    expect(isCpaImportSelectionValid(invalid)).toBe(false)
  }
})

test('CPA selected import binds revision and full indexes once and shows safe partial per-file results', async () => {
  const user = userEvent.setup()
  const post = mockCpaImport({ created: 1, failed: 1, items: [
    { index: 0, source: 'cliproxy-auth-files', success: true, account_id: 71 },
    { index: 1, source: 'cliproxy-auth-files', success: false, message: 'token=synthetic-hidden-credential' },
  ] })
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    if (url === '/api/cpa/settings') return { data: { success: true, data: { ...settings } } }
    if (url === '/api/cpa/credentials') return { data: { success: true, data: { items: [credential, { ...credential, auth_index: 'a-index', name: 'Second CPA' }], fetched_at: 100 } } }
    if (url === '/api/verify/methods') return { data: { success: true, data: { scope: options?.params.scope, methods: [{ method: 'password', available: true }], oauth_providers: [], password_encryption_enabled: false } } }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  const client = await mountAccounts()
  const native = ['accounts', 1, 100, '', {}]
  const other = ['accounts', 2, 100, 'other', {}]
  client.setQueryData(native, { items: [], total: 0 })
  client.setQueryData(other, { items: [], total: 0 })
  await user.click(within(await screen.findByRole('row', { name: /Synthetic CPA Claude/ })).getByRole('checkbox'))
  await user.click(within(screen.getByRole('row', { name: 'Second CPA' })).getByRole('checkbox'))
  const action = screen.getByRole('button', { name: 'Import to Local Accounts', exact: true })
  fireEvent.click(action)
  fireEvent.click(action)
  await confirmCpaImport(user)
  const dialog = await screen.findByRole('dialog', { name: 'CPA import results' })
  expect(within(dialog).getByText('Imported 1 credentials; 1 failed')).toBeVisible()
  expect(within(dialog).getByText('Credential 1: Local account #71')).toBeVisible()
  expect(within(dialog).getByText('Credential 2: Invalid credential file')).toBeVisible()
  expect(dialog).not.toHaveTextContent('synthetic-hidden-credential')
  const imports = post.mock.calls.filter(([url]) => url === '/api/cpa/credentials/import')
  expect(imports).toHaveLength(1)
  expect(imports[0][1]).toEqual({ revision: settings.revision, auth_indexes: ['a-index', credential.auth_index] })
  expect(imports[0][2]).toMatchObject({ singleUseAuthorization: true, headers: { 'X-Security-Proof': 'synthetic-import-proof' } })
  expect(post.mock.calls.find(([url]) => url === '/api/verify')?.[1]).toMatchObject({ scope: 'cpa.credentials.import', context: imports[0][1] })
  expect(client.getQueryState(native)?.isInvalidated).toBe(true)
  expect(client.getQueryState(other)?.isInvalidated).toBe(false)
  expect(JSON.stringify(client.getMutationCache().getAll().map((mutation) => mutation.state))).not.toContain('synthetic-import-proof')
  expect(JSON.stringify(client.getMutationCache().getAll().map((mutation) => mutation.state))).not.toContain('synthetic-hidden-credential')
})

test('cancelling CPA verification sends no import and lets the selected rows start a fresh attempt', async () => {
  const user = userEvent.setup()
  const post = mockCpaImport({ created: 1, failed: 0, items: [{ index: 0, source: 'cliproxy-auth-files', success: true, account_id: 72 }] })
  await mountAccounts()
  const verification = await selectCpaImport(user)
  await user.click(within(verification).getByRole('button', { name: 'Cancel', exact: true }))
  expect(post.mock.calls.filter(([url]) => url === '/api/cpa/credentials/import')).toHaveLength(0)
  expect(screen.queryByRole('dialog', { name: 'CPA import results' })).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Import to Local Accounts', exact: true }))
  await confirmCpaImport(user)
  expect(await screen.findByText('Credential 1: Local account #72')).toBeVisible()
})

test.each(['CPA_AUTH_FAILED', 'CPA_OUTCOME_UNKNOWN', 'CPA_CREDENTIAL_FILE_INVALID', 'SECURITY_PROOF_EXPIRED', 'SECURITY_PROOF_CONSUMED', 'SECURITY_PROOF_CONTEXT_MISMATCH'])('CPA import %s is safe and never automatically retries', async (code) => {
  const user = userEvent.setup()
  const post = vi.spyOn(api, 'post').mockImplementation(async (url, input) => {
    if (url === '/api/verify') return { data: { success: true, data: { proof_token: 'synthetic-import-proof', scope: (input as { scope: string }).scope, method: 'password', expires_at: Math.floor(Date.now() / 1000) + 300 } } }
    throw new AxiosError('synthetic-private-upstream-token', undefined, undefined, undefined, { status: 503, statusText: 'Unavailable', config: {} as never, headers: {}, data: { success: false, code, message: 'synthetic-private-upstream-token' } })
  })
  await mountAccounts()
  await selectCpaImport(user)
  await confirmCpaImport(user)
  const dialog = await screen.findByRole('dialog', { name: 'CPA import results' })
  expect(await within(dialog).findByRole('alert')).not.toHaveTextContent('synthetic-private-upstream-token')
  expect(post.mock.calls.filter(([url]) => url === '/api/cpa/credentials/import')).toHaveLength(1)
  await user.click(within(dialog).getByRole('button', { name: 'Close', exact: true }))
  if (code === 'CPA_AUTH_FAILED' || code === 'CPA_OUTCOME_UNKNOWN') {
    expect(screen.getByRole('button', { name: 'Import to Local Accounts', exact: true })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Refresh CPA credentials' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Test CPA connection' })).toBeEnabled()
  }
})

test.each(['source', 'viewer', 'role', 'session', 'logout-return', 'revision', 'cancel', 'unmount'])('a late CPA import after %s cancellation cannot show results or invalidate native accounts', async (change) => {
  const user = userEvent.setup()
  let finish: (value: unknown) => void = () => undefined
  let signal: AbortSignal | undefined
  vi.spyOn(api, 'post').mockImplementation(async (url, input, options) => {
    if (url === '/api/verify') return { data: { success: true, data: { proof_token: 'synthetic-import-proof', scope: (input as { scope: string }).scope, method: 'password', expires_at: Math.floor(Date.now() / 1000) + 300 } } }
    signal = options?.signal as AbortSignal
    return new Promise((resolve) => { finish = resolve })
  })
  const client = await mountAccounts()
  const native = ['accounts', 1, 100, '', {}]
  client.setQueryData(native, { items: [], total: 0 })
  const sourceTab = screen.getByRole('tab', { name: 'new-api accounts' })
  await selectCpaImport(user)
  await confirmCpaImport(user)
  await waitFor(() => expect(signal).toBeDefined())
  if (change === 'source') fireEvent.click(sourceTab)
  if (change === 'viewer') act(() => useAuthStore.getState().auth.setUser({ id: 2, username: 'other-root', role: 100 }))
  if (change === 'role') act(() => useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 10 }))
  if (change === 'session') act(() => useAuthStore.setState((current) => ({ auth: { ...current.auth, session: { sid: 'replacement-session', current: true, login_method: 'password', ip: '', user_agent: '', created_at: 1, last_active_at: 1, expires_at: 9999999999 } } })))
  if (change === 'logout-return') act(() => {
    useAuthStore.getState().auth.reset()
    useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  })
  if (change === 'revision') act(() => client.setQueryData(['cpa', 1, 100, '', 'settings'], { ...settings, revision: 'synthetic-revision-2' }))
  if (change === 'cancel') await user.click(within(await screen.findByRole('dialog', { name: 'CPA import results' })).getByRole('button', { name: 'Cancel', exact: true }))
  if (change === 'unmount') cleanup()
  expect(signal?.aborted).toBe(true)
  await act(async () => { finish({ data: { success: true, data: { created: 1, failed: 0, items: [{ index: 0, source: 'cliproxy-auth-files', success: true, account_id: 999 }] } } }) })
  expect(screen.queryByText('Credential 1: Local account #999')).not.toBeInTheDocument()
  expect(client.getQueryState(native)?.isInvalidated).toBe(false)
})

test.each([
  ['selection', 'verification'],
  ['selection', 'import'],
  ['page', 'import'],
  ['page-size', 'import'],
  ['filter', 'verification'],
])('changing CPA %s during %s disposes the original request and clears obsolete results', async (change, phase) => {
  const user = userEvent.setup()
  let finish: (value: unknown) => void = () => undefined
  let signal: AbortSignal | undefined
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    if (url === '/api/cpa/settings') return { data: { success: true, data: { ...settings } } }
    if (url === '/api/cpa/credentials') return { data: { success: true, data: { items: Array.from({ length: 21 }, (_, index) => ({ ...credential, auth_index: `row-${index}`, name: `CPA row ${index}` })), fetched_at: 100 } } }
    if (url === '/api/verify/methods') return { data: { success: true, data: { scope: options?.params.scope, methods: [{ method: 'password', available: true }], oauth_providers: [], password_encryption_enabled: false } } }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url, input, options) => {
    if (url === '/api/verify' && phase === 'import') return { data: { success: true, data: { proof_token: 'synthetic-import-proof', scope: (input as { scope: string }).scope, method: 'password', expires_at: Math.floor(Date.now() / 1000) + 300 } } }
    signal = options?.signal as AbortSignal
    return new Promise((resolve) => { finish = resolve })
  })
  const client = await mountAccounts()
  const native = ['accounts', 1, 100, '', {}]
  client.setQueryData(native, { items: [], total: 0 })
  const checkbox = within(await screen.findByRole('row', { name: 'CPA row 0', exact: true })).getByRole('checkbox')
  const nextPage = screen.getByRole('button', { name: 'Go to next page' })
  const pageSize = screen.getByRole('combobox')
  const filter = screen.getByPlaceholderText('Filter by name...')
  if (change === 'page-size') {
    await user.click(pageSize)
    await user.click(await screen.findByRole('option', { name: '30', exact: true }))
  }
  await user.click(checkbox)
  await user.click(screen.getByRole('button', { name: 'Import to Local Accounts', exact: true }))
  await confirmCpaImport(user)
  await waitFor(() => expect(signal).toBeDefined())
  // The delayed external request is the only mocked boundary. These are the
  // same controls that own selection even while a dialog is open.
  if (change === 'selection') fireEvent.click(checkbox)
  if (change === 'page') fireEvent.click(nextPage)
  if (change === 'page-size') {
    await user.click(within(screen.getByRole('dialog', { name: 'CPA import results' })).getByRole('button', { name: 'Cancel', exact: true }))
    await user.click(pageSize)
    await user.click(await screen.findByRole('option', { name: '10', exact: true }))
  }
  if (change === 'filter') fireEvent.change(filter, { target: { value: 'CPA row 20' } })
  await waitFor(() => expect(signal?.aborted).toBe(true))
  await act(async () => {
    if (phase === 'verification') finish({ data: { success: true, data: { proof_token: 'late-unused-proof', scope: 'cpa.credentials.import', method: 'password', expires_at: Math.floor(Date.now() / 1000) + 300 } } })
    else finish({ data: { success: true, data: { created: 1, failed: 0, items: [{ index: 0, source: 'cliproxy-auth-files', success: true, account_id: 999 }] } } })
  })
  expect(screen.queryByRole('dialog', { name: 'CPA import results' })).not.toBeInTheDocument()
  expect(client.getQueryState(native)?.isInvalidated).toBe(false)
  expect(post.mock.calls.filter(([url]) => url === '/api/cpa/credentials/import')).toHaveLength(phase === 'import' ? 1 : 0)
  if (change !== 'selection') expect(screen.queryByRole('button', { name: 'Import to Local Accounts', exact: true })).not.toBeInTheDocument()
  if (change === 'selection') expect(checkbox).not.toBeChecked()
})

test('a stale CPA import discards selection and requires an explicit current settings reload before a fresh proof', async () => {
  const user = userEvent.setup()
  let currentSettings = { ...settings }
  vi.mocked(api.get).mockImplementation(async (url, options) => {
    if (url === '/api/cpa/settings') return { data: { success: true, data: currentSettings } }
    if (url === '/api/cpa/credentials') return { data: { success: true, data: { items: [credential], fetched_at: 100 } } }
    if (url === '/api/verify/methods') return { data: { success: true, data: { scope: options?.params.scope, methods: [{ method: 'password', available: true }], oauth_providers: [], password_encryption_enabled: false } } }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url, input) => {
    if (url === '/api/verify') return { data: { success: true, data: { proof_token: 'synthetic-import-proof', scope: (input as { scope: string }).scope, method: 'password', expires_at: Math.floor(Date.now() / 1000) + 300 } } }
    throw new AxiosError('synthetic-private-error', undefined, undefined, undefined, { status: 409, statusText: 'Conflict', config: {} as never, headers: {}, data: { success: false, code: 'CPA_SETTINGS_CHANGED', message: 'synthetic-private-error' } })
  })
  const client = await mountAccounts()
  await selectCpaImport(user)
  await confirmCpaImport(user)
  const dialog = await screen.findByRole('dialog', { name: 'CPA import results' })
  expect(await within(dialog).findByRole('alert')).toHaveTextContent('CPA settings changed. Reload settings before importing.')
  expect(post.mock.calls.filter(([url]) => url === '/api/cpa/credentials/import')).toHaveLength(1)
  await user.click(within(dialog).getByRole('button', { name: 'Close', exact: true }))
  await user.click(screen.getByRole('tab', { name: 'new-api accounts' }))
  await user.click(screen.getByRole('tab', { name: 'CPA', exact: true }))
  expect(await screen.findByRole('button', { name: 'Reload CPA settings', exact: true })).toBeEnabled()
  const beforeRemount = vi.mocked(api.get).mock.calls.filter(([url]) => url === '/api/cpa/settings').length
  cleanup()
  await mountAccounts(client)
  expect(await screen.findByRole('button', { name: 'Reload CPA settings', exact: true })).toBeEnabled()
  expect(vi.mocked(api.get).mock.calls.filter(([url]) => url === '/api/cpa/settings')).toHaveLength(beforeRemount)
  currentSettings = { ...settings, revision: 'synthetic-revision-2' }
  await user.click(screen.getByRole('button', { name: 'Reload CPA settings', exact: true }))
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'CPA import results' })).not.toBeInTheDocument())
  expect(within(await screen.findByRole('row', { name: /Synthetic CPA Claude/ })).getByRole('checkbox')).not.toBeChecked()
  expect(screen.queryByRole('button', { name: 'Import to Local Accounts', exact: true })).not.toBeInTheDocument()
})

test.each(['CPA_AUTH_FAILED', 'CPA_OUTCOME_UNKNOWN'])('an import %s stop survives the Accounts page lifetime and cannot be cleared by reopening', async (code) => {
  const user = userEvent.setup()
  const post = vi.spyOn(api, 'post').mockImplementation(async (url, input) => {
    if (url === '/api/verify') return { data: { success: true, data: { proof_token: 'synthetic-import-proof', scope: (input as { scope: string }).scope, method: 'password', expires_at: Math.floor(Date.now() / 1000) + 300 } } }
    throw cpaError(code)
  })
  const client = await mountAccounts()
  await selectCpaImport(user)
  await confirmCpaImport(user)
  expect(await within(await screen.findByRole('dialog', { name: 'CPA import results' })).findByRole('alert')).toBeVisible()
  cleanup()
  await mountAccounts(client)
  expect(await screen.findByRole('alert')).toHaveTextContent(code === 'CPA_AUTH_FAILED' ? 'CPA rejected the management key' : 'CPA request outcome is unknown.')
  expect(screen.getByRole('button', { name: 'Refresh CPA credentials' })).toBeDisabled()
  await user.click(within(await screen.findByRole('row', { name: /Synthetic CPA Claude/ })).getByRole('checkbox'))
  expect(screen.getByRole('button', { name: 'Import to Local Accounts', exact: true })).toBeDisabled()
  expect(post.mock.calls.filter(([url]) => url === '/api/cpa/credentials/import')).toHaveLength(1)
  expect(vi.mocked(api.get).mock.calls.filter(([url]) => url === '/api/cpa/credentials')).toHaveLength(1)
})

test('selecting credentials and starting import preserves an in-flight row usage read', async () => {
  const user = userEvent.setup()
  let finish: (value: unknown) => void = () => undefined
  let usageSignal: AbortSignal | undefined
  vi.spyOn(api, 'post').mockImplementation(async (_url, _input, options) => {
    usageSignal = options?.signal as AbortSignal
    return new Promise((resolve) => { finish = resolve })
  })
  await mountAccounts()
  const row = await screen.findByRole('row', { name: /Synthetic CPA Claude/ })
  await user.click(within(row).getByRole('button', { name: 'Refresh usage for Synthetic CPA Claude' }))
  await waitFor(() => expect(usageSignal).toBeDefined())
  await selectCpaImport(user)
  expect(usageSignal?.aborted).toBe(false)
  await user.click(within(await screen.findByRole('dialog', { name: 'Security verification' })).getByRole('button', { name: 'Cancel', exact: true }))
  await act(async () => { finish({ data: { success: true, data: { auth_index: credential.auth_index, usage: { fetched_at: 102, five_hour: { utilization: 25 } } } } }) })
  expect(await within(row).findByRole('progressbar', { name: '5h' })).toHaveAttribute('aria-valuenow', '25')
})

test('CPA uses its own source and usage endpoint while preserving a true zero and absent windows', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({ data: { success: true, data: { auth_index: credential.auth_index, usage: { fetched_at: 101, five_hour: { utilization: 0 }, seven_day: { utilization: 73 } } } } })
  await mountAccounts()
  const row = await screen.findByRole('row', { name: /Synthetic CPA Claude/ })
  expect(within(row).getByText('pro')).toBeVisible()
  expect(within(row).getByText('Usage has not been fetched')).toBeVisible()
  expect(within(row).queryByRole('progressbar')).not.toBeInTheDocument()
  await userEvent.setup().click(within(row).getByRole('button', { name: 'Refresh usage for Synthetic CPA Claude' }))
  expect(await within(row).findByRole('progressbar', { name: '5h' })).toHaveAttribute('aria-valuenow', '0')
  expect(within(row).getByText('0%')).toBeVisible()
  expect(within(row).queryByRole('progressbar', { name: '7d Opus' })).not.toBeInTheDocument()
  expect(post.mock.calls.map(([url]) => url)).toEqual(['/api/cpa/credentials/synthetic-claude-index/usage'])
  expect(screen.queryByRole('button', { name: 'Create account' })).not.toBeInTheDocument()
})

test.each(['CPA_AUTH_FAILED', 'CPA_OUTCOME_UNKNOWN'])('CPA %s stops all automatic list and row calls until an explicit probe', async (code) => {
  const post = vi.spyOn(api, 'post').mockRejectedValue(cpaError(code))
  await mountAccounts()
  const row = await screen.findByRole('row', { name: /Synthetic CPA Claude/ })
  await userEvent.setup().click(within(row).getByRole('button', { name: 'Refresh usage for Synthetic CPA Claude' }))
  await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent(code === 'CPA_AUTH_FAILED' ? 'CPA rejected the management key' : 'CPA request outcome is unknown. Test the connection to resume.'))
  expect(within(row).getByRole('button', { name: 'Refresh usage for Synthetic CPA Claude' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Refresh CPA credentials' })).toBeDisabled()
  fireFocus()
  expect(post).toHaveBeenCalledTimes(1)
  expect(vi.mocked(api.get).mock.calls.filter(([url]) => url === '/api/cpa/credentials')).toHaveLength(1)
})

function fireFocus() {
  act(() => { window.dispatchEvent(new Event('focus')); document.dispatchEvent(new Event('visibilitychange')) })
}

test('CPA settings keep blank keys write-only and bind replacement and clear to distinct one-use proofs', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockImplementation(async (url, input) => {
    if (url === '/api/verify') return { data: { success: true, data: { proof_token: 'synthetic-cpa-proof', scope: (input as { scope: string }).scope, method: 'password', expires_at: Math.floor(Date.now() / 1000) + 300 } } }
    return { data: { success: true, data: { items: [], fetched_at: 102 } } }
  })
  const put = vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true, data: { ...settings, revision: 'synthetic-revision-2' } } })
  await mountAccounts()
  await user.click(screen.getByRole('button', { name: 'CPA settings' }))
  let dialog = screen.getByRole('dialog', { name: 'CPA settings' })
  const key = within(dialog).getByLabelText('Management key', { exact: true })
  expect(key).toHaveValue('')
  expect(key).toHaveAttribute('type', 'password')
  expect(key).toHaveAttribute('placeholder', 'Configured')
  await user.clear(within(dialog).getByLabelText('Base URL', { exact: true }))
  await user.type(within(dialog).getByLabelText('Base URL', { exact: true }), 'https://synthetic-cpa.invalid/new')
  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
  let verification = await screen.findByRole('dialog', { name: 'Security verification' })
  await user.type(within(verification).getByLabelText('Password', { selector: 'input' }), 'synthetic-password')
  await user.click(within(verification).getByRole('button', { name: 'Verify' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0][1]).toEqual({ base_url: 'https://synthetic-cpa.invalid/new', revision: settings.revision })
  expect(put.mock.calls[0][2]).toMatchObject({ singleUseAuthorization: true, headers: { 'X-Security-Proof': 'synthetic-cpa-proof' } })
  const proof = vi.mocked(api.post).mock.calls.find(([url]) => url === '/api/verify')?.[1]
  expect(proof).toMatchObject({ scope: 'cpa.settings.update', context: { base_url: 'https://synthetic-cpa.invalid/new', revision: settings.revision, key_action: 'keep' } })
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'CPA settings' })).not.toBeInTheDocument())
  await user.click(screen.getByRole('button', { name: 'CPA settings' }))
  dialog = screen.getByRole('dialog', { name: 'CPA settings' })
  await user.type(within(dialog).getByLabelText('Management key', { exact: true }), 'synthetic-unsaved-key')
  await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await user.click(screen.getByRole('button', { name: 'CPA settings' }))
  dialog = screen.getByRole('dialog', { name: 'CPA settings' })
  expect(within(dialog).getByLabelText('Management key', { exact: true })).toHaveValue('')
  expect(localStorage.length).toBe(0)
  await user.click(within(dialog).getByRole('checkbox', { name: 'Clear saved management key' }))
  await user.click(within(dialog).getByRole('button', { name: 'Save changes' }))
  verification = await screen.findByRole('dialog', { name: 'Security verification' })
  await user.type(within(verification).getByLabelText('Password', { selector: 'input' }), 'synthetic-password')
  await user.click(within(verification).getByRole('button', { name: 'Verify' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
  expect(put.mock.calls[1][1]).toMatchObject({ clear_key: true, revision: 'synthetic-revision-2' })
})

test('switching source or session aborts pending CPA reads and prevents their late usage from reaching the native cache', async () => {
  let finish: (value: unknown) => void = () => undefined
  let signal: AbortSignal | undefined
  vi.spyOn(api, 'post').mockImplementation((_url, _body, options) => { signal = options?.signal as AbortSignal; return new Promise((resolve) => { finish = resolve }) })
  const client = await mountAccounts()
  const row = await screen.findByRole('row', { name: /Synthetic CPA Claude/ })
  await userEvent.setup().click(within(row).getByRole('button', { name: 'Refresh usage for Synthetic CPA Claude' }))
  await userEvent.setup().click(screen.getByRole('tab', { name: 'new-api accounts' }))
  expect(signal?.aborted).toBe(true)
  await act(async () => { finish({ data: { success: true, data: { auth_index: credential.auth_index, usage: { fetched_at: 102, five_hour: { utilization: 99 } } } } }) })
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
  const native = client.getQueriesData({ queryKey: ['accounts'] })
  expect(JSON.stringify(native)).not.toContain('synthetic-claude-index')
  act(() => useAuthStore.getState().auth.setUser({ id: 2, username: 'ordinary', role: 1 }))
  expect(screen.queryByRole('tab', { name: 'CPA' })).not.toBeInTheDocument()
})

test.each(['source', 'session'])('CPA batch usage stops queued requests and rejects late cache writes after a %s switch', async (change) => {
  const pending: { signal: AbortSignal; finish: (value: unknown) => void }[] = []
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/cpa/settings') return { data: { success: true, data: { ...settings } } }
    if (url === '/api/cpa/credentials') return { data: { success: true, data: { items: [1, 2, 3].map((id) => ({ ...credential, auth_index: `synthetic-batch-${id}` })), fetched_at: 100 } } }
    return { data: { success: true, data: { items: [], total: 0 } } }
  })
  const post = vi.spyOn(api, 'post').mockImplementation((_url, _body, options) => new Promise((finish) => {
    pending.push({ signal: options?.signal as AbortSignal, finish })
  }))
  const client = await mountAccounts()
  const user = userEvent.setup()
  await user.click(await screen.findByRole('button', { name: 'Refresh all usage' }))
  await waitFor(() => expect(pending).toHaveLength(2))
  if (change === 'source') {
    await user.click(screen.getByRole('tab', { name: 'new-api accounts' }))
  } else {
    act(() => useAuthStore.getState().auth.setUser({ id: 2, username: 'ordinary', role: 1 }))
  }
  expect(pending.every((request) => request.signal.aborted)).toBe(true)
  await act(async () => {
    pending.forEach((request, index) => {
      request.finish({ data: { success: true, data: { auth_index: `synthetic-batch-${index + 1}`, usage: { fetched_at: 102, five_hour: { utilization: 99 } } } } })
    })
  })
  expect(post).toHaveBeenCalledTimes(2)
  const usageQueries = client.getQueriesData({ queryKey: ['cpa'] }).filter(([key]) => key.includes('usage'))
  expect(usageQueries.every(([, value]) => value === undefined)).toBe(true)
})

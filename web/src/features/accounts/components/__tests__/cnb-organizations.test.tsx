import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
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

import { registerCNBWorkspace } from '../../cnb-api'
import type { CNBOrganization } from '../../cnb-types'
import { AccountsContext, type AccountContext } from '../../hooks/use-accounts'
import { CNBOrganizations } from '../cnb-organizations'

const secret = 'one-time-cnb-registration-secret'
const org: CNBOrganization = {
  id: 42,
  org: 'synthetic-org',
  name: 'Synthetic organization',
  repo: 'synthetic-org/repository',
  endpoint: 'https://synthetic-org-9001.cnb.run',
  upstream_mode: 'inherit',
  status: 'online',
  enabled: true,
  registered_at: 1_900_000_000,
  probed_at: 1_900_000_010,
  registration_token_configured: true,
  registration_token_masked: '••••••••',
  revision: '17',
  quota_state: 'known',
  quota_snapshot: {
    fetched_at: 1_900_000_020,
    quota_buckets: [
      {
        id: 'credits',
        kind: 'credits',
        label: 'CNB credits',
        unit: 'credits',
        state: 'known',
        total: 0,
        used: 0,
        remaining: 0,
        frozen: 0,
      },
      {
        id: 'core-hours',
        kind: 'core_hours',
        label: 'Development core hours',
        unit: 'core_hours',
        state: 'unknown',
        total: 0,
        used: 0,
        remaining: 0,
      },
    ],
  },
}

const authorizeOperation = vi.fn<AccountContext['authorizeOperation']>()
const context: AccountContext = {
  authorize: vi.fn(async () => 'proof'),
  authorizeOperation,
  cancelVerification: vi.fn(),
  verificationActive: false,
}

function renderOrganizations() {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: Infinity },
      mutations: { retry: false },
    },
  })
  const view = render(
    <QueryClientProvider client={client}>
      <AccountsContext.Provider value={context}>
        <CNBOrganizations enabled />
      </AccountsContext.Provider>
    </QueryClientProvider>
  )
  return { ...view, client }
}

function successfulOrganizations(items: CNBOrganization[]) {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items } },
  })
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  authorizeOperation.mockReset()
  authorizeOperation.mockResolvedValue('synthetic-one-use-proof')
})

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  sessionStorage.clear()
  vi.restoreAllMocks()
})

test('CNB organization list announces loading before showing its empty state', async () => {
  let finish!: (value: {
    data: { success: boolean; data: { items: CNBOrganization[] } }
  }) => void
  vi.spyOn(api, 'get').mockImplementation(
    () =>
      new Promise((resolve) => {
        finish = resolve
      })
  )
  renderOrganizations()
  expect(screen.getByText('Loading CNB organizations...')).toBeVisible()
  finish({ data: { success: true, data: { items: [] } } })
  expect(await screen.findByText('No CNB organizations found')).toBeVisible()
})

test('CNB organization list reports request failures with an accessible retry action', async () => {
  const get = vi.spyOn(api, 'get').mockRejectedValue(new Error('offline'))
  renderOrganizations()
  expect(
    await screen.findByText('Failed to load CNB organizations')
  ).toBeVisible()
  const retry = screen.getByRole('button', { name: 'Retry' })
  expect(retry).toBeEnabled()
  get.mockResolvedValue({ data: { success: true, data: { items: [] } } })
  await userEvent.setup().click(retry)
  expect(await screen.findByText('No CNB organizations found')).toBeVisible()
})

test('CNB quota renders a known zero separately from an unknown bucket', async () => {
  successfulOrganizations([org])
  renderOrganizations()
  const card = await screen.findByRole('article', {
    name: 'synthetic-org CNB organization',
  })
  expect(within(card).getByText('0 credits')).toBeVisible()
  const unknownBucket = within(card).getByRole('group', {
    name: 'Development core hours',
  })
  expect(within(unknownBucket).getByText('Quota is unknown')).toBeVisible()
  expect(
    within(unknownBucket).queryByText('0 core hours')
  ).not.toBeInTheDocument()
  expect(
    within(card).getByRole('progressbar', { name: 'CNB credits' })
  ).toHaveAttribute('aria-valuenow', '0')
})

test('CNB organization actions have accessible names and registration secrets stay masked until acknowledged rotation', async () => {
  successfulOrganizations([org])
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/account/cnb/orgs/42/rotate') {
      return {
        data: {
          success: true,
          data: { registration_token: secret, revision: '18' },
        },
      }
    }
    return { data: { success: true, data: org } }
  })
  const user = userEvent.setup()
  renderOrganizations()
  const card = await screen.findByRole('article', {
    name: 'synthetic-org CNB organization',
  })
  expect(within(card).getByRole('status')).toHaveTextContent('Online')
  expect(
    within(card).getByRole('button', { name: 'Copy callback URL' })
  ).toBeEnabled()
  expect(
    within(card).getByRole('button', { name: 'Copy environment snippet' })
  ).toBeEnabled()
  expect(
    within(card).getByRole('button', { name: 'Probe workspace' })
  ).toBeEnabled()
  expect(
    within(card).getByRole('button', { name: 'Refresh quota' })
  ).toBeEnabled()
  expect(
    within(card).getByRole('button', { name: 'Disable organization' })
  ).toBeEnabled()
  expect(within(card).getByTestId('registration-token-mask')).toHaveTextContent(
    '••••••••'
  )
  expect(card).not.toHaveTextContent(secret)

  await user.click(
    within(card).getByRole('button', { name: 'Rotate registration token' })
  )
  const confirmation = screen.getByRole('alertdialog', {
    name: 'Rotate registration token',
  })
  await user.click(
    within(confirmation).getByRole('button', { name: 'Rotate token' })
  )
  const acknowledgement = await screen.findByRole('dialog', {
    name: 'Registration token rotated',
  })
  expect(within(acknowledgement).getByText(secret)).toBeVisible()
  expect(
    within(acknowledgement).getByRole('button', {
      name: 'Copy registration token',
    })
  ).toBeEnabled()
  expect(post).toHaveBeenCalledWith(
    '/api/account/cnb/orgs/42/rotate',
    { expected_revision: '17' },
    expect.objectContaining({
      singleUseAuthorization: true,
      headers: { 'X-Security-Proof': 'synthetic-one-use-proof' },
    })
  )
  await user.click(
    within(acknowledgement).getByRole('button', { name: 'Close' })
  )
  await waitFor(() =>
    expect(screen.queryByText(secret)).not.toBeInTheDocument()
  )
})

test('canonical CNB callback keeps its raw acknowledgement and X-Reg-Token request header', async () => {
  const acknowledgement = {
    ok: true as const,
    account_id: 42,
    org: 'synthetic-org',
    endpoint: 'https://synthetic-org-9001.cnb.run',
    registered_at: 1_900_000_100,
    revision: '18',
  }
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: acknowledgement })
  await expect(
    registerCNBWorkspace(secret, acknowledgement.endpoint)
  ).resolves.toEqual(acknowledgement)
  expect(post).toHaveBeenCalledWith(
    '/api/account/cnb/register',
    { uri: acknowledgement.endpoint },
    expect.objectContaining({
      headers: { 'X-Reg-Token': secret },
      singleUseAuthorization: true,
      skipBusinessError: true,
      skipErrorHandler: true,
    })
  )
})

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { registerCNBWorkspace } from '../../cnb-api'
import { cnbStatusPresentation } from '../../cnb-presentation'
import type { CNBOrganization } from '../../cnb-types'
import { AccountsContext, type AccountContext } from '../../hooks/use-accounts'
import { CNBOrganizationDetails } from '../cnb-organization-details'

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

function renderDetails(organization: CNBOrganization = org) {
  const client = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: Infinity },
      mutations: { retry: false },
    },
  })
  const view = render(
    <QueryClientProvider client={client}>
      <AccountsContext.Provider value={context}>
        <section aria-label='CNB organization'>
          <CNBOrganizationDetails
            organization={organization}
            callbackURL='http://localhost/api/account/cnb/register'
            onEdit={vi.fn()}
            onDelete={vi.fn()}
          />
        </section>
      </AccountsContext.Provider>
    </QueryClientProvider>
  )
  return { ...view, client }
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

test('CNB status presentation maps online, cooldown, offline, unknown and conflict consistently', () => {
  expect(cnbStatusPresentation('online', true)).toEqual({
    label: 'Online',
    variant: 'success',
  })
  expect(cnbStatusPresentation('cooldown', true)).toEqual({
    label: 'Cooldown',
    variant: 'warning',
  })
  expect(cnbStatusPresentation('online', false)).toEqual({
    label: 'Offline',
    variant: 'danger',
  })
  expect(cnbStatusPresentation('unknown', true)).toEqual({
    label: 'Unknown',
    variant: 'neutral',
  })
  expect(cnbStatusPresentation('online', true, true)).toEqual({
    label: 'Conflict',
    variant: 'warning',
  })
})

test('CNB quota renders a known zero separately from an unknown bucket', () => {
  renderDetails()
  const scope = screen.getByRole('region', { name: 'CNB organization' })
  expect(scope).toHaveTextContent('0 credits')
  const unknownBucket = screen.getByRole('group', {
    name: 'Development core hours',
  })
  expect(unknownBucket).toHaveTextContent('Quota is unknown')
  expect(unknownBucket).not.toHaveTextContent('0 core hours')
  expect(
    screen.getByRole('progressbar', { name: 'CNB credits' })
  ).toHaveAttribute('aria-valuenow', '0')
})

test('CNB organization actions have accessible names and registration secrets stay masked until acknowledged rotation', async () => {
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
  renderDetails()
  expect(
    screen.getByRole('button', { name: 'Copy callback URL' })
  ).toBeEnabled()
  expect(
    screen.getByRole('button', { name: 'Copy environment snippet' })
  ).toBeEnabled()
  expect(screen.getByRole('button', { name: 'Probe workspace' })).toBeEnabled()
  expect(screen.getByRole('button', { name: 'Refresh quota' })).toBeEnabled()
  expect(
    screen.getByRole('button', { name: 'Disable organization' })
  ).toBeEnabled()
  expect(
    screen.getByRole('button', { name: 'Rotate registration token' })
  ).toBeEnabled()
  expect(screen.getByTestId('registration-token-mask')).toHaveTextContent(
    '••••••••'
  )
  expect(document.body).not.toHaveTextContent(secret)
  expect(document.body).not.toHaveTextContent('synthetic-workspace-api-key')

  await user.click(
    screen.getByRole('button', { name: 'Rotate registration token' })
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
  expect(acknowledgement).toHaveTextContent(secret)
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
  expect(document.body).not.toHaveTextContent(secret)
})

test('conflicting CNB organizations expose the conflict marker and disable mutating actions', () => {
  renderDetails({ ...org, conflict: true, account_ids: [42, 43] })
  expect(screen.getByRole('alert')).toHaveTextContent(
    'Cannot rotate this token for a conflicting organization.'
  )
  expect(
    screen.getByText('Accounts in this organization: 42, 43')
  ).toBeVisible()
  expect(screen.getByRole('button', { name: 'Probe workspace' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Refresh quota' })).toBeDisabled()
  expect(
    screen.getByRole('button', { name: 'Rotate registration token' })
  ).toBeDisabled()
})

test('CNB quota state error and unfetched render their own messages', () => {
  const { unmount } = renderDetails({ ...org, quota_state: 'error' })
  expect(screen.getByRole('alert')).toHaveTextContent('Failed to fetch quota')
  unmount()
  renderDetails({ ...org, quota_state: 'unfetched', quota_snapshot: null })
  expect(screen.getByText('Quota has not been fetched')).toBeVisible()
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

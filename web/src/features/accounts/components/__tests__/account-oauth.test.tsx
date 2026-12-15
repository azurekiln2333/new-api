import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { AuthOperationError } from '@/lib/secure-verification'
import { useAuthStore } from '@/stores/auth-store'

import { AccountsContext, type AccountContext } from '../../hooks/use-accounts'
import { AccountOAuthStep } from '../account-oauth-step'
import { AccountsMutateDrawer } from '../accounts-mutate-drawer'
import { AccountsProvider } from '../accounts-provider'

const authorizeOperation = vi.fn<AccountContext['authorizeOperation']>()
const clients: QueryClient[] = []
const awaiting = {
  flow_id: 'synthetic-flow',
  provider: 'anthropic',
  method: 'pkce',
  status: 'awaiting_authorization',
  expires_at: Math.floor(Date.now() / 1000) + 600,
  poll_after_ms: 30_000,
  authorization_url:
    'https://claude.com/cai/oauth/authorize?state=synthetic-state&code_challenge=synthetic-challenge',
  completion_kind: 'callback_url',
}

function renderStep(onCreated = vi.fn()) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  const context: AccountContext = {
    authorize: vi.fn(),
    authorizeOperation,
    cancelVerification: vi.fn(),
    verificationActive: false,
    cpaGate: null,
    getCpaGate: () => null,
    setCpaGate: vi.fn(),
  }
  return {
    client,
    ...render(
      <QueryClientProvider client={client}>
        <AccountsContext value={context}>
          <AccountOAuthStep
            provider='anthropic'
            method='pkce'
            name='Synthetic account'
            notes='note'
            onCreated={onCreated}
          />
        </AccountsContext>
      </QueryClientProvider>
    ),
  }
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  authorizeOperation.mockRejectedValue(
    new Error('OAuth creation must not request a security proof')
  )
})

afterEach(() => {
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
  vi.clearAllMocks()
  localStorage.clear()
  sessionStorage.clear()
})

test('online authorization starts without security verification and completes with the original signal without storing callback data', async () => {
  const onCreated = vi.fn()
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/account/oauth/complete'
          ? {
              ...awaiting,
              status: 'succeeded',
              poll_after_ms: 0,
              account_id: 41,
              platform: 'anthropic',
              type: 'oauth',
              name: 'Synthetic account',
            }
          : awaiting,
    },
  }))
  renderStep(onCreated)
  const user = userEvent.setup()
  await user.click(
    screen.getByRole('button', { name: 'Start account authorization' })
  )
  const link = await screen.findByRole('link', {
    name: 'Open provider authorization',
  })
  expect(link).toHaveAttribute('href', awaiting.authorization_url)
  expect(link).toHaveAttribute('rel', 'noopener noreferrer')
  expect(authorizeOperation).not.toHaveBeenCalled()
  expect(
    screen.queryByRole('dialog', { name: 'Security verification', exact: true })
  ).not.toBeInTheDocument()
  const firstOptions = post.mock.calls[0][2]
  expect(post.mock.calls[0][1]).toEqual({
    provider: 'anthropic',
    method: 'pkce',
    name: 'Synthetic account',
    notes: 'note',
  })
  expect(firstOptions).toMatchObject({
    singleUseAuthorization: true,
  })
  expect(firstOptions?.headers).toBeUndefined()
  fireEvent.change(screen.getByLabelText('Authorization callback URL'), {
    target: {
      value:
        'https://platform.claude.com/oauth/code/callback?code=synthetic-code&state=synthetic-state',
    },
  })
  await user.click(
    screen.getByRole('button', { name: 'Complete account authorization' })
  )
  await waitFor(() => expect(onCreated).toHaveBeenCalledOnce())
  expect(post.mock.calls[1][1]).toEqual({
    flow_id: 'synthetic-flow',
    callback_url:
      'https://platform.claude.com/oauth/code/callback?code=synthetic-code&state=synthetic-state',
  })
  expect(post.mock.calls[1][2]).toMatchObject({
    signal: firstOptions?.signal,
    singleUseAuthorization: true,
  })
  expect(
    screen.queryByLabelText('Authorization callback URL')
  ).not.toBeInTheDocument()
  expect(JSON.stringify({ ...localStorage, ...sessionStorage })).not.toContain(
    'synthetic-'
  )
})

test('a provider URL outside the frozen authorization endpoint is never rendered', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        ...awaiting,
        authorization_url: 'https://claude.com.attacker.invalid/authorize',
      },
    },
  })
  renderStep()
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Start account authorization' }))
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Account authorization failed. Start a new authorization.'
  )
  expect(screen.queryByRole('link')).not.toBeInTheDocument()
})

test('closing the step aborts a late start and cannot invalidate account queries or publish success', async () => {
  let finish: (value: {
    data: { success: boolean; data: unknown }
  }) => void = () => undefined
  const post = vi.spyOn(api, 'post').mockImplementation(
    () =>
      new Promise((resolve) => {
        finish = resolve
      })
  )
  const onCreated = vi.fn()
  const view = renderStep(onCreated)
  const invalidate = vi.spyOn(view.client, 'invalidateQueries')
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Start account authorization' }))
  await waitFor(() => expect(post).toHaveBeenCalledOnce())
  const signal = post.mock.calls[0][2]?.signal as AbortSignal
  view.unmount()
  expect(signal.aborted).toBe(true)
  await act(async () => {
    finish({
      data: {
        success: true,
        data: {
          ...awaiting,
          status: 'succeeded',
          poll_after_ms: 0,
          account_id: 41,
          platform: 'anthropic',
          type: 'oauth',
          name: 'Synthetic',
        },
      },
    })
  })
  expect(invalidate).not.toHaveBeenCalled()
  expect(onCreated).not.toHaveBeenCalled()
})

test('changing the initiating browser session clears the flow and callback and aborts the owner', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: awaiting } })
  renderStep()
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Start account authorization' }))
  await screen.findByRole('link', { name: 'Open provider authorization' })
  fireEvent.change(screen.getByLabelText('Authorization callback URL'), {
    target: { value: 'synthetic-private-callback' },
  })
  act(() =>
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'another-root', role: 100 })
  )
  expect((post.mock.calls[0][2]?.signal as AbortSignal).aborted).toBe(true)
  await waitFor(() =>
    expect(screen.queryByRole('link')).not.toBeInTheDocument()
  )
  expect(
    screen.queryByDisplayValue('synthetic-private-callback')
  ).not.toBeInTheDocument()
})

test('choosing online OAuth preserves the three steps and does not ask for manual credentials', async () => {
  const client = new QueryClient()
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <AccountsProvider>
        <AccountsMutateDrawer onClose={vi.fn()} />
      </AccountsProvider>
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Next step' }))
  await user.click(screen.getByRole('combobox', { name: 'Connection method' }))
  await user.click(
    await screen.findByRole('option', {
      name: 'Online OAuth authorization',
      exact: true,
    })
  )
  expect(screen.queryByLabelText('Access token')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Next step' }))
  expect(screen.getByLabelText('Name', { exact: true })).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Start account authorization' })
  ).toBeEnabled()
  expect(
    screen.queryByRole('button', { name: 'Save changes' })
  ).not.toBeInTheDocument()
})

test('a failed completion clears the callback and never replays its single-use code', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({ data: { success: true, data: awaiting } })
    .mockRejectedValueOnce(new Error('synthetic-private-provider-error'))
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          ...awaiting,
          status: 'failed',
          poll_after_ms: 0,
          failure_code: 'ACCOUNT_OAUTH_PROVIDER_FAILED',
        },
      },
    })
  renderStep()
  const user = userEvent.setup()
  await user.click(
    screen.getByRole('button', { name: 'Start account authorization' })
  )
  await screen.findByRole('link', { name: 'Open provider authorization' })
  fireEvent.change(screen.getByLabelText('Authorization callback URL'), {
    target: { value: 'synthetic-private-callback' },
  })
  await user.click(
    screen.getByRole('button', { name: 'Complete account authorization' })
  )
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Account authorization failed. Start a new authorization.'
  )
  expect(
    screen.queryByText('synthetic-private-provider-error')
  ).not.toBeInTheDocument()
  expect(
    screen.queryByDisplayValue('synthetic-private-callback')
  ).not.toBeInTheDocument()
  expect(post).toHaveBeenCalledTimes(3)
  expect(post.mock.calls[2][0]).toBe('/api/account/oauth/poll')
})

test('a pre-claim invalid callback preserves the flow for correction without security verification', async () => {
  const invalid = new AuthOperationError(
    'Invalid parameters',
    'ACCOUNT_OAUTH_INVALID',
    { cause: { isAxiosError: true, response: { status: 400 } } }
  )
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({ data: { success: true, data: awaiting } })
    .mockRejectedValueOnce(invalid)
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          ...awaiting,
          status: 'succeeded',
          poll_after_ms: 0,
          account_id: 41,
          platform: 'anthropic',
          type: 'oauth',
          name: '😀'.repeat(60),
        },
      },
    })
  const onCreated = vi.fn()
  renderStep(onCreated)
  const user = userEvent.setup()
  await user.click(
    screen.getByRole('button', { name: 'Start account authorization' })
  )
  await screen.findByRole('link', { name: 'Open provider authorization' })
  fireEvent.change(screen.getByLabelText('Authorization callback URL'), {
    target: { value: 'wrong-callback' },
  })
  await user.click(
    screen.getByRole('button', { name: 'Complete account authorization' })
  )
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Invalid parameters'
  )
  expect(screen.getByLabelText('Authorization callback URL')).toHaveValue('')
  fireEvent.change(screen.getByLabelText('Authorization callback URL'), {
    target: { value: 'corrected-callback' },
  })
  await user.click(
    screen.getByRole('button', { name: 'Complete account authorization' })
  )
  await waitFor(() => expect(onCreated).toHaveBeenCalledOnce())
  expect(authorizeOperation).not.toHaveBeenCalled()
  expect(post.mock.calls.map(([url]) => url)).toEqual([
    '/api/account/oauth/start',
    '/api/account/oauth/complete',
    '/api/account/oauth/complete',
  ])
  expect(post.mock.calls[2][1]).toEqual({
    flow_id: 'synthetic-flow',
    callback_url: 'corrected-callback',
  })
})

test('an uncertain completion only polls the same flow and exposes status retry without a code replay', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({ data: { success: true, data: awaiting } })
    .mockRejectedValueOnce(new Error('network outcome unknown'))
    .mockRejectedValueOnce(new Error('status unavailable'))
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          ...awaiting,
          status: 'succeeded',
          poll_after_ms: 0,
          account_id: 41,
          platform: 'anthropic',
          type: 'oauth',
          name: 'Recovered',
        },
      },
    })
  const onCreated = vi.fn()
  renderStep(onCreated)
  const user = userEvent.setup()
  await user.click(
    screen.getByRole('button', { name: 'Start account authorization' })
  )
  await screen.findByRole('link', { name: 'Open provider authorization' })
  fireEvent.change(screen.getByLabelText('Authorization callback URL'), {
    target: { value: 'synthetic-private-callback' },
  })
  await user.click(
    screen.getByRole('button', { name: 'Complete account authorization' })
  )
  const retry = await screen.findByRole('button', {
    name: 'Check authorization status',
  })
  expect(
    screen.queryByLabelText('Authorization callback URL')
  ).not.toBeInTheDocument()
  await user.click(retry)
  await waitFor(() => expect(onCreated).toHaveBeenCalledOnce())
  expect(post.mock.calls.map(([url]) => url)).toEqual([
    '/api/account/oauth/start',
    '/api/account/oauth/complete',
    '/api/account/oauth/poll',
    '/api/account/oauth/poll',
  ])
  expect(post.mock.calls[3][1]).toEqual({ flow_id: 'synthetic-flow' })
  expect(authorizeOperation).not.toHaveBeenCalled()
})

test('a Claude displayed code carries its returned state without copying expected state from the authorization URL', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({ data: { success: true, data: awaiting } })
    .mockResolvedValueOnce({
      data: { success: true, data: { ...awaiting, status: 'processing' } },
    })
  renderStep()
  const user = userEvent.setup()
  await user.click(
    screen.getByRole('button', { name: 'Start account authorization' })
  )
  await screen.findByRole('link', { name: 'Open provider authorization' })
  fireEvent.change(screen.getByLabelText('Authorization callback URL'), {
    target: { value: 'displayed-code#returned-state' },
  })
  await user.click(
    screen.getByRole('button', { name: 'Complete account authorization' })
  )
  await screen.findByRole('status')
  expect(post.mock.calls[1][1]).toEqual({
    flow_id: 'synthetic-flow',
    code: 'displayed-code',
    state: 'returned-state',
  })
  expect(
    screen.queryByLabelText('Authorization callback URL')
  ).not.toBeInTheDocument()
})

test('an expired flow response clears private input and presents the expiry state', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({ data: { success: true, data: awaiting } })
    .mockRejectedValueOnce(
      new AuthOperationError(
        'Verification flow expired',
        'ACCOUNT_OAUTH_EXPIRED'
      )
    )
  renderStep()
  const user = userEvent.setup()
  await user.click(
    screen.getByRole('button', { name: 'Start account authorization' })
  )
  await screen.findByRole('link', { name: 'Open provider authorization' })
  fireEvent.change(screen.getByLabelText('Authorization callback URL'), {
    target: { value: 'synthetic-callback' },
  })
  await user.click(
    screen.getByRole('button', { name: 'Complete account authorization' })
  )
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Account authorization expired. Start a new authorization.'
  )
  expect(post).toHaveBeenCalledTimes(2)
})

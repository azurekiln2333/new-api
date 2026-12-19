/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { SignUpForm } from '../components/sign-up-form'

vi.mock('@tanstack/react-router', async (original) => ({
  ...(await original<typeof import('@tanstack/react-router')>()),
  useNavigate: () => vi.fn(),
}))

// The live hint is a separate read-only endpoint. These tests own the sign-up
// contract, so the probe answers deterministically instead of reaching the
// network through the shared mock.
const validateInvitationCode = vi.hoisted(() => vi.fn())
vi.mock('@/features/auth/api', async (original) => ({
  ...(await original<typeof import('@/features/auth/api')>()),
  validateInvitationCode,
}))

const clients: QueryClient[] = []
afterEach(() => {
  cleanup()
  clients.forEach((client) => client.clear())
  clients.length = 0
  vi.restoreAllMocks()
  validateInvitationCode.mockReset()
  window.sessionStorage.clear()
  window.history.replaceState({}, '', '/')
})

function renderRegistration(open: boolean, invite: boolean) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  client.setQueryData(STATUS_QUERY_KEY, {
    register_enabled: open,
    invite_register_enabled: invite,
    password_register_enabled: true,
    github_oauth: true,
    github_client_id: 'client-id',
  })
  render(
    <QueryClientProvider client={client}>
      <SignUpForm />
    </QueryClientProvider>
  )
}

it.each([
  [false, false],
  [false, true],
  [true, false],
  [true, true],
])(
  'renders registration fields for open=%s and invitation=%s',
  async (open, invite) => {
    if (invite) validateInvitationCode.mockResolvedValue(true)
    renderRegistration(open, invite)
    expect(screen.queryByLabelText('Username') !== null).toBe(open)
    expect(screen.queryByLabelText('Invitation code') !== null).toBe(invite)
    expect(
      screen.queryByRole('button', { name: 'Create account' }) !== null
    ).toBe(open)
    if (!open && !invite) {
      expect(screen.getByRole('status')).toHaveTextContent(
        'New user registration has been disabled'
      )
      expect(
        screen.queryByRole('button', { name: /Continue with GitHub/ })
      ).not.toBeInTheDocument()
      return
    }
    const oauth = screen.getByRole('button', { name: /Continue with GitHub/ })
    if (invite) {
      expect(oauth).toBeDisabled()
      await userEvent
        .setup()
        .type(screen.getByLabelText('Invitation code'), 'single-use-code')
    }
    await waitFor(() => expect(oauth).toBeEnabled())
  }
)

it('sends the invitation to the server OAuth flow and never stores it in browser storage', async () => {
  validateInvitationCode.mockResolvedValue(true)
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/oauth/state') {
      return {
        data: {
          success: true,
          data: {
            flow_token: 'opaque-flow',
            authorization_url:
              'https://github.com/login/oauth/authorize?state=opaque-flow',
          },
        },
      }
    }
    if (url === '/api/user/auth/logout') return { data: { success: true } }
    throw new Error(`Unexpected request: ${url}`)
  })
  vi.spyOn(window, 'open').mockReturnValue(null)
  const setItem = vi.spyOn(Storage.prototype, 'setItem')
  renderRegistration(false, true)
  const user = userEvent.setup()
  await user.type(
    screen.getByLabelText('Invitation code'),
    'private-invitation'
  )
  await user.click(screen.getByRole('button', { name: /Continue with GitHub/ }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/oauth/state',
      expect.objectContaining({
        intent: 'login',
        invitation_code: 'private-invitation',
      }),
      expect.anything()
    )
  )
  expect(
    setItem.mock.calls.every(
      ([, value]) => !value.includes('private-invitation')
    )
  ).toBe(true)
})

it('submits password registration with the invitation and preserves the form after rejection', async () => {
  validateInvitationCode.mockResolvedValue(true)
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: false,
      message: 'Invitation code is invalid or unavailable',
    },
  })
  renderRegistration(true, true)
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('Username'), 'invited-user')
  await user.type(
    screen.getByLabelText('Password', { exact: true }),
    'safe-password-42'
  )
  await user.type(screen.getByLabelText('Confirm password'), 'safe-password-42')
  await user.type(
    screen.getByLabelText('Invitation code'),
    'private-invitation'
  )
  await user.click(screen.getByRole('button', { name: 'Create account' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      expect.stringContaining('/api/user/register'),
      expect.objectContaining({
        username: 'invited-user',
        invitation_code: 'private-invitation',
      }),
      expect.anything()
    )
  )
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Create account' })).toBeEnabled()
  )
  expect(screen.getByLabelText('Invitation code')).toHaveValue(
    'private-invitation'
  )
})

function renderInvitedRegistration(search: string) {
  window.history.replaceState({}, '', `/sign-up${search}`)
  validateInvitationCode.mockResolvedValue(true)
  renderRegistration(true, true)
  return userEvent.setup()
}

async function fillPasswordRegistration(
  user: ReturnType<typeof userEvent.setup>
) {
  await user.type(screen.getByLabelText('Username'), 'invited-user')
  await user.type(
    screen.getByLabelText('Password', { exact: true }),
    'safe-password-42'
  )
  await user.type(screen.getByLabelText('Confirm password'), 'safe-password-42')
}

it('prefills and locks the invitation code from a registration link', async () => {
  renderInvitedRegistration('?invite=link-invitation')
  const input = screen.getByLabelText('Invitation code')
  expect(input).toHaveValue('link-invitation')
  expect(input).toHaveAttribute('readonly')
  expect(input).toHaveAttribute('aria-readonly', 'true')
  expect(screen.getByText('Code locked')).toBeVisible()

  // A locked value cannot be typed into or cleared by the invitee.
  await userEvent.type(input, 'tampered')
  await userEvent.keyboard('{Control>}a{/Control}{Delete}')
  expect(input).toHaveValue('link-invitation')

  // The link's code is checked immediately, and the form says where it came from.
  await waitFor(() =>
    expect(validateInvitationCode).toHaveBeenCalledWith(
      'link-invitation',
      expect.any(AbortSignal)
    )
  )
  expect(await screen.findByText('Invitation code is valid')).toBeVisible()
})

it('submits the locked link invitation through password registration and OAuth', async () => {
  const user = renderInvitedRegistration('?invite=link-invitation')
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/oauth/state') {
      return {
        data: {
          success: true,
          data: {
            flow_token: 'opaque-flow',
            authorization_url:
              'https://github.com/login/oauth/authorize?state=opaque-flow',
          },
        },
      }
    }
    if (url === '/api/user/auth/logout') return { data: { success: true } }
    if (url.endsWith('/api/user/register')) {
      return { data: { success: false, message: 'Rejected for the assertion' } }
    }
    throw new Error(`Unexpected request: ${url}`)
  })
  vi.spyOn(window, 'open').mockReturnValue(null)
  await waitFor(() =>
    expect(screen.getByText('Invitation code is valid')).toBeVisible()
  )

  await fillPasswordRegistration(user)
  await user.click(screen.getByRole('button', { name: 'Create account' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      expect.stringContaining('/api/user/register'),
      expect.objectContaining({ invitation_code: 'link-invitation' }),
      expect.anything()
    )
  )

  await user.click(screen.getByRole('button', { name: /Continue with GitHub/ }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/oauth/state',
      expect.objectContaining({
        intent: 'login',
        invitation_code: 'link-invitation',
      }),
      expect.anything()
    )
  )
})

it('blocks submission and OAuth while the linked invitation is reported invalid', async () => {
  window.history.replaceState({}, '', '/sign-up?invite=dead-invitation')
  validateInvitationCode.mockResolvedValue(false)
  renderRegistration(true, true)
  expect(
    await screen.findByText('Invitation code is invalid or unavailable')
  ).toBeVisible()
  expect(screen.getByLabelText('Invitation code')).toHaveAttribute(
    'aria-invalid',
    'true'
  )
  expect(screen.getByRole('button', { name: 'Create account' })).toBeDisabled()
  expect(
    screen.getByRole('button', { name: /Continue with GitHub/ })
  ).toBeDisabled()
})

it('never locks or prefills the field when the link carries no usable code', async () => {
  for (const search of ['', '?invite=%20%20', '?aff=public-referral']) {
    renderInvitedRegistration(search)
    const input = screen.getByLabelText('Invitation code')
    expect(input).toHaveValue('')
    expect(input).not.toHaveAttribute('readonly')
    expect(
      screen.queryByText(
        'This invitation code comes from your registration link'
      )
    ).toBeNull()
    expect(validateInvitationCode).not.toHaveBeenCalled()
    cleanup()
  }
})

it('keeps the partner referral parameter while the invitation link is used', async () => {
  window.history.replaceState(
    {},
    '',
    '/sign-up?aff=public-referral&invite=link-invitation'
  )
  validateInvitationCode.mockResolvedValue(true)
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message: 'Rejected for the assertion' },
  })
  renderRegistration(true, true)
  const user = userEvent.setup()
  expect(screen.getByLabelText('Invitation code')).toHaveValue(
    'link-invitation'
  )
  expect(window.localStorage.getItem('aff')).toBe('public-referral')
  await fillPasswordRegistration(user)
  await user.click(screen.getByRole('button', { name: 'Create account' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      expect.stringContaining('/api/user/register'),
      expect.objectContaining({
        aff_code: 'public-referral',
        invitation_code: 'link-invitation',
      }),
      expect.anything()
    )
  )
})

it('checks a manually typed invitation on blur and after a pause', async () => {
  validateInvitationCode.mockResolvedValue(true)
  renderRegistration(true, true)
  const user = userEvent.setup()
  const input = screen.getByLabelText('Invitation code')
  expect(input).not.toHaveAttribute('readonly')

  await user.type(input, 'typed-invitation')
  await user.tab()
  expect(await screen.findByText('Invitation code is valid')).toBeVisible()
  expect(validateInvitationCode).toHaveBeenCalledWith(
    'typed-invitation',
    expect.any(AbortSignal)
  )
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Create account' })).toBeEnabled()
  )
})

it('reports an invalid typed invitation and disables submission', async () => {
  validateInvitationCode.mockResolvedValue(false)
  renderRegistration(true, true)
  const user = userEvent.setup()
  await user.type(
    screen.getByLabelText('Invitation code'),
    'revoked-invitation'
  )
  await user.tab()
  expect(
    await screen.findByText('Invitation code is invalid or unavailable')
  ).toBeVisible()
  expect(screen.getByRole('button', { name: 'Create account' })).toBeDisabled()
})

it('never reports a code as valid when the probe request fails', async () => {
  validateInvitationCode.mockRejectedValue(new Error('Too many requests'))
  renderRegistration(true, true)
  const user = userEvent.setup()
  await user.type(
    screen.getByLabelText('Invitation code'),
    'unknown-invitation'
  )
  await user.tab()
  expect(
    await screen.findByText('Unable to check the invitation code right now')
  ).toBeVisible()
  expect(screen.queryByText('Invitation code is valid')).toBeNull()
  // A failed probe must not block a submission the server can still judge.
  expect(screen.getByRole('button', { name: 'Create account' })).toBeEnabled()
})

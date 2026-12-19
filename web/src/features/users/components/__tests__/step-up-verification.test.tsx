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
import type { Row } from '@tanstack/react-table'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useEffect } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { AUTH_REQUEST_TIMEOUT_MS } from '@/lib/auth-session'
import { useAuthStore } from '@/stores/auth-store'

import type { User } from '../../types'
import { DataTableRowActions } from '../data-table-row-actions'
import { UsersDeleteDialog } from '../users-delete-dialog'
import { UsersMutateDrawer } from '../users-mutate-drawer'
import { UsersProvider, useUsers } from '../users-provider'

const target: User = {
  id: 2,
  username: 'managed-user',
  display_name: 'Managed user',
  role: 1,
  status: 1,
  quota: 0,
  used_quota: 0,
  request_count: 0,
  group: 'default',
}

function mockVerification(scope: string, proofToken: string) {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope,
            methods: [{ method: '2fa', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    if (url === '/api/user/roles') {
      // The drawer lists assignable tiers from the server role catalog.
      return {
        data: {
          success: true,
          data: {
            roles: [
              {
                role: 1,
                level: 'user',
                key: 'common_user',
                name: 'Common User',
                rank: 10,
                builtin: true,
                assignable: true,
              },
              {
                role: 90,
                level: 'admin',
                key: 'senior_admin',
                name: 'Senior Admin',
                rank: 30,
                builtin: true,
                assignable: true,
              },
            ],
            resources: [],
            grants: {},
            sensitive_actions: [],
          },
        },
      }
    }
    return { data: { success: true, data: [] } }
  })
  return {
    data: {
      success: true,
      data: {
        proof_token: proofToken,
        method: '2fa',
        scope,
        expires_at: Math.floor(Date.now() / 1000) + 60,
      },
    },
  }
}

function OpenDeleteDialog() {
  const users = useUsers()
  useEffect(() => {
    users.setCurrentRow(target)
    users.setOpen('delete')
    // The harness only seeds provider state once on mount.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  return null
}

function renderInProvider(children: React.ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <UsersProvider>{children}</UsersProvider>
    </QueryClientProvider>
  )
}

async function completeTwoFactorVerification() {
  await userEvent.type(
    await screen.findByLabelText('Authenticator code or backup code'),
    '123456'
  )
  await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
}

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

// Row actions and drawers gate on the signed-in operator's role and capability
// matrix; these flows are driven by a Root administrator.
beforeEach(() => {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'root-operator',
    role: 100,
  })
})

it('deleting a user sends the request only with a single-use proof for that user', async () => {
  const proof = mockVerification('admin.user.delete', 'delete-proof')
  const post = vi.spyOn(api, 'post').mockResolvedValue(proof)
  const del = vi
    .spyOn(api, 'delete')
    .mockResolvedValue({ data: { success: true } })
  renderInProvider(
    <>
      <OpenDeleteDialog />
      <UsersDeleteDialog />
    </>
  )
  await userEvent.click(await screen.findByRole('button', { name: 'Delete' }))
  await screen.findByLabelText('Authenticator code or backup code')
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(del).not.toHaveBeenCalled()
  await completeTwoFactorVerification()
  await waitFor(() =>
    expect(del).toHaveBeenCalledWith(
      '/api/user/2/',
      expect.objectContaining({
        headers: { 'X-Security-Proof': 'delete-proof' },
        singleUseAuthorization: true,
      })
    )
  )
  expect(post).toHaveBeenCalledWith(
    '/api/verify',
    expect.objectContaining({
      scope: 'admin.user.delete',
      context: { user_id: 2 },
    }),
    expect.anything()
  )
})

it('cancelling verification leaves the user untouched and returns to the confirmation', async () => {
  mockVerification('admin.user.delete', 'delete-proof')
  const del = vi.spyOn(api, 'delete')
  renderInProvider(
    <>
      <OpenDeleteDialog />
      <UsersDeleteDialog />
    </>
  )
  await userEvent.click(await screen.findByRole('button', { name: 'Delete' }))
  await screen.findByLabelText('Authenticator code or backup code')
  await userEvent.keyboard('{Escape}')
  await screen.findByRole('alertdialog')
  expect(del).not.toHaveBeenCalled()
})

it.each(['cancel', 'timeout'] as const)(
  'never dispatches Promote after verification %s or a late proof',
  async (outcome) => {
    const proof = mockVerification('admin.user.manage', 'late-manage-proof')
    let finish!: (value: typeof proof) => void
    const pending = new Promise<typeof proof>((resolve) => {
      finish = resolve
    })
    const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
      if (url === '/api/verify') return pending
      throw new Error(`Unexpected management write ${url}`)
    })
    const user = userEvent.setup()
    renderInProvider(
      <DataTableRowActions row={{ original: target } as Row<User>} />
    )
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Promote' }))
    await user.type(
      await screen.findByLabelText('Authenticator code or backup code'),
      '123456'
    )
    vi.useFakeTimers()
    const submit = screen.getByRole('button', { name: 'Verify' })
    fireEvent.click(submit)
    fireEvent.click(submit)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0)
    })
    expect(post).toHaveBeenCalledTimes(1)
    expect(submit).toBeDisabled()
    if (outcome === 'cancel') {
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    } else {
      await act(async () => {
        await vi.advanceTimersByTimeAsync(AUTH_REQUEST_TIMEOUT_MS)
      })
      expect(screen.getByRole('alert')).toHaveTextContent('Request failed')
    }
    await act(async () => {
      finish(proof)
      await pending
    })
    expect(post).toHaveBeenCalledTimes(1)
    expect(post).not.toHaveBeenCalledWith(
      '/api/user/manage',
      expect.anything(),
      expect.anything()
    )
  }
)

it('closes successful verification before the pending Promote request completes', async () => {
  const proof = mockVerification('admin.user.manage', 'manage-proof')
  let finish!: (value: { data: { success: boolean } }) => void
  const management = new Promise<{ data: { success: boolean } }>((resolve) => {
    finish = resolve
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/verify') return proof
    if (url === '/api/user/manage') return management
    throw new Error(`Unexpected POST ${url}`)
  })
  renderInProvider(
    <DataTableRowActions row={{ original: target } as Row<User>} />
  )
  await userEvent.click(screen.getByRole('button', { name: 'Open menu' }))
  await userEvent.click(
    await screen.findByRole('menuitem', { name: 'Promote' })
  )
  await completeTwoFactorVerification()
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/user/manage',
      { id: target.id, action: 'promote' },
      expect.objectContaining({
        headers: { 'X-Security-Proof': 'manage-proof' },
        singleUseAuthorization: true,
      })
    )
  )
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  await act(async () => {
    finish({ data: { success: true } })
    await management
  })
  expect(
    post.mock.calls.filter(([url]) => url === '/api/user/manage')
  ).toHaveLength(1)
})

it.each([
  { label: 'Promote', action: 'promote', role: 1 },
  { label: 'Demote', action: 'demote', role: 10 },
])(
  '$label binds the proof to the user and role change',
  async ({ label, action, role }) => {
    const proof = mockVerification('admin.user.manage', 'manage-proof')
    const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
      if (url === '/api/verify') return proof
      if (url === '/api/user/manage') return { data: { success: true } }
      throw new Error(`Unexpected POST ${url}`)
    })
    renderInProvider(
      <DataTableRowActions
        row={{ original: { ...target, role } } as Row<User>}
      />
    )
    await userEvent.click(screen.getByRole('button', { name: 'Open menu' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: label }))
    expect(post).not.toHaveBeenCalledWith(
      '/api/user/manage',
      expect.anything(),
      expect.anything()
    )
    await completeTwoFactorVerification()
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/user/manage',
        { id: 2, action },
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'manage-proof' },
          singleUseAuthorization: true,
        })
      )
    )
    expect(post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        scope: 'admin.user.manage',
        context: { user_id: 2, action },
      }),
      expect.anything()
    )
  }
)

it.each([
  { status: 1, label: 'Disable', action: 'disable' },
  { status: 2, label: 'Enable', action: 'enable' },
])(
  '$label changes user status without requesting verification',
  async ({ status, label, action }) => {
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValue({ data: { success: true, data: [] } })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true } })
    renderInProvider(
      <DataTableRowActions
        row={{ original: { ...target, status } } as Row<User>}
      />
    )
    await userEvent.click(screen.getByRole('button', { name: 'Open menu' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: label }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/user/manage',
        { id: target.id, action },
        {}
      )
    )
    expect(get).not.toHaveBeenCalledWith(
      '/api/verify/methods',
      expect.anything()
    )
    expect(post).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  }
)

it('creating an administrator waits for a proof bound to the granted role', async () => {
  const proof = mockVerification('admin.user.create', 'create-admin-proof')
  const post = vi.spyOn(api, 'post').mockResolvedValue(proof)
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'operator', role: 100 })
  renderInProvider(<UsersMutateDrawer open onOpenChange={() => undefined} />)
  await userEvent.type(await screen.findByLabelText('Username'), 'new-admin')
  await userEvent.type(
    screen.getByLabelText('Password', { selector: 'input' }),
    'Fixture-Password-123!'
  )
  await userEvent.click(screen.getByRole('combobox', { name: 'Role' }))
  await userEvent.click(
    await screen.findByRole('option', { name: /Senior Admin$/ })
  )
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await screen.findByLabelText('Authenticator code or backup code')
  expect(post).not.toHaveBeenCalled()
  await completeTwoFactorVerification()
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/user/',
      expect.objectContaining({ role: 90, username: 'new-admin' }),
      expect.objectContaining({
        headers: { 'X-Security-Proof': 'create-admin-proof' },
        singleUseAuthorization: true,
      })
    )
  )
  expect(post).toHaveBeenCalledWith(
    '/api/verify',
    expect.objectContaining({
      scope: 'admin.user.create',
      context: { role: 90 },
    }),
    expect.anything()
  )
})

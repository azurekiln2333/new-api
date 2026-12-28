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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import type { User } from '../../types'
import { DataTableRowActions } from '../data-table-row-actions'
import { UsersMutateDrawer } from '../users-mutate-drawer'
import { UsersProvider } from '../users-provider'

// The signed-in root operator viewing its own row in the user list.
const rootRow: User = {
  id: 1,
  username: 'root-operator',
  display_name: 'Root operator',
  role: 100,
  status: 1,
  quota: 500_000,
  used_quota: 0,
  request_count: 0,
  group: 'default',
  remark: 'operator note',
}

// A plain (L1) administrator viewing its own row.
const adminRow: User = {
  id: 5,
  username: 'l1-admin',
  display_name: 'L1 admin',
  role: 10,
  status: 1,
  quota: 0,
  used_quota: 0,
  request_count: 0,
  group: 'vip',
  remark: 'manager note',
}

const peerRow: User = {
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

function mockDetailGet(detail: User) {
  return vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/user/roles') {
      return {
        data: {
          success: true,
          data: { roles: [], resources: [], grants: {}, sensitive_actions: [] },
        },
      }
    }
    if (url === '/api/authz/catalog') {
      return {
        data: {
          success: true,
          data: {
            resources: [
              {
                resource: 'audit',
                label_key: 'Audit Logs',
                actions: [
                  {
                    action: 'read',
                    label_key: 'View audit logs',
                    description_key: 'View audit records.',
                  },
                ],
              },
            ],
            roles: [{ key: 'senior_admin', grants: { audit: { read: true } } }],
          },
        },
      }
    }
    if (url === '/api/group/') {
      return { data: { success: true, data: ['default', 'vip'] } }
    }
    if (url === `/api/user/${detail.id}`) {
      return { data: { success: true, data: { ...detail } } }
    }
    if (url === `/api/user/${detail.id}/rate_limit`) {
      return { data: { success: true, data: { enabled: false } } }
    }
    return { data: { success: true, data: [] } }
  })
}

function renderWithProvider(children: React.ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <UsersProvider>{children}</UsersProvider>
    </QueryClientProvider>
  )
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

beforeEach(() => {
  useAuthStore.getState().auth.setUser({
    id: rootRow.id,
    username: rootRow.username,
    role: rootRow.role,
  })
})

it('shows the edit and status icons plus the action menu on root’s own row', async () => {
  renderWithProvider(
    <DataTableRowActions row={{ original: rootRow } as Row<User>} />
  )
  expect(screen.getByRole('button', { name: 'Edit' })).toBeInTheDocument()
  // The status toggle moved out of the menu; it stays disabled for the root
  // row because root cannot be disabled. focusableWhenDisabled keeps the
  // button focusable so its tooltip explains why; it reports aria-disabled.
  expect(screen.getByRole('button', { name: 'Disable' })).toHaveAttribute(
    'aria-disabled',
    'true'
  )
  await userEvent.click(screen.getByRole('button', { name: 'Open menu' }))
  // Bindings and subscriptions stay available; the destructive entry remains
  // disabled for the root row, and the status toggle no longer lives in the
  // menu.
  expect(
    await screen.findByRole('menuitem', { name: 'Manage Bindings' })
  ).toBeInTheDocument()
  expect(
    screen.queryByRole('menuitem', { name: 'Disable' })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('menuitem', { name: 'Delete' })).toHaveAttribute(
    'aria-disabled',
    'true'
  )
  expect(
    screen.queryByRole('menuitem', { name: 'Demote' })
  ).not.toBeInTheDocument()
})

it('shows only the edit entry on a plain administrator’s own row', () => {
  useAuthStore.getState().auth.setUser({
    id: adminRow.id,
    username: adminRow.username,
    role: adminRow.role,
    permissions: {
      admin_permissions: {
        user_admin: { read: true, operate: true },
      },
    },
  })
  renderWithProvider(
    <DataTableRowActions row={{ original: adminRow } as Row<User>} />
  )
  expect(screen.getByRole('button', { name: 'Edit' })).toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Open menu' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Disable' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Enable' })
  ).not.toBeInTheDocument()
})

it('shows the inline status icon and the action menu on rows for other users', async () => {
  renderWithProvider(
    <DataTableRowActions row={{ original: peerRow } as Row<User>} />
  )
  expect(screen.getByRole('button', { name: 'Edit' })).toBeInTheDocument()
  // An enabled peer can be disabled straight from the row; the menu keeps the
  // remaining actions.
  expect(screen.getByRole('button', { name: 'Disable' })).toBeEnabled()
  await userEvent.click(screen.getByRole('button', { name: 'Open menu' }))
  expect(
    await screen.findByRole('menuitem', { name: 'Manage Bindings' })
  ).toBeInTheDocument()
  expect(
    screen.queryByRole('menuitem', { name: 'Disable' })
  ).not.toBeInTheDocument()
})

it('shows the enable icon on a disabled peer row', () => {
  renderWithProvider(
    <DataTableRowActions
      row={
        {
          original: { ...peerRow, status: 2, id: 3, username: 'off-user' },
        } as Row<User>
      }
    />
  )
  expect(screen.getByRole('button', { name: 'Enable' })).toBeEnabled()
  expect(
    screen.queryByRole('button', { name: 'Disable' })
  ).not.toBeInTheDocument()
})

it('root edits its own row with group, quota and rate limit available', async () => {
  mockDetailGet(rootRow)
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderWithProvider(
    <UsersMutateDrawer
      open
      onOpenChange={() => undefined}
      currentRow={rootRow}
    />
  )
  await screen.findByDisplayValue('root-operator')

  expect(screen.getByLabelText('Display Name')).toBeEnabled()
  expect(screen.getByRole('combobox', { name: 'Group' })).toBeEnabled()
  expect(
    screen.getByText('Changing your own group signs you out on every device')
  ).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Confirm' })).toBeInTheDocument()
  expect(screen.getByText('Rate Limiting')).toBeInTheDocument()
  expect(screen.getByLabelText('Remark')).toBeEnabled()
  // The password stays disabled even for root: self password changes go
  // through the security settings flow.
  expect(
    screen.getByLabelText('Password', { selector: 'input' })
  ).toBeDisabled()

  await userEvent.clear(screen.getByLabelText('Display Name'))
  await userEvent.type(screen.getByLabelText('Display Name'), 'Renamed root')
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/user/',
      expect.objectContaining({ id: rootRow.id, display_name: 'Renamed root' }),
      {}
    )
  )
  const payload = put.mock.calls[0][1] as Record<string, unknown>
  expect(payload).not.toHaveProperty('password')
  expect(payload).not.toHaveProperty('admin_permissions')
  expect(payload).not.toHaveProperty('role')
})

it('a plain administrator edits only its display name on its own row', async () => {
  useAuthStore.getState().auth.setUser({
    id: adminRow.id,
    username: adminRow.username,
    role: adminRow.role,
    permissions: {
      admin_permissions: {
        user_admin: { read: true, operate: true },
      },
    },
  })
  mockDetailGet(adminRow)
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderWithProvider(
    <UsersMutateDrawer
      open
      onOpenChange={() => undefined}
      currentRow={adminRow}
    />
  )
  await screen.findByDisplayValue('l1-admin')

  expect(screen.getByLabelText('Display Name')).toBeEnabled()
  expect(screen.getByRole('combobox', { name: 'Group' })).toBeDisabled()
  expect(
    screen.getByText('Your group can only be changed by another administrator')
  ).toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Confirm' })
  ).not.toBeInTheDocument()
  expect(screen.queryByText('Rate Limiting')).not.toBeInTheDocument()
  expect(screen.queryByText('Admin Permissions')).not.toBeInTheDocument()
  expect(screen.queryByText('Administrator Tier')).not.toBeInTheDocument()
  expect(screen.getByLabelText('Remark')).toHaveAttribute('readonly')
  expect(
    screen.getByLabelText('Password', { selector: 'input' })
  ).toBeDisabled()

  await userEvent.clear(screen.getByLabelText('Display Name'))
  await userEvent.type(screen.getByLabelText('Display Name'), 'Renamed admin')
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/user/',
      expect.objectContaining({
        id: adminRow.id,
        display_name: 'Renamed admin',
      }),
      {}
    )
  )
  const payload = put.mock.calls[0][1] as Record<string, unknown>
  expect(payload).not.toHaveProperty('password')
  expect(payload).not.toHaveProperty('admin_permissions')
  expect(payload).not.toHaveProperty('role')
})

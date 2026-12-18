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
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import type { RoleCatalog } from '@/lib/admin-permissions'
import { api } from '@/lib/api'
import { ROLE, isAdminRole, normalizeRole } from '@/lib/roles'

import { RolesAndPermissions } from '..'

const catalog: RoleCatalog = {
  roles: [
    {
      role: 100,
      level: 'L0',
      key: 'root',
      name: 'Root',
      rank: 0,
      builtin: true,
      assignable: false,
    },
    {
      role: 90,
      level: 'L1',
      key: 'senior_admin',
      name: 'Senior Admin',
      rank: 1,
      builtin: true,
      assignable: true,
    },
    {
      role: 70,
      level: 'L2',
      key: 'channel_operator',
      name: 'Channel Operator',
      rank: 2,
      builtin: true,
      assignable: true,
    },
    {
      role: 50,
      level: 'L3',
      key: 'support',
      name: 'Support',
      rank: 3,
      builtin: true,
      assignable: true,
    },
    {
      role: 30,
      level: 'L4',
      key: 'auditor',
      name: 'Auditor',
      rank: 4,
      builtin: true,
      assignable: true,
    },
    {
      role: 1,
      level: '',
      key: '',
      name: 'Common User',
      rank: 5,
      builtin: true,
      assignable: true,
    },
  ],
  resources: [
    {
      resource: 'channel',
      label_key: 'Channel Management',
      actions: [
        {
          action: 'read',
          label_key: 'Read channels',
          description_key: 'View channel lists and details without secrets.',
        },
        {
          action: 'delete',
          label_key: 'Delete channels',
          description_key: 'Delete channels.',
        },
      ],
    },
  ],
  grants: {
    root: { channel: { read: true, delete: true } },
    senior_admin: { channel: { read: true, delete: true } },
    channel_operator: { channel: { read: true, delete: false } },
    support: { channel: { read: false, delete: false } },
    auditor: { channel: { read: true, delete: false } },
  },
  sensitive_actions: ['audit.export'],
}

function renderPage() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <RolesAndPermissions />
    </QueryClientProvider>
  )
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

it('shows built-in tier presets and sensitive-action markers from the role catalog', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: { ...catalog, sensitive_actions: ['audit.export'] },
    },
  })
  renderPage()

  const table = await screen.findByRole('table')
  expect(
    within(table)
      .getAllByRole('columnheader')
      .map((header) => header.textContent)
  ).toEqual([
    'Permission',
    'L0 · Root',
    'L1 · Senior Admin',
    'L2 · Channel Operator',
    'L3 · Support',
    'L4 · Auditor',
  ])

  const deleteRow = within(table).getByText('Delete channels').closest('tr')
  if (!deleteRow) {
    throw new Error('Delete channels row is missing')
  }
  expect(
    within(deleteRow)
      .getAllByRole('cell')
      .slice(1)
      .map((cell) => cell.querySelector('svg')?.getAttribute('class'))
      .map((classes) => classes?.includes('emerald') ?? false)
  ).toEqual([true, true, false, false, false])
  expect(
    screen.getByText(
      'Each administrator tier signs in with its preset permissions. Root changes a user tier from the user edit drawer after step-up verification.'
    )
  ).toBeVisible()
})

it('shows an error state and retries when the role catalog cannot be loaded', async () => {
  const get = vi.spyOn(api, 'get').mockRejectedValue(new Error('network'))
  renderPage()
  expect(await screen.findByText('Failed to load roles')).toBeVisible()
  expect(get).toHaveBeenCalledWith('/api/user/roles')
})

it('normalizes legacy admin role 10 and recognizes every built-in admin tier', () => {
  expect(normalizeRole(10)).toBe(ROLE.ADMIN)
  expect(isAdminRole(10)).toBe(true)
  expect(
    [
      ROLE.AUDITOR,
      ROLE.SUPPORT,
      ROLE.CHANNEL_OPERATOR,
      ROLE.ADMIN,
      ROLE.SUPER_ADMIN,
    ].every(isAdminRole)
  ).toBe(true)
  expect(isAdminRole(ROLE.USER)).toBe(false)
})

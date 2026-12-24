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
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { SystemInstancesPanel } from '../components/system-instances-panel'
import {
  INSTANCE_FILTER_STORAGE_KEY,
  getInstanceName,
  isInstanceLocal,
  isInstanceMaster,
  isInstanceOnline,
  readShowStaleInstances,
  sortSystemInstances,
  writeShowStaleInstances,
} from '../lib/instance-order'
import type { SystemInstance } from '../types'

const healthySecretBox = {
  configured: true,
  mismatched_nodes: [],
  unreported_nodes: [],
}

function targetsResponse(self = '') {
  return {
    data: {
      success: true,
      message: '',
      data: { nodes: [], self },
    },
  }
}

function instance(
  name: string,
  status: SystemInstance['status'],
  info: SystemInstance['info'] = {}
): SystemInstance {
  return {
    node_name: name,
    status,
    stale_after_seconds: 90,
    started_at: 1730640000,
    last_seen_at: 1730650000,
    info: { node: { name }, ...info },
  }
}

function mockInstances(instances: SystemInstance[], self = '') {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/system-info/instances') {
      return { data: { success: true, message: '', data: instances } }
    }
    if (url === '/api/system-info/sync') {
      return {
        data: { success: true, message: '', data: { topics: [], nodes: [] } },
      }
    }
    if (url === '/api/system-info/secret-box/status') {
      return {
        data: { success: true, message: '', data: healthySecretBox },
      }
    }
    if (url === '/api/system-info/update/targets') {
      return targetsResponse(self)
    }
    throw new Error(`Unexpected GET ${url}`)
  })
}

function renderPanel() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <SystemInstancesPanel />
    </QueryClientProvider>
  )
  return client
}

function rowNames() {
  return screen
    .getAllByRole('row')
    .slice(1)
    .map((row) => {
      const cells = within(row).getAllByRole('cell')
      return cells[1]?.textContent?.match(/node-\w/)?.[0] ?? ''
    })
}

beforeEach(() => {
  window.localStorage.clear()
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
})

afterEach(() => {
  cleanup()
  window.localStorage.clear()
  useAuthStore.getState().auth.setUser(null)
  vi.restoreAllMocks()
})

test('master instance stays first and workers sort naturally by name', () => {
  const sorted = sortSystemInstances([
    instance('node-b', 'online'),
    instance('node-c', 'online'),
    instance('node-a', 'online', { role: { is_master: true } }),
  ])
  expect(sorted.map(getInstanceName)).toEqual(['node-a', 'node-b', 'node-c'])

  const masterLast = sortSystemInstances([
    instance('node-a', 'online'),
    instance('node-b', 'online'),
    instance('node-z', 'online', { role: { is_master: true } }),
  ])
  expect(masterLast.map(getInstanceName)).toEqual([
    'node-z',
    'node-a',
    'node-b',
  ])

  const natural = sortSystemInstances([
    instance('node-10', 'online'),
    instance('node-2', 'online'),
    instance('node-1', 'online'),
  ])
  expect(natural.map(getInstanceName)).toEqual([
    'node-1',
    'node-2',
    'node-10',
  ])
})

test('online, master and local flags share one predicate set', () => {
  expect(isInstanceOnline(instance('node-a', 'online'))).toBe(true)
  expect(isInstanceOnline(instance('node-b', 'stale'))).toBe(false)
  expect(
    isInstanceMaster(
      instance('node-m', 'online', { role: { is_master: true } })
    )
  ).toBe(true)
  expect(isInstanceMaster(instance('node-w', 'online'))).toBe(false)
  expect(isInstanceLocal(instance('node-l', 'online'), 'node-l')).toBe(true)
  expect(isInstanceLocal(instance('node-l', 'online'), 'node-other')).toBe(
    false
  )
  expect(isInstanceLocal(instance('node-l', 'online'), '')).toBe(false)
})

test('stale instances are hidden by default and the toggle is remembered', async () => {
  const user = userEvent.setup()
  mockInstances([
    instance('node-c', 'online'),
    instance('node-b', 'online'),
    instance('node-z', 'online', { role: { is_master: true } }),
    instance('node-d', 'stale'),
  ])
  renderPanel()

  await waitFor(() =>
    expect(rowNames()).toEqual(['node-z', 'node-b', 'node-c'])
  )
  expect(screen.queryByRole('row', { name: /node-d/ })).toBeNull()
  expect(window.localStorage.getItem(INSTANCE_FILTER_STORAGE_KEY)).toBeNull()

  const toggle = screen.getByRole('button', { name: /Show stale \(1\)/ })
  expect(toggle).toHaveAttribute('aria-pressed', 'false')
  await user.click(toggle)

  expect(await screen.findByRole('row', { name: /node-d/ })).toBeInTheDocument()
  expect(window.localStorage.getItem(INSTANCE_FILTER_STORAGE_KEY)).toBe('all')
  expect(readShowStaleInstances()).toBe(true)

  cleanup()
  renderPanel()
  expect(await screen.findByRole('row', { name: /node-d/ })).toBeInTheDocument()

  writeShowStaleInstances(false)
  expect(readShowStaleInstances()).toBe(false)
})

test('master row renders the Master badge and the local node renders the Local badge', async () => {
  mockInstances(
    [
      instance('node-a', 'online'),
      instance('node-m', 'online', { role: { is_master: true } }),
    ],
    'node-a'
  )
  renderPanel()

  const masterRow = await screen.findByRole('row', { name: /node-m/ })
  await waitFor(() =>
    expect(within(masterRow).getByText('Master')).toBeInTheDocument()
  )
  expect(within(masterRow).queryByText('Local')).toBeNull()
  const localRow = screen.getByRole('row', { name: /node-a/ })
  await waitFor(() =>
    expect(within(localRow).getByText('Local')).toBeInTheDocument()
  )
})

test('row actions are horizontal icon buttons with aria labels and no text labels', async () => {
  mockInstances([
    instance('node-a', 'online'),
    instance('node-d', 'stale'),
  ])
  writeShowStaleInstances(true)
  renderPanel()

  const row = await screen.findByRole('row', { name: /node-d/ })
  const deleteButton = within(row).getByRole('button', {
    name: 'Delete stale instance',
  })
  expect(deleteButton.textContent?.trim()).toBe('')
  expect(deleteButton.querySelector('svg')).not.toBeNull()
  expect(within(row).queryByText('Delete stale instance')).toBeNull()
  const actionsCell = within(row)
    .getAllByRole('cell')
    .at(-1) as HTMLElement
  expect(
    actionsCell.querySelector('.flex.items-center.justify-end.gap-1')
  ).not.toBeNull()
})

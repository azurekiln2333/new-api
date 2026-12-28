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
import {
  focusManager,
  QueryClient,
  QueryClientProvider,
} from '@tanstack/react-query'
import {
  act,
  cleanup,
  fireEvent,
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
import type {
  NodeSync,
  NodeSyncTopicState,
  SystemInstance,
  SystemInstanceStatus,
} from '../types'

const healthySecretBox = {
  configured: true,
  mismatched_nodes: [],
  unreported_nodes: [],
}

const synced: NodeSyncTopicState = {
  synced: true,
  applied_at: 1730650000,
  error: '',
  errors: {},
}
const lagging: NodeSyncTopicState = { ...synced, synced: false, applied_at: 0 }
const applied = { revision: 1, applied_at: 1730650000 }

function instance(
  name: string,
  status: SystemInstanceStatus,
  withSync = true
): SystemInstance {
  return {
    node_name: name,
    status,
    stale_after_seconds: 90,
    started_at: 1730640000,
    last_seen_at: 1730650000,
    info: withSync ? { sync: { options: applied } } : {},
  }
}

const instances = [
  instance('node-a', 'online'),
  instance('node-b', 'online'),
  instance('node-c', 'online'),
  instance('node-d', 'stale'),
  instance('node-e', 'online', false),
]

const sync: NodeSync = {
  topics: ['options', 'plugins', 'search_index'].map((topic) => ({
    topic,
    revision: 1,
    updated_at: 1730650000,
    updated_by: 'node-a',
  })),
  nodes: [
    {
      node_name: 'node-a',
      online: true,
      topics: { options: synced, plugins: synced, search_index: synced },
    },
    {
      node_name: 'node-b',
      online: true,
      topics: { options: synced, plugins: lagging, search_index: synced },
    },
    {
      node_name: 'node-c',
      online: true,
      topics: {
        options: synced,
        plugins: { ...synced, errors: { incho: 'missing export' } },
        search_index: { ...lagging, error: 'index busy' },
      },
    },
    {
      node_name: 'node-d',
      online: false,
      topics: { options: synced, plugins: synced, search_index: synced },
    },
    {
      node_name: 'node-e',
      online: true,
      topics: { options: lagging, plugins: lagging, search_index: lagging },
    },
  ],
}

beforeEach(() => {
  window.localStorage.clear()
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/system-info/instances') {
      return { data: { success: true, message: '', data: instances } }
    }
    if (url === '/api/system-info/sync') {
      return { data: { success: true, message: '', data: sync } }
    }
    if (url === '/api/system-info/secret-box/status') {
      return { data: { success: true, message: '', data: healthySecretBox } }
    }
    if (url === '/api/system-info/update/targets') {
      return {
        data: {
          success: true,
          message: '',
          data: { nodes: [], self: '' },
        },
      }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
})

afterEach(() => {
  cleanup()
  window.localStorage.clear()
  focusManager.setFocused(undefined)
  vi.useRealTimers()
  vi.unstubAllGlobals()
  useAuthStore.getState().auth.setUser(null)
  vi.restoreAllMocks()
})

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

async function syncCells() {
  await waitFor(() =>
    expect(screen.getAllByRole('row')[1]).toHaveTextContent('Synced')
  )
  const headers = screen.getAllByRole('columnheader')
  const column = headers.findIndex(
    (header) => header.textContent === 'Sync status'
  )
  const identityColumn = headers.findIndex(
    (header) => header.textContent === 'Instances'
  )
  return Object.fromEntries(
    screen
      .getAllByRole('row')
      .slice(1)
      .map((row) => {
        const cells = within(row).getAllByRole('cell')
        return [
          cells[identityColumn].textContent?.match(/node-\w/)?.[0],
          cells[column],
        ]
      })
  )
}

test('instance and sync reads stop while their section is off-screen or the tab is hidden', async () => {
  vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] })
  let notify: IntersectionObserverCallback = () => {}
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(callback: IntersectionObserverCallback) {
        notify = callback
      }
      observe() {}
      disconnect() {}
    }
  )
  const client = renderPanel()
  const intersect = (isIntersecting: boolean) =>
    act(() =>
      notify(
        [{ isIntersecting } as IntersectionObserverEntry],
        {} as IntersectionObserver
      )
    )
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000)
  })
  expect(api.get).not.toHaveBeenCalled()
  intersect(true)
  await waitFor(() => expect(screen.getAllByRole('row')).toHaveLength(5))
  await waitFor(() => expect(client.isFetching()).toBe(0))
  const beforePause = vi.mocked(api.get).mock.calls.length
  intersect(false)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000)
  })
  expect(api.get).toHaveBeenCalledTimes(beforePause)
  act(() => focusManager.setFocused(false))
  intersect(true)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000)
  })
  expect(api.get).toHaveBeenCalledTimes(beforePause)
  act(() => focusManager.setFocused(true))
  await waitFor(() => expect(api.get).toHaveBeenCalledTimes(beforePause + 3))
  client.clear()
})

test('the sync column shows each online node as synced, updating or failed', async () => {
  renderPanel()
  const cells = await syncCells()

  expect(cells['node-a']).toHaveTextContent('Synced')
  expect(cells['node-b']).toHaveTextContent('Updating')
  expect(cells['node-c']).toHaveTextContent('Update failed')
})

test('an offline node or one that reports no sync shows a dash', async () => {
  const user = userEvent.setup()
  renderPanel()
  await user.click(await screen.findByRole('button', { name: /Show stale/ }))
  const cells = await syncCells()

  expect(cells['node-d']).toHaveTextContent(/^-$/)
  expect(cells['node-e']).toHaveTextContent(/^-$/)
})

test('hovering storage shows used, free and total on the shared readable surface', async () => {
  const node = instance('storage-node', 'online', false)
  node.info = {
    resources: {
      storage: {
        used_percent: 75,
        used_bytes: 3 * 1024 ** 3,
        free_bytes: 1024 ** 3,
        total_bytes: 4 * 1024 ** 3,
      },
    },
  }
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/system-info/instances') {
      return { data: { success: true, message: '', data: [node] } }
    }
    if (url === '/api/system-info/sync') {
      return { data: { success: true, message: '', data: sync } }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
  const user = userEvent.setup()
  renderPanel()

  await user.hover(await screen.findByRole('button', { name: '75%' }))

  const storageLabel = await screen.findByText('Used')
  const tooltip = storageLabel.closest('[data-slot="tooltip-content"]')
  expect(tooltip).toHaveClass('bg-popover', 'text-popover-foreground')
  for (const [label, value] of [
    ['Used', '3 GB'],
    ['Free', '1 GB'],
    ['Total', '4 GB'],
  ]) {
    expect(within(tooltip as HTMLElement).getByText(label)).toBeVisible()
    expect(within(tooltip as HTMLElement).getByText(value)).toBeVisible()
  }
})

test('hovering a node lists each topic with its state and failures', async () => {
  const user = userEvent.setup()
  renderPanel()
  const cells = await syncCells()

  await user.hover(within(cells['node-c']).getByText('Update failed'))

  const tooltip = await waitFor(() => {
    const content = document.querySelector('[data-slot="tooltip-content"]')
    expect(content).not.toBeNull()
    return content as HTMLElement
  })
  const topics = within(tooltip).getAllByRole('listitem')
  expect(topics.map((topic) => topic.textContent)).toEqual([
    'SettingsSynced',
    'PluginsUpdate failedincho: missing export',
    'search_indexUpdate failedindex busy',
  ])
})

test('a reported public IPv4 address stays with its instance and hostname', async () => {
  const worker = instance('node-a', 'online')
  worker.info = {
    ...worker.info,
    host: { hostname: 'worker-a', public_ip: '203.0.113.19' },
  }
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: true,
      message: '',
      data:
        url === '/api/system-info/instances' ? [worker, instances[1]] : sync,
    },
  }))
  renderPanel()
  const row = await screen.findByRole('row', { name: /node-a/ })
  expect(row).toHaveTextContent('worker-a')
  expect(row).toHaveTextContent('203.0.113.19')
  expect(screen.getByRole('row', { name: /node-b/ })).not.toHaveTextContent(
    '203.0.113.19'
  )
})

test('the source of a public address says what to do when it is wrong', async () => {
  const worker = instance('node-a', 'online')
  worker.info = {
    ...worker.info,
    host: { hostname: 'worker-a', ip_source: 'invalid_override' },
  }
  const reader = instance('node-b', 'online')
  reader.info = {
    ...reader.info,
    host: {
      hostname: 'worker-b',
      public_ip: '203.0.113.20',
      ip_source: 'trace',
    },
  }
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: true,
      message: '',
      data: url === '/api/system-info/instances' ? [worker, reader] : sync,
    },
  }))
  renderPanel()
  expect(await screen.findByRole('row', { name: /node-a/ })).toHaveTextContent(
    'INSTANCE_PUBLIC_IP is not a public IPv4 address'
  )
  expect(screen.getByRole('row', { name: /node-b/ })).toHaveTextContent(
    'Detected through the public IPv4 discovery URL'
  )
})

test('mobile cards keep instance actions and show the probe reason', async () => {
  const original = window.matchMedia.bind(window)
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => {
    const media = original(query)
    if (query.includes('639px')) {
      Object.defineProperty(media, 'matches', {
        value: true,
        configurable: true,
      })
    }
    return media
  })
  const worker = instance('mobile-worker', 'stale')
  worker.info = {
    host: { hostname: 'worker-a', public_ip: '8.8.8.8' },
    node: { should_configure_manually: true },
  }
  worker.rotation = {
    node_name: worker.node_name,
    health: 'tls_failed',
    dns: 'last_healthy',
    enabled: true,
    probe_mode: 'origin_ca',
    port: 443,
    version: 1,
    revision: 'rev',
    last_check: 0,
    managed_ip: '8.8.8.8',
    manual_out: true,
  }
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url === '/api/system-info/instances' ? [worker] : sync,
    },
  }))
  const user = userEvent.setup()
  renderPanel()
  await user.click(await screen.findByRole('button', { name: /Show stale/ }))
  const card = await screen.findByRole('article')
  expect(card).toHaveTextContent('8.8.8.8')
  expect(card).toHaveTextContent('tls_failed')
  expect(
    within(card).getByRole('button', { name: 'Configure NODE_NAME' })
  ).toBeVisible()
  expect(
    within(card).getByRole('button', { name: 'Delete stale instance' })
  ).toBeEnabled()
  expect(
    within(card).getByRole('button', { name: 'Restore DNS rotation' })
  ).toBeDisabled()
})

function mockSecretBoxStatus(respond: (url: string) => unknown) {
  const base = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/system-info/secret-box/status') return respond(url)
    if (base) return base(url)
    throw new Error(`Unexpected GET ${url}`)
  })
}

function secretBoxAlert() {
  const alerts = screen.queryAllByRole('alert')
  return alerts.find((alert) => alert.textContent?.includes('secret-box'))
}

test('mismatched and unreported live nodes are listed together', async () => {
  mockSecretBoxStatus(() => ({
    data: {
      success: true,
      message: '',
      data: {
        configured: true,
        mismatched_nodes: ['node-b', 'node-e'],
        unreported_nodes: ['node-c'],
      },
    },
  }))
  renderPanel()

  let alert!: HTMLElement
  await waitFor(() => {
    alert = secretBoxAlert() as HTMLElement
    expect(alert).toBeVisible()
  })
  expect(alert).toHaveTextContent('Instance secret-box keys need attention')
  expect(alert).toHaveTextContent('Key mismatch (2)')
  expect(alert).toHaveTextContent('node-b, node-e')
  expect(alert).toHaveTextContent('Not reported (1)')
  expect(alert).toHaveTextContent('node-c')
  expect(screen.getAllByRole('row')).toHaveLength(5)
})

test('only the affected category is listed when the other one is empty', async () => {
  mockSecretBoxStatus(() => ({
    data: {
      success: true,
      message: '',
      data: {
        configured: true,
        mismatched_nodes: [],
        unreported_nodes: ['node-c'],
      },
    },
  }))
  renderPanel()
  let alert!: HTMLElement
  await waitFor(() => {
    alert = secretBoxAlert() as HTMLElement
    expect(alert).toBeVisible()
  })
  expect(alert).toHaveTextContent('Not reported (1)')
  expect(alert).not.toHaveTextContent('Key mismatch')

  mockSecretBoxStatus(() => ({
    data: {
      success: true,
      message: '',
      data: {
        configured: true,
        mismatched_nodes: ['node-b'],
        unreported_nodes: [],
      },
    },
  }))
  cleanup()
  renderPanel()
  await waitFor(() => {
    alert = secretBoxAlert() as HTMLElement
    expect(alert).toHaveTextContent('node-b')
  })
  expect(alert).toHaveTextContent('Key mismatch (1)')
  expect(alert).not.toHaveTextContent('Not reported')
})

test('a healthy or disabled secret-box status shows no warning', async () => {
  renderPanel()
  await waitFor(() => expect(screen.getAllByRole('row')).toHaveLength(5))
  await waitFor(() =>
    expect(api.get).toHaveBeenCalledWith('/api/system-info/secret-box/status')
  )
  expect(secretBoxAlert()).toBeUndefined()

  mockSecretBoxStatus(() => ({
    data: {
      success: true,
      message: '',
      data: { configured: false, mismatched_nodes: [], unreported_nodes: [] },
    },
  }))
  cleanup()
  renderPanel()
  await waitFor(() => expect(screen.getAllByRole('row')).toHaveLength(5))
  expect(secretBoxAlert()).toBeUndefined()
})

test('a failed secret-box status read warns and can be retried', async () => {
  let fail = true
  mockSecretBoxStatus(() => {
    if (fail) throw new Error('status unavailable')
    return {
      data: {
        success: true,
        message: '',
        data: {
          configured: true,
          mismatched_nodes: ['node-b'],
          unreported_nodes: [],
        },
      },
    }
  })
  renderPanel()

  let alert!: HTMLElement
  await waitFor(() => {
    alert = secretBoxAlert() as HTMLElement
    expect(alert).toBeVisible()
  })
  expect(alert).toHaveTextContent(
    'We could not load the secret-box key status.'
  )
  const statusReads = () =>
    vi
      .mocked(api.get)
      .mock.calls.filter(
        ([url]) => url === '/api/system-info/secret-box/status'
      ).length
  const readsBeforeRetry = statusReads()
  expect(readsBeforeRetry).toBeGreaterThanOrEqual(1)
  fail = false
  fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))

  await waitFor(() => {
    const recovered = secretBoxAlert() as HTMLElement
    expect(recovered).toBeVisible()
    expect(recovered).toHaveTextContent('node-b')
  })
  expect(secretBoxAlert()).not.toHaveTextContent(
    'We could not load the secret-box key status.'
  )
  expect(statusReads()).toBeGreaterThan(readsBeforeRetry)
})

test('the refresh button also re-reads the secret-box status', async () => {
  const user = userEvent.setup()
  renderPanel()
  const refresh = await screen.findByRole('button', { name: 'Refresh' })
  const reads = () =>
    vi
      .mocked(api.get)
      .mock.calls.filter(
        ([url]) => url === '/api/system-info/secret-box/status'
      ).length
  await waitFor(() => expect(reads()).toBe(1))

  await waitFor(() => expect(refresh).toBeEnabled())
  await user.click(refresh)

  await waitFor(() => expect(reads()).toBeGreaterThanOrEqual(2))
  expect(
    vi
      .mocked(api.get)
      .mock.calls.some(([url]) => url === '/api/system-info/instances')
  ).toBe(true)
})

function columnIndex(label: string) {
  const headers = screen.getAllByRole('columnheader')
  return headers.findIndex((header) => header.textContent === label)
}

test('desktop columns list role, instances, resources and version before the remaining columns', async () => {
  renderPanel()
  await screen.findByRole('row', { name: /node-a/ })

  expect(
    screen.getAllByRole('columnheader').map((header) => header.textContent)
  ).toEqual([
    'Role',
    'Instances',
    'CPU',
    'Memory',
    'Storage',
    'Version',
    'Status',
    'Manual update',
    'Sync status',
    'Public IPv4',
    'DNS rotation',
    'Queue',
    'Runtime',
    'Started',
    'Last Seen',
    'Actions',
  ])
})

test('stale instances are hidden by default and shown after switching to show stale', async () => {
  const user = userEvent.setup()
  renderPanel()

  expect(await screen.findByRole('row', { name: /node-a/ })).toBeInTheDocument()
  expect(screen.queryByRole('row', { name: /node-d/ })).toBeNull()
  const toggle = screen.getByRole('button', { name: /Show stale \(1\)/ })
  expect(toggle).toHaveAttribute('aria-pressed', 'false')

  await user.click(toggle)

  expect(await screen.findByRole('row', { name: /node-d/ })).toBeInTheDocument()
  expect(screen.getByRole('button', { name: /Hide stale/ })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  expect(screen.queryByRole('row', { name: /node-a/ })).toBeInTheDocument()
})

test('a list with only stale instances shows the filter empty state and a way to show all', async () => {
  const user = userEvent.setup()
  const staleOnly = [instance('node-stale', 'stale')]
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url === '/api/system-info/instances' ? staleOnly : sync,
    },
  }))
  renderPanel()

  expect(
    await screen.findByText('All instances are stale.')
  ).toBeInTheDocument()
  expect(screen.queryByText('No instances have reported yet.')).toBeNull()
  expect(screen.queryByRole('row', { name: /node-stale/ })).toBeNull()

  await user.click(screen.getByRole('button', { name: 'Show all instances' }))

  expect(
    await screen.findByRole('row', { name: /node-stale/ })
  ).toBeInTheDocument()
})

test('a disabled DNS rotation renders only a dash, not the probe and check rows', async () => {
  const rotation = {
    node_name: 'node-a',
    health: 'unknown' as const,
    dns: 'disabled' as const,
    enabled: false,
    probe_mode: 'origin_ca' as const,
    port: 443,
    version: 1,
    revision: 'rev',
    last_check: 0,
    managed_ip: '203.0.113.19',
    manual_out: false,
  }
  const rows = [
    { ...instance('node-a', 'online'), rotation },
    {
      ...instance('node-b', 'online'),
      rotation: { ...rotation, node_name: 'node-b', enabled: true },
    },
  ]
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url === '/api/system-info/instances' ? rows : sync,
    },
  }))
  renderPanel()
  await screen.findByRole('row', { name: /node-a/ })
  const rotationColumn = columnIndex('DNS rotation')

  for (const name of ['node-a', 'node-b']) {
    const row = screen.getByRole('row', { name: new RegExp(name) })
    const rotationCell = within(row).getAllByRole('cell')[rotationColumn]
    const dash = rotationCell.querySelector('[aria-label="disabled"]')
    expect(dash).toHaveAttribute('title', 'disabled')
    expect(rotationCell.textContent?.trim()).toBe('-')
    expect(row).not.toHaveTextContent('unknown')
    expect(row).not.toHaveTextContent('Probe:')
    expect(row).not.toHaveTextContent('Not checked yet')
  }
})

test('a disabled instance shows its badge and a restore action, and disabling asks before calling edge-disable', async () => {
  const user = userEvent.setup()
  const disabledNode = { ...instance('node-a', 'online'), disabled: true }
  const activeNode = { ...instance('node-b', 'online'), disabled: false }
  vi.mocked(api.get).mockImplementation(async (url) => {
    let payload: unknown = sync
    if (url === '/api/system-info/instances') {
      payload = [disabledNode, activeNode]
    } else if (url === '/api/system-info/secret-box/status') {
      payload = healthySecretBox
    }
    return { data: { success: true, data: payload } }
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { node_name: 'node-b', disabled: true } },
  })
  renderPanel()

  const disabledRow = await screen.findByRole('row', { name: /node-a/ })
  expect(within(disabledRow).getByText('Disabled')).toBeVisible()
  expect(
    within(disabledRow).getByRole('button', { name: 'Restore instance' })
  ).toBeEnabled()
  const activeRow = screen.getByRole('row', { name: /node-b/ })
  const disableButton = within(activeRow).getByRole('button', {
    name: 'Disable instance',
  })
  expect(disableButton).toBeEnabled()
  await user.click(disableButton)
  const dialog = await screen.findByRole('alertdialog')
  expect(within(dialog).getByText(/Disable instance "node-b"/)).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  await user.click(within(dialog).getByRole('button', { name: 'Disable' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/system-info/instances/node-b/edge-disable',
      { disabled: true }
    )
  )
})

test('a local master that is already disabled can be restored', async () => {
  const master = {
    ...instance('master-node', 'online'),
    disabled: true,
    info: {
      ...instance('master-node', 'online').info,
      role: { is_master: true },
    },
  }
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url === '/api/system-info/instances' ? [master] : sync,
    },
  }))
  renderPanel()
  const row = await screen.findByRole('row', { name: /master-node/ })
  expect(
    within(row).getByRole('button', { name: 'Restore instance' })
  ).toBeEnabled()
})

test('the local master instance cannot be disabled from the instance list', async () => {
  const master = {
    ...instance('master-node', 'online'),
    info: {
      ...instance('master-node', 'online').info,
      role: { is_master: true },
    },
  }
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url === '/api/system-info/instances' ? [master] : sync,
    },
  }))
  renderPanel()
  const row = await screen.findByRole('row', { name: /master-node/ })
  expect(
    within(row).getByRole('button', { name: 'Disable instance' })
  ).toBeDisabled()
})

test('a non-root admin session never sees the edge-disable action', async () => {
  // The instance panel is permission-gated; a non-root role must not get the
  // root-only edge-disable toggle even if the list renders.
  useAuthStore.getState().auth.setUser({ id: 2, username: 'admin', role: 10 })
  renderPanel()
  expect(
    screen.queryByRole('button', { name: 'Disable instance' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Restore instance' })
  ).not.toBeInTheDocument()
})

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
import { useAuthStore } from '@/stores/auth-store'

import { ProxySessionProvider } from '../../hooks/proxy-session-provider'
import type { ClashGroupPreview, ProxySubscription } from '../../types'
import { ClashImportDialog } from '../clash-import-dialog'

const IMPORT_URL = '/api/proxy/subscriptions/import'
const ENABLE_NODES = 'Enable all supported nodes after import'

const preview: ClashGroupPreview = {
  nodes: 3,
  unsupported: [
    {
      name: 'US 2',
      type: 'trojan',
      reason: 'This node disabled certificate verification',
    },
  ],
  group_plan: [
    {
      name: 'Streaming',
      source_name: 'Streaming',
      type: 'select',
      kind: 'select',
      members: 2,
      exists: false,
      renamed: false,
      selected: true,
      bound: false,
    },
    {
      name: 'Games',
      source_name: 'Games',
      type: 'select',
      kind: 'select',
      members: 2,
      exists: false,
      renamed: false,
      selected: false,
      bound: false,
    },
    {
      name: 'Existing',
      source_name: 'Existing',
      type: 'select',
      kind: 'select',
      members: 1,
      exists: true,
      renamed: false,
      selected: true,
      bound: true,
    },
  ],
  unsupported_groups: [
    { name: 'Relay', reason: 'Group has no usable members' },
  ],
  catalog: {
    nodes: [
      {
        name: 'HK 1',
        type: 'ss',
        supported: true,
        groups: ['Streaming'],
        mihomo_enabled: true,
      },
      {
        name: 'Landing',
        type: 'ss',
        supported: true,
        groups: [],
        mihomo_enabled: true,
        dialer_proxy: 'Front Group',
      },
    ],
    groups: [],
    providers: [
      {
        name: 'Remote',
        type: 'http',
        override_dialer_proxy: 'Front Group',
        need_upload: false,
        nodes: 4,
      },
      {
        name: 'Local',
        type: 'file',
        need_upload: true,
        nodes: 0,
        skipped:
          'The provider is a local file; import that file as its own subscription',
      },
    ],
  },
}

let controllerUrl: string
let clients: QueryClient[] = []
const onClose = vi.fn()
const onImported = vi.fn()

beforeEach(() => {
  useAuthStore.getState().auth.setBundle({
    access_token: 'synthetic-browser-access',
    token_type: 'Bearer',
    access_expires_at: 2100000000,
    user: { id: 1, username: 'root', role: 100 },
    session: {
      sid: 'clash-import-session',
      current: true,
      login_method: 'password',
      ip: '',
      user_agent: '',
      created_at: 1,
      last_active_at: 1,
      expires_at: 2100000000,
    },
  })
  controllerUrl = 'http://127.0.0.1:9090'
  onClose.mockClear()
  onImported.mockClear()
  vi.spyOn(api, 'get').mockImplementation(async () => ({
    data: {
      success: true,
      data: {
        controller_url: controllerUrl,
        listen_host: 'mihomo',
        port_base: 17890,
        secret_configured: false,
      },
    },
  }))
  vi.spyOn(api, 'post').mockImplementation(async (_url, body) => ({
    data: {
      success: true,
      data: (body as { preview?: boolean }).preview
        ? preview
        : { subscription_id: 3, created: 3, updated: 0, unsupported: [] },
    },
  }))
})

afterEach(() => {
  cleanup()
  clients.forEach((client) => client.clear())
  clients = []
  vi.restoreAllMocks()
})

async function openDialog(subscription?: ProxySubscription) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <ProxySessionProvider identity='1:100:clash-import-session'>
        <ClashImportDialog
          subscription={subscription}
          onClose={onClose}
          onImported={onImported}
        />
      </ProxySessionProvider>
    </QueryClientProvider>
  )
  return {
    user: userEvent.setup(),
    dialog: within(await screen.findByRole('dialog')),
  }
}

type OpenDialog = Awaited<ReturnType<typeof openDialog>>

async function paste({ user, dialog }: OpenDialog, yaml: string) {
  await user.click(dialog.getByLabelText('Paste subscription YAML'))
  await user.paste(yaml)
}

test('the preview shows what is imported, and only the chosen groups are', async () => {
  const opened = await openDialog()
  const { user, dialog } = opened
  expect(dialog.getByRole('button', { name: 'Next' })).toBeDisabled()
  await user.type(dialog.getByLabelText('Name'), 'Synthetic')
  await paste(opened, 'proxies: []')
  expect(api.post).not.toHaveBeenCalled()
  await user.click(dialog.getByRole('button', { name: 'Next' }))

  expect(await dialog.findByText('3 nodes will be imported')).toBeVisible()
  expect(api.post).toHaveBeenCalledTimes(1)
  expect(api.post).toHaveBeenLastCalledWith(
    IMPORT_URL,
    {
      name: 'Synthetic',
      source: 'file',
      data: 'proxies: []',
      preview: true,
    },
    expect.objectContaining({ signal: expect.any(AbortSignal) })
  )
  expect(dialog.getByText('1 nodes are not supported')).toBeVisible()
  expect(
    dialog.getByText(
      'US 2 (trojan): This node disabled certificate verification'
    )
  ).toBeVisible()
  expect(dialog.getByText('Chains via front: 1')).toBeVisible()
  expect(dialog.getByText('Landing (ss): Via Front Group')).toBeVisible()
  expect(dialog.getByText('Remote (http): Via Front Group')).toBeVisible()
  expect(dialog.getByText('4 nodes')).toBeVisible()
  expect(
    dialog.getByText(
      'The provider is a local file; import that file as its own subscription'
    )
  ).toBeVisible()
  expect(dialog.getByText('1 groups are not supported')).toBeVisible()
  expect(dialog.getByText('Relay: Group has no usable members')).toBeVisible()

  // The server keeps an existing group in sync whatever is chosen here.
  const existing = dialog.getByRole('checkbox', { name: 'Sync group Existing' })
  expect(existing).toBeChecked()
  expect(existing).toHaveAttribute('aria-disabled', 'true')
  const streaming = dialog.getByRole('checkbox', {
    name: 'Create group Streaming',
  })
  const games = dialog.getByRole('checkbox', { name: 'Create group Games' })
  expect(streaming).toBeChecked()
  expect(games).not.toBeChecked()
  await user.click(streaming)
  await user.click(games)
  expect(dialog.getByRole('checkbox', { name: ENABLE_NODES })).toBeChecked()

  await user.click(dialog.getByRole('button', { name: 'Import' }))
  await waitFor(() => expect(onImported).toHaveBeenCalledTimes(1))
  expect(api.post).toHaveBeenLastCalledWith(
    IMPORT_URL,
    {
      name: 'Synthetic',
      source: 'file',
      data: 'proxies: []',
      group_selection: ['Games', 'Existing'],
    },
    expect.objectContaining({ signal: expect.any(AbortSignal) })
  )
  expect(onImported).toHaveBeenCalledWith(
    expect.objectContaining({ subscription_id: 3 }),
    true
  )
})

test('a failed preview says why, and going back keeps what was entered', async () => {
  const { user, dialog } = await openDialog()
  await user.type(dialog.getByLabelText('Name'), 'Synthetic')
  await user.click(dialog.getByRole('tab', { name: 'Use a URL' }))
  await user.type(
    dialog.getByLabelText('Source URL'),
    'https://subscription.invalid/synthetic'
  )
  vi.mocked(api.post).mockRejectedValueOnce({
    response: {
      status: 424,
      data: {
        success: false,
        message: 'The subscription server could not be reached',
      },
    },
  })
  await user.click(dialog.getByRole('button', { name: 'Next' }))
  expect(await dialog.findByRole('alert')).toHaveTextContent(
    'The subscription server could not be reached'
  )

  await user.click(dialog.getByRole('button', { name: 'Next' }))
  expect(await dialog.findByText('3 nodes will be imported')).toBeVisible()
  expect(dialog.queryByRole('alert')).not.toBeInTheDocument()
  await user.click(dialog.getByRole('button', { name: 'Back' }))
  expect(dialog.getByLabelText('Name')).toHaveValue('Synthetic')
  expect(dialog.getByLabelText('Source URL')).toHaveValue(
    'https://subscription.invalid/synthetic'
  )
})

test('a file over the size limit is refused without a request', async () => {
  const { user, dialog } = await openDialog()
  await user.type(dialog.getByLabelText('Name'), 'Synthetic')
  await user.upload(
    dialog.getByLabelText('Subscription file'),
    new File(['x'.repeat(5 * 1024 * 1024 + 1)], 'large.yaml', {
      type: 'application/yaml',
    })
  )
  expect(await dialog.findByRole('alert')).toHaveTextContent(
    'The subscription is too large'
  )
  expect(dialog.getByRole('button', { name: 'Next' })).toBeDisabled()

  await user.upload(
    dialog.getByLabelText('Subscription file'),
    new File(['proxies: []'], 'small.yaml', { type: 'application/yaml' })
  )
  expect(await dialog.findByText('small.yaml')).toBeVisible()
  await waitFor(() =>
    expect(dialog.getByRole('button', { name: 'Next' })).toBeEnabled()
  )
  expect(dialog.queryByRole('alert')).not.toBeInTheDocument()
  expect(api.post).not.toHaveBeenCalled()
})

test('an update names its subscription and leaves the node switches alone', async () => {
  const opened = await openDialog({
    id: 3,
    name: 'Synthetic',
    source: 'file',
    node_count: 6,
    groups: [],
    last_fetched_at: 1_700_000_000,
  })
  const { user, dialog } = opened
  expect(screen.getByRole('dialog')).toHaveAccessibleName('Update Synthetic')
  expect(dialog.getByLabelText('Name')).toHaveValue('Synthetic')
  await paste(opened, 'proxies: []')
  await user.click(dialog.getByRole('button', { name: 'Next' }))
  expect(
    await dialog.findByRole('checkbox', { name: ENABLE_NODES })
  ).not.toBeChecked()
  await user.click(dialog.getByRole('button', { name: 'Import' }))
  await waitFor(() =>
    expect(onImported).toHaveBeenCalledWith(expect.anything(), false)
  )
  for (const [, body] of vi.mocked(api.post).mock.calls) {
    expect(body).toMatchObject({ name: 'Synthetic', subscription_id: 3 })
  }
})

test('nodes cannot be enabled with the import while there is no engine', async () => {
  controllerUrl = ''
  const opened = await openDialog()
  const { user, dialog } = opened
  await user.type(dialog.getByLabelText('Name'), 'Synthetic')
  await paste(opened, 'proxies: []')
  await user.click(dialog.getByRole('button', { name: 'Next' }))
  const enable = await dialog.findByRole('checkbox', { name: ENABLE_NODES })
  expect(enable).not.toBeChecked()
  expect(enable).toHaveAttribute('aria-disabled', 'true')
  expect(
    dialog.getByText('Nodes need the cluster engine before they can be used.')
  ).toBeVisible()
  await user.click(dialog.getByRole('button', { name: 'Import' }))
  await waitFor(() =>
    expect(onImported).toHaveBeenCalledWith(expect.anything(), false)
  )
})

test('a running preview can be given up, a running import cannot', async () => {
  const opened = await openDialog()
  const { user, dialog } = opened
  await user.type(dialog.getByLabelText('Name'), 'Synthetic')
  await paste(opened, 'proxies: []')
  const post = vi.mocked(api.post)
  post.mockImplementationOnce(() => new Promise(() => undefined))
  await user.click(dialog.getByRole('button', { name: 'Next' }))
  expect(
    dialog.getByRole('button', { name: 'Building preview...' })
  ).toBeDisabled()
  await user.click(dialog.getByRole('button', { name: 'Cancel' }))
  expect(onClose).toHaveBeenCalledTimes(1)
  cleanup()
  expect(post.mock.calls[0]?.[2]?.signal?.aborted).toBe(true)

  onClose.mockClear()
  const again = await openDialog()
  await again.user.type(again.dialog.getByLabelText('Name'), 'Synthetic')
  await paste(again, 'proxies: []')
  await again.user.click(again.dialog.getByRole('button', { name: 'Next' }))
  await again.dialog.findByText('3 nodes will be imported')
  post.mockImplementationOnce(() => new Promise(() => undefined))
  await again.user.click(again.dialog.getByRole('button', { name: 'Import' }))
  expect(
    await again.dialog.findByRole('button', { name: 'Importing...' })
  ).toBeDisabled()
  await again.user.keyboard('{Escape}')
  expect(onClose).not.toHaveBeenCalled()
})

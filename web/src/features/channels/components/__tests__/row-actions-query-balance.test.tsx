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
  QueryClient,
  QueryClientProvider,
  useQuery,
} from '@tanstack/react-query'
import type { Row } from '@tanstack/react-table'
import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import type { TaskPluginOption } from '../../api'
import { handleToggleChannelHidden } from '../../lib/channel-actions'
import { channelSchema, type Channel, type KeyStatus } from '../../types'
import { ChannelActions } from '../channel-actions'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { DataTableRowActions } from '../data-table-row-actions'
import { MultiKeyManageDialog } from '../dialogs/multi-key-manage-dialog'

const originalAuth = useAuthStore.getState().auth
const pluginOptions: TaskPluginOption[] = [
  { key: 'with-balance', name: 'With balance', models: [], balance: true },
  { key: 'no-balance', name: 'No balance', models: [], balance: false },
]

function KeyManagementHarness(props: {
  channel: Channel
  presentation: 'table' | 'card'
}) {
  const { open, setOpen } = useChannels()
  return (
    <>
      <ChannelActions
        channel={props.channel}
        presentation={props.presentation}
      />
      <MultiKeyManageDialog
        open={open === 'multi-key-manage'}
        onOpenChange={(next) => !next && setOpen(null)}
      />
    </>
  )
}

const singleKeyChannel = channelSchema.parse({
  id: 3,
  name: 'Single channel',
  type: 3,
  base_url: 'https://upstream.example',
  key: 'single-credential-not-for-display',
  status: 1,
  created_time: 1,
  test_time: 0,
  response_time: 0,
  balance_updated_time: 0,
  channel_info: { is_multi_key: false },
})

test.each(['table', 'card'] as const)(
  '%s Hide and Unhide persist visibility without changing enabled state',
  async (presentation) => {
    const channel = channelSchema.parse({
      id: 3,
      name: 'Visibility channel',
      type: 1,
      key: '',
      status: 1,
      created_time: 1,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
      base_url: 'https://example.com',
      hidden: false,
    })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true } })
    const client = new QueryClient()
    const user = userEvent.setup()
    const view = (hidden: boolean) => (
      <QueryClientProvider client={client}>
        <ChannelsProvider>
          <TooltipProvider>
            <ChannelActions
              channel={{ ...channel, hidden }}
              presentation={presentation}
            />
          </TooltipProvider>
        </ChannelsProvider>
      </QueryClientProvider>
    )
    const rendered = render(view(false))
    await user.click(screen.getByRole('button', { name: 'Hide' }))
    await vi.waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/3/hidden',
        { hidden: true },
        expect.anything()
      )
    )
    expect(screen.getByRole('button', { name: 'Disable' })).toBeVisible()
    rendered.rerender(view(true))
    await user.click(screen.getByRole('button', { name: 'Unhide' }))
    await vi.waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/3/hidden',
        { hidden: false },
        expect.anything()
      )
    )
    expect(screen.getByRole('button', { name: 'Disable' })).toBeVisible()
    client.clear()
  }
)

const visibilityQueryKeys = [
  ['playground-channels', 1, 100, true, 'default'],
  ['playground-channel-options', 1, 100, true, 'default', ''],
  ['playground-channel-selected', 1, 100, true, 'default', 3],
  ['usage-log-channel-options', 1, 100, true, ''],
  ['usage-log-channel-label', 1, 100, true, '3'],
  ['fingerprint-channels', '1:100', ''],
  ['fingerprint-channels', '1:100', '3', ''],
  ['fingerprint-channel-selected', '1:100', '3'],
  ['fingerprint-channel', '1:100', '3'],
  ['models', 'channel-priority', 'models', 1, 100, true, true],
  [
    'models',
    'channel-priority',
    'order',
    'model',
    'default',
    1,
    100,
    true,
    true,
  ],
  ['models', 'key-route', 'order', 'model', 'default', 1, 100, true, true],
  ['upstream-channels'],
] as const

function VisibilityCacheConsumer(props: {
  queryKey: readonly unknown[]
  read: (signal: AbortSignal) => Promise<string[]>
}) {
  const query = useQuery({
    queryKey: props.queryKey,
    queryFn: ({ signal }) => props.read(signal),
    staleTime: Infinity,
    retry: false,
  })
  return (
    <output aria-label='Visible channel snapshot'>
      {query.data?.join(',') ?? ''}
    </output>
  )
}

test.each([false, true])(
  'successful visibility toggle from hidden=%s cancels and clears every cached display projection before reuse',
  async (hidden) => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    const pending: Promise<unknown>[] = []
    const signals: AbortSignal[] = []
    const completeOld: Array<(value: string[]) => void> = []
    vi.spyOn(api, 'post').mockResolvedValue({ data: { success: true } })
    const onSuccess = vi.fn()
    try {
      for (const queryKey of visibilityQueryKeys) {
        client.setQueryData(queryKey, ['hidden-channel-label'])
        pending.push(
          client
            .fetchQuery({
              queryKey,
              staleTime: 0,
              queryFn: ({ signal }) => {
                signals.push(signal)
                return new Promise<string[]>((resolve) =>
                  completeOld.push(resolve)
                )
              },
            })
            .catch(() => undefined)
        )
      }
      expect(signals).toHaveLength(visibilityQueryKeys.length)
      await handleToggleChannelHidden(3, hidden, client, onSuccess)
      expect(onSuccess).toHaveBeenCalledTimes(1)
      expect(api.post).toHaveBeenCalledWith(
        '/api/channel/3/hidden',
        { hidden: !hidden },
        expect.anything()
      )
      for (const signal of signals) expect(signal.aborted).toBe(true)
      for (const queryKey of visibilityQueryKeys) {
        expect(client.getQueryData(queryKey)).toBeUndefined()
      }
      for (const complete of completeOld) {
        complete(['late-hidden-channel-label'])
      }
      await Promise.all(pending)
      for (const queryKey of visibilityQueryKeys) {
        expect(client.getQueryData(queryKey)).toBeUndefined()
      }
    } finally {
      client.clear()
      for (const complete of completeOld) complete([])
      await Promise.all(pending)
    }
  }
)

test('Hide clears a mounted selected label before the active refetch resolves and ignores the cancelled old response', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const queryKey = ['usage-log-channel-label', 1, 100, true, '3'] as const
  const unrelated = ['playground-models', 1, 100, true, 'default'] as const
  client.setQueryData(unrelated, ['ordinary-user-model'])
  client.setQueryData(queryKey, ['hidden-channel-label'])
  let completeOld!: (value: string[]) => void
  let completeFresh!: (value: string[]) => void
  const read = vi
    .fn<(signal: AbortSignal) => Promise<string[]>>()
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          completeOld = resolve
        })
    )
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          completeFresh = resolve
        })
    )
  vi.spyOn(api, 'post').mockResolvedValue({ data: { success: true } })
  let refresh: Promise<void> | undefined
  let hide: Promise<void> | undefined
  const view = render(
    <QueryClientProvider client={client}>
      <VisibilityCacheConsumer queryKey={queryKey} read={read} />
    </QueryClientProvider>
  )
  try {
    expect(screen.getByLabelText('Visible channel snapshot')).toHaveTextContent(
      'hidden-channel-label'
    )
    act(() => {
      refresh = client.refetchQueries({ queryKey, exact: true })
    })
    await waitFor(() => expect(completeOld).toBeTypeOf('function'))
    const signal = read.mock.calls[0][0]
    act(() => {
      hide = handleToggleChannelHidden(3, false, client)
    })
    await waitFor(() => expect(completeFresh).toBeTypeOf('function'))
    expect(signal.aborted).toBe(true)
    expect(
      screen.getByLabelText('Visible channel snapshot')
    ).toBeEmptyDOMElement()
    expect(client.getQueryData(unrelated)).toEqual(['ordinary-user-model'])
    await act(async () => {
      completeOld(['late-hidden-channel-label'])
      await refresh
    })
    expect(
      screen.getByLabelText('Visible channel snapshot')
    ).toBeEmptyDOMElement()
    await act(async () => {
      completeFresh(['visible-channel-label'])
      await hide
    })
    expect(await screen.findByText('visible-channel-label')).toBeVisible()
  } finally {
    view.unmount()
    client.clear()
    completeOld?.([])
    completeFresh?.([])
    await Promise.all([refresh, hide])
  }
})

test('a rejected Hide preserves every successful channel display snapshot and does not invoke success', async () => {
  const client = new QueryClient()
  const onSuccess = vi.fn()
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message: 'Visibility change rejected' },
  })
  try {
    for (const queryKey of visibilityQueryKeys) {
      client.setQueryData(queryKey, ['visible-channel-label'])
    }
    await handleToggleChannelHidden(3, false, client, onSuccess)
    expect(onSuccess).not.toHaveBeenCalled()
    for (const queryKey of visibilityQueryKeys) {
      expect(client.getQueryData(queryKey)).toEqual(['visible-channel-label'])
    }
  } finally {
    client.clear()
  }
})

beforeEach(() => {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    },
  })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/task_plugin_options') {
      return { data: { success: true, data: pluginOptions } }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
})

afterEach(() => {
  cleanup()
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
})

test.each(['table', 'card', 'details'] as const)(
  '%s hides both connection test actions for opted-out channels and restores them when disabled',
  async (presentation) => {
    const channel = channelSchema.parse({
      ...singleKeyChannel,
      type: 1,
      setting: JSON.stringify({ no_health_probes: true }),
    })
    const client = new QueryClient()
    const view = (setting: string | null | undefined) => (
      <QueryClientProvider client={client}>
        <ChannelsProvider>
          <TooltipProvider>
            <ChannelActions
              channel={{ ...channel, setting }}
              presentation={presentation}
            />
          </TooltipProvider>
        </ChannelsProvider>
      </QueryClientProvider>
    )
    const user = userEvent.setup()
    const rendered = render(view(channel.setting))
    expect(
      screen.queryByRole('button', { name: 'Test Connection' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Test Channel Connection' })
    ).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Disable' })).toBeVisible()
    if (presentation !== 'details') {
      await user.click(screen.getByRole('button', { name: 'Open menu' }))
      expect(screen.getByRole('menu')).toBeVisible()
      expect(
        screen.queryByRole('menuitem', { name: 'Test Connection' })
      ).not.toBeInTheDocument()
      await user.keyboard('{Escape}')
      await waitFor(() =>
        expect(screen.queryByRole('menu')).not.toBeInTheDocument()
      )
    }

    for (const setting of ['{"no_health_probes":false}', undefined]) {
      rendered.rerender(view(setting))
      expect(
        screen.getByRole('button', { name: 'Test Connection' })
      ).toBeVisible()
      if (presentation !== 'table') {
        expect(
          screen.getByRole('button', { name: 'Test Channel Connection' })
        ).toBeVisible()
      }
      if (presentation !== 'details') {
        await user.click(screen.getByRole('button', { name: 'Open menu' }))
        expect(
          await screen.findByRole('menuitem', { name: 'Test Connection' })
        ).toBeVisible()
        await user.keyboard('{Escape}')
        await waitFor(() =>
          expect(screen.queryByRole('menu')).not.toBeInTheDocument()
        )
      }
    }
    client.clear()
  }
)

test.each([
  { name: 'a built-in channel', type: 1, plugin: '', shown: true },
  {
    name: 'a plugin that reports one',
    type: 61,
    plugin: 'with-balance',
    shown: true,
  },
  {
    name: 'a plugin that does not',
    type: 61,
    plugin: 'no-balance',
    shown: false,
  },
  {
    // Without the bind permission the plugin is unknown; the server answers.
    name: 'a plugin, to an admin who cannot read plugins',
    type: 61,
    plugin: 'no-balance',
    admin: true,
    shown: true,
  },
])(
  '"Query Balance" follows whether $name can report a balance',
  async (item: {
    type: number
    plugin: string
    shown: boolean
    admin?: boolean
  }) => {
    if (item.admin) {
      useAuthStore.setState({
        auth: {
          ...originalAuth,
          user: {
            id: 2,
            username: 'admin',
            role: ROLE.ADMIN,
            // The Senior Admin preset over channel operations.
            permissions: {
              admin_permissions: {
                channel: {
                  read: true,
                  operate: true,
                  write: true,
                  sensitive_write: true,
                  delete: true,
                },
              },
            },
          },
        },
      })
    }
    const channel: Channel = channelSchema.parse({
      id: 3,
      name: 'Channel',
      type: item.type,
      key: '',
      status: 1,
      created_time: 1,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
      setting: item.plugin
        ? JSON.stringify({ task_plugin_key: item.plugin })
        : '',
    })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <TooltipProvider>
            <DataTableRowActions row={{ original: channel } as Row<Channel>} />
          </TooltipProvider>
        </ChannelsProvider>
      </QueryClientProvider>
    )
    if (item.plugin && !item.admin) {
      await vi.waitFor(() =>
        expect(api.get).toHaveBeenCalledWith('/api/task_plugin_options')
      )
    }

    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    expect(
      await screen.findByRole('menuitem', { name: 'Test Connection' })
    ).toBeVisible()
    if (item.shown) {
      expect(
        await screen.findByRole('menuitem', { name: 'Query Balance' })
      ).toBeVisible()
    } else {
      expect(
        screen.queryByRole('menuitem', { name: 'Query Balance' })
      ).not.toBeInTheDocument()
    }
    if (item.admin) {
      expect(api.get).not.toHaveBeenCalledWith('/api/task_plugin_options')
    }
  }
)

test.each([
  { provider: 'Codex', type: 57, settings: '{}', write: true },
  {
    provider: 'Vertex API key',
    type: 41,
    settings: '{"vertex_key_type":"api_key"}',
    write: true,
  },
  { provider: 'task plugin', type: 61, settings: '{}', write: true },
  { provider: 'Azure without write', type: 3, settings: '{}', write: false },
])(
  '$provider opens Name management from its row action, saves and reloads without allocation or protocol access',
  async (item) => {
    useAuthStore.getState().auth.setUser({
      id: 2,
      username: 'name-operator',
      role: ROLE.ADMIN,
      permissions: {
        admin_permissions: {
          channel: {
            read: true,
            operate: true,
            sensitive_write: true,
            write: item.write,
          },
        },
      },
    })
    let allocation: KeyStatus = {
      id: '9007199254740995',
      rev: 4,
      index: 0,
      status: 1,
      name: 'Original account',
      remark: 'Keep allocation note',
    }
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const request = body as { action: string; name: string }
        if (request.action === 'get_key_status') {
          return {
            data: {
              success: true,
              data: {
                keys: [{ ...allocation }],
                revision: (allocation.rev ?? 4) + 6,
                total: 1,
              },
            },
          }
        }
        if (request.action !== 'set_key_configuration') {
          throw new Error(`Unexpected action ${request.action}`)
        }
        allocation = { ...allocation, name: request.name, rev: 5 }
        return {
          data: {
            success: true,
            data: {
              key_entry_id: allocation.id,
              rev: allocation.rev,
              revision: 11,
              name: allocation.name,
              channel_models: [],
            },
          },
        }
      })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <TooltipProvider>
            <KeyManagementHarness
              channel={{
                ...singleKeyChannel,
                type: item.type,
                settings: item.settings,
                key:
                  item.type === 57
                    ? '{"access_token":"single-credential-not-for-display","account_id":"fixture-account"}'
                    : singleKeyChannel.key,
                setting:
                  item.type === 61 ? '{"task_plugin_key":"no-balance"}' : '',
              }}
              presentation={item.type === 41 ? 'card' : 'table'}
            />
          </TooltipProvider>
        </ChannelsProvider>
      </QueryClientProvider>
    )
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    expect(
      screen.queryByRole('menuitem', { name: 'Add allocation' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('menuitem', { name: 'Manage Keys' }))
    let manager = await screen.findByRole('dialog', {
      name: 'Multi-Key Management',
    })
    expect(await within(manager).findByText('Original account')).toBeVisible()
    expect(manager).not.toHaveTextContent(singleKeyChannel.key)
    expect(within(manager).queryByLabelText('Upstream Key')).toBeNull()
    expect(within(manager).queryByRole('combobox')).toBeNull()
    expect(
      within(manager).queryByRole('button', { name: /^Add$/ })
    ).not.toBeInTheDocument()
    await user.click(within(manager).getByRole('button', { name: 'Edit' }))
    const editor = await screen.findByRole('dialog', { name: 'Edit Key' })
    await user.clear(within(editor).getByRole('textbox', { name: 'Name' }))
    await user.type(
      within(editor).getByRole('textbox', { name: 'Name' }),
      'Renamed account'
    )
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/multi_key/manage',
        expect.objectContaining({
          channel_id: 3,
          action: 'set_key_configuration',
          key_entry_id: '9007199254740995',
          expected_rev: 4,
          name: 'Renamed account',
        }),
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Key' })
      ).not.toBeInTheDocument()
    )
    expect(await within(manager).findByText('Renamed account')).toBeVisible()
    expect(
      post.mock.calls.filter(
        ([, body]) => (body as { action: string }).action !== 'get_key_status'
      )
    ).toHaveLength(1)
    await user.click(within(manager).getByRole('button', { name: /^Close$/ }))
    await waitFor(() => expect(manager).not.toBeInTheDocument())
    post.mockClear()
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(screen.getByRole('menuitem', { name: 'Manage Keys' }))
    manager = await screen.findByRole('dialog', {
      name: 'Multi-Key Management',
    })
    expect(await within(manager).findByText('Renamed account')).toBeVisible()
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({ channel_id: 3, action: 'get_key_status' }),
      expect.anything()
    )
    await user.click(within(manager).getByRole('button', { name: 'Edit' }))
    expect(await screen.findByRole('textbox', { name: 'Name' })).toHaveValue(
      'Renamed account'
    )
    expect(allocation).toMatchObject({
      id: '9007199254740995',
      rev: 5,
      remark: 'Keep allocation note',
    })
    expect(
      post.mock.calls.every(
        ([, body]) => (body as { action: string }).action === 'get_key_status'
      )
    ).toBe(true)
    expect(put).not.toHaveBeenCalled()
  }
)

test.each([
  { type: 57, operate: false, sensitive: true, shown: false },
  { type: 57, operate: true, sensitive: false, shown: false },
  { type: 3, operate: false, sensitive: true, shown: false },
  { type: 3, operate: true, sensitive: false, shown: false },
  { type: 1, operate: true, sensitive: false, shown: true },
])(
  'single-Key provider $type with operate $operate and sensitive $sensitive keeps its Name permission boundary',
  async (item) => {
    useAuthStore.getState().auth.setUser({
      id: 2,
      username: 'limited-operator',
      role: ROLE.ADMIN,
      permissions: {
        admin_permissions: {
          channel: {
            read: true,
            operate: item.operate,
            sensitive_write: item.sensitive,
            write: true,
          },
        },
      },
    })
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: {
          keys: [
            { id: '31', rev: 2, index: 0, status: 1, name: 'Read-only name' },
          ],
          revision: 3,
          total: 1,
        },
      },
    })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <TooltipProvider>
            <KeyManagementHarness
              channel={{ ...singleKeyChannel, type: item.type }}
              presentation='table'
            />
          </TooltipProvider>
        </ChannelsProvider>
      </QueryClientProvider>
    )
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    expect(
      screen.queryByRole('menuitem', { name: 'Add allocation' })
    ).not.toBeInTheDocument()
    if (!item.shown) {
      expect(
        screen.queryByRole('menuitem', { name: 'Manage Keys' })
      ).not.toBeInTheDocument()
      expect(post).not.toHaveBeenCalled()
      return
    }
    await user.click(screen.getByRole('menuitem', { name: 'Manage Keys' }))
    const manager = await screen.findByRole('dialog', {
      name: 'Multi-Key Management',
    })
    expect(await within(manager).findByText('Read-only name')).toBeVisible()
    const edit = within(manager).getByRole('button', { name: 'Edit' })
    expect(edit).toBeDisabled()
    expect(within(manager).queryByRole('combobox')).toBeNull()
    expect(within(manager).queryByLabelText('Upstream Key')).toBeNull()
    expect(
      within(manager).queryByRole('button', { name: /^Add$/ })
    ).not.toBeInTheDocument()
    await user.click(edit)
    expect(screen.queryByRole('dialog', { name: 'Edit Key' })).toBeNull()
    expect(
      post.mock.calls.every(
        ([, body]) => (body as { action: string }).action === 'get_key_status'
      )
    ).toBe(true)
  }
)

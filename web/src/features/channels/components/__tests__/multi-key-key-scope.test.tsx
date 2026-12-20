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
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterContextProvider,
} from '@tanstack/react-router'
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
import { createInstance } from 'i18next'
import { useEffect, useState } from 'react'
import { I18nextProvider } from 'react-i18next'
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import type { Channel, ChannelBudgetView, KeyStatus } from '../../types'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { MultiKeyManageDialog } from '../dialogs/multi-key-manage-dialog'
import { MultiKeyModelsEditor } from '../dialogs/multi-key-models-editor'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

const originalAuth = useAuthStore.getState().auth
let client: QueryClient

const channel: Channel = {
  id: 7,
  type: 1,
  key: '',
  status: 1,
  name: 'multi',
  created_time: 0,
  test_time: 0,
  response_time: 0,
  other: '',
  balance: 0,
  balance_updated_time: 0,
  models: 'model-a,model-b',
  group: 'default',
  used_quota: 0,
  other_info: '',
  remark: '',
  max_input_tokens: 0,
  channel_info: {
    is_multi_key: true,
    multi_key_size: 2,
    multi_key_polling_index: 0,
    multi_key_mode: 'random',
  },
  settings: '{}',
}

function keyStatus(overrides: Partial<KeyStatus>): KeyStatus {
  return { index: 0, status: 1, scope_mode: 'all', ...overrides }
}

function DialogHarness(props: { channel?: Channel }) {
  const [router] = useState(() =>
    createRouter({
      routeTree: createRootRoute(),
      history: createMemoryHistory({ initialEntries: ['/'] }),
    })
  )
  return (
    <QueryClientProvider client={client}>
      <RouterContextProvider router={router}>
        <ChannelsProvider>
          <OpenWithRow channel={props.channel ?? channel} />
        </ChannelsProvider>
      </RouterContextProvider>
    </QueryClientProvider>
  )
}

function OpenWithRow(props: { channel: Channel }) {
  const { setCurrentRow } = useChannels()
  useEffect(() => {
    setCurrentRow(props.channel)
  }, [props.channel, setCurrentRow])
  return <MultiKeyManageDialog open onOpenChange={() => {}} />
}

function mockKeyStatus(keys: KeyStatus[], revision?: number) {
  return vi.spyOn(api, 'post').mockImplementation(async (url, body) => {
    if (url === '/api/channel/multi_key/manage') {
      const request = (body ?? {}) as { action?: string; key_entry_id?: string }
      if (request.action === 'set_key_configuration') {
        const key = keys.find((item) => item.id === request.key_entry_id)
        return {
          data: {
            success: true,
            data: {
              revision: (revision ?? 10) + 1,
              key_entry_id: key?.id ?? request.key_entry_id,
              rev: (key?.rev ?? 1) + 1,
              channel_models: [],
            },
          },
        }
      }
      return {
        data: {
          success: true,
          data: {
            keys,
            revision: revision ?? 10,
            total: keys.length,
            page: 1,
            page_size: 10,
            total_pages: 1,
            enabled_count: keys.length,
            manual_disabled_count: 0,
            auto_disabled_count: 0,
          },
        },
      }
    }
    return { data: { success: true } }
  })
}

/** Only the configuration writes (single Save) ignore the list polling calls. */
function configurationCalls(post: { mock: { calls: unknown[][] } }) {
  return post.mock.calls.filter(
    ([, body]) =>
      (body as { action?: string }).action === 'set_key_configuration'
  )
}

beforeEach(() => {
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    },
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
})

async function renderDialog(
  keys: KeyStatus[],
  currentChannel = channel,
  revision?: number
) {
  const post = mockKeyStatus(keys, revision)
  render(
    <I18nextProvider i18n={i18n}>
      <DialogHarness channel={currentChannel} />
    </I18nextProvider>
  )
  await screen.findByText('Allowed Models')
  return post
}

async function selectKeyMenuAction(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
  row?: HTMLElement
): Promise<void> {
  const trigger = row
    ? within(row).getByRole('button', { name: 'Open menu' })
    : screen.getByRole('button', { name: 'Open menu' })
  await user.click(trigger)
  await user.click(await screen.findByRole('menuitem', { name }))
}

test('stable duplicate allocations submit the selected ID and separate CAS revisions', async () => {
  const quota: ChannelBudgetView = {
    scope_type: 'key',
    scope_id: '9007199254740995',
    channel_id: 7,
    ledger_enabled: true,
    enabled: true,
    limit_quota: 1000,
    period_used_quota: 30,
    lifetime_used_quota: 50,
    reserved_quota: 10,
    remaining_quota: 960,
    config_version: 8,
    reset_epoch: 2,
    accounting_started_at: 1,
  }
  const keys = [
    keyStatus({
      id: '9007199254740993',
      rev: 2,
      index: 0,
      key_preview: 'same…key',
      quota,
    }),
    keyStatus({
      id: '9007199254740995',
      rev: 4,
      index: 1,
      key_preview: 'same…key',
      user_id: 12,
      quota,
    }),
  ]
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const action = (body as { action: string }).action
    if (action !== 'get_key_status') return { data: { success: true } }
    return {
      data: {
        success: true,
        data: {
          keys,
          revision: 10,
          total: 2,
          page: 1,
          page_size: 10,
          total_pages: 1,
          enabled_count: 2,
        },
      },
    }
  })
  render(
    <I18nextProvider i18n={i18n}>
      <DialogHarness />
    </I18nextProvider>
  )
  const user = userEvent.setup()
  const row = (await screen.findByText('9007199254740995')).closest('tr')
  expect(row).not.toBeNull()
  await user.click(
    within(row as HTMLElement).getByRole('button', { name: 'Set Quota' })
  )
  const input = screen.getByRole('textbox', {
    name: 'Local limit (site quota units)',
  })
  await user.clear(input)
  await user.type(input, '2000')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        action: 'set_key_quota',
        key_entry_id: '9007199254740995',
        expected_rev: 4,
        expected_config_version: 8,
        limit_quota: 2000,
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
  expect(
    post.mock.calls.some(
      ([, body]) =>
        (body as Record<string, unknown>).action === 'set_key_quota' &&
        (body as Record<string, unknown>).key_index !== undefined
    )
  ).toBe(false)
})

test('dedup apply submits only the explicitly confirmed server preview token', async () => {
  const preview = {
    preview_token: 'reviewed-plan',
    revision: 19,
    groups: [
      {
        survivor_id: '101',
        entry_ids: ['101', '102'],
        merged_period_used: 25,
        merged_lifetime_used: 70,
        limit_quota: 100,
        skipped: [
          { id: '103', reason: 'Key allocation has active requests or tasks' },
        ],
      },
    ],
  }
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const params = body as { action: string; apply?: boolean }
    if (params.action === 'deduplicate_keys') {
      return {
        data: {
          success: true,
          data: params.apply
            ? { ...preview, applied: true, merged_groups: 1 }
            : preview,
        },
      }
    }
    return {
      data: {
        success: true,
        data: {
          keys: [
            keyStatus({
              id: '101',
              rev: 2,
              quota: { ledger_enabled: true } as ChannelBudgetView,
            }),
          ],
          revision: 19,
          total: 1,
          page: 1,
          page_size: 10,
          total_pages: 1,
          enabled_count: 1,
        },
      },
    }
  })
  render(
    <I18nextProvider i18n={i18n}>
      <DialogHarness />
    </I18nextProvider>
  )
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('button', { name: 'Deduplicate Keys' })
  )
  expect(await screen.findByText('103')).toBeVisible()
  expect(
    post.mock.calls.filter(
      ([, body]) => (body as { apply?: boolean }).apply === true
    )
  ).toHaveLength(0)
  await user.click(
    screen.getByRole('button', { name: 'Merge equivalent keys' })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        action: 'deduplicate_keys',
        apply: true,
        preview_token: 'reviewed-plan',
        expected_revision: 19,
      }),
      expect.anything()
    )
  )
})

test('inactive allocation ledger permits append and budget inspection but keeps reset and dedup unavailable', async () => {
  await renderDialog(
    [
      keyStatus({
        id: '1001',
        rev: 1,
        quota: {
          ledger_enabled: false,
          enabled: true,
          period_used_quota: 30,
        } as ChannelBudgetView,
      }),
    ],
    channel,
    10
  )
  expect(screen.getByRole('button', { name: 'Set Quota' })).toBeEnabled()
  expect(
    screen.getByRole('button', { name: 'Reset used amount' })
  ).toHaveAttribute('aria-disabled', 'true')
  expect(screen.getByRole('button', { name: 'Add key' })).toBeEnabled()
  expect(
    screen.getByRole('button', { name: 'Deduplicate Keys' })
  ).toBeDisabled()
  expect(screen.getByText('Not enabled')).toBeVisible()
  expect(
    screen.getByText('Channel budget accounting is not enabled')
  ).toBeVisible()
})

test('a permitted administrator can append a distinct static credential with the ledger disabled and refresh the allocations', async () => {
  useAuthStore.getState().auth.setUser({
    id: 2,
    username: 'operator',
    role: ROLE.ADMIN,
    permissions: {
      admin_permissions: {
        channel: { operate: true, write: true, sensitive_write: true },
      },
    },
  })
  const original = keyStatus({
    id: '1001',
    rev: 2,
    key_preview: 'sk-orig...inal',
    quota: { ledger_enabled: false } as ChannelBudgetView,
  })
  const added = keyStatus({
    id: '1002',
    rev: 1,
    index: 1,
    key_preview: 'sk-dist...inct',
    quota: { ledger_enabled: false } as ChannelBudgetView,
  })
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true },
  })
  const post = await renderDialog([original], channel, 10)
  post.mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        keys: [original, added],
        revision: 11,
        total: 2,
        page: 1,
        page_size: 10,
        total_pages: 1,
        enabled_count: 2,
      },
    },
  })
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Add key' }))
  const confirm = await screen.findByRole('alertdialog', {
    name: 'Add key',
  })
  const input = within(confirm).getByLabelText('Upstream Key')
  expect(input).toHaveAttribute('type', 'password')
  expect(
    within(confirm).getByRole('button', { name: 'Add key' })
  ).toBeDisabled()
  await user.type(input, '  distinct-static-key  ')
  expect(put).not.toHaveBeenCalled()
  await user.click(within(confirm).getByRole('button', { name: 'Add key' }))

  await waitFor(() =>
    expect(
      screen.queryByRole('alertdialog', { name: 'Add key' })
    ).not.toBeInTheDocument()
  )
  const manager = screen.getByRole('dialog', {
    name: /Multi-Key Management.*multi/,
  })
  expect(await within(manager).findByText('1002')).toBeVisible()
  expect(within(manager).getByText('1001')).toBeVisible()
  expect(within(manager).getByText('sk-dist...inct')).toBeVisible()
  expect(screen.queryByLabelText('Upstream Key')).not.toBeInTheDocument()
  expect(put).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/',
    {
      id: 7,
      key: 'distinct-static-key',
      key_mode: 'append',
      to_multi_key: undefined,
      expected_revision: 10,
    },
    expect.objectContaining({ singleUseAuthorization: true })
  )
  expect(post).toHaveBeenCalledTimes(2)
})

test.each(['operate', 'write', 'sensitive_write'] as const)(
  'missing channel.%s permission prevents opening the append dialog',
  async (permission) => {
    useAuthStore.getState().auth.setUser({
      id: 2,
      username: 'operator',
      role: ROLE.ADMIN,
      permissions: {
        admin_permissions: {
          channel: {
            operate: true,
            write: true,
            sensitive_write: true,
            [permission]: false,
          },
        },
      },
    })
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true },
    })
    await renderDialog([keyStatus({ id: '1001', rev: 1 })], channel, 10)
    expect(
      screen.queryByRole('button', { name: 'Add key' })
    ).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Upstream Key')).not.toBeInTheDocument()
    expect(put).not.toHaveBeenCalled()
  }
)

test.each([
  { provider: 'Codex', type: 57, settings: '{}' },
  {
    provider: 'Vertex API key',
    type: 41,
    settings: '{"vertex_key_type":"api_key"}',
  },
  { provider: 'task plugin', type: 61, settings: '{}' },
])(
  '$provider credentials cannot use the static append shortcut',
  async ({ type, settings }) => {
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true },
    })
    await renderDialog(
      [keyStatus({ id: '1001', rev: 1 })],
      { ...channel, type, settings },
      10
    )
    expect(
      screen.queryByRole('button', { name: 'Add key' })
    ).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Upstream Key')).not.toBeInTheDocument()
    expect(put).not.toHaveBeenCalled()
  }
)

test.each(['application failure', 'request rejection'])(
  'append %s keeps the password and confirmation open without retrying',
  async (outcome) => {
    const put = vi.spyOn(api, 'put')
    if (outcome === 'application failure') {
      put.mockResolvedValue({
        data: { success: false, message: 'Append unavailable' },
      })
    } else {
      put.mockRejectedValue(new Error('Connection unavailable'))
    }
    const post = await renderDialog(
      [
        keyStatus({
          id: '1001',
          rev: 2,
          quota: { ledger_enabled: false } as ChannelBudgetView,
        }),
      ],
      channel,
      10
    )
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Add key' }))
    const confirm = await screen.findByRole('alertdialog', {
      name: 'Add key',
    })
    const input = within(confirm).getByLabelText('Upstream Key')
    await user.type(input, 'distinct-static-key')
    await user.click(within(confirm).getByRole('button', { name: 'Add key' }))

    await waitFor(() => {
      expect(put).toHaveBeenCalledExactlyOnceWith(
        '/api/channel/',
        {
          id: 7,
          key: 'distinct-static-key',
          key_mode: 'append',
          to_multi_key: undefined,
          expected_revision: 10,
        },
        expect.objectContaining({ singleUseAuthorization: true })
      )
      expect(
        within(confirm).getByRole('button', { name: 'Add key' })
      ).toBeEnabled()
    })
    expect(confirm).toBeVisible()
    expect(input).toHaveAttribute('type', 'password')
    expect(input).toHaveValue('distinct-static-key')
    expect(input).toBeEnabled()
    await user.type(input, '-edited')
    expect(input).toHaveValue('distinct-static-key-edited')
    expect(put).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledTimes(1)
  }
)

test('an append revision conflict closes confirmation and reloads without replaying the write', async () => {
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: false, error_code: 'channel_key_revision_conflict' },
  })
  const post = await renderDialog(
    [keyStatus({ id: '1001', rev: 2 })],
    channel,
    10
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Add key' }))
  const confirm = await screen.findByRole('alertdialog', {
    name: 'Add key',
  })
  await user.type(within(confirm).getByLabelText('Upstream Key'), 'new-key')
  await user.click(within(confirm).getByRole('button', { name: 'Add key' }))

  await waitFor(() =>
    expect(
      screen.queryByRole('alertdialog', { name: 'Add key' })
    ).not.toBeInTheDocument()
  )
  expect(await screen.findByText('1001')).toBeVisible()
  expect(post).toHaveBeenCalledTimes(2)
  expect(put).toHaveBeenCalledTimes(1)
  await user.click(screen.getByRole('button', { name: 'Add key' }))
  expect(await screen.findByLabelText('Upstream Key')).toHaveValue('')
  expect(screen.getByRole('button', { name: 'Add key' })).toBeDisabled()
  expect(put).toHaveBeenCalledTimes(1)
})

test('appending the original key to a single static channel preserves both allocation IDs', async () => {
  const single = {
    ...channel,
    channel_info: {
      ...channel.channel_info,
      is_multi_key: false,
      key_entry_revision: 6,
    },
  }
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { ledger_enabled: true } },
  })
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true, data: { id: channel.id, name: '' } },
  })
  const post = mockKeyStatus([
    keyStatus({ id: '9007199254740993', rev: 1, key_preview: 'tes…key' }),
    keyStatus({
      id: '9007199254740995',
      index: 1,
      rev: 1,
      key_preview: 'tes…key',
    }),
  ])
  post.mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        keys: [
          keyStatus({ id: '9007199254740993', rev: 1, key_preview: 'tes…key' }),
        ],
        revision: 6,
        total: 1,
        page: 1,
        page_size: 10,
        total_pages: 1,
        enabled_count: 1,
      },
    },
  })
  render(
    <I18nextProvider i18n={i18n}>
      <DialogHarness channel={single} />
    </I18nextProvider>
  )
  const user = userEvent.setup()
  const input = await screen.findByLabelText('Upstream Key')
  expect(input).toHaveAttribute('type', 'password')
  expect(post).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({ channel_id: 7, action: 'get_key_status' }),
    expect.anything()
  )
  await user.type(input, 'test-static-key')
  await user.click(screen.getByRole('button', { name: 'Add key' }))
  const manager = await screen.findByRole('dialog', {
    name: /Multi-Key Management.*multi/,
  })
  expect(await within(manager).findByText('9007199254740993')).toBeVisible()
  expect(within(manager).getByText('9007199254740995')).toBeVisible()
  expect(screen.queryByLabelText('Upstream Key')).not.toBeInTheDocument()
  expect(put).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/',
    {
      id: 7,
      key: 'test-static-key',
      key_mode: 'append',
      to_multi_key: true,
      expected_revision: 6,
    },
    expect.objectContaining({ singleUseAuthorization: true })
  )
})

test('a single static channel converts to multiple allocations without requesting budget data when the ledger is disabled', async () => {
  const single = {
    ...channel,
    channel_info: {
      ...channel.channel_info,
      is_multi_key: false,
      key_entry_revision: 6,
    },
  }
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { ledger_enabled: false } },
  })
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true },
  })
  const post = mockKeyStatus(
    [
      keyStatus({
        id: '1001',
        rev: 1,
        key_preview: 'sk-orig...inal',
        quota: { ledger_enabled: false } as ChannelBudgetView,
      }),
      keyStatus({
        id: '1002',
        rev: 1,
        index: 1,
        key_preview: 'sk-dist...inct',
        quota: { ledger_enabled: false } as ChannelBudgetView,
      }),
    ],
    7
  )
  post.mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        keys: [
          keyStatus({
            id: '1001',
            rev: 1,
            quota: { ledger_enabled: false } as ChannelBudgetView,
          }),
        ],
        revision: 6,
        quota_supported: false,
        total: 1,
        page: 1,
        page_size: 10,
        total_pages: 1,
        enabled_count: 1,
      },
    },
  })
  render(
    <I18nextProvider i18n={i18n}>
      <DialogHarness channel={single} />
    </I18nextProvider>
  )
  const user = userEvent.setup()
  const input = await screen.findByLabelText('Upstream Key')
  expect(input).toHaveAttribute('type', 'password')
  expect(input).toBeEnabled()
  expect(post).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({ channel_id: 7, action: 'get_key_status' }),
    expect.anything()
  )
  await user.type(input, 'distinct-static-key')
  await user.click(screen.getByRole('button', { name: 'Add key' }))

  const manager = await screen.findByRole('dialog', {
    name: /Multi-Key Management.*multi/,
  })
  expect(await within(manager).findByText('1001')).toBeVisible()
  expect(within(manager).getByText('1002')).toBeVisible()
  expect(screen.queryByLabelText('Upstream Key')).not.toBeInTheDocument()
  expect(put).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/',
    {
      id: 7,
      key: 'distinct-static-key',
      key_mode: 'append',
      to_multi_key: true,
      expected_revision: 6,
    },
    expect.objectContaining({ singleUseAuthorization: true })
  )
  expect(post).toHaveBeenCalledTimes(2)
  for (const [, payload] of post.mock.calls) {
    expect(payload).toEqual(
      expect.objectContaining({ action: 'get_key_status' })
    )
  }
  expect(get).not.toHaveBeenCalled()
})

test.each(['all', 'allowlist', undefined] as const)(
  'a saved list with %s scope stays limited to its own models after the channel catalog grows',
  async (scopeMode) => {
    const savedModels = ['model-a', 'model-b']
    const post = await renderDialog(
      [
        keyStatus({
          id: '1001',
          rev: 3,
          scope_mode: scopeMode,
          models: savedModels,
        }),
      ],
      { ...channel, models: 'model-a,model-b,channel-only' },
      10
    )
    const user = userEvent.setup()
    const summary = screen.getByRole('button', {
      name: 'View models for Key 1001',
    })
    expect(summary).toHaveTextContent('model-a, model-b')
    expect(summary).not.toHaveTextContent('All models')
    await user.click(summary)
    const details = screen.getByRole('dialog', { name: 'Allowed Models' })
    expect(
      within(details)
        .getAllByRole('listitem')
        .map((item) => item.querySelector('span')?.textContent)
    ).toEqual(savedModels)
    expect(within(details).queryByText('channel-only')).not.toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(details).not.toBeInTheDocument())

    await selectKeyMenuAction(user, 'Edit')
    const editor = screen.getByRole('dialog', { name: 'Edit Key' })
    expect(
      within(editor).getByRole('switch', { name: 'All models' })
    ).not.toBeChecked()
    expect(
      [...editor.querySelectorAll('[data-slot="combobox-chip"]')].map(
        (chip) => chip.textContent
      )
    ).toEqual(savedModels)
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(configurationCalls(post)).toHaveLength(1))
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        action: 'set_key_configuration',
        key_entry_id: '1001',
        expected_rev: 3,
        scope_mode: 'allowlist',
        models: savedModels,
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  }
)

test('selecting every offered model saves an allowlist until the administrator explicitly enables All models', async () => {
  const save = vi.fn()
  render(
    <I18nextProvider i18n={i18n}>
      <MultiKeyModelsEditor
        channelId={7}
        keyIndex={0}
        initialScopeMode='allowlist'
        initialModels={[]}
        channelModels={['model-a', 'model-b']}
        isSaving={false}
        onCancel={() => {}}
        onConflict={() => {}}
        onSave={save}
      />
    </I18nextProvider>
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Fetch from channel' }))
  await user.click(screen.getByRole('combobox', { name: 'Select models' }))
  await user.click(await screen.findByRole('option', { name: 'model-a' }))
  await user.click(screen.getByRole('option', { name: 'model-b' }))
  await user.keyboard('{Escape}')
  expect(screen.getByRole('switch', { name: 'All models' })).not.toBeChecked()
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(save).toHaveBeenLastCalledWith(['model-a', 'model-b'], 'allowlist')

  await user.click(screen.getByRole('switch', { name: 'All models' }))
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(save).toHaveBeenLastCalledWith([], 'all')
})

test('Key model JSON edits round-trip and save the byte-identical picker array and stable scope payload', async () => {
  const payloads: unknown[] = []
  for (const mode of ['picker', 'json']) {
    const post = await renderDialog([
      keyStatus({
        id: '9007199254740995',
        rev: 4,
        index: 1,
        scope_mode: 'allowlist',
        models: ['model-b'],
      }),
    ])
    const user = userEvent.setup()
    await selectKeyMenuAction(user, 'Edit')
    const editor = within(screen.getByRole('dialog', { name: 'Edit Key' }))
    expect(editor.getByRole('tab', { name: 'Picker' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    if (mode === 'picker') {
      await user.click(
        editor.getByRole('button', { name: 'Fetch from channel' })
      )
      const input = editor.getByRole('combobox', { name: 'Select models' })
      await user.click(input)
      await user.click(screen.getByRole('option', { name: 'model-a' }))
      if (input.getAttribute('aria-expanded') === 'true') {
        await user.keyboard('{Escape}')
      }
    } else {
      await user.click(editor.getByRole('tab', { name: 'JSON' }))
      const json = editor.getByRole('textbox', { name: 'Models' })
      expect(json).toHaveValue('[\n  "model-b"\n]')
      fireEvent.input(json, {
        target: { value: '["model-b", "model-a"]' },
      })
      await user.click(editor.getByRole('tab', { name: 'Picker' }))
      expect(editor.getByRole('button', { name: 'model-b' })).toBeVisible()
      expect(editor.getByRole('button', { name: 'model-a' })).toBeVisible()
      await user.click(editor.getByRole('tab', { name: 'JSON' }))
      expect(editor.getByRole('textbox', { name: 'Models' })).toHaveValue(
        '[\n  "model-b",\n  "model-a"\n]'
      )
    }
    expect(editor.getByRole('switch', { name: 'All models' })).not.toBeChecked()
    await user.click(editor.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(configurationCalls(post)).toHaveLength(1))
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'set_key_configuration',
        key_entry_id: '9007199254740995',
        expected_rev: 4,
        scope_mode: 'allowlist',
        models: ['model-b', 'model-a'],
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
    const writes = configurationCalls(post)
    payloads.push(writes[0][1])
    cleanup()
    client.clear()
    vi.restoreAllMocks()
  }
  expect(payloads[1]).toEqual(payloads[0])
  expect(JSON.stringify(payloads[1])).toBe(JSON.stringify(payloads[0]))
})

test.each(['all', 'allowlist'] as const)(
  'toggling JSON and Picker without editing preserves the empty %s Key scope',
  async (scopeMode) => {
    const post = await renderDialog([
      keyStatus({
        id: '9007199254740995',
        rev: 4,
        index: 1,
        scope_mode: scopeMode,
        models: [],
      }),
    ])
    const user = userEvent.setup()
    await selectKeyMenuAction(user, 'Edit')
    const editor = within(screen.getByRole('dialog', { name: 'Edit Key' }))
    await user.click(editor.getByRole('tab', { name: 'JSON' }))
    expect(editor.getByRole('textbox', { name: 'Models' })).toHaveValue('[]')
    await user.click(editor.getByRole('tab', { name: 'Picker' }))
    expect(editor.getByRole('switch', { name: 'All models' })).toHaveAttribute(
      'aria-checked',
      String(scopeMode === 'all')
    )
    await user.click(editor.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(configurationCalls(post)).toHaveLength(1))
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        action: 'set_key_configuration',
        key_entry_id: '9007199254740995',
        expected_rev: 4,
        scope_mode: scopeMode,
        models: [],
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  }
)

test('invalid Key model JSON blocks Save until a valid empty array restores the explicit allowlist', async () => {
  const post = await renderDialog([
    keyStatus({
      id: '9007199254740995',
      rev: 4,
      index: 1,
      scope_mode: 'allowlist',
      models: ['model-a'],
    }),
  ])
  const user = userEvent.setup()
  await selectKeyMenuAction(user, 'Edit')
  const editor = within(screen.getByRole('dialog', { name: 'Edit Key' }))
  await user.click(editor.getByRole('tab', { name: 'JSON' }))
  let json = editor.getByRole('textbox', { name: 'Models' })
  const save = editor.getByRole('button', { name: 'Save' })
  const values = [
    '[',
    '["model-a",]',
    'null',
    '{}',
    '[false]',
    '["model-a", null]',
    '[""]',
    '[" "]',
    '["model-a", "model-a"]',
    '["model-a", " model-a "]',
    '["model,a"]',
  ]
  for (const value of values) {
    fireEvent.input(json, { target: { value } })
    expect(json).toHaveValue(value)
    expect(json).toHaveAttribute('aria-invalid', 'true')
    expect(editor.getByRole('alert')).toBeVisible()
    expect(json.getAttribute('aria-describedby')?.split(' ')).toContain(
      editor.getByRole('alert').id
    )
    expect(save).toBeDisabled()
    const picker = editor.getByRole('tab', { name: 'Picker' })
    expect(picker).toBeEnabled()
    await user.click(picker)
    expect(picker).toHaveAttribute('aria-selected', 'true')
    expect(editor.getByRole('button', { name: 'model-a' })).toBeVisible()
    expect(save).toBeDisabled()
    await user.click(editor.getByRole('tab', { name: 'JSON' }))
    json = editor.getByRole('textbox', { name: 'Models' })
    expect(json).toHaveValue(value)
    expect(editor.getByRole('alert')).toBeVisible()
    expect(
      post.mock.calls.some(
        ([, body]) =>
          (body as { action: string }).action === 'set_key_configuration'
      )
    ).toBe(false)
  }
  fireEvent.input(json, { target: { value: '[]' } })
  expect(editor.queryByRole('alert')).not.toBeInTheDocument()
  expect(save).toBeEnabled()
  await user.click(save)
  await waitFor(() => expect(configurationCalls(post)).toHaveLength(1))
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      action: 'set_key_configuration',
      key_entry_id: '9007199254740995',
      expected_rev: 4,
      scope_mode: 'allowlist',
      models: [],
    }),
    expect.objectContaining({ singleUseAuthorization: true })
  )
})

test('canceling and reopening a Key JSON draft restores its saved picker data', async () => {
  const post = await renderDialog([
    keyStatus({
      id: '9007199254740995',
      rev: 4,
      index: 1,
      scope_mode: 'allowlist',
      models: ['model-a'],
    }),
  ])
  const user = userEvent.setup()
  await selectKeyMenuAction(user, 'Edit')
  let editor = within(screen.getByRole('dialog', { name: 'Edit Key' }))
  await user.click(editor.getByRole('tab', { name: 'JSON' }))
  fireEvent.input(editor.getByRole('textbox', { name: 'Models' }), {
    target: { value: '["unsaved-key-model"]' },
  })
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
  )
  const row = screen.getByText('9007199254740995').closest('tr')
  if (!row) throw new Error('Key row missing after cancel')
  await selectKeyMenuAction(user, 'Edit', row)
  editor = within(screen.getByRole('dialog', { name: 'Edit Key' }))
  expect(editor.getByRole('tab', { name: 'Picker' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  expect(editor.getByRole('button', { name: 'model-a' })).toBeVisible()
  expect(
    editor.queryByRole('button', { name: 'unsaved-key-model' })
  ).not.toBeInTheDocument()
  await user.click(editor.getByRole('tab', { name: 'JSON' }))
  fireEvent.input(editor.getByRole('textbox', { name: 'Models' }), {
    target: { value: '["invalid-key-draft",' },
  })
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
  )
  await selectKeyMenuAction(user, 'Edit', row)
  editor = within(screen.getByRole('dialog', { name: 'Edit Key' }))
  expect(editor.getByRole('tab', { name: 'Picker' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  expect(editor.queryByRole('alert')).not.toBeInTheDocument()
  expect(editor.getByRole('button', { name: 'Save' })).toBeEnabled()
  await user.click(editor.getByRole('tab', { name: 'JSON' }))
  expect(editor.getByRole('textbox', { name: 'Models' })).toHaveValue(
    '[\n  "model-a"\n]'
  )
  expect(
    post.mock.calls.some(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration'
    )
  ).toBe(false)
})

test('a failed Key model save retains the JSON draft until cancel and does not change saved models', async () => {
  const post = await renderDialog([
    keyStatus({
      id: '9007199254740995',
      rev: 4,
      index: 1,
      scope_mode: 'allowlist',
      models: ['model-a'],
    }),
  ])
  const user = userEvent.setup()
  await selectKeyMenuAction(user, 'Edit')
  const editor = within(screen.getByRole('dialog', { name: 'Edit Key' }))
  await user.click(editor.getByRole('tab', { name: 'JSON' }))
  const json = editor.getByRole('textbox', { name: 'Models' })
  fireEvent.input(json, { target: { value: '["failed-key-save"]' } })
  post.mockResolvedValueOnce({
    data: { success: false, message: 'Key model update failed' },
  })
  await user.click(editor.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
  expect(json).toHaveValue('["failed-key-save"]')
  await waitFor(() =>
    expect(editor.getByRole('button', { name: 'Save' })).toBeEnabled()
  )
  expect(post.mock.calls.at(-1)?.[1]).toMatchObject({
    action: 'set_key_configuration',
    key_entry_id: '9007199254740995',
    expected_rev: 4,
    models: ['failed-key-save'],
  })
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
  )
  const row = screen.getByText('9007199254740995').closest('tr')
  if (!row) throw new Error('Key row missing after failed save')
  await selectKeyMenuAction(user, 'Edit', row)
  const reopened = within(screen.getByRole('dialog', { name: 'Edit Key' }))
  expect(reopened.getByRole('button', { name: 'model-a' })).toBeVisible()
  expect(
    reopened.queryByRole('button', { name: 'failed-key-save' })
  ).not.toBeInTheDocument()
})

test('Key JSON mode follows mapping additions and disables both edit modes during Save', async () => {
  const props = {
    channelId: 7,
    keyIndex: 1,
    keyEntryId: '9007199254740995',
    expectedRev: 4,
    initialScopeMode: 'allowlist' as const,
    channelModels: ['model-a'],
    initialModels: ['model-a'],
    isSaving: false,
    onCancel: vi.fn(),
    onConflict: vi.fn(),
    onSave: vi.fn(),
  }
  const view = render(
    <I18nextProvider i18n={i18n}>
      <MultiKeyModelsEditor {...props} />
    </I18nextProvider>
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('tab', { name: 'JSON' }))
  fireEvent.input(screen.getByRole('textbox', { name: 'Models' }), {
    target: { value: '["model-a", "draft-model"]' },
  })
  const additions = { revision: 5, models: ['mapping-alias'] }
  view.rerender(
    <I18nextProvider i18n={i18n}>
      <MultiKeyModelsEditor
        {...props}
        mappingModelAdditions={additions}
        isSaving
      />
    </I18nextProvider>
  )
  expect(screen.getByRole('textbox', { name: 'Models' })).toHaveValue(
    '[\n  "model-a",\n  "draft-model",\n  "mapping-alias"\n]'
  )
  expect(screen.getByRole('textbox', { name: 'Models' })).toBeDisabled()
  for (const name of ['Picker', 'JSON']) {
    expect(screen.getByRole('tab', { name })).toBeDisabled()
  }
  expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
  expect(props.onSave).not.toHaveBeenCalled()
  view.rerender(
    <I18nextProvider i18n={i18n}>
      <MultiKeyModelsEditor {...props} mappingModelAdditions={additions} />
    </I18nextProvider>
  )
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(props.onSave).toHaveBeenCalledExactlyOnceWith(
    ['model-a', 'draft-model', 'mapping-alias'],
    'allowlist'
  )
})

test.each(['all', 'allowlist'] as const)(
  'Key JSON follows only the current candidate source until Add all and explicit Save for %s scope',
  async (scopeMode) => {
    const initialModels = scopeMode === 'all' ? [] : ['saved-only']
    const onSave = vi.fn()
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: {
          key_entry_id: '9007199254740995',
          rev: 4,
          models: ['upstream-only', 'shared', 'upstream-only'],
        },
      },
    })
    render(
      <I18nextProvider i18n={i18n}>
        <MultiKeyModelsEditor
          channelId={7}
          keyIndex={1}
          keyEntryId='9007199254740995'
          expectedRev={4}
          initialScopeMode={scopeMode}
          initialModels={initialModels}
          channelModels={['channel-only', 'shared']}
          isSaving={false}
          onCancel={vi.fn()}
          onConflict={vi.fn()}
          onSave={onSave}
        />
      </I18nextProvider>
    )
    const user = userEvent.setup()
    await user.click(screen.getByRole('tab', { name: 'JSON' }))
    const json = screen.getByRole<HTMLTextAreaElement>('textbox', {
      name: 'Models',
    })
    expect(JSON.parse(json.value)).toEqual(initialModels)
    await user.click(screen.getByRole('button', { name: 'Fetch from channel' }))
    expect(
      screen.getByRole('button', { name: 'channel-only', pressed: false })
    ).toBeVisible()
    expect(JSON.parse(json.value)).toEqual(initialModels)
    await user.click(
      screen.getByRole('button', { name: 'Fetch from upstream' })
    )
    expect(
      await screen.findByRole('button', {
        name: 'upstream-only',
        pressed: false,
      })
    ).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'channel-only' })
    ).not.toBeInTheDocument()
    expect(JSON.parse(json.value)).toEqual(initialModels)
    expect(screen.getByRole('switch', { name: 'All models' })).toHaveAttribute(
      'aria-checked',
      String(scopeMode === 'all')
    )
    expect(onSave).not.toHaveBeenCalled()
    const upstreamDraft = [...initialModels, 'upstream-only', 'shared']
    await user.click(screen.getByRole('button', { name: 'Add all' }))
    expect(JSON.parse(json.value)).toEqual(upstreamDraft)
    expect(screen.getByRole('switch', { name: 'All models' })).not.toBeChecked()
    expect(screen.getByRole('button', { name: 'Add all' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Fetch from channel' }))
    expect(JSON.parse(json.value)).toEqual(upstreamDraft)
    await user.click(screen.getByRole('button', { name: 'Add all' }))
    const expectedModels = [...upstreamDraft, 'channel-only']
    expect(JSON.parse(json.value)).toEqual(expectedModels)
    expect(onSave).not.toHaveBeenCalled()
    await user.click(screen.getByRole('tab', { name: 'Picker' }))
    const picker = screen.getByRole('combobox', { name: 'Select models' })
    const chips = picker.closest('[data-slot="combobox-chips"]')
    if (!chips) throw new Error('Key model picker missing')
    expect(
      [...chips.querySelectorAll('[data-slot="combobox-chip"]')].map(
        (chip) => chip.textContent
      )
    ).toEqual(expectedModels)
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(onSave).toHaveBeenCalledExactlyOnceWith(expectedModels, 'allowlist')
    expect(post).toHaveBeenCalledExactlyOnceWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'fetch_key_models',
        key_entry_id: '9007199254740995',
        expected_rev: 4,
      }),
      expect.anything()
    )
  }
)

test.each(['empty', 'failure'] as const)(
  'an %s discovery clears stale candidates without replacing a valid Key JSON draft',
  async (outcome) => {
    const onSave = vi.fn()
    vi.spyOn(api, 'post').mockResolvedValue({
      data:
        outcome === 'empty'
          ? { success: true, data: { models: [] } }
          : { success: false, message: 'Provider unavailable' },
    })
    render(
      <I18nextProvider i18n={i18n}>
        <MultiKeyModelsEditor
          channelId={7}
          keyIndex={1}
          initialScopeMode='allowlist'
          initialModels={['saved-only']}
          channelModels={['channel-only']}
          isSaving={false}
          onCancel={vi.fn()}
          onConflict={vi.fn()}
          onSave={onSave}
        />
      </I18nextProvider>
    )
    const user = userEvent.setup()
    await user.click(screen.getByRole('tab', { name: 'JSON' }))
    const json = screen.getByRole('textbox', { name: 'Models' })
    const draft = '[ "saved-only", "draft-only" ]'
    fireEvent.input(json, { target: { value: draft } })
    await user.click(screen.getByRole('button', { name: 'Fetch from channel' }))
    expect(
      screen.getByRole('button', { name: 'channel-only', pressed: false })
    ).toBeVisible()
    expect(json).toHaveValue(draft)
    await user.click(
      screen.getByRole('button', { name: 'Fetch from upstream' })
    )
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Fetch from upstream' })
      ).toBeEnabled()
    )
    expect(
      screen.queryByRole('button', { name: 'channel-only' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Add all' })
    ).not.toBeInTheDocument()
    expect(json).toHaveValue(draft)
    expect(onSave).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(onSave).toHaveBeenCalledExactlyOnceWith(
      ['saved-only', 'draft-only'],
      'allowlist'
    )
  }
)

test('saving a Key mapping from JSON mode retains the ordered scope draft and uses its advanced stable revision', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: [] },
  })
  const sibling = keyStatus({
    id: '9007199254740993',
    rev: 2,
    models: ['model-b'],
    scope_mode: 'allowlist',
  })
  let selected = keyStatus({
    id: '9007199254740995',
    rev: 4,
    index: 1,
    models: ['model-a'],
    scope_mode: 'allowlist',
  })
  const mapping = '{"mapped-alias":"Vendor-ID"}'
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as {
      action: string
      models?: string[]
    }
    if (request.action === 'set_key_model_mapping') {
      selected = {
        ...selected,
        rev: 5,
        model_mapping: mapping,
        model_mapping_mode: 'replace',
        effective_model_mapping: mapping,
        models: ['model-a', 'mapped-alias'],
      }
      return {
        data: {
          success: true,
          data: {
            revision: 11,
            key_entry_id: selected.id,
            rev: 5,
            model_mapping: mapping,
            model_mapping_mode: 'replace',
            effective_model_mapping: mapping,
            models: selected.models,
            scope_mode: 'allowlist',
            channel_models: ['model-a', 'model-b', 'mapped-alias'],
          },
        },
      }
    }
    if (request.action === 'set_key_configuration') {
      return {
        data: {
          success: true,
          data: {
            revision: 12,
            key_entry_id: selected.id,
            rev: (selected.rev ?? 5) + 1,
            channel_models: ['model-a', 'model-b', 'mapped-alias'],
          },
        },
      }
    }
    return {
      data: {
        success: true,
        data: {
          keys: [sibling, selected],
          revision: selected.rev === 4 ? 10 : 11,
          total: 2,
          page: 1,
          page_size: 10,
          total_pages: 1,
          enabled_count: 2,
        },
      },
    }
  })
  render(
    <I18nextProvider i18n={i18n}>
      <DialogHarness />
    </I18nextProvider>
  )
  const user = userEvent.setup()
  const row = (await screen.findByText('9007199254740995')).closest('tr')
  if (!row) throw new Error('Selected Key row missing')
  await selectKeyMenuAction(user, 'Edit', row)
  const scope = within(screen.getByRole('dialog', { name: 'Edit Key' }))
  await user.click(scope.getByRole('tab', { name: 'JSON' }))
  fireEvent.input(scope.getByRole('textbox', { name: 'Models' }), {
    target: { value: '["model-a", "draft-only"]' },
  })
  await user.click(scope.getByRole('button', { name: 'Model Mapping' }))
  const mappingEditor = within(
    screen.getByRole('dialog', { name: 'Model Mapping' })
  )
  await user.click(mappingEditor.getByRole('tab', { name: 'JSON' }))
  fireEvent.input(
    mappingEditor.getByRole('textbox', { name: 'Model Mapping' }),
    { target: { value: mapping } }
  )
  await user.click(mappingEditor.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Model Mapping' })
    ).not.toBeInTheDocument()
  )
  const returned = within(screen.getByRole('dialog', { name: 'Edit Key' }))
  expect(returned.getByRole('tab', { name: 'JSON' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  const json = returned.getByRole<HTMLTextAreaElement>('textbox', {
    name: 'Models',
  })
  expect(JSON.parse(json.value)).toEqual([
    'model-a',
    'draft-only',
    'mapped-alias',
  ])
  expect(returned.getByRole('switch', { name: 'All models' })).not.toBeChecked()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      channel_id: 7,
      action: 'set_key_model_mapping',
      key_entry_id: '9007199254740995',
      expected_rev: 4,
      model_mapping: mapping,
      mode: 'replace',
    }),
    expect.objectContaining({ singleUseAuthorization: true })
  )
  expect(
    post.mock.calls.filter(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration'
    )
  ).toHaveLength(0)
  await user.click(returned.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(configurationCalls(post)).toHaveLength(1))
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      channel_id: 7,
      action: 'set_key_configuration',
      key_entry_id: '9007199254740995',
      expected_rev: 5,
      scope_mode: 'allowlist',
      models: ['model-a', 'draft-only', 'mapped-alias'],
    }),
    expect.objectContaining({ singleUseAuthorization: true })
  )
  expect(sibling).toMatchObject({ rev: 2, models: ['model-b'] })
})

test('the editor blocks Save while the post-mapping refresh is pending and retries it once after it recovers', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: [] },
  })
  const selected = keyStatus({
    id: '9007199254740995',
    rev: 4,
    index: 0,
    models: ['model-a'],
    scope_mode: 'allowlist',
  })
  let releaseRefresh: (() => void) | null = null
  let statusCalls = 0
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => {
    const request = body as { action: string }
    if (request.action === 'set_key_model_mapping') {
      return {
        data: {
          success: true,
          data: {
            revision: 11,
            key_entry_id: selected.id,
            rev: 5,
            model_mapping: '{"alias":"model-a"}',
            model_mapping_mode: 'replace',
            effective_model_mapping: '{"alias":"model-a"}',
            models: ['model-a'],
            scope_mode: 'allowlist',
            channel_models: ['model-a'],
          },
        },
      }
    }
    if (request.action === 'set_key_configuration') {
      return {
        data: {
          success: true,
          data: {
            revision: 12,
            key_entry_id: selected.id,
            rev: 6,
            channel_models: ['model-a'],
          },
        },
      }
    }
    statusCalls += 1
    if (statusCalls === 2 && !releaseRefresh) {
      await new Promise<void>((resolve) => {
        releaseRefresh = resolve
      })
    }
    return {
      data: {
        success: true,
        data: {
          keys: [selected],
          revision: statusCalls > 1 ? 11 : 10,
          total: 1,
          page: 1,
          page_size: 10,
          total_pages: 1,
          enabled_count: 1,
        },
      },
    }
  })
  render(
    <I18nextProvider i18n={i18n}>
      <DialogHarness />
    </I18nextProvider>
  )
  const user = userEvent.setup()
  const row = (await screen.findByText('9007199254740995')).closest('tr')
  if (!row) throw new Error('Selected Key row missing')
  await selectKeyMenuAction(user, 'Edit', row)
  const editor = within(screen.getByRole('dialog', { name: 'Edit Key' }))
  await user.click(editor.getByRole('button', { name: 'Model Mapping' }))
  const mapping = within(screen.getByRole('dialog', { name: 'Model Mapping' }))
  await user.click(mapping.getByRole('tab', { name: 'JSON' }))
  fireEvent.input(mapping.getByRole('textbox', { name: 'Model Mapping' }), {
    target: { value: '{"alias":"model-a"}' },
  })
  await user.click(mapping.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Model Mapping' })
    ).not.toBeInTheDocument()
  )
  const returned = within(screen.getByRole('dialog', { name: 'Edit Key' }))
  await waitFor(() =>
    expect(returned.getByRole('button', { name: 'Save' })).toBeDisabled()
  )
  expect(returned.getByRole('status')).toHaveTextContent('Loading...')
  // A click on the blocked button does not queue a silent save.
  await user.click(returned.getByRole('button', { name: 'Save' }))
  expect(configurationCalls(post)).toHaveLength(0)
  await act(async () => {
    releaseRefresh?.()
  })
  await waitFor(() =>
    expect(returned.getByRole('button', { name: 'Save' })).toBeEnabled()
  )
  await user.click(returned.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(configurationCalls(post)).toHaveLength(1))
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      action: 'set_key_configuration',
      key_entry_id: '9007199254740995',
      expected_rev: 5,
      expected_revision: 11,
    }),
    expect.objectContaining({ singleUseAuthorization: true })
  )
})

test('an empty explicit allowlist means no models and is submitted with the stable identity', async () => {
  const post = await renderDialog([
    keyStatus({ id: '1001', rev: 3, scope_mode: 'allowlist', models: [] }),
  ])
  expect(screen.getByText('No models allowed')).toBeVisible()
  const user = userEvent.setup()
  await selectKeyMenuAction(user, 'Edit')
  expect(screen.getByRole('switch', { name: 'All models' })).not.toBeChecked()
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      action: 'set_key_configuration',
      scope_mode: 'allowlist',
      models: [],
      key_entry_id: '1001',
      expected_rev: 3,
    }),
    expect.objectContaining({ singleUseAuthorization: true })
  )
})

test.each(['all', 'allowlist'] as const)(
  'Clear all changes %s scope to an explicit empty allowlist only on Save',
  async (scopeMode) => {
    const post = await renderDialog(
      [
        keyStatus({
          id: '1001',
          rev: 3,
          scope_mode: scopeMode,
          models: ['model-a', 'model-b'],
        }),
      ],
      channel,
      10
    )
    const user = userEvent.setup()
    await selectKeyMenuAction(user, 'Edit')
    const editor = screen.getByRole('dialog', { name: 'Edit Key' })
    const allModels = within(editor).getByRole('switch', { name: 'All models' })
    expect(allModels).not.toBeChecked()

    await user.click(within(editor).getByRole('button', { name: 'Clear all' }))

    expect(allModels).not.toBeChecked()
    expect(editor.querySelectorAll('[data-slot="combobox-chip"]')).toHaveLength(
      0
    )
    expect(
      within(editor).getByText(
        'Only selected models are allowed. An empty selection blocks all models.'
      )
    ).toBeVisible()
    expect(post).toHaveBeenCalledTimes(1)
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(configurationCalls(post)).toHaveLength(1))
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'set_key_configuration',
        key_entry_id: '1001',
        expected_rev: 3,
        scope_mode: 'allowlist',
        models: [],
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
    expect(channel.models).toBe('model-a,model-b')
  }
)

test.each(['all', 'legacy'] as const)(
  'opening and returning from the direct mapping shortcut preserves an empty %s scope without inferring all-channel access',
  async (scope) => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: [] },
    })
    const post = await renderDialog(
      [
        keyStatus({
          id: '1001',
          rev: 3,
          scope_mode: scope === 'all' ? 'all' : undefined,
          models: [],
          model_mapping: '{"model-a":"model-b"}',
        }),
      ],
      channel,
      10
    )
    const user = userEvent.setup()
    await selectKeyMenuAction(user, 'Edit')
    const editor = screen.getByRole('dialog', { name: 'Edit Key' })
    expect(
      within(editor).getByRole('button', { name: 'Remove mapped targets' })
    ).toHaveProperty('disabled', scope !== 'all')
    await user.click(
      within(editor).getByRole('button', { name: 'Model Mapping' })
    )
    const mapping = screen.getByRole('dialog', { name: 'Model Mapping' })
    expect(
      within(mapping).queryByRole('switch', { name: 'All models' })
    ).not.toBeInTheDocument()
    await user.click(within(mapping).getByRole('button', { name: 'Cancel' }))
    const returned = screen.getByRole('dialog', { name: 'Edit Key' })
    expect(
      within(returned).queryByRole('combobox', { name: 'Upstream Model Name' })
    ).not.toBeInTheDocument()
    expect(
      within(returned).getByRole('switch', { name: 'All models' })
    ).toHaveAttribute('aria-checked', String(scope === 'all'))
    expect(
      returned.querySelectorAll('[data-slot="combobox-chip"]')
    ).toHaveLength(0)
    expect(post).toHaveBeenCalledTimes(1)
    await user.click(within(returned).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(configurationCalls(post)).toHaveLength(1))
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        action: 'set_key_configuration',
        key_entry_id: '1001',
        expected_rev: 3,
        scope_mode: scope === 'all' ? 'all' : 'allowlist',
        models: [],
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
  }
)

test.each([
  {
    name: 'inherited channel target',
    keyMapping: '',
    target: 'Channel-Upstream',
  },
  {
    name: 'Key override target',
    keyMapping: '{"model-a":"Key-Upstream"}',
    target: 'Key-Upstream',
  },
])(
  'model chip copy preserves selection and its hint opens the exact $name',
  async ({ keyMapping, target }) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: [{ id: 'model-a' }] },
    })
    const post = await renderDialog(
      [
        keyStatus({
          id: '1001',
          rev: 3,
          scope_mode: 'allowlist',
          models: ['model-a'],
          model_mapping: keyMapping,
        }),
      ],
      { ...channel, model_mapping: '{"model-a":"Channel-Upstream"}' },
      10
    )
    await selectKeyMenuAction(user, 'Edit')
    const editor = screen.getByRole('dialog', { name: 'Edit Key' })
    const input = within(editor).getByRole('combobox', {
      name: 'Select models',
    })
    const chip = within(editor)
      .getByRole('button', { name: 'model-a' })
      .closest<HTMLElement>('[data-slot="combobox-chip"]')
    if (!chip) throw new Error('selected model chip missing')

    await user.click(within(chip).getByRole('button', { name: 'model-a' }))

    await waitFor(() => expect(copy).toHaveBeenCalledExactlyOnceWith('model-a'))
    expect(editor.querySelectorAll('[data-slot="combobox-chip"]')).toHaveLength(
      1
    )
    expect(input).toHaveAttribute('aria-expanded', 'false')
    expect(
      within(editor).getByRole('switch', { name: 'All models' })
    ).not.toBeChecked()
    expect(
      screen.queryByRole('dialog', { name: 'Model Mapping' })
    ).not.toBeInTheDocument()
    const hint = within(chip).getByRole('button', { name: 'Edit mapping' })
    hint.focus()
    expect(hint).toHaveFocus()
    await user.keyboard('{Enter}')

    const mappingEditor = await screen.findByRole('dialog', {
      name: 'Model Mapping',
    })
    await waitFor(() => {
      expect(
        within(mappingEditor).getByRole('combobox', {
          name: 'Request Model Name',
        })
      ).toHaveValue('model-a')
      expect(
        within(mappingEditor).getByRole('combobox', {
          name: 'Upstream Model Name',
        })
      ).toHaveValue(target)
    })
    expect(copy).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledTimes(1)
    await user.click(
      within(mappingEditor).getByRole('button', { name: 'Cancel' })
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Model Mapping' })
      ).not.toBeInTheDocument()
    )
    const preserved = screen.getByRole('dialog', { name: 'Edit Key' })
    expect(
      within(preserved).getByRole('button', { name: 'model-a' })
    ).toBeVisible()
    expect(
      within(preserved).getByRole('switch', { name: 'All models' })
    ).not.toBeChecked()
    expect(post).toHaveBeenCalledTimes(1)
  }
)

test('model scope content has a bounded scroll area while its action group can wrap outside it', async () => {
  const post = await renderDialog(
    [
      keyStatus({
        id: '1001',
        rev: 3,
        scope_mode: 'allowlist',
        models: ['model-a', 'model-b'],
      }),
    ],
    channel,
    10
  )
  const user = userEvent.setup()
  await selectKeyMenuAction(user, 'Edit')
  const editor = screen.getByRole('dialog', { name: 'Edit Key' })
  const input = within(editor).getByRole('combobox', { name: 'Select models' })
  const viewport = input.closest('[data-slot="scroll-area-viewport"]')
  const scrollArea = viewport?.closest('[data-slot="scroll-area"]')
  expect(viewport).not.toBeNull()
  expect(viewport).toContainElement(
    within(editor).getByRole('switch', { name: 'All models' })
  )
  expect(scrollArea).toHaveClass('min-h-0', 'flex-1')
  expect(scrollArea?.parentElement).toHaveClass('h-full', 'min-h-0', 'flex-col')
  const save = within(editor).getByRole('button', { name: 'Save' })
  expect(save).toBeEnabled()
  expect(viewport).not.toContainElement(save)
  for (const name of [
    'Fetch from upstream',
    'Fetch from channel',
    'Clear all',
  ]) {
    const button = within(editor).getByRole('button', { name })
    expect(viewport).not.toContainElement(button)
    expect(button).toBeEnabled()
  }
  expect(post).toHaveBeenCalledTimes(1)
})

test('each key row shows its allowed models and bound user', async () => {
  await renderDialog([
    keyStatus({
      index: 0,
      models: ['model-a'],
      user_id: 12,
      username: 'alice',
    }),
    keyStatus({ index: 1 }),
  ])

  expect(screen.getByText('model-a')).toBeVisible()
  expect(screen.getByText('alice (#12)')).toBeVisible()
  expect(screen.getByText('All models')).toBeVisible()
})

test.each(['allowlist', 'all', 'legacy'] as const)(
  'the %s model summary stays bounded and opens the complete scrollable list with shared copy actions',
  async (scope) => {
    const models = [
      'model-a',
      'model-b',
      'model-with-a-long-provider-and-version-identifier',
      'model-d',
    ]
    await renderDialog(
      [
        keyStatus({
          id: '1001',
          rev: 3,
          scope_mode: scope === 'legacy' ? undefined : scope,
          models: scope === 'all' ? [] : models,
          remark: 'Independent operator remark',
        }),
      ],
      { ...channel, models: models.join(',') },
      10
    )
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    const summary = screen.getByRole('button', {
      name: 'View models for Key 1001',
    })
    expect(summary).toHaveClass('max-w-60')
    expect(summary.querySelector('.truncate')).not.toBeNull()
    if (scope !== 'all') {
      expect(summary).toHaveTextContent('model-a, model-b')
      expect(summary).toHaveTextContent('+2 more')
    } else {
      expect(summary).toHaveTextContent('All models')
    }
    expect(summary).not.toHaveTextContent(models[2])
    const manager = screen.getByRole('dialog', {
      name: /Multi-Key Management/,
    })
    expect(within(manager).queryByText(models[2])).not.toBeInTheDocument()
    expect(
      within(manager).getByText('Independent operator remark')
    ).toBeVisible()

    summary.focus()
    await user.keyboard('{Enter}')
    const fullList = screen.getByRole('dialog', { name: 'Allowed Models' })
    const list = within(fullList).getByRole('list', { name: 'Allowed Models' })
    const viewport = list.closest('[data-slot="scroll-area-viewport"]')
    expect(viewport).not.toBeNull()
    expect(viewport?.closest('[data-slot="scroll-area"]')).toHaveClass(
      'min-h-0',
      'flex-1'
    )
    expect(
      within(list)
        .getAllByRole('listitem')
        .map((item) => item.querySelector('span')?.textContent)
    ).toEqual(models)
    const first = within(list).getAllByRole('listitem')[0]
    await user.click(within(first).getByRole('button', { name: 'Copy' }))
    await waitFor(() => expect(copy).toHaveBeenLastCalledWith('model-a'))
    const copyAll = within(fullList).getByRole('button', {
      name: 'Copy all models',
    })
    expect(viewport).not.toContainElement(copyAll)
    await user.click(copyAll)
    await waitFor(() =>
      expect(copy).toHaveBeenLastCalledWith(models.join('\n'))
    )
    await user.keyboard('{Escape}')
    await waitFor(() => expect(fullList).not.toBeInTheDocument())
    expect(manager).toBeVisible()
    expect(summary).toHaveFocus()
  }
)

test('an empty all-model catalog opens an empty full list without inventing names or enabling copy', async () => {
  await renderDialog(
    [keyStatus({ id: '1001', rev: 3, scope_mode: 'all', models: [] })],
    { ...channel, models: '' },
    10
  )
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'View models for Key 1001' }))
  const fullList = screen.getByRole('dialog', { name: 'Allowed Models' })
  expect(within(fullList).getByText('No channel models yet')).toBeVisible()
  expect(within(fullList).queryByRole('list')).not.toBeInTheDocument()
  expect(
    within(fullList).queryByRole('button', { name: 'Copy all models' })
  ).not.toBeInTheDocument()
})

test('each key row keeps its masked credential separate from the allocation identity', async () => {
  await renderDialog([
    keyStatus({ id: '1001', index: 0, key_preview: 'sk-…mnop' }),
    keyStatus({ id: '1002', index: 1 }),
  ])

  const keyColumn = screen
    .getAllByRole('columnheader')
    .findIndex((header) => header.textContent === 'Key')
  const firstRow = screen.getByText('1001').closest('tr')
  const secondRow = screen.getByText('1002').closest('tr')
  if (!firstRow || !secondRow) throw new Error('Key rows missing')
  expect(screen.getByText('sk-…mnop')).toBeVisible()
  expect(within(firstRow).getAllByRole('cell')[keyColumn]).toHaveTextContent(
    'sk-…mnop'
  )
  expect(within(secondRow).getAllByRole('cell')[keyColumn]).toHaveTextContent(
    '-'
  )
})

test('setting models sorts dropdown choices but preserves allowlist and catalog order in the key-index save', async () => {
  const allowedModels = ['z-model', 'model-10', 'selected-only']
  Object.freeze(allowedModels)
  const currentChannel = {
    ...channel,
    models: 'z-model,model-10,model-2,alpha-model,Alpha-model',
  }
  const post = await renderDialog(
    [
      keyStatus({
        id: '1001',
        rev: 3,
        index: 0,
        scope_mode: 'allowlist',
        models: allowedModels,
      }),
    ],
    currentChannel
  )
  const user = userEvent.setup()

  await selectKeyMenuAction(user, 'Edit')
  const manager = screen.getByRole('dialog', { name: 'Edit Key' })
  expect(
    [...manager.querySelectorAll('[data-slot="combobox-chip"]')].map(
      (chip) => chip.textContent
    )
  ).toEqual(['z-model', 'model-10', 'selected-only'])
  await user.click(screen.getByRole('button', { name: 'Fetch from channel' }))
  await user.click(screen.getByRole('combobox', { name: 'Select models' }))
  expect(
    screen.getAllByRole('option').map((option) => option.textContent)
  ).toEqual([
    'Alpha-model',
    'alpha-model',
    'model-2',
    'model-10',
    'selected-only',
    'z-model',
  ])
  expect(
    post.mock.calls.some(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration'
    )
  ).toBe(false)
  await user.click(screen.getByRole('option', { name: 'model-2' }))
  // The multi-select keeps its popup open; closing it restores the dialog body.
  await user.keyboard('{Escape}')
  expect(
    [...manager.querySelectorAll('[data-slot="combobox-chip"]')].map(
      (chip) => chip.textContent
    )
  ).toEqual(['z-model', 'model-10', 'selected-only', 'model-2'])
  expect(allowedModels).toEqual(['z-model', 'model-10', 'selected-only'])
  expect(currentChannel.models).toBe(
    'z-model,model-10,model-2,alpha-model,Alpha-model'
  )
  await user.click(screen.getByRole('button', { name: 'Save' }))

  await waitFor(() => expect(configurationCalls(post)).toHaveLength(1))
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      channel_id: 7,
      action: 'set_key_configuration',
      key_entry_id: '1001',
      scope_mode: 'allowlist',
      models: ['z-model', 'model-10', 'selected-only', 'model-2'],
    }),
    expect.objectContaining({ singleUseAuthorization: true })
  )
  expect(allowedModels).toEqual(['z-model', 'model-10', 'selected-only'])
  expect(currentChannel.models).toBe(
    'z-model,model-10,model-2,alpha-model,Alpha-model'
  )
})

test('binding a user posts the parsed user ID and rejects an invalid one', async () => {
  const post = await renderDialog([keyStatus({ index: 1 })])
  const user = userEvent.setup()

  await selectKeyMenuAction(user, 'Bind User')
  const userIdInput = screen.getByRole('spinbutton', { name: 'User ID' })
  expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()

  await user.type(userIdInput, '12')
  await user.click(screen.getByRole('button', { name: 'Save' }))

  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'set_key_user',
        key_index: 1,
        user_id: 12,
      }),
      expect.anything()
    )
  )
})

test('one-key discovery requires selection and Save before adding models to the committed channel catalog', async () => {
  let applied = false
  const post = vi.spyOn(api, 'post').mockImplementation(async (url, body) => {
    if (url !== '/api/channel/multi_key/manage') {
      return { data: { success: true } }
    }
    const params = body as { action: string }
    if (params.action === 'fetch_key_models') {
      return {
        data: {
          success: true,
          data: {
            models: ['model-a', ' model-c ', 'model-c', '', 'model-d'],
          },
        },
      }
    }
    if (params.action === 'set_key_configuration') {
      applied = true
      return {
        data: {
          success: true,
          data: {
            revision: 11,
            key_entry_id: '1001',
            rev: 4,
            channel_models: ['model-a', 'model-b', 'model-c'],
          },
        },
      }
    }
    return {
      data: {
        success: true,
        data: {
          keys: [
            keyStatus({
              id: '1001',
              rev: applied ? 4 : 3,
              index: 0,
              scope_mode: 'allowlist',
              models: applied ? ['model-c'] : [],
            }),
            keyStatus({
              id: '1002',
              rev: 7,
              index: 1,
              scope_mode: 'allowlist',
              models: ['model-b'],
            }),
          ],
          revision: applied ? 11 : 10,
          total: 2,
          page: 1,
          page_size: 10,
          total_pages: 1,
          enabled_count: 2,
          manual_disabled_count: 0,
          auto_disabled_count: 0,
        },
      },
    }
  })
  render(
    <I18nextProvider i18n={i18n}>
      <DialogHarness />
    </I18nextProvider>
  )
  const row = (await screen.findByText('1001')).closest('tr')
  const siblingRow = screen.getByText('1002').closest('tr')
  expect(row).not.toBeNull()
  expect(siblingRow).not.toBeNull()
  const user = userEvent.setup()

  await selectKeyMenuAction(user, 'Edit', row as HTMLElement)
  await user.click(screen.getByRole('button', { name: 'Fetch from upstream' }))

  expect(
    await screen.findByText('Models this key serves upstream:')
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      channel_id: 7,
      action: 'fetch_key_models',
      key_entry_id: '1001',
      expected_rev: 3,
    }),
    expect.anything()
  )
  expect(
    post.mock.calls.some(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration' ||
        (body as { action: string }).action === 'sync_key_models'
    )
  ).toBe(false)
  await user.click(screen.getByRole('combobox', { name: 'Select models' }))
  expect(await screen.findByRole('option', { name: 'model-c' })).toBeVisible()
  await user.keyboard('{Escape}')
  const discoveredModel = screen.getByRole('button', { name: 'model-c' })
  expect(discoveredModel).toHaveAttribute('aria-pressed', 'false')
  await user.click(discoveredModel)
  expect(discoveredModel).toHaveAttribute('aria-pressed', 'true')
  await user.click(discoveredModel)
  expect(discoveredModel).toHaveAttribute('aria-pressed', 'false')
  await user.click(discoveredModel)
  expect(discoveredModel).toHaveAttribute('aria-pressed', 'true')
  expect(screen.getByRole('button', { name: 'model-d' })).toHaveAttribute(
    'aria-pressed',
    'false'
  )
  expect(
    post.mock.calls.some(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration'
    )
  ).toBe(false)
  await user.click(screen.getByRole('button', { name: 'Save' }))

  await waitFor(() => expect(configurationCalls(post)).toHaveLength(1))
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      channel_id: 7,
      action: 'set_key_configuration',
      key_entry_id: '1001',
      expected_rev: 3,
      scope_mode: 'allowlist',
      models: ['model-c'],
    }),
    expect.objectContaining({ singleUseAuthorization: true })
  )
  await waitFor(() =>
    expect(
      screen.queryByRole('button', { name: 'Save' })
    ).not.toBeInTheDocument()
  )
  await waitFor(() => {
    const savedRow = screen.getByText('1001').closest('tr')
    expect(within(savedRow as HTMLElement).getByText('model-c')).toBeVisible()
  })
  const savedSiblingRow = screen.getByText('1002').closest('tr')
  expect(savedSiblingRow).not.toBeNull()
  expect(
    within(savedSiblingRow as HTMLElement).getByText('model-b')
  ).toBeVisible()
  expect(
    post.mock.calls.filter(
      ([, body]) =>
        (body as { action: string }).action === 'set_key_configuration'
    )
  ).toHaveLength(1)
  expect(
    post.mock.calls.some(
      ([, body]) => (body as { action: string }).action === 'sync_key_models'
    )
  ).toBe(false)

  await selectKeyMenuAction(user, 'Edit', savedSiblingRow as HTMLElement)
  await user.click(screen.getByRole('button', { name: 'Fetch from channel' }))
  await user.click(screen.getByRole('combobox', { name: 'Select models' }))
  expect(await screen.findByRole('option', { name: 'model-a' })).toBeVisible()
  expect(screen.getByRole('option', { name: 'model-b' })).toBeVisible()
  expect(screen.getByRole('option', { name: 'model-c' })).toBeVisible()
  expect(
    screen.queryByRole('option', { name: 'model-d' })
  ).not.toBeInTheDocument()
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Key' })
    ).not.toBeInTheDocument()
  )
})

test.each([
  {
    scope: 'allowlist' as const,
    initialModels: ['request-alias', 'model-a'],
    expectedModels: [
      'request-alias',
      'model-a',
      'draft-only',
      'model-c',
      'MODEL-C',
      'model-d',
    ],
  },
  {
    scope: 'all' as const,
    initialModels: [],
    expectedModels: ['draft-only', 'model-a', 'model-c', 'MODEL-C', 'model-d'],
  },
])(
  'Add all merges normalized discovery with the current $scope draft and saves only the selected stable Key',
  async ({ scope, initialModels, expectedModels }) => {
    const catalog = ['model-a', 'model-b', 'draft-only']
    const keys = [
      keyStatus({
        id: '1001',
        rev: 3,
        scope_mode: scope,
        models: initialModels,
        model_mapping: '{"request-alias":"Vendor-ID"}',
      }),
      keyStatus({
        id: '1002',
        rev: 7,
        index: 1,
        scope_mode: 'allowlist',
        models: ['model-b'],
      }),
    ]
    const savedResponse = {
      data: {
        success: true,
        data: {
          revision: 11,
          channel_models: [...catalog, 'model-c', 'MODEL-C', 'model-d'],
        },
      },
    }
    let resolveSave!: (response: typeof savedResponse) => void
    const saving = new Promise<typeof savedResponse>((resolve) => {
      resolveSave = resolve
    })
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const request = body as { action: string }
        if (request.action === 'fetch_key_models') {
          return {
            data: {
              success: true,
              data: {
                key_entry_id: '1001',
                rev: 3,
                models: [
                  ' model-a ',
                  'model-c',
                  'model-c',
                  'MODEL-C',
                  '',
                  ' model-d ',
                ],
              },
            },
          }
        }
        if (request.action === 'set_key_configuration') return saving
        return {
          data: {
            success: true,
            data: {
              keys,
              revision: 10,
              total: 2,
              page: 1,
              page_size: 10,
              total_pages: 1,
              enabled_count: 2,
            },
          },
        }
      })
    render(
      <I18nextProvider i18n={i18n}>
        <DialogHarness channel={{ ...channel, models: catalog.join(',') }} />
      </I18nextProvider>
    )
    const user = userEvent.setup()
    const row = (await screen.findByText('1001')).closest('tr')
    if (!row) throw new Error('Selected Key row missing')
    await selectKeyMenuAction(user, 'Edit', row)
    const editor = screen.getByRole('dialog', { name: 'Edit Key' })
    await user.click(
      within(editor).getByRole('button', { name: 'Fetch from channel' })
    )
    const input = within(editor).getByRole('combobox', {
      name: scope === 'all' ? 'All models' : 'Select models',
    })
    await user.click(input)
    await user.click(await screen.findByRole('option', { name: 'draft-only' }))
    if (input.getAttribute('aria-expanded') === 'true') {
      await user.keyboard('{Escape}')
    }
    if (scope === 'all') {
      await user.click(
        within(editor).getByRole('switch', { name: 'All models' })
      )
    }
    expect(
      within(editor).getByRole('button', { name: 'Add all' })
    ).toBeEnabled()
    await user.click(
      within(editor).getByRole('button', { name: 'Fetch from upstream' })
    )
    const addAll = await within(editor).findByRole('button', {
      name: 'Add all',
    })
    expect(addAll).toBeEnabled()
    expect(addAll.parentElement).toContainElement(
      within(editor).getByText('Models this key serves upstream:')
    )
    expect(
      within(editor).getByRole('switch', { name: 'All models' })
    ).toHaveAttribute('aria-checked', String(scope === 'all'))
    expect(
      [...editor.querySelectorAll('[data-slot="combobox-chip"]')].map(
        (chip) => chip.textContent
      )
    ).toEqual([...initialModels, 'draft-only'])
    await user.click(addAll)
    await user.click(addAll)
    expect(
      within(editor).getByRole('switch', { name: 'All models' })
    ).not.toBeChecked()
    expect(
      [...editor.querySelectorAll('[data-slot="combobox-chip"]')].map(
        (chip) => chip.textContent
      )
    ).toEqual(expectedModels)
    expect(
      post.mock.calls.map(([, body]) => (body as { action: string }).action)
    ).toEqual(['get_key_status', 'fetch_key_models'])
    expect(keys[1].models).toEqual(['model-b'])
    expect(catalog).toEqual(['model-a', 'model-b', 'draft-only'])
    await user.click(within(editor).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(configurationCalls(post)).toHaveLength(1))
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        channel_id: 7,
        action: 'set_key_configuration',
        key_entry_id: '1001',
        expected_rev: 3,
        scope_mode: 'allowlist',
        models: expectedModels,
      }),
      expect.objectContaining({ singleUseAuthorization: true })
    )
    expect(addAll).toBeDisabled()
    await act(async () => {
      resolveSave(savedResponse)
      await saving
    })
    await waitFor(() => expect(editor).not.toBeInTheDocument())
    const sibling = screen.getByText('1002').closest('tr')
    if (!sibling) throw new Error('Sibling Key row missing')
    expect(within(sibling).getByText('model-b')).toBeVisible()
  }
)

test.each(['all', 'allowlist'] as const)(
  'candidate sources replace each other without selecting or saving the %s draft',
  async (scope) => {
    const onSave = vi.fn()
    const initialModels = scope === 'all' ? [] : ['saved-only']
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: { key_entry_id: '1001', rev: 3, models: ['upstream-only'] },
      },
    })
    render(
      <I18nextProvider i18n={i18n}>
        <MultiKeyModelsEditor
          channelId={7}
          keyIndex={0}
          keyEntryId='1001'
          expectedRev={3}
          initialScopeMode={scope}
          initialModels={initialModels}
          channelModels={[' channel-only ', 'channel-only', '']}
          isSaving={false}
          onCancel={vi.fn()}
          onConflict={vi.fn()}
          onSave={onSave}
        />
      </I18nextProvider>
    )
    const user = userEvent.setup()
    const chips = () =>
      [...document.querySelectorAll('[data-slot="combobox-chip"]')].map(
        (chip) => chip.textContent
      )
    expect(
      screen.queryByRole('button', { name: 'Add all' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Fetch from channel' }))
    expect(
      screen.getByRole('button', { name: 'channel-only', pressed: false })
    ).toBeVisible()
    expect(chips()).toEqual(initialModels)
    expect(post).not.toHaveBeenCalled()
    await user.click(
      screen.getByRole('button', { name: 'Fetch from upstream' })
    )
    expect(
      await screen.findByRole('button', {
        name: 'upstream-only',
        pressed: false,
      })
    ).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'channel-only' })
    ).not.toBeInTheDocument()
    expect(chips()).toEqual(initialModels)
    expect(screen.getByRole('switch', { name: 'All models' })).toHaveAttribute(
      'aria-checked',
      String(scope === 'all')
    )
    expect(onSave).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Add all' }))
    expect(chips()).toEqual([...initialModels, 'upstream-only'])
    expect(screen.getByRole('switch', { name: 'All models' })).not.toBeChecked()
    expect(screen.getByRole('button', { name: 'Add all' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Fetch from channel' }))
    expect(
      screen.queryByRole('button', { name: 'upstream-only', pressed: true })
    ).not.toBeInTheDocument()
    expect(chips()).toEqual([...initialModels, 'upstream-only'])
    await user.click(screen.getByRole('button', { name: 'Add all' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(onSave).toHaveBeenCalledExactlyOnceWith(
      [...initialModels, 'upstream-only', 'channel-only'],
      'allowlist'
    )
    expect(post).toHaveBeenCalledTimes(1)
  }
)

test.each(['empty', 'failure'] as const)(
  'an %s upstream result clears previous channel candidates without changing the saved draft',
  async (outcome) => {
    const onSave = vi.fn()
    vi.spyOn(api, 'post').mockResolvedValue({
      data:
        outcome === 'empty'
          ? { success: true, data: { models: [] } }
          : { success: false, message: 'Provider unavailable' },
    })
    render(
      <I18nextProvider i18n={i18n}>
        <MultiKeyModelsEditor
          channelId={7}
          keyIndex={0}
          initialScopeMode='allowlist'
          initialModels={['saved-only']}
          channelModels={['channel-only']}
          isSaving={false}
          onCancel={vi.fn()}
          onConflict={vi.fn()}
          onSave={onSave}
        />
      </I18nextProvider>
    )
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Fetch from channel' }))
    expect(
      screen.getByRole('button', { name: 'channel-only', pressed: false })
    ).toBeVisible()
    await user.click(
      screen.getByRole('button', { name: 'Fetch from upstream' })
    )
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Fetch from upstream' })
      ).toBeEnabled()
    )
    expect(
      screen.queryByRole('button', { name: 'channel-only' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Add all' })
    ).not.toBeInTheDocument()
    const input = screen.getByRole('combobox', { name: 'Select models' })
    await user.click(input)
    expect(
      screen.queryByRole('option', { name: 'channel-only' })
    ).not.toBeInTheDocument()
    if (input.getAttribute('aria-expanded') === 'true') {
      await user.keyboard('{Escape}')
    }
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(onSave).toHaveBeenCalledExactlyOnceWith(['saved-only'], 'allowlist')
  }
)

test('mapping additions turn an open all-model editor into the saved Key list without channel-only models', async () => {
  const save = vi.fn()
  const props = {
    channelId: 7,
    keyIndex: 0,
    initialScopeMode: 'all' as const,
    initialModels: [],
    channelModels: ['channel-only'],
    isSaving: false,
    onCancel: () => {},
    onConflict: () => {},
    onSave: save,
  }
  const view = render(
    <I18nextProvider i18n={i18n}>
      <MultiKeyModelsEditor {...props} />
    </I18nextProvider>
  )
  expect(screen.getByRole('switch', { name: 'All models' })).toBeChecked()
  view.rerender(
    <I18nextProvider i18n={i18n}>
      <MultiKeyModelsEditor
        {...props}
        mappingModelAdditions={{ revision: 4, models: ['key-only'] }}
      />
    </I18nextProvider>
  )
  expect(screen.getByRole('switch', { name: 'All models' })).not.toBeChecked()
  expect(screen.getByRole('button', { name: 'key-only' })).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'channel-only' })
  ).not.toBeInTheDocument()
  await userEvent.setup().click(screen.getByRole('button', { name: 'Save' }))
  expect(save).toHaveBeenCalledExactlyOnceWith(['key-only'], 'allowlist')
})

test('Add all retains new mapping sources and rejects saving, refetching and invalidated discovery controls', async () => {
  const props = {
    channelId: 7,
    keyIndex: 0,
    keyEntryId: '1001',
    expectedRev: 3,
    initialScopeMode: 'allowlist' as const,
    channelModels: ['model-a'],
    initialModels: ['existing-alias'],
    isSaving: false,
    onCancel: vi.fn(),
    onConflict: vi.fn(),
    onSave: vi.fn(),
  }
  const additions = { revision: 3, models: ['new-alias'] }
  const response = {
    data: {
      success: true,
      data: { key_entry_id: '1002', rev: 3, models: ['stale-model'] },
    },
  }
  let resolveRefetch!: (value: typeof response) => void
  const refetch = new Promise<typeof response>((resolve) => {
    resolveRefetch = resolve
  })
  vi.spyOn(api, 'post')
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { key_entry_id: '1001', rev: 3, models: ['fetched-model'] },
      },
    })
    .mockImplementationOnce(() => refetch)
  const view = render(
    <I18nextProvider i18n={i18n}>
      <MultiKeyModelsEditor {...props} />
    </I18nextProvider>
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Fetch from upstream' }))
  const addAll = await screen.findByRole('button', { name: 'Add all' })
  view.rerender(
    <I18nextProvider i18n={i18n}>
      <MultiKeyModelsEditor
        {...props}
        mappingModelAdditions={additions}
        isSaving
      />
    </I18nextProvider>
  )
  expect(addAll).toBeDisabled()
  await user.click(addAll)
  expect(
    screen.queryByRole('button', { name: 'fetched-model', pressed: true })
  ).not.toBeInTheDocument()
  view.rerender(
    <I18nextProvider i18n={i18n}>
      <MultiKeyModelsEditor {...props} mappingModelAdditions={additions} />
    </I18nextProvider>
  )
  await user.click(addAll)
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(props.onSave).toHaveBeenCalledExactlyOnceWith(
    ['existing-alias', 'new-alias', 'fetched-model'],
    'allowlist'
  )
  await user.click(screen.getByRole('button', { name: 'Fetch from upstream' }))
  expect(
    screen.queryByRole('button', { name: 'Add all' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: 'Fetch from upstream' })
  ).toBeDisabled()
  await act(async () => {
    resolveRefetch(response)
    await refetch
  })
  expect(props.onConflict).toHaveBeenCalledTimes(1)
  expect(
    screen.queryByRole('button', { name: 'Add all' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'stale-model' })
  ).not.toBeInTheDocument()
  expect(props.onSave).toHaveBeenCalledTimes(1)
})

test('saving a Key scope does not substitute the channel-wide mapping for independent Key mapping', async () => {
  const post = await renderDialog(
    [
      keyStatus({
        id: '1001',
        rev: 3,
        index: 0,
        scope_mode: 'allowlist',
        models: ['model-a'],
      }),
    ],
    { ...channel, model_mapping: '{"model-a":"upstream-old"}' },
    10
  )
  const user = userEvent.setup()
  const row = screen.getByText('1001').closest('tr')
  expect(row).not.toBeNull()
  await selectKeyMenuAction(user, 'Edit', row as HTMLElement)
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(configurationCalls(post)).toHaveLength(1))
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      channel_id: 7,
      action: 'set_key_configuration',
      key_entry_id: '1001',
      expected_rev: 3,
      scope_mode: 'allowlist',
      models: ['model-a'],
    }),
    expect.objectContaining({ singleUseAuthorization: true })
  )
})

test.each([
  { name: 'legacy response without identity', identity: {}, accepted: true },
  {
    name: 'matching stable identity',
    identity: { key_entry_id: '1001', rev: 3 },
    accepted: true,
  },
  {
    name: 'another allocation identity',
    identity: { key_entry_id: '1002', rev: 3 },
    accepted: false,
  },
  {
    name: 'another allocation revision',
    identity: { key_entry_id: '1001', rev: 4 },
    accepted: false,
  },
  {
    name: 'empty model response',
    identity: { key_entry_id: '1001', rev: 3 },
    accepted: true,
    empty: true,
  },
])(
  'discovery accepts only the active Key or a $name',
  async ({ identity, accepted, empty }) => {
    const post = await renderDialog(
      [keyStatus({ id: '1001', rev: 3, scope_mode: 'allowlist', models: [] })],
      channel,
      10
    )
    post.mockResolvedValueOnce({
      data: {
        success: true,
        data: { models: empty ? [] : ['discovered-only'], ...identity },
      },
    })
    const user = userEvent.setup()
    await selectKeyMenuAction(user, 'Edit')
    await user.click(
      screen.getByRole('button', { name: 'Fetch from upstream' })
    )

    if (accepted) {
      if (empty) {
        expect(
          await screen.findByText('No models returned by the upstream')
        ).toBeVisible()
        expect(
          screen.queryByRole('button', { name: 'Add all' })
        ).not.toBeInTheDocument()
      } else {
        expect(
          await screen.findByRole('button', { name: 'discovered-only' })
        ).toBeVisible()
        expect(screen.getByRole('button', { name: 'Add all' })).toBeEnabled()
      }
      expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
    } else {
      await waitFor(() =>
        expect(
          screen.queryByRole('button', { name: 'Save' })
        ).not.toBeInTheDocument()
      )
      expect(
        screen.queryByRole('button', { name: 'discovered-only' })
      ).not.toBeInTheDocument()
      expect(
        screen.queryByRole('button', { name: 'Add all' })
      ).not.toBeInTheDocument()
      expect(
        post.mock.calls.filter(
          ([, body]) => (body as { action: string }).action === 'get_key_status'
        )
      ).toHaveLength(2)
    }
    expect(
      post.mock.calls.some(
        ([, body]) =>
          (body as { action: string }).action === 'set_key_configuration'
      )
    ).toBe(false)
  }
)

test.each(['response', 'rejection', 'success'])(
  'a late %s from cancelled discovery cannot expose stale Add all or replace the new channel editor',
  async (outcome) => {
    const conflict = {
      success: false,
      error_code: 'channel_key_revision_conflict',
    }
    const staleSuccess = {
      success: true,
      data: { models: ['stale-key-model'] },
    }
    let resolveOld!: (value: {
      data: typeof conflict | typeof staleSuccess
    }) => void
    let rejectOld!: (reason: unknown) => void
    const oldDiscovery = new Promise<{
      data: typeof conflict | typeof staleSuccess
    }>((resolve, reject) => {
      resolveOld = resolve
      rejectOld = reject
    })
    let resolveCurrent!: (value: {
      data: { success: boolean; data: { models: string[] } }
    }) => void
    const currentDiscovery = new Promise<{
      data: { success: boolean; data: { models: string[] } }
    }>((resolve) => {
      resolveCurrent = resolve
    })
    const post = vi
      .spyOn(api, 'post')
      .mockImplementation(async (_url, body) => {
        const params = body as { action: string; channel_id: number }
        if (params.action === 'fetch_key_models') {
          return params.channel_id === 7 ? oldDiscovery : currentDiscovery
        }
        return {
          data: {
            success: true,
            data: {
              keys: [
                keyStatus({
                  id: params.channel_id === 7 ? '1001' : '2001',
                  rev: 3,
                  scope_mode: 'allowlist',
                  models: [],
                }),
              ],
              revision: 10,
              total: 1,
              page: 1,
              page_size: 10,
              total_pages: 1,
              enabled_count: 1,
            },
          },
        }
      })
    const view = (row: Channel) => (
      <I18nextProvider i18n={i18n}>
        <DialogHarness channel={row} />
      </I18nextProvider>
    )
    const { rerender } = render(view(channel))
    const user = userEvent.setup()
    await screen.findByText('1001')
    await selectKeyMenuAction(user, 'Edit')
    await user.click(
      screen.getByRole('button', { name: 'Fetch from upstream' })
    )
    expect(screen.getByRole('textbox', { name: 'Name' })).toBeVisible()
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Key' })
      ).not.toBeInTheDocument()
    )

    rerender(view({ ...channel, id: 8, name: 'next channel' }))
    await screen.findByText('2001')
    await selectKeyMenuAction(user, 'Edit')
    await user.click(
      screen.getByRole('button', { name: 'Fetch from upstream' })
    )
    expect(screen.getByRole('textbox', { name: 'Name' })).toBeVisible()

    await act(async () => {
      if (outcome === 'response') resolveOld({ data: conflict })
      else if (outcome === 'success') resolveOld({ data: staleSuccess })
      else rejectOld({ response: { status: 409, data: conflict } })
      await oldDiscovery.catch(() => {})
    })
    expect(screen.getByText('2001')).toBeVisible()
    expect(screen.queryByText('1001')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Add all' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'stale-key-model' })
    ).not.toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: 'Name' })).toBeVisible()
    expect(
      post.mock.calls.filter(([, body]) => {
        const params = body as { action: string; channel_id: number }
        return params.action === 'get_key_status' && params.channel_id === 7
      })
    ).toHaveLength(1)

    await act(async () => {
      resolveCurrent({
        data: { success: true, data: { models: ['current-key-model'] } },
      })
      await currentDiscovery
    })
    expect(
      await screen.findByRole('button', { name: 'current-key-model' })
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'Add all' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
  }
)

test('upstream preview offers separate empty Key selectors and confirms only chosen models with stable identities', async () => {
  const post = vi.spyOn(api, 'post').mockImplementation(async (url, body) => {
    if (url !== '/api/channel/multi_key/manage') {
      return { data: { success: true } }
    }
    const params = body as { action: string; apply?: boolean }
    if (params.action === 'sync_key_models' && params.apply) {
      return {
        data: {
          success: true,
          data: {
            results: [
              {
                key_index: 0,
                key_entry_id: '101',
                rev: 4,
                models: ['model-a', 'model-b'],
              },
              {
                key_index: 1,
                key_entry_id: '102',
                rev: 7,
                models: ['model-b', 'model-c'],
              },
            ],
            channel_models: ['model-a', 'model-b', 'model-c'],
            added_models: ['model-c'],
            applied: true,
          },
        },
      }
    }
    if (params.action === 'sync_key_models') {
      return {
        data: {
          success: true,
          data: {
            results: [
              {
                key_index: 0,
                key_entry_id: '101',
                rev: 3,
                key_preview: 'sk-abcd…wxyz',
                models: ['model-a', 'model-b'],
              },
              {
                key_index: 1,
                key_entry_id: '102',
                rev: 7,
                key_preview: 'sk-efgh…abcd',
                models: ['model-b', 'model-c'],
              },
              {
                key_index: 2,
                key_entry_id: '103',
                rev: 1,
                models: [],
                error: 'Bad key',
              },
              { key_index: 3, key_entry_id: '104', rev: 2, skipped: true },
            ],
            revision: 10,
            preview_token: 'preview-7',
            channel_models: ['model-a', 'model-b'],
            added_models: [],
            applied: false,
          },
        },
      }
    }
    return {
      data: {
        success: true,
        data: {
          keys: [keyStatus({ index: 0 }), keyStatus({ index: 1 })],
          total: 2,
          page: 1,
          page_size: 10,
          total_pages: 1,
          enabled_count: 1,
          manual_disabled_count: 1,
          auto_disabled_count: 0,
        },
      },
    }
  })
  render(
    <I18nextProvider i18n={i18n}>
      <DialogHarness />
    </I18nextProvider>
  )
  await screen.findByText('Allowed Models')
  const user = userEvent.setup()

  await user.click(
    screen.getByRole('button', { name: 'Sync models from upstream' })
  )

  expect(await screen.findByText('Models added to the channel')).toBeVisible()
  const first = screen.getByRole('group', { name: 'Models for Key 101' })
  const second = screen.getByRole('group', { name: 'Models for Key 102' })
  expect(
    within(first).getByRole('checkbox', { name: 'model-b' })
  ).not.toBeChecked()
  expect(
    within(second).getByRole('checkbox', { name: 'model-b' })
  ).not.toBeChecked()
  expect(screen.getByRole('button', { name: 'Apply' })).toBeDisabled()
  expect(screen.getByText('#3: Bad key')).toBeVisible()
  expect(
    within(screen.getByRole('group', { name: 'Models for Key 104' })).getByText(
      'Disabled keys are skipped'
    )
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({ channel_id: 7, action: 'sync_key_models' }),
    expect.anything()
  )

  expect(
    post.mock.calls.filter(([, body]) => (body as { apply?: boolean }).apply)
  ).toHaveLength(0)
  await user.click(within(first).getByRole('checkbox', { name: 'model-b' }))
  expect(
    within(second).getByRole('checkbox', { name: 'model-b' })
  ).not.toBeChecked()
  await user.click(within(second).getByRole('checkbox', { name: 'model-c' }))
  await user.click(screen.getByRole('button', { name: 'Apply' }))

  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Sync models from upstream' })
    ).not.toBeInTheDocument()
  )
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      channel_id: 7,
      action: 'sync_key_models',
      apply: true,
      expected_revision: 10,
      preview_token: 'preview-7',
      model_selections: [
        { key_entry_id: '101', rev: 3, models: ['model-b'], mode: 'replace' },
        { key_entry_id: '102', rev: 7, models: ['model-c'], mode: 'replace' },
      ],
    }),
    expect.anything()
  )
})

function mockSyncPreview(options: { failApply?: boolean } = {}) {
  const post = vi.spyOn(api, 'post')
  post.mockImplementation(async (url, body) => {
    if (url !== '/api/channel/multi_key/manage') {
      return { data: { success: true } }
    }
    const params = body as { action: string; apply?: boolean }
    if (params.action === 'sync_key_models' && params.apply) {
      if (options.failApply) {
        return { data: { success: false, message: 'Key scope update failed' } }
      }
      return {
        data: { success: true, data: { applied: true, added_models: [] } },
      }
    }
    if (params.action === 'sync_key_models') {
      return {
        data: {
          success: true,
          data: {
            results: [
              {
                key_index: 0,
                key_entry_id: '101',
                rev: 3,
                models: ['alpha-one', 'alpha-two', 'beta-one'],
              },
              {
                key_index: 1,
                key_entry_id: '102',
                rev: 7,
                models: ['alpha-nine', 'beta-nine'],
              },
            ],
            revision: 10,
            preview_token: 'preview-9',
            channel_models: ['channel-only'],
            added_models: [],
            applied: false,
          },
        },
      }
    }
    return {
      data: {
        success: true,
        data: {
          keys: [keyStatus({ index: 0 }), keyStatus({ index: 1 })],
          revision: 10,
          total: 2,
          page: 1,
          page_size: 10,
          total_pages: 1,
          enabled_count: 2,
        },
      },
    }
  })
  return post
}

async function openSyncPreview(options: { failApply?: boolean } = {}) {
  const post = mockSyncPreview(options)
  render(
    <I18nextProvider i18n={i18n}>
      <DialogHarness />
    </I18nextProvider>
  )
  await screen.findByText('Allowed Models')
  const user = userEvent.setup()
  await user.click(
    screen.getByRole('button', { name: 'Sync models from upstream' })
  )
  const first = await screen.findByRole('group', { name: 'Models for Key 101' })
  const second = screen.getByRole('group', { name: 'Models for Key 102' })
  return { post, user, first, second }
}

test('per-Key Select all and Clear change only currently visible models and keep hidden selections', async () => {
  const { post, user, first } = await openSyncPreview()
  const searchName = 'Search models...'
  const search = within(first).getByRole('textbox', { name: searchName })

  await user.type(search, 'alpha')
  expect(
    within(first).queryByRole('checkbox', { name: 'beta-one' })
  ).not.toBeInTheDocument()
  await user.click(within(first).getByRole('button', { name: 'Select all' }))
  expect(
    within(first).getByRole('checkbox', { name: 'alpha-one' })
  ).toBeChecked()
  expect(
    within(first).getByRole('checkbox', { name: 'alpha-two' })
  ).toBeChecked()

  // Narrowing the filter to one row proves Clear leaves hidden selections and
  // untouched models alone, and that nothing is written before Save.
  await user.clear(search)
  await user.type(search, 'alpha-one')
  await user.click(within(first).getByRole('button', { name: 'Clear' }))
  expect(
    within(first).getByRole('checkbox', { name: 'alpha-one' })
  ).not.toBeChecked()
  await user.clear(search)
  expect(
    within(first).getByRole('checkbox', { name: 'alpha-two' })
  ).toBeChecked()
  expect(
    within(first).getByRole('checkbox', { name: 'beta-one' })
  ).not.toBeChecked()
  expect(
    post.mock.calls.filter(([, body]) => (body as { apply?: boolean }).apply)
  ).toHaveLength(0)
})

test('the global Select all and Clear apply to every Key only for its visible filtered models', async () => {
  const { post, user, first, second } = await openSyncPreview()
  const searchName = 'Search models...'
  const toolbar = screen.getByRole('group', { name: 'All Keys' })
  await user.type(
    within(first).getByRole('textbox', { name: searchName }),
    'alpha'
  )
  await user.type(
    within(second).getByRole('textbox', { name: searchName }),
    'beta'
  )

  await user.click(within(toolbar).getByRole('button', { name: 'Select all' }))
  expect(
    within(first).getByRole('checkbox', { name: 'alpha-one' })
  ).toBeChecked()
  expect(
    within(second).getByRole('checkbox', { name: 'beta-nine' })
  ).toBeChecked()
  await user.clear(within(second).getByRole('textbox', { name: searchName }))
  expect(
    within(second).getByRole('checkbox', { name: 'alpha-nine' })
  ).not.toBeChecked()

  // Narrowing one Key's filter proves its hidden neighbours survive a Clear
  // that reaches every Key.
  await user.clear(within(first).getByRole('textbox', { name: searchName }))
  await user.type(
    within(first).getByRole('textbox', { name: searchName }),
    'alpha-one'
  )
  await user.click(within(toolbar).getByRole('button', { name: 'Clear' }))
  expect(
    within(first).getByRole('checkbox', { name: 'alpha-one' })
  ).not.toBeChecked()
  expect(
    within(second).getByRole('checkbox', { name: 'beta-nine' })
  ).not.toBeChecked()
  await user.clear(within(first).getByRole('textbox', { name: searchName }))
  expect(
    within(first).getByRole('checkbox', { name: 'alpha-two' })
  ).toBeChecked()

  expect(
    post.mock.calls.filter(([, body]) => (body as { apply?: boolean }).apply)
  ).toHaveLength(0)
  await user.type(
    within(second).getByRole('textbox', { name: searchName }),
    'beta'
  )
  await user.click(within(second).getByRole('button', { name: 'Select all' }))
  await user.click(screen.getByRole('button', { name: 'Apply' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        action: 'sync_key_models',
        apply: true,
        expected_revision: 10,
        preview_token: 'preview-9',
        model_selections: [
          {
            key_entry_id: '101',
            rev: 3,
            models: ['alpha-two'],
            mode: 'replace',
          },
          {
            key_entry_id: '102',
            rev: 7,
            models: ['beta-nine'],
            mode: 'replace',
          },
        ],
      }),
      expect.anything()
    )
  )
})

test('a successful Apply closes the sync dialog and reports success', async () => {
  const { user, first } = await openSyncPreview()
  const success = vi.spyOn(toast, 'success')
  await user.click(within(first).getByRole('checkbox', { name: 'alpha-one' }))
  await user.click(screen.getByRole('button', { name: 'Apply' }))

  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Sync models from upstream' })
    ).not.toBeInTheDocument()
  )
  expect(success).toHaveBeenCalledTimes(1)
})

test('a failed Apply keeps the sync dialog open with the error and the chosen models', async () => {
  const { post, user, first } = await openSyncPreview({ failApply: true })
  const error = vi.spyOn(toast, 'error')
  await user.click(within(first).getByRole('checkbox', { name: 'alpha-one' }))
  await user.click(screen.getByRole('button', { name: 'Apply' }))

  expect(await screen.findByText('Key scope update failed')).toBeVisible()
  expect(
    screen.getByRole('dialog', { name: 'Sync models from upstream' })
  ).toBeVisible()
  expect(
    within(first).getByRole('checkbox', { name: 'alpha-one' })
  ).toBeChecked()
  // The server leaves a rolled-back preview retryable, so Apply can be used again.
  expect(screen.getByRole('button', { name: 'Apply' })).toBeEnabled()
  expect(
    post.mock.calls.filter(([, body]) => (body as { apply?: boolean }).apply)
  ).toHaveLength(1)
  expect(error).not.toHaveBeenCalled()
})

test('the sync dialog applies replace by default and switches every submitted Key to append', async () => {
  const { post, user, first, second } = await openSyncPreview()
  const mode = screen.getByRole('group', { name: 'Apply fetched models' })
  const replaceMode = within(mode).getByRole('button', {
    name: 'Replace all',
  })
  const appendMode = within(mode).getByRole('button', {
    name: 'Append to list',
  })

  // Apply starts in replace mode so an untouched sync never silently merges.
  expect(replaceMode).toHaveAttribute('aria-pressed', 'true')
  expect(appendMode).toHaveAttribute('aria-pressed', 'false')
  expect(
    screen.getByText(
      'Each selected Key will use only the models you select for it.'
    )
  ).toBeVisible()

  await user.click(within(first).getByRole('checkbox', { name: 'alpha-one' }))
  await user.click(appendMode)
  expect(appendMode).toHaveAttribute('aria-pressed', 'true')
  expect(replaceMode).toHaveAttribute('aria-pressed', 'false')
  expect(
    screen.getByText(
      'Each selected Key keeps its current models and adds your selections.'
    )
  ).toBeVisible()
  await user.click(within(second).getByRole('checkbox', { name: 'beta-nine' }))
  await user.click(screen.getByRole('button', { name: 'Apply' }))

  // One Apply writes the chosen mode on every submitted Key, not just one.
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        action: 'sync_key_models',
        apply: true,
        preview_token: 'preview-9',
        model_selections: [
          {
            key_entry_id: '101',
            rev: 3,
            models: ['alpha-one'],
            mode: 'append',
          },
          {
            key_entry_id: '102',
            rev: 7,
            models: ['beta-nine'],
            mode: 'append',
          },
        ],
      }),
      expect.anything()
    )
  )
})

test('switching the sync mode back to replace submits replace for the next Apply', async () => {
  const { post, user, first } = await openSyncPreview()
  const mode = screen.getByRole('group', { name: 'Apply fetched models' })

  await user.click(within(mode).getByRole('button', { name: 'Append to list' }))
  await user.click(screen.getByRole('button', { name: 'Replace all' }))
  await user.click(within(first).getByRole('checkbox', { name: 'alpha-one' }))
  await user.click(screen.getByRole('button', { name: 'Apply' }))

  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      expect.objectContaining({
        apply: true,
        model_selections: [
          {
            key_entry_id: '101',
            rev: 3,
            models: ['alpha-one'],
            mode: 'replace',
          },
        ],
      }),
      expect.anything()
    )
  )
})

test('reopening the sync dialog resets a previously chosen append back to replace', async () => {
  const { user, first } = await openSyncPreview()
  const mode = () => screen.getByRole('group', { name: 'Apply fetched models' })

  await user.click(
    within(mode()).getByRole('button', { name: 'Append to list' })
  )
  expect(
    within(mode()).getByRole('button', { name: 'Append to list' })
  ).toHaveAttribute('aria-pressed', 'true')
  await user.click(within(first).getByRole('checkbox', { name: 'alpha-one' }))
  await user.click(screen.getByRole('button', { name: 'Apply' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Sync models from upstream' })
    ).not.toBeInTheDocument()
  )

  // A fresh opening must not inherit the append choice of the closed session.
  const reopen = screen.getByRole('button', {
    name: 'Sync models from upstream',
  })
  await waitFor(() => expect(reopen).toBeEnabled())
  await user.click(reopen)
  await screen.findByRole('group', { name: 'Models for Key 101' })
  expect(
    within(mode()).getByRole('button', { name: 'Replace all' })
  ).toHaveAttribute('aria-pressed', 'true')
  expect(
    within(mode()).getByRole('button', { name: 'Append to list' })
  ).toHaveAttribute('aria-pressed', 'false')
})
test.each(['all', 'allowlist'] as const)(
  'Replace all overwrites the %s Key list with the upstream models and drops models the upstream removed',
  async (scope) => {
    const onSave = vi.fn()
    const initialModels = scope === 'all' ? [] : ['saved-only', 'upstream-kept']
    vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: {
          key_entry_id: '1001',
          rev: 3,
          models: ['upstream-kept', 'upstream-new'],
        },
      },
    })
    render(
      <I18nextProvider i18n={i18n}>
        <MultiKeyModelsEditor
          channelId={7}
          keyIndex={0}
          keyEntryId='1001'
          expectedRev={3}
          initialScopeMode={scope}
          initialModels={initialModels}
          channelModels={['channel-only']}
          isSaving={false}
          onCancel={vi.fn()}
          onConflict={vi.fn()}
          onSave={onSave}
        />
      </I18nextProvider>
    )
    const user = userEvent.setup()
    const chips = () =>
      [...document.querySelectorAll('[data-slot="combobox-chip"]')].map(
        (chip) => chip.textContent
      )
    await user.click(
      screen.getByRole('button', { name: 'Fetch from upstream' })
    )
    const mode = await screen.findByRole('group', {
      name: 'Apply fetched models',
    })
    const appendMode = within(mode).getByRole('button', {
      name: 'Append to list',
    })
    const replaceMode = within(mode).getByRole('button', {
      name: 'Replace all',
    })
    expect(appendMode).toHaveAttribute('aria-pressed', 'true')
    expect(chips()).toEqual(initialModels)
    await user.click(replaceMode)
    // The fetched models that were not in the Key are added; the saved models
    // the upstream no longer serves are dropped.
    await user.click(
      screen.getByRole('button', { name: 'Replace with selected' })
    )
    expect(chips()).toEqual(['upstream-kept', 'upstream-new'])
    expect(screen.getByRole('switch', { name: 'All models' })).not.toBeChecked()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(onSave).toHaveBeenCalledExactlyOnceWith(
      ['upstream-kept', 'upstream-new'],
      'allowlist'
    )
  }
)

test('Replace all keeps only the models the upstream still serves', async () => {
  const onSave = vi.fn()
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: { key_entry_id: '1001', rev: 3, models: ['alpha'] },
    },
  })
  render(
    <I18nextProvider i18n={i18n}>
      <MultiKeyModelsEditor
        channelId={7}
        keyIndex={0}
        keyEntryId='1001'
        expectedRev={3}
        initialScopeMode='allowlist'
        initialModels={['alpha', 'deleted-upstream']}
        channelModels={[]}
        isSaving={false}
        onCancel={vi.fn()}
        onConflict={vi.fn()}
        onSave={onSave}
      />
    </I18nextProvider>
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Fetch from upstream' }))
  const mode = await screen.findByRole('group', {
    name: 'Apply fetched models',
  })
  await user.click(within(mode).getByRole('button', { name: 'Replace all' }))
  await user.click(
    screen.getByRole('button', { name: 'Replace with selected' })
  )
  expect(
    [...document.querySelectorAll('[data-slot="combobox-chip"]')].map(
      (chip) => chip.textContent
    )
  ).toEqual(['alpha'])
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(onSave).toHaveBeenCalledExactlyOnceWith(['alpha'], 'allowlist')
})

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
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api, type ApiRequestConfig } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { channelsQueryKeys } from '../../lib'
import type { Channel, KeyStatus, MultiKeyStatusResponse } from '../../types'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { ChannelTestDialog } from '../dialogs/channel-test-dialog'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

let client: QueryClient
const originalAuth = useAuthStore.getState().auth

function makeChannel(overrides: Partial<Channel> = {}): Channel {
  return {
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
    ...overrides,
  }
}

function DialogHarness({ channel }: { channel: Channel }) {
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
          <OpenWithRow channel={channel} />
        </ChannelsProvider>
      </RouterContextProvider>
    </QueryClientProvider>
  )
}

function OpenWithRow({ channel }: { channel: Channel }) {
  const { setCurrentRow } = useChannels()
  const [open, setOpen] = useState(true)
  useEffect(() => {
    setCurrentRow(channel)
  }, [channel, setCurrentRow])
  return (
    <>
      <button type='button' onClick={() => setOpen(true)}>
        Open test dialog
      </button>
      <ChannelTestDialog open={open} onOpenChange={setOpen} />
    </>
  )
}

function mockChannelTest(
  keys: KeyStatus[],
  channelInfo?: Channel['channel_info']
) {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/channel/test/7') {
      return {
        data: { success: true, message: '', data: { response_time: 12 } },
      }
    }
    return { data: { success: true } }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url, body) => {
    const requestedPage = (body as { page?: number } | undefined)?.page ?? 1
    if (url === '/api/channel/multi_key/manage') {
      return {
        data: {
          success: true,
          data: {
            keys: keys.map((key) => ({
              id: String(101 + key.index),
              rev: 1,
              scope_mode: 'all',
              ...key,
            })),
            total: Math.max(keys.length, channelInfo?.multi_key_size ?? 0),
            page: requestedPage,
            page_size: 100,
            total_pages: Math.max(
              1,
              Math.ceil((channelInfo?.multi_key_size ?? keys.length) / 100)
            ),
            enabled_count: keys.filter((key) => key.status === 1).length,
            manual_disabled_count: 0,
            auto_disabled_count: 0,
          },
        },
      }
    }
    return { data: { success: true } }
  })
  return { get, post }
}

function renderDialog(channel: Channel, keys: KeyStatus[]) {
  const mocks = mockChannelTest(keys, channel.channel_info)
  render(
    <I18nextProvider i18n={i18n}>
      <DialogHarness channel={channel} />
    </I18nextProvider>
  )
  return mocks
}

async function testModelRow(model: string) {
  const rows = await screen.findAllByRole('row')
  const row = rows.find((candidate) => within(candidate).queryByText(model))
  if (!row) throw new Error(`row for ${model} not found`)
  return within(row)
}

beforeEach(() => {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    },
  })
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
})

test.each([
  {
    type: 1,
    protocol: 'messages' as const,
    setting: '{"supported_endpoints":["messages"]}',
    compact: false,
  },
  { type: 14, protocol: 'chat' as const, setting: '', compact: false },
  {
    type: 1,
    protocol: 'responses' as const,
    setting: '{"supported_endpoints":["responses"]}',
    compact: true,
  },
])(
  'a type $type Key pinned to $protocol offers converted text clients without extra probes',
  async ({ type, protocol, setting, compact }) => {
    const { get } = renderDialog(makeChannel({ type, setting }), [
      {
        id: '9007199254740995',
        rev: 4,
        index: 0,
        status: 1,
        key_preview: 'same…key',
        upstream_protocol: protocol,
      },
      {
        id: '9007199254740997',
        rev: 7,
        index: 1,
        status: 1,
        key_preview: 'same…key',
      },
    ])
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('combobox', { name: 'Tested key' })
    )
    await user.click(
      await screen.findByRole('option', { name: '1 · same…key · Enabled' })
    )
    await user.click(screen.getByRole('button', { name: 'Settings' }))
    await user.click(
      await screen.findByRole('combobox', { name: 'Endpoint Type' })
    )
    const list = within(await screen.findByRole('listbox'))
    expect(
      list.getByRole('option', { name: 'OpenAI (/v1/chat/completions)' })
    ).toBeVisible()
    expect(
      list.getByRole('option', { name: 'Anthropic (/v1/messages)' })
    ).toBeVisible()
    const responses = list.getByRole('option', {
      name: 'OpenAI Responses (/v1/responses)',
    })
    expect(responses).toBeVisible()
    expect(
      Boolean(
        list.queryByRole('option', {
          name: 'OpenAI Response Compaction (/v1/responses/compact)',
        })
      )
    ).toBe(compact)
    expect(
      list.queryByRole('option', { name: 'Embeddings (/v1/embeddings)' })
    ).not.toBeInTheDocument()
    expect(
      get.mock.calls.filter(([url]) => url === '/api/channel/test/7')
    ).toHaveLength(0)
    await user.click(responses)
    await user.keyboard('{Escape}')
    await user.click(
      (await testModelRow('model-a')).getByRole('button', {
        name: 'Test Connection',
      })
    )
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/channel/test/7',
        expect.objectContaining({
          params: {
            model: 'model-a',
            stream: true,
            endpoint_type: 'openai-response',
            key_index: 0,
            key_entry_id: '9007199254740995',
            expected_rev: 4,
          },
        })
      )
    )
    expect(
      get.mock.calls.filter(([url]) => url === '/api/channel/test/7')
    ).toHaveLength(1)
  }
)

test.each([
  { protocol: 'messages' as const, label: 'Anthropic (/v1/messages)' },
  { protocol: 'chat' as const, label: 'OpenAI (/v1/chat/completions)' },
  { protocol: 'responses' as const, label: 'OpenAI Responses (/v1/responses)' },
])(
  'passthrough with a $protocol Key offers no converted client entrypoint',
  async ({ protocol, label }) => {
    const { get } = renderDialog(
      makeChannel({ setting: '{"pass_through_body_enabled":true}' }),
      [
        {
          index: 0,
          status: 1,
          key_preview: 'key…one',
          upstream_protocol: protocol,
        },
        { index: 1, status: 1, key_preview: 'key…two' },
      ]
    )
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('combobox', { name: 'Tested key' })
    )
    await user.click(
      await screen.findByRole('option', { name: '1 · key…one · Enabled' })
    )
    await user.click(screen.getByRole('button', { name: 'Settings' }))
    await user.click(
      await screen.findByRole('combobox', { name: 'Endpoint Type' })
    )
    const labels = within(await screen.findByRole('listbox'))
      .getAllByRole('option')
      .map((option) => option.textContent)
    const expected = [label]
    if (protocol === 'responses') {
      expected.splice(
        1,
        0,
        'OpenAI Response Compaction (/v1/responses/compact)'
      )
    }
    expect(labels).toEqual(expected)
    expect(
      get.mock.calls.filter(([url]) => url === '/api/channel/test/7')
    ).toHaveLength(0)
  }
)

test('an inherited Key retains channel capabilities after switching from a pinned Chat Key', async () => {
  renderDialog(makeChannel({ setting: '{"supported_endpoints":["chat"]}' }), [
    { index: 0, status: 1, key_preview: 'key…one', upstream_protocol: 'chat' },
    {
      index: 1,
      status: 1,
      key_preview: 'key…two',
      upstream_protocol: 'inherit',
    },
  ])
  const user = userEvent.setup()
  await user.click(await screen.findByRole('combobox', { name: 'Tested key' }))
  await user.click(
    await screen.findByRole('option', { name: '1 · key…one · Enabled' })
  )
  await user.click(screen.getByRole('button', { name: 'Settings' }))
  await user.click(
    await screen.findByRole('combobox', { name: 'Endpoint Type' })
  )
  await user.click(
    await screen.findByRole('option', {
      name: 'OpenAI Responses (/v1/responses)',
    })
  )
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('combobox', { name: 'Tested key' }))
  await user.click(
    await screen.findByRole('option', { name: '2 · key…two · Enabled' })
  )
  await user.click(screen.getByRole('button', { name: 'Settings' }))
  expect(
    await screen.findByRole('combobox', { name: 'Endpoint Type' })
  ).toHaveValue('Auto detect (default)')
  await user.click(screen.getByRole('combobox', { name: 'Endpoint Type' }))
  const list = within(await screen.findByRole('listbox'))
  expect(
    list.queryByRole('option', { name: 'OpenAI Responses (/v1/responses)' })
  ).not.toBeInTheDocument()
  expect(
    list.queryByRole('option', {
      name: 'OpenAI Response Compaction (/v1/responses/compact)',
    })
  ).not.toBeInTheDocument()
  expect(
    list.getByRole('option', { name: 'Embeddings (/v1/embeddings)' })
  ).toBeVisible()
})

test('a multi-key channel offers an automatic and a per-key choice', async () => {
  renderDialog(makeChannel(), [
    { index: 0, status: 1, key_preview: 'sk-…mnop' },
    { index: 1, status: 2, key_preview: '…67' },
  ])

  const select = await screen.findByRole('combobox', { name: 'Tested key' })
  expect(
    screen.queryByText(
      'Choose which key this test uses. Auto tests the key that serves the tested model.'
    )
  ).not.toBeInTheDocument()
  await userEvent.setup().click(select)

  expect(
    await screen.findByRole('option', { name: 'Auto (by tested model)' })
  ).toBeVisible()
  expect(
    screen.getByRole('option', { name: '1 · sk-…mnop · Enabled' })
  ).toBeVisible()
  expect(
    screen.getByRole('option', { name: '2 · …67 · Disabled' })
  ).toBeVisible()
})

test('a single-key channel loads its protocol without showing a key choice or starting a probe', async () => {
  const { post, get } = renderDialog(
    makeChannel({
      channel_info: {
        is_multi_key: false,
        multi_key_size: 1,
        multi_key_polling_index: 0,
        multi_key_mode: 'random',
      },
    }),
    [{ index: 0, status: 1, upstream_protocol: 'messages' }]
  )

  await screen.findByText('model-a')
  expect(
    screen.queryByRole('combobox', { name: 'Tested key' })
  ).not.toBeInTheDocument()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/multi_key/manage',
    expect.objectContaining({
      channel_id: 7,
      action: 'get_key_status',
      page_size: 1,
    }),
    expect.anything()
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Settings' }))
  await user.click(
    await screen.findByRole('combobox', { name: 'Endpoint Type' })
  )
  const list = within(await screen.findByRole('listbox'))
  expect(
    list.getByRole('option', { name: 'OpenAI Responses (/v1/responses)' })
  ).toBeVisible()
  expect(
    list.queryByRole('option', { name: 'Embeddings (/v1/embeddings)' })
  ).not.toBeInTheDocument()
  expect(get).not.toHaveBeenCalled()
})

test.each([
  { protocol: 'messages' as const, endpoints: ['responses'] },
  { protocol: 'chat' as const, endpoints: ['messages'] },
  { protocol: 'responses' as const, endpoints: ['chat'] },
])(
  'a $protocol Key excluded by the channel cannot start diagnostics in all-channel mode',
  async ({ protocol, endpoints }) => {
    const { get } = renderDialog(
      makeChannel({
        setting: JSON.stringify({ supported_endpoints: endpoints }),
      }),
      [{ index: 0, status: 1, upstream_protocol: protocol }]
    )
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('combobox', { name: 'Tested key' })
    )
    await user.click(
      await screen.findByRole('option', { name: '1 · - · Enabled' })
    )
    expect(await screen.findByRole('status')).toHaveTextContent(
      'This channel does not support a compatible upstream endpoint for this request'
    )
    expect(
      screen.getByRole('button', { name: 'Test all 0 models' })
    ).toBeDisabled()
    await user.click(screen.getByRole('switch', { name: 'All channel models' }))
    const batch = screen.getByRole('button', { name: 'Test all 0 models' })
    expect(batch).toBeDisabled()
    await user.click(batch)
    expect(
      screen.queryByRole('button', { name: 'Test Connection' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Failed')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: /Delete failed models/ })
    ).not.toBeInTheDocument()
    expect(get).not.toHaveBeenCalled()
  }
)

test.each(['business', 'network', 'missing'])(
  'a single-Key %s metadata failure blocks probes and supports retry',
  async (failure) => {
    const { post, get } = mockChannelTest([
      { index: 0, status: 1, upstream_protocol: 'chat' },
    ])
    if (failure === 'network') {
      post.mockRejectedValueOnce(new Error('unavailable'))
    } else {
      post.mockResolvedValueOnce({
        data: {
          success: failure === 'missing',
          message: 'Failed to load key status',
        },
      })
    }
    render(
      <I18nextProvider i18n={i18n}>
        <DialogHarness
          channel={makeChannel({
            channel_info: {
              is_multi_key: false,
              multi_key_size: 1,
              multi_key_polling_index: 0,
              multi_key_mode: 'random',
            },
          })}
        />
      </I18nextProvider>
    )
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Retry' }))
    expect(get).not.toHaveBeenCalled()
    await screen.findByText('model-a')
    expect(
      screen.queryByRole('combobox', { name: 'Tested key' })
    ).not.toBeInTheDocument()
    await user.click(
      (await testModelRow('model-a')).getByRole('button', {
        name: 'Test Connection',
      })
    )
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(
        '/api/channel/test/7',
        expect.objectContaining({ params: { model: 'model-a', stream: true } })
      )
    )
  }
)

test('an automatic test defaults to streaming without pinning a key', async () => {
  const { get } = renderDialog(makeChannel(), [
    { index: 0, status: 1, key_preview: 'sk-…mnop' },
  ])

  // Wait for the key list to settle: its render is what enables the dialog body.
  await screen.findByRole('combobox', { name: 'Tested key' })
  const row = await testModelRow('model-a')
  await userEvent
    .setup()
    .click(row.getByRole('button', { name: 'Test Connection' }))

  await waitFor(() => expect(get).toHaveBeenCalled())
  const [, config] = get.mock.calls.find(
    ([url]) => url === '/api/channel/test/7'
  ) as [string, { params: Record<string, unknown> }]
  expect(config.params).toEqual({ model: 'model-a', stream: true })
  expect(config.params).not.toHaveProperty('key_index')
})

test('a named key is tested even when it is disabled', async () => {
  const { get } = renderDialog(makeChannel(), [
    { index: 0, status: 1, key_preview: 'sk-…mnop' },
    { index: 1, status: 2, key_preview: '…67' },
  ])
  const user = userEvent.setup()

  await user.click(await screen.findByRole('combobox', { name: 'Tested key' }))
  await user.click(
    await screen.findByRole('option', { name: '2 · …67 · Disabled' })
  )

  const row = await testModelRow('model-a')
  await user.click(row.getByRole('button', { name: 'Test Connection' }))

  await waitFor(() => expect(get).toHaveBeenCalled())
  const [, config] = get.mock.calls.find(
    ([url]) => url === '/api/channel/test/7'
  ) as [string, { params: Record<string, unknown> }]
  expect(config.params).toEqual({
    model: 'model-a',
    stream: true,
    key_index: 1,
    key_entry_id: '102',
    expected_rev: 1,
  })
})

test.each<{
  label: string
  models: string[]
  scopeMode?: KeyStatus['scope_mode']
  visible: string[]
}>([
  {
    label: 'a legacy key scoped to another model',
    models: ['model-b'],
    visible: ['model-b'],
  },
  {
    label: 'an explicit nonempty allowlist',
    models: ['model-b'],
    scopeMode: 'allowlist',
    visible: ['model-b'],
  },
  {
    label: 'an explicit empty allowlist',
    models: [],
    scopeMode: 'allowlist',
    visible: [],
  },
  {
    label: 'an empty legacy scope without an explicit all-model choice',
    models: [],
    visible: [],
  },
  {
    label: 'an all-model key',
    models: [],
    scopeMode: 'all',
    visible: ['model-a', 'model-b'],
  },
  {
    label: 'a saved model list with a stale all mode',
    models: ['model-b'],
    scopeMode: 'all',
    visible: ['model-b'],
  },
])(
  '$label filters visible and tested models without fallback',
  async ({ models, scopeMode, visible }) => {
    const { get } = renderDialog(makeChannel(), [
      {
        index: 0,
        status: 1,
        key_preview: 'sk-…mnop',
        models,
        scope_mode: scopeMode,
      },
      { index: 1, status: 1, key_preview: '…67' },
    ])
    const user = userEvent.setup()

    await user.click(
      await screen.findByRole('combobox', { name: 'Tested key' })
    )
    await user.click(
      await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
    )

    const table = screen.getByRole('table')
    for (const model of ['model-a', 'model-b']) {
      expect(within(table).queryByText(model) !== null).toBe(
        visible.includes(model)
      )
    }
    const batch = screen.getByRole('button', {
      name: `Test all ${visible.length} models`,
    })
    if (!visible.length) {
      expect(batch).toBeDisabled()
      expect(
        within(table).queryByRole('button', { name: 'Test Connection' })
      ).not.toBeInTheDocument()
      expect(get).not.toHaveBeenCalled()
      return
    }

    await user.click(batch)
    await waitFor(() =>
      expect(
        screen.getByRole('button', {
          name: `Test all ${visible.length} models`,
        })
      ).toBeEnabled()
    )
    expect(
      get.mock.calls.map(([url, config]) => ({ url, params: config?.params }))
    ).toEqual(
      visible.map((model) => ({
        url: '/api/channel/test/7',
        params: {
          model,
          stream: true,
          key_index: 0,
          key_entry_id: '101',
          expected_rev: 1,
        },
      }))
    )
  }
)

test.each(['all', 'allowlist', undefined] as const)(
  'a Key with a complete saved list and %s scope filters out later channel-only models and keeps Key-only names',
  async (scopeMode) => {
    const { get } = renderDialog(
      makeChannel({ models: 'model-a,model-b,channel-only' }),
      [
        {
          index: 0,
          status: 1,
          key_preview: 'sk-…mnop',
          scope_mode: scopeMode,
          models: ['model-a', 'model-b', 'key-only'],
          // An older server projected only the channel catalog. Saved names
          // must neither gain channel-only names nor lose Key-only names.
          testable_models: ['model-a', 'model-b', 'channel-only'],
        },
      ]
    )
    const user = userEvent.setup()
    const selector = await screen.findByRole('combobox', { name: 'Tested key' })
    const autoTable = screen.getByRole('table')
    expect(within(autoTable).getByText('channel-only')).toBeVisible()
    expect(within(autoTable).queryByText('key-only')).not.toBeInTheDocument()
    await user.click(selector)
    await user.click(
      await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
    )
    const keyTable = screen.getByRole('table')
    for (const model of ['model-a', 'model-b', 'key-only']) {
      expect(within(keyTable).getByText(model)).toBeVisible()
    }
    expect(within(keyTable).queryByText('channel-only')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Test all 3 models' }))
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Test all 3 models' })
      ).toBeEnabled()
    )
    expect(get.mock.calls.map(([, config]) => config?.params)).toEqual(
      ['model-a', 'model-b', 'key-only'].map((model) => ({
        model,
        stream: true,
        key_index: 0,
        key_entry_id: '101',
        expected_rev: 1,
      }))
    )
    await user.click(selector)
    await user.click(
      await screen.findByRole('option', { name: 'Auto (by tested model)' })
    )
    const restored = screen.getByRole('table')
    expect(within(restored).getByText('channel-only')).toBeVisible()
    expect(within(restored).queryByText('key-only')).not.toBeInTheDocument()
  }
)

test.each([
  {
    scope: 'selected-Key',
    allChannelModels: false,
    matchingModel: 'model-b',
    allModels: ['model-b', 'model-c'],
  },
  {
    scope: 'all-channel',
    allChannelModels: true,
    matchingModel: 'model-a',
    allModels: ['model-a', 'model-b', 'model-c'],
  },
])(
  'filtering $scope models keeps the batch count and dispatch within the matching models',
  async ({ allChannelModels, matchingModel, allModels }) => {
    const { get } = renderDialog(
      makeChannel({ models: 'model-a,model-b,model-c' }),
      [
        {
          id: '101',
          rev: 3,
          index: 0,
          status: 1,
          key_preview: 'sk-…mnop',
          scope_mode: 'allowlist',
          models: ['model-b', 'model-c'],
        },
      ]
    )
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('combobox', { name: 'Tested key' })
    )
    await user.click(
      await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
    )
    if (allChannelModels) {
      await user.click(
        screen.getByRole('switch', { name: 'All channel models' })
      )
    }
    expect(
      screen.getByRole('button', {
        name: `Test all ${allModels.length} models`,
      })
    ).toBeEnabled()

    const filter = screen.getByPlaceholderText('Filter models...')
    await user.type(filter, matchingModel)
    await user.click(
      screen.getByRole('button', { name: 'Test 1 matching models' })
    )
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Test 1 matching models' })
      ).toBeEnabled()
    )
    const scopeParams = allChannelModels ? { model_scope: 'all' } : {}
    expect(get.mock.calls.map(([, config]) => config?.params)).toEqual([
      {
        model: matchingModel,
        stream: true,
        key_index: 0,
        key_entry_id: '101',
        expected_rev: 3,
        ...scopeParams,
      },
    ])

    await user.clear(filter)
    await user.click(
      screen.getByRole('button', {
        name: `Test all ${allModels.length} models`,
      })
    )
    await waitFor(() =>
      expect(
        screen.getByRole('button', {
          name: `Test all ${allModels.length} models`,
        })
      ).toBeEnabled()
    )
    expect(get.mock.calls.slice(1).map(([, config]) => config?.params)).toEqual(
      allModels.map((model) => ({
        model,
        stream: true,
        key_index: 0,
        key_entry_id: '101',
        expected_rev: 3,
        ...scopeParams,
      }))
    )

    await user.type(filter, 'missing-model')
    const emptyBatch = screen.getByRole('button', {
      name: 'Test 0 matching models',
    })
    expect(emptyBatch).toBeDisabled()
    await user.click(emptyBatch)
    expect(get).toHaveBeenCalledTimes(1 + allModels.length)
  }
)

test('a custom prompt keeps the saved Key-only scope and exact stable allocation', async () => {
  const custom = 'Reply with "Key OK"\n测试 👋 + & = # ?'
  const { get, post } = renderDialog(
    makeChannel({ models: 'model-a,model-b,channel-only' }),
    [
      {
        id: '9007199254740995',
        rev: 7,
        index: 1,
        status: 1,
        key_preview: 'same…key',
        scope_mode: 'all',
        models: ['model-b', 'key-only'],
        testable_models: ['model-a', 'model-b', 'channel-only'],
      },
    ]
  )
  const user = userEvent.setup()
  await user.click(await screen.findByRole('combobox', { name: 'Tested key' }))
  await user.click(
    await screen.findByRole('option', { name: '2 · same…key · Enabled' })
  )
  fireEvent.change(
    await screen.findByRole('textbox', { name: 'Test prompt' }),
    {
      target: { value: ` \n ${custom} \t ` },
    }
  )
  const models = screen.getByRole('region', { name: 'Channel models' })
  expect(within(models).getByText('model-b')).toBeVisible()
  expect(within(models).getByText('key-only')).toBeVisible()
  expect(within(models).queryByText('model-a')).not.toBeInTheDocument()
  expect(within(models).queryByText('channel-only')).not.toBeInTheDocument()
  await user.click(
    (await testModelRow('key-only')).getByRole('button', {
      name: 'Test Connection',
    })
  )
  await waitFor(() => expect(get).toHaveBeenCalledTimes(1))
  expect(get).toHaveBeenCalledWith(
    '/api/channel/test/7',
    expect.objectContaining({
      params: {
        model: 'key-only',
        stream: true,
        key_index: 1,
        key_entry_id: '9007199254740995',
        expected_rev: 7,
        prompt: custom,
      },
    })
  )
  expect(
    post.mock.calls.every(
      ([, body]) => (body as { action: string }).action === 'get_key_status'
    )
  ).toBe(true)
})

test('all-channel mode tests an out-of-scope model with its selected identity and saves only on explicit add', async () => {
  const { get, post } = renderDialog(makeChannel(), [
    {
      index: 0,
      id: '101',
      rev: 3,
      status: 1,
      key_preview: 'sk-…mnop',
      models: ['model-b'],
      scope_mode: 'allowlist',
    },
    {
      index: 1,
      id: '102',
      rev: 7,
      status: 1,
      key_preview: '…67',
      scope_mode: 'all',
    },
  ])
  const user = userEvent.setup()
  await user.click(await screen.findByRole('combobox', { name: 'Tested key' }))
  await user.click(
    await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
  )
  expect(screen.queryByText('model-a')).not.toBeInTheDocument()
  await user.click(screen.getByRole('switch', { name: 'All channel models' }))
  const row = await testModelRow('model-a')
  fireEvent.change(
    await screen.findByRole('textbox', { name: 'Test prompt' }),
    {
      target: { value: ' \n All-channel diagnostic instruction 👋 \t ' },
    }
  )
  await user.click(row.getByRole('button', { name: 'Test Connection' }))
  expect(await row.findByRole('button', { name: 'Add to key' })).toBeVisible()
  expect(get).toHaveBeenCalledWith(
    '/api/channel/test/7',
    expect.objectContaining({
      params: {
        model: 'model-a',
        stream: true,
        key_index: 0,
        key_entry_id: '101',
        expected_rev: 3,
        model_scope: 'all',
        prompt: 'All-channel diagnostic instruction 👋',
      },
    })
  )
  expect(
    post.mock.calls.filter(
      ([, body]) => (body as { action: string }).action === 'set_key_models'
    )
  ).toHaveLength(0)
  post.mockResolvedValueOnce({
    data: {
      success: true,
      data: { revision: 8, channel_models: ['model-a', 'model-b'] },
    },
  })
  await user.click(row.getByRole('button', { name: 'Add to key' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/multi_key/manage',
      {
        channel_id: 7,
        action: 'set_key_models',
        key_index: undefined,
        key_entry_id: '101',
        expected_rev: 3,
        scope_mode: undefined,
        models: ['model-a'],
        add_models: true,
      },
      expect.objectContaining({ singleUseAuthorization: true })
    )
  )
})

test('turning all-channel mode off resets results and automatic tests never carry its scope override', async () => {
  const { get } = renderDialog(makeChannel(), [
    {
      index: 0,
      status: 1,
      key_preview: 'sk-…mnop',
      models: ['model-b'],
      scope_mode: 'allowlist',
    },
  ])
  const user = userEvent.setup()
  const key = await screen.findByRole('combobox', { name: 'Tested key' })
  await user.click(key)
  await user.click(
    await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
  )
  const scope = screen.getByRole('switch', { name: 'All channel models' })
  await user.click(scope)
  expect((await testModelRow('model-a')).getByText('Not tested')).toBeVisible()
  await user.click(scope)
  expect(screen.queryByText('model-a')).not.toBeInTheDocument()
  await user.click(scope)
  await user.click(key)
  await user.click(
    await screen.findByRole('option', { name: 'Auto (by tested model)' })
  )
  const row = await testModelRow('model-a')
  await user.click(row.getByRole('button', { name: 'Test Connection' }))
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith(
      '/api/channel/test/7',
      expect.objectContaining({ params: { model: 'model-a', stream: true } })
    )
  )
  expect(
    row.queryByRole('button', { name: 'Add to key' })
  ).not.toBeInTheDocument()
})

test('switching keys resets pagination and hidden model selection', async () => {
  const models = Array.from(
    { length: 31 },
    (_, index) => `model-${String(index + 1).padStart(2, '0')}`
  )
  const { get } = renderDialog(makeChannel({ models: models.join(',') }), [
    {
      index: 0,
      status: 1,
      key_preview: 'sk-…mnop',
      models: ['model-01'],
      scope_mode: 'allowlist',
    },
    { index: 1, status: 1, key_preview: '…67', scope_mode: 'all' },
  ])
  const user = userEvent.setup()
  const key = await screen.findByRole('combobox', { name: 'Tested key' })

  await user.click(screen.getByRole('button', { name: 'Go to next page' }))
  await user.click(
    await screen.findByRole('checkbox', { name: 'Select model model-31' })
  )
  expect(
    screen.getByRole('button', { name: 'Copy selected models' })
  ).toBeVisible()
  await user.click(key)
  await user.click(
    await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
  )

  expect(await screen.findByText('model-01')).toBeVisible()
  expect(screen.queryByText('model-31')).not.toBeInTheDocument()
  expect(
    screen.getByRole('checkbox', { name: 'Select model model-01' })
  ).not.toBeChecked()
  expect(
    screen.getByRole('button', { name: 'Go to previous page' })
  ).toBeDisabled()
  expect(
    screen.queryByRole('button', { name: 'Copy selected models' })
  ).not.toBeInTheDocument()

  await user.click(key)
  await user.click(
    await screen.findByRole('option', { name: 'Auto (by tested model)' })
  )
  expect(
    screen.getByRole('button', { name: 'Test all 31 models' })
  ).toBeEnabled()
  await user.click(screen.getByRole('button', { name: 'Go to next page' }))
  expect(
    await screen.findByRole('checkbox', { name: 'Select model model-31' })
  ).not.toBeChecked()
  expect(get).not.toHaveBeenCalled()
})

test('the selected key cannot change while its test is pending', async () => {
  const { get } = renderDialog(makeChannel(), [
    { index: 0, status: 1, key_preview: 'sk-…mnop' },
    { index: 1, status: 1, key_preview: '…67' },
  ])
  const user = userEvent.setup()
  const key = await screen.findByRole('combobox', { name: 'Tested key' })
  await user.click(key)
  await user.click(
    await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
  )
  let finishTest!: () => void
  get.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finishTest = () =>
          resolve({ data: { success: true, message: '', time: 0.012 } })
      })
  )
  const row = await testModelRow('model-a')
  await user.click(row.getByRole('button', { name: 'Test Connection' }))

  expect(key).toBeDisabled()
  finishTest()
  await waitFor(() => expect(key).toBeEnabled())
  expect(get).toHaveBeenCalledWith(
    '/api/channel/test/7',
    expect.objectContaining({
      params: {
        model: 'model-a',
        stream: true,
        key_index: 0,
        key_entry_id: '101',
        expected_rev: 1,
      },
    })
  )
})

test('batch probes finish independently and closing cancels every pending model', async () => {
  const { get } = renderDialog(makeChannel(), [
    { index: 0, status: 1, key_preview: 'sk-…mnop' },
  ])
  const pending: Array<{
    signal: { readonly aborted: boolean }
    finish: () => void
  }> = []
  get.mockImplementation((_url, config) => {
    if (!config?.signal) throw new Error('Missing probe cancellation signal')
    const signal = config.signal
    return new Promise((resolve) => {
      pending.push({
        signal,
        finish: () =>
          resolve({ data: { success: true, message: '', time: 0.012 } }),
      })
    })
  })
  const user = userEvent.setup()
  await screen.findByRole('combobox', { name: 'Tested key' })
  await user.click(screen.getByRole('button', { name: 'Test all 2 models' }))
  await waitFor(() => expect(pending).toHaveLength(2))
  expect(pending.map(({ signal }) => signal.aborted)).toEqual([false, false])
  await act(async () => {
    for (const request of pending) request.finish()
  })
  await waitFor(() => expect(screen.getAllByText('Success')).toHaveLength(2))

  pending.length = 0
  await user.click(screen.getByRole('button', { name: 'Test all 2 models' }))
  await waitFor(() => expect(pending).toHaveLength(2))
  const footer = screen
    .getByRole('dialog')
    .querySelector<HTMLElement>('[data-slot="dialog-footer"]')
  if (!footer) throw new Error('Missing channel test dialog footer')
  await user.click(within(footer).getByRole('button', { name: 'Close' }))
  expect(pending.map(({ signal }) => signal.aborted)).toEqual([true, true])
  await act(async () => {
    for (const request of pending) request.finish()
  })
  expect(screen.queryByText('Success')).not.toBeInTheDocument()
})

test('replacing a pending batch prevents its remaining models from dispatching after a new batch starts', async () => {
  const oldModels = [
    'old-1',
    'old-2',
    'old-3',
    'old-4',
    'old-5',
    'old-6',
    'old-7',
  ]
  const newModels = ['new-1', 'new-2', 'new-3', 'new-4', 'new-5', 'new-6']
  const { get } = mockChannelTest([
    { index: 0, status: 1, key_preview: 'sk-…mnop' },
  ])
  const pending: Array<{
    model: string
    signal: { readonly aborted: boolean }
    finish: () => void
  }> = []
  get.mockImplementation((_url: string, config?: ApiRequestConfig) => {
    const model = config?.params?.model
    if (typeof model !== 'string' || !config?.signal) {
      throw new Error('Missing model or probe cancellation signal')
    }
    const signal = config.signal
    return new Promise((resolve) => {
      pending.push({
        model,
        signal,
        finish: () =>
          resolve({ data: { success: true, message: '', time: 0.012 } }),
      })
    })
  })
  const view = render(
    <I18nextProvider i18n={i18n}>
      <DialogHarness channel={makeChannel({ models: oldModels.join(',') })} />
    </I18nextProvider>
  )
  const user = userEvent.setup()
  await screen.findByRole('combobox', { name: 'Tested key' })
  await user.click(screen.getByRole('button', { name: 'Test all 7 models' }))
  await waitFor(() => expect(pending).toHaveLength(5))
  const abandoned = [...pending]

  view.rerender(
    <I18nextProvider i18n={i18n}>
      <DialogHarness channel={makeChannel({ models: newModels.join(',') })} />
    </I18nextProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'Test all 6 models' })
  )
  await waitFor(() => expect(pending).toHaveLength(10))
  expect(abandoned.map(({ signal }) => signal.aborted)).toEqual([
    true,
    true,
    true,
    true,
    true,
  ])
  const replacement = pending.slice(5)

  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  try {
    await act(async () => {
      for (const request of abandoned) request.finish()
    })
    await act(async () => {
      await vi.runOnlyPendingTimersAsync()
    })
    expect(pending.map(({ model }) => model)).toEqual([
      ...oldModels.slice(0, 5),
      ...newModels.slice(0, 5),
    ])
    expect(screen.getByRole('button', { name: 'Stop testing' })).toBeEnabled()
    expect(replacement.map(({ signal }) => signal.aborted)).toEqual([
      false,
      false,
      false,
      false,
      false,
    ])

    await act(async () => {
      for (const request of replacement) request.finish()
    })
    await act(async () => {
      await vi.runOnlyPendingTimersAsync()
    })
    expect(pending.map(({ model }) => model)).toEqual([
      ...oldModels.slice(0, 5),
      ...newModels,
    ])
    const finalProbe = pending.at(-1)
    if (!finalProbe) throw new Error('Missing final replacement probe')
    await act(async () => finalProbe.finish())
    expect(
      screen.getByRole('button', { name: 'Test all 6 models' })
    ).toBeEnabled()
    expect(screen.getAllByText('Success')).toHaveLength(6)
  } finally {
    vi.useRealTimers()
  }
})

test.each(['reordered', 'revised', 'removed'])(
  'a %s selected allocation stays unavailable rather than retargeting its index',
  async (change) => {
    const { get } = renderDialog(makeChannel(), [
      { index: 0, id: '101', rev: 1, status: 1, key_preview: 'sk-…mnop' },
      { index: 1, id: '102', rev: 1, status: 1, key_preview: '…67' },
    ])
    const user = userEvent.setup()
    const key = await screen.findByRole('combobox', { name: 'Tested key' })
    await user.click(key)
    await user.click(
      await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
    )
    await user.click(screen.getByRole('switch', { name: 'All channel models' }))
    const prompt = await screen.findByRole('textbox', { name: 'Test prompt' })
    fireEvent.change(prompt, { target: { value: 'Keep the selected Key 👋' } })
    const queryKey = channelsQueryKeys.multiKeyStatusPage(7, 1, 100)
    const previous = client.getQueryData<MultiKeyStatusResponse>(queryKey)
    if (!previous?.data) throw new Error('Missing loaded key status')
    const original = previous.data.keys[0]
    const replacement = previous.data.keys[1]
    let keys: KeyStatus[] = [{ ...replacement, index: 0 }]
    if (change === 'reordered') keys.push({ ...original, index: 1 })
    if (change === 'revised') keys = [{ ...original, rev: 2 }, replacement]
    act(() => {
      client.setQueryData(queryKey, {
        ...previous,
        data: { ...previous.data, keys },
      })
    })

    await waitFor(() =>
      expect(key).toHaveValue(
        'Channel key configuration changed, reload and retry'
      )
    )
    expect(
      screen.getByRole('button', { name: 'Test all 0 models' })
    ).toBeDisabled()
    expect(
      screen.queryByRole('button', { name: 'Test Connection' })
    ).not.toBeInTheDocument()
    expect(get).not.toHaveBeenCalled()
  }
)

test('a Key revision change cancels its custom-prompt test and cannot restore late diagnostic details', async () => {
  const { get } = renderDialog(makeChannel(), [
    { id: '101', rev: 1, index: 0, status: 1, key_preview: 'sk-…mnop' },
  ])
  let finishTest!: () => void
  let signal: { readonly aborted: boolean } | undefined
  get.mockImplementationOnce((_url, config) => {
    signal = config?.signal
    return new Promise((resolve) => {
      finishTest = () =>
        resolve({
          data: {
            success: true,
            time: 0.012,
            upstream_status: 200,
            response_body: 'old-key-response',
          },
        })
    })
  })
  const user = userEvent.setup()
  const key = await screen.findByRole('combobox', { name: 'Tested key' })
  await user.click(key)
  await user.click(
    await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
  )
  const prompt = await screen.findByRole('textbox', { name: 'Test prompt' })
  fireEvent.change(prompt, {
    target: { value: ' \n Old allocation instruction 👋 \t ' },
  })
  await user.click(
    (await testModelRow('model-a')).getByRole('button', {
      name: 'Test Connection',
    })
  )
  await waitFor(() => expect(signal).toBeDefined())
  expect(prompt).toBeDisabled()
  expect(get).toHaveBeenCalledWith(
    '/api/channel/test/7',
    expect.objectContaining({
      params: {
        model: 'model-a',
        stream: true,
        key_index: 0,
        key_entry_id: '101',
        expected_rev: 1,
        prompt: 'Old allocation instruction 👋',
      },
    })
  )
  const queryKey = channelsQueryKeys.multiKeyStatusPage(7, 1, 100)
  const previous = client.getQueryData<MultiKeyStatusResponse>(queryKey)
  if (!previous?.data) throw new Error('Missing loaded Key status')
  const keyStatuses = previous.data.keys
  act(() => {
    client.setQueryData(queryKey, {
      ...previous,
      data: {
        ...previous.data,
        keys: keyStatuses.map((entry) => ({ ...entry, rev: 2 })),
      },
    })
  })
  await waitFor(() =>
    expect(key).toHaveValue(
      'Channel key configuration changed, reload and retry'
    )
  )
  expect(signal).toHaveProperty('aborted', true)
  expect(screen.queryByRole('button', { name: 'Details' })).toBeNull()
  expect(get).toHaveBeenCalledTimes(1)

  await user.click(key)
  await user.click(
    await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
  )
  await waitFor(() => expect(prompt).toBeEnabled())
  fireEvent.change(prompt, {
    target: { value: 'Current allocation instruction' },
  })
  get.mockResolvedValueOnce({
    data: {
      success: true,
      time: 0.012,
      upstream_status: 201,
      response_body: 'current-key-response',
    },
  })
  await user.click(
    (await testModelRow('model-a')).getByRole('button', {
      name: 'Test Connection',
    })
  )
  await user.click(await screen.findByRole('button', { name: 'Details' }))
  const details = await screen.findByRole('dialog', {
    name: 'Response details',
  })
  expect(within(details).getByText('current-key-response')).toBeVisible()
  await act(async () => finishTest())
  expect(signal).toHaveProperty('aborted', true)
  expect(screen.queryByText('HTTP 200')).not.toBeInTheDocument()
  expect(screen.queryByText('old-key-response')).not.toBeInTheDocument()
  expect(within(details).getByText('current-key-response')).toBeVisible()
  expect(get).toHaveBeenCalledTimes(2)
  expect(get.mock.calls[1]?.[1]?.params).toEqual({
    model: 'model-a',
    stream: true,
    key_index: 0,
    key_entry_id: '101',
    expected_rev: 2,
    prompt: 'Current allocation instruction',
  })
})

test.each(['account', 'channel'])(
  'a custom-prompt request is aborted on %s replacement and its late detail stays discarded',
  async (replacement) => {
    const { get } = mockChannelTest([
      { id: '101', rev: 1, index: 0, status: 1, scope_mode: 'all' },
    ])
    let finish!: () => void
    let signal: { readonly aborted: boolean } | undefined
    get.mockImplementationOnce((_url, config) => {
      signal = config?.signal
      return new Promise((resolve) => {
        finish = () =>
          resolve({
            data: {
              success: true,
              time: 0.012,
              upstream_status: 200,
              response_body: 'abandoned-prompt-detail',
            },
          })
      })
    })
    const view = render(
      <I18nextProvider i18n={i18n}>
        <DialogHarness channel={makeChannel()} />
      </I18nextProvider>
    )
    const user = userEvent.setup()
    await screen.findByRole('combobox', { name: 'Tested key' })
    fireEvent.change(
      await screen.findByRole('textbox', { name: 'Test prompt' }),
      {
        target: { value: 'Abandoned prompt 👋' },
      }
    )
    await user.click(
      (await testModelRow('model-a')).getByRole('button', {
        name: 'Test Connection',
      })
    )
    await waitFor(() => expect(signal).toBeDefined())
    expect(get.mock.calls[0]?.[1]?.params).toEqual({
      model: 'model-a',
      stream: true,
      prompt: 'Abandoned prompt 👋',
    })
    if (replacement === 'account') {
      act(() => {
        const auth = useAuthStore.getState().auth
        useAuthStore.setState({
          auth: {
            ...auth,
            user: { id: 2, username: 'other-root', role: ROLE.SUPER_ADMIN },
          },
        })
      })
    } else {
      view.rerender(
        <I18nextProvider i18n={i18n}>
          <DialogHarness
            channel={makeChannel({ id: 8, name: 'replacement-channel' })}
          />
        </I18nextProvider>
      )
    }
    await waitFor(() => expect(signal).toHaveProperty('aborted', true))
    expect(
      await screen.findByRole('textbox', { name: 'Test prompt' })
    ).toHaveValue('hi')
    await act(async () => finish())
    expect(screen.queryByText('HTTP 200')).not.toBeInTheDocument()
    expect(
      screen.queryByText('abandoned-prompt-detail')
    ).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Details' })).toBeNull()
    await user.click(
      (await testModelRow('model-a')).getByRole('button', {
        name: 'Test Connection',
      })
    )
    await waitFor(() => expect(get).toHaveBeenCalledTimes(2))
    expect(get.mock.calls[1]?.[0]).toBe(
      `/api/channel/test/${replacement === 'channel' ? 8 : 7}`
    )
    expect(get.mock.calls[1]?.[1]?.params).toEqual({
      model: 'model-a',
      stream: true,
    })
    expect(
      screen.queryByText('abandoned-prompt-detail')
    ).not.toBeInTheDocument()
  }
)

test('a server stale-selection rejection never retries through automatic routing', async () => {
  const { get } = renderDialog(makeChannel(), [
    { index: 0, status: 1, key_preview: 'sk-…mnop' },
  ])
  get.mockResolvedValue({
    data: {
      success: false,
      message: 'Channel key configuration changed, reload and retry',
    },
  })
  const user = userEvent.setup()
  await user.click(await screen.findByRole('combobox', { name: 'Tested key' }))
  await user.click(
    await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
  )
  const row = await testModelRow('model-a')
  await user.click(row.getByRole('button', { name: 'Test Connection' }))

  expect(await row.findByText('Failed')).toBeVisible()
  expect(get).toHaveBeenCalledTimes(1)
  expect(get).toHaveBeenCalledWith(
    '/api/channel/test/7',
    expect.objectContaining({
      params: {
        model: 'model-a',
        stream: true,
        key_index: 0,
        key_entry_id: '101',
        expected_rev: 1,
      },
    })
  )
})

test('switching overlapping keys clears the previous key failure and delete action', async () => {
  const { get } = renderDialog(makeChannel(), [
    { index: 0, status: 1, key_preview: 'sk-…mnop' },
    { index: 1, status: 1, key_preview: '…67' },
  ])
  get.mockResolvedValue({ data: { success: false, message: 'Unavailable' } })
  const put = vi.spyOn(api, 'put')
  const user = userEvent.setup()
  const key = await screen.findByRole('combobox', { name: 'Tested key' })
  await user.click(key)
  await user.click(
    await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
  )
  const row = await testModelRow('model-a')
  await user.click(row.getByRole('button', { name: 'Test Connection' }))
  await row.findByText('Failed')
  expect(
    screen.getByRole('button', { name: 'Delete failed models (1)' })
  ).toBeVisible()
  await user.click(key)
  await user.click(
    await screen.findByRole('option', { name: '2 · …67 · Enabled' })
  )

  expect((await testModelRow('model-a')).getByText('Not tested')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: /Delete failed models/ })
  ).not.toBeInTheDocument()
  expect(put).not.toHaveBeenCalled()
})

test('deleting failures for a selected key preserves models hidden by its scope', async () => {
  const { get } = renderDialog(makeChannel(), [
    {
      index: 0,
      status: 1,
      key_preview: 'sk-…mnop',
      scope_mode: 'allowlist',
      models: ['model-b'],
    },
    { index: 1, status: 1, key_preview: '…67', scope_mode: 'all' },
  ])
  get.mockResolvedValue({ data: { success: false, message: 'Unavailable' } })
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true },
  })
  const user = userEvent.setup()
  const key = await screen.findByRole('combobox', { name: 'Tested key' })
  const first = await testModelRow('model-a')
  await user.click(first.getByRole('button', { name: 'Test Connection' }))
  await first.findByText('Failed')

  await user.click(key)
  await user.click(
    await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
  )
  const second = await testModelRow('model-b')
  await user.click(second.getByRole('button', { name: 'Test Connection' }))
  await second.findByText('Failed')
  await user.click(
    screen.getByRole('button', { name: 'Delete failed models (1)' })
  )
  await user.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Delete',
    })
  )

  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/channel/',
      { id: 7, models: 'model-a' },
      expect.anything()
    )
  )
})

test('switching keys after all-channel mode clears the override for the new key', async () => {
  const { get } = renderDialog(makeChannel(), [
    {
      index: 0,
      status: 1,
      key_preview: 'sk-…mnop',
      models: ['model-b'],
      scope_mode: 'allowlist',
    },
    {
      index: 1,
      status: 1,
      key_preview: '…67',
      models: ['model-a'],
      scope_mode: 'allowlist',
    },
  ])
  const user = userEvent.setup()
  await user.click(await screen.findByRole('combobox', { name: 'Tested key' }))
  await user.click(
    await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
  )
  await user.click(screen.getByRole('switch', { name: 'All channel models' }))
  await user.click(await screen.findByRole('combobox', { name: 'Tested key' }))
  await user.click(
    await screen.findByRole('option', { name: '2 · …67 · Enabled' })
  )

  expect(
    screen.getByRole('switch', { name: 'All channel models' })
  ).not.toBeChecked()
  expect(await screen.findByText('model-a')).toBeVisible()
  expect(screen.queryByText('model-b')).not.toBeInTheDocument()
  const row = await testModelRow('model-a')
  await user.click(row.getByRole('button', { name: 'Test Connection' }))
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith(
      '/api/channel/test/7',
      expect.objectContaining({
        params: {
          model: 'model-a',
          stream: true,
          key_index: 1,
          key_entry_id: '102',
          expected_rev: 1,
        },
      })
    )
  )
})

test.each([
  {
    label: 'saved nonempty scope despite an empty server list',
    key: {
      id: '101',
      rev: 2,
      index: 0,
      status: 1,
      key_preview: 'sk-…mnop',
      models: ['model-a'],
      scope_mode: 'all' as const,
      testable_models: [],
    },
    shown: ['model-a'],
    button: 'Test all 1 models',
  },
  {
    label: 'all scope',
    key: {
      id: '101',
      rev: 2,
      index: 0,
      status: 1,
      key_preview: 'sk-…mnop',
      scope_mode: 'all' as const,
      testable_models: ['model-a', 'model-b'],
    },
    shown: ['model-a', 'model-b'],
    button: 'Test all 2 models',
  },
  {
    label: 'explicit all scope with an empty server testable list',
    key: {
      id: '101',
      rev: 2,
      index: 0,
      status: 1,
      key_preview: 'sk-…mnop',
      scope_mode: 'all' as const,
      testable_models: [],
    },
    shown: [] as string[],
    button: 'Test all 0 models',
  },
  {
    label: 'empty allowlist despite an overbroad server list',
    key: {
      id: '101',
      rev: 2,
      index: 0,
      status: 1,
      key_preview: 'sk-…mnop',
      scope_mode: 'allowlist' as const,
      testable_models: ['model-a', 'model-b'],
    },
    shown: [] as string[],
    button: 'Test all 0 models',
  },
])(
  'saved scope bounds the server testable models for a $label Key',
  async ({ button, key, shown }) => {
    const { get } = renderDialog(makeChannel(), [key])
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('combobox', { name: 'Tested key' })
    )
    await user.click(
      await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
    )

    await waitFor(() =>
      expect(screen.getByRole('button', { name: button })).toBeInTheDocument()
    )
    for (const model of ['model-a', 'model-b']) {
      const visible = shown.includes(model)
      expect(Boolean(screen.queryByText(model))).toBe(visible)
    }
    expect(get).not.toHaveBeenCalled()
  }
)

test('a Key keeps its saved alias instead of substituting server-projected channel models', async () => {
  const { get } = renderDialog(makeChannel(), [
    {
      id: '101',
      rev: 5,
      index: 0,
      status: 1,
      key_preview: 'sk-…mnop',
      models: ['public-alias'],
      scope_mode: 'allowlist',
      testable_models: ['model-a'],
    },
  ])
  const user = userEvent.setup()
  await user.click(await screen.findByRole('combobox', { name: 'Tested key' }))
  await user.click(
    await screen.findByRole('option', { name: '1 · sk-…mnop · Enabled' })
  )
  expect(screen.queryByText('model-a')).not.toBeInTheDocument()
  expect(screen.queryByText('model-b')).not.toBeInTheDocument()
  const row = await testModelRow('public-alias')
  await user.click(row.getByRole('button', { name: 'Test Connection' }))
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith(
      '/api/channel/test/7',
      expect.objectContaining({
        params: {
          model: 'public-alias',
          stream: true,
          key_index: 0,
          key_entry_id: '101',
          expected_rev: 5,
        },
      })
    )
  )
})

test('a key beyond the first server page stays selectable and testable', async () => {
  const { get, post } = renderDialog(
    makeChannel({
      channel_info: {
        is_multi_key: true,
        multi_key_size: 101,
        multi_key_polling_index: 0,
        multi_key_mode: 'random',
      },
    }),
    [{ id: '101', rev: 1, index: 0, status: 1, key_preview: 'page…one' }]
  )
  post.mockResolvedValue({
    data: {
      success: true,
      data: {
        keys: [
          {
            id: '201',
            rev: 4,
            index: 100,
            status: 1,
            key_preview: 'page…two',
            scope_mode: 'all',
          },
        ],
        total: 101,
        page: 2,
        page_size: 100,
        total_pages: 2,
        enabled_count: 101,
        manual_disabled_count: 0,
        auto_disabled_count: 0,
      },
    },
  })
  const user = userEvent.setup()
  expect(await screen.findByText('Page 1 of 2')).toBeVisible()
  await user.click(
    within(screen.getByRole('navigation', { name: 'Page' })).getByRole(
      'button',
      { name: 'Go to next page' }
    )
  )
  expect(await screen.findByText('Page 2 of 2')).toBeVisible()
  await user.click(await screen.findByRole('combobox', { name: 'Tested key' }))
  expect(
    screen.queryByRole('option', { name: '1 · page…one · Enabled' })
  ).not.toBeInTheDocument()
  await user.click(
    await screen.findByRole('option', { name: '101 · page…two · Enabled' })
  )
  const row = await testModelRow('model-a')
  await user.click(row.getByRole('button', { name: 'Test Connection' }))
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith(
      '/api/channel/test/7',
      expect.objectContaining({
        params: {
          model: 'model-a',
          stream: true,
          key_index: 100,
          key_entry_id: '201',
          expected_rev: 4,
        },
      })
    )
  )
  const pageRequests = post.mock.calls.filter(
    ([, body]) =>
      (body as { action?: string; page?: number }).action ===
        'get_key_status' && (body as { page?: number }).page === 2
  )
  expect(pageRequests).toHaveLength(1)
})

test.each(['revised', 'removed'])(
  'a %s selected Key is fenced before a test from another page',
  async (change) => {
    const selectedKey: KeyStatus = {
      id: '101',
      rev: 1,
      index: 0,
      status: 1,
      key_preview: 'page…one',
      scope_mode: 'all',
    }
    const { get, post } = renderDialog(
      makeChannel({
        channel_info: {
          is_multi_key: true,
          multi_key_size: 101,
          multi_key_polling_index: 0,
          multi_key_mode: 'random',
        },
      }),
      [selectedKey]
    )
    const user = userEvent.setup()
    const key = await screen.findByRole('combobox', { name: 'Tested key' })
    await user.click(key)
    await user.click(
      await screen.findByRole('option', { name: '1 · page…one · Enabled' })
    )
    const firstPage = client.getQueryData<MultiKeyStatusResponse>(
      channelsQueryKeys.multiKeyStatusPage(7, 1, 100)
    )
    if (!firstPage?.data) throw new Error('Missing loaded Key page')
    post.mockImplementation(async (_url, body) => {
      const page = (body as { page: number }).page
      const keys: KeyStatus[] = []
      if (page === 2) {
        keys.push({
          id: '201',
          rev: 1,
          index: 100,
          status: 1,
          key_preview: 'page…two',
          scope_mode: 'all',
        })
      } else if (change === 'revised') {
        keys.push({ ...selectedKey, rev: 2 })
      }
      return {
        data: {
          success: true,
          data: {
            ...firstPage.data,
            page,
            keys,
          },
        },
      }
    })
    await user.click(
      within(screen.getByRole('navigation', { name: 'Page' })).getByRole(
        'button',
        { name: 'Go to next page' }
      )
    )
    expect(await screen.findByText('Page 2 of 2')).toBeVisible()
    await user.click(key)
    expect(
      await screen.findByRole('option', { name: '101 · page…two · Enabled' })
    ).toBeVisible()
    await user.keyboard('{Escape}')
    expect(key).toHaveValue('1 · page…one · Enabled')
    await user.click(
      (await testModelRow('model-a')).getByRole('button', {
        name: 'Test Connection',
      })
    )
    await waitFor(() =>
      expect(key).toHaveValue(
        'Channel key configuration changed, reload and retry'
      )
    )
    expect(get).not.toHaveBeenCalled()
    expect(
      post.mock.calls.map(([, body]) => (body as { page: number }).page)
    ).toEqual([1, 2, 1])
  }
)

test('changing Key pages aborts the old page and ignores its late response', async () => {
  const { get, post } = renderDialog(
    makeChannel({
      channel_info: {
        is_multi_key: true,
        multi_key_size: 101,
        multi_key_polling_index: 0,
        multi_key_mode: 'random',
      },
    }),
    [{ id: '101', rev: 1, index: 0, status: 1, key_preview: 'page…one' }]
  )
  const user = userEvent.setup()
  expect(await screen.findByText('Page 1 of 2')).toBeVisible()
  const firstPage = client.getQueryData<MultiKeyStatusResponse>(
    channelsQueryKeys.multiKeyStatusPage(7, 1, 100)
  )
  if (!firstPage?.data) throw new Error('Missing loaded Key page')
  let releaseStale!: () => void
  let staleSignal: { readonly aborted: boolean } | undefined
  post.mockImplementation((_url, body, config) => {
    const page = (body as { page: number }).page
    if (page === 1) {
      staleSignal = config?.signal
      return new Promise((resolve) => {
        releaseStale = () => resolve({ data: firstPage })
      })
    }
    return Promise.resolve({
      data: {
        success: true,
        data: {
          ...firstPage.data,
          keys: [
            {
              id: '201',
              rev: 2,
              index: 100,
              status: 1,
              key_preview: 'page…two',
              scope_mode: 'all',
            },
          ],
          page: 2,
        },
      },
    })
  })
  act(() => {
    void client.invalidateQueries({
      queryKey: channelsQueryKeys.multiKeyStatusPage(7, 1, 100),
    })
  })
  await waitFor(() => expect(staleSignal).toBeDefined())
  await user.click(
    within(screen.getByRole('navigation', { name: 'Page' })).getByRole(
      'button',
      { name: 'Go to next page' }
    )
  )
  expect(await screen.findByText('Page 2 of 2')).toBeVisible()
  expect(staleSignal).toHaveProperty('aborted', true)
  await act(async () => releaseStale())
  await user.click(await screen.findByRole('combobox', { name: 'Tested key' }))
  expect(
    await screen.findByRole('option', { name: '101 · page…two · Enabled' })
  ).toBeVisible()
  expect(
    screen.queryByRole('option', { name: '1 · page…one · Enabled' })
  ).not.toBeInTheDocument()
  await user.keyboard('{Escape}')
  expect(get).not.toHaveBeenCalled()
})

test('reopening a test dialog restores streaming without starting a probe', async () => {
  const { get } = renderDialog(makeChannel(), [])
  const user = userEvent.setup()
  await user.click(await screen.findByRole('button', { name: 'Settings' }))
  const stream = await screen.findByRole('switch', { name: 'Stream Mode' })
  expect(stream).toBeChecked()
  await user.click(stream)
  expect(stream).not.toBeChecked()

  await user.keyboard('{Escape}')
  await user.keyboard('{Escape}')
  await user.click(
    await screen.findByRole('button', { name: 'Open test dialog' })
  )
  await user.click(await screen.findByRole('button', { name: 'Settings' }))

  expect(
    await screen.findByRole('switch', { name: 'Stream Mode' })
  ).toBeChecked()
  expect(get).not.toHaveBeenCalled()
})

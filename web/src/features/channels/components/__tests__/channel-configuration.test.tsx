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
  createRouter,
  createRootRoute,
  createMemoryHistory,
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
import type { AxiosAdapter } from 'axios'
import { useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import type { RequestPluginInstance } from '@/features/task-plugins/types'
import { api } from '@/lib/api'
import { createAppQueryClient } from '@/lib/query-client'
import { ROLE, type RoleValue } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import type { TaskPluginOption } from '../../api'
import {
  CHANNEL_TYPE_OLLAMA,
  CHANNEL_TYPE_SGLANG,
  CHANNEL_TYPE_VLLM,
} from '../../constants'
import {
  getChannelConfigurationState,
  getChannelConfigurationSection,
} from '../../lib/channel-configuration'
import {
  buildSettingJSON,
  channelFormSchema,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from '../../lib/channel-form'
import { modelUpstreamEndpoint } from '../../lib/upstream-endpoints'
import { channelSchema, type Channel } from '../../types'
import { ChannelPluginExtensions } from '../channel-plugin-extensions'
import { ChannelsProvider } from '../channels-provider'
import { ChannelMutateDrawer } from '../drawers/channel-mutate-drawer'

const originalAuth = useAuthStore.getState().auth

test.each(['create', 'edit'])(
  'optional channel models accept an empty %s form without weakening other validation',
  (mode) => {
    const values = {
      ...transformChannelToFormDefaults(editingChannel),
      key: mode === 'create' ? 'optional-create-key' : '',
      models: '',
    }
    const parsed = channelFormSchema.safeParse(values)
    expect(parsed.success).toBe(true)
    if (parsed.success) expect(parsed.data.models).toBe('')
    for (const invalid of [
      { name: '', field: 'name' },
      { group: [], field: 'group' },
      { model_mapping: '{', field: 'model_mapping' },
      { proxy: 'invalid-proxy', field: 'proxy' },
    ]) {
      const result = channelFormSchema.safeParse({ ...values, ...invalid })
      expect(result.success).toBe(false)
      if (!result.success) {
        expect(result.error.issues).toContainEqual(
          expect.objectContaining({ path: [invalid.field] })
        )
      }
    }
    for (const models of [null, [], 0]) {
      expect(channelFormSchema.safeParse({ ...values, models }).success).toBe(
        false
      )
    }
  }
)

test.each([
  { source: undefined, expected: 'none' },
  { source: null, expected: 'none' },
  { source: '', expected: 'none' },
  { source: 'none', expected: 'none' },
  { source: 'sub2api', expected: 'sub2api' },
  { source: 'newapi', expected: 'newapi' },
])(
  'channel site type $source round-trips as $expected',
  ({ source, expected }) => {
    const legacyOrConfigured = channelSchema.parse({
      ...editingChannel,
      site_type: source,
    })
    const values = transformChannelToFormDefaults(legacyOrConfigured)
    expect(values.site_type).toBe(expected)
    expect(transformFormDataToCreatePayload(values).channel.site_type).toBe(
      expected
    )
    expect(
      transformFormDataToUpdatePayload(values, legacyOrConfigured.id).site_type
    ).toBe(expected)
  }
)

test('channel site type saves from its administrator-only form field', async () => {
  pluginOptions = []
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true },
  } as never)
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('combobox', { name: 'Site type' }))
  await user.click(screen.getByRole('option', { name: 'Sub2API' }))
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0]?.[1]).toMatchObject({
    id: editingChannel.id,
    site_type: 'sub2api',
  })
})

test('site type stays read-only for an administrator without sensitive channel permission', async () => {
  pluginOptions = []
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: {
        id: 10,
        username: 'channel-operator',
        role: ROLE.ADMIN,
        permissions: {
          admin_permissions: {
            channel: { read: true, write: true, operate: true },
          },
        },
      },
    },
  })
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(screen.getByRole('combobox', { name: 'Site type' })).toBeDisabled()
})

test.each(['', 'custom-model,second-model'])(
  'optional channel models serialize %j as an explicit string on create and update',
  (models) => {
    const values = {
      ...transformChannelToFormDefaults(editingChannel),
      key: 'optional-create-key',
      models,
      model_mapping: '{"custom-model":"Exact-Upstream"}',
    }
    const payloads = [
      transformFormDataToCreatePayload(values).channel,
      transformFormDataToUpdatePayload(values, editingChannel.id),
    ]
    for (const payload of payloads) {
      expect(payload).toHaveProperty('models', models)
      expect(JSON.parse(JSON.stringify(payload))).toHaveProperty(
        'models',
        models
      )
      expect(payload.group).toBe('default')
      expect(payload.model_mapping).toBe(values.model_mapping)
      expect(
        transformChannelToFormDefaults({
          ...editingChannel,
          ...payload,
          models,
        }).models
      ).toBe(models)
    }
  }
)

test('optional channel models show Ready for a valid empty catalog while missing credentials remain incomplete', () => {
  const values = {
    ...transformChannelToFormDefaults(editingChannel),
    key: 'optional-create-key',
    models: '',
  }
  expect(
    getChannelConfigurationState(values, {}, false).sections.connection
  ).toBe('ready')
  expect(
    getChannelConfigurationState({ ...values, key: '' }, {}, true).sections
      .connection
  ).toBe('ready')
  expect(
    getChannelConfigurationState({ ...values, key: '' }, {}, false).sections
      .connection
  ).toBe('idle')
  expect(
    getChannelConfigurationState(values, { models: { type: 'server' } }, true)
      .sections.connection
  ).toBe('error')
})

test('optional channel models create an empty catalog and reopen it without selecting suggested models', async () => {
  pluginOptions = []
  const post = vi
    .spyOn(api, 'post')
    .mockImplementation(async (url, payload) => {
      expect(url).toBe('/api/channel')
      const channel = (payload as { channel: { name: string; models: string } })
        .channel
      editingChannel = {
        ...editingChannel,
        name: channel.name,
        models: channel.models,
      }
      return { data: { success: true, data: { ids: [editingChannel.id] } } }
    })
  const user = userEvent.setup()
  const view = render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: 'OpenAI Built-in #1' }))
  fireEvent.change(screen.getByLabelText('Name *'), {
    target: { value: 'Optional catalog' },
  })
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'optional-create-key' },
  })
  const models = screen.getByRole('group', { name: 'Models' })
  expect(within(models).getByText('Models', { exact: true })).toHaveTextContent(
    /^Models$/
  )
  const picker = within(models).getByRole('combobox', {
    name: 'Select models or add custom ones',
  })
  expect(picker).toHaveValue('')
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(post.mock.calls[0]?.[1]).toMatchObject({
    mode: 'single',
    channel: { name: 'Optional catalog', models: '', group: 'default' },
  })
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Create Channel' })
    ).not.toBeInTheDocument()
  )
  view.rerender(<ConfigurationHarness currentRow={editingChannel} />)
  await user.click(screen.getByRole('button', { name: 'Open channel' }))
  await screen.findByDisplayValue('Optional catalog')
  const reopened = within(screen.getByRole('group', { name: 'Models' }))
  expect(reopened.getByRole('combobox')).toHaveValue('')
  expect(
    reopened.queryByRole('button', { name: /^custom-model$/ })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Clear All' })).toBeDisabled()
})

test.each(['root', 'routing operator'])(
  'optional channel models clear and reopen for %s without changing saved mapping or credentials',
  async (actor) => {
    pluginOptions = []
    editingChannel.model_mapping = '{"custom-model":"Exact-Upstream"}'
    if (actor === 'routing operator') {
      useAuthStore.setState({
        auth: {
          ...originalAuth,
          user: {
            id: 10,
            username: 'operator',
            role: ROLE.ADMIN,
            permissions: {
              admin_permissions: {
                channel: { read: true, write: true, operate: true },
              },
            },
          },
        },
      })
    }
    const put = vi
      .spyOn(api, 'put')
      .mockImplementation(async (_url, payload) => {
        const update = payload as Partial<Channel>
        editingChannel = channelSchema.parse({
          ...editingChannel,
          ...update,
          // The server keeps an existing scalar when its wire value is null.
          other: update.other ?? editingChannel.other,
        })
        return { data: { success: true } }
      })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    expect(screen.getByRole('button', { name: 'custom-model' })).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Clear All' }))
    expect(
      within(screen.getByRole('group', { name: 'Models' })).queryByRole(
        'button',
        { name: /^custom-model$/ }
      )
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    const confirmation = await screen.findByRole('alertdialog', {
      name: 'Models not in list, may fail to invoke',
    })
    await user.click(
      within(confirmation).getByRole('button', { name: 'Submit directly' })
    )
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(put.mock.calls[0]?.[1]).toMatchObject({
      id: 42,
      models: '',
      group: 'default',
      model_mapping: '{"custom-model":"Exact-Upstream"}',
    })
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('key')
    if (actor === 'routing operator') {
      expect(put.mock.calls[0]?.[1]).not.toHaveProperty('setting')
      expect(put.mock.calls[0]?.[1]).not.toHaveProperty('settings')
      expect(put.mock.calls[0]?.[1]).not.toHaveProperty('base_url')
    }
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Channel' })
      ).not.toBeInTheDocument()
    )
    await user.click(screen.getByRole('button', { name: 'Open channel' }))
    await screen.findByDisplayValue('Existing channel')
    const reopened = within(screen.getByRole('group', { name: 'Models' }))
    expect(reopened.getByRole('combobox')).toHaveValue('')
    expect(reopened.queryByRole('button', { name: 'custom-model' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Clear All' })).toBeDisabled()
    expect(editingChannel.model_mapping).toBe(
      '{"custom-model":"Exact-Upstream"}'
    )
    expect(editingChannel.base_url).toBe('https://saved.example')
  }
)

test.each(['cancel', 'failed save'])(
  'optional channel models preserve saved data after %s of a clear',
  async (outcome) => {
    pluginOptions = []
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: false, message: 'Update failed' },
    })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    await user.click(screen.getByRole('button', { name: 'Clear All' }))
    if (outcome === 'failed save') {
      await user.click(screen.getByRole('button', { name: 'Update Channel' }))
      await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
      await waitFor(() =>
        expect(
          screen.getByRole('button', { name: 'Update Channel' })
        ).toBeEnabled()
      )
      expect(screen.getByRole('dialog', { name: 'Edit Channel' })).toBeVisible()
      expect(
        within(screen.getByRole('group', { name: 'Models' })).getByRole(
          'combobox'
        )
      ).toHaveValue('')
    }
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Channel' })
      ).not.toBeInTheDocument()
    )
    await user.click(screen.getByRole('button', { name: 'Open channel' }))
    await screen.findByDisplayValue('Existing channel')
    expect(screen.getByRole('button', { name: 'custom-model' })).toBeVisible()
    expect(editingChannel.models).toBe('custom-model')
    if (outcome === 'cancel') expect(put).not.toHaveBeenCalled()
  }
)

test.each([1, 2])(
  '429 avoidance threshold %s persists through create, update and reopen',
  (threshold) => {
    const values = channelFormSchema.parse({
      ...transformChannelToFormDefaults(editingChannel),
      avoid_after_429_enabled: true,
      avoid_after_429_threshold: threshold,
      avoid_after_429_cooldown_seconds: 86400,
    })
    for (const payload of [
      transformFormDataToCreatePayload(values).channel,
      transformFormDataToUpdatePayload(values, editingChannel.id),
    ]) {
      const saved = JSON.parse(payload.setting ?? '{}')
      expect(saved).toMatchObject({
        avoid_after_429_enabled: true,
        avoid_after_429_threshold: threshold,
        avoid_after_429_cooldown_seconds: 86400,
      })
      expect(
        transformChannelToFormDefaults({
          ...editingChannel,
          setting: payload.setting,
        })
      ).toMatchObject({
        avoid_after_429_enabled: true,
        avoid_after_429_threshold: threshold,
        avoid_after_429_cooldown_seconds: 86400,
      })
    }
  }
)

test.each([
  ['avoid_after_429_threshold', 0],
  ['avoid_after_429_threshold', 3],
  ['avoid_after_429_threshold', 1.5],
  ['avoid_after_429_cooldown_seconds', 0],
  ['avoid_after_429_cooldown_seconds', -1],
  ['avoid_after_429_cooldown_seconds', 86401],
  ['avoid_after_429_cooldown_seconds', 1.5],
])('429 avoidance rejects %s=%s on its routing tab', (field, value) => {
  const result = channelFormSchema.safeParse({
    ...transformChannelToFormDefaults(editingChannel),
    avoid_after_429_enabled: true,
    avoid_after_429_threshold: 1,
    avoid_after_429_cooldown_seconds: 60,
    [field]: value,
  })
  expect(result.success).toBe(false)
  if (!result.success) {
    expect(result.error.issues).toContainEqual(
      expect.objectContaining({ path: [field] })
    )
  }
  expect(getChannelConfigurationSection(String(field))).toBe('routing')
})

test('429 avoidance defaults off, reveals only enabled controls, validates and round-trips through the existing drawer', async () => {
  const put = vi.spyOn(api, 'put').mockImplementation(async (_url, payload) => {
    editingChannel = { ...editingChannel, ...(payload as Partial<Channel>) }
    return { data: { success: true } }
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  const toggle = screen.getByRole('switch', { name: 'Avoid after 429' })
  expect(toggle).not.toBeChecked()
  expect(
    screen.queryByRole('combobox', { name: 'Upstream 429 threshold' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('spinbutton', { name: '429 cooldown (seconds)' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByText(
      'Only upstream HTTP 429 responses count. Gateway capacity saturation does not count.'
    )
  ).toBeVisible()
  toggle.focus()
  await user.keyboard(' ')
  const threshold = screen.getByRole('combobox', {
    name: 'Upstream 429 threshold',
  })
  const cooldown = screen.getByRole('spinbutton', {
    name: '429 cooldown (seconds)',
  })
  expect(threshold).toHaveTextContent('1')
  expect(cooldown).toHaveValue(60)
  await user.click(threshold)
  expect(
    screen.getAllByRole('option').map((option) => option.textContent)
  ).toEqual(['1', '2'])
  await user.click(screen.getByRole('option', { name: '2' }))
  fireEvent.change(cooldown, { target: { value: '0' } })
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(cooldown).toHaveAttribute('aria-invalid', 'true'))
  expect(put).not.toHaveBeenCalled()
  fireEvent.change(cooldown, { target: { value: '90' } })
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(JSON.parse(editingChannel.setting ?? '{}')).toMatchObject({
    avoid_after_429_enabled: true,
    avoid_after_429_threshold: 2,
    avoid_after_429_cooldown_seconds: 90,
  })
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Channel' })
    ).not.toBeInTheDocument()
  )
  await user.click(screen.getByRole('button', { name: 'Open channel' }))
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  expect(screen.getByRole('switch', { name: 'Avoid after 429' })).toBeChecked()
  expect(
    screen.getByRole('combobox', { name: 'Upstream 429 threshold' })
  ).toHaveTextContent('2')
  expect(
    screen.getByRole('spinbutton', { name: '429 cooldown (seconds)' })
  ).toHaveValue(90)
  await user.click(screen.getByRole('switch', { name: 'Avoid after 429' }))
  expect(
    screen.queryByRole('spinbutton', { name: '429 cooldown (seconds)' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
  expect(
    JSON.parse(editingChannel.setting ?? '{}').avoid_after_429_enabled
  ).not.toBe(true)
})

test('429 avoidance cancellation and failed save preserve the stored policy and editable draft', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: false, message: 'Update failed' } })
  const originalSetting = editingChannel.setting
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  await user.click(screen.getByRole('switch', { name: 'Avoid after 429' }))
  await user.click(screen.getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Edit Channel' })
    ).not.toBeInTheDocument()
  )
  expect(put).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Open channel' }))
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  expect(
    screen.getByRole('switch', { name: 'Avoid after 429' })
  ).not.toBeChecked()
  await user.click(screen.getByRole('switch', { name: 'Avoid after 429' }))
  fireEvent.change(
    screen.getByRole('spinbutton', { name: '429 cooldown (seconds)' }),
    { target: { value: '120' } }
  )
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Update Channel' })).toBeEnabled()
  )
  expect(screen.getByRole('switch', { name: 'Avoid after 429' })).toBeChecked()
  expect(
    screen.getByRole('spinbutton', { name: '429 cooldown (seconds)' })
  ).toHaveValue(120)
  expect(editingChannel.setting).toBe(originalSetting)
})

test.each([1, 14])(
  'type %s round-trips address fields while replacing unsupported raw settings',
  (type) => {
    const channel = {
      ...editingChannel,
      type,
      setting: JSON.stringify({
        base_urls: ['https://one.example/prefix/', 'https://two.example/api'],
        homepage_url: 'https://portal.example/account?tab=usage#today',
        custom_transport: { keep: true },
        http_protocol: 'http1',
      }),
    }
    const values = transformChannelToFormDefaults(channel)
    expect(values.base_urls).toBe(
      'https://one.example/prefix/\nhttps://two.example/api'
    )
    expect(values.homepage_url).toBe(
      'https://portal.example/account?tab=usage#today'
    )
    const parsed = channelFormSchema.parse({ ...values, http_protocol: 'auto' })
    for (const payload of [
      transformFormDataToCreatePayload(parsed).channel,
      transformFormDataToUpdatePayload(parsed, channel.id),
    ]) {
      const saved = JSON.parse(payload.setting ?? '{}')
      expect(saved).toMatchObject({
        base_urls: ['https://one.example/prefix/', 'https://two.example/api'],
        homepage_url: 'https://portal.example/account?tab=usage#today',
      })
      expect(saved).not.toHaveProperty('custom_transport')
      expect(saved).not.toHaveProperty('http_protocol')
      const reloaded = transformChannelToFormDefaults({
        ...channel,
        setting: payload.setting,
      })
      expect(reloaded.base_urls).toBe(values.base_urls)
      expect(reloaded.homepage_url).toBe(values.homepage_url)
    }
    const cleared = JSON.parse(
      buildSettingJSON({ ...values, base_urls: '', homepage_url: '' })
    )
    expect(cleared).toMatchObject({
      base_urls: [],
      homepage_url: '',
    })
    expect(cleared).not.toHaveProperty('custom_transport')
  }
)

test.each([
  {
    base_urls: 'https://one.example/api\n https://one.example/api ',
    field: 'base_urls',
  },
  {
    base_urls: Array.from(
      { length: 17 },
      (_, i) => `https://node${i}.example`
    ).join('\n'),
    field: 'base_urls',
  },
  { base_urls: 'https://user:secret@one.example', field: 'base_urls' },
  { base_urls: 'https://@one.example', field: 'base_urls' },
  { base_urls: 'https://one.example?key=value', field: 'base_urls' },
  { base_urls: 'https://one.example/#fragment', field: 'base_urls' },
  { base_urls: 'https://one.example/path%0a', field: 'base_urls' },
  { base_urls: 'https://one.example/path%5c', field: 'base_urls' },
  { base_urls: 'ftp://one.example', field: 'base_urls' },
  { base_urls: `https://one.example/${'界'.repeat(700)}`, field: 'base_urls' },
  { homepage_url: 'javascript:alert(1)', field: 'homepage_url' },
  { homepage_url: 'https://user:secret@portal.example', field: 'homepage_url' },
  { homepage_url: 'https://portal.example/%0d', field: 'homepage_url' },
])(
  'rejects unsafe or duplicate address configuration $field: $base_urls $homepage_url',
  (input) => {
    const result = channelFormSchema.safeParse({
      ...transformChannelToFormDefaults(editingChannel),
      ...input,
    })
    expect(result.success).toBe(false)
    if (!result.success) {
      expect(result.error.issues).toContainEqual(
        expect.objectContaining({ path: [input.field] })
      )
    }
  }
)

test('pool normalization trims addresses but preserves path prefixes and legacy fallback', () => {
  const values = channelFormSchema.parse({
    ...transformChannelToFormDefaults(editingChannel),
    base_urls: ' https://one.example/path/ \n\n https://two.example/path ',
    homepage_url: ' https://portal.example/?tab=billing#today ',
  })
  expect(JSON.parse(buildSettingJSON(values))).toMatchObject({
    base_urls: ['https://one.example/path/', 'https://two.example/path'],
    homepage_url: 'https://portal.example/?tab=billing#today',
  })
  expect(channelFormSchema.safeParse({ ...values, type: 43 }).success).toBe(
    false
  )
  const legacy = transformChannelToFormDefaults({
    ...editingChannel,
    setting: '{}',
  })
  expect(legacy.base_urls).toBe('')
  expect(legacy.homepage_url).toBe('')
  expect(
    transformFormDataToUpdatePayload(legacy, editingChannel.id).base_url
  ).toBe(editingChannel.base_url)
})

test.each([1, 14])(
  'the type %s editor saves and clears the pool and homepage using existing fields',
  async (type) => {
    editingChannel.type = type
    editingChannel.setting = '{"custom_transport":{"keep":true}}'
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    const pool = screen.getByRole('textbox', { name: 'Base URL pool' })
    const homepage = screen.getByRole('textbox', { name: 'Homepage URL' })
    await user.type(pool, 'https://one.example/path/\nhttps://two.example')
    await user.type(homepage, 'https://portal.example/?tab=usage#today')
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const saved = JSON.parse(
      (put.mock.calls[0][1] as { setting: string }).setting
    )
    expect(saved).toMatchObject({
      base_urls: ['https://one.example/path/', 'https://two.example'],
      homepage_url: 'https://portal.example/?tab=usage#today',
    })
    expect(saved).not.toHaveProperty('custom_transport')
  }
)

test.each([undefined, false, true])(
  'goal restriction %s survives channel create, update, reload and toggle',
  (denyGoal) => {
    const channel = {
      ...editingChannel,
      setting: JSON.stringify({ deny_goal: denyGoal }),
    }
    const loaded = transformChannelToFormDefaults(channel)
    expect(loaded.deny_goal).toBe(denyGoal === true)
    for (const enabled of [denyGoal === true, denyGoal !== true]) {
      const values = channelFormSchema.parse({ ...loaded, deny_goal: enabled })
      const payloads = [
        transformFormDataToCreatePayload(values).channel,
        transformFormDataToUpdatePayload(values, channel.id),
      ]
      for (const payload of payloads) {
        expect(JSON.parse(payload.setting ?? '{}').deny_goal).toBe(enabled)
        expect(
          transformChannelToFormDefaults({
            ...channel,
            setting: payload.setting,
          }).deny_goal
        ).toBe(enabled)
      }
    }
  }
)

test.each([
  { endpoints: undefined, expected: [] },
  { endpoints: null, expected: [] },
  { endpoints: [], expected: [] },
  { endpoints: ['chat'], expected: ['chat'] },
  { endpoints: ['responses'], expected: ['responses'] },
  { endpoints: ['messages'], expected: ['messages'] },
  { endpoints: ['gemini'], expected: ['gemini'] },
  { endpoints: ['chat', 'responses'], expected: ['chat', 'responses'] },
  { endpoints: ['chat', 'messages'], expected: ['chat', 'messages'] },
  { endpoints: ['responses', 'messages'], expected: ['responses', 'messages'] },
  {
    endpoints: ['chat', 'responses', 'messages'],
    expected: ['chat', 'responses', 'messages'],
  },
  {
    endpoints: ['chat', 'responses', 'messages', 'gemini'],
    expected: ['chat', 'responses', 'messages', 'gemini'],
  },
])(
  'upstream endpoints $endpoints preserve their routing choice through save and reload',
  ({ endpoints, expected }) => {
    const channel = {
      ...editingChannel,
      setting: JSON.stringify({ supported_endpoints: endpoints }),
    }
    const values = transformChannelToFormDefaults(channel)
    const saved = JSON.parse(buildSettingJSON(values))
    expect(values.supported_endpoints).toEqual(expected)
    expect(channelFormSchema.safeParse(values).success).toBe(true)
    if (expected.length) {
      expect(saved.supported_endpoints).toEqual(expected)
    } else {
      expect(saved).not.toHaveProperty('supported_endpoints')
    }
    expect(
      transformChannelToFormDefaults({
        ...channel,
        setting: JSON.stringify(saved),
      }).supported_endpoints
    ).toEqual(expected)
    expect(
      getChannelConfigurationState(values, {}, true).sections.request
    ).toBe(expected.length ? 'configured' : 'idle')
  }
)

test.each([
  {
    setting: { supported_endpoints: ['unknown'] },
    type: 1,
    error:
      'supported_endpoints must contain only chat, responses, messages or gemini',
  },
  {
    setting: { supported_endpoints: 'responses' },
    type: 1,
    error:
      'supported_endpoints must contain only chat, responses, messages or gemini',
  },
  {
    setting: { supported_endpoints: ['chat', 'chat'] },
    type: 1,
    error: 'supported_endpoints must not contain duplicates',
  },
  {
    setting: {
      supported_endpoints: ['responses'],
      pass_through_body_enabled: true,
    },
    type: 1,
    error:
      'supported_endpoints cannot be combined with pass_through_body_enabled',
  },
  {
    setting: { supported_endpoints: ['responses'] },
    type: 14,
    error: 'supported_endpoints is not supported for this channel type',
  },
])(
  'upstream endpoints reject $error without silently discarding stored configuration',
  ({ setting, type, error }) => {
    const values = transformChannelToFormDefaults({
      ...editingChannel,
      type,
      setting: JSON.stringify(setting),
    })
    const result = channelFormSchema.safeParse(values)
    expect(result.success).toBe(false)
    if (!result.success) {
      expect(result.error.issues).toEqual(
        expect.arrayContaining([
          expect.objectContaining({
            path: expect.arrayContaining(['supported_endpoints']),
            message: error,
          }),
        ])
      )
    }
    expect(getChannelConfigurationSection('supported_endpoints')).toBe(
      'request'
    )
  }
)

test.each([3, 6, 20, 47])(
  'non-OpenAI channel type %s retains Chat/Responses but rejects Messages',
  (type) => {
    const values = transformChannelToFormDefaults({
      ...editingChannel,
      type,
      other: type === 3 ? '2024-06-01' : '',
      setting: '{"supported_endpoints":["chat","responses"]}',
    })
    expect(channelFormSchema.safeParse(values).success).toBe(true)
    const result = channelFormSchema.safeParse({
      ...values,
      supported_endpoints: ['chat', 'responses', 'messages'],
    })
    expect(result.success).toBe(false)
    if (!result.success) {
      expect(result.error.issues).toContainEqual(
        expect.objectContaining({
          path: ['supported_endpoints'],
          message:
            'supported_endpoints messages is only supported for the OpenAI channel type',
        })
      )
    }
  }
)

test.each([
  { label: 'Inherit existing routing', expected: undefined },
  { label: 'Chat Completions only', expected: ['chat'] },
  { label: 'Responses only', expected: ['responses'] },
  { label: 'Anthropic Messages (/v1/messages)', expected: ['messages'] },
  { label: 'Chat Completions and Responses', expected: ['chat', 'responses'] },
  {
    label: 'Chat Completions and Anthropic Messages',
    expected: ['chat', 'messages'],
  },
  {
    label: 'Responses and Anthropic Messages',
    expected: ['responses', 'messages'],
  },
  {
    label: 'Gemini generateContent (:generateContent)',
    expected: ['gemini'],
  },
  {
    label: 'Chat Completions and Gemini generateContent',
    expected: ['chat', 'gemini'],
  },
  {
    label: 'Chat Completions, Responses and Anthropic Messages',
    expected: ['chat', 'responses', 'messages'],
  },
  {
    label: 'Chat Completions, Responses and Gemini generateContent',
    expected: ['chat', 'responses', 'gemini'],
  },
  {
    label: 'Chat Completions, Anthropic Messages and Gemini generateContent',
    expected: ['chat', 'messages', 'gemini'],
  },
  {
    label: 'Responses, Anthropic Messages and Gemini generateContent',
    expected: ['responses', 'messages', 'gemini'],
  },
])(
  'upstream endpoints save the $label selection',
  async ({ label, expected }) => {
    editingChannel.setting = '{"supported_endpoints":["responses"]}'
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
    const select = screen.getByRole('combobox', {
      name: 'Supported upstream endpoints',
    })
    expect(select).toHaveTextContent('Responses only')
    select.focus()
    await user.keyboard('{Enter}')
    await user.click(screen.getByRole('option', { name: label }))
    expect(select).toHaveTextContent(label)
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const saved = JSON.parse(
      (put.mock.calls[0][1] as { setting: string }).setting
    )
    expect(saved.supported_endpoints).toEqual(expected)
  }
)

test('upstream endpoint menu fits long labels within the available width', async () => {
  editingChannel.setting = '{"supported_endpoints":["responses"]}'
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  await user.click(
    screen.getByRole('combobox', { name: 'Supported upstream endpoints' })
  )
  const longest = await screen.findByRole('option', {
    name: 'All upstream endpoints (Chat, Responses, Messages, Gemini)',
  })
  expect(longest.closest('[data-slot="select-content"]')).toHaveClass(
    'w-max',
    'min-w-(--anchor-width)',
    'max-w-(--available-width)'
  )
  expect(longest).toHaveClass(
    '*:data-[slot=select-item-text]:whitespace-normal'
  )
})

test('changing to an unsupported provider clears and disables upstream endpoints', async () => {
  editingChannel.setting = '{"supported_endpoints":["responses"]}'
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /^Anthropic / }))
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  const select = screen.getByRole('combobox', {
    name: 'Supported upstream endpoints',
  })
  expect(select).toBeDisabled()
  expect(select).toHaveTextContent('Inherit existing routing')
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  const payload = put.mock.calls[0][1] as { type: number; setting: string }
  expect(payload.type).toBe(14)
  expect(JSON.parse(payload.setting)).not.toHaveProperty('supported_endpoints')
})

test('explicit upstream endpoints prevent saving a channel with body passthrough', async () => {
  editingChannel.setting = '{"pass_through_body_enabled":true}'
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  await user.click(
    screen.getByRole('combobox', { name: 'Supported upstream endpoints' })
  )
  await user.click(screen.getByRole('option', { name: 'Responses only' }))
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  expect(
    await screen.findByText(
      'supported_endpoints cannot be combined with pass_through_body_enabled'
    )
  ).toBeVisible()
  expect(put).not.toHaveBeenCalled()
})

test('model endpoint rules block body passthrough even with an empty catalog and save after disabling it', async () => {
  pluginOptions = []
  editingChannel.models = ''
  const rules = { 'future-*': 'responses' }
  editingChannel.setting = JSON.stringify({
    model_endpoints: rules,
    pass_through_body_enabled: true,
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  expect(
    await screen.findByText(
      'model_endpoints cannot be combined with pass_through_body_enabled'
    )
  ).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Set model upstream endpoints' })
  ).toHaveAttribute('aria-invalid', 'true')
  expect(put).not.toHaveBeenCalled()
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  await user.click(
    within(screen.getByRole('group', { name: 'Request processing' })).getByRole(
      'switch',
      { name: 'Pass Through Body' }
    )
  )
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  const payload = put.mock.calls[0][1] as { models: string; setting: string }
  expect(payload.models).toBe('')
  expect(JSON.parse(payload.setting)).toMatchObject({
    model_endpoints: rules,
    pass_through_body_enabled: false,
  })
})

test('model endpoints round-trip independently of the channel catalog and inherit when absent', () => {
  const rules = {
    'model-a': 'gemini',
    'model-b': 'responses',
    'future-model': 'messages',
    'gemini-*': 'gemini',
  }
  const channel = {
    ...editingChannel,
    models: 'model-a,model-b,model-c',
    setting: JSON.stringify({
      supported_endpoints: ['gemini', 'responses'],
      model_endpoints: rules,
      gemini_upstream_auth: 'bearer',
    }),
  }
  const values = transformChannelToFormDefaults(channel)
  expect(values.model_endpoints).toEqual(rules)
  expect(values.gemini_upstream_auth).toBe('bearer')
  for (const models of [channel.models, 'model-a', '']) {
    const parsed = channelFormSchema.parse({ ...values, models })
    for (const payload of [
      transformFormDataToCreatePayload(parsed).channel,
      transformFormDataToUpdatePayload(parsed, channel.id),
    ]) {
      expect(payload.models).toBe(models)
      const saved = JSON.parse(payload.setting ?? '{}')
      expect(saved.model_endpoints).toEqual(rules)
      expect(saved.gemini_upstream_auth).toBe('bearer')
      expect(
        transformChannelToFormDefaults({ ...channel, ...payload })
          .model_endpoints
      ).toEqual(rules)
    }
  }
  expect(
    getChannelConfigurationState(values, {}, true).sections.connection
  ).toBe('ready')
  expect(getChannelConfigurationSection('model_endpoints')).toBe('connection')
  expect(getChannelConfigurationSection('gemini_upstream_auth')).toBe(
    'connection'
  )
  expect(
    getChannelConfigurationState(
      { ...values, supported_endpoints: [] },
      {
        model_endpoints: { 'model-a': { type: 'custom', message: 'missing' } },
      },
      true
    ).sections.connection
  ).toBe('error')
  // Legacy channels without model endpoints keep the same JSON.
  const legacy = JSON.parse(
    buildSettingJSON(transformChannelToFormDefaults(editingChannel))
  )
  expect(legacy).not.toHaveProperty('model_endpoints')
  expect(legacy).not.toHaveProperty('gemini_upstream_auth')
})

test.each([
  {
    model_endpoints: { 'model-a': 'text' },
    type: 1,
    error:
      'model_endpoints must map models to chat, responses, messages or gemini',
  },
  {
    model_endpoints: { 'model-a': 'gemini' },
    type: 14,
    error: 'model_endpoints is not supported for this channel type',
  },
  {
    model_endpoints: { 'model-a': 'gemini' },
    pass_through_body_enabled: true,
    type: 1,
    error: 'model_endpoints cannot be combined with pass_through_body_enabled',
  },
  {
    model_endpoints: { 'future-*': 'responses' },
    pass_through_body_enabled: true,
    type: 1,
    error: 'model_endpoints cannot be combined with pass_through_body_enabled',
  },
  {
    model_endpoints: { 'model-a': 'messages' },
    type: 3,
    error:
      'model_endpoints messages is only supported for the OpenAI channel type',
  },
  {
    model_endpoints: { '': 'gemini' },
    type: 1,
    error: 'model_endpoints must use non-empty model names',
  },
  {
    gemini_upstream_auth: 'bearer',
    type: 14,
    error: 'gemini_upstream_auth is not supported for this channel type',
  },
])(
  'model endpoints reject $error',
  ({
    model_endpoints,
    gemini_upstream_auth,
    pass_through_body_enabled,
    type,
    error,
  }) => {
    const values = {
      ...transformChannelToFormDefaults({ ...editingChannel, type }),
      model_endpoints,
      gemini_upstream_auth: gemini_upstream_auth ?? ('' as const),
      pass_through_body_enabled: pass_through_body_enabled ?? false,
    }
    const result = channelFormSchema.safeParse(values)
    expect(result.success).toBe(false)
    if (!result.success) {
      expect(result.error.issues).toContainEqual(
        expect.objectContaining({ message: error })
      )
    }
  }
)

test('exact endpoints beat the longest prefix and saving preserves future rules', () => {
  const rules = {
    'gemini-*': 'gemini',
    'gemini-3*': 'responses',
    'gemini-3-pro': 'messages',
    'claude-*': 'messages',
    'future-exact-model': 'chat',
  }
  expect(modelUpstreamEndpoint(rules, 'gemini-3-pro')).toBe('messages')
  expect(modelUpstreamEndpoint(rules, 'gemini-3-flash')).toBe('responses')
  expect(modelUpstreamEndpoint(rules, 'gemini-2')).toBe('gemini')
  expect(modelUpstreamEndpoint(rules, 'other')).toBeUndefined()
  const values = transformChannelToFormDefaults({
    ...editingChannel,
    models: 'gemini-3-pro,other',
    setting: JSON.stringify({
      supported_endpoints: ['chat'],
      model_endpoints: rules,
    }),
  })
  expect(channelFormSchema.safeParse(values).success).toBe(true)
  expect(JSON.parse(buildSettingJSON(values)).model_endpoints).toEqual(rules)
  for (const invalid of [
    '*',
    'a*b',
    'model**',
    ' model',
    'model ',
    'model name',
    'model *',
    'model\tname',
    'model\nname',
    'model\rname',
    'model\u0085name',
    'model\u00a0name',
    'model\u2028name',
    'model\u3000name',
    'model\ufeffname',
  ]) {
    const result = channelFormSchema.safeParse({
      ...values,
      model_endpoints: { [invalid]: 'chat' },
    })
    expect(result.success).toBe(false)
    if (!result.success) {
      expect(result.error.issues).toContainEqual(
        expect.objectContaining({
          path: ['model_endpoints'],
          message: 'Use an exact model name or a prefix ending in a single *.',
        })
      )
    }
  }
})

test('clearing the channel catalog keeps exact and wildcard rules editable and accepts new rules without selecting models', async () => {
  pluginOptions = []
  editingChannel.models = 'retired-model'
  const rules = { 'retired-model': 'gemini', 'future-*': 'responses' }
  editingChannel.setting = JSON.stringify({ model_endpoints: rules })
  const put = vi.spyOn(api, 'put').mockImplementation(async (_url, payload) => {
    editingChannel = { ...editingChannel, ...(payload as Partial<Channel>) }
    return { data: { success: true } }
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Clear All' }))
  expect(screen.getByText('2 model mapping(s)')).toBeVisible()
  await user.click(
    screen.getByRole('button', { name: 'Set model upstream endpoints' })
  )
  const dialog = within(
    await screen.findByRole('dialog', { name: 'Model upstream endpoint' })
  )
  expect(dialog.queryByRole('combobox', { name: 'Model' })).toBeNull()
  expect(dialog.getByDisplayValue('retired-model')).toBeVisible()
  expect(dialog.getByDisplayValue('future-*')).toBeVisible()
  const done = dialog.getByRole('button', { name: 'Done' })
  expect(done).toBeEnabled()
  for (const pattern of ['future-exact-model', 'claude-*']) {
    await user.click(dialog.getByRole('button', { name: 'Add rule' }))
    expect(done).toBeDisabled()
    const inputs = dialog.getAllByRole('textbox', { name: 'Model or prefix' })
    const input = inputs.at(-1)
    if (!input) throw new Error('model endpoint input is missing')
    await user.type(input, pattern)
    expect(done).toBeEnabled()
  }
  await user.click(done)
  expect(screen.getByText('4 model mapping(s)')).toBeVisible()
  const models = within(screen.getByRole('group', { name: 'Models' }))
  expect(
    models.getByRole('combobox', { name: 'Select models or add custom ones' })
  ).toHaveValue('')
  expect(models.queryByRole('button', { name: 'retired-model' })).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(editingChannel.models).toBe('')
  const expected = {
    ...rules,
    'future-exact-model': 'chat',
    'claude-*': 'chat',
  }
  expect(JSON.parse(editingChannel.setting ?? '{}').model_endpoints).toEqual(
    expected
  )
  await waitFor(() =>
    expect(screen.queryByRole('dialog', { name: 'Edit Channel' })).toBeNull()
  )
  await user.click(screen.getByRole('button', { name: 'Open channel' }))
  await screen.findByDisplayValue('Existing channel')
  expect(screen.getByText('4 model mapping(s)')).toBeVisible()
  await user.click(
    screen.getByRole('button', { name: 'Set model upstream endpoints' })
  )
  const reopened = within(
    await screen.findByRole('dialog', { name: 'Model upstream endpoint' })
  )
  for (const pattern of Object.keys(expected)) {
    expect(reopened.getByDisplayValue(pattern)).toBeVisible()
  }
  expect(reopened.getByRole('button', { name: 'Done' })).toBeEnabled()
})

test.each([
  {
    pattern: 'model-a',
    endpoint: 'gemini',
    label: 'Gemini generateContent (:generateContent)',
  },
  {
    pattern: 'model-*',
    endpoint: 'responses',
    label: 'Responses (/v1/responses)',
  },
])(
  'redirected models show both their target and $pattern endpoint hint',
  async ({ pattern, endpoint, label }) => {
    editingChannel.models = 'model-a'
    editingChannel.model_mapping = '{"model-a":"Exact-Upstream"}'
    editingChannel.setting = JSON.stringify({
      model_endpoints: { [pattern]: endpoint },
    })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    const models = within(screen.getByRole('group', { name: 'Models' }))
    await user.click(
      models.getByRole('combobox', { name: 'Select models or add custom ones' })
    )
    const option = await screen.findByRole('option', { name: 'model-a' })
    const hint = `Redirects to Exact-Upstream · Upstream endpoint: ${label}`
    expect(within(option).getByText(hint)).toBeVisible()
    expect(option).toHaveAccessibleDescription(hint)
    expect(editingChannel.models).toBe('model-a')
  }
)

test('mapping rows reject duplicates and reveal a prefix after removing an exact rule', async () => {
  editingChannel.models = 'gemini-3-pro,other'
  editingChannel.setting = JSON.stringify({
    supported_endpoints: ['chat'],
    model_endpoints: { 'gemini-3-pro': 'responses', 'gemini-*': 'gemini' },
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(
    screen.getByRole('button', { name: 'Set model upstream endpoints' })
  )
  const dialog = within(
    await screen.findByRole('dialog', { name: 'Model upstream endpoint' })
  )
  await user.click(dialog.getByRole('button', { name: 'Add rule' }))
  const done = dialog.getByRole('button', { name: 'Done' })
  expect(done).toBeDisabled()
  const input = dialog.getAllByRole('textbox', { name: 'Model or prefix' })[2]
  await user.type(input, 'gemini-*')
  expect(done).toBeDisabled()
  for (const invalid of ['*', 'model name', 'gemini- *', 'gemini-\u00a0*']) {
    fireEvent.change(input, { target: { value: invalid } })
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(done).toBeDisabled()
  }
  fireEvent.change(input, { target: { value: 'gpt-5*' } })
  expect(done).toBeEnabled()
  await user.click(dialog.getAllByRole('button', { name: 'Delete rule' })[0])
  expect(dialog.getByText(/gemini-\* → Gemini/)).toBeVisible()
  await user.click(done)
  await user.click(
    screen.getByRole('button', { name: 'Set model upstream endpoints' })
  )
  expect(screen.getByDisplayValue('gpt-5*')).toBeVisible()
})

test('model endpoint editor chooses a model endpoint, shows inheritance and saves setting JSON', async () => {
  editingChannel.models = 'model-a,model-b'
  editingChannel.setting = JSON.stringify({
    supported_endpoints: ['gemini', 'responses'],
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(
    screen.getByRole('button', { name: 'Set model upstream endpoints' })
  )
  const dialog = await screen.findByRole('dialog', {
    name: 'Model upstream endpoint',
  })
  expect(dialog.querySelector('#model-endpoint-model')?.textContent).toContain(
    'model-a'
  )
  expect(
    screen.getByText(/Inherits the channel upstream endpoints/)
  ).toBeInTheDocument()
  await user.click(
    screen.getByRole('combobox', { name: 'Upstream endpoint for model-a' })
  )
  await user.click(
    screen.getByRole('option', {
      name: 'Gemini generateContent (:generateContent)',
    })
  )
  expect(
    screen.getByRole('combobox', {
      name: 'Upstream endpoint for model-a',
    })
  ).toHaveTextContent('Gemini generateContent (:generateContent)')
  await user.click(
    screen.getByRole('combobox', { name: 'Gemini endpoint authentication' })
  )
  await user.click(
    screen.getByRole('option', { name: 'Authorization: Bearer header' })
  )
  await user.click(screen.getByRole('button', { name: 'Done' }))
  expect(
    screen.queryByRole('dialog', { name: 'Model upstream endpoint' })
  ).not.toBeInTheDocument()
  expect(screen.getByText('1 model mapping(s)')).toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  const saved = JSON.parse(
    (put.mock.calls[0][1] as { setting: string }).setting
  )
  expect(saved.model_endpoints).toEqual({ 'model-a': 'gemini' })
  expect(saved.gemini_upstream_auth).toBe('bearer')
  expect(saved.supported_endpoints).toEqual(['gemini', 'responses'])
})

test('model endpoint editor shows the inherited Key protocol and can restore inheritance', async () => {
  editingChannel.models = 'model-a,model-b'
  editingChannel.setting = JSON.stringify({
    supported_endpoints: ['chat'],
    model_endpoints: { 'model-b': 'responses' },
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(
    screen.getByRole('button', { name: 'Set model upstream endpoints' })
  )
  const dialog = await screen.findByRole('dialog', {
    name: 'Model upstream endpoint',
  })
  await user.click(
    screen.getByRole('combobox', { name: 'Upstream endpoint for model-a' })
  )
  await user.click(
    screen.getByRole('option', { name: 'Responses (/v1/responses)' })
  )
  await user.click(dialog.querySelector('#model-endpoint-model') as HTMLElement)
  await user.click(screen.getByRole('option', { name: 'model-b' }))
  expect(
    screen.getByRole('combobox', { name: 'Upstream endpoint for model-b' })
  ).toHaveTextContent('Responses (/v1/responses)')
  await user.click(
    screen.getByRole('combobox', { name: 'Upstream endpoint for model-b' })
  )
  await user.click(screen.getByRole('option', { name: 'Inherit' }))
  expect(
    screen.getByText(/Inherits the channel upstream endpoints/)
  ).toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Done' }))
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  const saved = JSON.parse(
    (put.mock.calls[0][1] as { setting: string }).setting
  )
  expect(saved.model_endpoints).toEqual({ 'model-a': 'responses' })
  expect(saved.gemini_upstream_auth).toBeUndefined()
})

test.each([undefined, null, 0, 15])(
  'channel request limits preserve timeout %s through save and reload',
  (timeout) => {
    const channel = {
      ...editingChannel,
      setting: JSON.stringify({
        max_concurrent_requests: 2,
        upstream_first_byte_timeout_seconds: timeout,
      }),
    }
    const values = transformChannelToFormDefaults(channel)
    const saved = JSON.parse(buildSettingJSON(values))
    expect(saved.max_concurrent_requests).toBe(2)
    if (timeout == null) {
      expect(saved).not.toHaveProperty('upstream_first_byte_timeout_seconds')
    } else {
      expect(saved.upstream_first_byte_timeout_seconds).toBe(timeout)
    }
    expect(
      transformChannelToFormDefaults({
        ...channel,
        setting: JSON.stringify(saved),
      })
    ).toMatchObject({
      max_concurrent_requests: 2,
      upstream_first_byte_timeout_mode: timeout == null ? 'inherit' : 'custom',
      upstream_first_byte_timeout_seconds: timeout ?? 0,
    })
    expect(getChannelConfigurationState(values, {}, true).sections.other).toBe(
      'configured'
    )
  }
)

test.each([
  ['max_concurrent_requests', -1],
  ['max_concurrent_requests', 2.5],
  ['max_concurrent_requests', 1000001],
  ['upstream_first_byte_timeout_seconds', -1],
  ['upstream_first_byte_timeout_seconds', 1.5],
  ['upstream_first_byte_timeout_seconds', 86401],
])(
  'channel request limits reject %s=%s and locate its settings tab',
  (field, value) => {
    const values = {
      ...transformChannelToFormDefaults(editingChannel),
      upstream_first_byte_timeout_mode: 'custom',
      [field]: value,
    }
    const result = channelFormSchema.safeParse(values)
    expect(result.success).toBe(false)
    if (!result.success) {
      expect(result.error.issues.some((issue) => issue.path[0] === field)).toBe(
        true
      )
    }
    expect(getChannelConfigurationSection(String(field))).toBe('other')
  }
)

test('channel request limits expose custom zero and restore inheritance on save', async () => {
  editingChannel.setting =
    '{"max_concurrent_requests":2,"upstream_first_byte_timeout_seconds":0}'
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  expect(
    screen.getByRole('spinbutton', { name: 'Channel concurrency limit' })
  ).toHaveValue(2)
  expect(
    screen.getByRole('spinbutton', {
      name: 'Custom first-byte timeout (seconds)',
    })
  ).toHaveValue(0)
  await user.click(
    screen.getByRole('combobox', { name: 'Upstream first-byte timeout' })
  )
  await user.click(
    screen.getByRole('option', { name: 'Inherit global setting' })
  )
  expect(
    screen.queryByRole('spinbutton', {
      name: 'Custom first-byte timeout (seconds)',
    })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  const saved = JSON.parse(
    (put.mock.calls[0][1] as { setting: string }).setting
  )
  expect(saved.max_concurrent_requests).toBe(2)
  expect(saved).not.toHaveProperty('upstream_first_byte_timeout_seconds')
})

test('channel request limits save an explicit custom zero instead of inheritance', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  fireEvent.change(
    screen.getByRole('spinbutton', { name: 'Channel concurrency limit' }),
    { target: { value: '2' } }
  )
  await user.click(
    screen.getByRole('combobox', { name: 'Upstream first-byte timeout' })
  )
  await user.click(screen.getByRole('option', { name: 'Custom' }))
  const seconds = screen.getByRole('spinbutton', {
    name: 'Custom first-byte timeout (seconds)',
  })
  fireEvent.change(seconds, { target: { value: '15' } })
  fireEvent.change(seconds, { target: { value: '0' } })
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(
    JSON.parse((put.mock.calls[0][1] as { setting: string }).setting)
  ).toMatchObject({
    max_concurrent_requests: 2,
    upstream_first_byte_timeout_seconds: 0,
  })
})
let client: QueryClient
let editingChannel: Channel
let pluginOptions: TaskPluginOption[]
let requestPluginInstances: RequestPluginInstance[]
const plugins: TaskPluginOption[] = [
  {
    key: 'video-a',
    name: 'Video A',
    icon: 'text:VA',
    baseUrl: 'https://a.example',
    models: ['video-a-1'],
    upstreams: ['vendor', 'new_api'],
  },
  {
    key: 'video-b',
    name: 'Video B',
    icon: 'text:VB',
    baseUrl: 'https://b.example',
    models: ['video-b-1'],
    upstreams: ['vendor', 'new_api'],
  },
  {
    // Vendor-only: bindable to a Task Plugin channel, never to a New API one.
    key: 'no-address',
    name: 'No Address',
    icon: 'text:NA',
    models: ['video-c-1'],
  },
]

const soraPlugin: TaskPluginOption = {
  key: 'sora',
  name: 'Sora',
  icon: 'text',
  baseUrl: 'https://video.example',
  models: ['sora-2'],
}

function deferredResponse<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((finish) => {
    resolve = finish
  })
  return { promise, resolve }
}

function ConfigurationHarness(props: {
  initialOpen?: boolean
  currentRow?: Channel
  clearRowOnClose?: boolean
}) {
  const [open, setOpen] = useState(props.initialOpen ?? true)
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
          <button type='button' onClick={() => setOpen(true)}>
            Open channel
          </button>
          <ChannelMutateDrawer
            open={open}
            onOpenChange={setOpen}
            currentRow={
              open || !props.clearRowOnClose ? props.currentRow : null
            }
          />
        </ChannelsProvider>
      </RouterContextProvider>
    </QueryClientProvider>
  )
}

beforeEach(() => {
  pluginOptions = plugins
  requestPluginInstances = []
  editingChannel = channelSchema.parse({
    id: 42,
    name: 'Existing channel',
    type: 1,
    key: '',
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    models: 'custom-model',
    group: 'default',
    base_url: 'https://saved.example',
  })
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    },
  })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/channel/42') {
      return { data: { success: true, data: editingChannel } }
    }
    if (url === '/api/channel/fetch_models/42') {
      return { data: { success: true, data: ['upstream-model'] } }
    }
    if (url === '/api/task_plugin_options') {
      return { data: { success: true, data: pluginOptions } }
    }
    if (url === '/api/request_plugin/instances') {
      return {
        data: { success: true, data: { instances: requestPluginInstances } },
      }
    }
    if (url === '/api/channel/models') {
      return { data: { success: true, data: [{ id: 'custom-model' }] } }
    }
    if (url === '/api/channel/default_base_urls') {
      return {
        data: {
          success: true,
          data: {
            22: 'https://fastgpt.server.example/api/openapi',
            24: 'https://gemini.server.example',
            43: 'https://deepseek.server.example',
            45: 'https://volcengine.server.example',
          },
        },
      }
    }
    if (url === '/api/group/') {
      return { data: { success: true, data: ['default', 'premium'] } }
    }
    if (url === '/api/prefill_group') {
      return { data: { success: true, data: [] } }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
  window.localStorage.clear()
  Object.defineProperty(window, 'innerWidth', {
    configurable: true,
    writable: true,
    value: 1024,
  })
})

// Editing opens the sheet on the left, so the sheet spans x = 0..900 and the
// free space for the floating panel is on its right.
function useWideScreen() {
  Object.defineProperty(window, 'innerWidth', {
    configurable: true,
    writable: true,
    value: 1920,
  })
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
    x: 0,
    y: 0,
    left: 0,
    top: 0,
    right: 900,
    bottom: 900,
    width: 900,
    height: 900,
    toJSON: () => ({}),
  } as DOMRect)
}

test('changing built-in providers updates server-provided URL placeholders without replacing the draft address', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: /^DeepSeek / }))
  const address = screen.getByRole('textbox', { name: 'Base URL' })
  await waitFor(() =>
    expect(address).toHaveAttribute(
      'placeholder',
      'https://deepseek.server.example'
    )
  )
  expect(address).toHaveValue('')
  await user.type(address, 'https://custom.example')

  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /^Gemini / }))
  const geminiAddress = screen.getByRole('textbox', { name: 'Base URL' })
  expect(geminiAddress).toHaveAttribute(
    'placeholder',
    'https://gemini.server.example'
  )
  expect(geminiAddress).toHaveValue('https://custom.example')
  await user.clear(geminiAddress)
  expect(geminiAddress).toHaveValue('')

  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /^New API / }))
  expect(screen.getByRole('textbox', { name: 'Base URL' })).toHaveAttribute(
    'placeholder',
    'Leave empty to use default'
  )
})

test.each([
  {
    type: 43,
    label: /^Base URL$/,
    url: 'https://deepseek.server.example',
    savedUrl: '',
  },
  {
    type: 22,
    label: /^Private Deployment URL$/,
    url: 'https://fastgpt.server.example/api/openapi',
    savedUrl: '',
  },
  {
    type: 45,
    label: /^API Base URL/,
    url: 'https://volcengine.server.example',
    savedUrl: 'https://custom.example',
  },
  {
    type: CHANNEL_TYPE_VLLM,
    label: /^Base URL/,
    url: 'vLLM server address, without /v1',
    savedUrl: 'http://localhost:8000',
  },
  {
    type: CHANNEL_TYPE_SGLANG,
    label: /^Base URL/,
    url: 'SGLang server address, without /v1',
    savedUrl: 'http://localhost:30000',
  },
])(
  'editing type $type keeps the URL placeholder out of the saved address',
  async ({ type, label, url, savedUrl }) => {
    editingChannel.type = type
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    if (type === 45) {
      const addressLabel = screen.getByText('API Base URL')
      for (let click = 0; click < 10; click++) {
        fireEvent.click(addressLabel)
      }
    }
    const address = screen.getByRole('textbox', { name: label })
    await waitFor(() => expect(address).toHaveAttribute('placeholder', url))
    expect(address).toHaveValue('https://saved.example')
    await user.clear(address)
    expect(address).toHaveValue('')
    if (savedUrl) await user.type(address, savedUrl)
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalled())
    expect(put.mock.calls[0]?.[1]).toMatchObject({ id: 42, base_url: savedUrl })
  }
)

test('an unavailable default URL endpoint keeps the fallback placeholder and allows saving a custom address', async () => {
  const onInternalServerError = vi.fn()
  client = createAppQueryClient(onInternalServerError)
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/channel/default_base_urls') {
      throw Object.assign(new Error('Endpoint unavailable'), {
        response: { status: 500 },
      })
    }
    return originalGet?.(url, config)
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const address = screen.getByRole('textbox', { name: 'Base URL' })
  expect(address).toHaveAttribute('placeholder', 'Leave empty to use default')
  expect(address).toHaveValue('https://saved.example')
  await user.clear(address)
  await user.type(address, 'https://custom.example')
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).toMatchObject({
    id: 42,
    base_url: 'https://custom.example',
  })
  expect(api.get).toHaveBeenCalledWith('/api/channel/default_base_urls')
  expect(onInternalServerError).not.toHaveBeenCalled()
})

test('model mapping help opens on click, stays open after pointer exit, and closes without dismissing the channel', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  const trigger = screen.getByRole('button', {
    name: 'How model mapping works',
  })
  expect(trigger).toHaveAttribute('type', 'button')
  expect(trigger).toHaveClass('size-4')
  expect(trigger).toHaveAttribute('aria-expanded', 'false')

  await user.click(trigger)
  const help = await screen.findByRole('dialog', { name: 'Request flow' })
  expect(trigger).toHaveAttribute('aria-expanded', 'true')
  expect(within(help).getByText('client-model')).toBeVisible()
  expect(within(help).getByText('upstream-model')).toBeVisible()
  await user.unhover(trigger)
  expect(help).toBeVisible()

  await user.keyboard('{Escape}')
  await waitFor(() => expect(help).not.toBeInTheDocument())
  expect(trigger).toHaveFocus()
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
  expect(screen.getByRole('dialog', { name: 'Edit Channel' })).toBeVisible()
})

test('model mapping help supports keyboard activation and wraps long model names within the viewport', async () => {
  editingChannel.model_mapping =
    '{"customer-production-reasoning-model-alias":"provider/region/deployment/production-reasoning-model-version"}'
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  const trigger = screen.getByRole('button', {
    name: 'How model mapping works',
  })
  trigger.focus()
  await user.keyboard('{Enter}')
  const help = await screen.findByRole('dialog', { name: 'Request flow' })
  expect(help).toHaveClass(
    'flex-col',
    'w-96',
    'max-w-[calc(100vw-2rem)]',
    'text-sm'
  )
  expect(
    within(help).getByText('customer-production-reasoning-model-alias')
  ).toHaveClass('wrap-anywhere')
  expect(
    within(help).getByText(
      'provider/region/deployment/production-reasoning-model-version'
    )
  ).toHaveClass('wrap-anywhere')

  await user.keyboard('{Escape}')
  await waitFor(() => expect(help).not.toBeInTheDocument())
  await user.keyboard(' ')
  expect(
    await screen.findByRole('dialog', { name: 'Request flow' })
  ).toBeVisible()
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Request flow' })
    ).not.toBeInTheDocument()
  )
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
})

test('selecting a plugin opens a prefilled channel and creates its explicit binding', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  expect(
    screen.getByRole('combobox', {
      name: 'Search providers, plugins, or type numbers',
    })
  ).toBeVisible()
  expect(
    screen.queryByRole('textbox', { name: /^Name\s*\*$/ })
  ).not.toBeInTheDocument()
  await user.click(await screen.findByRole('option', { name: /Video A/ }))
  expect(screen.getByRole('textbox', { name: /^Name\s*\*$/ })).toHaveValue(
    'Video A'
  )
  expect(screen.getByDisplayValue('https://a.example')).toBeVisible()
  expect(screen.queryByLabelText('Task plugin *')).not.toBeInTheDocument()
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'channel-secret' },
  })
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  await waitFor(() => expect(post).toHaveBeenCalled())
  const [url, payload] = post.mock.calls[0]
  expect(url).toBe('/api/channel')
  expect(payload).toMatchObject({
    mode: 'single',
    channel: {
      name: 'Video A',
      type: 61,
      key: 'channel-secret',
      models: 'video-a-1',
      base_url: 'https://a.example',
      group: 'default',
    },
  })
  expect(
    JSON.parse((payload as { channel: { setting: string } }).channel.setting)
      .task_plugin_key
  ).toBe('video-a')
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  await user.click(screen.getByRole('button', { name: 'Open channel' }))
  await user.click(await screen.findByRole('option', { name: /Video A/ }))
  expect(screen.getByLabelText('API Key *')).toHaveValue('')
})

test('changing plugins preserves credentials and custom settings while applying existing model and address rules', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(await screen.findByRole('option', { name: /Video A/ }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'keep-secret' },
  })
  fireEvent.change(screen.getByLabelText('Name *'), {
    target: { value: 'My channel' },
  })
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  fireEvent.change(screen.getByLabelText('Priority'), {
    target: { value: '7' },
  })
  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(
    screen.getByRole('option', { name: 'Video B Plugin video-b' })
  )
  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  expect(screen.getByLabelText('API Key *')).toHaveValue('keep-secret')
  expect(screen.getByLabelText('Name *')).toHaveValue('My channel')
  expect(screen.getByDisplayValue('https://b.example')).toBeVisible()
  fireEvent.change(screen.getByDisplayValue('https://b.example'), {
    target: { value: 'https://custom.example' },
  })
  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /Video A/ }))
  expect(screen.getByDisplayValue('https://custom.example')).toBeVisible()
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  expect(screen.getByLabelText('Priority')).toHaveValue(7)
})

test('canceling provider selection or selecting the same provider preserves adjusted models', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(await screen.findByRole('option', { name: /Video A/ }))
  await user.click(screen.getByRole('button', { name: 'Clear All' }))
  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  expect(screen.getByRole('dialog')).toHaveAccessibleDescription(/Video A/)
  expect(screen.getByRole('option', { name: /Video A/ })).toHaveAttribute(
    'aria-current',
    'true'
  )
  expect(
    within(
      screen.getByRole('button', { name: 'Back to configuration' })
    ).getByText('Video A')
  ).toBeVisible()
  await user.click(
    screen.getByRole('button', { name: 'Back to configuration' })
  )
  expect(screen.getByRole('button', { name: 'Change provider' })).toHaveFocus()
  expect(
    screen.getByRole('button', { name: 'Configure Models' })
  ).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /Video A/ }))
  expect(
    screen.getByRole('button', { name: 'Configure Models' })
  ).toBeDisabled()
})

test.each(['Cancel', 'Escape'])(
  '%s while changing an existing provider returns to the same draft and category',
  async (action) => {
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
    fireEvent.change(screen.getByLabelText('Priority'), {
      target: { value: '8' },
    })
    await user.click(screen.getByRole('button', { name: 'Change provider' }))
    if (action === 'Escape') {
      await user.keyboard('{Escape}')
    } else {
      await user.click(screen.getByRole('button', { name: 'Cancel' }))
    }
    expect(screen.getByRole('dialog')).toBeVisible()
    expect(
      screen.getByRole('tab', { name: /Routing & Mapping/ })
    ).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByLabelText('Priority')).toHaveValue(8)
    const providerControl = screen.getByRole('button', {
      name: 'Change provider',
    })
    expect(providerControl).toHaveFocus()
    expect(providerControl).toHaveTextContent('OpenAI')
  }
)

test('submitting a missing plugin address focuses its field without leaving creation', async () => {
  const post = vi.spyOn(api, 'post')
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(await screen.findByRole('option', { name: /No Address/ }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'test-key' },
  })
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  await waitFor(() =>
    expect(
      screen.getByRole('tab', { name: /Connection & Models/ })
    ).toHaveAttribute('aria-selected', 'true')
  )
  expect(
    screen.getByText('Base URL is required for this channel type')
  ).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /Video A/ }))
  await waitFor(() =>
    expect(
      screen.queryByText('Base URL is required for this channel type')
    ).not.toBeInTheDocument()
  )
})

test('a hidden creation drawer does not request plugin options', async () => {
  render(<ConfigurationHarness initialOpen={false} />)
  expect(api.get).not.toHaveBeenCalledWith('/api/task_plugin_options')
  await userEvent.click(screen.getByRole('button', { name: 'Open channel' }))
  expect(await screen.findByRole('option', { name: /Video A/ })).toBeVisible()
})

test('configuration navigation retains its height when the form content overflows', async () => {
  render(<ConfigurationHarness />)
  await userEvent.click(await screen.findByRole('option', { name: /Video A/ }))
  const navigation = screen.getByRole('tablist', {
    name: 'Channel configuration',
  })
  expect(navigation.parentElement).toHaveClass('shrink-0')
  expect(screen.getByRole('dialog')).toHaveClass('sm:max-w-7xl')
})

test('without plugin binding permission only built-in providers are offered', () => {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: {
        id: 2,
        username: 'admin',
        role: ROLE.ADMIN,
        permissions: {
          admin_permissions: { channel: { sensitive_write: true } },
        },
      },
    },
  })
  render(<ConfigurationHarness />)
  expect(screen.getByRole('option', { name: /^OpenAI / })).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Plugins' })
  ).not.toBeInTheDocument()
  expect(api.get).not.toHaveBeenCalledWith('/api/task_plugin_options')
})

test('plugin loading failure can be retried while built-in providers remain selectable', async () => {
  const originalGet = vi.mocked(api.get).getMockImplementation()
  let fail = true
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/task_plugin_options' && fail) {
      fail = false
      throw new Error('Offline')
    }
    return originalGet?.(url, config)
  })
  render(<ConfigurationHarness />)
  expect(await screen.findByText('Failed to load plugins')).toBeVisible()
  expect(screen.getByRole('option', { name: /^OpenAI / })).toBeVisible()
  await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByRole('option', { name: /Video A/ })).toBeVisible()
})

test('a plugin that only processes requests is not offered as a channel provider', async () => {
  pluginOptions = [
    ...plugins,
    {
      key: 'request-filter',
      name: 'Request filter',
      icon: 'text:RF',
      models: [],
      task: false,
      provider: false,
      transform: true,
    },
  ]
  render(<ConfigurationHarness />)

  expect(await screen.findByRole('option', { name: /Video A/ })).toBeVisible()
  expect(
    screen.queryByRole('option', { name: /Request filter/ })
  ).not.toBeInTheDocument()
})

test('creating a migrated provider uses its plugin binding instead of the legacy type', async () => {
  pluginOptions = [soraPlugin]
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  const plugin = await screen.findByRole('option', { name: 'Sora Plugin sora' })
  expect(
    screen.queryByRole('option', { name: 'Sora Built-in #55' })
  ).not.toBeInTheDocument()
  await user.click(plugin)
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'test-key' },
  })
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel',
      expect.objectContaining({
        channel: expect.objectContaining({ type: 61 }),
      }),
      expect.anything()
    )
  )
  const payload = post.mock.calls[0]?.[1] as { channel: { setting: string } }
  expect(JSON.parse(payload.channel.setting)).toMatchObject({
    task_plugin_key: 'sora',
  })
})

test.each(['create', 'edit'])(
  '%s selects plugin models in the shared model dialog while preserving the built-in connection',
  async (mode) => {
    pluginOptions = [
      {
        ...soraPlugin,
        channelTypes: [1, 55],
        description: { en: 'Video generation' },
        models: [
          'custom-model',
          'sora-2',
          'sora-3',
          'sora-4',
          'sora-5',
          'sora-6',
          'sora-7',
        ],
      },
    ]
    editingChannel = {
      ...editingChannel,
      model_mapping: '{"custom-model":"upstream-model"}',
    }
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true } })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(
      <ConfigurationHarness
        currentRow={mode === 'edit' ? editingChannel : undefined}
      />
    )
    if (mode === 'create') {
      await user.click(
        screen.getByRole('option', { name: 'OpenAI Built-in #1' })
      )
      fireEvent.change(screen.getByLabelText('Name *'), {
        target: { value: 'Combined channel' },
      })
      fireEvent.change(screen.getByLabelText('API Key *'), {
        target: { value: 'channel-key' },
      })
      fireEvent.change(screen.getByLabelText(/^Base URL$/), {
        target: { value: 'https://channel.example' },
      })
    } else {
      await screen.findByDisplayValue('Existing channel')
    }
    const extensions = await screen.findByRole('group', {
      name: 'Plugin extensions',
    })
    expect(extensions).toHaveClass('flex-wrap')
    expect(
      within(extensions).queryByText('Video generation')
    ).not.toBeInTheDocument()
    expect(within(extensions).queryByText('sora-2')).not.toBeInTheDocument()
    const extension = within(extensions).getByRole('button', {
      name: `Sora Selected ${mode === 'edit' ? 1 : 0} / 7`,
    })
    expect(extension).toHaveAttribute('aria-haspopup', 'dialog')
    expect(
      screen.getByRole('button', { name: 'Configure Models' })
    ).toBeEnabled()
    await user.click(extension)
    const dialog = within(
      screen.getByRole('dialog', { name: 'Configure Models' })
    )
    expect(dialog.getByRole('tab', { name: 'Sora' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    expect(dialog.getByRole('checkbox', { name: 'sora-7' })).not.toBeChecked()
    expect(dialog.getByRole('checkbox', { name: 'sora-2' })).not.toBeChecked()
    expect(
      dialog.getByRole('checkbox', { name: 'custom-model' })
    ).toHaveAttribute('aria-checked', String(mode === 'edit'))
    await user.click(dialog.getByRole('checkbox', { name: 'sora-2' }))
    await user.click(dialog.getByRole('button', { name: 'Apply' }))
    expect(extension).toHaveAccessibleName(
      `Sora Selected ${mode === 'edit' ? 2 : 1} / 7`
    )
    expect(screen.getByRole('button', { name: 'sora-2' })).toBeVisible()
    const selector = screen.getByRole('combobox', {
      name: 'Select models or add custom ones',
    })
    await user.click(selector)
    expect(
      screen.getAllByRole('option', { name: 'custom-model' })
    ).toHaveLength(1)
    expect(screen.getByRole('option', { name: 'sora-2' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    await user.keyboard('{Escape}')
    const submitLabel = mode === 'create' ? 'Create Channel' : 'Update Channel'
    await user.click(screen.getByRole('button', { name: submitLabel }))
    if (mode === 'create') {
      await waitFor(() =>
        expect(post).toHaveBeenCalledWith(
          '/api/channel',
          expect.objectContaining({
            channel: expect.objectContaining({
              type: 1,
              name: 'Combined channel',
              base_url: 'https://channel.example',
              key: 'channel-key',
              models: 'sora-2',
            }),
          }),
          expect.anything()
        )
      )
      const payload = post.mock.calls[0]?.[1] as {
        channel: { setting: string }
      }
      expect(JSON.parse(payload.channel.setting)).not.toHaveProperty(
        'task_plugin_key'
      )
    } else {
      await waitFor(() =>
        expect(put).toHaveBeenCalledWith(
          '/api/channel/',
          expect.objectContaining({
            type: 1,
            base_url: 'https://saved.example',
            models: 'custom-model,sora-2',
            model_mapping: '{"custom-model":"upstream-model"}',
          }),
          expect.anything()
        )
      )
      const payload = put.mock.calls[0]?.[1] as { setting: string }
      expect(JSON.parse(payload.setting)).not.toHaveProperty('task_plugin_key')
    }
  }
)

test('plugin model selection shares the field state, preserves other sources, and discards canceled changes', async () => {
  pluginOptions = [
    {
      ...soraPlugin,
      channelTypes: [1],
      models: ['custom-model', 'sora-2', 'sora-2'],
    },
    { ...plugins[0], channelTypes: [1], models: ['custom-model', 'video-a-1'] },
  ]
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  const extensions = within(
    await screen.findByRole('group', { name: 'Plugin extensions' })
  )
  const sora = extensions.getByRole('button', { name: 'Sora Selected 1 / 2' })
  await user.click(sora)
  let dialog = within(screen.getByRole('dialog', { name: 'Configure Models' }))
  await user.click(dialog.getByRole('checkbox', { name: 'sora-2' }))
  await user.click(dialog.getByRole('tab', { name: 'Video A' }))
  expect(
    dialog.queryByRole('checkbox', { name: 'sora-2' })
  ).not.toBeInTheDocument()
  expect(dialog.getByRole('checkbox', { name: 'custom-model' })).toBeChecked()
  await user.click(dialog.getByRole('checkbox', { name: 'video-a-1' }))
  await user.click(dialog.getByRole('tab', { name: 'All' }))
  expect(
    dialog.getAllByRole('checkbox', { name: 'custom-model' })
  ).toHaveLength(1)
  expect(dialog.getByRole('checkbox', { name: 'sora-2' })).toBeChecked()
  await user.click(dialog.getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(sora).toHaveFocus())
  expect(sora).toHaveAccessibleName('Sora Selected 1 / 2')
  expect(
    screen.queryByRole('button', { name: 'sora-2' })
  ).not.toBeInTheDocument()

  await user.click(sora)
  dialog = within(screen.getByRole('dialog', { name: 'Configure Models' }))
  expect(dialog.getByRole('checkbox', { name: 'sora-2' })).not.toBeChecked()
  await user.click(dialog.getByRole('checkbox', { name: 'custom-model' }))
  await user.click(dialog.getByRole('checkbox', { name: 'sora-2' }))
  await user.click(dialog.getByRole('button', { name: 'Apply' }))
  expect(sora).toHaveAccessibleName('Sora Selected 1 / 2')
  expect(
    extensions.getByRole('button', { name: 'Video A Selected 0 / 2' })
  ).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'custom-model' })
  ).not.toBeInTheDocument()
  const selector = screen.getByRole('combobox', {
    name: 'Select models or add custom ones',
  })
  await user.click(selector)
  await user.click(screen.getByRole('option', { name: 'sora-2' }))
  await user.keyboard('{Escape}')
  expect(sora).toHaveAccessibleName('Sora Selected 0 / 2')
  expect(screen.getByRole('button', { name: 'Configure Models' })).toBeEnabled()
})

test('plugin model shortcuts truncate long names and omit plugins without model candidates', () => {
  const name = 'Production Video Generation — International Extended Models'
  render(
    <ChannelPluginExtensions
      plugins={[
        { ...soraPlugin, name },
        { ...plugins[0], models: [] },
      ]}
      selected={[]}
      onConfigure={vi.fn()}
    />
  )
  const row = screen.getByRole('group', { name: 'Plugin extensions' })
  expect(row).toHaveClass('flex-wrap')
  expect(screen.getByText(name)).toHaveClass('truncate', 'max-w-36')
  const trigger = screen.getByRole('button', { name: `${name} Selected 0 / 1` })
  expect(trigger).toHaveAttribute('title', name)
  expect(trigger).toHaveClass('min-w-0', 'max-w-full')
  expect(screen.getAllByRole('button')).toHaveLength(1)
})

test('retrying extension metadata preserves the editable built-in draft and selected models', async () => {
  pluginOptions = [{ ...soraPlugin, channelTypes: [1, 55] }]
  const originalGet = vi.mocked(api.get).getMockImplementation()
  let fail = true
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/task_plugin_options' && fail) {
      fail = false
      throw new Error('Plugin metadata unavailable')
    }
    return originalGet?.(url, config)
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(await screen.findByText('Failed to load plugins')).toBeVisible()
  expect(
    screen.queryByRole('group', { name: 'Plugin extensions' })
  ).not.toBeInTheDocument()
  fireEvent.change(screen.getByLabelText('Name *'), {
    target: { value: 'Keep this draft' },
  })
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(
    await screen.findByRole('group', { name: 'Plugin extensions' })
  ).toBeVisible()
  expect(screen.getByLabelText('Name *')).toHaveValue('Keep this draft')
  expect(screen.getByLabelText(/^Base URL$/)).toHaveValue(
    'https://saved.example'
  )
  expect(screen.getByRole('button', { name: 'custom-model' })).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'sora-2' })
  ).not.toBeInTheDocument()
})

test('loading a replacement plugin preserves an already selected legacy creation draft', async () => {
  const reply = deferredResponse<{
    data: { success: boolean; data: TaskPluginOption[] }
  }>()
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/task_plugin_options') return reply.promise
    return originalGet?.(url, config)
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: 'Sora Built-in #55' }))
  fireEvent.change(screen.getByLabelText('Name *'), {
    target: { value: 'Legacy draft' },
  })
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'draft-key' },
  })
  fireEvent.change(screen.getByLabelText(/^Base URL$/), {
    target: { value: 'https://draft.example' },
  })
  await user.type(
    screen.getByRole('combobox', { name: 'Select models or add custom ones' }),
    'draft-model,'
  )
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await act(async () => {
    reply.resolve({ data: { success: true, data: [soraPlugin] } })
    await reply.promise
  })
  expect(
    await screen.findByRole('option', { name: 'Sora Plugin sora' })
  ).toBeVisible()
  const legacy = screen.getByRole('option', { name: 'Sora Built-in #55' })
  expect(legacy).toHaveAttribute('aria-current', 'true')
  await user.click(legacy)
  expect(screen.getByLabelText('Name *')).toHaveValue('Legacy draft')
  expect(screen.getByLabelText('API Key *')).toHaveValue('draft-key')
  expect(screen.getByLabelText(/^Base URL$/)).toHaveValue(
    'https://draft.example'
  )
  expect(screen.getByRole('button', { name: 'draft-model' })).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel',
      expect.objectContaining({
        channel: expect.objectContaining({ type: 55, name: 'Legacy draft' }),
      }),
      expect.anything()
    )
  )
  const payload = post.mock.calls[0]?.[1] as { channel: { setting: string } }
  expect(JSON.parse(payload.channel.setting)).not.toHaveProperty(
    'task_plugin_key'
  )
})

test('an invalid setting in another category is revealed and focused on submission', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(await screen.findByRole('option', { name: /Video A/ }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'secret' },
  })
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  fireEvent.change(screen.getByLabelText('Proxy Address'), {
    target: { value: 'invalid-proxy' },
  })
  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  await waitFor(() =>
    expect(screen.getByLabelText('Proxy Address')).toHaveFocus()
  )
  expect(screen.getByRole('tab', { name: /Other Settings/ })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  expect(screen.getByLabelText('Proxy Address')).toHaveAttribute(
    'aria-invalid',
    'true'
  )
})

test('plugin creation offers one Multi-Key choice and preserves its one-channel request contract', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(await screen.findByRole('option', { name: /Video A/ }))
  await user.click(screen.getByRole('combobox', { name: 'Add Mode' }))
  expect(
    screen.getAllByRole('option').map((option) => option.textContent)
  ).toEqual(['Single Key', 'Multi-Key Mode (multiple keys, one channel)'])
  await user.click(
    screen.getByRole('option', {
      name: 'Multi-Key Mode (multiple keys, one channel)',
    })
  )
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'first-key\nsecond-key' },
  })
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel',
      expect.objectContaining({
        mode: 'multi_to_single',
        channel: expect.objectContaining({
          key: 'first-key\nsecond-key',
          type: 61,
        }),
      }),
      expect.anything()
    )
  )
})

test('legacy batch creation remains an explicit API payload rather than a second Multi-Key form choice', () => {
  const values = transformChannelToFormDefaults(editingChannel)
  expect(
    transformFormDataToCreatePayload({
      ...values,
      key: 'legacy-one\nlegacy-two',
      multi_key_mode: 'batch',
      batch_add_set_key_prefix_2_name: true,
    })
  ).toMatchObject({
    mode: 'batch',
    batch_add_set_key_prefix_2_name: true,
    channel: { key: 'legacy-one\nlegacy-two' },
  })
})

test('Multi-Key creation discovery sends the whole credential draft and fetches only channel candidates', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: ['alpha-model', 'shared-model', 'beta-model'],
      results: [
        { key_index: 0, models: ['alpha-model', 'shared-model'] },
        { key_index: 1, models: ['beta-model', 'shared-model'] },
      ],
    },
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: /^OpenAI / }))
  await user.click(screen.getByRole('combobox', { name: 'Add Mode' }))
  await user.click(
    screen.getByRole('option', {
      name: 'Multi-Key Mode (multiple keys, one channel)',
    })
  )
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'alpha-key\nbeta-key' },
  })
  await user.type(
    screen.getByRole('combobox', {
      name: 'Select models or add custom ones',
    }),
    'manual-model,'
  )
  const modelPicker = screen.getByRole('combobox', {
    name: 'Select models or add custom ones',
  })
  if (modelPicker.getAttribute('aria-expanded') === 'true') {
    await user.keyboard('{Escape}')
  }
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await screen.findByRole('checkbox', { name: 'beta-model' })
  expect(post).toHaveBeenCalledWith(
    '/api/channel/fetch_models',
    expect.objectContaining({
      key: 'alpha-key\nbeta-key',
      multi_key: true,
    }),
    expect.anything()
  )
  for (const model of ['alpha-model', 'shared-model', 'beta-model']) {
    expect(screen.getByRole('checkbox', { name: model })).not.toBeChecked()
  }
  const models = within(screen.getByRole('group', { name: 'Models' }))
  expect(models.getByRole('button', { name: 'manual-model' })).toBeVisible()
  expect(
    models.queryByRole('button', { name: 'alpha-model' })
  ).not.toBeInTheDocument()
  expect(
    post.mock.calls.every(([url]) => url === '/api/channel/fetch_models')
  ).toBe(true)
  expect(
    screen.queryByText(
      'Model discovery uses the first key; other keys are not tested.'
    )
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('checkbox', { name: 'beta-model' }))
  expect(models.getByRole('button', { name: 'beta-model' })).toBeVisible()
  expect(models.getByRole('button', { name: 'manual-model' })).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(post).toHaveBeenCalledTimes(1)
})

test('changing creation mode cancels pending Multi-Key discovery and never exposes its old candidates', async () => {
  const pending = deferredResponse<{
    data: { success: boolean; data: string[] }
  }>()
  const post = vi.spyOn(api, 'post').mockReturnValue(pending.promise)
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: /^OpenAI / }))
  await user.click(screen.getByRole('combobox', { name: 'Add Mode' }))
  await user.click(
    screen.getByRole('option', {
      name: 'Multi-Key Mode (multiple keys, one channel)',
    })
  )
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'first\nsecond' },
  })
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  const signal = post.mock.calls[0]?.[2]?.signal
  expect(signal).toBeInstanceOf(AbortSignal)
  expect(signal?.aborted).toBe(false)
  await user.click(screen.getByRole('combobox', { name: 'Add Mode' }))
  await user.click(screen.getByRole('option', { name: 'Single Key' }))
  expect(signal?.aborted).toBe(true)
  await act(async () => {
    pending.resolve({ data: { success: true, data: ['obsolete-pool-model'] } })
    await pending.promise
  })
  expect(
    screen.queryByRole('checkbox', { name: 'obsolete-pool-model' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByText(
      'Connection settings changed. Fetch models again to refresh the list.'
    )
  ).toBeVisible()
})

test('a failed creation keeps its draft and prevents duplicate submission while pending', async () => {
  const reply = deferredResponse<{
    data: { success: boolean; message: string }
  }>()
  const post = vi.spyOn(api, 'post').mockReturnValue(reply.promise)
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(await screen.findByRole('option', { name: /Video A/ }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'keep-secret' },
  })
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  expect(screen.getByRole('button', { name: 'Create Channel' })).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  expect(post).toHaveBeenCalledTimes(1)
  await act(async () => {
    reply.resolve({
      data: { success: false, message: 'Upstream configuration rejected' },
    })
    await reply.promise
  })
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Create Channel' })).toBeEnabled()
  )
  expect(screen.getByLabelText('API Key *')).toHaveValue('keep-secret')
  expect(screen.getByLabelText('Name *')).toHaveValue('Video A')
})

test('model discovery discards a response for old credentials and retains manually selected models', async () => {
  const oldReply = deferredResponse<{
    data: { success: boolean; data: string[] }
  }>()
  vi.spyOn(api, 'post')
    .mockReturnValueOnce(oldReply.promise)
    .mockResolvedValueOnce({
      data: { success: true, data: ['current-upstream-model'] },
    })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: /^OpenAI / }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'first-key' },
  })
  await user.type(
    screen.getByRole('combobox', { name: 'Select models or add custom ones' }),
    'custom-model,'
  )
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  expect(await screen.findByText('Fetching models...')).toBeVisible()
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'next-key' },
  })
  await act(async () => {
    oldReply.resolve({ data: { success: true, data: ['old-upstream-model'] } })
    await oldReply.promise
  })
  expect(screen.queryByText('old-upstream-model')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Fetch Models' }))
  await user.click(
    await screen.findByRole('checkbox', { name: 'current-upstream-model' })
  )
  expect(
    screen.getByRole('button', { name: 'current-upstream-model' })
  ).toBeVisible()
  expect(screen.getByText('custom-model')).toBeVisible()
})

test('partial all-Key discovery shows failed Keys and preserves selected models when accepting additions', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: ['new-upstream-model'],
      partial: true,
      results: [
        { key_index: 0, key_entry_id: '101', models: ['new-upstream-model'] },
        {
          key_index: 1,
          key_entry_id: '102',
          error: 'Upstream rejected the key',
        },
      ],
    },
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: /^OpenAI / }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'test-key' },
  })
  await user.type(
    screen.getByRole('combobox', { name: 'Select models or add custom ones' }),
    'manual-model,'
  )
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  expect(
    await screen.findByText('Some keys could not fetch models')
  ).toBeVisible()
  expect(screen.getByText('#2: Upstream rejected the key')).toBeVisible()
  await user.click(
    await screen.findByRole('checkbox', { name: 'new-upstream-model' })
  )
  expect(screen.getByRole('button', { name: 'manual-model' })).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'new-upstream-model' })
  ).toBeVisible()
})

test('model discovery reports failures inline and allows an empty result to fall back to manual models', async () => {
  vi.spyOn(api, 'post')
    .mockResolvedValueOnce({
      data: { success: false, message: 'Upstream rejected the key' },
    })
    .mockResolvedValueOnce({ data: { success: true, data: [] } })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: /^OpenAI / }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'test-key' },
  })
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  expect(await screen.findByText('Upstream rejected the key')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(
    await screen.findByText('No models returned by the upstream')
  ).toBeVisible()
  await user.type(
    screen.getByRole('combobox', { name: 'Select models or add custom ones' }),
    'custom-model,'
  )
  await user.keyboard('{Escape}')
  expect(screen.getByRole('button', { name: 'custom-model' })).toBeVisible()
})

test('quick options and detailed settings share changes across tabs and save the same configuration', async () => {
  editingChannel.setting = JSON.stringify({
    pass_through_body_enabled: true,
    responses_websocket_enabled: true,
  })
  editingChannel.settings = JSON.stringify({
    upstream_model_update_check_enabled: true,
    upstream_model_update_auto_sync_enabled: true,
  })
  editingChannel.auto_ban = 0
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const quick = within(screen.getByRole('group', { name: 'Quick options' }))
  for (const name of [
    'Pass Through Body',
    'Detect model updates',
    'Responses WebSocket',
  ]) {
    const toggle = quick.getByRole('switch', { name })
    expect(toggle).toBeChecked()
    toggle.focus()
    await user.keyboard(' ')
    expect(toggle).not.toBeChecked()
  }
  await user.click(quick.getByRole('switch', { name: 'Auto-disable channel' }))

  await user.click(
    screen.getByRole('tab', { name: /Request & Response/, hidden: true })
  )
  expect(
    screen.getByRole('switch', { name: 'Enable Responses WebSocket' })
  ).not.toBeChecked()
  const passthrough = screen.getByRole('switch', { name: 'Pass Through Body' })
  expect(passthrough).not.toBeChecked()
  await user.click(passthrough)
  expect(passthrough).not.toBeChecked()
  await user.click(
    await screen.findByRole('button', { name: 'Enable passthrough' })
  )
  expect(passthrough).toBeChecked()
  expect(screen.getByRole('switch', { name: 'Force Format' })).toBeVisible()
  expect(
    screen.getByRole('switch', { name: 'Allow service_tier passthrough' })
  ).toBeVisible()

  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  const modelCheck = screen.getByRole('switch', {
    name: 'Upstream Model Update Check',
  })
  expect(modelCheck).not.toBeChecked()
  expect(
    screen.getByRole('switch', { name: 'Auto Sync Upstream Models' })
  ).toHaveAttribute('aria-disabled', 'true')
  await user.click(modelCheck)
  expect(
    screen.getByRole('switch', { name: 'Auto Sync Upstream Models' })
  ).toBeChecked()

  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  expect(screen.getByRole('switch', { name: 'Auto Ban' })).toBeChecked()
  await user.click(screen.getByRole('switch', { name: 'Auto Ban' }))
  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  expect(quick.getByRole('switch', { name: 'Pass Through Body' })).toBeChecked()
  expect(
    quick.getByRole('switch', { name: 'Detect model updates' })
  ).toBeChecked()
  expect(
    quick.getByRole('switch', { name: 'Auto-disable channel' })
  ).not.toBeChecked()
  expect(
    quick.getByRole('switch', { name: 'Responses WebSocket' })
  ).not.toBeChecked()
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as {
    auto_ban: number
    setting: string
    settings: string
  }
  expect(payload.auto_ban).toBe(0)
  expect(JSON.parse(payload.setting)).toMatchObject({
    pass_through_body_enabled: true,
    responses_websocket_enabled: false,
  })
  expect(JSON.parse(payload.settings)).toMatchObject({
    upstream_model_update_check_enabled: true,
    upstream_model_update_auto_sync_enabled: true,
  })
})

test.each(['stacked', 'inline'])(
  'advanced custom body passthrough saves and reloads from %s quick options and can be disabled in detailed settings',
  async (layout) => {
    if (layout === 'inline') useWideScreen()
    const settings = {
      advanced_custom: {
        advanced_routes: [
          {
            incoming_path: '/v1/chat/completions',
            upstream_path: '/v1/chat/completions',
            converter: 'none',
          },
        ],
      },
    }
    editingChannel = {
      ...editingChannel,
      type: 58,
      settings: JSON.stringify(settings),
      header_override: '{"*":true}',
    }
    const put = vi
      .spyOn(api, 'put')
      .mockImplementation(async (_url, payload) => {
        editingChannel = { ...editingChannel, ...(payload as Partial<Channel>) }
        return { data: { success: true } }
      })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    const quick = within(screen.getByRole('group', { name: 'Quick options' }))
    const toggle = quick.getByRole('switch', { name: 'Pass Through Body' })
    expect(toggle).not.toBeChecked()
    expect(
      quick.getByRole('switch', { name: 'Pass Through Request Headers' })
    ).toBeChecked()
    await user.click(toggle)
    const warning = await screen.findByRole('alertdialog', {
      name: 'Enable request body passthrough?',
    })
    expect(warning).toHaveTextContent(
      'Channel-level body passthrough applies to all routes. Requests to routes that require format conversion will fail. To enable passthrough for selected routes only, use the route-level switches instead.'
    )
    await user.click(within(warning).getByRole('button', { name: 'Cancel' }))
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    )
    expect(toggle).not.toBeChecked()
    await user.click(toggle)
    await user.click(
      await screen.findByRole('button', { name: 'Enable passthrough' })
    )
    expect(toggle).toBeChecked()
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(JSON.parse(editingChannel.setting ?? '{}')).toMatchObject({
      pass_through_body_enabled: true,
    })
    expect(JSON.parse(editingChannel.settings ?? '{}').advanced_custom).toEqual(
      settings.advanced_custom
    )
    expect(JSON.parse(editingChannel.header_override ?? '{}')).toEqual({
      '*': true,
    })

    await waitFor(() =>
      expect(
        screen.queryByRole('button', { name: 'Update Channel' })
      ).not.toBeInTheDocument()
    )
    await user.click(screen.getByRole('button', { name: 'Open channel' }))
    await screen.findByDisplayValue('Existing channel')
    expect(
      within(screen.getByRole('group', { name: 'Quick options' })).getByRole(
        'switch',
        { name: 'Pass Through Body' }
      )
    ).toBeChecked()
    await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
    const detailed = within(
      screen.getByRole('group', { name: 'Request processing' })
    ).getByRole('switch', { name: 'Pass Through Body' })
    expect(detailed).toBeChecked()
    await user.click(detailed)
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
    expect(JSON.parse(editingChannel.setting ?? '{}')).toMatchObject({
      pass_through_body_enabled: false,
    })
    expect(JSON.parse(editingChannel.settings ?? '{}').advanced_custom).toEqual(
      settings.advanced_custom
    )
  }
)

test.each(['stacked', 'inline'] as const)(
  '%s no health probes saves, survives reopening and discards canceled changes',
  async (layout) => {
    if (layout === 'inline') useWideScreen()
    const put = vi
      .spyOn(api, 'put')
      .mockImplementation(async (_url, payload) => {
        editingChannel = { ...editingChannel, ...(payload as Partial<Channel>) }
        return { data: { success: true } }
      })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    const toggle = screen.getByRole('switch', { name: 'No health probes' })
    expect(toggle).not.toBeChecked()
    await user.click(toggle)
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(JSON.parse(editingChannel.setting ?? '{}').no_health_probes).toBe(
      true
    )
    expect(put.mock.calls[0][1]).not.toHaveProperty('status')
    expect(put.mock.calls[0][1]).not.toHaveProperty('key')
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: 'Edit Channel' })).toBeNull()
    )

    await user.click(screen.getByRole('button', { name: 'Open channel' }))
    await screen.findByDisplayValue('Existing channel')
    const canceled = screen.getByRole('switch', { name: 'No health probes' })
    expect(canceled).toBeChecked()
    await user.click(canceled)
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() =>
      expect(screen.queryByRole('dialog', { name: 'Edit Channel' })).toBeNull()
    )
    expect(put).toHaveBeenCalledTimes(1)
    await user.click(screen.getByRole('button', { name: 'Open channel' }))
    await screen.findByDisplayValue('Existing channel')
    const restored = screen.getByRole('switch', { name: 'No health probes' })
    expect(restored).toBeChecked()
    await user.click(restored)
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
    expect(JSON.parse(editingChannel.setting ?? '{}').no_health_probes).toBe(
      false
    )
    expect(editingChannel.status).toBe(1)
    expect(editingChannel.models).toBe('custom-model')
  }
)

test('a rejected no health probes save retains the draft and disables the toggle while pending', async () => {
  const reply = deferredResponse<{
    data: { success: boolean; message: string }
  }>()
  const put = vi.spyOn(api, 'put').mockReturnValue(reply.promise)
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const toggle = screen.getByRole('switch', { name: 'No health probes' })
  await user.click(toggle)
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(toggle).toHaveAttribute('aria-disabled', 'true')
  await act(async () => {
    reply.resolve({ data: { success: false, message: 'Update failed' } })
    await reply.promise
  })
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Update Channel' })).toBeEnabled()
  )
  expect(toggle).toBeChecked()
  expect(screen.getByRole('dialog', { name: 'Edit Channel' })).toBeVisible()
  expect(editingChannel.setting).toBeUndefined()
})

test('quick options show only applicable shortcuts when the provider changes', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: 'OpenAI Built-in #1' }))
  let quick = within(screen.getByRole('group', { name: 'Quick options' }))
  expect(quick.getAllByRole('switch')).toHaveLength(6)
  expect(
    quick.queryByRole('switch', { name: 'Force Format' })
  ).not.toBeInTheDocument()
  expect(
    quick.queryByRole('switch', { name: 'Thinking to Content' })
  ).not.toBeInTheDocument()
  await user.click(quick.getByRole('switch', { name: 'Pass Through Body' }))
  await user.click(
    await screen.findByRole('button', { name: 'Enable passthrough' })
  )
  expect(
    screen.getByRole('tab', { name: /Connection & Models/ })
  ).toHaveAccessibleName(/Incomplete/)

  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /^DeepSeek / }))
  quick = within(screen.getByRole('group', { name: 'Quick options' }))
  expect(quick.getAllByRole('switch')).toHaveLength(5)
  expect(
    quick.queryByRole('switch', { name: 'Responses WebSocket' })
  ).not.toBeInTheDocument()
  expect(quick.getByRole('switch', { name: 'Pass Through Body' })).toBeChecked()

  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /Video A/ }))
  quick = within(screen.getByRole('group', { name: 'Quick options' }))
  expect(quick.getAllByRole('switch')).toHaveLength(2)
  expect(
    quick.getByRole('switch', { name: 'Auto-disable channel' })
  ).toBeChecked()
})

test('editing opens the shared configuration and omits an unchanged key on update', async () => {
  const channel = channelSchema.parse({
    id: 42,
    name: 'Existing channel',
    type: 1,
    key: '',
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    models: 'custom-model',
    group: 'default',
  })
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/channel/42') {
      return { data: { success: true, data: channel } }
    }
    return originalGet?.(url, config)
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={channel} />)
  expect(await screen.findByDisplayValue('Existing channel')).toBeVisible()
  expect(screen.queryByLabelText('Type *')).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Change provider' })).toBeVisible()
  expect(
    within(
      screen.getByRole('tablist', { name: 'Channel configuration' })
    ).getAllByRole('tab')
  ).toHaveLength(4)
  expect(
    screen.getByRole('tab', { name: /Connection & Models/ })
  ).toHaveAccessibleName(/Ready/)
  fireEvent.change(screen.getByLabelText('Name *'), {
    target: { value: 'Renamed channel' },
  })
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/channel/',
      expect.objectContaining({ id: 42, name: 'Renamed channel' }),
      expect.anything()
    )
  )
  expect(put.mock.calls[0]?.[1]).not.toHaveProperty('key')
})

test('editing legacy channels retains the full provider list and saves the original type', async () => {
  editingChannel = { ...editingChannel, type: 55 }
  pluginOptions = [
    soraPlugin,
    {
      key: 'doubao',
      name: 'Doubao',
      icon: 'text',
      models: ['doubao-video'],
    },
  ]
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  expect(
    await screen.findByRole('option', { name: 'Sora Plugin sora' })
  ).toBeVisible()
  expect(
    screen.getByRole('option', { name: 'Doubao Built-in #54' })
  ).toBeVisible()
  const legacy = screen.getByRole('option', { name: 'Sora Built-in #55' })
  expect(legacy).toHaveAttribute('aria-current', 'true')
  await user.click(legacy)
  expect(screen.getByText('custom-model')).toBeVisible()
  expect(screen.getByDisplayValue('https://saved.example')).toBeVisible()
  fireEvent.change(screen.getByLabelText('Name *'), {
    target: { value: 'Renamed legacy channel' },
  })
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/channel/',
      expect.objectContaining({
        id: 42,
        type: 55,
        name: 'Renamed legacy channel',
      }),
      expect.anything()
    )
  )
  const payload = put.mock.calls[0]?.[1] as { setting: string }
  expect(JSON.parse(payload.setting)).not.toHaveProperty('task_plugin_key')
})

test('opening and reselecting an existing plugin preserves its saved configuration', async () => {
  editingChannel = {
    ...editingChannel,
    type: 61,
    setting: '{"task_plugin_key":"video-a"}',
    priority: 7,
  }
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  expect(await screen.findByDisplayValue('Existing channel')).toBeVisible()
  expect(screen.getByDisplayValue('https://saved.example')).toBeVisible()
  expect(screen.getByText('custom-model')).toBeVisible()
  expect(screen.queryByLabelText('Task plugin *')).not.toBeInTheDocument()
  const providerControl = screen.getByRole('button', {
    name: 'Change provider',
  })
  await user.click(await within(providerControl).findByText('Video A'))
  await user.click(await screen.findByRole('option', { name: /Video A/ }))
  expect(screen.getByText('custom-model')).toBeVisible()
  expect(screen.getByDisplayValue('https://saved.example')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(
    screen.getByRole('button', { name: 'Back to configuration' })
  )
  expect(screen.getByText('custom-model')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /^Video B Plugin/ }))
  expect(screen.getByDisplayValue('Existing channel')).toBeVisible()
  expect(screen.getByDisplayValue('https://saved.example')).toBeVisible()
  expect(screen.getByText('video-b-1')).toBeVisible()
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  expect(screen.getByLabelText('Priority')).toHaveValue(7)
})

test('an unavailable plugin keeps its identifier and binding when other fields are updated', async () => {
  editingChannel = {
    ...editingChannel,
    type: 61,
    setting: '{"task_plugin_key":"removed-plugin"}',
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(<ConfigurationHarness currentRow={editingChannel} />)
  expect(await screen.findByText('removed-plugin')).toBeVisible()
  fireEvent.change(screen.getByLabelText('Name *'), {
    target: { value: 'Updated name' },
  })
  await userEvent.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { setting: string }
  expect(JSON.parse(payload.setting).task_plugin_key).toBe('removed-plugin')
})

test('a failed detail request blocks updating until retry loads the saved channel', async () => {
  const originalGet = vi.mocked(api.get).getMockImplementation()
  let fail = true
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/channel/42' && fail) {
      fail = false
      throw new Error('Channel details unavailable')
    }
    return originalGet?.(url, config)
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await waitFor(() =>
    expect(screen.getByText('Failed to load channel')).toBeVisible()
  )
  expect(screen.getByRole('button', { name: 'Update Channel' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Change provider' })).toBeDisabled()
  expect(screen.queryByLabelText('Name *')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByDisplayValue('Existing channel')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Update Channel' })).toBeEnabled()
})

test.each(['success', 'business error', 'wrong identity'])(
  'reopening a cached channel waits for this opening detail: %s',
  async (outcome) => {
    pluginOptions = []
    editingChannel = {
      ...editingChannel,
      name: 'Cached channel',
      models: 'cached-model',
      model_mapping: '{"cached-model":"Cached-Upstream"}',
      channel_info: {
        ...editingChannel.channel_info,
        is_multi_key: true,
        multi_key_size: 2,
        key_entry_revision: 7,
      },
    }
    const freshChannel = {
      ...editingChannel,
      name: 'Fresh channel',
      base_url: 'https://fresh.example',
      models: 'fresh-model',
      model_mapping: '{"fresh-model":"Fresh-Upstream"}',
      channel_info: { ...editingChannel.channel_info, key_entry_revision: 11 },
    }
    client.setQueryDefaults(['channels', 'detail'], { staleTime: Infinity })
    client.setQueryData(['channels', 'detail', 42], {
      success: true,
      data: editingChannel,
    })
    const freshReply = deferredResponse<void>()
    let detailReads = 0
    const originalGet = vi.mocked(api.get).getMockImplementation()
    vi.mocked(api.get).mockImplementation(async (url, config) => {
      if (url !== '/api/channel/42') return originalGet?.(url, config)
      detailReads += 1
      if (detailReads === 1) {
        return { data: { success: true, data: editingChannel } }
      }
      if (detailReads === 2) {
        await freshReply.promise
        if (outcome === 'business error') {
          return { data: { success: false, message: 'Failed to load channel' } }
        }
        if (outcome === 'wrong identity') {
          return { data: { success: true, data: { ...freshChannel, id: 99 } } }
        }
      }
      return { data: { success: true, data: freshChannel } }
    })
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true },
    })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Cached channel')
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Channel' })
      ).not.toBeInTheDocument()
    )
    await user.click(screen.getByRole('button', { name: 'Open channel' }))
    await waitFor(() => expect(detailReads).toBe(2))
    expect(screen.queryByDisplayValue('Cached channel')).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Update Channel' })
    ).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Change provider' })
    ).toBeDisabled()
    const channelForm = document.querySelector('#channel-form')
    expect(channelForm).not.toBeNull()
    if (!channelForm) throw new Error('channel form missing')
    await act(async () => {
      fireEvent.submit(channelForm)
    })
    expect(put).not.toHaveBeenCalled()

    await act(async () => freshReply.resolve())
    if (outcome !== 'success') {
      expect(await screen.findByRole('button', { name: 'Retry' })).toBeVisible()
      expect(screen.queryByLabelText('Name *')).not.toBeInTheDocument()
      expect(
        screen.getByRole('button', { name: 'Update Channel' })
      ).toBeDisabled()
      await act(async () => {
        fireEvent.submit(channelForm)
      })
      expect(put).not.toHaveBeenCalled()
      await user.click(screen.getByRole('button', { name: 'Retry' }))
    }
    expect(await screen.findByDisplayValue('Fresh channel')).toBeVisible()
    expect(screen.getByLabelText(/^Base URL$/)).toHaveValue(
      'https://fresh.example'
    )
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(put.mock.calls[0]?.[1]).toMatchObject({
      id: 42,
      name: 'Fresh channel',
      base_url: 'https://fresh.example',
      models: 'fresh-model',
      model_mapping: '{"fresh-model":"Fresh-Upstream"}',
      expected_revision: 11,
    })
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('key')
  }
)

test('reopening cancels the old detail GET and cannot deduplicate onto its unfinished request', async () => {
  pluginOptions = []
  const oldReply = deferredResponse<void>()
  const freshReply = deferredResponse<void>()
  const originalAdapter = api.defaults.adapter
  const mockGet = vi.mocked(api.get).getMockImplementation()
  if (!mockGet) throw new Error('channel API fixture missing')
  vi.mocked(api.get).mockRestore()
  const realGet = api.get.bind(api)
  const get = vi.spyOn(api, 'get').mockImplementation((url, config) => {
    if (url === '/api/channel/42') return realGet(url, config)
    return mockGet(url, config)
  })
  let detailReads = 0
  const adapter: AxiosAdapter = async (config) => {
    detailReads += 1
    const firstOpening = detailReads === 1
    await (firstOpening ? oldReply.promise : freshReply.promise)
    return {
      data: {
        success: true,
        data: {
          ...editingChannel,
          name: firstOpening ? 'Obsolete detail' : 'Current detail',
        },
      },
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }
  }
  api.defaults.adapter = adapter
  try {
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await waitFor(() => expect(detailReads).toBe(1))
    const oldSignal = get.mock.calls.find(
      ([url]) => url === '/api/channel/42'
    )?.[1]?.signal
    expect(oldSignal).toBeInstanceOf(AbortSignal)
    expect(oldSignal?.aborted).toBe(false)
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit Channel' })
      ).not.toBeInTheDocument()
    )
    expect(oldSignal?.aborted).toBe(true)
    await user.click(screen.getByRole('button', { name: 'Open channel' }))
    // The first adapter is still pending: a shared GET would never get here.
    await waitFor(() => expect(detailReads).toBe(2))
    const freshSignal = get.mock.calls.filter(
      ([url]) => url === '/api/channel/42'
    )[1]?.[1]?.signal
    expect(freshSignal).toBeInstanceOf(AbortSignal)
    expect(freshSignal).not.toBe(oldSignal)
    expect(freshSignal?.aborted).toBe(false)
    await act(async () => oldReply.resolve())
    expect(
      screen.queryByDisplayValue('Obsolete detail')
    ).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Update Channel' })
    ).toBeDisabled()
    await act(async () => freshReply.resolve())
    expect(await screen.findByDisplayValue('Current detail')).toBeVisible()
    expect(
      screen.queryByDisplayValue('Obsolete detail')
    ).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Update Channel' })).toBeEnabled()
  } finally {
    oldReply.resolve()
    freshReply.resolve()
    api.defaults.adapter = originalAdapter
  }
})

test('background channel detail refresh blocks writes and preserves the draft through failure and Retry', async () => {
  pluginOptions = []
  const refreshReply = deferredResponse<void>()
  let detailReads = 0
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url !== '/api/channel/42') return originalGet?.(url, config)
    detailReads += 1
    if (detailReads === 2) {
      await refreshReply.promise
      throw new Error('Channel details unavailable')
    }
    return { data: { success: true, data: editingChannel } }
  })
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true },
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  fireEvent.change(screen.getByLabelText('Name *'), {
    target: { value: 'Unsaved channel draft' },
  })
  let refresh: Promise<void> | undefined
  act(() => {
    refresh = client.refetchQueries({ queryKey: ['channels', 'detail'] })
  })
  await waitFor(() => expect(detailReads).toBe(2))
  expect(screen.getByDisplayValue('Unsaved channel draft')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Update Channel' })).toBeDisabled()
  const channelForm = document.querySelector('#channel-form')
  expect(channelForm).not.toBeNull()
  if (!channelForm) throw new Error('channel form missing')
  await act(async () => {
    fireEvent.submit(channelForm)
  })
  expect(put).not.toHaveBeenCalled()
  await act(async () => {
    refreshReply.resolve()
    await refresh
  })
  expect(await screen.findByText('Failed to load channel')).toBeVisible()
  expect(screen.getByDisplayValue('Unsaved channel draft')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Update Channel' })).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Update Channel' })).toBeEnabled()
  )
  expect(screen.getByDisplayValue('Unsaved channel draft')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0]?.[1]).toMatchObject({
    id: 42,
    name: 'Unsaved channel draft',
  })
})

test('restoring routing defaults clears the configured indicator for both the block and category', async () => {
  editingChannel = { ...editingChannel, auto_ban: 0 }
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const tab = screen.getByRole('tab', { name: /Routing & Mapping/ })
  expect(tab).toHaveAccessibleName(/Configured/)
  const status = within(tab).getByRole('img', { name: 'Configured' })
  expect(status).toBeVisible()
  expect(tab).not.toHaveTextContent('Configured')
  await user.hover(status)
  expect(await screen.findByText('Configured')).toBeVisible()
  await user.unhover(status)
  await user.click(tab)
  const block = screen.getByRole('group', { name: 'Routing Strategy' })
  expect(within(block).getByRole('img', { name: 'Configured' })).toBeVisible()
  expect(block).toHaveClass('border-primary/35')
  await user.click(screen.getByRole('switch', { name: 'Auto Ban' }))
  expect(tab).not.toHaveAccessibleName(/Configured/)
  expect(
    within(block).queryByRole('img', { name: 'Configured' })
  ).not.toBeInTheDocument()
  expect(block).not.toHaveClass('border-primary/35')
  fireEvent.change(screen.getByLabelText('Priority'), {
    target: { value: '5' },
  })
  expect(tab).toHaveAccessibleName(/Configured/)
  expect(within(block).getByRole('img', { name: 'Configured' })).toBeVisible()
})

test('channel request processing plugins save in their order and a deleted instance stays removable', async () => {
  const instance = (id: string, name: string): RequestPluginInstance => ({
    id,
    name,
    plugin: 'request-filter',
    enabled: true,
    global: false,
    groups: [],
    models: [],
    config: {},
  })
  requestPluginInstances = [
    instance('rp_aaaa1111', 'Block secrets'),
    instance('rp_bbbb2222', 'VIP filter'),
  ]
  editingChannel = {
    ...editingChannel,
    setting: JSON.stringify({
      request_plugins: ['rp_gone0000', 'rp_aaaa1111'],
    }),
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))

  expect(
    screen.getByText(
      'Rules for all channels are set on the Request processing page'
    )
  ).toBeVisible()
  expect(screen.queryByRole('link', { name: /Request processing/ })).toBeNull()
  const field = screen.getByRole('group', {
    name: 'Request processing plugins',
  })
  expect(await within(field).findByText('Deleted')).toBeVisible()
  const items = within(field).getAllByRole('listitem')
  expect(items[0]).toHaveTextContent('rp_gone0000')
  expect(items[0]).toHaveTextContent('Deleted')
  expect(items[1]).toHaveTextContent('Block secrets')
  expect(
    within(screen.getByRole('group', { name: 'Override Rules' })).getByRole(
      'img',
      { name: 'Configured' }
    )
  ).toBeVisible()

  await user.click(
    within(field).getByRole('button', { name: 'Remove rp_gone0000' })
  )
  await user.click(
    within(field).getByRole('combobox', { name: 'Add an instance' })
  )
  await user.click(await screen.findByRole('option', { name: /VIP filter/ }))
  await user.click(
    within(field).getByRole('button', { name: 'Move VIP filter up' })
  )
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))

  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { setting: string }
  expect(JSON.parse(payload.setting).request_plugins).toEqual([
    'rp_bbbb2222',
    'rp_aaaa1111',
  ])
})

test('request processing configuration does not mark the network category as configured', async () => {
  editingChannel = {
    ...editingChannel,
    setting: '{"thinking_to_content":true}',
    param_override: '{}',
    header_override: '{}',
  }
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(
    screen.getByRole('tab', { name: /Other Settings/ })
  ).not.toHaveAccessibleName(/Configured/)
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  expect(
    within(screen.getByRole('group', { name: 'Override Rules' })).queryByRole(
      'img',
      { name: 'Configured' }
    )
  ).not.toBeInTheDocument()
  const processing = screen.getByRole('group', { name: 'Request processing' })
  expect(
    within(processing).getByRole('img', { name: 'Configured' })
  ).toBeVisible()
  await user.click(screen.getByRole('switch', { name: 'Thinking to Content' }))
  expect(
    within(processing).queryByRole('img', { name: 'Configured' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('tab', { name: /Request & Response/ })
  ).not.toHaveAccessibleName(/Configured/)
})

test.each([1, 57, 58, 59, 60])(
  'provider %s marks a saved Responses WebSocket setting in Request & Response and clears the mark when disabled',
  async (type) => {
    editingChannel = {
      ...editingChannel,
      type,
      setting: '{"responses_websocket_enabled":true}',
    }
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    const requestTab = screen.getByRole('tab', { name: /Request & Response/ })
    expect(requestTab).toHaveAccessibleName(/Configured/)
    expect(
      screen.getByRole('tab', { name: /Other Settings/ })
    ).not.toHaveAccessibleName(/Configured/)
    await user.click(requestTab)
    const toggle = screen.getByRole('switch', {
      name: 'Enable Responses WebSocket',
    })
    expect(toggle).toBeChecked()
    await user.click(toggle)
    expect(toggle).not.toBeChecked()
    expect(requestTab).not.toHaveAccessibleName(/Configured/)
  }
)

test.each([
  [58, true],
  [1, false],
])(
  'provider %s explains the native-route limit under the Responses WebSocket toggle: %s',
  async (type, shown) => {
    editingChannel = { ...editingChannel, type }
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
    expect(
      screen.getByRole('switch', { name: 'Enable Responses WebSocket' })
    ).toBeVisible()
    const note = screen.queryByText(
      /applies only to \/v1\/responses routes without protocol conversion/
    )
    if (shown) {
      expect(note).toBeVisible()
    } else {
      expect(note).not.toBeInTheDocument()
    }
  }
)

test('configuration from fields unsupported by the selected provider stays unmarked', async () => {
  editingChannel = {
    ...editingChannel,
    type: 61,
    setting:
      '{"task_plugin_key":"video-a","force_format":true,"responses_websocket_enabled":true}',
    settings:
      '{"allow_speed":true,"allow_service_tier":true,"upstream_model_update_check_enabled":true,"ollama_openai_chat":true}',
  }
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(
    screen.getByRole('tab', { name: /Request & Response/ })
  ).not.toHaveAccessibleName(/Configured/)
  expect(
    screen.getByRole('tab', { name: /Other Settings/ })
  ).not.toHaveAccessibleName(/Configured/)
  expect(
    screen.queryByRole('switch', {
      name: 'Use OpenAI-compatible Ollama chat API',
    })
  ).not.toBeInTheDocument()
})

test('an Ollama channel marks a saved OpenAI-compatible chat setting in Request & Response and saves the toggled value', async () => {
  editingChannel = {
    ...editingChannel,
    type: CHANNEL_TYPE_OLLAMA,
    settings: '{"ollama_openai_chat":true}',
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const requestTab = screen.getByRole('tab', { name: /Request & Response/ })
  expect(requestTab).toHaveAccessibleName(/Configured/)
  await user.click(requestTab)
  const toggle = screen.getByRole('switch', {
    name: 'Use OpenAI-compatible Ollama chat API',
  })
  expect(toggle).toBeChecked()
  await user.click(toggle)
  expect(toggle).not.toBeChecked()
  expect(requestTab).not.toHaveAccessibleName(/Configured/)
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { settings: string }
  expect(JSON.parse(payload.settings)).toMatchObject({
    ollama_openai_chat: false,
  })
})

test('a saved upstream TLS verification skip marks Other Settings and turning it off saves the setting without it', async () => {
  editingChannel = {
    ...editingChannel,
    setting: '{"tls_insecure_skip_verify":true}',
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const otherTab = screen.getByRole('tab', { name: /Other Settings/ })
  expect(otherTab).toHaveAccessibleName(/Configured/)
  await user.click(otherTab)
  const toggle = screen.getByRole('switch', {
    name: 'Skip Upstream TLS Verification',
  })
  expect(toggle).toBeChecked()
  await user.click(toggle)
  expect(toggle).not.toBeChecked()
  expect(otherTab).not.toHaveAccessibleName(/Configured/)
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { setting: string }
  expect(JSON.parse(payload.setting)).not.toHaveProperty(
    'tls_insecure_skip_verify'
  )
})

test('turning on the upstream TLS verification skip saves it in the channel setting', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  const toggle = screen.getByRole('switch', {
    name: 'Skip Upstream TLS Verification',
  })
  expect(toggle).not.toBeChecked()
  await user.click(toggle)
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { setting: string }
  expect(JSON.parse(payload.setting)).toMatchObject({
    tls_insecure_skip_verify: true,
  })
})

test('an invalid edit switches categories and replaces configured styling with the field error', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  fireEvent.change(screen.getByLabelText('Proxy Address'), {
    target: { value: 'invalid-proxy' },
  })
  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() =>
    expect(screen.getByLabelText('Proxy Address')).toHaveFocus()
  )
  expect(
    screen.getByRole('tab', { name: /Other Settings/ })
  ).toHaveAccessibleName(/Error/)
  const block = screen.getByRole('group', { name: 'Channel Extra Settings' })
  expect(within(block).getByRole('img', { name: 'Error' })).toBeVisible()
  expect(
    within(block).queryByRole('img', { name: 'Configured' })
  ).not.toBeInTheDocument()
  expect(block).toHaveClass('border-destructive/50')
  fireEvent.change(screen.getByLabelText('Proxy Address'), {
    target: { value: '' },
  })
  await waitFor(() =>
    expect(
      within(block).queryByRole('img', { name: 'Error' })
    ).not.toBeInTheDocument()
  )
  expect(
    within(block).queryByRole('img', { name: 'Configured' })
  ).not.toBeInTheDocument()
})

test('ordinary edits discover models with saved settings and keep removed draft models available for reselection', async () => {
  const user = userEvent.setup()
  const post = vi.spyOn(api, 'post')
  const put = vi.spyOn(api, 'put')
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  fireEvent.change(screen.getByDisplayValue('https://saved.example'), {
    target: { value: 'https://draft.example' },
  })
  // No key is typed, so discovery keeps using the saved channel.
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await user.click(
    await screen.findByRole('checkbox', { name: 'upstream-model' })
  )
  expect(api.get).toHaveBeenCalledWith(
    '/api/channel/fetch_models/42',
    expect.anything()
  )
  expect(screen.getByRole('button', { name: 'custom-model' })).toBeVisible()
  expect(screen.getByRole('button', { name: 'upstream-model' })).toBeVisible()
  expect(screen.getByRole('tab', { name: 'New Models (1)' })).toBeVisible()
  expect(screen.getByRole('tab', { name: 'Removed Models (1)' })).toBeVisible()
  await user.type(
    screen.getByRole('combobox', { name: 'Select models or add custom ones' }),
    'manual-draft,'
  )
  await user.keyboard('{Escape}')
  const removedTab = screen.getByRole('tab', { name: 'Removed Models (2)' })
  await user.click(removedTab)
  for (const model of ['custom-model', 'manual-draft']) {
    await user.click(screen.getByRole('checkbox', { name: model }))
    expect(
      screen.queryByRole('button', { name: model })
    ).not.toBeInTheDocument()
    expect(screen.getByRole('checkbox', { name: model })).not.toBeChecked()
    expect(removedTab).toHaveAttribute('aria-selected', 'true')
  }
  await user.click(screen.getByRole('checkbox', { name: 'manual-draft' }))
  expect(screen.getByRole('button', { name: 'manual-draft' })).toBeVisible()
  expect(screen.getByRole('checkbox', { name: 'manual-draft' })).toBeChecked()
  expect(screen.getAllByRole('dialog')).toHaveLength(1)
  expect(post).not.toHaveBeenCalled()
  expect(put).not.toHaveBeenCalled()
})

test('channel model JSON edits round-trip through the picker and save the identical comma-separated payload', async () => {
  const user = userEvent.setup()
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const payloads: unknown[] = []

  for (const mode of ['picker', 'json']) {
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    const models = within(screen.getByRole('group', { name: 'Models' }))
    if (mode === 'picker') {
      const input = models.getByRole('combobox', {
        name: 'Select models or add custom ones',
      })
      await user.type(input, 'manual-model,')
      if (input.getAttribute('aria-expanded') === 'true') {
        await user.keyboard('{Escape}')
      }
    } else {
      const jsonTab = models.getByRole('tab', { name: 'JSON' })
      jsonTab.focus()
      await user.keyboard('{Enter}')
      expect(jsonTab).toHaveAttribute('aria-selected', 'true')
      const json = models.getByRole('textbox', { name: 'Models' })
      expect(json).toHaveValue('[\n  "custom-model"\n]')
      fireEvent.input(json, {
        target: { value: '["custom-model", "manual-model"]' },
      })
      await user.click(models.getByRole('tab', { name: 'Picker' }))
      expect(models.getByRole('button', { name: 'manual-model' })).toBeVisible()
      await user.click(jsonTab)
      expect(models.getByRole('textbox', { name: 'Models' })).toHaveValue(
        '[\n  "custom-model",\n  "manual-model"\n]'
      )
    }
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(payloads.length + 1))
    payloads.push(put.mock.calls.at(-1)?.[1])
    cleanup()
    client.clear()
  }

  expect(payloads[1]).toEqual(payloads[0])
  expect(JSON.stringify(payloads[1])).toBe(JSON.stringify(payloads[0]))
  expect(payloads[1]).toMatchObject({
    id: 42,
    models: 'custom-model,manual-model',
  })
  expect(editingChannel.models).toBe('custom-model')
})

test('switching channel model modes without editing leaves the complete update payload unchanged', async () => {
  editingChannel.models = 'model-b,custom-model'
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true },
  })
  const user = userEvent.setup()
  const payloads: unknown[] = []
  for (const switchModes of [false, true]) {
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    const models = within(screen.getByRole('group', { name: 'Models' }))
    expect(models.getByRole('tab', { name: 'Picker' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    if (switchModes) {
      await user.click(models.getByRole('tab', { name: 'JSON' }))
      expect(models.getByRole('textbox', { name: 'Models' })).toHaveValue(
        '[\n  "model-b",\n  "custom-model"\n]'
      )
      await user.click(models.getByRole('tab', { name: 'Picker' }))
      for (const name of ['model-b', 'custom-model']) {
        expect(models.getByRole('button', { name })).toBeVisible()
      }
      await user.click(models.getByRole('tab', { name: 'JSON' }))
    }
    expect(put).toHaveBeenCalledTimes(payloads.length)
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(payloads.length + 1))
    payloads.push(put.mock.calls.at(-1)?.[1])
    cleanup()
    client.clear()
  }
  expect(JSON.stringify(payloads[1])).toBe(JSON.stringify(payloads[0]))
  expect(payloads[1]).toMatchObject({
    id: 42,
    models: 'model-b,custom-model',
  })
  expect(editingChannel.models).toBe('model-b,custom-model')
})

test('invalid channel model JSON stays visible and blocks both Save and form submission until repaired', async () => {
  const user = userEvent.setup()
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const models = within(screen.getByRole('group', { name: 'Models' }))
  await user.click(models.getByRole('tab', { name: 'JSON' }))
  let json = models.getByRole('textbox', { name: 'Models' })
  const save = screen.getByRole('button', { name: 'Update Channel' })

  for (const value of [
    '[',
    '["custom-model",]',
    '{"model":"custom-model"}',
    '[1]',
    '["custom-model", null]',
    '[""]',
    '["   "]',
    '["custom-model", "custom-model"]',
    '["custom-model", " custom-model "]',
    '["model,a"]',
  ]) {
    fireEvent.input(json, { target: { value } })
    expect(json).toHaveValue(value)
    expect(json).toHaveAttribute('aria-invalid', 'true')
    expect(models.getByRole('alert')).toBeVisible()
    expect(json.getAttribute('aria-describedby')?.split(' ')).toContain(
      models.getByRole('alert').id
    )
    expect(save).toBeDisabled()
    const form = json.closest('form')
    if (!form) throw new Error('Channel form missing')
    await act(async () => {
      fireEvent.submit(form)
    })
    expect(put).not.toHaveBeenCalled()
    const picker = models.getByRole('tab', { name: 'Picker' })
    expect(picker).toBeEnabled()
    await user.click(picker)
    expect(picker).toHaveAttribute('aria-selected', 'true')
    expect(models.getByRole('button', { name: 'custom-model' })).toBeVisible()
    expect(save).toBeDisabled()
    await act(async () => {
      fireEvent.submit(form)
    })
    expect(put).not.toHaveBeenCalled()
    await user.click(models.getByRole('tab', { name: 'JSON' }))
    json = models.getByRole('textbox', { name: 'Models' })
    expect(json).toHaveValue(value)
    expect(json).toHaveAttribute('aria-invalid', 'true')
    expect(models.getByRole('alert')).toBeVisible()
  }

  fireEvent.input(json, { target: { value: '["custom-model"]' } })
  expect(models.queryByRole('alert')).not.toBeInTheDocument()
  expect(json).not.toHaveAttribute('aria-invalid', 'true')
  expect(save).toBeEnabled()
  await user.click(save)
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0][1]).toMatchObject({ models: 'custom-model' })
})

test.each(['[', '["unsaved-channel-model"]'])(
  'canceling model JSON draft %s starts the next drawer opening in the saved picker state',
  async (draft) => {
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    const models = within(screen.getByRole('group', { name: 'Models' }))
    await user.click(models.getByRole('tab', { name: 'JSON' }))
    fireEvent.input(models.getByRole('textbox', { name: 'Models' }), {
      target: { value: draft },
    })
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    await user.click(screen.getByRole('button', { name: 'Open channel' }))
    await screen.findByDisplayValue('Existing channel')
    const reopened = within(screen.getByRole('group', { name: 'Models' }))
    expect(reopened.getByRole('tab', { name: 'Picker' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    expect(reopened.queryByRole('alert')).not.toBeInTheDocument()
    expect(reopened.getByRole('button', { name: 'custom-model' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Update Channel' })).toBeEnabled()
  }
)

test('a failed model update keeps the JSON draft and saved payload unchanged', async () => {
  const user = userEvent.setup()
  const response = deferredResponse<{
    data: { success: boolean; message: string }
  }>()
  const put = vi.spyOn(api, 'put').mockReturnValue(response.promise)
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const models = within(screen.getByRole('group', { name: 'Models' }))
  await user.click(models.getByRole('tab', { name: 'JSON' }))
  const json = models.getByRole('textbox', { name: 'Models' })
  await user.clear(json)
  fireEvent.input(json, { target: { value: '["failed-save-model"]' } })
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(json).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Update Channel' })).toBeDisabled()
  for (const name of ['Picker', 'JSON']) {
    expect(models.getByRole('tab', { name })).toBeDisabled()
  }
  await act(async () => {
    response.resolve({ data: { success: false, message: 'Update failed' } })
    await response.promise
  })
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Update Channel' })).toBeEnabled()
  )
  expect(json).toHaveValue('["failed-save-model"]')
  expect(editingChannel.models).toBe('custom-model')
  await user.click(screen.getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  await user.click(screen.getByRole('button', { name: 'Open channel' }))
  await screen.findByDisplayValue('Existing channel')
  const reopened = within(screen.getByRole('group', { name: 'Models' }))
  expect(reopened.getByRole('button', { name: 'custom-model' })).toBeVisible()
  expect(
    reopened.queryByRole('button', { name: 'failed-save-model' })
  ).not.toBeInTheDocument()
})

test('a background detail refresh retains invalid model JSON and its save guard across mode switches', async () => {
  const user = userEvent.setup()
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true },
  })
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const models = within(screen.getByRole('group', { name: 'Models' }))
  await user.click(models.getByRole('tab', { name: 'JSON' }))
  fireEvent.input(models.getByRole('textbox', { name: 'Models' }), {
    target: { value: '["unfinished-model",' },
  })
  await act(async () => {
    await client.refetchQueries({ queryKey: ['channels', 'detail'] })
  })
  expect(models.getByRole('textbox', { name: 'Models' })).toHaveValue(
    '["unfinished-model",'
  )
  await user.click(models.getByRole('tab', { name: 'Picker' }))
  expect(models.getByRole('button', { name: 'custom-model' })).toBeVisible()
  expect(screen.getByRole('button', { name: 'Update Channel' })).toBeDisabled()
  await user.click(models.getByRole('tab', { name: 'JSON' }))
  expect(models.getByRole('textbox', { name: 'Models' })).toHaveValue(
    '["unfinished-model",'
  )
  expect(models.getByRole('textbox', { name: 'Models' })).toHaveAttribute(
    'aria-invalid',
    'true'
  )
  expect(put).not.toHaveBeenCalled()
})

test('model configuration replaces the selected-count badge at the right of the model field header', async () => {
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')

  const models = screen.getByRole('group', { name: 'Models' })
  const input = within(models).getByRole('combobox', {
    name: 'Select models or add custom ones',
  })
  const configure = within(models).getByRole('button', {
    name: 'Configure Models',
  })
  expect(configure.parentElement).toHaveClass(
    'flex',
    'items-start',
    'justify-between'
  )
  expect(configure).toHaveClass('shrink-0')
  expect(
    configure.compareDocumentPosition(input) & Node.DOCUMENT_POSITION_FOLLOWING
  ).toBeTruthy()
  expect(screen.queryByText('Selected 1')).not.toBeInTheDocument()
  expect(
    screen.getAllByRole('button', { name: 'Configure Models' })
  ).toHaveLength(1)
})

test('model configuration uses only the current form models and persists changes only when the channel is saved', async () => {
  editingChannel.models = 'gpt-one,manual-model,alias'
  const post = vi.spyOn(api, 'post')
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await screen.findByRole('checkbox', { name: 'upstream-model' })
  await user.type(
    screen.getByRole('combobox', { name: 'Select models or add custom ones' }),
    'gpt-two,'
  )
  await user.keyboard('{Escape}')
  const models = screen.getByRole('group', { name: 'Models' })
  const manualModelChip = within(models).getByRole('button', {
    name: 'manual-model',
  })
  vi.mocked(api.get).mockClear()

  const trigger = screen.getByRole('button', { name: 'Configure Models' })
  await user.click(trigger)
  const dialog = within(
    screen.getByRole('dialog', { name: 'Configure Models' })
  )
  for (const model of ['gpt-one', 'manual-model', 'alias', 'gpt-two']) {
    expect(dialog.getByRole('checkbox', { name: model })).toBeChecked()
  }
  expect(
    dialog.queryByRole('checkbox', { name: 'upstream-model' })
  ).not.toBeInTheDocument()
  expect(
    dialog.queryByRole('checkbox', { name: 'custom-model' })
  ).not.toBeInTheDocument()
  expect(dialog.queryByRole('tab')).not.toBeInTheDocument()
  expect(dialog.getByText('Current models: 4')).toBeVisible()
  await user.click(dialog.getByRole('checkbox', { name: 'manual-model' }))
  expect(manualModelChip).toBeInTheDocument()
  expect(put).not.toHaveBeenCalled()

  await user.click(dialog.getByRole('button', { name: 'Apply' }))

  expect(
    within(models).queryByRole('button', { name: 'manual-model' })
  ).not.toBeInTheDocument()
  await waitFor(() => expect(trigger).toHaveFocus())
  expect(api.get).not.toHaveBeenCalled()
  expect(post).not.toHaveBeenCalled()
  expect(put).not.toHaveBeenCalled()
  await user.click(trigger)
  const reopened = within(
    screen.getByRole('dialog', { name: 'Configure Models' })
  )
  expect(
    reopened.queryByRole('checkbox', { name: 'manual-model' })
  ).not.toBeInTheDocument()
  expect(reopened.getByRole('checkbox', { name: 'gpt-two' })).toBeChecked()
  await user.click(reopened.getByRole('button', { name: 'Cancel' }))
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).toMatchObject({
    id: 42,
    models: 'gpt-one,alias,gpt-two',
  })
})

test.each(['Cancel', 'Close', 'Escape'])(
  'model configuration discards changes on %s and restores focus to its trigger',
  async (action) => {
    editingChannel.models = 'gpt-one,gpt-two'
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    const trigger = screen.getByRole('button', { name: 'Configure Models' })
    trigger.focus()
    await user.keyboard('{Enter}')
    const dialog = within(
      screen.getByRole('dialog', { name: 'Configure Models' })
    )
    const model = dialog.getByRole('checkbox', { name: 'gpt-one' })
    model.focus()
    await user.keyboard(' ')
    expect(model).not.toBeChecked()

    if (action === 'Escape') {
      await user.keyboard('{Escape}')
    } else {
      await user.click(dialog.getByRole('button', { name: action }))
    }

    await waitFor(() => expect(trigger).toHaveFocus())
    expect(screen.getByRole('button', { name: 'gpt-one' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'gpt-two' })).toBeVisible()
    await user.click(trigger)
    expect(
      within(
        screen.getByRole('dialog', { name: 'Configure Models' })
      ).getByRole('checkbox', { name: 'gpt-one' })
    ).toBeChecked()
  }
)

test('model configuration keeps unchecked candidates searchable and supports category selection and applying an empty list', async () => {
  editingChannel.models = 'gpt-one,gpt-two,manual-model'
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const trigger = screen.getByRole('button', { name: 'Configure Models' })
  await user.click(trigger)
  const dialog = within(
    screen.getByRole('dialog', { name: 'Configure Models' })
  )
  const category = dialog.getByRole('checkbox', {
    name: 'Select all models in OpenAI',
  })
  await user.click(category)
  expect(dialog.getByRole('checkbox', { name: 'gpt-one' })).not.toBeChecked()
  expect(dialog.getByRole('checkbox', { name: 'gpt-two' })).not.toBeChecked()
  await user.click(dialog.getByRole('checkbox', { name: 'gpt-one' }))
  expect(category).toHaveAttribute('aria-checked', 'mixed')
  const search = dialog.getByRole('textbox', { name: 'Search models...' })
  await user.type(search, 'gpt-')
  await user.click(
    dialog.getByRole('button', { name: 'Select all matching models' })
  )
  expect(dialog.getByRole('checkbox', { name: 'gpt-two' })).toBeChecked()
  expect(
    dialog.queryByRole('checkbox', { name: 'manual-model' })
  ).not.toBeInTheDocument()
  await user.clear(search)
  await user.type(search, 'missing')
  expect(dialog.getByText('No matching items')).toBeVisible()
  expect(
    dialog.getByRole('button', { name: 'Select all matching models' })
  ).toBeDisabled()
  await user.clear(search)
  expect(dialog.getByRole('checkbox', { name: 'manual-model' })).toBeChecked()
  await user.click(
    dialog.getByRole('checkbox', { name: 'Select all models in OpenAI' })
  )
  await user.click(
    dialog.getByRole('checkbox', { name: 'Select all models in Other' })
  )
  await user.click(dialog.getByRole('button', { name: 'Apply' }))

  expect(
    screen.queryByRole('button', { name: 'manual-model' })
  ).not.toBeInTheDocument()
  expect(trigger).toBeDisabled()
})

test('model configuration is available for a plugin channel without upstream discovery and is disabled when its model list is empty', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(await screen.findByRole('option', { name: /Video A/ }))
  const trigger = screen.getByRole('button', { name: 'Configure Models' })
  expect(trigger).toBeEnabled()
  expect(
    screen.queryByRole('button', { name: 'Fetch from Upstream' })
  ).not.toBeInTheDocument()
  await user.click(trigger)
  const dialog = within(
    screen.getByRole('dialog', { name: 'Configure Models' })
  )
  expect(dialog.getByRole('checkbox', { name: 'video-a-1' })).toBeChecked()
  await user.click(dialog.getByRole('button', { name: 'Cancel' }))
  await user.click(screen.getByRole('button', { name: 'Clear All' }))

  expect(trigger).toBeDisabled()
})

test('advanced custom edits preview draft connection settings with the saved key', async () => {
  editingChannel = {
    ...editingChannel,
    type: 58,
    settings: JSON.stringify({
      advanced_custom: {
        advanced_routes: [
          {
            incoming_path: '/v1/models',
            upstream_path: '/v1/models',
            converter: 'none',
          },
        ],
      },
    }),
  }
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: ['preview-model'] } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  fireEvent.change(screen.getByDisplayValue('https://saved.example'), {
    target: { value: 'https://draft.example' },
  })
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'unsaved-key' },
  })
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  expect(
    await screen.findByRole('checkbox', { name: 'preview-model' })
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/fetch_models',
    expect.objectContaining({
      type: 58,
      channel_id: 42,
      base_url: 'https://draft.example',
      key: undefined,
    }),
    expect.anything()
  )
  expect(api.get).not.toHaveBeenCalledWith(
    '/api/channel/fetch_models/42',
    expect.anything()
  )
})

test('editing with a newly typed key discovers models with that key instead of the saved one', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: ['typed-key-model'] } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'new-secret-key' },
  })
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  expect(
    await screen.findByRole('checkbox', { name: 'typed-key-model' })
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/fetch_models',
    expect.objectContaining({
      type: 1,
      channel_id: 42,
      key: 'new-secret-key',
    }),
    expect.anything()
  )
  expect(api.get).not.toHaveBeenCalledWith(
    '/api/channel/fetch_models/42',
    expect.anything()
  )
  expect(
    screen.queryByText(
      'Model discovery uses the saved channel connection settings.'
    )
  ).not.toBeInTheDocument()
})

test('editing with an empty key keeps discovering models from the saved channel', async () => {
  const post = vi.spyOn(api, 'post')
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(
    screen.getByText(
      'Model discovery uses the saved channel connection settings.'
    )
  ).toBeVisible()
  expect(screen.getByLabelText('API Key *')).toHaveValue('')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  expect(
    await screen.findByRole('checkbox', { name: 'upstream-model' })
  ).toBeVisible()
  expect(api.get).toHaveBeenCalledWith(
    '/api/channel/fetch_models/42',
    expect.anything()
  )
  expect(post).not.toHaveBeenCalledWith(
    '/api/channel/fetch_models',
    expect.anything(),
    expect.anything()
  )
})

test('an operator without sensitive write permission can discover saved models and update routing', async () => {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: {
        id: 10,
        username: 'operator',
        role: ROLE.ADMIN,
        permissions: {
          admin_permissions: {
            channel: { read: true, write: true, operate: true },
          },
        },
      },
    },
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(screen.getByRole('button', { name: 'Change provider' })).toBeDisabled()
  expect(screen.getByLabelText('API Key *')).toBeDisabled()
  const quick = within(screen.getByRole('group', { name: 'Quick options' }))
  for (const name of [
    'Pass Through Body',
    'Detect model updates',
    'Responses WebSocket',
    'No health probes',
  ]) {
    const toggle = quick.getByRole('switch', { name })
    expect(toggle).toHaveAttribute('aria-disabled', 'true')
    await user.click(toggle)
    expect(toggle).not.toBeChecked()
  }
  expect(
    quick.getByRole('switch', { name: 'Auto-disable channel' })
  ).not.toHaveAttribute('aria-disabled', 'true')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  expect(
    await screen.findByRole('checkbox', { name: 'upstream-model' })
  ).toBeVisible()
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  const thinking = screen.getByRole('switch', { name: 'Thinking to Content' })
  expect(thinking).toHaveAttribute('aria-disabled', 'true')
  await user.click(thinking)
  expect(thinking).not.toBeChecked()
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  expect(screen.getByLabelText('Proxy Address')).toBeDisabled()
  expect(
    screen.getByRole('spinbutton', { name: 'Channel concurrency limit' })
  ).toBeDisabled()
  expect(
    screen.getByRole('combobox', { name: 'Upstream first-byte timeout' })
  ).toBeDisabled()
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  fireEvent.change(screen.getByLabelText('Priority'), {
    target: { value: '8' },
  })
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).toMatchObject({ id: 42, priority: 8 })
  expect(put.mock.calls[0]?.[1]).not.toHaveProperty('setting')
  expect(put.mock.calls[0]?.[1]).not.toHaveProperty('key')
})

test.each([
  ['random', 'Random', 'polling', 'Polling'],
  ['polling', 'Polling', 'random', 'Random'],
] as const)(
  'multi-key editing switches from %s without replacing keys',
  async (initialMode, initialLabel, nextMode, nextLabel) => {
    editingChannel.channel_info = {
      ...editingChannel.channel_info,
      is_multi_key: true,
      multi_key_size: 2,
      multi_key_mode: initialMode,
    }
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    const strategy = screen.getByRole('combobox', {
      name: 'Multi-Key Strategy',
    })
    expect(strategy).toHaveTextContent(initialLabel)
    await user.click(strategy)
    await user.click(screen.getByRole('option', { name: nextLabel }))
    expect(strategy).toHaveTextContent(nextLabel)
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalled())
    expect(put.mock.calls[0]?.[1]).toMatchObject({
      id: 42,
      multi_key_mode: nextMode,
    })
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('key')
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('key_mode')
  }
)

test('single-key editing omits the multi-key strategy control and update field', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(
    screen.queryByRole('combobox', { name: 'Multi-Key Strategy' })
  ).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).not.toHaveProperty('multi_key_mode')
})

test.each(['append', 'replace'])(
  'multi-key editing submits the selected %s mode with new keys',
  async (mode) => {
    editingChannel = {
      ...editingChannel,
      channel_info: {
        ...editingChannel.channel_info,
        is_multi_key: true,
        multi_key_size: 2,
      },
    }
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    if (mode === 'replace') {
      await user.click(
        screen.getByRole('combobox', { name: 'Key Update Mode' })
      )
      await user.click(
        screen.getByRole('option', { name: 'Replace all existing keys' })
      )
    }
    fireEvent.change(screen.getByLabelText('API Key *'), {
      target: { value: 'next-key' },
    })
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalled())
    expect(put.mock.calls[0]?.[1]).toMatchObject({
      key: 'next-key',
      key_mode: mode,
    })
  }
)

test('a failed update retains the draft through a background detail refetch', async () => {
  vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: false, message: 'Update failed' },
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  fireEvent.change(screen.getByLabelText('Name *'), {
    target: { value: 'Unsaved name' },
  })
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Update Channel' })).toBeEnabled()
  )
  await act(async () => {
    await client.refetchQueries({ queryKey: ['channels'] })
  })
  expect(screen.getByDisplayValue('Unsaved name')).toBeVisible()
})

test('switching edited channels discards a pending model list from the previous channel', async () => {
  const reply = deferredResponse<{
    data: { success: boolean; data: string[] }
  }>()
  const otherChannel = { ...editingChannel, id: 43, name: 'Second channel' }
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/channel/fetch_models/42') return reply.promise
    if (url === '/api/channel/43') {
      return { data: { success: true, data: otherChannel } }
    }
    if (url === '/api/channel/fetch_models/43') {
      return { data: { success: true, data: ['second-model'] } }
    }
    return originalGet?.(url, config)
  })
  const user = userEvent.setup()
  const view = render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  view.rerender(<ConfigurationHarness currentRow={otherChannel} />)
  await screen.findByDisplayValue('Second channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  expect(
    await screen.findByRole('checkbox', { name: 'second-model' })
  ).toBeVisible()
  await act(async () => {
    reply.resolve({ data: { success: true, data: ['first-model'] } })
  })
  expect(
    screen.queryByRole('checkbox', { name: 'first-model' })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('checkbox', { name: 'second-model' })).toBeVisible()
})

test('an unknown saved type remains editable without selecting a new provider', async () => {
  editingChannel = { ...editingChannel, type: 999 }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(<ConfigurationHarness currentRow={editingChannel} />)
  expect(await screen.findByDisplayValue('Existing channel')).toBeVisible()
  expect(screen.getByText('#999')).toBeVisible()
  await userEvent.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).toMatchObject({ id: 42, type: 999 })
})

test('a background refresh updates untouched values without moving the selected category', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  editingChannel = { ...editingChannel, priority: 5 }
  await act(async () => {
    await client.refetchQueries({ queryKey: ['channels'] })
  })
  expect(
    screen.getByRole('tab', { name: /Routing & Mapping/ })
  ).toHaveAttribute('aria-selected', 'true')
  await waitFor(() => expect(screen.getByLabelText('Priority')).toHaveValue(5))
})

test('closing an edited channel retains its left exit direction after the parent clears the row', async () => {
  const animation = deferredResponse<void>()
  const originalGetAnimations = Object.getOwnPropertyDescriptor(
    HTMLElement.prototype,
    'getAnimations'
  )
  Object.defineProperty(HTMLElement.prototype, 'getAnimations', {
    configurable: true,
    value(this: HTMLElement) {
      return this.hasAttribute('data-ending-style')
        ? [{ finished: animation.promise }]
        : []
    },
  })
  try {
    const user = userEvent.setup()
    const view = render(
      <ConfigurationHarness currentRow={editingChannel} clearRowOnClose />
    )
    await screen.findByDisplayValue('Existing channel')
    const drawer = screen.getByRole('dialog')
    expect(drawer).toHaveAttribute('data-side', 'left')
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(drawer).toHaveAttribute('data-ending-style'))
    expect(drawer).toBeInTheDocument()
    expect(drawer).toHaveAttribute('data-side', 'left')
    expect(drawer).toHaveClass('left-0')
    expect(drawer).not.toHaveClass('right-0')
    await act(async () => {
      animation.resolve()
    })
    await waitFor(() => expect(drawer).not.toBeInTheDocument())

    view.rerender(<ConfigurationHarness clearRowOnClose />)
    await user.click(screen.getByRole('button', { name: 'Open channel' }))
    expect(screen.getByRole('dialog')).toHaveAttribute('data-side', 'right')
  } finally {
    animation.resolve()
    if (originalGetAnimations) {
      Object.defineProperty(
        HTMLElement.prototype,
        'getAnimations',
        originalGetAnimations
      )
    } else {
      Reflect.deleteProperty(HTMLElement.prototype, 'getAnimations')
    }
  }
})

test('the model list summarizes redirects, counts them on the routing tab, and jumps to the mapping editor', async () => {
  editingChannel = {
    ...editingChannel,
    model_mapping: '{"custom-model":"upstream-model"}',
  }
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const mappingSummary = screen.getByText('1 model(s) redirected')
  expect(mappingSummary).toBeVisible()
  const tab = screen.getByRole('tab', { name: /Routing & Mapping/ })
  expect(tab).toHaveAccessibleName(/^Routing & Mapping\s?1 model mapping\(s\)$/)
  expect(
    within(tab).queryByRole('img', { name: 'Configured' })
  ).not.toBeInTheDocument()

  const summaryActions = mappingSummary.parentElement
  if (!summaryActions) throw new Error('mapping summary actions missing')
  await user.click(
    within(summaryActions).getByRole('button', { name: 'Edit mapping' })
  )
  expect(tab).toHaveAttribute('aria-selected', 'true')
  expect(
    screen.getByRole('combobox', { name: 'Request Model Name' })
  ).toHaveValue('custom-model')
})

test('without mappings the model list offers to set up redirects and the routing tab shows no count', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const tab = screen.getByRole('tab', { name: /Routing & Mapping/ })
  expect(tab).toHaveAccessibleName('Routing & Mapping')
  expect(screen.queryByText(/model\(s\) redirected/)).not.toBeInTheDocument()
  await user.click(
    screen.getByRole('button', { name: 'Set up model redirects' })
  )
  expect(tab).toHaveAttribute('aria-selected', 'true')
  expect(screen.getByRole('button', { name: 'Add Mapping' })).toBeVisible()
})

test('mapping guardrail alerts link to the tab that holds the fix', async () => {
  editingChannel = {
    ...editingChannel,
    model_mapping: '{"alias":"custom-model"}',
  }
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const routingTab = screen.getByRole('tab', { name: /Routing & Mapping/ })
  const connectionTab = screen.getByRole('tab', {
    name: /Connection & Models/,
  })
  await user.click(screen.getByRole('button', { name: 'View mapping' }))
  expect(routingTab).toHaveAttribute('aria-selected', 'true')
  await user.click(screen.getByRole('button', { name: 'View models' }))
  expect(connectionTab).toHaveAttribute('aria-selected', 'true')
})

test.each([false, true])(
  'mapping chip hint opens the existing editor on wide screen=%s',
  async (wideScreen) => {
    if (wideScreen) useWideScreen()
    editingChannel.model_mapping = '{"custom-model":"upstream-model"}'
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')

    const models = within(screen.getByRole('group', { name: 'Models' }))
    const chip = models
      .getByRole('button', { name: 'custom-model' })
      .closest<HTMLElement>('[data-slot="combobox-chip"]')
    if (!chip) throw new Error('mapped model chip missing')
    await user.click(within(chip).getByRole('button', { name: 'Edit mapping' }))

    const editor = wideScreen
      ? within(
          await screen.findByRole('complementary', { name: 'Model redirects' })
        )
      : within(screen.getByRole('group', { name: 'Model Mapping' }))
    expect(
      editor.getByRole('combobox', { name: 'Request Model Name' })
    ).toHaveValue('custom-model')
    expect(
      editor.getByRole('combobox', { name: 'Upstream Model Name' })
    ).toHaveValue('upstream-model')
  }
)

test('normal and floating channel mapping use site request models and channel plus discovered upstream models', async () => {
  useWideScreen()
  editingChannel.models = 'channel-model'
  editingChannel.model_mapping = '{"saved-request":"saved-upstream"}'
  const baseGet = vi.mocked(api.get).getMockImplementation()
  vi.spyOn(api, 'get').mockImplementation(async (url, ...rest) => {
    if (url === '/api/channel/fetch_models/42') {
      return { data: { success: true, data: ['upstream-model'] } }
    }
    if (url === '/api/channel/models') {
      return { data: { success: true, data: [{ id: 'catalog-request-only' }] } }
    }
    return baseGet?.(url, ...rest)
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await screen.findByRole('checkbox', { name: 'upstream-model' })
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))

  const requestModel = screen.getByRole('combobox', {
    name: 'Request Model Name',
  })
  const upstreamModel = screen.getByRole('combobox', {
    name: 'Upstream Model Name',
  })
  expect(requestModel).toHaveValue('saved-request')
  expect(upstreamModel).toHaveValue('saved-upstream')

  await user.click(requestModel)
  expect(
    await screen.findByRole('option', { name: 'catalog-request-only' })
  ).toBeVisible()
  await user.keyboard('{Escape}')

  await user.click(upstreamModel)
  expect(
    await screen.findByRole('option', { name: 'channel-model' })
  ).toBeVisible()
  expect(
    await screen.findByRole('option', { name: 'upstream-model' })
  ).toBeVisible()
  expect(
    screen.queryByRole('option', { name: 'catalog-request-only' })
  ).not.toBeInTheDocument()

  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  await user.click(screen.getByRole('button', { name: 'Redirect panel' }))
  const panel = within(
    await screen.findByRole('complementary', { name: 'Model redirects' })
  )
  await user.click(
    panel.getAllByRole('combobox', { name: 'Request Model Name' })[0]
  )
  expect(
    await screen.findByRole('option', { name: 'catalog-request-only' })
  ).toBeVisible()
  expect(
    screen.queryByRole('option', { name: 'channel-model' })
  ).not.toBeInTheDocument()

  await user.keyboard('{Escape}')
  await user.click(
    panel.getAllByRole('combobox', { name: 'Upstream Model Name' })[0]
  )
  expect(
    await screen.findByRole('option', { name: 'channel-model' })
  ).toBeVisible()
  expect(
    await screen.findByRole('option', { name: 'upstream-model' })
  ).toBeVisible()
  expect(
    screen.queryByRole('option', { name: 'catalog-request-only' })
  ).not.toBeInTheDocument()
})

test.each([
  { failure: 'business', floating: false },
  { failure: 'transport', floating: true },
  { failure: 'missing data', floating: false },
])(
  'site catalog $failure shows Retry and preserves mapping drafts (floating=$floating)',
  async ({ failure, floating }) => {
    if (floating) useWideScreen()
    pluginOptions = []
    editingChannel.models = 'saved-request,channel-upstream'
    editingChannel.model_mapping = '{"saved-request":"saved-upstream"}'
    const firstReply = deferredResponse<void>()
    const retryReply = deferredResponse<{
      data: { success: boolean; data: Array<{ id: string }> }
    }>()
    let catalogReads = 0
    const originalGet = vi.mocked(api.get).getMockImplementation()
    vi.mocked(api.get).mockImplementation(async (url, config) => {
      if (url !== '/api/channel/models') return originalGet?.(url, config)
      catalogReads += 1
      if (catalogReads > 1) return retryReply.promise
      await firstReply.promise
      if (failure === 'transport') throw new Error('Failed to load models')
      if (failure === 'missing data') return { data: { success: true } }
      return { data: { success: false, message: 'Failed to load models' } }
    })
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true },
    })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    const modelScope = screen.getByRole('group', { name: 'Models' })
    const modelPicker = within(modelScope).getByRole('combobox', {
      name: 'Select models or add custom ones',
    })
    await user.type(modelPicker, 'draft-model,')
    if (modelPicker.getAttribute('aria-expanded') === 'true') {
      const modelsPopup = screen.getByRole('listbox')
      await user.keyboard('{Escape}')
      await waitFor(() => expect(modelsPopup).not.toBeInTheDocument())
    }
    expect(modelPicker).toHaveAttribute('aria-expanded', 'false')
    expect(
      within(modelScope).getByRole('button', { name: 'draft-model' })
    ).toBeVisible()
    if (floating) {
      await user.click(
        screen.getByRole('button', { name: 'Fetch from Upstream' })
      )
      await screen.findByRole('checkbox', { name: 'upstream-model' })
      await user.click(screen.getByRole('button', { name: 'Redirect panel' }))
    } else {
      await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
    }
    const editor = within(
      floating
        ? await screen.findByRole('complementary', { name: 'Model redirects' })
        : screen.getByRole('group', { name: 'Model Mapping' })
    )
    expect(editor.getByText('Loading current models...')).toBeVisible()
    const request = editor.getByRole('combobox', {
      name: 'Request Model Name',
    })
    const upstream = editor.getByRole('combobox', {
      name: 'Upstream Model Name',
    })
    expect(request).toHaveValue('saved-request')
    expect(upstream).toHaveValue('saved-upstream')
    fireEvent.change(request, { target: { value: 'manual-request' } })
    fireEvent.change(upstream, { target: { value: 'manual-upstream' } })

    await act(async () => firstReply.resolve())
    expect(await editor.findByRole('button', { name: 'Retry' })).toBeVisible()
    expect(request).toHaveValue('manual-request')
    expect(upstream).toHaveValue('manual-upstream')
    await user.click(editor.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(catalogReads).toBe(2))
    expect(editor.getByText('Loading current models...')).toBeVisible()
    expect(request).toHaveValue('manual-request')
    expect(upstream).toHaveValue('manual-upstream')

    // A real empty catalog is successful; a missing catalog above was not.
    const models = failure === 'missing data' ? [] : [{ id: 'site-request' }]
    await act(async () =>
      retryReply.resolve({ data: { success: true, data: models } })
    )
    await waitFor(() =>
      expect(
        editor.queryByText('Loading current models...')
      ).not.toBeInTheDocument()
    )
    expect(
      editor.queryByRole('button', { name: 'Retry' })
    ).not.toBeInTheDocument()
    expect(modelScope).toHaveTextContent('draft-model')
    expect(request).toHaveValue('manual-request')
    expect(upstream).toHaveValue('manual-upstream')
    if (models.length > 0) {
      await user.click(request)
      expect(
        await screen.findByRole('option', { name: 'site-request' })
      ).toBeVisible()
    }
    await user.click(upstream)
    expect(
      await screen.findByRole('option', { name: 'channel-upstream' })
    ).toBeVisible()
    expect(
      screen.queryByRole('option', { name: 'site-request' })
    ).not.toBeInTheDocument()
    expect(put).not.toHaveBeenCalled()
  }
)

test.each([
  'identity',
  'role',
  'sensitive permission',
  'read permission',
  'demotion',
  'logout',
])(
  'site catalog follows a live %s change without exposing the prior suggestions',
  async (change) => {
    pluginOptions = []
    editingChannel.model_mapping = '{"manual-request":"manual-upstream"}'
    const initialUser = {
      id: 10,
      username: 'catalog-editor',
      role: ROLE.ADMIN,
      permissions: {
        admin_permissions: {
          channel: {
            read: true,
            write: true,
            operate: true,
            sensitive_write: true,
          },
        },
      },
    }
    useAuthStore.setState({
      auth: { ...originalAuth, user: initialUser },
    })
    const replacement = deferredResponse<{
      data: { success: boolean; data: Array<{ id: string }> }
    }>()
    let catalogReads = 0
    const originalGet = vi.mocked(api.get).getMockImplementation()
    vi.mocked(api.get).mockImplementation(async (url, config) => {
      if (url !== '/api/channel/models') return originalGet?.(url, config)
      catalogReads += 1
      if (catalogReads > 1) return replacement.promise
      return { data: { success: true, data: [{ id: 'prior-site-request' }] } }
    })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
    const editor = within(screen.getByRole('group', { name: 'Model Mapping' }))
    await user.click(
      editor.getByRole('combobox', { name: 'Request Model Name' })
    )
    expect(
      await screen.findByRole('option', { name: 'prior-site-request' })
    ).toBeVisible()

    let nextRole: RoleValue = initialUser.role
    if (change === 'role') nextRole = ROLE.SUPER_ADMIN
    if (change === 'demotion') nextRole = ROLE.USER
    const nextUser = {
      ...initialUser,
      id: change === 'identity' ? 11 : initialUser.id,
      role: nextRole,
      permissions: {
        admin_permissions: {
          channel: {
            ...initialUser.permissions.admin_permissions.channel,
            read: change !== 'read permission',
            sensitive_write: change !== 'sensitive permission',
          },
        },
      },
    }
    act(() => {
      useAuthStore.setState({
        auth: {
          ...originalAuth,
          user: change === 'logout' ? null : nextUser,
        },
      })
    })
    // The identity fence must drop the prior catalog before any interaction.
    expect(
      screen.queryByRole('option', { name: 'prior-site-request' })
    ).not.toBeInTheDocument()
    // The open request suggestions make the rest of the editor inert.
    await user.keyboard('{Escape}')
    expect(
      editor.getByRole('combobox', { name: 'Request Model Name' })
    ).toHaveValue('manual-request')
    expect(
      editor.getByRole('combobox', { name: 'Upstream Model Name' })
    ).toHaveValue('manual-upstream')

    if (['read permission', 'demotion', 'logout'].includes(change)) {
      expect(
        editor.getByText('No permission to perform this action')
      ).toBeVisible()
      expect(catalogReads).toBe(1)
      expect(
        editor.queryByRole('button', { name: 'Retry' })
      ).not.toBeInTheDocument()
      return
    }
    await waitFor(() => expect(catalogReads).toBe(2))
    expect(editor.getByText('Loading current models...')).toBeVisible()
    await act(async () =>
      replacement.resolve({
        data: { success: true, data: [{ id: 'current-site-request' }] },
      })
    )
    await user.click(
      editor.getByRole('combobox', { name: 'Request Model Name' })
    )
    expect(
      await screen.findByRole('option', { name: 'current-site-request' })
    ).toBeVisible()
    expect(
      screen.queryByRole('option', { name: 'prior-site-request' })
    ).not.toBeInTheDocument()
  }
)

test('identity replacement and unmount abort pending site catalogs and ignore late results', async () => {
  pluginOptions = []
  editingChannel.model_mapping = '{"manual-request":"manual-upstream"}'
  const firstReply = deferredResponse<{
    data: { success: boolean; data: Array<{ id: string }> }
  }>()
  const secondReply = deferredResponse<{
    data: { success: boolean; data: Array<{ id: string }> }
  }>()
  let catalogReads = 0
  const originalGet = vi.mocked(api.get).getMockImplementation()
  const get = vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url !== '/api/channel/models') return originalGet?.(url, config)
    catalogReads += 1
    return catalogReads === 1 ? firstReply.promise : secondReply.promise
  })
  const user = userEvent.setup()
  const view = render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  const firstSignal = get.mock.calls.find(
    ([url]) => url === '/api/channel/models'
  )?.[1]?.signal
  expect(firstSignal).toBeInstanceOf(AbortSignal)
  expect(firstSignal?.aborted).toBe(false)
  act(() => {
    useAuthStore.setState({
      auth: {
        ...originalAuth,
        user: { id: 2, username: 'other-root', role: ROLE.SUPER_ADMIN },
      },
    })
  })
  await waitFor(() => expect(catalogReads).toBe(2))
  expect(firstSignal?.aborted).toBe(true)
  await act(async () =>
    firstReply.resolve({
      data: { success: true, data: [{ id: 'obsolete-site-request' }] },
    })
  )
  const editor = within(screen.getByRole('group', { name: 'Model Mapping' }))
  expect(editor.getByText('Loading current models...')).toBeVisible()
  await user.click(editor.getByRole('combobox', { name: 'Request Model Name' }))
  expect(
    screen.queryByRole('option', { name: 'obsolete-site-request' })
  ).not.toBeInTheDocument()
  const secondSignal = get.mock.calls.filter(
    ([url]) => url === '/api/channel/models'
  )[1]?.[1]?.signal
  expect(secondSignal).toBeInstanceOf(AbortSignal)
  expect(secondSignal?.aborted).toBe(false)
  view.unmount()
  expect(secondSignal?.aborted).toBe(true)
  await act(async () =>
    secondReply.resolve({
      data: { success: true, data: [{ id: 'late-site-request' }] },
    })
  )
  expect(
    screen.queryByRole('dialog', { name: 'Edit Channel' })
  ).not.toBeInTheDocument()
})

test('prefix confirmation updates only the channel draft and normal Save sends both alias mapping and replaced models', async () => {
  editingChannel.models = 'google/gemma-3-12b-it,manual'
  editingChannel.model_mapping = '{"old-alias":"Old-Upstream"}'
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  const editor = within(screen.getByRole('group', { name: 'Model Mapping' }))
  await user.click(
    editor.getByRole('button', { name: 'Map without vendor prefix' })
  )
  let preview = within(
    screen.getByRole('alertdialog', { name: 'Preview vendor prefix mappings' })
  )
  await user.click(preview.getByRole('button', { name: 'Cancel' }))
  expect(editor.queryByDisplayValue('gemma-3-12b-it')).not.toBeInTheDocument()
  expect(put).not.toHaveBeenCalled()
  await user.click(
    editor.getByRole('button', { name: 'Map without vendor prefix' })
  )
  preview = within(
    screen.getByRole('alertdialog', { name: 'Preview vendor prefix mappings' })
  )
  await user.click(preview.getByRole('button', { name: 'Apply to draft' }))
  expect(editor.getByDisplayValue('gemma-3-12b-it')).toBeVisible()
  expect(editor.getByDisplayValue('google/gemma-3-12b-it')).toBeVisible()
  expect(editor.getByDisplayValue('old-alias')).toBeVisible()
  expect(put).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await user.click(
    await screen.findByRole('button', { name: 'Submit directly' })
  )
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0][1]).toMatchObject({
    models: 'gemma-3-12b-it,manual',
  })
  expect(
    JSON.parse(
      (put.mock.calls[0][1] as { model_mapping: string }).model_mapping
    )
  ).toEqual({
    'old-alias': 'Old-Upstream',
    'gemma-3-12b-it': 'google/gemma-3-12b-it',
  })
})

test('the floating mapping workbench sorts without publishing unrelated rules and prefix confirmation replaces only previewed models', async () => {
  useWideScreen()
  editingChannel.models = 'google/gemma-3-12b-it,manual'
  editingChannel.model_mapping =
    '{"z-unused":"Z-Upstream","a-unused":"A-Upstream"}'
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await screen.findByRole('checkbox', { name: 'upstream-model' })
  await user.click(screen.getByRole('button', { name: 'Redirect panel' }))
  const panel = within(
    await screen.findByRole('complementary', { name: 'Model redirects' })
  )
  await user.click(panel.getByRole('button', { name: 'Sort A-Z' }))
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  const picker = within(screen.getByRole('group', { name: 'Models' }))
  expect(
    picker.queryByRole('button', { name: 'a-unused' })
  ).not.toBeInTheDocument()
  expect(
    picker.queryByRole('button', { name: 'z-unused' })
  ).not.toBeInTheDocument()
  await user.click(
    panel.getByRole('button', { name: 'Map without vendor prefix' })
  )
  await user.click(
    within(screen.getByRole('alertdialog')).getByRole('button', {
      name: 'Apply to draft',
    })
  )
  expect(picker.getByRole('button', { name: 'gemma-3-12b-it' })).toBeVisible()
  expect(
    picker.queryByRole('button', { name: 'google/gemma-3-12b-it' })
  ).not.toBeInTheDocument()
  expect(
    picker.queryByRole('button', { name: 'a-unused' })
  ).not.toBeInTheDocument()
  expect(put).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await user.click(
    await screen.findByRole('button', { name: 'Submit directly' })
  )
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0][1]).toMatchObject({
    models: 'gemma-3-12b-it,manual',
  })
})

test('removing then renaming a channel model keeps every mapping in the normal saved payload', async () => {
  editingChannel.models = 'gemma-3-12b-it,manual'
  editingChannel.model_mapping =
    '{"gemma-3-12b-it":"google/gemma-3-12b-it","unused":"Keep-Upstream"}'
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Configure Models' }))
  const dialog = within(
    screen.getByRole('dialog', { name: 'Configure Models' })
  )
  await user.click(dialog.getByRole('checkbox', { name: 'gemma-3-12b-it' }))
  await user.click(dialog.getByRole('button', { name: /Apply/ }))
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  expect(screen.getByDisplayValue('gemma-3-12b-it')).toBeVisible()
  expect(screen.getByDisplayValue('unused')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await user.click(
    await screen.findByRole('button', { name: 'Submit directly' })
  )
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0][1]).toMatchObject({
    models: 'manual',
    model_mapping: editingChannel.model_mapping,
  })
  const renamed = transformFormDataToUpdatePayload(
    {
      ...transformChannelToFormDefaults(editingChannel),
      models: 'renamed,manual',
    },
    editingChannel.id
  )
  expect(renamed.model_mapping).toBe(editingChannel.model_mapping)
})

test('redirecting a model from the model picker publishes it, adds a mapping row, and focuses its upstream field', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Configure Models' }))
  const dialog = within(
    screen.getByRole('dialog', { name: 'Configure Models' })
  )
  await user.click(
    dialog.getByRole('button', { name: 'Redirect custom-model' })
  )
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Configure Models' })
    ).not.toBeInTheDocument()
  )
  expect(
    screen.getByRole('tab', { name: /Routing & Mapping/ })
  ).toHaveAttribute('aria-selected', 'true')
  expect(
    screen.getByRole('combobox', { name: 'Request Model Name' })
  ).toHaveValue('custom-model')
  await waitFor(() =>
    expect(
      screen.getByRole('combobox', { name: 'Upstream Model Name' })
    ).toHaveFocus()
  )
})

test('fetched upstream models can be redirected in bulk with the model list synced', async () => {
  editingChannel.models = 'custom-model,upstream-model'
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await user.click(
    await screen.findByRole('tab', { name: 'Existing Models (1)' })
  )
  await screen.findByRole('checkbox', { name: 'upstream-model' })

  await user.click(screen.getByRole('button', { name: 'Batch redirect' }))
  const dialog = within(
    screen.getByRole('dialog', { name: 'Batch add mappings' })
  )
  expect(
    dialog.getByRole('tab', { name: /Upstream model list/ })
  ).toHaveAttribute('aria-selected', 'true')
  expect(
    dialog.getByRole('checkbox', { name: 'upstream-model' })
  ).not.toBeChecked()
  await user.click(dialog.getByRole('checkbox', { name: 'upstream-model' }))
  await user.type(dialog.getByRole('textbox', { name: 'Suffix' }), '-model')
  await user.click(dialog.getByRole('button', { name: 'Add 1 mapping(s)' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Batch add mappings' })
    ).not.toBeInTheDocument()
  )

  expect(screen.getByText('1 model(s) redirected')).toBeVisible()
  expect(screen.getByRole('button', { name: 'upstream' })).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'upstream-model' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  expect(
    screen.getByRole('combobox', { name: 'Request Model Name' })
  ).toHaveValue('upstream')
  expect(
    screen.getByRole('combobox', { name: 'Upstream Model Name' })
  ).toHaveValue('upstream-model')
})

async function batchRedirectExistingModel(
  user: ReturnType<typeof userEvent.setup>,
  model: string,
  suffix: string
) {
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await user.click(
    await screen.findByRole('tab', { name: 'Existing Models (1)' })
  )
  await screen.findByRole('checkbox', { name: model })
  await user.click(screen.getByRole('button', { name: 'Batch redirect' }))
  const dialog = within(
    screen.getByRole('dialog', { name: 'Batch add mappings' })
  )
  await user.click(dialog.getByRole('checkbox', { name: model }))
  await user.type(dialog.getByRole('textbox', { name: 'Suffix' }), suffix)
  await user.click(dialog.getByRole('button', { name: 'Add 1 mapping(s)' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Batch add mappings' })
    ).not.toBeInTheDocument()
  )
}

test('a synced batch redirect after switching channels does not restore models hidden in the previous channel', async () => {
  editingChannel.models = 'custom-model,upstream-model'
  const otherChannel = {
    ...editingChannel,
    id: 43,
    name: 'Second channel',
    models: 'second-model,other-model',
  }
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/channel/43') {
      return { data: { success: true, data: otherChannel } }
    }
    if (url === '/api/channel/fetch_models/43') {
      return { data: { success: true, data: ['other-model'] } }
    }
    return originalGet?.(url, config)
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  const view = render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await batchRedirectExistingModel(user, 'upstream-model', '-model')
  expect(screen.getByRole('button', { name: 'upstream' })).toBeVisible()

  view.rerender(<ConfigurationHarness currentRow={otherChannel} />)
  await screen.findByDisplayValue('Second channel')
  await batchRedirectExistingModel(user, 'other-model', '-model')

  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).toMatchObject({
    id: 43,
    models: 'second-model,other',
  })
})

test('a synced batch redirect does not revert mapping rows deleted without syncing', async () => {
  editingChannel.models = 'custom-model,upstream-model'
  editingChannel.model_mapping = '{"custom-model":"custom-upstream"}'
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  await user.click(screen.getByRole('button', { name: 'Delete mapping' }))
  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  await batchRedirectExistingModel(user, 'upstream-model', '-model')

  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).toMatchObject({
    id: 42,
    models: 'custom-model,upstream',
  })
})

test('a fetched upstream model can be given a request name from its own row', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await screen.findByRole('checkbox', { name: 'upstream-model' })

  await user.click(
    screen.getByRole('button', { name: 'Redirect upstream-model' })
  )
  expect(
    screen.getByRole('tab', { name: /Routing & Mapping/ })
  ).toHaveAttribute('aria-selected', 'true')
  await waitFor(() =>
    expect(
      screen.getByRole('combobox', { name: 'Request Model Name' })
    ).toHaveFocus()
  )
  expect(
    screen.getByRole('combobox', { name: 'Upstream Model Name' })
  ).toHaveValue('upstream-model')
})

test('on wide screens redirecting a fetched model opens the floating panel beside the drawer and syncs the model list as the alias is typed', async () => {
  useWideScreen()
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await screen.findByRole('checkbox', { name: 'upstream-model' })

  await user.click(
    screen.getByRole('button', { name: 'Redirect upstream-model' })
  )
  const panelElement = await screen.findByRole('complementary', {
    name: 'Model redirects',
  })
  const panel = within(panelElement)
  expect(panelElement).toHaveStyle({
    position: 'fixed',
    left: '916px',
    top: '16px',
    width: '420px',
  })
  // The window floats; the sheet keeps its full width.
  expect(document.querySelector('[data-slot="sheet-content"]')).toHaveClass(
    'sm:max-w-7xl'
  )
  expect(
    screen.getByRole('tab', { name: /Connection & Models/ })
  ).toHaveAttribute('aria-selected', 'true')
  const request = panel.getByRole('combobox', { name: 'Request Model Name' })
  await waitFor(() => expect(request).toHaveFocus())
  expect(
    panel.getByRole('combobox', { name: 'Upstream Model Name' })
  ).toHaveValue('upstream-model')

  await user.type(request, 'upstream')
  // The open suggestions cover the model list; close them before reading it.
  await user.keyboard('{Escape}')
  const picker = within(screen.getByRole('group', { name: 'Models' }))
  expect(
    picker.queryByRole('button', { name: 'upstream' })
  ).not.toBeInTheDocument()
  await user.click(request)
  await user.keyboard('{Enter}')
  expect(screen.getByLabelText('Published as upstream')).toBeVisible()
  expect(picker.getByRole('button', { name: 'upstream' })).toBeVisible()
  expect(picker.getByRole('button', { name: 'custom-model' })).toBeVisible()
  expect(picker.queryByRole('button', { name: 'ups' })).not.toBeInTheDocument()

  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  expect(
    screen.getByText('Model mappings are being edited in the floating panel.')
  ).toBeVisible()
  await user.click(
    screen.getByRole('button', { name: 'Close the panel to edit here' })
  )
  expect(
    screen.queryByRole('complementary', { name: 'Model redirects' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('combobox', { name: 'Request Model Name' })
  ).toHaveValue('upstream')
})

test.each(['current session', 'saved preference'])(
  'quick redirect expands a panel collapsed in the %s and focuses the new request name',
  async (collapsedIn) => {
    useWideScreen()
    editingChannel.model_mapping = '{"existing-alias":"existing-upstream"}'
    if (collapsedIn === 'saved preference') {
      window.localStorage.setItem(
        'floating-window:channel-model-redirects',
        JSON.stringify({
          x: 1000,
          y: 80,
          width: 380,
          height: 360,
          collapsed: true,
        })
      )
    }
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await screen.findByDisplayValue('Existing channel')
    await user.click(
      screen.getByRole('button', { name: 'Fetch from Upstream' })
    )
    await screen.findByRole('checkbox', { name: 'upstream-model' })
    if (collapsedIn === 'current session') {
      await user.click(screen.getByRole('button', { name: 'Redirect panel' }))
      await user.click(screen.getByRole('button', { name: 'Collapse panel' }))
      expect(screen.getByRole('button', { name: 'Expand panel' })).toBeVisible()
    }

    await user.click(
      screen.getByRole('button', { name: 'Redirect upstream-model' })
    )
    let panelElement = await screen.findByRole('complementary', {
      name: 'Model redirects',
    })
    let panel = within(panelElement)
    await waitFor(() =>
      expect(
        panel.getAllByRole('combobox', { name: 'Upstream Model Name' })[1]
      ).toHaveValue('upstream-model')
    )
    const request = panel.getAllByRole('combobox', {
      name: 'Request Model Name',
    })[1]
    await waitFor(() => expect(request).toHaveFocus())
    expect(request).toHaveValue('')
    expect(panel.getByDisplayValue('existing-alias')).toBeVisible()
    expect(panel.getByDisplayValue('existing-upstream')).toBeVisible()
    expect(screen.getByText('1 model(s) redirected')).toBeVisible()
    if (collapsedIn === 'saved preference') {
      expect(panelElement).toHaveStyle({
        left: '1000px',
        top: '80px',
        width: '380px',
        height: '360px',
      })
    }

    // Handling the draft must not prevent collapse or swallow the next shortcut for the same model.
    await user.click(panel.getByRole('button', { name: 'Collapse panel' }))
    expect(
      screen.queryByRole('complementary', { name: 'Model redirects' })
    ).not.toBeInTheDocument()
    await user.click(
      screen.getByRole('button', { name: 'Redirect upstream-model' })
    )
    panelElement = await screen.findByRole('complementary', {
      name: 'Model redirects',
    })
    panel = within(panelElement)
    await waitFor(() =>
      expect(
        panel.getAllByRole('combobox', { name: 'Upstream Model Name' })[1]
      ).toHaveValue('upstream-model')
    )
    await waitFor(() =>
      expect(
        panel.getAllByRole('combobox', { name: 'Request Model Name' })[1]
      ).toHaveFocus()
    )
  }
)

test('redirecting a recognized upstream name opens an empty alias draft without changing the model list', async () => {
  useWideScreen()
  const baseGet = vi.mocked(api.get).getMockImplementation()
  vi.spyOn(api, 'get').mockImplementation(async (url, ...rest) => {
    if (url === '/api/channel/fetch_models/42') {
      return { data: { success: true, data: ['gpt-4o-all'] } }
    }
    if (url === '/api/channel/models') {
      return { data: { success: true, data: [{ id: 'gpt-4o' }] } }
    }
    return baseGet?.(url, ...rest)
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await user.click(
    await screen.findByRole('button', { name: 'Redirect gpt-4o-all' })
  )
  const panel = within(
    await screen.findByRole('complementary', { name: 'Model redirects' })
  )
  const request = panel.getByRole('combobox', { name: 'Request Model Name' })
  await waitFor(() => expect(request).toHaveFocus())
  expect(request).toHaveValue('')
  expect(
    panel.getByRole('combobox', { name: 'Upstream Model Name' })
  ).toHaveValue('gpt-4o-all')
  expect(screen.queryByLabelText('Published as gpt-4o')).not.toBeInTheDocument()
  expect(
    within(screen.getByRole('group', { name: 'Models' })).getByRole('button', {
      name: 'custom-model',
    })
  ).toBeVisible()
  expect(screen.queryByText('1 model(s) redirected')).not.toBeInTheDocument()
})

test('the redirect panel batch action starts empty and only applies explicitly selected models after preview', async () => {
  useWideScreen()
  editingChannel.models = 'custom-model,gpt-4o-all,o3-all'
  const baseGet = vi.mocked(api.get).getMockImplementation()
  vi.spyOn(api, 'get').mockImplementation(async (url, ...rest) => {
    if (url === '/api/channel/fetch_models/42') {
      return { data: { success: true, data: ['gpt-4o-all', 'o3-all'] } }
    }
    if (url === '/api/channel/models') {
      return { data: { success: true, data: [{ id: 'gpt-4o' }] } }
    }
    return baseGet?.(url, ...rest)
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await user.click(
    await screen.findByRole('tab', { name: 'Existing Models (2)' })
  )
  await screen.findByRole('checkbox', { name: 'gpt-4o-all' })

  await user.click(screen.getByRole('button', { name: 'Redirect panel' }))
  const panel = within(
    await screen.findByRole('complementary', { name: 'Model redirects' })
  )
  expect(panel.queryByText('Suggested rules')).not.toBeInTheDocument()
  await user.click(panel.getByRole('button', { name: 'Batch Add' }))
  let dialog = within(
    screen.getByRole('dialog', { name: 'Batch add mappings' })
  )
  expect(dialog.getByRole('checkbox', { name: 'gpt-4o-all' })).not.toBeChecked()
  expect(dialog.getByRole('checkbox', { name: 'o3-all' })).not.toBeChecked()
  await user.click(dialog.getByRole('checkbox', { name: 'gpt-4o-all' }))
  await user.type(dialog.getByRole('textbox', { name: 'Suffix' }), '-all')
  await user.click(dialog.getByRole('button', { name: 'Cancel' }))
  const picker = within(screen.getByRole('group', { name: 'Models' }))
  expect(picker.getByRole('button', { name: 'gpt-4o-all' })).toBeVisible()
  expect(
    picker.queryByRole('button', { name: 'gpt-4o' })
  ).not.toBeInTheDocument()

  await user.click(panel.getByRole('button', { name: 'Batch Add' }))
  dialog = within(screen.getByRole('dialog', { name: 'Batch add mappings' }))
  expect(dialog.getByRole('checkbox', { name: 'gpt-4o-all' })).not.toBeChecked()
  await user.click(dialog.getByRole('checkbox', { name: 'gpt-4o-all' }))
  await user.type(dialog.getByRole('textbox', { name: 'Suffix' }), '-all')
  expect(dialog.getByRole('list', { name: 'Preview' })).toHaveTextContent(
    'gpt-4ogpt-4o-all'
  )
  await user.click(dialog.getByRole('button', { name: 'Add 1 mapping(s)' }))
  expect(
    panel.getAllByRole('combobox', { name: 'Request Model Name' })
  ).toHaveLength(1)
  expect(picker.getByRole('button', { name: 'gpt-4o' })).toBeVisible()
  expect(picker.getByRole('button', { name: 'o3-all' })).toBeVisible()
  expect(picker.queryByRole('button', { name: 'o3' })).not.toBeInTheDocument()
  expect(screen.getByText('1 model(s) redirected')).toBeVisible()

  await user.click(panel.getByRole('button', { name: 'Collapse panel' }))
  expect(
    screen.queryByRole('complementary', { name: 'Model redirects' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Expand panel' }))
  expect(
    screen.getByRole('complementary', { name: 'Model redirects' })
  ).toBeVisible()
})

test('on wide screens the quick options move into the header as a compact toggle strip and leave the form', async () => {
  useWideScreen()
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const quick = screen.getByRole('group', { name: 'Quick options' })
  expect(quick.closest('[data-slot="sheet-header"]')).not.toBeNull()
  expect(within(quick).getAllByRole('switch')).toHaveLength(6)
  // Second header row: status badge and description on the left, toggles right.
  const statusRow = quick.parentElement
  if (!statusRow) throw new Error('status row missing')
  expect(within(statusRow).getByText('Enabled')).toBeVisible()
  expect(
    within(statusRow).queryByRole('heading', { name: /Edit Channel/ })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByText(
      'Preserve upstream-specific fields when API formats match; bypasses model redirect, parameter override and format conversion'
    )
  ).not.toBeInTheDocument()
  expect(screen.queryByText('Quick actions')).toBeVisible()

  const passthrough = within(quick).getByRole('switch', {
    name: 'Pass Through Body',
  })
  expect(passthrough).toHaveAttribute('data-size', 'sm')
  expect(passthrough).not.toBeChecked()
  await user.click(passthrough)
  expect(passthrough).not.toBeChecked()
  await user.click(
    await screen.findByRole('button', { name: 'Enable passthrough' })
  )
  expect(passthrough).toBeChecked()

  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  const all = screen.getAllByRole('switch', { name: 'Pass Through Body' })
  expect(all).toHaveLength(2)
  for (const toggle of all) expect(toggle).toBeChecked()
})

test('header passthrough quick option confirms before writing the wildcard rule and clears it without asking', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const quick = within(screen.getByRole('group', { name: 'Quick options' }))
  const headers = quick.getByRole('switch', {
    name: 'Pass Through Request Headers',
  })
  expect(headers).not.toBeChecked()

  await user.click(headers)
  const dialog = await screen.findByRole('alertdialog', {
    name: 'Enable request header passthrough?',
  })
  expect(dialog).toHaveTextContent(
    'Entries configured in Request Header Override still take priority'
  )
  await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(headers).not.toBeChecked()

  await user.click(headers)
  await user.click(
    await screen.findByRole('button', { name: 'Enable passthrough' })
  )
  expect(headers).toBeChecked()

  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  const editor = screen.getByLabelText(
    'Request Header Override'
  ) as HTMLTextAreaElement
  expect(JSON.parse(editor.value)).toEqual({ '*': true })

  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  await user.click(
    quick.getByRole('switch', { name: 'Pass Through Request Headers' })
  )
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(
    quick.getByRole('switch', { name: 'Pass Through Request Headers' })
  ).not.toBeChecked()

  await user.click(
    quick.getByRole('switch', { name: 'Pass Through Request Headers' })
  )
  await user.click(
    await screen.findByRole('button', { name: 'Enable passthrough' })
  )
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { header_override: string }
  expect(JSON.parse(payload.header_override)).toEqual({ '*': true })
})

test('the header override passthrough template button confirms before filling the wildcard rule', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  const editor = screen.getByLabelText(
    'Request Header Override'
  ) as HTMLTextAreaElement
  expect(editor.value).toBe('')

  await user.click(screen.getByRole('button', { name: 'Passthrough Template' }))
  const dialog = await screen.findByRole('alertdialog', {
    name: 'Enable request header passthrough?',
  })
  await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(editor.value).toBe('')

  await user.click(screen.getByRole('button', { name: 'Passthrough Template' }))
  await user.click(
    await screen.findByRole('button', { name: 'Enable passthrough' })
  )
  await waitFor(() => expect(JSON.parse(editor.value)).toEqual({ '*': true }))
  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  expect(
    within(screen.getByRole('group', { name: 'Quick options' })).getByRole(
      'switch',
      { name: 'Pass Through Request Headers' }
    )
  ).toBeChecked()
})

test('a New API channel binds upstream task plugins and publishes their models', async () => {
  const channel = channelSchema.parse({
    ...editingChannel,
    type: 60,
    base_url: 'https://gateway.example',
    models: 'gpt-5',
    setting: JSON.stringify({ task_extend_plugin_keys: ['video-a'] }),
  })
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/channel/42') {
      return { data: { success: true, data: channel } }
    }
    return originalGet?.(url, config)
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={channel} />)
  const extensions = within(
    await screen.findByRole('group', { name: 'Plugin extensions' })
  )
  expect(
    extensions.getByRole('button', { name: 'Video A Selected 0 / 1' })
  ).toBeVisible()
  expect(
    extensions.queryByRole('button', { name: /^Video B/ })
  ).not.toBeInTheDocument()

  const selector = screen.getByRole('combobox', {
    name: 'Select the task plugins installed on the upstream gateway',
  })
  await user.click(selector)
  expect(
    screen.queryByRole('option', { name: /^No Address/ })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('option', { name: /^Video B/ }))
  await user.keyboard('{Escape}')
  expect(
    extensions.getByRole('button', { name: 'Video B Selected 1 / 1' })
  ).toBeVisible()
  expect(screen.getByRole('button', { name: 'video-b-1' })).toBeVisible()

  await user.click(selector)
  await user.click(screen.getByRole('option', { name: /^Video A/ }))
  await user.keyboard('{Escape}')
  expect(
    extensions.queryByRole('button', { name: /^Video A/ })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'gpt-5' })).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as {
    setting?: string
    models?: string
  }
  const setting = JSON.parse(payload.setting ?? '{}')
  expect(setting).toMatchObject({ task_extend_plugin_keys: ['video-b'] })
  expect(setting).not.toHaveProperty('task_plugin_key')
  expect(payload.models?.split(',').sort()).toEqual(['gpt-5', 'video-b-1'])
})

test.each([
  {
    saved: undefined,
    shown: 'InvokeModel (legacy)',
    next: 'Mantle (Messages API)',
    value: 'mantle',
  },
  {
    saved: 'mantle',
    shown: 'Mantle (Messages API)',
    next: 'InvokeModel (legacy)',
    value: 'invoke_model',
  },
])(
  'AWS API defaults or restores $shown and saves the selected interface',
  async ({ saved, shown, next, value }) => {
    editingChannel = {
      ...editingChannel,
      type: 33,
      base_url: '',
      models: 'claude-opus-4-7',
      settings: JSON.stringify({
        aws_key_type: 'api_key',
        aws_api_type: saved,
      }),
    }
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    const selector = await screen.findByRole('combobox', { name: 'AWS API' })
    await waitFor(() => expect(selector).toHaveTextContent(shown))
    await user.click(selector)
    await user.click(screen.getByRole('option', { name: next }))
    expect(selector).toHaveTextContent(next)
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalled())
    const payload = put.mock.calls[0]?.[1] as { settings: string }
    expect(JSON.parse(payload.settings)).toMatchObject({
      aws_key_type: 'api_key',
      aws_api_type: value,
    })
  }
)

test('AWS interface selection is disabled without sensitive channel write permission', async () => {
  editingChannel = {
    ...editingChannel,
    type: 33,
    settings: '{"aws_api_type":"mantle"}',
  }
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: {
        id: 10,
        username: 'operator',
        role: ROLE.ADMIN,
        permissions: {
          admin_permissions: { channel: { read: true, write: true } },
        },
      },
    },
  })
  render(<ConfigurationHarness currentRow={editingChannel} />)
  expect(
    await screen.findByRole('combobox', { name: 'AWS API' })
  ).toBeDisabled()
})

test('converting a single-key channel to multi-key sends the conversion flags with the appended key', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')

  await user.click(screen.getByRole('switch', { name: 'Convert to Multi-Key' }))
  await user.type(screen.getByLabelText('API Key *'), 'second-key')
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))

  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).toMatchObject({
    id: 42,
    key: 'second-key',
    to_multi_key: true,
    key_mode: 'append',
    multi_key_mode: 'random',
  })
})

test('multi-key channels keep the conversion flags out of the payload', async () => {
  editingChannel = {
    ...editingChannel,
    channel_info: {
      ...editingChannel.channel_info,
      is_multi_key: true,
      multi_key_size: 2,
    },
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(
    screen.queryByRole('switch', { name: 'Convert to Multi-Key' })
  ).toBeNull()

  await user.click(screen.getByRole('button', { name: 'Update Channel' }))

  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as Record<string, unknown>
  expect(payload).toMatchObject({ id: 42, multi_key_mode: 'random' })
  expect(payload.to_multi_key).toBeUndefined()
  expect(payload.key_mode).toBeUndefined()
})

test('channel model dropdowns sort display choices without changing the selected or saved model order', async () => {
  editingChannel = {
    ...editingChannel,
    models: 'z-model,model-10,model-2,manual-model',
    settings: JSON.stringify({
      group_models: { default: ['z-model', 'model-10', 'model-2'] },
    }),
  }
  pluginOptions = []
  const availableModels = [
    { id: 'model-10' },
    { id: 'z-model' },
    { id: 'model-2' },
    { id: 'alpha-model' },
    { id: 'Alpha-model' },
  ]
  Object.freeze(availableModels)
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, ...rest) => {
    if (url === '/api/channel/models') {
      return { data: { success: true, data: availableModels } }
    }
    return originalGet?.(url, ...rest)
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')

  const modelGroup = screen.getByRole('group', { name: 'Models' })
  const modelPicker = within(modelGroup).getByRole('combobox', {
    name: 'Select models or add custom ones',
  })
  expect(
    [...modelGroup.querySelectorAll('[data-slot="combobox-chip"]')].map(
      (chip) => chip.textContent
    )
  ).toEqual(['z-model', 'model-10', 'model-2', 'manual-model'])
  await user.click(modelPicker)
  expect(
    screen.getAllByRole('option').map((option) => option.textContent)
  ).toEqual([
    'Alpha-model',
    'alpha-model',
    'manual-model',
    'model-2',
    'model-10',
    'z-model',
  ])
  await user.keyboard('{Escape}')

  const groupPicker = screen.getByRole('combobox', { name: 'All models' })
  await user.click(groupPicker)
  expect(
    screen.getAllByRole('option').map((option) => option.textContent)
  ).toEqual(['manual-model', 'model-2', 'model-10', 'z-model'])
  await user.keyboard('{Escape}')

  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { models: string; settings: string }
  expect(payload.models).toBe('z-model,model-10,model-2,manual-model')
  expect(JSON.parse(payload.settings).group_models).toEqual({
    default: ['z-model', 'model-10', 'model-2'],
  })
  expect(availableModels).toEqual([
    { id: 'model-10' },
    { id: 'z-model' },
    { id: 'model-2' },
    { id: 'alpha-model' },
    { id: 'Alpha-model' },
  ])
  expect(editingChannel.models).toBe('z-model,model-10,model-2,manual-model')
})

test('saving drops per-group model visibility entries that no longer match the channel models', async () => {
  editingChannel = {
    ...editingChannel,
    settings: JSON.stringify({
      group_models: { default: ['custom-model', 'stale-model'] },
    }),
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(screen.getByText('Model Visibility by Group')).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Update Channel' }))

  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { settings: string }
  expect(JSON.parse(payload.settings).group_models).toEqual({
    default: ['custom-model'],
  })
})

const loginPlugin: TaskPluginOption = {
  key: 'acct',
  name: 'Account Plugin',
  icon: 'text:AP',
  baseUrl: 'https://acct.example',
  models: ['acct-model'],
  task: false,
  provider: true,
  login: true,
  refresh: true,
}

const redirectStart = {
  data: {
    success: true,
    data: {
      flow: 'flow-1',
      step: { type: 'redirect', url: 'https://vendor.example/authorize' },
    },
  },
}

test('a login plugin saves without a key, then logs in on the new channel', async () => {
  pluginOptions = [...plugins, loginPlugin]
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/channel') {
      return { data: { success: true, message: '', data: { ids: [77] } } }
    }
    if (url === '/api/channel/77/plugin_login') return redirectStart
    throw new Error(`Unexpected POST ${url}`)
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  // A typed key left over from another provider must not be sent.
  await user.click(await screen.findByRole('option', { name: /Video A/ }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'left-over' },
  })
  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(
    screen.getByRole('option', { name: /^Account Plugin Plugin/ })
  )

  expect(screen.queryByLabelText('API Key *')).not.toBeInTheDocument()
  expect(
    screen.getByText(
      'This channel signs in with a provider account. Save the channel, then log in.'
    )
  ).toBeVisible()
  const addMode = screen.getByRole('combobox', { name: 'Add Mode' })
  expect(addMode).toHaveTextContent('Single Key')
  await user.click(addMode)
  expect(
    screen.queryByRole('option', { name: 'Batch Add (one key per line)' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('option', {
      name: 'Multi-Key Mode (multiple keys, one channel)',
    })
  ).toBeVisible()
  await user.keyboard('{Escape}')

  await user.click(screen.getByRole('button', { name: 'Save and log in' }))
  const dialog = await screen.findByRole('dialog', {
    name: 'Log in to Account Plugin',
  })
  expect(post).toHaveBeenNthCalledWith(
    1,
    '/api/channel',
    expect.objectContaining({
      mode: 'single',
      channel: expect.objectContaining({ type: 61, key: null }),
    }),
    expect.anything()
  )
  const payload = post.mock.calls[0]?.[1] as { channel: { setting: string } }
  expect(JSON.parse(payload.channel.setting).task_plugin_key).toBe('acct')
  expect(
    await within(dialog).findByRole('link', { name: 'Open sign-in page' })
  ).toBeVisible()
  expect(post).toHaveBeenNthCalledWith(
    2,
    '/api/channel/77/plugin_login',
    { key_index: null },
    expect.anything()
  )
  expect(
    screen.queryByRole('button', { name: 'Save and log in' })
  ).not.toBeInTheDocument()
  await waitFor(() =>
    expect(dialog.contains(document.activeElement)).toBe(true)
  )
})

test('editing a login plugin channel lists its credentials and logs in again on one line', async () => {
  pluginOptions = [...plugins, loginPlugin]
  editingChannel = {
    ...editingChannel,
    type: 61,
    setting: '{"task_plugin_key":"acct"}',
  }
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/channel/42/plugin_credentials') {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                index: 0,
                label: 'user@example.com',
                account_id: 'acct_1',
                expires_at: 1_900_000_000,
                needs_login: true,
              },
            ],
          },
        },
      }
    }
    return originalGet?.(url, config)
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue(redirectStart)
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)

  expect(await screen.findByText('user@example.com')).toBeVisible()
  expect(screen.getByText('Needs login')).toBeVisible()
  expect(screen.getByText(/^Account ID: acct_1/)).toBeVisible()
  expect(screen.queryByLabelText('API Key *')).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Switch account' })).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Log in again' }))
  expect(
    await screen.findByRole('dialog', {
      name: 'Log in again to Account Plugin',
    })
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/42/plugin_login',
    { key_index: 0 },
    expect.anything()
  )
})

const firstAccount = {
  index: 0,
  label: 'first@example.com',
  account_id: 'acct_1',
}
const secondAccount = {
  index: 1,
  label: 'second@example.com',
  account_id: 'acct_2',
}

/** Serves the channel's credential list as it is when the panel asks. */
function servePluginCredentials(items: () => (typeof firstAccount)[]) {
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/channel/42/plugin_credentials') {
      return { data: { success: true, data: { items: items() } } }
    }
    return originalGet?.(url, config)
  })
}

test('adding an account to a single-key login channel shows it as a multi-key channel', async () => {
  pluginOptions = [...plugins, loginPlugin]
  editingChannel = {
    ...editingChannel,
    type: 61,
    setting: '{"task_plugin_key":"acct"}',
  }
  let credentials = [firstAccount]
  servePluginCredentials(() => credentials)
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url !== '/api/channel/42/plugin_login') {
      throw new Error(`Unexpected POST ${url}`)
    }
    // The server keeps the first account and turns the channel multi-key.
    credentials = [firstAccount, secondAccount]
    editingChannel = {
      ...editingChannel,
      channel_info: {
        ...editingChannel.channel_info,
        is_multi_key: true,
        multi_key_size: 2,
        multi_key_mode: 'random',
      },
    }
    return {
      data: {
        success: true,
        data: {
          flow: 'flow-1',
          step: { type: 'done', credential: secondAccount },
        },
      },
    }
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  expect(await screen.findByText('first@example.com')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Switch account' })).toBeVisible()
  expect(
    screen.queryByRole('combobox', { name: 'Multi-Key Strategy' })
  ).not.toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: 'Add account' }))
  const dialog = await screen.findByRole('dialog', {
    name: 'Log in to Account Plugin',
  })
  expect(await within(dialog).findByText('Logged in')).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/42/plugin_login',
    { add: true },
    expect.anything()
  )
  await user.click(within(dialog).getByRole('button', { name: 'Done' }))

  await waitFor(() =>
    expect(
      screen.getAllByRole('button', { name: 'Log in again' })
    ).toHaveLength(2)
  )
  expect(screen.getByText('second@example.com')).toBeVisible()
  expect(
    screen.getByRole('combobox', { name: 'Multi-Key Strategy' })
  ).toHaveTextContent('Random')
  expect(
    screen.queryByRole('button', { name: 'Switch account' })
  ).not.toBeInTheDocument()
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Add account' })).toHaveFocus()
  )
})

test.each([
  {
    channel: 'a multi-key channel',
    multiKey: true,
    items: [firstAccount, secondAccount],
    action: 'Add account',
  },
  {
    channel: 'a channel without a credential',
    multiKey: false,
    items: [],
    action: 'Log in',
  },
])('$channel offers only $action and logs in a new credential', async (row) => {
  pluginOptions = [...plugins, loginPlugin]
  editingChannel = {
    ...editingChannel,
    type: 61,
    setting: '{"task_plugin_key":"acct"}',
    channel_info: {
      ...editingChannel.channel_info,
      is_multi_key: row.multiKey,
      multi_key_size: row.items.length,
    },
  }
  servePluginCredentials(() => row.items)
  const post = vi.spyOn(api, 'post').mockResolvedValue(redirectStart)
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)

  const action = await screen.findByRole('button', { name: row.action })
  await waitFor(() => expect(action).toBeEnabled())
  for (const other of ['Log in', 'Switch account', 'Add account']) {
    if (other === row.action) continue
    expect(
      screen.queryByRole('button', { name: other })
    ).not.toBeInTheDocument()
  }
  await user.click(action)
  expect(
    await screen.findByRole('dialog', { name: 'Log in to Account Plugin' })
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/42/plugin_login',
    { key_index: null },
    expect.anything()
  )
})

test('a login plugin picked while editing waits for the save before logging in', async () => {
  pluginOptions = [...plugins, loginPlugin]
  editingChannel = {
    ...editingChannel,
    type: 61,
    setting: '{"task_plugin_key":"video-a"}',
  }
  const post = vi.spyOn(api, 'post')
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  const providerControl = await screen.findByRole('button', {
    name: 'Change provider',
  })
  await user.click(await within(providerControl).findByText('Video A'))
  await user.click(
    screen.getByRole('option', { name: /^Account Plugin Plugin/ })
  )
  expect(
    screen.getByText(
      'This channel signs in with a provider account. Save the channel, then log in.'
    )
  ).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Log in' })
  ).not.toBeInTheDocument()
  expect(post).not.toHaveBeenCalled()
})

test('a task-only plugin that exports login logs in instead of taking a key', async () => {
  pluginOptions = [...plugins, { ...loginPlugin, task: true, provider: false }]
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(
    await screen.findByRole('option', { name: /^Account Plugin Plugin/ })
  )

  expect(screen.queryByLabelText('API Key *')).not.toBeInTheDocument()
  expect(
    screen.getByText(
      'This channel signs in with a provider account. Save the channel, then log in.'
    )
  ).toBeVisible()
  expect(screen.getByRole('button', { name: 'Save and log in' })).toBeVisible()
})

test('a provider plugin without login keeps the API key input', async () => {
  pluginOptions = [...plugins, { ...loginPlugin, login: false }]
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(
    await screen.findByRole('option', { name: /^Account Plugin Plugin/ })
  )

  expect(screen.getByLabelText('API Key *')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Create Channel' })).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Save and log in' })
  ).not.toBeInTheDocument()
})

test('a provider plugin channel fetches its models through the plugin', async () => {
  pluginOptions = [...plugins, { ...loginPlugin, login: false }]
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: ['acct-upstream'] } })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(
    await screen.findByRole('option', { name: /^Account Plugin Plugin/ })
  )
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'sk-draft' },
  })
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))

  expect(
    await screen.findByRole('checkbox', { name: 'acct-upstream' })
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/fetch_models',
    expect.objectContaining({
      type: 61,
      task_plugin_key: 'acct',
      key: 'sk-draft',
    }),
    expect.anything()
  )
})

test('a login plugin channel fetches models once it is saved', async () => {
  pluginOptions = [...plugins, loginPlugin]
  const user = userEvent.setup()
  const view = render(<ConfigurationHarness />)
  await user.click(
    await screen.findByRole('option', { name: /^Account Plugin Plugin/ })
  )
  expect(
    screen.queryByRole('button', { name: 'Fetch from Upstream' })
  ).not.toBeInTheDocument()
  view.unmount()

  editingChannel = {
    ...editingChannel,
    type: 61,
    setting: '{"task_plugin_key":"acct"}',
  }
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(
    await screen.findByRole('button', { name: 'Fetch from Upstream' })
  )
  expect(
    await screen.findByRole('checkbox', { name: 'upstream-model' })
  ).toBeVisible()
  expect(api.get).toHaveBeenCalledWith(
    '/api/channel/fetch_models/42',
    expect.anything()
  )
})

test('a plugin channel edits the settings its plugin declares, shows its key format and saves only valid settings', async () => {
  pluginOptions = [
    ...plugins,
    {
      key: 'cloud-x',
      name: 'Cloud X',
      icon: 'text:CX',
      baseUrl: 'https://cloud-x.example',
      models: ['custom-model'],
      keyHint: 'AccessKey|SecretKey|Region',
      channelConfig: {
        type: 'object',
        properties: {
          upload_url: {
            type: 'string',
            format: 'url',
            title: 'Upload address',
            default: 'https://upload.cloud-x.example',
          },
        },
      },
    },
  ]
  editingChannel = {
    ...editingChannel,
    type: 61,
    setting: '{"task_plugin_key":"cloud-x"}',
    settings: '{"plugin_config":{"upload_url":"https://saved-upload.example"}}',
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  const settings = await screen.findByRole('group', { name: 'Plugin settings' })
  const address = within(settings).getByRole('textbox', {
    name: 'Upload address',
  })
  expect(address).toHaveValue('https://saved-upload.example')
  expect(screen.getByText('AccessKey|SecretKey|Region')).toBeVisible()

  await user.clear(address)
  await user.type(address, 'upload.example')
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  expect(
    within(settings).getByText(
      'Enter a full address starting with http:// or https://'
    )
  ).toBeVisible()
  expect(put).not.toHaveBeenCalled()

  await user.clear(address)
  await user.type(address, 'https://eu-upload.example')
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { settings: string }
  expect(JSON.parse(payload.settings).plugin_config).toEqual({
    upload_url: 'https://eu-upload.example',
  })
})

test.each([true, false])(
  'a plugin channel offers field pass-through and Responses WebSocket only when its plugin relays them (%s)',
  async (relays) => {
    pluginOptions = [
      ...plugins,
      {
        key: 'relay-x',
        name: 'Relay X',
        icon: 'text:RX',
        baseUrl: 'https://relay-x.example',
        models: ['custom-model'],
        provider: relays,
        responsesWebsocket: relays,
      },
    ]
    editingChannel = {
      ...editingChannel,
      type: 61,
      setting:
        '{"task_plugin_key":"relay-x","responses_websocket_enabled":true}',
      settings: '{"allow_service_tier":true}',
    }
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={editingChannel} />)
    await within(
      await screen.findByRole('button', { name: 'Change provider' })
    ).findByText('Relay X')
    const requestTab = screen.getByRole('tab', { name: /Request & Response/ })
    if (relays) {
      expect(requestTab).toHaveAccessibleName(/Configured/)
    } else {
      expect(requestTab).not.toHaveAccessibleName(/Configured/)
    }

    await user.click(requestTab)
    const websocket = screen.queryByRole('switch', {
      name: 'Enable Responses WebSocket',
    })
    const passthrough = screen.queryByRole('group', {
      name: 'Field passthrough controls',
    })
    if (relays) {
      expect(websocket).toBeChecked()
      expect(passthrough).toBeVisible()
    } else {
      expect(websocket).not.toBeInTheDocument()
      expect(passthrough).not.toBeInTheDocument()
    }
  }
)

test('places the egress node policy above the proxy address field', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={editingChannel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  const egress = document.querySelector('[data-egress-policy]')
  const proxy = screen.getByLabelText('Proxy Address')
  expect(egress).not.toBeNull()
  if (!egress) throw new Error('The egress node policy field is missing')
  expect(egress.contains(proxy)).toBe(false)
  expect(
    egress.compareDocumentPosition(proxy) & Node.DOCUMENT_POSITION_FOLLOWING
  ).toBeTruthy()
})

test('fetch models sends the unsaved egress node policy from the channel form', async () => {
  useAuthStore.getState().auth.setBundle({
    access_token: 'synthetic-browser-access',
    token_type: 'Bearer',
    access_expires_at: 2100000000,
    user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    session: {
      sid: 'sid-egress-draft',
      current: true,
      login_method: 'password',
      ip: '',
      user_agent: '',
      created_at: 1,
      last_active_at: 1,
      expires_at: 2100000000,
    },
  } as never)
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/proxy/egress/endpoints') {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                id: '12',
                kind: 'cluster_node',
                source_key: 'hk-1',
                name: 'hk-1',
                group_ids: [],
                enabled: true,
                online: true,
                eligible: true,
                unavailable_reason: '',
                relay_url: 'https://hk-1.example.invalid',
                exit_ip: null,
                region: 'HK',
                latency_ms: null,
                checked_at: null,
                bound_channel_count: 0,
              },
            ],
            total: 1,
            page: 1,
            page_size: 100,
          },
        },
      }
    }
    if (url === '/api/proxy/egress/groups') {
      return {
        data: {
          success: true,
          data: { items: [], total: 0, page: 1, page_size: 100 },
        },
      }
    }
    return originalGet
      ? originalGet(url, config)
      : Promise.reject(new Error(`Unexpected GET ${url}`))
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: ['gpt-4.1'] },
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: 'OpenAI Built-in #1' }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'draft-key' },
  })
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  await user.click(screen.getByRole('combobox', { name: 'Egress node policy' }))
  await user.click(
    screen.getByRole('option', {
      name: 'Only through selected nodes or groups',
    })
  )
  await user.click(
    screen.getByRole('combobox', { name: 'Egress nodes or region groups' })
  )
  const hk = [...document.querySelectorAll('[role="option"]')].find((item) =>
    item.textContent?.includes('hk-1')
  )
  expect(hk).toBeTruthy()
  await user.click(hk as HTMLElement)
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/fetch_models',
      expect.objectContaining({
        egress_node_mode: 'include',
        egress_node_refs: ['member:12'],
      }),
      expect.anything()
    )
  )
})

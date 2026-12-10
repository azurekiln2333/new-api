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
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Profiler, type ReactNode } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { ModelGroupSelector } from '@/components/model-group-selector'
import { api as httpClient } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import * as api from '../../api'
import { PlaygroundInput } from '../../components/input/playground-input'
import { DEFAULT_PARAMETER_ENABLED, STORAGE_KEYS } from '../../constants'
import { Playground } from '../../index'
import type { Message } from '../../types'
import { usePlaygroundOptions } from '../use-playground-options'
import { usePlaygroundState } from '../use-playground-state'

const clients: QueryClient[] = []
const pointerCapture = Object.getOwnPropertyDescriptor(
  HTMLElement.prototype,
  'setPointerCapture'
)
type ChannelOptionsPage = {
  items: { id: number; name: string }[]
  next_cursor: number | null
  has_more: boolean
}

const channelNavigationApi = vi.hoisted(() => ({
  getPlaygroundChannelOptions:
    vi.fn<
      (
        group: string,
        params: { page_size: number; cursor?: number; keyword?: string },
        signal?: AbortSignal
      ) => Promise<ChannelOptionsPage>
    >(),
  getSelectedPlaygroundChannel:
    vi.fn<
      (
        group: string,
        channelId: number,
        signal?: AbortSignal
      ) => Promise<{ id: number; name: string; models: string[] } | null>
    >(),
}))

vi.mock('../../api', () => ({
  getUserModels: vi.fn(),
  getUserGroups: vi.fn(),
  getPlaygroundChannels: vi.fn(),
  sendChatCompletion: vi.fn(),
  ...channelNavigationApi,
}))
vi.mock('@/lib/handle-server-error', () => ({ handleServerError: vi.fn() }))

beforeEach(() => {
  localStorage.clear()
  vi.clearAllMocks()
  Object.defineProperty(HTMLElement.prototype, 'setPointerCapture', {
    configurable: true,
    value: () => undefined,
  })
  channelNavigationApi.getPlaygroundChannelOptions
    .mockReset()
    .mockResolvedValue({
      items: [{ id: 12, name: 'Scoped channel' }],
      next_cursor: null,
      has_more: false,
    })
  channelNavigationApi.getSelectedPlaygroundChannel
    .mockReset()
    .mockResolvedValue({
      id: 12,
      name: 'Scoped channel',
      models: ['model-b'],
    })
  useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 100 })
  vi.mocked(api.getUserGroups).mockResolvedValue([
    { value: 'default', label: 'Default', ratio: 1 },
  ])
  vi.mocked(api.getUserModels).mockResolvedValue([
    { value: 'model-a', label: 'model-a' },
    { value: 'model-b', label: 'model-b' },
  ])
  vi.mocked(api.getPlaygroundChannels).mockResolvedValue([
    { id: 12, name: 'Scoped channel', models: ['model-b'] },
  ])
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  clients.splice(0).forEach((client) => client.clear())
  localStorage.clear()
  useAuthStore.getState().auth.reset()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  if (pointerCapture) {
    Object.defineProperty(
      HTMLElement.prototype,
      'setPointerCapture',
      pointerCapture
    )
  } else {
    Reflect.deleteProperty(HTMLElement.prototype, 'setPointerCapture')
  }
})

function setup(currentChannel?: number, currentModel = 'model-b') {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  const setModels = vi.fn()
  const updateConfig = vi.fn()
  const setGroups = vi.fn()
  const view = renderHook(
    () =>
      usePlaygroundOptions({
        currentGroup: 'default',
        currentModel,
        currentChannel,
        setModels,
        setGroups,
        updateConfig,
      }),
    {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    }
  )
  return { ...view, client, setModels, updateConfig }
}

test('filters models to the selected channel and preserves a valid selection', async () => {
  const view = setup(12)
  await waitFor(() => expect(view.result.current.canSend).toBe(true))
  expect(view.setModels).toHaveBeenLastCalledWith([
    { value: 'model-b', label: 'model-b' },
  ])
  expect(view.updateConfig).not.toHaveBeenCalled()
  expect(view.result.current.channels).toEqual([])
  expect(
    channelNavigationApi.getPlaygroundChannelOptions
  ).not.toHaveBeenCalled()
})

test('keeps an unavailable explicit pin and blocks sending instead of routing elsewhere', async () => {
  const view = setup(12)
  await waitFor(() => expect(view.result.current.canSend).toBe(true))
  act(() => {
    view.client.setQueryData(
      ['playground-channel-selected', 1, 100, true, 'default', 12],
      null
    )
  })
  await waitFor(() => expect(view.result.current.channelUnavailable).toBe(true))
  expect(view.result.current.canSend).toBe(false)
  expect(view.setModels).toHaveBeenLastCalledWith([])
  expect(view.updateConfig).not.toHaveBeenCalled()
})

test('does not query channel metadata for regular users and rejects forged local selection', async () => {
  useAuthStore.getState().auth.setUser({ id: 2, username: 'user', role: 1 })
  const view = setup(12)
  await waitFor(() => expect(api.getUserModels).toHaveBeenCalled())
  expect(api.getPlaygroundChannels).not.toHaveBeenCalled()
  expect(
    channelNavigationApi.getPlaygroundChannelOptions
  ).not.toHaveBeenCalled()
  expect(
    channelNavigationApi.getSelectedPlaygroundChannel
  ).not.toHaveBeenCalled()
  expect(view.result.current.channels).toBeUndefined()
  expect(view.result.current.channelUnavailable).toBe(true)
  expect(view.result.current.canSend).toBe(false)
  expect(view.updateConfig).not.toHaveBeenCalled()
})

function ChannelSelectionHarness() {
  const state = usePlaygroundState()
  const options = usePlaygroundOptions({
    currentGroup: state.config.group,
    currentModel: state.config.model,
    currentChannel: state.config.channel_id,
    setGroups: state.setGroups,
    setModels: state.setModels,
    updateConfig: state.updateConfig,
  })
  return (
    <ModelGroupSelector
      selectedModel={state.config.model}
      models={options.models}
      onModelChange={(model) => state.updateConfig('model', model)}
      selectedGroup={state.config.group}
      groups={options.groups}
      onGroupChange={(group) => state.updateConfig('group', group)}
      channels={options.channels}
      channelOptions={options.channelOptions}
      selectedChannel={state.config.channel_id}
      onChannelChange={(channel) => state.updateConfig('channel_id', channel)}
    />
  )
}

test('channel navigation shows pending, a retryable error, then real empty data', async () => {
  let rejectChannels!: (error: Error) => void
  channelNavigationApi.getPlaygroundChannelOptions
    .mockImplementationOnce(
      () =>
        new Promise((_resolve, reject) => {
          rejectChannels = reject
        })
    )
    .mockResolvedValueOnce({ items: [], next_cursor: null, has_more: false })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <ChannelSelectionHarness />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await waitFor(() =>
    expect(screen.getByRole('combobox')).toHaveTextContent('Default')
  )
  await user.click(screen.getByRole('combobox'))
  await user.click(screen.getByRole('button', { name: 'Channels' }))
  expect(screen.getByRole('status')).toHaveTextContent('Loading...')
  expect(screen.queryByText('No channels available')).not.toBeInTheDocument()

  await act(async () => {
    rejectChannels(new Error('Failed to load playground channels'))
  })
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Failed to load playground channels'
  )
  expect(screen.queryByRole('status')).not.toBeInTheDocument()
  expect(screen.queryByText('No channels available')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('No channels available')).toBeVisible()
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Channels' })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
})

test('a pending or failed selected read blocks a pin without choosing a fallback', async () => {
  let rejectChannels!: (error: Error) => void
  channelNavigationApi.getSelectedPlaygroundChannel.mockImplementationOnce(
    () =>
      new Promise((_resolve, reject) => {
        rejectChannels = reject
      })
  )
  const view = setup(12)
  expect(view.result.current.models).toEqual([])
  expect(view.result.current.canSend).toBe(false)
  await waitFor(() => expect(rejectChannels).toBeTypeOf('function'))
  await act(async () => {
    rejectChannels(new Error('Failed to load playground channels'))
  })
  await waitFor(() => expect(view.result.current.channelUnavailable).toBe(true))
  expect(view.result.current.canSend).toBe(false)
  expect(view.result.current.models).toEqual([])
  expect(view.updateConfig).not.toHaveBeenCalled()
  expect(
    channelNavigationApi.getPlaygroundChannelOptions
  ).not.toHaveBeenCalled()
})

test('hydrates the current pin for a new group and ignores the cancelled previous-group response', async () => {
  vi.mocked(api.getUserGroups).mockResolvedValue([
    { value: 'default', label: 'Default', ratio: 1 },
    { value: 'auto', label: 'Auto', ratio: 'auto' },
  ])
  let resolveDefault!: (channel: api.PlaygroundChannelOption) => void
  channelNavigationApi.getSelectedPlaygroundChannel.mockImplementation(
    (group) => {
      if (group === 'default') {
        return new Promise((resolve) => {
          resolveDefault = resolve
        })
      }
      return Promise.resolve({
        id: 12,
        name: 'Auto channel',
        models: ['model-a'],
      })
    }
  )
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  const updateConfig = vi.fn()
  const setModels = vi.fn()
  const setGroups = vi.fn()
  const view = renderHook(
    ({ group }) =>
      usePlaygroundOptions({
        currentGroup: group,
        currentModel: 'model-a',
        currentChannel: 12,
        setGroups,
        setModels,
        updateConfig,
      }),
    {
      initialProps: { group: 'default' },
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    }
  )
  await waitFor(() => expect(resolveDefault).toBeTypeOf('function'))
  const defaultSignal =
    channelNavigationApi.getSelectedPlaygroundChannel.mock.calls[0][2]
  expect(defaultSignal).toBeInstanceOf(AbortSignal)
  view.rerender({ group: 'auto' })
  expect(view.result.current.models).toEqual([])
  expect(view.result.current.canSend).toBe(false)
  await waitFor(() => expect(view.result.current.canSend).toBe(true))
  expect(defaultSignal?.aborted).toBe(true)
  expect(
    channelNavigationApi.getSelectedPlaygroundChannel
  ).toHaveBeenLastCalledWith('auto', 12, expect.any(AbortSignal))
  await act(async () => {
    resolveDefault({
      id: 12,
      name: 'Previous group channel',
      models: ['model-b'],
    })
  })
  expect(view.result.current.models).toEqual([
    { label: 'model-a', value: 'model-a' },
  ])
  expect(updateConfig).not.toHaveBeenCalled()
  expect(
    channelNavigationApi.getPlaygroundChannelOptions
  ).not.toHaveBeenCalled()
})

test.each(['account', 'role', 'permission', 'group'] as const)(
  'masks the previous pinned catalog on every committed render during a deferred %s source change',
  async (change) => {
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'admin',
      role: 10,
      permissions: { admin_permissions: { channel: { read: true } } },
    })
    vi.mocked(api.getUserGroups).mockResolvedValue([
      { value: 'default', label: 'Original group', ratio: 1 },
      { value: 'second', label: 'Second', ratio: 1 },
    ])
    channelNavigationApi.getPlaygroundChannelOptions.mockResolvedValue({
      items: [{ id: 12, name: 'Private channel' }],
      next_cursor: null,
      has_more: false,
    })
    channelNavigationApi.getSelectedPlaygroundChannel.mockResolvedValue({
      id: 12,
      name: 'Private channel',
      models: ['private-bound-model'],
    })
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    clients.push(client)
    const commits: string[] = []
    render(
      <QueryClientProvider client={client}>
        <Profiler
          id='channel-catalog'
          onRender={() => commits.push(document.body.textContent ?? '')}
        >
          <ChannelSelectionHarness />
        </Profiler>
      </QueryClientProvider>
    )
    const user = userEvent.setup()
    const trigger = screen.getByRole('combobox')
    await waitFor(() => expect(trigger).toHaveTextContent('Original group'))
    await user.click(trigger)
    await user.click(screen.getByRole('button', { name: 'Channels' }))
    await user.click(
      await screen.findByRole('button', { name: 'Private channel' })
    )
    const privateModel = await screen.findByRole('option', {
      name: 'private-bound-model',
    })
    const popup = privateModel.closest('[data-slot="popover-content"]')
    expect(popup).not.toBeNull()
    await user.click(privateModel)
    await waitFor(() =>
      expect(trigger).toHaveTextContent('private-bound-model')
    )
    await waitFor(() => expect(popup).not.toBeInTheDocument())

    let rejectModels!: (error: Error) => void
    vi.mocked(api.getUserModels).mockImplementation(
      () =>
        new Promise((_resolve, reject) => {
          rejectModels = reject
        })
    )
    let resolveGroups!: (
      groups: Awaited<ReturnType<typeof api.getUserGroups>>
    ) => void
    vi.mocked(api.getUserGroups).mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveGroups = resolve
        })
    )
    const modelCalls = vi.mocked(api.getUserModels).mock.calls.length
    const groupCalls = vi.mocked(api.getUserGroups).mock.calls.length
    const channelCalls =
      channelNavigationApi.getPlaygroundChannelOptions.mock.calls.length
    const selectedCalls =
      channelNavigationApi.getSelectedPlaygroundChannel.mock.calls.length
    if (change === 'group') {
      await user.click(trigger)
      commits.length = 0
      await user.click(screen.getByRole('button', { name: 'Groups' }))
      await user.click(screen.getByRole('button', { name: 'Second' }))
    } else {
      commits.length = 0
      act(() => {
        useAuthStore.getState().auth.setUser({
          id: change === 'account' ? 2 : 1,
          username: 'replacement',
          role: change === 'role' ? 1 : 10,
          permissions: {
            admin_permissions: { channel: { read: change !== 'permission' } },
          },
        })
      })
    }
    await waitFor(() =>
      expect(api.getUserModels).toHaveBeenCalledTimes(modelCalls + 1)
    )
    expect(commits.length).toBeGreaterThan(0)
    for (const text of commits) {
      expect(text).not.toContain('private-bound-model')
      if (change !== 'group') expect(text).not.toContain('Original group')
    }
    expect(trigger).not.toHaveTextContent('private-bound-model')
    expect(screen.queryByText('private-bound-model')).not.toBeInTheDocument()
    expect(api.getUserModels).toHaveBeenLastCalledWith(
      change === 'group' ? 'second' : 'default',
      expect.any(AbortSignal)
    )
    if (change !== 'group') {
      expect(api.getUserGroups).toHaveBeenCalledTimes(groupCalls + 1)
      expect(api.getUserGroups).toHaveBeenLastCalledWith(
        expect.any(AbortSignal)
      )
      await act(async () => {
        resolveGroups([
          { value: 'default', label: 'Replacement group', ratio: 1 },
        ])
      })
    }
    await act(async () => {
      rejectModels(new Error('replacement models unavailable'))
    })
    expect(trigger).not.toHaveTextContent('private-bound-model')
    for (const text of commits) {
      expect(text).not.toContain('private-bound-model')
      if (change !== 'group') expect(text).not.toContain('Original group')
    }
    if (change === 'role' || change === 'permission') {
      expect(
        channelNavigationApi.getPlaygroundChannelOptions
      ).toHaveBeenCalledTimes(channelCalls)
      expect(
        channelNavigationApi.getSelectedPlaygroundChannel
      ).toHaveBeenCalledTimes(selectedCalls)
    }
  }
)

test('aborts model and group reads on identity changes and never renders their late catalogs', async () => {
  let resolveModels!: (
    models: Awaited<ReturnType<typeof api.getUserModels>>
  ) => void
  let resolveGroups!: (
    groups: Awaited<ReturnType<typeof api.getUserGroups>>
  ) => void
  vi.mocked(api.getUserModels).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        resolveModels = resolve
      })
  )
  vi.mocked(api.getUserGroups).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        resolveGroups = resolve
      })
  )
  const view = setup()
  await waitFor(() => expect(resolveModels).toBeTypeOf('function'))
  await waitFor(() => expect(resolveGroups).toBeTypeOf('function'))
  const modelSignal = vi.mocked(api.getUserModels).mock.calls[0][1]
  const groupSignal = vi.mocked(api.getUserGroups).mock.calls[0][0]
  expect(modelSignal).toBeInstanceOf(AbortSignal)
  expect(groupSignal).toBeInstanceOf(AbortSignal)
  act(() =>
    useAuthStore.getState().auth.setUser({ id: 2, username: 'next', role: 1 })
  )
  await waitFor(() =>
    expect(view.result.current.models).toEqual([
      { value: 'model-a', label: 'model-a' },
      { value: 'model-b', label: 'model-b' },
    ])
  )
  await waitFor(() =>
    expect(view.result.current.groups).toEqual([
      { value: 'default', label: 'Default', ratio: 1 },
    ])
  )
  expect(modelSignal?.aborted).toBe(true)
  expect(groupSignal?.aborted).toBe(true)
  await act(async () => {
    resolveModels([{ value: 'old-private-model', label: 'old-private-model' }])
    resolveGroups([
      { value: 'old-private-group', label: 'old-private-group', ratio: 1 },
    ])
  })
  expect(view.result.current.models).not.toContainEqual({
    value: 'old-private-model',
    label: 'old-private-model',
  })
  expect(view.result.current.groups).toEqual([
    { value: 'default', label: 'Default', ratio: 1 },
  ])
})

test('channel API consumes the successful wire envelope and rejects malformed data instead of returning an empty list', async () => {
  const actual = await vi.importActual<typeof api>('../../api')
  const get = vi.spyOn(httpClient, 'get')
  const channels = [{ id: 12, name: 'Scoped channel', models: ['model-b'] }]
  get.mockResolvedValueOnce({ data: { success: true, data: channels } })
  const signal = new AbortController().signal
  await expect(actual.getPlaygroundChannels('auto', signal)).resolves.toEqual(
    channels
  )
  expect(get).toHaveBeenLastCalledWith('/pg/channels', {
    params: { group: 'auto' },
    signal,
  })
  for (const data of [
    { success: false, message: 'Failed to load playground channels' },
    { success: true },
    { success: true, data: null },
    { success: true, data: {} },
  ]) {
    get.mockResolvedValueOnce({ data })
    await expect(actual.getPlaygroundChannels('default')).rejects.toThrow()
  }
  get.mockResolvedValueOnce({ data: { success: true, data: [] } })
  await expect(actual.getPlaygroundChannels('default')).resolves.toEqual([])
})

test('additive channel APIs preserve the bounded wire contract, independent selected hydration and cancellation', async () => {
  const actual = await vi.importActual<Record<string, unknown>>('../../api')
  expect(
    actual.getPlaygroundChannelOptions,
    'bounded candidate reader'
  ).toBeTypeOf('function')
  expect(
    actual.getSelectedPlaygroundChannel,
    'independent selected reader'
  ).toBeTypeOf('function')
  const options = actual.getPlaygroundChannelOptions as (
    group: string,
    params: { page_size: number; cursor?: number; keyword?: string },
    signal: AbortSignal
  ) => Promise<ChannelOptionsPage>
  const selected = actual.getSelectedPlaygroundChannel as (
    group: string,
    channelId: number,
    signal: AbortSignal
  ) => Promise<api.PlaygroundChannelOption | null>
  const get = vi.spyOn(httpClient, 'get')
  const signal = new AbortController().signal
  const continuation = { items: [], next_cursor: 250, has_more: true }
  get.mockResolvedValueOnce({ data: { success: true, data: continuation } })
  await expect(
    options('auto', { page_size: 30, keyword: 'backup' }, signal)
  ).resolves.toEqual(continuation)
  expect(get).toHaveBeenLastCalledWith('/pg/channels/options', {
    params: { group: 'auto', page_size: 30, keyword: 'backup' },
    signal,
  })
  const final = {
    items: [{ id: 12, name: 'Scoped channel' }],
    next_cursor: null,
    has_more: false,
  }
  get.mockResolvedValueOnce({ data: { success: true, data: final } })
  await expect(
    options('auto', { page_size: 30, cursor: 250 }, signal)
  ).resolves.toEqual(final)
  expect(get).toHaveBeenLastCalledWith('/pg/channels/options', {
    params: { group: 'auto', page_size: 30, cursor: 250 },
    signal,
  })
  const channel = { id: 12, name: 'Scoped channel', models: ['model-b'] }
  get.mockResolvedValueOnce({ data: { success: true, data: channel } })
  await expect(selected('auto', 12, signal)).resolves.toEqual(channel)
  expect(get).toHaveBeenLastCalledWith('/pg/channels/selected', {
    params: { group: 'auto', channel_id: 12 },
    signal,
  })
  get.mockResolvedValueOnce({ data: { success: true, data: null } })
  await expect(selected('auto', 12, signal)).resolves.toBeNull()
})

test('additive channel decoders reject malformed successes and nondecreasing cursors rather than accepting partial navigation', async () => {
  const actual = await vi.importActual<Record<string, unknown>>('../../api')
  expect(
    actual.getPlaygroundChannelOptions,
    'bounded candidate reader'
  ).toBeTypeOf('function')
  expect(
    actual.getSelectedPlaygroundChannel,
    'independent selected reader'
  ).toBeTypeOf('function')
  const options = actual.getPlaygroundChannelOptions as (
    group: string,
    params: { page_size: number; cursor: number },
    signal: AbortSignal
  ) => Promise<ChannelOptionsPage>
  const selected = actual.getSelectedPlaygroundChannel as (
    group: string,
    channelId: number,
    signal: AbortSignal
  ) => Promise<api.PlaygroundChannelOption | null>
  const get = vi.spyOn(httpClient, 'get')
  const signal = new AbortController().signal
  for (const data of [
    { success: false, message: 'Channel read rejected' },
    { data: { items: [], next_cursor: null, has_more: false } },
    { success: true },
    { success: true, data: [] },
    {
      success: true,
      data: { items: null, next_cursor: null, has_more: false },
    },
    {
      success: true,
      data: {
        items: [{ id: 0, name: 'Invalid' }],
        next_cursor: null,
        has_more: false,
      },
    },
    {
      success: true,
      data: {
        items: [{ id: 12, name: null }],
        next_cursor: null,
        has_more: false,
      },
    },
    ...[0, -1, 1.5, '12', Number.MAX_SAFE_INTEGER + 1, 250, 251].map(
      (cursor) => ({
        success: true,
        data: { items: [], next_cursor: cursor, has_more: true },
      })
    ),
    { success: true, data: { items: [], next_cursor: null, has_more: true } },
    { success: true, data: { items: [], next_cursor: 12, has_more: false } },
    { success: true, data: { items: [], next_cursor: 12, has_more: 'true' } },
  ]) {
    get.mockResolvedValueOnce({ data })
    await expect(
      options('default', { page_size: 30, cursor: 250 }, signal)
    ).rejects.toThrow()
  }
  for (const data of [
    { success: false, message: 'Selected read rejected' },
    { success: true },
    { success: true, data: [] },
    {
      success: true,
      data: { id: 13, name: 'Wrong channel', models: ['model-b'] },
    },
    { success: true, data: { id: 12, name: 'Invalid models', models: null } },
    { success: true, data: { id: 12, name: 'Invalid model', models: [false] } },
  ]) {
    get.mockResolvedValueOnce({ data })
    await expect(selected('default', 12, signal)).rejects.toThrow()
  }
})

test('forwards cancellation to the user model and group catalog requests', async () => {
  const actual = await vi.importActual<typeof api>('../../api')
  const get = vi.spyOn(httpClient, 'get')
  const signal = new AbortController().signal
  get.mockResolvedValueOnce({ data: { success: true, data: ['model-a'] } })
  await expect(actual.getUserModels('second', signal)).resolves.toEqual([
    { value: 'model-a', label: 'model-a' },
  ])
  expect(get).toHaveBeenLastCalledWith('/api/user/models', {
    params: { group: 'second' },
    signal,
  })
  get.mockResolvedValueOnce({
    data: { success: true, data: { second: { desc: 'Second', ratio: 1 } } },
  })
  await expect(actual.getUserGroups(signal)).resolves.toEqual([
    { value: 'second', label: 'second', desc: 'Second', ratio: 1 },
  ])
  expect(get).toHaveBeenLastCalledWith('/api/user/self/groups', { signal })
})

test('a regular user with channel permissions sees only groups even with cached channel metadata', async () => {
  useAuthStore.getState().auth.setUser({
    id: 2,
    username: 'custom-grant',
    role: 1,
    permissions: { admin_permissions: { channel: { read: true } } },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  client.setQueryData(
    ['playground-channels', 2, 1, false, 'default'],
    [{ id: 99, name: 'Private channel outside group', models: ['model-b'] }]
  )
  for (const [key, data] of [
    [
      ['playground-channel-options', 2, 1, false, 'default', ''],
      {
        pages: [
          {
            items: [{ id: 99, name: 'Private channel outside group' }],
            next_cursor: null,
            has_more: false,
          },
        ],
        pageParams: [undefined],
      },
    ],
    [
      ['playground-channel-selected', 2, 1, false, 'default', 99],
      {
        id: 99,
        name: 'Private channel outside group',
        models: ['private-model'],
      },
    ],
  ] as const) {
    client.setQueryData(key, data)
  }
  render(
    <QueryClientProvider client={client}>
      <ChannelSelectionHarness />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await waitFor(() =>
    expect(screen.getByRole('combobox')).toHaveTextContent('Default')
  )
  await user.click(screen.getByRole('combobox'))
  expect(screen.getByRole('button', { name: 'Default' })).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Channels' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('group', { name: 'Model navigation' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByText(/Private channel|Channel #99/)
  ).not.toBeInTheDocument()
  expect(api.getPlaygroundChannels).not.toHaveBeenCalled()
  expect(
    channelNavigationApi.getPlaygroundChannelOptions
  ).not.toHaveBeenCalled()
  expect(
    channelNavigationApi.getSelectedPlaygroundChannel
  ).not.toHaveBeenCalled()
})

test('removes the selected channel and navigation immediately after an administrator is demoted', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <ChannelSelectionHarness />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  const trigger = screen.getByRole('combobox')
  await user.click(trigger)
  await user.click(await screen.findByRole('button', { name: 'Channels' }))
  await user.click(
    await screen.findByRole('button', { name: 'Scoped channel' })
  )
  await waitFor(() => expect(trigger).toHaveTextContent('Scoped channel'))
  const requestCount =
    channelNavigationApi.getPlaygroundChannelOptions.mock.calls.length
  const selectedCount =
    channelNavigationApi.getSelectedPlaygroundChannel.mock.calls.length

  act(() =>
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'demoted',
      role: 1,
      permissions: { admin_permissions: { channel: { read: true } } },
    })
  )
  expect(trigger).not.toHaveTextContent('Scoped channel')
  expect(
    screen.queryByText(/Scoped channel|Channel #12/)
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Channels' })
  ).not.toBeInTheDocument()
  expect(
    channelNavigationApi.getPlaygroundChannelOptions
  ).toHaveBeenCalledTimes(requestCount)
  expect(
    channelNavigationApi.getSelectedPlaygroundChannel
  ).toHaveBeenCalledTimes(selectedCount)
  await waitFor(() => expect(trigger).toHaveTextContent('Default'))
})

function ChannelNavigationInputHarness() {
  const state = usePlaygroundState()
  const options = usePlaygroundOptions({
    currentGroup: state.config.group,
    currentModel: state.config.model,
    currentChannel: state.config.channel_id,
    setGroups: state.setGroups,
    setModels: state.setModels,
    updateConfig: state.updateConfig,
  })
  return (
    <>
      <output aria-label='Pinned channel'>
        {state.config.channel_id ?? ''}
      </output>
      <output aria-label='Can send'>{String(options.canSend)}</output>
      <PlaygroundInput
        config={state.config}
        parameterEnabled={DEFAULT_PARAMETER_ENABLED}
        onParameterEnabledChange={vi.fn()}
        onConfigChange={state.updateConfig}
        onSubmit={async () => true}
        models={options.models}
        modelValue={state.config.model}
        onModelChange={(model) => state.updateConfig('model', model)}
        groups={options.groups}
        groupValue={state.config.group}
        onGroupChange={(group) => state.updateConfig('group', group)}
        channels={options.channels}
        channelOptions={options.channelOptions}
        channelValue={state.config.channel_id}
        onChannelChange={(channel) => state.updateConfig('channel_id', channel)}
        channelUnavailable={options.channelUnavailable}
        canSend={options.canSend}
        isModelLoading={options.isLoadingModels}
      />
    </>
  )
}

function renderChannelNavigationInput() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  const view = render(
    <QueryClientProvider client={client}>
      <ChannelNavigationInputHarness />
    </QueryClientProvider>
  )
  return { ...view, client }
}

test('closed Playground channel navigation loads no full catalog or candidate page', async () => {
  renderChannelNavigationInput()
  await waitFor(() =>
    expect(screen.getByLabelText('Can send')).toHaveTextContent('true')
  )
  expect(api.getPlaygroundChannels).not.toHaveBeenCalled()
  expect(
    channelNavigationApi.getPlaygroundChannelOptions
  ).not.toHaveBeenCalled()
  expect(
    channelNavigationApi.getSelectedPlaygroundChannel
  ).not.toHaveBeenCalled()
})

test('a numeric Playground pin hydrates while closed without fetching candidates', async () => {
  const view = setup(12)
  await waitFor(() => expect(view.result.current.canSend).toBe(true))
  expect(
    channelNavigationApi.getSelectedPlaygroundChannel
  ).toHaveBeenCalledExactlyOnceWith('default', 12, expect.any(AbortSignal))
  expect(
    channelNavigationApi.getPlaygroundChannelOptions
  ).not.toHaveBeenCalled()
  expect(api.getPlaygroundChannels).not.toHaveBeenCalled()
  expect(view.result.current.models).toEqual([
    { label: 'model-b', value: 'model-b' },
  ])
  expect(view.updateConfig).not.toHaveBeenCalled()
})

test.each(['pending', 'error', 'unavailable'] as const)(
  'an independent %s pin hydration keeps the numeric pin blocked without an Auto fallback',
  async (outcome) => {
    if (outcome === 'pending') {
      channelNavigationApi.getSelectedPlaygroundChannel.mockReturnValue(
        new Promise(() => {})
      )
    } else if (outcome === 'error') {
      channelNavigationApi.getSelectedPlaygroundChannel.mockRejectedValue(
        new Error('Selected channel read failed')
      )
    } else {
      channelNavigationApi.getSelectedPlaygroundChannel.mockResolvedValue(null)
    }
    const view = setup(12)
    await waitFor(() =>
      expect(
        channelNavigationApi.getSelectedPlaygroundChannel
      ).toHaveBeenCalled()
    )
    expect(view.result.current.canSend).toBe(false)
    expect(view.result.current.models).toEqual([])
    expect(view.updateConfig).not.toHaveBeenCalled()
    expect(
      channelNavigationApi.getPlaygroundChannelOptions
    ).not.toHaveBeenCalled()
  }
)

test.each([
  { viewport: 'desktop', width: 1024, triggerIndex: 1 },
  { viewport: 'mobile', width: 375, triggerIndex: 0 },
])(
  '$viewport Playground interaction keeps an empty continuation reachable without the responsive sibling closing it',
  async ({ width, triggerIndex }) => {
    vi.stubGlobal('innerWidth', width)
    channelNavigationApi.getPlaygroundChannelOptions.mockResolvedValueOnce({
      items: [],
      next_cursor: 250,
      has_more: true,
    })
    let completeNextPage!: (page: {
      items: { id: number; name: string }[]
      next_cursor: null
      has_more: boolean
    }) => void
    channelNavigationApi.getPlaygroundChannelOptions.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          completeNextPage = resolve
        })
    )
    renderChannelNavigationInput()
    const user = userEvent.setup()
    await waitFor(() =>
      expect(screen.getByLabelText('Can send')).toHaveTextContent('true')
    )
    const triggers = screen.getAllByRole('combobox')
    expect(triggers).toHaveLength(2)
    await user.click(triggers[triggerIndex])
    await user.click(screen.getByRole('button', { name: 'Channels' }))
    const loadMore = await screen.findByRole('button', { name: 'Load more' })
    expect(screen.queryByText('No channels available')).not.toBeInTheDocument()
    expect(
      channelNavigationApi.getPlaygroundChannelOptions
    ).toHaveBeenCalledExactlyOnceWith(
      'default',
      { page_size: 30 },
      expect.any(AbortSignal)
    )
    await user.click(loadMore)
    await waitFor(() => expect(completeNextPage).toBeTypeOf('function'))
    expect(
      channelNavigationApi.getPlaygroundChannelOptions
    ).toHaveBeenLastCalledWith(
      'default',
      { page_size: 30, cursor: 250 },
      expect.any(AbortSignal)
    )
    expect(loadMore).toBeDisabled()
    await user.click(loadMore)
    expect(
      channelNavigationApi.getPlaygroundChannelOptions
    ).toHaveBeenCalledTimes(2)
    await act(async () =>
      completeNextPage({
        items: [{ id: 12, name: 'Scoped channel' }],
        next_cursor: null,
        has_more: false,
      })
    )
    await user.click(
      await screen.findByRole('button', { name: 'Scoped channel' })
    )
    await waitFor(() =>
      expect(screen.getByLabelText('Pinned channel')).toHaveTextContent('12')
    )
    await waitFor(() =>
      expect(screen.getByLabelText('Can send')).toHaveTextContent('true')
    )
    expect(
      channelNavigationApi.getSelectedPlaygroundChannel
    ).toHaveBeenCalledWith('default', 12, expect.any(AbortSignal))
    expect(
      screen.queryByRole('button', { name: 'Load more' })
    ).not.toBeInTheDocument()
    expect(api.getPlaygroundChannels).not.toHaveBeenCalled()
  }
)

test('a failed selected hydration offers Retry without clearing the pin or reloading keyword candidates', async () => {
  channelNavigationApi.getSelectedPlaygroundChannel
    .mockRejectedValueOnce(new Error('Selected hydration unavailable'))
    .mockResolvedValue({ id: 12, name: 'Scoped channel', models: ['model-b'] })
  const user = userEvent.setup()
  renderChannelNavigationInput()
  await waitFor(() =>
    expect(screen.getByLabelText('Can send')).toHaveTextContent('true')
  )
  await user.click(screen.getAllByRole('combobox')[1])
  await user.click(screen.getByRole('button', { name: 'Channels' }))
  await user.click(
    await screen.findByRole('button', { name: 'Scoped channel' })
  )
  expect(
    await screen.findByText('Selected hydration unavailable')
  ).toBeVisible()
  expect(screen.getByLabelText('Pinned channel')).toHaveTextContent('12')
  expect(screen.getByLabelText('Can send')).toHaveTextContent('false')
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  await waitFor(() =>
    expect(screen.getByLabelText('Can send')).toHaveTextContent('true')
  )
  expect(screen.getByLabelText('Pinned channel')).toHaveTextContent('12')
  expect(
    channelNavigationApi.getSelectedPlaygroundChannel
  ).toHaveBeenCalledTimes(2)
  expect(
    channelNavigationApi.getPlaygroundChannelOptions
  ).toHaveBeenCalledTimes(1)
})

test('Playground channel search waits 300ms and replaces candidates without changing a hydrated pin', async () => {
  renderChannelNavigationInput()
  const user = userEvent.setup()
  await waitFor(() =>
    expect(screen.getByLabelText('Can send')).toHaveTextContent('true')
  )
  await user.click(screen.getAllByRole('combobox')[1])
  await user.click(screen.getByRole('button', { name: 'Channels' }))
  await user.click(
    await screen.findByRole('button', { name: 'Scoped channel' })
  )
  await waitFor(() =>
    expect(screen.getByLabelText('Pinned channel')).toHaveTextContent('12')
  )
  const search = screen.getByRole('textbox', { name: 'Search channels' })
  channelNavigationApi.getPlaygroundChannelOptions.mockResolvedValueOnce({
    items: [{ id: 8, name: 'Backup channel' }],
    next_cursor: null,
    has_more: false,
  })
  vi.useFakeTimers()
  fireEvent.change(search, { target: { value: 'back' } })
  fireEvent.change(search, { target: { value: 'backup' } })
  await act(async () => {
    await vi.advanceTimersByTimeAsync(299)
  })
  expect(
    channelNavigationApi.getPlaygroundChannelOptions
  ).toHaveBeenCalledTimes(1)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1)
  })
  expect(
    channelNavigationApi.getPlaygroundChannelOptions
  ).toHaveBeenCalledTimes(2)
  // Let queued observer renders finish before discarding the fake clock.
  await vi.waitFor(() =>
    expect(screen.getByRole('button', { name: 'Backup channel' })).toBeVisible()
  )
  vi.useRealTimers()
  expect(
    channelNavigationApi.getPlaygroundChannelOptions
  ).toHaveBeenLastCalledWith(
    'default',
    { page_size: 30, keyword: 'backup' },
    expect.any(AbortSignal)
  )
  expect(
    screen.queryByRole('button', { name: 'Scoped channel' })
  ).not.toBeInTheDocument()
  expect(screen.getByLabelText('Pinned channel')).toHaveTextContent('12')
  expect(screen.getByLabelText('Can send')).toHaveTextContent('true')
  expect(
    channelNavigationApi.getSelectedPlaygroundChannel
  ).toHaveBeenCalledTimes(1)
})

test('closing the interacted Playground selector aborts its candidate read without discarding a successful pin', async () => {
  const user = userEvent.setup()
  renderChannelNavigationInput()
  await waitFor(() =>
    expect(screen.getByLabelText('Can send')).toHaveTextContent('true')
  )
  const trigger = screen.getAllByRole('combobox')[1]
  await user.click(trigger)
  await user.click(screen.getByRole('button', { name: 'Channels' }))
  await user.click(
    await screen.findByRole('button', { name: 'Scoped channel' })
  )
  await waitFor(() =>
    expect(screen.getByLabelText('Pinned channel')).toHaveTextContent('12')
  )
  await waitFor(() =>
    expect(screen.getByLabelText('Can send')).toHaveTextContent('true')
  )
  let completeSearch!: (page: ChannelOptionsPage) => void
  channelNavigationApi.getPlaygroundChannelOptions.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        completeSearch = resolve
      })
  )
  await user.type(
    screen.getByRole('textbox', { name: 'Search channels' }),
    'pending'
  )
  await waitFor(() => expect(completeSearch).toBeTypeOf('function'))
  const signal =
    channelNavigationApi.getPlaygroundChannelOptions.mock.calls.at(-1)?.[2]
  expect(signal).toBeInstanceOf(AbortSignal)
  await user.keyboard('{Escape}')
  await waitFor(() => expect(trigger).toHaveAttribute('aria-expanded', 'false'))
  expect(signal?.aborted).toBe(true)
  await act(async () =>
    completeSearch({
      items: [{ id: 8, name: 'Obsolete candidate' }],
      next_cursor: null,
      has_more: false,
    })
  )
  expect(screen.getByLabelText('Pinned channel')).toHaveTextContent('12')
  expect(screen.getByLabelText('Can send')).toHaveTextContent('true')
  expect(
    channelNavigationApi.getSelectedPlaygroundChannel
  ).toHaveBeenCalledTimes(1)
  expect(screen.queryByText('Obsolete candidate')).not.toBeInTheDocument()
})

test('a pending selected hydration is cancelled on identity replacement and cannot restore old privileged models', async () => {
  let completeSelected!: (channel: api.PlaygroundChannelOption) => void
  channelNavigationApi.getSelectedPlaygroundChannel.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        completeSelected = resolve
      })
  )
  const view = setup(12)
  await waitFor(() => expect(completeSelected).toBeTypeOf('function'))
  const signal =
    channelNavigationApi.getSelectedPlaygroundChannel.mock.calls[0][2]
  act(() =>
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'ordinary', role: 1 })
  )
  expect(view.result.current.models).toEqual([])
  expect(view.result.current.channels).toBeUndefined()
  expect(view.result.current.canSend).toBe(false)
  expect(signal?.aborted).toBe(true)
  await act(async () =>
    completeSelected({
      id: 12,
      name: 'Old private channel',
      models: ['old-private-model'],
    })
  )
  expect(view.result.current.models).toEqual([])
  expect(view.result.current.canSend).toBe(false)
  expect(
    channelNavigationApi.getSelectedPlaygroundChannel
  ).toHaveBeenCalledTimes(1)
  expect(view.updateConfig).not.toHaveBeenCalled()
})

test('a hidden Playground pin blocks composer Send, regeneration and edit-submit while preserving explicit selection', async () => {
  vi.mocked(api.sendChatCompletion).mockResolvedValue({
    id: 'reply',
    object: 'chat.completion',
    created: 1,
    model: 'model-b',
    choices: [
      {
        index: 0,
        message: { role: 'assistant', content: 'Reply' },
        finish_reason: 'stop',
      },
    ],
  })
  const history: Message[] = [
    {
      key: 'question',
      from: 'user',
      versions: [{ id: 'q1', content: 'Saved question' }],
    },
    {
      key: 'answer',
      from: 'assistant',
      versions: [{ id: 'a1', content: 'Saved answer' }],
      status: 'complete',
    },
  ]
  localStorage.setItem(
    `${STORAGE_KEYS.CONFIG}:1`,
    JSON.stringify({ version: 1, data: { stream: false, model: 'model-b' } })
  )
  localStorage.setItem(
    `${STORAGE_KEYS.CONVERSATIONS}:1`,
    JSON.stringify({
      version: 1,
      data: {
        conversations: [
          {
            id: 'selection-chat',
            title: 'Selection chat',
            createdAt: 1,
            updatedAt: 1,
          },
        ],
        activeId: 'selection-chat',
      },
    })
  )
  localStorage.setItem(
    `${STORAGE_KEYS.CONVERSATION_MESSAGES}:selection-chat:1`,
    JSON.stringify({ version: 1, data: history })
  )
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={client}>
      <Playground />
    </QueryClientProvider>
  )
  await screen.findByText('Saved answer')
  await user.click(screen.getAllByRole('combobox')[1])
  await user.click(screen.getByRole('button', { name: 'Channels' }))
  await user.click(
    await screen.findByRole('button', { name: 'Scoped channel' })
  )
  await user.click(await screen.findByRole('option', { name: 'model-b' }))
  await waitFor(() =>
    expect(screen.getAllByRole('combobox')[1]).toHaveAttribute(
      'aria-expanded',
      'false'
    )
  )
  await act(async () => {
    client.setQueryData(
      ['playground-channel-selected', 1, 100, true, 'default', 12],
      null
    )
  })
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Selected channel is unavailable'
  )
  expect(screen.getAllByRole('combobox')[1]).toHaveTextContent('Channel #12')
  const composer = screen.getByPlaceholderText('Ask anything')
  await user.type(composer, 'Keep this draft')
  const form = composer.closest('form')
  if (!form) throw new Error('Expected the Playground composer')
  for (const send of screen.getAllByRole('button', { name: /^Send/ })) {
    expect(send).toBeDisabled()
  }
  await act(async () => {
    fireEvent.submit(form)
  })
  await user.click(screen.getAllByRole('button', { name: 'Regenerate' })[0])
  await user.click(screen.getAllByRole('button', { name: 'Edit' })[0])
  const editor = await screen.findByRole('textbox', { name: 'Edit' })
  const editable = editor.querySelector<HTMLElement>('[contenteditable="true"]')
  if (!editable) throw new Error('Expected the message editor content')
  await user.click(editable)
  await user.paste(' edited')
  const editSubmit = await screen.findByRole('button', {
    name: 'Save & Submit',
  })
  await waitFor(() => expect(editSubmit).toBeEnabled())
  await user.click(editSubmit)
  expect(api.sendChatCompletion).not.toHaveBeenCalled()
  expect(composer).toHaveValue('Keep this draft')
  expect(screen.getAllByRole('combobox')[1]).toHaveTextContent('Channel #12')
})

test('a candidate search failure preserves a successful pin and offers Retry rather than falling back', async () => {
  renderChannelNavigationInput()
  const user = userEvent.setup()
  await waitFor(() =>
    expect(screen.getByLabelText('Can send')).toHaveTextContent('true')
  )
  await user.click(screen.getAllByRole('combobox')[1])
  await user.click(screen.getByRole('button', { name: 'Channels' }))
  await user.click(
    await screen.findByRole('button', { name: 'Scoped channel' })
  )
  await waitFor(() =>
    expect(screen.getByLabelText('Pinned channel')).toHaveTextContent('12')
  )
  channelNavigationApi.getPlaygroundChannelOptions.mockRejectedValueOnce(
    new Error('Candidate search unavailable')
  )
  await user.type(
    screen.getByRole('textbox', { name: 'Search channels' }),
    'other'
  )
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Candidate search unavailable'
  )
  expect(screen.getByLabelText('Pinned channel')).toHaveTextContent('12')
  expect(screen.getByLabelText('Can send')).toHaveTextContent('true')
  expect(screen.getByRole('option', { name: 'model-b' })).toBeVisible()
  expect(screen.queryByText('No channels available')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  await waitFor(() =>
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  )
  expect(screen.getByLabelText('Pinned channel')).toHaveTextContent('12')
  expect(
    channelNavigationApi.getSelectedPlaygroundChannel
  ).toHaveBeenCalledTimes(1)
})

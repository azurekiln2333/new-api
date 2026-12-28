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
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { Toaster } from 'sonner'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { ChannelFingerprintSection } from '../channel-fingerprint-section'

const originalAuth = useAuthStore.getState().auth
let client: QueryClient

const CHANNELS = [
  { id: 3, name: 'OpenAI main', models: ['gpt-4o', 'gpt-4.1'] },
  { id: 5, name: 'Anthropic relay', models: ['claude-sonnet-4'] },
]

function settingsData(whitelist: { channel_id: number; model_name: string }[]) {
  return {
    enabled: true,
    interval_hours: 12,
    concurrency: 2,
    whitelist,
  }
}

function mockApis(
  stored: { current: ReturnType<typeof settingsData> },
  putError?: Error
) {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/option/channel_fingerprints') {
      return { data: { success: true, data: stored.current } }
    }
    if (url === '/api/channel/options') {
      const params = (config?.params ?? {}) as {
        ids?: string
        keyword?: string
        include_models?: boolean
      }
      let items = CHANNELS
      if (params.ids) {
        const ids = new Set(params.ids.split(',').map(Number))
        items = CHANNELS.filter((channel) => ids.has(channel.id))
      } else if (params.keyword) {
        const needle = params.keyword.toLowerCase()
        items = CHANNELS.filter(
          (channel) =>
            channel.name.toLowerCase().includes(needle) ||
            String(channel.id).includes(needle)
        )
      }
      const includeModels = params.include_models !== false
      return {
        data: {
          success: true,
          data: {
            items: items.map((channel) => ({
              id: channel.id,
              name: channel.name,
              models: includeModels ? channel.models : [],
            })),
            page: 1,
            page_size: 30,
            has_more: false,
          },
        },
      }
    }
    return { data: { success: true, data: {} } }
  })
  const put = vi.spyOn(api, 'put').mockImplementation(async (url, body) => {
    if (url === '/api/option/channel_fingerprints') {
      if (putError) throw putError
      stored.current = body as typeof stored.current
      return { data: { success: true, data: stored.current } }
    }
    return { data: { success: true, data: {} } }
  })
  return { get, put }
}

async function renderSection() {
  const i18n = createInstance()
  await i18n.init({
    lng: 'en',
    fallbackLng: false,
    resources: { en: { translation: en } },
  })
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <ChannelFingerprintSection />
        <Toaster />
      </QueryClientProvider>
    </I18nextProvider>
  )
}

async function pickChannel(
  user: ReturnType<typeof userEvent.setup>,
  name: string
) {
  await act(async () => {
    await user.click(screen.getByLabelText('Channel'))
  })
  await act(async () => {
    await user.click(
      await screen.findByRole('option', { name: new RegExp(name) })
    )
  })
  // Wait until the selected channel (with its model catalog) has resolved.
  await waitFor(() =>
    expect(screen.getByLabelText('Models')).not.toBeDisabled()
  )
}

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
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
  vi.useRealTimers()
  vi.restoreAllMocks()
  useAuthStore.setState({ auth: originalAuth })
})

it('loads settings, shows whitelist pairs as channel name and model, and saves', async () => {
  const stored = {
    current: settingsData([
      { channel_id: 3, model_name: 'gpt-4o' },
      { channel_id: 5, model_name: 'claude-sonnet-4' },
      // A deleted channel stays listed and removable by id.
      { channel_id: 99, model_name: 'gone-model' },
    ]),
  }
  const { put } = mockApis(stored)
  const user = userEvent.setup()
  await renderSection()
  expect(
    await screen.findByRole('switch', { name: 'Scheduled fingerprint checks' })
  ).toBeChecked()
  expect(
    screen.getByRole('combobox', { name: 'Interval (hours)' })
  ).toHaveTextContent('12')
  expect(
    screen.getByRole('combobox', { name: 'Probe concurrency' })
  ).toHaveTextContent('2')
  expect(await screen.findByText('OpenAI main')).toBeInTheDocument()
  expect(screen.getByText('gpt-4o')).toBeInTheDocument()
  expect(screen.getByText('Anthropic relay')).toBeInTheDocument()
  expect(screen.getByText('claude-sonnet-4')).toBeInTheDocument()
  expect(screen.getByText('Deleted channel #99')).toBeInTheDocument()
  expect(screen.getByText('gone-model')).toBeInTheDocument()

  // Change concurrency from 2 to 1 and save.
  await act(async () => {
    await user.click(
      screen.getByRole('combobox', { name: 'Probe concurrency' })
    )
  })
  await act(async () => {
    await user.click(screen.getByRole('option', { name: '1' }))
  })
  await act(async () => {
    await user.click(
      screen.getByRole('button', { name: 'Save fingerprint settings' })
    )
  })
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/option/channel_fingerprints',
      expect.objectContaining({
        enabled: true,
        interval_hours: 12,
        concurrency: 1,
        whitelist: [
          { channel_id: 3, model_name: 'gpt-4o' },
          { channel_id: 5, model_name: 'claude-sonnet-4' },
          { channel_id: 99, model_name: 'gone-model' },
        ],
      })
    )
  )
})

it('adds pairs through the channel dropdown and model multi-select, then removes one', async () => {
  const stored = { current: settingsData([]) }
  stored.current.enabled = false
  const { put } = mockApis(stored)
  const user = userEvent.setup()
  await renderSection()
  expect(
    await screen.findByRole('switch', { name: 'Scheduled fingerprint checks' })
  ).not.toBeChecked()

  await pickChannel(user, 'OpenAI main')
  // Pick both models of the channel through the multi-select.
  await act(async () => {
    await user.click(screen.getByLabelText('Models'))
  })
  await act(async () => {
    await user.click(await screen.findByRole('option', { name: 'gpt-4o' }))
  })
  await act(async () => {
    await user.click(screen.getByLabelText('Models'))
  })
  await act(async () => {
    await user.click(await screen.findByRole('option', { name: 'gpt-4.1' }))
  })
  const addPairButton = () =>
    screen.getByText('Add pair').closest('button') as HTMLButtonElement
  await act(async () => {
    await user.click(addPairButton())
  })
  expect((await screen.findAllByText('OpenAI main')).length).toBeGreaterThan(0)
  expect(screen.getByText('gpt-4o')).toBeInTheDocument()
  expect(screen.getByText('gpt-4.1')).toBeInTheDocument()

  await act(async () => {
    await user.click(
      screen.getByRole('button', { name: 'Save fingerprint settings' })
    )
  })
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/option/channel_fingerprints',
      expect.objectContaining({
        whitelist: [
          { channel_id: 3, model_name: 'gpt-4o' },
          { channel_id: 3, model_name: 'gpt-4.1' },
        ],
      })
    )
  )

  // Remove the first pair and save again.
  await act(async () => {
    await user.click(screen.getByRole('button', { name: 'Remove pair 1' }))
  })
  expect(screen.queryByText('gpt-4o')).not.toBeInTheDocument()
  await act(async () => {
    await user.click(
      screen.getByRole('button', { name: 'Save fingerprint settings' })
    )
  })
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/option/channel_fingerprints',
      expect.objectContaining({
        whitelist: [{ channel_id: 3, model_name: 'gpt-4.1' }],
      })
    )
  )
})

it('shows the server error message when saving fails', async () => {
  const stored = { current: settingsData([]) }
  stored.current.enabled = false
  mockApis(stored, new Error('interval_hours must be 12 or 24'))
  const user = userEvent.setup()
  await renderSection()
  const enableSwitch = await screen.findByRole('switch', {
    name: 'Scheduled fingerprint checks',
  })
  await act(async () => {
    await user.click(enableSwitch)
  })
  await act(async () => {
    await user.click(
      screen.getByRole('button', { name: 'Save fingerprint settings' })
    )
  })
  expect(
    await screen.findByText(/interval_hours must be 12 or 24/, undefined, {
      timeout: 5000,
    })
  ).toBeInTheDocument()
})

it('rejects pairs already in the whitelist', async () => {
  const stored = {
    current: settingsData([{ channel_id: 3, model_name: 'gpt-4o' }]),
  }
  mockApis(stored)
  const user = userEvent.setup()
  await renderSection()
  expect(await screen.findByText('OpenAI main')).toBeInTheDocument()
  await pickChannel(user, 'OpenAI main')
  await act(async () => {
    await user.click(screen.getByLabelText('Models'))
  })
  await act(async () => {
    await user.click(await screen.findByRole('option', { name: 'gpt-4o' }))
  })
  await act(async () => {
    await user.click(
      screen.getByText('Add pair').closest('button') as HTMLButtonElement
    )
  })
  expect(
    await screen.findByText(/already in the whitelist/)
  ).toBeInTheDocument()
})

it('keeps unsaved form fields when a pair is added, then saves them', async () => {
  const stored = { current: settingsData([]) }
  stored.current.enabled = false
  stored.current.interval_hours = 24
  const { put } = mockApis(stored)
  const user = userEvent.setup()
  await renderSection()
  const enableSwitch = await screen.findByRole('switch', {
    name: 'Scheduled fingerprint checks',
  })
  expect(enableSwitch).not.toBeChecked()

  // Flip the switch and change the interval without saving.
  await act(async () => {
    await user.click(enableSwitch)
  })
  expect(enableSwitch).toBeChecked()
  await act(async () => {
    await user.click(screen.getByRole('combobox', { name: 'Interval (hours)' }))
  })
  await act(async () => {
    await user.click(await screen.findByRole('option', { name: /^12$/ }))
  })
  expect(
    screen.getByRole('combobox', { name: 'Interval (hours)' })
  ).toHaveTextContent('12')

  // Adding a pair flips pairsDirty; the form fields must survive.
  await pickChannel(user, 'OpenAI main')
  await act(async () => {
    await user.click(screen.getByLabelText('Models'))
  })
  await act(async () => {
    await user.click(await screen.findByRole('option', { name: 'gpt-4o' }))
  })
  await act(async () => {
    await user.click(
      screen.getByText('Add pair').closest('button') as HTMLButtonElement
    )
  })
  expect(await screen.findByText('gpt-4o')).toBeInTheDocument()
  expect(enableSwitch).toBeChecked()
  expect(
    screen.getByRole('combobox', { name: 'Interval (hours)' })
  ).toHaveTextContent('12')

  // Saving submits the new switch and interval values, not the server ones.
  await act(async () => {
    await user.click(
      screen.getByRole('button', { name: 'Save fingerprint settings' })
    )
  })
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/option/channel_fingerprints',
      expect.objectContaining({
        enabled: true,
        interval_hours: 12,
        whitelist: [{ channel_id: 3, model_name: 'gpt-4o' }],
      })
    )
  )
})

it('shows #ID for a pair whose channel lookup is still pending', async () => {
  const stored = {
    current: settingsData([{ channel_id: 42, model_name: 'pending-model' }]),
  }
  // Hang the whitelist channel lookup so it never resolves.
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/option/channel_fingerprints') {
      return { data: { success: true, data: stored.current } }
    }
    return new Promise(() => {})
  })
  await renderSection()
  expect(await screen.findByText('#42')).toBeInTheDocument()
  expect(screen.getByText('pending-model')).toBeInTheDocument()
  expect(screen.queryByText(/Deleted channel/)).not.toBeInTheDocument()
})

it('shows #ID for a pair whose channel lookup failed', async () => {
  const stored = {
    current: settingsData([{ channel_id: 42, model_name: 'failed-model' }]),
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/option/channel_fingerprints') {
      return { data: { success: true, data: stored.current } }
    }
    if (url === '/api/channel/options') {
      throw new Error('network down')
    }
    return { data: { success: true, data: {} } }
  })
  await renderSection()
  expect(await screen.findByText('#42')).toBeInTheDocument()
  expect(screen.getByText('failed-model')).toBeInTheDocument()
  expect(screen.queryByText(/Deleted channel/)).not.toBeInTheDocument()
})

it('keeps unsaved whitelist edits when the settings query refetches', async () => {
  const stored = { current: settingsData([]) }
  stored.current.enabled = false
  mockApis(stored)
  const user = userEvent.setup()
  await renderSection()
  expect(
    await screen.findByRole('switch', { name: 'Scheduled fingerprint checks' })
  ).not.toBeChecked()
  await pickChannel(user, 'OpenAI main')
  await act(async () => {
    await user.click(screen.getByLabelText('Models'))
  })
  await act(async () => {
    await user.click(await screen.findByRole('option', { name: 'gpt-4o' }))
  })
  await act(async () => {
    await user.click(
      screen.getByText('Add pair').closest('button') as HTMLButtonElement
    )
  })
  expect(await screen.findByText('gpt-4o')).toBeInTheDocument()

  // A background refetch (e.g. window focus or invalidation) must not drop
  // the unsaved pair.
  await act(async () => {
    await client.invalidateQueries({
      queryKey: ['channel-fingerprint-settings'],
    })
  })
  await waitFor(() => expect(screen.getByText('gpt-4o')).toBeInTheDocument())
  expect(screen.getByText('OpenAI main')).toBeInTheDocument()
})

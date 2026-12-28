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

it('loads and saves fingerprint schedule settings', async () => {
  let stored = {
    enabled: true,
    interval_hours: 12,
    concurrency: 2,
    whitelist: [
      { channel_id: 3, model_name: 'gpt-4o' },
      { channel_id: 5, model_name: 'gpt-4.1' },
    ],
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/option/channel_fingerprints') {
      return { data: { success: true, data: stored } }
    }
    return { data: { success: true, data: {} } }
  })
  const put = vi.spyOn(api, 'put').mockImplementation(async (url, body) => {
    if (url === '/api/option/channel_fingerprints') {
      stored = body as typeof stored
      return { data: { success: true, data: stored } }
    }
    return { data: { success: true, data: {} } }
  })
  await renderSection()
  expect(
    await screen.findByRole('switch', { name: 'Scheduled fingerprint checks' })
  ).toBeChecked()
  // Select trigger shows the current value as its displayed text.
  const intervalTrigger = screen.getByRole('combobox', {
    name: 'Interval (hours)',
  })
  expect(intervalTrigger).toHaveTextContent('12')
  const concurrencyTrigger = screen.getByRole('combobox', {
    name: 'Concurrency',
  })
  expect(concurrencyTrigger).toHaveTextContent('2')
  expect(screen.getByDisplayValue('3')).toBeInTheDocument()
  expect(screen.getByDisplayValue('gpt-4o')).toBeInTheDocument()
  expect(screen.getByDisplayValue('5')).toBeInTheDocument()
  expect(screen.getByDisplayValue('gpt-4.1')).toBeInTheDocument()

  // Change concurrency from 2 to 1 and save.
  const user = userEvent.setup()
  await act(async () => {
    await user.click(concurrencyTrigger)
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
          { channel_id: 5, model_name: 'gpt-4.1' },
        ],
      })
    )
  )
})

it('adds and removes whitelist pairs', async () => {
  let stored = {
    enabled: false,
    interval_hours: 24,
    concurrency: 1,
    whitelist: [],
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/option/channel_fingerprints') {
      return { data: { success: true, data: stored } }
    }
    return { data: { success: true, data: {} } }
  })
  const put = vi.spyOn(api, 'put').mockImplementation(async (url, body) => {
    if (url === '/api/option/channel_fingerprints') {
      stored = body as typeof stored
      return { data: { success: true, data: stored } }
    }
    return { data: { success: true, data: {} } }
  })
  await renderSection()
  expect(
    await screen.findByRole('switch', { name: 'Scheduled fingerprint checks' })
  ).not.toBeChecked()

  const channelInput = screen.getByPlaceholderText('Channel ID')
  const modelInput = screen.getByPlaceholderText('Model name')
  await userEvent.setup().type(channelInput, '7')
  await userEvent.setup().type(modelInput, 'claude-sonnet-4')
  await act(async () => {
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Add pair' }))
  })
  expect(screen.getByDisplayValue('7')).toBeInTheDocument()
  expect(screen.getByDisplayValue('claude-sonnet-4')).toBeInTheDocument()

  // Save and confirm the whitelist was sent.
  await act(async () => {
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Save fingerprint settings' }))
  })
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/option/channel_fingerprints',
      expect.objectContaining({
        whitelist: [{ channel_id: 7, model_name: 'claude-sonnet-4' }],
      })
    )
  )

  // Remove the pair.
  await act(async () => {
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Remove pair 1' }))
  })
  expect(screen.queryByDisplayValue('claude-sonnet-4')).not.toBeInTheDocument()
})

it('shows the server error message when saving fails', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/option/channel_fingerprints') {
      return {
        data: {
          success: true,
          data: {
            enabled: false,
            interval_hours: 24,
            concurrency: 1,
            whitelist: [],
          },
        },
      }
    }
    return { data: { success: true, data: {} } }
  })
  vi.spyOn(api, 'put').mockRejectedValue(
    new Error('interval_hours must be 12 or 24')
  )
  await renderSection()
  const enableSwitch = await screen.findByRole('switch', {
    name: 'Scheduled fingerprint checks',
  })
  // Change something so the save button actually submits.
  await act(async () => {
    await userEvent.setup().click(enableSwitch)
  })
  await act(async () => {
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Save fingerprint settings' }))
  })
  expect(
    await screen.findByText(/interval_hours must be 12 or 24/, undefined, {
      timeout: 5000,
    })
  ).toBeInTheDocument()
})

it('rejects duplicate whitelist pairs before saving', async () => {
  let stored = {
    enabled: false,
    interval_hours: 24,
    concurrency: 1,
    whitelist: [{ channel_id: 3, model_name: 'gpt-4o' }],
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/option/channel_fingerprints') {
      return { data: { success: true, data: stored } }
    }
    return { data: { success: true, data: {} } }
  })
  vi.spyOn(api, 'put').mockImplementation(async (url, body) => {
    if (url === '/api/option/channel_fingerprints') {
      stored = body as typeof stored
      return { data: { success: true, data: stored } }
    }
    return { data: { success: true, data: {} } }
  })
  await renderSection()
  expect(await screen.findByDisplayValue('gpt-4o')).toBeInTheDocument()
  const channelInput = screen.getByPlaceholderText('Channel ID')
  const modelInput = screen.getByPlaceholderText('Model name')
  await userEvent.setup().type(channelInput, '3')
  await userEvent.setup().type(modelInput, 'gpt-4o')
  await act(async () => {
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Add pair' }))
  })
  expect(
    await screen.findByText(/already in the whitelist/)
  ).toBeInTheDocument()
})

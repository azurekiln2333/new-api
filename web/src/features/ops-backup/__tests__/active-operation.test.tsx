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
import { act, cleanup, render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { OpsBackupPage } from '../index'

const originalAuth = useAuthStore.getState().auth
let client: QueryClient

function backupList(activeOperation: unknown) {
  return {
    items: [],
    retention_days: 30,
    default_retention_days: 30,
    retention_max_days: 3650,
    active_operation: activeOperation,
    key_configured: true,
  }
}

async function renderPage() {
  const i18n = createInstance()
  await i18n.init({
    lng: 'en',
    fallbackLng: false,
    resources: { en: { translation: en } },
  })
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <OpsBackupPage />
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

it.each([
  { reason: 'backup_create', label: 'A backup is being created' },
  { reason: 'backup_restore', label: 'A backup is being restored' },
  { reason: 'backup_cleanup', label: 'Expired backups are being cleaned up' },
])(
  'shows a readable sentence instead of the raw reason code: $reason',
  async ({ reason, label }) => {
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/ops-backup/') {
        return {
          data: {
            success: true,
            data: backupList({
              id: 'op-1',
              owner: 'root',
              reason,
              expires_at: 0,
            }),
          },
        }
      }
      return { data: { success: true, data: {} } }
    })
    await renderPage()
    expect(
      await screen.findByText(
        new RegExp(label.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'))
      )
    ).toBeInTheDocument()
    expect(
      screen.queryByText(new RegExp(`running: ${reason}`))
    ).not.toBeInTheDocument()
  }
)

it('polls every 5 seconds while a maintenance operation runs and stops after it ends', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  let active = true
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/ops-backup/') {
      return {
        data: {
          success: true,
          data: backupList(
            active
              ? {
                  id: 'op-1',
                  owner: 'root',
                  reason: 'backup_create',
                  expires_at: 0,
                }
              : null
          ),
        },
      }
    }
    return { data: { success: true, data: {} } }
  })
  await renderPage()
  expect(
    await screen.findByText(/A backup is being created/)
  ).toBeInTheDocument()
  const callsAfterLoad = get.mock.calls.filter(
    ([url]) => url === '/api/ops-backup/'
  ).length
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000)
  })
  const callsAfterOneCycle = get.mock.calls.filter(
    ([url]) => url === '/api/ops-backup/'
  ).length
  expect(callsAfterOneCycle).toBeGreaterThan(callsAfterLoad)

  // Operation ends; the next cycle returns no active_operation and polling stops.
  active = false
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5000)
  })
  const callsWhenIdle = get.mock.calls.filter(
    ([url]) => url === '/api/ops-backup/'
  ).length
  expect(callsWhenIdle).toBeGreaterThan(callsAfterOneCycle)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(15000)
  })
  expect(
    get.mock.calls.filter(([url]) => url === '/api/ops-backup/').length
  ).toBe(callsWhenIdle)
})

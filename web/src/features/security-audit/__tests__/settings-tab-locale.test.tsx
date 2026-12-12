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
import i18next from 'i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { AuditSettingsTab } from '../components/audit-settings-tab'

const clients: QueryClient[] = []

const chainVerified = {
  supported: true,
  verifiable: true,
  partial: false,
  verified_rows: 1234567,
  total_rows: 1234567,
  generation: 4,
}

function mockSettings() {
  return vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        retention_days: 30,
        retention_min_days: 0,
        retention_max_days: 36500,
        record_ip_enabled: true,
        chain: chainVerified,
      },
    },
  })
}

function renderTab() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <AuditSettingsTab />
    </QueryClientProvider>
  )
}

async function setInterfaceLanguage(language: string) {
  if (!i18next.hasResourceBundle(language, 'translation')) {
    i18next.addResourceBundle(language, 'translation', {
      settingsTestLanguage: language,
    })
  }
  await act(() => i18next.changeLanguage(language))
}

beforeEach(() => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
})

afterEach(async () => {
  cleanup()
  for (const client of clients) client.clear()
  clients.length = 0
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  await act(() => i18next.changeLanguage('en'))
})

describe('settings tab number formatting', () => {
  it('uses the correct grouping for every interface language and runtime fallback', async () => {
    mockSettings()
    renderTab()
    const fallback = new Intl.NumberFormat(undefined, {
      maximumFractionDigits: 2,
    }).format(1234567)
    for (const language of [
      'en',
      'zhCN',
      'zhTW',
      'fr',
      'ru',
      'ja',
      'vi',
      'invalid_locale',
    ]) {
      await setInterfaceLanguage(language)
      const expectedLocale = toIntlLocale(
        i18next.resolvedLanguage || i18next.language
      )
      const expected = expectedLocale
        ? new Intl.NumberFormat(expectedLocale, {
            maximumFractionDigits: 2,
          }).format(1234567)
        : fallback
      // Read raw text so French narrow spaces and Russian non-breaking spaces
      // prove the selected locale instead of being normalized by the query.
      await waitFor(() => {
        const label = screen.getByText('Verified rows')
        expect(label.parentElement?.textContent).toContain(
          `${expected} / ${expected}`
        )
      })
    }
    await setInterfaceLanguage('en')
    expect(await screen.findByText('1,234,567 / 1,234,567')).toBeVisible()
  })
})

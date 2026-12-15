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
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { KeyUsage } from '@/features/key-usage'
import en from '@/i18n/locales/en.json'
import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

const i18n = createInstance()
const clients: QueryClient[] = []

const completeCoverage = {
  complete: true,
  coverage: 'complete' as const,
  historical_coverage: 'complete' as const,
  live_coverage: 'complete' as const,
  legacy_baseline_included: true,
  start_timestamp: 1,
  end_timestamp: 2,
}

const partialCoverage = {
  ...completeCoverage,
  complete: false,
  coverage: 'partial' as const,
}

function windowFixture(overrides: Record<string, unknown> = {}) {
  return {
    consume_count: 12,
    quota: 500000,
    refund_quota: 0,
    prompt_tokens: 1200,
    completion_tokens: 340,
    coverage: completeCoverage,
    ...overrides,
  }
}

function usageFixture(overrides: Record<string, unknown> = {}) {
  return {
    remaining_quota: 1000000,
    used_quota: 250000,
    unlimited: false,
    expires_at: 1893456000,
    status: 'enabled',
    quota_source: 'database',
    as_of: 1767225600,
    usage: { '24h': windowFixture(), '7d': windowFixture() },
    recent_logs: [
      {
        created_at: 1767220000,
        type: 2,
        quota: 1000,
        prompt_tokens: 20,
        completion_tokens: 10,
        use_time: 1.5,
        is_stream: true,
      },
    ],
    ...overrides,
  }
}

function renderKeyUsage(turnstile = false) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  client.setQueryData(STATUS_QUERY_KEY, {
    turnstile_check: turnstile,
    turnstile_site_key: turnstile ? 'site-key' : '',
  })
  render(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18n}>
        <KeyUsage />
      </I18nextProvider>
    </QueryClientProvider>
  )
  return client
}

async function submitKey(key: string) {
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('API key'), key)
  await user.click(screen.getByRole('button', { name: 'Look up usage' }))
  return user
}

beforeEach(async () => {
  localStorage.clear()
  useAuthStore.getState().auth.setUser(null)
  await i18n.use(initReactI18next).init({
    lng: 'en',
    fallbackLng: false,
    nsSeparator: false,
    resources: { en },
    interpolation: { escapeValue: false },
  })
})

afterEach(() => {
  clients.forEach((client) => client.clear())
  clients.length = 0
  localStorage.clear()
  useAuthStore.getState().auth.setUser(null)
  vi.restoreAllMocks()
})

it('submits the key in the request body only and never in the URL', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ status: 200, data: { success: true, data: usageFixture() } })
  renderKeyUsage()

  await submitKey('sk-abcdefghijklmnop1234')

  expect(post).toHaveBeenCalledTimes(1)
  const [url, body] = post.mock.calls[0]
  expect(url).toBe('/api/key-usage/lookup')
  expect(body).toEqual({ api_key: 'sk-abcdefghijklmnop1234' })
  expect(String(url)).not.toContain('abcdefghijklmnop')
  expect(window.location.search).toBe('')
})

it('does not enter the dashboard session refresh or error-toast path for a public 401', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({ status: 401, data: { success: false } })
  const get = vi.spyOn(api, 'get')
  renderKeyUsage()

  await submitKey('sk-abcdefghijklmnop1234')

  expect(
    await screen.findByText(
      'This key is unavailable. Check the key value, expiration, status and allowed IP addresses.'
    )
  ).toBeVisible()
  const [, , config] = vi.mocked(api.post).mock.calls[0]
  expect(config).toMatchObject({
    skipAuthRefresh: true,
    skipErrorHandler: true,
  })
  expect(get.mock.calls.some(([url]) => url === '/api/user/auth/refresh')).toBe(
    false
  )
  expect(useAuthStore.getState().auth.user).toBeNull()
})

it('renders quota, status, expiration, both windows and recent numeric rows', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    status: 200,
    data: { success: true, data: usageFixture() },
  })
  renderKeyUsage()

  await submitKey('sk-abcdefghijklmnop1234')

  const dayWindow = await screen.findByLabelText('Usage for 24h')
  const weekWindow = screen.getByLabelText('Usage for 7d')
  for (const window of [dayWindow, weekWindow]) {
    expect(within(window).getByText('Requests')).toBeVisible()
    expect(within(window).getByText('12')).toBeVisible()
    expect(
      within(window).getByText('Totals include verified retained history.')
    ).toBeVisible()
  }
  expect(screen.queryByText('Exhausted', { exact: true })).toBeNull()
  expect(screen.getByText('Database', { exact: true })).toBeVisible()
  expect(screen.getByText('Consume', { exact: true })).toBeVisible()
  expect(screen.getByText('Yes', { exact: true })).toBeVisible()
})

it('keeps a partial window distinct instead of certifying a complete total', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    status: 200,
    data: {
      success: true,
      data: usageFixture({
        usage: {
          '24h': windowFixture({ coverage: partialCoverage }),
          '7d': windowFixture({ coverage: partialCoverage }),
        },
      }),
    },
  })
  renderKeyUsage()

  await submitKey('sk-abcdefghijklmnop1234')

  const dayWindow = await screen.findByLabelText('Usage for 24h')
  expect(
    within(dayWindow).getByText(
      'Totals are partial and may not include all usage.'
    )
  ).toBeVisible()
  expect(
    within(dayWindow).queryByText('Totals include verified retained history.')
  ).toBeNull()
})

it('states the disabled page when the administrator turns the lookup off', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({ status: 404, data: undefined })
  renderKeyUsage()

  await submitKey('sk-abcdefghijklmnop1234')

  expect(
    await screen.findByText('Public key usage lookup is disabled.')
  ).toBeVisible()
})

it('reports a rate limit without echoing the submitted key', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    status: 429,
    data: { success: false },
    headers: { 'retry-after': '42' },
  })
  renderKeyUsage()

  await submitKey('sk-abcdefghijklmnop1234')

  expect(await screen.findByText('Too many requests')).toBeVisible()
  expect(document.body.textContent).not.toContain('abcdefghijklmnop')
})

it('rejects a malformed payload instead of rendering a fabricated zero', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    status: 200,
    data: {
      success: true,
      data: usageFixture({ remaining_quota: 'unknown' }),
    },
  })
  renderKeyUsage()

  await submitKey('sk-abcdefghijklmnop1234')

  expect(await screen.findByText('Operation failed')).toBeVisible()
  expect(screen.queryByLabelText('Usage for 24h')).toBeNull()
})

it('never writes the submitted key to storage', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    status: 200,
    data: { success: true, data: usageFixture() },
  })
  renderKeyUsage()

  await submitKey('sk-abcdefghijklmnop1234')
  await screen.findByLabelText('Usage for 24h')

  for (let index = 0; index < localStorage.length; index += 1) {
    const name = localStorage.key(index)
    expect(name === null ? '' : localStorage.getItem(name) ?? '').not.toContain(
      'abcdefghijklmnop'
    )
  }
  expect(document.body.innerHTML).not.toContain('abcdefghijklmnop')
})

it('requires the security check before an enabled Turnstile site allows a lookup', async () => {
  const post = vi.spyOn(api, 'post')
  renderKeyUsage(true)

  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Look up usage' })).toBeDisabled()
  )
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('API key'), 'sk-abcdefghijklmnop1234')
  expect(screen.getByRole('button', { name: 'Look up usage' })).toBeDisabled()
  expect(post).not.toHaveBeenCalled()
})

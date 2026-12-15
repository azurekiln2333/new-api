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
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { formatNumber, parseQuotaFromDollars } from '@/lib/format'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { CheckinSettingsSection } from '../checkin-settings-section'

// The fixture pins the default display settings (500,000 quota units = 1 USD),
// so the same amounts render in every environment.
const MIN_QUOTA = 1000
const MAX_QUOTA = 10000
const SAVE_LABEL = 'Save check-in settings'

function Fixture(props: { minQuota?: number; maxQuota?: number }) {
  const [container, setContainer] = useState<HTMLDivElement | null>(null)
  return (
    <>
      <div ref={setContainer} />
      <SettingsPageProvider actionsContainer={container}>
        <CheckinSettingsSection
          defaultValues={{
            enabled: true,
            minQuota: props.minQuota ?? MIN_QUOTA,
            maxQuota: props.maxQuota ?? MAX_QUOTA,
          }}
        />
      </SettingsPageProvider>
    </>
  )
}

async function renderSettings(
  props: { minQuota?: number; maxQuota?: number } = {}
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  const router = createRouter({
    routeTree: createRootRoute({ component: () => <Fixture {...props} /> }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return screen.findByRole('spinbutton', { name: 'Minimum check-in reward' })
}

function equivalentHint(label: string, quota: number) {
  return `${label}, in USD. Equivalent to ${formatNumber(quota)}.`
}

beforeEach(() => {
  useSystemConfigStore
    .getState()
    .setConfig({ currency: DEFAULT_CURRENCY_CONFIG })
  vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
})

test('the reward range edits a balance amount, not raw quota', async () => {
  const min = await renderSettings()
  const max = screen.getByRole('spinbutton', {
    name: 'Maximum check-in reward',
  })
  // 1,000 / 500,000 = 0.002 and 10,000 / 500,000 = 0.02 in balance units.
  expect(min).toHaveValue(0.002)
  expect(max).toHaveValue(0.02)
  expect(
    screen.getByText(
      equivalentHint('Smallest random reward per check-in', MIN_QUOTA)
    )
  ).toBeVisible()
  expect(
    screen.getByText(
      equivalentHint('Largest random reward per check-in', MAX_QUOTA)
    )
  ).toBeVisible()
})

test('an edited minimum is saved as quota', async () => {
  const user = userEvent.setup()
  const min = await renderSettings()
  await user.clear(min)
  await user.type(min, '0.004')
  expect(min).toHaveValue(0.004)
  expect(
    screen.getByText(
      equivalentHint(
        'Smallest random reward per check-in',
        parseQuotaFromDollars(0.004)
      )
    )
  ).toBeVisible()
  await user.click(screen.getByRole('button', { name: SAVE_LABEL }))
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
      options: [
        {
          key: 'checkin_setting.min_quota',
          value: String(parseQuotaFromDollars(0.004)),
        },
      ],
    })
  )
  // 0.004 USD is 2,000 quota units, never the raw 0.004 the input shows.
  expect(parseQuotaFromDollars(0.004)).toBe(2000)
})

test('an edited maximum is saved as quota as well', async () => {
  const user = userEvent.setup()
  await renderSettings()
  const max = screen.getByRole('spinbutton', {
    name: 'Maximum check-in reward',
  })
  await user.clear(max)
  await user.type(max, '0.1')
  expect(
    screen.getByText(
      equivalentHint(
        'Largest random reward per check-in',
        parseQuotaFromDollars(0.1)
      )
    )
  ).toBeVisible()
  await user.click(screen.getByRole('button', { name: SAVE_LABEL }))
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
      options: [
        {
          key: 'checkin_setting.max_quota',
          value: String(parseQuotaFromDollars(0.1)),
        },
      ],
    })
  )
  expect(parseQuotaFromDollars(0.1)).toBe(50_000)
})

test('a minimum above the maximum is rejected before saving', async () => {
  const user = userEvent.setup()
  const min = await renderSettings()
  await user.clear(min)
  await user.type(min, '1')
  await user.click(screen.getByRole('button', { name: SAVE_LABEL }))
  expect(
    await screen.findByText('The minimum must not exceed the maximum')
  ).toBeVisible()
  expect(min).toHaveAttribute('aria-invalid', 'true')
  expect(api.put).not.toHaveBeenCalled()
})

test('an unchanged amount saves nothing', async () => {
  const user = userEvent.setup()
  const min = await renderSettings()
  await user.click(min)
  await user.tab()
  await user.click(screen.getByRole('button', { name: SAVE_LABEL }))
  await waitFor(() => expect(api.put).not.toHaveBeenCalled())
})

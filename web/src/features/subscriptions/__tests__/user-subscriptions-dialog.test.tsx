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
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { Toaster, toast } from 'sonner'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { UserSubscriptionsDialog } from '../components/dialogs/user-subscriptions-dialog'
import type { PlanRecord } from '../types'

const plans: PlanRecord[] = [
  {
    plan: {
      id: 3,
      title: 'Pro',
      price_amount: 12.5,
      currency: 'USD',
      duration_unit: 'month',
      duration_value: 1,
      quota_reset_period: 'never',
      enabled: true,
      sort_order: 0,
      allow_balance_pay: false,
      allow_wallet_overflow: true,
      max_purchase_per_user: 0,
      total_amount: 1000,
    },
  },
  {
    plan: {
      id: 4,
      title: 'Team',
      price_amount: 20.75,
      currency: 'USD',
      duration_unit: 'month',
      duration_value: 1,
      quota_reset_period: 'never',
      enabled: true,
      sort_order: 1,
      allow_balance_pay: true,
      allow_wallet_overflow: true,
      max_purchase_per_user: 0,
      total_amount: 2000,
    },
  },
]

let savedConfig: ReturnType<typeof useSystemConfigStore.getState>['config']
let savedStorage: string | null

beforeEach(() => {
  savedStorage = localStorage.getItem('system-config-storage')
  savedConfig = useSystemConfigStore.getState().config
  useSystemConfigStore.getState().setConfig({
    currency: { ...DEFAULT_CURRENCY_CONFIG },
  })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/subscription/admin/plans') {
      return { data: { success: true, data: plans } }
    }
    if (url === '/api/subscription/admin/users/7/subscriptions') {
      return { data: { success: true, data: [] } }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
})

afterEach(() => {
  toast.dismiss()
  cleanup()
  useSystemConfigStore.getState().setConfig(savedConfig)
  if (savedStorage === null) localStorage.removeItem('system-config-storage')
  else localStorage.setItem('system-config-storage', savedStorage)
  vi.restoreAllMocks()
})

function renderDialog() {
  return render(
    <UserSubscriptionsDialog
      open
      onOpenChange={() => undefined}
      user={{ id: 7, username: 'alice' }}
    />
  )
}

async function choosePlan(
  user: ReturnType<typeof userEvent.setup>,
  title: string
): Promise<void> {
  const picker = screen.getByRole('combobox', {
    name: 'Select subscription plan',
  })
  await waitFor(() => expect(picker).toBeEnabled())
  await user.click(picker)
  await user.click(
    await screen.findByRole('option', { name: new RegExp(title) })
  )
}

test.each([false, true])(
  'granting a subscription with deduction=%s sends only the explicit admin choice',
  async (deductBalance) => {
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true },
    })
    const user = userEvent.setup()
    renderDialog()
    const toggle = screen.getByRole('switch', {
      name: 'Deduct from user balance',
    })
    expect(toggle).not.toBeChecked()
    expect(
      screen.getByRole('button', { name: 'Add subscription' })
    ).toBeDisabled()
    expect(screen.queryByText(/^Will charge/)).toBeNull()
    await choosePlan(user, 'Pro')

    // Admin deduction is available even when self-service balance pay is off.
    expect(toggle).toBeEnabled()
    if (deductBalance) {
      toggle.focus()
      await user.keyboard('[Space]')
      expect(toggle).toBeChecked()
      expect(screen.getByText('Will charge $12.5')).toBeVisible()
    } else {
      await user.click(toggle)
      await user.click(toggle)
      expect(screen.queryByText(/^Will charge/)).toBeNull()
    }
    await user.click(screen.getByRole('button', { name: 'Add subscription' }))

    await waitFor(() => expect(post).toHaveBeenCalledOnce())
    const expectedBody = deductBalance
      ? { plan_id: 3, deduct_balance: true }
      : { plan_id: 3 }
    expect(post).toHaveBeenCalledWith(
      '/api/subscription/admin/users/7/subscriptions',
      expectedBody
    )
    await waitFor(() => expect(screen.getByRole('combobox')).toHaveValue(''))
  }
)

test('the charge preview follows the selected plan and reopening resets deduction', async () => {
  const user = userEvent.setup()
  const view = renderDialog()
  await choosePlan(user, 'Pro')
  await user.click(
    screen.getByRole('switch', { name: 'Deduct from user balance' })
  )
  expect(screen.getByText('Will charge $12.5')).toBeVisible()
  await choosePlan(user, 'Team')
  expect(screen.getByText('Will charge $20.75')).toBeVisible()
  expect(screen.queryByText('Will charge $12.5')).toBeNull()

  view.rerender(
    <UserSubscriptionsDialog
      open={false}
      onOpenChange={() => undefined}
      user={{ id: 7, username: 'alice' }}
    />
  )
  view.rerender(
    <UserSubscriptionsDialog
      open
      onOpenChange={() => undefined}
      user={{ id: 7, username: 'alice' }}
    />
  )
  expect(
    await screen.findByRole('switch', { name: 'Deduct from user balance' })
  ).not.toBeChecked()
  expect(screen.queryByText(/^Will charge/)).toBeNull()
  expect(screen.getByRole('combobox')).toHaveValue('')
})

test('the charge preview follows language changes without clearing the selected plan or deduction', async () => {
  const language = createInstance()
  const languages = [
    'en',
    'zhCN',
    'zhTW',
    'fr',
    'ru',
    'ja',
    'vi',
    'invalid_locale',
  ]
  await language.init({
    lng: 'en',
    fallbackLng: false,
    resources: Object.fromEntries(
      languages.map((code) => [
        code,
        {
          translation: {
            'Deduct from user balance': 'Deduct from user balance',
          },
        },
      ])
    ),
  })
  const user = userEvent.setup()
  render(
    <I18nextProvider i18n={language}>
      <UserSubscriptionsDialog
        open
        onOpenChange={() => undefined}
        user={{ id: 7, username: 'alice' }}
      />
    </I18nextProvider>
  )
  await choosePlan(user, 'Pro')
  const toggle = screen.getByRole('switch', {
    name: 'Deduct from user balance',
  })
  await user.click(toggle)

  for (const code of languages) {
    await act(async () => {
      await language.changeLanguage(code)
    })
    await waitFor(() => expect(screen.getByRole('combobox')).toBeEnabled())
    const amount = formatBillingCurrencyFromUSD(12.5, {
      digitsLarge: 2,
      digitsSmall: 2,
      abbreviate: false,
      locale: toIntlLocale(code),
    })
    expect(screen.getByRole('status').textContent).toBe(`Will charge ${amount}`)
    expect(toggle).toBeChecked()
    expect(screen.getByRole('combobox')).toHaveValue(`Pro (${amount})`)
  }
})

test('a pending paid grant fixes the charge controls and a rejected grant preserves the choice for retry', async () => {
  let finish!: () => void
  const post = vi.spyOn(api, 'post').mockImplementationOnce(async () => {
    await new Promise<void>((resolve) => {
      finish = resolve
    })
    return { data: { success: false, message: 'Insufficient balance' } }
  })
  const user = userEvent.setup()
  renderDialog()
  render(<Toaster />)
  await choosePlan(user, 'Pro')
  const toggle = screen.getByRole('switch', {
    name: 'Deduct from user balance',
  })
  await user.click(toggle)
  const add = screen.getByRole('button', { name: 'Add subscription' })
  await user.click(add)

  expect(add).toBeDisabled()
  // Base UI switches render a span and mark disabled with aria-disabled.
  expect(toggle).toHaveAttribute('aria-disabled', 'true')
  expect(screen.getByRole('combobox')).toBeDisabled()
  expect(screen.getByText('Will charge $12.5')).toBeVisible()
  await user.click(add)
  expect(post).toHaveBeenCalledOnce()
  await act(async () => finish())
  expect(await screen.findByText('Insufficient balance')).toBeVisible()
  await waitFor(() => expect(add).toBeEnabled())
  expect(toggle).toBeChecked()
  expect(toggle).not.toHaveAttribute('aria-disabled', 'true')
  expect(screen.getByRole('combobox')).toHaveValue('Pro ($12.5)')

  post.mockResolvedValueOnce({ data: { success: true } })
  await user.click(add)
  await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
  expect(post.mock.calls[1][1]).toEqual({ plan_id: 3, deduct_balance: true })
})

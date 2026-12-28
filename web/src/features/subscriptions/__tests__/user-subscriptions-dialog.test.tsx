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
import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import {
  AxiosError,
  type AxiosAdapter,
  type InternalAxiosRequestConfig,
  type AxiosRequestTransformer,
} from 'axios'
import { createInstance } from 'i18next'
import { StrictMode } from 'react'
import { I18nextProvider } from 'react-i18next'
import { Toaster, toast } from 'sonner'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { toIntlLocale } from '@/i18n/languages'
import { api, applyAuthBundle, type ApiRequestConfig } from '@/lib/api'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'
import { ROLE } from '@/lib/roles'
import { useAuthStore, type AuthBundle } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import {
  createUserSubscription,
  getSubscriptionAdminIdentity,
  invalidateUserSubscription,
} from '../api'
import { UserSubscriptionsDialog } from '../components/dialogs/user-subscriptions-dialog'
import type { ApiResponse, PlanRecord, UserSubscriptionRecord } from '../types'

const adminBundle: AuthBundle = {
  access_token: 'subscription-drawer-admin-token',
  token_type: 'Bearer',
  access_expires_at: 9_999_999_999,
  user: { id: 91, username: 'drawer-admin', role: ROLE.ADMIN },
  session: {
    sid: 'subscription-drawer-admin-session',
    current: true,
    login_method: 'password',
    ip: '',
    user_agent: '',
    created_at: 1,
    last_active_at: 1,
    expires_at: 9_999_999_999,
  },
}

const subscription: UserSubscriptionRecord = {
  subscription: {
    id: 701,
    user_id: 7,
    plan_id: 3,
    source: 'admin',
    status: 'active',
    start_time: 1_700_000_000,
    end_time: 4_000_000_000,
    amount_total: 1000,
    amount_used: 30,
  },
}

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
const originalAdapter = api.defaults.adapter

function expectSingleUseSubscriptionMutation(config: unknown) {
  expect(config).toEqual(
    expect.objectContaining({
      signal: expect.any(AbortSignal),
      singleUseAuthorization: true,
      skipErrorHandler: true,
      transformRequest: expect.any(Array),
    })
  )
}

function assertAdminIdentity(identity: string): () => void {
  return () => {
    const auth = useAuthStore.getState().auth
    if (
      getSubscriptionAdminIdentity(auth.user, auth.session?.sid) !== identity
    ) {
      throw new DOMException('Aborted', 'AbortError')
    }
  }
}

function completeAuthRefresh(xhr: XMLHttpRequest, bundle: AuthBundle): void {
  Object.defineProperties(xhr, {
    status: { value: 200, configurable: true },
    statusText: { value: 'OK', configurable: true },
    responseText: {
      value: JSON.stringify({ success: true, data: bundle }),
      configurable: true,
    },
    readyState: { value: 4, configurable: true },
  })
  xhr.onloadend?.(new ProgressEvent('loadend'))
}

beforeEach(() => {
  useAuthStore.getState().auth.reset()
  useAuthStore.getState().auth.setBundle(adminBundle)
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
  useAuthStore.getState().auth.reset()
  api.defaults.adapter = originalAdapter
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

test('a non-root administrator cannot manage a same-or-higher-tier user', async () => {
  render(
    <UserSubscriptionsDialog
      open
      onOpenChange={() => undefined}
      user={{ id: 7, username: 'root-target', role: ROLE.SUPER_ADMIN }}
    />
  )
  expect(
    await screen.findByRole('button', { name: 'Add subscription' })
  ).toBeDisabled()
  expect(
    screen.getByRole('combobox', { name: 'Select subscription plan' })
  ).toBeDisabled()
})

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
      expectedBody,
      expect.anything()
    )
    expectSingleUseSubscriptionMutation(post.mock.calls[0][2])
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

test.each(['account', 'session'] as const)(
  'a live %s change clears the grant and invalidate drafts before a different actor can submit',
  async (change) => {
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/subscription/admin/plans') {
        return { data: { success: true, data: plans } }
      }
      if (url === '/api/subscription/admin/users/7/subscriptions') {
        return { data: { success: true, data: [subscription] } }
      }
      throw new Error(`Unexpected GET ${url}`)
    })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    renderDialog()
    await choosePlan(user, 'Pro')
    await user.click(
      screen.getByRole('switch', { name: 'Deduct from user balance' })
    )
    await user.click(
      within(screen.getByRole('row', { name: /701.*Pro/ })).getByRole(
        'button',
        { name: 'Actions' }
      )
    )
    await user.click(
      await screen.findByRole('menuitem', { name: 'Invalidate' })
    )
    expect(
      await screen.findByRole('alertdialog', { name: 'Confirm invalidate' })
    ).toBeVisible()
    await act(async () => {
      useAuthStore.getState().auth.setBundle({
        ...adminBundle,
        user: {
          ...adminBundle.user,
          id: change === 'account' ? 92 : adminBundle.user.id,
        },
        session: {
          ...adminBundle.session,
          sid:
            change === 'session'
              ? 'replacement-session'
              : adminBundle.session.sid,
        },
      })
    })
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    const dialog = await screen.findByRole('dialog', {
      name: 'User Subscription Management',
    })
    expect(
      within(dialog).getByRole('combobox', { name: 'Select subscription plan' })
    ).toHaveValue('')
    expect(
      within(dialog).getByRole('switch', { name: 'Deduct from user balance' })
    ).not.toBeChecked()
    expect(within(dialog).queryByText(/^Will charge/)).toBeNull()
    expect(
      within(dialog).getByRole('button', { name: 'Add subscription' })
    ).toBeDisabled()
    expect(post).not.toHaveBeenCalled()
    await choosePlan(user, 'Team')
    await user.click(screen.getByRole('button', { name: 'Add subscription' }))
    await waitFor(() =>
      expect(post.mock.calls).toEqual([
        [
          '/api/subscription/admin/users/7/subscriptions',
          { plan_id: 4 },
          expect.anything(),
        ],
      ])
    )
    expectSingleUseSubscriptionMutation(post.mock.calls[0][2])
  }
)

test('changing the managed user clears the old grant and invalidate targets', async () => {
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/subscription/admin/plans') {
      return { data: { success: true, data: plans } }
    }
    if (url === '/api/subscription/admin/users/7/subscriptions') {
      return { data: { success: true, data: [subscription] } }
    }
    if (url === '/api/subscription/admin/users/8/subscriptions') {
      return { data: { success: true, data: [] } }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  const view = renderDialog()
  await choosePlan(user, 'Pro')
  await user.click(
    screen.getByRole('switch', { name: 'Deduct from user balance' })
  )
  await user.click(
    within(screen.getByRole('row', { name: /701.*Pro/ })).getByRole('button', {
      name: 'Actions',
    })
  )
  await user.click(await screen.findByRole('menuitem', { name: 'Invalidate' }))
  expect(await screen.findByRole('alertdialog')).toBeVisible()
  view.rerender(
    <UserSubscriptionsDialog
      open
      onOpenChange={() => undefined}
      user={{ id: 8, username: 'bob' }}
    />
  )
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(await screen.findByText('bob (ID: 8)')).toBeVisible()
  expect(
    screen.getByRole('combobox', { name: 'Select subscription plan' })
  ).toHaveValue('')
  expect(
    screen.getByRole('switch', { name: 'Deduct from user balance' })
  ).not.toBeChecked()
  expect(screen.queryByRole('row', { name: /701.*Pro/ })).toBeNull()
  expect(post).not.toHaveBeenCalled()
})

test('StrictMode aborts its first history load and renders the current load', async () => {
  const reads: Array<{
    signal?: ApiRequestConfig['signal']
    finish: (value: { data: ApiResponse<UserSubscriptionRecord[]> }) => void
  }> = []
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/subscription/admin/plans') {
      return { data: { success: true, data: plans } }
    }
    if (url !== '/api/subscription/admin/users/7/subscriptions') {
      throw new Error(`Unexpected GET ${url}`)
    }
    return new Promise<{ data: ApiResponse<UserSubscriptionRecord[]> }>(
      (resolve) => {
        reads.push({ signal: config?.signal, finish: resolve })
      }
    )
  })
  render(
    <StrictMode>
      <UserSubscriptionsDialog
        open
        onOpenChange={() => undefined}
        user={{ id: 7, username: 'alice' }}
      />
    </StrictMode>
  )
  await waitFor(() => expect(reads).toHaveLength(2))
  expect(reads[0].signal?.aborted).toBe(true)
  expect(reads[1].signal?.aborted).toBe(false)
  await act(async () => {
    reads[1].finish({ data: { success: true, data: [] } })
  })
  expect(await screen.findByText('No subscription records')).toBeVisible()
  await act(async () => {
    reads[0].finish({ data: { success: true, data: [subscription] } })
  })
  expect(screen.queryByRole('row', { name: /701.*Pro/ })).toBeNull()
  expect(screen.getByText('No subscription records')).toBeVisible()
  expect(
    screen.getByRole('combobox', { name: 'Select subscription plan' })
  ).toBeEnabled()
})

test('a late failed history load after a language retry cannot replace current history', async () => {
  const language = createInstance()
  await language.init({
    lng: 'en',
    fallbackLng: false,
    resources: {
      en: { translation: {} },
      fr: { translation: {} },
    },
  })
  const reads: Array<{
    finish: (value: { data: ApiResponse<UserSubscriptionRecord[]> }) => void
    fail: (reason: Error) => void
  }> = []
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/subscription/admin/plans') {
      return { data: { success: true, data: plans } }
    }
    if (url !== '/api/subscription/admin/users/7/subscriptions') {
      throw new Error(`Unexpected GET ${url}`)
    }
    return new Promise<{ data: ApiResponse<UserSubscriptionRecord[]> }>(
      (resolve, reject) => {
        reads.push({ finish: resolve, fail: reject })
      }
    )
  })
  render(
    <I18nextProvider i18n={language}>
      <UserSubscriptionsDialog
        open
        onOpenChange={() => undefined}
        user={{ id: 7, username: 'alice' }}
      />
    </I18nextProvider>
  )
  await waitFor(() => expect(reads).toHaveLength(1))
  await act(async () => {
    await language.changeLanguage('fr')
  })
  await waitFor(() => expect(reads).toHaveLength(2))
  await act(async () => {
    reads[1].finish({ data: { success: true, data: [] } })
  })
  expect(await screen.findByText('No subscription records')).toBeVisible()
  await act(async () => {
    reads[0].fail(new Error('Superseded history read failed'))
  })
  expect(screen.queryByText('Superseded history read failed')).toBeNull()
  expect(screen.getByText('No subscription records')).toBeVisible()
  expect(
    screen.getByRole('combobox', { name: 'Select subscription plan' })
  ).toBeEnabled()
})

test.each(['account', 'session'] as const)(
  'a late history read cannot populate the replacement %s or release its pending grant controls',
  async (change) => {
    let finishPrevious!: (value: {
      data: ApiResponse<UserSubscriptionRecord[]>
    }) => void
    let finishCurrent!: (value: {
      data: ApiResponse<UserSubscriptionRecord[]>
    }) => void
    const previous = new Promise<{
      data: ApiResponse<UserSubscriptionRecord[]>
    }>((resolve) => {
      finishPrevious = resolve
    })
    const current = new Promise<{
      data: ApiResponse<UserSubscriptionRecord[]>
    }>((resolve) => {
      finishCurrent = resolve
    })
    let reads = 0
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/subscription/admin/plans') {
        return { data: { success: true, data: plans } }
      }
      if (url !== '/api/subscription/admin/users/7/subscriptions') {
        throw new Error(`Unexpected GET ${url}`)
      }
      reads++
      return reads === 1 ? previous : current
    })
    renderDialog()
    await waitFor(() => expect(reads).toBe(1))
    await act(async () => {
      useAuthStore.getState().auth.setBundle({
        ...adminBundle,
        user: {
          ...adminBundle.user,
          id: change === 'account' ? 92 : adminBundle.user.id,
        },
        session: {
          ...adminBundle.session,
          sid:
            change === 'session'
              ? 'replacement-session'
              : adminBundle.session.sid,
        },
      })
    })
    await waitFor(() => expect(reads).toBe(2))
    await act(async () => {
      finishPrevious({ data: { success: true, data: [subscription] } })
      await previous
    })
    expect(screen.queryByRole('row', { name: /701.*Pro/ })).toBeNull()
    expect(
      screen.getByRole('combobox', { name: 'Select subscription plan' })
    ).toBeDisabled()
    expect(screen.getByText('Loading...')).toBeVisible()
    expect(screen.queryByText('No subscription records')).toBeNull()
    await act(async () => {
      finishCurrent({ data: { success: true, data: [] } })
      await current
    })
    expect(await screen.findByText('No subscription records')).toBeVisible()
    expect(
      screen.getByRole('combobox', { name: 'Select subscription plan' })
    ).toBeEnabled()
    expect(screen.queryByRole('row', { name: /701.*Pro/ })).toBeNull()
  }
)

test.each(['account', 'session'] as const)(
  'a late grant result cannot clear the replacement %s draft, refresh its history or invoke success',
  async (change) => {
    let finish!: (value: { data: ApiResponse }) => void
    const pending = new Promise<{ data: ApiResponse }>((resolve) => {
      finish = resolve
    })
    const post = vi.spyOn(api, 'post').mockReturnValue(pending)
    const onSuccess = vi.fn()
    const success = vi.spyOn(toast, 'success')
    const user = userEvent.setup()
    render(
      <UserSubscriptionsDialog
        open
        onOpenChange={() => undefined}
        user={{ id: 7, username: 'alice' }}
        onSuccess={onSuccess}
      />
    )
    await choosePlan(user, 'Pro')
    await user.click(
      screen.getByRole('switch', { name: 'Deduct from user balance' })
    )
    await user.click(screen.getByRole('button', { name: 'Add subscription' }))
    await waitFor(() => expect(post).toHaveBeenCalledOnce())
    await act(async () => {
      useAuthStore.getState().auth.setBundle({
        ...adminBundle,
        user: {
          ...adminBundle.user,
          id: change === 'account' ? 92 : adminBundle.user.id,
        },
        session: {
          ...adminBundle.session,
          sid:
            change === 'session'
              ? 'replacement-session'
              : adminBundle.session.sid,
        },
      })
    })
    await choosePlan(user, 'Team')
    await user.click(
      screen.getByRole('switch', { name: 'Deduct from user balance' })
    )
    const readsBeforeCompletion = vi.mocked(api.get).mock.calls.length
    await act(async () => {
      finish({ data: { success: true } })
      await pending
    })
    expect(
      screen.getByRole('combobox', { name: 'Select subscription plan' })
    ).toHaveValue('Team ($20.75)')
    expect(
      screen.getByRole('switch', { name: 'Deduct from user balance' })
    ).toBeChecked()
    expect(screen.getByText('Will charge $20.75')).toBeVisible()
    expect(
      screen.getByRole('button', { name: 'Add subscription' })
    ).toBeEnabled()
    expect(onSuccess).not.toHaveBeenCalled()
    expect(success).not.toHaveBeenCalled()
    expect(api.get).toHaveBeenCalledTimes(readsBeforeCompletion)
    expect(post.mock.calls).toEqual([
      [
        '/api/subscription/admin/users/7/subscriptions',
        { plan_id: 3, deduct_balance: true },
        expect.anything(),
      ],
    ])
    expectSingleUseSubscriptionMutation(post.mock.calls[0][2])
  }
)

test.each(['account', 'session'] as const)(
  'a late invalidate result cannot dismiss the replacement %s confirmation or report its success',
  async (change) => {
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/subscription/admin/plans') {
        return { data: { success: true, data: plans } }
      }
      if (url === '/api/subscription/admin/users/7/subscriptions') {
        return { data: { success: true, data: [subscription] } }
      }
      throw new Error(`Unexpected GET ${url}`)
    })
    let finish!: (value: { data: ApiResponse }) => void
    const pending = new Promise<{ data: ApiResponse }>((resolve) => {
      finish = resolve
    })
    const post = vi.spyOn(api, 'post').mockReturnValue(pending)
    const onSuccess = vi.fn()
    const success = vi.spyOn(toast, 'success')
    const user = userEvent.setup()
    render(
      <UserSubscriptionsDialog
        open
        onOpenChange={() => undefined}
        user={{ id: 7, username: 'alice' }}
        onSuccess={onSuccess}
      />
    )
    await user.click(
      within(await screen.findByRole('row', { name: /701.*Pro/ })).getByRole(
        'button',
        { name: 'Actions' }
      )
    )
    await user.click(
      await screen.findByRole('menuitem', { name: 'Invalidate' })
    )
    await user.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', {
        name: 'Continue',
      })
    )
    await waitFor(() => expect(post).toHaveBeenCalledOnce())
    await act(async () => {
      useAuthStore.getState().auth.setBundle({
        ...adminBundle,
        user: {
          ...adminBundle.user,
          id: change === 'account' ? 92 : adminBundle.user.id,
        },
        session: {
          ...adminBundle.session,
          sid:
            change === 'session'
              ? 'replacement-session'
              : adminBundle.session.sid,
        },
      })
    })
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    await user.click(
      within(await screen.findByRole('row', { name: /701.*Pro/ })).getByRole(
        'button',
        { name: 'Actions' }
      )
    )
    await user.click(
      await screen.findByRole('menuitem', { name: 'Invalidate' })
    )
    const replacement = await screen.findByRole('alertdialog', {
      name: 'Confirm invalidate',
    })
    const readsBeforeCompletion = vi.mocked(api.get).mock.calls.length
    await act(async () => {
      finish({
        data: { success: true, data: { message: 'Old group reverted' } },
      })
      await pending
    })
    expect(replacement).toBeVisible()
    expect(
      within(replacement).getByRole('button', { name: 'Continue' })
    ).toBeEnabled()
    expect(onSuccess).not.toHaveBeenCalled()
    expect(success).not.toHaveBeenCalled()
    expect(api.get).toHaveBeenCalledTimes(readsBeforeCompletion)
    expect(post.mock.calls).toEqual([
      [
        '/api/subscription/admin/user_subscriptions/701/invalidate',
        undefined,
        expect.anything(),
      ],
    ])
    expectSingleUseSubscriptionMutation(post.mock.calls[0][2])
  }
)

test.each(['business', 'transport'] as const)(
  'a %s history failure remains retryable and never masquerades as pending or successful empty history',
  async (failure) => {
    let finish!: (value: {
      data: ApiResponse<UserSubscriptionRecord[]>
    }) => void
    let reject!: (reason: Error) => void
    const pending = new Promise<{
      data: ApiResponse<UserSubscriptionRecord[]>
    }>((resolve, fail) => {
      finish = resolve
      reject = fail
    })
    let reads = 0
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/subscription/admin/plans') {
        return { data: { success: true, data: plans } }
      }
      if (url !== '/api/subscription/admin/users/7/subscriptions') {
        throw new Error(`Unexpected GET ${url}`)
      }
      reads++
      return reads === 1 ? pending : { data: { success: true, data: [] } }
    })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    renderDialog()
    expect(await screen.findByText('Loading...')).toBeVisible()
    expect(screen.queryByText('No subscription records')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    await act(async () => {
      if (failure === 'business') {
        finish({
          data: { success: false, message: 'Subscription history unavailable' },
        })
      } else reject(new Error('Subscription history unavailable'))
      await pending.catch(() => undefined)
    })
    expect(
      await screen.findByText('Subscription history unavailable')
    ).toBeVisible()
    expect(screen.queryByText('No subscription records')).toBeNull()
    expect(screen.queryByText('Loading...')).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('No subscription records')).toBeVisible()
    expect(reads).toBe(2)
    expect(screen.queryByText('Subscription history unavailable')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(post).not.toHaveBeenCalled()
  }
)

test('a refresh completed for a replacement actor cannot dispatch the original grant', async () => {
  const expired: AuthBundle = { ...adminBundle, access_expires_at: 1 }
  const replacement: AuthBundle = {
    ...adminBundle,
    access_token: 'replacement-actor-token',
    user: { ...adminBundle.user, id: 92, username: 'replacement-admin' },
    session: { ...adminBundle.session, sid: 'replacement-actor-session' },
  }
  applyAuthBundle(expired)
  const owner = getSubscriptionAdminIdentity(expired.user, expired.session.sid)
  if (!owner) {
    throw new Error('Expected the original authenticated administrator')
  }
  const refreshRequests: XMLHttpRequest[] = []
  const open = vi.spyOn(XMLHttpRequest.prototype, 'open')
  const send = vi
    .spyOn(XMLHttpRequest.prototype, 'send')
    .mockImplementation(function (this: XMLHttpRequest) {
      refreshRequests.push(this)
    })
  const adapter = vi.fn<AxiosAdapter>(async (config) => ({
    data: { success: true },
    status: 200,
    statusText: 'OK',
    headers: {},
    config,
  }))
  api.defaults.adapter = adapter
  const request = createUserSubscription(
    7,
    { plan_id: 3 },
    assertAdminIdentity(owner)
  )
  try {
    await waitFor(() => expect(send).toHaveBeenCalledOnce())
    const refreshRequest = refreshRequests[0]
    if (!refreshRequest) {
      throw new Error('Expected the authentication refresh request')
    }
    expect(refreshRequest).toBeInstanceOf(XMLHttpRequest)
    expect(open).toHaveBeenCalledTimes(1)
    expect(open.mock.calls[0][0]).toBe('POST')
    expect(open.mock.calls[0][1]).toBe('/api/user/auth/refresh')

    applyAuthBundle(replacement)
    await expect(request).rejects.toMatchObject({ name: 'AbortError' })
    completeAuthRefresh(refreshRequest, {
      ...expired,
      access_token: 'late-original-actor-token',
      access_expires_at: 9_999_999_999,
    })
    await Promise.resolve()
    await Promise.resolve()
    expect(adapter).not.toHaveBeenCalled()
    expect(useAuthStore.getState().auth.accessToken).toBe(
      replacement.access_token
    )
  } finally {
    const refreshRequest = refreshRequests[0]
    if (refreshRequest && refreshRequest.readyState !== 4) {
      completeAuthRefresh(refreshRequest, expired)
    }
    await request.catch(() => undefined)
    useAuthStore.getState().auth.setBundle(adminBundle)
  }
})

test('same-session refresh dispatches the grant with its refreshed bearer token', async () => {
  const expired: AuthBundle = { ...adminBundle, access_expires_at: 1 }
  const refreshed: AuthBundle = {
    ...adminBundle,
    access_token: 'refreshed-original-actor-token',
    access_expires_at: 9_999_999_999,
  }
  applyAuthBundle(expired)
  const owner = getSubscriptionAdminIdentity(expired.user, expired.session.sid)
  if (!owner) {
    throw new Error('Expected the original authenticated administrator')
  }
  const send = vi
    .spyOn(XMLHttpRequest.prototype, 'send')
    .mockImplementation(function (this: XMLHttpRequest) {
      completeAuthRefresh(this, refreshed)
    })
  const adapter = vi.fn<AxiosAdapter>(async (config) => ({
    data: { success: true },
    status: 200,
    statusText: 'OK',
    headers: {},
    config,
  }))
  api.defaults.adapter = adapter
  try {
    await expect(
      createUserSubscription(7, { plan_id: 3 }, assertAdminIdentity(owner))
    ).resolves.toEqual({ success: true })
    expect(send).toHaveBeenCalledOnce()
    expect(adapter).toHaveBeenCalledOnce()
    expect(adapter.mock.calls[0][0].url).toBe(
      '/api/subscription/admin/users/7/subscriptions'
    )
    expect(adapter.mock.calls[0][0].data).toBe('{"plan_id":3}')
    expect(adapter.mock.calls[0][0].headers.get('Authorization')).toBe(
      'Bearer ' + refreshed.access_token
    )
    expect(useAuthStore.getState().auth.accessToken).toBe(
      refreshed.access_token
    )
  } finally {
    useAuthStore.getState().auth.setBundle(adminBundle)
  }
})

test('a single-use invalidation adapter does not refresh or replay after 401', async () => {
  const owner = getSubscriptionAdminIdentity(
    adminBundle.user,
    adminBundle.session.sid
  )
  if (!owner) {
    throw new Error('Expected the original authenticated administrator')
  }
  let refreshRequests = 0
  vi.spyOn(XMLHttpRequest.prototype, 'send').mockImplementation(() => {
    refreshRequests++
  })
  const adapter = vi.fn<AxiosAdapter>(async (config) => {
    throw new AxiosError('Unauthorized', 'ERR_BAD_REQUEST', config, undefined, {
      data: { message: 'Invalidation rejected' },
      status: 401,
      statusText: 'Unauthorized',
      headers: {},
      config,
    })
  })
  api.defaults.adapter = adapter
  try {
    await expect(
      invalidateUserSubscription(701, assertAdminIdentity(owner))
    ).rejects.toMatchObject({
      response: { status: 401 },
      config: { singleUseAuthorization: true, skipAuthRefresh: true },
    })
    expect(adapter).toHaveBeenCalledOnce()
    expect(adapter.mock.calls[0][0].method).toBe('post')
    expect(adapter.mock.calls[0][0].url).toBe(
      '/api/subscription/admin/user_subscriptions/701/invalidate'
    )
    expect(adapter.mock.calls[0][0].data).toBeUndefined()
    expect(adapter.mock.calls[0][0].headers.get('Authorization')).toBe(
      'Bearer ' + adminBundle.access_token
    )
    expect(refreshRequests).toBe(0)
  } finally {
    useAuthStore.getState().auth.setBundle(adminBundle)
  }
})

test('rechecks the captured owner after authorization resolves and before adapter dispatch', async () => {
  const auth = useAuthStore.getState().auth
  const owner = getSubscriptionAdminIdentity(auth.user, auth.session?.sid)
  if (!owner) {
    throw new Error('Expected the original authenticated administrator')
  }
  const replacement: AuthBundle = {
    ...adminBundle,
    access_token: 'serialization-replacement-token',
    user: {
      ...adminBundle.user,
      id: 93,
      username: 'serialization-replacement',
    },
    session: {
      ...adminBundle.session,
      sid: 'serialization-replacement-session',
    },
  }
  const originalTransforms = api.defaults.transformRequest
  let transforms: AxiosRequestTransformer[] = []
  if (Array.isArray(originalTransforms)) {
    transforms = originalTransforms
  } else if (originalTransforms) {
    transforms = [originalTransforms]
  }
  let serializedAuthorization: string | undefined
  const switchActorDuringSerialization: AxiosRequestTransformer = function (
    this: InternalAxiosRequestConfig,
    data
  ) {
    serializedAuthorization = String(this.headers.get('Authorization'))
    applyAuthBundle(replacement)
    return data
  }
  api.defaults.transformRequest = [
    ...transforms,
    switchActorDuringSerialization,
  ]
  const adapter = vi.fn<AxiosAdapter>(async (config) => ({
    data: { success: true },
    status: 200,
    statusText: 'OK',
    headers: {},
    config,
  }))
  api.defaults.adapter = adapter
  try {
    await expect(
      createUserSubscription(7, { plan_id: 3 }, assertAdminIdentity(owner))
    ).rejects.toMatchObject({ name: 'AbortError' })
    expect(serializedAuthorization).toBe('Bearer ' + adminBundle.access_token)
    expect(serializedAuthorization).not.toBe(
      'Bearer ' + replacement.access_token
    )
    expect(adapter).not.toHaveBeenCalled()
  } finally {
    api.defaults.transformRequest = originalTransforms
    useAuthStore.getState().auth.setBundle(adminBundle)
  }
})

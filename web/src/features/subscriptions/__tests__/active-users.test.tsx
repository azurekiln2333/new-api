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
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import type { ReactNode } from 'react'
import { I18nextProvider } from 'react-i18next'
import { Toaster, toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'
import { ROLE } from '@/lib/roles'
import { useAuthStore, type AuthBundle } from '@/stores/auth-store'

import { ActiveUsersTable } from '../components/active-users-table'
import { SubscriptionPurchaseDialog } from '../components/dialogs/subscription-purchase-dialog'
import { Subscriptions } from '../index'
import { formatTimestamp } from '../lib'
import type {
  ApiResponse,
  EffectiveSubscriptionPage,
  EffectiveSubscriptionUser,
  PlanRecord,
} from '../types'

const clients: QueryClient[] = []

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

const adminBundle: AuthBundle = {
  access_token: 'subscriptions-admin-token',
  token_type: 'Bearer',
  access_expires_at: 9_999_999_999,
  user: { id: 91, username: 'subscriptions-admin', role: ROLE.ADMIN },
  session: {
    sid: 'subscriptions-admin-session',
    current: true,
    login_method: 'password',
    ip: '',
    user_agent: '',
    created_at: 1,
    last_active_at: 1,
    expires_at: 9_999_999_999,
  },
}

const rows: EffectiveSubscriptionUser[] = [
  {
    subscription_id: 101,
    user_id: 7,
    username: 'alice',
    display_name: 'Alice Example',
    plan_id: 3,
    plan_title: 'Pro',
    start_time: 1_700_000_000,
    end_time: 1_700_100_000,
  },
  {
    subscription_id: 102,
    user_id: 7,
    username: 'alice',
    display_name: 'Alice Example',
    plan_id: 4,
    plan_title: 'Team',
    start_time: 1_700_000_100,
    end_time: 1_700_200_000,
  },
]

const nextPageRow: EffectiveSubscriptionUser = {
  ...rows[0],
  subscription_id: 103,
  user_id: 8,
  username: 'bob',
  display_name: 'Bob Example',
}

const grantPlan: PlanRecord = {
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
}

const teamPlan: PlanRecord = {
  plan: { ...grantPlan.plan, id: 4, title: 'Team' },
}

type SubscriptionResponse<T = EffectiveSubscriptionPage> = {
  data: ApiResponse<T>
}

const replacementResponse: SubscriptionResponse = {
  data: {
    success: true,
    data: {
      items: [
        {
          ...nextPageRow,
          plan_title: 'Replacement plan',
          start_time: 1_800_000_000,
          end_time: 1_800_100_000,
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
    },
  },
}

function pendingSubscriptionResponse<T = EffectiveSubscriptionPage>() {
  let resolve!: (response: SubscriptionResponse<T>) => void
  const promise = new Promise<SubscriptionResponse<T>>((finish) => {
    resolve = finish
  })
  return { promise, resolve }
}

function activeReads() {
  return vi
    .mocked(api.get)
    .mock.calls.filter(
      ([url]) => url === '/api/subscription/admin/active-users'
    )
}

function renderWithClient(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  const view = render(
    <QueryClientProvider client={client}>{ui}</QueryClientProvider>
  )
  return { ...view, client }
}

afterEach(() => {
  toast.dismiss()
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

describe('effective subscription users table', () => {
  beforeEach(() => {
    useAuthStore.getState().auth.reset()
    useAuthStore.getState().auth.setBundle(adminBundle)
    vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
      if (url === '/api/subscription/admin/plans' || url === '/api/option/') {
        return { data: { success: true, data: [] } }
      }
      if (url !== '/api/subscription/admin/active-users') {
        throw new Error(`Unexpected request: ${url}`)
      }
      const params = config?.params as { p?: number; page_size?: number }
      const page = params?.p ?? 1
      return {
        data: {
          success: true,
          data: {
            items: page === 1 ? rows : [nextPageRow],
            total: 21,
            page,
            page_size: params?.page_size ?? 20,
          },
        },
      }
    })
  })

  it('Generate codes opens the existing redemption drawer with the selected plan and code-only policy survives editing', async () => {
    const plan = {
      id: 7,
      title: 'Launch Pro',
      price_amount: 5,
      currency: 'USD',
      duration_unit: 'day',
      duration_value: 7,
      quota_reset_period: 'never',
      enabled: true,
      redeem_only: true,
      sort_order: 0,
      max_purchase_per_user: 1,
      total_amount: 5000,
    }
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/subscription/admin/plans') {
        return { data: { success: true, data: [{ plan }] } }
      }
      if (url === '/api/option/') {
        return {
          data: {
            success: true,
            data: [
              { key: 'payment_setting.compliance_confirmed', value: 'true' },
              { key: 'payment_setting.compliance_terms_version', value: 'v1' },
            ],
          },
        }
      }
      return { data: { success: true, data: [] } }
    })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true } })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    renderWithClient(<Subscriptions />)
    await user.click(
      await screen.findByRole('button', { name: 'Generate codes' })
    )
    const drawer = await screen.findByRole('dialog', {
      name: 'Create Redemption Code',
    })
    await waitFor(() =>
      expect(
        within(drawer).getByRole('combobox', { name: 'Subscription plan' })
      ).toHaveValue('Launch Pro')
    )
    expect(within(drawer).getByRole('combobox', { name: 'Type' })).toHaveValue(
      'Subscription'
    )
    await waitFor(() =>
      expect(
        within(drawer).getByRole('textbox', { name: 'Name' })
      ).toHaveFocus()
    )
    await user.keyboard('{Escape}')
    await waitFor(() => expect(drawer).not.toBeInTheDocument())
    expect(post).not.toHaveBeenCalled()
    expect(put).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Edit' }))
    const edit = await screen.findByRole('dialog', { name: 'Update plan info' })
    const policy = within(edit).getByRole('switch', {
      name: 'Redeem-code only',
    })
    expect(policy).toBeChecked()
    await user.click(policy)
    await user.click(within(edit).getByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/subscription/admin/plans/7',
        expect.objectContaining({
          plan: expect.objectContaining({ redeem_only: false }),
        })
      )
    )
  })

  it('a code-only plan presents redemption instructions instead of payment controls', async () => {
    renderWithClient(
      <SubscriptionPurchaseDialog
        open
        onOpenChange={() => undefined}
        plan={{
          plan: {
            id: 7,
            title: 'Launch Pro',
            price_amount: 5,
            currency: 'USD',
            duration_unit: 'day',
            duration_value: 7,
            quota_reset_period: 'never',
            enabled: true,
            redeem_only: true,
            sort_order: 0,
            allow_balance_pay: true,
            allow_wallet_overflow: true,
            max_purchase_per_user: 0,
            total_amount: 5000,
          },
        }}
        enableStripe
        enableCreem
        enableOnlineTopUp
        epayMethods={[]}
      />
    )
    expect(
      await screen.findByText(
        'This plan is available only through redemption codes'
      )
    ).toBeVisible()
    expect(
      screen.queryByRole('button', { name: /Pay|Redeem|Stripe|Creem/ })
    ).not.toBeInTheDocument()
  })

  it('disables cancel for rows owned by same-or-higher-tier users and keeps lower tiers cancellable', async () => {
    const tieredRows: EffectiveSubscriptionUser[] = [
      {
        ...rows[0],
        subscription_id: 401,
        username: 'peer-admin',
        role: ROLE.ADMIN,
      },
      {
        ...rows[0],
        subscription_id: 402,
        username: 'root-user',
        role: ROLE.SUPER_ADMIN,
      },
      {
        ...rows[0],
        subscription_id: 403,
        username: 'common-user',
        role: ROLE.USER,
      },
    ]
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/subscription/admin/plans') {
        return { data: { success: true, data: [] } }
      }
      if (url !== '/api/subscription/admin/active-users') {
        throw new Error(`Unexpected GET ${url}`)
      }
      return {
        data: {
          success: true,
          data: {
            items: tieredRows,
            total: tieredRows.length,
            page: 1,
            page_size: 20,
          },
        },
      }
    })
    renderWithClient(<ActiveUsersTable />)
    await screen.findByText('peer-admin')
    // Blocked rows stay focusable (aria-disabled) so their tooltip explains the
    // denial; lower tiers keep a native-enabled button.
    expect(
      screen.getByRole('button', { name: 'Cancel subscription of peer-admin' })
    ).toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.getByRole('button', { name: 'Cancel subscription of root-user' })
    ).toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.getByRole('button', { name: 'Cancel subscription of common-user' })
    ).toBeEnabled()
  })

  it('shows one row for every returned subscription and its user/plan dates', async () => {
    renderWithClient(<ActiveUsersTable />)

    expect(await screen.findAllByText('alice')).toHaveLength(2)
    expect(screen.getAllByText('Alice Example')).toHaveLength(2)
    expect(screen.getByText('Pro')).toBeVisible()
    expect(screen.getByText('Team')).toBeVisible()
    expect(
      screen.getAllByText(formatTimestamp(rows[0].start_time))
    ).toHaveLength(1)
    expect(screen.getAllByText(formatTimestamp(rows[0].end_time))).toHaveLength(
      1
    )
    expect(screen.getAllByText('alice')).toHaveLength(2)
  })

  it('keeps active-user pagination in the page footer across tab switches and remote pages', async () => {
    const user = userEvent.setup()
    renderWithClient(<Subscriptions />)
    const main = screen.getByRole('main')
    const plansTab = screen.getByRole('tab', { name: 'Subscription Plans' })
    const activeUsersTab = screen.getByRole('tab', { name: 'active users' })
    expect(plansTab).toHaveAttribute('aria-selected', 'true')
    expect(await screen.findByText('No subscription plans yet')).toBeVisible()

    await user.click(activeUsersTab)
    const panel = screen.getByRole('tabpanel', { name: 'active users' })
    expect(await within(panel).findByText('Pro')).toBeVisible()
    expect(activeUsersTab).toHaveAttribute('aria-selected', 'true')
    expect(plansTab).toHaveAttribute('aria-selected', 'false')

    const next = screen.getByRole('button', { name: 'Go to next page' })
    const previous = screen.getByRole('button', {
      name: 'Go to previous page',
    })
    // The non-scrolling page footer must own pagination, not the clipped tab.
    expect(main.lastElementChild).toHaveClass('shrink-0')
    expect(main.lastElementChild).toContainElement(next)
    expect(main.lastElementChild).toContainElement(previous)
    expect(panel).not.toContainElement(next)
    expect(next).toBeVisible()
    expect(next).toBeEnabled()
    expect(previous).toBeDisabled()

    await user.click(next)
    expect(await within(panel).findByText('bob')).toBeVisible()
    expect(api.get).toHaveBeenCalledWith(
      '/api/subscription/admin/active-users',
      {
        params: { p: 2, page_size: 20 },
        signal: expect.any(AbortSignal),
      }
    )
    expect(within(panel).queryByText('alice')).not.toBeInTheDocument()
    expect(next).toBeDisabled()
    expect(previous).toBeEnabled()

    await user.click(previous)
    expect(await within(panel).findAllByText('alice')).toHaveLength(2)
    expect(previous).toBeDisabled()
    expect(next).toBeEnabled()

    await user.click(plansTab)
    expect(plansTab).toHaveAttribute('aria-selected', 'true')
    expect(await screen.findByText('No subscription plans yet')).toBeVisible()
    // Switching back must remove the active-user portal, not leave two pagers.
    await waitFor(() => {
      expect(
        screen.getAllByRole('button', { name: 'Go to next page' })
      ).toHaveLength(1)
    })
    const plansNext = screen.getByRole('button', { name: 'Go to next page' })
    expect(main.lastElementChild).toContainElement(plansNext)
    expect(plansNext).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Go to previous page' })
    ).toBeDisabled()
  })

  it('hides populated admin cache and stops requests after a same-SID demotion', async () => {
    const { client } = renderWithClient(<ActiveUsersTable />)
    expect(await screen.findAllByText('alice')).toHaveLength(2)
    const populated = client.getQueryCache().find({
      queryKey: ['admin-effective-subscriptions'],
      exact: false,
    })
    expect(populated).toBeDefined()
    expect(populated?.state.data).toEqual(
      expect.objectContaining({ items: rows })
    )

    await act(async () => {
      useAuthStore.getState().auth.setBundle({
        ...adminBundle,
        user: { ...adminBundle.user, role: ROLE.USER },
      })
    })

    expect(useAuthStore.getState().auth.session?.sid).toBe(
      adminBundle.session.sid
    )
    // No global cache clear: the live render guard must hide the old payload.
    expect(populated?.state.data).toEqual(
      expect.objectContaining({ items: rows })
    )
    expect(screen.queryByText('alice')).not.toBeInTheDocument()
    expect(screen.queryByText('Alice Example')).not.toBeInTheDocument()
    expect(screen.queryByText('Pro')).not.toBeInTheDocument()
    expect(screen.queryByText('Team')).not.toBeInTheDocument()
    expect(
      screen.queryByText(formatTimestamp(rows[0].start_time))
    ).not.toBeInTheDocument()
    expect(
      screen.queryByText(formatTimestamp(rows[0].end_time))
    ).not.toBeInTheDocument()
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Retry' })
    ).not.toBeInTheDocument()

    await act(async () => {
      await client.invalidateQueries({
        queryKey: ['admin-effective-subscriptions'],
      })
    })
    expect(activeReads()).toHaveLength(1)
  })

  it.each(['account', 'session', 'role'] as const)(
    'does not reuse populated rows or placeholders after a live %s change',
    async (change) => {
      renderWithClient(<ActiveUsersTable />)
      expect(await screen.findAllByText('alice')).toHaveLength(2)
      const pending = pendingSubscriptionResponse()
      const get = vi.mocked(api.get)
      get.mockImplementation(async (url) => {
        if (url === '/api/subscription/admin/active-users') {
          return pending.promise
        }
        if (url === '/api/subscription/admin/plans') {
          return { data: { success: true, data: [] } }
        }
        throw new Error(`Unexpected GET ${url}`)
      })

      await act(async () => {
        const next = { ...adminBundle }
        if (change === 'account') {
          next.user = { ...adminBundle.user, id: 92 }
        } else if (change === 'session') {
          next.session = { ...adminBundle.session, sid: 'replacement-session' }
        } else {
          next.user = { ...adminBundle.user, role: ROLE.SUPER_ADMIN }
        }
        useAuthStore.getState().auth.setBundle(next)
      })

      expect(screen.queryByText('alice')).not.toBeInTheDocument()
      expect(screen.queryByText('Pro')).not.toBeInTheDocument()
      expect(screen.queryByText('Team')).not.toBeInTheDocument()
      await waitFor(() => expect(activeReads()).toHaveLength(2))
      expect(activeReads()[1]?.[1]?.signal).toBeInstanceOf(AbortSignal)

      await act(async () => {
        pending.resolve(replacementResponse)
        await pending.promise
      })
      expect(await screen.findByText('bob')).toBeVisible()
      expect(screen.getByText('Replacement plan')).toBeVisible()
      expect(screen.queryByText('alice')).not.toBeInTheDocument()
    }
  )

  it.each(['demotion', 'identity switch'] as const)(
    'aborts an in-flight admin read on %s and fences its late result',
    async (change) => {
      const pending = pendingSubscriptionResponse()
      const get = vi.mocked(api.get)
      get.mockImplementation(async (url) => {
        if (url === '/api/subscription/admin/active-users') {
          return activeReads().length === 1
            ? pending.promise
            : replacementResponse
        }
        if (url === '/api/subscription/admin/plans') {
          return { data: { success: true, data: [] } }
        }
        throw new Error(`Unexpected GET ${url}`)
      })
      const { client } = renderWithClient(<ActiveUsersTable />)
      await waitFor(() => expect(activeReads()).toHaveLength(1))
      const signal = activeReads()[0]?.[1]?.signal
      expect(signal).toBeInstanceOf(AbortSignal)
      const oldQuery = client.getQueryCache().find({
        queryKey: ['admin-effective-subscriptions'],
        exact: false,
      })
      expect(oldQuery).toBeDefined()

      await act(async () => {
        useAuthStore.getState().auth.setBundle({
          ...adminBundle,
          user: {
            ...adminBundle.user,
            id: change === 'demotion' ? adminBundle.user.id : 92,
            role: change === 'demotion' ? ROLE.USER : ROLE.ADMIN,
          },
          session: {
            ...adminBundle.session,
            sid:
              change === 'demotion'
                ? adminBundle.session.sid
                : 'replacement-session',
          },
        })
      })
      expect(signal?.aborted).toBe(true)
      if (change === 'identity switch') {
        expect(await screen.findByText('bob')).toBeVisible()
      }

      // This transport mock deliberately resolves even after cancellation.
      await act(async () => {
        pending.resolve({
          data: {
            success: true,
            data: { items: rows, total: 2, page: 1, page_size: 20 },
          },
        })
        await pending.promise
      })
      expect(oldQuery?.state.data).toBeUndefined()
      expect(screen.queryByText('alice')).not.toBeInTheDocument()
      expect(screen.queryByText('Pro')).not.toBeInTheDocument()
      expect(
        screen.queryByText(formatTimestamp(rows[0].end_time))
      ).not.toBeInTheDocument()
      if (change === 'demotion') {
        expect(screen.queryByRole('table')).not.toBeInTheDocument()
        expect(activeReads()).toHaveLength(1)
      } else {
        expect(screen.getByText('bob')).toBeVisible()
        expect(screen.getByText('Replacement plan')).toBeVisible()
        expect(activeReads()).toHaveLength(2)
      }
    }
  )

  it.each([false, true])(
    'grants from the active-users tab after searching a user, with deduct_balance=%s',
    async (deductBalance) => {
      const user = userEvent.setup()
      const post = vi
        .spyOn(api, 'post')
        .mockResolvedValue({ data: { success: true } })
      const originalGet = vi.mocked(api.get).getMockImplementation()
      if (!originalGet) throw new Error('Missing GET fixture')
      vi.mocked(api.get).mockImplementation(async (url, config) => {
        if (url === '/api/option/') {
          return {
            data: {
              success: true,
              data: [
                { key: 'payment_setting.compliance_confirmed', value: 'true' },
                {
                  key: 'payment_setting.compliance_terms_version',
                  value: 'v1',
                },
              ],
            },
          }
        }
        if (url === '/api/subscription/admin/plans') {
          return { data: { success: true, data: [grantPlan] } }
        }
        if (url.startsWith('/api/user/search?')) {
          return {
            data: {
              success: true,
              data: {
                items: [
                  { id: 7, username: 'alice', display_name: 'Alice Example' },
                ],
                total: 1,
                page: 1,
                page_size: 20,
              },
            },
          }
        }
        return originalGet(url, config)
      })
      renderWithClient(<Subscriptions />)
      await user.click(screen.getByRole('tab', { name: 'active users' }))
      await screen.findAllByText('alice')
      const open = screen.getByRole('button', { name: 'Grant subscription' })
      await waitFor(() => expect(open).toBeEnabled())
      await user.click(open)
      const dialog = await screen.findByRole('dialog', {
        name: 'Grant subscription',
      })
      const confirm = within(dialog).getByRole('button', {
        name: 'Grant subscription',
      })
      expect(confirm).toBeDisabled()
      const userPicker = within(dialog).getByRole('combobox', {
        name: 'Select user',
      })
      await user.type(userPicker, 'alice')
      await user.click(
        await screen.findByRole('option', { name: /alice.*Alice Example/ })
      )
      expect(api.get).toHaveBeenCalledWith(
        '/api/user/search?keyword=alice&group=&p=1&page_size=20',
        { signal: expect.any(AbortSignal) }
      )
      const planPicker = within(dialog).getByRole('combobox', {
        name: 'Select subscription plan',
      })
      await waitFor(() => expect(planPicker).toBeEnabled())
      await user.click(planPicker)
      await user.click(await screen.findByRole('option', { name: /Pro/ }))
      const toggle = within(dialog).getByRole('switch', {
        name: 'Deduct from user balance',
      })
      expect(toggle).not.toBeChecked()
      if (deductBalance) {
        await user.click(toggle)
        const amount = formatBillingCurrencyFromUSD(12.5, {
          digitsLarge: 2,
          digitsSmall: 2,
          abbreviate: false,
          locale: 'en',
        })
        expect(within(dialog).getByRole('status')).toHaveTextContent(
          `Will charge ${amount}`
        )
      }
      const readsBeforeGrant = activeReads().length
      await user.click(confirm)
      await waitFor(() =>
        expect(post.mock.calls).toEqual([
          [
            '/api/subscription/admin/users/7/subscriptions',
            deductBalance
              ? { plan_id: 3, deduct_balance: true }
              : { plan_id: 3 },
            expect.anything(),
          ],
        ])
      )
      expectSingleUseSubscriptionMutation(post.mock.calls[0][2])
      await waitFor(() =>
        expect(
          screen.queryByRole('dialog', { name: 'Grant subscription' })
        ).toBeNull()
      )
      expect(activeReads().length).toBeGreaterThan(readsBeforeGrant)
      await user.click(open)
      const reopened = await screen.findByRole('dialog', {
        name: 'Grant subscription',
      })
      expect(
        within(reopened).getByRole('combobox', { name: 'Select user' })
      ).toHaveValue('')
      expect(
        within(reopened).getByRole('combobox', {
          name: 'Select subscription plan',
        })
      ).toHaveValue('')
      expect(
        within(reopened).getByRole('switch', {
          name: 'Deduct from user balance',
        })
      ).not.toBeChecked()
      await user.click(within(reopened).getByRole('button', { name: 'Cancel' }))
      expect(post).toHaveBeenCalledOnce()
    }
  )

  it('filters the whole result by plan, resets to page one, and clears the previous selection', async () => {
    const language = createInstance()
    await language.init({
      lng: 'en',
      fallbackLng: 'en',
      nsSeparator: false,
      resources: { en: { translation: {} } },
    })
    const user = userEvent.setup()
    vi.mocked(api.get).mockImplementation(async (url, config) => {
      if (url === '/api/subscription/admin/plans') {
        return { data: { success: true, data: [grantPlan, teamPlan] } }
      }
      if (url === '/api/option/') return { data: { success: true, data: [] } }
      if (url !== '/api/subscription/admin/active-users') {
        throw new Error(`Unexpected GET ${url}`)
      }
      const params = config?.params as {
        p: number
        page_size: number
        plan_id?: number
      }
      let items = params.p === 1 ? rows : [nextPageRow]
      if (params.plan_id) {
        items = rows.filter((row) => row.plan_id === params.plan_id)
      }
      return {
        data: {
          success: true,
          data: {
            items,
            total: params.plan_id ? 1 : 21,
            page: params.p,
            page_size: params.page_size,
          },
        },
      }
    })
    renderWithClient(
      <I18nextProvider i18n={language}>
        <Subscriptions />
      </I18nextProvider>
    )
    await user.click(screen.getByRole('tab', { name: 'active users' }))
    const panel = screen.getByRole('tabpanel', { name: 'active users' })
    await within(panel).findAllByText('alice')
    await user.click(screen.getByRole('button', { name: 'Go to next page' }))
    await within(panel).findByText('bob')
    await user.click(
      within(panel).getByRole('checkbox', { name: 'Select row 1' })
    )
    expect(
      screen.getByRole('button', { name: 'Cancel selected' })
    ).toBeVisible()
    await user.click(within(panel).getByRole('button', { name: 'Plan' }))
    await user.click(await screen.findByRole('option', { name: 'Pro' }))
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(activeReads().at(-1)?.[1]?.params).toEqual({
        p: 1,
        page_size: 20,
        plan_id: 3,
      })
    )
    expect(await within(panel).findByText('alice')).toBeVisible()
    expect(within(panel).queryByText('Team')).not.toBeInTheDocument()
    expect(within(panel).queryByText('bob')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Cancel selected' })).toBeNull()
    expect(
      screen.getByRole('button', { name: 'Go to previous page' })
    ).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Go to next page' })
    ).toBeDisabled()
    expect(screen.getByRole('main').lastElementChild).toHaveTextContent(
      /Total:\s*1/
    )
  })

  it('requires confirmation for a single cancel and invalidates only that subscription without deleting its sibling', async () => {
    const user = userEvent.setup()
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true } })
    const remove = vi
      .spyOn(api, 'delete')
      .mockResolvedValue({ data: { success: true } })
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/subscription/admin/plans') {
        return { data: { success: true, data: [grantPlan, teamPlan] } }
      }
      if (url !== '/api/subscription/admin/active-users') {
        throw new Error(`Unexpected GET ${url}`)
      }
      const items = post.mock.calls.length ? [rows[1]] : rows
      return {
        data: {
          success: true,
          data: { items, total: items.length, page: 1, page_size: 20 },
        },
      }
    })
    renderWithClient(<ActiveUsersTable />)
    const proRow = await screen.findByRole('row', { name: /alice.*Pro/ })
    await user.click(
      within(proRow).getByRole('button', {
        name: 'Cancel subscription of alice',
      })
    )
    const confirm = await screen.findByRole('alertdialog')
    expect(post).not.toHaveBeenCalled()
    await user.click(within(confirm).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(post).not.toHaveBeenCalled()
    await user.click(
      within(screen.getByRole('row', { name: /alice.*Pro/ })).getByRole(
        'button',
        { name: 'Cancel subscription of alice' }
      )
    )
    await user.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', {
        name: 'Confirm cancel',
      })
    )
    await waitFor(() =>
      expect(post.mock.calls).toEqual([
        [
          '/api/subscription/admin/user_subscriptions/101/invalidate',
          undefined,
          expect.anything(),
        ],
      ])
    )
    expectSingleUseSubscriptionMutation(post.mock.calls[0][2])
    await waitFor(() =>
      expect(screen.queryByRole('row', { name: /alice.*Pro/ })).toBeNull()
    )
    expect(screen.getByRole('row', { name: /alice.*Team/ })).toBeVisible()
    expect(activeReads()).toHaveLength(2)
    expect(remove).not.toHaveBeenCalled()
  })

  it('cancels a page selection in batches of ten and retries only the failed subscription', async () => {
    const user = userEvent.setup()
    const bulkRows = Array.from({ length: 12 }, (_, index) => ({
      ...rows[0],
      subscription_id: 200 + index,
      username: `bulk-${index}`,
      display_name: '',
    }))
    const completed = new Set<number>()
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/subscription/admin/plans') {
        return { data: { success: true, data: [grantPlan] } }
      }
      if (url !== '/api/subscription/admin/active-users') {
        throw new Error(`Unexpected GET ${url}`)
      }
      const remaining = bulkRows.filter(
        (row) => !completed.has(row.subscription_id)
      )
      return {
        data: {
          success: true,
          data: {
            items: remaining,
            total: remaining.length,
            page: 1,
            page_size: 20,
          },
        },
      }
    })
    const finish = new Map<number, (response: { data: ApiResponse }) => void>()
    const post = vi.spyOn(api, 'post').mockImplementation((url) => {
      const id = Number(url.split('/').at(-2))
      return new Promise<{ data: ApiResponse }>((resolve) => {
        finish.set(id, resolve)
      })
    })
    renderWithClient(
      <>
        <ActiveUsersTable />
        <Toaster />
      </>
    )
    await screen.findByText('bulk-0')
    await user.click(screen.getByRole('checkbox', { name: 'Select all' }))
    await user.click(screen.getByRole('button', { name: 'Cancel selected' }))
    expect(post).not.toHaveBeenCalled()
    await user.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', {
        name: 'Confirm cancel',
      })
    )
    await waitFor(() => expect(post).toHaveBeenCalledTimes(10))
    expect(
      screen.getByRole('button', { name: 'Confirm cancel' })
    ).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Confirm cancel' }))
    await act(async () => {
      for (const row of bulkRows.slice(0, 9)) {
        completed.add(row.subscription_id)
        finish.get(row.subscription_id)?.({ data: { success: true } })
      }
    })
    expect(post).toHaveBeenCalledTimes(10)
    await act(async () => {
      completed.add(209)
      finish.get(209)?.({ data: { success: true } })
    })
    await waitFor(() => expect(post).toHaveBeenCalledTimes(12))
    await act(async () => {
      completed.add(210)
      finish.get(210)?.({ data: { success: true } })
      finish.get(211)?.({
        data: { success: false, message: 'cancel rejected' },
      })
    })
    expect(
      await screen.findByText('Subscriptions not cancelled: 1: cancel rejected')
    ).toBeVisible()
    await waitFor(() => expect(screen.queryByText('bulk-0')).toBeNull())
    expect(screen.getByText('bulk-11')).toBeVisible()
    expect(screen.getByRole('checkbox', { name: 'Select row 1' })).toBeChecked()
    expect(
      screen.getByRole('button', { name: 'Cancel selected' })
    ).toBeEnabled()
    expect(post.mock.calls.map(([url]) => url)).toEqual(
      bulkRows.map(
        (row) =>
          `/api/subscription/admin/user_subscriptions/${row.subscription_id}/invalidate`
      )
    )
    for (const [, , config] of post.mock.calls) {
      expectSingleUseSubscriptionMutation(config)
    }
    post.mockImplementation(async (url) => {
      expect(url).toBe(
        '/api/subscription/admin/user_subscriptions/211/invalidate'
      )
      completed.add(211)
      return { data: { success: true } }
    })
    await user.click(screen.getByRole('button', { name: 'Cancel selected' }))
    await user.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', {
        name: 'Confirm cancel',
      })
    )
    await waitFor(() => expect(screen.queryByText('bulk-11')).toBeNull())
    expect(post).toHaveBeenCalledTimes(13)
    expectSingleUseSubscriptionMutation(post.mock.calls[12][2])
    expect(screen.getAllByText('No subscription records')).toHaveLength(2)
    expect(screen.queryByRole('button', { name: 'Cancel selected' })).toBeNull()
  })

  it('stops bulk cancellation before dispatching subscriptions eleven and twelve after the first ten settle', async () => {
    const user = userEvent.setup()
    const bulkRows = Array.from({ length: 12 }, (_, index) => ({
      ...rows[0],
      subscription_id: 300 + index,
      username: `switch-${index}`,
      display_name: '',
    }))
    const completed = new Set<number>()
    let replacementActor = false
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/subscription/admin/plans') {
        return { data: { success: true, data: [grantPlan] } }
      }
      if (url !== '/api/subscription/admin/active-users') {
        throw new Error(`Unexpected GET ${url}`)
      }
      const items = replacementActor
        ? bulkRows.slice(10)
        : bulkRows.filter((row) => !completed.has(row.subscription_id))
      return {
        data: {
          success: true,
          data: { items, total: items.length, page: 1, page_size: 20 },
        },
      }
    })
    const finish = new Map<number, (response: { data: ApiResponse }) => void>()
    const post = vi.spyOn(api, 'post').mockImplementation((url) => {
      if (replacementActor) {
        throw new Error(`Unexpected replacement-actor POST ${url}`)
      }
      const id = Number(url.split('/').at(-2))
      return new Promise<{ data: ApiResponse }>((resolve) => {
        finish.set(id, resolve)
      })
    })
    renderWithClient(<ActiveUsersTable />)
    await screen.findByText('switch-0')
    await user.click(screen.getByRole('checkbox', { name: 'Select all' }))
    await user.click(screen.getByRole('button', { name: 'Cancel selected' }))
    await user.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', {
        name: 'Confirm cancel',
      })
    )
    await waitFor(() => expect(post).toHaveBeenCalledTimes(10))
    await act(async () => {
      for (const row of bulkRows.slice(0, 10)) {
        completed.add(row.subscription_id)
        finish.get(row.subscription_id)?.({ data: { success: true } })
      }
      replacementActor = true
      useAuthStore.getState().auth.setBundle({
        ...adminBundle,
        access_token: 'replacement-admin-token',
        user: { ...adminBundle.user, id: 92, username: 'replacement-admin' },
        session: {
          ...adminBundle.session,
          sid: 'replacement-admin-session',
        },
      })
    })
    await screen.findByText('switch-10')
    expect(screen.getByText('switch-11')).toBeVisible()
    expect(post).toHaveBeenCalledTimes(10)
    expect(post.mock.calls.map(([url]) => url)).toEqual(
      bulkRows
        .slice(0, 10)
        .map(
          (row) =>
            `/api/subscription/admin/user_subscriptions/${row.subscription_id}/invalidate`
        )
    )
    for (const [, , config] of post.mock.calls) {
      expectSingleUseSubscriptionMutation(config)
    }
    expect(screen.queryByRole('button', { name: 'Cancel selected' })).toBeNull()
  })

  it('attributes a transport failure to its selected subscription and still cancels the next one', async () => {
    const user = userEvent.setup()
    let cancelled = false
    const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
      if (url === '/api/subscription/admin/user_subscriptions/101/invalidate') {
        throw new Error('network failure')
      }
      if (url !== '/api/subscription/admin/user_subscriptions/102/invalidate') {
        throw new Error(`Unexpected POST ${url}`)
      }
      cancelled = true
      return { data: { success: true } }
    })
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/subscription/admin/plans') {
        return { data: { success: true, data: [] } }
      }
      if (url !== '/api/subscription/admin/active-users') {
        throw new Error(`Unexpected GET ${url}`)
      }
      const items = cancelled ? [rows[0]] : rows
      return {
        data: {
          success: true,
          data: { items, total: items.length, page: 1, page_size: 20 },
        },
      }
    })
    renderWithClient(
      <>
        <ActiveUsersTable />
        <Toaster />
      </>
    )
    await screen.findAllByText('alice')
    await user.click(screen.getByRole('checkbox', { name: 'Select all' }))
    await user.click(screen.getByRole('button', { name: 'Cancel selected' }))
    await user.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', {
        name: 'Confirm cancel',
      })
    )
    expect(
      await screen.findByText('Subscriptions not cancelled: 1: network failure')
    ).toBeVisible()
    await waitFor(() =>
      expect(screen.queryByRole('row', { name: /alice.*Team/ })).toBeNull()
    )
    expect(screen.getByRole('row', { name: /alice.*Pro/ })).toBeVisible()
    expect(screen.getByRole('checkbox', { name: 'Select row 1' })).toBeChecked()
    expect(post.mock.calls).toEqual([
      [
        '/api/subscription/admin/user_subscriptions/101/invalidate',
        undefined,
        expect.anything(),
      ],
      [
        '/api/subscription/admin/user_subscriptions/102/invalidate',
        undefined,
        expect.anything(),
      ],
    ])
    for (const [, , config] of post.mock.calls) {
      expectSingleUseSubscriptionMutation(config)
    }
  })

  it.each(['account', 'session'] as const)(
    'discards the cancellation draft after a live %s change before confirmation',
    async (change) => {
      const user = userEvent.setup()
      const post = vi
        .spyOn(api, 'post')
        .mockResolvedValue({ data: { success: true } })
      vi.mocked(api.get).mockImplementation(async (url) => {
        if (url === '/api/subscription/admin/plans') {
          return { data: { success: true, data: [] } }
        }
        if (url !== '/api/subscription/admin/active-users') {
          throw new Error(`Unexpected GET ${url}`)
        }
        return activeReads().length === 1
          ? {
              data: {
                success: true,
                data: { items: rows, total: 2, page: 1, page_size: 20 },
              },
            }
          : replacementResponse
      })
      renderWithClient(<ActiveUsersTable />)
      const row = await screen.findByRole('row', { name: /alice.*Pro/ })
      await user.click(within(row).getByRole('checkbox'))
      await user.click(screen.getByRole('button', { name: 'Cancel selected' }))
      expect(await screen.findByRole('alertdialog')).toBeVisible()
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
      expect(await screen.findByText('bob')).toBeVisible()
      expect(
        screen.queryByRole('button', { name: 'Cancel selected' })
      ).toBeNull()
      expect(
        screen.getByRole('checkbox', { name: 'Select row 1' })
      ).not.toBeChecked()
      expect(post).not.toHaveBeenCalled()
      await user.click(
        screen.getByRole('button', { name: 'Cancel subscription of bob' })
      )
      await user.click(
        within(await screen.findByRole('alertdialog')).getByRole('button', {
          name: 'Confirm cancel',
        })
      )
      await waitFor(() =>
        expect(post.mock.calls).toEqual([
          [
            '/api/subscription/admin/user_subscriptions/103/invalidate',
            undefined,
            expect.anything(),
          ],
        ])
      )
      expectSingleUseSubscriptionMutation(post.mock.calls[0][2])
    }
  )

  it.each(['account', 'session'] as const)(
    'a late cancellation result cannot dismiss or mutate the replacement %s draft',
    async (change) => {
      const user = userEvent.setup()
      let finish!: (response: { data: ApiResponse }) => void
      const pending = new Promise<{ data: ApiResponse }>((resolve) => {
        finish = resolve
      })
      const post = vi.spyOn(api, 'post').mockReturnValue(pending)
      const success = vi.spyOn(toast, 'success')
      const info = vi.spyOn(toast, 'info')
      vi.mocked(api.get).mockImplementation(async (url) => {
        if (url === '/api/subscription/admin/plans') {
          return { data: { success: true, data: [] } }
        }
        if (url !== '/api/subscription/admin/active-users') {
          throw new Error(`Unexpected GET ${url}`)
        }
        return activeReads().length === 1
          ? {
              data: {
                success: true,
                data: { items: rows, total: 2, page: 1, page_size: 20 },
              },
            }
          : replacementResponse
      })
      renderWithClient(<ActiveUsersTable />)
      await user.click(
        within(
          await screen.findByRole('row', { name: /alice.*Pro/ })
        ).getByRole('button', { name: 'Cancel subscription of alice' })
      )
      await user.click(
        within(await screen.findByRole('alertdialog')).getByRole('button', {
          name: 'Confirm cancel',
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
      expect(await screen.findByText('bob')).toBeVisible()
      await user.click(screen.getByRole('checkbox', { name: 'Select row 1' }))
      await user.click(screen.getByRole('button', { name: 'Cancel selected' }))
      const replacement = await screen.findByRole('alertdialog')
      await act(async () => {
        finish({
          data: { success: true, data: { message: 'Old group reverted' } },
        })
        await pending
      })
      expect(replacement).toBeVisible()
      expect(
        within(replacement).getByRole('button', { name: 'Confirm cancel' })
      ).toBeEnabled()
      expect(success).not.toHaveBeenCalled()
      expect(info).not.toHaveBeenCalled()
      expect(post).toHaveBeenCalledOnce()
      expect(activeReads()).toHaveLength(2)
      await user.click(
        within(replacement).getByRole('button', { name: 'Cancel' })
      )
      expect(
        screen.getByRole('checkbox', { name: 'Select row 1' })
      ).toBeChecked()
    }
  )

  it.each(['account', 'session'] as const)(
    'clears the open grant choices after a live %s change',
    async (change) => {
      const user = userEvent.setup()
      const post = vi
        .spyOn(api, 'post')
        .mockResolvedValue({ data: { success: true } })
      vi.mocked(api.get).mockImplementation(async (url) => {
        if (url === '/api/option/') {
          return {
            data: {
              success: true,
              data: [
                { key: 'payment_setting.compliance_confirmed', value: 'true' },
                {
                  key: 'payment_setting.compliance_terms_version',
                  value: 'v1',
                },
              ],
            },
          }
        }
        if (url === '/api/subscription/admin/plans') {
          return { data: { success: true, data: [grantPlan, teamPlan] } }
        }
        if (url.startsWith('/api/user/search?')) {
          return {
            data: {
              success: true,
              data: {
                items: [
                  { id: 7, username: 'alice', display_name: 'Alice Example' },
                ],
                total: 1,
                page: 1,
                page_size: 20,
              },
            },
          }
        }
        throw new Error(`Unexpected GET ${url}`)
      })
      renderWithClient(<Subscriptions />)
      const open = screen.getByRole('button', { name: 'Grant subscription' })
      await waitFor(() => expect(open).toBeEnabled())
      await user.click(open)
      const dialog = await screen.findByRole('dialog', {
        name: 'Grant subscription',
      })
      await user.type(
        within(dialog).getByRole('combobox', { name: 'Select user' }),
        'alice'
      )
      await user.click(
        await screen.findByRole('option', { name: /alice.*ID: 7/ })
      )
      await user.click(
        within(dialog).getByRole('combobox', {
          name: 'Select subscription plan',
        })
      )
      await user.click(await screen.findByRole('option', { name: /Pro/ }))
      await user.click(
        within(dialog).getByRole('switch', { name: 'Deduct from user balance' })
      )
      expect(
        within(dialog).getByRole('button', { name: 'Grant subscription' })
      ).toBeEnabled()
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
      const live = screen.queryByRole('dialog', { name: 'Grant subscription' })
      if (!live) {
        await user.click(
          screen.getByRole('button', { name: 'Grant subscription' })
        )
      }
      const fresh = await screen.findByRole('dialog', {
        name: 'Grant subscription',
      })
      expect(
        within(fresh).getByRole('combobox', { name: 'Select user' })
      ).toHaveValue('')
      expect(
        within(fresh).getByRole('combobox', {
          name: 'Select subscription plan',
        })
      ).toHaveValue('')
      expect(
        within(fresh).getByRole('switch', { name: 'Deduct from user balance' })
      ).not.toBeChecked()
      expect(
        within(fresh).getByRole('button', { name: 'Grant subscription' })
      ).toBeDisabled()
      expect(within(fresh).queryByText(/^Will charge/)).toBeNull()
      expect(post).not.toHaveBeenCalled()
    }
  )

  it.each(['account', 'session'] as const)(
    'a late page grant cannot close or clear the replacement %s grant choices',
    async (change) => {
      const user = userEvent.setup()
      let finish!: (response: SubscriptionResponse<unknown>) => void
      const pending = new Promise<SubscriptionResponse<unknown>>((resolve) => {
        finish = resolve
      })
      const post = vi.spyOn(api, 'post').mockReturnValue(pending)
      const success = vi.spyOn(toast, 'success')
      vi.mocked(api.get).mockImplementation(async (url) => {
        if (url === '/api/option/') {
          return {
            data: {
              success: true,
              data: [
                { key: 'payment_setting.compliance_confirmed', value: 'true' },
                {
                  key: 'payment_setting.compliance_terms_version',
                  value: 'v1',
                },
              ],
            },
          }
        }
        if (url === '/api/subscription/admin/plans') {
          return { data: { success: true, data: [grantPlan, teamPlan] } }
        }
        if (url.startsWith('/api/user/search?')) {
          const keyword = new URL(url, 'http://localhost').searchParams.get(
            'keyword'
          )
          const items =
            keyword === 'alice'
              ? [{ id: 7, username: 'alice', display_name: 'Alice Example' }]
              : [{ id: 8, username: 'bob', display_name: 'Bob Example' }]
          return {
            data: {
              success: true,
              data: { items, total: 1, page: 1, page_size: 20 },
            },
          }
        }
        throw new Error(`Unexpected GET ${url}`)
      })
      renderWithClient(<Subscriptions />)
      const open = screen.getByRole('button', { name: 'Grant subscription' })
      await waitFor(() => expect(open).toBeEnabled())
      await user.click(open)
      const dialog = await screen.findByRole('dialog', {
        name: 'Grant subscription',
      })
      await user.type(
        within(dialog).getByRole('combobox', { name: 'Select user' }),
        'alice'
      )
      await user.click(
        await screen.findByRole('option', { name: /alice.*ID: 7/ })
      )
      await user.click(
        within(dialog).getByRole('combobox', {
          name: 'Select subscription plan',
        })
      )
      await user.click(await screen.findByRole('option', { name: /Pro/ }))
      await user.click(
        within(dialog).getByRole('button', { name: 'Grant subscription' })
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
      if (!screen.queryByRole('dialog', { name: 'Grant subscription' })) {
        await user.click(
          screen.getByRole('button', { name: 'Grant subscription' })
        )
      }
      const fresh = await screen.findByRole('dialog', {
        name: 'Grant subscription',
      })
      const picker = within(fresh).getByRole('combobox', {
        name: 'Select user',
      })
      await waitFor(() => expect(picker).toBeEnabled())
      expect(picker).toHaveValue('')
      await user.type(picker, 'bob')
      await user.click(
        await screen.findByRole('option', { name: /bob.*ID: 8/ })
      )
      const planPicker = within(fresh).getByRole('combobox', {
        name: 'Select subscription plan',
      })
      await waitFor(() => expect(planPicker).toBeEnabled())
      await user.click(planPicker)
      await user.click(await screen.findByRole('option', { name: /Team/ }))
      await act(async () => {
        finish({
          data: {
            success: true,
            data: { message: 'Previous actor grant completed' },
          },
        })
        await pending
      })
      expect(fresh).toBeVisible()
      expect(picker).toHaveValue('bob')
      expect(planPicker).toHaveValue('Team ($12.5)')
      expect(
        within(fresh).getByRole('button', { name: 'Grant subscription' })
      ).toBeEnabled()
      expect(success).not.toHaveBeenCalled()
      expect(post.mock.calls).toEqual([
        [
          '/api/subscription/admin/users/7/subscriptions',
          { plan_id: 3 },
          expect.anything(),
        ],
      ])
      expectSingleUseSubscriptionMutation(post.mock.calls[0][2])
    }
  )

  it.each(['plans', 'users'] as const)(
    'a failed grant %s read exposes Retry and is not rendered as pending or a successful empty result',
    async (source) => {
      const user = userEvent.setup()
      const pending = pendingSubscriptionResponse<unknown>()
      let attempts = 0
      let grantOpened = false
      vi.mocked(api.get).mockImplementation(async (url) => {
        if (url === '/api/option/') {
          return {
            data: {
              success: true,
              data: [
                { key: 'payment_setting.compliance_confirmed', value: 'true' },
                {
                  key: 'payment_setting.compliance_terms_version',
                  value: 'v1',
                },
              ],
            },
          }
        }
        if (url === '/api/subscription/admin/plans') {
          // The page and the grant both read plans. Finish the page read
          // before opening the grant, then control its pending/retry response.
          if (source !== 'plans' || !grantOpened) {
            return {
              data: {
                success: true,
                data: source === 'plans' ? [] : [grantPlan],
              },
            }
          }
          attempts++
          return attempts === 1
            ? pending.promise
            : { data: { success: true, data: [] } }
        }
        if (url.startsWith('/api/user/search?')) {
          attempts++
          return attempts === 1
            ? pending.promise
            : {
                data: {
                  success: true,
                  data: { items: [], total: 0, page: 1, page_size: 20 },
                },
              }
        }
        throw new Error(`Unexpected GET ${url}`)
      })
      const post = vi
        .spyOn(api, 'post')
        .mockResolvedValue({ data: { success: true } })
      renderWithClient(<Subscriptions />)
      if (source === 'plans') {
        await screen.findByText('No subscription plans yet')
      } else await screen.findByText('Pro')
      const open = screen.getByRole('button', { name: 'Grant subscription' })
      await waitFor(() => expect(open).toBeEnabled())
      grantOpened = true
      await user.click(open)
      const dialog = await screen.findByRole('dialog', {
        name: 'Grant subscription',
      })
      const confirm = within(dialog).getByRole('button', {
        name: 'Grant subscription',
      })
      if (source === 'users') {
        await user.type(
          within(dialog).getByRole('combobox', { name: 'Select user' }),
          'absent'
        )
      }
      await waitFor(() => expect(attempts).toBe(1))
      expect(confirm).toBeDisabled()
      if (source === 'users') {
        expect(
          within(dialog).getByRole('combobox', { name: 'Select user' })
        ).toHaveAttribute('aria-expanded', 'true')
        expect(await screen.findByText('Loading...')).toBeVisible()
      }
      expect(screen.queryByText('No Users Found')).toBeNull()
      expect(within(dialog).queryByRole('button', { name: 'Retry' })).toBeNull()
      expect(within(dialog).queryByText('Retry')).toBeNull()
      await act(async () => {
        pending.resolve({
          data: { success: false, message: 'Grant choices unavailable' },
        })
        await pending.promise
      })
      expect(
        await within(dialog).findByText('Grant choices unavailable')
      ).toBeVisible()
      if (source === 'users') {
        expect(
          within(dialog).getByRole('combobox', { name: 'Select user' })
        ).toHaveAttribute('aria-expanded', 'true')
        expect(screen.queryByText('Loading...')).toBeNull()
      }
      expect(screen.queryByText('No Users Found')).toBeNull()
      if (source === 'users') {
        await user.keyboard('{Escape}')
      }
      expect(confirm).toBeDisabled()
      await user.click(within(dialog).getByRole('button', { name: 'Retry' }))
      await waitFor(() => expect(attempts).toBe(2))
      await waitFor(() =>
        expect(
          within(dialog).queryByText('Grant choices unavailable')
        ).toBeNull()
      )
      if (source === 'users') {
        await user.click(
          within(dialog).getByRole('combobox', { name: 'Select user' })
        )
        expect(await screen.findByText('No Users Found')).toBeVisible()
      } else {
        await user.click(
          within(dialog).getByRole('combobox', {
            name: 'Select subscription plan',
          })
        )
        expect(await screen.findByText('No results found')).toBeVisible()
      }
      expect(post).not.toHaveBeenCalled()
    }
  )

  it('exposes a retryable error state when the read fails', async () => {
    const get = vi.mocked(api.get)
    get.mockImplementation(async (url) => {
      if (url === '/api/subscription/admin/active-users') {
        throw new Error('read failed')
      }
      if (url === '/api/subscription/admin/plans') {
        return { data: { success: true, data: [] } }
      }
      throw new Error(`Unexpected GET ${url}`)
    })
    renderWithClient(<ActiveUsersTable />)

    expect(await screen.findByText('read failed')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeVisible()
  })
})

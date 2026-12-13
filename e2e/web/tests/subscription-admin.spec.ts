import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { BrowserContext } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAs, loginAsRoot, sessionHeaders } from './helpers/auth'

type Plan = { id: number; title: string; enabled: boolean }
type User = { id: number; username: string; quota: number; used_quota: number; group: string }
type Subscription = {
  id: number
  user_id: number
  plan_id: number
  source: string
  status: string
  start_time: number
  end_time: number
  amount_total: number
  amount_used: number
  last_reset_time: number
  next_reset_time: number
  created_at: number
  updated_at: number
}
type History = { subscription: Subscription }[]
type ActiveRow = {
  subscription_id: number
  user_id: number
  username: string
  plan_id: number
  plan_title: string
}
type ActivePage = { items: ActiveRow[]; total: number; page: number; page_size: number }

for (const entryPoint of ['page', 'server'] as const) {
  test(
    entryPoint === 'page'
      ? 'admins can grant, filter, and cancel a subscription from active users'
      : 'server plan filtering excludes a second entitlement and ordinary users cannot grant or cancel',
    async ({ page, browser }) => {
  await loginAsRoot(page)
  await apiRequest(page, '/api/option/payment_compliance', { method: 'POST', data: { confirmed: true } })

  const suffix = randomUUID().slice(0, 8)
  const username = `sub-${suffix}`
  const password = 'E2e-Subscription-Passw0rd!'
  const planTitle = `E2E Plan ${suffix}`
  const sentinelTitle = `E2E Sentinel ${suffix}`
  const plans: Plan[] = []
  let user: User | undefined
  let context: BrowserContext | undefined
  try {
    for (const title of [planTitle, sentinelTitle]) {
      const created = await apiRequest<Plan>(page, '/api/subscription/admin/plans', {
        method: 'POST',
        data: { plan: {
          title,
          subtitle: 'E2E subscription plan',
          price_amount: 0,
          currency: 'USD',
          duration_unit: 'month',
          duration_value: 1,
          custom_seconds: 0,
          quota_reset_period: 'never',
          quota_reset_custom_seconds: 0,
          enabled: true,
          sort_order: 0,
          allow_balance_pay: true,
          allow_wallet_overflow: true,
          max_purchase_per_user: 0,
          total_amount: 1000,
          upgrade_group: '',
          downgrade_group: '',
        } },
      })
      expect(created.data?.id).toBeGreaterThan(0)
      plans.push(created.data!)
    }
    const [plan, sentinelPlan] = plans
    await apiRequest(page, '/api/user/', {
      method: 'POST',
      data: { username, password, display_name: `E2E ${suffix}`, role: 1 },
    })
    const users = await apiRequest<{ items: User[] }>(page, '/api/user/search', { params: { keyword: username } })
    user = users.data?.items.find((entry) => entry.username === username)
    expect(user?.id).toBeGreaterThan(0)
    const userId = user!.id
    context = await browser.newContext({ locale: 'en-US', baseURL: new URL(page.url()).origin })
    const userPage = await context.newPage()
    await loginAs(userPage, username, password)
    const before = await apiRequest<User>(userPage, '/api/user/self')
    const originalHistory = await apiRequest<History>(page, `/api/subscription/admin/users/${userId}/subscriptions`)
    expect(originalHistory.data).toEqual([])

    // Real server authorization, not visibility of administrator buttons.
    for (const grant of [
      { path: `/api/subscription/admin/users/${userId}/subscriptions`, data: { plan_id: plan.id } },
      { path: '/api/subscription/admin/bind', data: { user_id: userId, plan_id: plan.id } },
    ]) {
      const denied = await userPage.request.post(new URL(grant.path, userPage.url()).toString(), {
        headers: { ...(await sessionHeaders(userPage)), Origin: new URL(userPage.url()).origin },
        data: grant.data,
        maxRedirects: 0,
        maxRetries: 0,
      })
      try {
        expect(denied.status()).toBe(403)
        expect(await denied.json()).toMatchObject({ success: false, code: 'AUTH_INSUFFICIENT_PRIVILEGE' })
      } finally {
        await denied.dispose()
      }
      const unchanged = await apiRequest<History>(page, `/api/subscription/admin/users/${userId}/subscriptions`)
      expect(unchanged.data).toEqual(originalHistory.data)
      const unchangedUser = await apiRequest<User>(userPage, '/api/user/self')
      expect(unchangedUser.data?.quota).toBe(before.data?.quota)
      expect(unchangedUser.data?.used_quota).toBe(before.data?.used_quota)
      expect(unchangedUser.data?.group).toBe(before.data?.group)
    }

    // A second real entitlement makes both plan exclusion and count observable.
    await apiRequest(page, `/api/subscription/admin/users/${userId}/subscriptions`, {
      method: 'POST', data: { plan_id: sentinelPlan.id },
    })
    const sentinelHistory = await apiRequest<History>(page, `/api/subscription/admin/users/${userId}/subscriptions`)
    expect(sentinelHistory.data).toHaveLength(1)
    const sentinelSubscription = sentinelHistory.data![0].subscription
    expect(sentinelSubscription.plan_id).toBe(sentinelPlan.id)
    expect(sentinelSubscription.status).toBe('active')

    if (entryPoint === 'page') {
      await page.goto('/subscriptions/')
      await page.getByRole('tab', { name: 'active users' }).click()
      const panel = page.getByRole('tabpanel', { name: 'active users' })
      await expect(panel).toBeVisible()
      await expect(panel.getByRole('row').filter({ hasText: username })).toHaveCount(1)
      await page.getByRole('button', { name: 'Grant subscription', exact: true }).click()
      const dialog = page.getByRole('dialog', { name: 'Grant subscription', exact: true })
      await dialog.getByRole('combobox', { name: 'Select user' }).fill(username)
      await page.getByRole('option', { name: new RegExp(`${username}.*ID:`) }).click()
      await dialog.getByRole('combobox', { name: 'Select subscription plan' }).click()
      await page.getByRole('option', { name: new RegExp(planTitle) }).click()
      await expect(dialog.getByRole('switch', { name: 'Deduct from user balance' })).not.toBeChecked()
      const grantedResponse = page.waitForResponse((response) =>
        new URL(response.url()).origin === new URL(page.url()).origin &&
        new URL(response.url()).pathname === `/api/subscription/admin/users/${userId}/subscriptions` && response.request().method() === 'POST'
      )
      await dialog.getByRole('button', { name: 'Grant subscription', exact: true }).click()
      const granted = await grantedResponse
      expect(granted.ok()).toBe(true)
      expect(await granted.json()).toMatchObject({ success: true })
      expect(granted.request().postDataJSON()).toEqual({ plan_id: plan.id })
      await expect(dialog).toHaveCount(0)
    } else {
      await apiRequest(page, `/api/subscription/admin/users/${userId}/subscriptions`, {
        method: 'POST', data: { plan_id: plan.id },
      })
      await page.goto('/subscriptions/')
      await page.getByRole('tab', { name: 'active users' }).click()
    }
    const panel = page.getByRole('tabpanel', { name: 'active users' })
    await expect(panel.getByRole('row').filter({ hasText: username })).toHaveCount(2)
    const grantedRow = panel.getByRole('row').filter({ hasText: username }).filter({ hasText: planTitle })
    await expect(grantedRow).toHaveCount(1)
    await expect(grantedRow).toContainText(planTitle)

    const history = await apiRequest<History>(page, `/api/subscription/admin/users/${userId}/subscriptions`)
    expect(history.data).toHaveLength(2)
    const subscription = history.data!.find((entry) => entry.subscription.plan_id === plan.id)?.subscription
    expect(subscription).toBeDefined()
    const subscriptionId = subscription!.id
    expect(subscription!.status).toBe('active')
    expect(subscription!.source).toBe('admin')
    expect(subscriptionId).not.toBe(sentinelSubscription.id)

    const beforeDeniedCancel = await apiRequest<User>(userPage, '/api/user/self')
    const deniedCancel = await userPage.request.post(new URL(`/api/subscription/admin/user_subscriptions/${subscriptionId}/invalidate`, userPage.url()).toString(), {
      headers: { ...(await sessionHeaders(userPage)), Origin: new URL(userPage.url()).origin },
      maxRedirects: 0,
      maxRetries: 0,
    })
    try {
      expect(deniedCancel.status()).toBe(403)
      expect(await deniedCancel.json()).toMatchObject({ success: false, code: 'AUTH_INSUFFICIENT_PRIVILEGE' })
    } finally {
      await deniedCancel.dispose()
    }
    const historyAfterDenial = await apiRequest<History>(page, `/api/subscription/admin/users/${userId}/subscriptions`)
    expect(historyAfterDenial.data).toEqual(history.data)
    const afterDeniedCancel = await apiRequest<User>(userPage, '/api/user/self')
    expect(afterDeniedCancel.data?.quota).toBe(beforeDeniedCancel.data?.quota)
    expect(afterDeniedCancel.data?.used_quota).toBe(beforeDeniedCancel.data?.used_quota)
    expect(afterDeniedCancel.data?.group).toBe(beforeDeniedCancel.data?.group)

    const unfiltered = await apiRequest<ActivePage>(page, '/api/subscription/admin/active-users', { params: { p: 1, page_size: 100 } })
    expect(unfiltered.data?.items.filter((row) => row.user_id === userId).map((row) => row.subscription_id).sort((a, b) => a - b)).toEqual([subscriptionId, sentinelSubscription.id].sort((a, b) => a - b))
    expect(unfiltered.data!.total).toBeGreaterThanOrEqual(2)
    // Exercise the existing HTTP query independently of the missing page
    // controls, without changing the model's four-argument compilation boundary.
    const selected = await apiRequest<ActivePage>(page, '/api/subscription/admin/active-users', { params: { p: 1, page_size: 20, plan_id: plan.id } })
    expect(selected.data?.total).toBe(1)
    expect(selected.data?.items.map((row) => row.subscription_id)).toEqual([subscriptionId])
    const outsidePage = await apiRequest<ActivePage>(page, '/api/subscription/admin/active-users', { params: { p: 2, page_size: 1, plan_id: plan.id } })
    expect(outsidePage.data).toMatchObject({ items: [], total: 1, page: 2, page_size: 1 })
    if (entryPoint === 'server') {
      const origin = new URL(page.url()).origin
      for (const query of [
        'plan_id=',
        'plan_id=0',
        'plan_id=-1',
        'plan_id=not-a-plan',
        `plan_id=${plan.id}&plan_id=${sentinelPlan.id}`,
      ]) {
        const invalid = await page.request.get(
          new URL(
            `/api/subscription/admin/active-users?p=1&page_size=20&${query}`,
            origin
          ).toString(),
          {
            headers: { ...(await sessionHeaders(page)), Origin: origin },
            maxRedirects: 0,
            maxRetries: 0,
          }
        )
        try {
          // Console validation failures use HTTP 200 with a failed envelope.
          expect(invalid.status()).toBe(200)
          const body = await invalid.json()
          expect(body).toMatchObject({
            success: false,
            message_key: 'Invalid parameters',
          })
          expect(body).not.toHaveProperty('data')
        } finally {
          await invalid.dispose()
        }
      }
    }

    if (entryPoint === 'page') {
      const filterResponse = page.waitForResponse((response) => {
        const url = new URL(response.url())
        return url.origin === new URL(page.url()).origin && url.pathname === '/api/subscription/admin/active-users' && url.searchParams.get('plan_id') === String(plan.id) && response.request().method() === 'GET'
      })
      await panel.getByRole('button', { name: 'Plan', exact: true }).click()
      await page.getByRole('option', { name: planTitle, exact: true }).click()
      await page.keyboard.press('Escape')
      const filtered = await filterResponse
      expect(filtered.ok()).toBe(true)
      const filteredBody = await filtered.json()
      expect(filteredBody.success).toBe(true)
      expect(filteredBody.data.total).toBe(1)
      expect(filteredBody.data.items).toEqual([expect.objectContaining({ subscription_id: subscriptionId, user_id: userId, plan_id: plan.id, plan_title: planTitle })])
      await expect(panel.getByRole('row').filter({ hasText: username })).toHaveCount(1)
      await expect(panel.getByRole('row').filter({ hasText: sentinelTitle })).toHaveCount(0)
    }

    const beforeCancel = Math.floor(Date.now() / 1000)
    if (entryPoint === 'page') {
      const cancelResponse = page.waitForResponse((response) =>
        new URL(response.url()).origin === new URL(page.url()).origin &&
        new URL(response.url()).pathname === `/api/subscription/admin/user_subscriptions/${subscriptionId}/invalidate` && response.request().method() === 'POST'
      )
      await grantedRow.getByRole('button', { name: `Cancel subscription of ${username}` }).click()
      await page.getByRole('alertdialog').getByRole('button', { name: 'Confirm cancel', exact: true }).click()
      const cancelled = await cancelResponse
      expect(cancelled.ok()).toBe(true)
      expect(await cancelled.json()).toMatchObject({ success: true })
      await expect(panel.getByRole('row').filter({ hasText: username })).toHaveCount(0)
    } else {
      await apiRequest(page, `/api/subscription/admin/user_subscriptions/${subscriptionId}/invalidate`, { method: 'POST' })
    }
    const afterCancel = Math.floor(Date.now() / 1000)
    const cancelledHistory = await apiRequest<History>(page, `/api/subscription/admin/users/${userId}/subscriptions`)
    expect(cancelledHistory.data).toHaveLength(2)
    const retained = cancelledHistory.data!.find((entry) => entry.subscription.id === subscriptionId)?.subscription
    expect(retained).toBeDefined()
    expect(retained!.status).toBe('cancelled')
    expect(retained!.end_time).toBeGreaterThanOrEqual(beforeCancel)
    expect(retained!.end_time).toBeLessThanOrEqual(afterCancel)
    expect(retained!.updated_at).toBeGreaterThanOrEqual(beforeCancel)
    expect(retained!.updated_at).toBeLessThanOrEqual(afterCancel)
    expect(retained).toEqual({ ...subscription, status: 'cancelled', end_time: retained!.end_time, updated_at: retained!.updated_at })
    expect(cancelledHistory.data!.find((entry) => entry.subscription.id === sentinelSubscription.id)?.subscription).toEqual(sentinelSubscription)
    const after = await apiRequest<User>(userPage, '/api/user/self')
    expect(after.data?.quota).toBe(before.data?.quota)
    expect(after.data?.used_quota).toBe(before.data?.used_quota)
    expect(after.data?.group).toBe(before.data?.group)

    await page.reload()
    const reloadResponse = page.waitForResponse((response) =>
      new URL(response.url()).origin === new URL(page.url()).origin &&
      new URL(response.url()).pathname === '/api/subscription/admin/active-users' && response.request().method() === 'GET'
    )
    await page.getByRole('tab', { name: 'active users' }).click()
    const reloaded = await reloadResponse
    expect(reloaded.ok()).toBe(true)
    const reloadBody = await reloaded.json()
    expect(reloadBody.success).toBe(true)
    expect(reloadBody.data.items.filter((row: ActiveRow) => row.user_id === userId).map((row: ActiveRow) => row.subscription_id)).toEqual([sentinelSubscription.id])
    const reloadedPanel = page.getByRole('tabpanel', { name: 'active users' })
    await expect(reloadedPanel.getByRole('row').filter({ hasText: username }).filter({ hasText: planTitle })).toHaveCount(0)
    await expect(reloadedPanel.getByRole('row').filter({ hasText: username }).filter({ hasText: sentinelTitle })).toHaveCount(1)
    const cancelledSelection = await apiRequest<ActivePage>(page, '/api/subscription/admin/active-users', { params: { p: 1, page_size: 20, plan_id: plan.id } })
    expect(cancelledSelection.data).toMatchObject({ items: [], total: 0 })
    const sentinelSelection = await apiRequest<ActivePage>(page, '/api/subscription/admin/active-users', { params: { p: 1, page_size: 20, plan_id: sentinelPlan.id } })
    expect(sentinelSelection.data?.total).toBe(1)
    expect(sentinelSelection.data?.items.map((row) => row.subscription_id)).toEqual([sentinelSubscription.id])
    const reloadedHistory = await apiRequest<History>(page, `/api/subscription/admin/users/${userId}/subscriptions`)
    expect(reloadedHistory.data).toEqual(cancelledHistory.data)
  } finally {
    const cleanupFailures: unknown[] = []
    try {
      await context?.close()
    } catch (error) {
      cleanupFailures.push(error)
    }
    try {
      if (!user) {
        const users = await apiRequest<{ items: User[] }>(page, '/api/user/search', { params: { keyword: username } })
        user = users.data?.items.find((entry) => entry.username === username)
      }
      if (user) {
        const subscriptions = await apiRequest<History>(page, `/api/subscription/admin/users/${user.id}/subscriptions`)
        for (const entry of subscriptions.data ?? []) {
          await apiRequest(page, `/api/subscription/admin/user_subscriptions/${entry.subscription.id}`, { method: 'DELETE' })
        }
        const remaining = await apiRequest<History>(page, `/api/subscription/admin/users/${user.id}/subscriptions`)
        expect(remaining.data).toEqual([])
      }
    } catch (error) {
      cleanupFailures.push(error)
    }
    for (const plan of plans) {
      try {
        await apiRequest(page, `/api/subscription/admin/plans/${plan.id}`, { method: 'PATCH', data: { enabled: false } })
      } catch (error) {
        cleanupFailures.push(error)
      }
    }
    try {
      if (user) {
        // Reuse main's target/session-bound, expiring proof chain. Neither the
        // password verification nor the proof-consuming DELETE is replayed.
        const proof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
          method: 'POST',
          data: {
            scope: 'admin.user.delete',
            context: { user_id: user.id },
            method: 'password',
            password: process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
          },
        })
        expect(proof.data?.proof_token).toBeTruthy()
        await apiRequest(page, `/api/user/${user.id}`, { method: 'DELETE', headers: { 'X-Security-Proof': proof.data!.proof_token } })
        const remaining = await apiRequest<{ items: User[] }>(page, '/api/user/search', { params: { keyword: username } })
        expect(remaining.data?.items.some((entry) => entry.username === username)).toBe(false)
      }
    } catch (error) {
      cleanupFailures.push(error)
    }
    expect(cleanupFailures).toEqual([])
  }
    }
  )
}

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

test(
  'admins can grant, filter, and cancel a subscription from active users',
  async ({ page }) => {
    await loginAsRoot(page)

    const suffix = Date.now().toString()
    const username = `se${suffix}`
    const planTitle = `E2E Plan ${suffix}`

    await apiRequest(page, '/api/option/payment_compliance', {
      method: 'POST',
      data: { confirmed: true },
    })

    const createdPlan = await apiRequest<{ id: number }>(
      page,
      '/api/subscription/admin/plans',
      {
        method: 'POST',
        data: {
          plan: {
            title: planTitle,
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
            total_amount: 0,
            upgrade_group: '',
            downgrade_group: '',
          },
        },
      }
    )
    const planId = createdPlan.data?.id
    expect(planId).toBeGreaterThan(0)

    await apiRequest(page, '/api/user/', {
      method: 'POST',
      data: {
        username,
        password: 'E2e-Subscription-Passw0rd!',
        display_name: `E2E User ${suffix}`,
        role: 1,
      },
    })

    await page.goto('/subscriptions/')
    await page.getByRole('tab', { name: 'active users' }).click()
    const activeUsersPanel = page.getByRole('tabpanel', {
      name: 'active users',
    })
    await expect(activeUsersPanel).toBeVisible()

    await page.getByRole('button', { name: 'Grant subscription' }).click()
    const grantDialog = page.getByRole('dialog', {
      name: 'Grant subscription',
    })
    const userPicker = grantDialog.getByRole('combobox', {
      name: 'Select user',
    })
    await userPicker.fill(username)
    await page
      .getByRole('option', { name: new RegExp(`${username}.*ID:`) })
      .click()

    const planPicker = grantDialog.getByRole('combobox', {
      name: 'Select subscription plan',
    })
    await planPicker.click()
    await page.getByRole('option', { name: new RegExp(planTitle) }).click()
    await grantDialog
      .getByRole('button', { name: 'Grant subscription', exact: true })
      .click()
    await expect(grantDialog).toHaveCount(0)

    const grantedRow = activeUsersPanel
      .getByRole('row')
      .filter({ hasText: username })
    await expect(grantedRow).toHaveCount(1)
    await expect(grantedRow).toContainText(planTitle)

    const filteredResponse = page.waitForResponse((response) => {
      const url = new URL(response.url())
      return (
        url.pathname === '/api/subscription/admin/active-users' &&
        url.searchParams.get('plan_id') === String(planId)
      )
    })
    await page.getByRole('button', { name: 'Plan', exact: true }).click()
    await page.getByRole('option', { name: new RegExp(planTitle) }).click()
    await expect((await filteredResponse).ok()).toBeTruthy()
    await expect(
      activeUsersPanel.getByRole('row').filter({ hasText: username })
    ).toHaveCount(1)

    const cancelResponse = page.waitForResponse((response) => {
      const pathname = new URL(response.url()).pathname
      return (
        pathname.startsWith('/api/subscription/admin/user_subscriptions/') &&
        pathname.endsWith('/invalidate')
      )
    })
    await grantedRow
      .getByRole('button', { name: `Cancel subscription of ${username}` })
      .click()
    const confirmDialog = page.getByRole('alertdialog')
    await confirmDialog
      .getByRole('button', { name: 'Confirm cancel' })
      .click()
    await expect((await cancelResponse).ok()).toBeTruthy()
    await expect(
      activeUsersPanel.getByRole('row').filter({ hasText: username })
    ).toHaveCount(0)

    await page.reload()
    await page.getByRole('tab', { name: 'active users' }).click()
    const reloadedActiveUsersPanel = page.getByRole('tabpanel', {
      name: 'active users',
    })
    await expect(
      reloadedActiveUsersPanel.getByRole('row').filter({ hasText: username })
    ).toHaveCount(0)
  }
)

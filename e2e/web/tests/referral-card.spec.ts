import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

test('the saved referral display setting hides and restores only the Wallet card', async ({ page }) => {
  await loginAsRoot(page)
  const options = await apiRequest<Array<{ key: string; value: string }>>(
    page,
    '/api/option/'
  )
  const original = options.data?.find((option) => option.key === 'AffiliateCardEnabled')
  expect(original).toBeDefined()

  try {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: { options: [{ key: 'AffiliateCardEnabled', value: true }] },
    })
    await page.goto('/wallet')
    await expect(page.getByRole('heading', { name: 'Wallet', exact: true })).toBeVisible()
    const referralCard = page.getByRole('heading', { name: 'Referral Program', exact: true })
    await expect(referralCard).toBeVisible()

    const statusBefore = await apiRequest<{ affiliate_link_enabled: boolean }>(page, '/api/status')
    const affiliateBefore = await apiRequest<string>(page, '/api/user/aff')
    const rewardsBefore = await apiRequest<{
      aff_code: string
      aff_count: number
      aff_quota: number
      aff_history_quota: number
    }>(page, '/api/user/self')
    expect(affiliateBefore.data).toBeTruthy()
    expect(rewardsBefore.data).toBeDefined()

    for (const enabled of [false, true]) {
      await page.goto('/system-settings/billing/quota')
      const displaySwitch = page.getByRole('switch', {
        name: 'Show the referral card in Wallet',
        exact: true,
      })
      await expect(displaySwitch).toBeVisible()
      await expect(displaySwitch).toHaveAttribute('aria-checked', String(!enabled))
      const attributionSwitch = page.getByRole('switch', {
        name: 'Allow referral links',
        exact: true,
      })
      await expect(page.getByRole('spinbutton', { name: 'Inviter Reward', exact: true })).toBeVisible()
      await expect(page.getByRole('spinbutton', { name: 'Invitee Reward', exact: true })).toBeVisible()
      await expect(displaySwitch).toHaveAccessibleDescription(
        'Display only. Turning it off hides the referral card; links, attribution and stored rewards are unchanged.'
      )
      await page.goto('/system-settings/auth/basic-auth')
      await expect(page.getByRole('switch', {
        name: 'Show the referral card in Wallet',
        exact: true,
      })).toHaveCount(0)
      await expect(
        page.getByRole('switch', {
          name: 'Allow referral links',
          exact: true,
        })
      ).toHaveAttribute('aria-checked', String(statusBefore.data?.affiliate_link_enabled))
      await page.goto('/system-settings/billing/quota')
      await page
        .getByRole('switch', { name: 'Show the referral card in Wallet', exact: true })
        .click()
      await expect(displaySwitch).toHaveAttribute('aria-checked', String(enabled))

      const savedResponse = page.waitForResponse((response) =>
        new URL(response.url()).pathname === '/api/option/batch' &&
        response.request().method() === 'PUT'
      )
      await page.getByRole('button', { name: 'Save Changes', exact: true }).click()
      const saved = await savedResponse
      expect(saved.ok()).toBe(true)
      expect(saved.request().postDataJSON()).toEqual({
        options: [{ key: 'AffiliateCardEnabled', value: enabled }],
      })
      expect((await saved.json() as { success: boolean }).success).toBe(true)
      await expect(displaySwitch).toHaveAttribute('aria-checked', String(enabled))
      await page.goto('/system-settings/auth/basic-auth')
      await expect(page.getByRole('switch', {
        name: 'Show the referral card in Wallet',
        exact: true,
      })).toHaveCount(0)
      await page.goto('/system-settings/billing/quota')
      await page.reload()
      await expect(
        page.getByRole('switch', { name: 'Show the referral card in Wallet', exact: true })
      ).toHaveAttribute('aria-checked', String(enabled))
      await page.goto('/wallet')
      await expect(page.getByRole('heading', { name: 'Wallet', exact: true })).toBeVisible()
      if (enabled) {
        await expect(referralCard).toBeVisible()
      } else {
        await expect(referralCard).toHaveCount(0)
      }
      await page.reload()
      await expect(page.getByRole('heading', { name: 'Wallet', exact: true })).toBeVisible()
      if (enabled) {
        await expect(referralCard).toBeVisible()
      } else {
        await expect(referralCard).toHaveCount(0)
      }

      const statusAfter = await apiRequest<{
        affiliate_card_enabled: boolean
        affiliate_link_enabled: boolean
      }>(page, '/api/status')
      expect(statusAfter.data?.affiliate_card_enabled).toBe(enabled)
      expect(statusAfter.data?.affiliate_link_enabled).toBe(statusBefore.data?.affiliate_link_enabled)
      const affiliateAfter = await apiRequest<string>(page, '/api/user/aff')
      expect(affiliateAfter.data).toBe(affiliateBefore.data)
      const rewardsAfter = await apiRequest<typeof rewardsBefore.data>(page, '/api/user/self')
      expect(rewardsAfter.data).toMatchObject({
        aff_code: rewardsBefore.data?.aff_code,
        aff_count: rewardsBefore.data?.aff_count,
        aff_quota: rewardsBefore.data?.aff_quota,
        aff_history_quota: rewardsBefore.data?.aff_history_quota,
      })
    }
  } finally {
    if (original) {
      await apiRequest(page, '/api/option/batch', {
        method: 'PUT',
        data: { options: [{ key: 'AffiliateCardEnabled', value: original.value }] },
      })
    }
  }
})

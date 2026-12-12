import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SavedOption = { key: string; value: string }

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`Wallet calendar at ${width}px ${theme} has square days and aligned funding cards`, async ({ page }, testInfo) => {
      await page.setViewportSize({ width, height: 1000 })
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' })
      await page.addInitScript(() => {
        localStorage.setItem('newapi:theme:v1:mode', 'system')
      })
      await loginAsRoot(page)
      const options = await apiRequest<SavedOption[]>(page, '/api/option/')
      const checkinOption = options.data?.find((option) => option.key === 'checkin_setting.enabled')
      if (!checkinOption) throw new Error('The check-in setting is missing')
      try {
        await apiRequest(page, '/api/option/batch', {
          method: 'PUT',
          data: { options: [{ key: checkinOption.key, value: true }] },
        })
        await page.goto('/wallet')
        await expect(page.getByRole('heading', { name: 'Wallet', exact: true })).toBeVisible()
        await expect(page.locator('html')).toHaveClass(new RegExp(`(^|\\s)${theme}(\\s|$)`))
        const calendar = page.locator('[data-slot="card"]').filter({
          has: page.getByRole('heading', { name: 'Daily Check-in', exact: true }),
        })
        const funds = page.locator('#wallet-add-funds > [data-slot="card"]')
        await expect(calendar).toBeVisible()
        await expect(funds.getByText('Add Funds', { exact: true })).toBeVisible()
        if (!(await calendar.getByText('Total check-ins', { exact: true }).isVisible())) {
          await calendar.getByRole('button', { name: /Daily Check-in/ }).click()
        }
        await expect(calendar.getByText('Total check-ins', { exact: true })).toBeVisible()

        // Save the real baseline/fixed layout even when a later regression
        // assertion fails. No browser response or computed style is replaced.
        await calendar.scrollIntoViewIfNeeded()
        await page.screenshot({
          path: testInfo.outputPath(`wallet-calendar-${width}-${theme}.png`),
          fullPage: true,
          animations: 'disabled',
        })
        for (const removed of [
          'You can only check in once per day',
          'Rewards will be added directly to your balance',
          'Do not repeat check-in; only once per day',
        ]) {
          await expect(calendar.getByText(removed, { exact: true })).toHaveCount(0)
        }
        await expect(calendar.getByRole('list')).toHaveCount(0)
        expect(await calendar.getByText('Check in daily to receive random quota rewards', { exact: true }).count()).toBeLessThanOrEqual(1)
        const days = calendar.getByRole('button', { name: /^\d{1,2}$/ })
        await expect(days.first()).toBeVisible()
        const dayGeometry = await days.evaluateAll((buttons) => buttons.map((button) => {
          const bounds = button.getBoundingClientRect()
          return { width: bounds.width, height: bounds.height }
        }))
        expect(dayGeometry.length).toBeGreaterThanOrEqual(28)
        for (const day of dayGeometry) {
          expect(day.width).toBeGreaterThan(20)
          expect(day.width).toBeLessThanOrEqual(64)
          expect(Math.abs(day.width - day.height)).toBeLessThanOrEqual(1)
        }

        // Measure both cards without an intervening scroll: separately
        // scrolling each locator would mask a genuine alignment regression.
        const calendarBounds = await calendar.boundingBox()
        const fundsBounds = await funds.boundingBox()
        if (!calendarBounds || !fundsBounds) {
          throw new Error('Wallet card geometry is unavailable')
        }
        if (width === 1440) {
          expect(Math.abs(calendarBounds.y - fundsBounds.y)).toBeLessThanOrEqual(1)
          expect(Math.abs(calendarBounds.height - fundsBounds.height)).toBeLessThanOrEqual(1)
          expect(Math.abs(calendarBounds.width - fundsBounds.width)).toBeLessThanOrEqual(1)
          expect(fundsBounds.x + fundsBounds.width).toBeLessThanOrEqual(calendarBounds.x)
        } else {
          expect(fundsBounds.y).toBeGreaterThanOrEqual(calendarBounds.y + calendarBounds.height)
        }
        for (const card of [calendar, funds]) {
          expect(await card.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
          const bounds = await card.boundingBox()
          if (!bounds) throw new Error('Wallet card bounds are unavailable')
          expect(bounds.x).toBeGreaterThanOrEqual(0)
          expect(bounds.x + bounds.width).toBeLessThanOrEqual(width + 1)
        }
        await page.reload()
        await expect(calendar).toBeVisible()
        await funds.getByRole('button', { name: 'Order History', exact: true }).click()
        await expect(page.getByRole('dialog', { name: 'Billing History', exact: true })).toBeVisible()
        await page.keyboard.press('Escape')
        await expect(page.getByRole('dialog', { name: 'Billing History', exact: true })).toHaveCount(0)
      } finally {
        await apiRequest(page, '/api/option/batch', {
          method: 'PUT',
          data: { options: [checkinOption] },
        })
      }
    })
  }
}

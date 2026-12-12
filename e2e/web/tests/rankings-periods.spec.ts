import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

const periods = [
  ['calendar_today', 'Today'],
  ['calendar_week', 'This week'],
  ['calendar_month', 'This month'],
  ['calendar_year', 'This year'],
  ['rolling_24h', 'Last 24 hours'],
  ['rolling_7d', 'Last 7 days'],
  ['rolling_30d', 'Last 30 days'],
  ['rolling_365d', 'Last 365 days'],
  ['all', 'All time'],
] as const

for (const width of [1440, 375]) {
  test(`rankings calendar and rolling periods survive reload with real API requests at ${width}px`, async ({ page }, testInfo) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const loaded = page.waitForResponse((response) => {
      const url = new URL(response.url())
      return url.pathname === '/api/rankings' && url.searchParams.get('period') === 'rolling_7d'
    })
    await page.goto('/rankings')
    expect((await loaded).ok()).toBe(true)
    await expect(page.getByRole('heading', { name: 'Rankings', exact: true })).toBeVisible()
    const selector = page.getByRole('combobox', { name: 'Period', exact: true })
    await expect(selector).toHaveText('Last 7 days')

    for (const [period, label] of periods) {
      await selector.click()
      await expect(page.getByRole('option')).toHaveCount(9)
      const option = page.getByRole('option', { name: label, exact: true })
      await expect(option).toBeVisible()
      await option.click()
      await expect.poll(() => new URL(page.url()).searchParams.get('period')).toBe(period)
      await expect(selector).toHaveText(label)
      const reloaded = page.waitForResponse((response) => {
        const url = new URL(response.url())
        return url.pathname === '/api/rankings' && url.searchParams.get('period') === period
      })
      await page.reload()
      const response = await reloaded
      expect(response.ok()).toBe(true)
      expect((await response.json() as { success: boolean }).success).toBe(true)
      await expect(selector).toHaveText(label)
      await expect(page.getByText('Unable to load rankings', { exact: true })).toHaveCount(0)
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)

      // The drawer endpoint must accept exactly the same period contract. No
      // route fulfillment, direct DB writes, or fabricated ranking data.
      const usage = await apiRequest<{ period: string; start_time: number; end_time: number }>(page, '/api/rankings/model-usage', {
        params: { model: 'r50-period-empty-fixture', period },
      })
      expect(usage.data?.period).toBe(period)
      expect(usage.data?.start_time).toBeGreaterThanOrEqual(0)
      expect(usage.data?.end_time).toBeGreaterThanOrEqual(usage.data!.start_time)
      if (period === 'calendar_month' || period === 'rolling_7d') {
        await page.screenshot({ path: testInfo.outputPath(`rankings-${period}-${width}.png`), fullPage: true })
      }
    }

    // Exercise the shared selector's keyboard path, not a second mobile control.
    await selector.focus()
    await page.keyboard.press('Enter')
    await expect(page.getByRole('listbox')).toBeVisible()
    await page.keyboard.press('Home')
    await page.keyboard.press('Enter')
    await expect.poll(() => new URL(page.url()).searchParams.get('period')).toBe('calendar_today')
    await expect(selector).toHaveText('Today')
  })
}

test('old rankings URLs keep their rolling meaning instead of becoming calendar windows', async ({ page }) => {
  await loginAsRoot(page)
  for (const [legacy, canonical, label] of [
    ['today', 'rolling_24h', 'Last 24 hours'],
    ['week', 'rolling_7d', 'Last 7 days'],
    ['month', 'rolling_30d', 'Last 30 days'],
    ['year', 'rolling_365d', 'Last 365 days'],
  ]) {
    const loaded = page.waitForResponse((response) => {
      const url = new URL(response.url())
      return url.pathname === '/api/rankings' && url.searchParams.get('period') === canonical
    })
    await page.goto(`/rankings?period=${legacy}`)
    expect((await loaded).ok()).toBe(true)
    await expect(page.getByRole('combobox', { name: 'Period', exact: true })).toHaveText(label)
  }
})

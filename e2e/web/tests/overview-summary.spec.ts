import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SiteSummary = {
  generated_at: number
  start_timestamp: number
  end_timestamp: number
  last_24h: { quota: number; token_used: number; count: number }
  historical: { quota: number; count: number }
  trend: { created_at: number; quota?: number; token_used?: number; count?: number }[]
  recent_coverage: { complete: boolean }
  historical_coverage: { complete: boolean }
}

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`Overview personal and site comparison uses the real summary at ${width}px ${theme}`, async ({ page }, testInfo) => {
      await page.setViewportSize({ width, height: 1000 })
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' })
      await page.addInitScript(() => {
        localStorage.setItem('newapi:theme:v1:mode', 'system')
      })
      await loginAsRoot(page)
      const summaryResponse = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/data/site-summary')
      await page.goto('/dashboard/overview')
      const response = await summaryResponse
      expect(response.ok()).toBe(true)
      const summary = await response.json() as { success: boolean; data: SiteSummary }
      expect(summary.success).toBe(true)
      const params = new URL(response.url()).searchParams
      expect(summary.data.start_timestamp).toBe(Number(params.get('start_timestamp')))
      expect(summary.data.end_timestamp).toBe(Number(params.get('end_timestamp')))
      const snapshot = await apiRequest<SiteSummary>(page, `/api/data/site-summary?${params}`)
      expect(snapshot.data?.generated_at).toBe(summary.data.generated_at)
      expect(snapshot.data?.last_24h).toEqual(summary.data.last_24h)
      expect(snapshot.data?.historical).toEqual(summary.data.historical)
      await expect(page.locator('html')).toHaveClass(new RegExp(theme))
      for (const title of ['Last 24h usage', 'Last 24h tokens', 'Historical Usage', 'Request Count']) {
        const card = page.getByRole('article', { name: title, exact: true })
        await expect(card.getByText('Personal', { exact: true })).toBeVisible()
        await expect(card.getByText(/^Site-wide(?: \(observed\))?$/)).toBeVisible()
        const detail = card.locator('[data-slot="stat-card-details"]')
        await expect(detail).toBeVisible()
        await expect(detail).not.toContainText(/NaN|Infinity/)
        expect(await card.evaluate((element) => element.scrollWidth <= element.clientWidth + 1)).toBe(true)
        const bounds = await card.boundingBox()
        if (!bounds) throw new Error('Summary card has no bounds')
        expect(bounds.x).toBeGreaterThanOrEqual(0)
        expect(bounds.x + bounds.width).toBeLessThanOrEqual(width)
      }
      await page.screenshot({ path: testInfo.outputPath(`overview-summary-${width}-${theme}.png`), animations: 'disabled', fullPage: true })
      await page.reload()
      await expect(page.getByRole('article').filter({ hasText: /^.*Site-wide/s })).toHaveCount(4)
    })
  }
}

import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

for (const viewport of [
  { name: 'desktop', width: 1440, height: 1000, touch: false },
  { name: 'mobile', width: 375, height: 844, touch: true },
]) {
  test.describe(`fingerprint channel Retry ${viewport.name}`, () => {
    test.use({
      viewport: { width: viewport.width, height: viewport.height },
      isMobile: viewport.touch,
      hasTouch: viewport.touch,
    })

    test('retries a failed candidate read inside the open picker and selects the real channel without paid work', async ({ page }, testInfo) => {
      test.setTimeout(90_000)
      await loginAsRoot(page)
      const name = `selector-retry-${randomUUID().slice(0, 8)}`
      let channelId: number | undefined
      let failCandidates = true
      let candidateReads = 0
      let paidStarts = 0
      const optionsPattern = '**/api/channel/options*'
      page.on('request', (request) => {
        if (request.method() === 'POST' &&
          /^\/api\/channel\/\d+\/fingerprint$/.test(new URL(request.url()).pathname)) {
          paidStarts += 1
        }
      })
      try {
        const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
          method: 'POST',
          data: {
            mode: 'single',
            channel: {
              name,
              type: 1,
              key: `sk-e2e-${name}`,
              models: 'gpt-4o',
              group: 'default',
            },
          },
        })
        expect(created.data?.ids).toHaveLength(1)
        channelId = created.data!.ids[0]
        // Only the failed candidate read is injected. Retry, selected hydration,
        // model metadata, authentication and the recovered page use the real app.
        await page.route(optionsPattern, async (route) => {
          const url = new URL(route.request().url())
          if (!url.searchParams.has('ids')) {
            candidateReads += 1
            if (failCandidates) {
              await route.fulfill({
                status: 200,
                contentType: 'application/json',
                body: JSON.stringify({
                  success: false,
                  message: 'Channel options are temporarily unavailable',
                }),
              })
              return
            }
          }
          await route.continue()
        })
        await page.goto('/service-status/fingerprint')
        const input = page.locator('#fingerprint-channel')
        await expect(page.getByRole('combobox', { name: 'Channel', exact: true })).toBeVisible()
        expect(candidateReads).toBe(0)
        await input.click()
        const popup = page.locator('[data-slot="combobox-content"]:visible')
        await expect(popup.getByText('Channel options are temporarily unavailable', { exact: true }))
          .toBeVisible({ timeout: 30_000 })
        const retry = popup.getByRole('button', { name: 'Retry', exact: true })
        await expect(retry).toBeVisible()
        await page.screenshot({ path: testInfo.outputPath('channel-retry-error.png'), fullPage: true })
        failCandidates = false
        const recovered = page.waitForResponse((response) => {
          const url = new URL(response.url())
          return url.pathname === '/api/channel/options' &&
            !url.searchParams.has('ids') && response.ok()
        })
        await retry.click()
        expect((await recovered).ok()).toBe(true)
        await expect(input).toHaveAttribute('aria-expanded', 'true')
        await popup.getByRole('option', { name: `#${channelId} ${name}`, exact: true }).click()
        await expect(input).toHaveValue(`#${channelId} ${name}`)
        await expect(page.getByRole('combobox', { name: 'Model', exact: true }))
          .toContainText('gpt-4o')
        expect(paidStarts).toBe(0)
        await page.screenshot({ path: testInfo.outputPath('channel-retry.png'), fullPage: true })
      } finally {
        await page.unroute(optionsPattern)
        if (channelId !== undefined) {
          await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
        }
      }
    })
  })
}

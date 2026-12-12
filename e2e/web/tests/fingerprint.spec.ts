import { expect, test } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

for (const viewport of [
  { name: 'desktop', width: 1440, height: 1000, touch: false },
  { name: 'mobile', width: 375, height: 844, touch: true },
]) {
  test.describe(`fingerprint page R37 ${viewport.name}`, () => {
    test.use({
      viewport: { width: viewport.width, height: viewport.height },
      isMobile: viewport.touch,
      hasTouch: viewport.touch,
    })

    test('retains its title and controls without the top advisory or polling explanation', async ({ page }, testInfo) => {
      await loginAsRoot(page)
      let paidStarts = 0
      page.on('request', (request) => {
        if (
          request.method() === 'POST' &&
          /^\/api\/channel\/\d+\/fingerprint(?:\/[^/]+\/retry)?$/.test(
            new URL(request.url()).pathname
          )
        ) {
          paidStarts += 1
        }
      })
      await page.goto('/service-status/fingerprint')

      await expect(
        page.getByRole('heading', { name: 'Channel fingerprint', exact: true })
      ).toBeVisible()
      await expect(page.getByText('Run a check', { exact: true })).toBeVisible()
      await expect(
        page.getByRole('combobox', { name: 'Channel', exact: true })
      ).toBeEnabled()
      await expect(
        page.getByRole('combobox', { name: 'Model', exact: true })
      ).toBeDisabled()
      await expect(
        page.getByRole('region', { name: /^Challenge [123]$/ })
      ).toHaveCount(3)
      await expect(
        page.getByRole('button', { name: 'Start check', exact: true })
      ).toBeDisabled()
      await expect.soft(
        page.getByText(
          'A fingerprint check sends paid requests to the selected channel. A match is a ranking against a reference bank and does not prove model identity, quality, or authenticity.',
          { exact: true }
        )
      ).toHaveCount(0)
      await expect.soft(
        page.getByText(/Replies are not streamed\./)
      ).toHaveCount(0)
      await expect.soft(page.getByText(/^Polling(?:\s*·)?$/)).toHaveCount(0)
      expect(paidStarts).toBe(0)
      await page.screenshot({
        path: testInfo.outputPath(`fingerprint-r37-${viewport.width}.png`),
        fullPage: true,
      })
    })
  })
}

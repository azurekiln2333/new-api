import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type FingerprintSettings = {
  enabled: boolean
  interval_hours: number
  concurrency: number
  whitelist: { channel_id: number; model_name: string }[]
}

async function resetSettings(page: import('@playwright/test').Page) {
  await apiRequest(page, '/api/option/channel_fingerprints', {
    method: 'PUT',
    data: {
      enabled: false,
      interval_hours: 24,
      concurrency: 1,
      whitelist: [],
    },
  })
}

for (const width of [1440, 390]) {
  test(`channel fingerprint schedule settings persist at ${width}px`, async ({ page }, testInfo) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width, height: 900 })
    await loginAsRoot(page)
    await resetSettings(page)
    try {
      await page.goto('/system-settings/request-policies/fingerprints')
      const enabled = page.getByRole('switch', {
        name: 'Scheduled fingerprint checks',
      })
      const interval = page.getByRole('combobox', { name: 'Interval (hours)' })
      const concurrency = page.getByRole('combobox', { name: 'Concurrency' })
      await expect(enabled).toBeVisible({ timeout: 15_000 })
      await expect(enabled).not.toBeChecked()
      await expect(interval).toHaveText('24')
      await expect(concurrency).toHaveText('1')

      // Enable, set 12h and concurrency 2, and add one whitelist pair.
      await enabled.click()
      await expect(enabled).toBeChecked()
      await interval.click()
      await page.getByRole('option', { name: '12', exact: true }).click()
      await concurrency.click()
      await page.getByRole('option', { name: '2', exact: true }).click()
      await page.getByPlaceholder('Channel ID').fill('7')
      await page.getByPlaceholder('Model name').fill('gpt-4o')
      await page.getByRole('button', { name: 'Add pair' }).click()
      const pairModel = page.getByRole('textbox', {
        name: 'Whitelist model name 1',
      })
      await expect(pairModel).toBeVisible()
      await expect(pairModel).toHaveValue('gpt-4o')

      const saved = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname ===
            '/api/option/channel_fingerprints' &&
          response.request().method() === 'PUT'
      )
      await page
        .getByRole('button', { name: 'Save fingerprint settings' })
        .click()
      expect(((await (await saved).json()) as { success: boolean }).success).toBe(
        true
      )

      // The document is stored through the ordinary option write.
      const stored = await apiRequest<FingerprintSettings>(
        page,
        '/api/option/channel_fingerprints'
      )
      expect(stored.data).toMatchObject({
        enabled: true,
        interval_hours: 12,
        concurrency: 2,
        whitelist: [{ channel_id: 7, model_name: 'gpt-4o' }],
      })

      // Reload and confirm the form reads back the saved document.
      await page.reload()
      await expect(enabled).toBeChecked({ timeout: 15_000 })
      await expect(interval).toHaveText('12')
      await expect(concurrency).toHaveText('2')
      await expect(page.getByRole('textbox', { name: 'Whitelist model name 1' })).toHaveValue('gpt-4o')

      // Remove the pair and save again.
      await page.getByRole('button', { name: 'Remove pair 1' }).click()
      await expect(
        page.getByRole('textbox', { name: 'Whitelist model name 1' })
      ).toHaveCount(0)
      const cleared = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname ===
            '/api/option/channel_fingerprints' &&
          response.request().method() === 'PUT'
      )
      await page
        .getByRole('button', { name: 'Save fingerprint settings' })
        .click()
      expect(
        ((await (await cleared).json()) as { success: boolean }).success
      ).toBe(true)
      const after = await apiRequest<FingerprintSettings>(
        page,
        '/api/option/channel_fingerprints'
      )
      expect(after.data?.whitelist).toEqual([])

      await page.screenshot({
        path: testInfo.outputPath(`fingerprint-schedule-${width}.png`),
        fullPage: true,
      })
      await testInfo.attach(`fingerprint-schedule-${width}`, {
        body: await page.screenshot({ fullPage: true }),
        contentType: 'image/png',
      })
    } finally {
      await resetSettings(page)
    }
  })
}

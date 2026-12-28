import { randomUUID } from 'node:crypto'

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

async function createChannel(
  page: import('@playwright/test').Page,
  name: string,
  models: string
) {
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'single',
      channel: {
        name,
        type: 1,
        key: 'fingerprint-schedule-fictional-credential',
        models,
        group: 'default',
        status: 1,
      },
    },
  })
  const id = created.data?.ids[0]
  if (!id) throw new Error(`The channel fixture ${name} was not created`)
  return id
}

async function pickChannelAndModels(
  page: import('@playwright/test').Page,
  channelName: string,
  models: string[]
) {
  await page.getByLabel('Channel').click()
  await page.getByPlaceholder('Search channels').fill(channelName)
  await page
    .getByRole('option', { name: new RegExp(channelName) })
    .first()
    .click()
  for (const model of models) {
    await page.getByLabel('Models').click()
    await page.getByRole('option', { name: model, exact: true }).click()
  }
  await page.getByRole('button', { name: 'Add pair' }).click()
}

for (const width of [1440, 390]) {
  test(`channel fingerprint schedule settings persist at ${width}px`, async ({
    page,
  }, testInfo) => {
    test.setTimeout(240_000)
    await page.setViewportSize({ width, height: 900 })
    await loginAsRoot(page)
    await resetSettings(page)

    const suffix = randomUUID().slice(0, 8)
    const longName = `Fingerprint upstream provider with a very long display name ${suffix}`
    const longModelA = `alpha-vision-generation-model-with-a-very-long-model-name-${suffix}`
    const longModelB = `alpha-chat-completion-model-${suffix}`
    const shortName = `Fingerprint beta ${suffix}`
    const shortModel = `beta-lite-${suffix}`

    const longId = await createChannel(
      page,
      longName,
      `${longModelA},${longModelB}`
    )
    const shortId = await createChannel(page, shortName, shortModel)

    try {
      await page.goto('/system-settings/request-policies/fingerprints')
      const enabled = page.getByRole('switch', {
        name: 'Scheduled fingerprint checks',
      })
      const interval = page.getByRole('combobox', { name: 'Interval (hours)' })
      const concurrency = page.getByRole('combobox', { name: 'Concurrency' })
      await expect(enabled).toBeVisible({ timeout: 15_000 })
      await expect(enabled).not.toBeChecked()

      // Enable, set 12h and concurrency 2.
      await enabled.click()
      await expect(enabled).toBeChecked()
      await interval.click()
      await page.getByRole('option', { name: '12', exact: true }).click()
      await concurrency.click()
      await page.getByRole('option', { name: '2', exact: true }).click()

      // Add three pairs through the channel dropdown and model multi-select:
      // the long-named channel with two long-named models, and the short one.
      await pickChannelAndModels(page, longName, [longModelA, longModelB])
      await pickChannelAndModels(page, shortName, [shortModel])

      await expect(page.getByText(longModelA, { exact: true })).toBeVisible()
      await expect(page.getByText(longModelB, { exact: true })).toBeVisible()
      await expect(page.getByText(shortModel, { exact: true })).toBeVisible()

      // Open the channel dropdown for the review screenshot.
      await page.getByLabel('Channel').click()
      await expect(
        page.getByRole('option', { name: new RegExp(shortName) })
      ).toBeVisible()
      await page.screenshot({
        path: testInfo.outputPath(`fingerprint-dropdown-${width}.png`),
        fullPage: true,
      })
      await page.keyboard.press('Escape')

      const saved = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname ===
            '/api/option/channel_fingerprints' &&
          response.request().method() === 'PUT'
      )
      await page
        .getByRole('button', { name: 'Save fingerprint settings' })
        .click()
      expect(
        ((await (await saved).json()) as { success: boolean }).success
      ).toBe(true)

      const stored = await apiRequest<FingerprintSettings>(
        page,
        '/api/option/channel_fingerprints'
      )
      expect(stored.data).toMatchObject({
        enabled: true,
        interval_hours: 12,
        concurrency: 2,
        whitelist: [
          { channel_id: longId, model_name: longModelA },
          { channel_id: longId, model_name: longModelB },
          { channel_id: shortId, model_name: shortModel },
        ],
      })

      // Reload and confirm the form reads back the saved document.
      await page.reload()
      await expect(enabled).toBeChecked({ timeout: 15_000 })
      await expect(interval).toHaveText('12')
      await expect(concurrency).toHaveText('2')
      await expect(page.getByText(longModelA, { exact: true })).toBeVisible()
      await expect(page.getByText(shortModel, { exact: true })).toBeVisible()

      // Long channel/model names must not cause horizontal scrolling.
      const scrolledWidth = await page.evaluate(
        () => document.documentElement.scrollWidth
      )
      expect(scrolledWidth).toBeLessThanOrEqual(width + 1)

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
      await apiRequest(page, `/api/channel/${longId}`, { method: 'DELETE' })
      await apiRequest(page, `/api/channel/${shortId}`, { method: 'DELETE' })
    }
  })
}

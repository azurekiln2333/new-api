import { randomUUID } from 'node:crypto'
import { readFileSync } from 'node:fs'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

const locales = ['en', 'zh', 'zh-TW', 'fr', 'ru', 'ja', 'vi']

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark']) {
    test(`upstream endpoint options fit the viewport at ${width}px in ${theme}`, async ({ page: setupPage }, testInfo) => {
      test.setTimeout(240_000)
      await loginAsRoot(setupPage)
      const name = `endpoint-width-${randomUUID().slice(0, 8)}`
      const created = await apiRequest<{ ids: number[] }>(setupPage, '/api/channel/', {
        method: 'POST',
        data: {
          mode: 'single',
          channel: {
            name, type: 1, key: 'fictional-endpoint-fixture', models: 'endpoint-test',
            group: 'default', status: 1, setting: JSON.stringify({ supported_endpoints: ['responses'] }),
          },
        },
      })
      const id = created.data?.ids[0]
      if (!id) throw new Error('Failed to create endpoint fixture')
      try {
        // The login helper forces English on every navigation of the setup page.
        const page = await setupPage.context().newPage()
        await page.setViewportSize({ width, height: 1000 })
        await page.addInitScript((mode) => {
          localStorage.setItem('newapi:theme:v1:mode', mode)
          localStorage.setItem('channels:view-mode', 'table')
          localStorage.setItem('channel-status-filter', 'all')
          const language = new URL(location.href).searchParams.get('locale')
          if (language) localStorage.setItem('i18nextLng', language)
        }, theme)
        for (const locale of locales) {
          const file = new URL(`../../../web/src/i18n/locales/${locale}.json`, import.meta.url)
          const labels: Record<string, string> = JSON.parse(readFileSync(file, 'utf8')).translation
          await page.goto(`/channels/?filter=${name}&locale=${locale}`)
          await expect(page.locator('html')).toHaveClass(new RegExp(`\\b${theme}\\b`))
          const row = page.locator(`[data-sortable-id="channel:${id}"]`)
          await row.getByRole('button', { name: labels.Edit, exact: true }).click()
          const drawer = page.getByRole('dialog', { name: labels['Edit Channel'], exact: true })
          await drawer.getByRole('tab', { name: labels['Request & Response'] }).click()
          const trigger = drawer.getByRole('combobox', { name: labels['Supported upstream endpoints'] })
          await trigger.click()
          const menu = page.locator('[data-slot="select-content"]:visible')
          const options = menu.getByRole('option')
          await expect(options).toHaveCount(16)
          await testInfo.attach(`endpoints-${locale}-${width}-${theme}`, {
            body: await page.screenshot({ animations: 'disabled' }), contentType: 'image/png',
          })
          const triggerWidth = await trigger.evaluate((el) => el.clientWidth)
          const bounds = await menu.evaluate((el) => {
            const rect = el.getBoundingClientRect()
            return { left: rect.left, right: rect.right, width: el.clientWidth, overflow: el.scrollWidth - el.clientWidth }
          })
          expect.soft(bounds.left).toBeGreaterThanOrEqual(0)
          expect.soft(bounds.right).toBeLessThanOrEqual(width)
          expect.soft(bounds.width).toBeGreaterThanOrEqual(triggerWidth)
          expect.soft(bounds.overflow, locale).toBe(0)
          const clipped = await options.evaluateAll((items) => items
            .filter((item) => item.scrollWidth > item.clientWidth)
            .map((item) => item.textContent))
          expect.soft(clipped, locale).toEqual([])
        }
      } finally {
        await apiRequest(setupPage, `/api/channel/${id}`, { method: 'DELETE' })
      }
    })
  }
}

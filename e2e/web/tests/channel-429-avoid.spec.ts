import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark']) {
    test(`429 avoidance settings persist at ${width}px in ${theme} theme`, async ({ page }, testInfo) => {
      await page.setViewportSize({ width, height: 1000 })
      await loginAsRoot(page)
      const name = `r33-429-${randomUUID().slice(0, 8)}`
      const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
        method: 'POST',
        data: {
          mode: 'single',
          channel: {
            name, type: 1, key: 'r33-fictional-browser-credential',
            models: 'r33-browser-model', group: 'default', status: 1,
          },
        },
      })
      const id = created.data?.ids[0]
      if (!id) throw new Error('The R33 channel fixture was not created')
      try {
        await page.addInitScript(({ selectedTheme }) => {
          localStorage.setItem('newapi:theme:v1:mode', selectedTheme)
          localStorage.setItem('channels:view-mode', 'table')
          localStorage.setItem('channel-status-filter', 'all')
        }, { selectedTheme: theme })
        await page.goto(`/channels/?filter=${name}`)
        await expect(page.locator('html')).toHaveClass(new RegExp(`(^|\\s)${theme}(\\s|$)`))
        const row = page.locator(`[data-sortable-id="channel:${id}"]`)
        const drawer = page.getByRole('dialog', { name: 'Edit Channel', exact: true })
        const toggle = drawer.getByRole('switch', { name: 'Avoid after 429', exact: true })
        const threshold = drawer.getByRole('combobox', { name: 'Upstream 429 threshold', exact: true })
        const cooldown = drawer.getByRole('spinbutton', { name: '429 cooldown (seconds)', exact: true })
        await row.getByRole('button', { name: 'Edit', exact: true }).click()
        await drawer.getByRole('tab', { name: /Routing & Mapping/ }).click()
        await expect(toggle).not.toBeChecked()
        await expect(threshold).toHaveCount(0)
        await expect(cooldown).toHaveCount(0)
        await expect(drawer.getByText('Only upstream HTTP 429 responses count. Gateway capacity saturation does not count.', { exact: true })).toBeVisible()
        await toggle.focus()
        await page.keyboard.press('Space')
        await expect(toggle).toBeChecked()
        await expect(threshold).toHaveText('1')
        await expect(cooldown).toHaveValue('60')
        await threshold.click()
        await expect(page.getByRole('option', { name: '1', exact: true })).toBeVisible()
        await expect(page.getByRole('option', { name: '2', exact: true })).toBeVisible()
        await page.getByRole('option', { name: '2', exact: true }).click()
        // HTML validity and the form schema must reject both exclusive bounds.
        for (const invalid of ['0', '86401']) {
          await cooldown.fill(invalid)
          await drawer.getByRole('button', { name: 'Update Channel', exact: true }).click()
          await expect.poll(() => cooldown.evaluate((element) => !(element as HTMLInputElement).validity.valid || element.getAttribute('aria-invalid') === 'true')).toBe(true)
          const unchanged = await apiRequest<{ setting: string | null }>(page, `/api/channel/${id}`)
          expect(JSON.parse(unchanged.data?.setting ?? '{}').avoid_after_429_enabled).not.toBe(true)
        }
        await cooldown.fill('90')
        const saved = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/channel/' && response.request().method() === 'PUT')
        await drawer.getByRole('button', { name: 'Update Channel', exact: true }).click()
        expect((await (await saved).json() as { success: boolean }).success).toBe(true)
        await expect(drawer).toHaveCount(0)
        await page.reload()
        await row.getByRole('button', { name: 'Edit', exact: true }).click()
        await drawer.getByRole('tab', { name: /Routing & Mapping/ }).click()
        await expect(toggle).toBeChecked()
        await expect(threshold).toHaveText('2')
        await expect(cooldown).toHaveValue('90')
        const persisted = await apiRequest<{ setting: string }>(page, `/api/channel/${id}`)
        expect(JSON.parse(persisted.data?.setting ?? '{}')).toMatchObject({
          avoid_after_429_enabled: true, avoid_after_429_threshold: 2, avoid_after_429_cooldown_seconds: 90,
        })
        await expect(drawer).toBeVisible()
        const bounds = await drawer.evaluate((element) => ({ scroll: element.scrollWidth, width: element.clientWidth }))
        expect(bounds.scroll).toBeLessThanOrEqual(bounds.width + 1)
        await page.screenshot({ path: testInfo.outputPath(`429-settings-${width}-${theme}.png`), fullPage: true })
        await toggle.click()
        await expect(threshold).toHaveCount(0)
        await expect(cooldown).toHaveCount(0)
        const disabled = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/channel/' && response.request().method() === 'PUT')
        await drawer.getByRole('button', { name: 'Update Channel', exact: true }).click()
        expect((await (await disabled).json() as { success: boolean }).success).toBe(true)
        await expect(drawer).toHaveCount(0)
        const stored = await apiRequest<{ setting: string; status: number }>(page, `/api/channel/${id}`)
        expect(JSON.parse(stored.data?.setting ?? '{}').avoid_after_429_enabled).not.toBe(true)
        expect(stored.data?.status).toBe(1)
      } finally {
        await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
      }
    })
  }
}

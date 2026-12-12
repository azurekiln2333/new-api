import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SystemOption = { key: string; value: string }
type InstanceSummary = {
  success: boolean
  data: {
    instances: {
      entry_ids?: number[]
      observed_at: number | null
      stale: boolean
      status: string
    }[]
  }
}

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`Overview service panels at ${width}px ${theme} keep routes collapsed and distinguish heartbeat states`, async ({ page }, testInfo) => {
      await page.setViewportSize({ width, height: 1000 })
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' })
      await page.addInitScript(() => {
        window.localStorage.setItem('newapi:theme:v1:mode', 'system')
      })
      await loginAsRoot(page)
      const options = await apiRequest<SystemOption[]>(page, '/api/option/')
      const keys = ['console_setting.api_info', 'console_setting.api_info_enabled', 'console_setting.announcements_enabled', 'console_setting.faq_enabled', 'console_setting.uptime_kuma_enabled']
      const original = options.data?.filter((option) => keys.includes(option.key))
      if (!original || original.length !== keys.length) throw new Error('Overview content options are missing')
      const nodes = await apiRequest<{ node_name: string }[]>(page, '/api/system-info/instances')
      const node = nodes.data?.[0]
      if (!node) throw new Error('The application has no reporting instance')
      const origin = new URL(page.url()).origin
      const entries = [
        { id: 901, url: origin, route: 'Overview online node', description: 'Online route details', color: 'green', node_name: node.node_name },
        { id: 902, url: `${origin}/offline`, route: 'Overview offline node', description: 'Offline route details', color: 'red', node_name: 'overview-offline-fixture' },
      ]
      // Only the telemetry boundary is controlled: no public/admin API can
      // manufacture an expired heartbeat. Settings, login, grouping and UI are real.
      await page.route('**/api/status/instances', async (route) => {
        const response = await route.fetch()
        const body = await response.json() as InstanceSummary
        for (const instance of body.data.instances) {
          instance.observed_at = Math.floor(Date.now() / 1000) - 600
          instance.stale = instance.entry_ids?.includes(902) === true
          instance.status = instance.stale ? 'stale' : 'healthy'
        }
        await route.fulfill({ response, json: body })
      })
      try {
        await apiRequest(page, '/api/option/batch', {
          method: 'PUT',
          data: { options: [
            { key: keys[0], value: JSON.stringify(entries) },
            { key: keys[1], value: true },
            ...keys.slice(2).map((key) => ({ key, value: false })),
          ] },
        })
        await page.goto('/dashboard/overview')
        await expect(page.locator('html')).toHaveClass(new RegExp(theme))
        const health = page.getByRole('region', { name: 'Performance health', exact: true })
        const routes = page.getByRole('region', { name: 'API Info', exact: true })
        await routes.scrollIntoViewIfNeeded()
        const online = routes.getByRole('article', { name: entries[0].route, exact: true })
        const offline = routes.getByRole('article', { name: entries[1].route, exact: true })
        await expect(online.getByText('Online', { exact: true })).toBeVisible()
        await expect(offline.getByText('Offline', { exact: true })).toBeVisible()
        for (const card of [online, offline]) {
          const toggle = card.getByRole('button', { name: /^Routes:/ })
          await expect(toggle).toHaveAttribute('aria-expanded', 'false')
          await expect(toggle).toContainText('Routes (1)')
          await expect(card.getByRole('button', { name: 'Copy URL', exact: true })).toHaveCount(0)
          for (const label of ['CPU', 'Memory', 'Storage']) {
            await expect(card.getByRole('group', { name: label, exact: true })).toBeVisible()
          }
        }
        const healthBounds = await health.boundingBox()
        const apiBounds = await routes.boundingBox()
        if (!healthBounds || !apiBounds) throw new Error('Service panel geometry is unavailable')
        if (width === 1440) {
          expect(Math.abs(healthBounds.y - apiBounds.y)).toBeLessThan(2)
          expect(healthBounds.x + healthBounds.width).toBeLessThanOrEqual(apiBounds.x)
        } else {
          expect(apiBounds.y).toBeGreaterThanOrEqual(healthBounds.y + healthBounds.height)
        }
        const staleBadge = offline.getByText('Offline', { exact: true }).locator('..')
        await expect(staleBadge.locator('[aria-hidden="true"]')).toHaveCSS('background-color', await staleBadge.evaluate((badge) => getComputedStyle(badge).color))
        await online.getByRole('button', { name: /^Routes:/ }).click()
        await expect(offline.getByRole('button', { name: /^Routes:/ })).toHaveAttribute('aria-expanded', 'false')
        await online.getByRole('button', { name: entries[0].route, exact: true }).click()
        const detail = page.getByRole('dialog', { name: entries[0].route, exact: true })
        await expect(detail.getByText(entries[0].description, { exact: true })).toBeVisible()
        await expect(detail.getByText('Online', { exact: true })).toBeVisible()
        await page.keyboard.press('Escape')
        await expect(detail).toHaveCount(0)
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
        await page.screenshot({ path: testInfo.outputPath(`overview-panels-${width}-${theme}.png`), fullPage: true, animations: 'disabled' })
        await page.reload()
        await routes.scrollIntoViewIfNeeded()
        for (const toggle of await routes.getByRole('button', { name: /^Routes:/ }).all()) {
          await expect(toggle).toHaveAttribute('aria-expanded', 'false')
        }
      } finally {
        await page.unroute('**/api/status/instances')
        await apiRequest(page, '/api/option/batch', { method: 'PUT', data: { options: original } })
      }
    })
  }
}

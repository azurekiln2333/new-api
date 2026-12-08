import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

for (const mobile of [false, true]) {
  test(`${mobile ? 'card' : 'row'} visibility persists and filters without disabling the channel`, async ({ page }) => {
    if (mobile) await page.setViewportSize({ width: 390, height: 844 })
    await loginAsRoot(page)
    const prefix = `visibility-${randomUUID().slice(0, 8)}`
    const ids: number[] = []
    try {
      for (const suffix of ['hide', 'keep']) {
        const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
          method: 'POST',
          data: {
            mode: 'single',
            channel: {
              name: `${prefix}-${suffix}`, type: 1, key: `sk-${prefix}-${suffix}`,
              models: 'gpt-4o', group: 'default',
            },
          },
        })
        expect(created.data?.ids).toHaveLength(1)
        ids.push(created.data!.ids[0])
      }
      await page.evaluate((mode) => {
        localStorage.setItem('channels:view-mode', mode)
        localStorage.setItem('channel-status-filter', 'all')
      }, mobile ? 'card' : 'table')
      await page.goto(`/channels/?filter=${prefix}`)
      const hiddenRow = page.locator(`[data-sortable-id="channel:${ids[0]}"]`)
      const visibleRow = page.locator(`[data-sortable-id="channel:${ids[1]}"]`)
      await expect(hiddenRow).toBeVisible()
      await expect(visibleRow).toBeVisible()
      await hiddenRow.getByRole('button', { name: 'Hide', exact: true }).click()
      await expect(hiddenRow.getByText('Hidden', { exact: true })).toBeVisible()
      await expect(hiddenRow.getByRole('button', { name: 'Disable', exact: true })).toBeVisible()

      const region = page.getByRole('region', { name: 'Channels', exact: true })
      await region.getByRole('button', { name: /^Status/ }).click()
      await page.getByRole('option', { name: 'Not hidden', exact: true }).click()
      await page.keyboard.press('Escape')
      await expect(hiddenRow).toHaveCount(0)
      await expect(visibleRow).toBeVisible()
      await region.getByRole('button', { name: /^Status/ }).click()
      await page.getByRole('option', { name: 'Hidden', exact: true }).click()
      await page.keyboard.press('Escape')
      await expect(hiddenRow).toBeVisible()
      await expect(visibleRow).toHaveCount(0)
      await page.reload()
      await expect(hiddenRow.getByText('Hidden', { exact: true })).toBeVisible()
      await expect(visibleRow).toHaveCount(0)
      const stored = await apiRequest<{ hidden: boolean; status: number }>(page, `/api/channel/${ids[0]}`)
      expect(stored.data?.hidden).toBe(true)
      expect(stored.data?.status).toBe(1)
      await hiddenRow.getByRole('button', { name: 'Unhide', exact: true }).click()
      await expect(hiddenRow).toHaveCount(0)
      const unhidden = await apiRequest<{ hidden: boolean; status: number }>(page, `/api/channel/${ids[0]}`)
      expect(unhidden.data?.hidden).toBe(false)
      expect(unhidden.data?.status).toBe(1)
    } finally {
      for (const id of ids) {
        await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
      }
    }
  })
}

import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

for (const mobile of [false, true]) {
  test(`${mobile ? 'card' : 'row'} status filters isolate hidden channels and Unhide restores their original status`, async ({ page }) => {
    if (mobile) await page.setViewportSize({ width: 390, height: 844 })
    await loginAsRoot(page)
    const prefix = `visibility-${randomUUID().slice(0, 8)}`
    const ids: number[] = []
    try {
      for (const suffix of ['hide-enabled', 'hide-disabled', 'keep-enabled', 'keep-disabled']) {
        const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
          method: 'POST',
          data: {
            mode: 'single',
            channel: {
              name: `${prefix}-${suffix}`,
              type: 1,
              key: `sk-${prefix}-${suffix}`,
              models: 'gpt-4o',
              group: 'default',
            },
          },
        })
        expect(created.data?.ids).toHaveLength(1)
        ids.push(created.data!.ids[0])
      }
      for (const id of [ids[1], ids[3]]) {
        await apiRequest(page, `/api/channel/${id}/status`, {
          method: 'POST',
          data: { status: 2 },
        })
      }
      await page.evaluate((mode) => {
        localStorage.setItem('channels:view-mode', mode)
        localStorage.setItem('channel-status-filter', 'all')
        localStorage.setItem('enable-tag-mode', 'false')
      }, mobile ? 'card' : 'table')
      await page.goto(`/channels/?filter=${prefix}`)
      const rows = ids.map((id) => page.locator(`[data-sortable-id="channel:${id}"]`))
      for (const row of rows) await expect(row).toBeVisible()
      for (const row of rows.slice(0, 2)) {
        await row.getByRole('button', { name: 'Hide', exact: true }).click()
        await expect(row).toHaveCount(0)
      }
      await expect(rows[2]).toBeVisible()
      await expect(rows[3]).toBeVisible()

      const region = page.getByRole('region', { name: 'Channels', exact: true })
      const status = region.getByRole('button', { name: /^Status/ })
      for (const selection of [
        { label: 'Enabled', visible: [2] },
        { label: 'Disabled', visible: [3] },
        { label: 'All', visible: [2, 3] },
        { label: 'Hidden', visible: [0, 1] },
      ]) {
        await status.click()
        const popupId = await status.getAttribute('aria-controls')
        expect(popupId).toBeTruthy()
        const popup = page.locator(`[id="${popupId}"]`)
        for (const label of ['All', 'Enabled', 'Disabled', 'Hidden']) {
          await expect(popup.getByRole('option', { name: label, exact: true })).toBeVisible()
        }
        await expect(popup.getByRole('option', { name: 'Not hidden', exact: true })).toHaveCount(0)
        await popup.getByRole('option', { name: selection.label, exact: true }).click()
        await page.keyboard.press('Escape')
        for (const [index, row] of rows.entries()) {
          if (selection.visible.includes(index)) await expect(row).toBeVisible()
          else await expect(row).toHaveCount(0)
        }
      }
      await page.reload()
      for (const row of rows.slice(0, 2)) {
        await expect(row.getByText('Hidden', { exact: true })).toBeVisible()
      }
      for (const [index, expectedStatus] of [[0, 1], [1, 2]]) {
        const stored = await apiRequest<{ hidden: boolean; status: number }>(page, `/api/channel/${ids[index]}`)
        expect(stored.data?.hidden).toBe(true)
        expect(stored.data?.status).toBe(expectedStatus)
      }
      await rows[0].getByRole('button', { name: 'Unhide', exact: true }).click()
      await expect(rows[0]).toHaveCount(0)
      await expect(rows[1]).toBeVisible()
      await status.click()
      await page.getByRole('option', { name: 'Enabled', exact: true }).click()
      await page.keyboard.press('Escape')
      await expect(rows[0]).toBeVisible()
      await expect(rows[2]).toBeVisible()
      await expect(rows[1]).toHaveCount(0)
      await expect(rows[3]).toHaveCount(0)
      const unhidden = await apiRequest<{ hidden: boolean; status: number }>(page, `/api/channel/${ids[0]}`)
      expect(unhidden.data?.hidden).toBe(false)
      expect(unhidden.data?.status).toBe(1)
      await status.click()
      await page.getByRole('option', { name: 'Hidden', exact: true }).click()
      await page.keyboard.press('Escape')
      await rows[1].getByRole('button', { name: 'Unhide', exact: true }).click()
      await expect(rows[1]).toHaveCount(0)
      await status.click()
      await page.getByRole('option', { name: 'Disabled', exact: true }).click()
      await page.keyboard.press('Escape')
      await expect(rows[1]).toBeVisible()
      await expect(rows[3]).toBeVisible()
      await expect(rows[0]).toHaveCount(0)
      await expect(rows[2]).toHaveCount(0)
      const disabledUnhidden = await apiRequest<{ hidden: boolean; status: number }>(page, `/api/channel/${ids[1]}`)
      expect(disabledUnhidden.data?.hidden).toBe(false)
      expect(disabledUnhidden.data?.status).toBe(2)
    } finally {
      for (const id of ids) {
        await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
      }
    }
  })
}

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

test('channel details share equal group model lists and keep long labels inside narrow drawers', async ({ page }, testInfo) => {
  await loginAsRoot(page)
  const name = `group-models-${randomUUID().slice(0, 8)}`
  const groups = ['default', '分组'.repeat(10), 'g'.repeat(20)]
  // Creation accepts at most255 UTF-8 bytes per model; unit coverage also
  // exercises255 Chinese code points from an existing saved channel snapshot.
  const models = ['m'.repeat(255), '模'.repeat(85)]
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: { mode: 'single', channel: { name, type: 1, key: 'group-models-fixture-key',
      models: models.join(','), group: groups.join(','), status: 1 } },
  })
  const id = created.data?.ids[0]
  expect(id).toBeGreaterThan(0)
  try {
    await page.evaluate(() => {
      localStorage.setItem('channels:view-mode', 'table')
      localStorage.setItem('channel-status-filter', 'all')
    })
    for (const mode of ['same', 'partial', 'different'] as const) {
      const groupModels = {
        [groups[1]]: mode === 'same' ? [models[1], models[0], models[1]] : [models[0]],
        [groups[2]]: mode === 'different' ? ['retired-model'] : models,
      }
      const settings = JSON.stringify({ group_models: groupModels })
      await apiRequest(page, '/api/channel/', { method: 'PUT', data: { id, settings } })
      for (const width of [1280, 320, 375]) {
        await page.setViewportSize({ width, height: 900 })
        await page.goto(`/channels/?filter=${name}`)
        const row = page.locator(`[data-sortable-id="channel:${id}"]`)
        await row.getByRole('button', { name, exact: true }).click()
        const drawer = page.getByRole('dialog', { name, exact: true })
        const section = drawer.getByRole('region', { name: 'Groups', exact: true })
        const labels = section.getByRole('term')
        const definitions = section.getByRole('definition')
        let count = 3
        if (mode === 'same') count = 1
        else if (mode === 'partial') count = 2
        await expect(labels).toHaveCount(count)
        await expect(definitions).toHaveCount(count)
        if (mode === 'same') {
          await expect(labels.first()).toHaveText('All')
        } else {
          await expect(labels.first()).toContainText(groups[0])
          await expect(labels.nth(1)).toHaveText(groups[1])
          await expect(labels.nth(mode === 'partial' ? 0 : 2)).toContainText(groups[2])
        }
        await expect(definitions.first().getByRole('listitem')).toHaveText(models)
        if (mode !== 'same') {
          await expect(definitions.nth(1).getByRole('listitem')).toHaveText([models[0]])
        }
        if (mode === 'different') {
          await expect(definitions.nth(2)).toHaveText('-')
        }
        await section.scrollIntoViewIfNeeded()
        expect(await section.evaluate((element) => {
          const bounds = element.getBoundingClientRect()
          return element.scrollWidth <= element.clientWidth && Array.from(element.querySelectorAll('dt,dd,li')).every((child) => {
            const rect = child.getBoundingClientRect()
            return rect.left >= bounds.left - 1 && rect.right <= bounds.right + 1
          })
        })).toBe(true)
        if (mode === 'partial') {
          await drawer.screenshot({ path: testInfo.outputPath(`group-models-${width}.png`) })
        }
        await page.keyboard.press('Escape')
        await expect(drawer).toHaveCount(0)
      }
      const stored = await apiRequest<{ settings: string; models: string; group: string }>(page, `/api/channel/${id}`)
      expect(JSON.parse(stored.data!.settings).group_models).toEqual(groupModels)
      expect(stored.data!.models).toBe(models.join(','))
      expect(stored.data!.group).toBe(groups.join(','))
    }
  } finally {
    await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
  }
})

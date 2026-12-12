import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Locator } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

for (const view of ['table', 'card'] as const) {
  test(`No health probes saves and restores channel test actions in ${view} view`, async ({ page }) => {
    if (view === 'card') await page.setViewportSize({ width: 390, height: 844 })
    await loginAsRoot(page)
    const channelName = `probe-toggle-${randomUUID().slice(0, 8)}`
    let channelId: number | undefined

    try {
      const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
        method: 'POST',
        data: {
          mode: 'single',
          channel: {
            name: channelName,
            type: 1,
            status: 1,
            key: 'probe-toggle-fixture-key',
            models: 'gpt-4o-mini',
            group: 'default',
            base_url: 'https://upstream.example.test',
          },
        },
      })
      expect(created.data?.ids).toHaveLength(1)
      channelId = created.data!.ids[0]
      await page.evaluate((mode) => {
        localStorage.setItem('channels:view-mode', mode)
        localStorage.setItem('channel-status-filter', 'all')
        localStorage.setItem('enable-tag-mode', 'false')
      }, view)
      await page.goto(`/channels/?filter=${channelName}`)
      const row = page.locator(`[data-sortable-id="channel:${channelId}"]`)
      await expect(row).toBeVisible()
      await expect(row.getByRole('button', { name: 'Test Connection', exact: true })).toBeVisible()

      const openEditor = async (): Promise<Locator> => {
        if (view === 'card') {
          await row.getByRole('button', { name: 'Open menu', exact: true }).click()
          await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
        } else {
          await row.getByRole('button', { name: 'Edit', exact: true }).click()
        }
        const editor = page.getByRole('dialog', { name: 'Edit Channel', exact: true })
        await expect(editor.getByRole('switch', { name: 'No health probes', exact: true })).toBeVisible()
        return editor
      }
      const saveEditor = async (editor: Locator): Promise<void> => {
        await editor.getByRole('button', { name: 'Update Channel', exact: true }).click()
        await expect(editor).toHaveCount(0)
        await expect(row).toBeVisible()
      }

      const editor = await openEditor()
      const toggle = editor.getByRole('switch', { name: 'No health probes', exact: true })
      await expect(toggle).not.toBeChecked()
      await toggle.click()
      await expect(toggle).toBeChecked()
      await saveEditor(editor)
      await page.reload()
      await expect(row).toBeVisible()
      await expect(row.getByRole('button', { name: 'Test Connection', exact: true })).toHaveCount(0)
      await expect(row.getByRole('button', { name: 'Test Channel Connection', exact: true })).toHaveCount(0)
      await expect(row.getByRole('button', { name: 'Disable', exact: true })).toBeVisible()
      await row.getByRole('button', { name: 'Open menu', exact: true }).click()
      const menu = page.getByRole('menu')
      await expect(menu).toBeVisible()
      await expect(menu.getByRole('menuitem', { name: 'Test Connection', exact: true })).toHaveCount(0)
      await page.keyboard.press('Escape')
      await expect(menu).toHaveCount(0)
      const stored = await apiRequest<{ setting: string; status: number; models: string }>(page, `/api/channel/${channelId}`)
      expect(JSON.parse(stored.data!.setting).no_health_probes).toBe(true)
      expect(stored.data).toMatchObject({ status: 1, models: 'gpt-4o-mini' })

      const canceledEditor = await openEditor()
      const canceledToggle = canceledEditor.getByRole('switch', { name: 'No health probes', exact: true })
      await expect(canceledToggle).toBeChecked()
      await canceledToggle.click()
      await canceledEditor.getByRole('button', { name: 'Cancel', exact: true }).click()
      await expect(canceledEditor).toHaveCount(0)
      await expect(row.getByRole('button', { name: 'Test Connection', exact: true })).toHaveCount(0)

      const restoredEditor = await openEditor()
      const restoredToggle = restoredEditor.getByRole('switch', { name: 'No health probes', exact: true })
      await expect(restoredToggle).toBeChecked()
      await restoredToggle.click()
      await expect(restoredToggle).not.toBeChecked()
      await saveEditor(restoredEditor)
      await page.reload()
      await expect(row.getByRole('button', { name: 'Test Connection', exact: true })).toBeVisible()
      if (view === 'card') {
        await expect(row.getByRole('button', { name: 'Test Channel Connection', exact: true })).toBeVisible()
      }
      await row.getByRole('button', { name: 'Open menu', exact: true }).click()
      await expect(page.getByRole('menuitem', { name: 'Test Connection', exact: true })).toBeVisible()
      await page.keyboard.press('Escape')
      const restored = await apiRequest<{ setting: string; status: number; models: string }>(page, `/api/channel/${channelId}`)
      expect(JSON.parse(restored.data!.setting).no_health_probes).toBe(false)
      expect(restored.data).toMatchObject({ status: 1, models: 'gpt-4o-mini' })
    } finally {
      if (channelId !== undefined) {
        await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
      }
    }
  })
}

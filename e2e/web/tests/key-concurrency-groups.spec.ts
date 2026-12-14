import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type KeyGroupStatus = {
  revision: number
  keys: { id: string; rev: number; concurrency_group_id: string; max_concurrent_requests: number | null }[]
  concurrency_groups: { id: string; name: string; max_concurrent_requests: number; assigned_keys: number; current: number | null }[]
}

for (const width of [1440, 375]) {
  test(`named concurrency groups create, assign, edit and confirm deletion at ${width}px`, { tag: '@redis' }, async ({ page }, testInfo) => {
    await page.setViewportSize({ width, height: width === 375 ? 812 : 1000 })
    await loginAsRoot(page)
    const channelName = `e2e-r36-${width}-${Date.now()}`
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST', data: { mode: 'multi_to_single', multi_key_mode: 'random', channel: { name: channelName, type: 1, key: 'r36-one\nr36-two\nr36-three\nr36-four\nr36-five\nr36-six', models: 'gpt-6-astra', group: 'default', status: 1 } },
    })
    const channelId = created.data?.ids[0]
    if (!channelId) throw new Error('R36 fixture channel was not created')
    const status = async () => {
      const response = await apiRequest<KeyGroupStatus>(page, '/api/channel/multi_key/manage', { method: 'POST', data: { channel_id: channelId, action: 'get_key_status' } })
      if (!response.data) throw new Error('R36 status data is missing')
      return response.data
    }
    try {
      const initial = await status()
      expect(initial.keys).toHaveLength(6)
      await page.addInitScript(() => {
        localStorage.setItem('channels:view-mode', 'table')
        localStorage.setItem('newapi:key-manager:v1:status', 'all')
      })
      await page.goto('/channels')
      await page.getByPlaceholder('Filter by name, ID, or key...').fill(channelName)
      const channelRow = page.getByRole('row').filter({ hasText: channelName })
      const manager = page.getByRole('dialog', { name: /Multi-Key Management/ })
      const openManager = async () => {
        await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
        await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
        await expect(manager).toBeVisible()
      }
      await openManager()
      await manager.getByRole('button', { name: 'Concurrency groups', exact: true }).click()
      const groups = page.getByRole('dialog', { name: 'Concurrency groups', exact: true })
      for (const name of ['A', 'B']) {
        await groups.getByRole('button', { name: 'Create concurrency group', exact: true }).click()
        const editor = page.getByRole('dialog', { name: 'Create concurrency group', exact: true })
        await editor.getByLabel('Group name', { exact: true }).fill(name)
        await editor.getByLabel('Concurrency limit', { exact: true }).fill('10')
        await editor.getByRole('button', { name: 'Save', exact: true }).click()
        await expect(editor).toHaveCount(0)
        await expect(groups.getByText(name, { exact: true })).toBeVisible()
      }
      await groups.getByRole('button', { name: 'Close', exact: true }).click()
      for (const [index, key] of initial.keys.entries()) {
        if (index === 5) break
        const row = manager.getByRole('row').filter({ has: page.getByRole('cell', { name: key.id, exact: true }) })
        await row.getByRole('button', { name: 'Open menu', exact: true }).click()
        await page.getByRole('menuitem', { name: 'Key concurrency limit', exact: true }).click()
        const editor = page.getByRole('dialog', { name: 'Key concurrency limit', exact: true })
        await editor.getByRole('combobox', { name: 'Concurrency group', exact: true }).click()
        await page.getByRole('option', { name: index < 2 ? 'A' : 'B', exact: true }).click()
        await editor.getByRole('button', { name: 'Save', exact: true }).click()
        await expect(editor).toHaveCount(0)
        await expect(row.getByText(index < 2 ? 'A' : 'B', { exact: true })).toBeVisible()
      }
      await page.reload()
      await openManager()
      let saved = await status()
      expect(saved.concurrency_groups.map((group) => [group.name, group.max_concurrent_requests, group.assigned_keys, group.current])).toEqual([['A', 10, 2, 0], ['B', 10, 3, 0]])
      expect(saved.keys[5]).toMatchObject({ concurrency_group_id: '', max_concurrent_requests: null })
      await manager.getByRole('button', { name: 'Concurrency groups', exact: true }).click()
      const groupA = groups.getByRole('listitem').filter({ has: page.getByText('A', { exact: true }) })
      await groupA.getByRole('button', { name: 'Edit', exact: true }).click()
      const edit = page.getByRole('dialog', { name: 'Edit concurrency group', exact: true })
      await edit.getByLabel('Group name', { exact: true }).fill('A edited')
      await edit.getByLabel('Concurrency limit', { exact: true }).fill('8')
      await edit.getByRole('button', { name: 'Save', exact: true }).click()
      await expect(edit).toHaveCount(0)
      await expect(groups.getByText('A edited', { exact: true })).toBeVisible()
      await page.screenshot({ path: testInfo.outputPath(`groups-${width}.png`), fullPage: true })
      const bounds = await groups.boundingBox()
      expect(bounds).not.toBeNull()
      expect(bounds!.x).toBeGreaterThanOrEqual(0)
      expect(bounds!.x + bounds!.width).toBeLessThanOrEqual(width)
      const edited = groups.getByRole('listitem').filter({ has: page.getByText('A edited', { exact: true }) })
      await edited.getByRole('button', { name: 'Delete', exact: true }).click()
      const confirmation = page.getByRole('alertdialog', { name: 'Delete concurrency group', exact: true })
      await expect(confirmation.getByText('Assigned Keys return to their saved channel or independent concurrency policy.', { exact: true })).toBeVisible()
      await confirmation.getByRole('button', { name: 'Cancel', exact: true }).click()
      expect((await status()).concurrency_groups).toHaveLength(2)
      await edited.getByRole('button', { name: 'Delete', exact: true }).click()
      await confirmation.getByRole('button', { name: 'Delete', exact: true }).click()
      await expect(confirmation).toHaveCount(0)
      await expect(groups.getByText('A edited', { exact: true })).toHaveCount(0)
      saved = await status()
      expect(saved.concurrency_groups).toHaveLength(1)
      expect(saved.concurrency_groups[0]).toMatchObject({ name: 'B', assigned_keys: 3 })
      for (const key of saved.keys.slice(0, 2)) expect(key).toMatchObject({ concurrency_group_id: '', max_concurrent_requests: null })
    } finally {
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    }
  })
}

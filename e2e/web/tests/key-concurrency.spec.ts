import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type KeyCapacity = {
  id: string
  rev: number
  index: number
  max_concurrent_requests: number | null
}

test('Key concurrency saves independent limits and restores inherited capacity after reload', async ({ page }) => {
  await loginAsRoot(page)
  const channelName = `e2e-key-concurrency-${Date.now()}`
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'multi_to_single',
      multi_key_mode: 'random',
      channel: {
        name: channelName,
        type: 1,
        key: 'e2e-concurrency-first\ne2e-concurrency-second',
        models: 'gpt-6-astra',
        group: 'default',
        status: 1,
      },
    },
  })
  const channelId = created.data?.ids[0]
  expect(channelId).toBeGreaterThan(0)
  const initial = await apiRequest<{ keys: KeyCapacity[] }>(page, '/api/channel/multi_key/manage', {
    method: 'POST', data: { channel_id: channelId, action: 'get_key_status' },
  })
  const selected = initial.data?.keys.find((key) => key.index === 1)
  const sibling = initial.data?.keys.find((key) => key.index === 0)
  if (!selected || !sibling) throw new Error('The fixture needs two stable Keys')
  expect(selected.max_concurrent_requests).toBeNull()
  await page.addInitScript(() => {
    window.localStorage.setItem('channels:view-mode', 'table')
  })
  await page.goto('/channels')
  await page.getByPlaceholder('Filter by name, ID, or key...').fill(channelName)
  const channelRow = page.getByRole('row').filter({ hasText: channelName })
  const manager = page.getByRole('dialog', { name: /Multi-Key Management/ })
  const keyRow = manager.getByRole('row').filter({
    has: page.getByRole('cell', { name: selected.id, exact: true }),
  })
  const editor = page.getByRole('dialog', { name: 'Key concurrency limit', exact: true })
  const inherit = editor.getByRole('switch', { name: 'Inherit channel concurrency', exact: true })
  const input = editor.getByRole('textbox', { name: 'Concurrency limit', exact: true })
  await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
  await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Key concurrency limit', exact: true }).click()
  await expect(inherit).toBeChecked()
  await inherit.click()
  await input.fill('3')
  await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(editor).toHaveCount(0)

  for (const limit of [3, 0, null]) {
    await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Key concurrency limit', exact: true }).click()
    if (limit === 3) await expect(inherit).toBeChecked()
    if (limit === 3 || limit === null) await inherit.click()
    if (limit !== null) {
      await input.fill(String(limit))
    }
    const saveResponse = page.waitForResponse((response) => {
      if (new URL(response.url()).pathname !== '/api/channel/multi_key/manage' || response.request().method() !== 'POST') return false
      return response.request().postDataJSON().action === 'set_key_concurrency'
    })
    await editor.getByRole('button', { name: 'Save', exact: true }).click()
    const saved = await saveResponse
    expect(saved.ok()).toBe(true)
    expect(saved.request().postDataJSON()).toEqual({
      channel_id: channelId, action: 'set_key_concurrency',
      key_entry_id: selected.id, expected_rev: selected.rev, max_concurrent_requests: limit,
    })
    expect((await saved.json() as { success: boolean }).success).toBe(true)
    selected.rev++
    await expect(editor).toHaveCount(0)
    await page.reload()
    await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
    await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Key concurrency limit', exact: true }).click()
    await expect(inherit).toHaveAttribute('aria-checked', String(limit === null))
    if (limit !== null) await expect(input).toHaveValue(String(limit))
    await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(editor).toHaveCount(0)
    const current = await apiRequest<{ keys: KeyCapacity[] }>(page, '/api/channel/multi_key/manage', {
      method: 'POST', data: { channel_id: channelId, action: 'get_key_status' },
    })
    expect(current.data?.keys.find((key) => key.id === selected.id)).toMatchObject({
      rev: selected.rev, max_concurrent_requests: limit,
    })
    expect(current.data?.keys.find((key) => key.id === sibling.id)).toMatchObject({
      rev: sibling.rev, max_concurrent_requests: null,
    })
  }
})

for (const type of [1, 57]) {
  test(`single-Key provider ${type} exposes its saved concurrency policy through channel actions`, async ({ page }) => {
    await loginAsRoot(page)
    const channelName = `e2e-single-concurrency-${type}-${Date.now()}`
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name: channelName,
          type,
          key: type === 57
            ? JSON.stringify({ access_token: 'e2e-concurrency-token', account_id: 'e2e-concurrency-account' })
            : 'e2e-single-concurrency-key',
          models: 'gpt-6-astra',
          group: 'default',
          status: 1,
        },
      },
    })
    const channelId = created.data?.ids[0]
    if (!channelId) throw new Error('The single-Key channel was not created')
    try {
      const initial = await apiRequest<{ keys: KeyCapacity[] }>(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channelId, action: 'get_key_status' },
      })
      expect(initial.data?.keys).toHaveLength(1)
      const selected = initial.data?.keys[0]
      if (!selected) throw new Error('The fixture needs one saved allocation')
      expect(selected.max_concurrent_requests).toBeNull()
      await page.addInitScript(() => {
        window.localStorage.setItem('channels:view-mode', 'table')
      })
      await page.goto('/channels')
      await page.getByPlaceholder('Filter by name, ID, or key...').fill(channelName)
      const channelRow = page.getByRole('row').filter({ hasText: channelName })
      const manager = page.getByRole(type === 1 ? 'alertdialog' : 'dialog', { name: /Multi-Key Management/ })
      const editor = page.getByRole('dialog', { name: 'Key concurrency limit', exact: true })
      const inherit = editor.getByRole('switch', { name: 'Inherit channel concurrency', exact: true })
      const input = editor.getByRole('textbox', { name: 'Concurrency limit', exact: true })
      await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
      await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
      await expect(manager.getByText(selected.id, { exact: true })).toBeVisible()
      if (type === 57) {
        await expect(manager.getByRole('button', { name: 'Add key', exact: true })).toHaveCount(0)
      } else {
        await expect(manager.getByRole('button', { name: 'Add key', exact: true })).toBeVisible()
      }
      await manager.getByRole('button', { name: 'Key concurrency limit', exact: true }).click()
      await inherit.click()
      await input.fill('3')
      await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
      await expect(editor).toHaveCount(0)
      const cancelled = await apiRequest<{ keys: KeyCapacity[] }>(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channelId, action: 'get_key_status' },
      })
      expect(cancelled.data?.keys).toHaveLength(1)
      expect(cancelled.data?.keys[0]).toMatchObject({
        id: selected.id, rev: selected.rev, max_concurrent_requests: null,
      })

      for (const limit of [3, 0, null]) {
        await manager.getByRole('button', { name: 'Key concurrency limit', exact: true }).click()
        if (limit === 3 || limit === null) await inherit.click()
        if (limit !== null) await input.fill(String(limit))
        const saveResponse = page.waitForResponse((response) => {
          if (new URL(response.url()).pathname !== '/api/channel/multi_key/manage' || response.request().method() !== 'POST') return false
          return response.request().postDataJSON().action === 'set_key_concurrency'
        })
        await editor.getByRole('button', { name: 'Save', exact: true }).click()
        const saved = await saveResponse
        expect(saved.ok()).toBe(true)
        expect(saved.request().postDataJSON()).toEqual({
          channel_id: channelId, action: 'set_key_concurrency',
          key_entry_id: selected.id, expected_rev: selected.rev, max_concurrent_requests: limit,
        })
        expect((await saved.json() as { success: boolean }).success).toBe(true)
        selected.rev++
        await expect(editor).toHaveCount(0)
        await page.reload()
        await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
        await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
        await expect(manager.getByText(selected.id, { exact: true })).toBeVisible()
        await manager.getByRole('button', { name: 'Key concurrency limit', exact: true }).click()
        await expect(inherit).toHaveAttribute('aria-checked', String(limit === null))
        if (limit !== null) await expect(input).toHaveValue(String(limit))
        await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
        await expect(editor).toHaveCount(0)
        const current = await apiRequest<{ keys: KeyCapacity[] }>(page, '/api/channel/multi_key/manage', {
          method: 'POST', data: { channel_id: channelId, action: 'get_key_status' },
        })
        expect(current.data?.keys).toHaveLength(1)
        expect(current.data?.keys[0]).toMatchObject({
          id: selected.id, rev: selected.rev, max_concurrent_requests: limit,
        })
      }
    } finally {
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    }
  })
}

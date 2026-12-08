import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

test('Key model additions preserve inherited models, require Save and survive reload', async ({ page }) => {
  await loginAsRoot(page)
  const channelName = 'e2e-key-model-additions-' + Date.now()
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'multi_to_single',
      multi_key_mode: 'random',
      channel: {
        name: channelName,
        type: 1,
        key: ['e2e-first-key', 'e2e-second-key'].join('\n'),
        models: 'channel-only,gpt-6.2-astra',
        model_mapping: '{"gpt-6-astra":"gpt-6.2-astra"}',
        group: 'default',
        status: 1,
      },
    },
  })
  const channelId = created.data?.ids[0]
  expect(channelId).toBeGreaterThan(0)
  const status = await apiRequest<{
    keys: { id: string; rev: number; index: number; models: string[] }[]
  }>(page, '/api/channel/multi_key/manage', {
    method: 'POST',
    data: { channel_id: channelId, action: 'get_key_status' },
  })
  const selectedKey = status.data?.keys.find((key) => key.index === 1)
  if (!selectedKey) throw new Error('The created channel is missing its second Key')

  await page.addInitScript(() => {
    window.localStorage.setItem('channels:view-mode', 'table')
  })
  await page.goto('/channels')
  await page.getByPlaceholder('Filter by name, ID, or key...').fill(channelName)
  const channelRow = page.getByRole('row').filter({ hasText: channelName })
  await expect(channelRow).toHaveCount(1)
  await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
  const manager = page.getByRole('dialog', { name: /Multi-Key Management/ })
  const keyRow = manager.getByRole('row').filter({ hasText: selectedKey.id })
  await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Set Models', exact: true }).click()
  let editor = page.getByRole('dialog', { name: 'Allowed Models', exact: true })
  await expect(editor.getByRole('switch', { name: 'All models', exact: true })).toBeChecked()
  await editor.getByRole('button', { name: 'Add channel models', exact: true }).click()
  await editor.getByRole('button', { name: 'Add missing models', exact: true }).click()
  for (const model of ['channel-only', 'gpt-6.2-astra', 'gpt-6-astra']) {
    await expect(editor.getByRole('button', { name: model, exact: true })).toBeVisible()
  }
  await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(editor).toHaveCount(0)
  await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Set Models', exact: true }).click()
  editor = page.getByRole('dialog', { name: 'Allowed Models', exact: true })
  await expect(editor.getByRole('switch', { name: 'All models', exact: true })).toBeChecked()
  await expect(editor.getByRole('button', { name: 'gpt-6-astra', exact: true })).toHaveCount(0)
  await editor.getByRole('button', { name: 'Add missing models', exact: true }).click()
  await expect(editor.getByRole('switch', { name: 'All models', exact: true })).not.toBeChecked()
  await editor.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(editor).toHaveCount(0)

  await page.reload()
  const savedChannelRow = page.getByRole('row').filter({ hasText: channelName })
  await savedChannelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
  const savedKeyRow = page
    .getByRole('dialog', { name: /Multi-Key Management/ })
    .getByRole('row')
    .filter({ hasText: selectedKey.id })
  await savedKeyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Set Models', exact: true }).click()
  editor = page.getByRole('dialog', { name: 'Allowed Models', exact: true })
  for (const model of ['channel-only', 'gpt-6.2-astra', 'gpt-6-astra']) {
    await expect(editor.getByRole('button', { name: model, exact: true })).toHaveCount(1)
  }
  await expect(editor.getByRole('button', { name: 'Add missing models', exact: true })).toBeDisabled()
  await expect(editor.getByRole('switch', { name: 'All models', exact: true })).not.toBeChecked()
})

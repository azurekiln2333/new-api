/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

test.use({ locale: 'en-US' })

async function openChannelEditor(page: Page, channelName: string) {
  await page.getByRole('region', { name: 'Channels', exact: true })
    .getByRole('button', { name: channelName, exact: true }).click()
  const details = page.getByRole('dialog', { name: channelName, exact: true })
  await details.getByRole('button', { name: 'Edit', exact: true }).click()
  const editor = page.getByRole('dialog', { name: 'Edit Channel', exact: true })
  await expect(editor.getByRole('textbox', { name: /^Name/ })).toHaveValue(channelName)
  await expect(editor.getByRole('button', { name: 'Update Channel', exact: true })).toBeEnabled()
  return editor
}

test('channel model JSON saves the same list and invalid drafts keep Save disabled', async ({ page }, testInfo) => {
  // Login is a real browser operation; fixture mutations reuse the shared
  // #64 session helper and never persist credentials in browser storage.
  await loginAsRoot(page)
  const channelName = `e2e-model-list-json-${testInfo.workerIndex}-${testInfo.retry}`
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'single',
      channel: {
        name: channelName,
        type: 1,
        key: 'sk-e2e-model-list-json-fixture-not-a-real-key',
        base_url: 'http://127.0.0.1:1',
        models: 'seed-model',
        group: 'default',
        status: 1,
        setting: '{}',
        settings: '{}',
      },
    },
  })
  const channelId = created.data?.ids?.[0]
  if (typeof channelId !== 'number' || channelId <= 0) {
    throw new Error('Channel creation did not return an ID')
  }

  try {
    await page.goto('/channels')
    let editor = await openChannelEditor(page, channelName)
    let models = editor.getByRole('group', { name: 'Models', exact: true })
    await expect(models.getByRole('tab', { name: 'Picker', exact: true })).toHaveAttribute('aria-selected', 'true')
    await models.getByRole('tab', { name: 'JSON', exact: true }).click()
    await expect(models.getByRole('textbox', { name: 'Models', exact: true })).toHaveValue('[\n  "seed-model"\n]')
    await models.getByRole('textbox', { name: 'Models', exact: true }).fill('["model-a","model-b"]')
    await models.getByRole('tab', { name: 'Picker', exact: true }).click()
    await expect(models.getByRole('button', { name: 'model-a', exact: true })).toBeVisible()
    await expect(models.getByRole('button', { name: 'model-b', exact: true })).toBeVisible()
    await models.getByRole('tab', { name: 'JSON', exact: true }).click()

    const savedResponse = page.waitForResponse((response) =>
      new URL(response.url()).pathname === '/api/channel/' &&
      response.request().method() === 'PUT'
    )
    await editor.getByRole('button', { name: 'Update Channel', exact: true }).click()
    const saved = await savedResponse
    expect(saved.request().postDataJSON().models).toBe('model-a,model-b')
    expect((await saved.json()).success).toBe(true)
    await expect(editor).not.toBeVisible()

    // Reload and reopen through the actual Channels UI rather than trusting
    // the closed editor or a local optimistic selection.
    await page.reload()
    editor = await openChannelEditor(page, channelName)
    models = editor.getByRole('group', { name: 'Models', exact: true })
    await expect(models.getByRole('tab', { name: 'Picker', exact: true })).toHaveAttribute('aria-selected', 'true')
    await expect(models.getByRole('button', { name: 'model-a', exact: true })).toBeVisible()
    await expect(models.getByRole('button', { name: 'model-b', exact: true })).toBeVisible()
    await expect(models.getByRole('button', { name: 'seed-model', exact: true })).toHaveCount(0)
    await models.getByRole('tab', { name: 'JSON', exact: true }).click()
    const json = models.getByRole('textbox', { name: 'Models', exact: true })
    const save = editor.getByRole('button', { name: 'Update Channel', exact: true })
    for (const value of ['[', '{}', '["model-a","model-a"]', '[""]', '[" "]', '[false]', '["model,a"]']) {
      await json.fill(value)
      await expect(json).toHaveValue(value)
      await expect(json).toHaveAttribute('aria-invalid', 'true')
      await expect(models.getByRole('alert')).toBeVisible()
      await expect(save).toBeDisabled()
    }
    await json.fill('["model-a","model-b"]')
    await expect(models.getByRole('alert')).toHaveCount(0)
    await expect(save).toBeEnabled()
    await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(editor).not.toBeVisible()
    await page.reload()
    editor = await openChannelEditor(page, channelName)
    models = editor.getByRole('group', { name: 'Models', exact: true })
    await expect(models.getByRole('button', { name: 'model-a', exact: true })).toBeVisible()
    await expect(models.getByRole('button', { name: 'model-b', exact: true })).toBeVisible()
  } finally {
    const removed = await apiRequest(page, `/api/channel/${channelId}`, {
      method: 'DELETE',
    })
    expect(removed.success).toBe(true)
  }
})

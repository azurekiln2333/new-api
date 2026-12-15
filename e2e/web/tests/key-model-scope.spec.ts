import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

test(
  'a selected Key scopes channel tests and model management to its saved models',
  async ({ page }) => {
    await loginAsRoot(page)

    const channelName = `e2e-key-model-scope-${Date.now()}`
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'multi_to_single',
        multi_key_mode: 'random',
        channel: {
          name: channelName,
          type: 1,
          key: ['e2e-key-model-scope-a', 'e2e-key-model-scope-b'].join('\n'),
          models: 'model-a,model-b',
          group: 'default',
          status: 1,
        },
      },
    })
    const channelId = created.data?.ids[0]
    expect(channelId).toBeGreaterThan(0)

    const status = await apiRequest<{
      keys: { id: string; rev: number; index: number; key_preview: string }[]
    }>(page, '/api/channel/multi_key/manage', {
      method: 'POST',
      data: { channel_id: channelId, action: 'get_key_status', page_size: 100 },
    })
    const keyB = status.data?.keys.find((key) => key.index === 1)
    if (!keyB) throw new Error('The created channel is missing Key B')

    await apiRequest(page, '/api/channel/multi_key/manage', {
      method: 'POST',
      data: {
        channel_id: channelId,
        action: 'set_key_models',
        key_entry_id: keyB.id,
        expected_rev: keyB.rev,
        models: ['model-b'],
        scope_mode: 'allowlist',
      },
    })

    await page.addInitScript(() => {
      window.localStorage.setItem('channels:view-mode', 'table')
    })
    await page.goto('/channels')
    await page.getByPlaceholder('Filter by name, ID, or key...').fill(channelName)
    const channelRow = page.getByRole('row').filter({ hasText: channelName })
    await expect(channelRow).toHaveCount(1)

    await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Test Connection', exact: true }).click()

    const testDialog = page.getByRole('dialog', {
      name: `Test Channel Connection: ${channelName}`,
      exact: true,
    })
    await testDialog.getByRole('combobox', { name: 'Tested key' }).click()
    await page
      .getByRole('option', {
        name: `2 · ${keyB.key_preview} · Enabled`,
        exact: true,
      })
      .click()

    const testTable = testDialog.getByRole('table')
    await expect(
      testTable.getByRole('row').filter({ hasText: 'model-b' })
    ).toHaveCount(1)
    await expect(
      testTable.getByRole('row').filter({ hasText: 'model-a' })
    ).toHaveCount(0)
    await testDialog.getByRole('button', { name: 'Close', exact: true }).first().click()

    await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
    const manager = page.getByRole('dialog', { name: /Multi-Key Management/ })
    const keyRow = manager.getByRole('row').filter({ hasText: keyB.id })
    await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Set Models', exact: true }).click()

    const editor = page.getByRole('dialog', { name: 'Allowed Models', exact: true })
    await expect(
      editor.getByRole('switch', { name: 'All models', exact: true })
    ).not.toBeChecked()
    const selectedModels = editor.locator('[data-slot="combobox-chip"]')
    await expect(selectedModels).toHaveCount(1)
    await expect(
      selectedModels.getByRole('button', { name: 'model-b', exact: true })
    ).toBeVisible()
  }
)

import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Locator, Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type ChannelRecord = { id: number; models: string; model_mapping: string }
type KeyRecord = { id: string; rev: number; index: number; models?: string[]; scope_mode: string; model_mapping: string; model_mapping_mode: string }

async function openChannelEditor(page: Page, name: string): Promise<Locator> {
  await page.goto('/channels')
  await page.getByRole('button', { name: 'Table view', exact: true }).click()
  await page.getByPlaceholder('Filter by name, ID, or key...').fill(name)
  const row = page.getByRole('row').filter({ has: page.getByText(name, { exact: true }) })
  await expect(row).toHaveCount(1)
  await row.getByRole('button', { name: 'Edit', exact: true }).click()
  const drawer = page.getByRole('dialog', { name: 'Edit Channel', exact: true })
  await expect(drawer.locator('input[name="name"]')).toHaveValue(name)
  await expect(drawer.getByRole('button', { name: 'Update Channel', exact: true })).toBeEnabled()
  return drawer
}

async function saveChannel(page: Page, drawer: Locator): Promise<void> {
  const saved = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/channel/' && response.request().method() === 'PUT')
  await drawer.getByRole('button', { name: 'Update Channel', exact: true }).click()
  const submit = page.getByRole('button', { name: 'Submit directly', exact: true })
  const dialog = page.getByRole('alertdialog').filter({ has: submit })
  // Retained rules not in the model list still use the existing explicit Save confirmation.
  await expect(dialog).toBeVisible()
  await submit.click()
  const response = await saved
  expect(response.ok()).toBe(true)
  expect((await response.json()).success).toBe(true)
  await expect(drawer).toHaveCount(0)
}

test('channel prefix preview, conflict decisions, normal Save and model removal retain aliases after reload', async ({ page }, testInfo) => {
  await loginAsRoot(page)
  const name = `e2e-prefix-${randomUUID()}`
  const created = await apiRequest<{ id: number }>(page, '/api/channel/', {
    method: 'POST',
    data: { mode: 'single', channel: { name, type: 1, key: 'e2e-prefix-not-a-real-upstream-key', models: 'google/gemma-3-12b-it,manual,a/x,b/x,vendor/existing', group: 'default', status: 1, model_mapping: '{"z-unused":"Z-Upstream","gemma-10":"Ten-Upstream","gemma-2":"Two-Upstream","existing":"Original-Upstream"}' } },
  })
  const id = created.data!.id
  expect(id).toBeGreaterThan(0)
  try {
    let drawer = await openChannelEditor(page, name)
    await drawer.getByRole('tab', { name: /Routing & Mapping/ }).click()
    let editor = drawer.getByRole('group', { name: 'Model Mapping', exact: true })
    await editor.getByRole('button', { name: 'Map without vendor prefix', exact: true }).click()
    let preview = page.getByRole('alertdialog', { name: 'Preview vendor prefix mappings', exact: true })
    await expect(preview.getByText('x: a/x, b/x', { exact: true })).toBeVisible()
    await expect(preview.getByRole('button', { name: 'Apply to draft', exact: true })).toBeDisabled()
    await preview.getByRole('button', { name: 'Cancel', exact: true }).click()
    let stored = await apiRequest<ChannelRecord>(page, `/api/channel/${id}`)
    expect(stored.data?.models).toContain('google/gemma-3-12b-it')
    expect(JSON.parse(stored.data!.model_mapping)).not.toHaveProperty('gemma-3-12b-it')
    await editor.getByRole('button', { name: 'Map without vendor prefix', exact: true }).click()
    preview = page.getByRole('alertdialog', { name: 'Preview vendor prefix mappings', exact: true })
    await preview.getByRole('combobox', { name: 'Conflict resolution for existing', exact: true }).click()
    await page.getByRole('option', { name: 'Keep existing mapping', exact: true }).click()
    await expect(preview.getByText('1 mapping(s) added; 1 model ID(s) replaced', { exact: true })).toBeVisible()
    await expect.poll(() => preview.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
    await preview.screenshot({ path: testInfo.outputPath('channel-prefix-preview.png') })
    await preview.getByRole('button', { name: 'Apply to draft', exact: true }).click()
    await expect(editor.getByRole('combobox', { name: 'Request Model Name', exact: true }).last()).toHaveValue('gemma-3-12b-it')
    stored = await apiRequest<ChannelRecord>(page, `/api/channel/${id}`)
    expect(stored.data?.models).toContain('google/gemma-3-12b-it')
    await editor.getByRole('button', { name: 'Sort A-Z', exact: true }).click()
    await saveChannel(page, drawer)
    stored = await apiRequest<ChannelRecord>(page, `/api/channel/${id}`)
    expect(stored.data?.models).toBe('gemma-3-12b-it,manual,a/x,b/x,vendor/existing')
    expect(JSON.parse(stored.data!.model_mapping)).toEqual({ existing: 'Original-Upstream', 'gemma-2': 'Two-Upstream', 'gemma-3-12b-it': 'google/gemma-3-12b-it', 'gemma-10': 'Ten-Upstream', 'z-unused': 'Z-Upstream' })
    expect(Object.keys(JSON.parse(stored.data!.model_mapping))).toEqual(['existing', 'gemma-2', 'gemma-3-12b-it', 'gemma-10', 'z-unused'])

    drawer = await openChannelEditor(page, name)
    await expect(drawer.getByRole('button', { name: 'gemma-3-12b-it', exact: true })).toBeVisible()
    await drawer.getByRole('button', { name: 'Configure Models', exact: true }).click()
    const models = page.getByRole('dialog', { name: 'Configure Models', exact: true })
    await models.getByRole('checkbox', { name: 'gemma-3-12b-it', exact: true }).uncheck()
    await models.getByRole('button', { name: 'Apply', exact: true }).click()
    await saveChannel(page, drawer)
    stored = await apiRequest<ChannelRecord>(page, `/api/channel/${id}`)
    expect(stored.data!.models.split(',')).not.toContain('gemma-3-12b-it')
    expect(JSON.parse(stored.data!.model_mapping)['gemma-3-12b-it']).toBe('google/gemma-3-12b-it')
    drawer = await openChannelEditor(page, name)
    await drawer.getByRole('tab', { name: /Routing & Mapping/ }).click()
    editor = drawer.getByRole('group', { name: 'Model Mapping', exact: true })
    const source = editor.getByRole('combobox', { name: 'Request Model Name', exact: true }).nth(2)
    await expect(source).toHaveValue('gemma-3-12b-it')
    await expect(editor.getByRole('combobox', { name: 'Upstream Model Name', exact: true }).nth(2)).toHaveValue('google/gemma-3-12b-it')
  } finally {
    await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
  }
})

test('per-Key prefix Save replaces only its list and sorting survives mapping normalization and a later list edit', async ({ page }, testInfo) => {
  await loginAsRoot(page)
  const name = `e2e-key-prefix-${randomUUID()}`
  const created = await apiRequest<{ id: number }>(page, '/api/channel/', {
    method: 'POST',
    data: { mode: 'multi_to_single', multi_key_mode: 'random', channel: { name, type: 1, key: 'e2e-prefix-key-one\ne2e-prefix-key-two', models: 'google/gemma-3-12b-it,manual', group: 'default', status: 1, model_mapping: '{"gemma-10":"Ten-Upstream","gemma-2":"Two-Upstream"}' } },
  })
  const id = created.data!.id
  try {
    const status = await apiRequest<{ keys: KeyRecord[] }>(page, '/api/channel/multi_key/manage', { method: 'POST', data: { channel_id: id, action: 'get_key_status', page: 1, page_size: 10 } })
    const key = status.data!.keys[0]
    const sibling = status.data!.keys[1]
    await page.goto('/channels')
    await page.getByRole('button', { name: 'Table view', exact: true }).click()
    await page.getByPlaceholder('Filter by name, ID, or key...').fill(name)
    const row = page.getByRole('row').filter({ has: page.getByText(name, { exact: true }) })
    await expect(row).toHaveCount(1)
    await row.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
    const manager = page.getByRole('dialog', { name: /Multi-Key Management/ })
    const keyRow = manager.getByRole('row').filter({ has: page.getByRole('button', { name: `View models for Key ${key.id}`, exact: true }) })
    await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Model Mapping', exact: true }).click()
    const editor = page.getByRole('dialog', { name: 'Model Mapping', exact: true })
    await editor.getByRole('button', { name: 'Map without vendor prefix', exact: true }).click()
    const preview = page.getByRole('alertdialog', { name: 'Preview vendor prefix mappings', exact: true })
    await expect(preview.getByRole('button', { name: 'Apply to draft', exact: true })).toBeEnabled()
    await expect(preview.getByText('1 mapping(s) added; 1 model ID(s) replaced', { exact: true })).toBeVisible()
    await expect.poll(() => preview.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
    await preview.screenshot({ path: testInfo.outputPath('key-prefix-preview.png') })
    await preview.getByRole('button', { name: 'Apply to draft', exact: true }).click()
    await editor.getByRole('button', { name: 'Sort A-Z', exact: true }).click()
    const before = await apiRequest<{ keys: KeyRecord[] }>(page, '/api/channel/multi_key/manage', { method: 'POST', data: { channel_id: id, action: 'get_key_status' } })
    expect(before.data!.keys[0].model_mapping).toBe('')
    await editor.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(editor).toHaveCount(0)
    const after = await apiRequest<{ keys: KeyRecord[] }>(page, '/api/channel/multi_key/manage', { method: 'POST', data: { channel_id: id, action: 'get_key_status' } })
    const saved = after.data!.keys.find((entry) => entry.id === key.id)!
    expect(saved.models).toEqual(['gemma-3-12b-it', 'manual'])
    expect(saved.scope_mode).toBe('allowlist')
    expect(saved.model_mapping_mode).toBe('replace')
    expect(Object.keys(JSON.parse(saved.model_mapping))).toEqual(['gemma-2', 'gemma-3-12b-it', 'gemma-10'])
    const unchangedSibling = after.data!.keys.find((entry) => entry.id === sibling.id)!
    expect(unchangedSibling).toMatchObject({ rev: sibling.rev, scope_mode: sibling.scope_mode, model_mapping: sibling.model_mapping })
    expect(unchangedSibling.models ?? []).toEqual(sibling.models ?? [])
    await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Set Models', exact: true }).click()
    const models = page.getByRole('dialog', { name: 'Allowed Models', exact: true })
    const chip = models.locator('[data-slot="combobox-chip"]').filter({ has: page.getByRole('button', { name: 'gemma-3-12b-it', exact: true }) })
    await chip.locator('[data-slot="combobox-chip-remove"]').click()
    await models.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(models).toHaveCount(0)
    await page.reload()
    const retained = await apiRequest<{ keys: KeyRecord[] }>(page, '/api/channel/multi_key/manage', { method: 'POST', data: { channel_id: id, action: 'get_key_status' } })
    const remaining = retained.data!.keys.find((entry) => entry.id === key.id)!
    expect(remaining.models).toEqual(['manual'])
    expect(remaining.model_mapping).toBe(saved.model_mapping)
    expect((await apiRequest<ChannelRecord>(page, `/api/channel/${id}`)).data!.models.split(',')).toContain('google/gemma-3-12b-it')
  } finally {
    await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
  }
})

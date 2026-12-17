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
import { randomUUID } from 'node:crypto'
import { createServer, type Server } from 'node:http'

import { expect, test, type Locator, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

test.use({ locale: 'en-US' })

type ChannelFixture = {
  id: number
  name: string
}

type KeyStatusFixture = {
  id: string
  rev: number
  index: number
  scope_mode?: 'all' | 'allowlist'
  models?: string[]
  key_preview?: string
}

async function createChannel(
  page: Page,
  name: string,
  options: {
    models: string
    keys?: string[]
    baseUrl?: string
  }
): Promise<ChannelFixture> {
  const keys = options.keys ?? [`e2e-${randomUUID()}`]
  const multiKey = keys.length > 1
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: multiKey ? 'multi_to_single' : 'single',
      multi_key_mode: 'random',
      channel: {
        name,
        type: 1,
        key: keys.join('\n'),
        base_url: options.baseUrl ?? 'http://127.0.0.1:1',
        models: options.models,
        group: 'default',
        status: 1,
        setting: '{}',
        settings: '{}',
      },
    },
  })
  const id = created.data?.ids?.[0]
  if (typeof id !== 'number' || id <= 0) {
    throw new Error('Channel creation did not return an ID')
  }
  return { id, name }
}

async function readKeys(page: Page, channelId: number): Promise<KeyStatusFixture[]> {
  const response = await apiRequest<{ keys: KeyStatusFixture[] }>(
    page,
    '/api/channel/multi_key/manage',
    {
      method: 'POST',
      data: {
        channel_id: channelId,
        action: 'get_key_status',
        page_size: 100,
      },
    }
  )
  return response.data?.keys ?? []
}

async function openChannelEditor(page: Page, channelName: string) {
  const region = page.getByRole('region', { name: 'Channels', exact: true })
  await region
    .getByRole('button', { name: channelName, exact: true })
    .click()
  const details = page.getByRole('dialog', {
    name: channelName,
    exact: true,
  })
  await details.getByRole('button', { name: 'Edit', exact: true }).click()
  const editor = page.getByRole('dialog', {
    name: 'Edit Channel',
    exact: true,
  })
  await expect(
    editor.getByRole('textbox', { name: /^Name/ })
  ).toHaveValue(channelName)
  return editor
}

async function openKeyEditor(page: Page, channelName: string, keyId: string) {
  await page.goto(`/channels/?filter=${encodeURIComponent(channelName)}`)
  const channelRow = page.getByRole('row').filter({ hasText: channelName })
  await expect(channelRow).toHaveCount(1)
  await channelRow
    .getByRole('button', { name: 'Open menu', exact: true })
    .click()
  await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
  const manager = page.getByRole('dialog', {
    name: /Multi-Key Management/,
    includeHidden: true,
  })
  const keyRow = manager.getByRole('row').filter({ hasText: keyId })
  await expect(keyRow).toHaveCount(1)
  await keyRow
    .getByRole('button', { name: 'Open menu', exact: true })
    .click()
  await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
  return {
    manager,
    editor: page.getByRole('dialog', {
      name: 'Edit Key',
      exact: true,
    }),
  }
}

async function expectModelControlsWithinEditor(editor: Locator, controls: Locator) {
  await expect.poll(() => editor.evaluate((element) => {
    const bounds = element.getBoundingClientRect()
    return bounds.left >= -1 && bounds.right <= window.innerWidth + 1
  })).toBe(true)
  await expect.poll(() => controls.evaluateAll((elements) => elements.every((element) => {
    const bounds = element.getBoundingClientRect()
    const dialog = element.closest('[role="dialog"]')?.getBoundingClientRect()
    if (!dialog) return false
    return bounds.left >= dialog.left - 1 && bounds.right <= dialog.right + 1
  }))).toBe(true)
  await expect.poll(() => editor.evaluate((element) =>
    element.scrollWidth <= element.clientWidth + 1
  )).toBe(true)
}

async function startModelProvider(
  models: string[]
): Promise<{ server: Server; baseUrl: string }> {
  const server = createServer((request, response) => {
    if (request.url !== '/v1/models') {
      response.writeHead(404).end()
      return
    }
    response.writeHead(200, { 'Content-Type': 'application/json' })
    response.end(
      JSON.stringify({
        object: 'list',
        data: models.map((id) => ({ id })),
      })
    )
  })
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', resolve)
  })
  const address = server.address()
  if (!address || typeof address === 'string') {
    await new Promise<void>((resolve) => server.close(() => resolve()))
    throw new Error('The model provider did not receive a port')
  }
  return { server, baseUrl: `http://127.0.0.1:${address.port}` }
}

test('channel model JSON preserves payloads, invalid drafts and saved data across cancel and failure', async ({ page }) => {
  await loginAsRoot(page)
  await page.addInitScript(() => {
    window.localStorage.setItem('channels:view-mode', 'table')
  })
  const suffix = randomUUID().slice(0, 8)
  const pickerChannel = await createChannel(page, `e2e-model-json-picker-${suffix}`, {
    models: 'seed-model',
  })
  const jsonChannel = await createChannel(page, `e2e-model-json-json-${suffix}`, {
    models: 'seed-model',
  })
  try {
    await page.goto('/channels')
    const pickerEditor = await openChannelEditor(page, pickerChannel.name)
    const pickerModels = pickerEditor.getByRole('group', {
      name: 'Models',
      exact: true,
    })
    const pickerInput = pickerModels.getByRole('combobox', {
      name: 'Select models or add custom ones',
    })
    await pickerInput.fill('model-a,')
    if (await pickerInput.getAttribute('aria-expanded') === 'true') {
      await pickerInput.press('Escape')
    }
    const pickerSave = page.waitForRequest(
      (request) =>
        new URL(request.url()).pathname === '/api/channel/' &&
        request.method() === 'PUT'
    )
    await pickerEditor
      .getByRole('button', { name: 'Update Channel', exact: true })
      .click()
    const pickerPayload = (await pickerSave).postDataJSON() as Record<string, unknown> & {
      models: string
    }
    expect(pickerPayload.models).toBe('seed-model,model-a')
    await expect(pickerEditor).not.toBeVisible()

    await page.reload()
    const jsonEditor = await openChannelEditor(page, jsonChannel.name)
    const models = jsonEditor.getByRole('group', {
      name: 'Models',
      exact: true,
    })
    await expect(models.getByRole('tab', { name: 'Picker', exact: true })).toHaveAttribute('aria-selected', 'true')
    const jsonTab = models.getByRole('tab', { name: 'JSON', exact: true })
    await jsonTab.focus()
    await page.keyboard.press('Enter')
    await expect(jsonTab).toHaveAttribute('aria-selected', 'true')
    const json = models.getByRole('textbox', {
      name: 'Models',
      exact: true,
    })
    const save = jsonEditor.getByRole('button', {
      name: 'Update Channel',
      exact: true,
    })

    for (const value of [
      '[',
      '["seed-model",]',
      '{}',
      '[false]',
      '["seed-model", null]',
      '[""]',
      '["   "]',
      '["seed-model", "seed-model"]',
      '["seed-model", " seed-model "]',
      '["model,a"]',
    ]) {
      await json.fill(value)
      await expect(json).toHaveValue(value)
      await expect(json).toHaveAttribute('aria-invalid', 'true')
      await expect(models.getByRole('alert')).toBeVisible()
      await expect(save).toBeDisabled()
      const picker = models.getByRole('tab', { name: 'Picker', exact: true })
      await expect(picker).toBeEnabled()
      await picker.click()
      await expect(models.getByRole('button', { name: 'seed-model', exact: true })).toBeVisible()
      await expect(save).toBeDisabled()
      await models.getByRole('tab', { name: 'JSON', exact: true }).click()
      await expect(json).toHaveValue(value)
    }

    await json.fill('["seed-model", "model-a"]')
    await expect(models.getByRole('alert')).toHaveCount(0)
    await expect(save).toBeEnabled()
    await models.getByRole('tab', { name: 'Picker', exact: true }).click()
    await expect(models.getByRole('button', { name: 'model-a', exact: true })).toBeVisible()
    await expect(models.getByRole('button', { name: 'seed-model', exact: true })).toBeVisible()
    await jsonTab.click()
    await expect(json).toHaveValue('[\n  "seed-model",\n  "model-a"\n]')
    const jsonSave = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === '/api/channel/' &&
        response.request().method() === 'PUT'
    )
    await save.click()
    const saved = await jsonSave
    expect((await saved.json()).success).toBe(true)
    expect(saved.request().postDataJSON()).toEqual({
      ...pickerPayload,
      id: jsonChannel.id,
      name: jsonChannel.name,
    })
    await expect(jsonEditor).not.toBeVisible()

    await page.reload()
    const parityEditor = await openChannelEditor(page, jsonChannel.name)
    const parityModels = parityEditor.getByRole('group', {
      name: 'Models',
      exact: true,
    })
    await expect(parityModels.getByRole('tab', { name: 'Picker', exact: true })).toHaveAttribute('aria-selected', 'true')
    await expect(parityModels.getByRole('button', { name: 'seed-model', exact: true })).toBeVisible()
    await expect(parityModels.getByRole('button', { name: 'model-a', exact: true })).toBeVisible()
    await parityModels.getByRole('tab', { name: 'JSON', exact: true }).click()
    await parityModels.getByRole('textbox', { name: 'Models', exact: true }).fill('["model-a"]')
    await parityEditor.getByRole('button', { name: 'Update Channel', exact: true }).click()
    await expect(parityEditor).not.toBeVisible()

    await page.reload()
    const reopened = await openChannelEditor(page, jsonChannel.name)
    const reopenedModels = reopened.getByRole('group', {
      name: 'Models',
      exact: true,
    })
    await expect(reopenedModels.getByRole('button', { name: 'model-a', exact: true })).toBeVisible()
    await expect(reopenedModels.getByRole('button', { name: 'seed-model', exact: true })).toHaveCount(0)

    await reopenedModels.getByRole('tab', { name: 'JSON', exact: true }).click()
    const reopenedJson = reopenedModels.getByRole('textbox', {
      name: 'Models',
      exact: true,
    })
    await reopenedJson.fill('["failed-save-model"]')
    let releaseFailure!: () => void
    const failurePending = new Promise<void>((resolve) => {
      releaseFailure = resolve
    })
    await page.route('**/api/channel/', async (route) => {
      if (route.request().method() !== 'PUT') {
        await route.continue()
        return
      }
      await failurePending
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ success: false, message: 'Update failed' }),
      })
    })
    const failedSave = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === '/api/channel/' &&
        response.request().method() === 'PUT'
    )
    try {
      await reopened.getByRole('button', { name: 'Update Channel', exact: true }).click()
      await expect(reopenedJson).toBeDisabled()
      await expect(reopenedModels.getByRole('tab', { name: 'Picker', exact: true })).toBeDisabled()
      await expect(reopened.getByRole('button', { name: 'Update Channel', exact: true })).toBeDisabled()
    } finally {
      releaseFailure()
    }
    expect((await (await failedSave).json()).success).toBe(false)
    await expect(reopenedJson).toHaveValue('["failed-save-model"]')
    await expect(reopened.getByRole('button', { name: 'Update Channel', exact: true })).toBeEnabled()
    await page.unroute('**/api/channel/')
    await reopened.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(reopened).not.toBeVisible()
    await page.reload()
    const afterFailure = await openChannelEditor(page, jsonChannel.name)
    const savedModels = afterFailure.getByRole('group', {
      name: 'Models',
      exact: true,
    })
    await expect(savedModels.getByRole('button', { name: 'model-a', exact: true })).toBeVisible()
    await expect(savedModels.getByRole('button', { name: 'failed-save-model', exact: true })).toHaveCount(0)
  } finally {
    await page.unroute('**/api/channel/').catch(() => undefined)
    await apiRequest(page, `/api/channel/${pickerChannel.id}`, { method: 'DELETE' })
    await apiRequest(page, `/api/channel/${jsonChannel.id}`, { method: 'DELETE' })
  }
})

test('Key JSON keeps stable identity, distinguishes All from explicit empty, and synchronizes candidate sources only on Add all', async ({ page }) => {
  await loginAsRoot(page)
  await page.addInitScript(() => {
    window.localStorage.setItem('channels:view-mode', 'table')
  })
  const provider = await startModelProvider(['upstream-only', 'shared'])
  const channel = await createChannel(page, `e2e-key-json-${randomUUID().slice(0, 8)}`, {
    models: 'channel-only,shared',
    keys: ['key-one', 'key-two'],
    baseUrl: provider.baseUrl,
  })
  try {
    const initialKeys = await readKeys(page, channel.id)
    const selected = initialKeys.find((key) => key.index === 1)
    if (!selected) throw new Error('The created channel is missing its second Key')

    const opened = await openKeyEditor(page, channel.name, selected.id)
    const editor = opened.editor
    await editor.getByRole('tab', { name: 'JSON', exact: true }).click()
    const json = editor.getByRole('textbox', { name: 'Models', exact: true })
    const save = editor.getByRole('button', { name: 'Save', exact: true })
    await expect(json).toHaveValue('[]')
    await expect(editor.getByRole('switch', { name: 'All models', exact: true })).toBeChecked()

    for (const value of [
      '[',
      '["channel-only",]',
      '{}',
      '[false]',
      '["channel-only", null]',
      '[""]',
      '["   "]',
      '["channel-only", "channel-only"]',
      '["channel-only", " channel-only "]',
      '["model,a"]',
    ]) {
      await json.fill(value)
      await expect(json).toHaveAttribute('aria-invalid', 'true')
      await expect(save).toBeDisabled()
      const picker = editor.getByRole('tab', { name: 'Picker', exact: true })
      await expect(picker).toBeEnabled()
      await picker.click()
      await expect(editor.getByRole('switch', { name: 'All models', exact: true })).toBeChecked()
      await editor.getByRole('tab', { name: 'JSON', exact: true }).click()
      await expect(json).toHaveValue(value)
    }
    await json.fill('[]')
    await expect(save).toBeEnabled()
    const allSave = page.waitForRequest(
      (request) =>
        new URL(request.url()).pathname === '/api/channel/multi_key/manage' &&
        request.method() === 'POST' &&
        request.postDataJSON().action === 'set_key_configuration'
    )
    await save.click()
    const allPayload = (await allSave).postDataJSON() as Record<string, unknown>
    expect(allPayload).toMatchObject({
      key_entry_id: selected.id,
      expected_rev: selected.rev,
      scope_mode: 'all',
      models: [],
    })
    await expect(editor).not.toBeVisible()

    const afterAll = (await readKeys(page, channel.id)).find((key) => key.id === selected.id)
    if (!afterAll) throw new Error('The selected Key disappeared after the All save')
    const reopened = await openKeyEditor(page, channel.name, selected.id)
    await reopened.editor.getByRole('button', { name: 'Clear all', exact: true }).click()
    const explicitSave = page.waitForRequest(
      (request) =>
        new URL(request.url()).pathname === '/api/channel/multi_key/manage' &&
        request.method() === 'POST' &&
        request.postDataJSON().action === 'set_key_configuration'
    )
    await reopened.editor.getByRole('button', { name: 'Save', exact: true }).click()
    const explicitPayload = (await explicitSave).postDataJSON() as Record<string, unknown>
    expect(explicitPayload).toMatchObject({
      key_entry_id: selected.id,
      expected_rev: afterAll.rev,
      scope_mode: 'allowlist',
      models: [],
    })
    await expect(reopened.editor).not.toBeVisible()

    const afterExplicit = (await readKeys(page, channel.id)).find((key) => key.id === selected.id)
    if (!afterExplicit) throw new Error('The selected Key disappeared after the explicit empty save')
    const candidateEditor = await openKeyEditor(page, channel.name, selected.id)
    await candidateEditor.editor.getByRole('tab', { name: 'JSON', exact: true }).click()
    const candidateJson = candidateEditor.editor.getByRole('textbox', { name: 'Models', exact: true })
    await expect(candidateJson).toHaveValue('[]')
    await candidateEditor.editor.getByRole('button', { name: 'Fetch from channel', exact: true }).click()
    await expect(candidateEditor.editor.getByRole('button', { name: 'channel-only', exact: true })).toHaveAttribute('aria-pressed', 'false')
    await expect(candidateJson).toHaveValue('[]')
    await candidateEditor.editor.getByRole('button', { name: 'Add all', exact: true }).click()
    await expect(candidateEditor.editor.getByRole('button', { name: 'channel-only', exact: true })).toHaveAttribute('aria-pressed', 'true')
    expect(JSON.parse(await candidateJson.inputValue())).toEqual(['channel-only', 'shared'])
    await candidateEditor.editor.getByRole('button', { name: 'Fetch from upstream', exact: true }).click()
    await expect(candidateEditor.editor.getByText('Models this key serves upstream:', { exact: true })).toBeVisible()
    await expect(candidateEditor.editor.getByText('Channel models', { exact: true })).toHaveCount(0)
    await expect(candidateEditor.editor.getByRole('button', { name: 'upstream-only', exact: true })).toHaveAttribute('aria-pressed', 'false')
    expect(JSON.parse(await candidateJson.inputValue())).toEqual(['channel-only', 'shared'])
    const candidateWrites = page.waitForRequest(
      (request) =>
        new URL(request.url()).pathname === '/api/channel/multi_key/manage' &&
        request.method() === 'POST' &&
        request.postDataJSON().action === 'set_key_configuration'
    )
    await candidateEditor.editor.getByRole('button', { name: 'Add all', exact: true }).click()
    await expect(candidateEditor.editor.getByRole('button', { name: 'upstream-only', exact: true })).toHaveAttribute('aria-pressed', 'true')
    expect(JSON.parse(await candidateJson.inputValue())).toEqual(['channel-only', 'shared', 'upstream-only'])
    await expect(candidateEditor.editor.getByRole('button', { name: 'Add all', exact: true })).toBeDisabled()
    expect((await readKeys(page, channel.id)).find((key) => key.id === selected.id)?.models).toEqual(afterExplicit.models)
    await candidateEditor.editor.getByRole('button', { name: 'Save', exact: true }).click()
    const candidatePayload = (await candidateWrites).postDataJSON() as Record<string, unknown>
    expect(candidatePayload).toMatchObject({
      key_entry_id: selected.id,
      expected_rev: afterExplicit.rev,
      scope_mode: 'allowlist',
      models: ['channel-only', 'shared', 'upstream-only'],
    })
    expect(candidatePayload).not.toHaveProperty('key_index')
    await expect(candidateEditor.editor).not.toBeVisible()
    const afterCandidates = await readKeys(page, channel.id)
    const savedKey = afterCandidates.find((key) => key.id === selected.id)
    expect(savedKey).toMatchObject({
      scope_mode: 'allowlist',
      models: ['channel-only', 'shared', 'upstream-only'],
    })
    // Persisted sibling configuration and revisions stay unchanged; an all-mode
    // Key's diagnostic candidates inherit the expanded channel catalog.
    expect(afterCandidates.filter((key) => key.id !== selected.id)).toEqual(
      initialKeys.filter((key) => key.id !== selected.id).map((key) => ({
        ...key,
        testable_models: ['channel-only', 'shared', 'upstream-only'],
      }))
    )
    if (!savedKey) throw new Error('The saved candidate Key disappeared')
    const failed = await openKeyEditor(page, channel.name, selected.id)
    await failed.editor.getByRole('tab', { name: 'JSON', exact: true }).click()
    const failedJson = failed.editor.getByRole('textbox', { name: 'Models', exact: true })
    const failedDraft = '[ "failed-key-model" ]'
    await failedJson.fill(failedDraft)
    const failureRoute = '**/api/channel/multi_key/manage'
    await page.route(failureRoute, async (route) => {
      if (route.request().method() !== 'POST' || route.request().postDataJSON().action !== 'set_key_configuration') {
        await route.continue()
        return
      }
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ success: false, message: 'Key model update failed' }),
      })
    })
    const failedResponse = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === '/api/channel/multi_key/manage' &&
        response.request().method() === 'POST' &&
        response.request().postDataJSON().action === 'set_key_configuration'
    )
    await failed.editor.getByRole('button', { name: 'Save', exact: true }).click()
    const rejected = await failedResponse
    expect((await rejected.json()).success).toBe(false)
    expect(rejected.request().postDataJSON()).toMatchObject({
      key_entry_id: selected.id,
      expected_rev: savedKey.rev,
      models: ['failed-key-model'],
      scope_mode: 'allowlist',
    })
    await expect(failedJson).toHaveValue(failedDraft)
    await expect(failed.editor.getByRole('button', { name: 'Save', exact: true })).toBeEnabled()
    expect(await readKeys(page, channel.id)).toEqual(afterCandidates)
    await failed.editor.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(failed.editor).not.toBeVisible()
    await page.unroute(failureRoute)
    const restored = await openKeyEditor(page, channel.name, selected.id)
    await expect(restored.editor.getByRole('tab', { name: 'Picker', exact: true })).toHaveAttribute('aria-selected', 'true')
    await expect(restored.editor.getByRole('button', { name: 'failed-key-model', exact: true })).toHaveCount(0)
    await restored.editor.getByRole('tab', { name: 'JSON', exact: true }).click()
    const restoredJson = restored.editor.getByRole('textbox', { name: 'Models', exact: true })
    expect(JSON.parse(await restoredJson.inputValue())).toEqual(savedKey.models)
    await restoredJson.fill('["cancelled-key-model",')
    await expect(restored.editor.getByRole('button', { name: 'Save', exact: true })).toBeDisabled()
    await restored.editor.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(restored.editor).not.toBeVisible()
    const afterCancel = await openKeyEditor(page, channel.name, selected.id)
    await expect(afterCancel.editor.getByRole('tab', { name: 'Picker', exact: true })).toHaveAttribute('aria-selected', 'true')
    await afterCancel.editor.getByRole('tab', { name: 'JSON', exact: true }).click()
    expect(JSON.parse(await afterCancel.editor.getByRole('textbox', { name: 'Models', exact: true }).inputValue())).toEqual(savedKey.models)
    expect(await readKeys(page, channel.id)).toEqual(afterCandidates)
  } finally {
    await page.unroute('**/api/channel/multi_key/manage')
    await new Promise<void>((resolve, reject) =>
      provider.server.close((error) => (error ? reject(error) : resolve()))
    )
    await apiRequest(page, `/api/channel/${channel.id}`, { method: 'DELETE' })
  }
})

test('long model IDs stay bounded and fully accessible in channel and Key Picker and JSON modes at desktop and narrow widths', async ({ page }) => {
  await loginAsRoot(page)
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
  await page.addInitScript(() => {
    window.localStorage.setItem('channels:view-mode', 'table')
  })
  const longModel = 'provider/production-deployment-' + '0123456789abcdef'.repeat(12)
  const jsonDraft = JSON.stringify(['seed-model', longModel], null, 2)
  const channel = await createChannel(page, `e2e-long-model-json-${randomUUID().slice(0, 8)}`, {
    models: 'seed-model',
    keys: ['long-model-key-one', 'long-model-key-two'],
  })
  try {
    const keys = await readKeys(page, channel.id)
    const selected = keys.find((key) => key.index === 1)
    if (!selected) throw new Error('The long-model fixture is missing its second Key')
    for (const width of [1440, 320, 375]) {
      await page.setViewportSize({ width, height: 900 })
      await page.goto(`/channels/?filter=${encodeURIComponent(channel.name)}`)
      const channelEditor = await openChannelEditor(page, channel.name)
      const channelModels = channelEditor.getByRole('group', { name: 'Models', exact: true })
      await expect(channelModels.getByRole('tab', { name: 'Picker', exact: true })).toHaveAttribute('aria-selected', 'true')
      await channelModels.getByRole('tab', { name: 'JSON', exact: true }).click()
      const channelJson = channelModels.getByRole('textbox', { name: 'Models', exact: true })
      await channelJson.fill(jsonDraft)
      await expect(channelJson).toHaveValue(jsonDraft)
      await expectModelControlsWithinEditor(channelEditor, channelModels.locator('[role="tab"], textarea'))
      await channelModels.getByRole('button', { name: 'Copy', exact: true }).click()
      await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(jsonDraft)
      await channelModels.getByRole('tab', { name: 'Picker', exact: true }).click()
      const channelChip = channelModels.getByRole('button', { name: longModel, exact: true })
      await expect(channelChip).toBeVisible()
      await channelChip.focus()
      await page.keyboard.press('Enter')
      await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(longModel)
      await expectModelControlsWithinEditor(channelEditor, channelModels.locator('[data-slot="combobox-chips"], [data-slot="combobox-chip"]'))
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
      await page.screenshot({ path: test.info().outputPath(`channel-model-picker-${width}.png`), fullPage: true })
      await channelModels.getByRole('tab', { name: 'JSON', exact: true }).click()
      await expect(channelJson).toHaveValue(jsonDraft)
      await expectModelControlsWithinEditor(channelEditor, channelModels.locator('[role="tab"], textarea'))
      await page.screenshot({ path: test.info().outputPath(`channel-model-json-${width}.png`), fullPage: true })
      await channelEditor.getByRole('button', { name: 'Cancel', exact: true }).click()
      await expect(channelEditor).not.toBeVisible()

      const opened = await openKeyEditor(page, channel.name, selected.id)
      await opened.editor.getByRole('tab', { name: 'JSON', exact: true }).click()
      const keyJson = opened.editor.getByRole('textbox', { name: 'Models', exact: true })
      await keyJson.fill(jsonDraft)
      await expect(keyJson).toHaveValue(jsonDraft)
      await expectModelControlsWithinEditor(opened.editor, opened.editor.locator('[role="tab"], textarea'))
      await opened.editor.getByRole('button', { name: 'Copy', exact: true }).click()
      await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(jsonDraft)
      await opened.editor.getByRole('tab', { name: 'Picker', exact: true }).click()
      const keyChip = opened.editor.getByRole('button', { name: longModel, exact: true })
      await expect(keyChip).toBeVisible()
      await keyChip.focus()
      await page.keyboard.press('Enter')
      await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(longModel)
      await expectModelControlsWithinEditor(opened.editor, opened.editor.locator('[data-slot="combobox-chips"], [data-slot="combobox-chip"]'))
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
      await page.screenshot({ path: test.info().outputPath(`key-model-picker-${width}.png`), fullPage: true })
      await opened.editor.getByRole('tab', { name: 'JSON', exact: true }).click()
      await expect(keyJson).toHaveValue(jsonDraft)
      await page.screenshot({ path: test.info().outputPath(`key-model-json-${width}.png`), fullPage: true })
      await opened.editor.getByRole('button', { name: 'Cancel', exact: true }).click()
      await expect(opened.editor).not.toBeVisible()
      expect(await readKeys(page, channel.id)).toEqual(keys)
      const stored = await apiRequest<{ models: string }>(page, `/api/channel/${channel.id}`)
      expect(stored.data?.models).toBe('seed-model')
    }
  } finally {
    await apiRequest(page, `/api/channel/${channel.id}`, { method: 'DELETE' })
  }
})

test('long Key IDs remain fully accessible in the manager and scope dialog at desktop and narrow widths', async ({ page }) => {
  await loginAsRoot(page)
  await page.addInitScript(() => {
    window.localStorage.setItem('channels:view-mode', 'table')
  })
  const channel = await createChannel(page, `e2e-key-long-id-${randomUUID().slice(0, 8)}`, {
    models: 'model-a',
    keys: ['long-id-key-one', 'long-id-key-two'],
  })
  const longId = '9007199254740995'
  const originalRoute = '**/api/channel/multi_key/manage'
  await page.route(originalRoute, async (route) => {
    if (route.request().method() !== 'POST' || route.request().postDataJSON().action !== 'get_key_status') {
      await route.continue()
      return
    }
    const response = await route.fetch()
    const body = await response.json() as { data?: { keys?: KeyStatusFixture[] } }
    const keys = body.data?.keys ?? []
    if (keys[1]) keys[1] = { ...keys[1], id: longId }
    await route.fulfill({ response, body: JSON.stringify(body) })
  })
  try {
    for (const width of [1440, 320, 375]) {
      await page.setViewportSize({ width, height: 900 })
      const opened = await openKeyEditor(page, channel.name, longId)
      const manager = opened.manager
      await expect(manager.getByText(longId, { exact: true })).toBeVisible()
      await expect(manager.locator(`[title="${longId}"]`)).toHaveCount(1)
      await expect(opened.editor).toContainText(longId)
      await expect(opened.editor.getByRole('button', { name: 'Cancel', exact: true })).toBeVisible()
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
      await opened.editor.getByRole('button', { name: 'Cancel', exact: true }).click()
      await expect(opened.editor).not.toBeVisible()
    }
  } finally {
    await page.unroute(originalRoute)
    await apiRequest(page, `/api/channel/${channel.id}`, { method: 'DELETE' })
  }
})

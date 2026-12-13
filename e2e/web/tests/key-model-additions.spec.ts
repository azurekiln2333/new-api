import { expect, test } from '@playwright/test'
import type { Locator } from '@playwright/test'
import { createServer } from 'node:http'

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
  await editor.getByRole('button', { name: 'Fetch from channel', exact: true }).click()
  await expect(editor.getByRole('switch', { name: 'All models', exact: true })).toBeChecked()
  await expect(editor.locator('[data-slot="combobox-chip"]')).toHaveCount(0)
  await editor.getByRole('button', { name: 'Add all', exact: true }).click()
  await editor.getByRole('button', { name: 'Add missing models', exact: true }).click()
  await expect(editor.locator('[data-slot="combobox-chip"]')).toHaveText([
    'channel-only',
    'gpt-6.2-astra',
    'gpt-6-astra',
  ])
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

test('upstream Add all selects only fetched candidates for inherited and explicit Key scopes', async ({ page }) => {
  const requests: { path: string; authorization: string | undefined }[] = []
  const provider = createServer((request, response) => {
    requests.push({ path: request.url ?? '', authorization: request.headers.authorization })
    if (request.url !== '/v1/models') {
      response.writeHead(404).end()
      return
    }
    response.writeHead(200, { 'Content-Type': 'application/json' })
    response.end(JSON.stringify({
      object: 'list',
      data: [{ id: 'upstream-only' }, { id: 'shared' }, { id: 'upstream-only' }],
    }))
  })
  await new Promise<void>((resolve, reject) => {
    provider.once('error', reject)
    provider.listen(0, '127.0.0.1', resolve)
  })
  try {
    const address = provider.address()
    if (!address || typeof address === 'string') throw new Error('Provider address was not allocated')
    await loginAsRoot(page)
    const channelName = 'e2e-key-candidates-' + Date.now()
    const credentials = ['candidate-key-one', 'candidate-key-two']
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'multi_to_single',
        multi_key_mode: 'random',
        channel: {
          name: channelName,
          type: 1,
          key: credentials.join(String.fromCharCode(10)),
          models: 'channel-only,shared',
          base_url: 'http://127.0.0.1:' + address.port,
          group: 'default',
          status: 1,
        },
      },
    })
    const channelId = created.data?.ids[0]
    if (!channelId) throw new Error('Candidate channel was not created')
    type SavedKey = { id: string; rev: number; index: number; models: string[]; scope_mode: string }
    const initial = await apiRequest<{ keys: SavedKey[] }>(page, '/api/channel/multi_key/manage', {
      method: 'POST', data: { channel_id: channelId, action: 'get_key_status' },
    })
    const keys = initial.data?.keys
    if (!keys || keys.length !== 2) throw new Error('Expected exactly two saved Keys')
    const second = keys.find((key) => key.index === 1)
    if (!second) throw new Error('Explicit-scope Key was not created')
    await apiRequest(page, '/api/channel/multi_key/manage', {
      method: 'POST',
      data: { channel_id: channelId, action: 'set_key_models', key_entry_id: second.id, expected_rev: second.rev, scope_mode: 'allowlist', models: ['saved-only'] },
    })
    await page.addInitScript(() => window.localStorage.setItem('channels:view-mode', 'table'))
    for (const key of keys) {
      await page.goto('/channels')
      await page.getByPlaceholder('Filter by name, ID, or key...').fill(channelName)
      const row = page.getByRole('row').filter({ hasText: channelName })
      await row.getByRole('button', { name: 'Open menu', exact: true }).click()
      await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
      const manager = page.getByRole('dialog', { name: /Multi-Key Management/ })
      const keyRow = manager.getByRole('row').filter({ hasText: key.id })
      await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
      await page.getByRole('menuitem', { name: 'Set Models', exact: true }).click()
      const editor = page.getByRole('dialog', { name: 'Allowed Models', exact: true })
      const expectedDraft = key.index === 0 ? [] : ['saved-only']
      const before = await apiRequest<{ keys: SavedKey[] }>(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channelId, action: 'get_key_status' },
      })
      await editor.getByRole('button', { name: 'Fetch from channel', exact: true }).click()
      await expect(editor.getByRole('button', { name: 'channel-only', exact: true })).toHaveAttribute('aria-pressed', 'false')
      await editor.getByRole('button', { name: 'Fetch from upstream', exact: true }).click()
      await expect(editor.getByRole('button', { name: 'upstream-only', exact: true })).toHaveAttribute('aria-pressed', 'false')
      await expect(editor.getByRole('button', { name: 'channel-only', exact: true })).toHaveCount(0)
      await expect(editor.locator('[data-slot="combobox-chip"]')).toHaveText(expectedDraft)
      const fetched = await apiRequest<{ keys: SavedKey[] }>(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channelId, action: 'get_key_status' },
      })
      expect(fetched.data?.keys).toEqual(before.data?.keys)
      await editor.getByRole('button', { name: 'Add all', exact: true }).click()
      const expected = [...expectedDraft, 'upstream-only', 'shared']
      await expect(editor.locator('[data-slot="combobox-chip"]')).toHaveText(expected)
      await expect(editor.getByRole('button', { name: 'Add all', exact: true })).toBeDisabled()
      await page.screenshot({ path: test.info().outputPath('key-model-candidates-' + key.index + '.png'), fullPage: true })
      await editor.getByRole('button', { name: 'Save', exact: true }).click()
      await expect(editor).toHaveCount(0)
      await page.reload()
      const saved = await apiRequest<{ keys: SavedKey[] }>(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channelId, action: 'get_key_status' },
      })
      const selected = saved.data?.keys.find((entry) => entry.id === key.id)
      expect(selected?.models).toEqual([...expected].sort())
      expect(selected?.scope_mode).toBe('allowlist')
      expect(saved.data?.keys.filter((entry) => entry.id !== key.id)).toEqual(
        before.data?.keys.filter((entry) => entry.id !== key.id)
      )
    }
    expect(requests).toEqual(credentials.map((credential) => ({ path: '/v1/models', authorization: 'Bearer ' + credential })))
  } finally {
    await new Promise<void>((resolve, reject) => provider.close((error) => error ? reject(error) : resolve()))
  }
})

for (const width of [1440, 375]) {
  test(`Multi-Key creation discovers every credential and one batch Apply saves independent scopes at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 1000 })
    const requests: string[] = []
    const inventories: Record<string, string[]> = {
      'creation-alpha-key': ['alpha-model', 'shared-model'],
      'creation-beta-key': ['beta-model', 'shared-model'],
    }
    const provider = createServer((request, response) => {
      if (request.url !== '/v1/models') {
        response.writeHead(404).end()
        return
      }
      const credential = request.headers.authorization?.replace(/^Bearer /, '') ?? ''
      requests.push(credential)
      const models = inventories[credential]
      if (!models) {
        response.writeHead(401).end()
        return
      }
      response.writeHead(200, { 'Content-Type': 'application/json' })
      response.end(JSON.stringify({ data: models.map((id) => ({ id })) }))
    })
    await new Promise<void>((resolve, reject) => {
      provider.once('error', reject)
      provider.listen(0, '127.0.0.1', resolve)
    })
    const withinViewport = async (control: Locator) => {
      await control.scrollIntoViewIfNeeded()
      await expect(control).toBeVisible()
      const bounds = await control.boundingBox()
      expect(bounds).not.toBeNull()
      if (!bounds) throw new Error('Visible action has no bounds')
      expect(bounds.x).toBeGreaterThanOrEqual(0)
      expect(bounds.x + bounds.width).toBeLessThanOrEqual(width)
      expect(bounds.y).toBeGreaterThanOrEqual(0)
      expect(bounds.y + bounds.height).toBeLessThanOrEqual(1000)
    }
    let channelId: number | undefined
    const channelName = `e2e-multikey-discovery-${width}-${Date.now()}`
    try {
      const address = provider.address()
      if (!address || typeof address === 'string') throw new Error('Provider did not start')
      await loginAsRoot(page)
      await page.addInitScript(() => window.localStorage.setItem('channels:view-mode', 'table'))
      await page.goto('/channels')
      await page.getByRole('button', { name: width < 640 ? 'Create' : 'Create Channel', exact: true }).click()
      const drawer = page.getByRole('dialog', { name: 'Create Channel', exact: true })
      await drawer.getByRole('option', { name: 'OpenAI Built-in #1', exact: true }).click()
      const name = channelName
      await drawer.getByRole('textbox', { name: /^Name/ }).fill(name)
      await drawer.getByRole('textbox', { name: 'Base URL', exact: true }).fill(`http://127.0.0.1:${address.port}`)
      await drawer.getByRole('combobox', { name: 'Add Mode', exact: true }).click()
      await expect(page.getByRole('option', { name: 'Batch Add (one key per line)', exact: true })).toHaveCount(0)
      await page.getByRole('option', { name: 'Multi-Key Mode (multiple keys, one channel)', exact: true }).click()
      await drawer.getByRole('textbox', { name: /^API Key/ }).fill('creation-alpha-key\ncreation-beta-key')
      await drawer.getByRole('button', { name: 'Fetch from Upstream', exact: true }).click()
      for (const model of ['alpha-model', 'shared-model', 'beta-model']) {
        await expect(drawer.getByRole('checkbox', { name: model, exact: true })).not.toBeChecked()
      }
      expect([...requests].sort()).toEqual(['creation-alpha-key', 'creation-beta-key'])
      await expect(drawer.locator('[data-slot="combobox-chip"]').filter({ hasText: /alpha-model|beta-model|shared-model/ })).toHaveCount(0)
      await drawer.getByRole('checkbox', { name: 'alpha-model', exact: true }).check()
      await drawer.getByRole('checkbox', { name: 'shared-model', exact: true }).check()
      await drawer.getByRole('checkbox', { name: 'beta-model', exact: true }).check()
      const create = drawer.getByRole('button', { name: 'Create Channel', exact: true })
      await withinViewport(create)
      const creationResponse = page.waitForResponse((response) => {
        const url = new URL(response.url())
        return url.origin === new URL(page.url()).origin &&
          url.pathname.replace(/\/$/, '') === '/api/channel' &&
          response.request().method() === 'POST' &&
          (response.status() < 300 || response.status() >= 400)
      })
      await create.click()
      const response = await creationResponse
      expect(response.ok()).toBe(true)
      const creation = await response.json() as { success?: boolean; data?: { ids?: number[] } }
      expect(creation.success).toBe(true)
      channelId = creation.data?.ids?.[0]
      expect(channelId).toBeGreaterThan(0)
      await expect(drawer).toHaveCount(0)
      await page.goto(`/channels/?filter=${encodeURIComponent(name)}`)
      const channelRow = page.getByRole('row').filter({ hasText: name })
      await expect(channelRow).toHaveCount(1)
      await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
      await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
      const manager = page.getByRole('dialog', { name: /Multi-Key Management/ })
      const summary = await apiRequest<{ items: { id: number; name: string }[] }>(page, '/api/channel/search', { params: { keyword: name } })
      const channel = summary.data?.items.find((item) => item.name === name)
      if (!channel) throw new Error('The new channel was not found')
      expect(channel.id).toBe(channelId)
      type SavedKey = { id: string; rev: number; index: number; scope_mode: string; models?: string[] }
      const initial = await apiRequest<{ keys: SavedKey[] }>(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channel.id, action: 'get_key_status' },
      })
      const keys = initial.data?.keys
      if (!keys || keys.length !== 2) throw new Error('Multi-Key creation did not keep exactly two allocations')
      await manager.getByRole('button', { name: 'Sync models from upstream', exact: true }).click()
      const sync = page.getByRole('dialog', { name: 'Sync models from upstream', exact: true })
      const first = sync.getByRole('group', { name: `Models for Key ${keys[0].id}`, exact: true })
      const second = sync.getByRole('group', { name: `Models for Key ${keys[1].id}`, exact: true })
      await expect(first.getByRole('checkbox', { name: 'alpha-model', exact: true })).not.toBeChecked()
      await expect(first.getByRole('checkbox', { name: 'beta-model', exact: true })).toHaveCount(0)
      await expect(second.getByRole('checkbox', { name: 'beta-model', exact: true })).not.toBeChecked()
      await expect(second.getByRole('checkbox', { name: 'alpha-model', exact: true })).toHaveCount(0)
      const afterFetch = await apiRequest<{ keys: SavedKey[] }>(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channel.id, action: 'get_key_status' },
      })
      expect(afterFetch.data?.keys).toEqual(keys)
      await first.getByRole('checkbox', { name: 'alpha-model', exact: true }).check()
      await second.getByRole('checkbox', { name: 'beta-model', exact: true }).check()
      const apply = sync.getByRole('button', { name: 'Apply', exact: true })
      await withinViewport(apply)
      await page.screenshot({ path: test.info().outputPath(`multi-key-selection-${width}.png`), fullPage: true })
      await apply.click()
      // R63b: a successful save closes the preview on its own; no Done click.
      await expect(sync).toHaveCount(0)
      await page.reload()
      const saved = await apiRequest<{ keys: SavedKey[] }>(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channel.id, action: 'get_key_status' },
      })
      for (const [index, model] of ['alpha-model', 'beta-model'].entries()) {
        expect(saved.data?.keys[index]).toMatchObject({ id: keys[index].id, scope_mode: 'allowlist', models: [model] })
      }
      await page.goto(`/channels/?filter=${encodeURIComponent(name)}`)
      await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
      await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
      for (const [index, model] of ['alpha-model', 'beta-model'].entries()) {
        const keyRow = manager.getByRole('row').filter({ has: page.getByText(keys[index].id, { exact: true }) })
        await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
        await page.getByRole('menuitem', { name: 'Set Models', exact: true }).click()
        const editor = page.getByRole('dialog', { name: 'Allowed Models', exact: true })
        await expect(editor.getByRole('switch', { name: 'All models', exact: true })).not.toBeChecked()
        await expect(editor.locator('[data-slot="combobox-chip"]')).toHaveText([model])
        await withinViewport(editor.getByRole('button', { name: 'Save', exact: true }))
        await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
      }
      expect([...requests].sort()).toEqual(['creation-alpha-key', 'creation-alpha-key', 'creation-beta-key', 'creation-beta-key'])
    } finally {
      try {
        if (!channelId && !page.isClosed()) {
          const remaining = await apiRequest<{ items: { id: number; name: string }[] }>(page, '/api/channel/search', {
            params: { keyword: channelName },
          })
          channelId = remaining.data?.items.find((item) => item.name === channelName)?.id
        }
        if (channelId) await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
      } finally {
        await new Promise<void>((resolve, reject) => provider.close((error) => error ? reject(error) : resolve()))
      }
    }
  })
}


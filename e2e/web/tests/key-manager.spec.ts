import { expect, test } from '@playwright/test'
import { createServer } from 'node:http'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type KeyPage = {
  revision: number
  keys: {
    id: string
    rev: number
    index: number
    name: string
    remark: string
    reason?: string
    status: number
    key_preview: string
    upstream_protocol: string
    max_concurrent_requests: number | null
    concurrency_group_id: string
    models?: string[]
    scope_mode: 'all' | 'allowlist'
  }[]
  concurrency_groups: { id: string; name: string }[]
}

for (const width of [1440, 390]) {
  test(`R80 one editor saves combined changes, preserves empty secrets and rolls back invalid drafts at ${width}px`, async ({ page }, testInfo) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width, height: 900 })
    const credentials: string[] = []
    const provider = createServer((request, response) => {
      if (request.url !== '/v1/models') {
        response.writeHead(404).end()
        return
      }
      credentials.push(request.headers.authorization ?? '')
      response.writeHead(200, { 'Content-Type': 'application/json' })
      response.end(JSON.stringify({ data: [{ id: 'r80-model-a' }, { id: 'r80-model-b' }] }))
    })
    await new Promise<void>((resolve, reject) => {
      provider.once('error', reject)
      provider.listen(0, '127.0.0.1', resolve)
    })
    let channelId: number | undefined
    try {
      const address = provider.address()
      if (!address || typeof address === 'string') throw new Error('R80 upstream needs a loopback port')
      await loginAsRoot(page)
      await page.addInitScript(() => {
        localStorage.setItem('channels:view-mode', 'table')
        localStorage.setItem('newapi:key-manager:v1:status', 'all')
      })
      const channelName = `e2e-r80-editor-${width}-${Date.now()}`
      const originalSecret = `r80-original-secret-${width}`
      const replacementSecret = `r80-replacement-secret-${width}`
      const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
        method: 'POST',
        data: {
          mode: 'multi_to_single', multi_key_mode: 'random',
          channel: {
            name: channelName, type: 1, status: 1, group: 'default',
            key: `${originalSecret}\nr80-sibling-secret`,
            models: 'r80-model-a,r80-model-b', base_url: `http://127.0.0.1:${address.port}`,
          },
        },
      })
      channelId = created.data?.ids[0]
      if (!channelId) throw new Error('R80 channel was not created')
      const readStatus = async () => {
        const response = await apiRequest<KeyPage>(page, '/api/channel/multi_key/manage', {
          method: 'POST', data: { channel_id: channelId, action: 'get_key_status' },
        })
        if (!response.data) throw new Error('R80 Key status is missing')
        return {
          revision: response.data.revision,
          keys: response.data.keys,
          // Live group samples have a new timestamp on every read. Compare
          // saved configuration when checking cancellation and rollback.
          concurrency_groups: response.data.concurrency_groups.map((group) => ({ id: group.id, name: group.name })),
        }
      }
      const initial = await readStatus()
      const target = initial.keys[0]
      const sibling = initial.keys[1]
      if (!target || !sibling) throw new Error('R80 requires two stable allocations')
      await apiRequest(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channelId, action: 'disable_key', key_entry_id: target.id, expected_rev: target.rev },
      })
      const disabled = await readStatus()
      await apiRequest(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channelId, action: 'create_concurrency_group', expected_revision: disabled.revision, name: 'R80 shared pool', max_concurrent_requests: 9 },
      })
      let before = await readStatus()
      const group = before.concurrency_groups.find((item) => item.name === 'R80 shared pool')
      if (!group) throw new Error('R80 concurrency group was not created')
      const writes: Record<string, unknown>[] = []
      page.on('request', (request) => {
        if (new URL(request.url()).pathname !== '/api/channel/multi_key/manage' || request.method() !== 'POST') return
        const body = request.postDataJSON() as Record<string, unknown>
        if (body.action !== 'get_key_status' && body.action !== 'get_concurrency_groups' && body.action !== 'fetch_key_models') writes.push(body)
      })
      await page.goto(`/channels/?filter=${encodeURIComponent(channelName)}`)
      const channelRow = page.getByRole('row').filter({ hasText: channelName })
      const manager = page.getByRole('dialog', { name: /Multi-Key Management/ })
      const row = manager.getByRole('row').filter({ has: page.getByRole('cell', { name: target.id, exact: true }) })
      const editor = page.getByRole('dialog', { name: 'Edit Key', exact: true })
      const openManager = async () => {
        await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
        await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
      }
      const openEditor = async () => {
        await row.getByRole('button', { name: 'Open menu', exact: true }).click()
        await expect(page.getByRole('menuitem', { name: 'Edit', exact: true })).toHaveCount(1)
        for (const oldAction of ['Name', 'Remark', 'Set Models', 'Key concurrency limit']) {
          await expect(page.getByRole('menuitem', { name: oldAction, exact: true })).toHaveCount(0)
        }
        await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
        await expect(editor).toBeVisible()
        await expect(editor.getByLabel('Key', { exact: true })).toHaveValue('')
      }
      await openManager()
      await expect(manager.getByRole('columnheader', { name: 'Upstream protocol', exact: true })).toHaveCount(0)
      await expect(row.getByRole('combobox')).toHaveCount(0)
      await expect(manager).not.toContainText(originalSecret)
      await openEditor()
      const name = editor.getByRole('textbox', { name: 'Name', exact: true })
      const secret = editor.getByLabel('Key', { exact: true })
      const remark = editor.getByRole('textbox', { name: 'Remark', exact: true })
      const reason = editor.getByRole('textbox', { name: 'Disabled Reason', exact: true })
      const protocol = editor.getByRole('combobox', { name: 'Upstream protocol', exact: true })
      const inherit = editor.getByRole('switch', { name: 'Inherit channel concurrency', exact: true })
      const limit = editor.getByRole('textbox', { name: 'Concurrency limit', exact: true })
      const pool = editor.getByRole('combobox', { name: 'Concurrency group', exact: true })
      const save = editor.getByRole('button', { name: 'Save', exact: true })
      const cancel = editor.getByRole('button', { name: 'Cancel', exact: true })
      await expect(save).toHaveCount(1)
      await expect(cancel).toHaveCount(1)
      await expect(editor.getByRole('switch', { name: 'All models', exact: true })).toBeChecked()
      await expect(inherit).toBeChecked()
      await expect(protocol).toContainText('Inherit existing routing')
      await expect(reason).toBeEditable()
      // Selecting a protocol changes only the draft until the one Save action.
      for (const option of ['Anthropic Messages (/v1/messages)', 'Chat Completions only', 'Responses only', 'Inherit existing routing']) {
        await protocol.click()
        await page.getByRole('option', { name: option, exact: true }).click()
        await expect(protocol).toContainText(option)
      }
      await name.fill('Kept with original secret')
      await remark.fill('Metadata-only edit')
      expect(writes).toEqual([])
      const emptySave = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/channel/multi_key/manage' && response.request().method() === 'POST' && response.request().postDataJSON().action === 'set_key_configuration')
      await save.click()
      const emptyResponse = await emptySave
      expect(emptyResponse.ok()).toBe(true)
      expect((await emptyResponse.json()).success).toBe(true)
      expect(writes).toHaveLength(1)
      expect(writes[0]).toMatchObject({
        action: 'set_key_configuration', channel_id: channelId,
        key_entry_id: target.id, expected_rev: before.keys[0].rev, expected_revision: before.revision,
        name: 'Kept with original secret', remark: 'Metadata-only edit', secret: '',
        upstream_protocol: 'inherit', max_concurrent_requests: null, concurrency_group_id: '', scope_mode: 'all', models: [],
      })
      expect(writes[0]).not.toHaveProperty('key_index')
      await expect(editor).toHaveCount(0)
      let current = await readStatus()
      expect(current.keys[0]).toMatchObject({ id: target.id, rev: before.keys[0].rev + 1, status: 2, name: 'Kept with original secret', remark: 'Metadata-only edit' })
      await apiRequest(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channelId, action: 'fetch_key_models', key_entry_id: target.id, expected_rev: current.keys[0].rev },
      })
      expect(credentials).toEqual([`Bearer ${originalSecret}`])

      before = current
      await openEditor()
      await expect(name).toHaveValue('Kept with original secret')
      await expect(remark).toHaveValue('Metadata-only edit')
      await name.fill('Combined account')
      await secret.fill(replacementSecret)
      await remark.fill('Combined note')
      await reason.fill('Combined disabled reason')
      await protocol.click()
      await page.getByRole('option', { name: 'Responses only', exact: true }).click()
      await inherit.click()
      await limit.fill('3')
      await pool.click()
      await page.getByRole('option', { name: 'R80 shared pool', exact: true }).click()
      await editor.getByRole('tab', { name: 'JSON', exact: true }).click()
      const models = editor.getByRole('textbox', { name: 'Models', exact: true })
      await models.fill('["r80-model-b"]')
      for (const control of [name, secret, remark, reason, protocol, inherit, limit, pool, models, save, cancel]) {
        await control.scrollIntoViewIfNeeded()
        await expect(control).toBeVisible()
        const bounds = await control.boundingBox()
        if (!bounds) throw new Error('An R80 editor control has no visible bounds')
        expect(bounds.x).toBeGreaterThanOrEqual(0)
        expect(bounds.x + bounds.width).toBeLessThanOrEqual(width)
        expect(bounds.y).toBeGreaterThanOrEqual(0)
        expect(bounds.y + bounds.height).toBeLessThanOrEqual(900)
      }
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
      await expect.poll(() => editor.evaluate((element) => element.scrollWidth <= element.clientWidth + 1)).toBe(true)
      await page.screenshot({ path: testInfo.outputPath(`r80-combined-editor-${width}.png`), fullPage: true })
      expect(writes).toHaveLength(1)
      const combinedSave = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/channel/multi_key/manage' && response.request().method() === 'POST' && response.request().postDataJSON().action === 'set_key_configuration')
      await save.click()
      const combinedResponse = await combinedSave
      expect(combinedResponse.ok()).toBe(true)
      expect((await combinedResponse.json()).success).toBe(true)
      expect(writes).toHaveLength(2)
      expect(writes[1]).toEqual({
        action: 'set_key_configuration', channel_id: channelId,
        key_entry_id: target.id, expected_rev: before.keys[0].rev, expected_revision: before.revision,
        name: 'Combined account', remark: 'Combined note', reason: 'Combined disabled reason', secret: replacementSecret,
        upstream_protocol: 'responses', max_concurrent_requests: 3, concurrency_group_id: group.id,
        scope_mode: 'allowlist', models: ['r80-model-b'],
      })
      await expect(editor).toHaveCount(0)
      await page.reload()
      await openManager()
      await expect(manager).not.toContainText(replacementSecret)
      current = await readStatus()
      expect(current.keys[0]).toMatchObject({
        id: target.id, rev: before.keys[0].rev + 1, status: 2,
        name: 'Combined account', remark: 'Combined note', reason: 'Combined disabled reason',
        upstream_protocol: 'responses', max_concurrent_requests: 3, concurrency_group_id: group.id,
        scope_mode: 'allowlist', models: ['r80-model-b'],
      })
      expect(current.keys[1]).toEqual(sibling)
      await apiRequest(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channelId, action: 'fetch_key_models', key_entry_id: target.id, expected_rev: current.keys[0].rev },
      })
      expect(credentials).toEqual([`Bearer ${originalSecret}`, `Bearer ${replacementSecret}`])
      await openEditor()
      await expect(name).toHaveValue('Combined account')
      await expect(remark).toHaveValue('Combined note')
      await expect(reason).toHaveValue('Combined disabled reason')
      await expect(protocol).toContainText('Responses only')
      await expect(pool).toContainText('R80 shared pool')
      await expect(editor.locator('[data-slot="combobox-chip"]')).toHaveText(['r80-model-b'])
      await name.fill('Must roll back')
      await secret.fill('r80-rejected-secret')
      await remark.fill('Must roll back note')
      await reason.fill('Must roll back reason')
      await protocol.click()
      await page.getByRole('option', { name: 'Chat Completions only', exact: true }).click()
      await pool.click()
      await page.getByRole('option', { name: 'No concurrency group', exact: true }).click()
      await limit.fill('-1')
      await expect(limit).toHaveAttribute('aria-invalid', 'true')
      await expect(save).toBeDisabled()
      await editor.getByRole('tab', { name: 'JSON', exact: true }).click()
      await models.fill('["r80-model-a",')
      await expect(models).toHaveAttribute('aria-invalid', 'true')
      await expect(save).toBeDisabled()
      expect(writes).toHaveLength(2)
      expect(await readStatus()).toEqual(current)
      await limit.fill('5')
      await models.fill('["r80-rejected-model"]')
      await expect(save).toBeEnabled()
      // Forward an invalid field to the real server to prove atomic rollback,
      // including the secret and channel model catalog, across validation errors.
      await page.route('**/api/channel/multi_key/manage', async (route) => {
        const request = route.request()
        if (request.method() !== 'POST' || request.postDataJSON().action !== 'set_key_configuration') {
          await route.continue()
          return
        }
        const response = await route.fetch({
          postData: { ...request.postDataJSON(), max_concurrent_requests: 1000001 },
          maxRedirects: 0, maxRetries: 0,
        })
        await route.fulfill({ response })
      })
      const invalidSave = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/channel/multi_key/manage' && response.request().method() === 'POST' && response.request().postDataJSON().action === 'set_key_configuration')
      await save.click()
      const rejected = await invalidSave
      expect(rejected.status()).toBe(400)
      expect(await rejected.json()).toMatchObject({ success: false, error_field: 'max_concurrent_requests' })
      expect(writes).toHaveLength(3)
      await expect(editor).toBeVisible()
      await expect(name).toHaveValue('Must roll back')
      await expect(secret).toHaveValue('r80-rejected-secret')
      await expect(remark).toHaveValue('Must roll back note')
      await expect(reason).toHaveValue('Must roll back reason')
      await expect(protocol).toContainText('Chat Completions only')
      await expect(pool).toContainText('No concurrency group')
      await expect(models).toHaveValue('["r80-rejected-model"]')
      await expect(limit).toHaveAttribute('aria-invalid', 'true')
      await expect(editor.getByRole('alert')).toContainText('Concurrency limit')
      expect(await readStatus()).toEqual(current)
      const channel = await apiRequest<{ models: string }>(page, `/api/channel/${channelId}`)
      expect(channel.data?.models).toBe('r80-model-a,r80-model-b')
      await apiRequest(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channelId, action: 'fetch_key_models', key_entry_id: target.id, expected_rev: current.keys[0].rev },
      })
      expect(credentials).toEqual([`Bearer ${originalSecret}`, `Bearer ${replacementSecret}`, `Bearer ${replacementSecret}`])
      await page.screenshot({ path: testInfo.outputPath(`r80-invalid-rollback-${width}.png`), fullPage: true })
      await page.unroute('**/api/channel/multi_key/manage')
      await cancel.click()
      await expect(editor).toHaveCount(0)
      await openEditor()
      await expect(name).toHaveValue('Combined account')
      await expect(remark).toHaveValue('Combined note')
      await expect(reason).toHaveValue('Combined disabled reason')
      await expect(protocol).toContainText('Responses only')
      await expect(pool).toContainText('R80 shared pool')
      await expect(editor.locator('[data-slot="combobox-chip"]')).toHaveText(['r80-model-b'])
      await name.fill('Cancelled account')
      await secret.fill('r80-cancelled-secret')
      await remark.fill('Cancelled note')
      await reason.fill('Cancelled reason')
      await protocol.click()
      await page.getByRole('option', { name: 'Inherit existing routing', exact: true }).click()
      await pool.click()
      await page.getByRole('option', { name: 'No concurrency group', exact: true }).click()
      await limit.fill('0')
      await editor.getByRole('button', { name: 'Clear all', exact: true }).click()
      await cancel.click()
      await expect(editor).toHaveCount(0)
      expect(writes).toHaveLength(3)
      expect(await readStatus()).toEqual(current)
      await page.reload()
      await openManager()
      await openEditor()
      await expect(name).toHaveValue('Combined account')
      await expect(remark).toHaveValue('Combined note')
      await expect(reason).toHaveValue('Combined disabled reason')
      await expect(protocol).toContainText('Responses only')
      await expect(pool).toContainText('R80 shared pool')
      await expect(editor.locator('[data-slot="combobox-chip"]')).toHaveText(['r80-model-b'])
      await cancel.click()
    } finally {
      try {
        await page.unroute('**/api/channel/multi_key/manage')
        if (channelId) await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
      } finally {
        await new Promise<void>((resolve, reject) => provider.close((error) => error ? reject(error) : resolve()))
      }
    }
  })
}

test('manager adds per-Key metadata, keeps a full second page and remembers filters across channels', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  await loginAsRoot(page)
  const oldPreference = await page.evaluate(() => localStorage.getItem('newapi:key-manager:v1:status'))
  await page.evaluate(() => {
    localStorage.setItem('newapi:key-manager:v1:status', 'all')
    localStorage.setItem('channels:view-mode', 'table')
    localStorage.setItem('i18nextLng', 'en')
  })
  const channelIds: number[] = []
  const prefix = `e2e-key-manager-${Date.now()}`
  const readKeys = (channelId: number) => apiRequest<KeyPage>(page, '/api/channel/multi_key/manage', { method: 'POST', data: { channel_id: channelId, action: 'get_key_status', page_size: 100 } })
  const openManager = async (name: string) => {
    await page.getByPlaceholder('Filter by name, ID, or key...').fill(name)
    const row = page.getByRole('row').filter({ hasText: name })
    await expect(row).toHaveCount(1)
    await row.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
    return page.getByRole('dialog', { name: /Multi-Key Management/ })
  }
  try {
    for (const [suffix, count] of [['first', 21], ['second', 2]] as const) {
      const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', { method: 'POST', data: { mode: 'multi_to_single', multi_key_mode: 'random', channel: { name: `${prefix}-${suffix}`, type: 1, key: Array.from({ length: count }, (_, index) => `${prefix}-${suffix}-${index}`).join(String.fromCharCode(10)), models: 'gpt-6-astra', group: 'default', status: 1 } } })
      const id = created.data?.ids[0]
      if (!id) throw new Error('The test requires a created channel')
      channelIds.push(id)
    }
    const firstId = channelIds[0]
    const initial = (await readKeys(firstId)).data
    const disabled = initial?.keys[20]
    if (!initial || !disabled) throw new Error('The first channel needs 21 Keys')
    await apiRequest(page, '/api/channel/multi_key/manage', { method: 'POST', data: { channel_id: firstId, action: 'disable_key', key_entry_id: disabled.id, expected_rev: disabled.rev } })
    const disabledAfter = (await readKeys(firstId)).data?.keys[20]
    expect(disabledAfter).toMatchObject({ status: 2 })
    await apiRequest(page, '/api/channel/multi_key/manage', { method: 'POST', data: { channel_id: firstId, action: 'set_key_remark', key_entry_id: disabled.id, expected_rev: disabled.rev + 1, remark: 'Disabled key note', reason: 'Waiting for review' } })
    const afterReason = (await readKeys(firstId)).data
    expect(afterReason?.keys[20]).toMatchObject({ remark: 'Disabled key note', reason: 'Waiting for review', status: 2 })
    await page.goto('/channels')
    const manager = await openManager(`${prefix}-first`)
    await manager.getByRole('combobox', { name: 'Status', exact: true }).click()
    await page.getByRole('option', { name: 'Enabled', exact: true }).click()
    await expect(manager.getByText('Page 1 of 2')).toBeVisible()
    await expect(manager.getByRole('columnheader')).toHaveText([
      'Key ID', 'Name', 'Key', 'Allowed Models', 'Concurrency group', 'Remark',
      'Quota', 'Bound User', 'Disabled Reason', 'Disabled Time', 'Status', 'Actions',
    ])
    const target = initial.keys[0]
    const targetRow = manager.getByRole('row').filter({ has: page.getByRole('cell', { name: target.id, exact: true }) })
    await expect(targetRow.getByRole('cell').nth(0)).toHaveText(target.id)
    await expect(targetRow.getByRole('cell').nth(1)).toHaveText('-')
    await expect(targetRow.getByRole('cell').nth(2)).toContainText(target.key_preview)
    await expect(targetRow.getByRole('cell').nth(10)).toHaveText('Enabled')
    await expect(targetRow.getByRole('cell').nth(11)).toHaveCSS('position', 'sticky')
    const disableRequest = page.waitForRequest((req) => new URL(req.url()).pathname === '/api/channel/multi_key/manage' && req.method() === 'POST' && req.postDataJSON().action === 'disable_key')
    await targetRow.getByRole('button', { name: 'Disable', exact: true }).click()
    expect((await disableRequest).postDataJSON()).toMatchObject({ channel_id: firstId, action: 'disable_key', key_entry_id: target.id, expected_rev: target.rev })
    await expect(page.getByRole('alertdialog', { name: 'Confirm Action', exact: true })).toHaveCount(0)
    await expect(targetRow).toHaveCount(0)
    expect((await readKeys(firstId)).data?.keys[0]).toMatchObject({ id: target.id, status: 2, rev: target.rev + 1 })
    await manager.getByRole('combobox', { name: 'Status', exact: true }).click()
    await page.getByRole('option', { name: 'All Status', exact: true }).click()
    await expect(targetRow.getByRole('cell').nth(10)).toHaveText('Manual Disabled')
    await targetRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
    let remark = page.getByRole('dialog', { name: 'Edit Key', exact: true })
    await expect(remark.getByRole('textbox', { name: 'Disabled Reason', exact: true })).toHaveValue('')
    await remark.getByRole('textbox', { name: 'Remark', exact: true }).fill('Edited in manager')
    await remark.getByRole('textbox', { name: 'Disabled Reason', exact: true }).fill('Manual review required')
    await page.screenshot({ path: testInfo.outputPath('key-manager-disabled-reason.png'), fullPage: true })
    const reasonRequest = page.waitForRequest((req) => new URL(req.url()).pathname === '/api/channel/multi_key/manage' && req.method() === 'POST' && req.postDataJSON().action === 'set_key_configuration')
    await remark.getByRole('button', { name: 'Save', exact: true }).click()
    expect((await reasonRequest).postDataJSON()).toMatchObject({ channel_id: firstId, key_entry_id: target.id, expected_rev: target.rev + 1, remark: 'Edited in manager', reason: 'Manual review required' })
    await expect(remark).toHaveCount(0)
    await expect(targetRow.getByText('Manual review required', { exact: true })).toBeVisible()
    const annotated = (await readKeys(firstId)).data?.keys[0]
    expect(annotated).toMatchObject({ id: target.id, status: 2, remark: 'Edited in manager', reason: 'Manual review required', rev: target.rev + 2 })
    await targetRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
    remark = page.getByRole('dialog', { name: 'Edit Key', exact: true })
    await expect(remark.getByRole('textbox', { name: 'Disabled Reason', exact: true })).toHaveValue('Manual review required')
    await remark.getByRole('textbox', { name: 'Disabled Reason', exact: true }).fill('Discarded reason')
    await remark.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(remark).toHaveCount(0)
    expect((await readKeys(firstId)).data?.keys[0]).toEqual(annotated)
    await targetRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
    remark = page.getByRole('dialog', { name: 'Edit Key', exact: true })
    await remark.getByRole('textbox', { name: 'Disabled Reason', exact: true }).fill('')
    await remark.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(remark).toHaveCount(0)
    await expect(targetRow.getByText('Manual review required', { exact: true })).toHaveCount(0)
    const cleared = (await readKeys(firstId)).data?.keys[0]
    expect(cleared).toMatchObject({ status: 2, remark: 'Edited in manager', rev: target.rev + 3 })
    expect(cleared?.reason ?? '').toBe('')
    const enableRequest = page.waitForRequest((req) => new URL(req.url()).pathname === '/api/channel/multi_key/manage' && req.method() === 'POST' && req.postDataJSON().action === 'enable_key')
    await targetRow.getByRole('button', { name: 'Enable', exact: true }).click()
    expect((await enableRequest).postDataJSON()).toMatchObject({ channel_id: firstId, key_entry_id: target.id, expected_rev: target.rev + 3 })
    await expect(page.getByRole('alertdialog', { name: 'Confirm Action', exact: true })).toHaveCount(0)
    await expect(targetRow.getByRole('button', { name: 'Disable', exact: true })).toBeEnabled()
    await targetRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
    remark = page.getByRole('dialog', { name: 'Edit Key', exact: true })
    await expect(remark.getByRole('textbox', { name: 'Disabled Reason', exact: true })).toBeDisabled()
    await expect(remark.getByText('Disable this key before editing its disabled reason.', { exact: true })).toBeVisible()
    await remark.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(remark).toHaveCount(0)
    await targetRow.getByRole('button', { name: 'Delete', exact: true }).click()
    const deletion = page.getByRole('alertdialog', { name: 'Confirm Action', exact: true })
    await expect(deletion).toBeVisible()
    await deletion.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(deletion).toHaveCount(0)
    const beforeAppend = (await readKeys(firstId)).data
    expect(beforeAppend?.keys.slice(1)).toEqual(afterReason?.keys.slice(1))
    await manager.getByRole('combobox', { name: 'Status', exact: true }).click()
    await page.getByRole('option', { name: 'Enabled', exact: true }).click()
    await expect(manager.getByText('Page 1 of 2')).toBeVisible()
    await manager.getByRole('button', { name: 'Next page', exact: true }).click()
    await expect(manager.getByText('Page 2 of 2')).toBeVisible()
    await manager.getByRole('button', { name: 'Add key', exact: true }).click()
    const addition = page.getByRole('alertdialog', { name: 'Add key', exact: true })
    await addition.getByLabel('Upstream Key', { exact: true }).fill(`${prefix}-added`)
    await addition.getByLabel(/Name/).fill('Added account')
    await addition.getByLabel(/Remark/).fill('Added note')
    await addition.getByRole('button', { name: 'Add key', exact: true }).click()
    await expect(addition).toHaveCount(0)
    await expect(manager.getByText('Page 2 of 3')).toBeVisible()
    await expect(manager.getByRole('combobox', { name: 'Status', exact: true })).toContainText('Enabled')
    const afterSingle = (await readKeys(firstId)).data
    expect(afterSingle?.keys.slice(0, 21)).toEqual(beforeAppend?.keys)
    expect(afterSingle?.keys[21]).toMatchObject({ name: 'Added account', remark: 'Added note' })
    expect(afterSingle?.keys.slice(0, 21).map((key) => key.id)).toEqual(initial.keys.map((key) => key.id))

    await manager.getByRole('button', { name: 'Batch Add', exact: true }).click()
    const batch = page.getByRole('alertdialog', { name: 'Batch Add', exact: true })
    await batch.getByLabel('Upstream Key', { exact: true }).fill(`${prefix}-batch-shared`)
    await batch.getByLabel(/Name/).fill('Batch first')
    await batch.getByRole('button', { name: 'Add Row', exact: true }).click()
    await batch.getByLabel('Upstream Key', { exact: true }).nth(1).fill(`${prefix}-batch-shared`)
    await batch.getByLabel(/Remark/).nth(1).fill('Batch second note')
    await batch.getByRole('button', { name: 'Add', exact: true }).click()
    await expect(batch).toHaveCount(0)
    await expect(manager.getByText('Page 2 of 3')).toBeVisible()
    const afterBatch = (await readKeys(firstId)).data
    expect(afterBatch?.keys.slice(21).map(({ name, remark }) => ({ name, remark }))).toEqual([{ name: 'Added account', remark: 'Added note' }, { name: 'Batch first', remark: '' }, { name: '', remark: 'Batch second note' }])
    expect(new Set(afterBatch?.keys.map((key) => key.id)).size).toBe(24)
    await manager.getByRole('combobox', { name: 'Keys per page', exact: true }).click()
    await page.getByRole('option', { name: '20', exact: true }).click()
    await expect(manager.getByText('Page 1 of 2')).toBeVisible()
    await page.screenshot({ path: testInfo.outputPath('key-manager-metadata-pagination.png'), fullPage: true })
    await page.setViewportSize({ width: 390, height: 844 })
    await expect(manager.getByRole('combobox', { name: 'Keys per page', exact: true })).toBeVisible()
    await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
    await page.screenshot({ path: testInfo.outputPath('key-manager-mobile.png'), fullPage: true })
    await manager.getByRole('combobox', { name: 'Status', exact: true }).click()
    await page.getByRole('option', { name: 'Manual Disabled', exact: true }).click()
    const disabledRow = manager.getByRole('row').filter({ has: page.getByRole('cell', { name: disabled.id, exact: true }) })
    await disabledRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
    remark = page.getByRole('dialog', { name: 'Edit Key', exact: true })
    await expect(remark.getByRole('textbox', { name: 'Disabled Reason', exact: true })).toHaveValue('Waiting for review')
    await expect(remark.getByRole('textbox', { name: 'Disabled Reason', exact: true })).toBeEditable()
    await page.screenshot({ path: testInfo.outputPath('key-manager-disabled-reason-mobile.png'), fullPage: true })
    await remark.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(remark).toHaveCount(0)
    await manager.getByRole('combobox', { name: 'Status', exact: true }).click()
    await page.getByRole('option', { name: 'Enabled', exact: true }).click()
    await expect(manager.getByText('Page 1 of 2')).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(manager).toHaveCount(0)
    const request = page.waitForRequest((req) => new URL(req.url()).pathname === '/api/channel/multi_key/manage' && req.method() === 'POST' && req.postDataJSON().action === 'get_key_status')
    await openManager(`${prefix}-second`)
    expect((await request).postDataJSON()).toMatchObject({ channel_id: channelIds[1], status: 1, page: 1 })
    await expect(manager.getByRole('combobox', { name: 'Status', exact: true })).toContainText('Enabled')
    await page.reload()
    const afterReloadRequest = page.waitForRequest((req) => new URL(req.url()).pathname === '/api/channel/multi_key/manage' && req.method() === 'POST' && req.postDataJSON().action === 'get_key_status')
    await openManager(`${prefix}-first`)
    expect((await afterReloadRequest).postDataJSON()).toMatchObject({ channel_id: firstId, status: 1, page: 1 })
    await page.evaluate(() => localStorage.setItem('newapi:key-manager:v1:status', '99'))
    await page.reload()
    const invalidPreferenceRequest = page.waitForRequest((req) => new URL(req.url()).pathname === '/api/channel/multi_key/manage' && req.method() === 'POST' && req.postDataJSON().action === 'get_key_status')
    await openManager(`${prefix}-first`)
    expect((await invalidPreferenceRequest).postDataJSON()).not.toHaveProperty('status')
    await expect(manager.getByRole('combobox', { name: 'Status', exact: true })).toContainText('All Status')
  } finally {
    for (const id of channelIds) await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
    await page.evaluate((value) => {
      if (value === null) localStorage.removeItem('newapi:key-manager:v1:status')
      else localStorage.setItem('newapi:key-manager:v1:status', value)
    }, oldPreference)
  }
})

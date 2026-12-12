import { expect, test } from '@playwright/test'
import { createServer } from 'node:http'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type KeyStatus = {
  id: string
  rev: number
  index: number
  name: string
  remark: string
}

type R25ConsumeLog = {
  id: number
  request_id: string
  channel: number
  channel_name: string
  type: number
  prompt_tokens: number
  completion_tokens: number
  token_name: string
  username: string
  group: string
  other: string
}

test('R25 selected Key snapshots keep Name, Remark and numeric fallbacks inside desktop and 320/375px log cards', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  const credential = 'r25-duplicate-upstream-fixture-credential'
  const received: Array<{ path: string; authorization: string | undefined }> = []
  const provider = createServer((request, response) => {
    received.push({ path: request.url ?? '', authorization: request.headers.authorization })
    request.resume()
    request.on('end', () => {
      if (request.url !== '/v1/chat/completions' || request.method !== 'POST') {
        response.writeHead(404).end()
        return
      }
      response.writeHead(200, { 'Content-Type': 'application/json' })
      response.end(JSON.stringify({
        id: 'r25-fixture-completion',
        object: 'chat.completion',
        created: 1_780_000_000,
        model: 'gpt-4o-mini',
        choices: [{ index: 0, message: { role: 'assistant', content: 'fixture reply' }, finish_reason: 'stop' }],
        usage: { prompt_tokens: 12, completion_tokens: 5, total_tokens: 17, prompt_tokens_details: { cached_tokens: 4 } },
      }))
    })
  })
  await new Promise<void>((resolve, reject) => {
    provider.once('error', reject)
    provider.listen(0, '127.0.0.1', resolve)
  })
  let channelId: number | undefined
  try {
    const address = provider.address()
    if (!address || typeof address === 'string') throw new Error('The fixture upstream needs a loopback port')
    await loginAsRoot(page)
    await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
    const channelName = `r25-log-key-${Date.now()}`
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'multi_to_single',
        multi_key_mode: 'random',
        channel: {
          name: channelName,
          type: 1,
          status: 1,
          key: `${credential}\n${credential}`,
          models: 'gpt-4o-mini',
          group: 'default',
          base_url: `http://127.0.0.1:${address.port}`,
          setting: JSON.stringify({ supported_endpoints: ['chat'] }),
        },
      },
    })
    channelId = created.data?.ids[0]
    if (!channelId) throw new Error('The log fixture channel was not created')
    const initial = await apiRequest<{ revision: number; keys: KeyStatus[] }>(page, '/api/channel/multi_key/manage', {
      method: 'POST', data: { channel_id: channelId, action: 'get_key_status' },
    })
    const selected = initial.data?.keys.find((key) => key.index === 1)
    const sibling = initial.data?.keys.find((key) => key.index === 0)
    if (!selected || !sibling) throw new Error('Two distinct stable allocations are required')
    expect(selected.id).not.toBe(sibling.id)
    const fixtures = [
      { caseName: 'chinese', name: '界'.repeat(255), remark: 'Name wins over this independent note', label: '界'.repeat(255) },
      { caseName: 'latin-name', name: 'N'.repeat(255), remark: 'The Latin Name wins over this note', label: 'N'.repeat(255) },
      { caseName: 'latin-words', name: '', remark: 'long account '.repeat(20).slice(0, 255), label: 'long account '.repeat(20).slice(0, 255) },
      { caseName: 'latin-remark', name: '', remark: 'X'.repeat(255), label: 'X'.repeat(255) },
      { caseName: 'index', name: '', remark: '', label: '1' },
      { caseName: 'whitespace', name: ' \t ', remark: 'Whitespace remains a name', label: ' \t ' },
    ]
    const snapshots: Array<{ log: R25ConsumeLog; caseName: string; label: string; name: string; remark: string }> = []
    const seen = new Set<number>()
    let revision = selected.rev
    for (const fixture of fixtures) {
      const named = await apiRequest<{ rev: number }>(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channelId, action: 'set_key_name', key_entry_id: selected.id, expected_rev: revision, name: fixture.name },
      })
      if (!named.data) throw new Error('The name mutation must return its committed revision')
      const remarked = await apiRequest<{ rev: number }>(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channelId, action: 'set_key_remark', key_entry_id: selected.id, expected_rev: named.data.rev, remark: fixture.remark },
      })
      if (!remarked.data) throw new Error('The remark mutation must return its committed revision')
      revision = remarked.data.rev
      // This is the real admitted channel diagnostic and consume-log writer,
      // not a mocked list API or a fabricated usage row.
      await apiRequest(page, `/api/channel/test/${channelId}`, {
        params: { model: 'gpt-4o-mini', endpoint_type: 'openai', stream: false, key_entry_id: selected.id, expected_rev: revision },
      })
      const listed = await apiRequest<{ items: R25ConsumeLog[] }>(page, '/api/log/', {
        params: { channel: channelId, type: 2, page_size: 100 },
      })
      const logged = listed.data?.items.find((record) => !seen.has(record.id))
      if (!logged) throw new Error('The admitted upstream response must produce a real consume log')
      expect(logged).toMatchObject({ channel: channelId, type: 2, prompt_tokens: 12, completion_tokens: 5, token_name: 'Model test' })
      const other = JSON.parse(logged.other) as { admin_info?: Record<string, unknown>; cache_tokens?: number }
      expect(other.admin_info).toMatchObject({
        key_entry_id: selected.id,
        key_name: fixture.name,
        key_remark: fixture.remark,
        is_multi_key: true,
        multi_key_index: 1,
      })
      expect(other.cache_tokens).toBe(4)
      expect(logged.other).not.toContain(credential)
      seen.add(logged.id)
      snapshots.push({ log: logged, ...fixture })
    }
    const status = await apiRequest<{ revision: number; keys: KeyStatus[] }>(page, '/api/channel/multi_key/manage', {
      method: 'POST', data: { channel_id: channelId, action: 'get_key_status' },
    })
    if (!status.data) throw new Error('The reorder needs the current list revision')
    await apiRequest(page, '/api/channel/multi_key/manage', {
      method: 'POST', data: { channel_id: channelId, action: 'reorder_keys', expected_revision: status.data.revision, key_entry_ids: [selected.id, sibling.id] },
    })
    // Remove the selected allocation after the old logs were stored. A current
    // neighbour at the old position must never rename those historic records.
    await apiRequest(page, '/api/channel/multi_key/manage', {
      method: 'POST', data: { channel_id: channelId, action: 'delete_key', key_entry_id: selected.id, expected_rev: revision },
    })
    const renamedSibling = await apiRequest<{ rev: number }>(page, '/api/channel/multi_key/manage', {
      method: 'POST', data: { channel_id: channelId, action: 'set_key_name', key_entry_id: sibling.id, expected_rev: sibling.rev, name: 'Current neighbour, never historical label' },
    })
    expect(renamedSibling.data?.rev).toBeGreaterThan(sibling.rev)
    const retained = await apiRequest<{ items: R25ConsumeLog[] }>(page, '/api/log/', {
      params: { channel: channelId, type: 2, page_size: 100, user_scope: 'self' },
    })
    for (const snapshot of snapshots) {
      const record = retained.data?.items.find((item) => item.id === snapshot.log.id)
      expect(record?.other).toBe(snapshot.log.other)
    }
    const self = await apiRequest<{ items: R25ConsumeLog[] }>(page, '/api/log/self', {
      params: { type: 2, page_size: 100, model_name: 'gpt-4o-mini', match_mode: 'exact' },
    })
    for (const snapshot of snapshots) {
      const record = self.data?.items.find((item) => item.request_id === snapshot.log.request_id)
      if (!record) throw new Error('The self projection must retain the real consume row')
      const publicOther = JSON.parse(record.other) as Record<string, unknown>
      expect(publicOther).not.toHaveProperty('admin_info')
      expect(publicOther).not.toHaveProperty('key_name')
      expect(publicOther).not.toHaveProperty('key_remark')
      expect(publicOther).not.toHaveProperty('key_entry_id')
      expect(record.channel_name).toBe('')
    }
    expect(received).toEqual(fixtures.map(() => ({ path: '/v1/chat/completions', authorization: `Bearer ${credential}` })))

    await page.addInitScript(() => {
      window.localStorage.setItem('usage-logs:mobile-view-mode', 'card')
      window.localStorage.setItem('usage-logs:common:root:column-visibility', '{}')
    })
    const query = new URLSearchParams({ channel: String(channelId), type: '2', match: 'exact' })
    const target = `/usage-logs/common?${query}`
    await page.setViewportSize({ width: 1440, height: 1000 })
    await page.goto(target)
    const first = snapshots[0]
    const geometrySnapshots = snapshots.filter((snapshot) =>
      ['chinese', 'latin-name', 'latin-remark'].includes(snapshot.caseName)
    )
    const rawMetadata = snapshots.flatMap((snapshot) => [snapshot.name, snapshot.remark]).filter((value) => value.trim() !== '')
    for (const snapshot of geometrySnapshots) {
      const desktop = page.getByRole('row', { name: `Log Details #${snapshot.log.id}`, exact: true })
      const desktopKey = desktop.getByLabel(`Key ${snapshot.label}`, { exact: true })
      await expect(desktopKey).toBeVisible()
      const channelCell = desktop.locator('[data-column-id="channel"]')
      await expect.poll(() => channelCell.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
      const tooltipTrigger = desktopKey.locator('xpath=ancestor-or-self::*[@data-slot="tooltip-trigger"][1]')
      await tooltipTrigger.focus()
      await expect(tooltipTrigger).toBeFocused()
      const tooltip = page.locator('[data-slot="tooltip-content"]').filter({
        has: page.getByText(`${channelName} #${channelId}`, { exact: true }),
      })
      await expect(tooltip).toHaveCount(1)
      await expect(tooltip).toBeVisible()
      expect(await tooltip.textContent()).toContain(snapshot.label)
      await expect.poll(() => tooltip.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
      const tooltipBounds = await tooltip.boundingBox()
      if (!tooltipBounds) throw new Error('The full-value tooltip needs visible viewport bounds')
      expect(tooltipBounds.x).toBeGreaterThanOrEqual(0)
      expect(tooltipBounds.x + tooltipBounds.width).toBeLessThanOrEqual(1441)
      const screenshotSuffix = snapshot === first ? '' : `-${snapshot.caseName}`
      await expect.poll(() => tooltip.evaluate((element) => getComputedStyle(element).opacity)).toBe('1')
      await page.screenshot({ path: testInfo.outputPath(`r25-key-label-desktop${screenshotSuffix}.png`), fullPage: true })
      await page.keyboard.press('Escape')
      await expect(tooltip).toHaveCount(0)
    }
    await page.getByRole('button', { name: 'Hide', exact: true }).click()
    await page.keyboard.press('Tab')
    const hiddenDesktop = page.getByRole('row', { name: `Log Details #${first.log.id}`, exact: true })
    const hiddenTrigger = hiddenDesktop.locator('[data-column-id="channel"] [data-slot="tooltip-trigger"]')
    await hiddenTrigger.focus()
    await expect(hiddenTrigger).toBeFocused()
    const hiddenTooltip = page.locator('[data-slot="tooltip-content"]').filter({
      has: page.getByText(`#${channelId}`, { exact: true }),
    })
    await expect(hiddenTooltip).toHaveCount(1)
    await expect(hiddenTooltip).toBeVisible()
    const hiddenDesktopHTML = await page.locator('body').evaluate((element) => element.outerHTML)
    const hiddenDesktopAttributes = await page.locator('[title], [aria-label]').evaluateAll((elements) => elements.flatMap((element) => [element.getAttribute('title'), element.getAttribute('aria-label')]))
    for (const value of rawMetadata) {
      expect(hiddenDesktopHTML).not.toContain(value)
      expect(hiddenDesktopAttributes.join('\n')).not.toContain(value)
      await expect(page.getByTitle(`Click to copy: ${value}`, { exact: true })).toHaveCount(0)
    }
    for (const snapshot of snapshots) {
      expect(hiddenDesktopAttributes).not.toContain(`Key ${snapshot.label}`)
    }
    await expect(hiddenTooltip.getByRole('button', { name: 'Copy to clipboard', exact: true })).toHaveCount(0)
    await expect(page.getByRole('button', { name: /^Channel:/ })).toHaveCount(0)
    await page.keyboard.press('Escape')
    await expect(hiddenTooltip).toHaveCount(0)
    await page.getByRole('button', { name: 'Show', exact: true }).click()
    await expect(hiddenDesktop.getByLabel(`Key ${first.label}`, { exact: true })).toBeVisible()

    for (const width of [320, 375]) {
      await page.setViewportSize({ width, height: 844 })
      await page.goto(target)
      await expect(page.getByRole('button', { name: 'Card view', exact: true })).toHaveAttribute('aria-pressed', 'true')
      for (const snapshot of snapshots) {
        const row = page.getByRole('group', { name: `Log Details #${snapshot.log.id}`, exact: true })
        await expect(row).toBeVisible()
        const key = row.locator('[aria-label]').filter({ hasText: snapshot.label })
        // Attribute equality preserves tabs and deliberate spaces; accessible
        // name matching intentionally normalizes those whitespace characters.
        expect(await row.locator('[aria-label]').evaluateAll((elements) => elements.map((element) => element.getAttribute('aria-label')))).toContain(`Key ${snapshot.label}`)
        if (snapshot.label.trim() !== '') await expect(row.getByLabel(`Key ${snapshot.label}`, { exact: true })).toBeVisible()
        await expect.poll(() => row.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
        await expect(row.getByText('Input', { exact: false }).first()).toBeVisible()
        await expect(row.getByText('Output', { exact: false }).first()).toBeVisible()
        await expect(row.getByRole('button', { name: /^Time:/ })).toBeVisible()
        await expect(row.getByRole('button', { name: 'Model: gpt-4o-mini', exact: true })).toBeVisible()
        await expect(row.getByText('Model test', { exact: true })).toBeVisible()
        await expect(row.getByText('default', { exact: true })).toBeVisible()
        const channel = row.getByRole('button', { name: /^Channel:/ })
        await channel.click()
        const dialog = page.getByRole('dialog', { name: 'Channel', exact: true })
        await expect(dialog).toBeVisible()
        expect(await dialog.textContent()).toContain(snapshot.label)
        expect(await dialog.textContent()).toContain(`${channelName} #${channelId}`)
        await expect.poll(() => dialog.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
        const bounds = await dialog.boundingBox()
        if (!bounds) throw new Error('The full-value dialog needs visible viewport bounds')
        expect(bounds.x).toBeGreaterThanOrEqual(0)
        expect(bounds.x + bounds.width).toBeLessThanOrEqual(width + 1)
        await dialog.getByRole('button', { name: 'Copy to clipboard', exact: true }).click()
        await expect.poll(async () => {
          const copied = await page.evaluate(() => navigator.clipboard.readText())
          return copied.includes(snapshot.label) && copied.includes(`${channelName} #${channelId}`)
        }).toBe(true)
        if (geometrySnapshots.includes(snapshot)) {
          const screenshotSuffix = snapshot === first ? '' : `-${snapshot.caseName}`
          await page.screenshot({ path: testInfo.outputPath(`r25-key-label-${width}-full${screenshotSuffix}.png`), fullPage: true })
        }
        await page.keyboard.press('Escape')
        await expect(dialog).toHaveCount(0)
        await expect(channel).toBeFocused()
        expect(await key.count()).toBeGreaterThan(0)
      }
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1)
      await page.screenshot({ path: testInfo.outputPath(`r25-key-label-${width}-card.png`), fullPage: true })
      await page.getByRole('button', { name: 'Hide', exact: true }).click()
      const hiddenCardHTML = await page.locator('body').evaluate((element) => element.outerHTML)
      const hiddenCardAttributes = await page.locator('[title], [aria-label]').evaluateAll((elements) => elements.flatMap((element) => [element.getAttribute('title'), element.getAttribute('aria-label')]))
      for (const value of rawMetadata) {
        expect(hiddenCardHTML).not.toContain(value)
        expect(hiddenCardAttributes.join('\n')).not.toContain(value)
        await expect(page.getByTitle(`Click to copy: ${value}`, { exact: true })).toHaveCount(0)
      }
      for (const snapshot of snapshots) {
        expect(hiddenCardAttributes).not.toContain(`Key ${snapshot.label}`)
      }
      await expect(page.getByRole('button', { name: /^Channel:/ })).toHaveCount(0)
      await expect(page.getByRole('dialog', { name: 'Channel', exact: true })).toHaveCount(0)
      await page.getByRole('button', { name: 'Show', exact: true }).click()
      await expect(page.getByRole('group', { name: `Log Details #${first.log.id}`, exact: true }).getByLabel(`Key ${first.label}`, { exact: true })).toBeVisible()
      await page.getByRole('button', { name: 'Compact view', exact: true }).click()
      for (const snapshot of geometrySnapshots) {
        const compact = page.getByRole('group', { name: `Log Details #${snapshot.log.id}`, exact: true })
        await expect(compact.getByLabel(`Key ${snapshot.label}`, { exact: true })).toBeVisible()
        await expect.poll(() => compact.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
        const expand = compact.getByRole('button').and(compact.locator('[aria-expanded]'))
        await expect(expand).toHaveAttribute('aria-expanded', 'false')
        await expand.click()
        await expect(expand).toHaveAttribute('aria-expanded', 'true')
        const facts = compact.locator('[data-slot="mobile-log-expanded"]')
        expect(await facts.textContent()).toContain(snapshot.label)
        await expect.poll(() => facts.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
        await compact.getByText('Full details', { exact: true }).click()
        const compactChannel = compact.getByRole('button', { name: /^Channel:/ })
        await compactChannel.click()
        const compactDialog = page.getByRole('dialog', { name: 'Channel', exact: true })
        await expect(compactDialog).toBeVisible()
        expect(await compactDialog.textContent()).toContain(snapshot.label)
        expect(await compactDialog.textContent()).toContain(`${channelName} #${channelId}`)
        await expect.poll(() => compactDialog.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
        const compactBounds = await compactDialog.boundingBox()
        if (!compactBounds) throw new Error('The compact full-value dialog needs visible viewport bounds')
        expect(compactBounds.x).toBeGreaterThanOrEqual(0)
        expect(compactBounds.x + compactBounds.width).toBeLessThanOrEqual(width + 1)
        await compactDialog.getByRole('button', { name: 'Copy to clipboard', exact: true }).click()
        await expect.poll(async () => {
          const copied = await page.evaluate(() => navigator.clipboard.readText())
          return copied.includes(snapshot.label) && copied.includes(`${channelName} #${channelId}`)
        }).toBe(true)
        await page.keyboard.press('Escape')
        await expect(compactDialog).toHaveCount(0)
        await expect(compactChannel).toBeFocused()
        await page.getByRole('button', { name: 'Hide', exact: true }).click()
        expect(await compact.evaluate((element) => element.outerHTML)).not.toContain(snapshot.label)
        await expect(compact.getByRole('button', { name: /^Channel:/ })).toHaveCount(0)
        const hiddenCompactHTML = await page.locator('body').evaluate((element) => element.outerHTML)
        const hiddenCompactAttributes = await page.locator('[title], [aria-label]').evaluateAll((elements) => elements.flatMap((element) => [element.getAttribute('title'), element.getAttribute('aria-label')]))
        for (const value of rawMetadata) {
          expect(hiddenCompactHTML).not.toContain(value)
          expect(hiddenCompactAttributes.join('\n')).not.toContain(value)
          await expect(page.getByTitle(`Click to copy: ${value}`, { exact: true })).toHaveCount(0)
        }
        for (const recorded of snapshots) {
          expect(hiddenCompactAttributes).not.toContain(`Key ${recorded.label}`)
        }
        await expect(page.getByRole('button', { name: /^Channel:/ })).toHaveCount(0)
        await expect(page.getByRole('dialog', { name: 'Channel', exact: true })).toHaveCount(0)
        await page.getByRole('button', { name: 'Show', exact: true }).click()
        await expect(compact.getByRole('button', { name: /^Channel:/ })).toBeVisible()
        await expect.poll(() => compact.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
        await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1)
        const screenshotSuffix = snapshot === first ? '' : `-${snapshot.caseName}`
        await page.screenshot({ path: testInfo.outputPath(`r25-key-label-${width}-compact${screenshotSuffix}.png`), fullPage: true })
        await expand.click()
        await expect(expand).toHaveAttribute('aria-expanded', 'false')
      }
    }
  } finally {
    const cleanupErrors: unknown[] = []
    try {
      if (channelId !== undefined) {
        await apiRequest(page, '/api/channel/' + channelId, { method: 'DELETE' })
      }
    } catch (error) {
      cleanupErrors.push(error)
    }
    try {
      await new Promise<void>((resolve, reject) => provider.close((error) => error ? reject(error) : resolve()))
    } catch (error) {
      cleanupErrors.push(error)
    }
    if (cleanupErrors.length > 0) {
      throw new AggregateError(cleanupErrors, 'Failed to clean up the R25 channel and upstream fixture')
    }
  }
})

test('Key names save, cancel and clear independently from remarks and sibling Keys', async ({
  page,
}) => {
  await loginAsRoot(page)
  const channelName = `e2e-key-name-${Date.now()}`
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'multi_to_single',
      multi_key_mode: 'random',
      channel: {
        name: channelName,
        type: 1,
        key: 'e2e-name-first-key\ne2e-name-second-key',
        models: 'gpt-6-astra',
        group: 'default',
        status: 1,
      },
    },
  })
  const channelId = created.data?.ids[0]
  expect(channelId).toBeGreaterThan(0)
  const initial = await apiRequest<{ keys: KeyStatus[] }>(
    page,
    '/api/channel/multi_key/manage',
    { method: 'POST', data: { channel_id: channelId, action: 'get_key_status' } }
  )
  const selected = initial.data?.keys.find((key) => key.index === 1)
  const sibling = initial.data?.keys.find((key) => key.index === 0)
  if (!selected || !sibling) throw new Error('The channel needs two stable Keys')
  expect(selected.name).toBe('')
  await apiRequest(page, '/api/channel/multi_key/manage', {
    method: 'POST',
    data: {
      channel_id: channelId,
      action: 'set_key_remark',
      key_entry_id: selected.id,
      expected_rev: selected.rev,
      remark: 'Keep this independent note',
    },
  })
  await expect(
    apiRequest(page, '/api/channel/multi_key/manage', {
      method: 'POST',
      data: {
        channel_id: channelId,
        action: 'set_key_name',
        key_entry_id: selected.id,
        expected_rev: selected.rev + 1,
        name: null,
      },
    })
  ).rejects.toThrow('did not return a successful API envelope')
  await apiRequest(page, '/api/channel/multi_key/manage', {
    method: 'POST',
    data: {
      channel_id: channelId,
      action: 'set_key_name',
      key_entry_id: sibling.id,
      expected_rev: sibling.rev,
      name: 'Sibling account',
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
  await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
  const manager = page.getByRole('dialog', { name: /Multi-Key Management/ })
  const keyRow = manager.getByRole('row').filter({
    has: page.getByRole('cell', { name: selected.id, exact: true }),
  })
  await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Name', exact: true }).click()
  const editor = page.getByRole('dialog', { name: 'Name', exact: true })
  const input = editor.getByRole('textbox', { name: 'Name', exact: true })
  await expect(input).toHaveValue('')
  await input.fill('Discarded name')
  await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(editor).toHaveCount(0)
  await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Name', exact: true }).click()
  await expect(input).toHaveValue('')
  await input.fill('Primary account')
  const saveResponse = page.waitForResponse((response) => {
    if (
      new URL(response.url()).pathname !== '/api/channel/multi_key/manage' ||
      response.request().method() !== 'POST'
    ) {
      return false
    }
    return response.request().postDataJSON().action === 'set_key_name'
  })
  await editor.getByRole('button', { name: 'Save', exact: true }).click()
  const saved = await saveResponse
  expect(saved.ok()).toBe(true)
  expect(saved.request().postDataJSON()).toEqual({
    channel_id: channelId,
    action: 'set_key_name',
    key_entry_id: selected.id,
    expected_rev: selected.rev + 1,
    name: 'Primary account',
  })
  expect((await saved.json() as { success: boolean }).success).toBe(true)
  await expect(editor).toHaveCount(0)
  await expect(keyRow.getByRole('cell', { name: 'Primary account', exact: true })).toBeVisible()
  await expect(keyRow.getByRole('cell', { name: 'Keep this independent note', exact: true })).toBeVisible()

  await page.reload()
  await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
  await expect(keyRow.getByRole('cell', { name: 'Primary account', exact: true })).toBeVisible()
  await expect(manager.getByRole('cell', { name: 'Sibling account', exact: true })).toBeVisible()
  await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Name', exact: true }).click()
  await expect(input).toHaveValue('Primary account')
  await editor.getByRole('button', { name: 'Clear', exact: true }).click()
  await expect(input).toHaveValue('')
  await editor.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(editor).toHaveCount(0)
  await page.reload()
  await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
  await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Name', exact: true }).click()
  await expect(input).toHaveValue('')
  await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(editor).toHaveCount(0)
  await expect(keyRow.getByRole('cell', { name: 'Keep this independent note', exact: true })).toBeVisible()
  await expect(manager.getByRole('cell', { name: 'Sibling account', exact: true })).toBeVisible()
  const final = await apiRequest<{ keys: KeyStatus[] }>(
    page,
    '/api/channel/multi_key/manage',
    { method: 'POST', data: { channel_id: channelId, action: 'get_key_status' } }
  )
  expect(final.data?.keys.find((key) => key.id === selected.id)).toMatchObject({
    id: selected.id,
    rev: selected.rev + 3,
    name: '',
    remark: 'Keep this independent note',
  })
  expect(final.data?.keys.find((key) => key.id === sibling.id)).toMatchObject({
    id: sibling.id,
    name: 'Sibling account',
  })
})

for (const provider of [
  { name: 'OpenAI', type: 1, settings: '{}', other: '', canAppend: true },
  {
    name: 'Vertex API key',
    type: 41,
    settings: '{"vertex_key_type":"api_key"}',
    other: '{"default":"us-central1"}',
    canAppend: false,
  },
]) {
  test(`a ${provider.name} single-Key name saves and clears across reloads without adding an allocation or changing remarks`, async ({
    page,
  }) => {
    await loginAsRoot(page)
    const channelName = `e2e-single-key-name-${provider.type}-${Date.now()}`
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name: channelName,
          type: provider.type,
          settings: provider.settings,
          other: provider.other,
          key: 'e2e-single-name-key',
          models: 'gpt-6-astra',
          group: 'default',
          status: 1,
          remark: 'Keep the channel remark',
        },
      },
    })
    const channelId = created.data?.ids[0]
    expect(channelId).toBeGreaterThan(0)
    const initial = await apiRequest<{ keys: KeyStatus[] }>(
      page,
      '/api/channel/multi_key/manage',
      { method: 'POST', data: { channel_id: channelId, action: 'get_key_status' } }
    )
    expect(initial.data?.keys).toHaveLength(1)
    const selected = initial.data?.keys[0]
    if (!selected) throw new Error('The channel needs one stable Key')

    await page.addInitScript(() => {
      window.localStorage.setItem('channels:view-mode', 'table')
    })
    await page.goto('/channels')
    await page.getByPlaceholder('Filter by name, ID, or key...').fill(channelName)
    const channelRow = page.getByRole('row').filter({ hasText: channelName })
    await expect(channelRow).toHaveCount(1)
    await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
    const manager = page.getByRole(provider.canAppend ? 'alertdialog' : 'dialog', {
      name: 'Multi-Key Management',
      exact: true,
    })
    await expect(manager.getByText('-', { exact: true })).toBeVisible()
    await expect(manager).not.toContainText('e2e-single-name-key')
    if (provider.canAppend) {
      await expect(manager.getByRole('button', { name: 'Add key', exact: true })).toBeDisabled()
      await expect(manager.getByLabel('Upstream Key', { exact: true })).toHaveValue('')
    } else {
      await expect(manager.getByRole('button', { name: 'Add key', exact: true })).toHaveCount(0)
      await expect(manager.getByLabel('Upstream Key', { exact: true })).toHaveCount(0)
      await expect(manager.getByRole('combobox')).toHaveCount(0)
    }
    await manager.getByRole('button', { name: 'Edit', exact: true }).click()
    const editor = page.getByRole('dialog', { name: 'Name', exact: true })
    const input = editor.getByRole('textbox', { name: 'Name', exact: true })
    await input.fill('Discarded single name')
    await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(editor).toHaveCount(0)
    const cancelled = await apiRequest<{ keys: KeyStatus[] }>(
      page,
      '/api/channel/multi_key/manage',
      { method: 'POST', data: { channel_id: channelId, action: 'get_key_status' } }
    )
    expect(cancelled.data?.keys[0]).toMatchObject({
      id: selected.id,
      rev: selected.rev,
      name: selected.name,
      remark: selected.remark,
    })

    await manager.getByRole('button', { name: 'Edit', exact: true }).click()
    await expect(input).toHaveValue('')
    await input.fill('Single upstream account')
    const saveResponse = page.waitForResponse((response) => {
      return (
        new URL(response.url()).pathname === '/api/channel/multi_key/manage' &&
        response.request().method() === 'POST' &&
        response.request().postDataJSON().action === 'set_key_name'
      )
    })
    await editor.getByRole('button', { name: 'Save', exact: true }).click()
    const saved = await saveResponse
    expect(saved.ok()).toBe(true)
    expect(saved.request().postDataJSON()).toEqual({
      channel_id: channelId,
      action: 'set_key_name',
      key_entry_id: selected.id,
      expected_rev: selected.rev,
      name: 'Single upstream account',
    })
    expect((await saved.json() as { success: boolean }).success).toBe(true)
    await expect(editor).toHaveCount(0)
    await expect(manager.getByText('Single upstream account', { exact: true })).toBeVisible()

    await page.reload()
    await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
    await expect(manager.getByText('Single upstream account', { exact: true })).toBeVisible()
    await manager.getByRole('button', { name: 'Edit', exact: true }).click()
    await expect(input).toHaveValue('Single upstream account')
    await editor.getByRole('button', { name: 'Clear', exact: true }).click()
    await expect(input).toHaveValue('')
    const clearResponse = page.waitForResponse((response) => {
      return (
        new URL(response.url()).pathname === '/api/channel/multi_key/manage' &&
        response.request().method() === 'POST' &&
        response.request().postDataJSON().action === 'set_key_name'
      )
    })
    await editor.getByRole('button', { name: 'Save', exact: true }).click()
    const cleared = await clearResponse
    expect(cleared.ok()).toBe(true)
    expect(cleared.request().postDataJSON()).toEqual({
      channel_id: channelId,
      action: 'set_key_name',
      key_entry_id: selected.id,
      expected_rev: selected.rev + 1,
      name: '',
    })
    expect((await cleared.json() as { success: boolean }).success).toBe(true)
    await expect(editor).toHaveCount(0)
    await page.reload()
    await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
    await expect(manager.getByText('-', { exact: true })).toBeVisible()
    await manager.getByRole('button', { name: 'Edit', exact: true }).click()
    await expect(input).toHaveValue('')
    await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(editor).toHaveCount(0)

    const final = await apiRequest<{ keys: KeyStatus[] }>(
      page,
      '/api/channel/multi_key/manage',
      { method: 'POST', data: { channel_id: channelId, action: 'get_key_status' } }
    )
    expect(final.data?.keys).toHaveLength(1)
    expect(final.data?.keys[0]).toMatchObject({
      id: selected.id,
      rev: selected.rev + 2,
      name: '',
      remark: selected.remark,
    })
    const channel = await apiRequest<{
      remark: string
      channel_info: { is_multi_key: boolean }
    }>(page, `/api/channel/${channelId}`)
    expect(channel.data?.channel_info.is_multi_key).toBe(false)
    expect(channel.data?.remark).toBe('Keep the channel remark')
  })
}

import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Page, Request } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

// Fixtures use the real management API; no successful catalog, selection,
// visibility or chat response is fabricated by the navigation cases below.
async function createPlaygroundChannels(page: Page, ids: number[], name: string, count = 1): Promise<number[]> {
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: count === 1 ? 'single' : 'batch',
      channel: {
        name,
        type: 1,
        status: 1,
        key: Array.from({ length: count }, (_, index) => `sk-e2e-${name.slice(0, 48)}-${index}`).join('\n'),
        models: 'gpt-4o',
        group: 'default',
        base_url: 'http://127.0.0.1:1',
      },
    },
  })
  const result = created.data?.ids ?? []
  ids.push(...result)
  expect(result).toHaveLength(count)
  return result
}

async function seedPlaygroundHistory(page: Page, prefix: string): Promise<string[]> {
  const self = await apiRequest<{ id: number }>(page, '/api/user/self')
  if (!self.data?.id) throw new Error('The real signed-in account is required')
  return page.evaluate(({ userId, prefix }) => {
    const conversationId = `${prefix}-history`
    const keys = [
      `playground_config:${userId}`,
      `playground_conversations:${userId}`,
      `playground_conversation_messages:${conversationId}:${userId}`,
    ]
    localStorage.setItem(keys[0], JSON.stringify({ version: 1, data: { group: 'default', model: 'gpt-4o', stream: false } }))
    localStorage.setItem(keys[1], JSON.stringify({
      version: 1,
      data: {
        activeId: conversationId,
        conversations: [{ id: conversationId, title: prefix, createdAt: 1, updatedAt: 1 }],
      },
    }))
    localStorage.setItem(keys[2], JSON.stringify({
      version: 1,
      data: [
        { key: 'question', from: 'user', versions: [{ id: 'q1', content: `${prefix} saved question` }] },
        { key: 'answer', from: 'assistant', status: 'complete', versions: [{ id: 'a1', content: `${prefix} saved answer` }] },
      ],
    }))
    return keys
  }, { userId: self.data.id, prefix })
}

for (const viewport of [
  { name: 'desktop', width: 1440, height: 1000, touch: false },
  { name: 'mobile-320', width: 320, height: 844, touch: true },
]) {
  test.describe(`Playground real channel navigation ${viewport.name}`, () => {
    test.use({
      viewport: { width: viewport.width, height: viewport.height },
      isMobile: viewport.touch,
      hasTouch: viewport.touch,
    })

    test('lazily searches and pages real visible options, retains the exact pin across Retry and cancels an obsolete search', async ({ page }, testInfo) => {
      test.setTimeout(120_000)
      await loginAsRoot(page)
      const prefix = `pg-options-${randomUUID().slice(0, 8)}`
      const name = `${prefix}-selected-`.padEnd(255, '渠')
      const candidateName = `${prefix}-candidate`
      const ids: number[] = []
      const optionRequests: URL[] = []
      const selectedRequests: URL[] = []
      let legacyReads = 0
      let chatPosts = 0
      let failCandidates = false
      let delayedRequest: Request | undefined
      let delayedReady = false
      let delayedSettled = false
      let releaseDelayed: () => void = () => undefined
      const delayed = new Promise<void>((resolve) => { releaseDelayed = resolve })
      const pattern = '**/pg/channels/options*'
      page.on('request', (request) => {
        const url = new URL(request.url())
        if (url.pathname === '/pg/channels/options') optionRequests.push(url)
        if (url.pathname === '/pg/channels/selected') selectedRequests.push(url)
        if (url.pathname === '/pg/channels') legacyReads += 1
        if (url.pathname === '/pg/chat/completions' && request.method() === 'POST') chatPosts += 1
      })
      try {
        const [selectedId] = await createPlaygroundChannels(page, ids, name)
        const candidates = await createPlaygroundChannels(page, ids, candidateName, 31)
        const [hiddenId] = await createPlaygroundChannels(page, ids, `${prefix}-hidden`)
        await apiRequest(page, `/api/channel/${hiddenId}/hidden`, { method: 'POST', data: { hidden: true } })
        await page.route(pattern, async (route) => {
          const url = new URL(route.request().url())
          if (url.searchParams.get('keyword') === `${prefix}-selected` && delayedRequest === undefined) {
            // Hold one actual server response, not a synthetic successful page.
            delayedRequest = route.request()
            const response = await route.fetch()
            try {
              expect(response.ok()).toBe(true)
              expect(await response.json()).toEqual({
                success: true,
                data: { items: [{ id: selectedId, name }], next_cursor: null, has_more: false },
              })
              delayedReady = true
              await delayed
              await route.fulfill({ response })
            } catch (error) {
              if (!route.request().failure()) throw error
            } finally {
              await response.dispose()
              delayedSettled = true
            }
            return
          }
          if (failCandidates && url.searchParams.get('keyword') === candidateName) {
            // Only failure origin is injected. Explicit Retry uses the real API.
            await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ success: false, message: 'Candidate options unavailable' }) })
            return
          }
          await route.continue()
        })
        await page.emulateMedia({ reducedMotion: 'reduce' })
        await page.clock.install()
        if (viewport.touch) await page.getByRole('button', { name: 'Toggle Sidebar', exact: true }).click()
        const link = page.getByRole('link', { name: 'Playground', exact: true })
        await link.hover()
        await page.clock.runFor(1000)
        expect(optionRequests).toHaveLength(0)
        expect(selectedRequests).toHaveLength(0)
        expect(legacyReads).toBe(0)
        await page.clock.resume()
        await link.click()
        await expect(page.getByPlaceholder('Ask anything', { exact: true })).toBeVisible()
        const trigger = page.locator('button[role="combobox"]:visible')
        await expect(trigger).toHaveCount(1)
        await expect(trigger).toBeEnabled()
        expect(optionRequests).toHaveLength(0)
        expect(selectedRequests).toHaveLength(0)
        await trigger.click()
        const panel = viewport.touch
          ? page.getByRole('dialog', { name: 'Select Model', exact: true })
          : page.locator('[data-slot="popover-content"]:visible')
        await panel.getByRole('button', { name: 'Channels', exact: true }).click()
        await expect.poll(() => optionRequests.length).toBe(1)
        await expect(panel.getByRole('button', { name: candidateName, exact: true })).toHaveCount(30)
        const search = panel.getByRole('textbox', { name: 'Search channels', exact: true })
        const firstPage = page.waitForResponse((response) => {
          const url = new URL(response.url())
          return url.pathname === '/pg/channels/options' && url.searchParams.get('keyword') === prefix && !url.searchParams.has('cursor')
        })
        await page.clock.pauseAt(await page.evaluate(() => Date.now() + 1000))
        await search.fill(prefix)
        const beforeSearch = optionRequests.length
        await page.clock.runFor(299)
        expect(optionRequests).toHaveLength(beforeSearch)
        await page.clock.runFor(1)
        const firstResponse = await firstPage
        expect(firstResponse.ok()).toBe(true)
        expect(optionRequests).toHaveLength(beforeSearch + 1)
        const first = await firstResponse.json() as { success: boolean; data: { items: { id: number; name: string }[]; next_cursor: number; has_more: boolean } }
        expect(first.success).toBe(true)
        expect(first.data.items.map((item) => item.id)).toEqual([...candidates].reverse().slice(0, 30))
        expect(first.data.has_more).toBe(true)
        expect(first.data.next_cursor).toBe(candidates[1])
        for (const item of first.data.items) expect(Object.keys(item).sort()).toEqual(['id', 'name'])
        await page.clock.resume()
        await expect(panel.getByRole('button', { name: candidateName, exact: true })).toHaveCount(30)
        await expect(panel.getByRole('button', { name: `${prefix}-hidden`, exact: true })).toHaveCount(0)
        const nextPage = page.waitForResponse((response) => {
          const url = new URL(response.url())
          return url.pathname === '/pg/channels/options' && url.searchParams.get('cursor') === String(first.data.next_cursor)
        })
        await panel.getByRole('button', { name: 'Load more', exact: true }).click()
        const next = await (await nextPage).json() as { success: boolean; data: { items: { id: number }[]; has_more: boolean; next_cursor: null } }
        expect(next.success).toBe(true)
        expect(next.data.items.map((item) => item.id)).toEqual([candidates[0], selectedId])
        expect(next.data.has_more).toBe(false)
        expect(next.data.next_cursor).toBeNull()
        const selected = panel.getByRole('button', { name, exact: true })
        await expect(selected).toHaveAttribute('title', name)
        await expect(panel.getByRole('button', { name: candidateName, exact: true })).toHaveCount(31)
        await expect(panel.getByRole('button', { name: 'Load more', exact: true })).toHaveCount(0)
        expect(optionRequests.filter((url) => url.searchParams.get('keyword') === prefix)).toHaveLength(2)
        const hydrated = page.waitForResponse((response) => new URL(response.url()).pathname === '/pg/channels/selected')
        await selected.click()
        const hydration = await hydrated
        expect(new URL(hydration.url()).searchParams.get('channel_id')).toBe(String(selectedId))
        expect(await hydration.json()).toMatchObject({ success: true, data: { id: selectedId, name, models: ['gpt-4o'] } })
        await expect(panel.getByRole('option', { name: 'gpt-4o', exact: true })).toBeVisible()
        await expect(selected).toHaveAttribute('aria-pressed', 'true')
        await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
        await expect.poll(() => panel.evaluate((element) => {
          const bounds = element.getBoundingClientRect()
          return element.scrollWidth <= element.clientWidth + 1 && bounds.left >= -1 && bounds.right <= window.innerWidth + 1
        })).toBe(true)
        await page.screenshot({ path: testInfo.outputPath(`playground-long-channel-${viewport.width}.png`), fullPage: true })
        await panel.getByRole('option', { name: 'gpt-4o', exact: true }).click()
        await expect(panel).not.toBeVisible()
        await expect(trigger).toHaveAttribute('title', name)
        await expect(trigger).toContainText('gpt-4o')
        const composer = page.getByPlaceholder('Ask anything', { exact: true })
        await composer.fill('Keep this draft')
        await expect(page.locator('button[type="submit"]:visible').filter({ hasText: 'Send' })).toBeEnabled()
        await page.screenshot({ path: testInfo.outputPath(`playground-long-channel-selected-${viewport.width}.png`), fullPage: true })
        await trigger.click()
        failCandidates = true
        await search.fill(candidateName)
        await expect(panel.getByRole('alert')).toContainText('Candidate options unavailable', { timeout: 30_000 })
        await expect(panel.getByRole('option', { name: 'gpt-4o', exact: true })).toBeVisible()
        expect(selectedRequests).toHaveLength(1)
        failCandidates = false
        const retryRead = page.waitForResponse((response) => {
          const url = new URL(response.url())
          return url.pathname === '/pg/channels/options' && url.searchParams.get('keyword') === candidateName
        })
        await panel.getByRole('button', { name: 'Retry', exact: true }).click()
        expect((await retryRead).ok()).toBe(true)
        await expect(panel.getByRole('alert')).toHaveCount(0)
        await expect(panel.getByRole('button', { name: candidateName, exact: true })).toHaveCount(30)
        await expect(selected).toHaveCount(0)
        const failedSearch = page.waitForEvent('requestfailed', {
          predicate: (request) => request === delayedRequest,
        })
        await search.fill(`${prefix}-selected`)
        await expect.poll(() => delayedReady).toBe(true)
        await page.keyboard.press('Escape')
        await expect(panel).not.toBeVisible()
        expect((await failedSearch).failure()?.errorText).toMatch(/abort|cancel/i)
        await trigger.click()
        await search.fill(candidateName)
        await expect(panel.getByRole('button', { name: candidateName, exact: true })).toHaveCount(30)
        releaseDelayed()
        await expect.poll(() => delayedSettled).toBe(true)
        await expect(selected).toHaveCount(0)
        await expect(panel.getByRole('option', { name: 'gpt-4o', exact: true })).toBeVisible()
        await page.keyboard.press('Escape')
        await expect(panel).not.toBeVisible()
        await expect(trigger).toHaveAttribute('title', name)
        await expect(composer).toHaveValue('Keep this draft')
        expect(selectedRequests).toHaveLength(1)
        for (const url of optionRequests) {
          expect(url.searchParams.get('page_size')).toBe('30')
          expect(url.searchParams.has('channel_id')).toBe(false)
        }
        expect(legacyReads).toBe(0)
        expect(chatPosts).toBe(0)
      } finally {
        releaseDelayed()
        try {
          await page.unrouteAll({ behavior: 'wait' })
          await page.clock.resume()
        } finally {
          for (const id of ids) await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
        }
      }
    })

    test('refreshes a real hidden pin without losing history, blocks every send path and restores only an explicit unhidden selection', async ({ page }, testInfo) => {
      test.setTimeout(120_000)
      await loginAsRoot(page)
      const prefix = `pg-hidden-${randomUUID().slice(0, 8)}`
      const name = `${prefix}-selected`
      const ids: number[] = []
      let storageKeys: string[] = []
      let chatPosts = 0
      const selectedIds: string[] = []
      page.on('request', (request) => {
        const url = new URL(request.url())
        if (url.pathname === '/pg/chat/completions' && request.method() === 'POST') chatPosts += 1
        if (url.pathname === '/pg/channels/selected') selectedIds.push(url.searchParams.get('channel_id') ?? '')
      })
      try {
        const [selectedId] = await createPlaygroundChannels(page, ids, name)
        storageKeys = await seedPlaygroundHistory(page, prefix)
        await page.goto('/playground/')
        await expect(page.getByText(`${prefix} saved answer`, { exact: true })).toBeVisible()
        const trigger = page.locator('button[role="combobox"]:visible')
        await expect(trigger).toBeEnabled()
        await trigger.click()
        const panel = viewport.touch
          ? page.getByRole('dialog', { name: 'Select Model', exact: true })
          : page.locator('[data-slot="popover-content"]:visible')
        await panel.getByRole('button', { name: 'Channels', exact: true }).click()
        await panel.getByRole('textbox', { name: 'Search channels', exact: true }).fill(prefix)
        await panel.getByRole('button', { name, exact: true }).click()
        await panel.getByRole('option', { name: 'gpt-4o', exact: true }).click()
        await expect(panel).not.toBeVisible()
        await expect(trigger).toHaveAttribute('title', name)
        const composer = page.getByPlaceholder('Ask anything', { exact: true })
        await composer.fill(`${prefix} draft`)
        const send = page.locator('button[type="submit"]:visible').filter({ hasText: 'Send' })
        await expect(send).toBeEnabled()
        // A server-side change does not execute the management UI's cache action.
        // Reconnect after the real query's 30s stale interval refetches this
        // still-mounted pin; no private QueryClient or React state is accessed.
        await apiRequest(page, `/api/channel/${selectedId}/hidden`, { method: 'POST', data: { hidden: true } })
        await page.clock.install()
        await page.clock.pauseAt(await page.evaluate(() => Date.now() + 1000))
        const refreshed = page.waitForResponse((response) => {
          const url = new URL(response.url())
          return url.pathname === '/pg/channels/selected' && url.searchParams.get('channel_id') === String(selectedId)
        })
        await page.clock.runFor(30_001)
        await page.clock.resume()
        await page.context().setOffline(true)
        await expect.poll(() => page.evaluate(() => navigator.onLine)).toBe(false)
        await page.context().setOffline(false)
        await expect.poll(() => page.evaluate(() => navigator.onLine)).toBe(true)
        expect(await (await refreshed).json()).toEqual({ success: true, data: null })
        await expect(page.getByRole('alert')).toContainText('Selected channel is unavailable')
        await expect(trigger).toHaveAttribute('title', `Channel #${selectedId}`)
        await expect(send).toBeDisabled()
        await composer.press('Enter')
        await expect(composer).toHaveValue(`${prefix} draft`)
        const answer = page.locator('.is-assistant').filter({ hasText: `${prefix} saved answer` })
        const question = page.locator('.is-user').filter({ hasText: `${prefix} saved question` })
        if (viewport.touch) {
          await answer.getByRole('button', { name: 'Open menu', exact: true }).click()
          await page.getByRole('menuitem', { name: 'Regenerate', exact: true }).click()
          await question.getByRole('button', { name: 'Open menu', exact: true }).click()
          await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
        } else {
          await answer.hover()
          await answer.getByRole('button', { name: 'Regenerate', exact: true }).click()
          await question.hover()
          await question.getByRole('button', { name: 'Edit', exact: true }).click()
        }
        const editor = page.getByRole('textbox', { name: 'Edit', exact: true }).locator('[contenteditable="true"]')
        await editor.fill(`${prefix} edited question`)
        await page.getByRole('button', { name: 'Save & Submit', exact: true }).click()
        await expect(editor).toHaveText(`${prefix} edited question`)
        await expect(page.getByText(`${prefix} saved answer`, { exact: true })).toBeVisible()
        await expect(composer).toHaveValue(`${prefix} draft`)
        await expect(trigger).toHaveAttribute('title', `Channel #${selectedId}`)
        expect(chatPosts).toBe(0)
        await page.getByRole('button', { name: 'Reset', exact: true }).click()
        await expect(editor).toHaveText(`${prefix} saved question`)
        await page.getByRole('button', { name: 'Cancel', exact: true }).click()
        await expect(editor).toHaveCount(0)
        await expect(page.getByText(`${prefix} saved question`, { exact: true })).toBeVisible()
        const hiddenCandidates = page.waitForResponse((response) => {
          const url = new URL(response.url())
          return url.pathname === '/pg/channels/options' && url.searchParams.get('keyword') === prefix
        })
        await trigger.click()
        // The same mounted picker retains its search. Filling that same value
        // would cancel the stale-on-open read without changing the query key.
        await expect(panel.getByRole('textbox', { name: 'Search channels', exact: true })).toHaveValue(prefix)
        expect(await (await hiddenCandidates).json()).toEqual({
          success: true,
          data: { items: [], next_cursor: null, has_more: false },
        })
        await expect(panel.getByText('No channels available', { exact: true })).toBeVisible()
        await expect(panel.getByRole('button', { name, exact: true })).toHaveCount(0)
        await expect(panel.getByRole('option', { name: 'gpt-4o', exact: true })).toHaveCount(0)
        await page.keyboard.press('Escape')
        await expect(panel).not.toBeVisible()
        await page.screenshot({ path: testInfo.outputPath(`playground-hidden-pin-${viewport.width}.png`), fullPage: true })
        // In-app navigation keeps the real query cache. Pins themselves are
        // ephemeral and are intentionally not expected to survive unmounting.
        if (viewport.touch) await page.getByRole('button', { name: 'Toggle Sidebar', exact: true }).click()
        await page.getByRole('link', { name: 'Channels', exact: true }).click()
        await page.getByPlaceholder('Filter by name, ID, or key...').fill(name)
        const status = page.getByRole('region', { name: 'Channels', exact: true }).getByRole('button', { name: /^Status/ })
        await status.click()
        await page.getByRole('option', { name: 'Hidden', exact: true }).click()
        await page.keyboard.press('Escape')
        const row = page.locator(`[data-sortable-id="channel:${selectedId}"]`)
        await expect(row).toBeVisible()
        await row.getByRole('button', { name: 'Unhide', exact: true }).click()
        await expect(row).toHaveCount(0)
        await status.click()
        await page.getByRole('option', { name: 'Enabled', exact: true }).click()
        await page.keyboard.press('Escape')
        await expect(row.getByRole('button', { name: 'Hide', exact: true })).toBeVisible()
        const unhidden = await apiRequest<{ hidden: boolean; status: number }>(page, `/api/channel/${selectedId}`)
        expect(unhidden.data).toMatchObject({ hidden: false, status: 1 })
        if (viewport.touch) await page.getByRole('button', { name: 'Toggle Sidebar', exact: true }).click()
        await page.getByRole('link', { name: 'Playground', exact: true }).click()
        await expect(page.getByText(`${prefix} saved question`, { exact: true })).toBeVisible()
        await expect(trigger).not.toHaveAttribute('title', name)
        await trigger.click()
        await panel.getByRole('button', { name: 'Channels', exact: true }).click()
        await panel.getByRole('textbox', { name: 'Search channels', exact: true }).fill(prefix)
        await panel.getByRole('button', { name, exact: true }).click()
        await panel.getByRole('option', { name: 'gpt-4o', exact: true }).click()
        await expect(panel).not.toBeVisible()
        await expect(trigger).toHaveAttribute('title', name)
        await composer.fill('Explicitly restored draft')
        await expect(send).toBeEnabled()
        expect(selectedIds.every((id) => id === String(selectedId))).toBe(true)
        expect(selectedIds.length).toBeGreaterThanOrEqual(3)
        expect(chatPosts).toBe(0)
        // Hide through the actual UI this time: its success must discard the
        // inactive cached PG option/selection before the next page mounts.
        if (viewport.touch) await page.getByRole('button', { name: 'Toggle Sidebar', exact: true }).click()
        await page.getByRole('link', { name: 'Channels', exact: true }).click()
        await page.getByPlaceholder('Filter by name, ID, or key...').fill(name)
        await row.getByRole('button', { name: 'Hide', exact: true }).click()
        await expect(row).toHaveCount(0)
        const stored = await apiRequest<{ hidden: boolean; status: number }>(page, `/api/channel/${selectedId}`)
        expect(stored.data).toMatchObject({ hidden: true, status: 1 })
        if (viewport.touch) await page.getByRole('button', { name: 'Toggle Sidebar', exact: true }).click()
        await page.getByRole('link', { name: 'Playground', exact: true }).click()
        await trigger.click()
        await panel.getByRole('button', { name: 'Channels', exact: true }).click()
        await panel.getByRole('textbox', { name: 'Search channels', exact: true }).fill(prefix)
        await expect(panel.getByText('No channels available', { exact: true })).toBeVisible()
        await expect(panel.getByRole('button', { name, exact: true })).toHaveCount(0)
        expect(chatPosts).toBe(0)
      } finally {
        await page.context().setOffline(false)
        await page.clock.resume()
        try {
          await page.evaluate((keys) => keys.forEach((key) => localStorage.removeItem(key)), storageKeys)
        } finally {
          for (const id of ids) await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
        }
      }
    })
  })
}

for (const viewport of [
  { name: 'desktop', width: 1440, height: 1000, touch: false },
  { name: 'mobile', width: 375, height: 844, touch: true },
]) {
  test.describe(`fingerprint channel Retry ${viewport.name}`, () => {
    test.use({
      viewport: { width: viewport.width, height: viewport.height },
      isMobile: viewport.touch,
      hasTouch: viewport.touch,
    })

    test('retries a failed candidate read inside the open picker and selects the real channel without paid work', async ({ page }, testInfo) => {
      test.setTimeout(90_000)
      await loginAsRoot(page)
      const name = `selector-retry-${randomUUID().slice(0, 8)}`
      let channelId: number | undefined
      let failCandidates = true
      let candidateReads = 0
      let paidStarts = 0
      const optionsPattern = '**/api/channel/options*'
      page.on('request', (request) => {
        if (request.method() === 'POST' &&
          /^\/api\/channel\/\d+\/fingerprint$/.test(new URL(request.url()).pathname)) {
          paidStarts += 1
        }
      })
      try {
        const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
          method: 'POST',
          data: {
            mode: 'single',
            channel: {
              name,
              type: 1,
              key: `sk-e2e-${name}`,
              models: 'gpt-4o',
              group: 'default',
            },
          },
        })
        expect(created.data?.ids).toHaveLength(1)
        channelId = created.data!.ids[0]
        // Only the failed candidate read is injected. Retry, selected hydration,
        // model metadata, authentication and the recovered page use the real app.
        await page.route(optionsPattern, async (route) => {
          const url = new URL(route.request().url())
          if (!url.searchParams.has('ids')) {
            candidateReads += 1
            if (failCandidates) {
              await route.fulfill({
                status: 200,
                contentType: 'application/json',
                body: JSON.stringify({
                  success: false,
                  message: 'Channel options are temporarily unavailable',
                }),
              })
              return
            }
          }
          await route.continue()
        })
        await page.goto('/service-status/fingerprint')
        const input = page.locator('#fingerprint-channel')
        await expect(page.getByRole('combobox', { name: 'Channel', exact: true })).toBeVisible()
        expect(candidateReads).toBe(0)
        await input.click()
        const popup = page.locator('[data-slot="combobox-content"]:visible')
        await expect(popup.getByText('Channel options are temporarily unavailable', { exact: true }))
          .toBeVisible({ timeout: 30_000 })
        const retry = popup.getByRole('button', { name: 'Retry', exact: true })
        await expect(retry).toBeVisible()
        await page.screenshot({ path: testInfo.outputPath('channel-retry-error.png'), fullPage: true })
        failCandidates = false
        const recovered = page.waitForResponse((response) => {
          const url = new URL(response.url())
          return url.pathname === '/api/channel/options' &&
            !url.searchParams.has('ids') && response.ok()
        })
        await retry.click()
        expect((await recovered).ok()).toBe(true)
        await expect(input).toHaveAttribute('aria-expanded', 'true')
        await popup.getByRole('option', { name: `#${channelId} ${name}`, exact: true }).click()
        await expect(input).toHaveValue(`#${channelId} ${name}`)
        await expect(page.getByRole('combobox', { name: 'Model', exact: true }))
          .toContainText('gpt-4o')
        expect(paidStarts).toBe(0)
        await page.screenshot({ path: testInfo.outputPath('channel-retry.png'), fullPage: true })
      } finally {
        await page.unroute(optionsPattern)
        if (channelId !== undefined) {
          await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
        }
      }
    })
  })
}
